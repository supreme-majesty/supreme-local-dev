package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// TestEndToEndControlPlaneLifecycle exercises a live authenticated HTTP server
// across core & Tier 7-10 endpoints in a single continuous user journey:
//   auth gating → system & projects → env profiles → local mocks + live dispatch
//   → chaos rules → portable backup bundle → team manifest export/validate/apply
//   → failed jobs viewer.
func TestEndToEndControlPlaneLifecycle(t *testing.T) {
	srv, ws, fe := newTestServer(t)

	// Re-initialize Auth with a known bearer token so Auth.Middleware enforces real auth.
	auth, token := newAuth(t)
	srv.opts.Auth = auth
	srv.initAutoWake()
	srv.initChaos()
	srv.initMocks()

	// Seed one configured project inside the workspace.
	projDir := filepath.Join(ws, "acme-api")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte(
		"version: 2\nname: acme-api\ndomain:\n  name: acme-api.localhost\napps:\n  web:\n    runtime: static\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=local\nDB_PASSWORD=keep-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ident, err := srv.opts.Env.ProjectIdentity(projDir); err == nil {
		fe.containers = []*reconcile.ActualContainer{
			{
				ID:      "e2e-web-1",
				Name:    "sld-" + ident.ID + "-web",
				Service: "web",
				Image:   "nginx:alpine",
				State:   "running",
				Labels: map[string]string{
					docker.LabelProject:                                ident.ID,
					"traefik.enable":                                   "true",
					"traefik.http.routers.e2e-web.rule":                "Host(`acme-api.localhost`)",
					"traefik.http.services.e2e-web.loadbalancer.server.port": "80",
				},
			},
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	srv.Register(mux)

	ts := httptest.NewServer(auth.Middleware(mux))
	defer ts.Close()

	client := ts.Client()
	doReq := func(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			switch v := body.(type) {
			case []byte:
				reader = bytes.NewReader(v)
			case string:
				reader = strings.NewReader(v)
			default:
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatalf("marshal %s %s: %v", method, path, err)
				}
				reader = bytes.NewReader(raw)
			}
		}
		req, err := http.NewRequest(method, ts.URL+path, reader)
		if err != nil {
			t.Fatalf("new req %s %s: %v", method, path, err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("do %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp, out
	}
	authHdr := map[string]string{"Authorization": "Bearer " + token}

	// 1. Public health works without auth; protected API returns 401.
	resp, _ := doReq(http.MethodGet, "/api/health", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health status=%d", resp.StatusCode)
	}
	resp, _ = doReq(http.MethodGet, "/api/v2/projects", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 2. Discover projects via authenticated GET /api/v2/projects.
	resp, raw := doReq(http.MethodGet, "/api/v2/projects?refresh=1", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v2/projects status=%d body=%s", resp.StatusCode, raw)
	}
	var projects []ProjectView
	if err := json.Unmarshal(raw, &projects); err != nil || len(projects) != 1 {
		t.Fatalf("expected 1 project, err=%v got=%+v", err, projects)
	}
	pid := projects[0].ID

	// 3. Env Profiles: save custom profile (active=false), then apply (active=true).
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/env/profiles", map[string]any{
		"name":    "staging",
		"content": "APP_ENV=staging\nDEBUG=false\n",
	}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save env profile status=%d body=%s", resp.StatusCode, raw)
	}
	var savedProf struct {
		Profile struct {
			Active bool `json:"active"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(raw, &savedProf); err != nil || savedProf.Profile.Active {
		t.Fatalf("expected saved staging profile active=false, got %+v (err=%v)", savedProf, err)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/env/profiles/staging/apply", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("apply env profile status=%d body=%s", resp.StatusCode, raw)
	}

	// 4. Local Mock API: create route and invoke live mock handler via Traefik secret header.
	resp, raw = doReq(http.MethodPost, "/api/v2/mocks", map[string]any{
		"name":    "E2E Ping",
		"method":  "GET",
		"path":    "/v1/ping",
		"status":  201,
		"body":    `{"pong":true}`,
		"enabled": true,
	}, authHdr)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("create mock status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodGet, "/v1/ping", nil, map[string]string{mockHeader: srv.mocks.secret})
	if resp.StatusCode != http.StatusCreated || !strings.Contains(string(raw), `"pong":true`) {
		t.Fatalf("live mock dispatch status=%d body=%s", resp.StatusCode, raw)
	}

	// 5. Portable Backup Bundle: export valid .tar.gz containing manifest.json.
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/bundle?include_db=0", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bundle export status=%d body=%s", resp.StatusCode, raw)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("bundle gzip invalid: %v", err)
	}
	tr := tar.NewReader(gz)
	foundManifest := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("bundle tar invalid: %v", err)
		}
		if hdr.Name == "manifest.json" {
			foundManifest = true
		}
	}
	_ = gz.Close()
	if !foundManifest {
		t.Fatalf("bundle missing manifest.json")
	}

	// 6. Chaos Simulator rule set -> clear via PUT.
	resp, raw = doReq(http.MethodPut, "/api/v2/projects/"+pid+"/chaos", map[string]any{
		"enabled":          true,
		"delay_ms":         50,
		"error_rate":       10,
		"error_status":     503,
		"duration_minutes": 5,
	}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set chaos status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodPut, "/api/v2/projects/"+pid+"/chaos", map[string]any{"enabled": false}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear chaos status=%d body=%s", resp.StatusCode, raw)
	}

	// 7. Team Onboarding Manifest (sld.team.yaml): export -> validate -> apply.
	resp, raw = doReq(http.MethodGet, "/api/v2/team/manifest", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("team export status=%d body=%s", resp.StatusCode, raw)
	}
	var exported struct {
		YAML string `json:"yaml"`
	}
	if err := json.Unmarshal(raw, &exported); err != nil || strings.Contains(exported.YAML, "keep-secret") {
		t.Fatalf("team export invalid or leaked secret: err=%v yaml=%s", err, exported.YAML)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/team/validate", map[string]any{"yaml": exported.YAML}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"valid":true`) {
		t.Fatalf("team validate status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/team/apply", map[string]any{
		"yaml":            exported.YAML,
		"dry_run":         true,
		"install_plugins": false,
		"clone_missing":   false,
	}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("team apply dry_run status=%d body=%s", resp.StatusCode, raw)
	}

	// 8. Failed Jobs & DLQ endpoint responds cleanly.
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/failed-jobs", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("failed-jobs status=%d body=%s", resp.StatusCode, raw)
	}

	// 9. OTel Trace Collector: generate sample trace + list via authenticated API.
	resp, raw = doReq(http.MethodPost, "/api/v2/otel/sample", nil, authHdr)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("otel sample status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodGet, "/api/v2/otel/traces", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "nextjs-web") {
		t.Fatalf("otel traces status=%d body=%s", resp.StatusCode, raw)
	}

	// 10. Local MCP Server: list_projects + get_otel_traces via JSON-RPC 2.0.
	resp, raw = doReq(http.MethodPost, "/api/v2/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_otel_traces",
			"arguments": map[string]any{"limit": 5},
		},
	}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "nextjs-web") {
		t.Fatalf("mcp get_otel_traces status=%d body=%s", resp.StatusCode, raw)
	}

	// 11. SQL Query & N+1 Profiler responds cleanly.
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/sql-profiler", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sql-profiler status=%d body=%s", resp.StatusCode, raw)
	}

	// 12. Phase P2: One-Click Debug & Profiler runtime config.
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/runtime", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"debug_mode"`) {
		t.Fatalf("runtime get status=%d body=%s", resp.StatusCode, raw)
	}

	// 13. Phase P2: Full-Stack Time-Travel Snapshots create -> list -> restore -> delete.
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/snapshots", map[string]any{
		"label":           "E2E Checkpoint",
		"include_db":      false,
		"include_redis":   false,
		"include_storage": false,
		"include_env":     true,
	}, authHdr)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("snapshot create status=%d body=%s", resp.StatusCode, raw)
	}
	var createdSnap struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &createdSnap); err != nil || createdSnap.ID == "" {
		t.Fatalf("snapshot create response invalid: err=%v raw=%s", err, raw)
	}
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/snapshots", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), createdSnap.ID) {
		t.Fatalf("snapshot list status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/snapshots/"+createdSnap.ID+"/restore", map[string]any{
		"restore_db":      false,
		"restore_redis":   false,
		"restore_storage": false,
		"restore_env":     true,
	}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot restore status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodDelete, "/api/v2/projects/"+pid+"/snapshots/"+createdSnap.ID, nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot delete status=%d body=%s", resp.StatusCode, raw)
	}

	// 14. Phase P2: Shareable Bug-Report Bundles (HTML + JSON) with secret redaction.
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/bug-report?format=html", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "SLD Bug Report") || strings.Contains(string(raw), "keep-secret") {
		t.Fatalf("bug-report html status=%d len=%d", resp.StatusCode, len(raw))
	}
	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/bug-report?format=json", nil, authHdr)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "keep-secret") {
		t.Fatalf("bug-report json status=%d body=%s", resp.StatusCode, raw)
	}

	// 15. Phase P3: Encrypted Team Env Vault keygen -> seal -> team apply unseal -> delete.
	resp, raw = doReq(http.MethodPost, "/api/v2/vault/keygen", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vault keygen status=%d body=%s", resp.StatusCode, raw)
	}
	var vk struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &vk); err != nil || !strings.HasPrefix(vk.Key, "sld_vault_") {
		t.Fatalf("unexpected vault keygen: %s", raw)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/vault/seal", map[string]any{
		"passphrase": vk.Key,
		"secrets":    map[string]string{"TEAM_API_KEY": "secret-team-val-99"},
	}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vault seal status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/team/apply", map[string]any{
		"yaml":             exported.YAML,
		"dry_run":          false,
		"install_plugins":  false,
		"clone_missing":    false,
		"vault_passphrase": vk.Key,
		"unseal_vaults":    true,
	}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"kind":"vault"`) {
		t.Fatalf("team apply vault unseal status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodDelete, "/api/v2/projects/"+pid+"/vault", nil, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vault delete status=%d body=%s", resp.StatusCode, raw)
	}

	// 16. Phase P3: Staging-to-Local Anonymized DB Pull validates bad DSN cleanly.
	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/db/pull/preview", map[string]any{
		"dsn": "http://invalid-scheme/db",
	}, authHdr)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid staging dsn, got %d: %s", resp.StatusCode, raw)
	}

	// 17. Phase P4: Live Service Dependency Topology Map responds with router + project nodes.
	resp, raw = doReq(http.MethodGet, "/api/v2/topology", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"infra:router"`) {
		t.Fatalf("topology status=%d body=%s", resp.StatusCode, raw)
	}

	// 18. Phase P4: Container & Dependency Security Radar responds with score & findings.
	resp, raw = doReq(http.MethodGet, "/api/v2/security/radar", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"score"`) {
		t.Fatalf("security radar status=%d body=%s", resp.StatusCode, raw)
	}

	// 19. Phase P4: Desktop Tray & Quick Launcher endpoint responds with project list.
	resp, raw = doReq(http.MethodGet, "/api/v2/launcher", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"quick_links"`) {
		t.Fatalf("launcher status=%d body=%s", resp.StatusCode, raw)
	}

	// 20. Phase P5: Spatie Ray protocol lock lifecycle + DB Studio Pro + Structured Logs + REPL + Share Access Gate.
	resp, raw = doReq(http.MethodPost, "/api/ray", map[string]any{
		"uuid": "e2e-ray-lock",
		"payloads": []map[string]any{{
			"type":    "create_lock",
			"content": map[string]any{"name": "e2e-lock-1"},
			"origin":  map[string]any{"file": "/app/index.php", "line_number": 7},
		}},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/ray status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodGet, "/api/ray/locks/e2e-lock-1", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"active":true`) {
		t.Fatalf("GET /api/ray/locks/e2e-lock-1 status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doReq(http.MethodPost, "/api/v2/dumps/locks/e2e-lock-1/release", map[string]any{"stop_execution": false}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("release ray lock status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/db/commit-edits", map[string]any{
		"preview": true,
		"engine":  "mysql",
		"operations": []map[string]any{{
			"op":    "update",
			"table": "users",
			"set":   map[string]any{"name": "SLD"},
			"where": map[string]any{"id": 1},
		}},
	}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "START TRANSACTION;") {
		t.Fatalf("db commit-edits preview status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doReq(http.MethodGet, "/api/v2/projects/"+pid+"/app-logs", nil, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"entries"`) {
		t.Fatalf("app-logs status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doReq(http.MethodPost, "/api/v2/projects/"+pid+"/repl/snippets", map[string]any{
		"name": "E2E Check",
		"mode": "php",
		"code": "echo 1+1;",
	}, authHdr)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("repl snippet save status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doReq(http.MethodPut, "/api/share/config", map[string]any{
		"site":            "demo",
		"mode":            "quick",
		"basic_auth_user": "client",
		"basic_auth_pass": "pass123",
		"ip_allowlist":    []string{"203.0.113.10"},
		"custom_headers":  map[string]string{"X-SLD-Gate": "1"},
	}, authHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"has_basic_auth":true`) || strings.Contains(string(raw), "pass123") {
		t.Fatalf("share access gate status=%d body=%s", resp.StatusCode, raw)
	}
}

