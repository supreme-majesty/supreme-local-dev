package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestComputeWebhookSignatures(t *testing.T) {
	fixedTime := time.Unix(1700000000, 0).UTC()
	body := `{"event":"charge.success","data":{"amount":5000}}`
	secret := "whsec_test_123"

	// Paystack (HMAC-SHA512 hex)
	hdr, val, err := computeWebhookSignature(WebhookSignConfig{Provider: "paystack", Secret: secret}, body, fixedTime)
	if err != nil {
		t.Fatalf("paystack: %v", err)
	}
	mac512 := hmac.New(sha512.New, []byte(secret))
	mac512.Write([]byte(body))
	wantPaystack := hex.EncodeToString(mac512.Sum(nil))
	if hdr != "X-Paystack-Signature" || val != wantPaystack {
		t.Fatalf("paystack mismatch: got %s=%s, want %s", hdr, val, wantPaystack)
	}

	// Stripe (t=<ts>,v1=<HMAC-SHA256 hex of ts.body>)
	hdr, val, err = computeWebhookSignature(WebhookSignConfig{Provider: "stripe", Secret: secret}, body, fixedTime)
	if err != nil {
		t.Fatalf("stripe: %v", err)
	}
	mac256 := hmac.New(sha256.New, []byte(secret))
	mac256.Write([]byte("1700000000." + body))
	wantStripe := "t=1700000000,v1=" + hex.EncodeToString(mac256.Sum(nil))
	if hdr != "Stripe-Signature" || val != wantStripe {
		t.Fatalf("stripe mismatch: got %s=%s, want %s", hdr, val, wantStripe)
	}

	// GitHub (sha256=<hex>)
	hdr, val, err = computeWebhookSignature(WebhookSignConfig{Provider: "github", Secret: secret}, body, fixedTime)
	if err != nil {
		t.Fatalf("github: %v", err)
	}
	macGH := hmac.New(sha256.New, []byte(secret))
	macGH.Write([]byte(body))
	wantGH := "sha256=" + hex.EncodeToString(macGH.Sum(nil))
	if hdr != "X-Hub-Signature-256" || val != wantGH {
		t.Fatalf("github mismatch: got %s=%s, want %s", hdr, val, wantGH)
	}

	// Shopify (base64)
	hdr, val, err = computeWebhookSignature(WebhookSignConfig{Provider: "shopify", Secret: secret}, body, fixedTime)
	if err != nil {
		t.Fatalf("shopify: %v", err)
	}
	wantShopify := base64.StdEncoding.EncodeToString(macGH.Sum(nil))
	if hdr != "X-Shopify-Hmac-Sha256" || val != wantShopify {
		t.Fatalf("shopify mismatch: got %s=%s, want %s", hdr, val, wantShopify)
	}

	// Custom header
	hdr, val, err = computeWebhookSignature(WebhookSignConfig{Provider: "custom", Header: "X-My-Sig", Secret: secret}, body, fixedTime)
	if err != nil || hdr != "X-My-Sig" || val != hex.EncodeToString(macGH.Sum(nil)) {
		t.Fatalf("custom mismatch: hdr=%s val=%s err=%v", hdr, val, err)
	}

	// Missing secret rejected
	if _, _, err := computeWebhookSignature(WebhookSignConfig{Provider: "stripe"}, body, fixedTime); err == nil {
		t.Fatal("expected error when secret is missing")
	}
}

func TestAPILabSavedRequestsAndSignedReplay(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"billing/.git/HEAD":        "x",
		"billing/Dockerfile":       "FROM nginx:alpine\n",
		"billing/index.html":       "ok",
		"billing/.sld/config.yaml": "version: 2\nname: billing\napps:\n  api:\n    runtime: static\n    domain: billing.test\n",
	})

	// Fake upstream router that records received signature header.
	var gotSig string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Hub-Signature-256")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(dataDir), Workspaces: []string{ws}})
	srv.xrayReplayURL = upstream.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Save a request
	saveBody := `{
		"name": "GitHub push webhook",
		"project": "billing",
		"host": "billing.test",
		"method": "POST",
		"uri": "/webhooks/github",
		"content_type": "application/json",
		"body": "{\"ref\":\"refs/heads/main\"}",
		"sign": {"provider": "github", "secret": "topsecret"}
	}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/requests", strings.NewReader(saveBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("save request: %d %s", rec.Code, rec.Body.String())
	}
	var saved SavedRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatalf("decode saved: %v %+v", err, saved)
	}

	// 1b. Forged unknown ID is rejected with 404 (cannot bypass cap or inject path chars).
	forgedRec := httptest.NewRecorder()
	mux.ServeHTTP(forgedRec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/requests", strings.NewReader(`{"id":"../bad","name":"x","host":"billing.test","method":"GET","uri":"/"}`)))
	if forgedRec.Code != http.StatusNotFound {
		t.Fatalf("forged id: expected 404, got %d %s", forgedRec.Code, forgedRec.Body.String())
	}

	// 1c. Invalid webhook signature provider is rejected with 400.
	badProvRec := httptest.NewRecorder()
	mux.ServeHTTP(badProvRec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/requests", strings.NewReader(`{"name":"x","host":"billing.test","method":"POST","uri":"/","sign":{"provider":"bogus","secret":"s"}}`)))
	if badProvRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid provider: expected 400, got %d %s", badProvRec.Code, badProvRec.Body.String())
	}

	// 2. List saved requests
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v2/xray/requests?project=billing", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("list: %d", listRec.Code)
	}
	var items []SavedRequest
	_ = json.Unmarshal(listRec.Body.Bytes(), &items)
	if len(items) != 1 || items[0].ID != saved.ID {
		t.Fatalf("expected 1 saved request, got %+v", items)
	}

	// 3. Replay with GitHub HMAC signature
	replayPayload, _ := json.Marshal(map[string]any{
		"host":         "billing.test",
		"method":       "POST",
		"uri":          "/webhooks/github",
		"content_type": "application/json",
		"body":         `{"ref":"refs/heads/main"}`,
		"sign":         map[string]string{"provider": "github", "secret": "topsecret"},
	})
	repRec := httptest.NewRecorder()
	mux.ServeHTTP(repRec, httptest.NewRequest(http.MethodPost, "/api/v2/xray/replay", bytes.NewReader(replayPayload)))
	if repRec.Code != http.StatusOK {
		t.Fatalf("signed replay: %d %s", repRec.Code, repRec.Body.String())
	}
	if !strings.HasPrefix(gotSig, "sha256=") || len(gotSig) != len("sha256=")+64 {
		t.Fatalf("expected valid X-Hub-Signature-256 on upstream, got %q", gotSig)
	}
	var repResp map[string]any
	_ = json.Unmarshal(repRec.Body.Bytes(), &repResp)
	if repResp["signed_header"] != "X-Hub-Signature-256" || repResp["signed_value"] != gotSig {
		t.Fatalf("expected signed header in response, got %v", repResp)
	}

	// 4. Delete saved request
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v2/xray/requests/"+saved.ID, nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", delRec.Code, delRec.Body.String())
	}
	listRec2 := httptest.NewRecorder()
	mux.ServeHTTP(listRec2, httptest.NewRequest(http.MethodGet, "/api/v2/xray/requests", nil))
	var items2 []SavedRequest
	_ = json.Unmarshal(listRec2.Body.Bytes(), &items2)
	if len(items2) != 0 {
		t.Fatalf("expected 0 items after delete, got %d", len(items2))
	}
}

