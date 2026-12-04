package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

// Blueprint is a reusable project starter captured from an existing configured
// project (.sld/config.yaml with name/domain parameterized, sanitized .env.example,
// and detected shared plugins).
type Blueprint struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Source      string    `json:"source,omitempty"`
	ConfigYAML  string    `json:"config_yaml"`
	EnvExample  string    `json:"env_example,omitempty"`
	Plugins     []string  `json:"plugins,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

var blueprintIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func (s *Server) registerBlueprints(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/blueprints", s.handleListBlueprints)
	mux.HandleFunc("POST /api/v2/blueprints", s.handleCreateBlueprint)
	mux.HandleFunc("DELETE /api/v2/blueprints/{id}", s.handleDeleteBlueprint)
}

func (s *Server) blueprintsDir() string {
	return filepath.Join(s.opts.Env.DataDir(), "blueprints")
}

func (s *Server) loadBlueprints() []Blueprint {
	entries, err := os.ReadDir(s.blueprintsDir())
	if err != nil {
		return []Blueprint{}
	}
	out := make([]Blueprint, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.blueprintsDir(), e.Name()))
		if err != nil {
			continue
		}
		var bp Blueprint
		if json.Unmarshal(raw, &bp) == nil && bp.ID != "" {
			out = append(out, bp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Server) getBlueprint(id string) (*Blueprint, error) {
	if !blueprintIDRe.MatchString(id) {
		return nil, errors.New("invalid blueprint id")
	}
	raw, err := os.ReadFile(filepath.Join(s.blueprintsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var bp Blueprint
	if err := json.Unmarshal(raw, &bp); err != nil {
		return nil, err
	}
	return &bp, nil
}

func detectPluginRefs(texts ...string) []string {
	joined := strings.ToLower(strings.Join(texts, "\n"))
	var found []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			found = append(found, id)
		}
	}
	for _, p := range pluginDefs {
		if strings.Contains(joined, "sld-plugin-"+p.ID) {
			add(p.ID)
		}
	}
	// Compose-backed shared Redis and Mailpit use host.docker.internal.
	if strings.Contains(joined, "redis_host=host.docker.internal") || strings.Contains(joined, "redis://host.docker.internal") {
		add("redis")
	}
	if strings.Contains(joined, "mail_host=host.docker.internal") && strings.Contains(joined, "mail_port=1025") {
		add("mailpit")
	}
	return found
}

// parameterizeBlueprintYAML replaces the source project's name and root domain
// in config.yaml with {{name}} and {{domain}} placeholders so the blueprint can
// instantiate cleanly for any new project name/TLD.
func parameterizeBlueprintYAML(raw string, cfg *config.Config) string {
	out := raw
	if cfg.Domain.Name != "" {
		out = strings.ReplaceAll(out, cfg.Domain.Name, "{{domain}}")
	}
	if cfg.Name != "" {
		// Replace top-level "name: <old>" (quoted or unquoted).
		re := regexp.MustCompile(`(?m)^(\s*name:\s*)["']?` + regexp.QuoteMeta(cfg.Name) + `["']?(\s*)$`)
		out = re.ReplaceAllString(out, "${1}{{name}}${2}")
	}
	return out
}

// renderBlueprintConfig instantiates a blueprint's config.yaml for a new project.
func renderBlueprintConfig(bp *Blueprint, projName, tld string) string {
	slug := project.Slugify(projName)
	if slug == "" {
		slug = "app"
	}
	if tld == "" {
		tld = config.DefaultTLD()
	}
	domain := slug + "." + tld
	return strings.NewReplacer(
		"{{name}}", projName,
		"{{domain}}", domain,
	).Replace(bp.ConfigYAML)
}

func (s *Server) handleListBlueprints(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.loadBlueprints())
}

func (s *Server) handleCreateBlueprint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID   string `json:"project_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeBody(r, 8192, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.lookup(strings.TrimSpace(req.ProjectID))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = p.Name + " Blueprint"
	}
	id := project.Slugify(name)
	if len(id) > 48 {
		id = strings.TrimRight(id[:48], "-")
	}
	if !blueprintIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid blueprint name")
		return
	}

	cfgPath := filepath.Join(p.Root, ".sld", "config.yaml")
	rawCfg, err := os.ReadFile(cfgPath)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusConflict, p.Name+" has no .sld/config.yaml yet; set it up first")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg, err := config.LoadFromBytes(rawCfg, filepath.Base(p.Root))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	// Capture .env.example if present, or synthesize a sanitized one from .env.
	var envExample string
	if exRaw, err := os.ReadFile(filepath.Join(p.Root, ".env.example")); err == nil {
		envExample = string(exRaw)
	} else if envVars, _, hasEnv, err := readProjectEnvVars(p.Root, ".env"); err == nil && hasEnv {
		redacted := make([]envVar, 0, len(envVars))
		for _, v := range envVars {
			redacted = append(redacted, envVar{Key: v.Key, Value: sanitizeEnvValue(v.Key, v.Value)})
		}
		envExample = string(updateEnv(nil, redacted))
	}

	desc := strings.TrimSpace(req.Description)
	if desc == "" {
		desc = fmt.Sprintf("Saved from %s (%s)", p.Name, cfg.Describe())
	}

	bp := Blueprint{
		ID:          id,
		Name:        name,
		Description: desc,
		Source:      p.Name,
		ConfigYAML:  parameterizeBlueprintYAML(string(rawCfg), cfg),
		EnvExample:  envExample,
		Plugins:     detectPluginRefs(string(rawCfg), envExample),
		CreatedAt:   time.Now().UTC(),
	}

	dir := s.blueprintsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	encoded, err := json.MarshalIndent(bp, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmp := filepath.Join(dir, id+".json.tmp")
	finalPath := filepath.Join(dir, id+".json")
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmp, finalPath); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, bp)
}

func (s *Server) handleDeleteBlueprint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !blueprintIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid blueprint id")
		return
	}
	path := filepath.Join(s.blueprintsDir(), id+".json")
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "blueprint not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

