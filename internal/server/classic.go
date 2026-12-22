package server

// The endpoints behind the original dashboard pages (overview, sites,
// services, doctor, settings, metrics). V1 answered them from the host
// daemon (nginx, php-fpm, dnsmasq, state.json); here they are answered from
// Docker and the workspace scan, so the pages keep working in the SLD image.

import (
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
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/mem"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/detect"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

const composeProjectLabel = "com.docker.compose.project"
const composeServiceLabel = "com.docker.compose.service"

func (s *Server) registerClassic(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/sites", s.handleSites)
	mux.HandleFunc("POST /api/sites/update", s.handleSiteUpdate)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)

	// "Remove from SLD" = put a .sldignore in the folder; adding back removes it.
	mux.HandleFunc("POST /api/ignore", s.handleIgnore(true))
	mux.HandleFunc("POST /api/forget", s.handleIgnore(true))
	mux.HandleFunc("POST /api/unignore", s.handleIgnore(false))
	mux.HandleFunc("POST /api/unlink", s.handleUnlink)
	mux.HandleFunc("POST /api/park", s.handlePark)
	mux.HandleFunc("POST /api/link", s.handlePark)

	mux.HandleFunc("POST /api/secure", s.handleSecure)
	mux.HandleFunc("POST /api/unsecure", s.handleSecure)
	mux.HandleFunc("POST /api/restart", s.handleRestartRouter)
	mux.HandleFunc("POST /api/php", s.handlePHPSwitch)
	mux.HandleFunc("GET /api/php/versions", s.handlePHPVersions)

	mux.HandleFunc("GET /api/services", s.handleServices)
	mux.HandleFunc("GET /api/status", s.handleServices)
	mux.HandleFunc("POST /api/services/control", s.handleServiceControl)
	mux.HandleFunc("GET /api/system/doctor", s.handleDoctor)
	mux.HandleFunc("GET /api/metrics", s.handleMetrics)
}

// --- state & sites ---

// classicSite is a project in the shape of the original Sites page.
type classicSite struct {
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	Domain     string   `json:"domain"`
	PHPVersion string   `json:"phpVersion,omitempty"`
	Secure     bool     `json:"secure"`
	Type       string   `json:"type"` // "parked" (found in a workspace) or "docker" (compose stack)
	Tags       []string `json:"tags,omitempty"`
	Category   string   `json:"category,omitempty"`
	URL        string   `json:"url,omitempty"`
	ID         string   `json:"id,omitempty"`
	Status     string   `json:"status,omitempty"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	results, _ := s.scan(false)
	secure := false
	for _, res := range results {
		secure = secure || res.TLS
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tld":          config.DefaultTLD(),
		"paths":        s.opts.Workspaces,
		"links":        map[string]string{},
		"services":     map[string]string{},
		"certificates": []string{},
		"php_version":  config.SupportedPHPVersions[len(config.SupportedPHPVersions)-1],
		"secure":       secure,
		"port":         fmt.Sprint(s.opts.Env.HTTPPort()),
	})
}

func (s *Server) handleSites(w http.ResponseWriter, r *http.Request) {
	results, err := s.scan(r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	meta := s.settings.Get().SiteMeta
	sites := []classicSite{}
	for _, res := range results {
		if res.Status == "undetected" || len(res.AppList) == 0 {
			continue
		}
		view := s.view(r.Context(), res)
		app := res.AppList[0]
		site := classicSite{
			Name:   res.Name,
			Path:   res.Root,
			Domain: app.Domain,
			Secure: res.TLS,
			Type:   "parked",
			URL:    s.opts.Env.SiteURL(app.Domain, res.TLS),
			ID:     view.ID,
			Status: view.Status,
		}
		for _, a := range res.AppList {
			if a.Runtime == "php" && site.PHPVersion == "" {
				site.PHPVersion = a.Version
			}
			if a.Runtime == "compose" {
				site.Type = "docker"
			}
		}
		if m, ok := meta[site.Domain]; ok {
			site.Tags, site.Category = m.Tags, m.Category
		}
		sites = append(sites, site)
	}
	sort.Slice(sites, func(i, j int) bool {
		ni, nj := strings.ToLower(sites[i].Name), strings.ToLower(sites[j].Name)
		if ni != nj {
			return ni < nj
		}
		return strings.ToLower(sites[i].Path) < strings.ToLower(sites[j].Path)
	})
	writeJSON(w, http.StatusOK, sites)
}

func (s *Server) handleSiteUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domain   string   `json:"domain"`
		Tags     []string `json:"tags"`
		Category string   `json:"category"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil || req.Domain == "" {
		writeError(w, http.StatusBadRequest, "domain is required")
		return
	}
	_, err := s.settings.Update(func(st *Settings) {
		if st.SiteMeta == nil {
			st.SiteMeta = map[string]SiteMeta{}
		}
		st.SiteMeta[req.Domain] = SiteMeta{Tags: req.Tags, Category: req.Category}
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if _, err := s.scan(true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// --- adding / removing projects ---

// canonicalizePath resolves symlinks on path or, if path does not exist yet,
// on its deepest existing ancestor so symlink escapes cannot bypass workspace checks.
func canonicalizePath(abs string) string {
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolved}, tail...)...)
		}
	}
}

// inWorkspace resolves path (including symlinks) and checks it lies inside a workspace folder.
func (s *Server) inWorkspace(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolvedAbs := canonicalizePath(abs)
	for _, ws := range s.opts.Workspaces {
		wsAbs, err := filepath.Abs(ws)
		if err != nil {
			continue
		}
		resolvedWS := canonicalizePath(wsAbs)
		if rel, err := filepath.Rel(resolvedWS, resolvedAbs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return resolvedAbs, nil
		}
	}
	return "", fmt.Errorf("%s is outside the workspace (%s). SLD finds projects in the workspace folders mounted into it",
		path, strings.Join(s.opts.Workspaces, ", "))
}

func (s *Server) handleIgnore(ignore bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req)
		path, err := s.inWorkspace(req.Path)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := setIgnored(path, ignore); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.invalidateScan()
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	}
}

// setIgnored adds or removes the .sldignore marker of a folder.
func setIgnored(dir string, ignore bool) error {
	marker := filepath.Join(dir, detect.IgnoreFile)
	if ignore {
		return os.WriteFile(marker, []byte("# Hidden from SLD. Delete this file to show the project again.\n"), 0o644)
	}
	if _, err := os.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		return nil // nothing to remove (also on read-only mounts)
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Server) handleUnlink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req)
	results, err := s.scan(false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, res := range results {
		if res.Name == req.Name {
			// A parked/linked project is unlinked; any other project is hidden.
			if removed, err := s.unpark(res.Root); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			} else if removed != "" {
				s.invalidateScan()
				writeJSON(w, http.StatusOK, map[string]any{"success": true})
				return
			}
			if err := setIgnored(res.Root, true); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			s.invalidateScan()
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
			return
		}
	}
	writeError(w, http.StatusNotFound, "no project named "+req.Name)
}

// handlePark covers V1's park and link: the folder (one project, or a folder
// of projects) is recorded as parked so its projects are detected even
// without Docker files, and shown again if it was hidden.
func (s *Server) handlePark(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req)
	path, err := s.inWorkspace(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := setIgnored(path, false); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.park(path); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.scan(true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Projects in this folder are now detected and listed on the Projects page"})
}

func (s *Server) handleSecure(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusConflict,
		"HTTPS is set per project: open Projects, then the project's settings (domain.tls in .sld/config.yaml)")
}

func (s *Server) handlePHPSwitch(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusConflict,
		"Each project has its own PHP version (apps.<name>.version in .sld/config.yaml); there is no global PHP to switch")
}

func (s *Server) handlePHPVersions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, config.SupportedPHPVersions)
}

// --- services ---

// infraService is a container SLD itself runs: the router, the bundled
// stack's services (databases, mail ...) and plugin containers.
type infraService struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
	Version string `json:"version,omitempty"`
	State   string `json:"state,omitempty"`
	Kind    string `json:"kind,omitempty"` // router, stack, plugin
	id      string
}

// selfComposeProject is the compose project SLD was started from ("" when
// not started by compose), whose other services SLD shows as its own.
func (s *Server) selfComposeProject(ctx context.Context) string {
	if !s.opts.Env.InContainer() || s.opts.Env.ContainerID() == "" {
		return ""
	}
	info, err := s.opts.Engine.InspectContainer(ctx, s.opts.Env.ContainerID())
	if err != nil || info.Config == nil {
		return ""
	}
	return info.Config.Labels[composeProjectLabel]
}

func (s *Server) infraServices(ctx context.Context) ([]infraService, error) {
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	stack := s.selfComposeProject(ctx)
	selfID := s.opts.Env.ContainerID()
	var out []infraService
	for _, c := range containers {
		if selfID != "" && strings.HasPrefix(c.ID, selfID) {
			continue
		}
		svc := infraService{Running: c.State == "running", State: c.State, Version: imageTag(c.Image), id: c.ID}
		switch {
		case c.Name == orchestrate.RouterContainer:
			svc.Name, svc.Kind = "router", "router"
		case c.Name == orchestrate.DNSContainer:
			svc.Name, svc.Kind = "dns", "dns"
		case c.Labels[pluginLabel] != "":
			svc.Name, svc.Kind = c.Labels[pluginLabel], "plugin"
		case stack != "" && c.Labels[composeProjectLabel] == stack:
			svc.Name, svc.Kind = c.Labels[composeServiceLabel], "stack"
		default:
			continue
		}
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind > out[j].Kind // router, stack, plugin
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func imageTag(image string) string {
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return "latest"
}

func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	services, err := s.infraServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if services == nil {
		services = []infraService{}
	}
	writeJSON(w, http.StatusOK, services)
}

func (s *Server) handleServiceControl(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Action  string `json:"action"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	services, err := s.infraServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, svc := range services {
		if !strings.EqualFold(svc.Name, req.Service) {
			continue
		}
		if err := s.controlContainer(r.Context(), svc.id, req.Action); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	writeError(w, http.StatusNotFound, "unknown service "+req.Service)
}

func (s *Server) controlContainer(ctx context.Context, id, action string) error {
	switch action {
	case "start":
		return s.opts.Engine.StartContainer(ctx, id)
	case "stop":
		return s.opts.Engine.StopContainer(ctx, id, 10)
	case "restart":
		if err := s.opts.Engine.StopContainer(ctx, id, 10); err != nil {
			return err
		}
		return s.opts.Engine.StartContainer(ctx, id)
	}
	return fmt.Errorf("unknown action %q (start, stop or restart)", action)
}

// handleRestartRouter is the dashboard's "restart" button: it restarts the
// router, which reloads every route.
func (s *Server) handleRestartRouter(w http.ResponseWriter, r *http.Request) {
	services, err := s.infraServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, svc := range services {
		if svc.Kind == "router" {
			if err := s.controlContainer(r.Context(), svc.id, "restart"); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Router restarted"})
			return
		}
	}
	writeError(w, http.StatusConflict, "the router is not set up yet: run the setup first")
}

// --- doctor ---

type healthCheck struct {
	Name      string `json:"name"`
	Status    string `json:"status"` // pass, warn, fail
	Message   string `json:"message"`
	Fixable   bool   `json:"fixable,omitempty"`
	FixAction string `json:"fix_action,omitempty"`
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.doctor(r.Context()))
}

func (s *Server) doctor(ctx context.Context) []healthCheck {
	env := s.opts.Env
	var checks []healthCheck
	add := func(name, status, msg string) {
		checks = append(checks, healthCheck{Name: name, Status: status, Message: msg})
	}
	addFix := func(name, status, msg, action string) {
		checks = append(checks, healthCheck{Name: name, Status: status, Message: msg, Fixable: true, FixAction: action})
	}

	dockerOK := s.opts.Engine.Ping(ctx) == nil
	if dockerOK {
		add("Docker", "pass", "Docker Engine is reachable")
	} else {
		add("Docker", "fail", "Docker Engine is not reachable: is the Docker socket mounted into SLD?")
	}

	if dockerOK {
		router := "missing"
		if containers, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
			for _, c := range containers {
				if c.Name == orchestrate.RouterContainer {
					router = c.State
				}
			}
		}
		switch router {
		case "running":
			add("Router", "pass", fmt.Sprintf("%s is running (HTTP %d, HTTPS %d)", orchestrate.RouterContainer, env.HTTPPort(), env.HTTPSPort()))
		case "missing":
			addFix("Router", "fail", "The router is not set up: click Fix or run Setup", "router")
		default:
			addFix("Router", "fail", fmt.Sprintf("%s is %s: click Fix to start or recreate it", orchestrate.RouterContainer, router), "router")
		}
	}

	for _, ws := range s.opts.Workspaces {
		results, err := v2.ScanWith(ws, v2.ScanOptions{Keep: s.keepProject()})
		switch {
		case err != nil:
			add("Workspace "+ws, "fail", err.Error())
		case len(results) == 0:
			add("Workspace "+ws, "warn", "No dockerized, parked or linked projects found: mount the folder that holds your projects, or park/link one from Projects")
		default:
			add("Workspace "+ws, "pass", fmt.Sprintf("%d project(s) found", len(results)))
		}
	}
	if len(s.opts.Workspaces) == 0 {
		add("Workspace", "fail", "No workspace folder: mount your projects folder (-v <projects>:/workspace)")
	}

	if certMgr, err := tls.NewManager(env.DataDir()); err == nil && certMgr.HasCA() {
		add("HTTPS", "pass", "SLD's certificate authority exists (trust it once to use https:// without warnings)")
	} else {
		addFix("HTTPS", "warn", "No certificate authority yet: click Fix to generate SLD's local CA (HTTP works without it)", "tls")
	}

	tld := config.DefaultTLD()
	if config.IsAutoResolvingDomain("x." + tld) {
		add("Domains", "pass", fmt.Sprintf("*.%s resolves to this computer without any DNS setup", tld))
	} else if env.DNSDisabled() {
		add("Domains", "warn", fmt.Sprintf("*.%s needs hosts-file or external DNS entries (SLD_DNS_DISABLE is set)", tld))
	} else {
		dnsState := "missing"
		if dockerOK {
			if containers, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
				for _, c := range containers {
					if c.Name == orchestrate.DNSContainer {
						dnsState = c.State
					}
				}
			}
		}
		var probeErr error
		if dnsState == "running" {
			orch := orchestrate.NewOrchestrator(s.opts.Engine)
			orch.SetEnv(env)
			probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			probeErr = orch.CheckDNS(probeCtx)
			cancel()
		}
		if dnsState == "running" && probeErr != nil {
			addFix("Domains", "fail", fmt.Sprintf("%s is running but not answering UDP DNS (%v): *.%s will not resolve. Click Fix to restart it now", orchestrate.DNSContainer, probeErr, tld), "dns")
		} else if dnsState == "running" {
			add("Domains", "pass", fmt.Sprintf("%s is running on %s:%d for *.%s (make sure your OS split-DNS rule is added — see Setup)", orchestrate.DNSContainer, env.BindHost(), env.DNSPort(), tld))
		} else {
			addFix("Domains", "warn", fmt.Sprintf("%s is %s: click Fix to start wildcard DNS for *.%s", orchestrate.DNSContainer, dnsState, tld), "dns")
		}
	}

	if dockerOK && env.InContainer() && env.ContainerID() != "" {
		attached := false
		if info, err := s.opts.Engine.InspectContainer(ctx, env.ContainerID()); err == nil && info.NetworkSettings != nil {
			_, attached = info.NetworkSettings.Networks[orchestrate.GlobalNetwork]
		}
		if attached {
			add("Router Network", "pass", fmt.Sprintf("SLD control plane is attached to %s", orchestrate.GlobalNetwork))
		} else {
			addFix("Router Network", "warn", fmt.Sprintf("SLD control plane is not attached to %s (needed for Auto-Wake & direct plugin browsing)", orchestrate.GlobalNetwork), "network")
		}
	}

	if s.settings.Get().AutoWake {
		wakePath := filepath.Join(env.DataDir(), "traefik", autoWakeFileName)
		if _, err := os.Stat(wakePath); err == nil {
			add("Auto-Wake Routes", "pass", "Traefik fallback routes are active in "+autoWakeFileName)
		} else {
			addFix("Auto-Wake Routes", "warn", "Auto-Wake is enabled but fallback routes file is missing — click Fix to sync", "autowake")
		}
	}

	return checks
}

// --- metrics ---

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	stats := map[string]any{"active_connections": 0}
	if v, err := mem.VirtualMemory(); err == nil {
		stats["ram_percent"] = v.UsedPercent
		stats["ram_usage"] = fmt.Sprintf("%.1f GB", float64(v.Used)/(1<<30))
		stats["ram_total"] = fmt.Sprintf("%.1f GB", float64(v.Total)/(1<<30))
	}
	if c, err := cpu.Percent(0, false); err == nil && len(c) > 0 {
		stats["cpu_percent"] = c[0]
	}

	results, _ := s.scan(false)
	running := 0
	for _, res := range results {
		if v := s.view(r.Context(), res); v.Status == "running" || v.Status == "partial" {
			running++
		}
	}
	stats["sites_parked"] = len(results) // projects found
	stats["sites_linked"] = running      // projects running

	services, _ := s.infraServices(r.Context())
	up := 0
	for _, svc := range services {
		if svc.Running {
			up++
		}
	}
	stats["services_running"] = up
	stats["services_total"] = len(services)
	writeJSON(w, http.StatusOK, stats)
}
