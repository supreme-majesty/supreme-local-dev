package server

import (
	"bytes"
	"context"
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

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

const (
	schedulesFileName = "schedules.json"
	maxSchedules      = 100
)

// Schedule defines a recurring local maintenance job or project task.
type Schedule struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Enabled      bool                 `json:"enabled"`
	Cron         string               `json:"cron"`
	Kind         string               `json:"kind"` // "docker_prune" | "db_checkpoint" | "project_task"
	ProjectID    string               `json:"project_id,omitempty"`
	App          string               `json:"app,omitempty"`
	Command      string               `json:"command,omitempty"`
	Label        string               `json:"label,omitempty"`
	PruneOptions *docker.PruneOptions `json:"prune_options,omitempty"`
	LastRunAt    time.Time            `json:"last_run_at,omitzero"`
	LastStatus   string               `json:"last_status,omitempty"` // "running" | "succeeded" | "failed"
	LastError    string               `json:"last_error,omitempty"`
	LastSummary  string               `json:"last_summary,omitempty"`
	NextRunAt    time.Time            `json:"next_run_at,omitzero"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

// --- Zero-dependency 5-field cron evaluator ---

type cronExpr struct {
	min        [60]bool
	hour       [24]bool
	dom        [32]bool // 1..31
	month      [13]bool // 1..12
	dow        [7]bool  // 0=Sun..6=Sat
	domWild    bool
	dowWild    bool
}

func parseCron(spec string) (*cronExpr, error) {
	spec = strings.TrimSpace(spec)
	switch strings.ToLower(spec) {
	case "@hourly":
		spec = "0 * * * *"
	case "@daily", "@midnight":
		spec = "0 0 * * *"
	case "@weekly":
		spec = "0 0 * * 0"
	}
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return nil, errors.New("cron expression must have 5 fields (minute hour day-of-month month day-of-week)")
	}
	c := &cronExpr{
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}
	if err := parseCronField(fields[0], 0, 59, c.min[:], false); err != nil {
		return nil, fmt.Errorf("minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, c.hour[:], false); err != nil {
		return nil, fmt.Errorf("hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, c.dom[:], false); err != nil {
		return nil, fmt.Errorf("day-of-month field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, c.month[:], false); err != nil {
		return nil, fmt.Errorf("month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, c.dow[:], true); err != nil {
		return nil, fmt.Errorf("day-of-week field: %w", err)
	}
	return c, nil
}

func parseCronField(field string, minVal, maxVal int, out []bool, isDOW bool) error {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return errors.New("empty list item")
		}
		step := 1
		rangePart := part
		if strings.Contains(part, "/") {
			pieces := strings.Split(part, "/")
			if len(pieces) != 2 {
				return fmt.Errorf("invalid step %q", part)
			}
			s, err := strconv.Atoi(pieces[1])
			if err != nil || s <= 0 {
				return fmt.Errorf("invalid step value %q", pieces[1])
			}
			step = s
			rangePart = pieces[0]
		}

		var start, end int
		switch {
		case rangePart == "*":
			start, end = minVal, maxVal
			if isDOW {
				end = 6
			}
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return fmt.Errorf("invalid range %q", rangePart)
			}
			a, err1 := strconv.Atoi(bounds[0])
			b, err2 := strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
				return fmt.Errorf("range %q out of bounds [%d..%d]", rangePart, minVal, maxVal)
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minVal || v > maxVal {
				return fmt.Errorf("value %q out of bounds [%d..%d]", rangePart, minVal, maxVal)
			}
			if strings.Contains(part, "/") {
				start, end = v, maxVal
				if isDOW {
					end = 6
				}
			} else {
				start, end = v, v
			}
		}

		for v := start; v <= end; v += step {
			idx := v
			if isDOW && idx == 7 {
				idx = 0
			}
			if idx >= 0 && idx < len(out) {
				out[idx] = true
			}
		}
	}
	return nil
}

func (c *cronExpr) matches(t time.Time) bool {
	if !c.min[t.Minute()] || !c.hour[t.Hour()] || !c.month[int(t.Month())] {
		return false
	}
	domOK := c.dom[t.Day()]
	dowOK := c.dow[int(t.Weekday())]
	if !c.domWild && !c.dowWild {
		return domOK || dowOK
	}
	return domOK && dowOK
}

// nextAfter returns the first matching minute strictly after after (within 366 days).
func (c *cronExpr) nextAfter(after time.Time) time.Time {
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(366 * 24 * time.Hour)
	for t.Before(limit) {
		if !c.month[int(t.Month())] {
			// Skip to start of next month.
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		domOK := c.dom[t.Day()]
		dowOK := c.dow[int(t.Weekday())]
		dayMatch := domOK && dowOK
		if !c.domWild && !c.dowWild {
			dayMatch = domOK || dowOK
		}
		if !dayMatch {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.hour[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if c.min[t.Minute()] {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

// --- Schedule store ---

type scheduleStore struct {
	path     string
	mu       sync.Mutex
	items    map[string]Schedule
	running  map[string]bool
	lastTick map[string]int64 // schedule id -> unix minute last fired
}

func loadSchedules(dataDir string) (*scheduleStore, error) {
	st := &scheduleStore{
		path:     filepath.Join(dataDir, schedulesFileName),
		items:    map[string]Schedule{},
		running:  map[string]bool{},
		lastTick: map[string]int64{},
	}
	data, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Schedule
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", st.path, err)
	}
	for _, sc := range list {
		if sc.ID != "" {
			if sc.LastStatus == "running" {
				sc.LastStatus = "failed"
				sc.LastError = "interrupted by SLD restart"
			}
			st.items[sc.ID] = sc
		}
	}
	return st, nil
}

func (st *scheduleStore) list(now time.Time) []Schedule {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Schedule, 0, len(st.items))
	for _, sc := range st.items {
		cp := cloneSchedule(sc)
		if cp.Enabled {
			if expr, err := parseCron(cp.Cron); err == nil {
				cp.NextRunAt = expr.nextAfter(now)
			}
		} else {
			cp.NextRunAt = time.Time{}
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (st *scheduleStore) get(id string) (Schedule, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	sc, ok := st.items[id]
	if !ok {
		return Schedule{}, false
	}
	return cloneSchedule(sc), true
}

func (st *scheduleStore) upsert(sc Schedule, now time.Time) (Schedule, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if sc.ID == "" {
		if len(st.items) >= maxSchedules {
			return Schedule{}, fmt.Errorf("maximum of %d schedules reached", maxSchedules)
		}
		id, err := randomString(9)
		if err != nil {
			return Schedule{}, err
		}
		sc.ID = id
	} else if prev, ok := st.items[sc.ID]; ok {
		// Preserve run history on edit.
		sc.LastRunAt = prev.LastRunAt
		sc.LastStatus = prev.LastStatus
		sc.LastError = prev.LastError
		sc.LastSummary = prev.LastSummary
	}
	sc.UpdatedAt = now.UTC()
	st.items[sc.ID] = cloneSchedule(sc)
	if err := st.saveLocked(); err != nil {
		return Schedule{}, err
	}
	cp := cloneSchedule(sc)
	if cp.Enabled {
		if expr, err := parseCron(cp.Cron); err == nil {
			cp.NextRunAt = expr.nextAfter(now)
		}
	}
	return cp, nil
}

func (st *scheduleStore) remove(id string) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.items[id]; !ok {
		return false, nil
	}
	delete(st.items, id)
	delete(st.lastTick, id)
	if err := st.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (st *scheduleStore) markRunning(id string, now time.Time) (Schedule, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.running[id] {
		return Schedule{}, false
	}
	sc, ok := st.items[id]
	if !ok {
		return Schedule{}, false
	}
	st.running[id] = true
	sc.LastRunAt = now.UTC()
	sc.LastStatus = "running"
	sc.LastError = ""
	st.items[id] = sc
	_ = st.saveLocked()
	return cloneSchedule(sc), true
}

func (st *scheduleStore) markFinished(id, summary string, runErr error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.running, id)
	sc, ok := st.items[id]
	if !ok {
		return
	}
	if runErr != nil {
		sc.LastStatus = "failed"
		sc.LastError = runErr.Error()
		sc.LastSummary = summary
	} else {
		sc.LastStatus = "succeeded"
		sc.LastError = ""
		sc.LastSummary = summary
	}
	st.items[id] = sc
	_ = st.saveLocked()
}

func (st *scheduleStore) saveLocked() error {
	list := make([]Schedule, 0, len(st.items))
	for _, sc := range st.items {
		cp := sc
		cp.NextRunAt = time.Time{} // computed dynamically
		list = append(list, cp)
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

func cloneSchedule(sc Schedule) Schedule {
	cp := sc
	if sc.PruneOptions != nil {
		p := *sc.PruneOptions
		cp.PruneOptions = &p
	}
	return cp
}

// --- Runner & HTTP API ---

func (s *Server) registerSchedules(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/schedules", s.handleListSchedules)
	mux.HandleFunc("POST /api/v2/schedules", s.handleCreateSchedule)
	mux.HandleFunc("PUT /api/v2/schedules/{id}", s.handleUpdateSchedule)
	mux.HandleFunc("DELETE /api/v2/schedules/{id}", s.handleDeleteSchedule)
	mux.HandleFunc("POST /api/v2/schedules/{id}/run", s.handleRunScheduleNow)
}

func validateSchedule(sc *Schedule) error {
	sc.Name = strings.TrimSpace(sc.Name)
	if sc.Name == "" {
		return errors.New("name is required")
	}
	if len(sc.Name) > 120 {
		return errors.New("name is too long (max 120 chars)")
	}
	sc.Cron = strings.TrimSpace(sc.Cron)
	if _, err := parseCron(sc.Cron); err != nil {
		return err
	}
	sc.Kind = strings.TrimSpace(sc.Kind)
	switch sc.Kind {
	case "docker_prune":
		if sc.PruneOptions == nil {
			sc.PruneOptions = &docker.PruneOptions{DanglingImages: true, BuildCache: true}
		}
		if !sc.PruneOptions.DanglingImages && !sc.PruneOptions.BuildCache && !sc.PruneOptions.StoppedContainers {
			return errors.New("select at least one cleanup category")
		}
		sc.ProjectID, sc.App, sc.Command, sc.Label = "", "", "", ""
	case "db_checkpoint":
		sc.ProjectID = strings.TrimSpace(sc.ProjectID)
		if sc.ProjectID == "" {
			return errors.New("project_id is required for db_checkpoint")
		}
		sc.App, sc.Command, sc.PruneOptions = "", "", nil
	case "project_task":
		sc.ProjectID = strings.TrimSpace(sc.ProjectID)
		sc.Command = strings.TrimSpace(sc.Command)
		if sc.ProjectID == "" {
			return errors.New("project_id is required for project_task")
		}
		if sc.Command == "" {
			return errors.New("command is required for project_task")
		}
		if len(sc.Command) > maxCommandLen {
			return errors.New("command is too long")
		}
		sc.Label, sc.PruneOptions = "", nil
	default:
		return fmt.Errorf("unknown schedule kind %q (use docker_prune, db_checkpoint, or project_task)", sc.Kind)
	}
	return nil
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.schedules.list(time.Now()))
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var sc Schedule
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&sc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	sc.ID = ""
	if err := validateSchedule(&sc); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := s.schedules.upsert(sc, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, ok := s.schedules.get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "schedule not found")
		return
	}
	var patch struct {
		Name         *string              `json:"name"`
		Enabled      *bool                `json:"enabled"`
		Cron         *string              `json:"cron"`
		Kind         *string              `json:"kind"`
		ProjectID    *string              `json:"project_id"`
		App          *string              `json:"app"`
		Command      *string              `json:"command"`
		Label        *string              `json:"label"`
		PruneOptions *docker.PruneOptions `json:"prune_options"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if patch.Name != nil {
		existing.Name = *patch.Name
	}
	if patch.Enabled != nil {
		existing.Enabled = *patch.Enabled
	}
	if patch.Cron != nil {
		existing.Cron = *patch.Cron
	}
	if patch.Kind != nil {
		existing.Kind = *patch.Kind
	}
	if patch.ProjectID != nil {
		existing.ProjectID = *patch.ProjectID
	}
	if patch.App != nil {
		existing.App = *patch.App
	}
	if patch.Command != nil {
		existing.Command = *patch.Command
	}
	if patch.Label != nil {
		existing.Label = *patch.Label
	}
	if patch.PruneOptions != nil {
		existing.PruneOptions = patch.PruneOptions
	}
	if err := validateSchedule(&existing); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := s.schedules.upsert(existing, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	removed, err := s.schedules.remove(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "schedule not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) runScheduleAsync(parent context.Context, sc Schedule, logResult bool) {
	go func() {
		runCtx, cancel := context.WithTimeout(parent, 30*time.Minute)
		defer cancel()
		var summary string
		var runErr error
		func() {
			defer func() {
				if p := recover(); p != nil {
					runErr = fmt.Errorf("internal error: %v", p)
				}
			}()
			summary, runErr = s.executeSchedule(runCtx, sc)
		}()
		if logResult {
			if runErr != nil {
				fmt.Printf("[SLD] ⚠️  scheduled job %q failed: %v\n", sc.Name, runErr)
			} else {
				fmt.Printf("[SLD] ✅ scheduled job %q: %s\n", sc.Name, summary)
			}
		}
		if runErr != nil {
			s.pushAlert("error", "schedule",
				fmt.Sprintf("Scheduled job %q failed", sc.Name),
				runErr.Error(),
				"/settings", "sched-fail:"+sc.ID)
		}
		s.schedules.markFinished(sc.ID, summary, runErr)
	}()
}

func (s *Server) handleRunScheduleNow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.schedules.get(id); !ok {
		writeError(w, http.StatusNotFound, "schedule not found")
		return
	}
	sc, started := s.schedules.markRunning(id, time.Now())
	if !started {
		writeError(w, http.StatusConflict, "schedule is already running")
		return
	}
	s.runScheduleAsync(context.Background(), sc, false)
	writeJSON(w, http.StatusAccepted, sc)
}

// RunSchedules evaluates scheduled jobs every 30 seconds until ctx ends.
func (s *Server) RunSchedules(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.runDueSchedules(ctx, now)
		}
	}
}

func (s *Server) runDueSchedules(ctx context.Context, now time.Time) {
	minuteKey := now.Truncate(time.Minute).Unix()
	due := []Schedule{}
	s.schedules.mu.Lock()
	for id, sc := range s.schedules.items {
		if !sc.Enabled || s.schedules.running[id] || s.schedules.lastTick[id] == minuteKey {
			continue
		}
		expr, err := parseCron(sc.Cron)
		if err != nil || !expr.matches(now) {
			continue
		}
		s.schedules.lastTick[id] = minuteKey
		due = append(due, cloneSchedule(sc))
	}
	s.schedules.mu.Unlock()

	for _, item := range due {
		sc, started := s.schedules.markRunning(item.ID, now)
		if !started {
			continue
		}
		s.runScheduleAsync(ctx, sc, true)
	}
}

func (s *Server) executeSchedule(ctx context.Context, sc Schedule) (string, error) {
	switch sc.Kind {
	case "docker_prune":
		inspector, ok := s.opts.Engine.(docker.DiskInspector)
		if !ok {
			return "", errors.New("Docker disk cleanup is not supported by this engine")
		}
		opts := docker.PruneOptions{DanglingImages: true, BuildCache: true}
		if sc.PruneOptions != nil {
			opts = *sc.PruneOptions
		}
		res, err := inspector.PruneSafe(ctx, opts)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Reclaimed %s (%d images, %d cache, %d containers)",
			humanBytes(int64(res.TotalReclaimed)), res.ImagesDeleted, res.BuildCacheDeleted, res.ContainersDeleted), nil

	case "db_checkpoint":
		p, ok := s.lookup(sc.ProjectID)
		if !ok {
			return "", fmt.Errorf("project %s not found", sc.ProjectID)
		}
		identity, err := s.opts.Env.ProjectIdentity(p.Root)
		if err != nil {
			return "", err
		}
		containers, err := s.opts.Engine.ListProjectContainers(ctx, identity.ID)
		if err != nil {
			return "", err
		}
		sort.Slice(containers, func(i, j int) bool { return containers[i].Name < containers[j].Name })
		_, envDB := projectEnvDatabase(p.Root)
		var target *DBServer
		for _, c := range containers {
			if c.State != "running" {
				continue
			}
			img := c.Image
			engine := dbEngine(img)
			var cfgEnv []string
			if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil && info.Config != nil {
				if engine == "" && info.Config.Image != "" {
					img = info.Config.Image
					engine = dbEngine(img)
				}
				cfgEnv = info.Config.Env
			}
			if engine == "" {
				continue
			}
			target = &DBServer{
				Container: c.Name, Engine: engine, Image: img, State: c.State, actual: c,
				cred: credentialsFromEnv(engine, cfgEnv),
				Main: envValue(cfgEnv, "MARIADB_DATABASE", "MYSQL_DATABASE", "POSTGRES_DB"),
			}
			break
		}
		if target == nil {
			return "", errors.New("no running database container found for this project")
		}
		dbName := envDB
		if dbName == "" {
			dbName = target.Main
		}
		if dbName == "" {
			return "", errors.New("could not determine project database name")
		}
		label := strings.TrimSpace(sc.Label)
		if label == "" {
			label = "scheduled: " + sc.Name
		}
		var out bytes.Buffer
		cp, err := s.takeCheckpoint(ctx, &out, sc.ProjectID, target, dbName, label, true)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Saved checkpoint %s (%s)", cp.ID, humanBytes(cp.Size)), nil

	case "project_task":
		p, ok := s.lookup(sc.ProjectID)
		if !ok {
			return "", fmt.Errorf("project %s not found", sc.ProjectID)
		}
		cfg, _, _ := v2.LoadProjectConfig(p.Root)
		cmd := sc.Command
		app := sc.App
		if cfg != nil {
			for _, t := range projectTasks(p.Root, cfg) {
				if t.Name == cmd && (app == "" || app == t.App) {
					cmd, app = t.Command, t.App
					break
				}
			}
		}
		var out bytes.Buffer
		if err := s.runInApp(ctx, &out, p.Root, cfg, app, cmd); err != nil {
			return lastOutputLine(out.String()), err
		}
		summary := lastOutputLine(out.String())
		if summary == "" {
			summary = "Completed"
		}
		return summary, nil

	default:
		return "", fmt.Errorf("unsupported schedule kind %q", sc.Kind)
	}
}

