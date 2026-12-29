package orchestrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	sldns "github.com/supreme-majesty/supreme-local-dev/internal/dns"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
	"github.com/supreme-majesty/supreme-local-dev/internal/secret"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

// DefaultImageRegistry is where SLD's own images (sld, sld-router, sld-nginx,
// sld-php) are published: Docker Hub, namespace insightifytech.
const DefaultImageRegistry = "insightifytech"

// ImageRegistry prefixes SLD's own images. SLD_IMAGE_REGISTRY overrides it,
// e.g. "ghcr.io/supreme-majesty" or a local mirror ("localhost:5000/sld").
var ImageRegistry = imageRegistry()

func imageRegistry() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("SLD_IMAGE_REGISTRY")), "/"); v != "" {
		return v
	}
	return DefaultImageRegistry
}

const (
	// Default image tags
	RouterImageTag = "2"
	NginxImageTag  = "1"

	// Third-party images used for built-in services and runtimes.
	StaticImage  = "nginx:1.27-alpine"
	MailpitImage = "axllent/mailpit:v1.31.2"
)

// Shared resources. Overridable so a second SLD instance (such as the end-to-end
// tests) can run beside a real one without taking over its router.
var (
	GlobalNetwork   = envOr("SLD_GLOBAL_NETWORK", "sld-global")
	RouterContainer = envOr("SLD_ROUTER_CONTAINER", "sld-router")
)

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// Orchestrator manages the lifecycle of Docker containers for SLD projects.
type Orchestrator struct {
	engine             docker.EngineClient
	env                *hostenv.Env
	buildLog           io.Writer // image build output (nil = discard)
	healthTimeout      time.Duration
	healthPollInterval time.Duration

	// dnsProbe sends a UDP DNS query to addr for name (sldns.ProbeUDP; swapped in tests).
	dnsProbe func(ctx context.Context, addr, name string) error
	// dnsProbeAttempts / dnsProbeWait bound how long a fresh sld-dns may take to answer.
	dnsProbeAttempts int
	dnsProbeWait     time.Duration
}

// NewOrchestrator creates an Orchestrator backed by the given Docker engine.
// It assumes SLD runs on the host; call SetEnv with the result of
// hostenv.Detect when SLD may be running inside a container.
func NewOrchestrator(engine docker.EngineClient) *Orchestrator {
	return &Orchestrator{
		engine:             engine,
		env:                hostenv.Host(""),
		healthTimeout:      30 * time.Second,
		healthPollInterval: 500 * time.Millisecond,
		dnsProbe:           sldns.ProbeUDP,
		dnsProbeAttempts:   5,
		dnsProbeWait:       500 * time.Millisecond,
	}
}

// Engine returns the underlying Docker engine client.
func (o *Orchestrator) Engine() docker.EngineClient {
	return o.engine
}

// Env returns the runtime environment used for path translation.
func (o *Orchestrator) Env() *hostenv.Env {
	return o.env
}

// SetEnv replaces the runtime environment (nil restores host mode).
func (o *Orchestrator) SetEnv(env *hostenv.Env) {
	if env == nil {
		env = hostenv.Host("")
	}
	o.env = env
}

// SetBuildLog sets where image build output is written (nil discards it).
func (o *Orchestrator) SetBuildLog(w io.Writer) { o.buildLog = w }

// CertManager returns the TLS manager for SLD's data directory.
func (o *Orchestrator) CertManager() (*tls.Manager, error) {
	return tls.NewManager(o.env.DataDir())
}

// ProjectSpec bundles the resolved identity, config, and root path for a project.
type ProjectSpec struct {
	Identity    *project.Identity
	Config      *config.Config
	ConfigHash  string
	ProjectRoot string
}

// EnsureGlobalInfra ensures the sld-global network and router container exist.
func (o *Orchestrator) EnsureGlobalInfra(ctx context.Context) error {
	// 1. Ensure global network
	globalLabels := map[string]string{
		docker.LabelSLD:       "true",
		docker.LabelVersion:   docker.CurrentVersion,
		docker.LabelManagedBy: docker.ManagedBySLD,
	}

	_, err := o.engine.EnsureNetwork(ctx, GlobalNetwork, globalLabels)
	if err != nil {
		return fmt.Errorf("failed to ensure global network: %w", err)
	}

	// When SLD runs in a container, join sld-global so it can reach the router
	// and project services by container name.
	if o.env.InContainer() && o.env.ContainerID() != "" {
		if err := o.engine.ConnectNetwork(ctx, GlobalNetwork, o.env.ContainerID()); err != nil {
			return fmt.Errorf("failed to attach SLD container to %s: %w", GlobalNetwork, err)
		}
	}

	// 2. Ensure the local CA, the router's default certificate and TLS config.
	certMgr, err := o.CertManager()
	if err != nil {
		return err
	}
	if !o.env.InContainer() {
		// On the host, reuse mkcert's CA if present: browsers usually trust it already.
		if imported, err := certMgr.ImportMkcertCA(); err != nil {
			return err
		} else if imported {
			fmt.Println("[SLD TLS] Using mkcert's local CA for SLD certificates.")
		}
	}
	if err := certMgr.EnsureDefault(); err != nil {
		return fmt.Errorf("failed to prepare TLS certificates: %w", err)
	}
	if err := os.WriteFile(filepath.Join(certMgr.TraefikDir(), "sld-middlewares.yml"), []byte(RouterDynamicMiddlewares), 0o644); err != nil {
		return fmt.Errorf("failed to write router middlewares config: %w", err)
	}

	certMount, err := o.env.MountFor(certMgr.CertDir(), "/etc/traefik/certs", true)
	if err != nil {
		return fmt.Errorf("router cannot access SLD certificates (mount SLD's data directory as a volume): %w", err)
	}
	dynMount, err := o.env.MountFor(certMgr.TraefikDir(), "/etc/traefik/dynamic", true)
	if err != nil {
		return fmt.Errorf("router cannot access SLD Traefik config (mount SLD's data directory as a volume): %w", err)
	}

	// The static config is SLD's (not the one baked into the image), so it can
	// add the JSON access log X-Ray reads without publishing a new image.
	staticDir := filepath.Join(o.env.DataDir(), "traefik-static")
	if err := os.MkdirAll(staticDir, 0o755); err != nil {
		return fmt.Errorf("failed to create %s: %w", staticDir, err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "traefik.yml"), []byte(RouterStaticConfig), 0o644); err != nil {
		return fmt.Errorf("failed to write the router config: %w", err)
	}
	staticMount, err := o.env.MountFor(staticDir, "/etc/traefik/static", true)
	if err != nil {
		return fmt.Errorf("router cannot access SLD Traefik config (mount SLD's data directory as a volume): %w", err)
	}
	staticSum := sha256.Sum256([]byte(RouterStaticConfig))

	// 3. Ensure router container is running
	routerImage := fmt.Sprintf("%s/sld-router:%s", ImageRegistry, RouterImageTag)
	desired := &reconcile.DesiredContainer{
		Name:  RouterContainer,
		Image: routerImage,
		Cmd:   []string{"traefik", "--configFile=/etc/traefik/static/traefik.yml"},
		Labels: map[string]string{
			docker.LabelSLD:          "true",
			docker.LabelVersion:      docker.CurrentVersion,
			docker.LabelManagedBy:    docker.ManagedBySLD,
			docker.LabelService:      docker.ServiceRouter,
			docker.LabelResourceType: docker.ResourceTypeContainer,
			// A changed static config needs a new router (Traefik reads it once).
			"com.supreme.sld.router-config": hex.EncodeToString(staticSum[:8]),
		},
		// Every request writes an access log line: cap what Docker keeps.
		LogOptions: map[string]string{"max-size": "10m", "max-file": "3"},
		Ports: []string{
			o.env.PublishPort(o.env.HTTPPort(), "80"),
			o.env.PublishPort(o.env.HTTPSPort(), "443"),
		},
		Networks: []string{GlobalNetwork},
		// Lets file routes (proxy runtime) reach processes on the host.
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
		// The Docker socket path is resolved on the Docker host, which is what Traefik needs.
		Volumes: []string{"/var/run/docker.sock:/var/run/docker.sock:ro"},
		Mounts:  []reconcile.Mount{certMount, dynMount, staticMount},
		// SLD infrastructure, not a project: keep it up across Docker restarts.
		RestartPolicy: "unless-stopped",
	}
	// The router has no project config file, so hash its spec: a changed bind
	// address or mount (e.g. after upgrading SLD) recreates the router.
	desired.ConfigHash = specHash(desired)
	desired.Labels[docker.LabelConfigHash] = desired.ConfigHash

	// Check if router already exists
	containers, err := o.engine.ListAllContainers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list containers: %w", err)
	}

	var routerActual *reconcile.ActualContainer
	for _, c := range containers {
		if c.Name == RouterContainer {
			routerActual = c
			break
		}
	}

	plan := reconcile.DiffContainer(desired, routerActual)

	if _, err := o.applyPlan(ctx, plan); err != nil {
		return err
	}
	return o.EnsureDNS(ctx)
}

// RecreateRouter forces recreation of the global sld-router container (e.g. after image update or cert refresh).
func (o *Orchestrator) RecreateRouter(ctx context.Context) error {
	containers, err := o.engine.ListAllContainers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list containers: %w", err)
	}
	for _, c := range containers {
		if c.Name == RouterContainer {
			if c.State == "running" {
				_ = o.engine.StopContainer(ctx, c.ID, 10)
			}
			if err := o.engine.RemoveContainer(ctx, c.ID, true); err != nil {
				return fmt.Errorf("failed to remove old router: %w", err)
			}
			break
		}
	}
	return o.EnsureGlobalInfra(ctx)
}

// StartProject reconciles a project's containers, image builds and routes
// with its configuration.
func (o *Orchestrator) StartProject(ctx context.Context, spec *ProjectSpec) error {
	id := spec.Identity

	// 1. Plan services and apps
	plan, err := o.planProject(spec)
	if err != nil {
		return fmt.Errorf("failed to build desired state: %w", err)
	}

	// 2. Project network — only when SLD runs containers of its own. Compose
	// stacks bring their own networks, and Docker's pool of network address
	// ranges is small, so an unused network is not created.
	if len(plan.containers) > 0 {
		netLabels, err := docker.BuildNetworkLabels(docker.LabelParams{
			ProjectID:     id.ID,
			CanonicalPath: id.CanonicalPath,
			ConfigHash:    spec.ConfigHash,
		})
		if err != nil {
			return fmt.Errorf("failed to build network labels: %w", err)
		}
		if _, err := o.engine.EnsureNetwork(ctx, id.NetworkName(), netLabels); err != nil {
			return fmt.Errorf("failed to ensure project network: %w", err)
		}
	} else if err := o.engine.RemoveNetwork(ctx, id.NetworkName()); err != nil {
		// Drop the unused network an earlier SLD version created.
		return fmt.Errorf("failed to remove unused project network: %w", err)
	}

	// 3. Per-project TLS certificate (browsers reject *.localhost / *.test wildcards).
	if spec.Config.Domain.TLS {
		certMgr, err := o.CertManager()
		if err != nil {
			return err
		}
		if _, err := certMgr.EnsureCert(id.ID, ProjectTLSHosts(spec.Config)); err != nil {
			return fmt.Errorf("failed to issue TLS certificate: %w", err)
		}
	}

	// 4. Build images for dockerfile apps. The image ID becomes a label so a
	// rebuilt image changes the container's spec hash and recreates it.
	for _, b := range plan.builds {
		imageID, err := o.buildImage(ctx, b)
		if err != nil {
			return fmt.Errorf("app %q: %w", b.App, err)
		}
		for _, c := range plan.containers {
			if c.Labels[docker.LabelApp] == b.App && c.Image == b.Tag {
				c.Labels[docker.LabelImageID] = imageID
				finalizeContainer(c)
			}
		}
	}

	// 5. Volumes
	if err := o.ensureVolumes(ctx, spec, plan.volumes); err != nil {
		return fmt.Errorf("failed to ensure volumes: %w", err)
	}

	// 6. Reconcile containers in dependency order
	actual, err := o.engine.ListProjectContainers(ctx, id.ID)
	if err != nil {
		return fmt.Errorf("failed to list existing containers: %w", err)
	}
	actualMap := make(map[string]*reconcile.ActualContainer, len(actual))
	for _, a := range actual {
		// Compose-managed containers carry the project label too, but docker
		// compose owns them: never treat them as obsolete SLD containers.
		if a.Labels[docker.LabelRuntime] == "compose" {
			continue
		}
		actualMap[a.Name] = a
	}
	for _, p := range reconcile.ComputeContainerPlan(plan.containers, actualMap) {
		containerID, err := o.applyPlan(ctx, p)
		if err != nil {
			return fmt.Errorf("failed to apply plan for %s: %w", p.ResourceName, err)
		}
		if p.Action == reconcile.ActionNoOp && p.Desired != nil && p.Desired.Service == docker.ServiceDB && spec.Config.Services.Database.Type != "" && p.Actual != nil && p.Actual.State == "running" {
			o.ensureDatabaseExists(ctx, p.Actual.ID, spec)
			continue
		}
		if containerID == "" || p.Desired == nil || p.Desired.SkipHealthWait {
			continue
		}
		if p.Action == reconcile.ActionCreate || p.Action == reconcile.ActionStart || p.Action == reconcile.ActionRecreate {
			if err := o.waitForHealthy(ctx, containerID, p.ResourceName); err != nil {
				return err
			}
			if p.Desired.Service == docker.ServiceDB && spec.Config.Services.Database.Type != "" {
				o.ensureDatabaseExists(ctx, containerID, spec)
			}
		}
	}

	// 7. The project's own compose stacks, with SLD's override.
	for _, stack := range plan.composeStacks {
		if err := o.upComposeStack(ctx, spec, stack); err != nil {
			return err
		}
	}

	// 8. File-based routes (proxy runtime), replacing any from a previous start.
	return o.writeFileRoutes(id.ID, plan.routes)
}

// DestroyProject tears down all containers, the project network, and optionally persistent volumes.
func (o *Orchestrator) DestroyProject(ctx context.Context, identity *project.Identity, removeVolumes bool) error {
	if err := o.StopProject(ctx, identity.ID); err != nil {
		return err
	}

	if err := o.engine.RemoveNetwork(ctx, identity.NetworkName()); err != nil {
		return fmt.Errorf("failed to remove project network %s: %w", identity.NetworkName(), err)
	}

	if certMgr, err := o.CertManager(); err == nil {
		if err := certMgr.RemoveCert(identity.ID); err != nil {
			return fmt.Errorf("failed to remove project certificate: %w", err)
		}
	}

	if removeVolumes {
		seen := make(map[string]bool)
		if labeledVols, err := o.engine.ListProjectVolumes(ctx, identity.ID); err == nil {
			for _, v := range labeledVols {
				seen[v] = true
			}
		}
		// Also include deterministic default volume names in case labels are missing
		seen[identity.DBVolumeName()] = true
		seen[identity.RedisVolumeName()] = true

		for volName := range seen {
			if err := o.engine.RemoveVolume(ctx, volName, true); err != nil {
				return fmt.Errorf("failed to remove volume %s: %w", volName, err)
			}
		}
	}

	return nil
}

// StopProject stops and removes all containers and routes of a project.
func (o *Orchestrator) StopProject(ctx context.Context, projectID string) error {
	containers, err := o.engine.ListProjectContainers(ctx, projectID)
	if err != nil {
		return fmt.Errorf("failed to list project containers: %w", err)
	}

	for _, c := range containers {
		// Compose-managed containers are stopped through docker compose (StopComposeStacks).
		if c.Labels[docker.LabelRuntime] == "compose" {
			continue
		}
		if c.State == "running" {
			if err := o.engine.StopContainer(ctx, c.ID, 10); err != nil {
				return fmt.Errorf("failed to stop %s: %w", c.Name, err)
			}
		}
		if err := o.engine.RemoveContainer(ctx, c.ID, false); err != nil {
			return fmt.Errorf("failed to remove %s: %w", c.Name, err)
		}
	}

	return o.writeFileRoutes(projectID, nil)
}

// ProjectStatus returns the current state of all containers belonging to a project.
func (o *Orchestrator) ProjectStatus(ctx context.Context, projectID string) ([]*reconcile.ActualContainer, error) {
	return o.engine.ListProjectContainers(ctx, projectID)
}

// projectPlan is everything needed to bring a project up.
type projectPlan struct {
	containers    []*reconcile.DesiredContainer // in start order
	volumes       []string                      // extra named volumes (dependency caches)
	builds        []*appruntime.Build
	routes        []*appruntime.FileRoute
	composeStacks []*appruntime.ComposeStack // projects' own compose stacks
}

// CheckEngineSupport reports configuration this SLD version cannot start yet.
func CheckEngineSupport(cfg *config.Config) error {
	if cfg.Services.Database.Shared != "" {
		return fmt.Errorf("services.database.shared: shared database servers are not available in this SLD version yet; use 'type' for a dedicated database container")
	}
	return nil
}

// buildDesiredContainers returns the project's containers in start order:
// services (database, Redis, Mailpit) first, then apps in config order.
func (o *Orchestrator) buildDesiredContainers(spec *ProjectSpec) ([]*reconcile.DesiredContainer, error) {
	plan, err := o.planProject(spec)
	if err != nil {
		return nil, err
	}
	return plan.containers, nil
}

func (o *Orchestrator) planProject(spec *ProjectSpec) (*projectPlan, error) {
	cfg := spec.Config
	if err := CheckEngineSupport(cfg); err != nil {
		return nil, err
	}
	plan := &projectPlan{}

	// --- Services ---
	if cfg.Services.Database.Type != "" {
		db, err := o.buildDatabase(spec)
		if err != nil {
			return nil, err
		}
		plan.containers = append(plan.containers, db)
	}
	if cfg.Services.Redis.Enabled {
		redis, err := o.buildRedis(spec)
		if err != nil {
			return nil, err
		}
		plan.containers = append(plan.containers, redis)
	}
	if cfg.Services.Mailpit.Enabled {
		mail, err := o.buildMailpit(spec)
		if err != nil {
			return nil, err
		}
		plan.containers = append(plan.containers, mail)
	}

	// --- Apps ---
	serviceEnv, err := o.serviceEnv(spec)
	if err != nil {
		return nil, err
	}
	uid, gid := o.ProjectOwner(spec.ProjectRoot)
	rctx := &appruntime.Context{
		Identity:       spec.Identity,
		Config:         cfg,
		ProjectRoot:    spec.ProjectRoot,
		Env:            o.env,
		UID:            uid,
		GID:            gid,
		ProjectNetwork: spec.Identity.NetworkName(),
		GlobalNetwork:  GlobalNetwork,
		ServiceEnv:     serviceEnv,
		PHPImage:       func(v string) string { return fmt.Sprintf("%s/sld-php:%s", ImageRegistry, v) },
		NginxImage:     fmt.Sprintf("%s/sld-nginx:%s", ImageRegistry, NginxImageTag),
		StaticImage:    StaticImage,
		StaticConfig:   o.staticNginxConfig,
		PHPNginxConfig: o.phpNginxConfig,
		PHPPerfMounts:  o.phpPerfMounts,
	}
	for i := range cfg.Apps {
		appPlan, err := appruntime.PlanApp(rctx, &cfg.Apps[i])
		if err != nil {
			return nil, err
		}
		memBytes, _ := config.ParseMemoryLimit(cfg.Apps[i].Memory)
		nanoCPUs := config.CPUsToNano(cfg.Apps[i].CPUs)
		if memBytes > 0 || nanoCPUs > 0 {
			for _, c := range appPlan.Containers {
				if c.Service != docker.ServiceNginx {
					c.MemoryBytes = memBytes
					c.NanoCPUs = nanoCPUs
				}
			}
		}
		plan.containers = append(plan.containers, appPlan.Containers...)
		plan.volumes = append(plan.volumes, appPlan.Volumes...)
		if appPlan.Build != nil {
			plan.builds = append(plan.builds, appPlan.Build)
		}
		if appPlan.Route != nil {
			plan.routes = append(plan.routes, appPlan.Route)
		}
		if appPlan.Compose != nil {
			plan.composeStacks = append(plan.composeStacks, appPlan.Compose)
		}
	}

	// --- Background workers ---
	workerContainers, err := o.buildWorkers(spec, plan.containers)
	if err != nil {
		return nil, err
	}
	plan.containers = append(plan.containers, workerContainers...)

	plan.composeStacks = mergeComposeStacks(plan.composeStacks)

	for _, c := range plan.containers {
		finalizeContainer(c)
	}
	return plan, nil
}

// buildWorkers creates DesiredContainers for each enabled worker in config.yaml
// by cloning the runtime image, mounts, environment, user, and project network
// of the worker's target app (without Traefik HTTP routing labels).
func (o *Orchestrator) buildWorkers(spec *ProjectSpec, appContainers []*reconcile.DesiredContainer) ([]*reconcile.DesiredContainer, error) {
	cfg := spec.Config
	if len(cfg.Workers) == 0 {
		return nil, nil
	}
	var out []*reconcile.DesiredContainer
	for _, wk := range cfg.Workers {
		if !wk.Enabled() {
			continue
		}
		targetApp := cfg.PrimaryApp()
		if wk.App != "" {
			if a, ok := cfg.App(wk.App); ok {
				targetApp = a
			}
		}
		if targetApp == nil {
			continue
		}
		base := findWorkerBaseContainer(appContainers, targetApp.Name)
		if base == nil {
			continue
		}

		serviceName := "worker-" + wk.Name
		labels, err := docker.BuildContainerLabels(docker.LabelParams{
			ProjectID:     spec.Identity.ID,
			CanonicalPath: spec.Identity.CanonicalPath,
			ConfigHash:    spec.ConfigHash,
			Service:       serviceName,
		})
		if err != nil {
			return nil, err
		}
		labels[docker.LabelApp] = targetApp.Name
		labels[docker.LabelRuntime] = targetApp.Runtime
		labels[docker.LabelWorker] = wk.Name

		env := make(map[string]string, len(base.Environment))
		for k, v := range base.Environment {
			env[k] = v
		}
		// The app container installs dependencies into the volume the worker
		// shares; on a first start the worker must wait for that to finish, or
		// it crashes on an empty node_modules / venv and exhausts its restarts.
		waitForDeps := base.Environment["SLD_INSTALL"] != "" && base.Environment["SLD_DEPS_HASH"] != "" && base.Environment["SLD_DEPS_DIR"] != ""
		// Strip dev-server bootstrap variables so the worker only executes its own command.
		for _, k := range []string{"SLD_COMMAND", "SLD_RUN", "SLD_INSTALL", "SLD_PRELUDE", "SLD_DEPS_HASH", "SLD_WORKSPACE_DEPS"} {
			delete(env, k)
		}
		if waitForDeps {
			env["SLD_DEPS_HASH"] = base.Environment["SLD_DEPS_HASH"] // compared with the app's marker only
		}
		// Workers don't need Xdebug slowing down queue processing unless explicitly set.
		if targetApp.Runtime == config.RuntimePHP && targetApp.EffectiveDebugMode() == "" {
			env["XDEBUG_MODE"] = "off"
		}

		// Match app container privilege model: langDriver images start as 0:0 and
		// drop to SLD_UID:SLD_GID via setpriv (preserving $HOME creation), while
		// sld-php's entrypoint syncs www-data to WWWUSER:WWWGROUP and uses gosu.
		workerUser := base.User
		cmd := []string{"sh", "-c", wk.Command}
		prelude := ""
		if waitForDeps {
			prelude = workerDepsWait
		}
		nodeShims := ""
		if targetApp.Runtime == config.RuntimeNode {
			nodeShims = `mkdir -p /tmp/sld-home/.local/bin && { [ -x /tmp/sld-home/.local/bin/pnpm ] || corepack enable --install-directory /tmp/sld-home/.local/bin pnpm yarn 2>/dev/null || true; }; `
		}
		if base.User == "0:0" {
			env["SLD_WORKER_CMD"] = wk.Command
			cmd = []string{"sh", "-c", prelude + `set -e; if [ -n "$HOME" ]; then mkdir -p "$HOME"; if [ "$SLD_UID" != "" ] && [ "$SLD_UID" != "0" ]; then chown "$SLD_UID:$SLD_GID" "$HOME" 2>/dev/null || true; fi; fi; if [ -n "$SLD_UID" ] && [ "$SLD_UID" != "0" ] && command -v setpriv >/dev/null 2>&1; then exec setpriv --reuid="$SLD_UID" --regid="$SLD_GID" --clear-groups -- sh -c '` + nodeShims + `exec sh -c "$SLD_WORKER_CMD"'; fi; ` + nodeShims + `exec sh -c "$SLD_WORKER_CMD"`}
		} else if waitForDeps || nodeShims != "" {
			env["SLD_WORKER_CMD"] = wk.Command
			cmd = []string{"sh", "-c", prelude + nodeShims + `exec sh -c "$SLD_WORKER_CMD"`}
		}

		var nets []string
		for _, n := range base.Networks {
			if n != GlobalNetwork {
				nets = append(nets, n)
			}
		}
		if len(nets) == 0 {
			nets = []string{spec.Identity.NetworkName()}
		}

		wkMem, _ := config.ParseMemoryLimit(wk.Memory)
		wkCPUs := config.CPUsToNano(wk.CPUs)
		out = append(out, &reconcile.DesiredContainer{
			Name:           spec.Identity.WorkerContainerName(wk.Name),
			Service:        serviceName,
			Image:          base.Image,
			Cmd:            cmd,
			WorkingDir:     base.WorkingDir,
			User:           workerUser,
			Labels:         labels,
			Environment:    env,
			Networks:       nets,
			Mounts:         append([]reconcile.Mount(nil), base.Mounts...),
			Volumes:        append([]string(nil), base.Volumes...),
			MemoryBytes:    wkMem,
			NanoCPUs:       wkCPUs,
			ExtraHosts:     append([]string(nil), base.ExtraHosts...),
			RestartPolicy:  "on-failure:5",
			SkipHealthWait: true,
		})
	}
	return out, nil
}

// workerDepsWait is a shell prelude that blocks a worker until the app
// container has installed dependencies (its marker in the shared deps volume
// matches SLD_DEPS_HASH), for at most 15 minutes.
const workerDepsWait = `waited=0; while [ "$(cat "$SLD_DEPS_DIR/.sld-deps-hash" 2>/dev/null)" != "$SLD_DEPS_HASH" ]; do ` +
	`if [ "$waited" -ge 900 ]; then echo "[sld] dependencies still not installed after 15 minutes; starting the worker anyway"; break; fi; ` +
	`if [ $((waited % 30)) -eq 0 ]; then echo "[sld] worker waiting for the app container to install dependencies..."; fi; ` +
	`sleep 2; waited=$((waited + 2)); done; `

// findWorkerBaseContainer returns the execution container for appName
// (preferring the PHP-FPM/CLI container over an nginx sidecar).
func findWorkerBaseContainer(containers []*reconcile.DesiredContainer, appName string) *reconcile.DesiredContainer {
	var fallback *reconcile.DesiredContainer
	for _, c := range containers {
		if c.Labels[docker.LabelApp] != appName {
			continue
		}
		if c.Service == docker.ServiceNginx {
			continue
		}
		if c.Service == docker.ServicePHP {
			return c
		}
		if fallback == nil {
			fallback = c
		}
	}
	return fallback
}

// finalizeContainer stamps a container with the hash of its own spec. A
// container is recreated exactly when its spec changes, so editing one app
// leaves the project's other containers running (ADR 0006).
func finalizeContainer(c *reconcile.DesiredContainer) {
	delete(c.Labels, docker.LabelConfigHash)
	c.ConfigHash = specHash(c)
	c.Labels[docker.LabelConfigHash] = c.ConfigHash
}

// serviceEnv returns the connection variables apps use to reach the project's
// services, in both Laravel-style (DB_HOST, ...) and URL form (DATABASE_URL, ...).
func (o *Orchestrator) serviceEnv(spec *ProjectSpec) (map[string]string, error) {
	id, cfg := spec.Identity, spec.Config
	env := map[string]string{}

	if db := cfg.Services.Database; db.Type != "" {
		pass, err := secret.GetOrGenerate(spec.ProjectRoot, "db_password", 16)
		if err != nil {
			return nil, fmt.Errorf("failed to generate DB password: %w", err)
		}
		host, port, name, user := id.DBContainerName(), resolveDBPort(db.Type), resolveProjectDBName(spec), cfg.Name
		env["DB_CONNECTION"] = resolveDBConnection(db.Type)
		env["DB_HOST"] = host
		env["DB_PORT"] = port
		env["DB_DATABASE"] = name
		env["DB_USERNAME"] = user
		env["DB_PASSWORD"] = pass
		scheme := "mysql"
		if resolveDBConnection(db.Type) == "pgsql" {
			scheme = "postgresql"
		}
		u := url.URL{Scheme: scheme, User: url.UserPassword(user, pass), Host: host + ":" + port, Path: "/" + name}
		env["DATABASE_URL"] = u.String()
	}
	if cfg.Services.Redis.Enabled {
		env["REDIS_HOST"] = id.RedisContainerName()
		env["REDIS_PORT"] = "6379"
		env["REDIS_URL"] = "redis://" + id.RedisContainerName() + ":6379"
	}
	if cfg.Services.Mailpit.Enabled {
		env["MAIL_MAILER"] = "smtp"
		env["MAIL_HOST"] = id.MailpitContainerName()
		env["MAIL_PORT"] = "1025"
		env["SMTP_HOST"] = id.MailpitContainerName()
		env["SMTP_PORT"] = "1025"
	}
	return env, nil
}

// buildImage builds a dockerfile app's image, streaming the build log.
func (o *Orchestrator) buildImage(ctx context.Context, b *appruntime.Build) (string, error) {
	builder, ok := o.engine.(docker.Builder)
	if !ok {
		return "", fmt.Errorf("docker engine does not support image builds")
	}
	fmt.Printf("[SLD] Building image for app %q (%s)...\n", b.App, b.Tag)
	return builder.BuildImage(ctx, docker.BuildOptions{
		ContextDir: b.ContextDir,
		Dockerfile: b.Dockerfile,
		Target:     b.Target,
		BuildArgs:  b.BuildArgs,
		Tag:        b.Tag,
		Output:     o.buildLog,
	})
}

// writeFileRoutes replaces a project's Traefik file routes with routes.
func (o *Orchestrator) writeFileRoutes(projectID string, routes []*appruntime.FileRoute) error {
	certMgr, err := o.CertManager()
	if err != nil {
		return err
	}
	dir := certMgr.TraefikDir()
	// Files are route-<router>.yml; router names are "<id>" or "<id>-<app>".
	belongs := func(name string) bool {
		return name == "route-"+projectID+".yml" || strings.HasPrefix(name, "route-"+projectID+"-")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read router config: %w", err)
	}
	for _, e := range entries {
		if belongs(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("failed to remove stale route %s: %w", e.Name(), err)
			}
		}
	}
	for _, r := range routes {
		path := filepath.Join(dir, "route-"+r.Name+".yml")
		if err := os.WriteFile(path, []byte(appruntime.RenderFileRoute(r)), 0o644); err != nil {
			return fmt.Errorf("failed to write route %s: %w", r.Name, err)
		}
	}
	return nil
}

// buildDatabase creates the database container spec (MySQL, MariaDB, or PostgreSQL).
func (o *Orchestrator) buildDatabase(spec *ProjectSpec) (*reconcile.DesiredContainer, error) {
	id := spec.Identity
	dbCfg := spec.Config.Services.Database

	image, env, err := resolveDatabaseImage(dbCfg, spec)
	if err != nil {
		return nil, err
	}

	labels, err := docker.BuildContainerLabels(docker.LabelParams{
		ProjectID:     id.ID,
		CanonicalPath: id.CanonicalPath,
		ConfigHash:    spec.ConfigHash,
		Service:       docker.ServiceDB,
	})
	if err != nil {
		return nil, err
	}

	var ports []string
	if dbCfg.ExposePort > 0 {
		ports = []string{o.env.PublishPort(dbCfg.ExposePort, resolveDBPort(dbCfg.Type))}
	}

	var mounts []reconcile.Mount
	if initMount, err := o.dbInitMount(dbCfg.Type); err == nil && initMount.Target != "" {
		mounts = append(mounts, initMount)
	}

	return &reconcile.DesiredContainer{
		Name:        id.DBContainerName(),
		Service:     docker.ServiceDB,
		Image:       image,
		ConfigHash:  spec.ConfigHash,
		Labels:      labels,
		Environment: env,
		Ports:       ports,
		Networks:    []string{id.NetworkName()},
		Mounts:      mounts,
		Volumes: []string{
			fmt.Sprintf("%s:%s", id.DBVolumeName(), resolveDBDataDir(dbCfg.Type)),
		},
		Healthcheck: resolveDBHealthcheck(dbCfg.Type),
	}, nil
}

// buildRedis creates the Redis container spec.
func (o *Orchestrator) buildRedis(spec *ProjectSpec) (*reconcile.DesiredContainer, error) {
	id := spec.Identity

	version := spec.Config.Services.Redis.Version
	if version == "" {
		version = "7-alpine"
	}
	redisImage := fmt.Sprintf("redis:%s", version)

	labels, err := docker.BuildContainerLabels(docker.LabelParams{
		ProjectID:     id.ID,
		CanonicalPath: id.CanonicalPath,
		ConfigHash:    spec.ConfigHash,
		Service:       docker.ServiceRedis,
	})
	if err != nil {
		return nil, err
	}

	return &reconcile.DesiredContainer{
		Name:       id.RedisContainerName(),
		Service:    docker.ServiceRedis,
		Image:      redisImage,
		ConfigHash: spec.ConfigHash,
		Labels:     labels,
		Networks:   []string{id.NetworkName()},
		Volumes: []string{
			fmt.Sprintf("%s:/data", id.RedisVolumeName()),
		},
		Healthcheck: &reconcile.HealthcheckConfig{
			Test:        []string{"CMD", "redis-cli", "ping"},
			Interval:    5 * time.Second,
			Timeout:     2 * time.Second,
			StartPeriod: 2 * time.Second,
			Retries:     3,
		},
	}, nil
}

// buildMailpit creates the Mailpit container spec; its UI is served on mail.<domain>.
func (o *Orchestrator) buildMailpit(spec *ProjectSpec) (*reconcile.DesiredContainer, error) {
	id := spec.Identity

	labels, err := docker.BuildContainerLabels(docker.LabelParams{
		ProjectID:     id.ID,
		CanonicalPath: id.CanonicalPath,
		Service:       "mailpit",
	})
	if err != nil {
		return nil, err
	}

	// App routers are "<id>-<app>" and app names start with a letter, so "--" cannot collide.
	router := id.ID + "--mailpit"
	rule := appruntime.HostRule("mail." + spec.Config.Domain.Name)
	labels["traefik.enable"] = "true"
	labels["traefik.docker.network"] = GlobalNetwork
	labels["traefik.http.routers."+router+".rule"] = rule
	labels["traefik.http.routers."+router+".entrypoints"] = "web"
	labels["traefik.http.services."+router+".loadbalancer.server.port"] = "8025"
	if spec.Config.Domain.TLS {
		labels["traefik.http.routers."+router+"-secure.rule"] = rule
		labels["traefik.http.routers."+router+"-secure.entrypoints"] = "websecure"
		labels["traefik.http.routers."+router+"-secure.tls"] = "true"
	}

	return &reconcile.DesiredContainer{
		Name:     id.MailpitContainerName(),
		Service:  "mailpit",
		Image:    MailpitImage,
		Labels:   labels,
		Networks: []string{id.NetworkName(), GlobalNetwork},
	}, nil
}

// ensureVolumes creates the project's named volumes: database, Redis and app dependency caches.
func (o *Orchestrator) ensureVolumes(ctx context.Context, spec *ProjectSpec, extra []string) error {
	id := spec.Identity
	cfg := spec.Config

	volLabels, err := docker.BuildVolumeLabels(docker.LabelParams{
		ProjectID:     id.ID,
		CanonicalPath: id.CanonicalPath,
		ConfigHash:    spec.ConfigHash,
	})
	if err != nil {
		return err
	}

	names := append([]string(nil), extra...)
	if cfg.Services.Database.Type != "" {
		names = append(names, id.DBVolumeName())
	}
	if cfg.Services.Redis.Enabled {
		names = append(names, id.RedisVolumeName())
	}
	for _, name := range names {
		if _, err := o.engine.EnsureVolume(ctx, name, volLabels); err != nil {
			return fmt.Errorf("failed to ensure volume %s: %w", name, err)
		}
	}
	return nil
}

// isMissingNetwork reports whether Docker refused to start a container because
// a network it was attached to no longer exists ("failed to set up container
// networking: network 9f41... not found").
func isMissingNetwork(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "network") && strings.Contains(msg, "not found")
}

// applyPlan executes a single reconciliation plan entry and returns the resulting container ID (if started/created).
func (o *Orchestrator) applyPlan(ctx context.Context, plan reconcile.DesiredResourcePlan) (string, error) {
	switch plan.Action {
	case reconcile.ActionNoOp:
		return "", nil

	case reconcile.ActionCreate:
		id, err := o.engine.CreateContainer(ctx, plan.Desired)
		if err != nil {
			return "", err
		}
		if err := o.engine.StartContainer(ctx, id); err != nil {
			return "", err
		}
		return id, nil

	case reconcile.ActionStart:
		err := o.engine.StartContainer(ctx, plan.Actual.ID)
		if err == nil {
			return plan.Actual.ID, nil
		}
		if !isMissingNetwork(err) || plan.Desired == nil {
			return "", err
		}
		// The container still points at a network that was removed (e.g. by
		// `docker network prune` while it was stopped); Docker cannot start
		// it. Recreate it from the same spec: its named volumes are kept.
		_ = o.engine.RemoveContainer(ctx, plan.Actual.ID, true)
		id, err := o.engine.CreateContainer(ctx, plan.Desired)
		if err != nil {
			return "", err
		}
		if err := o.engine.StartContainer(ctx, id); err != nil {
			return "", err
		}
		return id, nil

	case reconcile.ActionRecreate:
		if plan.Actual != nil {
			if plan.Actual.State == "running" {
				_ = o.engine.StopContainer(ctx, plan.Actual.ID, 10)
			}
			_ = o.engine.RemoveContainer(ctx, plan.Actual.ID, true)
		}
		id, err := o.engine.CreateContainer(ctx, plan.Desired)
		if err != nil {
			return "", err
		}
		if err := o.engine.StartContainer(ctx, id); err != nil {
			return "", err
		}
		return id, nil

	case reconcile.ActionRemove:
		if plan.Actual != nil {
			if plan.Actual.State == "running" {
				_ = o.engine.StopContainer(ctx, plan.Actual.ID, 10)
			}
			return "", o.engine.RemoveContainer(ctx, plan.Actual.ID, true)
		}
		return "", nil

	default:
		return "", fmt.Errorf("unknown action: %s", plan.Action)
	}
}

// waitForHealthy polls a container's Docker health check until healthy, unhealthy, exited, or timeout.
// Containers without a Docker healthcheck return immediately.
func (o *Orchestrator) waitForHealthy(ctx context.Context, containerID, name string) error {
	timeout := o.healthTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	interval := o.healthPollInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}

	deadline := time.Now().Add(timeout)
	for {
		inspect, err := o.engine.InspectContainer(ctx, containerID)
		if err != nil {
			return fmt.Errorf("failed to inspect %s during health check: %w", name, err)
		}

		// No state or no healthcheck configured (e.g. Mailpit, Node, or mock engine) -> ready immediately
		if inspect.ContainerJSONBase == nil || inspect.State == nil {
			return nil
		}
		if inspect.State.Status == "exited" || inspect.State.Status == "dead" {
			stderrTail := o.readContainerStderrTail(ctx, containerID)
			if stderrTail != "" {
				return fmt.Errorf("container %s exited unexpectedly (exit code %d):\n%s", name, inspect.State.ExitCode, stderrTail)
			}
			return fmt.Errorf("container %s exited unexpectedly (exit code %d)", name, inspect.State.ExitCode)
		}
		if inspect.State.Health == nil {
			return nil
		}

		switch inspect.State.Health.Status {
		case "healthy":
			return nil
		case "unhealthy":
			stderrTail := o.readContainerStderrTail(ctx, containerID)
			if stderrTail != "" {
				return fmt.Errorf("container %s became unhealthy:\n%s", name, stderrTail)
			}
			return fmt.Errorf("container %s became unhealthy", name)
		}

		if time.Now().After(deadline) {
			stderrTail := o.readContainerStderrTail(ctx, containerID)
			if stderrTail != "" {
				return fmt.Errorf("timed out waiting for %s to become healthy:\n%s", name, stderrTail)
			}
			return fmt.Errorf("timed out waiting for %s to become healthy", name)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
			if interval < 2*time.Second {
				interval += 250 * time.Millisecond
			}
		}
	}
}

func (o *Orchestrator) readContainerStderrTail(ctx context.Context, containerID string) string {
	reader, err := o.engine.ContainerLogs(ctx, containerID, container.LogsOptions{
		ShowStderr: true,
		ShowStdout: false,
		Tail:       "20",
	})
	if err != nil || reader == nil {
		return ""
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 8192))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var stderrBuf bytes.Buffer
	if _, err := stdcopy.StdCopy(io.Discard, &stderrBuf, bytes.NewReader(raw)); err == nil && stderrBuf.Len() > 0 {
		return strings.TrimSpace(stderrBuf.String())
	}
	return strings.TrimSpace(string(raw))
}

func resolveDBHealthcheck(dbType string) *reconcile.HealthcheckConfig {
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		return &reconcile.HealthcheckConfig{
			Test:        []string{"CMD-SHELL", `pg_isready -h 127.0.0.1 -U "$POSTGRES_USER" -d "${POSTGRES_DB:-postgres}" || exit 1`},
			Interval:    5 * time.Second,
			Timeout:     3 * time.Second,
			StartPeriod: 10 * time.Second,
			Retries:     5,
		}
	case "mariadb":
		return &reconcile.HealthcheckConfig{
			Test:        []string{"CMD-SHELL", "if command -v healthcheck.sh >/dev/null 2>&1; then healthcheck.sh --connect --innodb_initialized; elif command -v mariadb-admin >/dev/null 2>&1; then mariadb-admin ping -h 127.0.0.1 --silent; else mysqladmin ping -h 127.0.0.1 --silent; fi || exit 1"},
			Interval:    5 * time.Second,
			Timeout:     3 * time.Second,
			StartPeriod: 10 * time.Second,
			Retries:     5,
		}
	default:
		return &reconcile.HealthcheckConfig{
			Test:        []string{"CMD-SHELL", "mysqladmin ping -h 127.0.0.1 --silent || exit 1"},
			Interval:    5 * time.Second,
			Timeout:     3 * time.Second,
			StartPeriod: 10 * time.Second,
			Retries:     5,
		}
	}
}

// --- Helpers ---

// fallbackUID is used when the real owner is unknown or root (Docker Desktop VMs).
const fallbackUID = "1000"

// ProjectOwner returns the UID/GID that project containers should run as so
// files they create belong to the developer. Inside a container SLD's own UID
// is meaningless, so it uses the owner of the mounted project directory.
func (o *Orchestrator) ProjectOwner(projectRoot string) (string, string) {
	if o.env.InContainer() {
		if uid, gid, ok := hostenv.OwnerOf(projectRoot); ok && uid != "0" {
			return uid, gid
		}
		return fallbackUID, fallbackUID
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return fallbackUID, fallbackUID // Docker Desktop VM default
	}
	return strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
}

// ProjectTLSHosts lists the host names a project's certificate must cover.
func ProjectTLSHosts(cfg *config.Config) []string {
	return cfg.Hostnames()
}

// specHash fingerprints the parts of a container spec that require recreation.
//
// Everything that defines the container counts: command, environment, user
// and labels too, so editing an app's env or command, its domain or HTTPS
// (router labels) in .sld/config.yaml takes effect on the next start instead
// of being ignored by an existing container. fmt prints maps in sorted key
// order, so the hash is stable.
func specHash(d *reconcile.DesiredContainer) string {
	labels := make(map[string]string, len(d.Labels))
	for k, v := range d.Labels {
		if k != docker.LabelConfigHash {
			labels[k] = v
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s|%q|%q|%q|%+v", d.Image, d.Ports, d.Networks, d.Volumes, d.Mounts)
	fmt.Fprintf(h, "|%q|%q|%q|%q|%q|%q", d.Cmd, d.WorkingDir, d.User, d.Environment, d.ExtraHosts, labels)
	if d.Healthcheck != nil {
		fmt.Fprintf(h, "|%+v", *d.Healthcheck)
	}
	if d.MemoryBytes > 0 || d.NanoCPUs > 0 {
		fmt.Fprintf(h, "|mem=%d|cpu=%d", d.MemoryBytes, d.NanoCPUs)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func resolveDBConnection(dbType string) string {
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		return "pgsql"
	default:
		return "mysql"
	}
}

func resolveDBPort(dbType string) string {
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		return "5432"
	default:
		return "3306"
	}
}

func resolveDBDataDir(dbType string) string {
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		return "/var/lib/postgresql/data"
	default:
		return "/var/lib/mysql"
	}
}

func resolveDatabaseImage(dbCfg config.DatabaseConfig, spec *ProjectSpec) (string, map[string]string, error) {
	dbPass, err := secret.GetOrGenerate(spec.ProjectRoot, "db_password", 16)
	if err != nil {
		return "", nil, fmt.Errorf("failed to generate DB password: %w", err)
	}

	dbName := resolveProjectDBName(spec)
	dbUser := spec.Config.Name

	switch strings.ToLower(dbCfg.Type) {
	case "mysql":
		return fmt.Sprintf("mysql:%s", dbCfg.Version), map[string]string{
			"MYSQL_ROOT_PASSWORD": dbPass,
			"MYSQL_DATABASE":      dbName,
			"MYSQL_USER":          dbUser,
			"MYSQL_PASSWORD":      dbPass,
		}, nil

	case "mariadb":
		return fmt.Sprintf("mariadb:%s", dbCfg.Version), map[string]string{
			"MYSQL_ROOT_PASSWORD": dbPass,
			"MYSQL_DATABASE":      dbName,
			"MYSQL_USER":          dbUser,
			"MYSQL_PASSWORD":      dbPass,
		}, nil

	case "postgres", "postgresql":
		return fmt.Sprintf("postgres:%s", dbCfg.Version), map[string]string{
			"POSTGRES_DB":       dbName,
			"POSTGRES_USER":     dbUser,
			"POSTGRES_PASSWORD": dbPass,
		}, nil

	default:
		return "", nil, fmt.Errorf("unsupported database type: %s", dbCfg.Type)
	}
}

var (
	safeSQLDBNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	safeSQLUserRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// DefaultTestingDBName is the isolated database auto-provisioned alongside each
// project's primary database so Laravel RefreshDatabase / PHPUnit / Pest tests
// never touch development data.
const DefaultTestingDBName = "testing"

// resolveProjectDBName picks the project's canonical *_db database name:
// explicit config name, else an existing *_db (or branch *_db__*) from .env,
// else project.DefaultDatabaseName(cfg.Name).
func resolveProjectDBName(spec *ProjectSpec) string {
	if spec == nil || spec.Config == nil {
		return "project_db"
	}
	if n := strings.TrimSpace(spec.Config.Services.Database.Name); n != "" {
		return n
	}
	if spec.ProjectRoot != "" {
		if raw, err := os.ReadFile(filepath.Join(spec.ProjectRoot, ".env")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				t := strings.TrimSpace(line)
				if v, ok := strings.CutPrefix(t, "DB_DATABASE="); ok {
					val := strings.Trim(strings.TrimSpace(v), `"'`)
					if safeSQLDBNameRe.MatchString(val) && (strings.HasSuffix(val, "_db") || strings.Contains(val, "__")) {
						return val
					}
				}
			}
		}
	}
	return project.DefaultDatabaseName(spec.Config.Name)
}

// ensureDatabaseExists makes sure both the project's primary *_db database AND
// its isolated `testing` database exist with full privileges for the project's
// database user — even when the data volume was previously initialized before
// the /docker-entrypoint-initdb.d script existed.
func (o *Orchestrator) ensureDatabaseExists(ctx context.Context, containerID string, spec *ProjectSpec) {
	execer, ok := o.engine.(docker.Executor)
	if !ok {
		return
	}
	dbName := resolveProjectDBName(spec)
	dbUser := strings.TrimSpace(spec.Config.Name)
	if !safeSQLDBNameRe.MatchString(dbName) {
		return
	}
	ectx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	switch strings.ToLower(spec.Config.Services.Database.Type) {
	case "mysql", "mariadb":
		sqlStmt := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`; CREATE DATABASE IF NOT EXISTS `%s`;", dbName, DefaultTestingDBName)
		if safeSQLUserRe.MatchString(dbUser) {
			if dbPass, err := secret.GetOrGenerate(spec.ProjectRoot, "db_password", 16); err == nil && dbPass != "" {
				// Escape backslashes before single quotes so passwords containing \ or \' cannot break SQL literals.
				escPass := strings.ReplaceAll(dbPass, `\`, `\\`)
				escPass = strings.ReplaceAll(escPass, "'", "''")
				sqlStmt += fmt.Sprintf(
					" CREATE USER IF NOT EXISTS '%s'@'%%' IDENTIFIED BY '%s'; ALTER USER '%s'@'%%' IDENTIFIED BY '%s';",
					dbUser, escPass, dbUser, escPass,
				)
			}
			sqlStmt += fmt.Sprintf(
				" GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'; GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'; FLUSH PRIVILEGES;",
				dbName, dbUser, DefaultTestingDBName, dbUser,
			)
		}
		script := `cli=mysql; command -v mariadb >/dev/null 2>&1 && cli=mariadb; pw="${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}"; "$cli" -u root -p"$pw" -e "$1" || "$cli" -u root -e "$1"`
		var stderrBuf bytes.Buffer
		exitCode, err := execer.Exec(ectx, containerID, docker.ExecOptions{
			Cmd:    []string{"sh", "-c", script, "sh", sqlStmt},
			Stdout: io.Discard,
			Stderr: &stderrBuf,
		})
		if (err != nil || exitCode != 0) && o.buildLog != nil {
			fmt.Fprintf(o.buildLog, "[sld] warning: database bootstrap/sync failed for %s (exit %d): %v %s\n", dbName, exitCode, err, strings.TrimSpace(stderrBuf.String()))
		}
	case "postgres", "postgresql":
		if !safeSQLUserRe.MatchString(dbUser) {
			return
		}
		dbs := []string{dbName, DefaultTestingDBName}
		var parts []string
		// Keep the Postgres role's password in sync with .sld/secrets.json
		// using psql's :"user" identifier and :'pw' literal escaping over stdin.
		parts = append(parts,
			`if [ -n "$POSTGRES_PASSWORD" ]; then printf 'ALTER ROLE :"user" WITH PASSWORD :'\''pw'\'';\n' | psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -v user="$POSTGRES_USER" -v pw="$POSTGRES_PASSWORD"; fi`,
		)
		for _, target := range dbs {
			parts = append(parts,
				fmt.Sprintf(`(printf "SELECT 1 FROM pg_database WHERE datname = :'db';\n" | psql -tA -U "$POSTGRES_USER" -d postgres -v db=%q | grep -q 1 || printf 'CREATE DATABASE :"db";\n' | psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -v db=%q)`, target, target),
				fmt.Sprintf(`printf 'GRANT ALL PRIVILEGES ON DATABASE :"db" TO :"user";\n' | psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -v db=%q -v user="$POSTGRES_USER"`, target),
			)
		}
		var stderrBuf bytes.Buffer
		exitCode, err := execer.Exec(ectx, containerID, docker.ExecOptions{
			Cmd:    []string{"sh", "-c", strings.Join(parts, " && ")},
			Stdout: io.Discard,
			Stderr: &stderrBuf,
		})
		if (err != nil || exitCode != 0) && o.buildLog != nil {
			fmt.Fprintf(o.buildLog, "[sld] warning: postgres bootstrap/sync failed for %s (exit %d): %v %s\n", dbName, exitCode, err, strings.TrimSpace(stderrBuf.String()))
		}
	}
}
