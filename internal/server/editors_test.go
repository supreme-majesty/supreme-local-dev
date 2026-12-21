package server

import (
	"encoding/json"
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
		{"antigravity", `C:\Users\me\Code\shop`, "antigravity://file/C:/Users/me/Code/shop"},
		{"antigravity-ide", `C:\Users\me\Code\shop`, "antigravity-ide://file/C:/Users/me/Code/shop"},
		{"phpstorm", "/Users/me/shop", "phpstorm://open?file=%2FUsers%2Fme%2Fshop"},
		{"rider", "/Users/me/shop", "rider://open?file=%2FUsers%2Fme%2Fshop"},
		{"clion", "/Users/me/shop", "clion://open?file=%2FUsers%2Fme%2Fshop"},
		{"rustrover", "/Users/me/shop", "rustrover://open?file=%2FUsers%2Fme%2Fshop"},
		{"nova", "/Users/me/shop", "nova://open?path=%2FUsers%2Fme%2Fshop"},
		{"textmate", "/Users/me/shop", "txmt://open?url=file%3A%2F%2F%2FUsers%2Fme%2Fshop"},
		{"bbedit", "/Users/me/shop", "x-bbedit://open?url=file%3A%2F%2F%2FUsers%2Fme%2Fshop"},
		{"zed", "/Users/me/shop", "zed://file/Users/me/shop"},
	}
	for _, c := range cases {
		if got := editorLink(byID[c.editor], c.hostPath); got != c.want {
			t.Errorf("editorLink(%s, %q) = %q, want %q", c.editor, c.hostPath, got, c.want)
		}
	}

	if got := editorLinkWithLine(byID["antigravity"], `C:\Users\me\app\index.php`, 42); got != "antigravity://file/C:/Users/me/app/index.php:42" {
		t.Errorf("antigravity line link = %q", got)
	}
	if got := editorLinkWithLine(byID["goland"], "/Users/me/main.go", 9); got != "goland://open?file=%2FUsers%2Fme%2Fmain.go&line=9" {
		t.Errorf("goland line link = %q", got)
	}
	if got := editorLinkWithLine(byID["nova"], "/Users/me/app.swift", 18); got != "nova://open?path=%2FUsers%2Fme%2Fapp.swift&line=18" {
		t.Errorf("nova line link = %q", got)
	}
	if got := editorLinkWithLine(byID["textmate"], "/Users/me/app.rb", 7); got != "txmt://open?url=file%3A%2F%2F%2FUsers%2Fme%2Fapp.rb&line=7" {
		t.Errorf("textmate line link = %q", got)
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

func TestEnabledEditorsFilteringAndCatalog(t *testing.T) {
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

	// Reject unknown editor ID in enabled_editors.
	if rec := call("PUT", "/api/v2/settings", `{"enabled_editors":["vscode","bogus"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown enabled_editors = %d, want 400", rec.Code)
	}

	// Set default editor to windsurf, then restrict enabled_editors without windsurf -> default clears.
	if rec := call("PUT", "/api/v2/settings", `{"default_editor":"windsurf"}`); rec.Code != http.StatusOK {
		t.Fatalf("set default_editor = %d: %s", rec.Code, rec.Body)
	}
	if rec := call("PUT", "/api/v2/settings", `{"enabled_editors":["antigravity","vscode","phpstorm","vscode"]}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT enabled_editors = %d: %s", rec.Code, rec.Body)
	} else if !strings.Contains(rec.Body.String(), `"default_editor":""`) {
		t.Fatalf("expected disabled default_editor to clear, got: %s", rec.Body)
	}

	// GET /api/system/editors returns only the 3 deduplicated enabled editors in order.
	rec := call("GET", "/api/system/editors", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system/editors = %d: %s", rec.Code, rec.Body)
	}
	var filtered []editorView
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("unmarshal filtered: %v", err)
	}
	if len(filtered) != 3 || filtered[0].ID != "antigravity" || filtered[1].ID != "vscode" || filtered[2].ID != "phpstorm" {
		t.Fatalf("filtered editors = %+v, want [antigravity vscode phpstorm]", filtered)
	}

	// GET /api/system/editors?all=1 returns full catalog with enabled flags set accurately.
	recAll := call("GET", "/api/system/editors?all=1", "")
	if recAll.Code != http.StatusOK {
		t.Fatalf("GET /api/system/editors?all=1 = %d: %s", recAll.Code, recAll.Body)
	}
	var catalog []editorView
	if err := json.Unmarshal(recAll.Body.Bytes(), &catalog); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	if len(catalog) != len(editorSchemes) {
		t.Fatalf("catalog len = %d, want %d", len(catalog), len(editorSchemes))
	}
	enabledCount := 0
	for _, item := range catalog {
		if item.Enabled {
			enabledCount++
		}
	}
	if enabledCount != 3 {
		t.Fatalf("catalog enabledCount = %d, want 3", enabledCount)
	}

	// Clearing enabled_editors falls back to SLD_EDITORS env var when set.
	t.Setenv("SLD_EDITORS", "nova, zed, invalid-editor, nova")
	if rec := call("PUT", "/api/v2/settings", `{"enabled_editors":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("clear enabled_editors = %d: %s", rec.Code, rec.Body)
	}
	recEnv := call("GET", "/api/system/editors", "")
	var envFiltered []editorView
	if err := json.Unmarshal(recEnv.Body.Bytes(), &envFiltered); err != nil {
		t.Fatalf("unmarshal envFiltered: %v", err)
	}
	if len(envFiltered) != 2 || envFiltered[0].ID != "nova" || envFiltered[1].ID != "zed" {
		t.Fatalf("SLD_EDITORS filtered = %+v, want [nova zed]", envFiltered)
	}
}
