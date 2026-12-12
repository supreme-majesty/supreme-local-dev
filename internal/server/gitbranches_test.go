package server

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitBranchSwitching(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ws := t.TempDir()
	repo := filepath.Join(ws, "blog")
	writeTree(t, ws, map[string]string{
		"blog/index.html":       "main",
		"blog/notes.txt":        "v1",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
	})
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-qm", "init")
	git("branch", "feature")
	git("remote", "add", "origin", "https://example.invalid/blog.git")
	git("update-ref", "refs/remotes/origin/remote-only", "HEAD") // as after a fetch
	git("update-ref", "refs/remotes/origin/HEAD", "HEAD")

	call := classicServer(t, ws, nil)
	rec := call("GET", "/api/v2/projects?refresh=1", "")
	var projects []struct{ ID, Name string }
	_ = json.Unmarshal(rec.Body.Bytes(), &projects)
	id := ""
	for _, p := range projects {
		if p.Name == "blog" {
			id = p.ID
		}
	}
	if id == "" {
		t.Fatalf("project not listed: %s", rec.Body)
	}
	base := "/api/v2/projects/" + id + "/git/"
	branches := func(rec interface{ Result() *http.Response }) GitBranchesView {
		var v GitBranchesView
		_ = json.NewDecoder(rec.Result().Body).Decode(&v)
		return v
	}

	v := branches(call("GET", base+"branches", ""))
	if v.Current != "main" || strings.Join(v.Local, ",") != "feature,main" || strings.Join(v.Remote, ",") != "remote-only" || v.Changes != 0 {
		t.Fatalf("branches = %+v", v)
	}

	// Switch, keeping an uncommitted change the other branch does not touch.
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := call("POST", base+"checkout", `{"branch":"feature"}`); rec.Code != http.StatusOK {
		t.Fatalf("switch = %d %s", rec.Code, rec.Body)
	} else if v := branches(rec); v.Current != "feature" || v.Changes != 1 {
		t.Fatalf("after the switch: %+v", v)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "notes.txt")); string(got) != "draft" {
		t.Error("the uncommitted change was lost")
	}

	// A branch that changes the same file: Git refuses, nothing is lost.
	git("checkout", "-q", "--", "notes.txt")
	git("switch", "-q", "main")
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "v2")
	git("switch", "-q", "feature")
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := call("POST", base+"checkout", `{"branch":"main"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "notes.txt") {
		t.Fatalf("conflicting switch = %d %s", rec.Code, rec.Body)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "notes.txt")); string(got) != "draft" {
		t.Error("the refused switch changed the file")
	}
	git("checkout", "-q", "--", "notes.txt")

	// A branch only on the remote gets a local branch tracking it.
	if rec := call("POST", base+"checkout", `{"branch":"remote-only"}`); rec.Code != http.StatusOK || branches(rec).Current != "remote-only" {
		t.Fatalf("remote switch = %d %s", rec.Code, rec.Body)
	}
	if got := git("rev-parse", "--abbrev-ref", "remote-only@{upstream}"); got != "origin/remote-only" {
		t.Errorf("upstream = %q", got)
	}

	// A new branch starts at the current commit.
	head := git("rev-parse", "HEAD")
	if rec := call("POST", base+"checkout", `{"branch":"exp/try-1","create":true}`); rec.Code != http.StatusOK || branches(rec).Current != "exp/try-1" {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if git("rev-parse", "HEAD") != head {
		t.Error("the new branch does not start at the current commit")
	}
	for body, want := range map[string]int{
		`{"branch":"main","create":true}`: http.StatusConflict,   // exists
		`{"branch":"nope"}`:               http.StatusNotFound,   // does not
		`{"branch":"-f"}`:                 http.StatusBadRequest, // not a branch name
		`{"branch":"a..b","create":true}`: http.StatusBadRequest,
	} {
		if rec := call("POST", base+"checkout", body); rec.Code != want {
			t.Errorf("%s = %d, want %d: %s", body, rec.Code, want, rec.Body)
		}
	}
}

func TestExcludeGhostFiles(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{".git/info/exclude": "# git's own\n*.log"})
	excludeGhostFiles(root)
	excludeGhostFiles(root) // once only
	got, _ := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if string(got) != "# git's own\n*.log\n# SLD ghost clone\n/.sld/ghost-of\n/.sld/ghost.json\n" {
		t.Errorf("exclude = %q", got)
	}
}
