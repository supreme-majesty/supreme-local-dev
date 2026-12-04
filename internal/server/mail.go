package server

// Integrated Mail Inbox: proxies Mailpit's REST API so the dashboard can
// display captured emails, HTML/text previews, headers, raw EML, attachments,
// and unread badges without leaving SLD.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var safeMailIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func (s *Server) registerMail(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/mail/summary", s.handleMailSummary)
	mux.HandleFunc("GET /api/v2/mail/messages", s.handleMailMessages)
	mux.HandleFunc("GET /api/v2/mail/messages/{id}", s.handleMailMessage)
	mux.HandleFunc("GET /api/v2/mail/messages/{id}/raw", s.handleMailRaw)
	mux.HandleFunc("GET /api/v2/mail/messages/{id}/attachment/{partId}", s.handleMailAttachment)
	mux.HandleFunc("PUT /api/v2/mail/read", s.handleMailSetRead)
	mux.HandleFunc("DELETE /api/v2/mail/messages", s.handleMailDelete)
}

func (s *Server) mailpitBases() []string {
	if s.mailpitURL != "" {
		return []string{strings.TrimRight(s.mailpitURL, "/")}
	}
	if envURL := strings.TrimSpace(os.Getenv("SLD_MAILPIT_URL")); envURL != "" {
		return []string{strings.TrimRight(envURL, "/")}
	}
	if s.opts.Env.InContainer() {
		host := strings.TrimSpace(os.Getenv("MAIL_HOST"))
		if host == "" {
			host = "mailpit"
		}
		bases := []string{fmt.Sprintf("http://%s:8025", host)}
		if host != "sld-plugin-mailpit" {
			bases = append(bases, "http://sld-plugin-mailpit:8025")
		}
		bases = append(bases, "http://host.docker.internal:8025")
		return bases
	}
	return []string{"http://127.0.0.1:8025"}
}

func mailpitWebURL() string {
	port := strings.TrimSpace(os.Getenv("MAILPIT_UI_PORT"))
	if port == "" {
		port = "8025"
	}
	return "http://localhost:" + port
}

func (s *Server) mailpitDo(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for _, base := range s.mailpitBases() {
		var rdr io.Reader
		if len(body) > 0 {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, rdr)
		if err != nil {
			lastErr = err
			continue
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err == nil {
			return resp, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("mailpit is unavailable")
	}
	return nil, lastErr
}

func (s *Server) handleMailSummary(w http.ResponseWriter, r *http.Request) {
	resp, err := s.mailpitDo(r.Context(), http.MethodGet, "/api/v1/messages?limit=1", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"available": false,
			"total":     0,
			"unread":    0,
			"web_url":   mailpitWebURL(),
		})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]any{
			"available": false,
			"total":     0,
			"unread":    0,
			"web_url":   mailpitWebURL(),
		})
		return
	}
	var data struct {
		Total  int `json:"total"`
		Unread int `json:"unread"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data)
	writeJSON(w, http.StatusOK, map[string]any{
		"available": true,
		"total":     data.Total,
		"unread":    data.Unread,
		"web_url":   mailpitWebURL(),
	})
}

func (s *Server) handleMailMessages(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 200 {
		limit = n
	}
	start := 0
	if n, err := strconv.Atoi(r.URL.Query().Get("start")); err == nil && n >= 0 {
		start = n
	}
	query := strings.TrimSpace(r.URL.Query().Get("query"))

	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("start", strconv.Itoa(start))
	endpoint := "/api/v1/messages?" + params.Encode()
	if query != "" {
		params.Set("query", query)
		endpoint = "/api/v1/search?" + params.Encode()
	}

	resp, err := s.mailpitDo(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"available": false,
			"total":     0,
			"unread":    0,
			"messages":  []any{},
			"web_url":   mailpitWebURL(),
		})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("mailpit returned HTTP %d", resp.StatusCode))
		return
	}

	var payload map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		writeError(w, http.StatusBadGateway, "invalid response from mailpit")
		return
	}
	payload["available"] = true
	payload["web_url"] = mailpitWebURL()
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleMailMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !safeMailIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	resp, err := s.mailpitDo(r.Context(), http.MethodGet, "/api/v1/message/"+url.PathEscape(id), nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "mailpit is unavailable: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		writeError(w, http.StatusNotFound, "message not found")
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("mailpit returned HTTP %d", resp.StatusCode))
		return
	}
	var msg map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&msg); err != nil {
		writeError(w, http.StatusBadGateway, "invalid message from mailpit")
		return
	}

	// Best-effort attach headers map so the dashboard shows full email headers in one request.
	if hResp, err := s.mailpitDo(r.Context(), http.MethodGet, "/api/v1/message/"+url.PathEscape(id)+"/headers", nil); err == nil {
		defer hResp.Body.Close()
		if hResp.StatusCode == http.StatusOK {
			var hdrs map[string][]string
			if json.NewDecoder(io.LimitReader(hResp.Body, 2<<20)).Decode(&hdrs) == nil {
				msg["Headers"] = hdrs
			}
		}
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleMailRaw(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !safeMailIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	resp, err := s.mailpitDo(r.Context(), http.MethodGet, "/api/v1/message/"+url.PathEscape(id)+"/raw", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "mailpit is unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		writeError(w, http.StatusNotFound, "message not found")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

func (s *Server) handleMailAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	partID := r.PathValue("partId")
	if !safeMailIDRe.MatchString(id) || !safeMailIDRe.MatchString(partID) {
		writeError(w, http.StatusBadRequest, "invalid message or attachment id")
		return
	}
	resp, err := s.mailpitDo(r.Context(), http.MethodGet, "/api/v1/message/"+url.PathEscape(id)+"/part/"+url.PathEscape(partID), nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "mailpit is unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	// Attachments come from whatever the apps send, and are served on the
	// dashboard's origin: always download them (never render inline), and
	// sandbox the response so an HTML/SVG part cannot run script here.
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Disposition", attachmentDisposition(resp.Header.Get("Content-Disposition"), partID))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 64<<20))
}

func (s *Server) handleMailSetRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs  []string `json:"ids"`
		Read bool     `json:"read"`
		All  bool     `json:"all"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	// Mailpit treats an empty ID list as "every message"; only do that when asked.
	if len(req.IDs) == 0 && !req.All {
		writeError(w, http.StatusBadRequest, `give message "ids", or "all": true for every message`)
		return
	}
	if req.All {
		req.IDs = nil
	}
	payload, _ := json.Marshal(map[string]any{"IDs": req.IDs, "Read": req.Read})
	resp, err := s.mailpitDo(r.Context(), http.MethodPut, "/api/v1/messages", payload)
	if err != nil {
		writeError(w, http.StatusBadGateway, "mailpit is unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("mailpit returned HTTP %d", resp.StatusCode))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleMailDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	// Mailpit deletes every message when given no IDs, so a missing, empty or
	// malformed body must never get that far: clearing needs "all": true.
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.IDs) == 0 && !req.All {
		writeError(w, http.StatusBadRequest, `give message "ids", or "all": true to clear the inbox`)
		return
	}
	var body []byte
	if !req.All {
		body, _ = json.Marshal(map[string]any{"IDs": req.IDs})
	}
	resp, err := s.mailpitDo(r.Context(), http.MethodDelete, "/api/v1/messages", body)
	if err != nil {
		writeError(w, http.StatusBadGateway, "mailpit is unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("mailpit returned HTTP %d", resp.StatusCode))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}


// attachmentDisposition turns Mailpit's Content-Disposition (which may be
// "inline") into "attachment", keeping the original file name when it has one.
func attachmentDisposition(upstream, partID string) string {
	name := ""
	if _, params, err := mime.ParseMediaType(upstream); err == nil {
		name = strings.TrimSpace(params["filename"])
	}
	if name == "" {
		name = "attachment-" + partID
	}
	if d := mime.FormatMediaType("attachment", map[string]string{"filename": name}); d != "" {
		return d
	}
	return fmt.Sprintf(`attachment; filename="attachment-%s"`, partID)
}
