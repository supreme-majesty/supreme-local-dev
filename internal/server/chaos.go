package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chaosHeader   = "X-SLD-Chaos"
	chaosFileName = "sld-chaos.yml"
)

// ChaosRule injects controlled latency and/or random HTTP errors onto a
// project's routed domains via a high-priority Traefik dynamic route.
type ChaosRule struct {
	ProjectID   string            `json:"project_id"`
	ProjectName string            `json:"project_name"`
	Enabled     bool              `json:"enabled"`
	DelayMs     int               `json:"delay_ms"`     // 0..5000
	JitterMs    int               `json:"jitter_ms"`    // 0..2000
	ErrorRate   int               `json:"error_rate"`   // 0..100 percent
	ErrorStatus int               `json:"error_status"` // 429 | 500 | 502 | 503
	ExpiresAt   time.Time         `json:"expires_at,omitzero"`
	Hosts       []string          `json:"hosts,omitempty"`
	Upstreams   map[string]string `json:"-"` // host -> http://container:port
}

type chaosState struct {
	mu       sync.Mutex
	writeMu  sync.Mutex
	secret   string
	rules    map[string]ChaosRule // project_id -> rule
	byHost   map[string]ChaosRule // lowercase host -> rule
	lastYAML []byte
}

func newChaosState() *chaosState {
	secret, err := randomString(24)
	if err != nil {
		secret = "sld-chaos-fallback"
	}
	return &chaosState{
		secret: secret,
		rules:  map[string]ChaosRule{},
		byHost: map[string]ChaosRule{},
	}
}

func (s *Server) initChaos() {
	if s.chaos == nil {
		s.chaos = newChaosState()
	}
	if s.opts.Auth != nil {
		s.opts.Auth.SetChaosHandler(s.chaos.secret, http.HandlerFunc(s.handleChaosProxy))
	}
	// Clear any stale sld-chaos.yml left from a previous SLD process (whose secret is gone).
	if s.opts.Env != nil {
		_ = os.Remove(filepath.Join(s.opts.Env.DataDir(), "traefik", chaosFileName))
	}
}

func (s *Server) registerChaos(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/chaos", s.handleListChaos)
	mux.HandleFunc("GET /api/v2/projects/{id}/chaos", s.handleGetProjectChaos)
	mux.HandleFunc("PUT /api/v2/projects/{id}/chaos", s.handlePutProjectChaos)
}

func (s *Server) pruneExpiredChaosLocked(now time.Time) (expiredNames []string) {
	for id, rule := range s.chaos.rules {
		if !rule.ExpiresAt.IsZero() && !now.Before(rule.ExpiresAt) {
			delete(s.chaos.rules, id)
			expiredNames = append(expiredNames, rule.ProjectName)
		}
	}
	if len(expiredNames) > 0 {
		s.rebuildChaosHostIndexLocked()
	}
	return expiredNames
}

func (s *Server) rebuildChaosHostIndexLocked() {
	s.chaos.byHost = map[string]ChaosRule{}
	for _, rule := range s.chaos.rules {
		if !rule.Enabled {
			continue
		}
		for _, h := range rule.Hosts {
			s.chaos.byHost[hostOnly(h)] = rule
		}
	}
}

// resolveProjectUpstreams inspects the project's running routed containers and
// maps each domain host to its internal http://<container>:<port> address.
func (s *Server) resolveProjectUpstreams(ctx context.Context, projectID string) (map[string]string, error) {
	if s.chaosUpstreamURL != "" {
		res, ok := s.lookup(projectID)
		if !ok {
			return nil, errors.New("project not found")
		}
		m := map[string]string{}
		hosts := res.Hosts
		if len(hosts) == 0 {
			hosts = res.Domains
		}
		for _, h := range hosts {
			if h = hostOnly(h); h != "" {
				m[h] = strings.TrimRight(s.chaosUpstreamURL, "/")
			}
		}
		return m, nil
	}

	containers, err := s.opts.Engine.ListProjectContainers(ctx, projectID)
	if err != nil {
		return nil, err
	}
	upstreams := map[string]string{}
	for _, c := range containers {
		if c.State != "running" || c.Labels["traefik.enable"] != "true" {
			continue
		}
		// Index all declared service ports on this container.
		svcPorts := map[string]string{}
		for k, v := range c.Labels {
			if strings.HasPrefix(k, "traefik.http.services.") && strings.HasSuffix(k, ".loadbalancer.server.port") && v != "" {
				svc := strings.TrimPrefix(k, "traefik.http.services.")
				svc = strings.TrimSuffix(svc, ".loadbalancer.server.port")
				svcPorts[svc] = v
			}
		}
		singlePort := ""
		if len(svcPorts) == 1 {
			for _, p := range svcPorts {
				singlePort = p
			}
		}
		// Extract Host(`...`) rules from traefik.http.routers.<r>.rule and match each router's service port.
		for k, v := range c.Labels {
			if !strings.HasPrefix(k, "traefik.http.routers.") || !strings.HasSuffix(k, ".rule") {
				continue
			}
			router := strings.TrimPrefix(k, "traefik.http.routers.")
			router = strings.TrimSuffix(router, ".rule")
			svc := c.Labels["traefik.http.routers."+router+".service"]
			if svc == "" {
				svc = router
			}
			port := svcPorts[svc]
			if port == "" {
				port = svcPorts[strings.TrimSuffix(svc, "-secure")]
			}
			if port == "" && singlePort != "" {
				port = singlePort
			}
			if port == "" {
				port = "80"
			}
			for _, host := range extractTraefikHosts(v) {
				upstreams[host] = fmt.Sprintf("http://%s:%s", c.Name, port)
			}
		}
	}
	return upstreams, nil
}

func extractTraefikHosts(rule string) []string {
	var hosts []string
	rest := rule
	for {
		idx := strings.Index(rest, "Host(`")
		if idx < 0 {
			break
		}
		rest = rest[idx+len("Host(`"):]
		end := strings.IndexByte(rest, '`')
		if end < 0 {
			break
		}
		if h := hostOnly(rest[:end]); h != "" {
			hosts = append(hosts, h)
		}
		rest = rest[end+1:]
	}
	return hosts
}

func (s *Server) syncChaosRoutes(ctx context.Context) error {
	if s.opts.Env == nil || s.chaos == nil {
		return nil
	}
	s.chaos.writeMu.Lock()
	defer s.chaos.writeMu.Unlock()

	s.chaos.mu.Lock()
	s.pruneExpiredChaosLocked(time.Now())
	var active []ChaosRule
	for _, r := range s.chaos.rules {
		if r.Enabled && len(r.Hosts) > 0 {
			active = append(active, r)
		}
	}
	s.chaos.mu.Unlock()

	path := filepath.Join(s.opts.Env.DataDir(), "traefik", chaosFileName)
	if len(active) == 0 {
		s.chaos.mu.Lock()
		s.chaos.lastYAML = nil
		s.chaos.mu.Unlock()
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	sort.Slice(active, func(i, j int) bool { return active[i].ProjectID < active[j].ProjectID })
	s.ensureSLDOnGlobalNet(ctx)
	yamlBytes := renderChaosYAML(s.autoWakeBackendURL(), s.chaos.secret, active)

	s.chaos.mu.Lock()
	unchanged := bytes.Equal(s.chaos.lastYAML, yamlBytes)
	s.chaos.mu.Unlock()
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
	s.chaos.mu.Lock()
	s.chaos.lastYAML = yamlBytes
	s.chaos.mu.Unlock()
	return nil
}

func renderChaosYAML(backendURL, secret string, rules []ChaosRule) []byte {
	var b strings.Builder
	b.WriteString("# Managed by SLD (Chaos Simulator). Do not edit.\n")
	b.WriteString("http:\n")
	b.WriteString("  middlewares:\n")
	b.WriteString("    sld-chaos-hdr:\n")
	b.WriteString("      headers:\n")
	b.WriteString("        customRequestHeaders:\n")
	fmt.Fprintf(&b, "          %s: %q\n", chaosHeader, secret)
	b.WriteString("  services:\n")
	b.WriteString("    sld-chaos:\n")
	b.WriteString("      loadBalancer:\n")
	b.WriteString("        passHostHeader: true\n")
	b.WriteString("        servers:\n")
	fmt.Fprintf(&b, "          - url: %q\n", backendURL)
	b.WriteString("  routers:\n")
	for _, r := range rules {
		safeID := sanitizeRouterID(r.ProjectID)
		clauses := make([]string, 0, len(r.Hosts))
		for _, h := range r.Hosts {
			clauses = append(clauses, fmt.Sprintf("Host(`%s`)", h))
		}
		ruleStr := strings.Join(clauses, " || ")

		fmt.Fprintf(&b, "    sld-chaos-%s-http:\n", safeID)
		b.WriteString("      entryPoints:\n")
		b.WriteString("        - web\n")
		b.WriteString("      priority: 500\n")
		fmt.Fprintf(&b, "      rule: %q\n", ruleStr)
		b.WriteString("      middlewares:\n")
		b.WriteString("        - sld-chaos-hdr@file\n")
		b.WriteString("      service: sld-chaos\n")

		fmt.Fprintf(&b, "    sld-chaos-%s-https:\n", safeID)
		b.WriteString("      entryPoints:\n")
		b.WriteString("        - websecure\n")
		b.WriteString("      priority: 500\n")
		fmt.Fprintf(&b, "      rule: %q\n", ruleStr)
		b.WriteString("      middlewares:\n")
		b.WriteString("        - sld-chaos-hdr@file\n")
		b.WriteString("      tls: {}\n")
		b.WriteString("      service: sld-chaos\n")
	}
	return []byte(b.String())
}

func (s *Server) handleListChaos(w http.ResponseWriter, r *http.Request) {
	s.chaos.mu.Lock()
	expired := s.pruneExpiredChaosLocked(time.Now())
	list := make([]ChaosRule, 0, len(s.chaos.rules))
	for _, rule := range s.chaos.rules {
		list = append(list, rule)
	}
	s.chaos.mu.Unlock()
	if len(expired) > 0 {
		go func() { _ = s.syncChaosRoutes(context.Background()) }()
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ProjectName < list[j].ProjectName })
	writeJSON(w, http.StatusOK, map[string]any{"rules": list})
}

func (s *Server) handleGetProjectChaos(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	s.chaos.mu.Lock()
	expired := s.pruneExpiredChaosLocked(time.Now())
	rule, ok := s.chaos.rules[id]
	s.chaos.mu.Unlock()
	if len(expired) > 0 {
		go func() { _ = s.syncChaosRoutes(context.Background()) }()
	}
	if !ok {
		writeJSON(w, http.StatusOK, ChaosRule{
			ProjectID:   id,
			Enabled:     false,
			ErrorStatus: http.StatusServiceUnavailable,
		})
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handlePutProjectChaos(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Enabled         bool `json:"enabled"`
		DelayMs         int  `json:"delay_ms"`
		JitterMs        int  `json:"jitter_ms"`
		ErrorRate       int  `json:"error_rate"`
		ErrorStatus     int  `json:"error_status"`
		DurationMinutes int  `json:"duration_minutes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	if !req.Enabled {
		s.chaos.mu.Lock()
		delete(s.chaos.rules, id)
		s.rebuildChaosHostIndexLocked()
		s.chaos.mu.Unlock()
		_ = s.syncChaosRoutes(r.Context())
		writeJSON(w, http.StatusOK, ChaosRule{ProjectID: id, ProjectName: res.Name, Enabled: false, ErrorStatus: http.StatusServiceUnavailable})
		return
	}

	if req.DelayMs < 0 || req.DelayMs > 5000 {
		writeError(w, http.StatusBadRequest, "delay_ms must be between 0 and 5000")
		return
	}
	if req.JitterMs < 0 || req.JitterMs > 2000 {
		writeError(w, http.StatusBadRequest, "jitter_ms must be between 0 and 2000")
		return
	}
	if req.ErrorRate < 0 || req.ErrorRate > 100 {
		writeError(w, http.StatusBadRequest, "error_rate must be between 0 and 100")
		return
	}
	if req.ErrorStatus == 0 {
		req.ErrorStatus = http.StatusServiceUnavailable
	}
	switch req.ErrorStatus {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
	default:
		writeError(w, http.StatusBadRequest, "error_status must be 429, 500, 502, or 503")
		return
	}
	if req.DurationMinutes <= 0 {
		req.DurationMinutes = 15
	}
	if req.DurationMinutes > 120 {
		req.DurationMinutes = 120
	}

	upstreams, err := s.resolveProjectUpstreams(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(upstreams) == 0 {
		writeError(w, http.StatusConflict, "start the project first — no running routed containers found")
		return
	}
	hosts := make([]string, 0, len(upstreams))
	for h := range upstreams {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)

	rule := ChaosRule{
		ProjectID:   id,
		ProjectName: res.Name,
		Enabled:     true,
		DelayMs:     req.DelayMs,
		JitterMs:    req.JitterMs,
		ErrorRate:   req.ErrorRate,
		ErrorStatus: req.ErrorStatus,
		ExpiresAt:   time.Now().UTC().Add(time.Duration(req.DurationMinutes) * time.Minute),
		Hosts:       hosts,
		Upstreams:   upstreams,
	}
	s.chaos.mu.Lock()
	prev, hadPrev := s.chaos.rules[id]
	s.chaos.rules[id] = rule
	s.rebuildChaosHostIndexLocked()
	s.chaos.mu.Unlock()

	if err := s.syncChaosRoutes(r.Context()); err != nil {
		// Roll back in-memory rule so memory and Traefik config stay consistent.
		s.chaos.mu.Lock()
		if hadPrev {
			s.chaos.rules[id] = prev
		} else {
			delete(s.chaos.rules, id)
		}
		s.rebuildChaosHostIndexLocked()
		s.chaos.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "could not write Traefik chaos route: "+err.Error())
		return
	}
	s.pushAlert("warning", "chaos",
		fmt.Sprintf("Chaos simulator active on %s", res.Name),
		fmt.Sprintf("+%dms delay (±%dms), %d%% HTTP %d errors — auto-disables in %dm.", rule.DelayMs, rule.JitterMs, rule.ErrorRate, rule.ErrorStatus, req.DurationMinutes),
		"/projects/"+id, "chaos:"+id)
	writeJSON(w, http.StatusOK, rule)
}

func cryptoRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return int(binary.LittleEndian.Uint64(b[:]) % uint64(n))
}

func (s *Server) handleChaosProxy(w http.ResponseWriter, r *http.Request) {
	host := hostOnly(r.Host)
	s.chaos.mu.Lock()
	expired := s.pruneExpiredChaosLocked(time.Now())
	rule, ok := s.chaos.byHost[host]
	s.chaos.mu.Unlock()
	if len(expired) > 0 {
		go func() { _ = s.syncChaosRoutes(context.Background()) }()
	}
	if !ok || !rule.Enabled {
		writeError(w, http.StatusServiceUnavailable, "chaos rule expired; refresh to route directly")
		return
	}

	delay := rule.DelayMs
	if rule.JitterMs > 0 {
		delay += cryptoRandIntn(rule.JitterMs + 1)
	}
	if delay > 0 {
		select {
		case <-time.After(time.Duration(delay) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}

	if rule.ErrorRate > 0 && cryptoRandIntn(100) < rule.ErrorRate {
		w.Header().Set("X-SLD-Chaos-Fault", "injected")
		w.Header().Set("X-SLD-Chaos-Delay", strconv.Itoa(delay))
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, rule.ErrorStatus, map[string]any{
			"error":   fmt.Sprintf("Injected %d fault by SLD Chaos Simulator", rule.ErrorStatus),
			"project": rule.ProjectName,
			"delay":   delay,
		})
		return
	}

	targetStr := rule.Upstreams[host]
	targetURL, err := url.Parse(targetStr)
	if err != nil || targetURL.Host == "" {
		writeError(w, http.StatusBadGateway, "invalid chaos upstream target")
		return
	}

	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	origHost := r.Host
	origDirector := proxy.Director
	proxy.Director = func(out *http.Request) {
		origDirector(out)
		out.Host = origHost
		out.Header.Del(chaosHeader)
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		resp.Header.Set("X-SLD-Chaos-Delay", strconv.Itoa(delay))
		return nil
	}
	proxy.ServeHTTP(w, r)
}

// RunChaosExpiry periodically clears expired chaos rules and removes sld-chaos.yml.
func (s *Server) RunChaosExpiry(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// Remove dynamic chaos file on graceful shutdown so traffic routes directly.
			s.chaos.mu.Lock()
			hadRules := len(s.chaos.rules) > 0
			s.chaos.rules = map[string]ChaosRule{}
			s.chaos.byHost = map[string]ChaosRule{}
			s.chaos.mu.Unlock()
			if hadRules {
				_ = s.syncChaosRoutes(context.Background())
			}
			return
		case now := <-t.C:
			s.chaos.mu.Lock()
			expired := s.pruneExpiredChaosLocked(now)
			s.chaos.mu.Unlock()
			if len(expired) > 0 {
				_ = s.syncChaosRoutes(ctx)
				for _, name := range expired {
					s.pushAlert("info", "chaos", fmt.Sprintf("Chaos simulator auto-disabled on %s", name),
						"Timer expired; traffic now routes directly.", "/projects", "")
				}
			}
		}
	}
}
