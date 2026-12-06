package server

// X-Ray's HTTP view: every request that goes through the router. The router
// writes a JSON access log line per request to stdout (see
// orchestrate.RouterStaticConfig); this streams it from the router container
// and publishes each request to the dashboard's event bus.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/pkg/events"
	"github.com/supreme-majesty/supreme-local-dev/pkg/services"
)

func (s *Server) registerXRay(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/xray/replay", s.handleXRayReplay)
	mux.HandleFunc("POST /api/v2/xray/benchmark", s.handleXRayBenchmark)
	mux.HandleFunc("GET /api/v2/xray/captures", s.handleCaptures)
	mux.HandleFunc("DELETE /api/v2/xray/captures", s.handleClearCaptures)
	s.registerAPILab(mux)
}

// accessLogLine is the part of Traefik's JSON access log X-Ray shows.
type accessLogLine struct {
	StartUTC       string `json:"StartUTC"`
	ClientHost     string `json:"ClientHost"`
	RequestHost    string `json:"RequestHost"`
	RequestMethod  string `json:"RequestMethod"`
	RequestPath    string `json:"RequestPath"`
	RequestScheme  string `json:"RequestScheme"`
	Status         int    `json:"DownstreamStatus"`
	Size           int    `json:"DownstreamContentSize"`
	Duration       int64  `json:"Duration"`       // nanoseconds
	OriginDuration int64  `json:"OriginDuration"` // nanoseconds spent in the app
	EntryPoint     string `json:"entryPointName"`
	UserAgent      string `json:"request_User-Agent"`
	ForwardedHost  string `json:"request_X-Forwarded-Host"`
	CfRay          string `json:"request_Cf-Ray"`
	ContentType    string `json:"request_Content-Type"`
}

func hostOnly(h string) string {
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.ToLower(host)
	}
	return strings.ToLower(h)
}

// parseAccessLog turns one router log line into an X-Ray entry. Traefik's own
// log lines and its internal requests (ping, healthcheck) are skipped.
func parseAccessLog(line []byte) (services.XRayLogEntry, bool) {
	var l accessLogLine
	if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &l) != nil || l.RequestHost == "" || l.EntryPoint == "traefik" {
		return services.XRayLogEntry{}, false
	}
	seconds := func(ns int64) string { return strconv.FormatFloat(float64(ns)/1e9, 'f', 6, 64) }
	started, _ := time.Parse(time.RFC3339Nano, l.StartUTC)

	source := "local"
	publicHost := ""
	fwdHost := strings.TrimSpace(l.ForwardedHost)
	if strings.TrimSpace(l.CfRay) != "" || (fwdHost != "" && hostOnly(fwdHost) != hostOnly(l.RequestHost)) {
		source = "tunnel"
		publicHost = fwdHost
	}

	return services.XRayLogEntry{
		Time:            l.StartUTC,
		Msec:            strconv.FormatInt(started.UnixMilli(), 10),
		RemoteAddr:      l.ClientHost,
		Method:          l.RequestMethod,
		Host:            l.RequestHost,
		URI:             l.RequestPath,
		Scheme:          l.RequestScheme,
		Status:          l.Status,
		BodyBytes:       l.Size,
		Latency:         seconds(l.Duration),
		UpstreamLatency: seconds(l.OriginDuration),
		Agent:           l.UserAgent,
		Source:          source,
		PublicHost:      publicHost,
		ContentType:     l.ContentType,
	}, true
}

// StartXRay streams the router's access log until ctx ends, reconnecting
// when the router restarts or is recreated.
func (s *Server) StartXRay(ctx context.Context, bus *events.Bus) {
	go func() {
		since := time.Now()
		for ctx.Err() == nil {
			if err := s.followAccessLog(ctx, bus, since); err != nil && ctx.Err() == nil {
				fmt.Printf("[SLD] X-Ray: router access log unavailable (%v); retrying\n", err)
			}
			since = time.Now()
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}()
}

func (s *Server) followAccessLog(ctx context.Context, bus *events.Bus, since time.Time) error {
	rc, err := s.opts.Engine.ContainerLogs(ctx, orchestrate.RouterContainer, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: true,
		Since: strconv.FormatInt(since.Unix(), 10),
	})
	if err != nil {
		return err
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	// While the log is followed, auto-sleep can trust "no requests seen".
	s.activity.setWatching(true, time.Now())
	defer s.activity.setWatching(false, time.Time{})
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if entry, ok := parseAccessLog(sc.Bytes()); ok {
			s.activity.touch(entry.Host, time.Now())
			if entry.URI != "/_sld/wake/status" {
				s.metrics.recordHTTP(parseLatencyMs(entry.Latency), entry.Status)
			}
			bus.Publish(events.Event{Type: events.XRayLog, Payload: entry})
		}
	}
	return sc.Err()
}

var allowedReplayMethods = map[string]bool{
	http.MethodGet:     true,
	http.MethodPost:    true,
	http.MethodPut:     true,
	http.MethodPatch:   true,
	http.MethodDelete:  true,
	http.MethodHead:    true,
	http.MethodOptions: true,
}

var blockedReplayHeaders = map[string]bool{
	"host":                true,
	"connection":          true,
	"content-length":      true,
	"transfer-encoding":   true,
	"proxy-authorization": true,
	"upgrade":             true,
}

func (s *Server) isKnownSLDDomain(host string) bool {
	target := hostOnly(host)
	if target == "" {
		return false
	}
	if target == mockHost() {
		return true
	}
	results, err := s.scan(false)
	if err != nil {
		return false
	}
	for _, res := range results {
		for _, app := range res.AppList {
			if hostOnly(app.Domain) == target {
				return true
			}
		}
	}
	return false
}

func (s *Server) replayRouterBases() []string {
	if s.xrayReplayURL != "" {
		return []string{strings.TrimRight(s.xrayReplayURL, "/")}
	}
	if s.opts.Env.InContainer() {
		return []string{
			fmt.Sprintf("http://%s:80", orchestrate.RouterContainer),
			fmt.Sprintf("http://host.docker.internal:%d", s.opts.Env.HTTPPort()),
		}
	}
	bind := s.opts.Env.BindHost()
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "127.0.0.1"
	}
	return []string{fmt.Sprintf("http://%s:%d", bind, s.opts.Env.HTTPPort())}
}

func sanitizeHeaderValue(v string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(v))
}

func (s *Server) handleXRayReplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host        string             `json:"host"`
		Method      string             `json:"method"`
		URI         string             `json:"uri"`
		Scheme      string             `json:"scheme"`
		PublicHost  string             `json:"public_host"`
		ContentType string             `json:"content_type"`
		Body        string             `json:"body"`
		Headers     map[string]string  `json:"headers"`
		Sign        *WebhookSignConfig `json:"sign,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	host := hostOnly(req.Host)
	if host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	// SSRF guard: only replay against domains belonging to discovered SLD projects.
	if !s.isKnownSLDDomain(host) {
		writeError(w, http.StatusForbidden, "replay is restricted to known SLD project domains")
		return
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !allowedReplayMethods[method] {
		writeError(w, http.StatusBadRequest, "unsupported HTTP method: "+method)
		return
	}
	uri := strings.TrimSpace(req.URI)
	if uri == "" {
		uri = "/"
	}
	if !strings.HasPrefix(uri, "/") || strings.HasPrefix(uri, "//") {
		writeError(w, http.StatusBadRequest, "uri must be a relative path starting with /")
		return
	}
	scheme := strings.ToLower(strings.TrimSpace(req.Scheme))
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		writeError(w, http.StatusBadRequest, "scheme must be http or https")
		return
	}

	var signedHeader, signedValue string
	if req.Sign != nil && strings.TrimSpace(req.Sign.Provider) != "" && strings.ToLower(strings.TrimSpace(req.Sign.Provider)) != "none" {
		var err error
		signedHeader, signedValue, err = computeWebhookSignature(*req.Sign, req.Body, time.Now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	bases := s.replayRouterBases()
	var resp *http.Response
	var lastErr error
	start := time.Now()
	for _, base := range bases {
		var bodyReader io.Reader
		if req.Body != "" {
			bodyReader = strings.NewReader(req.Body)
		}
		outReq, err := http.NewRequestWithContext(r.Context(), method, base+uri, bodyReader)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		outReq.Host = host
		outReq.Header.Set("User-Agent", "SLD-XRay-Replay/1.0")
		if ct := sanitizeHeaderValue(req.ContentType); ct != "" {
			outReq.Header.Set("Content-Type", ct)
		}
		if scheme == "https" {
			outReq.Header.Set("X-Forwarded-Proto", "https")
			outReq.Header.Set("X-Forwarded-Port", "443")
			outReq.Header.Set("X-Forwarded-Ssl", "on")
			outReq.Header.Set("Front-End-Https", "on")
		}
		if pub := sanitizeHeaderValue(req.PublicHost); pub != "" {
			outReq.Header.Set("X-Forwarded-Host", pub)
		}
		for k, v := range req.Headers {
			key := strings.TrimSpace(k)
			if key == "" || blockedReplayHeaders[strings.ToLower(key)] {
				continue
			}
			outReq.Header.Set(key, sanitizeHeaderValue(v))
		}
		if signedHeader != "" {
			outReq.Header.Set(signedHeader, signedValue)
		}

		start = time.Now()
		resp, lastErr = client.Do(outReq)
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		writeError(w, http.StatusBadGateway, "could not reach SLD router: "+lastErr.Error())
		return
	}
	defer resp.Body.Close()

	const maxPreview = 64 << 10
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxPreview+1))
	truncated := len(raw) > maxPreview
	if truncated {
		raw = raw[:maxPreview]
	}

	respBody := map[string]any{
		"status":       resp.StatusCode,
		"duration_ms":  time.Since(start).Milliseconds(),
		"content_type": resp.Header.Get("Content-Type"),
		"location":     resp.Header.Get("Location"),
		"body_preview": string(raw),
		"truncated":    truncated,
	}
	if signedHeader != "" {
		respBody["signed_header"] = signedHeader
		respBody["signed_value"] = signedValue
	}
	writeJSON(w, http.StatusOK, respBody)
}
