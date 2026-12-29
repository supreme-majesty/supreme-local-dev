package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	goformat "go/format"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func buildSearchMatcher(query string, caseSensitive, useRegex, wholeWord bool) (*regexp.Regexp, error) {
	pat := query
	if !useRegex {
		pat = regexp.QuoteMeta(query)
	}
	if wholeWord {
		pat = `\b(?:` + pat + `)\b`
	}
	if !caseSensitive {
		pat = `(?i)` + pat
	}
	return regexp.Compile(pat)
}

func parseGlobList(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(filepath.ToSlash(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func matchAnyGlob(rel string, globs []string) bool {
	base := path.Base(rel)
	for _, g := range globs {
		// Support simple ** prefix/suffix patterns and basename patterns like *.php
		clean := strings.TrimPrefix(g, "**/")
		if ok, _ := path.Match(clean, rel); ok {
			return true
		}
		if ok, _ := path.Match(clean, base); ok {
			return true
		}
		if strings.HasSuffix(clean, "/**") {
			prefix := strings.TrimSuffix(clean, "/**")
			if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
				return true
			}
		}
	}
	return false
}

func filePassesGlobs(rel string, includes, excludes []string) bool {
	if len(includes) > 0 && !matchAnyGlob(rel, includes) {
		return false
	}
	if len(excludes) > 0 && matchAnyGlob(rel, excludes) {
		return false
	}
	return true
}

// handleReplaceInFiles previews (dry_run=true) or applies Search & Replace
// across text files inside the project root.
// POST /api/v2/projects/{id}/files/replace
func (s *Server) handleReplaceInFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Query         string   `json:"query"`
		Replacement   string   `json:"replacement"`
		CaseSensitive bool     `json:"case_sensitive"`
		Regex         bool     `json:"regex"`
		WholeWord     bool     `json:"whole_word"`
		Include       string   `json:"include"`
		Exclude       string   `json:"exclude"`
		Paths         []string `json:"paths,omitempty"`
		DryRun        bool     `json:"dry_run"`
	}
	if err := decodeBody(r, 256*1024, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	re, err := buildSearchMatcher(body.Query, body.CaseSensitive, body.Regex, body.WholeWord)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid search pattern: "+err.Error())
		return
	}

	includes := parseGlobList(body.Include)
	excludes := parseGlobList(body.Exclude)
	pathFilter := map[string]bool{}
	for _, p := range body.Paths {
		p = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "/")
		if p != "" {
			pathFilter[p] = true
		}
	}

	type replaceResult struct {
		Path  string `json:"path"`
		Count int    `json:"count"`
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var results []replaceResult
	totalReplacements := 0
	walked := 0

	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && searchSkipDirs[name] {
				return filepath.SkipDir
			}
			rel := relTo(root, p)
			if rel == "storage/framework" || rel == "tmp/cache" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		walked++
		if walked > maxSearchWalkFiles {
			return filepath.SkipAll
		}
		rel := relTo(root, p)
		if isGitProtectedPath(rel) {
			return nil
		}
		if len(pathFilter) > 0 && !pathFilter[rel] {
			return nil
		}
		if !filePassesGlobs(rel, includes, excludes) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxSearchFileSize {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		probe := data
		if len(probe) > 8192 {
			probe = probe[:8192]
		}
		if bytes.IndexByte(probe, 0) >= 0 {
			return nil
		}
		locs := re.FindAllIndex(data, -1)
		if len(locs) == 0 {
			return nil
		}
		if !body.DryRun {
			var replaced []byte
			if body.Regex {
				replaced = re.ReplaceAll(data, []byte(body.Replacement))
			} else {
				replaced = re.ReplaceAllLiteral(data, []byte(body.Replacement))
			}
			if !bytes.Equal(replaced, data) {
				if err := s.writeProjectFile(r.Context(), root, p, replaced); err != nil {
					return err
				}
			}
		}
		totalReplacements += len(locs)
		results = append(results, replaceResult{Path: rel, Count: len(locs)})
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []replaceResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run":            body.DryRun,
		"files_changed":      len(results),
		"total_replacements": totalReplacements,
		"results":            results,
	})
}

// handleFormatFile formats code using fast built-in formatters (JSON, Go) or
// project-native formatters installed inside the running app container
// (Laravel Pint, Prettier, RuboCop).
// POST /api/v2/projects/{id}/file/format
func (s *Server) handleFormatFile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeBody(r, maxEditableFile+4096, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if _, err := resolveInProject(root, body.Path, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	lower := strings.ToLower(body.Path)
	ext := strings.ToLower(filepath.Ext(lower))

	// 1. Built-in JSON formatter (instant, zero container exec).
	if ext == ".json" {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(body.Content), "", "  "); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid JSON: "+err.Error())
			return
		}
		out := buf.String() + "\n"
		writeJSON(w, http.StatusOK, map[string]any{
			"formatted": out,
			"formatter": "json",
			"changed":   out != body.Content,
		})
		return
	}

	// 2. Built-in Go formatter via stdlib go/format (instant).
	if ext == ".go" {
		formatted, err := goformat.Source([]byte(body.Content))
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid Go syntax: "+err.Error())
			return
		}
		out := string(formatted)
		writeJSON(w, http.StatusOK, map[string]any{
			"formatted": out,
			"formatter": "gofmt",
			"changed":   out != body.Content,
		})
		return
	}

	// 3. Project-native container formatters (Prettier, Laravel Pint, RuboCop).
	executor, hasExec := s.opts.Engine.(docker.Executor)
	if hasExec {
		id, err := s.opts.Env.ProjectIdentity(root)
		if err == nil {
			containers, _ := s.opts.Engine.ListProjectContainers(r.Context(), id.ID)
			target, _ := pickShellContainer(containers, "")
			if target != nil && target.State == "running" {
				if formatted, toolName, ok := runContainerFormatter(r.Context(), executor, target, root, body.Path, body.Content); ok {
					writeJSON(w, http.StatusOK, map[string]any{
						"formatted": formatted,
						"formatter": toolName,
						"changed":   formatted != body.Content,
					})
					return
				}
			}
		}
	}

	// 4. Lightweight universal cleanup fallback (trim trailing whitespace + final newline).
	lines := strings.Split(strings.ReplaceAll(body.Content, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	cleaned := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	writeJSON(w, http.StatusOK, map[string]any{
		"formatted": cleaned,
		"formatter": "whitespace",
		"changed":   cleaned != body.Content,
	})
}

func runContainerFormatter(ctx context.Context, execer docker.Executor, target *reconcile.ActualContainer, root, relPath, content string) (string, string, bool) {
	lower := strings.ToLower(relPath)
	ext := strings.ToLower(filepath.Ext(lower))
	safeArg := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "/")
	if safeArg != "" && !strings.HasPrefix(safeArg, "./") {
		safeArg = "./" + safeArg
	}

	fctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	makeOpts := func(cmd []string, out, errBuf *limitedBuffer) docker.ExecOptions {
		opts := docker.ExecOptions{
			Cmd:    cmd,
			Stdin:  strings.NewReader(content),
			Stdout: out,
			Stderr: errBuf,
		}
		if runsAsOwner(target) {
			opts.User = projectOwner(root)
			opts.Env = []string{"HOME=/tmp"}
		}
		return opts
	}

	// Prettier for JS/TS/CSS/HTML/Vue/Svelte/Markdown/YAML
	switch ext {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".css", ".scss", ".less", ".html", ".vue", ".svelte", ".md", ".yaml", ".yml":
		out := &limitedBuffer{max: maxEditableFile}
		errBuf := &limitedBuffer{max: 64 << 10}
		code, err := execer.Exec(fctx, target.ID, makeOpts(
			[]string{"sh", "-c", `if [ -x ./node_modules/.bin/prettier ]; then ./node_modules/.bin/prettier --stdin-filepath "$1"; elif command -v prettier >/dev/null 2>&1; then prettier --stdin-filepath "$1"; else exit 127; fi`, "sh", safeArg},
			out, errBuf,
		))
		if err == nil && code == 0 && out.buf.Len() > 0 && !out.truncated {
			return out.buf.String(), "prettier", true
		}
	}

	// Laravel Pint for PHP (non-blade)
	if ext == ".php" && !strings.HasSuffix(lower, ".blade.php") {
		out := &limitedBuffer{max: maxEditableFile}
		errBuf := &limitedBuffer{max: 64 << 10}
		script := `if [ -x ./vendor/bin/pint ]; then tmp=$(mktemp /tmp/sld-fmt-XXXXXX.php); trap 'rm -f "$tmp"' EXIT; cat > "$tmp"; ./vendor/bin/pint --quiet "$tmp" >/dev/null 2>&1 && cat "$tmp"; else exit 127; fi`
		code, err := execer.Exec(fctx, target.ID, makeOpts([]string{"sh", "-c", script}, out, errBuf))
		if err == nil && code == 0 && out.buf.Len() > 0 && !out.truncated {
			return out.buf.String(), "pint", true
		}
	}

	// RuboCop for Ruby
	if ext == ".rb" {
		out := &limitedBuffer{max: maxEditableFile}
		errBuf := &limitedBuffer{max: 64 << 10}
		script := `if command -v rubocop >/dev/null 2>&1; then rubocop --stdin "$1" -a --stderr --format quiet 2>/dev/null; elif [ -x ./bin/rubocop ]; then ./bin/rubocop --stdin "$1" -a --stderr --format quiet 2>/dev/null; else exit 127; fi`
		code, err := execer.Exec(fctx, target.ID, makeOpts([]string{"sh", "-c", script, "sh", safeArg}, out, errBuf))
		if err == nil && code == 0 && out.buf.Len() > 0 && !out.truncated {
			return out.buf.String(), "rubocop", true
		}
	}

	return "", "", false
}

// ---- Git Stage / Unstage / Discard / Commit ----

var (
	filesGitLocksMu sync.Mutex
	filesGitLocks   = map[string]*sync.Mutex{}
)

func filesGitRepoMutex(root string) *sync.Mutex {
	key := filepath.Clean(root)
	filesGitLocksMu.Lock()
	defer filesGitLocksMu.Unlock()
	mu, ok := filesGitLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		filesGitLocks[key] = mu
	}
	return mu
}

func isGitIndexLockContention(out []byte) bool {
	s := strings.ToLower(string(out))
	return strings.Contains(s, ".lock") &&
		(strings.Contains(s, "file exists") || strings.Contains(s, "unable to create"))
}

// runFilesGitReadOnly runs read-only git commands without acquiring optional
// index locks (so polling status/diff never blocks stage/unstage/commit).
func runFilesGitReadOnly(ctx context.Context, root string, args ...string) ([]byte, error) {
	gctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fullArgs := append([]string{"--no-optional-locks", "-c", "safe.directory=*", "-C", root}, args...)
	cmd := exec.CommandContext(gctx, "git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd.CombinedOutput()
}

// runFilesGit serializes mutating git commands per repository and retries
// briefly if a host editor or background process momentarily holds .git/index.lock.
func runFilesGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	mu := filesGitRepoMutex(root)
	mu.Lock()
	defer mu.Unlock()
	return runFilesGitUnlocked(ctx, root, args...)
}

func runFilesGitUnlocked(ctx context.Context, root string, args ...string) ([]byte, error) {
	backoffs := []time.Duration{
		120 * time.Millisecond,
		200 * time.Millisecond,
		300 * time.Millisecond,
		450 * time.Millisecond,
		600 * time.Millisecond,
	}

	var out []byte
	var err error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		gctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		fullArgs := append([]string{"-c", "safe.directory=*", "-C", root}, args...)
		cmd := exec.CommandContext(gctx, "git", fullArgs...)
		out, err = cmd.CombinedOutput()
		cancel()
		if err == nil || !isGitIndexLockContention(out) || attempt == len(backoffs) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(backoffs[attempt]):
		}
	}
	return out, err
}

func validateGitPaths(root string, rawPaths []string) ([]string, error) {
	var clean []string
	for _, raw := range rawPaths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := resolveInProject(root, trimmed, false)
		if err != nil {
			return nil, err
		}
		rel := relTo(root, abs)
		if rel == "" || isGitProtectedPath(rel) {
			return nil, fmt.Errorf("invalid git path %q", raw)
		}
		clean = append(clean, rel)
	}
	return clean, nil
}

func (s *Server) handleFilesGitStage(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Paths []string `json:"paths"`
		All   bool     `json:"all"`
	}
	if err := decodeBody(r, 65536, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var args []string
	if body.All {
		args = []string{"add", "-A"}
	} else {
		paths, err := validateGitPaths(root, body.Paths)
		if err != nil || len(paths) == 0 {
			writeError(w, http.StatusBadRequest, "valid paths or all=true required")
			return
		}
		args = append([]string{"add", "--"}, paths...)
	}
	if out, err := runFilesGit(r.Context(), root, args...); err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"staged": true})
}

func (s *Server) handleFilesGitUnstage(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Paths []string `json:"paths"`
		All   bool     `json:"all"`
	}
	if err := decodeBody(r, 65536, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var args []string
	if body.All {
		args = []string{"reset", "HEAD"}
	} else {
		paths, err := validateGitPaths(root, body.Paths)
		if err != nil || len(paths) == 0 {
			writeError(w, http.StatusBadRequest, "valid paths or all=true required")
			return
		}
		args = append([]string{"reset", "HEAD", "--"}, paths...)
	}
	// Unborn HEAD (brand-new repo with no commits yet) -> git rm --cached
	if out, err := runFilesGit(r.Context(), root, args...); err != nil {
		if strings.Contains(string(out), "HEAD") {
			var rmArgs []string
			if body.All {
				rmArgs = []string{"rm", "--cached", "-r", "--", "."}
			} else {
				paths, _ := validateGitPaths(root, body.Paths)
				rmArgs = append([]string{"rm", "--cached", "--"}, paths...)
			}
			if out2, err2 := runFilesGit(r.Context(), root, rmArgs...); err2 != nil {
				writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out2)))
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"unstaged": true})
			return
		}
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unstaged": true})
}

func (s *Server) handleFilesGitDiscard(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeBody(r, 8192, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	paths, err := validateGitPaths(root, []string{body.Path})
	if err != nil || len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "valid path is required")
		return
	}
	rel := paths[0]

	// Explicitly verify untracked status via git status rather than treating
	// any ls-files error (e.g. index.lock contention or timeout) as untracked.
	statusOut, statusErr := runFilesGitReadOnly(r.Context(), root, "status", "--porcelain=v1", "-z", "-uall", "--", rel)
	if statusErr != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(statusOut)))
		return
	}
	if strings.HasPrefix(string(statusOut), "?? ") {
		abs, rerr := resolveLeafInProject(root, rel)
		if rerr != nil {
			writeError(w, http.StatusNotFound, "file not found")
			return
		}
		if err := os.RemoveAll(abs); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"discarded": rel, "removed_untracked": true})
		return
	}

	if out, err := runFilesGit(r.Context(), root, "checkout", "--", rel); err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"discarded": rel})
}

func (s *Server) handleFilesGitCommit(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Message  string `json:"message"`
		StageAll bool   `json:"stage_all"`
	}
	if err := decodeBody(r, 32768, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		writeError(w, http.StatusBadRequest, "commit message is required")
		return
	}
	// Hold the repo lock across stage_all + commit so concurrent stage/stash
	// calls cannot interleave between `git add -A` and `git commit`.
	mu := filesGitRepoMutex(root)
	mu.Lock()
	defer mu.Unlock()

	if body.StageAll {
		if out, err := runFilesGitUnlocked(r.Context(), root, "add", "-A"); err != nil {
			writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
			return
		}
	}
	// Provide fallback identity only if the repo/container has none configured.
	out, err := runFilesGitUnlocked(r.Context(), root, "commit", "-m", msg)
	if err != nil {
		text := strings.TrimSpace(string(out))
		if strings.Contains(text, "Please tell me who you are") || strings.Contains(text, "user.name") {
			out, err = runFilesGitUnlocked(r.Context(), root, "-c", "user.name=SLD Developer", "-c", "user.email=dev@sld.local", "commit", "-m", msg)
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(out)))
		return
	}
	hashOut, _ := runFilesGitReadOnly(r.Context(), root, "rev-parse", "--short", "HEAD")
	writeJSON(w, http.StatusOK, map[string]any{
		"committed": true,
		"hash":      strings.TrimSpace(string(hashOut)),
		"summary":   strings.TrimSpace(string(out)),
	})
}

var (
	diffSymbolRes = []*regexp.Regexp{
		regexp.MustCompile(`^\+\s*(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)`),
		regexp.MustCompile(`^\+\s*(?:export\s+)?(?:default\s+)?class\s+([A-Za-z_][A-Za-z0-9_]*)`),
		regexp.MustCompile(`^\+\s*(?:public|protected|private)?\s*(?:static\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)`),
		regexp.MustCompile(`^\+\s*func\s+(?:\([^)]+\)\s*)?([A-Za-z_][A-Za-z0-9_]*)`),
		regexp.MustCompile(`^\+\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_?!]*)`),
		regexp.MustCompile(`^\+\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(?:struct|interface)`),
	}
	fixKeywordRe = regexp.MustCompile(`(?i)\b(fix|fixed|bug|guard|fallback|prevent|error|panic|crash|nil|null|overflow|race|leak)\b`)
)

// handleFilesGitGenerateCommitMessage inspects staged changes (or unstaged +
// untracked changes when nothing is staged) and generates a clean Conventional
// Commit message locally from the real git diff and filenames.
// POST /api/v2/projects/{id}/files/git/generate-commit-message
func (s *Server) handleFilesGitGenerateCommitMessage(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeError(w, http.StatusBadRequest, "not a git repository")
		return
	}

	statusRaw, err := runFilesGitReadOnly(r.Context(), root, "status", "--porcelain=v1", "-uall", "-z")
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimSpace(string(statusRaw)))
		return
	}

	type changedItem struct {
		path   string
		status string // A, M, D, R, U
	}
	var stagedItems, unstagedItems []changedItem
	parts := bytes.Split(statusRaw, []byte{0})
	for i := 0; i < len(parts); i++ {
		entry := string(parts[i])
		if len(entry) < 4 {
			continue
		}
		xy := entry[:2]
		p := filepath.ToSlash(entry[3:])
		if xy[0] == 'R' || xy[0] == 'C' {
			i++
		}
		if xy == "??" {
			unstagedItems = append(unstagedItems, changedItem{path: p, status: "U"})
			continue
		}
		if xy[0] != ' ' && xy[0] != '?' {
			stagedItems = append(stagedItems, changedItem{path: p, status: string(xy[0])})
		}
		if xy[1] != ' ' && xy[1] != '?' {
			unstagedItems = append(unstagedItems, changedItem{path: p, status: string(xy[1])})
		}
	}

	useStaged := len(stagedItems) > 0
	items := unstagedItems
	if useStaged {
		items = stagedItems
	}
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "no changes to generate a commit message for")
		return
	}

	// Pull a compact unified diff (capped to 64 KiB) for symbol & intent detection.
	var diffArgs []string
	if useStaged {
		diffArgs = []string{"diff", "--cached", "-U0", "--no-color"}
	} else {
		diffArgs = []string{"diff", "-U0", "--no-color"}
	}
	diffOut, _ := runFilesGitReadOnly(r.Context(), root, diffArgs...)
	if len(diffOut) > 65536 {
		diffOut = diffOut[:65536]
	}

	addedLines := 0
	removedLines := 0
	fixSignal := 0
	symbolSet := map[string]bool{}
	var symbols []string
	sc := bufio.NewScanner(bytes.NewReader(diffOut))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			addedLines++
			if fixKeywordRe.MatchString(line) {
				fixSignal++
			}
			for _, re := range diffSymbolRes {
				if m := re.FindStringSubmatch(line); len(m) > 1 {
					sym := m[1]
					if !symbolSet[sym] && len(symbols) < 4 {
						symbolSet[sym] = true
						symbols = append(symbols, sym)
					}
					break
				}
			}
		} else if strings.HasPrefix(line, "-") {
			removedLines++
		}
	}

	// Categorize changed files to determine Conventional Commit type & scope.
	allDocs, allTests, allStyle, allChore := true, true, true, true
	addedCount, deletedCount, modifiedCount := 0, 0, 0
	scopeCounts := map[string]int{}
	ignoreScopes := map[string]bool{"src": true, "app": true, "lib": true, "pkg": true, "internal": true, "resources": true, "public": true}

	for _, it := range items {
		low := strings.ToLower(it.path)
		base := strings.ToLower(path.Base(low))
		ext := strings.ToLower(path.Ext(base))

		switch it.status {
		case "A", "U":
			addedCount++
		case "D":
			deletedCount++
		default:
			modifiedCount++
		}

		if !(ext == ".md" || ext == ".mdx" || strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "license") || strings.HasPrefix(low, "docs/")) {
			allDocs = false
		}
		if !(strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.HasPrefix(low, "tests/") || strings.HasPrefix(low, "test/") || strings.HasPrefix(low, "spec/")) {
			allTests = false
		}
		if !(ext == ".css" || ext == ".scss" || ext == ".less") {
			allStyle = false
		}
		if !(base == "package-lock.json" || base == "pnpm-lock.yaml" || base == "yarn.lock" || base == "composer.lock" || base == "gemfile.lock" || base == "go.sum" || base == ".gitignore" || base == "dockerfile" || strings.HasPrefix(base, "compose.") || strings.HasPrefix(base, "docker-compose") || strings.HasPrefix(low, ".sld/") || strings.HasPrefix(low, ".github/")) {
			allChore = false
		}

		segs := strings.Split(it.path, "/")
		chosenScope := ""
		for i := 0; i < len(segs)-1; i++ {
			seg := strings.ToLower(segs[i])
			if seg != "" && !strings.HasPrefix(seg, ".") && !ignoreScopes[seg] {
				chosenScope = seg
			}
		}
		if chosenScope == "" && len(segs) > 1 && !strings.HasPrefix(segs[0], ".") {
			chosenScope = strings.ToLower(segs[0])
		}
		if chosenScope != "" {
			scopeCounts[chosenScope]++
		}
	}

	commitType := "chore"
	switch {
	case allDocs:
		commitType = "docs"
	case allTests:
		commitType = "test"
	case allStyle:
		commitType = "style"
	case allChore:
		commitType = "chore"
	case addedCount > 0 && modifiedCount == 0 && deletedCount == 0:
		commitType = "feat"
	case deletedCount > 0 && addedCount == 0 && modifiedCount == 0:
		commitType = "chore"
	case fixSignal >= 2 && addedCount == 0:
		commitType = "fix"
	case len(symbols) > 0 && addedLines > removedLines:
		commitType = "feat"
	case removedLines > 0 && addedLines > 0 && addedLines <= removedLines*2 && modifiedCount > 0:
		commitType = "refactor"
	default:
		commitType = "feat"
	}

	// Pick scope if >50% of files share one meaningful folder.
	scope := ""
	bestScopeCount := 0
	for scName, cnt := range scopeCounts {
		if cnt > bestScopeCount || (cnt == bestScopeCount && scName < scope) {
			bestScopeCount = cnt
			scope = scName
		}
	}
	if bestScopeCount*2 < len(items) {
		scope = ""
	}
	if len(scope) > 20 {
		scope = scope[:20]
	}

	// Build concise subject line.
	verb := "update"
	switch {
	case addedCount == len(items):
		verb = "add"
	case deletedCount == len(items):
		verb = "remove"
	case commitType == "fix":
		verb = "fix"
	case commitType == "refactor":
		verb = "refactor"
	case len(symbols) > 0 && commitType == "feat":
		verb = "add"
	}

	var target string
	if len(items) == 1 {
		fileBase := path.Base(items[0].path)
		if len(symbols) > 0 && verb == "add" {
			target = fmt.Sprintf("%s in %s", strings.Join(symbols[:min(2, len(symbols))], ", "), fileBase)
		} else {
			target = fileBase
		}
	} else if len(symbols) > 0 && len(symbols) <= 3 {
		target = strings.Join(symbols, ", ")
	} else {
		names := make([]string, 0, min(3, len(items)))
		for _, it := range items[:min(3, len(items))] {
			names = append(names, path.Base(it.path))
		}
		if len(items) > 3 {
			target = fmt.Sprintf("%s and %d more files", strings.Join(names[:2], ", "), len(items)-2)
		} else {
			target = strings.Join(names, ", ")
		}
	}

	header := commitType
	if scope != "" {
		header += "(" + scope + ")"
	}
	subject := fmt.Sprintf("%s: %s %s", header, verb, target)
	if len(subject) > 72 {
		subject = strings.TrimRight(subject[:69], " ,.-") + "..."
	}

	// Add a brief bulleted body when multiple files changed.
	msg := subject
	if len(items) > 1 {
		var bodyLines []string
		limit := min(6, len(items))
		for _, it := range items[:limit] {
			action := "Update"
			switch it.status {
			case "A", "U":
				action = "Add"
			case "D":
				action = "Remove"
			case "R":
				action = "Rename"
			}
			bodyLines = append(bodyLines, fmt.Sprintf("- %s %s", action, it.path))
		}
		if len(items) > limit {
			bodyLines = append(bodyLines, fmt.Sprintf("- ...and %d more files", len(items)-limit))
		}
		msg = subject + "\n\n" + strings.Join(bodyLines, "\n")
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"message": msg,
		"subject": subject,
		"staged":  useStaged,
		"files":   len(items),
		"type":    commitType,
		"scope":   scope,
	})
}

// ---- Dynamic Project Autocomplete Metadata ----

var (
	laravelRouteNameRe = regexp.MustCompile(`->name\(\s*['"]([a-zA-Z0-9_.:-]+)['"]\s*\)`)
	railsResourceRe    = regexp.MustCompile(`\bresources?\s+:([a-zA-Z0-9_]+)`)
	railsAsRouteRe     = regexp.MustCompile(`\bas:\s*[:'"]([a-zA-Z0-9_]+)['"]?`)
)

// handleFilesAutocomplete collects real project file paths, .env keys, and
// Laravel/Rails route names for dynamic Monaco IntelliSense.
// GET /api/v2/projects/{id}/files/autocomplete
func (s *Server) handleFilesAutocomplete(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	// 1. Collect up to 400 project file paths for relative import completion.
	var files []string
	walked := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if p != root && searchSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			rel := relTo(root, p)
			if rel == "storage/framework" || rel == "tmp/cache" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		walked++
		if walked > 6000 || len(files) >= 400 {
			return filepath.SkipAll
		}
		files = append(files, relTo(root, p))
		return nil
	})
	sort.Strings(files)

	// 2. Collect .env keys from .env and .env.example (keys only — never values!).
	envKeySet := map[string]bool{}
	for _, ef := range []string{".env", ".env.example", ".env.local"} {
		if data, err := os.ReadFile(filepath.Join(root, ef)); err == nil {
			for _, kv := range parseEnv(data) {
				if kv.Key != "" {
					envKeySet[kv.Key] = true
				}
			}
		}
	}
	envKeys := make([]string, 0, len(envKeySet))
	for k := range envKeySet {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	// 3. Discover Laravel named routes (routes/*.php) & Rails named routes (config/routes.rb).
	routeSet := map[string]bool{}
	if entries, err := os.ReadDir(filepath.Join(root, "routes")); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".php") {
				continue
			}
			if data, err := os.ReadFile(filepath.Join(root, "routes", e.Name())); err == nil {
				for _, m := range laravelRouteNameRe.FindAllSubmatch(data, 200) {
					routeSet[string(m[1])] = true
				}
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "config", "routes.rb")); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			line := sc.Text()
			for _, m := range railsResourceRe.FindAllStringSubmatch(line, -1) {
				name := m[1]
				routeSet[name+"_path"] = true
				routeSet[name+"_url"] = true
			}
			for _, m := range railsAsRouteRe.FindAllStringSubmatch(line, -1) {
				routeSet[m[1]+"_path"] = true
			}
		}
	}
	routes := make([]string, 0, len(routeSet))
	for rn := range routeSet {
		routes = append(routes, rn)
	}
	sort.Strings(routes)

	writeJSON(w, http.StatusOK, map[string]any{
		"files":    files,
		"env_keys": envKeys,
		"routes":   routes,
	})
}
