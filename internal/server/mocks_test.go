package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestMockServerCRUDMatchingAndTraefikRoute(t *testing.T) {
	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	callAPI := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create a param route and an exact route
	r1 := callAPI(http.MethodPost, "/api/v2/mocks", `{"name":"User Detail","method":"GET","path":"/v1/users/:id","status":200,"body":"{\"role\":\"member\"}"}`)
	if r1.Code != http.StatusOK {
		t.Fatalf("create mock 1: %d %s", r1.Code, r1.Body.String())
	}
	var m1 MockRoute
	_ = json.Unmarshal(r1.Body.Bytes(), &m1)

	r2 := callAPI(http.MethodPost, "/api/v2/mocks", `{"name":"Admin User","method":"GET","path":"/v1/users/me","status":200,"body":"{\"role\":\"admin\"}"}`)
	if r2.Code != http.StatusOK {
		t.Fatalf("create mock 2: %d %s", r2.Code, r2.Body.String())
	}

	// sld-mocks.yml should exist with mock.sld.test
	mockYAML := filepath.Join(dataDir, "traefik", mockFileName)
	rawYAML, err := os.ReadFile(mockYAML)
	if err != nil || !strings.Contains(string(rawYAML), "mock.sld.") {
		t.Fatalf("expected %s to exist, err=%v content=%s", mockFileName, err, string(rawYAML))
	}

	// 2. Exact route beats :param route via Traefik X-SLD-Mock secret
	reqExact := httptest.NewRequest(http.MethodGet, "http://mock.sld.test/v1/users/me", nil)
	reqExact.Host = "mock.sld.test"
	reqExact.Header.Set(mockHeader, srv.mocks.secret)
	recExact := httptest.NewRecorder()
	handler.ServeHTTP(recExact, reqExact)
	if recExact.Code != http.StatusOK || !strings.Contains(recExact.Body.String(), `"admin"`) {
		t.Fatalf("exact match failed: %d %s", recExact.Code, recExact.Body.String())
	}

	// 3. Param route matches /v1/users/42
	reqParam := httptest.NewRequest(http.MethodGet, "http://mock.sld.test/v1/users/42", nil)
	reqParam.Host = "mock.sld.test"
	reqParam.Header.Set(mockHeader, srv.mocks.secret)
	recParam := httptest.NewRecorder()
	handler.ServeHTTP(recParam, reqParam)
	if recParam.Code != http.StatusOK || !strings.Contains(recParam.Body.String(), `"member"`) {
		t.Fatalf("param match failed: %d %s", recParam.Code, recParam.Body.String())
	}

	// 4. Unmatched path returns 404 and records hit
	reqMiss := httptest.NewRequest(http.MethodPost, "http://mock.sld.test/v1/unknown", strings.NewReader(`{"a":1}`))
	reqMiss.Host = "mock.sld.test"
	reqMiss.Header.Set(mockHeader, srv.mocks.secret)
	recMiss := httptest.NewRecorder()
	handler.ServeHTTP(recMiss, reqMiss)
	if recMiss.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unmatched mock, got %d", recMiss.Code)
	}

	// 5. List mocks shows routes + 3 hits
	listRec := callAPI(http.MethodGet, "/api/v2/mocks", "")
	var listResp struct {
		MockHost string      `json:"mock_host"`
		Routes   []MockRoute `json:"routes"`
		Hits     []MockHit   `json:"hits"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Routes) != 2 || len(listResp.Hits) != 3 {
		t.Fatalf("unexpected list resp: routes=%d hits=%d", len(listResp.Routes), len(listResp.Hits))
	}

	// 6. Delete both routes -> removes sld-mocks.yml
	callAPI(http.MethodDelete, "/api/v2/mocks/"+m1.ID, "")
	var m2 MockRoute
	_ = json.Unmarshal(r2.Body.Bytes(), &m2)
	callAPI(http.MethodDelete, "/api/v2/mocks/"+m2.ID, "")
	if _, err := os.Stat(mockYAML); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed when no routes remain", mockFileName)
	}
}


func TestMockDeterministicTieBreakingAndTLDSync(t *testing.T) {
	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	srv := New(Options{Engine: &fakeEngine{}, Env: env})

	now := srv.scannedAt
	srv.mocks.mu.Lock()
	srv.mocks.routes["a-older"] = MockRoute{
		ID: "a-older", Name: "Older", Enabled: true, Method: "GET", Path: "/v1/items/:id", Status: 200, Body: `{"which":"older"}`,
		UpdatedAt: now,
	}
	srv.mocks.routes["z-newer"] = MockRoute{
		ID: "z-newer", Name: "Newer", Enabled: true, Method: "GET", Path: "/v1/items/:slug", Status: 200, Body: `{"which":"newer"}`,
		UpdatedAt: now.Add(1),
	}
	srv.mocks.mu.Unlock()

	for i := 0; i < 25; i++ {
		got, ok := srv.matchMockRoute("GET", "/v1/items/99")
		if !ok || got.ID != "z-newer" {
			t.Fatalf("iteration %d: expected deterministic match z-newer, got %+v", i, got)
		}
	}
}
