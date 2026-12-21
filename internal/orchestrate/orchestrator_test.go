package orchestrate

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// mockEngine is a minimal test double for the Docker engine.
type mockEngine struct {
	pinged          bool
	networks        map[string]string
	removedNetworks []string
	volumes         map[string]string
	volumeLabels    map[string]map[string]string
	removedVolumes  []string
	containers      map[string]*reconcile.ActualContainer
	createdSpecs    []*reconcile.DesiredContainer
	createdNames    []string
	startedIDs      []string
	stoppedIDs      []string
	removedIDs      []string
	connectedNets   []string
	inspectFn       func(containerID string) types.ContainerJSON
	logsText        string
	failCreate      bool
	startErrs       map[string]error // StartContainer fails for these container IDs
}

func newMockEngine() *mockEngine {
	return &mockEngine{
		networks:     make(map[string]string),
		volumes:      make(map[string]string),
		volumeLabels: make(map[string]map[string]string),
		containers:   make(map[string]*reconcile.ActualContainer),
	}
}

func (m *mockEngine) Ping(ctx context.Context) error {
	m.pinged = true
	return nil
}

func (m *mockEngine) EnsureNetwork(ctx context.Context, name string, labels map[string]string) (string, error) {
	id := "net-" + name
	m.networks[name] = id
	return id, nil
}

func (m *mockEngine) RemoveNetwork(ctx context.Context, nameOrID string) error {
	m.removedNetworks = append(m.removedNetworks, nameOrID)
	delete(m.networks, nameOrID)
	return nil
}

func (m *mockEngine) EnsureVolume(ctx context.Context, name string, labels map[string]string) (string, error) {
	m.volumes[name] = name
	m.volumeLabels[name] = labels
	return name, nil
}

func (m *mockEngine) RemoveVolume(ctx context.Context, name string, force bool) error {
	m.removedVolumes = append(m.removedVolumes, name)
	delete(m.volumes, name)
	return nil
}

func (m *mockEngine) ListProjectVolumes(ctx context.Context, projectID string) ([]string, error) {
	var res []string
	for name, labels := range m.volumeLabels {
		if labels["com.supreme.sld.project"] == projectID {
			res = append(res, name)
		}
	}
	return res, nil
}

func (m *mockEngine) ListProjectContainers(ctx context.Context, projectID string) ([]*reconcile.ActualContainer, error) {
	var result []*reconcile.ActualContainer
	for _, c := range m.containers {
		if c.Labels["com.supreme.sld.project"] == projectID {
			result = append(result, c)
		}
	}
	return result, nil
}

func (m *mockEngine) ListAllContainers(ctx context.Context) ([]*reconcile.ActualContainer, error) {
	var result []*reconcile.ActualContainer
	for _, c := range m.containers {
		result = append(result, c)
	}
	return result, nil
}

func (m *mockEngine) CreateContainer(ctx context.Context, desired *reconcile.DesiredContainer) (string, error) {
	id := "cid-" + desired.Name
	m.createdSpecs = append(m.createdSpecs, desired)
	m.createdNames = append(m.createdNames, desired.Name)
	m.containers[desired.Name] = &reconcile.ActualContainer{
		ID:      id,
		Name:    desired.Name,
		Service: desired.Service,
		Image:   desired.Image,
		State:   "created",
		Labels:  desired.Labels,
	}
	return id, nil
}

func (m *mockEngine) StartContainer(ctx context.Context, containerID string) error {
	if err := m.startErrs[containerID]; err != nil {
		return err
	}
	m.startedIDs = append(m.startedIDs, containerID)
	for _, c := range m.containers {
		if c.ID == containerID {
			c.State = "running"
		}
	}
	return nil
}

func (m *mockEngine) StopContainer(ctx context.Context, containerID string, timeoutSeconds int) error {
	m.stoppedIDs = append(m.stoppedIDs, containerID)
	for _, c := range m.containers {
		if c.ID == containerID {
			c.State = "exited"
		}
	}
	return nil
}

func (m *mockEngine) RemoveContainer(ctx context.Context, containerID string, force bool) error {
	m.removedIDs = append(m.removedIDs, containerID)
	for name, c := range m.containers {
		if c.ID == containerID {
			delete(m.containers, name)
		}
	}
	return nil
}

func (m *mockEngine) ConnectNetwork(ctx context.Context, networkID, containerID string) error {
	m.connectedNets = append(m.connectedNets, networkID)
	return nil
}

func (m *mockEngine) InspectContainer(ctx context.Context, containerID string) (types.ContainerJSON, error) {
	if m.inspectFn != nil {
		return m.inspectFn(containerID), nil
	}
	return types.ContainerJSON{}, nil
}

func (m *mockEngine) ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(m.logsText)), nil
}

func (m *mockEngine) PullImage(ctx context.Context, imageName string) error {
	return nil
}

func (m *mockEngine) Close() error { return nil }

func TestEnsureGlobalInfra(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)

	err := orch.EnsureGlobalInfra(context.Background())
	if err != nil {
		t.Fatalf("EnsureGlobalInfra failed: %v", err)
	}

	// Global network should be created
	if _, ok := engine.networks[GlobalNetwork]; !ok {
		t.Error("expected sld-global network to be created")
	}

	// Router container should be created and started
	if len(engine.createdNames) != 1 || engine.createdNames[0] != RouterContainer {
		t.Errorf("expected router container to be created, got: %v", engine.createdNames)
	}
	if len(engine.startedIDs) != 1 {
		t.Errorf("expected 1 container started, got %d", len(engine.startedIDs))
	}
}

func TestBuildDesiredContainers_MinimalConfig(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)

	identity := &project.Identity{
		ID:            "my-app-abcd1234",
		Slug:          "my-app",
		Hash:          "abcd1234",
		CanonicalPath: "/home/dev/my-app",
	}

	cfg := &config.Config{
		Version: 2,
		Name:    "my-app",
		Apps:    phpApps("8.3"),
		Domain: config.DomainConfig{
			Name: "my-app.test",
		},
	}

	spec := &ProjectSpec{
		Identity:    identity,
		Config:      cfg,
		ConfigHash:  "hash123",
		ProjectRoot: "/home/dev/my-app",
	}

	containers, err := orch.buildDesiredContainers(spec)
	if err != nil {
		t.Fatalf("buildDesiredContainers failed: %v", err)
	}

	// Should have exactly PHP + Nginx = 2 containers
	if len(containers) != 2 {
		t.Fatalf("expected 2 containers (PHP + Nginx), got %d", len(containers))
	}

	// Verify PHP container
	php := containers[0]
	if want := identity.AppContainerName("web", "php"); php.Name != want {
		t.Errorf("expected PHP name %s, got %s", want, php.Name)
	}
	if php.Image != "insightifytech/sld-php:8.3" {
		t.Errorf("unexpected PHP image: %s", php.Image)
	}

	// Verify Nginx container
	nginx := containers[1]
	if want := identity.AppContainerName("web", "nginx"); nginx.Name != want {
		t.Errorf("expected Nginx name %s, got %s", want, nginx.Name)
	}
}

func TestBuildDesiredContainers_FullStack(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)

	identity := &project.Identity{
		ID:            "laravel-app-ef567890",
		Slug:          "laravel-app",
		Hash:          "ef567890",
		CanonicalPath: "/home/dev/laravel-app",
	}

	cfg := &config.Config{
		Version: 2,
		Name:    "laravel-app",
		Apps:    phpApps("8.4"),
		Domain: config.DomainConfig{
			Name: "laravel-app.test",
		},
		Services: config.ServicesConfig{
			Database: config.DatabaseConfig{
				Type:    "mysql",
				Version: "8.0",
			},
			Redis: config.RedisConfig{
				Enabled: true,
				Version: "7-alpine",
			},
			Mailpit: config.MailpitConfig{
				Enabled: true,
			},
		},
	}

	spec := &ProjectSpec{
		Identity:    identity,
		Config:      cfg,
		ConfigHash:  "fullhash",
		ProjectRoot: "/home/dev/laravel-app",
	}

	containers, err := orch.buildDesiredContainers(spec)
	if err != nil {
		t.Fatalf("buildDesiredContainers failed: %v", err)
	}

	// PHP + Nginx + DB + Redis + Mailpit = 5
	if len(containers) != 5 {
		t.Fatalf("expected 5 containers, got %d", len(containers))
	}

	serviceNames := make(map[string]bool)
	for _, c := range containers {
		serviceNames[c.Service] = true
	}

	expected := []string{"php", "nginx", "db", "redis", "mailpit"}
	for _, s := range expected {
		if !serviceNames[s] {
			t.Errorf("missing expected service: %s", s)
		}
	}
}

func TestResolveDBHelpers(t *testing.T) {
	tests := []struct {
		dbType   string
		wantPort string
		wantConn string
		wantDir  string
	}{
		{"mysql", "3306", "mysql", "/var/lib/mysql"},
		{"mariadb", "3306", "mysql", "/var/lib/mysql"},
		{"postgres", "5432", "pgsql", "/var/lib/postgresql/data"},
		{"postgresql", "5432", "pgsql", "/var/lib/postgresql/data"},
	}

	for _, tt := range tests {
		t.Run(tt.dbType, func(t *testing.T) {
			if got := resolveDBPort(tt.dbType); got != tt.wantPort {
				t.Errorf("resolveDBPort(%s) = %s, want %s", tt.dbType, got, tt.wantPort)
			}
			if got := resolveDBConnection(tt.dbType); got != tt.wantConn {
				t.Errorf("resolveDBConnection(%s) = %s, want %s", tt.dbType, got, tt.wantConn)
			}
			if got := resolveDBDataDir(tt.dbType); got != tt.wantDir {
				t.Errorf("resolveDBDataDir(%s) = %s, want %s", tt.dbType, got, tt.wantDir)
			}
		})
	}
}

func TestBuildDesiredContainers_DependencyOrderAndSpecs(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)
	tmpDir := t.TempDir()

	identity := &project.Identity{
		ID:            "full-12345678",
		Slug:          "full",
		Hash:          "12345678",
		CanonicalPath: tmpDir,
	}
	cfg := &config.Config{
		Version: 2,
		Name:    "full",
		Apps:    withVite(phpApps("8.3"), "22", "npm run dev -- --host"),
		Domain:  config.DomainConfig{Name: "full.test", TLS: true},
		Services: config.ServicesConfig{
			Database: config.DatabaseConfig{Type: "postgres", Version: "16"},
			Redis:    config.RedisConfig{Enabled: true, Version: "7-alpine"},
			Mailpit:  config.MailpitConfig{Enabled: true},
		},
	}

	desired, err := orch.buildDesiredContainers(&ProjectSpec{
		Identity:    identity,
		Config:      cfg,
		ConfigHash:  "abc123",
		ProjectRoot: tmpDir,
	})
	if err != nil {
		t.Fatalf("buildDesiredContainers failed: %v", err)
	}

	wantOrder := []string{"db", "redis", "mailpit", "php", "nginx", "node"}
	if len(desired) != len(wantOrder) {
		t.Fatalf("got %d containers, want %d", len(desired), len(wantOrder))
	}
	for i, want := range wantOrder {
		if desired[i].Service != want {
			t.Errorf("container[%d].Service = %q, want %q", i, desired[i].Service, want)
		}
	}

	// Verify DB healthcheck
	if desired[0].Healthcheck == nil || len(desired[0].Healthcheck.Test) == 0 {
		t.Error("expected database container to define a healthcheck")
	}
	// Verify Redis healthcheck
	if desired[1].Healthcheck == nil || len(desired[1].Healthcheck.Test) == 0 {
		t.Error("expected redis container to define a healthcheck")
	}
	// Verify PHP ExtraHosts & WorkingDir
	php := desired[3]
	if php.WorkingDir != "/app" {
		t.Errorf("PHP WorkingDir = %q, want /app", php.WorkingDir)
	}
	if len(php.ExtraHosts) == 0 || php.ExtraHosts[0] != "host.docker.internal:host-gateway" {
		t.Errorf("PHP ExtraHosts = %v, want host.docker.internal:host-gateway", php.ExtraHosts)
	}
	// Verify Nginx traefik.docker.network label
	nginx := desired[4]
	if nginx.Labels["traefik.docker.network"] != GlobalNetwork {
		t.Errorf("Nginx traefik.docker.network = %q, want %q", nginx.Labels["traefik.docker.network"], GlobalNetwork)
	}
	// Verify Node managed dev server Cmd & WorkingDir
	node := desired[5]
	if node.WorkingDir != "/app" {
		t.Errorf("Node WorkingDir = %q, want /app", node.WorkingDir)
	}
	// The dev server command is passed through the environment, never spliced into the script.
	if node.Environment["SLD_COMMAND"] != "npm run dev -- --host" || len(node.Cmd) != 3 || node.Cmd[0] != "sh" {
		t.Errorf("Node command = %q, Cmd = %v", node.Environment["SLD_COMMAND"], node.Cmd)
	}
}

func TestWaitForHealthy_States(t *testing.T) {
	t.Run("Healthy immediately", func(t *testing.T) {
		engine := newMockEngine()
		engine.inspectFn = func(id string) types.ContainerJSON {
			return types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					State: &types.ContainerState{
						Status: "running",
						Health: &types.Health{Status: "healthy"},
					},
				},
			}
		}
		orch := NewOrchestrator(engine)
		if err := orch.waitForHealthy(context.Background(), "cid-1", "test-db"); err != nil {
			t.Fatalf("expected healthy container to pass, got %v", err)
		}
	})

	t.Run("Unhealthy surfaces stderr", func(t *testing.T) {
		engine := newMockEngine()
		engine.logsText = "FATAL: password authentication failed"
		engine.inspectFn = func(id string) types.ContainerJSON {
			return types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					State: &types.ContainerState{
						Status: "running",
						Health: &types.Health{Status: "unhealthy"},
					},
				},
			}
		}
		orch := NewOrchestrator(engine)
		orch.healthTimeout = 50 * time.Millisecond
		err := orch.waitForHealthy(context.Background(), "cid-1", "test-db")
		if err == nil || !strings.Contains(err.Error(), "password authentication failed") {
			t.Fatalf("expected unhealthy error with stderr, got: %v", err)
		}
	})

	t.Run("Exited unexpectedly surfaces error", func(t *testing.T) {
		engine := newMockEngine()
		engine.logsText = "syntax error in nginx.conf"
		engine.inspectFn = func(id string) types.ContainerJSON {
			return types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					State: &types.ContainerState{
						Status:   "exited",
						ExitCode: 1,
					},
				},
			}
		}
		orch := NewOrchestrator(engine)
		err := orch.waitForHealthy(context.Background(), "cid-1", "test-nginx")
		if err == nil || !strings.Contains(err.Error(), "exited unexpectedly") {
			t.Fatalf("expected exit error, got: %v", err)
		}
	})
}

func TestDestroyProject(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)
	tmpDir := t.TempDir()

	identity := &project.Identity{
		ID:            "demo-a1b2c3d4",
		Slug:          "demo",
		Hash:          "a1b2c3d4",
		CanonicalPath: tmpDir,
	}
	spec := &ProjectSpec{
		Identity: identity,
		Config: &config.Config{
			Version: 2,
			Name:    "demo",
			Apps:    phpApps("8.3"),
			Domain:  config.DomainConfig{Name: "demo.test"},
			Services: config.ServicesConfig{
				Database: config.DatabaseConfig{Type: "mysql", Version: "8.0"},
				Redis:    config.RedisConfig{Enabled: true},
			},
		},
		ConfigHash:  "hash-demo",
		ProjectRoot: tmpDir,
	}

	if err := orch.StartProject(context.Background(), spec); err != nil {
		t.Fatalf("StartProject failed: %v", err)
	}

	// Destroy without removing volumes
	if err := orch.DestroyProject(context.Background(), identity, false); err != nil {
		t.Fatalf("DestroyProject(false) failed: %v", err)
	}
	if len(engine.removedNetworks) != 1 || engine.removedNetworks[0] != identity.NetworkName() {
		t.Errorf("expected project network %s to be removed, got %v", identity.NetworkName(), engine.removedNetworks)
	}
	if len(engine.removedVolumes) != 0 {
		t.Errorf("expected volumes to be preserved when removeVolumes=false, got removed: %v", engine.removedVolumes)
	}

	// Re-start and destroy WITH volumes
	if err := orch.StartProject(context.Background(), spec); err != nil {
		t.Fatalf("second StartProject failed: %v", err)
	}
	if err := orch.DestroyProject(context.Background(), identity, true); err != nil {
		t.Fatalf("DestroyProject(true) failed: %v", err)
	}
	if len(engine.removedVolumes) < 2 {
		t.Errorf("expected DB and Redis volumes to be removed, got %v", engine.removedVolumes)
	}
}

func TestSpecHashCoversWhatDefinesAContainer(t *testing.T) {
	base := func() *reconcile.DesiredContainer {
		return &reconcile.DesiredContainer{
			Image:       "nginx:1",
			Cmd:         []string{"npm", "run", "dev"},
			Environment: map[string]string{"A": "1", "B": "2"},
			Labels: map[string]string{
				"traefik.http.routers.x.rule": "Host(`x.localhost`)",
				docker.LabelConfigHash:        "old",
			},
		}
	}
	h := specHash(base())

	// Stable: map order and the hash label itself do not matter.
	same := base()
	same.Environment = map[string]string{"B": "2", "A": "1"}
	same.Labels[docker.LabelConfigHash] = "something else"
	if specHash(same) != h {
		t.Fatal("hash depends on map order or on the hash label")
	}

	changes := map[string]func(*reconcile.DesiredContainer){
		"env":     func(d *reconcile.DesiredContainer) { d.Environment["A"] = "9" },
		"command": func(d *reconcile.DesiredContainer) { d.Cmd = []string{"npm", "start"} },
		"user":    func(d *reconcile.DesiredContainer) { d.User = "1000:1000" },
		"https route": func(d *reconcile.DesiredContainer) {
			d.Labels["traefik.http.routers.x-secure.tls"] = "true"
		},
		"healthcheck": func(d *reconcile.DesiredContainer) {
			d.Healthcheck = &reconcile.HealthcheckConfig{Test: []string{"CMD", "true"}}
		},
	}
	for name, change := range changes {
		d := base()
		change(d)
		if specHash(d) == h {
			t.Errorf("changing the %s does not change the hash", name)
		}
	}
}

func TestImageRegistryOverride(t *testing.T) {
	t.Setenv("SLD_IMAGE_REGISTRY", "")
	if got := imageRegistry(); got != DefaultImageRegistry {
		t.Errorf("default = %q", got)
	}
	t.Setenv("SLD_IMAGE_REGISTRY", " ghcr.io/supreme-majesty/ ")
	if got := imageRegistry(); got != "ghcr.io/supreme-majesty" {
		t.Errorf("override = %q", got)
	}
}

type execCaptureEngine struct {
	*mockEngine
	execCmds [][]string
}

func (e *execCaptureEngine) Exec(_ context.Context, _ string, opts docker.ExecOptions) (int, error) {
	e.execCmds = append(e.execCmds, append([]string(nil), opts.Cmd...))
	return 0, nil
}

func (e *execCaptureEngine) RunEphemeral(_ context.Context, _ *reconcile.DesiredContainer, _ docker.ExecOptions) (int, error) {
	return 0, nil
}

func TestTestingDBProvisioningAndPHPPerfTuning(t *testing.T) {
	for _, dbType := range []string{"mysql", "mariadb", "postgres"} {
		t.Run(dbType, func(t *testing.T) {
			engine := &execCaptureEngine{mockEngine: newMockEngine()}
			orch := NewOrchestrator(engine)
			orch.SetEnv(hostenv.Host(t.TempDir()))
			root := t.TempDir()

			ver := "8.0"
			if dbType == "mariadb" {
				ver = "11.4"
			} else if dbType == "postgres" {
				ver = "16"
			}
			apps := phpApps("8.4")
			apps[0].Environment = map[string]string{"OPCACHE_REVALIDATE_FREQ": "5"}

			spec := &ProjectSpec{
				Identity: &project.Identity{
					ID:            "laravel-shop-12345678",
					Slug:          "laravel-shop",
					Hash:          "12345678",
					CanonicalPath: root,
				},
				Config: &config.Config{
					Version: 2,
					Name:    "laravel-shop",
					Apps:    apps,
					Domain:  config.DomainConfig{Name: "laravel-shop.test"},
					Services: config.ServicesConfig{
						Database: config.DatabaseConfig{Type: dbType, Version: ver},
					},
				},
				ConfigHash:  "perfhash",
				ProjectRoot: root,
			}

			containers, err := orch.buildDesiredContainers(spec)
			if err != nil {
				t.Fatalf("buildDesiredContainers(%s) failed: %v", dbType, err)
			}

			var dbC, phpC *reconcile.DesiredContainer
			for _, c := range containers {
				if c.Service == docker.ServiceDB {
					dbC = c
				}
				if c.Service == docker.ServicePHP {
					phpC = c
				}
			}
			if dbC == nil || phpC == nil {
				t.Fatalf("missing db (%v) or php (%v) container", dbC != nil, phpC != nil)
			}

			// 1. DB container mounts /docker-entrypoint-initdb.d with 99-sld-testing.sh.
			var initMount *reconcile.Mount
			for i := range dbC.Mounts {
				if dbC.Mounts[i].Target == "/docker-entrypoint-initdb.d" {
					initMount = &dbC.Mounts[i]
					break
				}
			}
			if initMount == nil || !initMount.ReadOnly {
				t.Fatalf("expected read-only /docker-entrypoint-initdb.d mount on %s DB container, got %+v", dbType, dbC.Mounts)
			}
			scriptRaw, err := os.ReadFile(filepath.Join(initMount.Source, "99-sld-testing.sh"))
			if err != nil {
				t.Fatalf("init script not written: %v", err)
			}
			if !strings.Contains(string(scriptRaw), "testing") || !strings.Contains(string(scriptRaw), "GRANT ALL PRIVILEGES") {
				t.Errorf("init script missing testing DB creation/grant:\n%s", scriptRaw)
			}

			// 2. ensureDatabaseExists provisions both primary *_db and testing DB with hyphenated user grants.
			orch.ensureDatabaseExists(context.Background(), "cid-db", spec)
			if len(engine.execCmds) == 0 {
				t.Fatalf("ensureDatabaseExists did not execute SQL for %s", dbType)
			}
			joined := strings.Join(engine.execCmds[0], " ")
			if !strings.Contains(joined, "laravel_shop_db") || !strings.Contains(joined, "testing") {
				t.Errorf("ensureDatabaseExists(%s) missing primary or testing DB: %s", dbType, joined)
			}
			if dbType != "postgres" && !strings.Contains(joined, "'laravel-shop'@'%'") {
				t.Errorf("ensureDatabaseExists(%s) missing hyphenated user grant: %s", dbType, joined)
			}
			if dbType == "postgres" && !strings.Contains(joined, "ALTER ROLE") {
				t.Errorf("ensureDatabaseExists(postgres) missing password sync ALTER ROLE: %s", joined)
			}
			if dbType != "postgres" && !strings.Contains(joined, "ALTER USER") {
				t.Errorf("ensureDatabaseExists(%s) missing password sync ALTER USER: %s", dbType, joined)
			}

			// 3. PHP container has tuned OPcache, realpath, FPM pool defaults, and preserves app.Environment overrides.
			if phpC.Environment["OPCACHE_MEMORY_CONSUMPTION"] != "256" ||
				phpC.Environment["OPCACHE_MAX_ACCELERATED_FILES"] != "30000" ||
				phpC.Environment["OPCACHE_ENABLE_FILE_OVERRIDE"] != "1" ||
				phpC.Environment["PHP_REALPATH_CACHE_SIZE"] != "16M" ||
				phpC.Environment["PHP_FPM_PM_MAX_CHILDREN"] != "12" {
				t.Errorf("PHP perf env defaults missing: %+v", phpC.Environment)
			}
			if phpC.Environment["OPCACHE_REVALIDATE_FREQ"] != "5" {
				t.Errorf("app.Environment override for OPCACHE_REVALIDATE_FREQ lost: got %q", phpC.Environment["OPCACHE_REVALIDATE_FREQ"])
			}

			mountTargets := map[string]reconcile.Mount{}
			for _, m := range phpC.Mounts {
				mountTargets[m.Target] = m
			}
			for _, wantTarget := range []string{
				"/usr/local/etc/php/conf.d/90-sld-opcache.ini",
				"/usr/local/etc/php-fpm.d/zz-sld-pool.conf",
				"/usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini",
			} {
				if _, ok := mountTargets[wantTarget]; !ok {
					t.Errorf("missing PHP perf/xdebug mount %s (mounts=%+v)", wantTarget, phpC.Mounts)
				}
			}
			xdbgOff, _ := os.ReadFile(mountTargets["/usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini"].Source)
			if strings.Contains(string(xdbgOff), "zend_extension") {
				t.Errorf("xdebug should not load zend_extension when debug_mode is off:\n%s", xdbgOff)
			}

			// 4. Enabling debug_mode mounts xdebug-on.ini with zend_extension=xdebug.so.
			spec.Config.Apps[0].DebugMode = "debug"
			containersDbg, err := orch.buildDesiredContainers(spec)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range containersDbg {
				if c.Service == docker.ServicePHP {
					for _, m := range c.Mounts {
						if m.Target == "/usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini" {
							xdbgOn, _ := os.ReadFile(m.Source)
							if !strings.Contains(string(xdbgOn), "zend_extension=xdebug.so") {
								t.Errorf("xdebug-on.ini missing zend_extension=xdebug.so:\n%s", xdbgOn)
							}
						}
					}
				}
			}
		})
	}
}
