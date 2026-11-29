package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type routerFakeEngine struct {
	fakeEngine
	mu           sync.Mutex
	created      []*reconcile.DesiredContainer
	failPortSpec string
}

func (e *routerFakeEngine) ListAllContainers(context.Context) ([]*reconcile.ActualContainer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*reconcile.ActualContainer(nil), e.containers...), nil
}

func (e *routerFakeEngine) CreateContainer(_ context.Context, d *reconcile.DesiredContainer) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := *d
	cp.Ports = append([]string(nil), d.Ports...)
	e.created = append(e.created, &cp)
	id := "id-" + d.Name
	e.containers = append(e.containers, &reconcile.ActualContainer{
		ID:         id,
		Name:       d.Name,
		Image:      d.Image,
		ConfigHash: d.ConfigHash,
		State:      "created",
		Labels:     d.Labels,
	})
	return id, nil
}

func (e *routerFakeEngine) StartContainer(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failPortSpec != "" && len(e.created) > 0 {
		last := e.created[len(e.created)-1]
		for _, p := range last.Ports {
			if strings.Contains(p, e.failPortSpec) {
				return errors.New("address already in use: " + p)
			}
		}
	}
	for _, c := range e.containers {
		if c.ID == id {
			c.State = "running"
		}
	}
	return nil
}

func (e *routerFakeEngine) RemoveContainer(_ context.Context, id string, _ bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.containers[:0]
	for _, c := range e.containers {
		if c.ID != id {
			out = append(out, c)
		}
	}
	e.containers = out
	return nil
}

func TestRouterPortsAPI(t *testing.T) {
	t.Setenv("SLD_HTTP_PORT", "8888")
	t.Setenv("SLD_HTTPS_PORT", "8443")

	dataDir := t.TempDir()
	ws := t.TempDir()
	eng := &routerFakeEngine{}
	auth, token := newAuth(t)
	srv := New(Options{
		Engine:     eng,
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

	// Reject invalid or duplicate ports.
	for _, bad := range []string{
		`{"http_port":0,"https_port":443}`,
		`{"http_port":80,"https_port":70000}`,
		`{"http_port":8080,"https_port":8080}`,
	} {
		if rec := call("POST", "/api/v2/system/router/ports", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", bad, rec.Code)
		}
	}

	// Valid switch to 80 / 443 succeeds and overrides env ports.
	rec := call("POST", "/api/v2/system/router/ports", `{"http_port":80,"https_port":443,"restart_running":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST switch to 80/443 = %d: %s", rec.Code, rec.Body)
	}
	var jv JobView
	if err := json.Unmarshal(rec.Body.Bytes(), &jv); err != nil {
		t.Fatal(err)
	}
	job, ok := srv.jobs.Get(jv.ID)
	if !ok {
		t.Fatalf("job %s not found", jv.ID)
	}
	waitDone(t, job)
	doneView, _ := job.Snapshot(0)
	if doneView.Status != JobSucceeded {
		t.Fatalf("switch job failed: %s\n%s", doneView.Error, doneView.Output)
	}
	if srv.opts.Env.HTTPPort() != 80 || srv.opts.Env.HTTPSPort() != 443 {
		t.Fatalf("ports after switch = %d/%d, want 80/443", srv.opts.Env.HTTPPort(), srv.opts.Env.HTTPSPort())
	}

	// Verify router container got 127.0.0.1:80:80 and 127.0.0.1:443:443.
	if len(eng.created) == 0 || eng.created[0].Name != orchestrate.RouterContainer {
		t.Fatalf("expected router container creation, got %+v", eng.created)
	}
	gotPorts := strings.Join(eng.created[0].Ports, ",")
	if !strings.Contains(gotPorts, "127.0.0.1:80:80") || !strings.Contains(gotPorts, "127.0.0.1:443:443") {
		t.Errorf("router ports = %q, want 80 and 443", gotPorts)
	}

	// Verify /api/v2/system reflects the new ports.
	sysRec := call("GET", "/api/v2/system", "")
	if !strings.Contains(sysRec.Body.String(), `"http_port":80`) || !strings.Contains(sysRec.Body.String(), `"https_port":443`) {
		t.Errorf("/api/v2/system = %s", sysRec.Body)
	}

	// Failed bind on busy port rolls back router.json to 80 / 443 and restores router.
	eng.failPortSpec = ":9999:80"
	rec = call("POST", "/api/v2/system/router/ports", `{"http_port":9999,"https_port":9443,"restart_running":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST busy port = %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &jv); err != nil {
		t.Fatal(err)
	}
	failedJob, ok := srv.jobs.Get(jv.ID)
	if !ok {
		t.Fatalf("job %s not found", jv.ID)
	}
	waitDone(t, failedJob)
	failedView, _ := failedJob.Snapshot(0)
	if failedView.Status != JobFailed || !strings.Contains(failedView.Error, "restored 80/443") {
		t.Fatalf("expected rollback error, got status=%s err=%q", failedView.Status, failedView.Error)
	}
	if srv.opts.Env.HTTPPort() != 80 || srv.opts.Env.HTTPSPort() != 443 {
		t.Errorf("rollback failed; ports = %d/%d, want 80/443", srv.opts.Env.HTTPPort(), srv.opts.Env.HTTPSPort())
	}
}

