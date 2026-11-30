package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestParseAccessLog(t *testing.T) {
	// Lines as Traefik v3.6 writes them with orchestrate.RouterStaticConfig.
	routed := `{"ClientAddr":"127.0.0.1:56360","ClientHost":"127.0.0.1","DownstreamContentSize":19,"DownstreamStatus":404,"Duration":6200874,"OriginDuration":6103141,"OriginStatus":404,"RequestHost":"t.localhost","RequestMethod":"GET","RequestPath":"/hello?x=1","RequestScheme":"http","RouterName":"t@file","StartUTC":"2026-11-21T03:23:48.727348384Z","entryPointName":"web","level":"info","msg":"","request_User-Agent":"probe-agent","time":"2026-11-21T03:23:48Z"}`
	tunneled := `{"ClientHost":"172.18.0.5","DownstreamContentSize":42,"DownstreamStatus":200,"Duration":9100000,"OriginDuration":8000000,"RequestHost":"pos.test","RequestMethod":"POST","RequestPath":"/api/paystack/webhook","RequestScheme":"http","StartUTC":"2026-11-30T07:00:00Z","entryPointName":"web","request_User-Agent":"Paystack/1.0","request_X-Forwarded-Host":"pos-dev.example.com","request_Cf-Ray":"89abcd-ACC","request_Content-Type":"application/json"}`
	internal := `{"ClientHost":"127.0.0.1","DownstreamStatus":404,"Duration":96967,"RequestHost":"t.localhost","RequestMethod":"GET","RequestPath":"/hello?x=1","StartUTC":"2026-11-21T03:23:48.729292538Z","entryPointName":"traefik","level":"info"}`
	traefikLog := `{"level":"error","error":"x","time":"2026-11-21T03:23:30Z","message":"Command error"}`

	e, ok := parseAccessLog([]byte(routed))
	if !ok {
		t.Fatal("routed request not parsed")
	}
	if e.Host != "t.localhost" || e.Method != "GET" || e.URI != "/hello?x=1" || e.Status != 404 || e.BodyBytes != 19 ||
		e.Agent != "probe-agent" || e.Scheme != "http" || e.RemoteAddr != "127.0.0.1" || e.Source != "local" {
		t.Errorf("entry = %+v", e)
	}
	if e.Latency != "0.006201" || e.UpstreamLatency != "0.006103" {
		t.Errorf("latency = %s / %s", e.Latency, e.UpstreamLatency)
	}

	te, ok := parseAccessLog([]byte(tunneled))
	if !ok {
		t.Fatal("tunneled request not parsed")
	}
	if te.Source != "tunnel" || te.PublicHost != "pos-dev.example.com" || te.ContentType != "application/json" {
		t.Errorf("tunneled entry = %+v", te)
	}

	for name, line := range map[string]string{"internal hop": internal, "traefik log": traefikLog, "text": "time=x level=info", "empty": ""} {
		if _, ok := parseAccessLog([]byte(line)); ok {
			t.Errorf("%s must be skipped", name)
		}
	}
}

func TestXRayReplaySSRFGuardAndForwarding(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"pos/.git/HEAD":        "x",
		"pos/Dockerfile":       "FROM nginx:alpine\n",
		"pos/index.html":       "ok",
		"pos/.sld/config.yaml": "version: 2\nname: pos\napps:\n  web:\n    runtime: static\n    domain: pos.test\n",
	})

	var gotHost, gotMethod, gotPath, gotProto, gotFwdHost, gotSig, gotBody string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotProto = r.Header.Get("X-Forwarded-Proto")
		gotFwdHost = r.Header.Get("X-Forwarded-Host")
		gotSig = r.Header.Get("X-Paystack-Signature")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"received":true}`))
	}))
	defer router.Close()

	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{ws}, Version: "test"})
	srv.xrayReplayURL = router.URL
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/xray/replay", strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// SSRF guard: reject unknown / external hosts.
	if rec := call(`{"host":"evil.example.com","method":"GET","uri":"/"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown host = %d (%s), want 403", rec.Code, rec.Body)
	}
	// Reject scheme-relative URI tricks.
	if rec := call(`{"host":"pos.test","method":"GET","uri":"//evil.example.com/steal"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("scheme-relative uri = %d (%s), want 400", rec.Code, rec.Body)
	}

	// Valid replay against known SLD domain.
	rec := call(`{"host":"pos.test","method":"POST","uri":"/api/paystack/webhook?live=0","scheme":"https","public_host":"pos-dev.example.com","content_type":"application/json","body":"{\"event\":\"charge.success\"}","headers":{"X-Paystack-Signature":"sig123"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("replay = %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Status      int    `json:"status"`
		BodyPreview string `json:"body_preview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != http.StatusCreated || out.BodyPreview != `{"received":true}` {
		t.Errorf("replay response = %+v", out)
	}
	if gotHost != "pos.test" || gotMethod != "POST" || gotPath != "/api/paystack/webhook?live=0" ||
		gotProto != "https" || gotFwdHost != "pos-dev.example.com" || gotSig != "sig123" || gotBody != `{"event":"charge.success"}` {
		t.Errorf("upstream got host=%q method=%q path=%q proto=%q fwd=%q sig=%q body=%q",
			gotHost, gotMethod, gotPath, gotProto, gotFwdHost, gotSig, gotBody)
	}
}
