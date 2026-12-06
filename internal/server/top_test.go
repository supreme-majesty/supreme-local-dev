package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type topFakeEngine struct {
	fakeEngine
	top docker.ContainerTopResult
}

func (f *topFakeEngine) ContainerTop(ctx context.Context, containerID string) (docker.ContainerTopResult, error) {
	return f.top, nil
}

func TestContainerTopEndpoint(t *testing.T) {
	ws := t.TempDir()
	projDir := filepath.Join(ws, "shop")
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
	})
	env := hostenv.Host(t.TempDir())
	id, err := env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	eng := &topFakeEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{
					ID:     "cid-web",
					Name:   "sld-shop-web",
					State:  "running",
					Labels: map[string]string{docker.LabelProject: id.ID},
				},
			},
		},
		top: docker.ContainerTopResult{
			Titles:    []string{"USER", "PID", "%CPU", "%MEM", "COMMAND"},
			Processes: [][]string{{"www-data", "42", "1.2", "0.8", "php-fpm: pool www"}},
		},
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{ws}})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+id.ID+"/containers/sld-shop-web/top", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("top status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Supported bool       `json:"supported"`
		Count     int        `json:"count"`
		Titles    []string   `json:"titles"`
		Processes [][]string `json:"processes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Supported || out.Count != 1 || out.Processes[0][4] != "php-fpm: pool www" {
		t.Fatalf("unexpected top response: %+v", out)
	}

	// Unknown container in project returns 404
	req404 := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+id.ID+"/containers/other-box/top", nil)
	req404.Host = "127.0.0.1:2025"
	req404.Header.Set("Authorization", "Bearer "+token)
	rec404 := httptest.NewRecorder()
	handler.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown container, got %d", rec404.Code)
	}
}

