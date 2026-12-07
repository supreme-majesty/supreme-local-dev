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
	if !strings.Contains(v6Rec.Body.String(), `"ray_url":"http://host.docker.internal:2025/api/ray"`) {
		t.Errorf("expected ray_url in list response: %s", v6Rec.Body)
	}
}

func TestRayProtocolIngestColorLabelAndPauseLocks(t *testing.T) {
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	// 1. Ingest a native Spatie Ray envelope from loopback (no admin token required).
	rayBody := `{
		"uuid": "ray-uuid-1",
		"payloads": [
			{
				"type": "log",
				"content": {"values": [{"order_id": 77, "status": "paid"}]},
				"origin": {"file": "/app/app/Http/Controllers/OrderController.php", "line_number": 58, "hostname": "shop"}
			},
			{
				"type": "color",
				"content": {"color": "orange"},
				"origin": {"file": "/app/app/Http/Controllers/OrderController.php", "line_number": 58}
			},
			{
				"type": "label",
				"content": {"label": "Checkout"},
				"origin": {"file": "/app/app/Http/Controllers/OrderController.php", "line_number": 58}
			}
		],
		"meta": {"project_name": "shop"}
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/ray", strings.NewReader(rayBody))
	req.Host = "127.0.0.1:2025"
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ray = %d: %s", rec.Code, rec.Body)
	}

	// Verify orange normalized to amber and label applied via UUID.
	list := srv.dumps.list("shop")
	if len(list) != 1 {
		t.Fatalf("expected 1 ray dump, got %d", len(list))
	}
	if list[0].Color != "amber" || list[0].Label != "Checkout" || list[0].Line != 58 {
		t.Fatalf("unexpected ray dump metadata: %+v", list[0])
	}

	// 2. Create a ray()->pause() execution lock.
	lockBody := `{
		"uuid": "ray-uuid-2",
		"payloads": [
			{
				"type": "create_lock",
				"content": {"name": "lock-abc-123"},
				"origin": {"file": "/app/routes/web.php", "line_number": 19}
			}
		]
	}`
	lReq := httptest.NewRequest(http.MethodPost, "/api/ray", strings.NewReader(lockBody))
	lReq.Host = "host.docker.internal:2025"
	lReq.RemoteAddr = "172.18.0.5:41000"
	lRec := httptest.NewRecorder()
	h.ServeHTTP(lRec, lReq)
	if lRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ray lock = %d: %s", lRec.Code, lRec.Body)
	}

	// Poll lock while active.
	pollReq := httptest.NewRequest(http.MethodGet, "/api/ray/locks/lock-abc-123", nil)
	pollReq.Host = "host.docker.internal:2025"
	pollReq.RemoteAddr = "172.18.0.5:41001"
	pollRec := httptest.NewRecorder()
	h.ServeHTTP(pollRec, pollReq)
	if pollRec.Code != http.StatusOK || !strings.Contains(pollRec.Body.String(), `"active":true`) {
		t.Fatalf("GET /api/ray/locks/lock-abc-123 = %d: %s", pollRec.Code, pollRec.Body)
	}

	// Release lock with stop_execution=true via authenticated dashboard endpoint.
	relReq := httptest.NewRequest(http.MethodPost, "/api/v2/dumps/locks/lock-abc-123/release", strings.NewReader(`{"stop_execution":true}`))
	relReq.Host = "127.0.0.1:2025"
	relReq.Header.Set("Authorization", "Bearer "+token)
	relRec := httptest.NewRecorder()
	h.ServeHTTP(relRec, relReq)
	if relRec.Code != http.StatusOK {
		t.Fatalf("POST release lock = %d: %s", relRec.Code, relRec.Body)
	}

	// Poll again: active=false, stop_execution=true.
	pollReq2 := httptest.NewRequest(http.MethodGet, "/api/ray/locks/lock-abc-123", nil)
	pollReq2.Host = "host.docker.internal:2025"
	pollReq2.RemoteAddr = "172.18.0.5:41002"
	pollRec2 := httptest.NewRecorder()
	h.ServeHTTP(pollRec2, pollReq2)
	if !strings.Contains(pollRec2.Body.String(), `"active":false`) || !strings.Contains(pollRec2.Body.String(), `"stop_execution":true`) {
		t.Fatalf("released lock poll unexpected: %s", pollRec2.Body)
	}

	// Reject untrusted public IP without dump key.
	extReq := httptest.NewRequest(http.MethodPost, "/api/ray", strings.NewReader(rayBody))
	extReq.Host = "127.0.0.1:2025"
	extReq.RemoteAddr = "203.0.113.50:9999"
	extRec := httptest.NewRecorder()
	h.ServeHTTP(extRec, extReq)
	if extRec.Code != http.StatusUnauthorized {
		t.Fatalf("untrusted remote IP should get 401, got %d", extRec.Code)
	}

	// Official spatie/laravel-ray root path (POST /) & lock poll (GET /locks/{hash}) work drop-in.
	rootRayReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"uuid":"ray-root-1","payloads":[{"type":"create_lock","content":{"name":"root-lock-1"},"origin":{"file":"/app/routes/web.php","line_number":10}}]}`))
	rootRayReq.Host = "host.docker.internal:2025"
	rootRayReq.RemoteAddr = "172.18.0.6:50000"
	rootRayRec := httptest.NewRecorder()
	h.ServeHTTP(rootRayRec, rootRayReq)
	if rootRayRec.Code != http.StatusCreated {
		t.Fatalf("POST / drop-in Ray = %d: %s", rootRayRec.Code, rootRayRec.Body)
	}
	rootPollReq := httptest.NewRequest(http.MethodGet, "/locks/root-lock-1", nil)
	rootPollReq.Host = "host.docker.internal:2025"
	rootPollReq.RemoteAddr = "172.18.0.6:50001"
	rootPollRec := httptest.NewRecorder()
	h.ServeHTTP(rootPollRec, rootPollReq)
	if rootPollRec.Code != http.StatusOK || !strings.Contains(rootPollRec.Body.String(), `"active":true`) {
		t.Fatalf("GET /locks/root-lock-1 = %d: %s", rootPollRec.Code, rootPollRec.Body)
	}
}

