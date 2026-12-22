package server

// Switching a project's Git branch from the dashboard.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

func (s *Server) registerGitBranches(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/git/branches", s.handleGitBranches)
	mux.HandleFunc("POST /api/v2/projects/{id}/git/checkout", s.handleGitCheckout)
}

// GitBranchesView lists the branches a project can switch to.
type GitBranchesView struct {
	Current  string   `json:"current"`
	Detached bool     `json:"detached,omitempty"`
	Local    []string `json:"local"`
	Remote   []string `json:"remote"`  // on a remote only: switching creates a local branch
	Changes  int      `json:"changes"` // files with uncommitted changes
}

func (s *Server) handleGitBranches(w http.ResponseWriter, r *http.Request) {
	root, ok := s.gitProjectRoot(w, r)
	if !ok {
		return
	}
	view, err := s.gitBranches(r.Context(), root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleGitCheckout(w http.ResponseWriter, r *http.Request) {
	root, ok := s.gitProjectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Branch string `json:"branch"`
		Create bool   `json:"create"` // a new branch from the current commit
	}
	if err := decodeBody(r, 4<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	branch := strings.TrimSpace(body.Branch)
	if !gitBranchNameRe.MatchString(branch) || strings.Contains(branch, "..") || strings.HasPrefix(branch, "-") {
		writeError(w, http.StatusBadRequest, "invalid branch name")
		return
	}
	view, err := s.gitBranches(r.Context(), root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	exists := contains(view.Local, branch) || contains(view.Remote, branch)
	args := []string{"switch", branch}
	switch {
	case body.Create && exists:
		writeError(w, http.StatusConflict, "a branch named "+branch+" exists already")
		return
	case body.Create:
		args = []string{"switch", "-c", branch}
	case !exists:
		writeError(w, http.StatusNotFound, "no branch named "+branch)
		return
	case !contains(view.Local, branch):
		// Only on a remote: a local branch started from it (Git sets it to
		// track the remote branch when that remote is configured).
		upstream, err := s.remoteBranch(r.Context(), root, branch)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		args = []string{"switch", "-c", branch, upstream}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	// Git keeps uncommitted changes across the switch, and refuses (naming
	// the files) when the other branch changes them too: nothing is lost.
	if _, err := s.git(ctx, root, args...); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.invalidateScan()
	if view, err = s.gitBranches(r.Context(), root); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// remoteBranch returns the remote-tracking ref for branch, preferring
// origin when several remotes have it.
func (s *Server) remoteBranch(ctx context.Context, root, branch string) (string, error) {
	out, err := s.git(ctx, root, "for-each-ref", "--format=%(refname:short)", "refs/remotes/*/"+branch)
	if err != nil {
		return "", err
	}
	refs := strings.Fields(out)
	for _, ref := range refs {
		if ref == "origin/"+branch {
			return ref, nil
		}
	}
	if len(refs) == 0 {
		return "", errors.New("no remote branch named " + branch)
	}
	return refs[0], nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) gitProjectRoot(w http.ResponseWriter, r *http.Request) (string, bool) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return "", false
	}
	if _, err := os.Stat(filepath.Join(p.Root, ".git")); err != nil {
		writeError(w, http.StatusNotFound, "this project is not a Git repository")
		return "", false
	}
	return p.Root, true
}

func (s *Server) gitBranches(ctx context.Context, root string) (*GitBranchesView, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	view := &GitBranchesView{Local: []string{}, Remote: []string{}}
	view.Current, view.Detached = readGitBranch(root)

	out, err := s.git(ctx, root, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	remote := map[string]bool{}
	for _, ref := range strings.Fields(out) {
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			view.Local = append(view.Local, name)
		} else if rest, ok := strings.CutPrefix(ref, "refs/remotes/"); ok {
			// origin/feat/x -> feat/x; origin/HEAD is not a branch.
			if _, name, ok := strings.Cut(rest, "/"); ok && name != "HEAD" {
				remote[name] = true
			}
		}
	}
	for name := range remote {
		if !contains(view.Local, name) {
			view.Remote = append(view.Remote, name)
		}
	}
	sort.Strings(view.Local)
	sort.Strings(view.Remote)

	status, err := s.git(ctx, root, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return nil, err
	}
	view.Changes = len(strings.Split(strings.TrimRight(status, "\n"), "\n"))
	if strings.TrimSpace(status) == "" {
		view.Changes = 0
	}
	return view, nil
}

// git runs git in a project the way the developer's own Git sees it.
// Projects on a Windows drive were checked out by Git for Windows, whose
// system-wide default is core.autocrlf=true: without it, every file would
// look changed, and files written on a switch would lose their CRLF line
// endings. It is given as the system config, so the repository's own and
// the global settings still win.
func (s *Server) git(ctx context.Context, root string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "safe.directory=*", "-C", root}, args...)...)
	cmd.Env = os.Environ()
	if s.onWindowsDrive(root) {
		if path, err := windowsGitSystemConfig(); err == nil {
			cmd.Env = append(cmd.Env, "GIT_CONFIG_SYSTEM="+path)
		}
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return out.String(), nil
}

// onWindowsDrive reports whether the project lives on a Windows drive
// (C:/..., which Docker Desktop mounts).
func (s *Server) onWindowsDrive(root string) bool {
	if s.opts.Env == nil {
		return false
	}
	host, err := s.opts.Env.HostPath(root)
	host = filepath.ToSlash(host)
	return err == nil && len(host) >= 3 && host[1] == ':' && host[2] == '/'
}

var (
	windowsGitConfigOnce sync.Once
	windowsGitConfigPath string
	windowsGitConfigErr  error
)

// windowsGitSystemConfig writes Git for Windows' system defaults to a file.
func windowsGitSystemConfig() (string, error) {
	windowsGitConfigOnce.Do(func() {
		path := filepath.Join(os.TempDir(), "sld-git-windows.gitconfig")
		windowsGitConfigErr = os.WriteFile(path, []byte("[core]\n\tautocrlf = true\n\tsymlinks = false\n"), 0o644)
		windowsGitConfigPath = path
	})
	return windowsGitConfigPath, windowsGitConfigErr
}
