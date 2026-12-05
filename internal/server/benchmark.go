package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBenchmarkRequests    = 500
	maxBenchmarkConcurrency = 20
)

type BenchmarkRequest struct {
	Host        string            `json:"host"`
	Scheme      string            `json:"scheme"`
	Method      string            `json:"method"`
	URI         string            `json:"uri"`
	ContentType string            `json:"content_type"`
	Body        string            `json:"body"`
	Headers     map[string]string `json:"headers"`
	Requests    int               `json:"requests"`
	Concurrency int               `json:"concurrency"`
}

type LatencyBucket struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type BenchmarkResult struct {
	Host            string          `json:"host"`
	Method          string          `json:"method"`
	URI             string          `json:"uri"`
	TotalRequests   int             `json:"total_requests"`
	Concurrency     int             `json:"concurrency"`
	Succeeded       int             `json:"succeeded"`
	Failed          int             `json:"failed"`
	TransportErrors int             `json:"transport_errors"`
	DurationMs      float64         `json:"duration_ms"`
	RPS             float64         `json:"rps"`
	MinMs           float64         `json:"min_ms"`
	AvgMs           float64         `json:"avg_ms"`
	P50Ms           float64         `json:"p50_ms"`
	P95Ms           float64         `json:"p95_ms"`
	P99Ms           float64         `json:"p99_ms"`
	MaxMs           float64         `json:"max_ms"`
	BytesTotal      int64           `json:"bytes_total"`
	StatusCodes     map[string]int  `json:"status_codes"`
	Histogram       []LatencyBucket `json:"histogram"`
	SampleError     string          `json:"sample_error,omitempty"`
}

func (s *Server) handleXRayBenchmark(w http.ResponseWriter, r *http.Request) {
	var req BenchmarkRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	host := hostOnly(req.Host)
	if host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	if !s.isKnownSLDDomain(host) {
		writeError(w, http.StatusForbidden, "benchmark is restricted to known SLD project domains")
		return
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !allowedReplayMethods[method] {
		writeError(w, http.StatusBadRequest, "unsupported HTTP method: "+method)
		return
	}
	uri := strings.TrimSpace(req.URI)
	if uri == "" {
		uri = "/"
	}
	if !strings.HasPrefix(uri, "/") || strings.HasPrefix(uri, "//") {
		writeError(w, http.StatusBadRequest, "uri must be a relative path starting with /")
		return
	}
	scheme := strings.ToLower(strings.TrimSpace(req.Scheme))
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		writeError(w, http.StatusBadRequest, "scheme must be http or https")
		return
	}
	totalReqs := req.Requests
	if totalReqs <= 0 {
		totalReqs = 50
	}
	if totalReqs > maxBenchmarkRequests {
		totalReqs = maxBenchmarkRequests
	}
	conc := req.Concurrency
	if conc <= 0 {
		conc = 5
	}
	if conc > maxBenchmarkConcurrency {
		conc = maxBenchmarkConcurrency
	}
	if conc > totalReqs {
		conc = totalReqs
	}

	// Sanitize custom headers once.
	cleanHeaders := map[string]string{}
	for k, v := range req.Headers {
		key := strings.TrimSpace(k)
		if key == "" || blockedReplayHeaders[strings.ToLower(key)] {
			continue
		}
		cleanHeaders[key] = sanitizeHeaderValue(v)
	}
	ct := sanitizeHeaderValue(req.ContentType)

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	tr := &http.Transport{
		MaxIdleConns:        conc * 2,
		MaxIdleConnsPerHost: conc * 2,
		IdleConnTimeout:     30 * time.Second,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	bases := s.replayRouterBases()
	buildReq := func(base string) (*http.Request, error) {
		var bodyReader io.Reader
		if req.Body != "" && method != http.MethodGet && method != http.MethodHead {
			bodyReader = strings.NewReader(req.Body)
		}
		outReq, err := http.NewRequestWithContext(ctx, method, base+uri, bodyReader)
		if err != nil {
			return nil, err
		}
		outReq.Host = host
		outReq.Header.Set("User-Agent", "SLD-XRay-Benchmark/1.0")
		if ct != "" {
			outReq.Header.Set("Content-Type", ct)
		}
		if scheme == "https" {
			outReq.Header.Set("X-Forwarded-Proto", "https")
			outReq.Header.Set("X-Forwarded-Port", "443")
			outReq.Header.Set("X-Forwarded-Ssl", "on")
			outReq.Header.Set("Front-End-Https", "on")
		}
		for k, v := range cleanHeaders {
			outReq.Header.Set(k, v)
		}
		return outReq, nil
	}

	type singleResult struct {
		latencyMs float64
		status    int
		bytes     int64
		err       string
	}

	// Probe router base with the first request so we select a working target.
	// Capture runStart from the winning probe so failed fallback bases do not skew RPS.
	var runStart time.Time
	var activeBase string
	results := make([]singleResult, 0, totalReqs)
	var firstErr error
	for _, base := range bases {
		outReq, err := buildReq(base)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		t0 := time.Now()
		resp, err := client.Do(outReq)
		latMs := float64(time.Since(t0).Microseconds()) / 1000.0
		if err != nil {
			firstErr = err
			continue
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		runStart = t0
		activeBase = base
		results = append(results, singleResult{latencyMs: latMs, status: resp.StatusCode, bytes: n})
		break
	}
	if activeBase == "" {
		msg := "could not reach SLD router"
		if firstErr != nil {
			msg += ": " + firstErr.Error()
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}

	remaining := totalReqs - 1
	if remaining > 0 {
		jobs := make(chan struct{}, remaining)
		for i := 0; i < remaining; i++ {
			jobs <- struct{}{}
		}
		close(jobs)

		var mu sync.Mutex
		var wg sync.WaitGroup
		for wIdx := 0; wIdx < conc; wIdx++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range jobs {
					if ctx.Err() != nil {
						return
					}
					outReq, err := buildReq(activeBase)
					if err != nil {
						mu.Lock()
						results = append(results, singleResult{err: err.Error()})
						mu.Unlock()
						continue
					}
					t0 := time.Now()
					resp, err := client.Do(outReq)
					latMs := float64(time.Since(t0).Microseconds()) / 1000.0
					if err != nil {
						mu.Lock()
						results = append(results, singleResult{latencyMs: latMs, err: err.Error()})
						mu.Unlock()
						continue
					}
					n, _ := io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					mu.Lock()
					results = append(results, singleResult{latencyMs: latMs, status: resp.StatusCode, bytes: n})
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}

	totalDurMs := float64(time.Since(runStart).Microseconds()) / 1000.0
	if totalDurMs < 0.1 {
		totalDurMs = 0.1
	}

	res := BenchmarkResult{
		Host:          host,
		Method:        method,
		URI:           uri,
		TotalRequests: len(results),
		Concurrency:   conc,
		DurationMs:    round1(totalDurMs),
		RPS:           round1(float64(len(results)) / (totalDurMs / 1000.0)),
		StatusCodes:   map[string]int{},
	}
	lats := make([]float64, 0, len(results))
	var sumLat float64
	for _, r := range results {
		res.BytesTotal += r.bytes
		if r.err != "" {
			res.TransportErrors++
			res.Failed++
			if res.SampleError == "" {
				res.SampleError = r.err
			}
			continue
		}
		lats = append(lats, r.latencyMs)
		sumLat += r.latencyMs
		codeKey := strconv.Itoa(r.status)
		res.StatusCodes[codeKey]++
		if r.status >= 400 {
			res.Failed++
		} else {
			res.Succeeded++
		}
	}
	if len(lats) > 0 {
		sort.Float64s(lats)
		at := func(pct float64) float64 {
			idx := int(math.Ceil(pct*float64(len(lats)))) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(lats) {
				idx = len(lats) - 1
			}
			return lats[idx]
		}
		res.MinMs = round1(lats[0])
		res.MaxMs = round1(lats[len(lats)-1])
		res.AvgMs = round1(sumLat / float64(len(lats)))
		res.P50Ms = round1(at(0.50))
		res.P95Ms = round1(at(0.95))
		res.P99Ms = round1(at(0.99))
		res.Histogram = buildLatencyHistogram(lats)
	} else {
		res.Histogram = []LatencyBucket{}
	}
	writeJSON(w, http.StatusOK, res)
}

func buildLatencyHistogram(sorted []float64) []LatencyBucket {
	if len(sorted) == 0 {
		return []LatencyBucket{}
	}
	minV, maxV := sorted[0], sorted[len(sorted)-1]
	if maxV-minV < 1.0 {
		return []LatencyBucket{{Label: fmt.Sprintf("%.1f ms", minV), Count: len(sorted)}}
	}
	const numBuckets = 8
	step := (maxV - minV) / numBuckets
	buckets := make([]LatencyBucket, numBuckets)
	for i := 0; i < numBuckets; i++ {
		lo := minV + float64(i)*step
		hi := lo + step
		buckets[i].Label = fmt.Sprintf("%.0f–%.0fms", lo, hi)
	}
	for _, v := range sorted {
		idx := int((v - minV) / step)
		if idx >= numBuckets {
			idx = numBuckets - 1
		}
		if idx < 0 {
			idx = 0
		}
		buckets[idx].Count++
	}
	return buckets
}

