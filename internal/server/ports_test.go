package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

type fakePortEngine struct {
	fakeEngine
	ports []docker.PublishedPort
}

func (e *fakePortEngine) PublishedPorts(context.Context) ([]docker.PublishedPort, error) {
	return e.ports, nil
}

func TestSystemPortsAPI(t *testing.T) {
	eng := &fakePortEngine{
		ports: []docker.PublishedPort{
			{HostIP: "127.0.0.1", HostPort: 80, ContainerPort: 80, Protocol: "tcp", Container: "sld-router", Service: "router", SLDManaged: true},
			{HostIP: "127.0.0.1", HostPort: 2025, ContainerPort: 2025, Protocol: "tcp", Container: "sld-app-1", Service: "app", SLDManaged: true},
		},
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/system/ports", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/system/ports = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Supported bool                   `json:"supported"`
		Ports     []docker.PublishedPort `json:"ports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Supported || len(got.Ports) != 2 || got.Ports[0].HostPort != 80 {
		t.Fatalf("unexpected ports response: %+v", got)
	}
}

