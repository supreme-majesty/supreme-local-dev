package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestTopologyBuildsCrossProjectAndOtelEdges(t *testing.T) {
	srv, ws, fe := newTestServer(t)

	// Project 1: web frontend calling api.test via .env
	webDir := filepath.Join(ws, "storefront")
	_ = os.MkdirAll(filepath.Join(webDir, ".sld"), 0o755)
	_ = os.WriteFile(filepath.Join(webDir, ".sld", "config.yaml"), []byte("version: 2\nname: storefront\napps:\n  web:\n    runtime: static\n    domain: storefront.test\n"), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, ".env"), []byte("API_BASE_URL=https://billing.test/v1\nOTHER_URL=https://my-billing.test/v1\nREDIS_HOST=sld-redis-1\n"), 0o600)

	// Project 2: billing API with dedicated MySQL DB
	apiDir := filepath.Join(ws, "billing")
	_ = os.MkdirAll(filepath.Join(apiDir, ".sld"), 0o755)
	_ = os.WriteFile(filepath.Join(apiDir, ".sld", "config.yaml"), []byte("version: 2\nname: billing\napps:\n  api:\n    runtime: php\n    version: \"8.3\"\n    domain: billing.test\nservices:\n  database:\n    type: mysql\n"), 0o644)

	idWeb, _ := srv.opts.Env.ProjectIdentity(webDir)
	idAPI, _ := srv.opts.Env.ProjectIdentity(apiDir)

	fe.containers = []*reconcile.ActualContainer{
		{ID: "rtr", Name: "sld-router", Image: "traefik:v3", State: "running"},
		{ID: "rds", Name: "sld-redis-1", Image: "redis:7-alpine", State: "running"},
		{ID: "c1", Name: "sld-" + idWeb.ID + "-web", Service: "web", State: "running", Labels: map[string]string{docker.LabelProject: idWeb.ID, docker.LabelApp: "web"}},
		{ID: "c2", Name: "sld-" + idAPI.ID + "-db", Service: "db", Image: "mysql:8.0", State: "running", Labels: map[string]string{docker.LabelProject: idAPI.ID}},
	}

	// Inject an OTel trace linking storefront -> billing.
	srv.otel.ingestSpans([]OtelSpan{
		{TraceID: "t1", SpanID: "s1", Service: "storefront", Name: "GET /checkout", Status: "ok"},
		{TraceID: "t1", SpanID: "s2", ParentSpanID: "s1", Service: "billing", Name: "POST /charge", Status: "ok"},
	})

	mux := http.NewServeMux()
	srv.Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/topology", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("topology status=%d body=%s", rec.Code, rec.Body.String())
	}
	var topo topologyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &topo); err != nil {
		t.Fatal(err)
	}
	if topo.Summary.Projects < 2 || topo.Summary.OtelEdges < 1 {
		t.Fatalf("unexpected topology summary: %+v", topo.Summary)
	}

	kinds := map[string]int{}
	for _, e := range topo.Edges {
		kinds[e.Kind]++
	}
	for _, want := range []string{"http", "db", "cache", "service", "otel"} {
		if kinds[want] == 0 {
			t.Errorf("expected at least 1 %q edge in topology, got kinds=%v\nnodes=%+v\nedges=%+v", want, kinds, topo.Nodes, topo.Edges)
		}
	}
}

