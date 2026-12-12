package orchestrate

import (
	"context"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
)

func TestBuildComposeOverride(t *testing.T) {
	spec := &ProjectSpec{Identity: &project.Identity{ID: "tailorly-1234abcd", CanonicalPath: "/p/tailorly"}}
	stack := &appruntime.ComposeStack{
		Dir:   "/p/tailorly",
		Files: []string{"docker-compose.yml"},
		Routes: []appruntime.ComposeRoute{
			{App: "web", Service: "web", Port: 5173, RouterName: "tailorly-1234abcd", Hosts: []string{"tailorly.localhost"}, TLS: true},
			{App: "api", Service: "api", Port: 8000, RouterName: "tailorly-1234abcd-api", Hosts: []string{"api.tailorly.localhost"}},
		},
	}
	resolved := &composeConfig{Services: map[string]composeService{
		"web":   {Networks: map[string]any{"default": nil}},
		"api":   {Networks: map[string]any{"backend": nil, "default": nil}},
		"mysql": {Networks: map[string]any{"backend": nil}},
	}}

	out, err := buildComposeOverride(spec, stack, resolved, map[string]map[string]string{"api": {"APP_URL": "http://api.tailorly.localhost"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)

	// Host ports are reset on every service so stacks don't collide.
	if strings.Count(text, "ports: !reset []") != 3 {
		t.Errorf("expected 3 port resets:\n%s", text)
	}
	// Docker must not start project services on its own; only SLD starts them.
	if strings.Count(text, "restart: \"no\"") != 3 {
		t.Errorf("expected restart: \"no\" on all 3 services:\n%s", text)
	}
	var doc struct {
		Services map[string]struct {
			Labels      map[string]string         `yaml:"labels"`
			Networks    map[string]map[string]any `yaml:"networks"`
			Environment map[string]string         `yaml:"environment"`
		} `yaml:"services"`
		Networks map[string]struct {
			Name     string `yaml:"name"`
			External bool   `yaml:"external"`
		} `yaml:"networks"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("override is not valid YAML: %v\n%s", err, text)
	}

	web := doc.Services["web"]
	if web.Labels["traefik.http.routers.tailorly-1234abcd.rule"] != "Host(`tailorly.localhost`)" ||
		web.Labels["traefik.http.services.tailorly-1234abcd.loadbalancer.server.port"] != "5173" ||
		web.Labels["traefik.http.routers.tailorly-1234abcd-secure.tls"] != "true" {
		t.Errorf("web traefik labels: %v", web.Labels)
	}
	// The override leaves networks alone: Compose would register the service
	// name as an alias on sld-global, where names collide between projects.
	// Routed containers are connected after `up` instead (connectComposeRoutes).
	for name, svc := range doc.Services {
		if svc.Networks != nil {
			t.Errorf("%s: override must not set networks: %v", name, svc.Networks)
		}
	}
	if len(doc.Networks) != 0 {
		t.Errorf("override must not declare networks: %v", doc.Networks)
	}
	if web.Labels["traefik.docker.network"] != "sld-global" {
		t.Errorf("web must tell traefik to use sld-global: %v", web.Labels)
	}
	mysql := doc.Services["mysql"]
	if mysql.Labels["com.supreme.sld.project"] != "tailorly-1234abcd" || mysql.Labels["traefik.enable"] != "" {
		t.Errorf("mysql should be labeled but not routed: %+v", mysql)
	}
	// Public URL corrections land only on the services they were computed for.
	if got := doc.Services["api"].Environment; got["APP_URL"] != "http://api.tailorly.localhost" || len(got) != 1 {
		t.Errorf("api environment: %v", got)
	}
	if web.Environment != nil || mysql.Environment != nil {
		t.Errorf("only api gets an environment: web=%v mysql=%v", web.Environment, mysql.Environment)
	}

	// keep_ports leaves published ports alone.
	stack.KeepPorts = true
	out, _ = buildComposeOverride(spec, stack, resolved, nil, nil)
	if strings.Contains(string(out), "!reset") {
		t.Error("keep_ports should not reset ports")
	}
}

// TestConnectComposeRoutes: only the routed services of this stack join the
// router network, through the API (so without their service-name alias).
func TestConnectComposeRoutes(t *testing.T) {
	engine := newMockEngine()
	orch := NewOrchestrator(engine)
	spec := &ProjectSpec{Identity: &project.Identity{ID: "sunport-1234abcd"}}
	stack := &appruntime.ComposeStack{Routes: []appruntime.ComposeRoute{{App: "backend", Service: "nginx"}}}
	ctr := func(id, composeProject, service string) *reconcile.ActualContainer {
		return &reconcile.ActualContainer{ID: id, Name: id, Labels: map[string]string{
			"com.supreme.sld.project": "sunport-1234abcd", "com.docker.compose.project": composeProject, "com.supreme.sld.service": service,
		}}
	}
	engine.containers = map[string]*reconcile.ActualContainer{
		"nginx": ctr("nginx", "sunport", "nginx"),
		"app":   ctr("app", "sunport", "app"),
		"other": ctr("other", "sunport-tools", "nginx"), // same service name, other stack
	}

	if err := orch.connectComposeRoutes(context.Background(), spec, stack, "sunport"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(engine.connectedNets, []string{GlobalNetwork}) {
		t.Errorf("expected exactly the nginx container on %s, got %v", GlobalNetwork, engine.connectedNets)
	}
}

func TestPublicURLOverrides(t *testing.T) {
	str := func(s string) *string { return &s }
	siteURL := func(host string, tls bool) string { return "http://" + host + ":8888" }

	// The sunport case: one app, nginx routed, php-fpm and the queue read the
	// same .env through env_file, with APP_URL left at the old published port.
	sunport := &appruntime.ComposeStack{Routes: []appruntime.ComposeRoute{{App: "backend", Service: "nginx", Hosts: []string{"sunport.localhost"}}}}
	resolved := &composeConfig{Services: map[string]composeService{
		"nginx": {Environment: map[string]*string{"APP_URL": str("http://localhost:8080")}},
		"app":   {Environment: map[string]*string{"APP_URL": str("http://localhost:8080"), "DB_HOST": str("mysql")}},
		"queue": {Environment: map[string]*string{"APP_URL": str("http://localhost:8080/"), "UNSET": nil}},
		"mysql": {Environment: map[string]*string{"MYSQL_DATABASE": str("sunport")}},
	}}
	got := publicURLOverrides(sunport, resolved, siteURL)
	for _, svc := range []string{"nginx", "app", "queue"} {
		if got[svc]["APP_URL"] != "http://sunport.localhost:8888" || len(got[svc]) != 1 {
			t.Errorf("%s: %v", svc, got[svc])
		}
	}
	if _, ok := got["mysql"]; ok {
		t.Errorf("mysql has nothing to correct: %v", got["mysql"])
	}

	// The lgs case: web and api apps. The compose file already gives web
	// API_URL=http://api:4000 (a service URL, never touched); web's NEXTAUTH_URL
	// still says localhost:3000. The unrouted worker could mean either app.
	lgs := &appruntime.ComposeStack{Routes: []appruntime.ComposeRoute{
		{App: "web", Service: "web", Hosts: []string{"lgs.localhost"}},
		{App: "api", Service: "api", Hosts: []string{"api.lgs.localhost"}},
	}}
	resolved = &composeConfig{Services: map[string]composeService{
		"web":    {Environment: map[string]*string{"API_URL": str("http://api:4000"), "NEXTAUTH_URL": str("http://localhost:3000")}},
		"api":    {Environment: map[string]*string{"API_URL": str("http://localhost:4000"), "APP_URL": str("http://api.lgs.localhost:8888")}},
		"worker": {Environment: map[string]*string{"APP_URL": str("http://localhost:4000")}},
	}}
	got = publicURLOverrides(lgs, resolved, siteURL)
	if len(got) != 1 || got["web"]["NEXTAUTH_URL"] != "http://lgs.localhost:8888" || len(got["web"]) != 1 {
		t.Errorf("lgs: want only web NEXTAUTH_URL corrected, got %v", got)
	}

	// Custom TLD (.test): injects Vite's __VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS=.test
	// on app/frontend services without touching infra images (nginx, mysql, redis)
	// or overwriting an explicit user setting.
	gifec := &appruntime.ComposeStack{Routes: []appruntime.ComposeRoute{
		{App: "web", Service: "nginx", Hosts: []string{"gifec.test"}},
		{App: "frontend", Service: "frontend", Hosts: []string{"frontend.gifec.test"}},
	}}
	resolved = &composeConfig{Services: map[string]composeService{
		"nginx":    {Image: "nginx:alpine"},
		"frontend": {Image: "node:24-alpine"},
		"custom":   {Image: "node:24-alpine", Environment: map[string]*string{appruntime.ViteAllowedHostsEnv: str(".custom")}},
		"db":       {Image: "mysql:8.0"},
		"redis":    {Image: "redis:7-alpine"},
	}}
	got = publicURLOverrides(gifec, resolved, func(host string, tls bool) string { return "http://" + host })
	if got["frontend"][appruntime.ViteAllowedHostsEnv] != ".test" {
		t.Errorf("frontend missing Vite allowed host override: %v", got)
	}
	for _, skip := range []string{"nginx", "db", "redis", "custom"} {
		if _, ok := got[skip]; ok {
			t.Errorf("%s should not get Vite override: %v", skip, got[skip])
		}
	}
}

func TestMergeComposeStacks(t *testing.T) {
	a := &appruntime.ComposeStack{Dir: "/p", Files: []string{"compose.yaml"}, Routes: []appruntime.ComposeRoute{{App: "web"}}}
	b := &appruntime.ComposeStack{Dir: "/p", Files: []string{"compose.yaml"}, Routes: []appruntime.ComposeRoute{{App: "api"}}, KeepPorts: true}
	c := &appruntime.ComposeStack{Dir: "/p/other", Files: []string{"compose.yaml"}, Routes: []appruntime.ComposeRoute{{App: "x"}}}
	merged := mergeComposeStacks([]*appruntime.ComposeStack{a, b, c})
	if len(merged) != 2 || len(merged[0].Routes) != 2 || !merged[0].KeepPorts {
		t.Errorf("merge result: %+v", merged)
	}
}

// TestStartProject_LeavesComposeContainersAlone guards against SLD removing
// containers owned by a project's compose stack as "obsolete".
func TestStartProject_LeavesComposeContainersAlone(t *testing.T) {
	engine := newMockEngine()
	orch, projectRoot := containerOrchestrator(t, engine)
	id, err := orch.Env().ProjectIdentity(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	engine.containers["swiftsms-app-1"] = &reconcile.ActualContainer{
		ID: "compose-app", Name: "swiftsms-app-1", State: "running",
		Labels: map[string]string{"com.supreme.sld.project": id.ID, "com.supreme.sld.runtime": "compose"},
	}
	engine.containers["sld-old-leftover"] = &reconcile.ActualContainer{
		ID: "leftover", Name: "sld-old-leftover", State: "exited",
		Labels: map[string]string{"com.supreme.sld.project": id.ID},
	}
	spec := &ProjectSpec{
		Identity:    id,
		Config:      &config.Config{Version: 2, Name: "shop", Apps: config.Apps{{Name: "web", Runtime: config.RuntimeStatic, WebRoot: "."}}, Domain: config.DomainConfig{Name: "shop.localhost"}},
		ProjectRoot: projectRoot,
	}
	if err := orch.StartProject(context.Background(), spec); err != nil {
		t.Fatalf("StartProject: %v", err)
	}
	for _, removed := range engine.removedIDs {
		if removed == "compose-app" {
			t.Fatal("StartProject removed a compose-managed container")
		}
	}
	if !slices.Contains(engine.removedIDs, "leftover") {
		t.Error("obsolete SLD containers should still be removed")
	}
}

// TestStartProject_ComposeOnlyCreatesNoProjectNetwork: compose stacks bring
// their own networks; SLD must not spend one of Docker's limited address pools.
func TestStartProject_ComposeOnlyCreatesNoProjectNetwork(t *testing.T) {
	engine := newMockEngine()
	orch, projectRoot := containerOrchestrator(t, engine)
	id, err := orch.Env().ProjectIdentity(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	engine.networks[id.NetworkName()] = "leftover" // created by an earlier SLD version
	spec := &ProjectSpec{
		Identity: id,
		Config: &config.Config{Version: 2, Name: "shop", Domain: config.DomainConfig{Name: "shop.localhost"},
			Apps: config.Apps{{Name: "web", Runtime: config.RuntimeCompose, Service: "nginx", Port: 80, ComposeFiles: []string{"compose.yaml"}}}},
		ProjectRoot: projectRoot,
	}
	plan, err := orch.planProject(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.containers) != 0 || len(plan.composeStacks) != 1 {
		t.Fatalf("plan: %d containers, %d stacks", len(plan.containers), len(plan.composeStacks))
	}
	// StartProject would run docker compose next (needs a real engine); the
	// network decision happens before that, so check it via the mock.
	_ = orch.StartProject(context.Background(), spec)
	if _, exists := engine.networks[id.NetworkName()]; exists {
		t.Error("compose-only project must not keep an SLD project network")
	}
	if !slices.Contains(engine.removedNetworks, id.NetworkName()) {
		t.Error("the unused network left by an earlier version should be removed")
	}
}
