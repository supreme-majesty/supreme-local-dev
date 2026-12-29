package server

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	gitHashRe     = regexp.MustCompile(`^[0-9a-fA-F]{4,40}$`)
	gitStashRefRe = regexp.MustCompile(`^stash@\{\d+\}$`)
	gitAuthHostRe = regexp.MustCompile(`https?://([^/'":\s]+)`)
	gitCredsMu    sync.Mutex
)

func (s *Server) gitCredentialsPath() string {
	if s.opts.Env == nil {
		return ""
	}
	dir := s.opts.Env.DataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "git-credentials")
}

func normalizeGitHost(raw string) string {
	h := strings.TrimSpace(raw)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil && u.Host != "" {
			h = u.Host
		}
	}
	if idx := strings.Index(h, "/"); idx >= 0 {
		h = h[:idx]
	}
	if at := strings.LastIndex(h, "@"); at >= 0 {
		h = h[at+1:]
	}
	return strings.ToLower(strings.TrimSpace(h))
}

type storedGitCred struct {
	Host     string
	Username string
	Token    string
}

func readGitCredentialsFile(path string) []storedGitCred {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []storedGitCred
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u.Host == "" || u.User == nil {
			continue
		}
		tok, _ := u.User.Password()
		out = append(out, storedGitCred{
			Host:     strings.ToLower(u.Host),
			Username: u.User.Username(),
			Token:    tok,
		})
	}
	return out
}

func writeGitCredentialsFile(path string, creds []storedGitCred) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	sort.Slice(creds, func(i, j int) bool { return creds[i].Host < creds[j].Host })
	var sb strings.Builder
	for _, c := range creds {
		u := &url.URL{
			Scheme: "https",
			User:   url.UserPassword(c.Username, c.Token),
			Host:   c.Host,
		}
		sb.WriteString(u.String())
		sb.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(sb.String()), 0o600)
}

// GET /api/v2/git/credentials — returns configured hosts + usernames (never tokens).
func (s *Server) handleListGitCredentials(w http.ResponseWriter, r *http.Request) {
	path := s.gitCredentialsPath()
	gitCredsMu.Lock()
	creds := readGitCredentialsFile(path)
	gitCredsMu.Unlock()

	type item struct {
		Host     string `json:"host"`
		Username string `json:"username"`
	}
	res := make([]item, 0, len(creds))
	for _, c := range creds {
		res = append(res, item{Host: c.Host, Username: c.Username})
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": res})
}

// POST /api/v2/git/credentials — saves a Personal Access Token for a Git HTTPS host.
func (s *Server) handleSaveGitCredential(w http.ResponseWriter, r *http.Request) {
	path := s.gitCredentialsPath()
	if path == "" {
		writeError(w, http.StatusInternalServerError, "state directory unavailable")
		return
	}
	var body struct {
		Host     string `json:"host"`
		Username string `json:"username"`
		Token    string `json:"token"`
	}
	if err := decodeBody(r, 8192, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	host := normalizeGitHost(body.Host)
	if host == "" {
		host = "github.com"
	}
	tok := strings.TrimSpace(body.Token)
	if tok == "" {
		writeError(w, http.StatusBadRequest, "personal access token is required")
		return
	}
	user := strings.TrimSpace(body.Username)
	if user == "" {
		user = "x-access-token"
	}

	gitCredsMu.Lock()
	defer gitCredsMu.Unlock()
	creds := readGitCredentialsFile(path)
	updated := false
	for i := range creds {
		if creds[i].Host == host {
			creds[i].Username = user
			creds[i].Token = tok
			updated = true
			break
		}
	}
	if !updated {
		creds = append(creds, storedGitCred{Host: host, Username: user, Token: tok})
	}
	if err := writeGitCredentialsFile(path, creds); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "host": host, "username": user})
}

// DELETE /api/v2/git/credentials?host=...
func (s *Server) handleDeleteGitCredential(w http.ResponseWriter, r *http.Request) {
	path := s.gitCredentialsPath()
	host := normalizeGitHost(r.URL.Query().Get("host"))
	if host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	gitCredsMu.Lock()
	defer gitCredsMu.Unlock()
	creds := readGitCredentialsFile(path)
	kept := make([]storedGitCred, 0, len(creds))
	for _, c := range creds {
		if c.Host != host {
			kept = append(kept, c)
		}
	}
	if err := writeGitCredentialsFile(path, kept); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "host": host})
}

func isGitAuthError(out string) bool {
	low := strings.ToLower(out)
	return strings.Contains(low, "could not read username") ||
		strings.Contains(low, "could not read password") ||
		strings.Contains(low, "authentication failed") ||
		strings.Contains(low, "invalid username or password") ||
		strings.Contains(low, "terminal prompts disabled") ||
		strings.Contains(low, "permission denied (publickey)") ||
		strings.Contains(low, "host key verification failed")
}

func detectGitRemoteProtocol(ctx context.Context, root, errText string) string {
	low := strings.ToLower(errText)
	if strings.Contains(low, "publickey") || strings.Contains(low, "host key verification") {
		return "ssh"
	}
	if out, err := runFilesGitReadOnly(ctx, root, "remote", "get-url", "origin"); err == nil {
		u := strings.TrimSpace(string(out))
		if strings.HasPrefix(u, "git@") || strings.HasPrefix(u, "ssh://") {
			return "ssh"
		}
	}
	return "https"
}

func detectGitRemoteHost(ctx context.Context, root, errText string) string {
	if m := gitAuthHostRe.FindStringSubmatch(errText); len(m) > 1 {
		return normalizeGitHost(m[1])
	}
	if out, err := runFilesGitReadOnly(ctx, root, "remote", "get-url", "origin"); err == nil {
		raw := strings.TrimSpace(string(out))
		if strings.HasPrefix(raw, "git@") {
			rest := strings.TrimPrefix(raw, "git@")
			if colon := strings.Index(rest, ":"); colon > 0 {
				return strings.ToLower(rest[:colon])
			}
		}
		if h := normalizeGitHost(raw); h != "" {
			return h
		}
	}
	return "github.com"
}

func (s *Server) writeGitNetworkError(w http.ResponseWriter, r *http.Request, root string, out []byte) {
	msg := redactSecretsInText(strings.TrimSpace(string(out)))
	if msg == "" {
		msg = "git remote operation failed"
	}
	if isGitAuthError(msg) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":         msg,
			"auth_required": true,
			"host":          detectGitRemoteHost(r.Context(), root, msg),
			"protocol":      detectGitRemoteProtocol(r.Context(), root, msg),
		})
		return
	}
	writeError(w, http.StatusBadRequest, msg)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runFilesGitNetwork runs network-bound git operations (fetch/pull/push) with
// non-interactive prompts disabled, SLD's stored HTTPS credentials & SSH key (if configured),
// index.lock retry, and a longer timeout.
func (s *Server) runFilesGitNetwork(ctx context.Context, root string, args ...string) ([]byte, error) {
	mu := filesGitRepoMutex(root)
	mu.Lock()
	defer mu.Unlock()

	gctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	prefix := []string{"-c", "safe.directory=*"}
	if credPath := s.gitCredentialsPath(); credPath != "" {
		if _, err := os.Stat(credPath); err == nil {
			quoted := shellSingleQuote(filepath.ToSlash(credPath))
			prefix = append(prefix, "-c", "credential.helper=", "-c", "credential.helper=store --file="+quoted)
		}
	}
	prefix = append(prefix, "-C", root)
	fullArgs := append(prefix, args...)
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	if sshCmd := s.gitSSHCommand(); sshCmd != "" {
		env = append(env, "GIT_SSH_COMMAND="+sshCmd)
	}

	var out []byte
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		cmd := exec.CommandContext(gctx, "git", fullArgs...)
		cmd.Env = env
		out, err = cmd.CombinedOutput()
		if err == nil || !isGitIndexLockContention(out) || attempt == 3 {
			return out, err
		}
		select {
		case <-gctx.Done():
			return out, gctx.Err()
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
	return out, err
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
	out, err := s.runFilesGitNetwork(r.Context(), root, "fetch", "--prune")
	if err != nil {
		s.writeGitNetworkError(w, r, root, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"fetched": true,
		"output":  redactSecretsInText(strings.TrimSpace(string(out))),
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
	out, err := s.runFilesGitNetwork(r.Context(), root, args...)
	if err != nil {
		s.writeGitNetworkError(w, r, root, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pulled": true,
		"output": redactSecretsInText(strings.TrimSpace(string(out))),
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
	out, err := s.runFilesGitNetwork(r.Context(), root, "push")
	if err != nil {
		text := strings.TrimSpace(string(out))
		// If current branch has no upstream yet, retry with -u origin HEAD.
		if strings.Contains(text, "has no upstream branch") || strings.Contains(text, "--set-upstream") {
			out2, err2 := s.runFilesGitNetwork(r.Context(), root, "push", "-u", "origin", "HEAD")
			if err2 == nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"pushed":       true,
					"set_upstream": true,
					"output":       redactSecretsInText(strings.TrimSpace(string(out2))),
				})
				return
			}
			out = out2
		}
		s.writeGitNetworkError(w, r, root, out)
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
