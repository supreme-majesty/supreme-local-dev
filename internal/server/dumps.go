package server

// Live Dump & Drop-In Spatie Ray Protocol Inspector: a lightweight, memory-only
// debugging stream supporting both SLD's simple JSON dump envelope AND native
// Spatie Ray protocol payloads (including colors, labels, measure timers,
// clear_all, new_screen, and interactive ray()->pause() execution locks).

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxDumps        = 300
	maxDumpBodySize = 512 << 10 // 512 KiB per dump
	dumpKeyFile     = "dump-key"
)

type rayLock struct {
	Hash          string    `json:"hash"`
	Label         string    `json:"label,omitempty"`
	Active        bool      `json:"active"`
	StopExecution bool      `json:"stop_execution"`
	CreatedAt     time.Time `json:"created_at"`
}

type dumpEntry struct {
	ID          string          `json:"id"`
	UUID        string          `json:"uuid,omitempty"`
	Time        time.Time       `json:"time"`
	Project     string          `json:"project,omitempty"`
	Label       string          `json:"label,omitempty"`
	Color       string          `json:"color,omitempty"`
	PayloadType string          `json:"payload_type,omitempty"`
	LockHash    string          `json:"lock_hash,omitempty"`
	File        string          `json:"file,omitempty"`
	Line        int             `json:"line,omitempty"`
	Payload     json.RawMessage `json:"payload"`
}

type dumpStore struct {
	mu    sync.Mutex
	items []dumpEntry
	locks map[string]*rayLock
	seq   int
	key   string
}

func (ds *dumpStore) ensureLocks() {
	if ds.locks == nil {
		ds.locks = map[string]*rayLock{}
	}
}

func (ds *dumpStore) add(d dumpEntry) dumpEntry {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.seq++
	d.ID = strconv.Itoa(ds.seq)
	if d.Time.IsZero() {
		d.Time = time.Now().UTC()
	}
	ds.items = append(ds.items, d)
	if over := len(ds.items) - maxDumps; over > 0 {
		ds.items = append([]dumpEntry(nil), ds.items[over:]...)
	}
	return d
}

func (ds *dumpStore) updateByUUID(uuid, color, label string) bool {
	if uuid == "" {
		return false
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	updated := false
	for i := len(ds.items) - 1; i >= 0; i-- {
		if ds.items[i].UUID == uuid {
			if color != "" {
				ds.items[i].Color = color
			}
			if label != "" {
				ds.items[i].Label = label
			}
			updated = true
		}
	}
	return updated
}

func (ds *dumpStore) createLock(hash, label string) *rayLock {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.ensureLocks()
	lk := &rayLock{
		Hash:      hash,
		Label:     label,
		Active:    true,
		CreatedAt: time.Now().UTC(),
	}
	ds.locks[hash] = lk
	// Evict stale locks older than 30 minutes to bound memory.
	cutoff := time.Now().UTC().Add(-30 * time.Minute)
	for k, v := range ds.locks {
		if v.CreatedAt.Before(cutoff) {
			delete(ds.locks, k)
		}
	}
	cp := *lk
	return &cp
}

func (ds *dumpStore) getLock(hash string) (rayLock, bool) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.locks == nil {
		return rayLock{}, false
	}
	lk, ok := ds.locks[hash]
	if !ok {
		return rayLock{}, false
	}
	return *lk, true
}

func (ds *dumpStore) releaseLock(hash string, stopExecution bool) bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.locks == nil {
		return false
	}
	lk, ok := ds.locks[hash]
	if !ok {
		return false
	}
	lk.Active = false
	lk.StopExecution = stopExecution
	return true
}

func (ds *dumpStore) activeLocks() []rayLock {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	out := []rayLock{}
	for _, lk := range ds.locks {
		if lk.Active {
			out = append(out, *lk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (ds *dumpStore) list(project string) []dumpEntry {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	out := make([]dumpEntry, 0, len(ds.items))
	for i := len(ds.items) - 1; i >= 0; i-- {
		if project == "" || strings.EqualFold(ds.items[i].Project, project) {
			out = append(out, ds.items[i])
		}
	}
	return out
}

func (ds *dumpStore) clear(project string) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if project == "" {
		ds.items = nil
		for _, lk := range ds.locks {
			lk.Active = false
		}
		return
	}
	kept := ds.items[:0]
	for _, d := range ds.items {
		if !strings.EqualFold(d.Project, project) {
			kept = append(kept, d)
		}
	}
	ds.items = kept
}

func (s *Server) ensureDumpKey() string {
	s.dumps.mu.Lock()
	if s.dumps.key != "" {
		k := s.dumps.key
		s.dumps.mu.Unlock()
		return k
	}
	s.dumps.mu.Unlock()

	p := filepath.Join(s.opts.Env.DataDir(), dumpKeyFile)
	if raw, err := os.ReadFile(p); err == nil {
		if k := strings.TrimSpace(string(raw)); k != "" {
			s.dumps.mu.Lock()
			s.dumps.key = k
			s.dumps.mu.Unlock()
			return k
		}
	}
	k, err := randomString(18)
	if err != nil {
		k = fmt.Sprintf("sld-dump-%d", time.Now().UnixNano())
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(k+"\n"), 0o600)
	s.dumps.mu.Lock()
	s.dumps.key = k
	s.dumps.mu.Unlock()
	return k
}

func (s *Server) registerDumps(mux *http.ServeMux) {
	// Scoped-key ingest endpoint for app containers (no admin token needed).
	mux.HandleFunc("POST /api/dumps", s.handleDumpIngest)
	// Drop-in Spatie Ray protocol endpoints:
	//   - Official spatie/laravel-ray default paths (POST / and GET /locks/{hash})
	//   - Namespaced aliases (POST /api/ray and GET /api/ray/locks/{hash})
	mux.HandleFunc("POST /{$}", s.handleRayIngest)
	mux.HandleFunc("GET /locks/{hash}", s.handleRayLockPoll)
	mux.HandleFunc("POST /api/ray", s.handleRayIngest)
	mux.HandleFunc("GET /api/ray/locks/{hash}", s.handleRayLockPoll)
	// Dashboard API (behind standard admin auth).
	mux.HandleFunc("GET /api/v2/dumps", s.handleListDumps)
	mux.HandleFunc("POST /api/v2/dumps", s.handleCreateDump)
	mux.HandleFunc("DELETE /api/v2/dumps", s.handleClearDumps)
	mux.HandleFunc("POST /api/v2/dumps/locks/{hash}/release", s.handleReleaseRayLock)
}

var allowedDumpColors = map[string]bool{
	"blue": true, "emerald": true, "green": true, "amber": true,
	"yellow": true, "orange": true, "red": true, "purple": true, "gray": true,
}

var allowedDumpEnvelopeKeys = map[string]bool{
	"project": true, "label": true, "color": true, "file": true, "line": true,
	"value": true, "values": true, "payload": true,
}

func normalizeDumpColor(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "orange" {
		return "amber"
	}
	if !allowedDumpColors[c] {
		return ""
	}
	return c
}

type rayEnvelope struct {
	UUID     string `json:"uuid"`
	Payloads []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Origin  struct {
			File       string `json:"file"`
			LineNumber int    `json:"line_number"`
			Hostname   string `json:"hostname"`
		} `json:"origin"`
	} `json:"payloads"`
	Meta map[string]any `json:"meta"`
}

func isRayEnvelope(raw []byte) (rayEnvelope, bool) {
	var env rayEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, false
	}
	if env.UUID == "" || len(env.Payloads) == 0 {
		return env, false
	}
	return env, true
}

func (s *Server) ingestRayEnvelope(env rayEnvelope, defaultProject string) []dumpEntry {
	var created []dumpEntry
	proj := strings.TrimSpace(defaultProject)
	if proj == "" && env.Meta != nil {
		if p, ok := env.Meta["project_name"].(string); ok && strings.TrimSpace(p) != "" {
			proj = strings.TrimSpace(p)
		}
	}

	for _, p := range env.Payloads {
		ptype := strings.ToLower(strings.TrimSpace(p.Type))
		file := strings.TrimSpace(p.Origin.File)
		line := p.Origin.LineNumber
		if proj == "" && p.Origin.Hostname != "" {
			proj = strings.TrimSpace(p.Origin.Hostname)
		}

		var contentObj map[string]json.RawMessage
		_ = json.Unmarshal(p.Content, &contentObj)

		switch ptype {
		case "clear_all":
			s.dumps.clear("")
		case "color":
			var c struct {
				Color string `json:"color"`
			}
			_ = json.Unmarshal(p.Content, &c)
			if col := normalizeDumpColor(c.Color); col != "" {
				s.dumps.updateByUUID(env.UUID, col, "")
			}
		case "label":
			var l struct {
				Label string `json:"label"`
			}
			_ = json.Unmarshal(p.Content, &l)
			if strings.TrimSpace(l.Label) != "" {
				s.dumps.updateByUUID(env.UUID, "", strings.TrimSpace(l.Label))
			}
		case "create_lock":
			var l struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(p.Content, &l)
			hash := strings.TrimSpace(l.Name)
			if hash == "" {
				hash = env.UUID
			}
			s.dumps.createLock(hash, "Paused at "+filepath.Base(file)+":"+strconv.Itoa(line))
			msg, _ := json.Marshal(map[string]any{
				"paused":    true,
				"lock_hash": hash,
				"message":   "Execution paused via ray()->pause(). Click Continue or Stop.",
			})
			created = append(created, s.dumps.add(dumpEntry{
				UUID:        env.UUID,
				Project:     proj,
				Label:       "PAUSE",
				Color:       "amber",
				PayloadType: "pause",
				LockHash:    hash,
				File:        file,
				Line:        line,
				Payload:     msg,
			}))
		case "new_screen":
			var ns struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(p.Content, &ns)
			lbl := strings.TrimSpace(ns.Name)
			if lbl == "" {
				lbl = "New Screen"
			}
			msg, _ := json.Marshal(map[string]any{"screen": lbl})
			created = append(created, s.dumps.add(dumpEntry{
				UUID:        env.UUID,
				Project:     proj,
				Label:       lbl,
				Color:       "purple",
				PayloadType: "new_screen",
				File:        file,
				Line:        line,
				Payload:     msg,
			}))
		default:
			label := ptype
			payload := p.Content
			color := "blue"
			if ptype == "exception" || ptype == "error" {
				color = "red"
			} else if ptype == "measure" {
				color = "emerald"
			} else if ptype == "log" {
				label = "ray()"
				if vals, ok := contentObj["values"]; ok && len(vals) > 0 {
					var arr []json.RawMessage
					if json.Unmarshal(vals, &arr) == nil && len(arr) == 1 {
						payload = arr[0]
					} else {
						payload = vals
					}
				}
			} else if ptype == "custom" {
				var c struct {
					Label   string          `json:"label"`
					Content json.RawMessage `json:"content"`
				}
				if json.Unmarshal(p.Content, &c) == nil {
					if strings.TrimSpace(c.Label) != "" {
						label = strings.TrimSpace(c.Label)
					}
					if len(c.Content) > 0 {
						payload = c.Content
					}
				}
			}
			if len(payload) == 0 {
				payload = json.RawMessage("null")
			}
			created = append(created, s.dumps.add(dumpEntry{
				UUID:        env.UUID,
				Project:     proj,
				Label:       label,
				Color:       color,
				PayloadType: ptype,
				File:        file,
				Line:        line,
				Payload:     payload,
			}))
		}
	}
	return created
}

func parseDumpPayload(raw []byte) (dumpEntry, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return dumpEntry{}, fmt.Errorf("empty dump body")
	}
	if !json.Valid(raw) {
		encoded, _ := json.Marshal(string(raw))
		return dumpEntry{Payload: encoded}, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err == nil && len(top) > 0 {
		allEnvelope := true
		for k := range top {
			if !allowedDumpEnvelopeKeys[k] {
				allEnvelope = false
				break
			}
		}
		if allEnvelope {
			var env struct {
				Project string          `json:"project"`
				Label   string          `json:"label"`
				Color   string          `json:"color"`
				File    string          `json:"file"`
				Line    int             `json:"line"`
				Value   json.RawMessage `json:"value"`
				Values  json.RawMessage `json:"values"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(raw, &env); err == nil {
				payload := env.Payload
				if len(payload) == 0 {
					payload = env.Value
				}
				if len(payload) == 0 {
					payload = env.Values
				}
				if len(payload) == 0 {
					payload = raw
				}
				return dumpEntry{
					Project: strings.TrimSpace(env.Project),
					Label:   strings.TrimSpace(env.Label),
					Color:   normalizeDumpColor(env.Color),
					File:    strings.TrimSpace(env.File),
					Line:    env.Line,
					Payload: payload,
				}, nil
			}
		}
	}
	return dumpEntry{Payload: raw}, nil
}

func isPrivateOrLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// handleDumpIngest accepts dumps from local containers using the scoped
// X-SLD-Dump-Key header (or ?key= query parameter).
func (s *Server) handleDumpIngest(w http.ResponseWriter, r *http.Request) {
	expected := s.ensureDumpKey()
	got := strings.TrimSpace(r.Header.Get("X-SLD-Dump-Key"))
	if got == "" {
		got = strings.TrimSpace(r.URL.Query().Get("key"))
	}
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		writeError(w, http.StatusUnauthorized, "missing or invalid X-SLD-Dump-Key")
		return
	}
	s.handleCreateDump(w, r)
}

// handleRayIngest accepts drop-in Spatie Ray JSON payloads from loopback or
// private Docker container networks (or with X-SLD-Dump-Key).
func (s *Server) handleRayIngest(w http.ResponseWriter, r *http.Request) {
	expected := s.ensureDumpKey()
	got := strings.TrimSpace(r.Header.Get("X-SLD-Dump-Key"))
	keyOK := got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
	if !keyOK && !isPrivateOrLoopbackRemote(r.RemoteAddr) {
		writeError(w, http.StatusUnauthorized, "Ray ingest restricted to local/Docker networks or valid X-SLD-Dump-Key")
		return
	}
	s.handleCreateDump(w, r)
}

func (s *Server) handleRayLockPoll(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimSpace(r.PathValue("hash"))
	lk, ok := s.dumps.getLock(hash)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"active": false, "stop_execution": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":         lk.Active,
		"stop_execution": lk.StopExecution,
	})
}

func (s *Server) handleReleaseRayLock(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimSpace(r.PathValue("hash"))
	var req struct {
		StopExecution bool `json:"stop_execution"`
	}
	_ = decodeBody(r, 4096, &req)
	if !s.dumps.releaseLock(hash, req.StopExecution) {
		writeError(w, http.StatusNotFound, "lock not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"released":       true,
		"hash":           hash,
		"stop_execution": req.StopExecution,
	})
}

func (s *Server) handleCreateDump(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxDumpBodySize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(raw) > maxDumpBodySize {
		writeError(w, http.StatusRequestEntityTooLarge, "dump payload exceeds 512 KiB limit")
		return
	}
	// Auto-detect native Spatie Ray protocol envelope.
	if rayEnv, ok := isRayEnvelope(raw); ok {
		entries := s.ingestRayEnvelope(rayEnv, r.URL.Query().Get("project"))
		if len(entries) == 1 {
			writeJSON(w, http.StatusCreated, entries[0])
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":      true,
			"uuid":    rayEnv.UUID,
			"created": len(entries),
			"entries": entries,
		})
		return
	}

	entry, err := parseDumpPayload(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if entry.Project == "" {
		entry.Project = strings.TrimSpace(r.URL.Query().Get("project"))
	}
	if entry.Label == "" {
		entry.Label = strings.TrimSpace(r.URL.Query().Get("label"))
	}
	saved := s.dumps.add(entry)
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleListDumps(w http.ResponseWriter, r *http.Request) {
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	port := "2025"
	if _, p, err := net.SplitHostPort(r.Host); err == nil && p != "" {
		port = p
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dumps":        s.dumps.list(project),
		"active_locks": s.dumps.activeLocks(),
		"dump_key":     s.ensureDumpKey(),
		"ingest_url":   fmt.Sprintf("http://host.docker.internal:%s/api/dumps", port),
		"ray_url":      fmt.Sprintf("http://host.docker.internal:%s/api/ray", port),
	})
}

func (s *Server) handleClearDumps(w http.ResponseWriter, r *http.Request) {
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	s.dumps.clear(project)
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}
