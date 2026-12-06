package server

// Built-in OpenTelemetry (OTel) Local Trace Collector: lightweight OTLP/HTTP
// JSON (+ gzip) trace receiver on /api/otel/v1/traces (and /v1/traces) with
// ring-buffer trace assembly, span hierarchy, DB/N+1 span inspection, and a
// waterfall API for X-Ray -> Traces and the MCP server.

import (
	"compress/gzip"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxOtelTraces   = 150
	maxOtelBodySize = 4 << 20 // 4 MiB per OTLP batch
	otelKeyFile     = "otel-key"
)

// OtelSpanEvent records one event (e.g. exception) inside a span.
type OtelSpanEvent struct {
	Name       string            `json:"name"`
	TimeMs     float64           `json:"time_ms"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// OtelSpan is a normalized OpenTelemetry span stored in memory.
type OtelSpan struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	Service      string            `json:"service"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	StartNano    int64             `json:"start_nano"`
	EndNano      int64             `json:"end_nano"`
	DurationMs   float64           `json:"duration_ms"`
	Status       string            `json:"status"` // ok | error | unset
	StatusMsg    string            `json:"status_message,omitempty"`
	DBSystem     string            `json:"db_system,omitempty"`
	DBStatement  string            `json:"db_statement,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	Events       []OtelSpanEvent   `json:"events,omitempty"`
}

// OtelTrace aggregates all spans sharing a trace_id.
type OtelTrace struct {
	TraceID    string     `json:"trace_id"`
	RootName   string     `json:"root_name"`
	RootSvc    string     `json:"root_service"`
	Services   []string   `json:"services"`
	StartedAt  time.Time  `json:"started_at"`
	StartNano  int64      `json:"start_nano"`
	DurationMs float64    `json:"duration_ms"`
	SpanCount  int        `json:"span_count"`
	ErrorCount int        `json:"error_count"`
	SQLCount   int        `json:"sql_count"`
	Spans      []OtelSpan `json:"spans"`
	updatedAt  time.Time
}

type otelStore struct {
	mu     sync.Mutex
	order  []string              // chronological trace IDs (oldest first)
	traces map[string]*OtelTrace // trace_id -> trace
	key    string
}

func newOtelStore() *otelStore {
	return &otelStore{
		traces: map[string]*OtelTrace{},
	}
}

func (osStore *otelStore) ingestSpans(spans []OtelSpan) int {
	if len(spans) == 0 {
		return 0
	}
	osStore.mu.Lock()
	defer osStore.mu.Unlock()

	now := time.Now().UTC()
	accepted := 0
	for _, sp := range spans {
		if sp.TraceID == "" || sp.SpanID == "" {
			continue
		}
		accepted++
		tr, exists := osStore.traces[sp.TraceID]
		if !exists {
			tr = &OtelTrace{
				TraceID: sp.TraceID,
			}
			osStore.traces[sp.TraceID] = tr
			osStore.order = append(osStore.order, sp.TraceID)
		}
		// Deduplicate span IDs if resent.
		replaced := false
		for i := range tr.Spans {
			if tr.Spans[i].SpanID == sp.SpanID {
				tr.Spans[i] = sp
				replaced = true
				break
			}
		}
		if !replaced {
			tr.Spans = append(tr.Spans, sp)
		}
		tr.updatedAt = now
		recomputeTraceSummary(tr)
	}

	// Evict oldest traces beyond capacity.
	for len(osStore.order) > maxOtelTraces {
		victim := osStore.order[0]
		osStore.order = osStore.order[1:]
		delete(osStore.traces, victim)
	}
	return accepted
}

func recomputeTraceSummary(tr *OtelTrace) {
	if len(tr.Spans) == 0 {
		return
	}
	sort.Slice(tr.Spans, func(i, j int) bool {
		if tr.Spans[i].StartNano != tr.Spans[j].StartNano {
			return tr.Spans[i].StartNano < tr.Spans[j].StartNano
		}
		return tr.Spans[i].EndNano < tr.Spans[j].EndNano
	})

	minStart := tr.Spans[0].StartNano
	maxEnd := tr.Spans[0].EndNano
	svcSeen := map[string]bool{}
	var svcs []string
	errCount := 0
	sqlCount := 0

	root := tr.Spans[0]
	foundRoot := false
	for _, sp := range tr.Spans {
		if sp.StartNano > 0 && (minStart == 0 || sp.StartNano < minStart) {
			minStart = sp.StartNano
		}
		if sp.EndNano > maxEnd {
			maxEnd = sp.EndNano
		}
		if sp.Service != "" && !svcSeen[sp.Service] {
			svcSeen[sp.Service] = true
			svcs = append(svcs, sp.Service)
		}
		if sp.Status == "error" {
			errCount++
		}
		if sp.DBStatement != "" {
			sqlCount++
		}
		if !foundRoot && sp.ParentSpanID == "" {
			root = sp
			foundRoot = true
		}
	}
	tr.RootName = root.Name
	tr.RootSvc = root.Service
	tr.Services = svcs
	tr.StartNano = minStart
	if minStart > 0 {
		tr.StartedAt = time.Unix(0, minStart).UTC()
	} else {
		tr.StartedAt = tr.updatedAt
	}
	if maxEnd >= minStart {
		tr.DurationMs = float64(maxEnd-minStart) / 1e6
	}
	tr.SpanCount = len(tr.Spans)
	tr.ErrorCount = errCount
	tr.SQLCount = sqlCount
}

func (osStore *otelStore) list(serviceFilter string, limit int) map[string]any {
	if limit <= 0 || limit > maxOtelTraces {
		limit = 50
	}
	serviceFilter = strings.ToLower(strings.TrimSpace(serviceFilter))

	osStore.mu.Lock()
	defer osStore.mu.Unlock()

	out := make([]OtelTrace, 0, limit)
	servicesSet := map[string]bool{}
	totalSpans := 0

	for i := len(osStore.order) - 1; i >= 0; i-- {
		tr := osStore.traces[osStore.order[i]]
		if tr == nil {
			continue
		}
		for _, svc := range tr.Services {
			servicesSet[svc] = true
		}
		totalSpans += tr.SpanCount
		if serviceFilter != "" {
			matched := false
			for _, svc := range tr.Services {
				if strings.EqualFold(svc, serviceFilter) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if len(out) < limit {
			cp := *tr
			cp.Spans = append([]OtelSpan(nil), tr.Spans...)
			out = append(out, cp)
		}
	}

	services := make([]string, 0, len(servicesSet))
	for s := range servicesSet {
		services = append(services, s)
	}
	sort.Strings(services)

	return map[string]any{
		"traces":       out,
		"services":     services,
		"total_traces": len(osStore.order),
		"total_spans":  totalSpans,
	}
}

func (osStore *otelStore) dbSpansForService(serviceHint string) []OtelSpan {
	osStore.mu.Lock()
	defer osStore.mu.Unlock()
	hint := strings.ToLower(strings.TrimSpace(serviceHint))
	var out []OtelSpan
	for i := len(osStore.order) - 1; i >= 0; i-- {
		tr := osStore.traces[osStore.order[i]]
		if tr == nil {
			continue
		}
		for _, sp := range tr.Spans {
			if sp.DBStatement == "" {
				continue
			}
			if hint != "" && !strings.Contains(strings.ToLower(sp.Service), hint) {
				continue
			}
			out = append(out, sp)
		}
	}
	return out
}

func (osStore *otelStore) clear() {
	osStore.mu.Lock()
	osStore.order = nil
	osStore.traces = map[string]*OtelTrace{}
	osStore.mu.Unlock()
}

func (s *Server) ensureOtelKey() string {
	s.otel.mu.Lock()
	if s.otel.key != "" {
		k := s.otel.key
		s.otel.mu.Unlock()
		return k
	}
	s.otel.mu.Unlock()

	if s.opts.Env != nil {
		p := filepath.Join(s.opts.Env.DataDir(), otelKeyFile)
		if raw, err := os.ReadFile(p); err == nil {
			if k := strings.TrimSpace(string(raw)); k != "" {
				s.otel.mu.Lock()
				s.otel.key = k
				s.otel.mu.Unlock()
				return k
			}
		}
		k, err := randomString(18)
		if err != nil {
			k = fmt.Sprintf("sld-otel-%d", time.Now().UnixNano())
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte(k+"\n"), 0o600)
		s.otel.mu.Lock()
		s.otel.key = k
		s.otel.mu.Unlock()
		return k
	}
	return "sld-otel-dev"
}

func (s *Server) registerOtel(mux *http.ServeMux) {
	// Scoped-key OTLP/HTTP JSON trace ingest endpoints for local app containers.
	mux.HandleFunc("POST /api/otel/v1/traces", s.handleOtelIngest)
	mux.HandleFunc("POST /v1/traces", s.handleOtelIngest)

	// Dashboard trace inspector API (behind normal admin auth).
	mux.HandleFunc("GET /api/v2/otel/traces", s.handleListOtelTraces)
	mux.HandleFunc("DELETE /api/v2/otel/traces", s.handleClearOtelTraces)
	mux.HandleFunc("POST /api/v2/otel/sample", s.handleSampleOtelTrace)
}

// --- OTLP/HTTP JSON decoding ---

type otlpAnyValue struct {
	StringValue *string        `json:"stringValue,omitempty"`
	IntValue    any            `json:"intValue,omitempty"`
	DoubleValue *float64       `json:"doubleValue,omitempty"`
	BoolValue   *bool          `json:"boolValue,omitempty"`
	ArrayValue  *otlpArrayVal  `json:"arrayValue,omitempty"`
}

type otlpArrayVal struct {
	Values []otlpAnyValue `json:"values"`
}

type otlpKV struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

func otlpValString(v otlpAnyValue) string {
	if v.StringValue != nil {
		return *v.StringValue
	}
	if v.BoolValue != nil {
		return strconv.FormatBool(*v.BoolValue)
	}
	if v.DoubleValue != nil {
		return strconv.FormatFloat(*v.DoubleValue, 'f', -1, 64)
	}
	if v.IntValue != nil {
		return fmt.Sprintf("%v", v.IntValue)
	}
	if v.ArrayValue != nil {
		parts := make([]string, 0, len(v.ArrayValue.Values))
		for _, item := range v.ArrayValue.Values {
			parts = append(parts, otlpValString(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return ""
}

func parseUnixNano(v any) int64 {
	switch x := v.(type) {
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	case float64:
		return int64(x)
	case int64:
		return x
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func parseOtelKind(v any) string {
	switch x := v.(type) {
	case string:
		x = strings.TrimPrefix(strings.ToUpper(x), "SPAN_KIND_")
		return strings.ToLower(x)
	case float64:
		switch int(x) {
		case 1:
			return "internal"
		case 2:
			return "server"
		case 3:
			return "client"
		case 4:
			return "producer"
		case 5:
			return "consumer"
		}
	}
	return "internal"
}

func parseOtelStatus(v any) string {
	switch x := v.(type) {
	case string:
		u := strings.ToUpper(x)
		if strings.Contains(u, "ERROR") {
			return "error"
		}
		if strings.Contains(u, "OK") {
			return "ok"
		}
	case float64:
		switch int(x) {
		case 1:
			return "ok"
		case 2:
			return "error"
		}
	}
	return "unset"
}

func decodeOTLPTracesJSON(raw []byte) ([]OtelSpan, error) {
	var payload struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []otlpKV `json:"attributes"`
			} `json:"resource"`
			ScopeSpans []struct {
				Spans []otlpRawSpan `json:"spans"`
			} `json:"scopeSpans"`
			InstrumentationLibrarySpans []struct {
				Spans []otlpRawSpan `json:"spans"`
			} `json:"instrumentationLibrarySpans"`
		} `json:"resourceSpans"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	var out []OtelSpan
	for _, rs := range payload.ResourceSpans {
		svc := "unknown-service"
		resAttrs := map[string]string{}
		for _, kv := range rs.Resource.Attributes {
			val := otlpValString(kv.Value)
			resAttrs[kv.Key] = val
			if kv.Key == "service.name" && val != "" {
				svc = val
			}
		}
		collect := func(rawSpans []otlpRawSpan) {
			for _, sp := range rawSpans {
				attrs := map[string]string{}
				for k, v := range resAttrs {
					if k != "service.name" {
						attrs[k] = v
					}
				}
				var dbSys, dbStmt string
				for _, kv := range sp.Attributes {
					val := otlpValString(kv.Value)
					attrs[kv.Key] = val
					if kv.Key == "db.system" {
						dbSys = val
					}
					if kv.Key == "db.statement" || kv.Key == "db.query.text" {
						dbStmt = val
					}
				}
				startNano := parseUnixNano(sp.StartTimeUnixNano)
				endNano := parseUnixNano(sp.EndTimeUnixNano)
				durMs := 0.0
				if endNano >= startNano && startNano > 0 {
					durMs = float64(endNano-startNano) / 1e6
				}
				var evts []OtelSpanEvent
				for _, ev := range sp.Events {
					eAttrs := map[string]string{}
					for _, kv := range ev.Attributes {
						eAttrs[kv.Key] = otlpValString(kv.Value)
					}
					evTime := parseUnixNano(ev.TimeUnixNano)
					relMs := 0.0
					if evTime >= startNano && startNano > 0 {
						relMs = float64(evTime-startNano) / 1e6
					}
					evts = append(evts, OtelSpanEvent{
						Name:       ev.Name,
						TimeMs:     relMs,
						Attributes: eAttrs,
					})
				}
				out = append(out, OtelSpan{
					TraceID:      strings.TrimSpace(sp.TraceID),
					SpanID:       strings.TrimSpace(sp.SpanID),
					ParentSpanID: strings.TrimSpace(sp.ParentSpanID),
					Service:      svc,
					Name:         sp.Name,
					Kind:         parseOtelKind(sp.Kind),
					StartNano:    startNano,
					EndNano:      endNano,
					DurationMs:   durMs,
					Status:       parseOtelStatus(sp.Status.Code),
					StatusMsg:    sp.Status.Message,
					DBSystem:     dbSys,
					DBStatement:  dbStmt,
					Attributes:   attrs,
					Events:       evts,
				})
			}
		}
		for _, ss := range rs.ScopeSpans {
			collect(ss.Spans)
		}
		for _, ils := range rs.InstrumentationLibrarySpans {
			collect(ils.Spans)
		}
	}
	return out, nil
}

type otlpRawSpan struct {
	TraceID           string   `json:"traceId"`
	SpanID            string   `json:"spanId"`
	ParentSpanID      string   `json:"parentSpanId"`
	Name              string   `json:"name"`
	Kind              any      `json:"kind"`
	StartTimeUnixNano any      `json:"startTimeUnixNano"`
	EndTimeUnixNano   any      `json:"endTimeUnixNano"`
	Attributes        []otlpKV `json:"attributes"`
	Events            []struct {
		Name         string   `json:"name"`
		TimeUnixNano any      `json:"timeUnixNano"`
		Attributes   []otlpKV `json:"attributes"`
	} `json:"events"`
	Status struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
}

func (s *Server) handleOtelIngest(w http.ResponseWriter, r *http.Request) {
	// Authorize via scoped X-SLD-Otel-Key header/?key= or standard admin Bearer token.
	authorized := false
	expected := s.ensureOtelKey()
	got := strings.TrimSpace(r.Header.Get("X-SLD-Otel-Key"))
	if got == "" {
		got = strings.TrimSpace(r.URL.Query().Get("key"))
	}
	if got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1 {
		authorized = true
	}
	if !authorized && s.opts.Auth != nil {
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			if s.opts.Auth.checkToken(strings.TrimSpace(bearer)) {
				authorized = true
			}
		}
	}
	if !authorized {
		writeError(w, http.StatusUnauthorized, "missing or invalid X-SLD-Otel-Key")
		return
	}

	var reader io.Reader = io.LimitReader(r.Body, maxOtelBodySize+1)
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid gzip body")
			return
		}
		defer gz.Close()
		reader = io.LimitReader(gz, maxOtelBodySize+1)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(raw) > maxOtelBodySize {
		writeError(w, http.StatusRequestEntityTooLarge, "OTLP batch exceeds 4 MB limit")
		return
	}
	spans, err := decodeOTLPTracesJSON(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid OTLP JSON payload (protobuf binary not enabled; configure OTLP/HTTP JSON): "+err.Error())
		return
	}
	n := s.otel.ingestSpans(spans)
	writeJSON(w, http.StatusOK, map[string]any{"partialSuccess": map[string]any{}, "accepted_spans": n})
}

func (s *Server) handleListOtelTraces(w http.ResponseWriter, r *http.Request) {
	port := "2025"
	if _, p, err := net.SplitHostPort(r.Host); err == nil && p != "" {
		port = p
	}
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= maxOtelTraces {
		limit = n
	}
	data := s.otel.list(r.URL.Query().Get("service"), limit)
	data["otel_key"] = s.ensureOtelKey()
	data["ingest_url"] = fmt.Sprintf("http://host.docker.internal:%s/api/otel/v1/traces", port)
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handleClearOtelTraces(w http.ResponseWriter, r *http.Request) {
	s.otel.clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSampleOtelTrace(w http.ResponseWriter, r *http.Request) {
	base := time.Now().Add(-180 * time.Millisecond).UnixNano()
	ms := func(v int64) int64 { return base + v*1_000_000 }
	traceID := fmt.Sprintf("slddemo%025x", time.Now().UnixNano()%1_000_000_000_000)

	spans := []OtelSpan{
		{
			TraceID: traceID, SpanID: "1000000000000001",
			Service: "nextjs-web", Name: "GET /checkout", Kind: "server",
			StartNano: ms(0), EndNano: ms(165), DurationMs: 165, Status: "ok",
			Attributes: map[string]string{"http.method": "GET", "http.route": "/checkout", "http.status_code": "200"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000002", ParentSpanID: "1000000000000001",
			Service: "laravel-api", Name: "POST /api/v1/cart/price", Kind: "server",
			StartNano: ms(12), EndNano: ms(142), DurationMs: 130, Status: "ok",
			Attributes: map[string]string{"http.method": "POST", "http.target": "/api/v1/cart/price"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000003", ParentSpanID: "1000000000000002",
			Service: "laravel-api", Name: "REDIS GET cart:session:42", Kind: "client",
			StartNano: ms(16), EndNano: ms(22), DurationMs: 6, Status: "ok",
			DBSystem: "redis", Attributes: map[string]string{"db.system": "redis"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000004", ParentSpanID: "1000000000000002",
			Service: "laravel-api", Name: "SELECT orders", Kind: "client",
			StartNano: ms(25), EndNano: ms(44), DurationMs: 19, Status: "ok",
			DBSystem: "mysql", DBStatement: "SELECT * FROM orders WHERE user_id = 42 LIMIT 10",
			Attributes: map[string]string{"db.system": "mysql", "db.statement": "SELECT * FROM orders WHERE user_id = 42 LIMIT 10"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000005", ParentSpanID: "1000000000000002",
			Service: "laravel-api", Name: "SELECT order_items #1", Kind: "client",
			StartNano: ms(46), EndNano: ms(72), DurationMs: 26, Status: "ok",
			DBSystem: "mysql", DBStatement: "SELECT * FROM order_items WHERE order_id = 101",
			Attributes: map[string]string{"db.system": "mysql", "db.statement": "SELECT * FROM order_items WHERE order_id = 101"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000006", ParentSpanID: "1000000000000002",
			Service: "laravel-api", Name: "SELECT order_items #2", Kind: "client",
			StartNano: ms(74), EndNano: ms(98), DurationMs: 24, Status: "ok",
			DBSystem: "mysql", DBStatement: "SELECT * FROM order_items WHERE order_id = 102",
			Attributes: map[string]string{"db.system": "mysql", "db.statement": "SELECT * FROM order_items WHERE order_id = 102"},
		},
		{
			TraceID: traceID, SpanID: "1000000000000007", ParentSpanID: "1000000000000002",
			Service: "billing-worker", Name: "HTTP POST mock.sld.localhost/stripe/v1/charges", Kind: "client",
			StartNano: ms(101), EndNano: ms(138), DurationMs: 37, Status: "error", StatusMsg: "503 Service Unavailable (Chaos rule)",
			Attributes: map[string]string{"http.status_code": "503", "peer.service": "mock.sld"},
			Events: []OtelSpanEvent{
				{Name: "exception", TimeMs: 36, Attributes: map[string]string{"exception.type": "HttpException", "exception.message": "Upstream returned 503"}},
			},
		},
	}
	s.otel.ingestSpans(spans)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "trace_id": traceID})
}

