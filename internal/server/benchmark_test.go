package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestXRayBenchmarkSSRFGuardAndStats(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
	})

	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		if n%5 == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("err"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	}))
	defer upstream.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Workspaces: []string{ws}})
	srv.xrayReplayURL = upstream.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. SSRF guard rejects external domains
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/benchmark", strings.NewReader(`{"host":"example.com","uri":"/","requests":10}`)))
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unknown host, got %d", badRec.Code)
	}

	// 2. Run 20 requests at concurrency 4
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/benchmark", strings.NewReader(`{"host":"shop.test","method":"GET","uri":"/","requests":20,"concurrency":4}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmark: %d %s", rec.Code, rec.Body.String())
	}
	var res BenchmarkResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.TotalRequests != 20 || res.Succeeded != 16 || res.Failed != 4 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if res.StatusCodes["200"] != 16 || res.StatusCodes["500"] != 4 {
		t.Fatalf("unexpected status codes: %+v", res.StatusCodes)
	}
	if res.RPS <= 0 || len(res.Histogram) == 0 {
		t.Fatalf("expected positive RPS and histogram, got %+v", res)
	}
}

