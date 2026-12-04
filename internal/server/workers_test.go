package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestWorkersSuggestionsCRUDAndPlanning(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":      "x",
		"shop/Dockerfile":     "FROM php:8.3-fpm\n",
		"shop/artisan":        "#!/usr/bin/env php\n",
		"shop/composer.json":  `{"require":{"laravel/horizon":"^5.0","laravel/reverb":"^1.0"}}`,
		"shop/.sld/config.yaml": "# Keep comment\nversion: 2\nname: shop\napps:\n  web:\n    runtime: php\n    version: \"8.3\"\n    web_root: public\n",
	})
	env := hostenv.Host(t.TempDir())
	projRoot := filepath.Join(ws, "shop")
	projID, err := env.ProjectIdentity(projRoot)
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

	// GET suggests Laravel queue, scheduler, horizon, and reverb.
	rec := call("GET", "/api/v2/projects/"+projID.ID+"/workers", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET workers = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Configured bool               `json:"configured"`
		Apps       []string           `json:"apps"`
		Workers    []workerView       `json:"workers"`
		Suggested  []workerSuggestion `json:"suggested"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Configured || len(got.Suggested) != 4 {
		t.Fatalf("expected 4 Laravel suggestions, got %+v", got.Suggested)
	}

	// PUT adds a queue worker and preserves comments.
	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/workers", `{"name":"queue","app":"web","command":"php artisan queue:work --tries=3","description":"Laravel queue"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT worker = %d: %s", rec.Code, rec.Body)
	}
	raw, err := os.ReadFile(filepath.Join(projRoot, ".sld", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# Keep comment") || !strings.Contains(string(raw), "php artisan queue:work --tries=3") {
		t.Fatalf("config missing comment or worker:\n%s", raw)
	}

	// Verify orchestrator plans the worker container reusing PHP image, no Traefik labels.
	cfg, err := config.LoadFromFile(projRoot)
	if err != nil {
		t.Fatal(err)
	}
	eng := &shareFakeEngine{}
	orch := orchestrate.NewOrchestrator(eng)
	orch.SetEnv(env)
	if err := orch.StartProject(t.Context(), &orchestrate.ProjectSpec{
		Identity:    projID,
		Config:      cfg,
		ProjectRoot: projRoot,
		ConfigHash:  "hash1234",
	}); err != nil {
		t.Fatalf("StartProject with worker: %v", err)
	}
	var workerContainer *reconcile.DesiredContainer
	for _, c := range eng.created {
		if c.Labels[docker.LabelWorker] == "queue" {
			workerContainer = c
		}
	}
	if workerContainer == nil {
		t.Fatalf("expected worker container to be created; created=%d", len(eng.created))
	}
	if workerContainer.Service != "worker-queue" || !strings.Contains(workerContainer.Image, "sld-php:8.3") {
		t.Errorf("unexpected worker container spec: %+v", workerContainer)
	}
	for k := range workerContainer.Labels {
		if strings.HasPrefix(k, "traefik.") {
			t.Errorf("worker container must not carry Traefik routing label %q", k)
		}
	}

	// DELETE removes the worker cleanly and removes empty workers block.
	rec = call("DELETE", "/api/v2/projects/"+projID.ID+"/workers/queue", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE worker = %d: %s", rec.Code, rec.Body)
	}
	raw, _ = os.ReadFile(filepath.Join(projRoot, ".sld", "config.yaml"))
	if strings.Contains(string(raw), "workers:") {
		t.Errorf("expected empty workers block to be removed:\n%s", raw)
	}
}


func TestWorkersRejectedOnV1Config(t *testing.T) {
	ws := t.TempDir()
	v1 := "version: 1\nname: legacy\nruntime:\n  php: \"8.3\"\n  web_root: public\n"
	writeTree(t, ws, map[string]string{
		"legacy/.git/HEAD":          "x",
		"legacy/Dockerfile":         "FROM php:8.3-fpm\n",
		"legacy/artisan":            "#!/usr/bin/env php\n",
		"legacy/composer.json":      `{"require":{"laravel/framework":"^11.0"}}`,
		"legacy/.sld/config.yaml":   v1,
	})
	env := hostenv.Host(t.TempDir())
	projRoot := filepath.Join(ws, "legacy")
	projID, err := env.ProjectIdentity(projRoot)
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

	rec := call("GET", "/api/v2/projects/"+projID.ID+"/workers", "")
	var got struct {
		Suggested    []workerSuggestion `json:"suggested"`
		NeedsUpgrade string             `json:"needs_upgrade"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET workers = %d: %s", rec.Code, rec.Body)
	}
	if len(got.Suggested) != 0 || got.NeedsUpgrade == "" {
		t.Errorf("v1 config: want no suggestions and needs_upgrade, got %+v", got)
	}

	rec = call("PUT", "/api/v2/projects/"+projID.ID+"/workers", `{"name":"queue","command":"php artisan queue:work"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT worker on v1 = %d, want 422: %s", rec.Code, rec.Body)
	}
	raw, _ := os.ReadFile(filepath.Join(projRoot, ".sld", "config.yaml"))
	if string(raw) != v1 {
		t.Errorf("v1 config must be left untouched, got:\n%s", raw)
	}
}
