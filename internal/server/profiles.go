package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

const (
	profilesFileName = "profiles.json"
	maxProfiles      = 50
)

var (
	errProfileNotFound      = errors.New("profile not found")
	errProfileDuplicateName = errors.New("a profile with that name already exists")
)

// WorkspaceProfile groups a set of projects and shared plugins so developers
// can switch between multi-service stacks in one click or CLI command.
type WorkspaceProfile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Projects    []string  `json:"projects"`
	Plugins     []string  `json:"plugins,omitempty"`
	StopOthers  bool      `json:"stop_others"`
	LastUsedAt  time.Time `json:"last_used_at,omitzero"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type profilesFile struct {
	ActiveID string             `json:"active_id,omitempty"`
	Profiles []WorkspaceProfile `json:"profiles"`
}

type profileStore struct {
	path     string
	mu       sync.Mutex
	activeID string
	items    map[string]WorkspaceProfile
}

func loadProfiles(dataDir string) (*profileStore, error) {
	st := &profileStore{
		path:  filepath.Join(dataDir, profilesFileName),
		items: map[string]WorkspaceProfile{},
	}
	data, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var pf profilesFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", st.path, err)
	}
	st.activeID = pf.ActiveID
	for _, p := range pf.Profiles {
		if p.ID != "" {
			st.items[p.ID] = cloneProfile(p)
		}
	}
	return st, nil
}

func cloneProfile(p WorkspaceProfile) WorkspaceProfile {
	cp := p
	cp.Projects = append([]string(nil), p.Projects...)
	cp.Plugins = append([]string(nil), p.Plugins...)
	return cp
}

func (st *profileStore) list() ([]WorkspaceProfile, string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]WorkspaceProfile, 0, len(st.items))
	for _, p := range st.items {
		out = append(out, cloneProfile(p))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, st.activeID
}

func (st *profileStore) get(id string) (WorkspaceProfile, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.items[id]
	if !ok {
		return WorkspaceProfile{}, false
	}
	return cloneProfile(p), true
}

func (st *profileStore) findByIDOrName(query string) (WorkspaceProfile, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if p, ok := st.items[query]; ok {
		return cloneProfile(p), true
	}
	q := strings.ToLower(strings.TrimSpace(query))
	for _, p := range st.items {
		if strings.ToLower(p.Name) == q {
			return cloneProfile(p), true
		}
	}
	return WorkspaceProfile{}, false
}

func (st *profileStore) upsert(p WorkspaceProfile) (WorkspaceProfile, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	lowerName := strings.ToLower(p.Name)
	for id, existing := range st.items {
		if id != p.ID && strings.ToLower(existing.Name) == lowerName {
			return WorkspaceProfile{}, errProfileDuplicateName
		}
	}
	if p.ID == "" {
		if len(st.items) >= maxProfiles {
			return WorkspaceProfile{}, fmt.Errorf("maximum of %d profiles reached", maxProfiles)
		}
		id, err := randomString(9)
		if err != nil {
			return WorkspaceProfile{}, err
		}
		p.ID = id
	} else if prev, ok := st.items[p.ID]; ok {
		p.LastUsedAt = prev.LastUsedAt
	} else {
		return WorkspaceProfile{}, errProfileNotFound
	}
	p.UpdatedAt = time.Now().UTC()
	st.items[p.ID] = cloneProfile(p)
	if err := st.saveLocked(); err != nil {
		return WorkspaceProfile{}, err
	}
	return cloneProfile(p), nil
}

func (st *profileStore) markActivated(id string, at time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if p, ok := st.items[id]; ok {
		p.LastUsedAt = at.UTC()
		st.items[id] = p
		st.activeID = id
		_ = st.saveLocked()
	}
}

func (st *profileStore) remove(id string) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.items[id]; !ok {
		return false, nil
	}
	delete(st.items, id)
	if st.activeID == id {
		st.activeID = ""
	}
	if err := st.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (st *profileStore) saveLocked() error {
	list := make([]WorkspaceProfile, 0, len(st.items))
	for _, p := range st.items {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(profilesFile{ActiveID: st.activeID, Profiles: list}, "", "  ")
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

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func (s *Server) registerProfiles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/profiles", s.handleListProfiles)
	mux.HandleFunc("POST /api/v2/profiles", s.handleSaveProfile)
	mux.HandleFunc("DELETE /api/v2/profiles/{id}", s.handleDeleteProfile)
	mux.HandleFunc("POST /api/v2/profiles/{id}/activate", s.handleActivateProfile)
}

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	list, activeID := s.profiles.list()
	writeJSON(w, http.StatusOK, map[string]any{
		"profiles":  list,
		"active_id": activeID,
	})
}

func (s *Server) captureRunningStack(ctx context.Context) (projects []string, plugins []string) {
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, nil
	}
	stack := s.selfComposeProject(ctx)
	projSet := map[string]bool{}
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		if pid := c.Labels[docker.LabelProject]; pid != "" {
			projSet[pid] = true
		}
	}
	for pid := range projSet {
		projects = append(projects, pid)
	}
	sort.Strings(projects)

	for _, def := range pluginDefs {
		if c := matchPluginContainer(containers, stack, def); c != nil && c.State == "running" {
			plugins = append(plugins, def.ID)
		}
	}
	return projects, plugins
}

func (s *Server) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             string   `json:"id"`
		Name           string   `json:"name"`
		Description    string   `json:"description"`
		Projects       []string `json:"projects"`
		Plugins        []string `json:"plugins"`
		StopOthers     bool     `json:"stop_others"`
		CaptureRunning bool     `json:"capture_running"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if len(req.Name) > 80 {
		writeError(w, http.StatusBadRequest, "name is too long (max 80 chars)")
		return
	}
	if req.CaptureRunning {
		projs, plugs := s.captureRunningStack(r.Context())
		req.Projects = projs
		req.Plugins = plugs
	}
	req.Projects = dedupStrings(req.Projects)
	req.Plugins = dedupStrings(req.Plugins)
	for _, pid := range req.Plugins {
		if _, ok := findPlugin(pid); !ok {
			writeError(w, http.StatusBadRequest, "unknown plugin: "+pid)
			return
		}
	}
	if len(req.Projects) == 0 && len(req.Plugins) == 0 {
		writeError(w, http.StatusBadRequest, "select at least one project or plugin (or have a running stack to capture)")
		return
	}

	saved, err := s.profiles.upsert(WorkspaceProfile{
		ID:          strings.TrimSpace(req.ID),
		Name:        req.Name,
		Description: strings.TrimSpace(req.Description),
		Projects:    req.Projects,
		Plugins:     req.Plugins,
		StopOthers:  req.StopOthers,
	})
	if errors.Is(err, errProfileNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, errProfileDuplicateName) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	removed, err := s.profiles.remove(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleActivateProfile(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("id")
	prof, ok := s.profiles.findByIDOrName(key)
	if !ok {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	var req struct {
		StopOthers *bool `json:"stop_others"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	stopOthers := prof.StopOthers
	if req.StopOthers != nil {
		stopOthers = *req.StopOthers
	}

	job, err := s.jobs.Start("profile:"+prof.Name, "_profile", func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] Switching to workspace profile %q\n", prof.Name)
		targetSet := map[string]bool{}
		for _, pid := range prof.Projects {
			targetSet[pid] = true
		}

		results, _ := s.scan(false)
		byID := map[string]string{} // id -> root
		nameByID := map[string]string{}
		for _, res := range results {
			if id, err := s.opts.Env.ProjectIdentity(res.Root); err == nil && id != nil {
				byID[id.ID] = res.Root
				nameByID[id.ID] = res.Name
			}
		}

		// 1. Stop projects outside the profile when stop_others is enabled.
		if stopOthers {
			containers, err := s.opts.Engine.ListAllContainers(ctx)
			if err == nil {
				runningOutside := map[string]bool{}
				for _, c := range containers {
					if c.State == "running" {
						if pid := c.Labels[docker.LabelProject]; pid != "" && !targetSet[pid] {
							runningOutside[pid] = true
						}
					}
				}
				var toStop []string
				for pid := range runningOutside {
					toStop = append(toStop, pid)
				}
				sort.Strings(toStop)
				for _, pid := range toStop {
					root, known := byID[pid]
					if !known {
						continue
					}
					fmt.Fprintf(job, "[SLD] Stopping %s (outside profile)…\n", nameByID[pid])
					if err := s.newRunner(job).Stop(ctx, root); err != nil {
						fmt.Fprintf(job, "[SLD] ⚠️  could not stop %s: %v\n", nameByID[pid], err)
					} else {
						s.recordRunning(pid, "stop")
					}
				}
			}
		}

		// 2. Ensure required shared plugins are running.
		for _, pluginID := range prof.Plugins {
			def, found := findPlugin(pluginID)
			if !found {
				continue
			}
			fmt.Fprintf(job, "[SLD] Ensuring plugin %s is running…\n", def.Name)
			c, err := s.ensurePluginContainer(ctx, def)
			if err != nil {
				fmt.Fprintf(job, "[SLD] ⚠️  plugin %s failed: %v\n", def.Name, err)
				continue
			}
			if c != nil && c.State != "running" {
				if err := s.opts.Engine.StartContainer(ctx, c.ID); err != nil {
					fmt.Fprintf(job, "[SLD] ⚠️  could not start plugin %s: %v\n", def.Name, err)
				}
			}
		}

		// 3. Start profile projects.
		var failed []string
		for _, pid := range prof.Projects {
			root, known := byID[pid]
			if !known {
				fmt.Fprintf(job, "[SLD] ⚠️  project %s not found in workspace; skipping\n", pid)
				continue
			}
			fmt.Fprintf(job, "[SLD] Starting %s…\n", nameByID[pid])
			if err := s.newRunner(job).Start(ctx, root); err != nil {
				fmt.Fprintf(job, "[SLD] ⚠️  %s failed to start: %v\n", nameByID[pid], err)
				failed = append(failed, nameByID[pid])
			} else {
				s.recordRunning(pid, "start")
				s.activity.clearSlept(pid)
			}
		}

		s.profiles.markActivated(prof.ID, time.Now())
		s.invalidateScan()
		if len(failed) > 0 {
			errMsg := fmt.Sprintf("profile %q finished with failures: %s", prof.Name, strings.Join(failed, ", "))
			s.pushAlert("error", "profile", fmt.Sprintf("Profile %q partially failed", prof.Name), errMsg, "/projects", "")
			return errors.New(errMsg)
		}
		s.pushAlert("info", "profile",
			fmt.Sprintf("Switched to profile %q", prof.Name),
			fmt.Sprintf("%d project(s) and %d plugin(s) are active.", len(prof.Projects), len(prof.Plugins)),
			"/projects", "")
		fmt.Fprintf(job, "[SLD] ✅ Workspace profile %q is active.\n", prof.Name)
		return nil
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "another profile switch is already running", "job_id": busy.JobID})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, view)
}

