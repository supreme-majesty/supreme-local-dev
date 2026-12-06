package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestLogSources(t *testing.T) {
	engine := &fakeEngine{containers: []*reconcile.ActualContainer{
		{ID: "p1", Name: "shop-app-1", State: "running", Labels: map[string]string{docker.LabelProject: "shop-1234", docker.LabelProjectPath: "/ws/shop", composeServiceLabel: "app"}},
		{ID: "r1", Name: orchestrate.RouterContainer, State: "running", Labels: map[string]string{}},
		{ID: "s1", Name: "sld-share-shop", State: "running", Labels: map[string]string{shareLabel: "shop"}},
		{ID: "x1", Name: "unrelated", State: "running", Labels: map[string]string{}},
	}}
	srv := New(Options{Engine: engine, Env: hostenv.Host(t.TempDir()), Workspaces: []string{t.TempDir()}})
	list, err := srv.logSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []LogSource{
		{Container: orchestrate.RouterContainer, Label: "Router (Traefik)", Group: "SLD", State: "running"},
		{Container: "shop-app-1", Label: "app", Group: "shop", State: "running"},
		{Container: "sld-share-shop", Label: "shop tunnel", Group: "Shares", State: "running"},
	}
	if len(list) != len(want) {
		t.Fatalf("sources = %+v", list)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("source %d = %+v, want %+v", i, list[i], want[i])
		}
	}

	// Containers outside the list cannot be read.
	rec := httptest.NewRecorder()
	srv.handleLogStream(rec, httptest.NewRequest("GET", "/api/v2/logs/stream?container=unrelated", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unlisted container: %d", rec.Code)
	}
}

func TestLogSearchFiltersLevelRegexAndScope(t *testing.T) {
	// Verify inferLogLevel and invalid regex handling directly.
	if got := inferLogLevel(`{"level":"error","msg":"db timeout"}`); got != "error" {
		t.Fatalf("expected error level, got %q", got)
	}
	if got := inferLogLevel(`WARNING: slow query`); got != "warning" {
		t.Fatalf("expected warning level, got %q", got)
	}
	if got := inferLogLevel(`INFO server ready`); got != "info" {
		t.Fatalf("expected info level, got %q", got)
	}

	engine := &fakeEngine{containers: []*reconcile.ActualContainer{
		{ID: "p1", Name: "shop-app-1", State: "running", Labels: map[string]string{docker.LabelProject: "shop-1234", docker.LabelProjectPath: "/ws/shop", composeServiceLabel: "app"}},
	}}
	srv := New(Options{Engine: engine, Env: hostenv.Host(t.TempDir()), Workspaces: []string{t.TempDir()}})

	badRec := httptest.NewRecorder()
	srv.handleLogSearch(badRec, httptest.NewRequest(http.MethodGet, "/api/v2/logs/search?q=[invalid&regex=1", nil))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid regex, got %d", badRec.Code)
	}

	okRec := httptest.NewRecorder()
	srv.handleLogSearch(okRec, httptest.NewRequest(http.MethodGet, "/api/v2/logs/search?q=timeout&level=error&scope=projects", nil))
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid search, got %d: %s", okRec.Code, okRec.Body.String())
	}
}

type logsSearchFakeEngine struct {
	fakeEngine
	byContainer map[string]string
}

func (f *logsSearchFakeEngine) ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.byContainer[containerID])), nil
}

func TestLogSearchMatchesANSIWrappedJSONAndSorts(t *testing.T) {
	eng := &logsSearchFakeEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "p1", Name: "shop-api-1", State: "running", Labels: map[string]string{docker.LabelProject: "shop", docker.LabelProjectPath: "/ws/shop", composeServiceLabel: "api"}},
			},
		},
		byContainer: map[string]string{
			"shop-api-1": "2026-12-06T10:00:01Z \x1b[32m{\"level\":\"info\",\"msg\":\"boot ok\"}\x1b[0m\n" +
				"2026-12-06T10:00:05Z \x1b[31m{\"level\":\"error\",\"msg\":\"redis connection timeout\"}\x1b[0m\n",
		},
	}
	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir()), Workspaces: []string{t.TempDir()}})

	rec := httptest.NewRecorder()
	srv.handleLogSearch(rec, httptest.NewRequest(http.MethodGet, "/api/v2/logs/search?q=redis.*timeout&regex=1&level=error", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Total   int              `json:"total"`
		Matches []LogSearchMatch `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 1 || out.Matches[0].Level != "error" || strings.Contains(out.Matches[0].Message, "\x1b[") {
		t.Fatalf("unexpected matches (expected 1 ANSI-stripped error): %+v", out)
	}
}
