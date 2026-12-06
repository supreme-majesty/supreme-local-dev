package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var soketiChannelRe = regexp.MustCompile(`^[a-zA-Z0-9_\-=@,.;:]{1,200}$`)

type soketiConfig struct {
	baseURL string
	wsURL   string
	appID   string
	appKey  string
	secret  string
}

func (s *Server) registerSoketi(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/soketi/overview", s.handleSoketiOverview)
	mux.HandleFunc("POST /api/v2/soketi/trigger", s.handleSoketiTrigger)
	mux.HandleFunc("GET /api/v2/soketi/stream", s.handleSoketiStream)
}

func (s *Server) resolveSoketi(ctx context.Context) (soketiConfig, error) {
	if s.soketiURL != "" {
		base := strings.TrimRight(s.soketiURL, "/")
		ws := strings.Replace(base, "http://", "ws://", 1)
		ws = strings.Replace(ws, "https://", "wss://", 1)
		return soketiConfig{
			baseURL: base,
			wsURL:   ws,
			appID:   "sld",
			appKey:  "sld-key",
			secret:  "sld-secret",
		}, nil
	}
	def, _ := findPlugin("soketi")
	c, err := s.pluginContainer(ctx, def)
	if err != nil {
		return soketiConfig{}, err
	}
	if c == nil || c.State != "running" {
		return soketiConfig{}, errors.New("Soketi plugin is not running — install & start it above")
	}
	var cfgEnv []string
	if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil && info.Config != nil {
		cfgEnv = info.Config.Env
	}
	appID := envValue(cfgEnv, "SOKETI_DEFAULT_APP_ID")
	if appID == "" {
		appID = "sld"
	}
	appKey := envValue(cfgEnv, "SOKETI_DEFAULT_APP_KEY")
	if appKey == "" {
		appKey = "sld-key"
	}
	secret := envValue(cfgEnv, "SOKETI_DEFAULT_APP_SECRET")
	if secret == "" {
		secret = "sld-secret"
	}
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		s.ensureSLDOnGlobalNet(ctx)
		return soketiConfig{
			baseURL: fmt.Sprintf("http://%s:6001", c.Name),
			wsURL:   fmt.Sprintf("ws://%s:6001", c.Name),
			appID:   appID,
			appKey:  appKey,
			secret:  secret,
		}, nil
	}
	return soketiConfig{
		baseURL: "http://127.0.0.1:6001",
		wsURL:   "ws://127.0.0.1:6001",
		appID:   appID,
		appKey:  appKey,
		secret:  secret,
	}, nil
}

// pusherSignedURL signs a Pusher HTTP API request per Pusher REST protocol v1.0.
func pusherSignedURL(cfg soketiConfig, method, reqPath string, extraParams map[string]string, body []byte) string {
	params := map[string]string{
		"auth_key":       cfg.appKey,
		"auth_timestamp": strconv.FormatInt(time.Now().Unix(), 10),
		"auth_version":   "1.0",
	}
	for k, v := range extraParams {
		params[k] = v
	}
	if len(body) > 0 {
		sum := md5.Sum(body)
		params["body_md5"] = hex.EncodeToString(sum[:])
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+params[k])
	}
	queryNoSig := strings.Join(parts, "&")
	stringToSign := strings.ToUpper(method) + "\n" + reqPath + "\n" + queryNoSig
	mac := hmac.New(sha256.New, []byte(cfg.secret))
	mac.Write([]byte(stringToSign))
	sig := hex.EncodeToString(mac.Sum(nil))
	return cfg.baseURL + reqPath + "?" + queryNoSig + "&auth_signature=" + sig
}

func (s *Server) doSoketi(ctx context.Context, method, reqPath string, extraParams map[string]string, body any) ([]byte, int, soketiConfig, error) {
	cfg, err := s.resolveSoketi(ctx)
	if err != nil {
		return nil, http.StatusServiceUnavailable, cfg, err
	}
	var bodyBytes []byte
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, http.StatusBadRequest, cfg, err
		}
		bodyBytes = raw
		reader = bytes.NewReader(raw)
	}
	fullURL := pusherSignedURL(cfg, method, reqPath, extraParams, bodyBytes)
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, http.StatusBadRequest, cfg, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, cfg, fmt.Errorf("could not reach Soketi: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return raw, resp.StatusCode, cfg, nil
}

func (s *Server) handleSoketiOverview(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.resolveSoketi(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": err.Error(), "channels": []any{}})
		return
	}
	reqPath := fmt.Sprintf("/apps/%s/channels", url.PathEscape(cfg.appID))
	raw, code, _, err := s.doSoketi(r.Context(), http.MethodGet, reqPath, map[string]string{
		"info": "subscription_count,user_count",
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": err.Error(), "channels": []any{}})
		return
	}
	if code >= 300 {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": fmt.Sprintf("Soketi HTTP %d: %s", code, string(raw)), "channels": []any{}})
		return
	}

	var parsed struct {
		Channels map[string]struct {
			SubscriptionCount int `json:"subscription_count"`
			UserCount         int `json:"user_count"`
		} `json:"channels"`
	}
	_ = json.Unmarshal(raw, &parsed)

	type soketiChannel struct {
		Name              string `json:"name"`
		SubscriptionCount int    `json:"subscription_count"`
		UserCount         int    `json:"user_count"`
	}
	channels := make([]soketiChannel, 0, len(parsed.Channels))
	for name, info := range parsed.Channels {
		channels = append(channels, soketiChannel{
			Name:              name,
			SubscriptionCount: info.SubscriptionCount,
			UserCount:         info.UserCount,
		})
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].Name < channels[j].Name })

	writeJSON(w, http.StatusOK, map[string]any{
		"available": true,
		"app_id":    cfg.appID,
		"app_key":   cfg.appKey,
		"channels":  channels,
	})
}

func (s *Server) handleSoketiTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Channel string `json:"channel"`
		Event   string `json:"event"`
		Data    string `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ch := strings.TrimSpace(req.Channel)
	ev := strings.TrimSpace(req.Event)
	if !soketiChannelRe.MatchString(ch) {
		writeError(w, http.StatusBadRequest, "invalid channel name")
		return
	}
	if ev == "" || len(ev) > 200 {
		writeError(w, http.StatusBadRequest, "event name is required")
		return
	}
	dataStr := req.Data
	if dataStr == "" {
		dataStr = "{}"
	}
	cfg, err := s.resolveSoketi(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	reqPath := fmt.Sprintf("/apps/%s/events", url.PathEscape(cfg.appID))
	raw, code, _, err := s.doSoketi(r.Context(), http.MethodPost, reqPath, nil, map[string]any{
		"name":    ev,
		"channel": ch,
		"data":    dataStr,
	})
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	if code >= 300 {
		writeError(w, code, string(raw))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggered": true, "channel": ch, "event": ev})
}

// handleSoketiStream dials Soketi's Pusher WebSocket, subscribes to ?channel=<ch>,
// and streams live broadcast events to the dashboard via Server-Sent Events (SSE).
func (s *Server) handleSoketiStream(w http.ResponseWriter, r *http.Request) {
	ch := strings.TrimSpace(r.URL.Query().Get("channel"))
	if !soketiChannelRe.MatchString(ch) {
		writeError(w, http.StatusBadRequest, "invalid channel name")
		return
	}
	if strings.HasPrefix(ch, "private-") || strings.HasPrefix(ch, "presence-") {
		writeError(w, http.StatusBadRequest, "live stream supports public channels (private/presence channels require app-level auth)")
		return
	}
	cfg, err := s.resolveSoketi(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	wsEndpoint := fmt.Sprintf("%s/app/%s?protocol=7&client=sld&version=1.0", cfg.wsURL, url.PathEscape(cfg.appKey))
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, _, err := dialer.DialContext(r.Context(), wsEndpoint, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not connect to Soketi WebSocket: "+err.Error())
		return
	}

	var wsMu sync.Mutex
	wsWriteJSON := func(v any) error {
		wsMu.Lock()
		defer wsMu.Unlock()
		return conn.WriteJSON(v)
	}
	wsClose := func() {
		wsMu.Lock()
		_ = conn.Close()
		wsMu.Unlock()
	}
	defer wsClose()

	done := make(chan struct{})
	defer close(done)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher.Flush()

	var sseMu sync.Mutex
	sseWrite := func(format string, args ...any) error {
		sseMu.Lock()
		defer sseMu.Unlock()
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	// Close the WebSocket cleanly when the HTTP client disconnects, and send
	// periodic keepalive pings while idle.
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-r.Context().Done():
				wsClose()
				return
			case <-ticker.C:
				_ = wsWriteJSON(map[string]any{"event": "pusher:ping", "data": map[string]any{}})
				_ = sseWrite(": keepalive\n\n")
			}
		}
	}()

	subscribed := false
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var frame struct {
			Event   string `json:"event"`
			Channel string `json:"channel"`
			Data    any    `json:"data"`
		}
		if json.Unmarshal(msg, &frame) != nil {
			continue
		}
		if frame.Event == "pusher:connection_established" && !subscribed {
			subscribed = true
			_ = wsWriteJSON(map[string]any{
				"event": "pusher:subscribe",
				"data":  map[string]any{"channel": ch},
			})
		}
		if frame.Event == "pusher:ping" {
			_ = wsWriteJSON(map[string]any{"event": "pusher:pong", "data": map[string]any{}})
			continue
		}
		if frame.Event == "pusher:pong" {
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"time":    time.Now().UTC().Format(time.RFC3339Nano),
			"event":   frame.Event,
			"channel": frame.Channel,
			"data":    frame.Data,
		})
		if err := sseWrite("event: message\ndata: %s\n\n", payload); err != nil {
			return
		}
	}
}

