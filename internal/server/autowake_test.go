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
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestAutoWakeSyncAndHandler(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	projDir := filepath.Join(ws, "shop")
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
	})

	env := hostenv.Host(dataDir)
	eng := &fakeEngine{}
	auth, err := LoadAuth(dataDir, false, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{ws}})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	// 1. Default AutoWake is off -> no sld-autowake.yml file created.
	if err := srv.syncAutoWakeRoutes(context.Background()); err != nil {
		t.Fatalf("sync off: %v", err)
	}
	wakeFile := filepath.Join(dataDir, "traefik", autoWakeFileName)
	if _, err := os.Stat(wakeFile); !os.IsNotExist(err) {
		t.Fatalf("expected no %s when auto_wake is false", autoWakeFileName)
	}

	// 2. Enable AutoWake -> sld-autowake.yml is written with priority 1 and secret header.
	if _, err := srv.settings.Update(func(st *Settings) { st.AutoWake = true }); err != nil {
		t.Fatal(err)
	}
	if err := srv.syncAutoWakeRoutes(context.Background()); err != nil {
		t.Fatalf("sync on: %v", err)
	}
	raw, err := os.ReadFile(wakeFile)
	if err != nil {
		t.Fatalf("read wake file: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "priority: 1") {
		t.Fatalf("expected priority: 1 in wake yaml:\n%s", content)
	}
	if !strings.Contains(content, "Host(`shop.test`)") {
		t.Fatalf("expected shop.test rule in wake yaml:\n%s", content)
	}
	if !strings.Contains(content, srv.wake.secret) {
		t.Fatalf("expected wake secret in wake yaml")
	}

	// 3. Request with valid Traefik X-SLD-AutoWake header triggers waking HTML page
	// and never reaches dashboard auth (even for a custom TLD host!).
	req := httptest.NewRequest(http.MethodGet, "http://shop.test/orders", nil)
	req.Host = "shop.test"
	req.Header.Set("Accept", "text/html")
	req.Header.Set(autoWakeHeader, srv.wake.secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 HTML waking page, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-SLD-Wake-Page") != "1" || !strings.Contains(rec.Body.String(), "Waking shop") {
		t.Fatalf("unexpected waking HTML response: %s", rec.Body.String())
	}

	// 4. Non-HTML API request (including curl's default Accept: */*) gets 503 + Retry-After: 3.
	for _, accept := range []string{"application/json", "*/*", ""} {
		apiReq := httptest.NewRequest(http.MethodGet, "http://shop.test/api/webhook", nil)
		apiReq.Host = "shop.test"
		if accept != "" {
			apiReq.Header.Set("Accept", accept)
		}
		apiReq.Header.Set(autoWakeHeader, srv.wake.secret)
		apiRec := httptest.NewRecorder()
		handler.ServeHTTP(apiRec, apiReq)
		if apiRec.Code != http.StatusServiceUnavailable || apiRec.Header().Get("Retry-After") != "3" {
			t.Fatalf("accept=%q: expected 503 with Retry-After, got %d (%v)", accept, apiRec.Code, apiRec.Header())
		}
	}

	// 5. Status polling endpoint returns JSON with X-SLD-Wake-Status: 1.
	stReq := httptest.NewRequest(http.MethodGet, "http://shop.test/_sld/wake/status", nil)
	stReq.Host = "shop.test"
	stReq.Header.Set(autoWakeHeader, srv.wake.secret)
	stRec := httptest.NewRecorder()
	handler.ServeHTTP(stRec, stReq)
	if stRec.Code != http.StatusOK || stRec.Header().Get("X-SLD-Wake-Status") != "1" {
		t.Fatalf("expected 200 wake status, got %d", stRec.Code)
	}
	var stBody map[string]any
	if err := json.Unmarshal(stRec.Body.Bytes(), &stBody); err != nil {
		t.Fatalf("decode status json: %v", err)
	}
	if stBody["project"] != "shop" {
		t.Fatalf("expected project=shop, got %v", stBody)
	}

	// 6. Spoofed X-SLD-AutoWake header cannot access wake or API endpoints.
	spoofReq := httptest.NewRequest(http.MethodGet, "http://shop.test/api/v2/projects", nil)
	spoofReq.Host = "shop.test"
	spoofReq.Header.Set(autoWakeHeader, "wrong-secret")
	spoofRec := httptest.NewRecorder()
	handler.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for spoofed wake secret on API, got %d", spoofRec.Code)
	}

	// 7. Even with valid wake secret, requesting /api/v2/projects only hits wake handler (never returns project list).
	isoReq := httptest.NewRequest(http.MethodGet, "http://shop.test/api/v2/projects", nil)
	isoReq.Host = "shop.test"
	isoReq.Header.Set("Accept", "application/json")
	isoReq.Header.Set(autoWakeHeader, srv.wake.secret)
	isoRec := httptest.NewRecorder()
	handler.ServeHTTP(isoRec, isoReq)
	if isoRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected wake handler 503 (never API 200), got %d: %s", isoRec.Code, isoRec.Body.String())
	}

	// 8. When project is running, status reports ready=true.
	id, _ := env.ProjectIdentity(projDir)
	eng.containers = []*reconcile.ActualContainer{
		{Name: "sld-" + id.ID + "-web", State: "running", Labels: map[string]string{"com.supreme.sld.project": id.ID}},
	}
	stRec2 := httptest.NewRecorder()
	handler.ServeHTTP(stRec2, stReq)
	var stBody2 map[string]any
	_ = json.Unmarshal(stRec2.Body.Bytes(), &stBody2)
	if stBody2["ready"] != true {
		t.Fatalf("expected ready=true when container running, got %v", stBody2)
	}

	// 8b. Visiting HTTPS for a running HTTP-only (tls: false) project renders a
	// non-looping 200 status page with direct HTTP + Enable HTTPS actions (never a
	// 302 redirect that loops under HSTS / upgrade-insecure-requests).
	httpsReq := httptest.NewRequest(http.MethodGet, "https://shop.test/orders?page=2", nil)
	httpsReq.Host = "shop.test"
	httpsReq.Header.Set("Accept", "text/html")
	httpsReq.Header.Set("X-Forwarded-Proto", "https")
	httpsReq.Header.Set(autoWakeHeader, srv.wake.secret)
	httpsRec := httptest.NewRecorder()
	handler.ServeHTTP(httpsRec, httpsReq)
	if httpsRec.Code != http.StatusOK || !strings.Contains(httpsRec.Body.String(), "http://shop.test/orders?page=2") || !strings.Contains(httpsRec.Body.String(), "Enable HTTPS in SLD") {
		t.Fatalf("expected 200 non-looping HTTP-only notice, got %d: %s", httpsRec.Code, httpsRec.Body.String())
	}

	httpsStReq := httptest.NewRequest(http.MethodGet, "https://shop.test/_sld/wake/status", nil)
	httpsStReq.Host = "shop.test"
	httpsStReq.Header.Set("X-Forwarded-Proto", "https")
	httpsStReq.Header.Set(autoWakeHeader, srv.wake.secret)
	httpsStRec := httptest.NewRecorder()
	handler.ServeHTTP(httpsStRec, httpsStReq)
	var httpsStBody map[string]any
	_ = json.Unmarshal(httpsStRec.Body.Bytes(), &httpsStBody)
	if httpsStBody["scheme_mismatch"] != true || httpsStBody["http_origin"] != "http://shop.test" {
		t.Fatalf("expected scheme_mismatch=true & http_origin=http://shop.test, got %v", httpsStBody)
	}

	// 9. Disabling AutoWake removes sld-autowake.yml.
	if _, err := srv.settings.Update(func(st *Settings) { st.AutoWake = false }); err != nil {
		t.Fatal(err)
	}
	if err := srv.syncAutoWakeRoutes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wakeFile); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed when disabled", autoWakeFileName)
	}

	// Wait for the background wake job to finish before TempDir cleanup removes dataDir.
	deadline := time.Now().Add(5 * time.Second)
	for srv.jobs.Running(id.ID) != "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

