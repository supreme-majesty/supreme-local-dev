package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

func (s *Server) registerLiveReload(mux *http.ServeMux) {
	mux.HandleFunc("GET /__sld/livereload/{id}/client.js", s.handleLiveReloadClient)
	mux.HandleFunc("GET /__sld/livereload/{id}/events", s.handleLiveReloadEvents)
	mux.HandleFunc("/__sld/preview/{id}", s.handleLivePreview)
	mux.HandleFunc("/__sld/preview/{id}/{rest...}", s.handleLivePreview)
}

func setLocalLiveReloadCORS(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return
	}
	// Sandboxed /__sld/preview frames have opaque Origin: null.
	if origin == "null" {
		w.Header().Set("Access-Control-Allow-Origin", "null")
		w.Header().Set("Vary", "Origin")
		return
	}
	u, err := url.Parse(origin)
	if err != nil {
		return
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" ||
		strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
}

func (s *Server) handleLiveReloadClient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	setLocalLiveReloadCORS(w, r)

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	baseOrigin := scheme + "://" + r.Host
	eventsURL := fmt.Sprintf("%s/__sld/livereload/%s/events", baseOrigin, url.PathEscape(id))

	script := fmt.Sprintf(`(function(){
  if (window.__SLD_LIVERELOAD__) return;
  window.__SLD_LIVERELOAD__ = true;
  var url = %q;
  var pill = null;
  var pillTimer = null;
  function showPill(msg) {
    try {
      if (!pill) {
        pill = document.createElement('div');
        pill.style.cssText = 'position:fixed;right:14px;bottom:14px;z-index:2147483647;padding:6px 12px;border-radius:999px;background:rgba(9,13,22,0.92);color:#93c5fd;border:1px solid rgba(59,130,246,0.45);font:600 12px/1.2 ui-sans-serif,system-ui,sans-serif;box-shadow:0 8px 24px rgba(0,0,0,0.35);pointer-events:none;transition:opacity .2s;';
        document.body && document.body.appendChild(pill);
      }
      pill.textContent = msg;
      pill.style.opacity = '1';
      clearTimeout(pillTimer);
      pillTimer = setTimeout(function(){ if (pill) pill.style.opacity = '0'; }, 1400);
    } catch (_) {}
  }
  function hotSwapCSS() {
    var links = document.querySelectorAll('link[rel="stylesheet"]');
    var ts = String(Date.now());
    links.forEach(function(link) {
      var href = link.getAttribute('href');
      if (!href) return;
      try {
        var u = new URL(href, window.location.href);
        u.searchParams.set('__sld_lr', ts);
        link.setAttribute('href', u.pathname + u.search + u.hash);
      } catch (_) {}
    });
    showPill('SLD: CSS hot-swapped');
  }
  function connect() {
    var es = new EventSource(url);
    es.addEventListener('css', function() { hotSwapCSS(); });
    es.addEventListener('reload', function() {
      showPill('SLD: Reloading...');
      setTimeout(function(){ window.location.reload(); }, 60);
    });
    es.onerror = function() {
      es.close();
      setTimeout(connect, 2000);
    };
  }
  connect();
})();
`, eventsURL)

	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, script)
}

var liveReloadExts = map[string]string{
	".css":    "css",
	".scss":   "css",
	".less":   "css",
	".php":    "reload",
	".html":   "reload",
	".htm":    "reload",
	".rb":     "reload",
	".erb":    "reload",
	".js":     "reload",
	".jsx":    "reload",
	".mjs":    "reload",
	".ts":     "reload",
	".tsx":    "reload",
	".vue":    "reload",
	".svelte": "reload",
	".py":     "reload",
	".go":     "reload",
	".twig":   "reload",
	".json":   "reload",
	".svg":    "reload",
}

func snapshotLiveReloadTree(root string) map[string]int64 {
	m := map[string]int64{}
	walked := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (searchSkipDirs[name] || name == "storage" || name == "tmp" || name == "log" || name == "logs") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		walked++
		if walked > 4000 {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if _, ok := liveReloadExts[ext]; !ok {
			return nil
		}
		if info, err := d.Info(); err == nil {
			m[relTo(root, p)] = info.ModTime().UnixNano() ^ (info.Size() << 1)
		}
		return nil
	})
	return m
}

func diffLiveReloadSnapshots(prev, curr map[string]int64) (eventType string, changedPath string) {
	sawCSS := false
	sawReload := false
	for p, sig := range curr {
		if prevSig, ok := prev[p]; !ok || prevSig != sig {
			changedPath = p
			if liveReloadExts[strings.ToLower(filepath.Ext(p))] == "css" {
				sawCSS = true
			} else {
				sawReload = true
			}
		}
	}
	for p := range prev {
		if _, ok := curr[p]; !ok {
			changedPath = p
			sawReload = true
		}
	}
	if sawReload {
		return "reload", changedPath
	}
	if sawCSS {
		return "css", changedPath
	}
	return "", ""
}

func (s *Server) handleLiveReloadEvents(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	setLocalLiveReloadCORS(w, r)

	pollMs := 1200
	if raw := strings.TrimSpace(r.URL.Query().Get("interval_ms")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n < 150 {
				n = 150
			} else if n > 5000 {
				n = 5000
			}
			pollMs = n
		}
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Attach best-effort fsnotify on root + top-level source dirs for instant updates.
	var watcher *fsnotify.Watcher
	var fsEvents <-chan fsnotify.Event
	var fsErrors <-chan error
	if wch, err := fsnotify.NewWatcher(); err == nil {
		watcher = wch
		defer watcher.Close()
		_ = watcher.Add(root)
		for _, sub := range []string{"app", "resources", "public", "routes", "src", "views", "pages", "components", "styles", "assets"} {
			full := filepath.Join(root, sub)
			if info, err := os.Stat(full); err == nil && info.IsDir() {
				_ = watcher.Add(full)
			}
		}
		fsEvents = watcher.Events
		fsErrors = watcher.Errors
	}

	prev := snapshotLiveReloadTree(root)
	if _, err := fmt.Fprint(w, "event: ready\ndata: {\"ok\":true}\n\n"); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(time.Duration(pollMs) * time.Millisecond)
	defer ticker.Stop()
	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	var debounce *time.Timer
	var debounceCh <-chan time.Time
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()

	flush := func() bool {
		curr := snapshotLiveReloadTree(root)
		evType, changed := diffLiveReloadSnapshots(prev, curr)
		prev = curr
		if evType == "" {
			return true
		}
		payload, _ := json.Marshal(map[string]string{"type": evType, "path": changed})
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evType, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-fsEvents:
			if !ok {
				fsEvents = nil
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(150 * time.Millisecond)
				debounceCh = debounce.C
			} else {
				debounce.Reset(150 * time.Millisecond)
			}
		case _, ok := <-fsErrors:
			if !ok {
				fsErrors = nil
				continue
			}
			if !flush() {
				return
			}
		case <-debounceCh:
			debounce = nil
			debounceCh = nil
			if !flush() {
				return
			}
		case <-ticker.C:
			if !flush() {
				return
			}
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// handleLivePreview proxies the running project's web response through SLD and
// injects the zero-config Live Reload & Hot CSS Swap script into HTML pages.
// GET /__sld/preview/{id}/...
func (s *Server) handleLivePreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	proj, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	domain := ""
	if len(proj.Domains) > 0 {
		domain = strings.TrimSpace(proj.Domains[0])
	}
	if domain == "" {
		writeError(w, http.StatusBadRequest, "project has no configured domain")
		return
	}

	prefix := "/__sld/preview/" + id
	if r.URL.Path == prefix {
		http.Redirect(w, r, prefix+"/", http.StatusFound)
		return
	}
	upstreamPath := "/" + strings.TrimPrefix(r.PathValue("rest"), "/")
	if r.URL.RawQuery != "" {
		upstreamPath += "?" + r.URL.RawQuery
	}

	// Route through sld-router on the Docker network using the project's Host header.
	routerAddr := strings.TrimSpace(os.Getenv("SLD_ROUTER_INTERNAL_URL"))
	if routerAddr == "" {
		routerAddr = "http://sld-router:80"
	}
	targetURL := strings.TrimRight(routerAddr, "/") + upstreamPath

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	for k, vals := range r.Header {
		switch strings.ToLower(k) {
		case "host", "accept-encoding", "connection", "cookie":
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	upReq.Host = domain
	upReq.Header.Set("X-Forwarded-Host", domain)
	upReq.Header.Set("Accept-Encoding", "identity")

	client := &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(upReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("could not reach %s (%v) — make sure the project is running", domain, err))
		return
	}
	defer resp.Body.Close()

	for k, vals := range resp.Header {
		low := strings.ToLower(k)
		if low == "content-length" || low == "content-encoding" || low == "x-frame-options" || low == "content-security-policy" || low == "strict-transport-security" {
			continue
		}
		if low == "location" && len(vals) > 0 {
			loc := vals[0]
			if strings.HasPrefix(loc, "/") {
				loc = prefix + loc
			} else if u, perr := url.Parse(loc); perr == nil && strings.EqualFold(u.Hostname(), domain) {
				loc = prefix + u.RequestURI()
			}
			w.Header().Set("Location", loc)
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		inject := []byte(fmt.Sprintf(`<script src="/__sld/livereload/%s/client.js"></script>`, url.PathEscape(id)))
		if idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>")); idx >= 0 {
			out := make([]byte, 0, len(body)+len(inject))
			out = append(out, body[:idx]...)
			out = append(out, inject...)
			out = append(out, body[idx:]...)
			body = out
		} else {
			body = append(body, inject...)
		}
		// Isolate previewed project HTML from SLD's control-plane origin so
		// untrusted scripts inside a preview cannot read sld_session cookies
		// or invoke /api/v2/* endpoints.
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-popups allow-modals")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
