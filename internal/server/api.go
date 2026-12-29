package server

import (
	"bufio"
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

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/dns"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

// Options configure the control-plane API.
type Options struct {
	Engine     docker.EngineClient
	Env        *hostenv.Env
	Auth       *Auth
	Workspaces []string // folders scanned for projects
	Version    string
}

// Server is the V2 control-plane API.
type Server struct {
	opts             Options
	jobs             *Jobs
	settings         *settingsStore
	shareTunnels     *shareTunnelStore
	usage            *usageCache        // recent container stats samples
	xrayReplayURL    string             // optional test override for X-Ray replay target
	mailpitURL       string             // optional test override for Mailpit API base URL
	s3EndpointURL    string             // optional test override for S3/MinIO endpoint URL
	meiliURL         string             // optional test override for Meilisearch endpoint URL
	rabbitURL        string             // optional test override for RabbitMQ Management URL
	soketiURL        string             // optional test override for Soketi endpoint URL
	chaosUpstreamURL string             // optional test override for Chaos proxy upstream URL
	osvEndpointURL   string             // optional test override for OSV.dev batch CVE endpoint
	activity         *activityTracker   // router traffic per host, for auto-sleep
	captures         *captureStore      // requests captured on Share tunnels (memory only)
	dumps            *dumpStore         // live debug dumps from local apps (memory only)
	wake             *autoWakeState     // Traefik fallback auto-wake state
	chaos            *chaosState        // Traefik chaos fault/latency simulator state
	mocks            *mockStore         // local Mock API routes + hit log
	savedReqs        *savedRequestStore // saved API Lab / webhook requests
	schedules        *scheduleStore     // scheduled maintenance & project tasks
	profiles         *profileStore      // saved multi-project workspace profiles
	alerts           *alertStore        // proactive activity & health notifications
	metrics          *metricsHistory    // 30-min resource + HTTP latency ring buffer
	otel             *otelStore         // OpenTelemetry local trace collector ring buffer

	savedQueriesOnce sync.Once
	savedQueries     *savedQueryStore
	replSnippetsOnce sync.Once
	replSnippets     *replSnippetStore

	mu        sync.Mutex
	projects  map[string]v2.ScanResult // project id -> last scan result
	scanned   []v2.ScanResult          // deterministically ordered cache snapshot
	scannedAt time.Time
}

// New creates the API.
func New(opts Options) *Server {
	settings, err := loadSettings(opts.Env.DataDir())
	if err != nil {
		fmt.Printf("[SLD] ⚠️  %v — using default automation settings\n", err)
		settings = &settingsStore{path: filepath.Join(opts.Env.DataDir(), "settings.json"), s: defaultSettings()}
	}
	shareTunnels, err := loadShareTunnels(opts.Env.DataDir())
	if err != nil {
		fmt.Printf("[SLD] ⚠️  %v — starting with empty share tunnel config\n", err)
		shareTunnels = &shareTunnelStore{path: filepath.Join(opts.Env.DataDir(), "share-tunnels.json"), items: map[string]shareTunnelConfig{}}
	}
	savedReqs, err := loadSavedRequests(opts.Env.DataDir())
	if err != nil {
		fmt.Printf("[SLD] ⚠️  %v — starting with empty API Lab saved requests\n", err)
		savedReqs = &savedRequestStore{path: filepath.Join(opts.Env.DataDir(), savedRequestsFileName), items: map[string]SavedRequest{}}
	}
	schedules, err := loadSchedules(opts.Env.DataDir())
	if err != nil {
		fmt.Printf("[SLD] ⚠️  %v — starting with empty schedules\n", err)
		schedules = &scheduleStore{path: filepath.Join(opts.Env.DataDir(), schedulesFileName), items: map[string]Schedule{}, running: map[string]bool{}, lastTick: map[string]int64{}}
	}
	profiles, err := loadProfiles(opts.Env.DataDir())
	if err != nil {
		fmt.Printf("[SLD] ⚠️  %v — starting with empty workspace profiles\n", err)
		profiles = &profileStore{path: filepath.Join(opts.Env.DataDir(), profilesFileName), items: map[string]WorkspaceProfile{}}
	}
	if tld, ok := opts.Env.SavedTLD(); ok {
		config.SetActiveTLD(tld)
	}
	srv := &Server{opts: opts, jobs: NewJobs(), settings: settings, shareTunnels: shareTunnels, usage: &usageCache{}, activity: newActivityTracker(), captures: &captureStore{}, dumps: &dumpStore{}, wake: newAutoWakeState(), chaos: newChaosState(), savedReqs: savedReqs, schedules: schedules, profiles: profiles, alerts: newAlertStore(), metrics: newMetricsHistory(), otel: newOtelStore(), projects: map[string]v2.ScanResult{}}
	srv.initAutoWake()
	srv.initChaos()
	srv.initMocks()
	return srv
}

// Register adds the /api/v2 routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/auth/login", s.opts.Auth.handleLogin)
	mux.HandleFunc("POST /api/v2/auth/logout", s.opts.Auth.handleLogout)
	mux.HandleFunc("GET /api/v2/auth/status", s.opts.Auth.handleStatus)

	mux.HandleFunc("GET /api/v2/system", s.handleSystem)
	mux.HandleFunc("POST /api/v2/system/init", s.handleSystemInit)
	mux.HandleFunc("GET /api/v2/system/ca.crt", s.handleCACert)
	s.registerRouterPorts(mux)
	s.registerTLD(mux)
	s.registerDisk(mux)
	s.registerPorts(mux)

	mux.HandleFunc("GET /api/v2/projects", s.handleProjects)
	mux.HandleFunc("GET /api/v2/projects/{id}", s.handleProject)
	mux.HandleFunc("POST /api/v2/projects/{id}/{action}", s.handleProjectAction)
	mux.HandleFunc("GET /api/v2/projects/{id}/logs", s.handleLogs)
	mux.HandleFunc("GET /api/v2/projects/{id}/tasks", s.handleTasks)
	mux.HandleFunc("GET /api/v2/projects/{id}/health", s.handleProjectHealth)
	mux.HandleFunc("GET /api/v2/usage", s.handleUsage)
	mux.HandleFunc("POST /api/v2/projects/{id}/exec", s.handleExec)
	mux.HandleFunc("POST /api/v2/projects/{id}/containers/{name}/{action}", s.handleContainerAction)
	// The Artisan console (more specific than the legacy host-PHP route).
	mux.HandleFunc("POST /api/artisan/run", s.handleArtisanRun)
	// Editors open through URL schemes in the browser (the container cannot start them).
	mux.HandleFunc("GET /api/system/editors", s.handleEditors)
	mux.HandleFunc("POST /api/system/open-editor", s.handleOpenEditor)

	mux.HandleFunc("POST /api/v2/projects/{id}/autostart", s.handleAutostart)
	mux.HandleFunc("POST /api/v2/projects/{id}/sleep-exempt", s.handleSleepExempt)
	mux.HandleFunc("POST /api/v2/projects/bulk", s.handleBulkAction)
	mux.HandleFunc("GET /api/v2/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/v2/settings", s.handlePutSettings)

	mux.HandleFunc("GET /api/v2/jobs/{id}", s.handleJob)
	mux.HandleFunc("GET /api/v2/jobs/{id}/events", s.handleJobEvents)

	// The original dashboard pages, backed by Docker.
	s.registerClassic(mux)
	s.registerPlugins(mux)
	s.registerShare(mux)
	s.registerCreate(mux)
	s.registerProjectFiles(mux)
	s.registerParking(mux)
	s.registerDockerize(mux)
	s.registerSystemLogs(mux)
	s.registerHTTPS(mux)
	s.registerDBBranches(mux)
	s.registerXRay(mux)
	s.registerShell(mux)
	s.registerMail(mux)
	s.registerRuntimeSettings(mux)
	s.registerWorkers(mux)
	s.registerBlueprints(mux)
	s.registerChecklist(mux)
	s.registerDumps(mux)
	s.registerRedisBrowser(mux)
	s.registerS3Browser(mux)
	s.registerPluginInspectors(mux)
	s.registerSchedules(mux)
	s.registerProfiles(mux)
	s.registerAlerts(mux)
	s.registerChaos(mux)
	s.registerMocks(mux)
	s.registerOpenAPI(mux)
	s.registerWorktrees(mux)
	s.registerGitBranches(mux)
	s.registerContainerTop(mux)
	s.registerTeamManifest(mux)
	s.registerFailedJobs(mux)
	s.registerBundles(mux)
	s.registerDoctorTools(mux)
	s.registerMetricsHistory(mux)
	s.registerMCP(mux)
	s.registerOtel(mux)
	s.registerSQLProfiler(mux)
	s.registerSnapshots(mux)
	s.registerBugReports(mux)
	s.registerEnvVault(mux)
	s.registerDBPull(mux)
	s.registerTopology(mux)
	s.registerSecurityRadar(mux)
	s.registerLauncher(mux)
	s.registerDBStudioPro(mux)
	s.registerStructuredLogs(mux)
	s.registerRepl(mux)
}

// newRunner creates a runner whose output goes to w. Each job gets its own
// runner so concurrent jobs don't share output or build-log settings.
func (s *Server) newRunner(w io.Writer) *v2.Runner {
	r := v2.NewRunner(s.opts.Engine)
	r.SetEnv(s.opts.Env)
	r.SetOutput(w)
	return r
}

// --- projects ---

// ProjectView is a project as shown on the dashboard.
type ProjectView struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Folder     string       `json:"folder"` // relative to its workspace
	Path       string       `json:"path,omitempty"`
	Status     string       `json:"status"` // running, partial, stopped, not-configured, undetected, invalid
	Configured bool         `json:"configured"`
	Apps       []AppView    `json:"apps"`
	Containers int          `json:"containers"`
	Running    int          `json:"running"`
	Problems   []string     `json:"problems,omitempty"`
	JobID      string       `json:"job_id,omitempty"` // running operation, if any
	Autostart  bool         `json:"autostart"`        // starts whenever SLD starts
	Services   []ServiceRef `json:"services,omitempty"`
	Dockerized bool         `json:"dockerized"`          // own compose file or Dockerfile, or has containers
	ParkedIn   string       `json:"parked_in,omitempty"` // parked/linked folder that covers it, relative to its workspace
	TLS        bool         `json:"tls"`                 // served over HTTPS (domain.tls)
	Tags       []string     `json:"tags,omitempty"`
	Category   string       `json:"category,omitempty"`
	Ghost      bool         `json:"ghost,omitempty"`
	// SleepExempt: auto-sleep never stops this project.
	SleepExempt bool `json:"sleep_exempt,omitempty"`
	// AutoSlept: auto-sleep stopped it (no requests for a while) and it has not run since.
	AutoSlept bool `json:"auto_slept,omitempty"`
	// GitBranch is the checked-out Git branch (or short commit SHA when GitDetached).
	GitBranch   string `json:"git_branch,omitempty"`
	GitDetached bool   `json:"git_detached,omitempty"`
}

// AppView is one app of a project with its URL.
type AppView struct {
	v2.AppInfo
	URL string `json:"url"`
}

// ServiceRef is one container of a project.
type ServiceRef struct {
	Name    string `json:"name"`
	Service string `json:"service"`
	App     string `json:"app,omitempty"`
	State   string `json:"state"`
}

func (s *Server) scan(force bool) ([]v2.ScanResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !force && !s.scannedAt.IsZero() && time.Since(s.scannedAt) < 10*time.Second {
		out := make([]v2.ScanResult, len(s.scanned))
		copy(out, s.scanned)
		return out, nil
	}
	keep := s.keepProject() // only dockerized and parked/linked projects are detected
	var all []v2.ScanResult
	writeCfg := func(root, configPath string, data []byte) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return s.writeProjectFile(ctx, root, configPath, data)
	}
	for _, ws := range s.opts.Workspaces {
		// With auto setup on, newly found projects get their config written now
		// (using the root-helper fallback when a folder is root-owned).
		results, err := v2.ScanWith(ws, v2.ScanOptions{
			Write:       s.settings.Get().AutoSetup,
			WriteConfig: writeCfg,
			Keep:        keep,
		})
		if err != nil {
			return nil, fmt.Errorf("scanning %s: %w", ws, err)
		}
		all = append(all, results...)
	}
	sort.Slice(all, func(i, j int) bool {
		ni, nj := strings.ToLower(all[i].Name), strings.ToLower(all[j].Name)
		if ni != nj {
			return ni < nj
		}
		return all[i].Root < all[j].Root
	})
	s.projects = map[string]v2.ScanResult{}
	for _, r := range all {
		if id, err := s.opts.Env.ProjectIdentity(r.Root); err == nil {
			s.projects[id.ID] = r
		}
	}
	s.scanned = append([]v2.ScanResult(nil), all...)
	s.scannedAt = time.Now()
	if s.settings.Get().AutoWake {
		snapshot := append([]v2.ScanResult(nil), all...)
		go func() {
			_ = s.syncAutoWakeFromResults(context.Background(), snapshot)
		}()
	}
	return all, nil
}

func (s *Server) view(ctx context.Context, r v2.ScanResult) ProjectView {
	id, _ := s.opts.Env.ProjectIdentity(r.Root)
	st := s.settings.Get()
	v := ProjectView{Name: r.Name, Folder: s.relFolder(r.Root), Path: r.Root, Problems: r.Problems, TLS: r.TLS}
	if id != nil {
		v.ID = id.ID
		v.JobID = s.jobs.Running(id.ID)
		v.Autostart = st.Autostart[id.ID]
		v.SleepExempt = st.SleepExempt[id.ID]
		v.AutoSlept = s.activity.sleptAt(id.ID) != (time.Time{})
	}
	if _, err := os.Stat(filepath.Join(r.Root, ghostMarker)); err == nil {
		v.Ghost = true
	}
	v.GitBranch, v.GitDetached = readGitBranch(r.Root)
	// "written" means auto setup created the config during this scan.
	v.Configured = r.Status == "configured" || r.Status == "written"
	for _, a := range r.AppList {
		v.Apps = append(v.Apps, AppView{AppInfo: a, URL: s.opts.Env.SiteURL(a.Domain, r.TLS)})
	}
	if len(r.AppList) > 0 {
		if m, ok := st.SiteMeta[r.AppList[0].Domain]; ok {
			v.Tags, v.Category = m.Tags, m.Category
		} else if m, ok := st.SiteMeta[r.Name]; ok {
			v.Tags, v.Category = m.Tags, m.Category
		}
	} else if m, ok := st.SiteMeta[r.Name]; ok {
		v.Tags, v.Category = m.Tags, m.Category
	}

	switch r.Status {
	case "configured", "written":
		v.Status = "stopped"
	case "new":
		v.Status = "not-configured"
	case "undetected":
		v.Status = "undetected"
	default:
		v.Status = "invalid"
	}
	if id != nil {
		if containers, err := s.opts.Engine.ListProjectContainers(ctx, id.ID); err == nil {
			for _, c := range containers {
				v.Containers++
				if c.State == "running" {
					v.Running++
				}
				v.Services = append(v.Services, ServiceRef{Name: c.Name, Service: c.Service, App: c.Labels[docker.LabelApp], State: c.State})
			}
			sort.Slice(v.Services, func(i, j int) bool { return v.Services[i].Name < v.Services[j].Name })
		}
	}
	// Having an SLD config is not enough: auto setup writes one for every
	// detected folder. Dockerized means the project brings its own Docker files
	// or SLD has actually created containers for it.
	v.Dockerized = v.Containers > 0 || dockerizedApps(r.AppList) || v2.HasDockerFiles(r.Root)
	if p := parkedIn(s.settings.Get().Parked, r.Root); p != "" {
		v.ParkedIn = s.relFolder(p)
	}
	if v.Configured && v.Containers > 0 {
		switch {
		case v.Running == v.Containers:
			v.Status = "running"
		case v.Running > 0:
			v.Status = "partial"
		}
	}
	return v
}

func (s *Server) relFolder(root string) string {
	for _, ws := range s.opts.Workspaces {
		if rel, err := filepath.Rel(ws, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return root
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	results, err := s.scan(r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	views := make([]ProjectView, 0, len(results))
	for _, res := range results {
		views = append(views, s.view(r.Context(), res))
	}
	sort.Slice(views, func(i, j int) bool {
		ni, nj := strings.ToLower(views[i].Name), strings.ToLower(views[j].Name)
		if ni != nj {
			return ni < nj
		}
		return strings.ToLower(views[i].Folder) < strings.ToLower(views[j].Folder)
	})
	writeJSON(w, http.StatusOK, views)
}

// lookup finds a scanned project by id, rescanning once if it is unknown.
func (s *Server) lookup(id string) (v2.ScanResult, bool) {
	if _, err := s.scan(false); err != nil {
		return v2.ScanResult{}, false
	}
	s.mu.Lock()
	p, ok := s.projects[id]
	s.mu.Unlock()
	if ok {
		return p, true
	}
	if _, err := s.scan(true); err != nil {
		return v2.ScanResult{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok = s.projects[id]
	return p, ok
}

func (s *Server) handleProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	view := s.view(r.Context(), p)
	resp := map[string]any{"project": view}
	if data, err := os.ReadFile(filepath.Join(p.Root, ".sld", "config.yaml")); err == nil {
		resp["config"] = string(data)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleProjectAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var body struct {
		RemoveVolumes bool `json:"remove_volumes"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)

	fn := s.projectActionFunc(p, action, body.RemoveVolumes)
	if fn == nil {
		writeError(w, http.StatusNotFound, "unknown action "+action)
		return
	}
	job, err := s.startProjectJob(id, action, fn)
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "job_id": busy.JobID})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, view)
}

// startProjectJob runs a lifecycle action as the project's job, remembering
// the running state and forcing a rescan when it finishes.
func (s *Server) startProjectJob(id, action string, fn func(ctx context.Context, job *Job) error) (*Job, error) {
	return s.jobs.Start(action, id, func(ctx context.Context, job *Job) error {
		err := fn(ctx, job)
		if err == nil {
			s.recordRunning(id, action)
			if action == "start" || action == "restart" {
				s.activity.clearSlept(id)
			}
		}
		s.invalidateScan() // status/config changed: rescan on next list
		return err
	})
}

// projectActionFunc returns the job body for a lifecycle action, or nil for
// an unknown action.
func (s *Server) projectActionFunc(p v2.ScanResult, action string, removeVolumes bool) func(ctx context.Context, job *Job) error {
	var fn func(ctx context.Context, job *Job) error
	switch action {
	case "setup":
		fn = func(ctx context.Context, job *Job) error {
			if changed, oldDB, newDB, err := s.ensureProjectEnvDB(ctx, p.Root, p.Name, true); err == nil && changed && newDB != "" {
				fmt.Fprintf(job, "[SLD] Set .env DB_DATABASE=%s (was %q)\n", newDB, oldDB)
			}
			results, err := v2.ScanWith(p.Root, v2.ScanOptions{
				Write: true,
				WriteConfig: func(root, configPath string, data []byte) error {
					return s.writeProjectFile(ctx, root, configPath, data)
				},
			})
			if err != nil {
				return err
			}
			for _, res := range results {
				if res.Root == p.Root {
					fmt.Fprintf(job, "[SLD] %s: %s → %s\n", res.Name, res.Apps, res.Status)
					if res.Status == "undetected" {
						return errors.New("could not detect this project's stack; add .sld/config.yaml by hand")
					}
					if res.Status == "new" && len(res.Problems) > 0 {
						return errors.New(strings.Join(res.Problems, "; "))
					}
				}
			}
			return nil
		}
	case "start":
		fn = func(ctx context.Context, job *Job) error {
			if changed, oldDB, newDB, err := s.ensureProjectEnvDB(ctx, p.Root, p.Name, false); err == nil && changed && newDB != "" {
				fmt.Fprintf(job, "[SLD] Normalized .env DB_DATABASE: %s -> %s\n", oldDB, newDB)
			}
			if err := s.newRunner(job).Start(ctx, p.Root); err != nil {
				return err
			}
			s.seedGhost(ctx, job, p.Root)
			return nil
		}
	case "stop":
		fn = func(ctx context.Context, job *Job) error { return s.newRunner(job).Stop(ctx, p.Root) }
	case "restart":
		fn = func(ctx context.Context, job *Job) error {
			if changed, oldDB, newDB, err := s.ensureProjectEnvDB(ctx, p.Root, p.Name, false); err == nil && changed && newDB != "" {
				fmt.Fprintf(job, "[SLD] Normalized .env DB_DATABASE: %s -> %s\n", oldDB, newDB)
			}
			runner := s.newRunner(job)
			if err := runner.Stop(ctx, p.Root); err != nil {
				return err
			}
			if err := runner.Start(ctx, p.Root); err != nil {
				return err
			}
			s.seedGhost(ctx, job, p.Root)
			return nil
		}
	case "destroy":
		fn = func(ctx context.Context, job *Job) error {
			return s.newRunner(job).Destroy(ctx, p.Root, removeVolumes, true)
		}
	}
	return fn
}

// handleLogs returns (or with follow=1 streams) the logs of a project container.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	id, err := s.opts.Env.ProjectIdentity(p.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	containers, err := s.opts.Engine.ListProjectContainers(r.Context(), id.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tail := r.URL.Query().Get("tail")
	if n, err := strconv.Atoi(tail); err != nil || n <= 0 || n > 5000 {
		tail = "200"
	}
	follow := r.URL.Query().Get("follow") == "1"

	// Merged multi-container logs: stream every container in the project with
	// [service] prefixes so requests and background workers can be correlated.
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("target")), "all") {
		if len(containers) == 0 {
			writeError(w, http.StatusNotFound, "project has no containers")
			return
		}
		s.handleMergedLogs(w, r, containers, tail, follow)
		return
	}

	cfg, _, _ := v2.LoadProjectConfig(p.Root)
	target, err := v2.ResolveContainer(containers, cfg, r.URL.Query().Get("target"), true)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	reader, err := s.opts.Engine.ContainerLogs(r.Context(), target.ID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: tail, Timestamps: r.URL.Query().Get("timestamps") == "1",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-SLD-Container", target.Name)
	out := io.Writer(w)
	if f, ok := w.(http.Flusher); ok && follow {
		out = flushWriter{w: w, f: f}
	}
	isTTY := false
	if info, err := s.opts.Engine.InspectContainer(r.Context(), target.ID); err == nil && info.Config != nil && info.Config.Tty {
		isTTY = true
	}
	if isTTY {
		_, _ = io.Copy(out, reader)
	} else {
		_, _ = stdcopy.StdCopy(out, out, reader)
	}
}

type flushWriter struct {
	w io.Writer
	f http.Flusher
}

func (fw flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	fw.f.Flush()
	return n, err
}

func containerLogTag(c *reconcile.ActualContainer) string {
	if wk := c.Labels[docker.LabelWorker]; wk != "" {
		return "worker:" + wk
	}
	if app := c.Labels[docker.LabelApp]; app != "" && c.Service != docker.ServiceNginx {
		return app
	}
	if c.Service != "" {
		return c.Service
	}
	return c.Name
}

func (s *Server) containerLogStream(ctx context.Context, containerID string, rc io.ReadCloser) (io.Reader, func()) {
	isTTY := false
	if info, err := s.opts.Engine.InspectContainer(ctx, containerID); err == nil && info.Config != nil && info.Config.Tty {
		isTTY = true
	}
	if isTTY {
		return rc, func() {}
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		pw.CloseWithError(err)
	}()
	return pr, func() { _ = pr.Close() }
}

func (s *Server) handleMergedLogs(w http.ResponseWriter, r *http.Request, containers []*reconcile.ActualContainer, tail string, follow bool) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-SLD-Container", fmt.Sprintf("all (%d containers)", len(containers)))

	perTail := tail
	if n, err := strconv.Atoi(tail); err == nil && len(containers) > 1 {
		perTail = strconv.Itoa(max(40, n/len(containers)))
	}

	flusher, canFlush := w.(http.Flusher)
	if !follow {
		type tsLine struct {
			ts   string
			text string
		}
		var mu sync.Mutex
		var all []tsLine
		var wg sync.WaitGroup
		for _, c := range containers {
			wg.Add(1)
			go func(c *reconcile.ActualContainer) {
				defer wg.Done()
				rc, err := s.opts.Engine.ContainerLogs(r.Context(), c.ID, container.LogsOptions{
					ShowStdout: true, ShowStderr: true, Follow: false, Tail: perTail, Timestamps: true,
				})
				if err != nil {
					return
				}
				defer rc.Close()
				stream, closeStream := s.containerLogStream(r.Context(), c.ID, rc)
				defer closeStream()
				tag := containerLogTag(c)
				sc := bufio.NewScanner(stream)
				sc.Buffer(make([]byte, 64<<10), 1<<20)
				for sc.Scan() {
					line := strings.TrimRight(sc.Text(), "\r")
					ts, body, ok := strings.Cut(line, " ")
					if !ok {
						ts, body = "", line
					}
					mu.Lock()
					all = append(all, tsLine{ts: ts, text: fmt.Sprintf("[%s] %s", tag, body)})
					mu.Unlock()
				}
			}(c)
		}
		wg.Wait()
		sort.SliceStable(all, func(i, j int) bool { return all[i].ts < all[j].ts })
		for _, l := range all {
			_, _ = fmt.Fprintln(w, l.text)
		}
		return
	}

	var writeMu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range containers {
		wg.Add(1)
		go func(c *reconcile.ActualContainer) {
			defer wg.Done()
			rc, err := s.opts.Engine.ContainerLogs(r.Context(), c.ID, container.LogsOptions{
				ShowStdout: true, ShowStderr: true, Follow: true, Tail: perTail,
			})
			if err != nil {
				return
			}
			defer rc.Close()
			stream, closeStream := s.containerLogStream(r.Context(), c.ID, rc)
			defer closeStream()
			tag := containerLogTag(c)
			sc := bufio.NewScanner(stream)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				line := strings.TrimRight(sc.Text(), "\r")
				writeMu.Lock()
				_, _ = fmt.Fprintf(w, "[%s] %s\n", tag, line)
				if canFlush {
					flusher.Flush()
				}
				writeMu.Unlock()
			}
		}(c)
	}
	wg.Wait()
}

// --- jobs ---

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.jobs.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	view, _ := job.Snapshot(offset)
	writeJSON(w, http.StatusOK, view)
}

// handleJobEvents streams job output as Server-Sent Events: "output" events
// carry new text, "progress" events the current progress (null when there is
// none any more), a final "done" event carries the job's final state.
func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	job, ok := s.jobs.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")

	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	var sent *JobProgress
	for {
		view, updated := job.Snapshot(offset)
		if view.Output != "" {
			data, _ := json.Marshal(view.Output)
			fmt.Fprintf(w, "event: output\ndata: %s\n\n", data)
		}
		offset = view.Offset
		if view.Progress != sent {
			sent = view.Progress
			data, _ := json.Marshal(sent)
			fmt.Fprintf(w, "event: progress\ndata: %s\n\n", data)
		}
		if view.Status != JobRunning {
			view.Output = ""
			data, _ := json.Marshal(view)
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", data)
			flusher.Flush()
			return
		}
		flusher.Flush()
		select {
		case <-updated:
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Second):
			fmt.Fprint(w, ": keep-alive\n\n")
		}
	}
}

// --- system ---

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	env := s.opts.Env
	tld := config.DefaultTLD()
	needsDNS := !config.IsAutoResolvingDomain("x." + tld)
	info := map[string]any{
		"version":      s.opts.Version,
		"in_container": env.InContainer(),
		"data_dir":     env.DataDir(),
		"bind_host":    env.BindHost(),
		"http_port":    env.HTTPPort(),
		"https_port":   env.HTTPSPort(),
		"tld":          tld,
		"dns_port":     env.DNSPort(),
		"workspaces":   s.opts.Workspaces,
	}
	dockerOK := s.opts.Engine.Ping(r.Context()) == nil
	info["docker"] = dockerOK
	routerState := "missing"
	dnsState := "not-needed"
	if needsDNS {
		if env.DNSDisabled() {
			dnsState = "disabled"
		} else {
			dnsState = "missing"
		}
		info["dns_guides"] = dns.WildcardGuides(tld, env.DNSPort())
	}
	if dockerOK {
		if containers, err := s.opts.Engine.ListAllContainers(r.Context()); err == nil {
			for _, c := range containers {
				if c.Name == orchestrate.RouterContainer {
					routerState = c.State
				}
				if needsDNS && !env.DNSDisabled() && c.Name == orchestrate.DNSContainer {
					dnsState = c.State
				}
			}
		}
	}
	if dnsState == "running" {
		// Running is not enough: the OS resolver needs UDP answers on the host port.
		orch := orchestrate.NewOrchestrator(s.opts.Engine)
		orch.SetEnv(env)
		probeCtx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		if err := orch.CheckDNS(probeCtx); err != nil {
			dnsState = "unreachable"
			info["dns_error"] = err.Error()
		}
		cancel()
	}
	info["router"] = routerState
	info["dns"] = dnsState
	if certMgr, err := tls.NewManager(env.DataDir()); err == nil {
		info["ca_available"] = certMgr.HasCA()
	}
	var mounts []map[string]string
	for _, m := range env.Mounts() {
		mounts = append(mounts, map[string]string{"type": m.Type, "destination": m.Destination, "source": m.Source, "volume": m.Name})
	}
	info["mounts"] = mounts
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleSystemInit(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.Start("init", "", func(ctx context.Context, job *Job) error {
		return s.newRunner(job).Init(ctx)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, view)
}

func (s *Server) handleCACert(w http.ResponseWriter, r *http.Request) {
	certMgr, err := tls.NewManager(s.opts.Env.DataDir())
	if err != nil || !certMgr.HasCA() {
		writeError(w, http.StatusNotFound, "no CA yet: initialise SLD first")
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="sld-ca.crt"`)
	http.ServeFile(w, r, certMgr.CACertPath())
}
