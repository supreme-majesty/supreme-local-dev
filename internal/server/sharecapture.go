package server

// Webhook capture: when a Share tunnel has capture on, its nginx proxy logs
// every non-GET request (body plus webhook signature headers) to stdout as
// JSON. SLD follows those logs and keeps the most recent captures in memory
// only, never on disk, so X-Ray can show and replay the exact payload a
// provider (Stripe, Paystack, GitHub...) sent.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

const (
	maxShareCaptures      = 200
	shareCaptureBodyLimit = 1 << 20 // matches the proxy's client_body_buffer_size
	shareCapturePoll      = 3 * time.Second
)

// shareCapture is one request captured on a Share tunnel.
type shareCapture struct {
	ID            string            `json:"id"`
	Site          string            `json:"site"`
	Domain        string            `json:"domain"`
	Time          time.Time         `json:"time"`
	Method        string            `json:"method"`
	URI           string            `json:"uri"`
	Status        int               `json:"status"`
	DurationMs    int64             `json:"duration_ms"`
	PublicHost    string            `json:"public_host"`
	ContentType   string            `json:"content_type,omitempty"`
	UserAgent     string            `json:"user_agent,omitempty"`
	Body          string            `json:"body"`
	BodyBytes     int64             `json:"body_bytes"`
	BodyTruncated bool              `json:"body_truncated,omitempty"` // too large to be buffered, so not captured
	Headers       map[string]string `json:"headers,omitempty"`
}

// captureLogLine is the JSON the proxy's sld_capture log_format writes.
type captureLogLine struct {
	Marker        int               `json:"sld_capture"`
	Time          string            `json:"time"`
	Method        string            `json:"method"`
	URI           string            `json:"uri"`
	Status        string            `json:"status"`
	Duration      string            `json:"duration"`
	PublicHost    string            `json:"public_host"`
	ContentType   string            `json:"content_type"`
	ContentLength string            `json:"content_length"`
	UserAgent     string            `json:"user_agent"`
	Body          string            `json:"body"`
	Headers       map[string]string `json:"headers"`
}

// parseCaptureLine turns one proxy log line into a capture (ok=false for
// anything else nginx prints).
func parseCaptureLine(line []byte, site, domain string) (shareCapture, bool) {
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 || line[0] != '{' {
		return shareCapture{}, false
	}
	var l captureLogLine
	if json.Unmarshal(line, &l) != nil || l.Marker != 1 || l.Method == "" {
		return shareCapture{}, false
	}
	c := shareCapture{
		Site: site, Domain: domain, Method: l.Method, URI: l.URI, PublicHost: l.PublicHost,
		ContentType: l.ContentType, UserAgent: l.UserAgent, Body: l.Body, Headers: map[string]string{},
	}
	c.Time, _ = time.Parse(time.RFC3339, l.Time)
	if c.Time.IsZero() {
		c.Time = time.Now().UTC()
	}
	c.Status, _ = strconv.Atoi(l.Status)
	if secs, err := strconv.ParseFloat(l.Duration, 64); err == nil {
		c.DurationMs = int64(secs * 1000)
	}
	c.BodyBytes, _ = strconv.ParseInt(l.ContentLength, 10, 64)
	if c.Body == "" && c.BodyBytes > 0 {
		c.BodyTruncated = true
	}
	for k, v := range l.Headers {
		if v != "" {
			c.Headers[k] = v
		}
	}
	return c, true
}

// captureStore keeps the latest captures, newest last.
type captureStore struct {
	mu    sync.Mutex
	items []shareCapture
	seq   int
}

func (cs *captureStore) add(c shareCapture) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.seq++
	c.ID = strconv.Itoa(cs.seq)
	cs.items = append(cs.items, c)
	if over := len(cs.items) - maxShareCaptures; over > 0 {
		cs.items = append([]shareCapture(nil), cs.items[over:]...)
	}
}

// list returns captures newest first, optionally for one site.
func (cs *captureStore) list(site string) []shareCapture {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := make([]shareCapture, 0, len(cs.items))
	for i := len(cs.items) - 1; i >= 0; i-- {
		if site == "" || cs.items[i].Site == site {
			out = append(out, cs.items[i])
		}
	}
	return out
}

func (cs *captureStore) clear(site string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if site == "" {
		cs.items = nil
		return
	}
	kept := cs.items[:0]
	for _, c := range cs.items {
		if c.Site != site {
			kept = append(kept, c)
		}
	}
	cs.items = kept
}

// RunShareCaptures follows the logs of every capturing share proxy until ctx
// ends, picking up proxies started later (or before SLD restarted).
func (s *Server) RunShareCaptures(ctx context.Context) {
	following := map[string]context.CancelFunc{}
	followed := map[string]bool{} // container ids followed before (restarts resume from now)
	exited := make(chan string, 16)
	defer func() {
		for _, cancel := range following {
			cancel()
		}
	}()
	for {
		// A follower whose log stream ended is dropped, so this poll restarts it.
	drain:
		for {
			select {
			case id := <-exited:
				if cancel, ok := following[id]; ok {
					cancel()
					delete(following, id)
				}
			default:
				break drain
			}
		}
		live := map[string]bool{}
		if all, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
			for _, c := range all {
				if c.Labels[shareCaptureLabel] != "true" || c.Labels[shareProxyLabel] == "" || c.State != "running" {
					continue
				}
				live[c.ID] = true
				if _, ok := following[c.ID]; ok {
					continue
				}
				site := c.Labels[shareProxyLabel]
				domain := ""
				if _, app, _, ok := s.shareTarget(site); ok {
					domain = app.Domain
				}
				// The first follow also picks up requests made just before it began;
				// a restart starts at now so nothing is captured twice.
				since := time.Now()
				if !followed[c.ID] {
					since = since.Add(-shareCapturePoll)
				}
				followed[c.ID] = true
				fctx, cancel := context.WithCancel(ctx)
				following[c.ID] = cancel
				go func(id string) {
					err := s.followShareCapture(fctx, id, site, domain, since)
					if fctx.Err() != nil {
						return
					}
					if err != nil {
						fmt.Printf("[SLD] X-Ray capture for %s interrupted (%v); reconnecting\n", site, err)
					}
					select {
					case exited <- id:
					case <-fctx.Done():
					}
				}(c.ID)
			}
		}
		for id, cancel := range following {
			if !live[id] {
				cancel()
				delete(following, id)
			}
		}
		for id := range followed {
			if !live[id] {
				delete(followed, id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(shareCapturePoll):
		}
	}
}

func (s *Server) followShareCapture(ctx context.Context, containerID, site, domain string, since time.Time) error {
	rc, err := s.opts.Engine.ContainerLogs(ctx, containerID, container.LogsOptions{
		ShowStdout: true, Follow: true, Since: since.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, io.Discard, rc)
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	return scanCaptureLines(pr, maxCaptureLine, func(line []byte) {
		if c, ok := parseCaptureLine(line, site, domain); ok {
			s.captures.add(c)
		}
	})
}

// maxCaptureLine bounds one log line: a JSON-escaped body of up to 1 MB
// (binary bytes escape to \uXXXX, six bytes each) plus the headers.
const maxCaptureLine = 6*shareCaptureBodyLimit + 64<<10

// scanCaptureLines calls fn for each line of r. Lines longer than max are
// skipped rather than ending the scan (bufio.Scanner would stop for good).
func scanCaptureLines(r io.Reader, max int, fn func(line []byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	tooLong := false
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if !tooLong {
			if len(line)+len(chunk) > max {
				tooLong, line = true, line[:0]
			} else {
				line = append(line, chunk...)
			}
		}
		if isPrefix {
			continue
		}
		if !tooLong {
			fn(line)
		}
		line, tooLong = line[:0], false
	}
}

// handleCaptures lists captured requests (newest first), optionally ?site=.
func (s *Server) handleCaptures(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.captures.list(r.URL.Query().Get("site")))
}

// handleClearCaptures forgets captured requests (all, or ?site=).
func (s *Server) handleClearCaptures(w http.ResponseWriter, r *http.Request) {
	s.captures.clear(r.URL.Query().Get("site"))
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// handleShareCapture turns capture on or off for a share. A running share
// gets a new proxy right away; the tunnel (and its public URL) stays up
// because it reaches the proxy by container name.
func (s *Server) handleShareCapture(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Site    string `json:"site"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	_, app, site, ok := s.shareTarget(strings.TrimSpace(req.Site))
	if !ok {
		writeError(w, http.StatusNotFound, "no project or app named "+req.Site)
		return
	}
	cfg := s.shareTunnels.Get(site)
	cfg.Capture = req.Enabled
	if err := s.shareTunnels.Save(site, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ctx := r.Context()
	restarted := false
	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, c := range all {
		if c.Labels[shareProxyLabel] != site || c.State != "running" {
			continue
		}
		if (c.Labels[shareCaptureLabel] == "true") == req.Enabled {
			break // already in the wanted mode
		}
		if err := s.opts.Engine.RemoveContainer(ctx, c.ID, true); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_, proxyName, _ := shareContainerNames(site)
		savedCfg := s.shareTunnels.Get(site)
		savedCfg.Capture = req.Enabled
		conf := shareProxyConfigFull(app.Domain, s.opts.Env.HTTPPort(), s.opts.Env.HTTPSPort(), savedCfg)
		if _, err := s.startShareProxy(ctx, site, proxyName, conf, req.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, "capture saved, but the share proxy could not restart: "+err.Error()+" (stop and start the share)")
			return
		}
		restarted = true
		break
	}
	writeJSON(w, http.StatusOK, map[string]any{"site": site, "capture": req.Enabled, "proxy_restarted": restarted})
}

