package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestGitWorktreePreviewLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	ws := t.TempDir()
	projDir := filepath.Join(ws, "shop")
	writeTree(t, ws, map[string]string{
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "hello",
		"shop/.sld/config.yaml": "version: 2\nname: shop\ndomain:\n  name: shop.test\napps:\n  web:\n    runtime: static\n",
		"shop/.env":             "APP_URL=http://shop.test\nAPP_ENV=local\n",
	})

	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "dev@example.test"},
		{"config", "user.name", "SLD Test"},
		{"add", "."},
		{"commit", "-m", "initial"},
		{"branch", "feat/checkout"},
	} {
		if _, err := runGit(ctx, projDir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. List shows main + feat/checkout branches
	listRec := call(http.MethodGet, "/api/v2/projects/"+id.ID+"/worktrees", "")
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "feat/checkout") {
		t.Fatalf("list worktrees: %d %s", listRec.Code, listRec.Body.String())
	}

	// 2. Create worktree preview for feat/checkout (start=false for fast unit test)
	createRec := call(http.MethodPost, "/api/v2/projects/"+id.ID+"/worktrees", `{"branch":"feat/checkout","start":false}`)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create worktree: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Worktree WorktreePreviewView `json:"worktree"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	if created.Worktree.Slug != "feat-checkout" || !strings.HasPrefix(created.Worktree.Domain, "feat-checkout.") {
		t.Fatalf("unexpected created worktree: %+v", created.Worktree)
	}

	wtDir := worktreeFolderPath(projDir, "feat-checkout")
	envBytes, err := os.ReadFile(filepath.Join(wtDir, ".env"))
	if err != nil || !strings.Contains(string(envBytes), "feat-checkout.shop.test") {
		t.Fatalf("expected rewritten APP_URL in worktree .env, got %q (err=%v)", string(envBytes), err)
	}

	// 3. Delete worktree preview and wait for job to finish
	delRec := call(http.MethodDelete, "/api/v2/projects/"+id.ID+"/worktrees/feat-checkout", "")
	if delRec.Code != http.StatusAccepted {
		t.Fatalf("delete worktree: %d %s", delRec.Code, delRec.Body.String())
	}
	var jobResp JobView
	_ = json.Unmarshal(delRec.Body.Bytes(), &jobResp)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := srv.jobs.Get(jobResp.ID)
		if ok {
			snap, _ := j.Snapshot(0)
			if snap.Status != "running" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %s to be removed", wtDir)
	}
}


func TestRewriteWorktreeConfigYAMLInjectsImplicitDomain(t *testing.T) {
	raw := []byte("version: 2\napps:\n  web:\n    runtime: static\n")
	out := string(rewriteWorktreeConfigYAML(raw, nil, "shop.test", "shop-feat-x", "feat-x.shop.test"))
	if !strings.Contains(out, "domain:\n  name: feat-x.shop.test") {
		t.Fatalf("expected injected domain.name in worktree config, got:\n%s", out)
	}
}
