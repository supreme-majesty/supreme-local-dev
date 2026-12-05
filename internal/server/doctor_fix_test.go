package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestDoctorFixTLSAndDiagnosticsBundle(t *testing.T) {
	dataDir := t.TempDir()
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(dataDir), Version: "test-v6"})
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Before TLS fix, HTTPS check warns and is fixable with action="tls".
	docRec := httptest.NewRecorder()
	mux.ServeHTTP(docRec, httptest.NewRequest(http.MethodGet, "/api/system/doctor", nil))
	if docRec.Code != http.StatusOK {
		t.Fatalf("doctor: %d", docRec.Code)
	}
	var checks []healthCheck
	_ = json.Unmarshal(docRec.Body.Bytes(), &checks)
	foundFixableTLS := false
	for _, c := range checks {
		if c.Name == "HTTPS" && c.Status == "warn" && c.Fixable && c.FixAction == "tls" {
			foundFixableTLS = true
		}
	}
	if !foundFixableTLS {
		t.Fatalf("expected fixable HTTPS warn check, got %+v", checks)
	}

	// 2. Run POST /api/v2/doctor/fix {action:"tls"} -> generates CA and turns HTTPS to pass.
	fixRec := httptest.NewRecorder()
	mux.ServeHTTP(fixRec, httptest.NewRequest(http.MethodPost, "/api/v2/doctor/fix", strings.NewReader(`{"action":"tls"}`)))
	if fixRec.Code != http.StatusOK {
		t.Fatalf("doctor fix tls: %d %s", fixRec.Code, fixRec.Body.String())
	}
	var fixResp struct {
		OK     bool          `json:"ok"`
		Steps  []string      `json:"steps"`
		Checks []healthCheck `json:"checks"`
	}
	_ = json.Unmarshal(fixRec.Body.Bytes(), &fixResp)
	if !fixResp.OK || len(fixResp.Steps) == 0 {
		t.Fatalf("unexpected fix response: %+v", fixResp)
	}
	httpsPassed := false
	for _, c := range fixResp.Checks {
		if c.Name == "HTTPS" && c.Status == "pass" {
			httpsPassed = true
		}
	}
	if !httpsPassed {
		t.Fatalf("expected HTTPS pass after fix, got %+v", fixResp.Checks)
	}

	// 2b. Unknown action returns 400 Bad Request.
	badFix := httptest.NewRecorder()
	mux.ServeHTTP(badFix, httptest.NewRequest(http.MethodPost, "/api/v2/doctor/fix", strings.NewReader(`{"action":"invalid"}`)))
	if badFix.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown action, got %d", badFix.Code)
	}

	// 3. Diagnostics bundle returns redacted JSON with Content-Disposition when download=1.
	diagRec := httptest.NewRecorder()
	mux.ServeHTTP(diagRec, httptest.NewRequest(http.MethodGet, "/api/v2/doctor/diagnostics?download=1", nil))
	if diagRec.Code != http.StatusOK {
		t.Fatalf("diagnostics: %d %s", diagRec.Code, diagRec.Body.String())
	}
	if !strings.Contains(diagRec.Header().Get("Content-Disposition"), "sld-diagnostics-") {
		t.Fatalf("expected attachment header, got %q", diagRec.Header().Get("Content-Disposition"))
	}
	var bundle map[string]any
	if err := json.Unmarshal(diagRec.Body.Bytes(), &bundle); err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	if bundle["redacted"] != true {
		t.Fatalf("expected redacted=true, got %v", bundle["redacted"])
	}
}

