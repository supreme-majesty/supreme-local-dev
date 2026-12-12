package server

// Share tunnel health: whether a cloudflared tunnel is connected to
// Cloudflare, read from its log since it started, and a watchdog that
// restarts a tunnel that stays disconnected.
//
// cloudflared does not always recover by itself: after the machine sleeps
// or its network changes, it can retry for hours without reconnecting,
// and a quick tunnel's trycloudflare.com address stops resolving once its
// tunnel is gone. Restarting it gets a working tunnel (a quick tunnel gets a
// new address, which the dashboard shows).

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

const (
	// shareReconnectGrace is how long a tunnel may stay disconnected before
	// the watchdog restarts it: cloudflared often reconnects by itself
	// within seconds, and a client may be in the middle of a demo.
	shareReconnectGrace = 30 * time.Second
	// shareRestartBackoff is the least time between two restarts of a tunnel
	// (one that cannot connect, say with no internet, is retried this often).
	shareRestartBackoff = 2 * time.Minute
	shareWatchInterval  = 10 * time.Second
)

var connIndexRe = regexp.MustCompile(`connIndex=(\d+)`)

// tunnelHealth is a tunnel's state as its log since its start tells it.
type tunnelHealth struct {
	URL       string    // the last quick-tunnel URL printed ("" for none yet)
	Connected bool      // at least one connection to Cloudflare is registered
	DownSince time.Time // when it lost its last connection, or started (zero when connected)
	StartedAt time.Time
}

// Lines that end a connection. cloudflared logs "Registered tunnel
// connection" when one comes (back) up.
var tunnelDownTokens = []string{
	"connection terminated",
	"unregistered tunnel connection",
	"failed to serve tunnel connection",
	"serve tunnel error",
}

// parseTunnelLog replays a tunnel's log lines. Each line may begin with a
// timestamp (Docker's, then cloudflared's own).
func parseTunnelLog(lines []string, startedAt time.Time) tunnelHealth {
	h := tunnelHealth{StartedAt: startedAt, DownSince: startedAt}
	conns := map[string]bool{}
	for _, line := range lines {
		if u := tunnelURL.FindString(line); u != "" {
			h.URL = u
		}
		lower := strings.ToLower(line)
		up := strings.Contains(lower, "registered tunnel connection") && !strings.Contains(lower, "unregistered")
		down := false
		for _, tok := range tunnelDownTokens {
			if strings.Contains(lower, tok) {
				down = true
				break
			}
		}
		if !up && !down {
			continue
		}
		idx := "0"
		if m := connIndexRe.FindStringSubmatch(line); m != nil {
			idx = m[1]
		}
		conns[idx] = up
		connected := false
		for _, c := range conns {
			connected = connected || c
		}
		switch {
		case connected:
			h.DownSince = time.Time{}
		case h.Connected || h.DownSince.IsZero():
			// Just lost the last connection.
			h.DownSince = lineTime(line, startedAt)
		}
		h.Connected = connected
	}
	return h
}

// lineTime is the timestamp a log line begins with, or fallback.
func lineTime(line string, fallback time.Time) time.Time {
	field, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	if t, err := time.Parse(time.RFC3339Nano, field); err == nil {
		return t
	}
	return fallback
}

// tunnelHealthOf reads a tunnel container's log since it (last) started.
func (s *Server) tunnelHealthOf(ctx context.Context, id string) (tunnelHealth, error) {
	info, err := s.opts.Engine.InspectContainer(ctx, id)
	if err != nil {
		return tunnelHealth{}, err
	}
	var started time.Time
	if info.ContainerJSONBase != nil && info.State != nil {
		started, _ = time.Parse(time.RFC3339Nano, info.State.StartedAt)
	}
	opts := container.LogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true}
	if !started.IsZero() {
		// Only this run: the log of a restarted container keeps earlier runs.
		opts.Since = fmt.Sprintf("%d.%09d", started.Unix(), started.Nanosecond())
	}
	rc, err := s.opts.Engine.ContainerLogs(ctx, id, opts)
	if err != nil {
		return tunnelHealth{}, err
	}
	defer rc.Close()
	return parseTunnelLog(demuxLines(rc), started), nil
}

// demuxLines splits a container log stream (stdout and stderr multiplexed)
// into lines.
func demuxLines(rc io.Reader) []string {
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	var lines []string
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines
}

// RunShareWatchdog restarts share tunnels that stay disconnected from
// Cloudflare, until ctx ends.
func (s *Server) RunShareWatchdog(ctx context.Context) {
	restarted := map[string]time.Time{}
	tick := time.NewTicker(shareWatchInterval)
	defer tick.Stop()
	for {
		s.checkShareTunnels(ctx, restarted, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// checkShareTunnels restarts each running tunnel disconnected for longer than
// the grace period, at most once per backoff period. It returns the names of
// the tunnels it restarted.
func (s *Server) checkShareTunnels(ctx context.Context, restarted map[string]time.Time, now time.Time) []string {
	containers, err := s.shareContainers(ctx)
	if err != nil {
		return nil
	}
	var names []string
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		h, err := s.tunnelHealthOf(ctx, c.ID)
		if err != nil || h.Connected || h.DownSince.IsZero() || now.Sub(h.DownSince) < shareReconnectGrace {
			continue
		}
		if last, ok := restarted[c.ID]; ok && now.Sub(last) < shareRestartBackoff {
			continue
		}
		restarted[c.ID] = now
		log.Printf("Share: tunnel %s has been disconnected from Cloudflare since %s; restarting it", c.Name, h.DownSince.Format(time.RFC3339))
		if err := s.opts.Engine.StopContainer(ctx, c.ID, 5); err != nil {
			log.Printf("Share: stopping tunnel %s: %v", c.Name, err)
		}
		if err := s.opts.Engine.StartContainer(ctx, c.ID); err != nil {
			log.Printf("Share: starting tunnel %s: %v", c.Name, err)
			continue
		}
		names = append(names, c.Name)
	}
	return names
}
