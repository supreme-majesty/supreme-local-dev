package server

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	gitHashRe     = regexp.MustCompile(`^[0-9a-fA-F]{4,40}$`)
	gitStashRefRe = regexp.MustCompile(`^stash@\{\d+\}$`)
)

// runFilesGitNetwork runs network-bound git operations (fetch/pull/push) with
// non-interactive prompts disabled and a longer timeout.
func runFilesGitNetwork(ctx context.Context, root string, args ...string) ([]byte, error) {
	mu := filesGitRepoMutex(root)
	mu.Lock()
	defer mu.Unlock()

	gctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	fullArgs := append([]string{"-c", "safe.directory=*", "-C", root}, args...)
	cmd := exec.CommandContext(gctx, "git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	return cmd.CombinedOutput()
}

// POST /api/v2/projects/{id}/files/git/fetch
func (s *Server) handleFilesGitFetch(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeError(w, http.StatusBadRequest, "not a git repository")
		return
	}
	out, err := runFilesGitNetwork(r.Context(), root, "fetch", "--prune")
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"fetched": true,
		"output":  strings.TrimSpace(string(out)),
	})
}

// POST /api/v2/projects/{id}/files/git/pull
func (s *Server) handleFilesGitPull(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeError(w, http.StatusBadRequest, "not a git repository")
		return
	}
	var body struct {
		Rebase bool `json:"rebase"`
	}
	_ = decodeBody(r, 4096, &body)
	args := []string{"pull"}
	if body.Rebase {
		args = append(args, "--rebase")
	} else {
		args = append(args, "--ff-only")
	}
	out, err := runFilesGitNetwork(r.Context(), root, args...)
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pulled": true,
		"output": strings.TrimSpace(string(out)),
	})
}

// POST /api/v2/projects/{id}/files/git/push
func (s *Server) handleFilesGitPush(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeError(w, http.StatusBadRequest, "not a git repository")
		return
	}
	out, err := runFilesGitNetwork(r.Context(), root, "push")
	if err != nil {
		text := strings.TrimSpace(string(out))
		// If current branch has no upstream yet, retry with -u origin HEAD.
		if strings.Contains(text, "has no upstream branch") || strings.Contains(text, "--set-upstream") {
			out2, err2 := runFilesGitNetwork(r.Context(), root, "push", "-u", "origin", "HEAD")
			if err2 == nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"pushed":       true,
					"set_upstream": true,
					"output":       strings.TrimSpace(string(out2)),
				})
				return
			}
			text = strings.TrimSpace(string(out2))
		}
		writeError(w, http.StatusBadRequest, text)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pushed": true,
		"output": strings.TrimSpace(string(out)),
	})
}

// GET /api/v2/projects/{id}/files/git/log?limit=30
func (s *Server) handleFilesGitLog(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"commits": []any{}})
		return
	}
	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}

	const sep = "\x1f"
	const recSep = "\x1e"
	format := "%H" + sep + "%h" + sep + "%s" + sep + "%an" + sep + "%ar" + sep + "%aI" + recSep
	out, err := runFilesGitReadOnly(r.Context(), root, "log", "-n", strconv.Itoa(limit), "--format="+format)
	if err != nil {
		// Unborn HEAD (no commits yet) -> empty list
		writeJSON(w, http.StatusOK, map[string]any{"commits": []any{}})
		return
	}

	type commitItem struct {
		Hash         string `json:"hash"`
		ShortHash    string `json:"short_hash"`
		Subject      string `json:"subject"`
		Author       string `json:"author"`
		RelativeDate string `json:"relative_date"`
		Date         string `json:"date"`
	}
	commits := []commitItem{}
	for _, rec := range strings.Split(string(out), recSep) {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, sep)
		if len(fields) < 6 {
			continue
		}
		commits = append(commits, commitItem{
			Hash:         strings.TrimSpace(fields[0]),
			ShortHash:    strings.TrimSpace(fields[1]),
			Subject:      strings.TrimSpace(fields[2]),
			Author:       strings.TrimSpace(fields[3]),
			RelativeDate: strings.TrimSpace(fields[4]),
			Date:         strings.TrimSpace(fields[5]),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"commits": commits})
}

// GET /api/v2/projects/{id}/files/git/commit-detail?hash=...
func (s *Server) handleFilesGitCommitDetail(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	hash := strings.TrimSpace(r.URL.Query().Get("hash"))
	if !gitHashRe.MatchString(hash) {
		writeError(w, http.StatusBadRequest, "valid commit hash is required")
		return
	}

	const sep = "\x1f"
	metaOut, err := runFilesGitReadOnly(r.Context(), root, "show", "-s", "--format=%H"+sep+"%h"+sep+"%s"+sep+"%b"+sep+"%an"+sep+"%ar"+sep+"%aI", hash)
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(metaOut)))
		return
	}
	fields := strings.Split(string(metaOut), sep)
	if len(fields) < 7 {
		writeError(w, http.StatusBadRequest, "commit not found")
		return
	}

	filesOut, _ := runFilesGitReadOnly(r.Context(), root, "show", "--name-status", "--format=", hash)
	type commitFile struct {
		Status string `json:"status"`
		Path   string `json:"path"`
	}
	var files []commitFile
	for _, line := range strings.Split(strings.TrimSpace(string(filesOut)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) >= 2 {
			st := parts[0]
			if len(st) > 1 {
				st = st[:1]
			}
			files = append(files, commitFile{Status: st, Path: parts[len(parts)-1]})
		}
	}

	diffOut, _ := runFilesGitReadOnly(r.Context(), root, "show", "--format=", "--patch", "--no-color", hash)
	truncated := false
	const maxDiffBytes = 128 * 1024
	if len(diffOut) > maxDiffBytes {
		diffOut = diffOut[:maxDiffBytes]
		truncated = true
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"hash":          strings.TrimSpace(fields[0]),
		"short_hash":    strings.TrimSpace(fields[1]),
		"subject":       strings.TrimSpace(fields[2]),
		"body":          strings.TrimSpace(fields[3]),
		"author":        strings.TrimSpace(fields[4]),
		"relative_date": strings.TrimSpace(fields[5]),
		"date":          strings.TrimSpace(fields[6]),
		"files":         files,
		"diff":          string(diffOut),
		"truncated":     truncated,
	})
}

// GET /api/v2/projects/{id}/files/git/stashes
func (s *Server) handleFilesGitStashes(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"stashes": []any{}})
		return
	}

	const sep = "\x1f"
	out, err := runFilesGitReadOnly(r.Context(), root, "stash", "list", "--format=%gd"+sep+"%gs"+sep+"%cr")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"stashes": []any{}})
		return
	}

	type stashItem struct {
		Ref          string `json:"ref"`
		Message      string `json:"message"`
		RelativeDate string `json:"relative_date"`
	}
	stashes := []stashItem{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, sep)
		if len(fields) < 3 {
			continue
		}
		stashes = append(stashes, stashItem{
			Ref:          strings.TrimSpace(fields[0]),
			Message:      strings.TrimSpace(fields[1]),
			RelativeDate: strings.TrimSpace(fields[2]),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"stashes": stashes})
}

// POST /api/v2/projects/{id}/files/git/stash
func (s *Server) handleFilesGitStashAction(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeError(w, http.StatusBadRequest, "not a git repository")
		return
	}
	var body struct {
		Action           string `json:"action"` // push | pop | apply | drop
		Ref              string `json:"ref"`
		Message          string `json:"message"`
		IncludeUntracked bool   `json:"include_untracked"`
	}
	if err := decodeBody(r, 8192, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var args []string
	switch body.Action {
	case "push":
		args = []string{"stash", "push"}
		if body.IncludeUntracked {
			args = append(args, "-u")
		}
		if msg := strings.TrimSpace(body.Message); msg != "" {
			args = append(args, "-m", msg)
		}
	case "pop", "apply", "drop":
		args = []string{"stash", body.Action}
		if ref := strings.TrimSpace(body.Ref); ref != "" {
			if !gitStashRefRe.MatchString(ref) {
				writeError(w, http.StatusBadRequest, "invalid stash reference")
				return
			}
			args = append(args, ref)
		}
	default:
		writeError(w, http.StatusBadRequest, "action must be push, pop, apply, or drop")
		return
	}

	out, err := runFilesGit(r.Context(), root, args...)
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"action": body.Action,
		"output": strings.TrimSpace(string(out)),
	})
}

// parseGitBranchHeader parses the `## ...` header from `git status --porcelain=v1 -b -z`.
func parseGitBranchHeader(header string) (branch, upstream string, ahead, behind int) {
	h := strings.TrimPrefix(header, "## ")
	if strings.HasPrefix(h, "No commits yet on ") {
		return strings.TrimPrefix(h, "No commits yet on "), "", 0, 0
	}
	if strings.HasPrefix(h, "Initial commit on ") {
		return strings.TrimPrefix(h, "Initial commit on "), "", 0, 0
	}
	if idx := strings.Index(h, " ["); idx >= 0 {
		bracket := strings.TrimSuffix(h[idx+2:], "]")
		h = h[:idx]
		for _, part := range strings.Split(bracket, ",") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "ahead ") {
				ahead, _ = strconv.Atoi(strings.TrimPrefix(part, "ahead "))
			} else if strings.HasPrefix(part, "behind ") {
				behind, _ = strconv.Atoi(strings.TrimPrefix(part, "behind "))
			}
		}
	}
	if dots := strings.Index(h, "..."); dots >= 0 {
		branch = h[:dots]
		upstream = h[dots+3:]
	} else {
		branch = h
	}
	return strings.TrimSpace(branch), strings.TrimSpace(upstream), ahead, behind
}

