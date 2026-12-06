package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOtelIngestJSONAndGzipAndList(t *testing.T) {
	srv, _, _ := newTestServer(t)
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := srv.opts.Auth.Middleware(mux)

	key := srv.ensureOtelKey()
	otlpBody := `{
  "resourceSpans": [{
    "resource": {
      "attributes": [
        {"key": "service.name", "value": {"stringValue": "checkout-api"}}
      ]
    },
    "scopeSpans": [{
      "spans": [
        {
          "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
          "spanId": "00f067aa0ba902b7",
          "name": "GET /orders",
          "kind": 2,
          "startTimeUnixNano": "1733500000000000000",
          "endTimeUnixNano": "1733500000120000000",
          "status": {"code": 1},
          "attributes": [{"key": "http.method", "value": {"stringValue": "GET"}}]
        },
        {
          "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
          "spanId": "11f067aa0ba902b8",
          "parentSpanId": "00f067aa0ba902b7",
          "name": "SELECT users",
          "kind": 3,
          "startTimeUnixNano": "1733500000010000000",
          "endTimeUnixNano": "1733500000055000000",
          "attributes": [
            {"key": "db.system", "value": {"stringValue": "postgres"}},
            {"key": "db.statement", "value": {"stringValue": "SELECT * FROM users WHERE id = 5"}}
          ]
        }
      ]
    }]
  }]
}`

	// 1. Missing key must return 401 via Auth middleware + publicPath + handleOtelIngest.
	reqBad := httptest.NewRequest(http.MethodPost, "/api/otel/v1/traces", strings.NewReader(otlpBody))
	reqBad.Host = "127.0.0.1:2025"
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without X-SLD-Otel-Key, got %d body=%s", recBad.Code, recBad.Body.String())
	}

	// 2. Valid gzipped OTLP ingest succeeds.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte(otlpBody))
	_ = gw.Close()

	reqOK := httptest.NewRequest(http.MethodPost, "/api/otel/v1/traces", &gzBuf)
	reqOK.Host = "127.0.0.1:2025"
	reqOK.Header.Set("Content-Encoding", "gzip")
	reqOK.Header.Set("X-SLD-Otel-Key", key)
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("ingest status=%d body=%s", recOK.Code, recOK.Body.String())
	}

	// 3. List traces returns parsed trace with root, duration, and SQL span count.
	recList := httptest.NewRecorder()
	mux.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/v2/otel/traces?service=checkout-api", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", recList.Code, recList.Body.String())
	}
	var listResp struct {
		Traces []OtelTrace `json:"traces"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Traces) != 1 {
		t.Fatalf("expected 1 trace, got %+v", listResp.Traces)
	}
	tr := listResp.Traces[0]
	if tr.RootName != "GET /orders" || tr.SpanCount != 2 || tr.SQLCount != 1 || tr.DurationMs < 119 {
		t.Fatalf("unexpected trace summary: %+v", tr)
	}
}

