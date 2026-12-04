package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestDumpsIngestListAndClear(t *testing.T) {
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	// Fetch dump key via authenticated dashboard API.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/dumps", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/dumps = %d: %s", rec.Code, rec.Body)
	}
	var listResp struct {
		Dumps   []dumpEntry `json:"dumps"`
		DumpKey string      `json:"dump_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || listResp.DumpKey == "" {
		t.Fatalf("unexpected dumps list response: %+v (%v)", listResp, err)
	}

	// Missing or invalid key on /api/dumps must be rejected with 401.
	badReq := httptest.NewRequest(http.MethodPost, "/api/dumps", strings.NewReader(`{"value":123}`))
	badReq.Host = "host.docker.internal:2025"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/dumps without key = %d, want 401", badRec.Code)
	}

	// Valid scoped key from container host.docker.internal succeeds.
	okReq := httptest.NewRequest(http.MethodPost, "/api/dumps", strings.NewReader(`{"project":"shop","label":"Order payload","color":"emerald","file":"app/Order.php","line":42,"value":{"id":99,"total":4500}}`))
	okReq.Host = "host.docker.internal:2025"
	okReq.Header.Set("X-SLD-Dump-Key", listResp.DumpKey)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/dumps = %d: %s", okRec.Code, okRec.Body)
	}

	// Plain text payload also wraps cleanly.
	txtReq := httptest.NewRequest(http.MethodPost, "/api/dumps?project=api&key="+listResp.DumpKey, strings.NewReader("hello debug"))
	txtReq.Host = "127.0.0.1:2025"
	txtRec := httptest.NewRecorder()
	h.ServeHTTP(txtRec, txtReq)
	if txtRec.Code != http.StatusCreated {
		t.Fatalf("POST plain dump = %d: %s", txtRec.Code, txtRec.Body)
	}

	// Filter by project.
	req = httptest.NewRequest(http.MethodGet, "/api/v2/dumps?project=shop", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Dumps) != 1 || listResp.Dumps[0].Label != "Order payload" || listResp.Dumps[0].Line != 42 {
		t.Fatalf("filtered dumps = %+v", listResp.Dumps)
	}

	// Clear all.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/dumps", nil)
	delReq.Host = "127.0.0.1:2025"
	delReq.Header.Set("Authorization", "Bearer "+token)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK || len(srv.dumps.list("")) != 0 {
		t.Fatalf("clear failed: %d (remaining=%d)", delRec.Code, len(srv.dumps.list("")))
	}

	// Arbitrary domain object containing "value" + extra fields must keep ALL fields.
	domReq := httptest.NewRequest(http.MethodPost, "/api/dumps?key="+listResp.DumpKey, strings.NewReader(`{"value":100,"currency":"USD","label":"Total"}`))
	domReq.Host = "[::1]:2025"
	domRec := httptest.NewRecorder()
	h.ServeHTTP(domRec, domReq)
	if domRec.Code != http.StatusCreated {
		t.Fatalf("domain object dump = %d: %s", domRec.Code, domRec.Body)
	}
	if !strings.Contains(domRec.Body.String(), `"currency":"USD"`) {
		t.Errorf("domain object lost fields on ingest: %s", domRec.Body)
	}

	// IPv6 host produces clean ingest_url port.
	v6Req := httptest.NewRequest(http.MethodGet, "/api/v2/dumps", nil)
	v6Req.Host = "[::1]:2025"
	v6Req.Header.Set("Authorization", "Bearer "+token)
	v6Rec := httptest.NewRecorder()
	h.ServeHTTP(v6Rec, v6Req)
	if !strings.Contains(v6Rec.Body.String(), `"ingest_url":"http://host.docker.internal:2025/api/dumps"`) {
		t.Errorf("IPv6 host produced malformed ingest_url: %s", v6Rec.Body)
	}
}

