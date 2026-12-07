package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestRuntimeSettingsVersionAndXdebug(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":  "x",
		"shop/Dockerfile": "FROM php:8.3-fpm\n",
		"shop/.sld/config.yaml": `# Keep this comment
version: 2
name: shop
apps:
  web:
    runtime: php
    version: "8.3"
    web_root: public
  frontend:
    runtime: node
    version: "20"
    path: frontend
`,
	})
	env := hostenv.Host(t.TempDir())
	projID, err := env.ProjectIdentity(filepath.Join(ws, "shop"))
	if err != nil {
		t.Fatal(err)
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// GET returns both apps with supported versions and xdebug flags.
	rec := call("GET", "/api/v2/projects/"+projID.ID+"/runtime", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET runtime = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Configured bool             `json:"configured"`
		Apps       []appRuntimeView `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Configured || len(got.Apps) != 2 {
		t.Fatalf("unexpected runtime response: %+v (%v)", got, err)
	}
	if !got.Apps[0].SupportsXdebug || got.Apps[1].SupportsXdebug {
		t.Errorf("unexpected SupportsXdebug flags: %+v", got.Apps)
	}

	// Switching PHP version and enabling Xdebug preserves comments.
	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","version":"8.4","xdebug":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT php runtime = %d: %s", rec.Code, rec.Body)
	}
	raw, err := os.ReadFile(filepath.Join(ws, "shop", ".sld", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# Keep this comment") || !strings.Contains(string(raw), "8.4") || !strings.Contains(string(raw), "xdebug: true") {
		t.Errorf("updated config missing expected fields or comment:\n%s", raw)
	}

	// Turning Xdebug off removes the key cleanly.
	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","xdebug":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT xdebug off = %d: %s", rec.Code, rec.Body)
	}
	raw, _ = os.ReadFile(filepath.Join(ws, "shop", ".sld", "config.yaml"))
	if strings.Contains(string(raw), "xdebug") {
		t.Errorf("expected xdebug key to be removed when disabled:\n%s", raw)
	}

	// Rejecting Xdebug on non-PHP app and invalid PHP version.
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"frontend","xdebug":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("xdebug on node = %d, want 400", rec.Code)
	}
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","version":"5.6"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unsupported php version = %d, want 422", rec.Code)
	}
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","cpus":-2}`); rec.Code != http.StatusBadRequest {
		t.Errorf("negative cpus = %d, want 400", rec.Code)
	}
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","memory":"512m","cpus":1.5}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT resource limits = %d: %s", rec.Code, rec.Body)
	}

	// PHP php_ini and php_extensions save cleanly and reject invalid keys/extensions.
	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","php_ini":{"memory_limit":"512M","upload_max_filesize":"64M"},"php_extensions":["redis","imagick"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT php_ini/php_extensions = %d: %s", rec.Code, rec.Body)
	}
	raw, _ = os.ReadFile(filepath.Join(ws, "shop", ".sld", "config.yaml"))
	if !strings.Contains(string(raw), "memory_limit: 512M") || !strings.Contains(string(raw), "imagick") {
		t.Errorf("config missing php_ini or php_extensions:\n%s", raw)
	}
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"web","php_ini":{"auto_prepend_file":"/etc/passwd"}}`); rec.Code != http.StatusBadRequest {
		t.Errorf("disallowed php_ini key = %d, want 400", rec.Code)
	}
	if rec := call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"frontend","php_extensions":["redis"]}`); rec.Code != http.StatusBadRequest {
		t.Errorf("php_extensions on node = %d, want 400", rec.Code)
	}

	// Node debug_mode ("profile") saves cleanly, creates .sld/profiles, and does NOT report xdebug:true.
	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/runtime", `{"app":"frontend","debug_mode":"profile"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT node debug_mode = %d: %s", rec.Code, rec.Body)
	}
	var putRes struct {
		Apps []appRuntimeView `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &putRes); err != nil {
		t.Fatal(err)
	}
	for _, a := range putRes.Apps {
		if a.Name == "frontend" && (a.Xdebug || a.DebugMode != "profile") {
			t.Fatalf("expected frontend xdebug=false debug_mode=profile, got %+v", a)
		}
	}
	if fi, err := os.Stat(filepath.Join(ws, "shop", ".sld", "profiles")); err != nil || !fi.IsDir() {
		t.Fatalf("expected .sld/profiles dir created on profile mode, err=%v", err)
	}
	raw, _ = os.ReadFile(filepath.Join(ws, "shop", ".sld", "config.yaml"))
	if !strings.Contains(string(raw), "debug_mode: profile") {
		t.Fatalf("expected debug_mode: profile in config:\n%s", raw)
	}
}

