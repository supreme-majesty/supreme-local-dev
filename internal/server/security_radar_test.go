package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestSecurityRadarDetectsSecretsGitignoreEOLAndOSV(t *testing.T) {
	srv, ws, fe := newTestServer(t)

	projDir := filepath.Join(ws, "insecure-app")
	_ = os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755)
	_ = os.MkdirAll(filepath.Join(projDir, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: insecure-app\napps:\n  web:\n    runtime: php\n    version: \"8.0\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=local\n"), 0o600)
	_ = os.WriteFile(filepath.Join(projDir, ".env.example"), []byte("STRIPE_KEY=sk_live_0123456789abcdef\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".gitignore"), []byte("/vendor\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "composer.lock"), []byte(`{"packages":[{"name":"laravel/framework","version":"v9.52.0"}]}`), 0o644)

	ident, _ := srv.opts.Env.ProjectIdentity(projDir)
	fe.containers = []*reconcile.ActualContainer{
		{ID: "c1", Name: "sld-" + ident.ID + "-web-php", Service: "php", Image: "insightifytech/sld-php:8.0", State: "running", Labels: map[string]string{docker.LabelProject: ident.ID}},
	}

	// Stub OSV.dev batch endpoint.
	osvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"vulns": []map[string]string{{"id": "GHSA-test-1234"}}},
			},
		})
	}))
	defer osvSrv.Close()
	srv.osvEndpointURL = osvSrv.URL

	mux := http.NewServeMux()
	srv.Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/security/radar?online=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("security radar status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res securityRadarResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Summary.Critical < 1 || res.Summary.High < 2 || res.Summary.Score >= 80 {
		t.Fatalf("expected critical+high findings and reduced score, got %+v (findings=%+v)", res.Summary, res.Findings)
	}
	foundOSV := false
	for _, f := range res.Findings {
		if f.CVE == "GHSA-test-1234" {
			foundOSV = true
		}
	}
	if !foundOSV {
		t.Fatalf("expected OSV CVE finding GHSA-test-1234, got %+v", res.Findings)
	}
}

func TestSecurityRadarImageEOLAndPackagistFiltering(t *testing.T) {
	if sev, _, _ := checkImageEOL("php:fpm-alpine"); sev != "" {
		t.Errorf("php:fpm-alpine should not be flagged as EOL, got %q", sev)
	}
	if sev, _, _ := checkImageEOL("nginx@sha256:abcdef123456"); sev != "" {
		t.Errorf("digest-pinned image should not be flagged as unpinned, got %q", sev)
	}
	if sev, _, _ := checkImageEOL("php:8.0-fpm"); sev != "high" {
		t.Errorf("php:8.0-fpm should be high EOL, got %q", sev)
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "composer.lock"), []byte(`{"packages":[{"name":"php","version":"8.3"},{"name":"phpunit/phpunit","version":"11.0.1"}]}`), 0o644)
	deps := parseProjectLockfiles("p1", "demo", dir)
	if len(deps) != 1 || deps[0].Name != "phpunit/phpunit" {
		t.Fatalf("expected phpunit/phpunit parsed (and platform 'php' skipped), got %+v", deps)
	}
}

