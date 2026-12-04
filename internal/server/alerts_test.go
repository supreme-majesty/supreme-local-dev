package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type fakeAlertEngine struct {
	fakeEngine
	inspected map[string]types.ContainerJSON
}

func (e *fakeAlertEngine) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	return e.inspected[id], nil
}

func TestAlertsDedupReadClearAndHealthWatcher(t *testing.T) {
	eng := &fakeAlertEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "c1", Name: "sld-p1-app", State: "exited", Labels: map[string]string{docker.LabelProject: "p1"}},
			},
		},
		inspected: map[string]types.ContainerJSON{
			"c1": {
				ContainerJSONBase: &types.ContainerJSONBase{
					State: &types.ContainerState{OOMKilled: true, ExitCode: 137},
				},
			},
		},
	}

	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir())})
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Health watcher emits OOMKilled alert once and deduplicates repeat scans.
	srv.checkHealthAlertsOnce(context.Background())
	srv.checkHealthAlertsOnce(context.Background())

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/alerts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list alerts: %d", rec.Code)
	}
	var resp struct {
		Alerts []Alert `json:"alerts"`
		Unread int     `json:"unread"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Alerts) != 1 || resp.Unread != 1 || resp.Alerts[0].Severity != "error" {
		t.Fatalf("unexpected alerts: %+v", resp)
	}

	// 2. Mark all read
	readRec := httptest.NewRecorder()
	mux.ServeHTTP(readRec, httptest.NewRequest(http.MethodPost, "/api/v2/alerts/read", strings.NewReader(`{}`)))
	var resp2 struct {
		Unread int `json:"unread"`
	}
	_ = json.Unmarshal(readRec.Body.Bytes(), &resp2)
	if resp2.Unread != 0 {
		t.Fatalf("expected 0 unread after markRead, got %d", resp2.Unread)
	}

	// 3. Clear alerts
	clrRec := httptest.NewRecorder()
	mux.ServeHTTP(clrRec, httptest.NewRequest(http.MethodDelete, "/api/v2/alerts", nil))
	var resp3 struct {
		Alerts []Alert `json:"alerts"`
	}
	_ = json.Unmarshal(clrRec.Body.Bytes(), &resp3)
	if len(resp3.Alerts) != 0 {
		t.Fatalf("expected 0 alerts after clear, got %d", len(resp3.Alerts))
	}
}

