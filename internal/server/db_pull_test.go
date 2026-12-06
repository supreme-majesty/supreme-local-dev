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

	"github.com/brianvoe/gofakeit/v6"
)

func TestParseStagingDSN(t *testing.T) {
	m, err := parseStagingDSN("mysql://readonly:sec%40ret@staging.db.internal:3307/app_prod")
	if err != nil {
		t.Fatalf("mysql dsn failed: %v", err)
	}
	if m.Engine != "mysql" || m.Host != "staging.db.internal:3307" || m.Database != "app_prod" {
		t.Fatalf("unexpected mysql dsn: %+v", m)
	}

	pg, err := parseStagingDSN("postgresql://ro:pw@pg.staging.local/shop")
	if err != nil {
		t.Fatalf("postgres dsn failed: %v", err)
	}
	if pg.Engine != "postgres" || pg.Host != "pg.staging.local:5432" || pg.Database != "shop" || pg.Hostname != "pg.staging.local" || pg.Password != "pw" || !strings.Contains(pg.ConnStr, "default_transaction_read_only=on") {
		t.Fatalf("unexpected postgres dsn: %+v", pg)
	}

	for _, bad := range []string{"", "sqlite:///tmp/a.db", "mysql://host-only", "http://example.com/db"} {
		if _, err := parseStagingDSN(bad); err == nil {
			t.Errorf("expected error for invalid DSN %q", bad)
		}
	}
}

func TestDetectPIIStrategyAndAnonymizeValue(t *testing.T) {
	cases := []struct {
		table, col, dtype, want string
	}{
		{"users", "id", "bigint", "keep"},
		{"users", "email", "varchar(255)", "email"},
		{"users", "password", "varchar(255)", "password"},
		{"users", "first_name", "varchar(100)", "first_name"},
		{"users", "last_name", "varchar(100)", "last_name"},
		{"users", "name", "varchar(255)", "name"},
		{"products", "name", "varchar(255)", "keep"},
		{"customers", "phone_number", "varchar(40)", "phone"},
		{"customers", "street_address", "varchar(255)", "address"},
		{"customers", "ip_address", "varchar(45)", "ip"},
		{"payments", "credit_card_number", "varchar(32)", "credit_card"},
		{"users", "remember_token", "varchar(100)", "redact"},
		{"users", "date_of_birth", "date", "dob"},
		{"users", "ssn", "varchar(20)", "ssn"},
	}
	for _, tc := range cases {
		got, _ := detectPIIStrategy(tc.table, tc.col, tc.dtype)
		if got != tc.want {
			t.Errorf("detectPIIStrategy(%s.%s, %s) = %q, want %q", tc.table, tc.col, tc.dtype, got, tc.want)
		}
	}

	faker := gofakeit.New(42)
	e1 := anonymizeValue(faker, "email", "alice@realcorp.com", 1, "users", "email").(string)
	e2 := anonymizeValue(faker, "email", "bob@realcorp.com", 2, "users", "email").(string)
	if !strings.HasSuffix(e1, "@example.test") || e1 == e2 || strings.Contains(e1, "realcorp") {
		t.Fatalf("unexpected anonymized emails: %q, %q", e1, e2)
	}
	pw := anonymizeValue(faker, "password", "$2y$10$realhash", 1, "users", "password").(string)
	if pw != anonymizedBcryptPlaceholder {
		t.Fatalf("unexpected password placeholder: %q", pw)
	}
	if anonymizeValue(faker, "null", "secret", 1, "users", "secret") != nil {
		t.Fatalf("expected nil for null strategy")
	}
	if anonymizeValue(faker, "email", nil, 1, "users", "email") != nil {
		t.Fatalf("expected NULL value preserved as nil")
	}
}

func TestFormatSQLLiteralEscaping(t *testing.T) {
	if got := formatSQLLiteral("mysql", "O'Reilly\nLine2"); got != `'O\'Reilly\nLine2'` {
		t.Fatalf("mysql escape = %s", got)
	}
	if got := formatSQLLiteral("postgres", "O'Reilly"); got != `'O''Reilly'` {
		t.Fatalf("postgres escape = %s", got)
	}
	if got := formatSQLLiteral("mysql", nil); got != "NULL" {
		t.Fatalf("null literal = %s", got)
	}
	// Invalid UTF-8 binary blob must render as single-backslash Postgres bytea hex and 0x hex for MySQL.
	blob := []byte{0xfe, 0xff, 0x00, 0xab}
	if got := formatSQLLiteral("postgres", blob); got != `'\xfeff00ab'` {
		t.Fatalf("postgres bytea literal = %s, want '\\xfeff00ab'", got)
	}
	if got := formatSQLLiteral("mysql", blob); got != "0xfeff00ab" {
		t.Fatalf("mysql hex literal = %s, want 0xfeff00ab", got)
	}
}

func TestDBPullAPIValidation(t *testing.T) {
	srv, ws, _ := newTestServer(t)
	projDir := filepath.Join(ws, "store")
	_ = os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: store\napps:\n  web:\n    runtime: static\n"), 0o644)
	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	srv.Register(mux)

	// Invalid DSN rejected with 400
	bad, _ := json.Marshal(map[string]any{"dsn": "ftp://evil/db"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/db/pull/preview", bytes.NewReader(bad)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad dsn, got %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid strategy rejected with 400
	badStrat, _ := json.Marshal(map[string]any{
		"dsn":   "mysql://ro:pw@127.0.0.1:3306/staging",
		"rules": map[string]map[string]string{"users": {"email": "drop_table"}},
	})
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/db/pull", bytes.NewReader(badStrat)))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid strategy, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

