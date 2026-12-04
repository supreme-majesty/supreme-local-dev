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
		ID: "redis", Name: "Redis", Description: "In-memory data store and cache (host: sld-plugin-redis, port 6379)",
		Image: "redis:7-alpine", DataDir: "/data", StackService: "redis",
		Healthcheck: []string{"CMD", "redis-cli", "ping"},
		EnvSnippet: []string{
			"REDIS_HOST=sld-plugin-redis",
			"REDIS_PORT=6379",
			"REDIS_PASSWORD=null",
			"CACHE_STORE=redis",
		},
	},
	{
		ID: "mailpit", Name: "Mailpit", Description: "Catches outgoing mail (SMTP: sld-plugin-mailpit:1025)",
		Image: "axllent/mailpit:v1.31.2", DataDir: "/data", StackService: "mailpit",
		Env:    map[string]string{"MP_DATABASE": "/data/mailpit.db"},
		UIPort: 8025, UILabel: "Inbox",
		EnvSnippet: []string{
			"MAIL_MAILER=smtp",
			"MAIL_HOST=sld-plugin-mailpit",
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
			"DB_HOST=sld-plugin-postgres",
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
			"AWS_ENDPOINT=http://sld-plugin-minio:9000",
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
			"MEILISEARCH_HOST=http://sld-plugin-meilisearch:7700",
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
			"RABBITMQ_HOST=sld-plugin-rabbitmq",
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
			"PUSHER_HOST=sld-plugin-soketi",
			"PUSHER_PORT=6001",
			"PUSHER_SCHEME=http",
			"VITE_PUSHER_APP_KEY=sld-key",
			"VITE_PUSHER_HOST={host}",
			"VITE_PUSHER_PORT={port}",
			"VITE_PUSHER_SCHEME=http",
		},
	},
}

// pluginHost is the host name the router serves a plugin's UI at.
func pluginHost(id string) string {
	return id + ".sld." + config.DefaultTLD()
}

// pluginEnv renders a plugin's .env snippet: {host} is the routed host and
// {port} the router's HTTP port (browsers reach the plugin through it).
func pluginEnv(p pluginDef, httpPort int) string {
	if len(p.EnvSnippet) == 0 {
		return ""
	}
	r := strings.NewReplacer("{host}", pluginHost(p.ID), "{port}", strconv.Itoa(httpPort))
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
	mux.HandleFunc("POST /api/plugins/toggle", s.handlePluginToggle)
	mux.HandleFunc("GET /api/plugins/logs", s.handlePluginLogs)
	mux.HandleFunc("GET /api/plugins/health", s.handlePluginHealth)
}

// pluginContainer finds the container serving a plugin: SLD's own plugin
// container, or the same service in SLD's compose stack.
func (s *Server) pluginContainer(ctx context.Context, p pluginDef) (*reconcile.ActualContainer, error) {
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	stack := s.selfComposeProject(ctx)
	var fromStack *reconcile.ActualContainer
	for _, c := range containers {
		if c.Labels[pluginLabel] == p.ID {
			return c, nil
		}
		if stack != "" && p.StackService != "" && c.Labels[composeProjectLabel] == stack && c.Labels[composeServiceLabel] == p.StackService {
			fromStack = c
		}
	}
	return fromStack, nil
}

type pluginView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Status      string `json:"status"` // running, stopped, not_installed
	Installed   bool   `json:"installed"`
	Host        string `json:"host"`               // container name projects connect to
	UIURL       string `json:"ui_url,omitempty"`   // routed web UI (only when this container is routed)
	UILabel     string `json:"ui_label,omitempty"` // what the UI is ("Console", ...)
	Env         string `json:"env,omitempty"`      // .env snippet for apps using the plugin
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	views := []pluginView{}
	for _, p := range pluginDefs {
		v := pluginView{
			ID: p.ID, Name: p.Name, Description: p.Description, Version: imageTag(p.Image), Status: "not_installed",
			Host: "sld-plugin-" + p.ID, Env: pluginEnv(p, s.opts.Env.HTTPPort()),
		}
		c, err := s.pluginContainer(r.Context(), p)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if c != nil {
			v.Installed = true
			v.Version = imageTag(c.Image)
			v.Status = "stopped"
			if c.State == "running" {
				v.Status = "running"
			}
			// Containers from SLD's compose stack (or installed before plugins
			// had UIs) carry no route; only advertise a URL the router serves.
			if p.UIPort > 0 && c.Labels["traefik.enable"] == "true" {
				https := c.Labels["traefik.http.routers.sld-plugin-"+p.ID+"-secure.tls"] == "true"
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
	if _, err := s.ensurePluginContainer(r.Context(), p); err != nil {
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
