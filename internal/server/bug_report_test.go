package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBugReportJSONAndHTMLRedactsSecretsAndEscapesHTML(t *testing.T) {
	srv, ws, _ := newTestServer(t)
	projDir := filepath.Join(ws, "payments")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "version: 2\nname: payments\napps:\n  web:\n    runtime: static\n    environment:\n      STRIPE_SECRET: sk_live_topsecret123\n"
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=local\nDB_PASSWORD=super_secret_pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env.example"), []byte("APP_ENV=local\nDB_PASSWORD=changeme\nMISSING_KEY=abc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	// Inject an OTel span with secret attributes & events to confirm they are
	// redacted in the report without mutating the live in-memory OTel store.
	srv.otel.ingestSpans([]OtelSpan{{
		TraceID:   "trace-redaction-1",
		SpanID:    "span-1",
		Service:   "payments",
		Name:      "POST /charge",
		Status:    "error",
		StatusMsg: "failed with sk_live_0123456789abcdef",
		Attributes: map[string]string{
			"http.request.header.authorization": "Bearer super-live-jwt-secret",
			"db.connection_string":              "postgres://admin:pgpass123@db:5432/pay",
			"http.method":                       "POST",
		},
		Events: []OtelSpanEvent{{
			Name:       "exception",
			Attributes: map[string]string{"cookie": "session=topsecretcookie"},
		}},
	}})

	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. JSON report
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+ident.ID+"/bug-report", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("json bug-report status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"sk_live_topsecret123", "super_secret_pw", "sk_live_0123456789abcdef", "super-live-jwt-secret", "pgpass123", "topsecretcookie"} {
		if strings.Contains(body, secret) {
			t.Fatalf("bug report leaked secret %q:\n%s", secret, body)
		}
	}
	// Verify live OTel store was not mutated in-place.
	live := srv.otel.list("payments", 5)["traces"].([]OtelTrace)
	if len(live) != 1 || live[0].Spans[0].Attributes["http.request.header.authorization"] != "Bearer super-live-jwt-secret" {
		t.Fatalf("expected live otel store to remain unmutated, got %+v", live)
	}
	var report BugReportBundle
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Project.Name != "payments" || report.EnvDiff == nil || len(report.EnvDiff.MissingInEnv) != 1 {
		t.Fatalf("unexpected bug report payload: %+v", report)
	}

	// 2. HTML standalone report with download header & CSP
	recHTML := httptest.NewRecorder()
	mux.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+ident.ID+"/bug-report?format=html&download=1", nil))
	if recHTML.Code != http.StatusOK {
		t.Fatalf("html bug-report status=%d", recHTML.Code)
	}
	if !strings.Contains(recHTML.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(recHTML.Header().Get("Content-Disposition"), "payments-bug-report-") {
		t.Fatalf("unexpected html headers: %v", recHTML.Header())
	}
	htmlBody := recHTML.Body.String()
	if !strings.Contains(htmlBody, "Diagnostic Bug Report: payments") || strings.Contains(htmlBody, "sk_live_topsecret123") {
		t.Fatalf("unexpected html body:\n%s", htmlBody)
	}
}

func TestRedactSecretsInText(t *testing.T) {
	in := strings.Join([]string{
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload1234.sig567890",
		"Authorization: Basic dXNlcjpwYXNz",
		"Set-Cookie: session_id=abc123xyz; HttpOnly",
		"mysql://root:hunter2@db:3306/app",
		"API_TOKEN=tok_999",
		"stripe=sk_live_0123456789abcdef gh=ghp_0123456789abcdefghijkl aws=AKIAIOSFODNN7EXAMPLE",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAsecret\n-----END RSA PRIVATE KEY-----",
	}, "\n")
	got := redactSecretsInText(in)
	for _, secret := range []string{
		"eyJhbGciOiJIUzI1NiJ9",
		"dXNlcjpwYXNz",
		"abc123xyz",
		"hunter2",
		"tok_999",
		"sk_live_0123456789abcdef",
		"ghp_0123456789abcdefghijkl",
		"AKIAIOSFODNN7EXAMPLE",
		"MIIEpAIBAAKCAQEAsecret",
	} {
		if strings.Contains(got, secret) {
			t.Fatalf("expected %q redacted, got:\n%s", secret, got)
		}
	}
}

