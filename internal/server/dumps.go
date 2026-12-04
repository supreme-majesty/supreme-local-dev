package server

// Live Dump Inspector: a lightweight, memory-only debugging stream (like
// Spatie Ray / Herd Dumps). Apps in containers POST JSON payloads to
// http://host.docker.internal:<port>/api/dumps with a scoped X-SLD-Dump-Key
// header so developers can inspect variables, API payloads, and queue jobs in
// X-Ray -> Dumps without breaking JSON responses or digging through logs.

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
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

type dumpEntry struct {
	ID      string          `json:"id"`
	Time    time.Time       `json:"time"`
	Project string          `json:"project,omitempty"`
	Label   string          `json:"label,omitempty"`
	Color   string          `json:"color,omitempty"`
	File    string          `json:"file,omitempty"`
	Line    int             `json:"line,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

type dumpStore struct {
	mu    sync.Mutex
	items []dumpEntry
	seq   int
	key   string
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
	// Dashboard API (behind standard admin auth).
	mux.HandleFunc("GET /api/v2/dumps", s.handleListDumps)
	mux.HandleFunc("POST /api/v2/dumps", s.handleCreateDump)
	mux.HandleFunc("DELETE /api/v2/dumps", s.handleClearDumps)
}

var allowedDumpColors = map[string]bool{
	"blue": true, "emerald": true, "green": true, "amber": true,
	"yellow": true, "red": true, "purple": true, "gray": true,
}

var allowedDumpEnvelopeKeys = map[string]bool{
	"project": true, "label": true, "color": true, "file": true, "line": true,
	"value": true, "values": true, "payload": true,
}

func parseDumpPayload(raw []byte) (dumpEntry, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return dumpEntry{}, fmt.Errorf("empty dump body")
	}
	if !json.Valid(raw) {
		// Wrap plain text payloads as a JSON string so curl/simple scripts work too.
		encoded, _ := json.Marshal(string(raw))
		return dumpEntry{Payload: encoded}, nil
	}
	// Only treat the object as an SLD dump envelope when all top-level keys are
	// known envelope fields; arbitrary domain objects like {"value":100,"currency":"USD"}
	// must keep all their fields intact.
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
				color := strings.ToLower(strings.TrimSpace(env.Color))
				if !allowedDumpColors[color] {
					color = ""
				}
				return dumpEntry{
					Project: strings.TrimSpace(env.Project),
					Label:   strings.TrimSpace(env.Label),
					Color:   color,
					File:    strings.TrimSpace(env.File),
					Line:    env.Line,
					Payload: payload,
				}, nil
			}
		}
	}
	return dumpEntry{Payload: raw}, nil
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

func (s *Server) handleCreateDump(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxDumpBodySize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(raw) > maxDumpBodySize {
		writeError(w, http.StatusRequestEntityTooLarge, "dump payload exceeds 512 KB limit")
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
	saved := s.dumps.add(entry)
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleListDumps(w http.ResponseWriter, r *http.Request) {
	port := "2025"
	if _, p, err := net.SplitHostPort(r.Host); err == nil && p != "" {
		port = p
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dumps":      s.dumps.list(r.URL.Query().Get("project")),
		"dump_key":   s.ensureDumpKey(),
		"ingest_url": fmt.Sprintf("http://host.docker.internal:%s/api/dumps", port),
	})
}

func (s *Server) handleClearDumps(w http.ResponseWriter, r *http.Request) {
	s.dumps.clear(r.URL.Query().Get("project"))
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

