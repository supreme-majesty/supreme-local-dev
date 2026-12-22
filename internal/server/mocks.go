package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

const (
	mockHeader       = "X-SLD-Mock"
	mockFileName     = "sld-mocks.yml"
	mocksStoreFile   = "mocks.json"
	maxMockRoutes    = 100
	maxMockHits      = 100
	maxMockBodyBytes = 512 << 10 // 512 KiB
	maxHitBodyBytes  = 32 << 10  // 32 KiB
)

var allowedMockMethods = map[string]bool{
	"ANY": true, "GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true,
}

// MockRoute defines a local stubbed HTTP response served on mock.sld.<tld>.
type MockRoute struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Enabled     bool              `json:"enabled"`
	Method      string            `json:"method"` // ANY, GET, POST, PUT, PATCH, DELETE, ...
	Path        string            `json:"path"`   // exact (/v1/pay), param (/v1/users/:id), or prefix (/v1/hooks/*)
	Status      int               `json:"status"`
	DelayMs     int               `json:"delay_ms"`
	ContentType string            `json:"content_type"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        string            `json:"body"`
	Hits        int               `json:"hits"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// MockHit records an incoming request received by the local Mock API server.
type MockHit struct {
	ID          string            `json:"id"`
	Time        time.Time         `json:"time"`
	Method      string            `json:"method"`
	Path        string            `json:"path"`
	Query       string            `json:"query,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        string            `json:"body,omitempty"`
	MatchedID   string            `json:"matched_id,omitempty"`
	MatchedName string            `json:"matched_name,omitempty"`
	Status      int               `json:"status"`
	DurationMs  int64             `json:"duration_ms"`
}

type mockStore struct {
	path     string
	secret   string
	mu       sync.Mutex
	writeMu  sync.Mutex
	routes   map[string]MockRoute
	hits     []MockHit
	lastYAML []byte
}

func mockHost() string {
	return "mock.sld." + config.DefaultTLD()
}

func loadMockStore(dataDir string) (*mockStore, error) {
	secret, err := randomString(24)
	if err != nil {
		secret = "sld-mock-fallback"
	}
	st := &mockStore{
		path:   filepath.Join(dataDir, mocksStoreFile),
		secret: secret,
		routes: map[string]MockRoute{},
		hits:   []MockHit{},
	}
	raw, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var list []MockRoute
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", st.path, err)
	}
	for _, r := range list {
		if r.ID != "" {
			r.Hits = 0
			st.routes[r.ID] = r
		}
	}
	return st, nil
}

func (st *mockStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	list := make([]MockRoute, 0, len(st.routes))
	for _, r := range st.routes {
		list = append(list, cloneMockRoute(r))
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Path < list[j].Path || (list[i].Path == list[j].Path && list[i].Method < list[j].Method)
	})
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func cloneMockRoute(r MockRoute) MockRoute {
	if r.Headers != nil {
		h := make(map[string]string, len(r.Headers))
		for k, v := range r.Headers {
			h[k] = v
		}
		r.Headers = h
	}
	return r
}

func (s *Server) initMocks() {
	if s.mocks == nil {
		st, err := loadMockStore(s.opts.Env.DataDir())
		if err != nil {
			fmt.Printf("[SLD] ⚠️  %v — starting with empty mock routes\n", err)
			secret, _ := randomString(24)
			st = &mockStore{path: filepath.Join(s.opts.Env.DataDir(), mocksStoreFile), secret: secret, routes: map[string]MockRoute{}}
		}
		s.mocks = st
	}
	if s.opts.Auth != nil {
		s.opts.Auth.SetMockHandler(s.mocks.secret, http.HandlerFunc(s.handleMockRequest))
	}
	_ = s.syncMockRoutes(context.Background())
}

func (s *Server) registerMocks(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/mocks", s.handleListMocks)
	mux.HandleFunc("POST /api/v2/mocks", s.handleSaveMock)
	mux.HandleFunc("DELETE /api/v2/mocks/hits", s.handleClearMockHits)
	mux.HandleFunc("DELETE /api/v2/mocks/{id}", s.handleDeleteMock)
}

func (s *Server) syncMockRoutes(ctx context.Context) error {
	if s.opts.Env == nil || s.mocks == nil {
		return nil
	}
	s.mocks.writeMu.Lock()
	defer s.mocks.writeMu.Unlock()

	s.mocks.mu.Lock()
	hasRoutes := len(s.mocks.routes) > 0
	s.mocks.mu.Unlock()

	path := filepath.Join(s.opts.Env.DataDir(), "traefik", mockFileName)
	if !hasRoutes {
		s.mocks.mu.Lock()
		s.mocks.lastYAML = nil
		s.mocks.mu.Unlock()
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	host := mockHost()
	hasTLS := false
	if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil && certMgr.HasCA() {
		if _, err := certMgr.EnsureCert("sld-mock", []string{host}); err == nil {
			hasTLS = true
		}
	}
	s.ensureSLDOnGlobalNet(ctx)
	yamlBytes := renderMockYAML(s.autoWakeBackendURL(), s.mocks.secret, host, hasTLS)

	s.mocks.mu.Lock()
	unchanged := bytes.Equal(s.mocks.lastYAML, yamlBytes)
	s.mocks.mu.Unlock()
	if unchanged {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, yamlBytes, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	s.mocks.mu.Lock()
	s.mocks.lastYAML = yamlBytes
	s.mocks.mu.Unlock()
	return nil
}

func renderMockYAML(backendURL, secret, host string, hasTLS bool) []byte {
	var b strings.Builder
	b.WriteString("# Managed by SLD (Local Mock API Server). Do not edit.\n")
	b.WriteString("http:\n")
	b.WriteString("  middlewares:\n")
	b.WriteString("    sld-mock-hdr:\n")
	b.WriteString("      headers:\n")
	b.WriteString("        customRequestHeaders:\n")
	fmt.Fprintf(&b, "          %s: %q\n", mockHeader, secret)
	b.WriteString("  services:\n")
	b.WriteString("    sld-mock:\n")
	b.WriteString("      loadBalancer:\n")
	b.WriteString("        passHostHeader: true\n")
	b.WriteString("        servers:\n")
	fmt.Fprintf(&b, "          - url: %q\n", backendURL)
	b.WriteString("  routers:\n")
	rule := fmt.Sprintf("Host(`%s`)", host)
	b.WriteString("    sld-mock-http:\n")
	b.WriteString("      entryPoints:\n")
	b.WriteString("        - web\n")
	b.WriteString("      priority: 400\n")
	fmt.Fprintf(&b, "      rule: %q\n", rule)
	b.WriteString("      middlewares:\n")
	b.WriteString("        - sld-mock-hdr@file\n")
	b.WriteString("      service: sld-mock\n")
	if hasTLS {
		b.WriteString("    sld-mock-https:\n")
		b.WriteString("      entryPoints:\n")
		b.WriteString("        - websecure\n")
		b.WriteString("      priority: 400\n")
		fmt.Fprintf(&b, "      rule: %q\n", rule)
		b.WriteString("      middlewares:\n")
		b.WriteString("        - sld-mock-hdr@file\n")
		b.WriteString("      tls: {}\n")
		b.WriteString("      service: sld-mock\n")
	}
	return []byte(b.String())
}

// matchMockPath returns (matched, specificityScore) where exact > :param > * wildcard.
func matchMockPath(pattern, reqPath string) (bool, int) {
	if pattern == reqPath {
		return true, 1000
	}
	if strings.HasSuffix(pattern, "/*") {
		prefix := strings.TrimSuffix(pattern, "*")
		if strings.HasPrefix(reqPath, prefix) || reqPath+"/" == prefix {
			return true, 100 + len(prefix)
		}
		return false, 0
	}
	if strings.Contains(pattern, ":") {
		pSegs := strings.Split(strings.Trim(pattern, "/"), "/")
		rSegs := strings.Split(strings.Trim(reqPath, "/"), "/")
		if len(pSegs) != len(rSegs) {
			return false, 0
		}
		score := 500
		for i := range pSegs {
			if strings.HasPrefix(pSegs[i], ":") && len(pSegs[i]) > 1 {
				if rSegs[i] == "" {
					return false, 0
				}
				continue
			}
			if pSegs[i] != rSegs[i] {
				return false, 0
			}
			score += 20
		}
		return true, score
	}
	return false, 0
}

func (s *Server) matchMockRoute(method, reqPath string) (MockRoute, bool) {
	s.mocks.mu.Lock()
	defer s.mocks.mu.Unlock()
	var best MockRoute
	bestScore := -1
	for _, r := range s.mocks.routes {
		if !r.Enabled {
			continue
		}
		methodBonus := 0
		if r.Method == method {
			methodBonus = 50
		} else if r.Method != "ANY" {
			continue
		}
		ok, score := matchMockPath(r.Path, reqPath)
		if !ok {
			continue
		}
		total := score + methodBonus
		better := total > bestScore ||
			(total == bestScore && (r.UpdatedAt.After(best.UpdatedAt) || (r.UpdatedAt.Equal(best.UpdatedAt) && r.ID < best.ID)))
		if better {
			bestScore = total
			best = cloneMockRoute(r)
		}
	}
	if bestScore < 0 {
		return MockRoute{}, false
	}
	if cur, ok := s.mocks.routes[best.ID]; ok {
		cur.Hits++
		s.mocks.routes[best.ID] = cur
	}
	return best, true
}

func (s *Server) recordMockHit(hit MockHit) {
	s.mocks.mu.Lock()
	defer s.mocks.mu.Unlock()
	s.mocks.hits = append([]MockHit{hit}, s.mocks.hits...)
	if len(s.mocks.hits) > maxMockHits {
		s.mocks.hits = s.mocks.hits[:maxMockHits]
	}
}

func (s *Server) handleMockRequest(w http.ResponseWriter, r *http.Request) {
	started := time.Now()

	// Allow cross-origin calls from local *.test frontends cleanly.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
	w.Header().Set("Access-Control-Allow-Headers", "*")

	bodyBytes, _ := io.ReadAll(io.LimitReader(r.Body, maxHitBodyBytes))
	hdrs := map[string]string{}
	for k, vals := range r.Header {
		if strings.EqualFold(k, mockHeader) || len(vals) == 0 {
			continue
		}
		hdrs[k] = vals[0]
	}

	route, matched := s.matchMockRoute(r.Method, r.URL.Path)
	if !matched {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		id, _ := randomString(8)
		s.recordMockHit(MockHit{
			ID:         id,
			Time:       started.UTC(),
			Method:     r.Method,
			Path:       r.URL.Path,
			Query:      r.URL.RawQuery,
			Headers:    hdrs,
			Body:       string(bodyBytes),
			Status:     http.StatusNotFound,
			DurationMs: time.Since(started).Milliseconds(),
		})
		w.Header().Set("X-SLD-Mock-Matched", "false")
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":  "no matching SLD mock route",
			"method": r.Method,
			"path":   r.URL.Path,
		})
		return
	}

	if route.DelayMs > 0 {
		select {
		case <-time.After(time.Duration(route.DelayMs) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}

	ct := route.ContentType
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-SLD-Mock-Matched", "true")
	w.Header().Set("X-SLD-Mock-Route", route.Name)
	for k, v := range route.Headers {
		if strings.TrimSpace(k) != "" {
			w.Header().Set(k, sanitizeHeaderValue(v))
		}
	}
	status := route.Status
	if status < 100 || status > 599 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(route.Body))
	}

	id, _ := randomString(8)
	s.recordMockHit(MockHit{
		ID:          id,
		Time:        started.UTC(),
		Method:      r.Method,
		Path:        r.URL.Path,
		Query:       r.URL.RawQuery,
		Headers:     hdrs,
		Body:        string(bodyBytes),
		MatchedID:   route.ID,
		MatchedName: route.Name,
		Status:      status,
		DurationMs:  time.Since(started).Milliseconds(),
	})
}

func (s *Server) handleListMocks(w http.ResponseWriter, r *http.Request) {
	s.mocks.mu.Lock()
	routes := make([]MockRoute, 0, len(s.mocks.routes))
	for _, rt := range s.mocks.routes {
		routes = append(routes, cloneMockRoute(rt))
	}
	hits := append([]MockHit(nil), s.mocks.hits...)
	s.mocks.mu.Unlock()

	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path != routes[j].Path {
			return routes[i].Path < routes[j].Path
		}
		return routes[i].Method < routes[j].Method
	})

	host := mockHost()
	hasCA := false
	if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil {
		hasCA = certMgr.HasCA()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mock_host": host,
		"mock_url":  s.opts.Env.SiteURL(host, hasCA),
		"routes":    routes,
		"hits":      hits,
	})
}

func (s *Server) handleSaveMock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          string            `json:"id"`
		Name        string            `json:"name"`
		Enabled     *bool             `json:"enabled"`
		Method      string            `json:"method"`
		Path        string            `json:"path"`
		Status      int               `json:"status"`
		DelayMs     int               `json:"delay_ms"`
		ContentType string            `json:"content_type"`
		Headers     map[string]string `json:"headers"`
		Body        string            `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxMockBodyBytes+32<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.Body) > maxMockBodyBytes {
		writeError(w, http.StatusBadRequest, "mock body exceeds 512 KiB limit")
		return
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = "GET"
	}
	if !allowedMockMethods[method] {
		writeError(w, http.StatusBadRequest, "unsupported HTTP method: "+method)
		return
	}
	p := strings.TrimSpace(req.Path)
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "?#\r\n") {
		writeError(w, http.StatusBadRequest, "path must start with / and not contain query strings")
		return
	}
	status := req.Status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 100 || status > 599 {
		writeError(w, http.StatusBadRequest, "status must be between 100 and 599")
		return
	}
	if req.DelayMs < 0 || req.DelayMs > 10000 {
		writeError(w, http.StatusBadRequest, "delay_ms must be between 0 and 10000")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = method + " " + p
	}
	ct := sanitizeHeaderValue(strings.TrimSpace(req.ContentType))
	if ct == "" {
		ct = "application/json"
	}
	cleanHdrs := map[string]string{}
	for k, v := range req.Headers {
		k = strings.TrimSpace(k)
		if k != "" {
			cleanHdrs[k] = sanitizeHeaderValue(v)
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	s.mocks.mu.Lock()
	id := strings.TrimSpace(req.ID)
	hits := 0
	if id == "" {
		if len(s.mocks.routes) >= maxMockRoutes {
			s.mocks.mu.Unlock()
			writeError(w, http.StatusConflict, fmt.Sprintf("maximum of %d mock routes reached", maxMockRoutes))
			return
		}
		var err error
		id, err = randomString(9)
		if err != nil {
			s.mocks.mu.Unlock()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else if prev, ok := s.mocks.routes[id]; ok {
		hits = prev.Hits
	} else {
		s.mocks.mu.Unlock()
		writeError(w, http.StatusNotFound, "mock route not found")
		return
	}
	rt := MockRoute{
		ID:          id,
		Name:        name,
		Enabled:     enabled,
		Method:      method,
		Path:        p,
		Status:      status,
		DelayMs:     req.DelayMs,
		ContentType: ct,
		Headers:     cleanHdrs,
		Body:        req.Body,
		Hits:        hits,
		UpdatedAt:   time.Now().UTC(),
	}
	s.mocks.routes[id] = rt
	err := s.mocks.saveLocked()
	s.mocks.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.syncMockRoutes(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "saved mock route, but could not sync Traefik file: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rt)
}

func (s *Server) handleDeleteMock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mocks.mu.Lock()
	if _, ok := s.mocks.routes[id]; !ok {
		s.mocks.mu.Unlock()
		writeError(w, http.StatusNotFound, "mock route not found")
		return
	}
	delete(s.mocks.routes, id)
	err := s.mocks.saveLocked()
	s.mocks.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.syncMockRoutes(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "deleted mock route, but could not sync Traefik file: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleClearMockHits(w http.ResponseWriter, r *http.Request) {
	s.mocks.mu.Lock()
	s.mocks.hits = []MockHit{}
	s.mocks.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}
