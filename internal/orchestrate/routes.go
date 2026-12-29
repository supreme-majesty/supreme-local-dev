package orchestrate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// RouterURL is how SLD itself reaches the router: by container name over the
// shared network when SLD runs in Docker, otherwise through the host port.
func (o *Orchestrator) RouterURL() string {
	if o.env.InContainer() {
		return "http://" + RouterContainer + ":80"
	}
	return fmt.Sprintf("http://127.0.0.1:%d", o.env.HTTPPort())
}

// WaitForRoutes waits until each host is served: the router has a route and
// the app behind it answers. Traefik picks up new containers a moment after
// they start, and a proxy in front of the app (nginx before PHP-FPM, ...)
// answers 502 until the app is up; waiting here means "started" also means
// "reachable". Hosts still not served after timeout are returned.
func (o *Orchestrator) WaitForRoutes(ctx context.Context, hosts []string, timeout time.Duration) []string {
	unrouted, _ := o.WaitForProjectRoutes(ctx, "", nil, hosts, timeout)
	return unrouted
}

// ExitedRoute describes a route whose backing app container exited before
// answering HTTP requests.
type ExitedRoute struct {
	Host string
	App  string
}

// WaitForProjectRoutes is like WaitForRoutes, but when projectID and
// hostToApp are supplied it stops waiting early for any host whose backing app
// container has already exited or died, returning those separately so the CLI
// can surface an immediate, actionable error instead of waiting out the full
// route timeout.
func (o *Orchestrator) WaitForProjectRoutes(ctx context.Context, projectID string, hostToApp map[string]string, hosts []string, timeout time.Duration) ([]string, []ExitedRoute) {
	client := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // a redirect means the app answered
		},
	}
	pending := append([]string(nil), hosts...)
	var exited []ExitedRoute
	deadline := time.Now().Add(timeout)
	for len(pending) > 0 {
		results := make([]bool, len(pending))
		var wg sync.WaitGroup
		for i, host := range pending {
			wg.Add(1)
			go func(idx int, h string) {
				defer wg.Done()
				results[idx] = o.routed(ctx, client, h)
			}(i, host)
		}
		wg.Wait()

		var still []string
		for i, host := range pending {
			if !results[i] {
				still = append(still, host)
			}
		}

		// Bail early on routes whose container already exited/died instead of
		// polling a dead container until the timeout expires.
		if len(still) > 0 && projectID != "" && len(hostToApp) > 0 && o.engine != nil {
			if containers, err := o.engine.ListProjectContainers(ctx, projectID); err == nil {
				exitedApps := make(map[string]bool)
				for _, c := range containers {
					if c.State == "exited" || c.State == "dead" {
						if appName := c.Labels[docker.LabelApp]; appName != "" {
							exitedApps[appName] = true
						}
					}
				}
				if len(exitedApps) > 0 {
					var alive []string
					for _, host := range still {
						if appName := hostToApp[host]; appName != "" && exitedApps[appName] {
							exited = append(exited, ExitedRoute{Host: host, App: appName})
							continue
						}
						alive = append(alive, host)
					}
					still = alive
				}
			}
		}

		pending = still
		if len(pending) == 0 || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return pending, exited
		case <-time.After(time.Second):
		}
	}
	sort.Slice(exited, func(i, j int) bool { return exited[i].Host < exited[j].Host })
	return pending, exited
}

// routed reports whether the router has a route for host. Traefik's own 404
// body is exactly "404 page not found"; an app's 404 page is a valid route.
func (o *Orchestrator) routed(ctx context.Context, client *http.Client, host string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.RouterURL()+"/", nil)
	if err != nil {
		return false
	}
	req.Host = host
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	return served(resp.StatusCode, string(body))
}

// served reports whether a response through the router comes from the app.
// Not yet: Traefik's own 404 (no route; an app's 404 page has another body),
// and 502/503/504, which a proxy in front of the app (or Traefik itself)
// returns while the app behind it is still starting. Anything else, including
// redirects and the app's own errors, means the app answered.
func served(status int, body string) bool {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return false
	case http.StatusNotFound:
		return body != "404 page not found\n"
	}
	return true
}

// staticSiteConf is served by static apps instead of nginx's default
// config: same document root, but hidden files (.git, .env, .sld) are refused.
const staticSiteConf = `# Managed by SLD. Do not edit.
server {
    listen 80;
    server_name _;
    root /usr/share/nginx/html;
    index index.html index.htm;

    # Never serve hidden files or folders (.git, .env, .sld, ...).
    location ~ /\.(?!well-known/) {
        return 404;
    }

    location / {
        try_files $uri $uri/ =404;
    }
}
`

// staticNginxConfig writes the static-site nginx config into SLD's data
// directory and returns a read-only mount of it at /etc/nginx/conf.d.
func (o *Orchestrator) staticNginxConfig() (reconcile.Mount, error) {
	dir := filepath.Join(o.env.DataDir(), "nginx-static")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return reconcile.Mount{}, err
	}
	path := filepath.Join(dir, "default.conf")
	if existing, err := os.ReadFile(path); err != nil || string(existing) != staticSiteConf {
		if err := os.WriteFile(path, []byte(staticSiteConf), 0o644); err != nil {
			return reconcile.Mount{}, fmt.Errorf("failed to write static site config: %w", err)
		}
	}
	return o.env.MountFor(dir, "/etc/nginx/conf.d", true)
}

// phpNginxTemplate is kept in sync with docker/nginx/default.conf.template and
// mounted into PHP nginx sidecars at /etc/nginx/templates so X-Forwarded-Proto
// sets FastCGI HTTPS=on and SERVER_PORT=443 without waiting for an image rebuild.
const phpNginxTemplate = `map $http_x_forwarded_proto $sld_fastcgi_https {
    default "";
    https on;
}

map $http_x_forwarded_proto $sld_fastcgi_port {
    default $server_port;
    https 443;
}

server {
    listen 80;
    server_name _;
    root /app/${WEB_ROOT};
    index index.php index.html;

    client_max_body_size 128M;

    # SLD internal health check endpoint
    location = /sld-health {
        access_log off;
        return 200 'ok';
    }

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }

    location ~ \.php$ {
        fastcgi_pass ${PHP_HOST}:9000;
        fastcgi_index index.php;
        fastcgi_param SCRIPT_FILENAME $realpath_root$fastcgi_script_name;
        fastcgi_param DOCUMENT_ROOT $realpath_root;
        include fastcgi_params;
        fastcgi_param HTTPS $sld_fastcgi_https if_not_empty;
        fastcgi_param SERVER_PORT $sld_fastcgi_port;
        fastcgi_read_timeout 600;
    }

    location ~ /\.(?!well-known).* {
        deny all;
    }
}
`

func (o *Orchestrator) phpNginxConfig() (reconcile.Mount, error) {
	dir := filepath.Join(o.env.DataDir(), "nginx-php")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return reconcile.Mount{}, err
	}
	path := filepath.Join(dir, "default.conf.template")
	if existing, err := os.ReadFile(path); err != nil || string(existing) != phpNginxTemplate {
		if err := os.WriteFile(path, []byte(phpNginxTemplate), 0o644); err != nil {
			return reconcile.Mount{}, fmt.Errorf("failed to write PHP nginx template: %w", err)
		}
	}
	return o.env.MountFor(dir, "/etc/nginx/templates", true)
}

const mysqlTestingInitScript = `#!/bin/sh
set -e
cli=mysql
command -v mariadb >/dev/null 2>&1 && cli=mariadb
pw="${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}"
user="${MYSQL_USER:-$MARIADB_USER}"
"$cli" -u root -p"$pw" -e "CREATE DATABASE IF NOT EXISTS testing;"
if [ -n "$user" ]; then
    "$cli" -u root -p"$pw" -e "GRANT ALL PRIVILEGES ON testing.* TO '${user}'@'%'; FLUSH PRIVILEGES;"
fi
`

const postgresTestingInitScript = `#!/bin/sh
set -e
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "postgres" <<-EOSQL
    SELECT 'CREATE DATABASE testing'
    WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'testing')\gexec
    GRANT ALL PRIVILEGES ON DATABASE testing TO "$POSTGRES_USER";
EOSQL
`

// dbInitMount writes a /docker-entrypoint-initdb.d/ script into SLD's data
// directory so newly initialized MySQL, MariaDB, and PostgreSQL containers
// automatically provision a dedicated `testing` database with full privileges
// for the project's database user.
func (o *Orchestrator) dbInitMount(dbType string) (reconcile.Mount, error) {
	var subdir, content string
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		subdir = "db-init-postgres"
		content = postgresTestingInitScript
	case "mysql", "mariadb":
		subdir = "db-init-mysql"
		content = mysqlTestingInitScript
	default:
		return reconcile.Mount{}, nil
	}
	dir := filepath.Join(o.env.DataDir(), subdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return reconcile.Mount{}, err
	}
	path := filepath.Join(dir, "99-sld-testing.sh")
	if existing, err := os.ReadFile(path); err != nil || string(existing) != content {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			return reconcile.Mount{}, fmt.Errorf("failed to write database init script: %w", err)
		}
	}
	return o.env.MountFor(dir, "/docker-entrypoint-initdb.d", true)
}

// phpOpcacheIni is mounted into PHP containers at
// /usr/local/etc/php/conf.d/90-sld-opcache.ini so both freshly built and
// already-published insightifytech/sld-php:* images get tuned OPcache and
// realpath_cache defaults (eliminating multi-second stat() storms on Windows
// and macOS Docker Desktop bind mounts). Overridable via OPCACHE_* / PHP_* env
// vars or .sld/config.yaml php_ini (which mounts at 99-sld-custom.ini).
const phpOpcacheIni = `; SLD tuned development defaults (override via env vars or .sld/config.yaml php_ini)
opcache.enable=1
opcache.enable_cli=0
opcache.memory_consumption=${OPCACHE_MEMORY_CONSUMPTION}
opcache.interned_strings_buffer=${OPCACHE_INTERNED_STRINGS_BUFFER}
opcache.max_accelerated_files=${OPCACHE_MAX_ACCELERATED_FILES}
opcache.validate_timestamps=${OPCACHE_VALIDATE_TIMESTAMPS}
opcache.revalidate_freq=${OPCACHE_REVALIDATE_FREQ}
opcache.enable_file_override=${OPCACHE_ENABLE_FILE_OVERRIDE}
opcache.fast_shutdown=1
realpath_cache_size=${PHP_REALPATH_CACHE_SIZE}
realpath_cache_ttl=${PHP_REALPATH_CACHE_TTL}
`

const phpFPMPoolConf = `; SLD tuned PHP-FPM pool defaults (override via PHP_FPM_PM_* env vars)
[www]
pm = dynamic
pm.max_children = ${PHP_FPM_PM_MAX_CHILDREN}
pm.start_servers = ${PHP_FPM_PM_START_SERVERS}
pm.min_spare_servers = ${PHP_FPM_PM_MIN_SPARE_SERVERS}
pm.max_spare_servers = ${PHP_FPM_PM_MAX_SPARE_SERVERS}
pm.max_requests = 500
`

const phpXdebugDisabledIni = `; Xdebug extension is disabled while debug_mode is off (zero idle overhead)
`

const phpXdebugEnabledIni = `; Xdebug enabled dynamically by SLD (debug_mode=debug or profile)
zend_extension=xdebug.so
xdebug.mode=${XDEBUG_MODE}
xdebug.start_with_request=yes
xdebug.client_host=host.docker.internal
`

// phpPerfMounts writes tuned OPcache, PHP-FPM pool, and dynamic Xdebug config
// files into SLD's data directory and returns read-only mounts for PHP-FPM
// containers.
func (o *Orchestrator) phpPerfMounts(debugActive bool) ([]reconcile.Mount, error) {
	dir := filepath.Join(o.env.DataDir(), "php-perf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	writeIfChanged := func(name, content string) (string, error) {
		p := filepath.Join(dir, name)
		if existing, err := os.ReadFile(p); err != nil || string(existing) != content {
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				return "", fmt.Errorf("failed to write %s: %w", name, err)
			}
		}
		return p, nil
	}

	opcachePath, err := writeIfChanged("90-sld-opcache.ini", phpOpcacheIni)
	if err != nil {
		return nil, err
	}
	fpmPath, err := writeIfChanged("zz-sld-pool.conf", phpFPMPoolConf)
	if err != nil {
		return nil, err
	}
	xdebugName, xdebugContent := "xdebug-off.ini", phpXdebugDisabledIni
	if debugActive {
		xdebugName, xdebugContent = "xdebug-on.ini", phpXdebugEnabledIni
	}
	xdebugPath, err := writeIfChanged(xdebugName, xdebugContent)
	if err != nil {
		return nil, err
	}

	opcacheMount, err := o.env.MountFor(opcachePath, "/usr/local/etc/php/conf.d/90-sld-opcache.ini", true)
	if err != nil {
		return nil, err
	}
	// Docker Engine on Linux rejects single-file Subpath mounts inside named
	// volumes ("open .../safe-mount...: not a directory"). SLD's PHP images
	// already bake 90-sld-opcache.ini, zz-sld-pool.conf, and dynamic Xdebug
	// toggling controlled via the OPCACHE_*, PHP_FPM_PM_*, and XDEBUG_MODE env
	// vars, so skip individual file mounts when DataDir is a named volume.
	if opcacheMount.Type == reconcile.MountTypeVolume {
		return nil, nil
	}
	fpmMount, err := o.env.MountFor(fpmPath, "/usr/local/etc/php-fpm.d/zz-sld-pool.conf", true)
	if err != nil {
		return nil, err
	}
	xdebugMount, err := o.env.MountFor(xdebugPath, "/usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini", true)
	if err != nil {
		return nil, err
	}
	return []reconcile.Mount{opcacheMount, fpmMount, xdebugMount}, nil
}
