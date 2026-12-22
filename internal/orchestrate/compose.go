package orchestrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
)

// ComposeImage runs `docker compose` for projects with their own compose stack,
// so neither the host nor the SLD image needs a docker CLI.
const ComposeImage = "docker:27.5.1-cli"

const composeMountDir = "/sld-compose"

// mergeComposeStacks combines apps that route to the same compose stack.
func mergeComposeStacks(stacks []*appruntime.ComposeStack) []*appruntime.ComposeStack {
	byKey := map[string]*appruntime.ComposeStack{}
	var out []*appruntime.ComposeStack
	for _, s := range stacks {
		key := s.Dir + "|" + strings.Join(s.Files, ",")
		if existing, ok := byKey[key]; ok {
			existing.Routes = append(existing.Routes, s.Routes...)
			existing.KeepPorts = existing.KeepPorts || s.KeepPorts
			continue
		}
		copied := *s
		copied.Routes = append([]appruntime.ComposeRoute(nil), s.Routes...)
		byKey[key] = &copied
		out = append(out, &copied)
	}
	return out
}

// composeStackID names a stack's override file.
func composeStackID(projectID string, s *appruntime.ComposeStack) string {
	h := sha256.Sum256([]byte(s.Dir + "|" + strings.Join(s.Files, ",")))
	return projectID + "-" + hex.EncodeToString(h[:])[:8]
}

func (o *Orchestrator) composeDir() (string, error) {
	dir := filepath.Join(o.env.DataDir(), "compose")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", dir, err)
	}
	return dir, nil
}

// upComposeStack generates the SLD override for a stack and runs `up -d`.
func (o *Orchestrator) upComposeStack(ctx context.Context, spec *ProjectSpec, stack *appruntime.ComposeStack) error {
	var cfgOut, errOut bytes.Buffer
	if err := o.runCompose(ctx, spec, stack, "", []string{"config", "--format", "json"}, &cfgOut, &errOut); err != nil {
		return fmt.Errorf("docker compose config failed: %w\n%s", err, tail(errOut.String()))
	}
	var resolved composeConfig
	if err := json.Unmarshal(cfgOut.Bytes(), &resolved); err != nil {
		return fmt.Errorf("could not read docker compose config: %w", err)
	}
	for _, r := range stack.Routes {
		if _, ok := resolved.Services[r.Service]; !ok {
			return fmt.Errorf("app %q: compose service %q not found (services: %s)", r.App, r.Service, strings.Join(resolved.serviceNames(), ", "))
		}
	}

	out := o.buildLog
	if out == nil {
		out = io.Discard
	}

	envOverrides := publicURLOverrides(stack, &resolved, o.env.SiteURL)
	for _, service := range resolved.serviceNames() {
		fixes := envOverrides[service]
		keys := make([]string, 0, len(fixes))
		for k := range fixes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if orig := resolved.Services[service].Environment[k]; orig != nil && *orig != "" {
				fmt.Fprintf(out, "[SLD] %s: %s=%s (the project's env files have %s; they are left as they are)\n",
					service, k, fixes[k], *orig)
			}
		}
	}

	ghost, err := project.LoadGhost(spec.ProjectRoot)
	if err != nil {
		return err
	}
	var names *ghostNames
	if ghost != nil {
		names = ghostRenames(ghostComposeProject(spec.ProjectRoot, stack), &resolved)
		for _, shared := range names.shared {
			fmt.Fprintf(out, "[SLD] ⚠️  the external %s is shared with the original project\n", shared)
		}
		if envOverrides == nil {
			envOverrides = map[string]map[string]string{}
		}
		for service, env := range ghostDatabaseEnv(ghost, &resolved) {
			if envOverrides[service] == nil {
				envOverrides[service] = map[string]string{}
			}
			for k, v := range env {
				envOverrides[service][k] = v
			}
		}
	}

	override, err := buildComposeOverride(spec, stack, &resolved, envOverrides, names)
	if err != nil {
		return err
	}
	dir, err := o.composeDir()
	if err != nil {
		return err
	}
	name := composeStackID(spec.Identity.ID, stack) + ".yaml"
	if err := os.WriteFile(filepath.Join(dir, name), override, 0o644); err != nil {
		return fmt.Errorf("failed to write compose override: %w", err)
	}

	// Create containers first without starting them, attach routed services to
	// GlobalNetwork (with no service-name aliases), and then start them so
	// Traefik's container-start watcher immediately sees the GlobalNetwork IP
	// instead of caching an unreachable private bridge IP.
	errOut.Reset()
	if err := o.runCompose(ctx, spec, stack, name, []string{"up", "--no-start"}, out, io.MultiWriter(out, &errOut)); err != nil {
		if !isMissingNetwork(errors.New(errOut.String())) {
			return fmt.Errorf("docker compose up --no-start failed for %s: %w\n%s", stack.Dir, err, tail(errOut.String()))
		}
		// Containers that still point at a removed network (e.g. after
		// `docker network prune` while the stack was stopped) cannot start,
		// and compose does not recreate them on its own. Recreating keeps
		// named and anonymous volumes.
		fmt.Fprintln(out, "[SLD] Some containers point at a network that no longer exists; recreating them...")
		errOut.Reset()
		if err := o.runCompose(ctx, spec, stack, name, []string{"up", "--no-start", "--force-recreate"}, out, io.MultiWriter(out, &errOut)); err != nil {
			return fmt.Errorf("docker compose up --no-start failed for %s: %w\n%s", stack.Dir, err, tail(errOut.String()))
		}
	}
	if err := o.connectComposeRoutes(ctx, spec, stack, resolved.Name); err != nil {
		return err
	}
	errOut.Reset()
	if err := o.runCompose(ctx, spec, stack, name, []string{"up", "-d", "--no-recreate"}, out, io.MultiWriter(out, &errOut)); err != nil {
		return fmt.Errorf("docker compose up failed for %s: %w\n%s", stack.Dir, err, tail(errOut.String()))
	}
	return o.connectComposeRoutes(ctx, spec, stack, resolved.Name)
}

// connectComposeRoutes attaches the routed services of a compose stack to the
// router network. SLD does this itself rather than listing the network in the
// override, because Compose registers a service's name (app, web, api, ...) as
// a DNS alias on every network the service joins. On the shared network those
// names collide between projects: another stack's nginx asking for "app" could
// reach this project's "app". Connected through the API, a container is known
// there only by its own unique name, which is all the router needs.
func (o *Orchestrator) connectComposeRoutes(ctx context.Context, spec *ProjectSpec, stack *appruntime.ComposeStack, composeProject string) error {
	routed := map[string]bool{}
	for _, r := range stack.Routes {
		routed[r.Service] = true
	}
	containers, err := o.engine.ListProjectContainers(ctx, spec.Identity.ID)
	if err != nil {
		return fmt.Errorf("listing compose containers: %w", err)
	}
	for _, c := range containers {
		if c.Labels[composeProjectLabel] != composeProject || !routed[c.Labels[docker.LabelService]] {
			continue
		}
		if err := o.engine.ConnectNetwork(ctx, GlobalNetwork, c.ID); err != nil {
			return fmt.Errorf("connecting %s to %s: %w", c.Name, GlobalNetwork, err)
		}
	}
	return nil
}

// composeProjectLabel is the label Docker Compose puts on a stack's containers.
const composeProjectLabel = "com.docker.compose.project"

// StopComposeStacks stops (down=false) or removes (down=true) the compose
// stacks of a project. removeVolumes adds `--volumes` to `down`.
func (o *Orchestrator) StopComposeStacks(ctx context.Context, spec *ProjectSpec, down, removeVolumes bool) error {
	plan, err := o.planProject(spec)
	if err != nil {
		return err
	}
	dir, err := o.composeDir()
	if err != nil {
		return err
	}
	for _, stack := range plan.composeStacks {
		name := composeStackID(spec.Identity.ID, stack) + ".yaml"
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			name = "" // never started by SLD; use the project's files only
			if ghost, err := project.LoadGhost(spec.ProjectRoot); err != nil {
				return err
			} else if ghost != nil {
				// Its files alone may name the original's volumes, which
				// `down --volumes` would delete; and there is nothing to stop.
				continue
			}
		}
		args := []string{"stop"}
		if down {
			args = []string{"down"}
			if removeVolumes {
				args = append(args, "--volumes")
			}
		}
		var errOut bytes.Buffer
		if err := o.runCompose(ctx, spec, stack, name, args, io.Discard, &errOut); err != nil {
			return fmt.Errorf("docker compose %s failed for %s: %w\n%s", args[0], stack.Dir, err, tail(errOut.String()))
		}
		if down && name != "" {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	return nil
}

// runCompose runs `docker compose` in a helper container. The project is
// mounted at the path the Docker daemon uses for it (see hostenv.MirrorMount),
// so relative bind mounts in the user's compose files resolve correctly.
func (o *Orchestrator) runCompose(ctx context.Context, spec *ProjectSpec, stack *appruntime.ComposeStack, overrideName string, args []string, stdout, stderr io.Writer) error {
	executor, ok := o.engine.(docker.Executor)
	if !ok {
		return fmt.Errorf("docker engine does not support running helper containers")
	}

	projectMount, _, err := o.env.MirrorMount(spec.ProjectRoot, false)
	if err != nil {
		return fmt.Errorf("compose projects must live in a host directory mounted into SLD: %w", err)
	}
	_, workDir, err := o.env.MirrorMount(stack.Dir, false)
	if err != nil {
		return err
	}

	cmd := []string{"docker", "compose"}
	if ghost, err := project.LoadGhost(spec.ProjectRoot); err != nil {
		return err
	} else if ghost != nil {
		cmd = append(cmd, "-p", ghostComposeProject(spec.ProjectRoot, stack))
	}
	for _, f := range stack.Files {
		cmd = append(cmd, "-f", f)
	}
	mounts := []reconcile.Mount{projectMount}
	if overrideName != "" {
		dir, err := o.composeDir()
		if err != nil {
			return err
		}
		overrideMount, err := o.env.MountFor(dir, composeMountDir, true)
		if err != nil {
			return err
		}
		mounts = append(mounts, overrideMount)
		cmd = append(cmd, "-f", composeMountDir+"/"+overrideName)
	}
	cmd = append(cmd, args...)

	code, err := executor.RunEphemeral(ctx, &reconcile.DesiredContainer{
		Image:      ComposeImage,
		WorkingDir: workDir,
		Volumes:    []string{"/var/run/docker.sock:/var/run/docker.sock"},
		Mounts:     mounts,
	}, docker.ExecOptions{Cmd: cmd, Stdout: stdout, Stderr: stderr})
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("exit code %d", code)
	}
	return nil
}

// composeConfig is the subset of `docker compose config --format json` SLD reads.
type composeConfig struct {
	Name     string                     `json:"name"`
	Services map[string]composeService  `json:"services"`
	Volumes  map[string]composeResource `json:"volumes"`
	Networks map[string]composeResource `json:"networks"`
}

// composeResource is a volume or network of a stack.
type composeResource struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
}

type composeService struct {
	Image         string         `json:"image"`
	ContainerName string         `json:"container_name"`
	Networks      map[string]any `json:"networks"`
	// Environment is what the container gets: env_file and environment
	// merged by compose. A nil value is a variable passed through unset.
	Environment map[string]*string `json:"environment"`
}

// isInfraImage reports whether an image is a pure infrastructure service
// (database, cache, mail, reverse proxy) that never runs a Vite dev server, so
// SLD avoids injecting dev-server env vars that would recreate it needlessly.
func isInfraImage(image string) bool {
	img := strings.ToLower(strings.TrimSpace(image))
	if img == "" {
		return false
	}
	if i := strings.LastIndex(img, "/"); i >= 0 {
		img = img[i+1:]
	}
	if i := strings.IndexAny(img, ":@"); i >= 0 {
		img = img[:i]
	}
	switch img {
	case "mysql", "mariadb", "postgres", "postgresql", "redis", "valkey",
		"memcached", "mongo", "mongodb", "mailpit", "mailhog", "rabbitmq",
		"nginx", "caddy", "traefik", "httpd", "haproxy", "phpmyadmin",
		"adminer", "clamav", "minio", "elasticsearch", "meilisearch":
		return true
	}
	return false
}

// publicURLOverrides finds, per service, settings that hold an app's own
// public URL but still point where the stack was served before SLD (e.g.
// APP_URL=http://localhost:8080 for a stack that published 8080). The
// corrected values go into the override's `environment:`, which compose
// prefers over env_file, so the project's files are not edited.
//
// A routed service gets its own app's URL. Other services (php-fpm, queue
// workers, schedulers, ...) get it only when the stack serves a single app;
// with several, which one they mean is unknown, so they are left alone.
func publicURLOverrides(stack *appruntime.ComposeStack, resolved *composeConfig, siteURL func(host string, tls bool) string) map[string]map[string]string {
	if len(stack.Routes) == 0 {
		return nil
	}
	var hosts []string
	apps := map[string]appruntime.ComposeRoute{}
	byService := map[string]appruntime.ComposeRoute{}
	for _, r := range stack.Routes {
		hosts = append(hosts, r.Hosts...)
		if _, ok := apps[r.App]; !ok {
			apps[r.App] = r
		}
		if _, ok := byService[r.Service]; !ok {
			byService[r.Service] = r
		}
	}
	viteAllowed := ""
	for _, h := range hosts {
		if v := appruntime.ViteAllowedHost(h); v != "" {
			viteAllowed = v
			break
		}
	}

	out := map[string]map[string]string{}
	for _, name := range resolved.serviceNames() {
		svc := resolved.Services[name]
		env := map[string]string{}
		for k, v := range svc.Environment {
			if v != nil {
				env[k] = *v
			}
		}

		var fixes map[string]string
		route, ok := byService[name]
		if !ok && len(apps) == 1 {
			route, ok = stack.Routes[0], true
		}
		if ok && len(route.Hosts) > 0 {
			fixes = appruntime.PublicURLOverrides(env, siteURL(route.Hosts[0], route.TLS), hosts)
		}

		// Vite 6+ blocks non-localhost Host headers (e.g. *.test) unless allowed.
		// Inject __VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS=.<tld> on non-infra
		// services so Vite / Nuxt / SvelteKit / Astro work on custom TLDs with
		// zero edits to project vite.config files.
		if viteAllowed != "" && !isInfraImage(svc.Image) && env[appruntime.ViteAllowedHostsEnv] == "" {
			if fixes == nil {
				fixes = map[string]string{}
			}
			fixes[appruntime.ViteAllowedHostsEnv] = viteAllowed
		}

		if len(fixes) > 0 {
			out[name] = fixes
		}
	}
	return out
}

func (c *composeConfig) serviceNames() []string {
	names := make([]string, 0, len(c.Services))
	for n := range c.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// buildComposeOverride labels every service as part of the SLD project, turns
// off Docker's automatic restarts, drops published host ports (unless
// keep_ports), and connects routed services to
// the router network with Traefik labels.
func buildComposeOverride(spec *ProjectSpec, stack *appruntime.ComposeStack, resolved *composeConfig, envOverrides map[string]map[string]string, ghost *ghostNames) ([]byte, error) {
	id := spec.Identity
	routes := map[string][]appruntime.ComposeRoute{}
	for _, r := range stack.Routes {
		routes[r.Service] = append(routes[r.Service], r)
	}

	str := func(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
	mapping := func() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }
	add := func(m *yaml.Node, k string, v *yaml.Node) { m.Content = append(m.Content, str(k), v) }

	services := mapping()
	for _, name := range resolved.serviceNames() {
		svc := mapping()

		labels := mapping()
		base := map[string]string{
			docker.LabelSLD:          "true",
			docker.LabelVersion:      docker.CurrentVersion,
			docker.LabelProject:      id.ID,
			docker.LabelProjectPath:  id.CanonicalPath,
			docker.LabelManagedBy:    docker.ManagedBySLD,
			docker.LabelResourceType: docker.ResourceTypeContainer,
			docker.LabelService:      name,
			docker.LabelRuntime:      "compose",
		}
		if rs := routes[name]; len(rs) > 0 {
			base[docker.LabelApp] = rs[0].App
			base["traefik.enable"] = "true"
			base["traefik.docker.network"] = GlobalNetwork
			for _, r := range rs {
				rule := appruntime.HostRule(r.Hosts...)
				base["traefik.http.routers."+r.RouterName+".rule"] = rule
				base["traefik.http.routers."+r.RouterName+".entrypoints"] = "web"
				base["traefik.http.routers."+r.RouterName+".service"] = r.RouterName
				base["traefik.http.services."+r.RouterName+".loadbalancer.server.port"] = fmt.Sprint(r.Port)
				if r.TLS {
					base["traefik.http.routers."+r.RouterName+"-secure.rule"] = rule
					base["traefik.http.routers."+r.RouterName+"-secure.entrypoints"] = "websecure"
					base["traefik.http.routers."+r.RouterName+"-secure.tls"] = "true"
					base["traefik.http.routers."+r.RouterName+"-secure.service"] = r.RouterName
				}
			}
		}
		keys := make([]string, 0, len(base))
		for k := range base {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(labels, k, str(base[k]))
		}
		add(svc, "labels", labels)

		// Start only when asked to (from SLD), never on its own when Docker
		// starts, whatever restart policy the project's compose file sets.
		// Quoted: a bare `no` is the boolean false in YAML 1.1 parsers.
		add(svc, "restart", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "no", Style: yaml.DoubleQuotedStyle})

		if !stack.KeepPorts {
			add(svc, "ports", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!reset", Style: yaml.FlowStyle})
		}

		if fixes := envOverrides[name]; len(fixes) > 0 {
			env := mapping()
			fixKeys := make([]string, 0, len(fixes))
			for k := range fixes {
				fixKeys = append(fixKeys, k)
			}
			sort.Strings(fixKeys)
			for _, k := range fixKeys {
				add(env, k, str(fixes[k]))
			}
			add(svc, "environment", env)
		}

		if ghost != nil {
			if container := ghost.containers[name]; container != "" {
				add(svc, "container_name", str(container))
			}
			if aliases := ghost.aliases[name]; len(aliases) > 0 && len(resolved.Services[name].Networks) > 0 {
				networks := mapping()
				for _, key := range sortedKeys(resolved.Services[name].Networks) {
					if resolved.Networks[key].External {
						continue // the original's containers may be on it
					}
					list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
					for _, alias := range aliases {
						list.Content = append(list.Content, str(alias))
					}
					network := mapping()
					add(network, "aliases", list)
					add(networks, key, network)
				}
				if len(networks.Content) > 0 {
					add(svc, "networks", networks)
				}
			}
		}

		// Routed services are connected to the router network after `up`
		// (connectComposeRoutes), not here: see there for why.
		add(services, name, svc)
	}

	root := mapping()
	add(root, "services", services)
	if ghost != nil {
		for _, section := range []struct {
			key   string
			names map[string]string
		}{{"volumes", ghost.volumes}, {"networks", ghost.networks}} {
			if len(section.names) == 0 {
				continue
			}
			m := mapping()
			for _, key := range sortedKeys(section.names) {
				resource := mapping()
				add(resource, "name", str(section.names[key]))
				add(m, key, resource)
			}
			add(root, section.key, m)
		}
	}

	var buf bytes.Buffer
	buf.WriteString("# Generated by SLD for " + id.ID + ". Do not edit; regenerated on every start.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("failed to encode compose override: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// tail returns the last lines of command output for error messages.
func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	return strings.Join(lines, "\n")
}
