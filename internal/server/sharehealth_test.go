package server

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// The log of the tunnel that stopped working: connected, then lost the
// network and never reconnected. Docker's timestamp comes first.
const droppedTunnelLog = `2026-12-11T20:48:20.1Z 2026-12-11T20:48:20Z INF Requesting new quick Tunnel on trycloudflare.com...
2026-12-11T20:48:24.1Z 2026-12-11T20:48:24Z INF |  https://parental-him-marked-absolute.trycloudflare.com                                   |
2026-12-11T20:48:26.1Z 2026-12-11T20:48:26Z INF Registered tunnel connection connIndex=0 connection=e1 event=0 ip=198.41.192.47 location=acc01 protocol=quic
2026-12-12T05:52:28.1Z 2026-12-12T05:52:28Z ERR Failed to serve tunnel connection error="timeout: no recent network activity" connIndex=0 event=0 ip=198.41.192.47
2026-12-12T05:52:28.2Z 2026-12-12T05:52:28Z ERR Serve tunnel error error="timeout: no recent network activity" connIndex=0 event=0 ip=198.41.192.47
2026-12-12T05:52:29.1Z 2026-12-12T05:52:29Z ERR Connection terminated error="timeout: no recent network activity" connIndex=0
2026-12-12T06:19:37.1Z 2026-12-12T06:19:37Z ERR Failed to serve tunnel connection error="context canceled" connIndex=0 event=0 ip=198.41.192.57
2026-12-12T06:19:37.2Z 2026-12-12T06:19:37Z INF Retrying connection in up to 1m4s connIndex=0 event=0 ip=198.41.192.57
`

func TestParseTunnelLog(t *testing.T) {
	start := time.Date(2026, 12, 11, 20, 48, 19, 0, time.UTC)
	lines := strings.Split(strings.TrimSpace(droppedTunnelLog), "\n")

	h := parseTunnelLog(lines, start)
	if h.Connected || h.URL != "https://parental-him-marked-absolute.trycloudflare.com" {
		t.Fatalf("health = %+v", h)
	}
	if want := time.Date(2026, 12, 12, 5, 52, 28, 100000000, time.UTC); !h.DownSince.Equal(want) {
		t.Errorf("down since %s, want %s (the first loss, not a later retry)", h.DownSince, want)
	}

	// Up to the registration: connected.
	if h := parseTunnelLog(lines[:3], start); !h.Connected || !h.DownSince.IsZero() {
		t.Errorf("connected run = %+v", h)
	}
	// Not yet connected: down since the start.
	if h := parseTunnelLog(lines[:2], start); h.Connected || !h.DownSince.Equal(start) {
		t.Errorf("connecting = %+v", h)
	}
	// One of several connections dropping leaves the tunnel up; a reconnect
	// brings it back.
	multi := []string{
		"2026-12-12T01:00:00Z INF Registered tunnel connection connIndex=0",
		"2026-12-12T01:00:01Z INF Registered tunnel connection connIndex=1",
		"2026-12-12T01:05:00Z ERR Connection terminated connIndex=0",
	}
	if h := parseTunnelLog(multi, start); !h.Connected {
		t.Errorf("one of two lost = %+v", h)
	}
	multi = append(multi, "2026-12-12T01:06:00Z ERR Unregistered tunnel connection connIndex=1")
	if h := parseTunnelLog(multi, start); h.Connected || h.DownSince.Format(time.Kitchen) != "1:06AM" {
		t.Errorf("both lost = %+v", h)
	}
	multi = append(multi, "2026-12-12T01:07:00Z INF Registered tunnel connection connIndex=0")
	if h := parseTunnelLog(multi, start); !h.Connected || !h.DownSince.IsZero() {
		t.Errorf("reconnected = %+v", h)
	}
	// The last URL wins (a log can hold an earlier one).
	if h := parseTunnelLog([]string{"https://old-a.trycloudflare.com", "https://new-b.trycloudflare.com"}, start); h.URL != "https://new-b.trycloudflare.com" {
		t.Errorf("url = %q", h.URL)
	}
}

type watchdogEngine struct {
	fakeEngine
	mu        sync.Mutex
	started   map[string]time.Time
	logs      map[string]string
	since     map[string]string
	restarted []string
}

func (e *watchdogEngine) ListAllContainers(context.Context) ([]*reconcile.ActualContainer, error) {
	return e.containers, nil
}

func (e *watchdogEngine) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
		ID:    id,
		State: &types.ContainerState{Status: "running", StartedAt: e.started[id].Format(time.RFC3339Nano)},
	}}, nil
}

func (e *watchdogEngine) ContainerLogs(_ context.Context, id string, opts container.LogsOptions) (io.ReadCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.since[id] = opts.Since
	return io.NopCloser(strings.NewReader(string(dockerLogFrame(2, e.logs[id])))), nil
}

func (e *watchdogEngine) StartContainer(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.restarted = append(e.restarted, id)
	e.logs[id] = "" // a fresh run (the test sets its start time)
	return nil
}

func TestShareWatchdogRestartsDisconnectedTunnels(t *testing.T) {
	start := time.Date(2026, 12, 11, 20, 48, 19, 0, time.UTC)
	now := time.Date(2026, 12, 12, 6, 20, 0, 0, time.UTC)
	tunnel := func(id string) *reconcile.ActualContainer {
		return &reconcile.ActualContainer{ID: id, Name: id, State: "running", Labels: map[string]string{shareLabel: id}}
	}
	eng := &watchdogEngine{
		fakeEngine: fakeEngine{containers: []*reconcile.ActualContainer{
			tunnel("dropped"), tunnel("healthy"), tunnel("blip"),
			{ID: "proxy", State: "running", Labels: map[string]string{shareProxyLabel: "x"}},
		}},
		started: map[string]time.Time{"dropped": start, "healthy": start, "blip": start},
		logs: map[string]string{
			"dropped": droppedTunnelLog,
			"healthy": "2026-12-11T20:48:26Z INF Registered tunnel connection connIndex=0\n",
			// Lost 5 seconds ago: cloudflared may still reconnect by itself.
			"blip": "2026-12-11T20:48:26Z INF Registered tunnel connection connIndex=0\n" +
				"2026-12-12T06:19:55Z ERR Connection terminated connIndex=0\n",
		},
		since: map[string]string{},
	}
	s := &Server{opts: Options{Engine: eng}}

	restarted := map[string]time.Time{}
	check := func(at time.Duration, want string) {
		t.Helper()
		if got := strings.Join(s.checkShareTunnels(context.Background(), restarted, now.Add(at)), ","); got != want {
			t.Fatalf("at +%s restarted %q, want %q", at, got, want)
		}
	}
	// 06:20: the tunnel down since 05:52 is restarted; the blip (down 5
	// seconds) is left to reconnect by itself.
	check(0, "dropped")
	if want := fmt.Sprintf("%d.000000000", start.Unix()); eng.since["dropped"] != want {
		t.Errorf("logs read since %q, want the container's start %s", eng.since["dropped"], want)
	}
	eng.started["dropped"] = now // its new run, still connecting

	g, b := shareReconnectGrace, shareRestartBackoff
	check(g-10*time.Second, "")     // nothing down for long enough
	check(g, "blip")                // the blip is down 35 seconds now; dropped is within its backoff
	check(b-time.Second, "")        // both within their backoff
	check(b+time.Second, "dropped") // dropped still not connected: once more
	if got := strings.Join(eng.restarted, ","); got != "dropped,blip,dropped" {
		t.Errorf("restarts = %s", got)
	}
}
