// Package runtime turns the apps of a project config into concrete Docker
// containers, image builds and router entries. Each runtime (php, node,
// python, ...) has a driver; the orchestrator runs whatever the drivers plan.
package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	"github.com/supreme-majesty/supreme-local-dev/internal/workspace"
)

// Context is everything a driver needs to plan one project.
type Context struct {
	Identity    *project.Identity
	Config      *config.Config
	ProjectRoot string // absolute path SLD can read
	Env         *hostenv.Env

	// UID/GID that app processes run as, so files they write belong to the developer.
	UID, GID string

	ProjectNetwork string
	GlobalNetwork  string

	// ServiceEnv holds connection variables for the project's database,
	// Redis and Mailpit (DB_HOST, DATABASE_URL, REDIS_URL, MAIL_HOST, ...).
	ServiceEnv map[string]string

	// Images used by built-in drivers.
	PHPImage    func(version string) string
	NginxImage  string
	StaticImage string
	// StaticConfig returns a mount of the nginx config used by static apps (it
	// refuses hidden files such as .git and .env).
	StaticConfig func() (reconcile.Mount, error)
	// PHPNginxConfig returns a mount of the nginx template used by PHP apps so
	// X-Forwarded-Proto from SLD's router sets FastCGI HTTPS=on and SERVER_PORT=443
	// even on already-published sld-nginx images.
	PHPNginxConfig func() (reconcile.Mount, error)
	// PHPPerfMounts returns read-only OPcache, PHP-FPM pool, and dynamic Xdebug
	// mounts applied to PHP-FPM containers (even on already-published sld-php images).
	PHPPerfMounts func(debugActive bool) ([]reconcile.Mount, error)
}

// Build describes an image to build from the project before containers start.
type Build struct {
	App        string
	ContextDir string // absolute local path of the build context
	Dockerfile string // relative to ContextDir
	Target     string
	BuildArgs  map[string]string
	Tag        string
}

// FileRoute is a router entry for something that is not a container
// (the proxy runtime). It is written as a Traefik dynamic config file.
type FileRoute struct {
	Name  string   // router/service name, unique per project app
	Hosts []string // host names to match
	URL   string   // backend, e.g. http://host.docker.internal:3000
	TLS   bool
}

// AppPlan is a driver's plan for one app.
type AppPlan struct {
	Containers []*reconcile.DesiredContainer
	Volumes    []string // named volumes that must exist (dependency caches)
	Build      *Build
	Route      *FileRoute
	Compose    *ComposeStack // compose runtime: the project's own stack
}

// Driver plans the containers for apps of one runtime.
type Driver interface {
	Plan(ctx *Context, app *config.App) (*AppPlan, error)
}

var drivers = map[string]Driver{
	config.RuntimePHP:        phpDriver{},
	config.RuntimeStatic:     staticDriver{},
	config.RuntimeNode:       newLangDriver(config.RuntimeNode),
	config.RuntimePython:     newLangDriver(config.RuntimePython),
	config.RuntimeRuby:       newLangDriver(config.RuntimeRuby),
	config.RuntimeGo:         newLangDriver(config.RuntimeGo),
	config.RuntimeImage:      imageDriver{},
	config.RuntimeDockerfile: imageDriver{build: true},
	config.RuntimeProxy:      proxyDriver{},
	config.RuntimeCompose:    composeDriver{},
}

// For returns the driver for a runtime.
func For(runtime string) (Driver, error) {
	d, ok := drivers[runtime]
	if !ok {
		return nil, fmt.Errorf("no driver for runtime %q", runtime)
	}
	return d, nil
}

// PlanApp plans one app with its runtime's driver.
func PlanApp(ctx *Context, app *config.App) (*AppPlan, error) {
	d, err := For(app.Runtime)
	if err != nil {
		return nil, err
	}
	plan, err := d.Plan(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("app %q: %w", app.Name, err)
	}
	return plan, nil
}

// --- shared helpers for drivers ---

// appLabels returns the standard SLD labels for one of an app's containers.
// service is the container's role, used by `sld logs/shell --service`.
func appLabels(ctx *Context, app *config.App, service string) (map[string]string, error) {
	labels, err := docker.BuildContainerLabels(docker.LabelParams{
		ProjectID:     ctx.Identity.ID,
		CanonicalPath: ctx.Identity.CanonicalPath,
		Service:       service,
	})
	if err != nil {
		return nil, err
	}
	labels[docker.LabelApp] = app.Name
	labels[docker.LabelRuntime] = app.Runtime
	return labels, nil
}

// RouterName is the Traefik router/service name for an app. The primary app
// keeps the bare project ID so routers created by earlier SLD versions match.
func RouterName(ctx *Context, app *config.App) string {
	if app == ctx.Config.PrimaryApp() {
		return ctx.Identity.ID
	}
	return ctx.Identity.ID + "-" + app.Name
}

// AppHosts lists the host names an app is served on: its domain, plus the
// root-domain aliases for the primary app.
func AppHosts(cfg *config.Config, app *config.App) []string {
	hosts := []string{app.Domain}
	if app == cfg.PrimaryApp() {
		hosts = append(hosts, cfg.Domain.Aliases...)
	}
	return hosts
}

// HostRule builds a Traefik rule matching any of hosts.
func HostRule(hosts ...string) string {
	parts := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if h != "" {
			parts = append(parts, fmt.Sprintf("Host(`%s`)", h))
		}
	}
	return strings.Join(parts, " || ")
}

// addRouteLabels makes Traefik route the app's hosts to port of this container.
func addRouteLabels(ctx *Context, app *config.App, labels map[string]string, port int) {
	name := RouterName(ctx, app)
	rule := HostRule(AppHosts(ctx.Config, app)...)
	labels["traefik.enable"] = "true"
	labels["traefik.docker.network"] = ctx.GlobalNetwork
	labels["traefik.http.routers."+name+".rule"] = rule
	labels["traefik.http.routers."+name+".entrypoints"] = "web"
	labels["traefik.http.services."+name+".loadbalancer.server.port"] = fmt.Sprint(port)
	if ctx.Config.Domain.TLS {
		labels["traefik.http.routers."+name+"-secure.rule"] = rule
		labels["traefik.http.routers."+name+"-secure.entrypoints"] = "websecure"
		labels["traefik.http.routers."+name+"-secure.tls"] = "true"
	}
}

// appEnv merges, in increasing priority: service connection variables, the
// project environment, extra driver variables and the app's own environment.
func appEnv(ctx *Context, app *config.App, extra map[string]string) map[string]string {
	env := map[string]string{}
	maps.Copy(env, ctx.ServiceEnv)
	maps.Copy(env, publicURLEnv(ctx, app)) // anything set in the SLD config below wins
	maps.Copy(env, ctx.Config.Environment)
	maps.Copy(env, extra)
	maps.Copy(env, app.Environment)
	return env
}

// publicURLEnv corrects settings in the app's env files that hold its own
// public URL but still point where it was served before SLD (e.g. Laravel's
// APP_URL=http://localhost:8080). The values are passed as environment
// variables, which frameworks prefer over .env files, so the files stay as
// they are for running the app outside SLD. Only runtimes that mount the
// app's code read those files.
func publicURLEnv(ctx *Context, app *config.App) map[string]string {
	switch app.Runtime {
	case config.RuntimePHP, config.RuntimeNode, config.RuntimePython, config.RuntimeRuby, config.RuntimeGo:
	default:
		return nil
	}
	if ctx.Env == nil || ctx.Config == nil || app.Domain == "" {
		return nil
	}
	var hosts []string
	// Count ports across ALL apps (including app itself) so two apps sharing a
	// default port (e.g. Next.js 3000 + NestJS 3000) never rewrite self URLs
	// into a sibling's domain.
	portCounts := map[int]int{}
	for _, a := range ctx.Config.Apps {
		hosts = append(hosts, a.Domain)
		if a.Port > 0 && a.Domain != "" {
			portCounts[a.Port]++
		}
	}
	siblingPorts := map[int]string{}
	for _, a := range ctx.Config.Apps {
		if a.Name != app.Name && a.Port > 0 && a.Domain != "" && portCounts[a.Port] == 1 {
			siblingPorts[a.Port] = ctx.Env.SiteURL(a.Domain, ctx.Config.Domain.TLS)
		}
	}

	fileEnv := ReadEnvFiles(AppRoot(ctx, app))
	if wsSubdir := workspaceFilterDir(ctx.ProjectRoot, app.Command); wsSubdir != "" && app.Path == "" {
		maps.Copy(fileEnv, ReadEnvFiles(filepath.Join(ctx.ProjectRoot, filepath.FromSlash(wsSubdir))))
	}

	out := PublicURLOverrides(fileEnv, ctx.Env.SiteURL(app.Domain, ctx.Config.Domain.TLS), hosts)
	if sib := SiblingPublicURLOverrides(fileEnv, siblingPorts); len(sib) > 0 {
		if out == nil {
			out = map[string]string{}
		}
		maps.Copy(out, sib)
	}
	return out
}

// workspaceFilterDir extracts the relative package folder from a workspace
// command such as "corepack pnpm --filter ./apps/web run dev",
// "npm run dev -w apps/web", "--filter=./web", or
// "corepack yarn workspace @scope/web run dev".
func workspaceFilterDir(projectRoot, cmd string) string {
	fields := strings.Fields(cmd)
	var candidate string
	var pkgName string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case (f == "--filter" || f == "-w" || f == "--workspace") && i+1 < len(fields):
			candidate = fields[i+1]
		case strings.HasPrefix(f, "--filter="):
			candidate = strings.TrimPrefix(f, "--filter=")
		case strings.HasPrefix(f, "--workspace="):
			candidate = strings.TrimPrefix(f, "--workspace=")
		case f == "workspace" && i+1 < len(fields):
			pkgName = fields[i+1]
		}
	}
	if candidate != "" {
		dir := strings.TrimPrefix(candidate, "./")
		if dir != "" && !strings.HasPrefix(dir, "-") && !strings.Contains(dir, "..") {
			if info, err := os.Stat(filepath.Join(projectRoot, filepath.FromSlash(dir))); err == nil && info.IsDir() {
				return dir
			}
			// Fallback when candidate is a package name rather than a path.
			pkgName = candidate
		}
	}
	if pkgName != "" && projectRoot != "" {
		for _, dir := range workspace.Packages(projectRoot) {
			raw, err := os.ReadFile(filepath.Join(projectRoot, filepath.FromSlash(dir), "package.json"))
			if err != nil {
				continue
			}
			var meta struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &meta) == nil && meta.Name == pkgName {
				return dir
			}
		}
	}
	return ""
}

// AppRoot is the local directory of an app: the project root joined with app.Path.
func AppRoot(ctx *Context, app *config.App) string {
	if app.Path == "" || app.Path == "." {
		return ctx.ProjectRoot
	}
	return filepath.Join(ctx.ProjectRoot, filepath.FromSlash(app.Path))
}

// appMount mounts an app's directory (or a sub-directory of it) into a container.
func appMount(ctx *Context, app *config.App, sub, target string, readOnly bool) (reconcile.Mount, error) {
	local := AppRoot(ctx, app)
	if sub != "" && sub != "." {
		local = filepath.Join(local, filepath.FromSlash(sub))
	}
	return ctx.Env.MountFor(local, target, readOnly)
}

// sortedKeys returns map keys in order (stable output for hashing/tests).
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
