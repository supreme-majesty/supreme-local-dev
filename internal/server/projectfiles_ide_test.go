package server

import (
	"bufio"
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

func TestProjectFilesSearchReplaceFormatAndAutocomplete(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "ref: refs/heads/main\n",
		"shop/Dockerfile":       "FROM php:8.4\n",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web: {runtime: php, version: \"8.4\"}\n",
		"shop/.env":             "APP_NAME=Shop\nSTRIPE_SECRET=sk_live_secret_value\n",
		"shop/routes/web.php":   "<?php\nRoute::get('/orders', [OrderController::class, 'index'])->name('orders.index');\n",
		"shop/src/alpha.ts":     "export const foo = 'fooBar';\nexport const bar = 'foo';\n",
		"shop/src/beta.php":     "<?php echo 'foo';\n",
	})
	call := classicServer(t, ws, nil)
	id := projectID(t, call, "shop")
	base := "/api/v2/projects/" + id

	// 1. Whole-word + include glob content search
	rec := call("GET", base+"/files/search?mode=content&q=foo&whole_word=1&include=*.ts", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"src/alpha.ts"`) || strings.Contains(rec.Body.String(), `"src/beta.php"`) {
		t.Fatalf("glob+whole_word search: %d %s", rec.Code, rec.Body)
	}

	// 2. Dry-run replace does not mutate files
	rec = call("POST", base+"/files/replace", `{"query":"foo","replacement":"baz","whole_word":true,"include":"*.ts","dry_run":true}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total_replacements":2`) {
		t.Fatalf("dry-run replace: %d %s", rec.Code, rec.Body)
	}
	if raw, _ := os.ReadFile(filepath.Join(ws, "shop", "src", "alpha.ts")); strings.Contains(string(raw), "baz") {
		t.Fatalf("dry-run modified file on disk")
	}

	// 3. Real replace only touches matching whole words in *.ts
	rec = call("POST", base+"/files/replace", `{"query":"foo","replacement":"baz","whole_word":true,"include":"*.ts","dry_run":false}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"files_changed":1`) {
		t.Fatalf("real replace: %d %s", rec.Code, rec.Body)
	}
	rawAlpha, _ := os.ReadFile(filepath.Join(ws, "shop", "src", "alpha.ts"))
	if !strings.Contains(string(rawAlpha), "const baz = 'fooBar'") || !strings.Contains(string(rawAlpha), "const bar = 'baz'") {
		t.Fatalf("unexpected alpha.ts after whole-word replace:\n%s", rawAlpha)
	}

	// 4. Built-in JSON & Go formatting
	rec = call("POST", base+"/file/format", `{"path":"package.json","content":"{\"a\":1,\"b\":[2,3]}"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"formatter":"json"`) || !strings.Contains(rec.Body.String(), `"changed":true`) {
		t.Fatalf("json format: %d %s", rec.Code, rec.Body)
	}
	rec = call("POST", base+"/file/format", `{"path":"main.go","content":"package main\nfunc main(){println(1)}\n"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"formatter":"gofmt"`) {
		t.Fatalf("gofmt: %d %s", rec.Code, rec.Body)
	}
	rec = call("POST", base+"/file/format", `{"path":"bad.json","content":"{bad"}`)
	if rec.Code != 422 {
		t.Fatalf("invalid json format should 422: %d %s", rec.Code, rec.Body)
	}

	// 5. Dynamic project autocomplete metadata (env keys only, never secret values!)
	rec = call("GET", base+"/files/autocomplete", "")
	if rec.Code != 200 {
		t.Fatalf("autocomplete: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"src/alpha.ts"`, `"STRIPE_SECRET"`, `"orders.index"`} {
		if !strings.Contains(body, want) {
			t.Errorf("autocomplete missing %s in %s", want, body)
		}
	}
	if strings.Contains(body, "sk_live_secret_value") {
		t.Fatalf("autocomplete leaked .env secret value!")
	}
}

func TestProjectFilesGitActions(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	ws := t.TempDir()
	projDir := filepath.Join(ws, "repo")
	writeTree(t, ws, map[string]string{
		"repo/Dockerfile":       "FROM alpine\n",
		"repo/.sld/config.yaml": "version: 2\nname: repo\napps:\n  web: {runtime: static}\n",
		"repo/index.html":       "<h1>v1</h1>\n",
	})
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", projDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	run("add", "-A")
	run("commit", "-m", "initial")

	call := classicServer(t, ws, nil)
	id := projectID(t, call, "repo")
	base := "/api/v2/projects/" + id

	// Modify tracked file + add untracked file
	_ = os.WriteFile(filepath.Join(projDir, "index.html"), []byte("<h1>v2</h1>\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "temp.txt"), []byte("scratch"), 0o644)

	rec := call("GET", base+"/files/git-status", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"index.html":"M"`) || !strings.Contains(rec.Body.String(), `"temp.txt":"U"`) {
		t.Fatalf("git-status: %d %s", rec.Code, rec.Body)
	}

	// Discard untracked file deletes it
	if rec = call("POST", base+"/files/git/discard", `{"path":"temp.txt"}`); rec.Code != 200 {
		t.Fatalf("discard untracked: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(projDir, "temp.txt")); err == nil {
		t.Fatalf("untracked file should have been removed")
	}

	// Stage, unstage, re-stage, and commit index.html
	if rec = call("POST", base+"/files/git/stage", `{"paths":["index.html"]}`); rec.Code != 200 {
		t.Fatalf("stage: %d %s", rec.Code, rec.Body)
	}
	rec = call("GET", base+"/files/git-status", "")
	if !strings.Contains(rec.Body.String(), `"staged":{"index.html":"M"}`) {
		t.Fatalf("expected index.html staged: %s", rec.Body)
	}
	if rec = call("POST", base+"/files/git/unstage", `{"paths":["index.html"]}`); rec.Code != 200 {
		t.Fatalf("unstage: %d %s", rec.Code, rec.Body)
	}
	// Generate commit message from working tree changes
	rec = call("POST", base+"/files/git/generate-commit-message", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"message":`) || !strings.Contains(rec.Body.String(), `index.html`) {
		t.Fatalf("generate commit message: %d %s", rec.Code, rec.Body)
	}
	// Simulate a transient .git/index.lock held briefly by an external process;
	// commit must retry and succeed once the lock clears.
	lockPath := filepath.Join(projDir, ".git", "index.lock")
	if err := os.WriteFile(lockPath, []byte("locked"), 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = os.Remove(lockPath)
	}()
	if rec = call("POST", base+"/files/git/commit", `{"message":"update heading","stage_all":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"committed":true`) {
		t.Fatalf("commit after transient index.lock: %d %s", rec.Code, rec.Body)
	}

	// History log & commit-detail
	rec = call("GET", base+"/files/git/log?limit=10", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"update heading"`) {
		t.Fatalf("git log: %d %s", rec.Code, rec.Body)
	}
	var logResp struct {
		Commits []struct {
			Hash string `json:"hash"`
		} `json:"commits"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &logResp)
	if len(logResp.Commits) == 0 {
		t.Fatalf("expected commits in log")
	}
	rec = call("GET", base+"/files/git/commit-detail?hash="+logResp.Commits[0].Hash, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"index.html"`) {
		t.Fatalf("commit detail: %d %s", rec.Code, rec.Body)
	}

	// Stash push, list, pop
	_ = os.WriteFile(filepath.Join(projDir, "index.html"), []byte("<h1>Stashed</h1>\n"), 0o644)
	if rec = call("POST", base+"/files/git/stash", `{"action":"push","message":"wip test"}`); rec.Code != 200 {
		t.Fatalf("stash push: %d %s", rec.Code, rec.Body)
	}
	if rec = call("GET", base+"/files/git/stashes", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `wip test`) {
		t.Fatalf("stash list: %d %s", rec.Code, rec.Body)
	}
	if rec = call("POST", base+"/files/git/stash", `{"action":"pop","ref":"stash@{0}"}`); rec.Code != 200 {
		t.Fatalf("stash pop: %d %s", rec.Code, rec.Body)
	}

	// File diagnostics (JSON + Go syntax error detection)
	rec = call("POST", base+"/file/diagnostics", `{"path":"bad.json","content":"{\"a\": }"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"severity":"error"`) {
		t.Fatalf("json diagnostics: %d %s", rec.Code, rec.Body)
	}
	rec = call("POST", base+"/file/diagnostics", `{"path":"good.json","content":"{\"a\": 1}"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"diagnostics":[]`) {
		t.Fatalf("clean json diagnostics: %d %s", rec.Code, rec.Body)
	}
	rec = call("POST", base+"/file/diagnostics", `{"path":"bad.go","content":"package main\nfunc broken( {\n"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"go"`) {
		t.Fatalf("go diagnostics: %d %s", rec.Code, rec.Body)
	}

	// Git remote credentials store (save, list without leaking token, delete)
	if rec = call("POST", "/api/v2/git/credentials", `{"host":"https://github.com/org/repo","username":"octo","token":"ghp_secret_123"}`); rec.Code != 200 {
		t.Fatalf("save git cred: %d %s", rec.Code, rec.Body)
	}
	rec = call("GET", "/api/v2/git/credentials", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"github.com"`) || strings.Contains(rec.Body.String(), "ghp_secret_123") {
		t.Fatalf("list git creds leaked or missing: %d %s", rec.Code, rec.Body)
	}
	if rec = call("DELETE", "/api/v2/git/credentials?host=github.com", ""); rec.Code != 200 {
		t.Fatalf("delete git cred: %d %s", rec.Code, rec.Body)
	}

	// Git SSH key generation, metadata read (never returns private key), delete
	if rec = call("POST", "/api/v2/git/ssh-key", `{"action":"generate","comment":"test@sld"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ssh-ed25519 `) || strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatalf("generate ssh key: %d %s", rec.Code, rec.Body)
	}
	if rec = call("GET", "/api/v2/git/ssh-key", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"exists":true`) || strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatalf("get ssh key: %d %s", rec.Code, rec.Body)
	}
	if rec = call("DELETE", "/api/v2/git/ssh-key", ""); rec.Code != 200 {
		t.Fatalf("delete ssh key: %d %s", rec.Code, rec.Body)
	}

	// Git Blame on tracked file (after stash pop, line 1 is uncommitted working-tree edit)
	rec = call("GET", base+"/file/blame?path=index.html", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"supported":true`) || !strings.Contains(rec.Body.String(), `"uncommitted":true`) {
		t.Fatalf("git blame (uncommitted): %d %s", rec.Code, rec.Body)
	}
	// Discard working-tree edit and verify committed blame metadata
	if rec = call("POST", base+"/files/git/discard", `{"path":"index.html"}`); rec.Code != 200 {
		t.Fatalf("discard: %d %s", rec.Code, rec.Body)
	}
	rec = call("GET", base+"/file/blame?path=index.html", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"supported":true`) || !strings.Contains(rec.Body.String(), `"update heading"`) {
		t.Fatalf("git blame (committed): %d %s", rec.Code, rec.Body)
	}
}

func TestLiveReloadClientEventsAndPreview(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"site/.git/HEAD":        "ref: refs/heads/main\n",
		"site/Dockerfile":       "FROM nginx:alpine\n",
		"site/.sld/config.yaml": "version: 2\nname: site\ndomain:\n  name: site.test\napps:\n  web: {runtime: static}\n",
		"site/style.css":        "body { color: red; }\n",
		"site/index.html":       "<html><body><h1>Hi</h1></body></html>\n",
	})

	// Mock upstream router serving HTML for site.test
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><h1>Hello " + r.Host + "</h1></body></html>"))
	}))
	defer upstream.Close()
	t.Setenv("SLD_ROUTER_INTERNAL_URL", upstream.URL)

	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(auth.Middleware(mux))
	defer ts.Close()

	listReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v2/projects", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	var list []ProjectView
	_ = json.NewDecoder(listResp.Body).Decode(&list)
	if len(list) == 0 {
		t.Fatalf("no projects discovered")
	}
	id := list[0].ID

	// 1. Public client.js works without auth token
	jsResp, err := http.Get(ts.URL + "/__sld/livereload/" + id + "/client.js")
	if err != nil || jsResp.StatusCode != 200 {
		t.Fatalf("client.js: %v status=%d", err, jsResp.StatusCode)
	}
	jsResp.Body.Close()

	// 2. Preview proxy injects live-reload script into HTML
	prevReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/__sld/preview/"+id+"/", nil)
	prevReq.Header.Set("Authorization", "Bearer "+token)
	prevResp, err := http.DefaultClient.Do(prevReq)
	if err != nil {
		t.Fatal(err)
	}
	var prevBuf strings.Builder
	sc := bufio.NewScanner(prevResp.Body)
	for sc.Scan() {
		prevBuf.WriteString(sc.Text())
	}
	prevResp.Body.Close()
	if prevResp.StatusCode != 200 || !strings.Contains(prevBuf.String(), "/__sld/livereload/"+id+"/client.js") || !strings.Contains(prevBuf.String(), "Hello site.test") {
		t.Fatalf("preview response = %d: %s", prevResp.StatusCode, prevBuf.String())
	}

	// 3. LiveReload SSE emits "css" when only CSS changes
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/__sld/livereload/"+id+"/events?interval_ms=150", nil)
	evResp, err := http.DefaultClient.Do(evReq)
	if err != nil || evResp.StatusCode != 200 {
		t.Fatalf("livereload events: %v", err)
	}
	defer evResp.Body.Close()

	events := make(chan string, 8)
	go func() {
		s := bufio.NewScanner(evResp.Body)
		for s.Scan() {
			line := s.Text()
			if strings.HasPrefix(line, "event: ") {
				events <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	// Wait for ready
	select {
	case ev := <-events:
		if ev != "ready" {
			t.Fatalf("first event = %q, want ready", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for ready")
	}

	time.Sleep(40 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(ws, "site", "style.css"), []byte("body { color: blue; }\n"), 0o644)

	select {
	case ev := <-events:
		if ev != "css" {
			t.Fatalf("expected css hot-swap event, got %q", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for css event")
	}
}

