package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

const (
	maxAlerts           = 100
	alertDedupCooldown  = 5 * time.Minute
	alertWatchInterval  = 45 * time.Second
)

// Alert is a proactive notification surfaced in the dashboard Topbar bell.
type Alert struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Severity string    `json:"severity"` // "info" | "warning" | "error"
	Category string    `json:"category"` // "container" | "schedule" | "sleep" | "wake" | "http" | "ports" | "profile"
	Title    string    `json:"title"`
	Message  string    `json:"message,omitempty"`
	Link     string    `json:"link,omitempty"`
	Read     bool      `json:"read"`
}

type alertStore struct {
	mu       sync.Mutex
	items    []Alert
	lastSeen map[string]time.Time // dedupKey -> last emitted time
}

func newAlertStore() *alertStore {
	return &alertStore{
		items:    make([]Alert, 0, maxAlerts),
		lastSeen: map[string]time.Time{},
	}
}

func (a *alertStore) push(severity, category, title, message, link, dedupKey string) (Alert, bool) {
	if a == nil {
		return Alert{}, false
	}
	now := time.Now().UTC()
	a.mu.Lock()
	defer a.mu.Unlock()
	if dedupKey != "" {
		for k, ts := range a.lastSeen {
			if now.Sub(ts) >= alertDedupCooldown {
				delete(a.lastSeen, k)
			}
		}
		if last, ok := a.lastSeen[dedupKey]; ok && now.Sub(last) < alertDedupCooldown {
			return Alert{}, false
		}
		a.lastSeen[dedupKey] = now
	}
	id, err := randomString(8)
	if err != nil {
		id = fmt.Sprintf("a-%d", now.UnixNano())
	}
	entry := Alert{
		ID:       id,
		Time:     now,
		Severity: severity,
		Category: category,
		Title:    title,
		Message:  message,
		Link:     link,
		Read:     false,
	}
	// Prepend newest-first.
	a.items = append([]Alert{entry}, a.items...)
	if len(a.items) > maxAlerts {
		a.items = a.items[:maxAlerts]
	}
	return entry, true
}

func (a *alertStore) list() ([]Alert, int) {
	if a == nil {
		return []Alert{}, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Alert, len(a.items))
	copy(out, a.items)
	unread := 0
	for _, item := range out {
		if !item.Read {
			unread++
		}
	}
	return out, unread
}

func (a *alertStore) markRead(id string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.items {
		if id == "" || a.items[i].ID == id {
			a.items[i].Read = true
		}
	}
}

func (a *alertStore) clear() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.items = a.items[:0]
	a.lastSeen = map[string]time.Time{}
	a.mu.Unlock()
}

func (s *Server) pushAlert(severity, category, title, message, link, dedupKey string) {
	if s.alerts != nil {
		s.alerts.push(severity, category, title, message, link, dedupKey)
	}
}

func (s *Server) registerAlerts(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/alerts", s.handleListAlerts)
	mux.HandleFunc("POST /api/v2/alerts/read", s.handleMarkAlertsRead)
	mux.HandleFunc("DELETE /api/v2/alerts", s.handleClearAlerts)
}

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	items, unread := s.alerts.list()
	writeJSON(w, http.StatusOK, map[string]any{
		"alerts": items,
		"unread": unread,
	})
}

func (s *Server) handleMarkAlertsRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	s.alerts.markRead(req.ID)
	items, unread := s.alerts.list()
	writeJSON(w, http.StatusOK, map[string]any{
		"alerts": items,
		"unread": unread,
	})
}

func (s *Server) handleClearAlerts(w http.ResponseWriter, r *http.Request) {
	s.alerts.clear()
	writeJSON(w, http.StatusOK, map[string]any{"alerts": []Alert{}, "unread": 0})
}

// checkHealthAlertsOnce scans containers for OOMKills, crash-loops, and
// published host port conflicts, emitting deduplicated alerts.
func (s *Server) checkHealthAlertsOnce(ctx context.Context) {
	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return
	}
	for _, c := range all {
		pid := c.Labels[docker.LabelProject]
		if pid == "" {
			continue
		}
		info, err := s.opts.Engine.InspectContainer(ctx, c.ID)
		if err != nil || info.State == nil {
			continue
		}
		link := "/projects/" + pid
		if info.State.OOMKilled {
			s.pushAlert("error", "container",
				fmt.Sprintf("%s was killed (OOM)", c.Name),
				"Container ran out of memory. Consider raising its memory cap in project Runtime settings.",
				link, "oom:"+c.ID)
		} else if info.RestartCount >= 3 && c.State != "running" {
			s.pushAlert("error", "container",
				fmt.Sprintf("%s is crash-looping", c.Name),
				fmt.Sprintf("Restarted %d times (exit code %d). Inspect container logs.", info.RestartCount, info.State.ExitCode),
				link, fmt.Sprintf("crash:%s:%d", c.ID, info.RestartCount))
		}
	}

	// Check for published host port conflicts (matching Port Radar: ignore HostIP so
	// 0.0.0.0:3306 vs 127.0.0.1:3306 overlaps are caught too).
	if portReader, ok := s.opts.Engine.(docker.PortInspector); ok {
		if ports, err := portReader.PublishedPorts(ctx); err == nil {
			seen := map[string]string{}
			for _, p := range ports {
				key := fmt.Sprintf("%d/%s", p.HostPort, p.Protocol)
				if prev, dup := seen[key]; dup && prev != p.Container {
					s.pushAlert("warning", "ports",
						fmt.Sprintf("Port conflict on %d/%s", p.HostPort, p.Protocol),
						fmt.Sprintf("Shared by %s and %s — check System Status Port Radar.", prev, p.Container),
						"/system", "port-conflict:"+key)
				} else {
					seen[key] = p.Container
				}
			}
		}
	}
}

// RunAlertWatcher periodically inspects container health and port conflicts.
func (s *Server) RunAlertWatcher(ctx context.Context) {
	t := time.NewTicker(alertWatchInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.checkHealthAlertsOnce(ctx)
		}
	}
}
