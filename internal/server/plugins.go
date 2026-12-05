package server

// Plugins are shared services SLD runs as containers on the router network,
// reachable from every project by container name (sld-plugin-<id>). When
// SLD's own compose stack already runs the service (redis, mailpit), the
// plugin is that container rather than a second copy. Plugins with a web UI
// are routed by the router at <id>.sld.<tld>.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

const pluginLabel = "com.supreme.sld.plugin"

type pluginDef struct {
	ID          string
	Name        string
	Description string
	Image       string
	Env         map[string]string
	DataDir     string // persisted in a named volume ("" = no volume)
	Healthcheck []string
	// StackService is the service name of the same thing in SLD's compose stack.
	StackService string
	// UIPort is the container port the router serves at <id>.sld.<tld> (0 = no UI).
	UIPort int
	// UILabel names what the routed URL is ("Console", "WebSocket endpoint"...).
	UILabel string
	// EnvSnippet is a ready-to-paste .env block for apps using the plugin.
	// {host} is replaced by the plugin's routed host name.
	EnvSnippet []string
}

var pluginDefs = []pluginDef{
	{
		ID: "redis", Name: "Redis", Description: "In-memory data store and cache (port 6379)",
		Image: "redis:7-alpine", DataDir: "/data", StackService: "redis",
		Healthcheck: []string{"CMD", "redis-cli", "ping"},
		EnvSnippet: []string{
			"REDIS_HOST={service_host}",
			"REDIS_PORT=6379",
			"REDIS_PASSWORD=null",
			"CACHE_STORE=redis",
		},
	},
	{
		ID: "mailpit", Name: "Mailpit", Description: "Catches outgoing mail (SMTP port 1025)",
		Image: "axllent/mailpit:v1.31.2", DataDir: "/data", StackService: "mailpit",
		Env:    map[string]string{"MP_DATABASE": "/data/mailpit.db"},
		UIPort: 8025, UILabel: "Inbox",
		EnvSnippet: []string{
			"MAIL_MAILER=smtp",
			"MAIL_HOST={service_host}",
			"MAIL_PORT=1025",
			"MAIL_USERNAME=null",
			"MAIL_PASSWORD=null",
			"MAIL_ENCRYPTION=null",
		},
	},
	{
		ID: "postgres", Name: "PostgreSQL", Description: "Shared PostgreSQL server (host: sld-plugin-postgres, user/password: postgres)",
		Image: "postgres:16-alpine", DataDir: "/var/lib/postgresql/data",
		Env:         map[string]string{"POSTGRES_PASSWORD": "postgres"},
		Healthcheck: []string{"CMD", "pg_isready", "-U", "postgres"},
		EnvSnippet: []string{
			"DB_CONNECTION=pgsql",
			"DB_HOST={service_host}",
			"DB_PORT=5432",
			"DB_DATABASE=postgres",
			"DB_USERNAME=postgres",
			"DB_PASSWORD=postgres",
		},
	},
	{
		ID: "minio", Name: "MinIO", Description: "S3-compatible object storage for uploads, exports and backups (API: sld-plugin-minio:9000, login sld / sld-secret)",
		// MinIO no longer publishes official images; Bitnami's frozen build is
		// the last maintained-for-a-while MinIO image and creates the bucket itself.
		Image: "bitnamilegacy/minio:2025.7.23", DataDir: "/bitnami/minio/data",
		Env: map[string]string{
			"MINIO_ROOT_USER": "sld", "MINIO_ROOT_PASSWORD": "sld-secret",
			"MINIO_DEFAULT_BUCKETS": "local", "MINIO_CONSOLE_PORT_NUMBER": "9001",
		},
		UIPort: 9001, UILabel: "Console",
		EnvSnippet: []string{
			"FILESYSTEM_DISK=s3",
			"AWS_ACCESS_KEY_ID=sld",
			"AWS_SECRET_ACCESS_KEY=sld-secret",
			"AWS_DEFAULT_REGION=us-east-1",
			"AWS_BUCKET=local",
			"AWS_ENDPOINT=http://{service_host}:9000",
			"AWS_USE_PATH_STYLE_ENDPOINT=true",
		},
	},
	{
		ID: "meilisearch", Name: "Meilisearch", Description: "Fast full-text search for Laravel Scout and JS apps (host: sld-plugin-meilisearch:7700)",
		Image: "getmeili/meilisearch:v1.12", DataDir: "/meili_data",
		Env:    map[string]string{"MEILI_MASTER_KEY": "sld-local-master-key", "MEILI_ENV": "development", "MEILI_NO_ANALYTICS": "true"},
		UIPort: 7700, UILabel: "Search preview",
		EnvSnippet: []string{
			"SCOUT_DRIVER=meilisearch",
			"MEILISEARCH_HOST=http://{service_host}:7700",
			"MEILISEARCH_KEY=sld-local-master-key",
		},
	},
	{
		ID: "rabbitmq", Name: "RabbitMQ", Description: "Message broker with management UI (AMQP: sld-plugin-rabbitmq:5672, login sld / sld)",
		Image: "rabbitmq:4-management-alpine", DataDir: "/var/lib/rabbitmq",
		// A fixed node name keeps the data directory stable when the container is recreated.
		Env:         map[string]string{"RABBITMQ_DEFAULT_USER": "sld", "RABBITMQ_DEFAULT_PASS": "sld", "RABBITMQ_NODENAME": "rabbit@localhost"},
		Healthcheck: []string{"CMD", "rabbitmq-diagnostics", "-q", "ping"},
		UIPort:      15672, UILabel: "Management UI",
		EnvSnippet: []string{
			"RABBITMQ_HOST={service_host}",
			"RABBITMQ_PORT=5672",
			"RABBITMQ_USER=sld",
			"RABBITMQ_PASSWORD=sld",
			"RABBITMQ_VHOST=/",
		},
	},
	{
		ID: "soketi", Name: "Soketi", Description: "Pusher-compatible WebSocket server for Laravel Echo and broadcasting (sld-plugin-soketi:6001)",
		Image: "quay.io/soketi/soketi:1.6-16-debian",
		Env: map[string]string{
			"SOKETI_DEFAULT_APP_ID": "sld", "SOKETI_DEFAULT_APP_KEY": "sld-key", "SOKETI_DEFAULT_APP_SECRET": "sld-secret",
		},
		UIPort: 6001, UILabel: "WebSocket endpoint",
		EnvSnippet: []string{
			"BROADCAST_CONNECTION=pusher",
			"PUSHER_APP_ID=sld",
			"PUSHER_APP_KEY=sld-key",
			"PUSHER_APP_SECRET=sld-secret",
			"PUSHER_HOST={service_host}",
			"PUSHER_PORT=6001",
			"PUSHER_SCHEME=http",
			"VITE_PUSHER_APP_KEY=sld-key",
			"VITE_PUSHER_HOST={host}",
			"VITE_PUSHER_PORT={port}",
			"VITE_PUSHER_SCHEME={scheme}",
		},
	},
}

// pluginHost is the host name the router serves a plugin's UI at.
func pluginHost(id string) string {
	return id + ".sld." + config.DefaultTLD()
}

// pluginEnv renders a plugin's .env snippet with default standalone host and HTTP scheme.
func pluginEnv(p pluginDef, httpPort int) string {
	return pluginEnvFor(p, "sld-plugin-"+p.ID, "http", httpPort)
}

// pluginEnvFor renders a plugin's .env snippet: {service_host} is the host
// project containers connect to, {host} is the routed browser host, {scheme}
// and {port} match the router entrypoint serving it.
func pluginEnvFor(p pluginDef, serviceHost, scheme string, routerPort int) string {
	if len(p.EnvSnippet) == 0 {
		return ""
	}
	if serviceHost == "" {
		serviceHost = "sld-plugin-" + p.ID
	}
	if scheme == "" {
		scheme = "http"
	}
	r := strings.NewReplacer(
		"{service_host}", serviceHost,
		"{host}", pluginHost(p.ID),
		"{scheme}", scheme,
		"{port}", strconv.Itoa(routerPort),
	)
	return r.Replace(strings.Join(p.EnvSnippet, "\n")) + "\n"
}

// pluginRouteLabels routes <id>.sld.<tld> to the plugin's UI port, over
// HTTPS too when SLD's CA can issue a certificate for it.
func (s *Server) pluginRouteLabels(p pluginDef) map[string]string {
	labels := map[string]string{}
	if p.UIPort == 0 {
		return labels
	}
	host := pluginHost(p.ID)
	router := "sld-plugin-" + p.ID
	rule := appruntime.HostRule(host)
	labels["traefik.enable"] = "true"
	labels["traefik.docker.network"] = orchestrate.GlobalNetwork
	labels["traefik.http.routers."+router+".rule"] = rule
	labels["traefik.http.routers."+router+".entrypoints"] = "web"
	labels["traefik.http.routers."+router+".service"] = router
	labels["traefik.http.services."+router+".loadbalancer.server.port"] = strconv.Itoa(p.UIPort)
	if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil && certMgr.HasCA() {
		if _, err := certMgr.EnsureCert(router, []string{host}); err == nil {
			labels["traefik.http.routers."+router+"-secure.rule"] = rule
			labels["traefik.http.routers."+router+"-secure.entrypoints"] = "websecure"
			labels["traefik.http.routers."+router+"-secure.tls"] = "true"
			labels["traefik.http.routers."+router+"-secure.service"] = router
		}
	}
	return labels
}

func findPlugin(id string) (pluginDef, bool) {
	for _, p := range pluginDefs {
		if p.ID == id {
			return p, true
		}
	}
	return pluginDef{}, false
}

func (s *Server) registerPlugins(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/plugins", s.handlePlugins)
	mux.HandleFunc("POST /api/plugins/install", s.handlePluginInstall)
	mux.HandleFunc("POST /api/plugins/uninstall", s.handlePluginUninstall)
	mux.HandleFunc("POST /api/plugins/toggle", s.handlePluginToggle)
	mux.HandleFunc("GET /api/plugins/logs", s.handlePluginLogs)
	mux.HandleFunc("GET /api/plugins/health", s.handlePluginHealth)
}

// matchPluginContainer finds the container serving a plugin from an existing
// container list: SLD's own plugin container, or the same service in SLD's
// compose stack.
func matchPluginContainer(containers []*reconcile.ActualContainer, stack string, p pluginDef) *reconcile.ActualContainer {
	var fromStack *reconcile.ActualContainer
	for _, c := range containers {
		if c.Labels[pluginLabel] == p.ID {
			return c
		}
		if stack != "" && p.StackService != "" && c.Labels[composeProjectLabel] == stack && c.Labels[composeServiceLabel] == p.StackService {
			fromStack = c
		}
	}
	return fromStack
}

// inspectPluginFallback finds a standalone sld-plugin-<id> container even if
// it was created without com.supreme.sld=true (legacy installs).
func (s *Server) inspectPluginFallback(ctx context.Context, p pluginDef) *reconcile.ActualContainer {
	name := "sld-plugin-" + p.ID
	info, err := s.opts.Engine.InspectContainer(ctx, name)
	if err != nil || info.ContainerJSONBase == nil || info.ID == "" {
		return nil
	}
	state := "created"
	if info.State != nil && info.State.Status != "" {
		state = info.State.Status
	}
	var img string
	var labels map[string]string
	if info.Config != nil {
		img = info.Config.Image
		labels = info.Config.Labels
	}
	return &reconcile.ActualContainer{
		ID:     info.ID,
		Name:   strings.TrimPrefix(info.Name, "/"),
		Image:  img,
		State:  state,
		Labels: labels,
	}
}

// pluginContainer finds the container serving a plugin: SLD's own plugin
// container, or the same service in SLD's compose stack.
func (s *Server) pluginContainer(ctx context.Context, p pluginDef) (*reconcile.ActualContainer, error) {
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	if c := matchPluginContainer(containers, s.selfComposeProject(ctx), p); c != nil {
		return c, nil
	}
	return s.inspectPluginFallback(ctx, p), nil
}

type pluginView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Status      string `json:"status"` // running, stopped, not_installed
	Installed   bool   `json:"installed"`
	Removable   bool   `json:"removable,omitempty"`
	Host        string `json:"host"`               // container name projects connect to
	UIURL       string `json:"ui_url,omitempty"`   // routed web UI (only when this container is routed)
	UILabel     string `json:"ui_label,omitempty"` // what the UI is ("Console", ...)
	Env         string `json:"env,omitempty"`      // .env snippet for apps using the plugin
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	containers, err := s.opts.Engine.ListAllContainers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	stack := s.selfComposeProject(r.Context())
	hasCA := false
	if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil {
		hasCA = certMgr.HasCA()
	}

	views := make([]pluginView, 0, len(pluginDefs))
	for _, p := range pluginDefs {
		c := matchPluginContainer(containers, stack, p)
		if c == nil {
			c = s.inspectPluginFallback(r.Context(), p)
		}
		serviceHost := "sld-plugin-" + p.ID
		// Services from SLD's compose stack run on sld-net and publish ports
		// to the host, so project containers on sld-global reach them via
		// host.docker.internal rather than sld-plugin-<id>.
		isStandalone := c != nil && (c.Labels[pluginLabel] != "" || strings.HasPrefix(c.Name, "sld-plugin-"))
		if c != nil && !isStandalone {
			serviceHost = "host.docker.internal"
		}
		https := false
		if c != nil && p.UIPort > 0 && c.Labels["traefik.enable"] == "true" {
			https = c.Labels["traefik.http.routers.sld-plugin-"+p.ID+"-secure.tls"] == "true"
		} else if c == nil && p.UIPort > 0 && hasCA {
			https = true
		}
		scheme, routerPort := "http", s.opts.Env.HTTPPort()
		if https {
			scheme, routerPort = "https", s.opts.Env.HTTPSPort()
		}
		v := pluginView{
			ID: p.ID, Name: p.Name, Description: p.Description, Version: imageTag(p.Image), Status: "not_installed",
			Host: serviceHost, Env: pluginEnvFor(p, serviceHost, scheme, routerPort),
		}
		if c != nil {
			v.Installed = true
			v.Removable = isStandalone
			v.Version = imageTag(c.Image)
			v.Status = "stopped"
			if c.State == "running" {
				v.Status = "running"
			}
			// Containers from SLD's compose stack (or installed before plugins
			// had UIs) carry no route; only advertise a URL the router serves.
			if p.UIPort > 0 && c.Labels["traefik.enable"] == "true" {
				v.UIURL = s.opts.Env.SiteURL(pluginHost(p.ID), https) // includes non-default router ports
				v.UILabel = p.UILabel
			}
		}
		views = append(views, v)
	}
	writeJSON(w, http.StatusOK, views)
}

func decodeID(r *http.Request) (pluginDef, bool, bool) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	if req.ID == "" {
		req.ID = r.URL.Query().Get("id")
	}
	p, ok := findPlugin(req.ID)
	return p, req.Enabled, ok
}

// ensurePluginContainer creates the plugin's container (pulling its image)
// unless one exists already.
func (s *Server) ensurePluginContainer(ctx context.Context, p pluginDef) (*reconcile.ActualContainer, error) {
	if c, err := s.pluginContainer(ctx, p); err != nil || c != nil {
		return c, err
	}
	if _, err := s.opts.Engine.EnsureNetwork(ctx, orchestrate.GlobalNetwork, nil); err != nil {
		return nil, err
	}
	labels := s.pluginRouteLabels(p)
	labels[docker.LabelSLD] = "true"
	labels[docker.LabelManagedBy] = docker.ManagedBySLD
	labels[docker.LabelService] = "plugin-" + p.ID
	labels[docker.LabelResourceType] = docker.ResourceTypeContainer
	labels[pluginLabel] = p.ID
	desired := &reconcile.DesiredContainer{
		Name:        "sld-plugin-" + p.ID,
		Image:       p.Image,
		Environment: p.Env,
		Networks:    []string{orchestrate.GlobalNetwork},
		Labels:      labels,
	}
	if p.DataDir != "" {
		volume := "sld-plugin-" + p.ID + "-data"
		if _, err := s.opts.Engine.EnsureVolume(ctx, volume, map[string]string{pluginLabel: p.ID}); err != nil {
			return nil, err
		}
		desired.Volumes = []string{volume + ":" + p.DataDir}
	}
	if len(p.Healthcheck) > 0 {
		desired.Healthcheck = &reconcile.HealthcheckConfig{Test: p.Healthcheck}
	}
	if _, err := s.opts.Engine.CreateContainer(ctx, desired); err != nil {
		return nil, err
	}
	return s.pluginContainer(ctx, p)
}

func (s *Server) handlePluginInstall(w http.ResponseWriter, r *http.Request) {
	p, _, ok := decodeID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found")
		return
	}
	c, err := s.ensurePluginContainer(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c != nil && c.State != "running" {
		if err := s.opts.Engine.StartContainer(r.Context(), c.ID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePluginUninstall(w http.ResponseWriter, r *http.Request) {
	p, _, ok := decodeID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found")
		return
	}
	c, err := s.pluginContainer(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c == nil {
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	isStandalone := c.Labels[pluginLabel] != "" || strings.HasPrefix(c.Name, "sld-plugin-")
	if !isStandalone {
		writeError(w, http.StatusConflict, p.Name+" is managed by SLD's compose stack and cannot be uninstalled here")
		return
	}
	if c.State == "running" {
		if err := s.opts.Engine.StopContainer(r.Context(), c.ID, 10); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.opts.Engine.RemoveContainer(r.Context(), c.ID, true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePluginToggle(w http.ResponseWriter, r *http.Request) {
	p, enabled, ok := decodeID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found")
		return
	}
	var err error
	if enabled {
		var c *reconcile.ActualContainer
		if c, err = s.ensurePluginContainer(r.Context(), p); err == nil && c != nil && c.State != "running" {
			err = s.opts.Engine.StartContainer(r.Context(), c.ID)
		}
	} else {
		var c *reconcile.ActualContainer
		if c, err = s.pluginContainer(r.Context(), p); err == nil && c != nil && c.State == "running" {
			err = s.opts.Engine.StopContainer(r.Context(), c.ID, 10)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePluginLogs(w http.ResponseWriter, r *http.Request) {
	p, _, ok := decodeID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found")
		return
	}
	lines := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("lines")); err == nil && n > 0 && n <= 5000 {
		lines = n
	}
	c, err := s.pluginContainer(r.Context(), p)
	if err != nil || c == nil {
		writeJSON(w, http.StatusOK, map[string]any{"logs": []string{p.Name + " is not installed"}})
		return
	}
	rc, err := s.opts.Engine.ContainerLogs(r.Context(), c.ID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(lines),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		pw.CloseWithError(err)
	}()
	out := []string{}
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": out})
}

func (s *Server) handlePluginHealth(w http.ResponseWriter, r *http.Request) {
	p, _, ok := decodeID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found")
		return
	}
	c, err := s.pluginContainer(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	healthy, msg := pluginHealth(r.Context(), s, c)
	writeJSON(w, http.StatusOK, map[string]any{"healthy": healthy, "message": msg})
}

func pluginHealth(ctx context.Context, s *Server, c *reconcile.ActualContainer) (bool, string) {
	if c == nil {
		return false, "not installed"
	}
	info, err := s.opts.Engine.InspectContainer(ctx, c.ID)
	if err != nil {
		return false, err.Error()
	}
	if info.State == nil || !info.State.Running {
		return false, "stopped"
	}
	if info.State.Health != nil {
		status := info.State.Health.Status
		return status == "healthy", status
	}
	return true, "running"
}
