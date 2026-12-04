package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestIdleProjects(t *testing.T) {
	a := newActivityTracker()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	app := sleepCandidate{ID: "p1", Name: "app", Domains: []string{"app.test"}}
	api := sleepCandidate{ID: "p2", Name: "api", Domains: []string{"api.test", "admin.api.test"}}
	idle := 30 * time.Minute

	// Not watching router traffic: never idle, however long it has been.
	if got := a.idleProjects([]sleepCandidate{app}, idle, t0.Add(10*time.Hour)); len(got) != 0 {
		t.Fatalf("must not sleep anything without traffic watching: %v", got)
	}

	a = newActivityTracker()
	a.setWatching(true, t0)
	a.idleProjects([]sleepCandidate{app, api}, idle, t0) // first seen running at t0
	a.touch("ADMIN.api.test:443", t0.Add(20*time.Minute))

	got := a.idleProjects([]sleepCandidate{app, api}, idle, t0.Add(31*time.Minute))
	if len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("only app should be idle at +31m (api had a request at +20m): %v", got)
	}
	got = a.idleProjects([]sleepCandidate{app, api}, idle, t0.Add(51*time.Minute))
	if len(got) != 2 {
		t.Fatalf("both idle at +51m: %v", got)
	}

	// Watching restarted (router recreated): the idle clock restarts too.
	a.setWatching(false, time.Time{})
	a.setWatching(true, t0.Add(50*time.Minute))
	if got := a.idleProjects([]sleepCandidate{app}, idle, t0.Add(60*time.Minute)); len(got) != 0 {
		t.Fatalf("idle clock must restart with watching: %v", got)
	}
}

func TestIdleProjectsRunningSinceResets(t *testing.T) {
	a := newActivityTracker()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a.setWatching(true, t0)
	app := sleepCandidate{ID: "p1", Domains: []string{"app.test"}}
	a.idleProjects([]sleepCandidate{app}, time.Hour, t0)
	a.slept["p1"] = t0

	// Stopped, then started again much later: the clock starts at the new start.
	a.idleProjects(nil, time.Hour, t0.Add(2*time.Hour))
	if got := a.idleProjects([]sleepCandidate{app}, time.Hour, t0.Add(3*time.Hour)); len(got) != 0 {
		t.Fatalf("freshly restarted project must not be idle: %v", got)
	}
	if !a.sleptAt("p1").IsZero() {
		t.Error("a running project must no longer be marked as slept")
	}
	if got := a.idleProjects([]sleepCandidate{app}, time.Hour, t0.Add(4*time.Hour)); len(got) != 1 {
		t.Fatalf("idle an hour after restart: %v", got)
	}
}

func TestAutoSleepSettingValidation(t *testing.T) {
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir())})
	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.handlePutSettings(rec, httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(body)))
		return rec
	}
	for _, bad := range []string{`{"auto_sleep_minutes":2}`, `{"auto_sleep_minutes":-1}`, `{"auto_sleep_minutes":100000}`} {
		if rec := put(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: code %d, want 400", bad, rec.Code)
		}
	}
	rec := put(`{"auto_sleep_minutes":30}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auto_sleep_minutes":30`) {
		t.Fatalf("set 30: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"traffic_watch":false`) {
		t.Errorf("settings should report traffic_watch: %s", rec.Body)
	}
	if got := srv.settings.Get().AutoSleepMinutes; got != 30 {
		t.Errorf("saved minutes = %d", got)
	}
	if rec := put(`{"auto_sleep_minutes":0}`); rec.Code != http.StatusOK || srv.settings.Get().AutoSleepMinutes != 0 {
		t.Errorf("turning auto-sleep off failed: %d", rec.Code)
	}
}

func TestBulkActionValidation(t *testing.T) {
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Workspaces: []string{t.TempDir()}})
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.handleBulkAction(rec, httptest.NewRequest(http.MethodPost, "/api/v2/projects/bulk", strings.NewReader(body)))
		return rec
	}
	cases := map[string]int{
		`{"ids":["x"],"action":"destroy"}`: http.StatusBadRequest, // destructive actions are not bulk
		`{"ids":[],"action":"stop"}`:       http.StatusBadRequest,
		`{"ids":[""],"action":"stop"}`:     http.StatusBadRequest,
		`{"ids":["nope"],"action":"stop"}`: http.StatusNotFound,
		`not json`:                         http.StatusBadRequest,
	}
	for body, want := range cases {
		if rec := post(body); rec.Code != want {
			t.Errorf("%s: code %d, want %d (%s)", body, rec.Code, want, rec.Body)
		}
	}
}
