package server

// Auto-sleep stops running projects that have had no request through the
// router for AutoSleepMinutes, so a laptop running many stacks gets its
// memory back. Traffic comes from the router's access log, which X-Ray
// already follows; while that log is not being followed nothing is put to
// sleep, because "no requests seen" would not mean "no requests made".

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
	minAutoSleepMinutes = 5
	maxAutoSleepMinutes = 24 * 60
	autoSleepInterval   = time.Minute
)

// activityTracker remembers when each host last got a request, since when
// SLD has been watching router traffic, and which projects auto-sleep stopped.
type activityTracker struct {
	mu           sync.Mutex
	lastSeen     map[string]time.Time // host -> last request
	watchSince   time.Time            // zero: router access log not followed right now
	runningSince map[string]time.Time // project id -> first seen running (by the sleep loop)
	slept        map[string]time.Time // project id -> when auto-sleep stopped it
}

func newActivityTracker() *activityTracker {
	return &activityTracker{
		lastSeen:     map[string]time.Time{},
		runningSince: map[string]time.Time{},
		slept:        map[string]time.Time{},
	}
}

// touch records a request for host.
func (a *activityTracker) touch(host string, at time.Time) {
	host = hostOnly(host)
	if host == "" {
		return
	}
	a.mu.Lock()
	if at.After(a.lastSeen[host]) {
		a.lastSeen[host] = at
	}
	a.mu.Unlock()
}

// setWatching marks whether the router access log is being followed.
func (a *activityTracker) setWatching(on bool, at time.Time) {
	a.mu.Lock()
	if on {
		a.watchSince = at
	} else {
		a.watchSince = time.Time{}
	}
	a.mu.Unlock()
}

func (a *activityTracker) watching() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.watchSince.IsZero()
}

func (a *activityTracker) sleptAt(id string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.slept[id]
}

func (a *activityTracker) clearSlept(id string) {
	a.mu.Lock()
	delete(a.slept, id)
	a.mu.Unlock()
}

// sleepCandidate is a running project the sleep loop considers.
type sleepCandidate struct {
	ID      string
	Name    string
	Domains []string // every routed host: app domains, aliases, mail.<domain>
}

// idleProjects updates which projects are running and returns those idle for
// at least idle. A project's idle clock starts at the latest of: its last
// request, when the loop first saw it running, and when traffic watching
// (re)started.
func (a *activityTracker) idleProjects(running []sleepCandidate, idle time.Duration, now time.Time) []sleepCandidate {
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := make(map[string]bool, len(running))
	for _, p := range running {
		seen[p.ID] = true
		delete(a.slept, p.ID) // running again
		if _, ok := a.runningSince[p.ID]; !ok {
			a.runningSince[p.ID] = now
		}
	}
	for id := range a.runningSince {
		if !seen[id] {
			delete(a.runningSince, id)
		}
	}
	if a.watchSince.IsZero() {
		return nil
	}
	var out []sleepCandidate
	for _, p := range running {
		last := a.watchSince
		if t := a.runningSince[p.ID]; t.After(last) {
			last = t
		}
		for _, d := range p.Domains {
			if t := a.lastSeen[hostOnly(d)]; t.After(last) {
				last = t
			}
		}
		if now.Sub(last) >= idle {
			out = append(out, p)
		}
	}
	return out
}

// RunAutoSleep checks every minute for idle projects until ctx ends.
func (s *Server) RunAutoSleep(ctx context.Context) {
	t := time.NewTicker(autoSleepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.autoSleepOnce(ctx, now)
		}
	}
}

// autoSleepOnce stops the projects idle for longer than the configured time.
func (s *Server) autoSleepOnce(ctx context.Context, now time.Time) {
	st := s.settings.Get()
	if st.AutoSleepMinutes <= 0 {
		return
	}
	results, err := s.scan(false)
	if err != nil {
		return
	}
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return
	}
	runningProjects := map[string]bool{}
	for _, c := range containers {
		if c.State == "running" {
			if pid := c.Labels[docker.LabelProject]; pid != "" {
				runningProjects[pid] = true
			}
		}
	}
	var running []sleepCandidate
	for _, r := range results {
		if r.Status != "configured" && r.Status != "written" {
			continue
		}
		id, err := s.opts.Env.ProjectIdentity(r.Root)
		if err != nil || id == nil || !runningProjects[id.ID] {
			continue
		}
		hosts := r.Hosts
		if len(hosts) == 0 {
			hosts = r.Domains
		}
		running = append(running, sleepCandidate{ID: id.ID, Name: r.Name, Domains: hosts})
	}
	idle := time.Duration(st.AutoSleepMinutes) * time.Minute
	for _, p := range s.activity.idleProjects(running, idle, now) {
		if st.SleepExempt[p.ID] || s.jobs.Running(p.ID) != "" {
			continue
		}
		res, ok := s.lookup(p.ID)
		if !ok {
			continue
		}
		minutes, name, id := st.AutoSleepMinutes, p.Name, p.ID
		stop := s.projectActionFunc(res, "stop", false)
		_, err := s.startProjectJob(id, "stop", func(ctx context.Context, job *Job) error {
			fmt.Fprintf(job, "[SLD] Auto-sleep: no requests to %s for %d minutes; stopping it to free memory.\n", name, minutes)
			if err := stop(ctx, job); err != nil {
				return err
			}
			s.activity.mu.Lock()
			s.activity.slept[id] = time.Now()
			s.activity.mu.Unlock()
			s.pushAlert("info", "sleep",
				fmt.Sprintf("Auto-slept %s", name),
				fmt.Sprintf("Stopped after %d minutes of inactivity to save memory.", minutes),
				"/projects/"+id, "sleep:"+id)
			return nil
		})
		if err != nil {
			fmt.Printf("[SLD] ⚠️  auto-sleep could not stop %s: %v\n", name, err)
			continue
		}
		fmt.Printf("[SLD] Auto-sleep: stopping %s (idle %d min)\n", name, minutes)
	}
}

// handleSleepExempt turns "never auto-sleep" on or off for one project.
func (s *Server) handleSleepExempt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Exempt bool `json:"exempt"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if _, err := s.settings.Update(func(st *Settings) {
		if st.SleepExempt == nil {
			st.SleepExempt = map[string]bool{}
		}
		st.SleepExempt[id] = req.Exempt
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateScan()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "sleep_exempt": req.Exempt})
}
