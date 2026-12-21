package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// recordRunning remembers whether a project should be running, so it can be
// started again when SLD restarts (RestoreRunning).
func (s *Server) recordRunning(projectID, action string) {
	var running, known bool
	switch action {
	case "start", "restart":
		running, known = true, true
	case "stop", "destroy":
		running, known = false, true
	}
	if !known {
		return
	}
	if _, err := s.settings.Update(func(st *Settings) { st.Running[projectID] = running }); err != nil {
		fmt.Printf("[SLD] ⚠️  could not save project state: %v\n", err)
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsView(s.settings.Get()))
}

// settingsView adds live state to the public settings: whether router
// traffic is being watched (auto-sleep does nothing without it).
func (s *Server) settingsView(st Settings) map[string]any {
	m := publicSettings(st)
	m["traffic_watch"] = s.activity.watching()
	return m
}

func isValidEditorID(id string) bool {
	if id == "" {
		return false
	}
	for _, ed := range editorSchemes {
		if ed.ID == id {
			return true
		}
	}
	return false
}

// handlePutSettings updates the global automation switches. Fields that are
// omitted keep their value.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoSetup      *bool     `json:"auto_setup"`
		RestoreRunning *bool     `json:"restore_running"`
		AutostartAll   *bool     `json:"autostart_all"`
		AutoSleep      *int      `json:"auto_sleep_minutes"`
		AutoWake       *bool     `json:"auto_wake"`
		DefaultEditor  *string   `json:"default_editor"`
		EnabledEditors *[]string `json:"enabled_editors"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.AutoSleep != nil && *req.AutoSleep != 0 && (*req.AutoSleep < minAutoSleepMinutes || *req.AutoSleep > maxAutoSleepMinutes) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("auto_sleep_minutes must be 0 (off) or %d–%d", minAutoSleepMinutes, maxAutoSleepMinutes))
		return
	}
	if req.DefaultEditor != nil {
		ed := strings.ToLower(strings.TrimSpace(*req.DefaultEditor))
		if ed != "" && !isValidEditorID(ed) {
			writeError(w, http.StatusBadRequest, "unknown editor id: "+ed)
			return
		}
		*req.DefaultEditor = ed
	}
	var normalizedEnabled []string
	var enabledSet map[string]bool
	if req.EnabledEditors != nil {
		seen := make(map[string]bool, len(*req.EnabledEditors))
		for _, raw := range *req.EnabledEditors {
			id := strings.ToLower(strings.TrimSpace(raw))
			if id == "" {
				continue
			}
			if !isValidEditorID(id) {
				writeError(w, http.StatusBadRequest, "unknown editor id: "+id)
				return
			}
			if !seen[id] {
				seen[id] = true
				normalizedEnabled = append(normalizedEnabled, id)
			}
		}
		enabledSet = seen
	}
	// Reject setting default_editor to an editor excluded by enabled_editors.
	if req.DefaultEditor != nil && *req.DefaultEditor != "" {
		var effectiveEnabled []string
		if req.EnabledEditors != nil {
			effectiveEnabled = normalizedEnabled
		} else {
			effectiveEnabled = s.settings.Get().EnabledEditors
		}
		if len(effectiveEnabled) > 0 {
			allowed := false
			for _, id := range effectiveEnabled {
				if id == *req.DefaultEditor {
					allowed = true
					break
				}
			}
			if !allowed {
				writeError(w, http.StatusBadRequest, "default_editor must be one of enabled_editors: "+*req.DefaultEditor)
				return
			}
		}
	}
	updated, err := s.settings.Update(func(st *Settings) {
		if req.AutoSetup != nil {
			st.AutoSetup = *req.AutoSetup
		}
		if req.RestoreRunning != nil {
			st.RestoreRunning = *req.RestoreRunning
		}
		if req.AutostartAll != nil {
			st.AutostartAll = *req.AutostartAll
		}
		if req.AutoSleep != nil {
			st.AutoSleepMinutes = *req.AutoSleep
		}
		if req.AutoWake != nil {
			st.AutoWake = *req.AutoWake
		}
		if req.EnabledEditors != nil {
			st.EnabledEditors = normalizedEnabled
			if len(normalizedEnabled) > 0 && st.DefaultEditor != "" && !enabledSet[st.DefaultEditor] {
				st.DefaultEditor = ""
			}
		}
		if req.DefaultEditor != nil {
			st.DefaultEditor = *req.DefaultEditor
		}
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// If enabled_editors was reset to [], verify default_editor is still in the
	// fallback resolved editors (SLD_EDITORS / native detection); otherwise clear it.
	if req.EnabledEditors != nil && len(normalizedEnabled) == 0 && updated.DefaultEditor != "" {
		_, active := s.resolveEditors(false)
		found := false
		for _, ed := range active {
			if ed.ID == updated.DefaultEditor {
				found = true
				break
			}
		}
		if !found {
			if cleared, cErr := s.settings.Update(func(st *Settings) { st.DefaultEditor = "" }); cErr == nil {
				updated = cleared
			}
		}
	}
	if req.AutoSetup != nil && *req.AutoSetup {
		s.invalidateScan() // set up newly found projects on the next listing
	}
	if req.AutoWake != nil {
		if err := s.syncAutoWakeRoutes(r.Context()); err != nil {
			fmt.Printf("[SLD] ⚠️  could not update auto-wake routes: %v\n", err)
		}
	}
	writeJSON(w, http.StatusOK, s.settingsView(updated))
}

// handleAutostart turns "start with SLD" on or off for one project.
func (s *Server) handleAutostart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.lookup(id); !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if _, err := s.settings.Update(func(st *Settings) { st.Autostart[id] = req.Enabled }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "autostart": req.Enabled})
}

// publicSettings is the settings as shown to the dashboard (without the
// per-project bookkeeping maps).
func publicSettings(st Settings) map[string]any {
	enabled := st.EnabledEditors
	if enabled == nil {
		enabled = []string{}
	}
	return map[string]any{
		"auto_setup":      st.AutoSetup,
		"restore_running": st.RestoreRunning,
		"autostart_all":   st.AutostartAll,
		// Auto-sleep needs X-Ray's view of router traffic; without it nothing sleeps.
		"auto_sleep_minutes": st.AutoSleepMinutes,
		"auto_wake":          st.AutoWake,
		"default_editor":     st.DefaultEditor,
		"enabled_editors":    enabled,
	}
}

func (s *Server) invalidateScan() {
	s.mu.Lock()
	s.scannedAt = time.Time{}
	s.mu.Unlock()
}

// RunStartupTasks runs once when SLD starts: it sets up new projects (when
// auto setup is on) and starts the projects that should run, one at a time so
// a laptop is not asked to boot every stack at once. Each start is a normal
// job, visible in the dashboard.
func (s *Server) RunStartupTasks(ctx context.Context) {
	if s.opts.Engine.Ping(ctx) != nil {
		fmt.Println("[SLD] Docker is not reachable yet; skipping automatic project starts.")
		return
	}
	s.invalidateScan()
	results, err := s.scan(true) // also writes configs for new projects when auto setup is on
	if err != nil {
		fmt.Printf("[SLD] ⚠️  startup scan failed: %v\n", err)
		return
	}
	views := make([]ProjectView, 0, len(results))
	for _, r := range results {
		views = append(views, s.view(ctx, r))
	}
	// Projects already running (e.g. started from the CLI) count as "was running".
	for _, v := range views {
		if v.Configured && v.ID != "" && (v.Status == "running" || v.Status == "partial") {
			s.recordRunning(v.ID, "start")
		}
	}

	// Sync auto-wake fallback routes in Traefik now that the initial project
	// scan is ready (removes stale routes if auto_wake is off).
	if err := s.syncAutoWakeRoutes(ctx); err != nil {
		fmt.Printf("[SLD] ⚠️  auto-wake route sync failed: %v\n", err)
	}

	targets := startupTargets(views, s.settings.Get())
	if len(targets) == 0 {
		return
	}
	fmt.Printf("[SLD] Starting %d project(s) automatically...\n", len(targets))
	for _, p := range targets {
		if ctx.Err() != nil {
			return
		}
		res, ok := s.lookup(p.ID)
		if !ok {
			continue
		}
		actionFn := s.projectActionFunc(res, "start", false)
		job, err := s.jobs.Start("start", p.ID, func(ctx context.Context, job *Job) error {
			fmt.Fprintf(job, "[SLD] Automatic start of %s (SLD started)\n", p.Name)
			err := actionFn(ctx, job)
			if err == nil {
				s.recordRunning(p.ID, "start")
				s.activity.clearSlept(p.ID)
			}
			s.invalidateScan()
			return err
		})
		if err != nil {
			fmt.Printf("[SLD] ⚠️  could not start %s: %v\n", p.Name, err)
			continue
		}
		view := waitJob(ctx, job)
		if view.Status == JobFailed {
			fmt.Printf("[SLD] ⚠️  %s failed to start: %s\n", p.Name, view.Error)
		} else {
			fmt.Printf("[SLD] ✅ %s started\n", p.Name)
		}
	}
}

// waitJob blocks until a job finishes (or ctx ends) and returns its state.
func waitJob(ctx context.Context, job *Job) JobView {
	for {
		view, updated := job.Snapshot(0)
		if view.Status != JobRunning {
			return view
		}
		select {
		case <-updated:
		case <-ctx.Done():
			return view
		}
	}
}
