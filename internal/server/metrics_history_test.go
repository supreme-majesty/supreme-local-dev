package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type fakeMetricsEngine struct {
	fakeEngine
	usages map[string]docker.Usage
}

func (e *fakeMetricsEngine) ContainerUsage(_ context.Context, id string) (docker.Usage, error) {
	return e.usages[id], nil
}

func TestMetricsHistoryRingBufferAndAPI(t *testing.T) {
	eng := &fakeMetricsEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "c1", Name: "app-1", State: "running"},
				{ID: "c2", Name: "db-1", State: "running"},
				{ID: "c3", Name: "stopped-1", State: "exited"},
			},
		},
		usages: map[string]docker.Usage{
			"c1": {CPUPercent: 12.4, MemBytes: 200 << 20},
			"c2": {CPUPercent: 3.1, MemBytes: 300 << 20},
		},
	}

	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir())})
	mux := http.NewServeMux()
	srv.Register(mux)

	// Feed HTTP requests into the bucket before sampling.
	for _, ms := range []float64{10, 20, 30, 40, 50, 60, 70, 80, 90, 250} {
		srv.metrics.recordHTTP(ms, 200)
	}
	srv.metrics.recordHTTP(420, 500)

	t0 := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	srv.sampleMetricsOnce(context.Background(), t0)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/metrics/history", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics history: %d %s", rec.Code, rec.Body.String())
	}
	var resp MetricsHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Samples) != 1 {
		t.Fatalf("expected 1 sample, got %d", len(resp.Samples))
	}
	s0 := resp.Samples[0]
	if s0.RunningContainers != 2 {
		t.Fatalf("expected 2 running containers, got %d", s0.RunningContainers)
	}
	if s0.CPUPercent != 15.5 {
		t.Fatalf("expected 15.5%% CPU, got %v", s0.CPUPercent)
	}
	if s0.MemBytes != 500<<20 {
		t.Fatalf("expected 500 MiB mem, got %d", s0.MemBytes)
	}
	if s0.HTTPRequests != 11 || s0.HTTPErrors != 1 {
		t.Fatalf("expected 11 reqs / 1 error, got %d / %d", s0.HTTPRequests, s0.HTTPErrors)
	}
	if s0.LatencyP50Ms != 60 || s0.LatencyP95Ms != 420 {
		t.Fatalf("unexpected percentiles p50=%v p95=%v", s0.LatencyP50Ms, s0.LatencyP95Ms)
	}

	// Second bucket with 30 fast 15ms requests: true window P95 across all 41 requests
	// should drop below the 420ms single outlier (unlike naive max-of-bucket-P95).
	for i := 0; i < 30; i++ {
		srv.metrics.recordHTTP(15, 200)
	}
	srv.sampleMetricsOnce(context.Background(), t0.Add(15*time.Second))
	snap2 := srv.metrics.snapshot()
	if snap2.Summary.P95Ms >= 420 {
		t.Fatalf("expected true window P95 < 420ms, got %v", snap2.Summary.P95Ms)
	}

	// Verify ring buffer cap at 120 samples.
	for i := 0; i < metricsHistoryCap+25; i++ {
		srv.metrics.recordSample(t0.Add(time.Duration(i+1)*15*time.Second), 5.0, 100<<20, 1)
	}
	snap := srv.metrics.snapshot()
	if len(snap.Samples) != metricsHistoryCap {
		t.Fatalf("expected ring buffer capped at %d, got %d", metricsHistoryCap, len(snap.Samples))
	}
}

