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

func TestEnvDiffSyncAndPluginInjection(t *testing.T) {
	ws := t.TempDir()
	proj := filepath.Join(ws, "demo")
	if err := os.MkdirAll(filepath.Join(proj, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "Dockerfile"), []byte("FROM php:8.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".sld", "config.yaml"), []byte("version: 2\nname: demo\napps:\n  web:\n    runtime: php\n    domain: demo.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("# app\nAPP_NAME=Demo\nAPP_KEY=base64:realkey123\nDATABASE_URL=postgres://sld:topsecret@db:5432/demo\nSTRIPE_SECRET=sk_live_123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env.example"), []byte("APP_NAME=App\nAPP_DEBUG=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := hostenv.Host(t.TempDir())
	id, err := env.ProjectIdentity(proj)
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

	// 1. Diff detects APP_DEBUG missing in .env and STRIPE_SECRET extra in .env.
	rec := call("GET", "/api/v2/projects/"+id.ID+"/env/diff", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET env/diff = %d: %s", rec.Code, rec.Body)
	}
	var diff envDiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if len(diff.MissingInEnv) != 1 || diff.MissingInEnv[0].Key != "APP_DEBUG" {
		t.Errorf("MissingInEnv = %+v, want [APP_DEBUG]", diff.MissingInEnv)
	}
	if len(diff.ExtraInEnv) != 3 {
		t.Errorf("ExtraInEnv = %+v, want 3 keys (APP_KEY, DATABASE_URL, STRIPE_SECRET)", diff.ExtraInEnv)
	}

	// 2. Sync from_example adds APP_DEBUG to .env and keeps comment.
	rec = call("POST", "/api/v2/projects/"+id.ID+"/env/sync", `{"direction":"from_example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST env/sync from_example = %d: %s", rec.Code, rec.Body)
	}
	rawEnv, _ := os.ReadFile(filepath.Join(proj, ".env"))
	if !strings.Contains(string(rawEnv), "APP_DEBUG=true") || !strings.Contains(string(rawEnv), "# app") {
		t.Errorf("unexpected .env after sync:\n%s", rawEnv)
	}

	// 3. Sync to_example adds secret keys blanked and strips URL passwords.
	rec = call("POST", "/api/v2/projects/"+id.ID+"/env/sync", `{"direction":"to_example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST env/sync to_example = %d: %s", rec.Code, rec.Body)
	}
	rawEx, _ := os.ReadFile(filepath.Join(proj, ".env.example"))
	for _, leaked := range []string{"sk_live_123", "realkey123", "topsecret"} {
		if strings.Contains(string(rawEx), leaked) {
			t.Errorf("secret %q leaked into .env.example:\n%s", leaked, rawEx)
		}
	}
	if !strings.Contains(string(rawEx), "APP_KEY=\n") || !strings.Contains(string(rawEx), "DATABASE_URL=postgres://sld@db:5432/demo\n") {
		t.Errorf("expected redacted APP_KEY and password-stripped DATABASE_URL in .env.example:\n%s", rawEx)
	}

	// 4. Inject plugin .env (minio) updates .env cleanly.
	rec = call("POST", "/api/v2/projects/"+id.ID+"/env/inject-plugin", `{"plugin_id":"minio","name":".env"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST inject-plugin = %d: %s", rec.Code, rec.Body)
	}
	rawEnv, _ = os.ReadFile(filepath.Join(proj, ".env"))
	if !strings.Contains(string(rawEnv), "AWS_ENDPOINT=http://sld-plugin-minio:9000") || !strings.Contains(string(rawEnv), "APP_NAME=Demo") {
		t.Errorf("unexpected .env after plugin injection:\n%s", rawEnv)
	}
}

