package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	htmltmpl "html/template"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

const (
	autoWakeHeader   = "X-SLD-AutoWake"
	autoWakeFileName = "sld-autowake.yml"
)

type autoWakeState struct {
	mu       sync.Mutex
	writeMu  sync.Mutex // serializes sld-autowake.yml writes/removals
	secret   string
	lastYAML []byte
	lastJobs map[string]string // project id -> most recent wake job id
}

func newAutoWakeState() *autoWakeState {
	secret, err := randomString(24)
	if err != nil {
		fmt.Printf("[SLD] ⚠️  could not generate auto-wake secret (auto-wake auth bypass disabled): %v\n", err)
		secret = ""
	}
	return &autoWakeState{
		secret:   secret,
		lastJobs: map[string]string{},
	}
}

func (s *Server) dashboardBaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("SLD_DASHBOARD_URL")), "/"); u != "" {
		return u
	}
	return "http://127.0.0.1:2025"
}

// initAutoWake registers SLD's auto-wake handler on Auth so requests arriving
// from Traefik's low-priority fallback router wake stopped projects without
// exposing any dashboard or API route.
func (s *Server) initAutoWake() {
	if s.wake == nil {
		s.wake = newAutoWakeState()
	}
	if s.opts.Auth != nil {
		s.opts.Auth.SetWakeHandler(s.wake.secret, http.HandlerFunc(s.handleAutoWake))
	}
}

// autoWakeBackendURL returns the HTTP base URL Traefik uses to reach SLD's
// control plane. Inside Docker, sld-router and SLD share sld-global so SLD's
// container name is directly reachable; on the host, Traefik uses
// host.docker.internal.
func (s *Server) autoWakeBackendURL() string {
	port := "2025"
	if listen := strings.TrimSpace(os.Getenv("SLD_LISTEN")); listen != "" {
		if _, p, err := net.SplitHostPort(listen); err == nil && p != "" {
			port = p
		}
	}
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		if name := strings.TrimSpace(s.opts.Env.ContainerName()); name != "" {
			return fmt.Sprintf("http://%s:%s", name, port)
		}
	}
	return fmt.Sprintf("http://host.docker.internal:%s", port)
}

// syncAutoWakeRoutes writes or removes /etc/traefik/dynamic/sld-autowake.yml
// according to the AutoWake setting and currently configured projects.
func (s *Server) syncAutoWakeRoutes(ctx context.Context) error {
	if s.opts.Env == nil || s.wake == nil {
		return nil
	}
	if !s.settings.Get().AutoWake {
		return s.removeAutoWakeFile()
	}
	results, err := s.scan(false)
	if err != nil {
		return err
	}
	return s.syncAutoWakeFromResults(ctx, results)
}

func (s *Server) removeAutoWakeFile() error {
	s.wake.writeMu.Lock()
	defer s.wake.writeMu.Unlock()
	return s.removeAutoWakeFileLocked()
}

func (s *Server) removeAutoWakeFileLocked() error {
	path := filepath.Join(s.opts.Env.DataDir(), "traefik", autoWakeFileName)
	s.wake.mu.Lock()
	s.wake.lastYAML = nil
	s.wake.mu.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type wakeRouteEntry struct {
	ID    string
	Hosts []string
}

func (s *Server) syncAutoWakeFromResults(ctx context.Context, results []v2.ScanResult) error {
	if s.opts.Env == nil || s.wake == nil {
		return nil
	}
	if !s.settings.Get().AutoWake {
		return s.removeAutoWakeFile()
	}

	var entries []wakeRouteEntry
	for _, r := range results {
		if r.Status != "configured" && r.Status != "written" {
			continue
		}
		id, err := s.opts.Env.ProjectIdentity(r.Root)
		if err != nil || id == nil || id.ID == "" {
			continue
		}
		rawHosts := r.Hosts
		if len(rawHosts) == 0 {
			rawHosts = r.Domains
		}
		seen := map[string]bool{}
		var hosts []string
		for _, h := range rawHosts {
			h = hostOnly(h)
			if h == "" || seen[h] || strings.ContainsAny(h, "`'\"\\ \t\r\n") {
				continue
			}
			seen[h] = true
			hosts = append(hosts, h)
		}
		if len(hosts) == 0 {
			continue
		}
		sort.Strings(hosts)
		entries = append(entries, wakeRouteEntry{ID: id.ID, Hosts: hosts})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })

	if len(entries) == 0 {
		return s.removeAutoWakeFile()
	}

	// Ensure SLD container is connected to sld-global so Traefik can reach it.
	if s.opts.Engine != nil && s.opts.Env.InContainer() && s.opts.Env.ContainerID() != "" {
		_ = s.opts.Engine.ConnectNetwork(ctx, orchestrate.GlobalNetwork, s.opts.Env.ContainerID())
	}

	yamlBytes := renderAutoWakeYAML(s.autoWakeBackendURL(), s.wake.secret, entries)

	s.wake.writeMu.Lock()
	defer s.wake.writeMu.Unlock()
	if !s.settings.Get().AutoWake {
		return s.removeAutoWakeFileLocked()
	}

	s.wake.mu.Lock()
	unchanged := bytes.Equal(s.wake.lastYAML, yamlBytes)
	s.wake.mu.Unlock()
	path := filepath.Join(s.opts.Env.DataDir(), "traefik", autoWakeFileName)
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
	s.wake.mu.Lock()
	s.wake.lastYAML = yamlBytes
	s.wake.mu.Unlock()
	return nil
}

func renderAutoWakeYAML(backendURL, secret string, entries []wakeRouteEntry) []byte {
	var b strings.Builder
	b.WriteString("# Managed by SLD (Auto-Wake). Do not edit.\n")
	b.WriteString("http:\n")
	b.WriteString("  middlewares:\n")
	b.WriteString("    sld-autowake-hdr:\n")
	b.WriteString("      headers:\n")
	b.WriteString("        customRequestHeaders:\n")
	fmt.Fprintf(&b, "          %s: %q\n", autoWakeHeader, secret)
	// Strip upgrade-insecure-requests inherited from websecure's sld-https
	// middleware so clicking "Open http://..." on the HTTP-only notice page
	// does not get upgraded right back to HTTPS.
	b.WriteString("        customResponseHeaders:\n")
	b.WriteString("          Content-Security-Policy: \"\"\n")
	b.WriteString("  services:\n")
	b.WriteString("    sld-autowake:\n")
	b.WriteString("      loadBalancer:\n")
	b.WriteString("        passHostHeader: true\n")
	b.WriteString("        servers:\n")
	fmt.Fprintf(&b, "          - url: %q\n", backendURL)
	b.WriteString("  routers:\n")
	for _, e := range entries {
		safeID := sanitizeRouterID(e.ID)
		clauses := make([]string, 0, len(e.Hosts))
		for _, h := range e.Hosts {
			clauses = append(clauses, fmt.Sprintf("Host(`%s`)", h))
		}
		rule := strings.Join(clauses, " || ")
		fmt.Fprintf(&b, "    sld-wake-%s-http:\n", safeID)
		b.WriteString("      entryPoints:\n")
		b.WriteString("        - web\n")
		b.WriteString("      priority: 1\n")
		fmt.Fprintf(&b, "      rule: %q\n", rule)
		b.WriteString("      middlewares:\n")
		b.WriteString("        - sld-autowake-hdr@file\n")
		b.WriteString("      service: sld-autowake\n")

		fmt.Fprintf(&b, "    sld-wake-%s-https:\n", safeID)
		b.WriteString("      entryPoints:\n")
		b.WriteString("        - websecure\n")
		b.WriteString("      priority: 1\n")
		fmt.Fprintf(&b, "      rule: %q\n", rule)
		b.WriteString("      middlewares:\n")
		b.WriteString("        - sld-autowake-hdr@file\n")
		b.WriteString("      tls: {}\n")
		b.WriteString("      service: sld-autowake\n")
	}
	return []byte(b.String())
}

func sanitizeRouterID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "project"
	}
	return b.String()
}

func (s *Server) findProjectByHost(host string) (string, v2.ScanResult, bool) {
	host = hostOnly(host)
	if host == "" {
		return "", v2.ScanResult{}, false
	}
	results, err := s.scan(false)
	if err != nil {
		return "", v2.ScanResult{}, false
	}
	for _, r := range results {
		if r.Status != "configured" && r.Status != "written" {
			continue
		}
		hosts := r.Hosts
		if len(hosts) == 0 {
			hosts = r.Domains
		}
		for _, h := range hosts {
			if hostOnly(h) == host {
				id, err := s.opts.Env.ProjectIdentity(r.Root)
				if err == nil && id != nil && id.ID != "" {
					return id.ID, r, true
				}
			}
		}
	}
	return "", v2.ScanResult{}, false
}

func (s *Server) ensureWakeStarted(id string, res v2.ScanResult) (jobID string, err error) {
	if existing := s.jobs.Running(id); existing != "" {
		s.wake.mu.Lock()
		s.wake.lastJobs[id] = existing
		s.wake.mu.Unlock()
		return existing, nil
	}
	startFn := s.projectActionFunc(res, "start", false)
	if startFn == nil {
		return "", errors.New("start action unavailable")
	}
	job, err := s.startProjectJob(id, "start", func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] Auto-wake: starting %s on incoming HTTP request\n", res.Name)
		s.pushAlert("info", "wake",
			fmt.Sprintf("Auto-waking %s", res.Name),
			"Started automatically on incoming HTTP request.",
			"/projects/"+id, "wake:"+id)
		return startFn(ctx, job)
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		s.wake.mu.Lock()
		s.wake.lastJobs[id] = busy.JobID
		s.wake.mu.Unlock()
		return busy.JobID, nil
	}
	if err != nil {
		return "", err
	}
	s.wake.mu.Lock()
	s.wake.lastJobs[id] = job.ID
	s.wake.mu.Unlock()
	return job.ID, nil
}

func lastOutputLine(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if len(l) > 200 {
				return l[:200]
			}
			return l
		}
	}
	return ""
}

func acceptsHTML(accept string) bool {
	return strings.Contains(strings.ToLower(accept), "text/html")
}

func isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// handleAutoWake serves fallback requests routed by Traefik when a project's
// containers are stopped or asleep.
func (s *Server) handleAutoWake(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.settings.Get().AutoWake {
		writeError(w, http.StatusServiceUnavailable, "auto-wake is disabled")
		return
	}
	host := hostOnly(r.Host)
	id, res, ok := s.findProjectByHost(host)
	if !ok {
		writeError(w, http.StatusNotFound, "no configured SLD project matches host "+host)
		return
	}
	// If the browser hit https://<host> for an HTTP-only project (tls: false),
	// Traefik's live container only registers on the `web` (HTTP) entrypoint.
	// Never emit a 302 HTTPS->HTTP redirect here: Traefik's `sld-https`
	// middleware (upgrade-insecure-requests) or cached browser HSTS would
	// immediately bounce http:// back to https:// and trigger ERR_TOO_MANY_REDIRECTS.
	httpOrigin := ""
	schemeMismatch := isHTTPSRequest(r) && !res.TLS
	if schemeMismatch {
		httpOrigin = s.opts.Env.SiteURL(host, false)
	}

	if r.URL.Path == "/_sld/wake/status" {
		w.Header().Set("X-SLD-Wake-Status", "1")
		view := s.view(r.Context(), res)
		ready := view.Status == "running"
		s.wake.mu.Lock()
		jid := s.wake.lastJobs[id]
		s.wake.mu.Unlock()
		if running := s.jobs.Running(id); running != "" {
			jid = running
		}
		var jobStatus, lastLine, jobErr string
		if jid != "" {
			if j, exists := s.jobs.Get(jid); exists {
				snap, _ := j.Snapshot(0)
				jobStatus = string(snap.Status)
				lastLine = lastOutputLine(snap.Output)
				jobErr = snap.Error
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"project_id":      id,
			"project":         res.Name,
			"host":            host,
			"status":          view.Status,
			"ready":           ready,
			"tls":             res.TLS,
			"scheme_mismatch": schemeMismatch,
			"http_origin":     httpOrigin,
			"dashboard_url":   s.dashboardBaseURL(),
			"job_id":          jid,
			"job_status":      jobStatus,
			"last_line":       lastLine,
			"error":           jobErr,
		})
		return
	}

	if r.URL.Path == "/favicon.ico" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	view := s.view(r.Context(), res)
	if view.Status != "running" {
		if _, err := s.ensureWakeStarted(id, res); err != nil {
			writeError(w, http.StatusInternalServerError, "could not wake project: "+err.Error())
			return
		}
	}

	// If containers are already running, scheme matches, and no wake job is in
	// flight, Traefik still routed here because no live backend route matches
	// this host — show a diagnostic instead of looping 8s reloads forever.
	noLiveRoute := view.Status == "running" && !schemeMismatch && s.jobs.Running(id) == ""

	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && acceptsHTML(r.Header.Get("Accept")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-SLD-Wake-Page", "1")
		if noLiveRoute {
			w.WriteHeader(http.StatusBadGateway)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		if r.Method == http.MethodHead {
			return
		}
		_ = wakePageTmpl.Execute(w, map[string]any{
			"Project":        res.Name,
			"ProjectID":      id,
			"Host":           host,
			"HTTPURL":        httpOrigin + r.URL.RequestURI(),
			"DashboardURL":   s.dashboardBaseURL(),
			"SchemeMismatch": schemeMismatch && view.Status == "running",
			"NoLiveRoute":    noLiveRoute,
		})
		return
	}

	if noLiveRoute {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"status":     "no_route",
			"project":    res.Name,
			"project_id": id,
			"host":       host,
			"message":    "Project containers are running, but no live Traefik route is registered for this host.",
		})
		return
	}

	w.Header().Set("Retry-After", "3")
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"status":     "waking",
		"project":    res.Name,
		"project_id": id,
		"host":       host,
		"message":    "Project is waking up; retry shortly.",
	})
}

var wakePageTmpl = htmltmpl.Must(htmltmpl.New("wake").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Waking {{.Project}} — Supreme Local Dev</title>
<style>
  :root { color-scheme: dark; }
  body {
    margin: 0; min-height: 100vh; display: grid; place-items: center;
    background: #0b0f19; color: #e5e7eb;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  }
  .card {
    width: min(460px, 92vw); padding: 28px; border-radius: 14px;
    background: #111827; border: 1px solid #1f2937;
    box-shadow: 0 20px 50px rgba(0,0,0,.45);
  }
  .row { display: flex; align-items: center; gap: 14px; }
  .spinner {
    width: 28px; height: 28px; border-radius: 999px; flex: 0 0 auto;
    border: 3px solid #1f2937; border-top-color: #60a5fa;
    animation: spin .85s linear infinite;
  }
  @keyframes spin { to { transform: rotate(360deg); } }
  h1 { margin: 0; font-size: 18px; font-weight: 600; color: #f9fafb; }
  .host { margin: 4px 0 0; font-size: 13px; color: #9ca3af; font-family: ui-monospace, SFMono-Regular, monospace; }
  .log {
    margin-top: 18px; padding: 10px 12px; border-radius: 8px;
    background: #0b0f19; border: 1px solid #1f2937; color: #93c5fd;
    font-size: 12px; font-family: ui-monospace, SFMono-Regular, monospace;
    min-height: 18px; word-break: break-word;
  }
  .meta { margin-top: 12px; display: flex; justify-content: space-between; font-size: 12px; color: #6b7280; }
  .err { color: #f87171; border-color: rgba(248,113,113,.35); }
  .actions { margin-top: 16px; display: flex; flex-wrap: wrap; gap: 8px; }
  a.btn, button {
    padding: 8px 14px; border-radius: 8px; border: 0; text-decoration: none;
    background: #2563eb; color: #fff; font-size: 13px; cursor: pointer; display: inline-block;
  }
  a.btn.sec { background: #1f2937; color: #e5e7eb; border: 1px solid #374151; }
  #retry { display: none; }
</style>
</head>
<body>
  <div class="card">
    <div class="row">
      {{if and (not .SchemeMismatch) (not .NoLiveRoute)}}<div class="spinner" id="spin"></div>{{end}}
      <div>
        <h1 id="title">{{if .SchemeMismatch}}{{.Project}} is running over HTTP{{else if .NoLiveRoute}}{{.Project}} is running, but no live route matched{{else}}Waking {{.Project}}…{{end}}</h1>
        <p class="host">{{.Host}}</p>
      </div>
    </div>
    <div class="log{{if .NoLiveRoute}} err{{end}}" id="log">{{if .SchemeMismatch}}HTTPS (domain.tls) is disabled for this project, so https://{{.Host}} has no live TLS route. Open the HTTP URL below or enable HTTPS in SLD.{{else if .NoLiveRoute}}Containers for {{.Project}} are running, but Traefik has no active route for {{.Host}}. Check container logs or restart the project in SLD.{{else}}Starting containers via Supreme Local Dev…{{end}}</div>
    <div class="meta">
      <span id="state">{{if .SchemeMismatch}}running (HTTP only){{else if .NoLiveRoute}}running (route unavailable){{else}}starting{{end}}</span>
      <span id="elapsed">{{if and (not .SchemeMismatch) (not .NoLiveRoute)}}0s{{end}}</span>
    </div>
    <div class="actions" id="actions">
      {{if .SchemeMismatch}}
      <a class="btn" href="{{.HTTPURL}}" rel="noreferrer">Open {{.HTTPURL}}</a>
      <a class="btn sec" href="{{.DashboardURL}}/projects/{{.ProjectID}}">Enable HTTPS in SLD</a>
      {{else if .NoLiveRoute}}
      <a class="btn" href="{{.DashboardURL}}/projects/{{.ProjectID}}">Open in SLD</a>
      <button onclick="window.location.reload()">Retry</button>
      {{end}}
      <button id="retry" onclick="window.location.reload()">Retry</button>
    </div>
  </div>
{{if and (not .SchemeMismatch) (not .NoLiveRoute)}}
<script>
(function(){
  var started = Date.now();
  var titleEl = document.getElementById('title');
  var logEl = document.getElementById('log');
  var stateEl = document.getElementById('state');
  var elapsedEl = document.getElementById('elapsed');
  var actionsEl = document.getElementById('actions');
  var retryBtn = document.getElementById('retry');
  var spinEl = document.getElementById('spin');
  var timer = setInterval(function(){
    elapsedEl.textContent = Math.floor((Date.now() - started) / 1000) + 's';
  }, 500);

  function showSchemeLinks(httpUrl, dashboardUrl, projectId) {
    var openLink = document.createElement('a');
    openLink.className = 'btn';
    openLink.href = httpUrl;
    openLink.rel = 'noreferrer';
    openLink.textContent = 'Open ' + httpUrl;

    var dashLink = document.createElement('a');
    dashLink.className = 'btn sec';
    dashLink.href = (dashboardUrl || 'http://127.0.0.1:2025') + '/projects/' + encodeURIComponent(projectId || '');
    dashLink.textContent = 'Enable HTTPS in SLD';

    actionsEl.replaceChildren(openLink, dashLink);
  }

  var readySince = 0;
  async function poll() {
    var nextDelay = 1200;
    try {
      var res = await fetch('/_sld/wake/status', { cache: 'no-store' });
      if (res.headers.get('X-SLD-Wake-Status') !== '1') {
        stateEl.textContent = 'ready — reloading…';
        window.location.reload();
        return;
      }
      var data = await res.json();
      if (data.last_line) logEl.textContent = data.last_line;
      stateEl.textContent = data.job_status || data.status || 'starting';
      if (data.ready) {
        if (data.scheme_mismatch && data.http_origin) {
          clearInterval(timer);
          if (spinEl) spinEl.style.display = 'none';
          titleEl.textContent = data.project + ' is running over HTTP';
          stateEl.textContent = 'running (HTTP only)';
          var httpUrl = data.http_origin + window.location.pathname + window.location.search + window.location.hash;
          logEl.textContent = 'HTTPS (domain.tls) is disabled for this project. Open the HTTP URL below or enable HTTPS in SLD.';
          showSchemeLinks(httpUrl, data.dashboard_url, data.project_id);
          return;
        }
        if (!readySince) readySince = Date.now();
        stateEl.textContent = 'containers ready — waiting for router…';
        nextDelay = 500;
        if (Date.now() - readySince > 8000) {
          clearInterval(timer);
          if (spinEl) spinEl.style.display = 'none';
          logEl.className = 'log err';
          logEl.textContent = 'Containers are running, but the router did not register a live backend within 8s. Click Retry or check SLD logs.';
          retryBtn.style.display = 'inline-block';
          return;
        }
      } else {
        readySince = 0;
      }
      if (data.job_status === 'failed') {
        clearInterval(timer);
        if (spinEl) spinEl.style.display = 'none';
        logEl.className = 'log err';
        logEl.textContent = data.error || 'Project failed to start. Check SLD dashboard logs.';
        retryBtn.style.display = 'inline-block';
        return;
      }
    } catch (_) {
      // Transient error while Traefik swaps backends: keep polling.
    }
    setTimeout(poll, nextDelay);
  }
  setTimeout(poll, 900);
})();
</script>
{{end}}
</body>
</html>
`))

