package server

// Full-Stack Time-Travel Snapshots: captures and restores a project's complete
// local state (SQL database + Redis keys + MinIO/S3 objects + .env / config.yaml)
// as one named atomic snapshot stored inside SLD's data directory.

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

const (
	maxSnapshotsPerProject = 15
	maxSnapRedisKeys       = 400
	maxSnapStorageObjects  = 100
	maxSnapStorageBytes    = 25 << 20 // 25 MiB cap for inline S3 snapshot capture
	snapshotMetaFile       = "snapshot.json"
)

var snapshotIDRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)

// TimeTravelSnapshot describes one captured full-stack project snapshot.
type TimeTravelSnapshot struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"project_id"`
	Label          string    `json:"label"`
	CreatedAt      time.Time `json:"created_at"`
	SizeBytes      int64     `json:"size_bytes"`
	HasEnv         bool      `json:"has_env"`
	HasConfig      bool      `json:"has_config"`
	HasDB          bool      `json:"has_db"`
	DBContainer    string    `json:"db_container,omitempty"`
	DBEngine       string    `json:"db_engine,omitempty"`
	DBName         string    `json:"db_name,omitempty"`
	HasRedis       bool      `json:"has_redis"`
	RedisContainer string    `json:"redis_container,omitempty"`
	RedisShared    bool      `json:"redis_shared,omitempty"`
	RedisKeys      int       `json:"redis_keys,omitempty"`
	HasStorage     bool      `json:"has_storage"`
	StorageInst    string    `json:"storage_instance,omitempty"`
	StorageBucket  string    `json:"storage_bucket,omitempty"`
	StorageObjects int       `json:"storage_objects,omitempty"`
}

type snapRedisEntry struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	TTL   int64  `json:"ttl"`
	Value any    `json:"value"`
}

type snapStorageManifest struct {
	Instance string               `json:"instance"`
	Bucket   string               `json:"bucket"`
	Objects  []snapStorageObjMeta `json:"objects"`
}

type snapStorageObjMeta struct {
	Key         string `json:"key"`
	Blob        string `json:"blob"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type,omitempty"`
}

const redisSnapshotExportLua = `
local cursor = "0"
local out = {}
for iter = 1, 20 do
  local res = redis.call('SCAN', cursor, 'COUNT', 100)
  cursor = res[1]
  for _, k in ipairs(res[2]) do
    if #out >= 400 then break end
    local t = redis.call('TYPE', k)['ok']
    local ttl = redis.call('TTL', k)
    if t == 'string' then
      table.insert(out, { key = k, type = t, ttl = ttl, value = redis.call('GET', k) })
    elseif t == 'hash' then
      local flat = redis.call('HGETALL', k)
      local map = {}
      for i = 1, #flat, 2 do map[flat[i]] = flat[i+1] end
      table.insert(out, { key = k, type = t, ttl = ttl, value = map })
    elseif t == 'list' then
      table.insert(out, { key = k, type = t, ttl = ttl, value = redis.call('LRANGE', k, 0, -1) })
    elseif t == 'set' then
      table.insert(out, { key = k, type = t, ttl = ttl, value = redis.call('SMEMBERS', k) })
    elseif t == 'zset' then
      local flat = redis.call('ZRANGE', k, 0, -1, 'WITHSCORES')
      local pairs = {}
      for i = 1, #flat, 2 do table.insert(pairs, { member = flat[i], score = flat[i+1] }) end
      table.insert(out, { key = k, type = t, ttl = ttl, value = pairs })
    end
  end
  if cursor == "0" or #out >= 400 then break end
end
if #out == 0 then return '[]' end
return cjson.encode(out)
`

func (s *Server) registerSnapshots(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/snapshots", s.handleListSnapshots)
	mux.HandleFunc("POST /api/v2/projects/{id}/snapshots", s.handleCreateSnapshot)
	mux.HandleFunc("POST /api/v2/projects/{id}/snapshots/{snap}/restore", s.handleRestoreSnapshot)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/snapshots/{snap}", s.handleDeleteSnapshot)
}

func (s *Server) snapshotsDir(projectID string) string {
	return filepath.Join(s.opts.Env.DataDir(), "snapshots", projectID)
}

func newSnapshotID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

func (s *Server) listSnapshots(projectID string) []TimeTravelSnapshot {
	dir := s.snapshotsDir(projectID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []TimeTravelSnapshot{}
	}
	out := make([]TimeTravelSnapshot, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !snapshotIDRe.MatchString(e.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), snapshotMetaFile))
		if err != nil {
			continue
		}
		var snap TimeTravelSnapshot
		if json.Unmarshal(raw, &snap) == nil && snap.ID != "" {
			out = append(out, snap)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func dirSizeBytes(dir string) int64 {
	var sum int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				sum += info.Size()
			}
		}
		return nil
	})
	return sum
}

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": id,
		"snapshots":  s.listSnapshots(id),
	})
}

func (s *Server) handleCreateSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Label          string `json:"label"`
		IncludeDB      *bool  `json:"include_db"`
		IncludeRedis   *bool  `json:"include_redis"`
		IncludeStorage *bool  `json:"include_storage"`
		IncludeEnv     *bool  `json:"include_env"`
	}
	if err := decodeBody(r, 8192, &req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	boolVal := func(ptr *bool, def bool) bool {
		if ptr == nil {
			return def
		}
		return *ptr
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "Snapshot " + time.Now().Local().Format("Jan 2 15:04")
	}
	if len(label) > 80 {
		label = label[:80]
	}
	incDB := boolVal(req.IncludeDB, true)
	incRedis := boolVal(req.IncludeRedis, true)
	incStorage := boolVal(req.IncludeStorage, true)
	incEnv := boolVal(req.IncludeEnv, true)

	snapID := newSnapshotID()
	baseDir := s.snapshotsDir(id)
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpDir := filepath.Join(baseDir, ".tmp-"+snapID)
	finalDir := filepath.Join(baseDir, snapID)
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	snap := TimeTravelSnapshot{
		ID:        snapID,
		ProjectID: id,
		Label:     label,
		CreatedAt: time.Now().UTC(),
	}

	// 1. Capture .env & .sld/config.yaml
	if incEnv {
		envSrc := filepath.Join(p.Root, ".env")
		if fi, err := os.Lstat(envSrc); err == nil && !fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
			if raw, err := os.ReadFile(envSrc); err == nil {
				if os.WriteFile(filepath.Join(tmpDir, "dot.env"), raw, 0o600) == nil {
					snap.HasEnv = true
				}
			}
		}
		cfgSrc := filepath.Join(p.Root, ".sld", "config.yaml")
		if fi, err := os.Lstat(cfgSrc); err == nil && !fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
			if raw, err := os.ReadFile(cfgSrc); err == nil {
				if os.WriteFile(filepath.Join(tmpDir, "config.yaml"), raw, 0o644) == nil {
					snap.HasConfig = true
				}
			}
		}
	}

	// 2. Capture project DB (if running)
	if incDB {
		servers, envDB := s.projectDBServers(r.Context(), p.Root)
		for _, srv := range servers {
			if srv.State != "running" {
				continue
			}
			dbName := envDB
			if dbName == "" {
				dbName = srv.Main
			}
			if dbName == "" {
				if err := s.loadDatabases(r.Context(), srv, envDB); err == nil && srv.Main != "" {
					dbName = srv.Main
				}
			}
			if dbName == "" {
				continue
			}
			dbOut := filepath.Join(tmpDir, "db.sql.gz")
			if err := s.dumpDatabaseToFile(r.Context(), srv, dbName, dbOut); err != nil {
				writeError(w, http.StatusBadGateway, "database snapshot failed: "+err.Error())
				return
			}
			snap.HasDB = true
			snap.DBContainer = srv.Container
			snap.DBEngine = srv.Engine
			snap.DBName = dbName
			break
		}
	}

	// 3. Capture project Redis keys
	if incRedis {
		if rInst := s.projectSnapshotRedis(r.Context(), p.Root, id); rInst != nil {
			raw, err := s.redisExec(r.Context(), rInst.ID, 0, "EVAL", redisSnapshotExportLua, "0")
			if err == nil {
				var entries []snapRedisEntry
				if json.Unmarshal([]byte(strings.TrimSpace(raw)), &entries) == nil {
					encoded, _ := json.Marshal(entries)
					if os.WriteFile(filepath.Join(tmpDir, "redis.json"), encoded, 0o600) == nil {
						snap.HasRedis = true
						snap.RedisContainer = rInst.ID
						snap.RedisShared = rInst.Shared
						snap.RedisKeys = len(entries)
					}
				}
			}
		}
	}

	// 4. Capture MinIO / S3 project bucket objects
	if incStorage {
		if s3Snap, err := s.captureSnapshotStorage(r.Context(), p.Root, p.Name, tmpDir); err == nil && s3Snap != nil {
			snap.HasStorage = true
			snap.StorageInst = s3Snap.Instance
			snap.StorageBucket = s3Snap.Bucket
			snap.StorageObjects = len(s3Snap.Objects)
		}
	}

	if !snap.HasEnv && !snap.HasConfig && !snap.HasDB && !snap.HasRedis && !snap.HasStorage {
		writeError(w, http.StatusConflict, "nothing to snapshot — project has no .env, .sld/config.yaml, running DB, Redis, or MinIO bucket")
		return
	}

	snap.SizeBytes = dirSizeBytes(tmpDir)
	metaBytes, _ := json.MarshalIndent(snap, "", "  ")
	if err := os.WriteFile(filepath.Join(tmpDir, snapshotMetaFile), metaBytes, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cleanupTmp = false
	s.pruneOldSnapshots(id)
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) pruneOldSnapshots(projectID string) {
	all := s.listSnapshots(projectID)
	if len(all) <= maxSnapshotsPerProject {
		return
	}
	dir := s.snapshotsDir(projectID)
	for _, old := range all[maxSnapshotsPerProject:] {
		_ = os.RemoveAll(filepath.Join(dir, old.ID))
	}
}

func (s *Server) dumpDatabaseToFile(ctx context.Context, srv *DBServer, dbName, dest string) error {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	var args []string
	if srv.Engine == "postgres" {
		args = []string{"--clean", "--if-exists", "--no-owner", "--no-acl", dbName}
	} else {
		args = []string{"--single-transaction", "--routines", "--triggers", "--events", dbName}
	}
	dctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	runErr := s.dbRun(dctx, srv, "dump", args, nil, gz)
	closeGz := gz.Close()
	closeF := f.Close()
	if runErr != nil {
		_ = os.Remove(dest)
		return runErr
	}
	if closeGz != nil {
		_ = os.Remove(dest)
		return closeGz
	}
	return closeF
}

func (s *Server) projectSnapshotRedis(ctx context.Context, root, projID string) *redisInstance {
	if s.opts.Engine != nil {
		if all, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
			for _, c := range all {
				if c.State == "running" && c.Labels[docker.LabelProject] == projID && (c.Service == docker.ServiceRedis || isRedisImage(c.Image)) {
					return &redisInstance{
						ID:      c.Name,
						Label:   c.Name,
						Project: projID,
						State:   c.State,
						Shared:  false,
					}
				}
			}
		}
	}
	instances := s.listRedisInstances(ctx)
	_, envRaw, _, _ := readProjectEnvVars(root, ".env")
	cfgRaw, _ := os.ReadFile(filepath.Join(root, ".sld", "config.yaml"))
	joined := strings.ToLower(string(envRaw) + "\n" + string(cfgRaw))
	if strings.Contains(joined, "redis") {
		for i := range instances {
			if instances[i].State == "running" && instances[i].Shared {
				return &instances[i]
			}
		}
	}
	return nil
}

func (s *Server) detectProjectBucket(root, projName string) string {
	vars, _, _, _ := readProjectEnvVars(root, ".env")
	for _, v := range vars {
		if v.Key == "AWS_BUCKET" && strings.TrimSpace(v.Value) != "" {
			return strings.TrimSpace(v.Value)
		}
	}
	slug := project.Slugify(projName)
	if len(slug) >= 3 {
		return slug
	}
	return ""
}

func (s *Server) captureSnapshotStorage(ctx context.Context, root, projName, tmpDir string) (*snapStorageManifest, error) {
	bucket := s.detectProjectBucket(root, projName)
	if bucket == "" || !s3BucketNameRe.MatchString(bucket) {
		return nil, nil
	}
	instances, err := s.discoverS3Instances(ctx)
	if err != nil || len(instances) == 0 {
		return nil, nil
	}
	var inst *S3Instance
	for i := range instances {
		if instances[i].State == "running" {
			inst = &instances[i]
			break
		}
	}
	if inst == nil {
		return nil, nil
	}

	// List objects in the project bucket.
	q := url.Values{"list-type": {"2"}, "max-keys": {strconv.Itoa(maxSnapStorageObjects)}}
	resp, err := s.doS3(ctx, inst, http.MethodGet, "/"+bucket, q, nil, "")
	if err != nil || resp.StatusCode >= 300 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, nil
	}
	listRaw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()

	var parsed struct {
		Contents []struct {
			Key  string `xml:"Key"`
			Size int64  `xml:"Size"`
		} `xml:"Contents"`
	}
	if xml.Unmarshal(listRaw, &parsed) != nil || len(parsed.Contents) == 0 {
		return nil, nil
	}

	stDir := filepath.Join(tmpDir, "storage")
	if err := os.MkdirAll(stDir, 0o700); err != nil {
		return nil, err
	}
	man := &snapStorageManifest{
		Instance: inst.ID,
		Bucket:   bucket,
		Objects:  make([]snapStorageObjMeta, 0, len(parsed.Contents)),
	}
	var totalBytes int64
	for i, obj := range parsed.Contents {
		if strings.HasSuffix(obj.Key, "/") || obj.Size > maxSnapStorageBytes || totalBytes+obj.Size > maxSnapStorageBytes {
			continue
		}
		objResp, err := s.doS3(ctx, inst, http.MethodGet, "/"+bucket+"/"+strings.TrimLeft(obj.Key, "/"), nil, nil, "")
		if err != nil || objResp.StatusCode >= 300 {
			if objResp != nil {
				_ = objResp.Body.Close()
			}
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(objResp.Body, maxSnapStorageBytes-totalBytes+1))
		ct := objResp.Header.Get("Content-Type")
		_ = objResp.Body.Close()
		if int64(len(data))+totalBytes > maxSnapStorageBytes {
			continue
		}
		blobName := fmt.Sprintf("%d.bin", i)
		if os.WriteFile(filepath.Join(stDir, blobName), data, 0o600) == nil {
			totalBytes += int64(len(data))
			man.Objects = append(man.Objects, snapStorageObjMeta{
				Key:         obj.Key,
				Blob:        blobName,
				Size:        int64(len(data)),
				ContentType: ct,
			})
		}
	}
	rawMan, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(stDir, "objects.json"), rawMan, 0o600); err != nil {
		return nil, err
	}
	return man, nil
}

func (s *Server) handleRestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snapID := r.PathValue("snap")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !snapshotIDRe.MatchString(snapID) {
		writeError(w, http.StatusBadRequest, "invalid snapshot id")
		return
	}
	snapDir := filepath.Join(s.snapshotsDir(id), snapID)
	if !within(s.snapshotsDir(id), snapDir) {
		writeError(w, http.StatusBadRequest, "invalid snapshot path")
		return
	}
	rawMeta, err := os.ReadFile(filepath.Join(snapDir, snapshotMetaFile))
	if err != nil {
		writeError(w, http.StatusNotFound, "snapshot not found")
		return
	}
	var snap TimeTravelSnapshot
	if err := json.Unmarshal(rawMeta, &snap); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var req struct {
		RestoreDB      *bool `json:"restore_db"`
		RestoreRedis   *bool `json:"restore_redis"`
		RestoreStorage *bool `json:"restore_storage"`
		RestoreEnv     *bool `json:"restore_env"`
	}
	_ = decodeBody(r, 4096, &req)
	opt := func(b *bool, def bool) bool {
		if b == nil {
			return def
		}
		return *b
	}

	restored := []string{}
	warnings := []string{}

	// 1. Restore .env & config.yaml
	if opt(req.RestoreEnv, true) {
		if snap.HasEnv {
			envDest := filepath.Join(p.Root, ".env")
			if fi, err := os.Lstat(envDest); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				writeError(w, http.StatusConflict, "refusing to overwrite symlinked .env")
				return
			}
			if raw, err := os.ReadFile(filepath.Join(snapDir, "dot.env")); err == nil {
				if err := os.WriteFile(envDest, raw, 0o600); err != nil {
					writeError(w, http.StatusInternalServerError, err.Error())
					return
				}
				restored = append(restored, ".env restored")
			}
		}
		if snap.HasConfig {
			cfgDest := filepath.Join(p.Root, ".sld", "config.yaml")
			if fi, err := os.Lstat(cfgDest); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				writeError(w, http.StatusConflict, "refusing to overwrite symlinked config.yaml")
				return
			}
			if raw, err := os.ReadFile(filepath.Join(snapDir, "config.yaml")); err == nil {
				if err := s.writeProjectFile(r.Context(), p.Root, cfgDest, raw); err != nil {
					writeError(w, http.StatusInternalServerError, err.Error())
					return
				}
				s.invalidateScan()
				restored = append(restored, ".sld/config.yaml restored")
			}
		}
	}

	// 2. Restore SQL Database
	if opt(req.RestoreDB, true) && snap.HasDB {
		dbFile := filepath.Join(snapDir, "db.sql.gz")
		srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, snap.DBContainer+":"+snap.DBName)
		if err != nil {
			writeError(w, http.StatusConflict, "database restore unavailable: "+err.Error())
			return
		}
		// Ensure DB exists and take a safety checkpoint first if possible.
		if exists, _ := s.dbExists(r.Context(), srv, dbName); exists {
			_, _ = s.takeCheckpoint(r.Context(), io.Discard, id, srv, dbName, "before snapshot "+snapID, true)
			if err := s.dropDatabase(r.Context(), srv, dbName); err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		if err := s.createDatabase(r.Context(), srv, dbName, ""); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if err := s.loadCheckpoint(r.Context(), srv, dbFile, dbName); err != nil {
			writeError(w, http.StatusBadGateway, "failed loading database snapshot: "+err.Error())
			return
		}
		restored = append(restored, fmt.Sprintf("Database %s (%s) restored", dbName, srv.Engine))
	}

	// 3. Restore Redis Keys
	if opt(req.RestoreRedis, true) && snap.HasRedis {
		if raw, err := os.ReadFile(filepath.Join(snapDir, "redis.json")); err == nil {
			var entries []snapRedisEntry
			if json.Unmarshal(raw, &entries) == nil {
				if rInst := s.projectSnapshotRedis(r.Context(), p.Root, id); rInst != nil {
					if !rInst.Shared {
						_, _ = s.redisExec(r.Context(), rInst.ID, 0, "FLUSHDB")
					}
					count := s.restoreRedisEntries(r.Context(), rInst.ID, entries)
					restored = append(restored, fmt.Sprintf("Redis (%s): %d key(s) restored", rInst.ID, count))
				} else {
					warnings = append(warnings, "Redis snapshot skipped: no running Redis container for project")
				}
			}
		}
	}

	// 4. Restore MinIO Storage Objects
	if opt(req.RestoreStorage, true) && snap.HasStorage {
		stDir := filepath.Join(snapDir, "storage")
		if raw, err := os.ReadFile(filepath.Join(stDir, "objects.json")); err == nil {
			var man snapStorageManifest
			if json.Unmarshal(raw, &man) == nil && man.Bucket != "" {
				if inst, err := s.resolveS3Instance(r.Context(), man.Instance); err == nil {
					// Ensure bucket exists.
					if putResp, err := s.doS3(r.Context(), inst, http.MethodPut, "/"+man.Bucket, nil, nil, ""); err == nil {
						_ = putResp.Body.Close()
					}
					count := 0
					for _, obj := range man.Objects {
						blobBase := filepath.Base(obj.Blob)
						blobPath := filepath.Join(stDir, blobBase)
						if blobBase == "" || blobBase == "." || blobBase == ".." || !within(stDir, blobPath) {
							continue
						}
						data, err := os.ReadFile(blobPath)
						if err != nil {
							continue
						}
						ct := obj.ContentType
						if ct == "" {
							ct = "application/octet-stream"
						}
						upResp, err := s.doS3(r.Context(), inst, http.MethodPut, "/"+man.Bucket+"/"+strings.TrimLeft(obj.Key, "/"), nil, data, ct)
						if err == nil {
							_ = upResp.Body.Close()
							if upResp.StatusCode < 300 {
								count++
							}
						}
					}
					restored = append(restored, fmt.Sprintf("Storage bucket %s: %d object(s) restored", man.Bucket, count))
				} else {
					warnings = append(warnings, "Storage snapshot skipped: MinIO/S3 instance unavailable ("+err.Error()+")")
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"snapshot": snapID,
		"restored": restored,
		"warnings": warnings,
	})
}

func (s *Server) restoreRedisEntries(ctx context.Context, containerName string, entries []snapRedisEntry) int {
	restored := 0
	for _, e := range entries {
		if e.Key == "" {
			continue
		}
		_, _ = s.redisExec(ctx, containerName, 0, "DEL", e.Key)
		ok := false
		switch e.Type {
		case "string":
			if str, isStr := e.Value.(string); isStr {
				if _, err := s.redisExec(ctx, containerName, 0, "SET", e.Key, str); err == nil {
					ok = true
				}
			}
		case "hash":
			if m, isMap := e.Value.(map[string]any); isMap && len(m) > 0 {
				args := []string{"HSET", e.Key}
				for k, v := range m {
					args = append(args, k, fmt.Sprint(v))
				}
				if _, err := s.redisExec(ctx, containerName, 0, args...); err == nil {
					ok = true
				}
			}
		case "list":
			if arr, isArr := e.Value.([]any); isArr && len(arr) > 0 {
				args := []string{"RPUSH", e.Key}
				for _, item := range arr {
					args = append(args, fmt.Sprint(item))
				}
				if _, err := s.redisExec(ctx, containerName, 0, args...); err == nil {
					ok = true
				}
			}
		case "set":
			if arr, isArr := e.Value.([]any); isArr && len(arr) > 0 {
				args := []string{"SADD", e.Key}
				for _, item := range arr {
					args = append(args, fmt.Sprint(item))
				}
				if _, err := s.redisExec(ctx, containerName, 0, args...); err == nil {
					ok = true
				}
			}
		case "zset":
			if arr, isArr := e.Value.([]any); isArr && len(arr) > 0 {
				args := []string{"ZADD", e.Key}
				for _, item := range arr {
					if mp, isMap := item.(map[string]any); isMap {
						args = append(args, fmt.Sprint(mp["score"]), fmt.Sprint(mp["member"]))
					}
				}
				if len(args) > 2 {
					if _, err := s.redisExec(ctx, containerName, 0, args...); err == nil {
						ok = true
					}
				}
			}
		}
		if ok {
			if e.TTL > 0 {
				_, _ = s.redisExec(ctx, containerName, 0, "EXPIRE", e.Key, strconv.FormatInt(e.TTL, 10))
			}
			restored++
		}
	}
	return restored
}

func (s *Server) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snapID := r.PathValue("snap")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !snapshotIDRe.MatchString(snapID) {
		writeError(w, http.StatusBadRequest, "invalid snapshot id")
		return
	}
	target := filepath.Join(s.snapshotsDir(id), snapID)
	if !within(s.snapshotsDir(id), target) {
		writeError(w, http.StatusBadRequest, "invalid snapshot path")
		return
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "snapshot not found")
		return
	}
	if err := os.RemoveAll(target); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": snapID})
}

