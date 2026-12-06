package server

// Team Onboarding Manifest (sld.team.yaml): exports a portable, secret-free
// declarative YAML file capturing shared plugins, TLD preference, projects
// (git remote URL, branch, autostart, safe env defaults), validates any
// incoming manifest into a live preflight plan, and applies it idempotently.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

const teamManifestFileName = "sld.team.yaml"

var (
	teamEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	teamTLDRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// TeamManifest is the declarative sld.team.yaml onboarding schema (version 1).
type TeamManifest struct {
	Version     int                   `yaml:"version" json:"version"`
	Name        string                `yaml:"name,omitempty" json:"name,omitempty"`
	Description string                `yaml:"description,omitempty" json:"description,omitempty"`
	TLD         string                `yaml:"tld,omitempty" json:"tld,omitempty"`
	Plugins     []string              `yaml:"plugins,omitempty" json:"plugins,omitempty"`
	Projects    []TeamManifestProject `yaml:"projects,omitempty" json:"projects,omitempty"`
}

// TeamManifestProject describes one repository/project in sld.team.yaml.
type TeamManifestProject struct {
	Name        string            `yaml:"name" json:"name"`
	Folder      string            `yaml:"folder" json:"folder"`
	Repo        string            `yaml:"repo,omitempty" json:"repo,omitempty"`
	Branch      string            `yaml:"branch,omitempty" json:"branch,omitempty"`
	Autostart   bool              `yaml:"autostart,omitempty" json:"autostart,omitempty"`
	EnvProfile  string            `yaml:"env_profile,omitempty" json:"env_profile,omitempty"`
	EnvDefaults map[string]string `yaml:"env_defaults,omitempty" json:"env_defaults,omitempty"`
}

type teamPluginPlan struct {
	ID     string `json:"id"`
	Status string `json:"status"` // running | stopped | missing | unknown
	Action string `json:"action"` // none | start | install | warn
	Detail string `json:"detail"`
}

type teamProjectPlan struct {
	Name           string   `json:"name"`
	Folder         string   `json:"folder"`
	ProjectID      string   `json:"project_id,omitempty"`
	Repo           string   `json:"repo,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Status         string   `json:"status"` // ready | needs_setup | missing_clone | missing_no_repo
	Action         string   `json:"action"` // none | setup | clone | manual
	MissingEnvKeys []string `json:"missing_env_keys,omitempty"`
	Detail         string   `json:"detail"`
}

type teamValidateResponse struct {
	Valid    bool              `json:"valid"`
	Errors   []string          `json:"errors,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
	Manifest *TeamManifest     `json:"manifest,omitempty"`
	TLD      *teamTLDPlan      `json:"tld,omitempty"`
	Plugins  []teamPluginPlan  `json:"plugins"`
	Projects []teamProjectPlan `json:"projects"`
	Summary  teamPlanSummary   `json:"summary"`
}

type teamTLDPlan struct {
	Desired string `json:"desired"`
	Current string `json:"current"`
	Match   bool   `json:"match"`
}

type teamPlanSummary struct {
	Ready         int `json:"ready"`
	ActionsNeeded int `json:"actions_needed"`
	Warnings      int `json:"warnings"`
}

type teamApplyStep struct {
	Kind   string `json:"kind"`   // plugin | project | env | autostart | tld
	Target string `json:"target"` // plugin id or project folder
	Status string `json:"status"` // applied | skipped | failed | dry_run
	Detail string `json:"detail"`
}

type teamApplyResponse struct {
	DryRun  bool            `json:"dry_run"`
	Applied int             `json:"applied"`
	Skipped int             `json:"skipped"`
	Failed  int             `json:"failed"`
	Steps   []teamApplyStep `json:"steps"`
}

func (s *Server) registerTeamManifest(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/team/manifest", s.handleExportTeamManifest)
	mux.HandleFunc("POST /api/v2/team/validate", s.handleValidateTeamManifest)
	mux.HandleFunc("POST /api/v2/team/apply", s.handleApplyTeamManifest)
}

func (s *Server) handleExportTeamManifest(w http.ResponseWriter, r *http.Request) {
	manifest := s.buildTeamManifest(r.Context())
	raw, err := marshalTeamManifestYAML(manifest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.EqualFold(r.URL.Query().Get("format"), "yaml") {
		w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, teamManifestFileName))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": teamManifestFileName,
		"manifest": manifest,
		"yaml":     string(raw),
	})
}

func marshalTeamManifestYAML(m TeamManifest) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# Supreme Local Dev (SLD) Team Onboarding Manifest\n")
	buf.WriteString("# Apply with: sld team apply sld.team.yaml (or Settings -> Team Onboarding)\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) buildTeamManifest(ctx context.Context) TeamManifest {
	m := TeamManifest{
		Version:     1,
		Name:        "SLD Team Workspace",
		Description: "Declarative local development stack exported from Supreme Local Dev",
		TLD:         config.DefaultTLD(),
		Plugins:     []string{},
		Projects:    []TeamManifestProject{},
	}

	// Collect installed plugins.
	if containers, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
		stack := s.selfComposeProject(ctx)
		for _, p := range pluginDefs {
			c := matchPluginContainer(containers, stack, p)
			if c == nil {
				c = s.inspectPluginFallback(ctx, p)
			}
			if c != nil {
				m.Plugins = append(m.Plugins, p.ID)
			}
		}
	}

	// Collect non-worktree projects.
	scanned, _ := s.scan(false)
	st := s.settings.Get()
	sort.Slice(scanned, func(i, j int) bool {
		return strings.ToLower(s.relFolder(scanned[i].Root)) < strings.ToLower(s.relFolder(scanned[j].Root))
	})
	for _, p := range scanned {
		if isWorktreePreview(p.Root) {
			continue
		}
		id := ""
		if ident, err := s.opts.Env.ProjectIdentity(p.Root); err == nil {
			id = ident.ID
		}
		tp := TeamManifestProject{
			Name:      p.Name,
			Folder:    filepath.ToSlash(s.relFolder(p.Root)),
			Autostart: id != "" && st.Autostart[id],
		}
		if repo := readGitOriginURL(ctx, p.Root); repo != "" {
			tp.Repo = sanitizeGitRemoteURL(repo)
		}
		if br, detached := readGitBranch(p.Root); br != "" && !detached {
			tp.Branch = br
		}
		if defaults := exportSafeEnvDefaults(p.Root); len(defaults) > 0 {
			tp.EnvDefaults = defaults
		}
		m.Projects = append(m.Projects, tp)
	}
	return m
}

func readGitOriginURL(ctx context.Context, root string) string {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return ""
	}
	gctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := runGit(gctx, root, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// sanitizeGitRemoteURL strips embedded credentials from https/http/ssh URLs so
// exported team manifests never leak personal access tokens.
func sanitizeGitRemoteURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				u.User = nil
				return u.String()
			}
			// Token-as-username (e.g. https://ghp_xxx@github.com/...)
			if u.Scheme == "https" || u.Scheme == "http" {
				u.User = nil
				return u.String()
			}
		}
	}
	return raw
}

// exportSafeEnvDefaults gathers non-secret, non-empty keys from .env.example
// (falling back to .env when no .env.example exists), always stripping secrets.
func exportSafeEnvDefaults(root string) map[string]string {
	vars, _, hasEx, _ := readProjectEnvVars(root, ".env.example")
	if !hasEx {
		vars, _, _, _ = readProjectEnvVars(root, ".env")
	}
	if len(vars) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, v := range vars {
		if !teamEnvKeyRe.MatchString(v.Key) {
			continue
		}
		if secretEnvKeyRe.MatchString(v.Key) {
			continue
		}
		clean := sanitizeEnvValue(v.Key, v.Value)
		if clean == "" || strings.ContainsAny(clean, "\r\n") {
			continue
		}
		out[v.Key] = clean
		if len(out) >= 25 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeTeamYAMLBody(r *http.Request) (string, map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		return "", nil, err
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "yaml") || strings.Contains(ct, "text/plain") {
		return string(body), nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		// Fall back to treating raw text as YAML if it isn't JSON.
		if len(bytes.TrimSpace(body)) > 0 {
			return string(body), nil, nil
		}
		return "", nil, errors.New("request body is empty")
	}
	raw, _ := obj["yaml"].(string)
	return raw, obj, nil
}

func validateTeamRepoURL(repo string) error {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return nil
	}
	if strings.HasPrefix(repo, "-") || strings.ContainsAny(repo, "\r\n\x00") {
		return errors.New("invalid repository URL")
	}
	lower := strings.ToLower(repo)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "ssh://") {
		u, err := url.Parse(repo)
		if err != nil || u.Host == "" {
			return errors.New("repository URL must include a valid host")
		}
		return nil
	}
	if strings.HasPrefix(repo, "git@") && strings.Contains(repo, ":") {
		return nil
	}
	return errors.New("repository URL must use https://, http://, ssh://, or git@host:org/repo")
}

func validateTeamFolder(folder string) (string, error) {
	f := strings.TrimSpace(strings.ReplaceAll(folder, "\\", "/"))
	if f == "" || f == "." || strings.HasPrefix(f, "/") || strings.ContainsAny(f, "\r\n\x00:") {
		return "", fmt.Errorf("invalid project folder %q", folder)
	}
	cleaned := filepath.ToSlash(filepath.Clean(f))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("project folder %q escapes workspace", folder)
	}
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("project folder %q must be relative to workspace", folder)
	}
	return cleaned, nil
}

func parseAndValidateTeamManifest(raw string) (*TeamManifest, []string, []string) {
	var errs, warns []string
	if strings.TrimSpace(raw) == "" {
		return nil, []string{"manifest YAML is empty"}, nil
	}
	var m TeamManifest
	if err := yaml.Unmarshal([]byte(raw), &m); err != nil {
		return nil, []string{"invalid YAML: " + err.Error()}, nil
	}
	if m.Version == 0 {
		m.Version = 1
	}
	if m.Version != 1 {
		errs = append(errs, fmt.Sprintf("unsupported manifest version %d (expected 1)", m.Version))
	}
	if m.TLD != "" {
		m.TLD = strings.ToLower(strings.Trim(strings.TrimSpace(m.TLD), "."))
		if !teamTLDRe.MatchString(m.TLD) {
			errs = append(errs, fmt.Sprintf("invalid tld %q", m.TLD))
		}
	}

	// Deduplicate plugins and warn on unknown ones.
	seenPlugins := map[string]bool{}
	cleanPlugins := make([]string, 0, len(m.Plugins))
	for _, p := range m.Plugins {
		id := strings.ToLower(strings.TrimSpace(p))
		if id == "" || seenPlugins[id] {
			continue
		}
		seenPlugins[id] = true
		cleanPlugins = append(cleanPlugins, id)
		if _, ok := findPlugin(id); !ok {
			warns = append(warns, fmt.Sprintf("unknown plugin %q (will be skipped on apply)", id))
		}
	}
	m.Plugins = cleanPlugins

	seenFolders := map[string]bool{}
	for i := range m.Projects {
		pr := &m.Projects[i]
		pr.Name = strings.TrimSpace(pr.Name)
		if pr.Folder == "" && pr.Name != "" {
			pr.Folder = pr.Name
		}
		cleaned, err := validateTeamFolder(pr.Folder)
		if err != nil {
			errs = append(errs, fmt.Sprintf("projects[%d]: %v", i, err))
			continue
		}
		pr.Folder = cleaned
		if pr.Name == "" {
			pr.Name = filepath.Base(cleaned)
		}
		key := strings.ToLower(cleaned)
		if seenFolders[key] {
			errs = append(errs, fmt.Sprintf("duplicate project folder %q", cleaned))
		}
		seenFolders[key] = true

		if pr.Repo != "" {
			if err := validateTeamRepoURL(pr.Repo); err != nil {
				errs = append(errs, fmt.Sprintf("projects[%d] (%s): %v", i, pr.Folder, err))
			}
		}
		if pr.Branch != "" {
			pr.Branch = strings.TrimSpace(pr.Branch)
			if strings.HasPrefix(pr.Branch, "-") || !gitBranchNameRe.MatchString(pr.Branch) {
				errs = append(errs, fmt.Sprintf("projects[%d] (%s): invalid branch %q", i, pr.Folder, pr.Branch))
			}
		}
		if pr.EnvProfile != "" {
			slug := project.Slugify(strings.TrimSpace(pr.EnvProfile))
			if !envProfileIDRe.MatchString(slug) {
				errs = append(errs, fmt.Sprintf("projects[%d] (%s): invalid env_profile %q", i, pr.Folder, pr.EnvProfile))
			} else {
				pr.EnvProfile = slug
			}
		}
		for k, v := range pr.EnvDefaults {
			if !teamEnvKeyRe.MatchString(k) {
				errs = append(errs, fmt.Sprintf("projects[%d] (%s): invalid env key %q", i, pr.Folder, k))
			}
			if strings.ContainsAny(v, "\r\n\x00") {
				errs = append(errs, fmt.Sprintf("projects[%d] (%s): env value for %q must be single-line", i, pr.Folder, k))
			}
			if secretEnvKeyRe.MatchString(k) && v != "" {
				warns = append(warns, fmt.Sprintf("projects[%d] (%s): env_defaults contains potentially sensitive key %q", i, pr.Folder, k))
			}
		}
	}

	return &m, errs, warns
}

func (s *Server) planTeamManifest(ctx context.Context, m *TeamManifest, warns []string) teamValidateResponse {
	resp := teamValidateResponse{
		Valid:    true,
		Warnings: append([]string(nil), warns...),
		Manifest: m,
		Plugins:  []teamPluginPlan{},
		Projects: []teamProjectPlan{},
	}

	if m.TLD != "" {
		cur := config.DefaultTLD()
		match := strings.EqualFold(cur, m.TLD)
		resp.TLD = &teamTLDPlan{Desired: m.TLD, Current: cur, Match: match}
		if !match {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("active TLD is .%s (manifest prefers .%s)", cur, m.TLD))
		}
	}

	// Inspect plugins.
	containers, _ := s.opts.Engine.ListAllContainers(ctx)
	stack := s.selfComposeProject(ctx)
	for _, pid := range m.Plugins {
		def, ok := findPlugin(pid)
		if !ok {
			resp.Plugins = append(resp.Plugins, teamPluginPlan{
				ID: pid, Status: "unknown", Action: "warn", Detail: "Not in SLD built-in plugin catalog",
			})
			continue
		}
		c := matchPluginContainer(containers, stack, def)
		if c == nil {
			c = s.inspectPluginFallback(ctx, def)
		}
		switch {
		case c == nil:
			resp.Plugins = append(resp.Plugins, teamPluginPlan{
				ID: pid, Status: "missing", Action: "install", Detail: "Will pull and start " + def.Name,
			})
			resp.Summary.ActionsNeeded++
		case c.State != "running":
			resp.Plugins = append(resp.Plugins, teamPluginPlan{
				ID: pid, Status: "stopped", Action: "start", Detail: def.Name + " is installed but stopped",
			})
			resp.Summary.ActionsNeeded++
		default:
			resp.Plugins = append(resp.Plugins, teamPluginPlan{
				ID: pid, Status: "running", Action: "none", Detail: def.Name + " is running",
			})
			resp.Summary.Ready++
		}
	}

	// Inspect projects.
	scanned, _ := s.scan(false)
	byFolder := map[string]string{}
	byRoot := map[string]string{}
	for _, p := range scanned {
		if ident, err := s.opts.Env.ProjectIdentity(p.Root); err == nil {
			byFolder[strings.ToLower(filepath.ToSlash(s.relFolder(p.Root)))] = ident.ID
			byRoot[filepath.Clean(p.Root)] = ident.ID
		}
	}

	for _, pr := range m.Projects {
		dest, exists := s.resolveTeamProjectDest(pr.Folder)
		plan := teamProjectPlan{
			Name:   pr.Name,
			Folder: pr.Folder,
			Repo:   pr.Repo,
			Branch: pr.Branch,
		}
		if exists {
			plan.ProjectID = byRoot[filepath.Clean(dest)]
			if plan.ProjectID == "" {
				plan.ProjectID = byFolder[strings.ToLower(pr.Folder)]
			}
			// Check missing env_defaults keys.
			if len(pr.EnvDefaults) > 0 {
				existingVars, _, _, _ := readProjectEnvVars(dest, ".env")
				have := map[string]bool{}
				for _, ev := range existingVars {
					if strings.TrimSpace(ev.Value) != "" {
						have[ev.Key] = true
					}
				}
				var missing []string
				for k := range pr.EnvDefaults {
					if !have[k] {
						missing = append(missing, k)
					}
				}
				sort.Strings(missing)
				plan.MissingEnvKeys = missing
			}
			if _, err := os.Stat(filepath.Join(dest, ".sld", "config.yaml")); err == nil {
				plan.Status = "ready"
				plan.Action = "none"
				plan.Detail = "Folder present and configured"
				if len(plan.MissingEnvKeys) > 0 {
					plan.Detail = fmt.Sprintf("Present (%d env default key(s) to seed)", len(plan.MissingEnvKeys))
					resp.Summary.ActionsNeeded++
				} else {
					resp.Summary.Ready++
				}
			} else {
				plan.Status = "needs_setup"
				plan.Action = "setup"
				plan.Detail = "Folder exists but needs .sld/config.yaml setup"
				resp.Summary.ActionsNeeded++
			}
		} else if pr.Repo != "" {
			plan.Status = "missing_clone"
			plan.Action = "clone"
			plan.Detail = "Will clone " + pr.Repo
			resp.Summary.ActionsNeeded++
		} else {
			plan.Status = "missing_no_repo"
			plan.Action = "manual"
			plan.Detail = "Folder not found and no repo URL provided"
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("project %q folder %q is missing and has no repo URL", pr.Name, pr.Folder))
		}
		resp.Projects = append(resp.Projects, plan)
	}
	resp.Summary.Warnings = len(resp.Warnings)
	return resp
}

func (s *Server) resolveTeamProjectDest(folder string) (string, bool) {
	rel := filepath.FromSlash(folder)
	for _, ws := range s.opts.Workspaces {
		cand := filepath.Join(ws, rel)
		if !within(ws, cand) {
			continue
		}
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
			return cand, true
		}
	}
	if len(s.opts.Workspaces) == 0 {
		return "", false
	}
	dest := filepath.Join(s.opts.Workspaces[0], rel)
	if !within(s.opts.Workspaces[0], dest) {
		return "", false
	}
	return dest, false
}

func (s *Server) handleValidateTeamManifest(w http.ResponseWriter, r *http.Request) {
	raw, _, err := decodeTeamYAMLBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m, errs, warns := parseAndValidateTeamManifest(raw)
	if len(errs) > 0 {
		writeJSON(w, http.StatusOK, teamValidateResponse{
			Valid:    false,
			Errors:   errs,
			Warnings: warns,
			Plugins:  []teamPluginPlan{},
			Projects: []teamProjectPlan{},
			Summary:  teamPlanSummary{Warnings: len(warns)},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.planTeamManifest(r.Context(), m, warns))
}

func (s *Server) handleApplyTeamManifest(w http.ResponseWriter, r *http.Request) {
	raw, obj, err := decodeTeamYAMLBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m, errs, _ := parseAndValidateTeamManifest(raw)
	if len(errs) > 0 {
		writeError(w, http.StatusUnprocessableEntity, strings.Join(errs, "; "))
		return
	}

	// Default options: install plugins + seed env defaults + apply autostart;
	// clone missing repos when explicitly enabled (default true in UI/API).
	dryRun := boolOpt(obj, "dry_run", false)
	installPlugins := boolOpt(obj, "install_plugins", true)
	cloneMissing := boolOpt(obj, "clone_missing", true)
	applyEnv := boolOpt(obj, "apply_env_defaults", true)
	applyAutostart := boolOpt(obj, "apply_autostart", true)
	vaultPassphrase := ""
	if obj != nil {
		if vp, ok := obj["vault_passphrase"].(string); ok {
			vaultPassphrase = strings.TrimSpace(vp)
		}
	}
	unsealVaults := boolOpt(obj, "unseal_vaults", vaultPassphrase != "")

	res := teamApplyResponse{DryRun: dryRun, Steps: []teamApplyStep{}}
	record := func(step teamApplyStep) {
		res.Steps = append(res.Steps, step)
		switch step.Status {
		case "applied":
			res.Applied++
		case "skipped", "dry_run":
			res.Skipped++
		case "failed":
			res.Failed++
		}
	}

	// 1. Plugins
	if installPlugins {
		for _, pid := range m.Plugins {
			def, ok := findPlugin(pid)
			if !ok {
				record(teamApplyStep{Kind: "plugin", Target: pid, Status: "skipped", Detail: "Unknown plugin"})
				continue
			}
			c, err := s.pluginContainer(r.Context(), def)
			if err != nil {
				record(teamApplyStep{Kind: "plugin", Target: pid, Status: "failed", Detail: err.Error()})
				continue
			}
			if c != nil && c.State == "running" {
				record(teamApplyStep{Kind: "plugin", Target: pid, Status: "skipped", Detail: def.Name + " already running"})
				continue
			}
			if dryRun {
				record(teamApplyStep{Kind: "plugin", Target: pid, Status: "dry_run", Detail: "Would ensure and start " + def.Name})
				continue
			}
			if c == nil {
				c, err = s.ensurePluginContainer(r.Context(), def)
				if err != nil {
					record(teamApplyStep{Kind: "plugin", Target: pid, Status: "failed", Detail: err.Error()})
					continue
				}
			}
			if c != nil && c.State != "running" {
				if err := s.opts.Engine.StartContainer(r.Context(), c.ID); err != nil {
					record(teamApplyStep{Kind: "plugin", Target: pid, Status: "failed", Detail: err.Error()})
					continue
				}
			}
			record(teamApplyStep{Kind: "plugin", Target: pid, Status: "applied", Detail: def.Name + " installed and running"})
		}
	}

	// 2. Projects (clone, env_defaults, autostart)
	rescanNeeded := false
	for _, pr := range m.Projects {
		dest, exists := s.resolveTeamProjectDest(pr.Folder)
		if dest == "" {
			record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "failed", Detail: "No active workspace configured"})
			continue
		}
		if !exists {
			if !cloneMissing || pr.Repo == "" {
				reason := "Folder missing (clone disabled)"
				if pr.Repo == "" {
					reason = "Folder missing and no repo URL specified"
				}
				record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "skipped", Detail: reason})
				continue
			}
			if !s.withinAnyWorkspaceResolved(dest) {
				record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "failed", Detail: "Destination escapes workspace"})
				continue
			}
			if dryRun {
				record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "dry_run", Detail: "Would clone " + pr.Repo})
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "failed", Detail: err.Error()})
				continue
			}
			if err := gitCloneRepo(r.Context(), pr.Repo, pr.Branch, dest); err != nil {
				record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "failed", Detail: "git clone: " + err.Error()})
				continue
			}
			exists = true
			rescanNeeded = true
			record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "applied", Detail: "Cloned " + pr.Repo})
		} else {
			record(teamApplyStep{Kind: "project", Target: pr.Folder, Status: "skipped", Detail: "Folder already exists"})
		}

		// Apply named saved .env profile if present for this project.
		if applyEnv && exists && pr.EnvProfile != "" {
			if ident, err := s.opts.Env.ProjectIdentity(dest); err == nil {
				if dryRun {
					record(teamApplyStep{Kind: "env_profile", Target: pr.Folder, Status: "dry_run", Detail: "Would apply saved env profile " + pr.EnvProfile})
				} else {
					applied, detail, err := s.applyTeamEnvProfile(ident.ID, dest, pr.EnvProfile)
					if err != nil {
						record(teamApplyStep{Kind: "env_profile", Target: pr.Folder, Status: "failed", Detail: err.Error()})
					} else if applied {
						record(teamApplyStep{Kind: "env_profile", Target: pr.Folder, Status: "applied", Detail: detail})
					} else {
						record(teamApplyStep{Kind: "env_profile", Target: pr.Folder, Status: "skipped", Detail: detail})
					}
				}
			}
		}

		// Seed missing .env defaults non-destructively.
		if applyEnv && exists && len(pr.EnvDefaults) > 0 {
			if dryRun {
				record(teamApplyStep{Kind: "env", Target: pr.Folder, Status: "dry_run", Detail: fmt.Sprintf("Would seed up to %d env default(s)", len(pr.EnvDefaults))})
			} else {
				added, err := seedMissingEnvDefaults(dest, pr.EnvDefaults)
				if err != nil {
					record(teamApplyStep{Kind: "env", Target: pr.Folder, Status: "failed", Detail: err.Error()})
				} else if added == 0 {
					record(teamApplyStep{Kind: "env", Target: pr.Folder, Status: "skipped", Detail: "All env defaults already present"})
				} else {
					record(teamApplyStep{Kind: "env", Target: pr.Folder, Status: "applied", Detail: fmt.Sprintf("Seeded %d env key(s) in .env", added)})
				}
			}
		}

		// Unseal encrypted team .sld/vault.enc into .env (non-destructively).
		if exists {
			if vf, vErr := readVaultFile(dest); vErr == nil {
				switch {
				case !unsealVaults || vaultPassphrase == "":
					record(teamApplyStep{
						Kind:   "vault",
						Target: pr.Folder,
						Status: "skipped",
						Detail: fmt.Sprintf("Encrypted .sld/vault.enc (%d key(s)) present — provide vault_passphrase to unseal", len(vf.KeyNames)),
					})
				case dryRun:
					record(teamApplyStep{
						Kind:   "vault",
						Target: pr.Folder,
						Status: "dry_run",
						Detail: fmt.Sprintf("Would unseal .sld/vault.enc (%d key(s)) into .env", len(vf.KeyNames)),
					})
				default:
					payload, uErr := unsealVaultFile(vf, vaultPassphrase)
					if uErr != nil {
						record(teamApplyStep{Kind: "vault", Target: pr.Folder, Status: "failed", Detail: "vault unseal: " + uErr.Error()})
					} else {
						if ident, idErr := s.opts.Env.ProjectIdentity(dest); idErr == nil {
							if cur, rErr := os.ReadFile(filepath.Join(dest, ".env")); rErr == nil && len(cur) > 0 {
								_ = s.backupEnv(ident.ID, ".env", cur)
							}
						}
						added, _, skipped, mErr := s.mergeVaultSecretsIntoEnv(r.Context(), dest, payload.Secrets, false)
						if mErr != nil {
							record(teamApplyStep{Kind: "vault", Target: pr.Folder, Status: "failed", Detail: mErr.Error()})
						} else if added == 0 {
							record(teamApplyStep{Kind: "vault", Target: pr.Folder, Status: "skipped", Detail: fmt.Sprintf("All %d vault key(s) already set in .env", skipped)})
						} else {
							record(teamApplyStep{Kind: "vault", Target: pr.Folder, Status: "applied", Detail: fmt.Sprintf("Unsealed %d vault secret(s) into .env (%d kept)", added, skipped)})
						}
					}
				}
			}
		}

		// Autostart preference.
		if applyAutostart && exists && pr.Autostart {
			if ident, err := s.opts.Env.ProjectIdentity(dest); err == nil {
				if dryRun {
					record(teamApplyStep{Kind: "autostart", Target: pr.Folder, Status: "dry_run", Detail: "Would enable autostart"})
				} else {
					if _, err := s.settings.Update(func(st *Settings) {
						if st.Autostart == nil {
							st.Autostart = map[string]bool{}
						}
						st.Autostart[ident.ID] = true
					}); err != nil {
						record(teamApplyStep{Kind: "autostart", Target: pr.Folder, Status: "failed", Detail: err.Error()})
					} else {
						record(teamApplyStep{Kind: "autostart", Target: pr.Folder, Status: "applied", Detail: "Autostart enabled"})
					}
				}
			}
		}
	}

	if rescanNeeded {
		_, _ = s.scan(true)
	}
	writeJSON(w, http.StatusOK, res)
}

func boolOpt(obj map[string]any, key string, fallback bool) bool {
	if obj == nil {
		return fallback
	}
	v, ok := obj[key]
	if !ok {
		return fallback
	}
	b, ok := v.(bool)
	if !ok {
		return fallback
	}
	return b
}

func gitCloneRepo(ctx context.Context, repo, branch, dest string) error {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	args := []string{"clone", "--depth", "1"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, "--", repo, dest)
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// withinAnyWorkspaceResolved verifies both lexical containment and that the
// nearest existing ancestor of target resolves (via EvalSymlinks) inside a
// configured workspace root.
func (s *Server) withinAnyWorkspaceResolved(target string) bool {
	if !s.withinAnyWorkspace(target) {
		return false
	}
	ancestor := filepath.Clean(target)
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return false
		}
		ancestor = parent
	}
	resolvedAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return false
	}
	for _, ws := range s.opts.Workspaces {
		resolvedWS, err := filepath.EvalSymlinks(ws)
		if err != nil {
			resolvedWS = ws
		}
		if within(resolvedWS, resolvedAncestor) {
			return true
		}
	}
	return false
}

func (s *Server) applyTeamEnvProfile(projectID, root, profileSlug string) (bool, string, error) {
	if !envProfileIDRe.MatchString(profileSlug) {
		return false, "", fmt.Errorf("invalid env_profile %q", profileSlug)
	}
	profilePath := filepath.Join(s.envProfilesDir(projectID), profileSlug+".json")
	raw, err := os.ReadFile(profilePath)
	if errors.Is(err, os.ErrNotExist) {
		return false, "Saved env profile " + profileSlug + " not found on this machine", nil
	}
	if err != nil {
		return false, "", err
	}
	var disk envProfileDisk
	if err := json.Unmarshal(raw, &disk); err != nil {
		return false, "", err
	}
	envPath := filepath.Join(root, ".env")
	if fi, err := os.Lstat(envPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return false, "", errors.New("refusing to write symlinked .env")
	}
	if cur, err := os.ReadFile(envPath); err == nil && normalizeEnvHash(cur) == normalizeEnvHash([]byte(disk.Content)) {
		return false, "Env profile " + profileSlug + " is already active", nil
	}
	if err := os.WriteFile(envPath, []byte(disk.Content), 0o600); err != nil {
		return false, "", err
	}
	return true, "Applied env profile " + profileSlug, nil
}

// seedMissingEnvDefaults fills empty (KEY=) and appends absent env defaults in
// <root>/.env without overwriting existing non-empty user values.
func seedMissingEnvDefaults(root string, defaults map[string]string) (int, error) {
	envPath := filepath.Join(root, ".env")
	if fi, err := os.Lstat(envPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("refusing to modify symlinked .env")
	}
	existingData, err := os.ReadFile(envPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	existingVars := parseEnv(existingData)
	nonEmpty := map[string]bool{}
	emptyKey := map[string]bool{}
	for _, v := range existingVars {
		if strings.TrimSpace(v.Value) != "" {
			nonEmpty[v.Key] = true
		} else {
			emptyKey[v.Key] = true
		}
	}

	formatVal := func(val string) string {
		if strings.ContainsAny(val, " \t#") {
			return fmt.Sprintf("%q", val)
		}
		return val
	}

	added := 0
	// 1. Fill empty lines in-place when defaults provide a value.
	lines := []string{}
	if len(existingData) > 0 {
		rawText := strings.ReplaceAll(string(existingData), "\r\n", "\n")
		rawText = strings.TrimSuffix(rawText, "\n")
		lines = strings.Split(rawText, "\n")
	}
	filled := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
		if emptyKey[k] && !nonEmpty[k] && !filled[k] {
			if val, ok := defaults[k]; ok && val != "" {
				lines[i] = k + "=" + formatVal(val)
				filled[k] = true
				added++
			}
		}
	}

	// 2. Append absent keys in deterministic order.
	appendKeys := make([]string, 0, len(defaults))
	for k := range defaults {
		if !nonEmpty[k] && !emptyKey[k] {
			appendKeys = append(appendKeys, k)
		}
	}
	sort.Strings(appendKeys)
	for _, k := range appendKeys {
		lines = append(lines, k+"="+formatVal(defaults[k]))
		added++
	}
	if added == 0 {
		return 0, nil
	}
	out := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(envPath, []byte(out), 0o600); err != nil {
		return 0, err
	}
	return added, nil
}

