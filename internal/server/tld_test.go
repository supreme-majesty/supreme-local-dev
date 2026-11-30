package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
)

func TestSwitchTLDRewritesConfigsAndRollsBack(t *testing.T) {
	t.Cleanup(func() { config.SetActiveTLD("") })
	config.SetActiveTLD("")
	t.Setenv("SLD_TLD", "localhost")
	t.Setenv("SLD_DNS_DISABLE", "")

	ws := t.TempDir()
	dataDir := t.TempDir()
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\ndomain:\n  name: shop.localhost\n  aliases:\n    - www.shop.localhost\n    - custom.example.com\napps:\n  web: {runtime: static}\n",
	})

	eng := &routerFakeEngine{}
	auth, token := newAuth(t)
	srv := New(Options{
		Engine:     eng,
		Env:        hostenv.Host(dataDir),
		Auth:       auth,
		Workspaces: []string{ws},
		Version:    "test",
	})
	_ = srv.park(filepath.Join(ws, "shop"))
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

	// Reject invalid TLDs.
	for _, bad := range []string{`{"tld":"a"}`, `{"tld":"bad.tld"}`, `{"tld":"-bad"}`, `{"tld":"bad!"}`} {
		if rec := call("POST", "/api/v2/system/tld", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", bad, rec.Code)
		}
	}

	// Switch from localhost to test: creates sld-dns, updates shop's config, leaves external alias untouched.
	rec := call("POST", "/api/v2/system/tld", `{"tld":".test","update_projects":true,"restart_running":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST switch TLD = %d: %s", rec.Code, rec.Body)
	}
	var jv JobView
	_ = json.Unmarshal(rec.Body.Bytes(), &jv)
	job, _ := srv.jobs.Get(jv.ID)
	waitDone(t, job)
	if v, _ := job.Snapshot(0); v.Status != JobSucceeded {
		t.Fatalf("switch TLD failed: %s\n%s", v.Error, v.Output)
	}
	if config.DefaultTLD() != "test" {
		t.Fatalf("DefaultTLD = %q, want test", config.DefaultTLD())
	}

	foundDNS := false
	for _, c := range eng.created {
		if c.Name == orchestrate.DNSContainer {
			foundDNS = true
		}
	}
	if !foundDNS {
		t.Error("expected sld-dns container to be created when switching to .test")
	}

	cfgBytes, err := os.ReadFile(filepath.Join(ws, "shop", ".sld", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfgStr := string(cfgBytes)
	if !strings.Contains(cfgStr, "shop.test") || !strings.Contains(cfgStr, "www.shop.test") || !strings.Contains(cfgStr, "custom.example.com") {
		t.Errorf("unexpected rewritten config:\n%s", cfgStr)
	}
	if strings.Contains(cfgStr, ".localhost") {
		t.Errorf("old .localhost domain still present:\n%s", cfgStr)
	}

	// Switch back to localhost removes sld-dns and rewrites back to .localhost.
	rec = call("POST", "/api/v2/system/tld", `{"tld":"localhost","update_projects":true,"restart_running":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST switch back = %d: %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &jv)
	job, _ = srv.jobs.Get(jv.ID)
	waitDone(t, job)
	if v, _ := job.Snapshot(0); v.Status != JobSucceeded {
		t.Fatalf("switch back failed: %s\n%s", v.Error, v.Output)
	}
	if config.DefaultTLD() != "localhost" {
		t.Fatalf("DefaultTLD = %q, want localhost", config.DefaultTLD())
	}
}

