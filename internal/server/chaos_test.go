package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestChaosSimulatorRouteFaultsAndProxy(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(chaosHeader) != "" {
			t.Errorf("chaos secret header must be stripped before reaching app")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("live-app-ok"))
	}))
	defer upstream.Close()

	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(filepath.Join(ws, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}})
	srv.chaosUpstreamURL = upstream.URL
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	// 1. Enable 100% 503 fault injection on shop
	putReq := httptest.NewRequest(http.MethodPut, "/api/v2/projects/"+id.ID+"/chaos",
		strings.NewReader(`{"enabled":true,"delay_ms":10,"jitter_ms":0,"error_rate":100,"error_status":503,"duration_minutes":10}`))
	putReq.Host = "127.0.0.1:2025"
	putReq.Header.Set("Authorization", "Bearer "+token)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("enable chaos: %d %s", putRec.Code, putRec.Body.String())
	}

	chaosFile := filepath.Join(dataDir, "traefik", chaosFileName)
	raw, err := os.ReadFile(chaosFile)
	if err != nil || !strings.Contains(string(raw), "priority: 500") || !strings.Contains(string(raw), "Host(`shop.test`)") {
		t.Fatalf("unexpected chaos yaml: err=%v content=%s", err, string(raw))
	}

	// 2. Request via Traefik chaos secret returns injected 503
	faultReq := httptest.NewRequest(http.MethodGet, "http://shop.test/checkout", nil)
	faultReq.Host = "shop.test"
	faultReq.Header.Set(chaosHeader, srv.chaos.secret)
	faultRec := httptest.NewRecorder()
	handler.ServeHTTP(faultRec, faultReq)
	if faultRec.Code != http.StatusServiceUnavailable || faultRec.Header().Get("X-SLD-Chaos-Fault") != "injected" {
		t.Fatalf("expected injected 503, got %d (%v)", faultRec.Code, faultRec.Header())
	}

	// 3. Switch to 0% error rate, 10ms delay -> proxies cleanly to upstream
	putReq2 := httptest.NewRequest(http.MethodPut, "/api/v2/projects/"+id.ID+"/chaos",
		strings.NewReader(`{"enabled":true,"delay_ms":10,"jitter_ms":0,"error_rate":0,"error_status":503,"duration_minutes":10}`))
	putReq2.Host = "127.0.0.1:2025"
	putReq2.Header.Set("Authorization", "Bearer "+token)
	putRec2 := httptest.NewRecorder()
	handler.ServeHTTP(putRec2, putReq2)
	if putRec2.Code != http.StatusOK {
		t.Fatalf("update chaos: %d", putRec2.Code)
	}

	okReq := httptest.NewRequest(http.MethodGet, "http://shop.test/checkout", nil)
	okReq.Host = "shop.test"
	okReq.Header.Set(chaosHeader, srv.chaos.secret)
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || okRec.Body.String() != "live-app-ok" || okRec.Header().Get("X-SLD-Chaos-Delay") != "10" {
		t.Fatalf("expected proxied 200 with delay=10, got %d %q hdr=%v", okRec.Code, okRec.Body.String(), okRec.Header())
	}

	// 4. Disabling chaos removes sld-chaos.yml
	offReq := httptest.NewRequest(http.MethodPut, "/api/v2/projects/"+id.ID+"/chaos", strings.NewReader(`{"enabled":false}`))
	offReq.Host = "127.0.0.1:2025"
	offReq.Header.Set("Authorization", "Bearer "+token)
	offRec := httptest.NewRecorder()
	handler.ServeHTTP(offRec, offReq)
	var offBody ChaosRule
	_ = json.Unmarshal(offRec.Body.Bytes(), &offBody)
	if offBody.Enabled {
		t.Fatal("expected enabled=false")
	}
	if _, err := os.Stat(chaosFile); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed when disabled", chaosFileName)
	}
}

func TestChaosInitClearsStaleFileAndMatchesRouterPorts(t *testing.T) {
	dataDir := t.TempDir()
	stalePath := filepath.Join(dataDir, "traefik", chaosFileName)
	if err := os.MkdirAll(filepath.Dir(stalePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stalePath, []byte("# stale from previous run\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := &fakeEngine{
		containers: []*reconcile.ActualContainer{
			{
				ID:    "c1",
				Name:  "shop-web",
				State: "running",
				Labels: map[string]string{
					"com.supreme.sld.project":                                "proj1",
					"traefik.enable":                                         "true",
					"traefik.http.routers.web.rule":                          "Host(`web.test`)",
					"traefik.http.routers.web.service":                       "web-svc",
					"traefik.http.services.web-svc.loadbalancer.server.port": "8080",
					"traefik.http.routers.ws.rule":                           "Host(`ws.test`)",
					"traefik.http.routers.ws.service":                        "ws-svc",
					"traefik.http.services.ws-svc.loadbalancer.server.port":  "6001",
				},
			},
		},
	}
	env := hostenv.Host(dataDir)
	auth, _ := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth})

	// Stale sld-chaos.yml must be removed during New()/initChaos().
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s to be deleted on startup", chaosFileName)
	}

	// Each host must map to its own router's service port, deterministically.
	upstreams, err := srv.resolveProjectUpstreams(context.Background(), "proj1")
	if err != nil {
		t.Fatal(err)
	}
	if upstreams["web.test"] != "http://shop-web:8080" {
		t.Fatalf("web.test upstream = %q, want http://shop-web:8080", upstreams["web.test"])
	}
	if upstreams["ws.test"] != "http://shop-web:6001" {
		t.Fatalf("ws.test upstream = %q, want http://shop-web:6001", upstreams["ws.test"])
	}
}
