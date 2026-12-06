package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPInitializeListAndToolsCall(t *testing.T) {
	srv, ws, _ := newTestServer(t)
	projDir := filepath.Join(ws, "billing")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: billing\napps:\n  web:\n    runtime: static\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	srv.Register(mux)

	callRPC := func(method string, params any) (int, mcpRPCResponse) {
		t.Helper()
		pRaw, _ := json.Marshal(params)
		body, _ := json.Marshal(mcpRPCRequest{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`1`),
			Method:  method,
			Params:  pRaw,
		})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader(body)))
		var resp mcpRPCResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, resp
	}

	// 1. initialize
	code, resp := callRPC("initialize", map[string]any{})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("initialize code=%d err=%+v", code, resp.Error)
	}

	// 2. tools/list
	code, resp = callRPC("tools/list", map[string]any{})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("tools/list code=%d err=%+v", code, resp.Error)
	}
	resMap, _ := resp.Result.(map[string]any)
	tools, _ := resMap["tools"].([]any)
	if len(tools) < 10 {
		t.Fatalf("expected >=10 MCP tools, got %d", len(tools))
	}

	// 3. tools/call -> list_projects
	code, resp = callRPC("tools/call", map[string]any{
		"name":      "list_projects",
		"arguments": map[string]any{"refresh": true},
	})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("list_projects code=%d err=%+v", code, resp.Error)
	}
	resBytes, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(resBytes), `"billing"`) {
		t.Fatalf("expected billing project in MCP output, got %s", string(resBytes))
	}

	// 4. query_project_sql blocks mutations safely
	_, mutResp := callRPC("tools/call", map[string]any{
		"name": "query_project_sql",
		"arguments": map[string]any{
			"project": "billing",
			"sql":     "DROP TABLE users",
		},
	})
	mutBytes, _ := json.Marshal(mutResp.Result)
	if !strings.Contains(string(mutBytes), `"isError":true`) {
		t.Fatalf("expected MCP tool error on DROP TABLE, got %s", string(mutBytes))
	}

	// 5. GET /api/v2/mcp/config returns copyable snippets, and notifications/initialized accepts null ID.
	notifBody, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": nil, "method": "notifications/initialized"})
	recNotif := httptest.NewRecorder()
	mux.ServeHTTP(recNotif, httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader(notifBody)))
	if recNotif.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for null-id notification, got %d", recNotif.Code)
	}

	// 6. get_system_health returns a string tld (never empty {}).
	_, healthResp := callRPC("tools/call", map[string]any{"name": "get_system_health", "arguments": map[string]any{}})
	healthBytes, _ := json.Marshal(healthResp.Result)
	if strings.Contains(string(healthBytes), `"tld":{}`) {
		t.Fatalf("expected string tld, got %s", string(healthBytes))
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/config", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "supreme-local-dev") {
		t.Fatalf("mcp/config status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestValidateReadOnlySQL(t *testing.T) {
	okCases := []string{
		"SELECT * FROM users LIMIT 10",
		"SELECT * FROM orders;",
		"SELECT 'a;b' AS literal",
		"/* comment */ EXPLAIN SELECT id FROM posts",
		"SHOW TABLES",
	}
	for _, q := range okCases {
		if _, err := validateReadOnlySQL(q); err != nil {
			t.Fatalf("expected %q to pass, got %v", q, err)
		}
	}
	badCases := []string{
		"DELETE FROM users",
		"UPDATE users SET admin=1",
		"SELECT 1; DROP TABLE users",
		"SELECT * INTO OUTFILE '/tmp/x' FROM users",
	}
	for _, q := range badCases {
		if _, err := validateReadOnlySQL(q); err == nil {
			t.Fatalf("expected %q to be rejected", q)
		}
	}
}

