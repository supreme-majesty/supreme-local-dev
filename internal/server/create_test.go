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

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestCreateProjectLinksConfiguresAndAppearsInListings(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	t.Setenv("SLD_HTTP_PORT", "80")

	ws := t.TempDir()
	dataDir := t.TempDir()
	auth, token := newAuth(t)
	srv := New(Options{
		Engine:     &fakeEngine{},
		Env:        hostenv.Host(dataDir),
		Auth:       auth,
		Workspaces: []string{ws},
		Version:    "test",
	})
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

	// Reject bad names, unsupported types, and bad Git URLs.
	for _, bad := range []string{
		`{"type":"static","name":"../escape"}`,
		`{"type":"unknown","name":"demo"}`,
		`{"type":"custom","name":"demo","repository":"--upload-pack=evil"}`,
		`{"type":"custom","name":"demo","repository":"http://insecure.example/repo.git"}`,
	} {
		if rec := call("POST", "/api/projects/create", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", bad, rec.Code)
		}
	}

	// Create static and nodejs projects; both should write .sld/config.yaml with
	// .test domain, auto-link into Parked, and immediately appear in /api/v2/projects and /api/sites.
	for _, tc := range []struct {
		kind     string
		name     string
		wantFile string
	}{
		{"static", "landing-site", "index.html"},
		{"nodejs", "hello-node", "server.js"},
	} {
		rec := call("POST", "/api/projects/create", `{"type":"`+tc.kind+`","name":"`+tc.name+`"}`)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("create %s = %d: %s", tc.kind, rec.Code, rec.Body)
		}
		var resp struct {
			JobID string `json:"job_id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.JobID == "" {
			t.Fatalf("missing job_id in create response: %s", rec.Body)
		}
		job, ok := srv.jobs.Get(resp.JobID)
		if !ok {
			t.Fatalf("job %s not found", resp.JobID)
		}
		waitDone(t, job)
		jv, _ := job.Snapshot(0)
		if jv.Status != JobSucceeded {
			t.Fatalf("create %s job failed: %s\n%s", tc.kind, jv.Error, jv.Output)
		}

		root := filepath.Join(ws, tc.name)
		if _, err := os.Stat(filepath.Join(root, tc.wantFile)); err != nil {
			t.Errorf("missing %s in %s: %v", tc.wantFile, root, err)
		}
		cfgBytes, err := os.ReadFile(filepath.Join(root, ".sld", "config.yaml"))
		if err != nil {
			t.Fatalf("missing .sld/config.yaml for %s: %v", tc.name, err)
		}
		if !strings.Contains(string(cfgBytes), tc.name+".test") {
			t.Errorf("config for %s missing .test domain:\n%s", tc.name, cfgBytes)
		}
	}

	// Duplicate folder returns 409 Conflict.
	if rec := call("POST", "/api/projects/create", `{"type":"static","name":"landing-site"}`); rec.Code != http.StatusConflict {
		t.Errorf("duplicate create = %d, want 409", rec.Code)
	}

	// Both projects immediately appear on /api/v2/projects and /api/sites!
	projRec := call("GET", "/api/v2/projects?refresh=1", "")
	if projRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/projects = %d: %s", projRec.Code, projRec.Body)
	}
	for _, want := range []string{"landing-site.test", "hello-node.test"} {
		if !strings.Contains(projRec.Body.String(), want) {
			t.Errorf("/api/v2/projects missing %q:\n%s", want, projRec.Body)
		}
	}
	sitesRec := call("GET", "/api/sites?refresh=1", "")
	if sitesRec.Code != http.StatusOK {
		t.Fatalf("GET /api/sites = %d: %s", sitesRec.Code, sitesRec.Body)
	}
	for _, want := range []string{"landing-site.test", "hello-node.test"} {
		if !strings.Contains(sitesRec.Body.String(), want) {
			t.Errorf("/api/sites missing %q:\n%s", want, sitesRec.Body)
		}
	}

	// Ghost-cloning a linked non-dockerized project also appears in listings,
	// and discarding the ghost removes its folder and its explicit link.
	ghostBody, _ := json.Marshal(map[string]any{
		"source_path": filepath.Join(ws, "landing-site"),
		"target_name": "landing-exp",
		"clone_db":    false,
	})
	ghostRec := call("POST", "/api/projects/ghost", string(ghostBody))
	if ghostRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/projects/ghost = %d: %s", ghostRec.Code, ghostRec.Body)
	}
	var ghostResp struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(ghostRec.Body.Bytes(), &ghostResp)
	gJob, _ := srv.jobs.Get(ghostResp.JobID)
	waitDone(t, gJob)
	if v, _ := gJob.Snapshot(0); v.Status != JobSucceeded {
		t.Fatalf("ghost job failed: %s\n%s", v.Error, v.Output)
	}
	if rec := call("GET", "/api/v2/projects?refresh=1", ""); !strings.Contains(rec.Body.String(), "landing-exp.test") || !strings.Contains(rec.Body.String(), `"ghost":true`) {
		t.Errorf("ghost clone missing or not marked ghost in /api/v2/projects: %s", rec.Body)
	}

	// Updating site tags/category should surface on /api/v2/projects.
	if rec := call("POST", "/api/sites/update", `{"domain":"landing-site.test","tags":["wip","landing"],"category":"Client"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/sites/update = %d: %s", rec.Code, rec.Body)
	}
	if rec := call("GET", "/api/v2/projects", ""); !strings.Contains(rec.Body.String(), `"category":"Client"`) || !strings.Contains(rec.Body.String(), `"wip"`) {
		t.Errorf("updated tags/category missing from /api/v2/projects: %s", rec.Body)
	}

	discardBody, _ := json.Marshal(map[string]any{"path": filepath.Join(ws, "landing-exp")})
	if rec := call("POST", "/api/projects/ghost/discard", string(discardBody)); rec.Code != http.StatusOK {
		t.Fatalf("discard ghost = %d: %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(ws, "landing-exp")); !os.IsNotExist(err) {
		t.Error("discarded ghost folder still exists")
	}
	for _, p := range srv.settings.Get().Parked {
		if p == filepath.Join(ws, "landing-exp") {
			t.Errorf("discarded ghost left stale parked entry: %s", p)
		}
	}
}

type failingScaffoldEngine struct {
	fakeEngine
	partialDir string
}

func (e *failingScaffoldEngine) Exec(context.Context, string, docker.ExecOptions) (int, error) {
	return 0, nil
}

func (e *failingScaffoldEngine) RunEphemeral(_ context.Context, _ *reconcile.DesiredContainer, _ docker.ExecOptions) (int, error) {
	_ = os.MkdirAll(e.partialDir, 0o755)
	_ = os.WriteFile(filepath.Join(e.partialDir, "partial.tmp"), []byte("incomplete"), 0o644)
	return 1, nil
}

func TestCreateProjectCleansUpPartialFolderOnFailure(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	partial := filepath.Join(ws, "broken-laravel")
	auth, token := newAuth(t)
	srv := New(Options{
		Engine:     &failingScaffoldEngine{partialDir: partial},
		Env:        hostenv.Host(dataDir),
		Auth:       auth,
		Workspaces: []string{ws},
		Version:    "test",
	})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/projects/create", strings.NewReader(`{"type":"laravel","name":"broken-laravel"}`))
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/projects/create = %d: %s", rec.Code, rec.Body)
	}
	var resp struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	job, _ := srv.jobs.Get(resp.JobID)
	waitDone(t, job)
	v, _ := job.Snapshot(0)
	if v.Status != JobFailed {
		t.Fatalf("expected failed job, got %+v", v)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Errorf("incomplete scaffold directory %s was not cleaned up after failure", partial)
	}
}

