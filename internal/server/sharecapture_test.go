package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestShareProxyConfigCaptureOffUnchanged(t *testing.T) {
	// Capture off must produce exactly the old config, so existing share
	// proxies keep their hash and are not recreated by this change.
	off := shareProxyConfigWithCapture("app.test", 80, 443, false)
	if off != shareProxyConfig("app.test", 80, 443) {
		t.Fatal("capture-off config differs from shareProxyConfig")
	}
	if strings.Contains(off, "sld_capture") || strings.Contains(off, "client_body_buffer_size") {
		t.Errorf("capture-off config must not log bodies:\n%s", off)
	}
}

func TestShareProxyConfigCaptureOn(t *testing.T) {
	on := shareProxyConfigWithCapture("app.test", 80, 443, true)
	for _, want := range []string{
		"map $request_method $sld_capture {",
		"GET 0;",
		"log_format sld_capture escape=json",
		`"body":"$request_body"`,
		`"stripe-signature":"$http_stripe_signature"`,
		`"x-paystack-signature":"$http_x_paystack_signature"`,
		"client_body_buffer_size 1m;",
		"access_log /dev/stdout sld_capture if=$sld_capture;",
	} {
		if !strings.Contains(on, want) {
			t.Errorf("capture config missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(on), "authorization") || strings.Contains(on, "$http_cookie") {
		t.Error("capture must not log credentials (Authorization, cookies)")
	}
	// map and log_format are http-level directives: they must precede the server block.
	if strings.Index(on, "log_format") > strings.Index(on, "server {") {
		t.Error("log_format must come before the server block")
	}
}

func TestParseCaptureLine(t *testing.T) {
	line := `{"sld_capture":1,"time":"2026-12-02T10:00:00+00:00","method":"POST","uri":"/webhooks/stripe?x=1",` +
		`"status":"200","duration":"0.042","public_host":"abc.trycloudflare.com","content_type":"application/json",` +
		`"content_length":"27","user_agent":"Stripe/1.0","body":"{\"type\":\"charge.succeeded\"}",` +
		`"headers":{"stripe-signature":"t=1,v1=abc","x-paystack-signature":""}}`
	c, ok := parseCaptureLine([]byte(line), "shop", "shop.test")
	if !ok {
		t.Fatal("line not parsed")
	}
	if c.Method != "POST" || c.URI != "/webhooks/stripe?x=1" || c.Status != 200 || c.DurationMs != 42 {
		t.Errorf("capture = %+v", c)
	}
	if c.Body != `{"type":"charge.succeeded"}` || c.BodyBytes != 27 || c.BodyTruncated {
		t.Errorf("body = %q (%d bytes, truncated=%v)", c.Body, c.BodyBytes, c.BodyTruncated)
	}
	if c.Headers["stripe-signature"] != "t=1,v1=abc" {
		t.Errorf("headers = %v", c.Headers)
	}
	if _, present := c.Headers["x-paystack-signature"]; present {
		t.Error("empty headers should be dropped")
	}
	if c.Site != "shop" || c.Domain != "shop.test" || c.PublicHost != "abc.trycloudflare.com" {
		t.Errorf("site/domain = %+v", c)
	}

	big := strings.Replace(line, `"body":"{\"type\":\"charge.succeeded\"}"`, `"body":""`, 1)
	big = strings.Replace(big, `"content_length":"27"`, `"content_length":"5000000"`, 1)
	if c, _ := parseCaptureLine([]byte(big), "shop", "shop.test"); !c.BodyTruncated {
		t.Error("a large body that nginx did not buffer should be marked truncated")
	}

	for _, other := range []string{
		`2026/12/02 10:00:00 [notice] 1#1: start worker processes`,
		`{"level":"info"}`,
		``,
	} {
		if _, ok := parseCaptureLine([]byte(other), "s", "d"); ok {
			t.Errorf("non-capture line parsed: %q", other)
		}
	}
}

func TestCaptureStoreRingAndFilter(t *testing.T) {
	cs := &captureStore{}
	for i := 0; i < maxShareCaptures+5; i++ {
		site := "a"
		if i%2 == 1 {
			site = "b"
		}
		cs.add(shareCapture{Site: site, URI: fmt.Sprint("/", i)})
	}
	all := cs.list("")
	if len(all) != maxShareCaptures {
		t.Fatalf("kept %d, want %d", len(all), maxShareCaptures)
	}
	if all[0].URI != fmt.Sprint("/", maxShareCaptures+4) {
		t.Errorf("newest first: got %s", all[0].URI)
	}
	for _, c := range cs.list("b") {
		if c.Site != "b" {
			t.Fatalf("filter leaked %+v", c)
		}
	}
	cs.clear("a")
	if len(cs.list("a")) != 0 || len(cs.list("b")) == 0 {
		t.Error("clear(site) must only drop that site")
	}
	cs.clear("")
	if len(cs.list("")) != 0 {
		t.Error("clear() must drop everything")
	}
}

func TestScanCaptureLinesSkipsOverlongLines(t *testing.T) {
	long := strings.Repeat("x", 5000)
	input := "first\n" + long + "\nsecond\n\nlast-without-newline"
	var got []string
	if err := scanCaptureLines(strings.NewReader(input), 100, func(l []byte) { got = append(got, string(l)) }); err != nil {
		t.Fatal(err)
	}
	want := []string{"first", "second", "", "last-without-newline"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("lines = %q, want %q (an overlong line must be skipped, not end the scan)", got, want)
	}
}
