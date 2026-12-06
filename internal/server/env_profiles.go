package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

const maxEnvProfilesPerProject = 20

var envProfileIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// EnvProfile is a named snapshot of a project's .env stored in SLD's data dir
// (outside the project's Git working tree) for safe one-click environment switching.
type EnvProfile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	VarCount    int       `json:"var_count"`
	UpdatedAt   time.Time `json:"updated_at"`
	Active      bool      `json:"active,omitempty"`
	Content     string    `json:"-"` // persisted on disk, omitted from list responses
}

type envProfileDisk struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Content     string    `json:"content"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// EnvCompareRow is one key in a side-by-side diff between two env sources.
type EnvCompareRow struct {
	Key      string `json:"key"`
	Status   string `json:"status"` // "same" | "changed" | "only_a" | "only_b"
	ValueA   string `json:"value_a,omitempty"`
	ValueB   string `json:"value_b,omitempty"`
	IsSecret bool   `json:"is_secret,omitempty"`
}

func (s *Server) registerEnvProfiles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/env/profiles", s.handleListEnvProfiles)
	mux.HandleFunc("POST /api/v2/projects/{id}/env/profiles", s.handleSaveEnvProfile)
	mux.HandleFunc("POST /api/v2/projects/{id}/env/profiles/{profile}/apply", s.handleApplyEnvProfile)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/env/profiles/{profile}", s.handleDeleteEnvProfile)
	mux.HandleFunc("GET /api/v2/projects/{id}/env/compare", s.handleCompareEnv)
}

func (s *Server) envProfilesDir(projectID string) string {
	return filepath.Join(s.opts.Env.DataDir(), "env-profiles", projectID)
}

func normalizeEnvHash(raw []byte) [32]byte {
	s := strings.ReplaceAll(strings.TrimSpace(string(raw)), "\r\n", "\n")
	return sha256.Sum256([]byte(s))
}

func (s *Server) loadEnvProfiles(projectID string, activeEnvRaw []byte, hasActiveEnv bool) []EnvProfile {
	dir := s.envProfilesDir(projectID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []EnvProfile{}
	}
	var activeHash [32]byte
	if hasActiveEnv {
		activeHash = normalizeEnvHash(activeEnvRaw)
	}
	out := make([]EnvProfile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var disk envProfileDisk
		if json.Unmarshal(raw, &disk) != nil || disk.ID == "" {
			continue
		}
		vars := parseEnv([]byte(disk.Content))
		active := hasActiveEnv && normalizeEnvHash([]byte(disk.Content)) == activeHash
		out = append(out, EnvProfile{
			ID:          disk.ID,
			Name:        disk.Name,
			Description: disk.Description,
			VarCount:    len(vars),
			UpdatedAt:   disk.UpdatedAt,
			Active:      active,
			Content:     disk.Content,
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (s *Server) loadEnvProfileByID(projectID, profileID string) (envProfileDisk, error) {
	if !envProfileIDRe.MatchString(profileID) {
		return envProfileDisk{}, errors.New("invalid profile id")
	}
	raw, err := os.ReadFile(filepath.Join(s.envProfilesDir(projectID), profileID+".json"))
	if err != nil {
		return envProfileDisk{}, err
	}
	var disk envProfileDisk
	if err := json.Unmarshal(raw, &disk); err != nil {
		return envProfileDisk{}, err
	}
	return disk, nil
}

func (s *Server) handleListEnvProfiles(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	_, envRaw, hasEnv, _ := readProjectEnvVars(root, ".env")
	profiles := s.loadEnvProfiles(r.PathValue("id"), envRaw, hasEnv)
	writeJSON(w, http.StatusOK, map[string]any{"profiles": profiles})
}

func (s *Server) handleSaveEnvProfile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		SourceFile  string `json:"source_file"` // optional, defaults to ".env"
		Content     string `json:"content"`     // optional override
	}
	if err := decodeBody(r, maxEditableFile, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		writeError(w, http.StatusBadRequest, "profile name is required (max 64 chars)")
		return
	}
	slug := project.Slugify(name)
	if len(slug) > 48 {
		slug = strings.TrimRight(slug[:48], "-")
	}
	if !envProfileIDRe.MatchString(slug) {
		writeError(w, http.StatusBadRequest, "invalid profile name")
		return
	}

	content := req.Content
	if content == "" {
		src := strings.TrimSpace(req.SourceFile)
		if src == "" {
			src = ".env"
		}
		if !slices.Contains(envFileNames, src) {
			writeError(w, http.StatusBadRequest, "unsupported source env file: "+src)
			return
		}
		_, raw, exists, err := readProjectEnvVars(root, src)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !exists {
			writeError(w, http.StatusNotFound, src+" does not exist in this project")
			return
		}
		content = string(raw)
	}

	existing := s.loadEnvProfiles(id, nil, false)
	isUpdate := false
	for _, p := range existing {
		if p.ID == slug {
			isUpdate = true
			break
		}
	}
	if !isUpdate && len(existing) >= maxEnvProfilesPerProject {
		writeError(w, http.StatusConflict, fmt.Sprintf("maximum of %d env profiles reached", maxEnvProfilesPerProject))
		return
	}

	dir := s.envProfilesDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC()
	disk := envProfileDisk{
		ID:          slug,
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Content:     content,
		UpdatedAt:   now,
	}
	encoded, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmp := filepath.Join(dir, slug+".json.tmp")
	final := filepath.Join(dir, slug+".json")
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmp, final); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, liveEnvRaw, hasLiveEnv, _ := readProjectEnvVars(root, ".env")
	isActive := hasLiveEnv && normalizeEnvHash([]byte(content)) == normalizeEnvHash(liveEnvRaw)
	writeJSON(w, http.StatusOK, EnvProfile{
		ID:          slug,
		Name:        name,
		Description: disk.Description,
		VarCount:    len(parseEnv([]byte(content))),
		UpdatedAt:   now,
		Active:      isActive,
	})
}

func (s *Server) handleApplyEnvProfile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	profileID := r.PathValue("profile")
	disk, err := s.loadEnvProfileByID(id, profileID)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "env profile not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Always back up the current .env before switching profiles.
	_, currentRaw, hasEnv, err := readProjectEnvVars(root, ".env")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hasEnv && len(currentRaw) > 0 {
		if err := s.backupEnv(id, ".env", currentRaw); err != nil {
			writeError(w, http.StatusInternalServerError, "backup failed: "+err.Error())
			return
		}
	}
	envPath, err := resolveInProject(root, ".env", false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.writeProjectFile(r.Context(), root, envPath, []byte(disk.Content)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"applied":   disk.ID,
		"name":      disk.Name,
		"var_count": len(parseEnv([]byte(disk.Content))),
	})
}

func (s *Server) handleDeleteEnvProfile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.projectRoot(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	profileID := r.PathValue("profile")
	if !envProfileIDRe.MatchString(profileID) {
		writeError(w, http.StatusBadRequest, "invalid profile id")
		return
	}
	path := filepath.Join(s.envProfilesDir(id), profileID+".json")
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "env profile not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": profileID})
}

func maskDiffValue(key, val string) (string, bool) {
	if val == "" {
		return "", secretEnvKeyRe.MatchString(key)
	}
	if secretEnvKeyRe.MatchString(key) {
		return fmt.Sprintf("•••••••• (%d chars)", len(val)), true
	}
	redacted := sanitizeEnvValue(key, val)
	if redacted != val {
		return redacted, true
	}
	return val, false
}

func (s *Server) readEnvSource(projectID, root, ref string) ([]envVar, string, error) {
	if strings.HasPrefix(ref, "profile:") {
		pid := strings.TrimPrefix(ref, "profile:")
		disk, err := s.loadEnvProfileByID(projectID, pid)
		if err != nil {
			return nil, "", fmt.Errorf("profile %q not found", pid)
		}
		return parseEnv([]byte(disk.Content)), "Profile: " + disk.Name, nil
	}
	if !slices.Contains(envFileNames, ref) {
		return nil, "", fmt.Errorf("unsupported env source %q", ref)
	}
	vars, _, exists, err := readProjectEnvVars(root, ref)
	if err != nil {
		return nil, "", err
	}
	if !exists {
		return []envVar{}, ref + " (missing)", nil
	}
	return vars, ref, nil
}

func (s *Server) handleCompareEnv(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	refA := strings.TrimSpace(r.URL.Query().Get("a"))
	refB := strings.TrimSpace(r.URL.Query().Get("b"))
	if refA == "" {
		refA = ".env"
	}
	if refB == "" {
		refB = ".env.example"
	}
	varsA, labelA, err := s.readEnvSource(id, root, refA)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	varsB, labelB, err := s.readEnvSource(id, root, refB)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	mapA := map[string]string{}
	mapB := map[string]string{}
	allKeys := map[string]bool{}
	for _, v := range varsA {
		mapA[v.Key] = v.Value
		allKeys[v.Key] = true
	}
	for _, v := range varsB {
		mapB[v.Key] = v.Value
		allKeys[v.Key] = true
	}
	keys := make([]string, 0, len(allKeys))
	for k := range allKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	rows := make([]EnvCompareRow, 0, len(keys))
	counts := map[string]int{"same": 0, "changed": 0, "only_a": 0, "only_b": 0}
	for _, k := range keys {
		va, inA := mapA[k]
		vb, inB := mapB[k]
		ma, secA := maskDiffValue(k, va)
		mb, secB := maskDiffValue(k, vb)
		row := EnvCompareRow{Key: k, IsSecret: secA || secB}
		switch {
		case inA && !inB:
			row.Status = "only_a"
			row.ValueA = ma
		case !inA && inB:
			row.Status = "only_b"
			row.ValueB = mb
		case va != vb:
			row.Status = "changed"
			row.ValueA = ma
			row.ValueB = mb
		default:
			row.Status = "same"
			row.ValueA = ma
			row.ValueB = mb
		}
		counts[row.Status]++
		rows = append(rows, row)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"label_a": labelA,
		"label_b": labelB,
		"counts":  counts,
		"rows":    rows,
	})
}

