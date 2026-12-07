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

func TestStructuredLogsParsingAndTruncate(t *testing.T) {
	auth, token := newAuth(t)
	ws := t.TempDir()
	projDir := filepath.Join(ws, "laravel-app")
	if err := os.MkdirAll(filepath.Join(projDir, "storage", "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM php:8.3-fpm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: laravel-app\napps:\n  web:\n    runtime: php\n    domain: laravel-app.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sampleLog := `[2026-04-01 10:00:00] local.INFO: User signed in {"id":5}
[2026-04-01 10:05:12] local.ERROR: Undefined property: App\Models\Order::$total {"exception":"[object] (ErrorException(code: 0): Undefined property at /app/app/Http/Controllers/OrderController.php:44)
[stacktrace]
#0 /app/app/Http/Controllers/OrderController.php(44): Illuminate\Foundation\Bootstrap\HandleExceptions->handleError()
#1 /app/vendor/laravel/framework/src/Router.php(812): App\Models\User->show()
"}
{"timestamp":"2026-04-01T10:06:00Z","level":"warning","message":"Queue lag > 5s","channel":"horizon"}
`
	logPath := filepath.Join(projDir, "storage", "logs", "laravel.log")
	if err := os.WriteFile(logPath, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}

	env := hostenv.Host(t.TempDir())
	projID, err := env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	// Populate project cache.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects?refresh=1", nil)
	listReq.Host = "127.0.0.1:2025"
	listReq.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), listReq)

	// Fetch parsed structured logs.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+projID.ID+"/app-logs", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET app-logs = %d: %s", rec.Code, rec.Body)
	}
	var resp struct {
		SelectedFile string               `json:"selected_file"`
		Counts       map[string]int       `json:"counts"`
		Entries      []structuredLogEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.SelectedFile != "storage/logs/laravel.log" {
		t.Fatalf("selected_file = %q", resp.SelectedFile)
	}
	if resp.Counts["error"] != 1 || resp.Counts["warning"] != 1 || resp.Counts["info"] != 1 {
		t.Fatalf("unexpected level counts: %+v", resp.Counts)
	}
	// Find the error entry and verify stack frames + host_file mapping.
	var errEntry *structuredLogEntry
	for i := range resp.Entries {
		if resp.Entries[i].Level == "error" {
			errEntry = &resp.Entries[i]
			break
		}
	}
	if errEntry == nil || len(errEntry.StackFrames) != 2 {
		t.Fatalf("expected error entry with 2 stack frames, got %+v", errEntry)
	}
	if errEntry.StackFrames[0].Line != 44 || !strings.HasSuffix(filepath.ToSlash(errEntry.StackFrames[0].HostFile), "app/Http/Controllers/OrderController.php") {
		t.Fatalf("unexpected top stack frame: %+v", errEntry.StackFrames[0])
	}

	// Truncate log file.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/projects/"+projID.ID+"/app-logs?file=storage/logs/laravel.log", nil)
	delReq.Host = "127.0.0.1:2025"
	delReq.Header.Set("Authorization", "Bearer "+token)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE app-logs = %d: %s", delRec.Code, delRec.Body)
	}
	after, _ := os.ReadFile(logPath)
	if len(after) != 0 {
		t.Fatalf("expected truncated log, still has %d bytes", len(after))
	}
}

