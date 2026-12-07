package server

// Sharing a project publicly: a cloudflared tunnel runs as a container on the
// router network and forwards either a temporary trycloudflare.com URL (quick
// tunnel) or a user's permanent Cloudflare Tunnel hostname (named tunnel) to a
// small nginx proxy. The proxy sends the router the project's local Host header,
// preserves X-Forwarded-Host/Proto/Port for backend URL generation (e.g.
// Paystack callbacks), and rewrites the app's local URLs (including non-default
// ports like :8888/:8443) to the public HTTPS host.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

const (
	shareLabel           = "com.supreme.sld.share"
	shareDomainLabel     = "com.supreme.sld.share-domain"
	shareModeLabel       = "com.supreme.sld.share-mode"
	shareURLLabel        = "com.supreme.sld.share-url"
	shareConfigHashLabel = "com.supreme.sld.share-config-hash"
	shareProxyLabel      = "com.supreme.sld.share-proxy"
	shareProxyHashLabel  = "com.supreme.sld.share-proxy-hash"
	shareCaptureLabel    = "com.supreme.sld.share-capture"

	cloudflaredImage = "cloudflare/cloudflared:2024.12.2"
	shareProxyImage  = "nginx:1.27-alpine"

	shareModeQuick = "quick"
	shareModeNamed = "named"
)

var (
	tunnelURL            = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	shareNameRe          = regexp.MustCompile(`[^a-z0-9-]+`)
	namedReadyWait       = 25 * time.Second
	quickReadyWait       = 45 * time.Second
	sharePollInterval    = time.Second
	shareTunnelErrTokens = []string{
		"provided tunnel token is not valid",
		"failed to parse tunnel token",
		"invalid tunnel token",
		"unauthorized",
		"tunnel credentials",
	}
)

func (s *Server) registerShare(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/share/start", s.handleShareStart)
	mux.HandleFunc("POST /api/share/stop", s.handleShareStop)
	mux.HandleFunc("GET /api/share/status", s.handleShareStatus)
	mux.HandleFunc("GET /api/share/configs", s.handleShareConfigs)
	mux.HandleFunc("PUT /api/share/config", s.handleShareSaveConfig)
	mux.HandleFunc("PUT /api/share/capture", s.handleShareCapture)
}

type tunnelView struct {
	SiteName  string    `json:"site_name"`
	Domain    string    `json:"domain,omitempty"`
	PublicURL string    `json:"public_url"`
	Mode      string    `json:"mode"`
	StartedAt time.Time `json:"started_at"`
}

// shareTunnelConfig holds a project's saved Share configuration in
// <data>/share-tunnels.json (0600). Token & BasicAuthPass are never returned in API responses.
type shareTunnelConfig struct {
	Mode      string `json:"mode"`
	PublicURL string `json:"public_url,omitempty"`
	Token     string `json:"token,omitempty"`
	// Capture records request bodies and webhook headers passing through the
	// share proxy (in memory only) for X-Ray replay.
	Capture bool `json:"capture,omitempty"`
	// Phase P5: ngrok Pro-style Tunnel Access Gate (Basic Auth, IP Allowlist, Custom Headers).
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	BasicAuthPass string            `json:"basic_auth_pass,omitempty"`
	IPAllowlist   []string          `json:"ip_allowlist,omitempty"`
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
}

// shareConfigView is the safe API view of a project's Share configuration.
type shareConfigView struct {
	SiteName      string            `json:"site_name"`
	AppName       string            `json:"app_name,omitempty"`
	Domain        string            `json:"domain,omitempty"`
	Mode          string            `json:"mode"`
	PublicURL     string            `json:"public_url,omitempty"`
	HasToken      bool              `json:"has_token"`
	ServiceURL    string            `json:"service_url"`
	Capture       bool              `json:"capture"`
	HasBasicAuth  bool              `json:"has_basic_auth,omitempty"`
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	IPAllowlist   []string          `json:"ip_allowlist,omitempty"`
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
}

var shareHeaderNameRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

type shareTunnelStore struct {
	path  string
	mu    sync.Mutex
	items map[string]shareTunnelConfig
}

func loadShareTunnels(dataDir string) (*shareTunnelStore, error) {
	st := &shareTunnelStore{
		path:  filepath.Join(dataDir, "share-tunnels.json"),
		items: map[string]shareTunnelConfig{},
	}
	data, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &st.items); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", st.path, err)
	}
	if st.items == nil {
		st.items = map[string]shareTunnelConfig{}
	}
	return st, nil
}

func (st *shareTunnelStore) Get(site string) shareTunnelConfig {
	if st == nil {
		return shareTunnelConfig{Mode: shareModeQuick}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	cfg, ok := st.items[site]
	if !ok || cfg.Mode == "" {
		cfg.Mode = shareModeQuick
	}
	return cfg
}

func (st *shareTunnelStore) All() map[string]shareTunnelConfig {
	out := map[string]shareTunnelConfig{}
	if st == nil {
		return out
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, v := range st.items {
		if v.Mode == "" {
			v.Mode = shareModeQuick
		}
		out[k] = v
	}
	return out
}

func (st *shareTunnelStore) Save(site string, cfg shareTunnelConfig) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if cfg.Mode == "" {
		cfg.Mode = shareModeQuick
	}
	if cfg.Mode == shareModeQuick && cfg.PublicURL == "" && cfg.Token == "" && !cfg.Capture {
		delete(st.items, site)
	} else {
		st.items[site] = cfg
	}
	data, err := json.MarshalIndent(st.items, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func shareContainerNames(site string) (tunnelName, proxyName, serviceURL string) {
	slug := strings.Trim(shareNameRe.ReplaceAllString(strings.ToLower(site), "-"), "-")
	if slug == "" {
		slug = "site"
	}
	tunnelName = "sld-share-" + slug
	proxyName = tunnelName + "-proxy"
	serviceURL = "http://" + proxyName + ":8080"
	return tunnelName, proxyName, serviceURL
}

func normalizeNamedPublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("public URL is required for a named Cloudflare tunnel (e.g. https://dev.yourdomain.com)")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	raw = strings.TrimRight(raw, "/")
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid public URL: %w", err)
	}
	if u.Scheme != "https" {
		return "", errors.New("public URL must use https://")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("public URL should be a hostname only, e.g. https://dev.yourdomain.com (no path or query string)")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", errors.New("public URL must be a real public domain (not localhost)")
	}
	return "https://" + strings.ToLower(u.Host), nil
}

func validateTunnelToken(tok string) (string, error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", nil
	}
	for _, r := range tok {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errors.New("tunnel token must not contain spaces or line breaks")
		}
	}
	return tok, nil
}

func shortHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// shareKey returns the canonical Share target key for a project's app.
// The primary app (index 0) keeps the bare project name for backwards
// compatibility with existing containers and saved tunnel configs; secondary apps
// in multi-app projects use "<project>/<app>".
func shareKey(projectName string, appIndex int, appName string) string {
	if appIndex == 0 || appName == "" {
		return projectName
	}
	return projectName + "/" + appName
}

// shareTarget resolves a site name, "<project>/<app>", app domain, or project
// id to the project, app, and canonical share key.
func (s *Server) shareTarget(site string) (v2.ScanResult, v2.AppInfo, string, bool) {
	results, err := s.scan(false)
	if err != nil {
		return v2.ScanResult{}, v2.AppInfo{}, "", false
	}
	// First pass: exact app target ("<project>/<app>", canonical key, or domain).
	for _, res := range results {
		for i, app := range res.AppList {
			key := shareKey(res.Name, i, app.Name)
			if site == key || site == app.Domain || (app.Name != "" && site == res.Name+"/"+app.Name) {
				return res, app, key, true
			}
		}
	}
	// Second pass: project name or project identity -> primary app.
	for _, res := range results {
		if len(res.AppList) == 0 {
			continue
		}
		id, _ := s.opts.Env.ProjectIdentity(res.Root)
		if res.Name == site || (id != nil && id.ID == site) {
			return res, res.AppList[0], shareKey(res.Name, 0, res.AppList[0].Name), true
		}
	}
	return v2.ScanResult{}, v2.AppInfo{}, "", false
}

func (s *Server) shareContainers(ctx context.Context) ([]*reconcile.ActualContainer, error) {
	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	var out []*reconcile.ActualContainer
	for _, c := range all {
		if c.Labels[shareLabel] != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

// removeShareProxies removes the rewriting proxies of a shared project.
func (s *Server) removeShareProxies(ctx context.Context, site string) error {
	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return err
	}
	for _, c := range all {
		if c.Labels[shareProxyLabel] == site {
			if err := s.opts.Engine.RemoveContainer(ctx, c.ID, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeSite(r *http.Request) string {
	var req struct {
		Site string `json:"site"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	return req.Site
}

func (s *Server) handleShareConfigs(w http.ResponseWriter, r *http.Request) {
	saved := s.shareTunnels.All()
	type targetMeta struct {
		appName string
		domain  string
	}
	targets := map[string]targetMeta{}
	for name := range saved {
		targets[name] = targetMeta{}
	}
	if results, err := s.scan(false); err == nil {
		for _, res := range results {
			if res.Name == "" || res.Status == "undetected" {
				continue
			}
			if len(res.AppList) == 0 {
				targets[res.Name] = targetMeta{}
				continue
			}
			for i, app := range res.AppList {
				key := shareKey(res.Name, i, app.Name)
				targets[key] = targetMeta{appName: app.Name, domain: app.Domain}
			}
		}
	}
	out := make([]shareConfigView, 0, len(targets))
	for name, meta := range targets {
		cfg := saved[name]
		mode := cfg.Mode
		if mode == "" {
			mode = shareModeQuick
		}
		_, _, svcURL := shareContainerNames(name)
		out = append(out, shareConfigView{
			SiteName:      name,
			AppName:       meta.appName,
			Domain:        meta.domain,
			Mode:          mode,
			PublicURL:     cfg.PublicURL,
			HasToken:      cfg.Token != "",
			Capture:       cfg.Capture,
			ServiceURL:    svcURL,
			HasBasicAuth:  cfg.BasicAuthUser != "" && cfg.BasicAuthPass != "",
			BasicAuthUser: cfg.BasicAuthUser,
			IPAllowlist:   cfg.IPAllowlist,
			CustomHeaders: cfg.CustomHeaders,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SiteName < out[j].SiteName })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleShareSaveConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Site           string             `json:"site"`
		Mode           string             `json:"mode"`
		PublicURL      string             `json:"public_url"`
		Token          string             `json:"token"`
		ClearToken     bool               `json:"clear_token"`
		BasicAuthUser  *string            `json:"basic_auth_user"`
		BasicAuthPass  *string            `json:"basic_auth_pass"`
		ClearBasicAuth bool               `json:"clear_basic_auth"`
		IPAllowlist    *[]string          `json:"ip_allowlist"`
		CustomHeaders  *map[string]string `json:"custom_headers"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	site := strings.TrimSpace(req.Site)
	if site == "" {
		writeError(w, http.StatusBadRequest, "site is required")
		return
	}
	var appName, domain string
	if _, app, key, ok := s.shareTarget(site); ok {
		site = key
		appName = app.Name
		domain = app.Domain
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = shareModeQuick
	}
	if mode != shareModeQuick && mode != shareModeNamed {
		writeError(w, http.StatusBadRequest, "mode must be 'quick' or 'named'")
		return
	}

	existing := s.shareTunnels.Get(site)
	next := shareTunnelConfig{
		Mode:          mode,
		PublicURL:     existing.PublicURL,
		Token:         existing.Token,
		Capture:       existing.Capture,
		BasicAuthUser: existing.BasicAuthUser,
		BasicAuthPass: existing.BasicAuthPass,
		IPAllowlist:   existing.IPAllowlist,
		CustomHeaders: existing.CustomHeaders,
	}

	if req.ClearBasicAuth {
		next.BasicAuthUser = ""
		next.BasicAuthPass = ""
	} else {
		if req.BasicAuthUser != nil {
			u := strings.TrimSpace(*req.BasicAuthUser)
			if strings.ContainsAny(u, ":\r\n") {
				writeError(w, http.StatusBadRequest, "basic_auth_user cannot contain ':' or newlines")
				return
			}
			next.BasicAuthUser = u
		}
		if req.BasicAuthPass != nil && *req.BasicAuthPass != "" {
			if strings.ContainsAny(*req.BasicAuthPass, "\r\n") {
				writeError(w, http.StatusBadRequest, "basic_auth_pass cannot contain newlines")
				return
			}
			next.BasicAuthPass = *req.BasicAuthPass
		}
		if next.BasicAuthUser == "" {
			next.BasicAuthPass = ""
		} else if next.BasicAuthPass == "" {
			writeError(w, http.StatusBadRequest, "basic_auth_pass is required when basic_auth_user is set")
			return
		}
	}

	if req.IPAllowlist != nil {
		cleanIPs := []string{}
		seen := map[string]bool{}
		for _, raw := range *req.IPAllowlist {
			entry := strings.TrimSpace(raw)
			if entry == "" || seen[entry] {
				continue
			}
			if _, _, cidrErr := net.ParseCIDR(entry); cidrErr != nil && net.ParseIP(entry) == nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid IP or CIDR in ip_allowlist: %q", entry))
				return
			}
			seen[entry] = true
			cleanIPs = append(cleanIPs, entry)
		}
		next.IPAllowlist = cleanIPs
	}

	if req.CustomHeaders != nil {
		cleanHdrs := map[string]string{}
		for k, v := range *req.CustomHeaders {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k == "" {
				continue
			}
			if !shareHeaderNameRe.MatchString(k) || len(k) > 64 {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid header name %q", k))
				return
			}
			if strings.EqualFold(k, "Host") {
				writeError(w, http.StatusBadRequest, "cannot override Host header via custom_headers")
				return
			}
			if len(v) > 512 || strings.ContainsAny(v, "\r\n\"';$") {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid value for header %q", k))
				return
			}
			cleanHdrs[k] = v
		}
		next.CustomHeaders = cleanHdrs
	}

	if req.ClearToken {
		next.Token = ""
		if mode == shareModeQuick && strings.TrimSpace(req.PublicURL) == "" {
			next.PublicURL = ""
		}
	}
	if tok, err := validateTunnelToken(req.Token); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if tok != "" {
		next.Token = tok
	}

	if mode == shareModeNamed {
		normURL, err := normalizeNamedPublicURL(req.PublicURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next.PublicURL = normURL
		if next.Token == "" {
			writeError(w, http.StatusBadRequest, "Cloudflare tunnel token is required for a named tunnel")
			return
		}
	} else if strings.TrimSpace(req.PublicURL) != "" {
		normURL, err := normalizeNamedPublicURL(req.PublicURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next.PublicURL = normURL
	}

	if err := s.shareTunnels.Save(site, next); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, _, svcURL := shareContainerNames(site)
	writeJSON(w, http.StatusOK, shareConfigView{
		SiteName:      site,
		AppName:       appName,
		Domain:        domain,
		Mode:          next.Mode,
		PublicURL:     next.PublicURL,
		HasToken:      next.Token != "",
		Capture:       next.Capture,
		ServiceURL:    svcURL,
		HasBasicAuth:  next.BasicAuthUser != "" && next.BasicAuthPass != "",
		BasicAuthUser: next.BasicAuthUser,
		IPAllowlist:   next.IPAllowlist,
		CustomHeaders: next.CustomHeaders,
	})
}

func (s *Server) handleShareStart(w http.ResponseWriter, r *http.Request) {
	site := decodeSite(r)
	project, app, key, ok := s.shareTarget(site)
	if !ok {
		writeError(w, http.StatusNotFound, "no project or app named "+site)
		return
	}
	ctx := r.Context()
	// A tunnel to a stopped project only ever answers 404, publicly.
	if v := s.view(ctx, project); v.Status != "running" && v.Status != "partial" {
		writeError(w, http.StatusConflict, project.Name+" is not running; start it before sharing it")
		return
	}
	site = key // primary app uses project name; secondary apps use "<project>/<app>"
	domain := app.Domain
	cfg := s.shareTunnels.Get(site)
	if cfg.Mode == shareModeNamed && (cfg.Token == "" || cfg.PublicURL == "") {
		writeError(w, http.StatusBadRequest, "named tunnel is missing a public URL or Cloudflare tunnel token; configure it first")
		return
	}

	proxyConf := shareProxyConfigFull(domain, s.opts.Env.HTTPPort(), s.opts.Env.HTTPSPort(), cfg)
	proxyHash := shortHash(proxyConf)
	tunnelCfgHash := shortHash(cfg.Mode, cfg.PublicURL, cfg.Token)

	existing, err := s.shareContainers(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A running tunnel is reused only together with an up-to-date running proxy
	// and matching mode/config (so port changes or token updates recreate it).
	proxyUp := false
	if all, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
		for _, c := range all {
			proxyUp = proxyUp || (c.Labels[shareProxyLabel] == site && c.State == "running" && c.Labels[shareProxyHashLabel] == proxyHash)
		}
	}
	for _, c := range existing {
		cMode := c.Labels[shareModeLabel]
		if cMode == "" {
			cMode = shareModeQuick
		}
		sameConfig := cMode == cfg.Mode && c.Labels[shareConfigHashLabel] == tunnelCfgHash
		if c.Labels[shareLabel] == site && c.State == "running" && proxyUp && sameConfig {
			if cfg.Mode == shareModeNamed {
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": cfg.PublicURL, "mode": shareModeNamed})
				return
			}
			if u := s.tunnelURLOf(ctx, c.ID, 15*time.Second); u != "" {
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": u, "mode": shareModeQuick})
				return
			}
		}
		if c.Labels[shareLabel] == site {
			_ = s.opts.Engine.RemoveContainer(ctx, c.ID, true)
		}
	}
	_ = s.removeShareProxies(ctx, site)

	name, proxyName, _ := shareContainerNames(site)
	// Tunnels created before they carried the SLD label are not listed above;
	// a stopped one still holds the name, so remove it (and its proxy) by name.
	for _, n := range []string{name, proxyName} {
		if info, err := s.opts.Engine.InspectContainer(ctx, n); err == nil && info.Config != nil &&
			(info.Config.Labels[shareLabel] != "" || info.Config.Labels[shareProxyLabel] != "") {
			_ = s.opts.Engine.RemoveContainer(ctx, info.ID, true)
		}
	}

	// The proxy gives the router the project's Host, preserves forwarded headers
	// for backend callback URLs, and rewrites local URLs to the public host.
	proxyID, err := s.startShareProxy(ctx, site, proxyName, proxyConf, cfg.Capture)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	desired := &reconcile.DesiredContainer{
		Name:     name,
		Image:    cloudflaredImage,
		Networks: []string{orchestrate.GlobalNetwork},
		// The SLD label makes the tunnel visible to ListAllContainers, so status,
		// stop and the cleanup above find it.
		Labels: map[string]string{
			docker.LabelSLD:      "true",
			shareLabel:           site,
			shareDomainLabel:     domain,
			shareModeLabel:       cfg.Mode,
			shareConfigHashLabel: tunnelCfgHash,
		},
	}
	if cfg.Mode == shareModeNamed {
		desired.Cmd = []string{"tunnel", "--no-autoupdate", "run"}
		desired.Environment = map[string]string{"TUNNEL_TOKEN": cfg.Token}
		desired.Labels[shareURLLabel] = cfg.PublicURL
	} else {
		desired.Cmd = []string{"tunnel", "--no-autoupdate", "--url", "http://" + proxyName + ":8080"}
	}

	id, err := s.startShareContainer(ctx, desired)
	if err != nil {
		_ = s.opts.Engine.RemoveContainer(context.Background(), proxyID, true)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if cfg.Mode == shareModeNamed {
		if err := s.waitNamedTunnelReady(ctx, id, namedReadyWait); err != nil {
			_ = s.opts.Engine.RemoveContainer(context.Background(), id, true)
			_ = s.opts.Engine.RemoveContainer(context.Background(), proxyID, true)
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": cfg.PublicURL, "mode": shareModeNamed})
		return
	}

	u := s.tunnelURLOf(ctx, id, quickReadyWait)
	if u == "" {
		_ = s.opts.Engine.RemoveContainer(context.Background(), id, true)
		_ = s.opts.Engine.RemoveContainer(context.Background(), proxyID, true)
		writeError(w, http.StatusGatewayTimeout, "the tunnel did not report a public URL (is the internet reachable from Docker?)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": u, "mode": shareModeQuick})
}

// startShareProxy creates and starts the nginx proxy between the tunnel and
// the router. With capture, its JSON access log carries request bodies that
// followShareCaptures reads.
func (s *Server) startShareProxy(ctx context.Context, site, proxyName, proxyConf string, capture bool) (string, error) {
	labels := map[string]string{
		docker.LabelSLD:     "true",
		shareProxyLabel:     site,
		shareProxyHashLabel: shortHash(proxyConf),
	}
	if capture {
		labels[shareCaptureLabel] = "true"
	}
	return s.startShareContainer(ctx, &reconcile.DesiredContainer{
		Name:     proxyName,
		Image:    shareProxyImage,
		Cmd:      []string{"sh", "-c", "cat > /etc/nginx/conf.d/default.conf <<'SLD_EOF'\n" + proxyConf + "SLD_EOF\nexec nginx -g 'daemon off;'"},
		Networks: []string{orchestrate.GlobalNetwork},
		Labels:   labels,
	})
}

func (s *Server) startShareContainer(ctx context.Context, desired *reconcile.DesiredContainer) (string, error) {
	id, err := s.opts.Engine.CreateContainer(ctx, desired)
	if err != nil {
		return "", err
	}
	if err := s.opts.Engine.StartContainer(ctx, id); err != nil {
		_ = s.opts.Engine.RemoveContainer(ctx, id, true)
		return "", err
	}
	return id, nil
}

// shareProxyConfig is the nginx config between the tunnel and the router.
// Apps build absolute URLs from the Host they are served on (Laravel's asset()
// and url(), redirects, canonical links...). The router needs the project's
// local Host to route, so the app would print http://<project>.localhost/...
// (or :8888 / :8443 when non-default router ports are active) links that a
// visitor's browser cannot load. nginx sends the local Host upstream, passes
// X-Forwarded-Host / Proto / Port so backends generate public callback URLs,
// and rewrites local URLs, redirects and cookie domains to the public https
// host. Upstream compression is turned off so bodies can be rewritten.
func shareProxyConfig(domain string, httpPort, httpsPort int) string {
	return shareProxyConfigWithCapture(domain, httpPort, httpsPort, false)
}

// shareCaptureHeaders are the webhook signature / delivery headers the
// capture log records (nginx variable suffix -> header name). Authorization
// and cookies are deliberately left out.
var shareCaptureHeaders = []string{
	"stripe-signature",
	"x-paystack-signature",
	"x-hub-signature-256", "x-hub-signature", "x-github-event", "x-github-delivery",
	"x-shopify-hmac-sha256", "x-shopify-topic", "x-shopify-shop-domain",
	"x-twilio-signature",
	"x-slack-signature", "x-slack-request-timestamp",
	"svix-id", "svix-timestamp", "svix-signature",
	"webhook-id", "webhook-timestamp", "webhook-signature",
	"x-razorpay-signature",
	"verif-hash",
	"paypal-transmission-id", "paypal-transmission-time", "paypal-transmission-sig", "paypal-cert-url", "paypal-auth-algo",
	"x-signature", "x-webhook-signature", "x-event-type", "x-request-id",
}

// shareCaptureLogFormat is an nginx log_format (escape=json) that writes one
// JSON object per captured request. Bodies are only available when nginx
// buffered them in memory (client_body_buffer_size), so larger ones show as
// empty with a non-zero content length.
func shareCaptureLogFormat() string {
	var h strings.Builder
	for i, name := range shareCaptureHeaders {
		if i > 0 {
			h.WriteString(",")
		}
		fmt.Fprintf(&h, `"%s":"$http_%s"`, name, strings.ReplaceAll(name, "-", "_"))
	}
	return `log_format sld_capture escape=json '{"sld_capture":1,"time":"$time_iso8601","method":"$request_method",` +
		`"uri":"$request_uri","status":"$status","duration":"$request_time","public_host":"$host",` +
		`"content_type":"$content_type","content_length":"$content_length","user_agent":"$http_user_agent",` +
		`"body":"$request_body","headers":{` + h.String() + `}}';`
}

// shareProxyConfigWithCapture is shareProxyConfig, optionally logging every
// non-GET/HEAD/OPTIONS request (webhooks, form posts) with its body to stdout.
func shareProxyConfigWithCapture(domain string, httpPort, httpsPort int, capture bool) string {
	return shareProxyConfigFull(domain, httpPort, httpsPort, shareTunnelConfig{Capture: capture})
}

// shareProxyConfigFull generates the nginx config for a Share tunnel proxy
// including capture logging and ngrok Pro-style Access Gate policies (Basic Auth,
// IP allowlist, and custom upstream headers).
func shareProxyConfigFull(domain string, httpPort, httpsPort int, cfg shareTunnelConfig) string {
	capture := cfg.Capture
	d := strings.ReplaceAll(domain, ".", `\.`)
	var subs strings.Builder
	type portRule struct {
		scheme string
		port   int
	}
	var portRules []portRule
	if httpPort > 0 && httpPort != 80 {
		portRules = append(portRules, portRule{"http", httpPort})
	}
	if httpsPort > 0 && httpsPort != 443 {
		portRules = append(portRules, portRule{"https", httpsPort})
	}
	// Strip explicit non-default ports BEFORE portless rules so
	// https://app.localhost:8443/cb becomes https://$host/cb (not :8443).
	for _, pr := range portRules {
		fmt.Fprintf(&subs, "        sub_filter '%s://%s:%d' 'https://$host';\n", pr.scheme, domain, pr.port)
		fmt.Fprintf(&subs, "        sub_filter '%s:\\\\/\\\\/%s:%d' 'https:\\\\/\\\\/$host';\n", pr.scheme, domain, pr.port)
	}
	seenPort := map[int]bool{}
	for _, pr := range portRules {
		if !seenPort[pr.port] {
			seenPort[pr.port] = true
			fmt.Fprintf(&subs, "        sub_filter '//%s:%d' '//$host';\n", domain, pr.port)
		}
	}
	for _, scheme := range []string{"http", "https"} {
		fmt.Fprintf(&subs, "        sub_filter '%s://%s' 'https://$host';\n", scheme, domain)
		// JSON-escaped URLs (Inertia page props, @json, Livewire snapshots).
		fmt.Fprintf(&subs, "        sub_filter '%s:\\\\/\\\\/%s' 'https:\\\\/\\\\/$host';\n", scheme, domain)
	}
	fmt.Fprintf(&subs, "        sub_filter '//%s' '//$host';\n", domain)

	head := ""
	var serverExtra, locPrefix, customHdrs strings.Builder
	if capture {
		head = "map $request_method $sld_capture {\n    default 1;\n    GET 0;\n    HEAD 0;\n    OPTIONS 0;\n}\n" +
			shareCaptureLogFormat() + "\n"
		serverExtra.WriteString("    client_body_buffer_size 1m;\n    client_body_in_single_buffer on;\n")
		serverExtra.WriteString("    access_log /dev/stdout sld_capture if=$sld_capture;\n")
	}

	// IP Allowlist (trust CF-Connecting-IP from internal Docker bridge / cloudflared).
	if len(cfg.IPAllowlist) > 0 {
		serverExtra.WriteString("    set_real_ip_from 10.0.0.0/8;\n")
		serverExtra.WriteString("    set_real_ip_from 172.16.0.0/12;\n")
		serverExtra.WriteString("    set_real_ip_from 192.168.0.0/16;\n")
		serverExtra.WriteString("    set_real_ip_from 127.0.0.1;\n")
		serverExtra.WriteString("    real_ip_header CF-Connecting-IP;\n")
		serverExtra.WriteString("    real_ip_recursive on;\n")
		for _, ip := range cfg.IPAllowlist {
			fmt.Fprintf(&locPrefix, "        allow %s;\n", ip)
		}
		locPrefix.WriteString("        deny all;\n")
	}

	// Basic Auth gate (zero external htpasswd files; pure Base64 comparison).
	// Uses error_page + named location so WWW-Authenticate is reliably emitted on 401.
	basicAuthLoc := ""
	if cfg.BasicAuthUser != "" && cfg.BasicAuthPass != "" {
		b64 := base64.StdEncoding.EncodeToString([]byte(cfg.BasicAuthUser + ":" + cfg.BasicAuthPass))
		locPrefix.WriteString("        error_page 401 = @sld_basic_auth;\n")
		fmt.Fprintf(&locPrefix, "        if ($http_authorization != \"Basic %s\") {\n            return 401;\n        }\n", b64)
		basicAuthLoc = "    location @sld_basic_auth {\n        add_header WWW-Authenticate 'Basic realm=\"SLD Share\"' always;\n        return 401 \"Unauthorized\\n\";\n    }\n"
	}

	// Custom upstream request headers.
	if len(cfg.CustomHeaders) > 0 {
		keys := make([]string, 0, len(cfg.CustomHeaders))
		for k := range cfg.CustomHeaders {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&customHdrs, "        proxy_set_header %s \"%s\";\n", k, cfg.CustomHeaders[k])
		}
	}

	return head + fmt.Sprintf(`server {
    listen 8080;
    client_max_body_size 100m;
%s%s    location / {
%s        proxy_pass http://%s:80;
        proxy_http_version 1.1;
        proxy_set_header Host %s;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header X-Forwarded-Port 443;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Accept-Encoding "";
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $http_connection;
%s        proxy_read_timeout 300s;
        proxy_redirect ~^https?://%s(?::\d+)?(.*)$ https://$host$1;
        proxy_cookie_domain %s $host;
        sub_filter_types *;
        sub_filter_once off;
%s    }
}
`, serverExtra.String(), basicAuthLoc, locPrefix.String(), orchestrate.RouterContainer, domain, customHdrs.String(), d, domain, subs.String())
}

// tunnelURLOf reads the public URL cloudflared prints when the tunnel is up.
func (s *Server) tunnelURLOf(ctx context.Context, id string, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		if u := s.scanLogsFor(ctx, id); u != "" {
			return u
		}
		if time.Now().After(deadline) {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(sharePollInterval):
		}
	}
}

// waitNamedTunnelReady waits for cloudflared (with TUNNEL_TOKEN) to register a
// connection to Cloudflare, or fails fast if the token is rejected or the
// container exits.
func (s *Server) waitNamedTunnelReady(ctx context.Context, id string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		lines := s.readLogLines(ctx, id)
		for _, line := range lines {
			lower := strings.ToLower(line)
			if strings.Contains(lower, "registered tunnel connection") {
				return nil
			}
			for _, bad := range shareTunnelErrTokens {
				if strings.Contains(lower, bad) {
					return fmt.Errorf("Cloudflare rejected the tunnel token: %s", strings.TrimSpace(line))
				}
			}
		}
		if info, err := s.opts.Engine.InspectContainer(ctx, id); err == nil && info.State != nil && info.State.Status != "" && info.State.Status != "running" && info.State.Status != "created" {
			detail := lastNonEmptyLine(lines)
			if detail != "" {
				return fmt.Errorf("cloudflared exited: %s", detail)
			}
			return fmt.Errorf("cloudflared exited with status %s (check the tunnel token)", info.State.Status)
		}
		if time.Now().After(deadline) {
			return errors.New("named Cloudflare tunnel did not register a connection in time (check your token and internet connection)")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sharePollInterval):
		}
	}
}

func lastNonEmptyLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}

func (s *Server) readLogLines(ctx context.Context, id string) []string {
	rc, err := s.opts.Engine.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: "200"})
	if err != nil {
		return nil
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	var lines []string
	sc := bufio.NewScanner(pr)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines
}

func (s *Server) scanLogsFor(ctx context.Context, id string) string {
	for _, line := range s.readLogLines(ctx, id) {
		if u := tunnelURL.FindString(line); u != "" {
			return u
		}
	}
	return ""
}

func (s *Server) handleShareStop(w http.ResponseWriter, r *http.Request) {
	site := decodeSite(r)
	if _, _, key, ok := s.shareTarget(site); ok {
		site = key
	}
	containers, err := s.shareContainers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, c := range containers {
		if c.Labels[shareLabel] == site {
			if err := s.opts.Engine.RemoveContainer(r.Context(), c.ID, true); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	if err := s.removeShareProxies(r.Context(), site); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleShareStatus(w http.ResponseWriter, r *http.Request) {
	containers, err := s.shareContainers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tunnels := []tunnelView{}
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		mode := c.Labels[shareModeLabel]
		if mode == "" {
			mode = shareModeQuick
		}
		pubURL := c.Labels[shareURLLabel]
		if mode != shareModeNamed || pubURL == "" {
			pubURL = s.scanLogsFor(r.Context(), c.ID)
		}
		v := tunnelView{
			SiteName:  c.Labels[shareLabel],
			Domain:    c.Labels[shareDomainLabel],
			PublicURL: pubURL,
			Mode:      mode,
		}
		if info, err := s.opts.Engine.InspectContainer(r.Context(), c.ID); err == nil && info.State != nil {
			v.StartedAt, _ = time.Parse(time.RFC3339Nano, info.State.StartedAt)
		}
		tunnels = append(tunnels, v)
	}
	sort.Slice(tunnels, func(i, j int) bool { return tunnels[i].SiteName < tunnels[j].SiteName })
	writeJSON(w, http.StatusOK, tunnels)
}
