package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	savedRequestsFileName = "saved-requests.json"
	maxSavedRequests      = 200
)

var errSavedRequestNotFound = errors.New("saved request not found")

// WebhookSignConfig describes an optional HMAC signature to attach when
// sending a webhook test request from X-Ray's API Lab.
type WebhookSignConfig struct {
	Provider string `json:"provider,omitempty"` // "", "none", "paystack", "stripe", "github", "shopify", "custom"
	Header   string `json:"header,omitempty"`   // custom header name when Provider == "custom"
	Secret   string `json:"secret,omitempty"`   // shared webhook signing secret
}

// SavedRequest is a reusable API / webhook request stored in SLD's data dir.
type SavedRequest struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Project     string             `json:"project,omitempty"`
	Host        string             `json:"host"`
	Scheme      string             `json:"scheme,omitempty"`
	Method      string             `json:"method"`
	URI         string             `json:"uri"`
	ContentType string             `json:"content_type,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Body        string             `json:"body,omitempty"`
	Sign        *WebhookSignConfig `json:"sign,omitempty"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

type savedRequestStore struct {
	path  string
	mu    sync.Mutex
	items map[string]SavedRequest
}

func loadSavedRequests(dataDir string) (*savedRequestStore, error) {
	st := &savedRequestStore{
		path:  filepath.Join(dataDir, savedRequestsFileName),
		items: map[string]SavedRequest{},
	}
	data, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var list []SavedRequest
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", st.path, err)
	}
	for _, item := range list {
		if item.ID != "" {
			st.items[item.ID] = item
		}
	}
	return st, nil
}

func (st *savedRequestStore) list(project string) []SavedRequest {
	st.mu.Lock()
	defer st.mu.Unlock()
	filter := strings.ToLower(strings.TrimSpace(project))
	out := make([]SavedRequest, 0, len(st.items))
	for _, item := range st.items {
		if filter != "" && strings.ToLower(item.Project) != filter {
			continue
		}
		out = append(out, cloneSavedRequest(item))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (st *savedRequestStore) upsert(req SavedRequest) (SavedRequest, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if req.ID == "" {
		if len(st.items) >= maxSavedRequests {
			return SavedRequest{}, fmt.Errorf("maximum of %d saved requests reached", maxSavedRequests)
		}
		id, err := randomString(9)
		if err != nil {
			return SavedRequest{}, err
		}
		req.ID = id
	} else if _, exists := st.items[req.ID]; !exists {
		return SavedRequest{}, errSavedRequestNotFound
	}
	req.UpdatedAt = time.Now().UTC()
	st.items[req.ID] = cloneSavedRequest(req)
	if err := st.saveLocked(); err != nil {
		return SavedRequest{}, err
	}
	return cloneSavedRequest(req), nil
}

func (st *savedRequestStore) remove(id string) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.items[id]; !ok {
		return false, nil
	}
	delete(st.items, id)
	if err := st.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (st *savedRequestStore) saveLocked() error {
	list := make([]SavedRequest, 0, len(st.items))
	for _, item := range st.items {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func cloneSavedRequest(in SavedRequest) SavedRequest {
	out := in
	if len(in.Headers) > 0 {
		out.Headers = make(map[string]string, len(in.Headers))
		for k, v := range in.Headers {
			out.Headers[k] = v
		}
	}
	if in.Sign != nil {
		cp := *in.Sign
		out.Sign = &cp
	}
	return out
}

// computeWebhookSignature calculates a real provider-compatible HMAC signature
// header for webhook testing.
func computeWebhookSignature(cfg WebhookSignConfig, body string, now time.Time) (headerName, headerValue string, err error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" || provider == "none" {
		return "", "", nil
	}
	if cfg.Secret == "" {
		return "", "", errors.New("webhook signing secret is required")
	}
	switch provider {
	case "paystack":
		// Paystack signs raw JSON payload with HMAC-SHA512 hex.
		mac := hmac.New(sha512.New, []byte(cfg.Secret))
		mac.Write([]byte(body))
		return "X-Paystack-Signature", hex.EncodeToString(mac.Sum(nil)), nil
	case "stripe":
		// Stripe signs "<unix_timestamp>.<raw_body>" with HMAC-SHA256 hex.
		ts := strconv.FormatInt(now.UTC().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write([]byte(ts))
		mac.Write([]byte("."))
		mac.Write([]byte(body))
		return "Stripe-Signature", fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac.Sum(nil))), nil
	case "github":
		// GitHub signs raw payload with HMAC-SHA256 hex prefixed by "sha256=".
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write([]byte(body))
		return "X-Hub-Signature-256", "sha256=" + hex.EncodeToString(mac.Sum(nil)), nil
	case "shopify":
		// Shopify signs raw payload with HMAC-SHA256 base64.
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write([]byte(body))
		return "X-Shopify-Hmac-Sha256", base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
	case "custom":
		hdr := sanitizeHeaderValue(cfg.Header)
		if hdr == "" {
			hdr = "X-Webhook-Signature"
		}
		if blockedReplayHeaders[strings.ToLower(hdr)] {
			return "", "", fmt.Errorf("header %q is not allowed", hdr)
		}
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write([]byte(body))
		return hdr, hex.EncodeToString(mac.Sum(nil)), nil
	default:
		return "", "", fmt.Errorf("unsupported webhook signature provider %q", cfg.Provider)
	}
}

func (s *Server) registerAPILab(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/xray/requests", s.handleListSavedRequests)
	mux.HandleFunc("POST /api/v2/xray/requests", s.handleSaveRequest)
	mux.HandleFunc("DELETE /api/v2/xray/requests/{id}", s.handleDeleteSavedRequest)
	mux.HandleFunc("POST /api/v2/xray/sign", s.handleWebhookSign)
}

func (s *Server) handleListSavedRequests(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	writeJSON(w, http.StatusOK, s.savedReqs.list(project))
}

func (s *Server) handleSaveRequest(w http.ResponseWriter, r *http.Request) {
	var req SavedRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if len(req.Name) > 120 {
		writeError(w, http.StatusBadRequest, "name is too long (max 120 chars)")
		return
	}
	req.Host = hostOnly(req.Host)
	if req.Host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	req.Method = strings.ToUpper(strings.TrimSpace(req.Method))
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	if !allowedReplayMethods[req.Method] {
		writeError(w, http.StatusBadRequest, "unsupported HTTP method: "+req.Method)
		return
	}
	req.URI = strings.TrimSpace(req.URI)
	if req.URI == "" {
		req.URI = "/"
	}
	if !strings.HasPrefix(req.URI, "/") || strings.HasPrefix(req.URI, "//") {
		writeError(w, http.StatusBadRequest, "uri must start with /")
		return
	}
	req.Scheme = strings.ToLower(strings.TrimSpace(req.Scheme))
	if req.Scheme == "" {
		req.Scheme = "http"
	}
	if req.Scheme != "http" && req.Scheme != "https" {
		writeError(w, http.StatusBadRequest, "scheme must be http or https")
		return
	}
	if len(req.Headers) > 0 {
		clean := make(map[string]string, len(req.Headers))
		for k, v := range req.Headers {
			key := strings.TrimSpace(k)
			if key == "" || blockedReplayHeaders[strings.ToLower(key)] {
				continue
			}
			clean[key] = sanitizeHeaderValue(v)
		}
		req.Headers = clean
	}
	if req.Sign != nil {
		p := strings.ToLower(strings.TrimSpace(req.Sign.Provider))
		switch p {
		case "", "none":
			req.Sign = nil
		case "paystack", "stripe", "github", "shopify":
			req.Sign.Provider = p
			req.Sign.Header = ""
		case "custom":
			req.Sign.Provider = p
			req.Sign.Header = sanitizeHeaderValue(req.Sign.Header)
			if req.Sign.Header != "" && blockedReplayHeaders[strings.ToLower(req.Sign.Header)] {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("header %q is not allowed", req.Sign.Header))
				return
			}
		default:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported webhook signature provider %q", req.Sign.Provider))
			return
		}
	}
	saved, err := s.savedReqs.upsert(req)
	if errors.Is(err, errSavedRequestNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteSavedRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	removed, err := s.savedReqs.remove(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "saved request not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleWebhookSign(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Header   string `json:"header"`
		Secret   string `json:"secret"`
		Body     string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	hdr, val, err := computeWebhookSignature(WebhookSignConfig{
		Provider: req.Provider,
		Header:   req.Header,
		Secret:   req.Secret,
	}, req.Body, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"header": hdr,
		"value":  val,
	})
}

