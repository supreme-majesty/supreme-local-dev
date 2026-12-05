package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestWorkspaceProfilesCRUDAndCapture(t *testing.T) {
	eng := &fakeEngine{
		containers: []*reconcile.ActualContainer{
			{ID: "c1", Name: "sld-p1-web", State: "running", Labels: map[string]string{docker.LabelProject: "proj-api"}},
			{ID: "c2", Name: "sld-plugin-redis", State: "running", Labels: map[string]string{pluginLabel: "redis"}},
		},
	}
	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir())})
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Capture currently running stack into a profile
	capRec := httptest.NewRecorder()
	mux.ServeHTTP(capRec, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", strings.NewReader(`{"name":"E-Commerce","capture_running":true,"stop_others":true}`)))
	if capRec.Code != http.StatusOK {
		t.Fatalf("capture profile: %d %s", capRec.Code, capRec.Body.String())
	}
	var created WorkspaceProfile
	if err := json.Unmarshal(capRec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created: %v %+v", err, created)
	}
	if len(created.Projects) != 1 || created.Projects[0] != "proj-api" {
		t.Fatalf("expected captured project proj-api, got %+v", created.Projects)
	}
	if len(created.Plugins) != 1 || created.Plugins[0] != "redis" {
		t.Fatalf("expected captured plugin redis, got %+v", created.Plugins)
	}

	// 2. Reject forged unknown ID
	forgedRec := httptest.NewRecorder()
	mux.ServeHTTP(forgedRec, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", strings.NewReader(`{"id":"does-not-exist","name":"Bad","projects":["proj-api"]}`)))
	if forgedRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown profile id, got %d", forgedRec.Code)
	}

	// 2b. Reject duplicate profile name (case-insensitive)
	dupRec := httptest.NewRecorder()
	mux.ServeHTTP(dupRec, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", strings.NewReader(`{"name":"e-commerce","projects":["proj-api"]}`)))
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate profile name, got %d %s", dupRec.Code, dupRec.Body.String())
	}

	// 3. Reject unknown plugin
	badPlug := httptest.NewRecorder()
	mux.ServeHTTP(badPlug, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", strings.NewReader(`{"name":"BadPlugin","plugins":["notaplugin"]}`)))
	if badPlug.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown plugin, got %d", badPlug.Code)
	}

	// 4. List profiles
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v2/profiles", nil))
	var listResp struct {
		Profiles []WorkspaceProfile `json:"profiles"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Profiles) != 1 || listResp.Profiles[0].Name != "E-Commerce" {
		t.Fatalf("unexpected list: %+v", listResp)
	}

	// 5. Delete profile
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v2/profiles/"+created.ID, nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete profile: %d %s", delRec.Code, delRec.Body.String())
	}
}

