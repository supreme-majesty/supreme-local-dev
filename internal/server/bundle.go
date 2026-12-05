package server

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

const (
	bundleMaxUploadBytes     = 100 << 20 // 100 MiB total upload
	bundleMaxMetaFileBytes   = 2 << 20   // 2 MiB per config/json/env file
	bundleMaxDBFileBytes     = 100 << 20 // 100 MiB for db-checkpoint.sql.gz
	bundleExportMaxDBBytes   = 256 << 20 // 256 MiB max DB checkpoint on export
	bundleManifestVersion    = 1
	bundleEntryManifest      = "manifest.json"
	bundleEntryConfig        = "config.yaml"
	bundleEntryEnvExample    = "env.example"
	bundleEntrySavedRequests = "saved-requests.json"
	bundleEntrySchedules     = "schedules.json"
	bundleEntryDBMeta        = "db-checkpoint.json"
	bundleEntryDBDump        = "db-checkpoint.sql.gz"
)

// BundleManifest describes the portable contents of an SLD project backup bundle.
type BundleManifest struct {
	Version         int         `json:"version"`
	ProjectID       string      `json:"project_id"`
	ProjectName     string      `json:"project_name"`
	ExportedAt      time.Time   `json:"exported_at"`
	HasConfig       bool        `json:"has_config"`
	HasEnvExample   bool        `json:"has_env_example"`
	SavedReqCount   int         `json:"saved_request_count"`
	ScheduleCount   int         `json:"schedule_count"`
	HasDBCheckpoint bool        `json:"has_db_checkpoint"`
	Checkpoint      *Checkpoint `json:"checkpoint,omitempty"`
	Contents        []string    `json:"contents"`
}

// BundleImportResult is returned by POST /api/v2/projects/{id}/bundle/import
// for both dry-run previews and applied imports.
type BundleImportResult struct {
	Preview           bool            `json:"preview"`
	Manifest          *BundleManifest `json:"manifest,omitempty"`
	ConfigPresent     bool            `json:"config_present"`
	EnvExamplePresent bool            `json:"env_example_present"`
	SavedReqCount     int             `json:"saved_request_count"`
	ScheduleCount     int             `json:"schedule_count"`
	DBCheckpoint      *Checkpoint     `json:"db_checkpoint,omitempty"`
	ImportedCPID      string          `json:"imported_checkpoint_id,omitempty"`
	Summary           []string        `json:"summary"`
}

func (s *Server) registerBundles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/bundle", s.handleExportProjectBundle)
	mux.HandleFunc("POST /api/v2/projects/{id}/bundle/import", s.handleImportProjectBundle)
}

func queryBoolDefault(r *http.Request, key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(r.URL.Query().Get(key)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes"
}

func (s *Server) handleExportProjectBundle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	includeDB := queryBoolDefault(r, "include_db", true)

	// 1. Optional .sld/config.yaml
	var configBytes []byte
	if raw, err := os.ReadFile(filepath.Join(p.Root, ".sld", "config.yaml")); err == nil && len(raw) > 0 {
		configBytes = raw
	}

	// 2. Sanitized env.example (NEVER raw .env secrets!)
	var envExampleBytes []byte
	if envVars, _, hasEnv, err := readProjectEnvVars(p.Root, ".env"); err == nil && hasEnv {
		redacted := make([]envVar, 0, len(envVars))
		for _, v := range envVars {
			redacted = append(redacted, envVar{Key: v.Key, Value: sanitizeEnvValue(v.Key, v.Value)})
		}
		envExampleBytes = updateEnv(nil, redacted)
	} else if exVars, _, hasEx, err := readProjectEnvVars(p.Root, ".env.example"); err == nil && hasEx {
		redacted := make([]envVar, 0, len(exVars))
		for _, v := range exVars {
			redacted = append(redacted, envVar{Key: v.Key, Value: sanitizeEnvValue(v.Key, v.Value)})
		}
		envExampleBytes = updateEnv(nil, redacted)
	}

	// 3. Project-scoped API Lab saved requests (strip webhook signing secrets!)
	projectDomains := map[string]bool{}
	for _, a := range p.AppList {
		if h := hostOnly(a.Domain); h != "" {
			projectDomains[h] = true
		}
	}
	var matchingReqs []SavedRequest
	if s.savedReqs != nil {
		for _, req := range s.savedReqs.list("") {
			matched := strings.EqualFold(req.Project, p.Name) ||
				strings.EqualFold(req.Project, id) ||
				projectDomains[hostOnly(req.Host)]
			if !matched {
				continue
			}
			cp := cloneSavedRequest(req)
			cp.ID = "" // regenerated on import
			if cp.Sign != nil {
				cp.Sign.Secret = "" // never export webhook secrets
			}
			matchingReqs = append(matchingReqs, cp)
		}
	}

	// 4. Project-scoped schedules (clear runtime status/history)
	var matchingSchedules []Schedule
	if s.schedules != nil {
		for _, sc := range s.schedules.list(time.Now()) {
			if sc.ProjectID != id {
				continue
			}
			cp := cloneSchedule(sc)
			cp.ID = ""
			cp.LastRunAt = time.Time{}
			cp.LastStatus = ""
			cp.LastError = ""
			cp.LastSummary = ""
			cp.NextRunAt = time.Time{}
			matchingSchedules = append(matchingSchedules, cp)
		}
	}

	// 5. Latest DB checkpoint (optional)
	var latestCP *Checkpoint
	var cpFile *os.File
	var cpFileSize int64
	if includeDB {
		cps := s.listCheckpoints(id)
		if len(cps) > 0 {
			cand := cps[0]
			dumpPath := filepath.Join(s.checkpointDir(id), cand.ID+".sql.gz")
			if st, err := os.Stat(dumpPath); err == nil && !st.IsDir() && st.Size() > 0 && st.Size() <= bundleExportMaxDBBytes {
				if f, err := os.Open(dumpPath); err == nil {
					cpFile = f
					cpFileSize = st.Size()
					cand.Size = st.Size()
					latestCP = &cand
					defer cpFile.Close()
				}
			}
		}
	}

	now := time.Now().UTC()
	contents := []string{bundleEntryManifest}
	if len(configBytes) > 0 {
		contents = append(contents, bundleEntryConfig)
	}
	if len(envExampleBytes) > 0 {
		contents = append(contents, bundleEntryEnvExample)
	}
	if len(matchingReqs) > 0 {
		contents = append(contents, bundleEntrySavedRequests)
	}
	if len(matchingSchedules) > 0 {
		contents = append(contents, bundleEntrySchedules)
	}
	if latestCP != nil && cpFile != nil {
		contents = append(contents, bundleEntryDBMeta, bundleEntryDBDump)
	}

	manifest := BundleManifest{
		Version:         bundleManifestVersion,
		ProjectID:       id,
		ProjectName:     p.Name,
		ExportedAt:      now,
		HasConfig:       len(configBytes) > 0,
		HasEnvExample:   len(envExampleBytes) > 0,
		SavedReqCount:   len(matchingReqs),
		ScheduleCount:   len(matchingSchedules),
		HasDBCheckpoint: latestCP != nil && cpFile != nil,
		Checkpoint:      latestCP,
		Contents:        contents,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	slug := project.Slugify(p.Name)
	if slug == "" {
		slug = "project"
	}
	filename := fmt.Sprintf("%s-sld-bundle-%s.tar.gz", slug, now.Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if disp := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}

	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	writeBytesEntry := func(name string, data []byte) error {
		hdr := &tar.Header{
			Name:    name,
			Mode:    0o644,
			Size:    int64(len(data)),
			ModTime: now,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	if err := writeBytesEntry(bundleEntryManifest, manifestBytes); err != nil {
		return
	}
	if len(configBytes) > 0 {
		if err := writeBytesEntry(bundleEntryConfig, configBytes); err != nil {
			return
		}
	}
	if len(envExampleBytes) > 0 {
		if err := writeBytesEntry(bundleEntryEnvExample, envExampleBytes); err != nil {
			return
		}
	}
	if len(matchingReqs) > 0 {
		raw, _ := json.MarshalIndent(matchingReqs, "", "  ")
		if err := writeBytesEntry(bundleEntrySavedRequests, raw); err != nil {
			return
		}
	}
	if len(matchingSchedules) > 0 {
		raw, _ := json.MarshalIndent(matchingSchedules, "", "  ")
		if err := writeBytesEntry(bundleEntrySchedules, raw); err != nil {
			return
		}
	}
	if latestCP != nil && cpFile != nil {
		metaBytes, _ := json.MarshalIndent(latestCP, "", "  ")
		if err := writeBytesEntry(bundleEntryDBMeta, metaBytes); err != nil {
			return
		}
		hdr := &tar.Header{
			Name:    bundleEntryDBDump,
			Mode:    0o644,
			Size:    cpFileSize,
			ModTime: latestCP.CreatedAt,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return
		}
		_, _ = io.CopyN(tw, cpFile, cpFileSize)
	}
}

func cleanBundleTarName(raw string) (string, error) {
	if strings.Contains(raw, "\\") {
		return "", fmt.Errorf("invalid archive path %q", raw)
	}
	cleaned := strings.TrimPrefix(path.Clean(raw), "./")
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("unsafe archive path %q", raw)
	}
	return cleaned, nil
}

func (s *Server) handleImportProjectBundle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}

	dryRun := queryBoolDefault(r, "dry_run", false)
	restoreConfig := queryBoolDefault(r, "restore_config", false)
	restoreEnvExample := queryBoolDefault(r, "restore_env_example", true)
	restoreRequests := queryBoolDefault(r, "restore_requests", true)
	restoreSchedules := queryBoolDefault(r, "restore_schedules", true)
	restoreDB := queryBoolDefault(r, "restore_db", true)

	r.Body = http.MaxBytesReader(w, r.Body, bundleMaxUploadBytes)

	var archiveReader io.ReadCloser
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/") {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "could not read uploaded bundle: "+err.Error())
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing multipart field 'file'")
			return
		}
		archiveReader = f
	} else {
		archiveReader = r.Body
	}
	defer archiveReader.Close()

	gz, err := gzip.NewReader(archiveReader)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bundle must be a valid .tar.gz archive: "+err.Error())
		return
	}
	defer gz.Close()

	tr := tar.NewReader(gz)

	var (
		manifest        *BundleManifest
		configBytes     []byte
		envExampleBytes []byte
		savedReqs       []SavedRequest
		schedules       []Schedule
		dbMeta          *Checkpoint
		dbTmpPath       string
		dbDumpSize      int64
	)
	defer func() {
		if dbTmpPath != "" {
			_ = os.Remove(dbTmpPath)
		}
	}()

	entriesSeen := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "corrupt tar archive: "+err.Error())
			return
		}
		entriesSeen++
		if entriesSeen > 64 {
			writeError(w, http.StatusBadRequest, "archive contains too many entries")
			return
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported tar entry type in %q", hdr.Name))
			return
		}
		name, err := cleanBundleTarName(hdr.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		readLimited := func(limit int64) ([]byte, error) {
			if hdr.Size > limit {
				return nil, fmt.Errorf("%s exceeds maximum size (%d bytes)", name, limit)
			}
			lr := io.LimitReader(tr, limit+1)
			b, err := io.ReadAll(lr)
			if err != nil {
				return nil, err
			}
			if int64(len(b)) > limit {
				return nil, fmt.Errorf("%s exceeds maximum size (%d bytes)", name, limit)
			}
			return b, nil
		}

		switch name {
		case bundleEntryManifest:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			var m BundleManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				writeError(w, http.StatusBadRequest, "invalid manifest.json: "+err.Error())
				return
			}
			manifest = &m
		case bundleEntryConfig:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			configBytes = raw
		case bundleEntryEnvExample:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			envExampleBytes = raw
		case bundleEntrySavedRequests:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := json.Unmarshal(raw, &savedReqs); err != nil {
				writeError(w, http.StatusBadRequest, "invalid saved-requests.json: "+err.Error())
				return
			}
		case bundleEntrySchedules:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := json.Unmarshal(raw, &schedules); err != nil {
				writeError(w, http.StatusBadRequest, "invalid schedules.json: "+err.Error())
				return
			}
		case bundleEntryDBMeta:
			raw, err := readLimited(bundleMaxMetaFileBytes)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			var cp Checkpoint
			if err := json.Unmarshal(raw, &cp); err != nil {
				writeError(w, http.StatusBadRequest, "invalid db-checkpoint.json: "+err.Error())
				return
			}
			dbMeta = &cp
		case bundleEntryDBDump:
			if hdr.Size > bundleMaxDBFileBytes {
				writeError(w, http.StatusBadRequest, "db-checkpoint.sql.gz exceeds 100 MiB limit")
				return
			}
			if dbTmpPath != "" {
				_ = os.Remove(dbTmpPath)
				dbTmpPath = ""
			}
			tmpFile, err := os.CreateTemp("", "sld-bundle-db-*.sql.gz")
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			dbTmpPath = tmpFile.Name()
			n, copyErr := io.Copy(tmpFile, io.LimitReader(tr, bundleMaxDBFileBytes+1))
			closeErr := tmpFile.Close()
			if copyErr != nil || closeErr != nil {
				writeError(w, http.StatusBadRequest, "could not extract db-checkpoint.sql.gz")
				return
			}
			if n > bundleMaxDBFileBytes {
				writeError(w, http.StatusBadRequest, "db-checkpoint.sql.gz exceeds 100 MiB limit")
				return
			}
			// Verify gzip magic header (0x1f 0x8b).
			magic := make([]byte, 2)
			if f, err := os.Open(dbTmpPath); err == nil {
				_, _ = io.ReadFull(f, magic)
				_ = f.Close()
			}
			if len(magic) < 2 || magic[0] != 0x1f || magic[1] != 0x8b {
				writeError(w, http.StatusBadRequest, "db-checkpoint.sql.gz is not a valid gzip file")
				return
			}
			dbDumpSize = n
		default:
			// Ignore unknown entries safely.
		}
	}

	if manifest == nil && len(configBytes) == 0 && len(envExampleBytes) == 0 && len(savedReqs) == 0 && len(schedules) == 0 && dbTmpPath == "" {
		writeError(w, http.StatusBadRequest, "archive does not appear to be an SLD project bundle")
		return
	}

	if dbTmpPath != "" && dbMeta == nil {
		dbMeta = &Checkpoint{
			Engine:   "mysql",
			Database: "database",
			Size:     dbDumpSize,
		}
	}

	res := BundleImportResult{
		Preview:           dryRun,
		Manifest:          manifest,
		ConfigPresent:     len(configBytes) > 0,
		EnvExamplePresent: len(envExampleBytes) > 0,
		SavedReqCount:     len(savedReqs),
		ScheduleCount:     len(schedules),
		DBCheckpoint:      dbMeta,
		Summary:           []string{},
	}

	if dryRun {
		if len(configBytes) > 0 {
			res.Summary = append(res.Summary, "Contains .sld/config.yaml")
		}
		if len(envExampleBytes) > 0 {
			res.Summary = append(res.Summary, "Contains sanitized .env.example")
		}
		if len(savedReqs) > 0 {
			res.Summary = append(res.Summary, fmt.Sprintf("Contains %d API Lab saved request(s)", len(savedReqs)))
		}
		if len(schedules) > 0 {
			res.Summary = append(res.Summary, fmt.Sprintf("Contains %d scheduled job(s) (imported paused)", len(schedules)))
		}
		if dbTmpPath != "" {
			dbLabel := "database dump"
			if dbMeta != nil && dbMeta.Database != "" {
				dbLabel = fmt.Sprintf("%s (%s)", dbMeta.Database, dbMeta.Engine)
			}
			res.Summary = append(res.Summary, "Contains DB checkpoint: "+dbLabel)
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	// Apply selected items
	if restoreConfig && len(configBytes) > 0 {
		if _, err := config.LoadFromBytes(configBytes, filepath.Base(p.Root)); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "bundle config.yaml is invalid: "+err.Error())
			return
		}
		cfgPath := filepath.Join(p.Root, ".sld", "config.yaml")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.writeProjectFile(r.Context(), p.Root, cfgPath, configBytes); err != nil {
			writeError(w, http.StatusInternalServerError, "could not write .sld/config.yaml: "+err.Error())
			return
		}
		res.Summary = append(res.Summary, "Restored .sld/config.yaml")
	}

	if restoreEnvExample && len(envExampleBytes) > 0 {
		exPath := filepath.Join(p.Root, ".env.example")
		if err := s.writeProjectFile(r.Context(), p.Root, exPath, envExampleBytes); err != nil {
			writeError(w, http.StatusInternalServerError, "could not write .env.example: "+err.Error())
			return
		}
		res.Summary = append(res.Summary, "Wrote sanitized .env.example (live .env untouched)")
	}

	if restoreRequests && len(savedReqs) > 0 && s.savedReqs != nil {
		existing := s.savedReqs.list("")
		dupKey := func(req SavedRequest) string {
			return strings.ToLower(strings.TrimSpace(req.Name)) + "|" +
				strings.ToLower(strings.TrimSpace(req.Method)) + "|" +
				hostOnly(req.Host) + "|" + strings.TrimSpace(req.URI)
		}
		seen := map[string]bool{}
		for _, e := range existing {
			seen[dupKey(e)] = true
		}
		added := 0
		skipped := 0
		for _, req := range savedReqs {
			req.ID = ""
			req.Project = p.Name
			if req.Sign != nil {
				req.Sign.Secret = ""
			}
			k := dupKey(req)
			if seen[k] {
				skipped++
				continue
			}
			if _, err := s.savedReqs.upsert(req); err == nil {
				seen[k] = true
				added++
			}
		}
		msg := fmt.Sprintf("Imported %d API Lab request(s)", added)
		if skipped > 0 {
			msg += fmt.Sprintf(" (%d duplicate skipped)", skipped)
		}
		res.Summary = append(res.Summary, msg)
	}

	if restoreSchedules && len(schedules) > 0 && s.schedules != nil {
		now := time.Now()
		existing := s.schedules.list(now)
		dupKey := func(sc Schedule) string {
			return strings.ToLower(strings.TrimSpace(sc.Name)) + "|" +
				sc.Kind + "|" + strings.TrimSpace(sc.Cron) + "|" + sc.ProjectID
		}
		seen := map[string]bool{}
		for _, e := range existing {
			seen[dupKey(e)] = true
		}
		added := 0
		skipped := 0
		for _, sc := range schedules {
			if strings.TrimSpace(sc.Name) == "" {
				skipped++
				continue
			}
			if sc.Kind != "db_checkpoint" && sc.Kind != "project_task" {
				skipped++
				continue
			}
			if _, err := parseCron(sc.Cron); err != nil {
				skipped++
				continue
			}
			sc.ID = ""
			sc.ProjectID = id
			sc.Enabled = false // always paused on import for safety
			sc.PruneOptions = nil
			sc.LastRunAt = time.Time{}
			sc.LastStatus = ""
			sc.LastError = ""
			sc.LastSummary = ""
			k := dupKey(sc)
			if seen[k] {
				skipped++
				continue
			}
			if _, err := s.schedules.upsert(sc, now); err == nil {
				seen[k] = true
				added++
			}
		}
		msg := fmt.Sprintf("Imported %d schedule(s) (paused by default)", added)
		if skipped > 0 {
			msg += fmt.Sprintf(" (%d skipped)", skipped)
		}
		res.Summary = append(res.Summary, msg)
	}

	if restoreDB && dbTmpPath != "" {
		cpID, err := s.storeImportedCheckpoint(id, dbMeta, dbTmpPath, manifest)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not store DB checkpoint: "+err.Error())
			return
		}
		res.ImportedCPID = cpID
		res.Summary = append(res.Summary, fmt.Sprintf("Saved DB checkpoint %s (restore it from the Database tab)", cpID))
	}

	if len(res.Summary) == 0 {
		res.Summary = append(res.Summary, "No items selected to restore")
	}

	writeJSON(w, http.StatusOK, res)
}

func (s *Server) storeImportedCheckpoint(projectID string, meta *Checkpoint, tmpDumpPath string, manifest *BundleManifest) (string, error) {
	dir := s.checkpointDir(projectID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	cpID := now.Format("20060102-150405") + "-" + hex.EncodeToString(suffix)
	destDump := filepath.Join(dir, cpID+".sql.gz")

	src, err := os.Open(tmpDumpPath)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.OpenFile(destDump, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	written, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(destDump)
		if copyErr != nil {
			return "", copyErr
		}
		return "", closeErr
	}

	cp := Checkpoint{
		ID:        cpID,
		Engine:    "mysql",
		Database:  "database",
		CreatedAt: now,
		Size:      written,
	}
	if meta != nil {
		if meta.Container != "" {
			cp.Container = meta.Container
		}
		if meta.Engine != "" {
			cp.Engine = meta.Engine
		}
		if meta.Database != "" {
			cp.Database = meta.Database
		}
	}
	srcName := "bundle"
	if manifest != nil && manifest.ProjectName != "" {
		srcName = manifest.ProjectName
	}
	cp.Label = fmt.Sprintf("Imported from %s bundle", srcName)

	encoded, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		_ = os.Remove(destDump)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, cpID+".json"), encoded, 0o600); err != nil {
		_ = os.Remove(destDump)
		return "", err
	}
	s.pruneCheckpoints(projectID)
	return cpID, nil
}
