package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type fakePTYSession struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	mu      sync.Mutex
	resizes [][2]uint
}

func newFakePTYSession() *fakePTYSession {
	pr, pw := io.Pipe()
	return &fakePTYSession{pr: pr, pw: pw}
}

func (f *fakePTYSession) Read(p []byte) (int, error) { return f.pr.Read(p) }
func (f *fakePTYSession) Write(p []byte) (int, error) {
	// Echo input back prefixed with "echo:" so the test verifies round-trip.
	_, err := f.pw.Write(append([]byte("echo:"), p...))
	return len(p), err
}
func (f *fakePTYSession) Close() error {
	_ = f.pw.Close()
	return f.pr.Close()
}
func (f *fakePTYSession) Resize(_ context.Context, rows, cols uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, [2]uint{rows, cols})
	return nil
}
func (f *fakePTYSession) Wait(context.Context) (int, error) { return 0, nil }

type fakePTYEngine struct {
	fakeEngine
	mu          sync.Mutex
	lastID      string
	lastSession *fakePTYSession
}

func (e *fakePTYEngine) StartPTY(_ context.Context, containerID string, _ docker.ExecOptions) (docker.PTYSession, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastID = containerID
	s := newFakePTYSession()
	e.lastSession = s
	return s, nil
}

func TestWebShellIsolationIOAndResize(t *testing.T) {
	wsDir := t.TempDir()
	writeTree(t, wsDir, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM php:8.3-fpm\n",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web: {runtime: php}\n",
	})
	env := hostenv.Host(t.TempDir())
	projID, err := env.ProjectIdentity(filepath.Join(wsDir, "shop"))
	if err != nil {
		t.Fatal(err)
	}

	eng := &fakePTYEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "cid-shop-php", Name: "sld-shop-php", Service: "php", State: "running", Labels: map[string]string{"com.supreme.sld.project": projID.ID}},
				{ID: "cid-other", Name: "sld-other-php", Service: "php", State: "running", Labels: map[string]string{"com.supreme.sld.project": "other-id"}},
			},
		},
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{wsDir}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(auth.Middleware(mux))
	defer ts.Close()

	// Attempting to shell into a container from another project must be refused (404).
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v2/projects/"+projID.ID+"/shell?container=sld-other-php", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-project container = %d, want 404", resp.StatusCode)
	}

	// Valid WebSocket connection to project's running container.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v2/projects/" + projID.ID + "/shell?container=sld-shop-php&cols=100&rows=30"
	hdr := http.Header{"Authorization": []string{"Bearer " + token}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer conn.Close()

	// Send resize control frame (JSON text) and terminal input (binary).
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":128,"rows":42}`)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("whoami\n")); err != nil {
		t.Fatal(err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read shell output: %v", err)
	}
	if mt != websocket.BinaryMessage || string(data) != "echo:whoami\n" {
		t.Fatalf("got (%d, %q), want binary %q", mt, string(data), "echo:whoami\n")
	}

	eng.mu.Lock()
	gotID := eng.lastID
	sess := eng.lastSession
	eng.mu.Unlock()
	if gotID != "cid-shop-php" {
		t.Fatalf("attached to %q, want cid-shop-php", gotID)
	}
	sess.mu.Lock()
	resizes := append([][2]uint(nil), sess.resizes...)
	sess.mu.Unlock()
	if len(resizes) != 1 || resizes[0] != [2]uint{42, 128} {
		t.Fatalf("resizes = %v, want [[42 128]]", resizes)
	}
}

func TestShellSuggestionsAPI(t *testing.T) {
	wsDir := t.TempDir()
	writeTree(t, wsDir, map[string]string{
		"shop/.git/HEAD":        "ref: refs/heads/main\n",
		"shop/artisan":          "#!/usr/bin/env php\n",
		"shop/composer.json":    `{"scripts":{"lint":"pint --test","post-autoload-dump":"@php artisan package:discover"}}`,
		"shop/package.json":     `{"scripts":{"dev":"vite","build":"vite build"}}`,
		"shop/pnpm-lock.yaml":   "lockfileVersion: '9.0'\n",
		"shop/Makefile":         "deploy:\n\techo deploy\n",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: php\n    version: \"8.4\"\ntasks:\n  seed-demo:\n    command: php artisan db:seed --class=DemoSeeder\n    description: Seed demo data\n",
	})
	env := hostenv.Host(t.TempDir())
	projID, err := env.ProjectIdentity(filepath.Join(wsDir, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	eng := &fakePTYEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "cid-shop-php", Name: "sld-shop-php", Service: "php", State: "running", Labels: map[string]string{"com.supreme.sld.project": projID.ID}},
				{ID: "cid-shop-db", Name: "sld-shop-db", Service: "postgres", State: "running", Labels: map[string]string{"com.supreme.sld.project": projID.ID}},
			},
		},
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{wsDir}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+projID.ID+"/shell/suggestions?container=sld-shop-php", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("suggestions status = %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"seed-demo",
		"Seed demo data",
		"composer lint",
		"pnpm run build",
		"make deploy",
		"DB_DATABASE=testing",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("app suggestions missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "post-autoload-dump") {
		t.Errorf("composer lifecycle hook should be filtered out")
	}

	// Sidecar postgres container returns psql suggestions.
	pgReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+projID.ID+"/shell/suggestions?container=sld-shop-db", nil)
	pgReq.Host = "127.0.0.1:2025"
	pgReq.Header.Set("Authorization", "Bearer "+token)
	pgRec := httptest.NewRecorder()
	h.ServeHTTP(pgRec, pgReq)
	if pgRec.Code != http.StatusOK || !strings.Contains(pgRec.Body.String(), "psql -U") {
		t.Fatalf("postgres sidecar suggestions = %d: %s", pgRec.Code, pgRec.Body)
	}

	// Verify interactiveShellBootstrap uses per-UID /tmp paths and readable LS_COLORS (no ;42 green bg on ow/tw dirs).
	for _, want := range []string{"_sld_uid=", "ow=01;34", "tw=01;34"} {
		if !strings.Contains(interactiveShellBootstrap, want) {
			t.Errorf("interactiveShellBootstrap missing %q", want)
		}
	}
	if strings.Contains(interactiveShellBootstrap, ";42") {
		t.Errorf("interactiveShellBootstrap must not use unreadable green background (;42) in LS_COLORS")
	}
}

