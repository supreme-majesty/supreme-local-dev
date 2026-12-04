package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestEditorLink(t *testing.T) {
	byID := map[string]editorScheme{}
	for _, e := range editorSchemes {
		byID[e.ID] = e
	}
	cases := []struct {
		editor, hostPath, want string
	}{
		{"vscode", `C:\Users\me\Code\shop`, "vscode://file/C:/Users/me/Code/shop"},
		{"vscode", "/run/desktop/mnt/host/c/Users/me/shop", "vscode://file/C:/Users/me/shop"},
		{"vscode", "/run/desktop/mnt/host/c/Users/Supreme Majesty/shop", "vscode://file/C:/Users/Supreme%20Majesty/shop"},
		{"vscode", "/home/me/Projects/shop", "vscode://file/home/me/Projects/shop"},
		{"vscode", `\\wsl$\Ubuntu\home\me\shop`, "vscode://vscode-remote/wsl+Ubuntu/home/me/shop"},
		{"cursor", `\\wsl.localhost\Ubuntu-24.04\home\me\shop`, "cursor://vscode-remote/wsl+Ubuntu-24.04/home/me/shop"},
		{"phpstorm", "/Users/me/shop", "phpstorm://open?file=%2FUsers%2Fme%2Fshop"},
		{"zed", "/Users/me/shop", "zed://file/Users/me/shop"},
	}
	for _, c := range cases {
		if got := editorLink(byID[c.editor], c.hostPath); got != c.want {
			t.Errorf("editorLink(%s, %q) = %q, want %q", c.editor, c.hostPath, got, c.want)
		}
	}
}

func TestDefaultEditorSettingPersistence(t *testing.T) {
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Reject unknown editor ID.
	if rec := call("PUT", "/api/v2/settings", `{"default_editor":"not-an-editor"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown editor = %d, want 400", rec.Code)
	}

	// Save valid default editor and verify GET returns it.
	if rec := call("PUT", "/api/v2/settings", `{"default_editor":"cursor"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_editor":"cursor"`) {
		t.Fatalf("PUT default_editor = %d: %s", rec.Code, rec.Body)
	}
	if rec := call("GET", "/api/v2/settings", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_editor":"cursor"`) {
		t.Fatalf("GET default_editor = %d: %s", rec.Code, rec.Body)
	}

	// Clearing default_editor resets to "ask every time" ("").
	if rec := call("PUT", "/api/v2/settings", `{"default_editor":""}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_editor":""`) {
		t.Fatalf("clear default_editor = %d: %s", rec.Code, rec.Body)
	}
}
