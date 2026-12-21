package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func projectID(t *testing.T, call func(method, path, body string) *httptest.ResponseRecorder, name string) string {
	t.Helper()
	rec := call("GET", "/api/v2/projects", "")
	var list []ProjectView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("projects: %d %s", rec.Code, rec.Body)
	}
	for _, p := range list {
		if p.Name == name {
			return p.ID
		}
	}
	t.Fatalf("project %s not in %+v", name, list)
	return ""
}

func TestProjectFiles(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "x",
		"blog/index.html":       "<h1>blog</h1>",
		"blog/assets/app.css":   "body{}",
		"blog/logo.png":         "\x89PNG\x00\x00",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
		"secret.txt":            "outside",
	})
	call := classicServer(t, ws, nil)
	id := projectID(t, call, "blog")
	base := "/api/v2/projects/" + id

	rec := call("GET", base+"/files", "")
	var listing struct {
		Path    string      `json:"path"`
		Entries []fileEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil || rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if len(listing.Entries) < 3 || !listing.Entries[0].IsDir {
		t.Fatalf("folders should come first: %+v", listing.Entries)
	}

	rec = call("GET", base+"/files?path=assets", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"path":"assets/app.css"`) {
		t.Fatalf("sub folder: %d %s", rec.Code, rec.Body)
	}

	rec = call("GET", base+"/file?path=index.html", "")
	var file struct {
		Content string `json:"content"`
		ModTime string `json:"mod_time"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || file.Content != "<h1>blog</h1>" {
		t.Fatalf("read: %d %s", rec.Code, rec.Body)
	}

	if rec = call("GET", base+"/file?path=logo.png", ""); rec.Code != 415 {
		t.Fatalf("binary file: %d %s", rec.Code, rec.Body)
	}

	for _, p := range []string{"../secret.txt", "assets/../../secret.txt", "/../secret.txt"} {
		if rec = call("GET", base+"/file?path="+p, ""); rec.Code != 400 {
			t.Fatalf("%s should be refused: %d %s", p, rec.Code, rec.Body)
		}
	}
	if rec = call("PUT", base+"/file", `{"path":"../evil.txt","content":"x"}`); rec.Code != 400 {
		t.Fatalf("write outside: %d %s", rec.Code, rec.Body)
	}
	if rec = call("PUT", base+"/file", `{"path":".git/config","content":"x"}`); rec.Code != 403 {
		t.Fatalf("write in .git: %d %s", rec.Code, rec.Body)
	}

	body, _ := json.Marshal(map[string]string{"path": "index.html", "content": "<h1>new</h1>", "mod_time": file.ModTime})
	if rec = call("PUT", base+"/file", string(body)); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if data, _ := os.ReadFile(filepath.Join(ws, "blog", "index.html")); string(data) != "<h1>new</h1>" {
		t.Fatalf("saved content = %q", data)
	}
	// Saving with an older timestamp than the file has is a conflict.
	if rec = call("PUT", base+"/file", `{"path":"index.html","content":"x","mod_time":"2000-01-01T00:00:00Z"}`); rec.Code != 409 {
		t.Fatalf("stale save: %d %s", rec.Code, rec.Body)
	}

	if rec = call("PUT", base+"/file", `{"path":"assets/new.js","content":"1"}`); rec.Code != 200 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec = call("PUT", base+"/file", `{"path":"missing/new.js","content":"1"}`); rec.Code != 400 {
		t.Fatalf("create in missing folder: %d %s", rec.Code, rec.Body)
	}
}

func TestProjectFilesSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "x",
		"blog/index.html":       "x",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
	})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "passwd"), []byte("root"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "blog", "link")); err != nil {
		t.Fatal(err)
	}
	call := classicServer(t, ws, nil)
	base := "/api/v2/projects/" + projectID(t, call, "blog")

	if rec := call("GET", base+"/file?path=link/passwd", ""); rec.Code != 400 {
		t.Fatalf("read through link: %d %s", rec.Code, rec.Body)
	}
	if rec := call("PUT", base+"/file", `{"path":"link/new","content":"x"}`); rec.Code != 400 {
		t.Fatalf("write through link: %d %s", rec.Code, rec.Body)
	}
	if rec := call("GET", base+"/files", ""); strings.Contains(rec.Body.String(), `"link"`) {
		t.Fatalf("escaping link should be hidden: %s", rec.Body)
	}
}

func TestProjectConfigEdit(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "x",
		"blog/index.html":       "x",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
	})
	call := classicServer(t, ws, nil)
	base := "/api/v2/projects/" + projectID(t, call, "blog")

	rec := call("PUT", base+"/config", `{"config":"version: 2\napps:\n  web: {runtime: static, comand: x}\n"}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "comand") {
		t.Fatalf("typo should be rejected: %d %s", rec.Code, rec.Body)
	}
	if data, _ := os.ReadFile(filepath.Join(ws, "blog", ".sld", "config.yaml")); strings.Contains(string(data), "comand") {
		t.Fatal("invalid config was written")
	}

	cfg := "version: 2\nname: journal\napps:\n  web: {runtime: static}\n"
	body, _ := json.Marshal(map[string]string{"config": cfg})
	if rec = call("PUT", base+"/config", string(body)); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	rec = call("GET", base, "")
	if !strings.Contains(rec.Body.String(), "journal.localhost") {
		t.Fatalf("rescan should pick up the new name: %s", rec.Body)
	}
}

func TestProjectEnv(t *testing.T) {
	ws := t.TempDir()
	env := "# app\nAPP_NAME=Blog\nexport DEBUG=true\n\n# db\nDB_PASSWORD=\"p@ss word\"\nOLD=1\n"
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "x",
		"blog/index.html":       "x",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
		"blog/.env":             env,
	})
	call := classicServer(t, ws, nil)
	base := "/api/v2/projects/" + projectID(t, call, "blog")

	rec := call("GET", base+"/env", "")
	var resp struct {
		Files []envFileView `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Files) != 1 {
		t.Fatalf("env: %d %s", rec.Code, rec.Body)
	}
	vars := resp.Files[0].Variables
	if len(vars) != 4 || vars[1].Key != "DEBUG" || vars[2].Value != "p@ss word" {
		t.Fatalf("vars = %+v", vars)
	}

	rec = call("PUT", base+"/env", `{"name":".env","variables":[
		{"key":"APP_NAME","value":"Blog"},{"key":"DEBUG","value":"false"},
		{"key":"DB_PASSWORD","value":"p@ss word"},{"key":"NEW","value":"a \"b\""}]}`)
	if rec.Code != 200 {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	got, _ := os.ReadFile(filepath.Join(ws, "blog", ".env"))
	want := "# app\nAPP_NAME=Blog\nDEBUG=false\n\n# db\nDB_PASSWORD=\"p@ss word\"\nNEW=\"a \\\"b\\\"\"\n"
	if string(got) != want {
		t.Fatalf("env file =\n%s\nwant\n%s", got, want)
	}
	if v := parseEnv(got); v[3].Value != `a "b"` {
		t.Fatalf("round trip = %+v", v)
	}

	for _, bad := range []string{
		`{"name":"../.env","variables":[]}`,
		`{"name":".env","variables":[{"key":"A B","value":"1"}]}`,
		`{"name":".env","variables":[{"key":"A","value":"1"},{"key":"A","value":"2"}]}`,
		`{"name":".env","variables":[{"key":"A","value":"1\nB=2"}]}`,
	} {
		if rec = call("PUT", base+"/env", bad); rec.Code != 400 {
			t.Fatalf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, "blog", ".env-backups")); err == nil {
		t.Fatal("backups must not be written into the project")
	}

	rec = call("GET", base+"/env/backups?name=.env", "")
	var backups []envBackup
	if err := json.Unmarshal(rec.Body.Bytes(), &backups); err != nil || len(backups) != 1 {
		t.Fatalf("backups: %d %s", rec.Code, rec.Body)
	}
	if rec = call("POST", base+"/env/restore", `{"id":"`+backups[0].ID+`"}`); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if got, _ := os.ReadFile(filepath.Join(ws, "blog", ".env")); string(got) != env {
		t.Fatalf("restored =\n%s", got)
	}
	if rec = call("POST", base+"/env/restore", `{"id":"../../auth.json"}`); rec.Code != 404 {
		t.Fatalf("restore of unknown id: %d %s", rec.Code, rec.Body)
	}
}

func TestDetectsOnlyDockerizedAndParkedProjects(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"stack/.git/HEAD":                   "x", // own compose file
		"stack/compose.yaml":                "services:\n  web:\n    image: nginx\n    ports: [\"8080:80\"]\n",
		"img/.git/HEAD":                     "x", // own Dockerfile next to a detected stack
		"img/package.json":                  `{"scripts":{"dev":"vite"}}`,
		"img/Dockerfile":                    "FROM node:22\n",
		"mono/.git/HEAD":                    "x", // compose stack in a sub-folder
		"mono/backend/docker-compose.yml":   "services:\n  app:\n    image: nginx\n",
		"blog/.git/HEAD":                    "x", // has an SLD config but no Docker files
		"blog/index.html":                   "x",
		"blog/.sld/config.yaml":             "version: 2\napps:\n  web: {runtime: static}\n",
		"plain/.git/HEAD":                   "x", // detected stack, no Docker files
		"plain/package.json":                `{"scripts":{"dev":"vite"}}`,
		"plugins/a/.git/HEAD":               "x",
		"plugins/a/package.json":            `{"scripts":{"dev":"vite"}}`,
		"plugins/b/.git/HEAD":               "x",
		"plugins/b/index.php":               "<?php",
		"notes/.git/HEAD":                   "x", // unknown stack
		"notes/readme.txt":                  "hi",
		"stack/node_modules/x/compose.yaml": "ignored",
	})
	call := testServer(t, ws, nil, false)
	names := func() map[string]ProjectView {
		t.Helper()
		rec := call("GET", "/api/v2/projects?refresh=1", "")
		var list []ProjectView
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("projects: %d %s", rec.Code, rec.Body)
		}
		out := map[string]ProjectView{}
		for _, p := range list {
			out[p.Name] = p
		}
		return out
	}
	same := func(got map[string]ProjectView, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("projects = %v, want %v", keys(got), want)
		}
		for _, n := range want {
			if _, ok := got[n]; !ok {
				t.Fatalf("projects = %v, want %v", keys(got), want)
			}
		}
	}

	// Auto setup must not write configs into folders that are not detected.
	if rec := call("PUT", "/api/v2/settings", `{"auto_setup":true}`); rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	got := names()
	same(got, "stack", "img", "mono")
	for _, n := range []string{"stack", "img", "mono"} {
		if !got[n].Dockerized {
			t.Errorf("%s should be dockerized", n)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, "plain", ".sld", "config.yaml")); err == nil {
		t.Error("auto setup wrote a config into a folder that is not detected")
	}
	if rec := call("GET", "/api/sites", ""); strings.Contains(rec.Body.String(), `"blog"`) {
		t.Errorf("classic sites should not list blog: %s", rec.Body)
	}

	// Linking one project and parking a folder of projects.
	if rec := call("POST", "/api/link", `{"path":`+q(filepath.Join(ws, "plain"))+`}`); rec.Code != 200 {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/park", `{"path":`+q(filepath.Join(ws, "plugins"))+`}`); rec.Code != 200 {
		t.Fatalf("park: %d %s", rec.Code, rec.Body)
	}
	got = names()
	same(got, "stack", "img", "mono", "plain", "a", "b")
	if got["plain"].ParkedIn != "plain" || got["a"].ParkedIn != "plugins" || got["plain"].Dockerized {
		t.Fatalf("parked info: plain=%+v a=%+v", got["plain"], got["a"])
	}

	// Unlinking removes the entry that covers the project.
	if rec := call("POST", "/api/v2/projects/"+got["plain"].ID+"/link", `{"linked":false}`); rec.Code != 200 {
		t.Fatalf("unlink: %d %s", rec.Code, rec.Body)
	}
	rec := call("POST", "/api/v2/projects/"+got["a"].ID+"/link", `{"linked":false}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"removed":"plugins"`) {
		t.Fatalf("unpark through a project: %d %s", rec.Code, rec.Body)
	}
	same(names(), "stack", "img", "mono")
	if rec := call("POST", "/api/v2/projects/"+got["stack"].ID+"/link", `{"linked":false}`); rec.Code != 409 {
		t.Fatalf("unlink of a project that is not linked: %d %s", rec.Code, rec.Body)
	}

	// Parked folders can be listed and removed directly.
	if rec := call("POST", "/api/park", `{"path":`+q(filepath.Join(ws, "plugins"))+`}`); rec.Code != 200 {
		t.Fatalf("park: %d %s", rec.Code, rec.Body)
	}
	if rec := call("GET", "/api/v2/parked", ""); !strings.Contains(rec.Body.String(), `"folder":"plugins"`) {
		t.Fatalf("parked list: %s", rec.Body)
	}
	if rec := call("POST", "/api/v2/parked/remove", `{"path":`+q(filepath.Join(ws, "plugins"))+`}`); rec.Code != 200 {
		t.Fatalf("remove parked: %d %s", rec.Code, rec.Body)
	}
	same(names(), "stack", "img", "mono")
}

func keys(m map[string]ProjectView) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func q(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestProjectFilesOpsAndSearch(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":              "ref: refs/heads/main\n",
		"blog/index.html":             "<h1>Hello Supreme</h1>\n",
		"blog/src/app.ts":             "export const greeting = 'Supreme Local Dev';\n",
		"blog/logo.png":               "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR",
		"blog/node_modules/pkg/a.js":  "export const greeting = 'ignored';\n",
		"blog/.sld/config.yaml":       "version: 2\napps:\n  web: {runtime: static}\n",
	})
	call := classicServer(t, ws, nil)
	id := projectID(t, call, "blog")
	base := "/api/v2/projects/" + id

	// 1. mkdir nested + conflict + .git refusal
	if rec := call("POST", base+"/files/mkdir", `{"path":"src/components/ui"}`); rec.Code != 200 {
		t.Fatalf("mkdir: %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", base+"/files/mkdir", `{"path":"src/components/ui"}`); rec.Code != 409 {
		t.Fatalf("duplicate mkdir should 409: %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", base+"/files/mkdir", `{"path":".git/hooks2"}`); rec.Code != 403 {
		t.Fatalf("mkdir in .git should 403: %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", base+"/files/mkdir", `{"path":"../escape"}`); rec.Code != 400 {
		t.Fatalf("mkdir outside should 400: %d %s", rec.Code, rec.Body)
	}

	// 2. duplicate file (auto copy name)
	rec := call("POST", base+"/files/duplicate", `{"path":"src/app.ts"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"src/app copy.ts"`) {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}

	// 3. rename / move file + self-move refusal
	if rec := call("POST", base+"/files/rename", `{"from":"src/app copy.ts","to":"src/components/ui/app2.ts"}`); rec.Code != 200 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", base+"/files/rename", `{"from":"src","to":"src/sub"}`); rec.Code != 400 {
		t.Fatalf("rename folder into itself should 400: %d %s", rec.Code, rec.Body)
	}

	// 4. raw preview + download headers (sandbox CSP + nosniff)
	rec = call("GET", base+"/file/raw?path=logo.png", "")
	if rec.Code != 200 || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("raw preview headers: %d %+v", rec.Code, rec.Header())
	}
	rec = call("GET", base+"/file/raw?path=logo.png&download=1", "")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download headers: %d %+v", rec.Code, rec.Header())
	}

	// 5. search by name & content (skips node_modules and binary logo.png)
	rec = call("GET", base+"/files/search?mode=name&q=app", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"src/app.ts"`) || strings.Contains(rec.Body.String(), "node_modules") {
		t.Fatalf("name search: %d %s", rec.Code, rec.Body)
	}
	rec = call("GET", base+"/files/search?mode=content&q=supreme", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"src/app.ts"`) || !strings.Contains(rec.Body.String(), `"index.html"`) || strings.Contains(rec.Body.String(), "node_modules") {
		t.Fatalf("content search: %d %s", rec.Code, rec.Body)
	}

	// 6. delete file & folder + refuse .git / root
	if rec := call("DELETE", base+"/file?path=src/components/ui/app2.ts", ""); rec.Code != 200 {
		t.Fatalf("delete file: %d %s", rec.Code, rec.Body)
	}
	if rec := call("DELETE", base+"/file?path=.git/HEAD", ""); rec.Code != 403 {
		t.Fatalf("delete .git should 403: %d %s", rec.Code, rec.Body)
	}
	if rec := call("DELETE", base+"/file?path=", ""); rec.Code != 400 {
		t.Fatalf("delete empty path should 400: %d %s", rec.Code, rec.Body)
	}

	// 7. git-status endpoint responds cleanly
	rec = call("GET", base+"/files/git-status", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"is_git"`) {
		t.Fatalf("git status: %d %s", rec.Code, rec.Body)
	}
}

func TestProjectFilesUpload(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "x",
		"blog/Dockerfile":       "FROM nginx:alpine\n",
		"blog/assets/a.txt":     "ok",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
	})
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	listRec := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects", nil)
	listReq.Host = "127.0.0.1:2025"
	listReq.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(listRec, listReq)
	var list []ProjectView
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list) == 0 {
		t.Fatalf("no projects found: %s", listRec.Body)
	}
	id := list[0].ID

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("dir", "assets")
	fw, err := mw.CreateFormFile("file", "uploaded.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("hello upload"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+id+"/files/upload", &body)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"assets/uploaded.txt"`) {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	got, err := os.ReadFile(filepath.Join(ws, "blog", "assets", "uploaded.txt"))
	if err != nil || string(got) != "hello upload" {
		t.Fatalf("uploaded file = %q, err = %v", got, err)
	}
}

func TestProjectFilesWatchSSE(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"blog/.git/HEAD":        "ref: refs/heads/main\n",
		"blog/Dockerfile":       "FROM nginx:alpine\n",
		"blog/src/app.ts":       "export const v = 1;\n",
		"blog/.sld/config.yaml": "version: 2\napps:\n  web: {runtime: static}\n",
		"secret.txt":            "outside",
	})

	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(auth.Middleware(mux))
	defer ts.Close()

	// Look up project ID
	listReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v2/projects", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	var list []ProjectView
	if err := json.NewDecoder(listResp.Body).Decode(&list); err != nil || len(list) == 0 {
		t.Fatalf("list projects failed: %v", err)
	}
	id := list[0].ID

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// Include an escaping ../ path to ensure it is filtered out safely.
	watchURL := ts.URL + "/api/v2/projects/" + id + "/files/watch?dir=&dir=src&dir=..&file=src/app.ts&file=../secret.txt&interval_ms=200"
	watchReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, watchURL, nil)
	watchReq.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(watchReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("watch status = %d", resp.StatusCode)
	}

	type sseMsg struct {
		event string
		data  string
	}
	events := make(chan sseMsg, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var cur sseMsg
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				cur.event = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				cur.data = strings.TrimPrefix(line, "data: ")
			} else if line == "" && cur.data != "" {
				events <- cur
				cur = sseMsg{}
			}
		}
	}()

	waitEvent := func(wantEvent string) sseMsg {
		t.Helper()
		for {
			select {
			case ev := <-events:
				if ev.event == wantEvent {
					return ev
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for SSE event %q", wantEvent)
			}
		}
	}

	ready := waitEvent("ready")
	if !strings.Contains(ready.data, `"watching_dirs":2`) || !strings.Contains(ready.data, `"watching_files":1`) {
		t.Fatalf("unexpected ready payload (path escapes must be filtered): %s", ready.data)
	}

	// 1. Modify watched open file on disk (simulate host IDE save).
	time.Sleep(50 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(ws, "blog", "src", "app.ts"), []byte("export const v = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ev1 := waitEvent("change")
	var d1 fileWatchDelta
	if err := json.Unmarshal([]byte(ev1.data), &d1); err != nil {
		t.Fatalf("unmarshal change1: %v", err)
	}
	if len(d1.ChangedFiles) != 1 || d1.ChangedFiles[0] != "src/app.ts" {
		t.Fatalf("change1 changed_files = %v, want [src/app.ts]", d1.ChangedFiles)
	}

	// 2. Create a new file in src/ and delete src/app.ts.
	if err := os.WriteFile(filepath.Join(ws, "blog", "src", "new.ts"), []byte("export {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(ws, "blog", "src", "app.ts")); err != nil {
		t.Fatal(err)
	}

	// Collect until we see deleted_files containing src/app.ts (may arrive in 1 or 2 coalesced events).
	sawDelete := false
	for !sawDelete {
		ev := waitEvent("change")
		var d fileWatchDelta
		_ = json.Unmarshal([]byte(ev.data), &d)
		for _, del := range d.DeletedFiles {
			if del == "src/app.ts" {
				sawDelete = true
			}
		}
	}
}
