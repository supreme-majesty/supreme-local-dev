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
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestProjectChecklistAPI(t *testing.T) {
	ws := t.TempDir()
	proj := filepath.Join(ws, "portal")
	if err := os.MkdirAll(filepath.Join(proj, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "Dockerfile"), []byte("FROM php:8.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "version: 2\nname: portal\ndomain:\n  name: portal.test\napps:\n  web:\n    runtime: php\n    version: \"8.3\"\nworkers:\n  queue: php artisan queue:work\n"
	if err := os.WriteFile(filepath.Join(proj, ".sld", "config.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("REDIS_HOST=sld-plugin-redis\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env.example"), []byte("REDIS_HOST=sld-plugin-redis\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := hostenv.Host(t.TempDir())
	id, err := env.ProjectIdentity(proj)
	if err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{
		containers: []*reconcile.ActualContainer{
			{ID: "r1", Name: "sld-plugin-redis", State: "running", Labels: map[string]string{pluginLabel: "redis"}},
		},
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+id.ID+"/checklist", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET checklist = %d: %s", rec.Code, rec.Body)
	}
	var got checklistResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ReadyCount != got.TotalCount || got.TotalCount < 4 {
		t.Errorf("expected all checks ready, got %+v", got)
	}
	if len(got.RequiredPlugins) != 1 || got.RequiredPlugins[0] != "redis" {
		t.Errorf("RequiredPlugins = %v, want [redis]", got.RequiredPlugins)
	}
	if !strings.Contains(got.Markdown, "portal.test") || !strings.Contains(got.Markdown, "php artisan queue:work") {
		t.Errorf("unexpected markdown:\n%s", got.Markdown)
	}
}

