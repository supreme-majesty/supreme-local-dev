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

func TestBlueprintsSaveListInstantiateAndDelete(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	ws := t.TempDir()
	proj := filepath.Join(ws, "shop")
	if err := os.MkdirAll(filepath.Join(proj, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "Dockerfile"), []byte("FROM php:8.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "version: 2\nname: \"shop\"\ndomain:\n  name: shop.test\napps:\n  web:\n    runtime: php\n    version: \"8.3\"\n    memory: 512m\n    cpus: 1.5\n"
	if err := os.WriteFile(filepath.Join(proj, ".sld", "config.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("APP_NAME=Shop\nAPP_KEY=base64:secretappkey\nREDIS_HOST=host.docker.internal\nMAIL_HOST=host.docker.internal\nMAIL_PORT=1025\nDB_PASSWORD=supersecret\n"), 0o644); err != nil {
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

	// Save blueprint from project.
	rec := call("POST", "/api/v2/blueprints", `{"project_id":"`+id.ID+`","name":"Laravel Shop Starter"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST blueprints = %d: %s", rec.Code, rec.Body)
	}
	var bp Blueprint
	if err := json.Unmarshal(rec.Body.Bytes(), &bp); err != nil {
		t.Fatal(err)
	}
	if bp.ID != "laravel-shop-starter" {
		t.Errorf("bp.ID = %q", bp.ID)
	}
	if !strings.Contains(bp.ConfigYAML, "{{domain}}") || !strings.Contains(bp.ConfigYAML, "{{name}}") {
		t.Errorf("ConfigYAML not parameterized:\n%s", bp.ConfigYAML)
	}
	if strings.Contains(bp.EnvExample, "supersecret") || strings.Contains(bp.EnvExample, "secretappkey") {
		t.Errorf("blueprint leaked secret into env_example:\n%s", bp.EnvExample)
	}
	if len(bp.Plugins) != 2 || bp.Plugins[0] != "redis" || bp.Plugins[1] != "mailpit" {
		t.Errorf("bp.Plugins = %v, want [redis mailpit]", bp.Plugins)
	}

	// Templates endpoint should include the saved blueprint.
	rec = call("GET", "/api/projects/templates", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"blueprint:laravel-shop-starter"`) {
		t.Errorf("templates missing saved blueprint: %d %s", rec.Code, rec.Body)
	}

	// Render config for a new project name.
	rendered := renderBlueprintConfig(&bp, "billing-api", "test")
	if !strings.Contains(rendered, "name: billing-api") || !strings.Contains(rendered, "billing-api.test") {
		t.Errorf("rendered blueprint config invalid:\n%s", rendered)
	}

	// Delete blueprint.
	rec = call("DELETE", "/api/v2/blueprints/"+bp.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE blueprint = %d: %s", rec.Code, rec.Body)
	}
}

