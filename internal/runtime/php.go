package runtime

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// phpDriver runs PHP-FPM plus an nginx sidecar that serves static files and
// forwards PHP requests over FastCGI (ADR 0004). Only nginx is routed.
type phpDriver struct{}

func (phpDriver) Plan(ctx *Context, app *config.App) (*AppPlan, error) {
	id := ctx.Identity
	phpName := id.AppContainerName(app.Name, docker.ServicePHP)

	rwMount, err := appMount(ctx, app, "", "/app", false)
	if err != nil {
		return nil, err
	}
	roMount, err := appMount(ctx, app, "", "/app", true)
	if err != nil {
		return nil, err
	}

	// --- PHP-FPM ---
	phpLabels, err := appLabels(ctx, app, docker.ServicePHP)
	if err != nil {
		return nil, err
	}
	extra := map[string]string{
		"WWWUSER":     ctx.UID,
		"WWWGROUP":    ctx.GID,
		"XDEBUG_MODE": "off",
	}
	switch app.EffectiveDebugMode() {
	case "profile":
		extra["XDEBUG_MODE"] = "debug,profile"
		extra["XDEBUG_CONFIG"] = fmt.Sprintf("output_dir=/app/.sld/profiles start_with_request=yes client_port=%d", app.EffectiveDebugPort())
		if appRoot := AppRoot(ctx, app); appRoot != "" {
			if st, err := os.Stat(appRoot); err == nil && st.IsDir() {
				_ = os.MkdirAll(filepath.Join(appRoot, ".sld", "profiles"), 0o755)
			}
		}
	case "debug":
		extra["XDEBUG_MODE"] = "debug"
		if app.DebugPort > 0 {
			extra["XDEBUG_CONFIG"] = fmt.Sprintf("client_port=%d", app.DebugPort)
		}
	}
	if ctx.Config.Services.Redis.Enabled {
		extra["CACHE_DRIVER"] = "redis"
		extra["SESSION_DRIVER"] = "redis"
	}
	php := &reconcile.DesiredContainer{
		Name:        phpName,
		Service:     docker.ServicePHP,
		Image:       ctx.PHPImage(app.Version),
		WorkingDir:  "/app",
		Labels:      phpLabels,
		Environment: appEnv(ctx, app, extra),
		Networks:    []string{ctx.ProjectNetwork},
		ExtraHosts:  []string{"host.docker.internal:host-gateway"},
		Mounts:      []reconcile.Mount{rwMount},
	}

	// --- nginx sidecar ---
	nginxLabels, err := appLabels(ctx, app, docker.ServiceNginx)
	if err != nil {
		return nil, err
	}
	addRouteLabels(ctx, app, nginxLabels, 80)
	nginxMounts := []reconcile.Mount{roMount}
	if ctx.PHPNginxConfig != nil {
		conf, err := ctx.PHPNginxConfig()
		if err != nil {
			return nil, err
		}
		nginxMounts = append(nginxMounts, conf)
	}
	nginx := &reconcile.DesiredContainer{
		Name:    id.AppContainerName(app.Name, docker.ServiceNginx),
		Service: docker.ServiceNginx,
		Image:   ctx.NginxImage,
		Labels:  nginxLabels,
		Environment: map[string]string{
			"WEB_ROOT": app.WebRoot,
			"PHP_HOST": phpName,
		},
		Networks: []string{ctx.ProjectNetwork, ctx.GlobalNetwork},
		Mounts:   nginxMounts,
	}

	return &AppPlan{Containers: []*reconcile.DesiredContainer{php, nginx}}, nil
}

// staticDriver serves files with stock nginx; no build step, no PHP.
type staticDriver struct{}

func (staticDriver) Plan(ctx *Context, app *config.App) (*AppPlan, error) {
	webRoot, err := appMount(ctx, app, app.WebRoot, "/usr/share/nginx/html", true)
	if err != nil {
		return nil, err
	}
	mounts := []reconcile.Mount{webRoot}
	if ctx.StaticConfig != nil {
		conf, err := ctx.StaticConfig()
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, conf)
	}
	labels, err := appLabels(ctx, app, "web")
	if err != nil {
		return nil, err
	}
	addRouteLabels(ctx, app, labels, 80)
	return &AppPlan{Containers: []*reconcile.DesiredContainer{{
		Name:     ctx.Identity.AppContainerName(app.Name, ""),
		Service:  "web",
		Image:    ctx.StaticImage,
		Labels:   labels,
		Networks: []string{ctx.ProjectNetwork, ctx.GlobalNetwork},
		Mounts:   mounts,
	}}}, nil
}
