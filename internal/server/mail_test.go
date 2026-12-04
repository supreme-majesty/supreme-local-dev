package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestMailProxyEndpoints(t *testing.T) {
	var deletedIDs []string
	var markedRead bool
	deleteCalls := 0
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total":2,"unread":1,"messages":[{"ID":"m1","Subject":"Welcome","Read":false}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total":1,"unread":1,"messages":[{"ID":"m1","Subject":"Invoice for ` + r.URL.Query().Get("query") + `","Read":false}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/message/m1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ID":"m1","Subject":"Welcome","HTML":"<h1>Hi</h1>","Text":"Hi"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/message/m1/headers":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"X-Mailer":["Laravel"]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/message/m1/raw":
			_, _ = w.Write([]byte("Subject: Welcome\r\n\r\nHi"))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/messages":
			var body struct {
				Read bool `json:"Read"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			markedRead = body.Read
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/message/m1/part/2":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Disposition", `inline; filename="evil.html"`)
			_, _ = w.Write([]byte("<script>alert(1)</script>"))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/messages":
			deleteCalls++
			var body struct {
				IDs []string `json:"IDs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deletedIDs = body.IDs
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mp.Close()

	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	srv.mailpitURL = mp.URL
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

	// Summary
	rec := call("GET", "/api/v2/mail/summary", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unread":1`) || !strings.Contains(rec.Body.String(), `"available":true`) {
		t.Fatalf("summary = %d: %s", rec.Code, rec.Body)
	}

	// Search query routes through Mailpit /api/v1/search
	rec = call("GET", "/api/v2/mail/messages?query=pos", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Invoice for pos") {
		t.Fatalf("search = %d: %s", rec.Code, rec.Body)
	}

	// Full message combines body + headers
	rec = call("GET", "/api/v2/mail/messages/m1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("message = %d: %s", rec.Code, rec.Body)
	}
	var msg struct {
		HTML    string              `json:"HTML"`
		Headers map[string][]string `json:"Headers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &msg); err != nil || msg.HTML != "<h1>Hi</h1>" || len(msg.Headers["X-Mailer"]) == 0 || msg.Headers["X-Mailer"][0] != "Laravel" {
		t.Fatalf("unexpected decoded message: %+v (%v)", msg, err)
	}

	// Reject traversal id
	if rec := call("GET", "/api/v2/mail/messages/..%2Fsecret", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d, want 400", rec.Code)
	}

	// Raw EML
	rec = call("GET", "/api/v2/mail/messages/m1/raw", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Subject: Welcome") {
		t.Fatalf("raw = %d: %s", rec.Code, rec.Body)
	}

	// Mark read & delete
	if rec := call("PUT", "/api/v2/mail/read", `{"ids":["m1"],"read":true}`); rec.Code != http.StatusOK || !markedRead {
		t.Fatalf("mark read = %d (markedRead=%v): %s", rec.Code, markedRead, rec.Body)
	}
	if rec := call("DELETE", "/api/v2/mail/messages", `{"ids":["m1"]}`); rec.Code != http.StatusOK || len(deletedIDs) != 1 || deletedIDs[0] != "m1" {
		t.Fatalf("delete = %d (deletedIDs=%v): %s", rec.Code, deletedIDs, rec.Body)
	}

	// Clearing the inbox needs an explicit "all": a missing, empty or broken
	// body must never reach Mailpit (which deletes everything given no IDs).
	callsBefore := deleteCalls
	for _, bad := range []string{`{ids:`, ``, `{}`, `{"ids":[]}`} {
		if rec := call("DELETE", "/api/v2/mail/messages", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("delete with body %q = %d, want 400", bad, rec.Code)
		}
	}
	if deleteCalls != callsBefore {
		t.Fatalf("a rejected delete reached Mailpit %d time(s)", deleteCalls-callsBefore)
	}
	if rec := call("DELETE", "/api/v2/mail/messages", `{"all":true}`); rec.Code != http.StatusOK || deletedIDs != nil {
		t.Fatalf("clear all = %d (deletedIDs=%v): %s", rec.Code, deletedIDs, rec.Body)
	}
	if rec := call("PUT", "/api/v2/mail/read", `{"read":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("mark read without ids or all = %d, want 400", rec.Code)
	}
	if rec := call("PUT", "/api/v2/mail/read", `{"read":true,"all":true}`); rec.Code != http.StatusOK {
		t.Errorf("mark all read = %d: %s", rec.Code, rec.Body)
	}

	// Attachments always download, sandboxed, whatever Mailpit says.
	rec = call("GET", "/api/v2/mail/messages/m1/attachment/2", "")
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "evil.html") {
		t.Errorf("attachment disposition = %q", cd)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("attachment must be sandboxed, CSP = %q", csp)
	}

	// Graceful degradation when Mailpit is unreachable
	srv.mailpitURL = "http://127.0.0.1:1"
	rec = call("GET", "/api/v2/mail/summary", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) {
		t.Fatalf("unavailable summary = %d: %s", rec.Code, rec.Body)
	}
}

