package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestReplCommandForMode(t *testing.T) {
	cmd, err := replCommandForMode("tinker", "User::count()")
	if err != nil || len(cmd) != 5 || cmd[1] != "artisan" || cmd[4] != "User::count()" {
		t.Fatalf("tinker cmd = %v, err = %v", cmd, err)
	}
	cmd, err = replCommandForMode("node", "console.log(1+1)")
	if err != nil || cmd[0] != "node" || cmd[1] != "-e" {
		t.Fatalf("node cmd = %v, err = %v", cmd, err)
	}
	if _, err := replCommandForMode("bash", "rm -rf /"); err == nil {
		t.Fatal("expected unsupported mode error")
	}
}

func TestReplSnippetsCRUD(t *testing.T) {
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	saveReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/demo/repl/snippets", strings.NewReader(`{"name":"Count Users","mode":"tinker","code":"echo App\\Models\\User::count();"}`))
	saveReq.Host = "127.0.0.1:2025"
	saveReq.Header.Set("Authorization", "Bearer "+token)
	saveRec := httptest.NewRecorder()
	h.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusCreated {
		t.Fatalf("POST snippet = %d: %s", saveRec.Code, saveRec.Body)
	}
	var sn ReplSnippet
	if err := json.Unmarshal(saveRec.Body.Bytes(), &sn); err != nil || sn.ID == "" {
		t.Fatalf("decode snippet failed: %+v (%v)", sn, err)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects/demo/repl/snippets", nil)
	listReq.Host = "127.0.0.1:2025"
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "Count Users") {
		t.Fatalf("GET snippets = %d: %s", listRec.Code, listRec.Body)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/projects/demo/repl/snippets/"+sn.ID, nil)
	delReq.Host = "127.0.0.1:2025"
	delReq.Header.Set("Authorization", "Bearer "+token)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE snippet = %d: %s", delRec.Code, delRec.Body)
	}
}

