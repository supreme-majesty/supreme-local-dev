package server

// Background workers API: lists configured workers (with live container state)
// and framework-specific suggested workers (Laravel queue, scheduler, Horizon,
// Reverb, Symfony Messenger, Node worker scripts), and allows adding, editing,
// toggling autostart, or removing workers directly from the dashboard.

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
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

func (s *Server) registerWorkers(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/workers", s.handleGetWorkers)
	mux.HandleFunc("PUT /api/v2/projects/{id}/workers", s.handlePutWorker)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/workers/{name}", s.handleDeleteWorker)
}

type workerView struct {
	Name        string `json:"name"`
	App         string `json:"app"`
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
	Autostart   bool   `json:"autostart"`
	Container   string `json:"container,omitempty"`
	State       string `json:"state"` // running, exited, stopped, not-created
}

type workerSuggestion struct {
	Name        string `json:"name"`
	App         string `json:"app"`
	Command     string `json:"command"`
	Description string `json:"description"`
}

func workerEligible(rt string) bool {
	return rt != config.RuntimeStatic && rt != config.RuntimeProxy && rt != config.RuntimeCompose
}

func suggestWorkers(root string, cfg *config.Config) []workerSuggestion {
	existing := map[string]bool{}
	for _, w := range cfg.Workers {
		existing[w.Name] = true
	}
	var out []workerSuggestion
	add := func(s workerSuggestion) {
		if !existing[s.Name] {
			existing[s.Name] = true
			out = append(out, s)
		}
	}

	for _, app := range cfg.Apps {
		if !workerEligible(app.Runtime) {
			continue
		}
		dir := root
		if app.Path != "" && app.Path != "." {
			dir = filepath.Join(root, filepath.FromSlash(app.Path))
		}
		switch app.Runtime {
		case config.RuntimePHP:
			if _, err := os.Stat(filepath.Join(dir, "artisan")); err == nil {
				add(workerSuggestion{
					Name:        "queue",
					App:         app.Name,
					Command:     "php artisan queue:work --tries=3 --timeout=90",
					Description: "Laravel queue worker",
				})
				add(workerSuggestion{
					Name:        "scheduler",
					App:         app.Name,
					Command:     "php artisan schedule:work",
					Description: "Laravel scheduled task runner",
				})
				if composerData, err := os.ReadFile(filepath.Join(dir, "composer.json")); err == nil {
					txt := string(composerData)
					if strings.Contains(txt, `"laravel/horizon"`) {
						add(workerSuggestion{
							Name:        "horizon",
							App:         app.Name,
							Command:     "php artisan horizon",
							Description: "Laravel Horizon Redis queue supervisor",
						})
					}
					if strings.Contains(txt, `"laravel/reverb"`) {
						add(workerSuggestion{
							Name:        "reverb",
							App:         app.Name,
							Command:     "php artisan reverb:start --host=0.0.0.0 --port=8080",
							Description: "Laravel Reverb WebSocket server",
						})
					}
				}
			} else if _, err := os.Stat(filepath.Join(dir, "bin", "console")); err == nil {
				add(workerSuggestion{
					Name:        "messenger",
					App:         app.Name,
					Command:     "php bin/console messenger:consume async -vv",
					Description: "Symfony Messenger worker",
				})
			}
		case config.RuntimeNode:
			if pkgBytes, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
				var pkg struct {
					Scripts map[string]string `json:"scripts"`
				}
				if json.Unmarshal(pkgBytes, &pkg) == nil {
					for _, scriptName := range []string{"worker", "queue", "cron"} {
						if _, ok := pkg.Scripts[scriptName]; ok {
							add(workerSuggestion{
								Name:        scriptName,
								App:         app.Name,
								Command:     "npm run " + scriptName,
								Description: fmt.Sprintf("Node %s script", scriptName),
							})
						}
					}
				}
			}
		}
	}
	return out
}

func (s *Server) handleGetWorkers(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	cfg, err := config.LoadFromFile(p.Root)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"apps":       []string{},
			"workers":    []workerView{},
			"suggested":  []workerSuggestion{},
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	var apps []string
	for _, a := range cfg.Apps {
		if workerEligible(a.Runtime) {
			apps = append(apps, a.Name)
		}
	}

	// Match live container state by worker label or service name ("worker-<name>").
	stateByWorker := map[string]struct{ name, state string }{}
	if projID, err := s.opts.Env.ProjectIdentity(p.Root); err == nil {
		if containers, err := s.opts.Engine.ListProjectContainers(r.Context(), projID.ID); err == nil {
			for _, c := range containers {
				wName := c.Labels[docker.LabelWorker]
				if wName == "" && strings.HasPrefix(c.Service, "worker-") {
					wName = strings.TrimPrefix(c.Service, "worker-")
				}
				if wName != "" {
					stateByWorker[wName] = struct{ name, state string }{name: c.Name, state: c.State}
				}
			}
		}
	}

	primaryApp := ""
	if pa := cfg.PrimaryApp(); pa != nil {
		primaryApp = pa.Name
	}

	workers := make([]workerView, 0, len(cfg.Workers))
	for _, wk := range cfg.Workers {
		appName := wk.App
		if appName == "" {
			appName = primaryApp
		}
		wv := workerView{
			Name:        wk.Name,
			App:         appName,
			Command:     wk.Command,
			Description: wk.Description,
			Autostart:   wk.Enabled(),
			State:       "stopped",
		}
		if !wk.Enabled() {
			wv.State = "disabled"
		}
		if live, ok := stateByWorker[wk.Name]; ok {
			wv.Container = live.name
			wv.State = live.state
		}
		workers = append(workers, wv)
	}

	// Version-1 configs cannot hold workers: offer nothing to add until upgraded.
	needsUpgrade := cfg.SourceVersion < config.CurrentVersion
	suggested := []workerSuggestion{}
	if !needsUpgrade {
		if sug := suggestWorkers(p.Root, cfg); sug != nil {
			suggested = sug
		}
	}
	if apps == nil {
		apps = []string{}
	}
	resp := map[string]any{
		"configured": true,
		"apps":       apps,
		"workers":    workers,
		"suggested":  suggested,
	}
	if needsUpgrade {
		resp["needs_upgrade"] = workersNeedV2
	}
	writeJSON(w, http.StatusOK, resp)
}

// workersNeedV2 explains why a worker cannot be added to a version-1 config.
const workersNeedV2 = "this project's .sld/config.yaml is version 1, which has no workers: save it as version 2 first (Config tab)"

func hasWorker(cfg *config.Config, name string) bool {
	for _, wk := range cfg.Workers {
		if wk.Name == name {
			return true
		}
	}
	return false
}

func upsertWorkerYAML(data []byte, wk config.Worker) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML configuration: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the config is not a YAML mapping")
	}
	root := doc.Content[0]

	workersIdx := -1
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "workers" {
			workersIdx = i
			break
		}
	}
	if workersIdx < 0 {
		key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "workers"}
		val := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, key, val)
		workersIdx = len(root.Content) - 2
	}
	workersNode := root.Content[workersIdx+1]
	if workersNode.Kind == yaml.ScalarNode && workersNode.Value == "" {
		workersNode.Kind, workersNode.Tag = yaml.MappingNode, "!!map"
	}
	if workersNode.Kind != yaml.MappingNode {
		return nil, errors.New("workers in config is not a mapping")
	}

	valNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	valNode.Content = append(valNode.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "command"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.Command},
	)
	if wk.App != "" {
		valNode.Content = append(valNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "app"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.App},
		)
	}
	if wk.Autostart != nil && !*wk.Autostart {
		valNode.Content = append(valNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "autostart"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"},
		)
	}
	if wk.Description != "" {
		valNode.Content = append(valNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "description"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.Description},
		)
	}

	replaced := false
	for i := 0; i+1 < len(workersNode.Content); i += 2 {
		if workersNode.Content[i].Value == wk.Name {
			workersNode.Content[i+1] = valNode
			replaced = true
			break
		}
	}
	if !replaced {
		workersNode.Content = append(workersNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.Name},
			valNode,
		)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func deleteWorkerYAML(data []byte, name string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML configuration: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the config is not a YAML mapping")
	}
	root := doc.Content[0]

	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "workers" {
			continue
		}
		workersNode := root.Content[i+1]
		if workersNode.Kind != yaml.MappingNode {
			break
		}
		for j := 0; j+1 < len(workersNode.Content); j += 2 {
			if workersNode.Content[j].Value == name {
				workersNode.Content = append(workersNode.Content[:j], workersNode.Content[j+2:]...)
				break
			}
		}
		if len(workersNode.Content) == 0 {
			root.Content = append(root.Content[:i], root.Content[i+2:]...)
		}
		break
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func (s *Server) handlePutWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Name        string `json:"name"`
		App         string `json:"app"`
		Command     string `json:"command"`
		Description string `json:"description"`
		Autostart   *bool  `json:"autostart"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	wk := config.Worker{
		Name:        strings.ToLower(strings.TrimSpace(req.Name)),
		App:         strings.TrimSpace(req.App),
		Command:     strings.TrimSpace(req.Command),
		Description: strings.TrimSpace(req.Description),
		Autostart:   req.Autostart,
	}
	if wk.Name == "" || wk.Command == "" {
		writeError(w, http.StatusBadRequest, "name and command are required")
		return
	}

	path := filepath.Join(p.Root, ".sld", "config.yaml")
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusConflict, p.Name+" is not set up yet; set it up first")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated, err := upsertWorkerYAML(old, wk)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	parsed, err := config.LoadFromBytes(updated, filepath.Base(p.Root))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// A version-1 file parses without error but drops the workers key, so the
	// worker would be "saved" and never run.
	if parsed.SourceVersion < config.CurrentVersion || !hasWorker(parsed, wk.Name) {
		writeError(w, http.StatusUnprocessableEntity, workersNeedV2)
		return
	}

	running := false
	if v := s.view(r.Context(), p); v.Status == "running" || v.Status == "partial" {
		running = true
	}

	if !bytes.Equal(old, updated) {
		if err := s.writeProjectFile(r.Context(), p.Root, path, updated); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.invalidateScan()

	if !running {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "worker": wk.Name})
		return
	}
	s.reconcileWorkersResponse(w, id, p.Root, p.Name, "Updating worker "+wk.Name)
}

func (s *Server) handleDeleteWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := strings.TrimSpace(r.PathValue("name"))
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	path := filepath.Join(p.Root, ".sld", "config.yaml")
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusConflict, p.Name+" is not set up yet")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated, err := deleteWorkerYAML(old, name)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if _, err := config.LoadFromBytes(updated, filepath.Base(p.Root)); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	running := false
	if v := s.view(r.Context(), p); v.Status == "running" || v.Status == "partial" {
		running = true
	}
	if !bytes.Equal(old, updated) {
		if err := s.writeProjectFile(r.Context(), p.Root, path, updated); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.invalidateScan()

	if !running {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "deleted": name})
		return
	}
	s.reconcileWorkersResponse(w, id, p.Root, p.Name, "Removing worker "+name)
}

func (s *Server) reconcileWorkersResponse(w http.ResponseWriter, id, root, projName, label string) {
	job, err := s.jobs.Start("workers", id, func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] %s for %s…\n", label, projName)
		err := s.newRunner(job).Start(ctx, root)
		s.mu.Lock()
		s.scannedAt = time.Time{}
		s.mu.Unlock()
		return err
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  "saved to config.yaml, but another operation is running; restart the project when it finishes",
			"job_id": busy.JobID,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jv, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "job": jv})
}

