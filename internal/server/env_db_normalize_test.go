package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

func TestDefaultDatabaseNameAndNormalize(t *testing.T) {
	if got := project.DefaultDatabaseName("insightifytech"); got != "insightifytech_db" {
		t.Fatalf("DefaultDatabaseName(insightifytech) = %q", got)
	}
	if got := project.DefaultDatabaseName("insightify-pos"); got != "insightify_pos_db" {
		t.Fatalf("DefaultDatabaseName(insightify-pos) = %q", got)
	}
	if got := project.DefaultDatabaseName("credora_db"); got != "credora_db" {
		t.Fatalf("DefaultDatabaseName(credora_db) = %q", got)
	}

	cases := []struct {
		cur, proj, want string
		wantChanged     bool
	}{
		{"insightifytech", "insightifytech", "insightifytech_db", true},
		{"insightify_lms", "insightify-lms", "insightify_lms_db", true},
		{"hrm_payroll_nicktc", "new_hrm_payroll", "hrm_payroll_nicktc_db", true},
		{"laravel", "my-app", "my_app_db", true},
		{"", "my-app", "my_app_db", true},
		{"credora_db", "credora", "credora_db", false},
		{"ugel_finance_db", "finance-new", "ugel_finance_db", false},
		{"shop_db__experiment", "shop", "shop_db__experiment", false},
		{"/app/database/database.sqlite", "shop", "/app/database/database.sqlite", false},
	}
	for _, tc := range cases {
		got, changed := normalizeEnvDBName(tc.cur, tc.proj)
		if got != tc.want || changed != tc.wantChanged {
			t.Errorf("normalizeEnvDBName(%q, %q) = (%q, %v), want (%q, %v)",
				tc.cur, tc.proj, got, changed, tc.want, tc.wantChanged)
		}
	}
}

func TestEnsureProjectEnvDBNormalizesOldAndNewProjects(t *testing.T) {
	srv, ws, _ := newTestServer(t)

	// 1. Existing ("old") project with non-_db DB_DATABASE
	oldProj := filepath.Join(ws, "insightifytech")
	if err := os.MkdirAll(oldProj, 0o755); err != nil {
		t.Fatal(err)
	}
	origEnv := "# App\nDB_CONNECTION=mysql\nDB_DATABASE=insightifytech\nAPP_KEY=abc\n"
	if err := os.WriteFile(filepath.Join(oldProj, ".env"), []byte(origEnv), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, oldVal, newVal, err := srv.ensureProjectEnvDB(context.Background(), oldProj, "insightifytech", false)
	if err != nil || !changed || oldVal != "insightifytech" || newVal != "insightifytech_db" {
		t.Fatalf("ensureProjectEnvDB old = (%v, %q, %q, %v)", changed, oldVal, newVal, err)
	}
	after, _ := os.ReadFile(filepath.Join(oldProj, ".env"))
	if !strings.Contains(string(after), "DB_DATABASE=insightifytech_db") || !strings.Contains(string(after), "# App") {
		t.Fatalf("unexpected normalized .env:\n%s", after)
	}
	// Second run is a no-op
	if changed2, _, _, err := srv.ensureProjectEnvDB(context.Background(), oldProj, "insightifytech", false); err != nil || changed2 {
		t.Fatalf("expected idempotent second run, got changed=%v err=%v", changed2, err)
	}

	// 2. New project with only .env.example (commented DB_DATABASE like Laravel 11/12)
	newProj := filepath.Join(ws, "fresh-shop")
	if err := os.MkdirAll(newProj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newProj, ".env.example"), []byte("DB_CONNECTION=mysql\n# DB_DATABASE=laravel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, _, newVal, err = srv.ensureProjectEnvDB(context.Background(), newProj, "fresh-shop", true)
	if err != nil || !changed || newVal != "fresh_shop_db" {
		t.Fatalf("ensureProjectEnvDB new = (%v, %q, %v)", changed, newVal, err)
	}
	afterNew, _ := os.ReadFile(filepath.Join(newProj, ".env"))
	if !strings.Contains(string(afterNew), "DB_DATABASE=fresh_shop_db") {
		t.Fatalf("expected DB_DATABASE=fresh_shop_db in new .env, got:\n%s", afterNew)
	}

	// 3. SQLite project is untouched
	sqliteProj := filepath.Join(ws, "notes")
	if err := os.MkdirAll(sqliteProj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sqliteProj, ".env"), []byte("DB_CONNECTION=sqlite\nDB_DATABASE=database.sqlite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, _, _, err := srv.ensureProjectEnvDB(context.Background(), sqliteProj, "notes", false); err != nil || changed {
		t.Fatalf("expected sqlite project untouched, got changed=%v err=%v", changed, err)
	}
}

