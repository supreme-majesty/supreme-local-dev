package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

func TestPluginCatalogDefinitions(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range pluginDefs {
		if seen[p.ID] {
			t.Errorf("duplicate plugin id %q", p.ID)
		}
		seen[p.ID] = true
		if p.Image == "" || p.Name == "" {
			t.Errorf("plugin %q needs an image and a name", p.ID)
		}
		if p.UIPort > 0 && p.UILabel == "" {
			t.Errorf("plugin %q has a UI but no UI label", p.ID)
		}
	}
	for _, id := range []string{"redis", "mailpit", "postgres", "minio", "meilisearch", "rabbitmq", "soketi"} {
		if !seen[id] {
			t.Errorf("catalog is missing %q", id)
		}
	}
}

func TestPluginEnvSnippet(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	p, _ := findPlugin("soketi")
	env := pluginEnv(p, 8080)
	if !strings.Contains(env, "VITE_PUSHER_HOST=soketi.sld.test\n") || strings.Contains(env, "{host}") {
		t.Errorf("soketi snippet did not substitute its host:\n%s", env)
	}
	if !strings.Contains(env, "VITE_PUSHER_PORT=8080\n") || strings.Contains(env, "{port}") {
		t.Errorf("soketi snippet should use the router's HTTP port:\n%s", env)
	}
	if !strings.HasSuffix(env, "\n") {
		t.Error("snippet should end with a newline so it pastes cleanly")
	}
}

func TestPluginRouteLabels(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	dir := t.TempDir()
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(dir)})

	redis, _ := findPlugin("redis")
	if got := srv.pluginRouteLabels(redis); len(got) != 0 {
		t.Errorf("plugin without UI must not be routed: %v", got)
	}

	minio, _ := findPlugin("minio")
	labels := srv.pluginRouteLabels(minio)
	if labels["traefik.http.routers.sld-plugin-minio.rule"] != "Host(`minio.sld.test`)" {
		t.Errorf("rule = %q", labels["traefik.http.routers.sld-plugin-minio.rule"])
	}
	if labels["traefik.http.services.sld-plugin-minio.loadbalancer.server.port"] != "9001" {
		t.Errorf("port label = %q", labels["traefik.http.services.sld-plugin-minio.loadbalancer.server.port"])
	}
	if _, ok := labels["traefik.http.routers.sld-plugin-minio-secure.tls"]; ok {
		t.Error("no CA yet: HTTPS route must not be added")
	}

	certMgr, err := tls.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := certMgr.EnsureCA(); err != nil {
		t.Fatal(err)
	}
	labels = srv.pluginRouteLabels(minio)
	if labels["traefik.http.routers.sld-plugin-minio-secure.tls"] != "true" {
		t.Errorf("with a CA the plugin should get an HTTPS route: %v", labels)
	}
}

func TestPluginsListUIURLOnlyWhenRouted(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	containers := []*reconcile.ActualContainer{
		{ID: "m1", Name: "sld-plugin-minio", Image: "bitnamilegacy/minio:2025.7.23", State: "running", Labels: map[string]string{
			pluginLabel: "minio", "traefik.enable": "true",
		}},
		// Installed before plugins had UIs: no route, so no URL.
		{ID: "r1", Name: "sld-plugin-rabbitmq", Image: "rabbitmq:4-management-alpine", State: "running", Labels: map[string]string{
			pluginLabel: "rabbitmq",
		}},
	}
	srv := New(Options{Engine: &fakeEngine{containers: containers}, Env: hostenv.Host(t.TempDir())})
	rec := httptest.NewRecorder()
	srv.handlePlugins(rec, httptest.NewRequest(http.MethodGet, "/api/plugins", nil))
	var views []pluginView
	if err := json.Unmarshal(rec.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	byID := map[string]pluginView{}
	for _, v := range views {
		byID[v.ID] = v
	}
	if got := byID["minio"]; got.UIURL != "http://minio.sld.test" || got.UILabel != "Console" || got.Host != "sld-plugin-minio" {
		t.Errorf("minio view = %+v", got)
	}
	if got := byID["rabbitmq"]; got.UIURL != "" {
		t.Errorf("unrouted rabbitmq must not advertise a UI URL: %+v", got)
	}
	if byID["meilisearch"].Env == "" {
		t.Error("env snippet should be listed even before install")
	}
}

func TestPluginsListUIURLUsesRouterPort(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	t.Setenv("SLD_HTTP_PORT", "8080")
	containers := []*reconcile.ActualContainer{
		{ID: "m1", Name: "sld-plugin-minio", Image: "bitnamilegacy/minio:2025.7.23", State: "running", Labels: map[string]string{
			pluginLabel: "minio", "traefik.enable": "true",
		}},
	}
	srv := New(Options{Engine: &fakeEngine{containers: containers}, Env: hostenv.Host(t.TempDir())})
	rec := httptest.NewRecorder()
	srv.handlePlugins(rec, httptest.NewRequest(http.MethodGet, "/api/plugins", nil))
	if !strings.Contains(rec.Body.String(), `"ui_url":"http://minio.sld.test:8080"`) {
		t.Errorf("UI URL should carry the non-default router port: %s", rec.Body)
	}
}

func TestPluginsComposeStackHostAndHTTPSSoketiEnv(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	t.Setenv("SLD_HTTPS_PORT", "8443")
	containers := []*reconcile.ActualContainer{
		{ID: "r1", Name: "sld-redis-1", Image: "redis:7-alpine", State: "running", Labels: map[string]string{
			composeProjectLabel: "sld", composeServiceLabel: "redis",
		}},
		{ID: "s1", Name: "sld-plugin-soketi", Image: "quay.io/soketi/soketi:1.6-16-debian", State: "running", Labels: map[string]string{
			pluginLabel:                                 "soketi",
			"traefik.enable":                            "true",
			"traefik.http.routers.sld-plugin-soketi-secure.tls": "true",
		}},
	}
	eng := &fakeEngine{containers: containers}
	// Fake a compose-backed container check by testing matchPluginContainer + pluginEnvFor directly and handlePlugins for soketi HTTPS.
	redisDef, _ := findPlugin("redis")
	matched := matchPluginContainer(containers, "sld", redisDef)
	if matched == nil || matched.Name != "sld-redis-1" {
		t.Fatalf("expected compose stack redis match, got %+v", matched)
	}
	redisEnv := pluginEnvFor(redisDef, "host.docker.internal", "http", 80)
	if !strings.Contains(redisEnv, "REDIS_HOST=host.docker.internal\n") {
		t.Errorf("compose redis snippet should use host.docker.internal:\n%s", redisEnv)
	}

	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir())})
	rec := httptest.NewRecorder()
	srv.handlePlugins(rec, httptest.NewRequest(http.MethodGet, "/api/plugins", nil))
	var views []pluginView
	if err := json.Unmarshal(rec.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID == "soketi" {
			if !strings.Contains(v.Env, "VITE_PUSHER_SCHEME=https\n") || !strings.Contains(v.Env, "VITE_PUSHER_PORT=8443\n") {
				t.Errorf("HTTPS soketi snippet should use https and port 8443:\n%s", v.Env)
			}
			return
		}
	}
	t.Fatal("soketi plugin missing from response")
}
