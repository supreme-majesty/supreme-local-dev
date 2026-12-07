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

func TestBuildStagedTransactionSQL(t *testing.T) {
	ops := []stagedEditOp{
		{
			Op:     "update",
			Table:  "users",
			Set:    map[string]any{"name": "O'Brien", "active": true},
			Where:  map[string]any{"id": 42},
		},
		{
			Op:     "insert",
			Table:  "audit_logs",
			Values: map[string]any{"action": "renamed", "user_id": 42},
		},
		{
			Op:    "delete",
			Table: "sessions",
			Where: map[string]any{"user_id": 42, "expired_at": nil},
		},
	}

	stmts, txSQL, err := buildStagedTransactionSQL("mysql", ops)
	if err != nil {
		t.Fatalf("buildStagedTransactionSQL mysql error: %v", err)
	}
	if len(stmts) != 3 {
		t.Fatalf("expected 3 statements, got %d", len(stmts))
	}
	if !strings.HasPrefix(txSQL, "START TRANSACTION;\n") || !strings.HasSuffix(txSQL, "COMMIT;\n") {
		t.Fatalf("unexpected tx wrapper: %s", txSQL)
	}
	if !strings.Contains(stmts[0], "'O''Brien'") {
		t.Errorf("single quotes not escaped: %s", stmts[0])
	}
	if !strings.Contains(stmts[2], "`expired_at` IS NULL") {
		t.Errorf("NULL where clause wrong: %s", stmts[2])
	}

	// Reject update/delete without WHERE clause.
	if _, _, err := buildStagedTransactionSQL("postgres", []stagedEditOp{{Op: "delete", Table: "users"}}); err == nil {
		t.Fatal("expected error when delete has no WHERE clause")
	}
	// Reject invalid identifier injection.
	if _, _, err := buildStagedTransactionSQL("postgres", []stagedEditOp{{Op: "delete", Table: "users; DROP TABLE users", Where: map[string]any{"id": 1}}}); err == nil {
		t.Fatal("expected error for invalid table identifier")
	}
}

func TestComputeSchemaDiff(t *testing.T) {
	src := map[string]map[string]schemaCol{
		"users": {
			"id":    {Name: "id", Type: "bigint", Nullable: false},
			"email": {Name: "email", Type: "varchar(255)", Nullable: false},
			"role":  {Name: "role", Type: "varchar(32)", Nullable: false, DefaultVal: "'member'"},
		},
		"invoices": {
			"id": {Name: "id", Type: "bigint", Nullable: false},
		},
	}
	dst := map[string]map[string]schemaCol{
		"users": {
			"id":     {Name: "id", Type: "bigint", Nullable: false},
			"email":  {Name: "email", Type: "varchar(120)", Nullable: true},
			"legacy": {Name: "legacy", Type: "int", Nullable: true},
		},
		"old_cache": {
			"k": {Name: "k", Type: "varchar(64)", Nullable: false},
		},
	}

	diff := computeSchemaDiff("mysql", "app_db__feature", "app_db", src, dst)
	if diff.InSync {
		t.Fatal("expected schema diff to report out-of-sync")
	}
	if len(diff.AddedTables) != 1 || diff.AddedTables[0] != "invoices" {
		t.Fatalf("AddedTables = %v", diff.AddedTables)
	}
	if len(diff.RemovedTables) != 1 || diff.RemovedTables[0] != "old_cache" {
		t.Fatalf("RemovedTables = %v", diff.RemovedTables)
	}
	if len(diff.ColumnDiffs) != 3 {
		t.Fatalf("expected 3 column diffs (added role, modified email, removed legacy), got %+v", diff.ColumnDiffs)
	}
	if !strings.Contains(diff.MigrationSQL, "CREATE TABLE `invoices`") || !strings.Contains(diff.MigrationSQL, "ADD COLUMN `role`") {
		t.Fatalf("unexpected migration SQL:\n%s", diff.MigrationSQL)
	}

	// Postgres column diff preserves SET NOT NULL and SET DEFAULT changes.
	pgDiff := computeSchemaDiff("postgres", "src_db", "dst_db",
		map[string]map[string]schemaCol{"users": {"bio": {Name: "bio", Type: "text", Nullable: false, DefaultVal: "''"}}},
		map[string]map[string]schemaCol{"users": {"bio": {Name: "bio", Type: "text", Nullable: true, DefaultVal: ""}}},
	)
	if len(pgDiff.ColumnDiffs) != 1 || !strings.Contains(pgDiff.ColumnDiffs[0].SQL, "SET NOT NULL") || !strings.Contains(pgDiff.ColumnDiffs[0].SQL, "SET DEFAULT ''") {
		t.Fatalf("postgres nullability/default diff missing clauses: %+v", pgDiff.ColumnDiffs)
	}
}

func TestSavedQueriesAndSQLiteListing(t *testing.T) {
	auth, token := newAuth(t)
	ws := t.TempDir()
	projDir := filepath.Join(ws, "demo")
	if err := os.MkdirAll(filepath.Join(projDir, "database"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "database", "database.sqlite"), []byte("SQLite format 3\x00"), 0o644); err != nil {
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
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: demo\napps:\n  web:\n    runtime: static\n    domain: demo.test\n"), 0o644); err != nil {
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

	// Save a query.
	saveReq := httptest.NewRequest(http.MethodPost, "/api/v2/db/saved-queries", strings.NewReader(`{"name":"Recent Users","project":"demo","sql":"SELECT * FROM users ORDER BY id DESC LIMIT 20;"}`))
	saveReq.Host = "127.0.0.1:2025"
	saveReq.Header.Set("Authorization", "Bearer "+token)
	saveRec := httptest.NewRecorder()
	h.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusCreated {
		t.Fatalf("POST saved-queries = %d: %s", saveRec.Code, saveRec.Body)
	}
	var saved SavedSQLQuery
	if err := json.Unmarshal(saveRec.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatalf("saved query decode failed: %+v (%v)", saved, err)
	}

	// List saved queries.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v2/db/saved-queries?project=demo", nil)
	listReq.Host = "127.0.0.1:2025"
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "Recent Users") {
		t.Fatalf("GET saved-queries = %d: %s", listRec.Code, listRec.Body)
	}

	// Read-only commit-edits must return 403.
	roReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/demo/db/commit-edits", strings.NewReader(`{"read_only":true,"preview":false,"engine":"mysql","operations":[{"op":"delete","table":"users","where":{"id":1}}]}`))
	roReq.Host = "127.0.0.1:2025"
	roReq.Header.Set("Authorization", "Bearer "+token)
	roRec := httptest.NewRecorder()
	h.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusForbidden {
		t.Fatalf("read-only commit = %d, want 403", roRec.Code)
	}

	// Preview mode returns transaction SQL without needing a live container.
	prevReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/demo/db/commit-edits", strings.NewReader(`{"preview":true,"engine":"postgres","operations":[{"op":"update","table":"users","set":{"name":"Ada"},"where":{"id":1}}]}`))
	prevReq.Host = "127.0.0.1:2025"
	prevReq.Header.Set("Authorization", "Bearer "+token)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK || !strings.Contains(prevRec.Body.String(), "BEGIN;") {
		t.Fatalf("preview commit = %d: %s", prevRec.Code, prevRec.Body)
	}

	// SQLite file discovery lists database/database.sqlite.
	projectsReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects?refresh=1", nil)
	projectsReq.Host = "127.0.0.1:2025"
	projectsReq.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), projectsReq)

	sqReq := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+projID.ID+"/db/sqlite", nil)
	sqReq.Host = "127.0.0.1:2025"
	sqReq.Header.Set("Authorization", "Bearer "+token)
	sqRec := httptest.NewRecorder()
	h.ServeHTTP(sqRec, sqReq)
	if sqRec.Code != http.StatusOK || !strings.Contains(sqRec.Body.String(), "database/database.sqlite") {
		t.Fatalf("GET sqlite list = %d: %s", sqRec.Code, sqRec.Body)
	}

	// Dot-commands (.shell) must be blocked with 403.
	dotReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+projID.ID+"/db/sqlite/query", strings.NewReader(`{"path":"database/database.sqlite","sql":".shell id"}`))
	dotReq.Host = "127.0.0.1:2025"
	dotReq.Header.Set("Authorization", "Bearer "+token)
	dotRec := httptest.NewRecorder()
	h.ServeHTTP(dotRec, dotReq)
	if dotRec.Code != http.StatusForbidden {
		t.Fatalf("SQLite .shell dot-command = %d, want 403: %s", dotRec.Code, dotRec.Body)
	}

	// Delete saved query.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/db/saved-queries/"+saved.ID, nil)
	delReq.Host = "127.0.0.1:2025"
	delReq.Header.Set("Authorization", "Bearer "+token)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE saved query = %d: %s", delRec.Code, delRec.Body)
	}
}

