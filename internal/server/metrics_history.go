package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

const (
	metricsSampleInterval   = 15 * time.Second
	metricsHistoryCap       = 120 // 120 * 15s = 30 minutes
	maxLatenciesPerBucket   = 4096
	maxRetainedLatsPerPoint = 64 // bounded latency reservoir per sample for accurate window P95
)

// MetricsSample is one 15-second snapshot of container resource usage and
// router HTTP traffic / latency percentiles.
type MetricsSample struct {
	Time              time.Time `json:"time"`
	CPUPercent        float64   `json:"cpu_percent"`
	MemBytes          uint64    `json:"mem_bytes"`
	RunningContainers int       `json:"running_containers"`
	HTTPRequests      int       `json:"http_requests"`
	HTTPErrors        int       `json:"http_errors"`
	LatencyP50Ms      float64   `json:"latency_p50_ms"`
	LatencyP95Ms      float64   `json:"latency_p95_ms"`
}

// MetricsSummary aggregates the current 30-minute window.
type MetricsSummary struct {
	AvgCPUPercent  float64 `json:"avg_cpu_percent"`
	PeakCPUPercent float64 `json:"peak_cpu_percent"`
	PeakMemBytes   uint64  `json:"peak_mem_bytes"`
	TotalRequests  int     `json:"total_requests"`
	TotalErrors    int     `json:"total_errors"`
	ErrorRate      float64 `json:"error_rate"`
	P95Ms          float64 `json:"p95_ms"`
	LatestRunning  int     `json:"latest_running"`
}

// MetricsHistoryResponse is returned by GET /api/v2/metrics/history.
type MetricsHistoryResponse struct {
	IntervalSeconds int             `json:"interval_seconds"`
	Samples         []MetricsSample `json:"samples"`
	Summary         MetricsSummary  `json:"summary"`
}

type metricsEntry struct {
	sample MetricsSample
	lats   []float64 // downsampled latencies from this 15s bucket
}

type metricsHistory struct {
	mu           sync.Mutex
	entries      []metricsEntry
	bucketReqs   int
	bucketErrors int
	bucketLats   []float64
}

func newMetricsHistory() *metricsHistory {
	return &metricsHistory{
		entries: make([]metricsEntry, 0, metricsHistoryCap),
	}
}

// recordHTTP records one routed HTTP request's duration (ms) and status code.
func (m *metricsHistory) recordHTTP(latencyMs float64, status int) {
	if m == nil {
		return
	}
	if latencyMs < 0 || math.IsNaN(latencyMs) || math.IsInf(latencyMs, 0) {
		latencyMs = 0
	}
	m.mu.Lock()
	m.bucketReqs++
	if status >= 400 {
		m.bucketErrors++
	}
	if len(m.bucketLats) < maxLatenciesPerBucket {
		m.bucketLats = append(m.bucketLats, latencyMs)
	}
	m.mu.Unlock()
}

// recordSample flushes the current HTTP bucket and appends a new sample.
func (m *metricsHistory) recordSample(now time.Time, cpuPercent float64, memBytes uint64, running int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	reqs := m.bucketReqs
	errs := m.bucketErrors
	lats := m.bucketLats
	m.bucketReqs = 0
	m.bucketErrors = 0
	m.bucketLats = nil
	m.mu.Unlock()

	p50, p95 := percentiles(lats)
	entry := metricsEntry{
		sample: MetricsSample{
			Time:              now.UTC(),
			CPUPercent:        round1(cpuPercent),
			MemBytes:          memBytes,
			RunningContainers: running,
			HTTPRequests:      reqs,
			HTTPErrors:        errs,
			LatencyP50Ms:      round1(p50),
			LatencyP95Ms:      round1(p95),
		},
		lats: downsampleFloats(lats, maxRetainedLatsPerPoint),
	}

	m.mu.Lock()
	if len(m.entries) >= metricsHistoryCap {
		copy(m.entries, m.entries[1:])
		m.entries[len(m.entries)-1] = entry
	} else {
		m.entries = append(m.entries, entry)
	}
	m.mu.Unlock()
}

func downsampleFloats(vals []float64, limit int) []float64 {
	if len(vals) == 0 {
		return nil
	}
	if len(vals) <= limit {
		cp := make([]float64, len(vals))
		copy(cp, vals)
		return cp
	}
	// Uniform stride across sorted values preserves quantiles faithfully.
	sorted := make([]float64, len(vals))
	copy(sorted, vals)
	sort.Float64s(sorted)
	out := make([]float64, limit)
	for i := 0; i < limit; i++ {
		idx := i * (len(sorted) - 1) / (limit - 1)
		out[i] = sorted[idx]
	}
	return out
}

func (m *metricsHistory) snapshot() MetricsHistoryResponse {
	if m == nil {
		return MetricsHistoryResponse{IntervalSeconds: int(metricsSampleInterval.Seconds()), Samples: []MetricsSample{}}
	}
	m.mu.Lock()
	entries := make([]metricsEntry, len(m.entries))
	copy(entries, m.entries)
	m.mu.Unlock()

	out := make([]MetricsSample, 0, len(entries))
	var allLats []float64
	var sumCPU float64
	var summary MetricsSummary
	for _, e := range entries {
		s := e.sample
		out = append(out, s)
		if len(e.lats) > 0 {
			allLats = append(allLats, e.lats...)
		}
		sumCPU += s.CPUPercent
		if s.CPUPercent > summary.PeakCPUPercent {
			summary.PeakCPUPercent = s.CPUPercent
		}
		if s.MemBytes > summary.PeakMemBytes {
			summary.PeakMemBytes = s.MemBytes
		}
		summary.TotalRequests += s.HTTPRequests
		summary.TotalErrors += s.HTTPErrors
		summary.LatestRunning = s.RunningContainers
	}
	if len(allLats) > 0 {
		_, winP95 := percentiles(allLats)
		summary.P95Ms = round1(winP95)
	}
	if len(out) > 0 {
		summary.AvgCPUPercent = round1(sumCPU / float64(len(out)))
	}
	if summary.TotalRequests > 0 {
		summary.ErrorRate = round1(float64(summary.TotalErrors) * 100 / float64(summary.TotalRequests))
	}
	return MetricsHistoryResponse{
		IntervalSeconds: int(metricsSampleInterval.Seconds()),
		Samples:         out,
		Summary:         summary,
	}
}

func percentiles(vals []float64) (p50, p95 float64) {
	n := len(vals)
	if n == 0 {
		return 0, 0
	}
	sorted := make([]float64, n)
	copy(sorted, vals)
	sort.Float64s(sorted)
	at := func(pct float64) float64 {
		idx := int(math.Ceil(pct*float64(n))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return sorted[idx]
	}
	return at(0.50), at(0.95)
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func (s *Server) registerMetricsHistory(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/metrics/history", s.handleMetricsHistory)
}

func (s *Server) handleMetricsHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.metrics.snapshot())
}

// sampleMetricsOnce collects container CPU/RAM usage and flushes the current
// HTTP request latency bucket into the 30-minute ring buffer.
func (s *Server) sampleMetricsOnce(ctx context.Context, now time.Time) {
	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		// Still flush HTTP stats even if Docker is briefly unreachable.
		s.metrics.recordSample(now, 0, 0, 0)
		return
	}
	var runningIDs []string
	for _, c := range all {
		if c.State == "running" {
			runningIDs = append(runningIDs, c.ID)
		}
	}
	var totalCPU float64
	var totalMem uint64
	if reader, ok := s.opts.Engine.(docker.UsageReader); ok && len(runningIDs) > 0 {
		usage := s.usage.sample(ctx, reader, runningIDs)
		for _, id := range runningIDs {
			if u, exists := usage[id]; exists {
				totalCPU += u.CPUPercent
				totalMem += u.MemBytes
			}
		}
	}
	s.metrics.recordSample(now, totalCPU, totalMem, len(runningIDs))
	if snap := s.metrics.snapshot(); len(snap.Samples) > 0 {
		last := snap.Samples[len(snap.Samples)-1]
		if last.HTTPErrors >= 5 {
			s.pushAlert("warning", "http",
				fmt.Sprintf("HTTP error spike (%d errors in 15s)", last.HTTPErrors),
				fmt.Sprintf("%d of %d routed requests returned 4xx/5xx (P95 %.0fms).", last.HTTPErrors, last.HTTPRequests, last.LatencyP95Ms),
				"/xray", "http-error-spike")
		}
	}
}

// RunMetricsSampler records a resource + HTTP latency sample every 15 seconds.
func (s *Server) RunMetricsSampler(ctx context.Context) {
	// Take an initial sample shortly after boot so charts populate quickly.
	select {
	case <-time.After(2 * time.Second):
		s.sampleMetricsOnce(ctx, time.Now())
	case <-ctx.Done():
		return
	}
	t := time.NewTicker(metricsSampleInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.sampleMetricsOnce(ctx, now)
		}
	}
}

func parseLatencyMs(secondsStr string) float64 {
	sec, err := strconv.ParseFloat(secondsStr, 64)
	if err != nil || sec < 0 {
		return 0
	}
	return sec * 1000
}
