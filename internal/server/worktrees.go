package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

const worktreeMetaFile = "worktree.json"

var (
	gitBranchNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,79}$`)
	worktreeSlugRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

type worktreeMeta struct {
	ParentID   string    `json:"parent_id"`
	ParentName string    `json:"parent_name"`
	Branch     string    `json:"branch"`
	Slug       string    `json:"slug"`
	Domain     string    `json:"domain"`
	CreatedAt  time.Time `json:"created_at"`
}

// WorktreePreviewView describes an isolated Git worktree preview environment.
type WorktreePreviewView struct {
	Slug      string    `json:"slug"`
	Branch    string    `json:"branch"`
	ProjectID string    `json:"project_id"`
	Path      string    `json:"path"`
	Domain    string    `json:"domain"`
	URL       string    `json:"url"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

func (s *Server) registerWorktrees(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/worktrees", s.handleListWorktrees)
	mux.HandleFunc("POST /api/v2/projects/{id}/worktrees", s.handleCreateWorktree)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/worktrees/{slug}", s.handleDeleteWorktree)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-c", "safe.directory=*", "-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return out.String(), nil
}

func worktreeBranchSlug(branch string) string {
	slug := project.Slugify(strings.ReplaceAll(branch, "/", "-"))
	if len(slug) > 36 {
		slug = strings.TrimRight(slug[:36], "-")
	}
	return slug
}

func worktreeFolderPath(parentRoot, slug string) string {
	parentDir := filepath.Dir(parentRoot)
	base := filepath.Base(parentRoot)
	return filepath.Join(parentDir, base+"--wt-"+slug)
}

func (s *Server) withinAnyWorkspace(target string) bool {
	for _, ws := range s.opts.Workspaces {
		if within(ws, target) {
			return true
		}
	}
	return false
}

// isWorktreePreview returns true if dir itself is already an SLD-managed worktree preview.
func isWorktreePreview(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".sld", worktreeMetaFile))
	return err == nil
}

func readWorktreeMeta(root string) (worktreeMeta, bool) {
	raw, err := os.ReadFile(filepath.Join(root, ".sld", worktreeMetaFile))
	if err != nil {
		return worktreeMeta{}, false
	}
	var meta worktreeMeta
	if json.Unmarshal(raw, &meta) != nil {
		return worktreeMeta{}, false
	}
	return meta, true
}

func (s *Server) handleListWorktrees(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if _, err := os.Stat(filepath.Join(p.Root, ".git")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"supported":  false,
			"reason":     "Not a Git repository",
			"branches":   []string{},
			"worktrees":  []WorktreePreviewView{},
		})
		return
	}
	if meta, isWT := readWorktreeMeta(p.Root); isWT {
		writeJSON(w, http.StatusOK, map[string]any{
			"supported":   false,
			"is_worktree": true,
			"parent_id":   meta.ParentID,
			"parent_name": meta.ParentName,
			"reason":      "This project is already a Git worktree preview",
			"branches":    []string{},
			"worktrees":   []WorktreePreviewView{},
		})
		return
	}
	if _, err := exec.LookPath("git"); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"supported": false,
			"reason":    "git is not installed in this environment",
			"branches":  []string{},
			"worktrees": []WorktreePreviewView{},
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// List local branches.
	branches := []string{}
	if out, err := runGit(ctx, p.Root, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if b := strings.TrimSpace(line); b != "" {
				branches = append(branches, b)
			}
		}
		sort.Strings(branches)
	}

	// Scan sibling worktree preview directories (<base>--wt-*).
	parentDir := filepath.Dir(p.Root)
	prefix := filepath.Base(p.Root) + "--wt-"
	entries, _ := os.ReadDir(parentDir)
	views := []WorktreePreviewView{}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		wtRoot := filepath.Join(parentDir, e.Name())
		raw, err := os.ReadFile(filepath.Join(wtRoot, ".sld", worktreeMetaFile))
		if err != nil {
			continue
		}
		var meta worktreeMeta
		if json.Unmarshal(raw, &meta) != nil || meta.ParentID != id {
			continue
		}
		wtID, _ := s.opts.Env.ProjectIdentity(wtRoot)
		projID := ""
		status := "stopped"
		url := s.opts.Env.SiteURL(meta.Domain, p.TLS)
		if wtID != nil {
			projID = wtID.ID
			if scanned, ok := s.lookup(projID); ok {
				pv := s.view(r.Context(), scanned)
				status = pv.Status
				if len(pv.Apps) > 0 && pv.Apps[0].URL != "" {
					url = pv.Apps[0].URL
				}
			}
		}
		views = append(views, WorktreePreviewView{
			Slug:      meta.Slug,
			Branch:    meta.Branch,
			ProjectID: projID,
			Path:      s.relFolder(wtRoot),
			Domain:    meta.Domain,
			URL:       url,
			Status:    status,
			CreatedAt: meta.CreatedAt,
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Branch < views[j].Branch })

	curBranch, _ := readGitBranch(p.Root)
	writeJSON(w, http.StatusOK, map[string]any{
		"supported":      true,
		"current_branch": curBranch,
		"branches":       branches,
		"worktrees":      views,
	})
}

func rewriteWorktreeConfigYAML(raw []byte, oldCfg *config.Config, parentDomain, newName, newDomain string) []byte {
	out := string(raw)
	replacedDomain := false
	if oldCfg != nil && oldCfg.Domain.Name != "" && newDomain != "" && strings.Contains(out, oldCfg.Domain.Name) {
		out = strings.ReplaceAll(out, oldCfg.Domain.Name, newDomain)
		replacedDomain = true
	}
	if parentDomain != "" && newDomain != "" && strings.Contains(out, parentDomain) {
		out = strings.ReplaceAll(out, parentDomain, newDomain)
		replacedDomain = true
	}
	if oldCfg != nil && oldCfg.Name != "" && newName != "" {
		re := regexp.MustCompile(`(?m)^(\s*name:\s*)["']?` + regexp.QuoteMeta(oldCfg.Name) + `["']?(\s*)$`)
		out = re.ReplaceAllString(out, "${1}"+newName+"${2}")
	}
	// If the parent config relied on an implicit domain (no domain literal in YAML),
	// inject top-level domain.name so the worktree never collides with the parent host.
	if !replacedDomain && newDomain != "" && !strings.Contains(out, newDomain) {
		reVer := regexp.MustCompile(`(?m)^(version:\s*[^\r\n]+)(\r?\n)`)
		if reVer.MatchString(out) {
			out = reVer.ReplaceAllString(out, "${1}${2}domain:\n  name: "+newDomain+"\n")
		} else {
			out = "domain:\n  name: " + newDomain + "\n" + out
		}
	}
	return []byte(out)
}

func (s *Server) handleCreateWorktree(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if isWorktreePreview(p.Root) {
		writeError(w, http.StatusBadRequest, "cannot create a nested worktree inside a worktree preview")
		return
	}
	if _, err := exec.LookPath("git"); err != nil {
		writeError(w, http.StatusServiceUnavailable, "git binary is not installed")
		return
	}

	var req struct {
		Branch       string `json:"branch"`
		CreateBranch bool   `json:"create_branch"`
		Start        *bool  `json:"start"`
	}
	if err := decodeBody(r, 4096, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	branch := strings.TrimSpace(req.Branch)
	if !gitBranchNameRe.MatchString(branch) || strings.Contains(branch, "..") || strings.HasPrefix(branch, "-") {
		writeError(w, http.StatusBadRequest, "invalid Git branch name")
		return
	}
	slug := worktreeBranchSlug(branch)
	if !worktreeSlugRe.MatchString(slug) {
		writeError(w, http.StatusBadRequest, "could not derive valid preview slug from branch name")
		return
	}
	dest := worktreeFolderPath(p.Root, slug)
	if !s.withinAnyWorkspace(dest) {
		writeError(w, http.StatusBadRequest, "cannot create worktree outside configured workspaces (mount the parent folder as a workspace)")
		return
	}
	if _, err := os.Stat(dest); err == nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("worktree preview %q already exists", slug))
		return
	}

	// Determine preview domain (<slug>.<parent-domain>).
	parentDomain := project.Slugify(p.Name) + "." + config.DefaultTLD()
	if len(p.AppList) > 0 && p.AppList[0].Domain != "" {
		parentDomain = p.AppList[0].Domain
	}
	previewDomain := slug + "." + parentDomain
	previewName := project.Slugify(p.Name) + "-" + slug

	// Check parent .sld/config.yaml if present.
	parentCfgRaw, parentCfgErr := os.ReadFile(filepath.Join(p.Root, ".sld", "config.yaml"))
	var parentCfg *config.Config
	if parentCfgErr == nil {
		parentCfg, _ = config.LoadFromBytes(parentCfgRaw, filepath.Base(p.Root))
	}
	parentEnvRaw, _ := os.ReadFile(filepath.Join(p.Root, ".env"))

	startNow := true
	if req.Start != nil {
		startNow = *req.Start
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	// Check if branch already exists locally.
	_, revErr := runGit(ctx, p.Root, "rev-parse", "--verify", "refs/heads/"+branch)
	branchExists := revErr == nil
	var gitArgs []string
	if branchExists {
		gitArgs = []string{"worktree", "add", dest, branch}
	} else if req.CreateBranch {
		gitArgs = []string{"worktree", "add", "-b", branch, dest}
	} else {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("branch %q does not exist (enable 'Create new branch' to create it)", branch))
		return
	}

	if _, err := runGit(ctx, p.Root, gitArgs...); err != nil {
		writeError(w, http.StatusConflict, "git worktree add failed: "+err.Error())
		return
	}

	// Provision .sld/config.yaml, .env (with preview APP_URL), and .sld/worktree.json.
	if err := os.MkdirAll(filepath.Join(dest, ".sld"), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(parentCfgRaw) > 0 && parentCfg != nil {
		rewritten := rewriteWorktreeConfigYAML(parentCfgRaw, parentCfg, parentDomain, previewName, previewDomain)
		if err := os.WriteFile(filepath.Join(dest, ".sld", "config.yaml"), rewritten, 0o644); err != nil {
			writeError(w, http.StatusInternalServerError, "could not write worktree config.yaml: "+err.Error())
			return
		}
	}
	if len(parentEnvRaw) > 0 {
		previewURL := s.opts.Env.SiteURL(previewDomain, p.TLS)
		vars := parseEnv(parentEnvRaw)
		for i, v := range vars {
			if v.Key == "APP_URL" {
				vars[i].Value = previewURL
			}
		}
		_ = os.WriteFile(filepath.Join(dest, ".env"), updateEnv(parentEnvRaw, vars), 0o600)
	}
	meta := worktreeMeta{
		ParentID:   id,
		ParentName: p.Name,
		Branch:     branch,
		Slug:       slug,
		Domain:     previewDomain,
		CreatedAt:  time.Now().UTC(),
	}
	metaRaw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dest, ".sld", worktreeMetaFile), metaRaw, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "could not write worktree metadata: "+err.Error())
		return
	}

	s.invalidateScan()
	_, _ = s.scan(true)

	wtID, _ := s.opts.Env.ProjectIdentity(dest)
	projID := ""
	if wtID != nil {
		projID = wtID.ID
	}

	var jobView *JobView
	if startNow && projID != "" {
		if job, err := s.jobs.Start(projID, "worktree-start", func(ctx context.Context, job *Job) error {
			fmt.Fprintf(job, "[SLD] Starting worktree preview %s (%s) at %s…\n", branch, slug, previewDomain)
			if err := s.newRunner(job).Start(ctx, dest); err != nil {
				return err
			}
			s.invalidateScan()
			return nil
		}); err == nil {
			v, _ := job.Snapshot(0)
			jobView = &v
		}
	}

	status := "stopped"
	if jobView != nil {
		status = "starting"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"worktree": WorktreePreviewView{
			Slug:      slug,
			Branch:    branch,
			ProjectID: projID,
			Path:      s.relFolder(dest),
			Domain:    previewDomain,
			URL:       s.opts.Env.SiteURL(previewDomain, p.TLS),
			Status:    status,
			CreatedAt: meta.CreatedAt,
		},
		"job": jobView,
	})
}

func (s *Server) handleDeleteWorktree(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	slug := strings.TrimSpace(r.PathValue("slug"))
	if !worktreeSlugRe.MatchString(slug) {
		writeError(w, http.StatusBadRequest, "invalid worktree slug")
		return
	}
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	dest := worktreeFolderPath(p.Root, slug)
	realDest, err := filepath.EvalSymlinks(dest)
	if err != nil {
		writeError(w, http.StatusNotFound, "worktree preview not found")
		return
	}
	if !s.withinAnyWorkspace(realDest) {
		writeError(w, http.StatusForbidden, "worktree path is outside configured workspaces")
		return
	}
	raw, err := os.ReadFile(filepath.Join(realDest, ".sld", worktreeMetaFile))
	if err != nil {
		writeError(w, http.StatusNotFound, "worktree preview not found")
		return
	}
	var meta worktreeMeta
	if json.Unmarshal(raw, &meta) != nil || meta.ParentID != id {
		writeError(w, http.StatusForbidden, "worktree does not belong to this project")
		return
	}

	wtID, _ := s.opts.Env.ProjectIdentity(realDest)
	jobKey := id + "-wt-" + slug
	if wtID != nil {
		jobKey = wtID.ID
	}
	job, err := s.jobs.Start(jobKey, "worktree-destroy", func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] Stopping & removing containers for preview %s…\n", meta.Branch)
		_ = s.newRunner(job).Destroy(ctx, realDest, true, true)
		fmt.Fprintf(job, "[SLD] Removing Git worktree %s…\n", realDest)
		if _, err := runGit(ctx, p.Root, "worktree", "remove", "--force", realDest); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  git worktree remove: %v — cleaning up folder and pruning\n", err)
			_ = os.RemoveAll(realDest)
		}
		_, _ = runGit(ctx, p.Root, "worktree", "prune")
		s.invalidateScan()
		fmt.Fprintf(job, "[SLD] ✅ Worktree preview %s removed.\n", meta.Branch)
		return nil
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "worktree operation already running", "job_id": busy.JobID})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	v, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, v)
}

