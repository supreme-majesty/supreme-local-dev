package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func dockerLogFrame(stream byte, msg string) []byte {
	var buf bytes.Buffer
	header := [8]byte{stream}
	binary.BigEndian.PutUint32(header[4:], uint32(len(msg)))
	buf.Write(header[:])
	buf.WriteString(msg)
	return buf.Bytes()
}

type shareFakeEngine struct {
	fakeEngine
	mu      sync.Mutex
	created []*reconcile.DesiredContainer
	logs    map[string][]byte
	status  map[string]string
}

func (e *shareFakeEngine) ListAllContainers(context.Context) ([]*reconcile.ActualContainer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*reconcile.ActualContainer(nil), e.containers...), nil
}

func (e *shareFakeEngine) CreateContainer(_ context.Context, d *reconcile.DesiredContainer) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := *d
	cp.Cmd = append([]string(nil), d.Cmd...)
	if d.Environment != nil {
		cp.Environment = map[string]string{}
		for k, v := range d.Environment {
			cp.Environment[k] = v
		}
	}
	e.created = append(e.created, &cp)
	id := "cid-" + d.Name
	st := "running"
	if e.status != nil && e.status[d.Name] != "" {
		st = e.status[d.Name]
	}
	e.containers = append(e.containers, &reconcile.ActualContainer{
		ID:     id,
		Name:   d.Name,
		Image:  d.Image,
		State:  st,
		Labels: d.Labels,
	})
	return id, nil
}

func (e *shareFakeEngine) RemoveContainer(_ context.Context, id string, _ bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.containers[:0]
	for _, c := range e.containers {
		if c.ID != id {
			out = append(out, c)
		}
	}
	e.containers = out
	return nil
}

func (e *shareFakeEngine) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.ID == id || c.Name == id {
			return types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:    c.ID,
					State: &types.ContainerState{Status: c.State, StartedAt: time.Now().UTC().Format(time.RFC3339Nano)},
				},
				Config: &container.Config{Labels: c.Labels},
			}, nil
		}
	}
	return types.ContainerJSON{}, os.ErrNotExist
}

func (e *shareFakeEngine) ContainerLogs(_ context.Context, id string, _ container.LogsOptions) (io.ReadCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if data, ok := e.logs[id]; ok {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	return io.NopCloser(strings.NewReader("")), nil
}

func TestShareProxyConfigStripsPortsAndSetsForwardedHeaders(t *testing.T) {
	cfg := shareProxyConfig("insightify-pos.localhost", 8888, 8443)

	for _, want := range []string{
		"proxy_set_header Host insightify-pos.localhost;",
		"proxy_set_header X-Forwarded-Host $host;",
		"proxy_set_header X-Forwarded-Proto https;",
		"proxy_set_header X-Forwarded-Port 443;",
		"proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;",
		`proxy_redirect ~^https?://insightify-pos\.localhost(?::\d+)?(.*)$ https://$host$1;`,
		"sub_filter 'http://insightify-pos.localhost:8888' 'https://$host';",
		"sub_filter 'https://insightify-pos.localhost:8443' 'https://$host';",
		`sub_filter 'https:\\/\\/insightify-pos.localhost:8443' 'https:\\/\\/$host';`,
		"sub_filter '//insightify-pos.localhost:8443' '//$host';",
		"sub_filter 'https://insightify-pos.localhost' 'https://$host';",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("shareProxyConfig missing %q\nfull config:\n%s", want, cfg)
		}
	}

	// Port-bearing rules MUST appear before portless rules so nginx strips the port.
	portIdx := strings.Index(cfg, "sub_filter 'https://insightify-pos.localhost:8443'")
	bareIdx := strings.Index(cfg, "sub_filter 'https://insightify-pos.localhost'")
	if portIdx < 0 || bareIdx < 0 || portIdx >= bareIdx {
		t.Errorf("port rule (idx=%d) must come before portless rule (idx=%d)", portIdx, bareIdx)
	}

	// Default ports (80/443) should not emit redundant :80 or :443 rules.
	defCfg := shareProxyConfig("shop.localhost", 80, 443)
	if strings.Contains(defCfg, ":80'") || strings.Contains(defCfg, ":443'") {
		t.Errorf("default ports should not emit explicit :80/:443 rules:\n%s", defCfg)
	}
}

func TestShareConfigAndNamedTunnelLifecycle(t *testing.T) {
	origPoll := sharePollInterval
	origWait := namedReadyWait
	sharePollInterval = 10 * time.Millisecond
	namedReadyWait = 300 * time.Millisecond
	t.Cleanup(func() {
		sharePollInterval = origPoll
		namedReadyWait = origWait
	})

	ws := t.TempDir()
	dataDir := t.TempDir()
	writeTree(t, ws, map[string]string{
		"pos/.git/HEAD":        "x",
		"pos/index.html":       "ok",
		"pos/.sld/config.yaml": "version: 2\nname: pos\napps:\n  web: {runtime: static}\n",
	})
	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(filepath.Join(ws, "pos"))
	if err != nil {
		t.Fatal(err)
	}

	eng := &shareFakeEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "app-1", Name: "sld-pos-web", State: "running", Labels: map[string]string{"com.supreme.sld.project": id.ID}},
			},
		},
		logs: map[string][]byte{
			"cid-sld-share-pos": dockerLogFrame(2, "2026-11-29T20:00:00Z INF Registered tunnel connection connIndex=0\n"),
		},
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{ws}, Version: "test"})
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

	// Reject bad named configs.
	for _, bad := range []string{
		`{"site":"pos","mode":"named","public_url":"http://pos.example.com","token":"abc"}`,
		`{"site":"pos","mode":"named","public_url":"https://pos.localhost","token":"abc"}`,
		`{"site":"pos","mode":"named","public_url":"https://pos.example.com/callback","token":"abc"}`,
		`{"site":"pos","mode":"named","public_url":"https://pos.example.com","token":""}`,
		`{"site":"pos","mode":"named","public_url":"https://pos.example.com","token":"bad token"}`,
	} {
		if rec := call("PUT", "/api/share/config", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d (%s), want 400", bad, rec.Code, rec.Body)
		}
	}

	// Save valid named tunnel config (normalizes bare domain to https://).
	const secretToken = "eyJhIjoiMTIzNCIsInQiOiI1Njc4IiwicyI6InNlY3JldCJ9"
	rec := call("PUT", "/api/share/config", `{"site":"pos","mode":"named","public_url":"pos-dev.example.com/","token":"`+secretToken+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid config = %d: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), secretToken) {
		t.Fatal("PUT /api/share/config leaked raw tunnel token in response")
	}
	var cfgView shareConfigView
	if err := json.Unmarshal(rec.Body.Bytes(), &cfgView); err != nil {
		t.Fatal(err)
	}
	if cfgView.Mode != shareModeNamed || cfgView.PublicURL != "https://pos-dev.example.com" || !cfgView.HasToken || cfgView.ServiceURL != "http://sld-share-pos-proxy:8080" {
		t.Fatalf("unexpected config view: %+v", cfgView)
	}

	// On Unix-like OSes, verify share-tunnels.json has 0600 permissions.
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(dataDir, "share-tunnels.json")); err == nil && st.Mode().Perm() != 0o600 {
			t.Errorf("share-tunnels.json mode = %o, want 0600", st.Mode().Perm())
		}
	}

	// GET /api/share/configs never leaks the raw token.
	cfgsRec := call("GET", "/api/share/configs", "")
	if cfgsRec.Code != http.StatusOK || strings.Contains(cfgsRec.Body.String(), secretToken) {
		t.Fatalf("GET /api/share/configs = %d (leaked=%v): %s", cfgsRec.Code, strings.Contains(cfgsRec.Body.String(), secretToken), cfgsRec.Body)
	}

	// Updating public_url without re-sending token preserves the saved token.
	rec = call("PUT", "/api/share/config", `{"site":"pos","mode":"named","public_url":"https://paystack.example.com"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("PUT update URL keeping token = %d: %s", rec.Code, rec.Body)
	}

	// Start named tunnel: cloudflared uses TUNNEL_TOKEN env var and `tunnel --no-autoupdate run`.
	startRec := call("POST", "/api/share/start", `{"site":"pos"}`)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /api/share/start = %d: %s", startRec.Code, startRec.Body)
	}
	if !strings.Contains(startRec.Body.String(), "https://paystack.example.com") || !strings.Contains(startRec.Body.String(), `"mode":"named"`) {
		t.Errorf("unexpected start response: %s", startRec.Body)
	}
	var foundCloudflared *reconcile.DesiredContainer
	for _, c := range eng.created {
		if c.Name == "sld-share-pos" {
			foundCloudflared = c
		}
	}
	if foundCloudflared == nil {
		t.Fatal("cloudflared container was not created")
	}
	if got := strings.Join(foundCloudflared.Cmd, " "); got != "tunnel --no-autoupdate run" {
		t.Errorf("cloudflared Cmd = %q, want 'tunnel --no-autoupdate run'", got)
	}
	if foundCloudflared.Environment["TUNNEL_TOKEN"] != secretToken {
		t.Errorf("TUNNEL_TOKEN env = %q, want saved token", foundCloudflared.Environment["TUNNEL_TOKEN"])
	}

	// Status reports mode=named and the configured public URL.
	stRec := call("GET", "/api/share/status", "")
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), `"mode":"named"`) || !strings.Contains(stRec.Body.String(), "https://paystack.example.com") {
		t.Errorf("GET /api/share/status = %d: %s", stRec.Code, stRec.Body)
	}

	// Bad tunnel token fails fast and cleans up both tunnel & proxy containers.
	_ = call("POST", "/api/share/stop", `{"site":"pos"}`)
	eng.logs["cid-sld-share-pos"] = dockerLogFrame(2, "ERR Provided Tunnel token is not valid\n")
	badStart := call("POST", "/api/share/start", `{"site":"pos"}`)
	if badStart.Code != http.StatusBadGateway || !strings.Contains(badStart.Body.String(), "rejected the tunnel token") {
		t.Fatalf("expected 502 on bad token, got %d: %s", badStart.Code, badStart.Body)
	}
	for _, c := range eng.containers {
		if c.Labels[shareLabel] == "pos" || c.Labels[shareProxyLabel] == "pos" {
			t.Errorf("container %s was not cleaned up after bad token", c.Name)
		}
	}
}

func TestSharePerAppTargetingInMultiAppProject(t *testing.T) {
	origPoll := sharePollInterval
	origWait := quickReadyWait
	sharePollInterval = 10 * time.Millisecond
	quickReadyWait = 300 * time.Millisecond
	t.Cleanup(func() {
		sharePollInterval = origPoll
		quickReadyWait = origWait
	})

	ws := t.TempDir()
	dataDir := t.TempDir()
	writeTree(t, ws, map[string]string{
		"tailorly/.git/HEAD":        "x",
		"tailorly/web/index.html":   "ok",
		"tailorly/api/index.html":   "ok",
		"tailorly/.sld/config.yaml": "version: 2\nname: tailorly\napps:\n  web:\n    runtime: static\n    path: web\n    domain: tailorly.test\n  api:\n    runtime: static\n    path: api\n    domain: api.tailorly.test\n",
	})
	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(filepath.Join(ws, "tailorly"))
	if err != nil {
		t.Fatal(err)
	}

	eng := &shareFakeEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "app-1", Name: "sld-tailorly-web", State: "running", Labels: map[string]string{"com.supreme.sld.project": id.ID}},
				{ID: "app-2", Name: "sld-tailorly-api", State: "running", Labels: map[string]string{"com.supreme.sld.project": id.ID}},
			},
		},
		logs: map[string][]byte{
			"cid-sld-share-tailorly":     dockerLogFrame(2, "INF https://web-one.trycloudflare.com\n"),
			"cid-sld-share-tailorly-api": dockerLogFrame(2, "INF https://api-two.trycloudflare.com\n"),
		},
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: env, Auth: auth, Workspaces: []string{ws}, Version: "test"})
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

	// GET /api/share/configs should list both primary and secondary app targets.
	cfgsRec := call("GET", "/api/share/configs", "")
	if cfgsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/configs = %d: %s", cfgsRec.Code, cfgsRec.Body)
	}
	var cfgs []shareConfigView
	if err := json.Unmarshal(cfgsRec.Body.Bytes(), &cfgs); err != nil {
		t.Fatal(err)
	}
	if len(cfgs) < 2 {
		t.Fatalf("expected 2 app configs for multi-app project, got %+v", cfgs)
	}

	// Share primary app (web) and secondary app (api) independently.
	rec1 := call("POST", "/api/share/start", `{"site":"tailorly"}`)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), "https://web-one.trycloudflare.com") {
		t.Fatalf("start primary = %d: %s", rec1.Code, rec1.Body)
	}
	rec2 := call("POST", "/api/share/start", `{"site":"tailorly/api"}`)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "https://api-two.trycloudflare.com") {
		t.Fatalf("start secondary = %d: %s", rec2.Code, rec2.Body)
	}

	// Status should show both active tunnels with distinct domains.
	stRec := call("GET", "/api/share/status", "")
	var tunnels []tunnelView
	if err := json.Unmarshal(stRec.Body.Bytes(), &tunnels); err != nil {
		t.Fatal(err)
	}
	if len(tunnels) != 2 {
		t.Fatalf("expected 2 active tunnels, got %+v", tunnels)
	}

	// Stopping tailorly/api must leave the primary tailorly tunnel running.
	stopRec := call("POST", "/api/share/stop", `{"site":"api.tailorly.test"}`)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop secondary by domain = %d: %s", stopRec.Code, stopRec.Body)
	}
	stRec2 := call("GET", "/api/share/status", "")
	tunnels = nil
	_ = json.Unmarshal(stRec2.Body.Bytes(), &tunnels)
	if len(tunnels) != 1 || tunnels[0].SiteName != "tailorly" {
		t.Fatalf("expected only primary tunnel remaining, got %+v", tunnels)
	}
}

func TestShareAccessGatePolicyAndNginxRendering(t *testing.T) {
	cfg := shareTunnelConfig{
		Mode:          shareModeQuick,
		Capture:       true,
		BasicAuthUser: "demo",
		BasicAuthPass: "s3cr3t!",
		IPAllowlist:   []string{"203.0.113.10", "198.51.100.0/24"},
		CustomHeaders: map[string]string{"X-SLD-Env": "preview"},
	}
	conf := shareProxyConfigFull("shop.test", 80, 443, cfg)
	if !strings.Contains(conf, "real_ip_header CF-Connecting-IP;") {
		t.Errorf("missing real_ip_header:\n%s", conf)
	}
	if !strings.Contains(conf, "allow 203.0.113.10;") || !strings.Contains(conf, "allow 198.51.100.0/24;") || !strings.Contains(conf, "deny all;") {
		t.Errorf("missing IP allowlist directives:\n%s", conf)
	}
	if !strings.Contains(conf, "location @sld_basic_auth") || !strings.Contains(conf, "error_page 401 = @sld_basic_auth;") || !strings.Contains(conf, `WWW-Authenticate 'Basic realm="SLD Share"'`) {
		t.Errorf("missing basic auth gate:\n%s", conf)
	}
	if !strings.Contains(conf, `proxy_set_header X-SLD-Env "preview";`) {
		t.Errorf("missing custom header:\n%s", conf)
	}

	// API validation & secret masking test.
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Reject invalid CIDR.
	if rec := call("PUT", "/api/share/config", `{"site":"shop","mode":"quick","ip_allowlist":["not-an-ip"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid CIDR should return 400, got %d: %s", rec.Code, rec.Body)
	}
	// Reject Host header override.
	if rec := call("PUT", "/api/share/config", `{"site":"shop","mode":"quick","custom_headers":{"Host":"evil.com"}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("Host header override should return 400, got %d", rec.Code)
	}
	// Save valid policy and confirm password is never echoed back.
	rec := call("PUT", "/api/share/config", `{"site":"shop","mode":"quick","basic_auth_user":"reviewer","basic_auth_pass":"topsecret","ip_allowlist":["203.0.113.5"],"custom_headers":{"X-Reviewer":"1"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save access gate = %d: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "topsecret") || !strings.Contains(rec.Body.String(), `"has_basic_auth":true`) {
		t.Fatalf("secret leaked or has_basic_auth missing: %s", rec.Body)
	}
}

