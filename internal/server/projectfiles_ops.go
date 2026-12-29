package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxUploadFileSize  = 25 << 20 // 25 MiB per uploaded file
	maxUploadRequest   = 32 << 20 // 32 MiB multipart request cap
	maxRawPreviewSize  = 50 << 20 // 50 MiB raw/download streaming cap
	maxSearchFileSize  = 1 << 20  // 1 MiB per file when searching file contents
	maxNameSearchHits  = 120
	maxContentHits     = 200
	maxContentHitFiles = 50
	maxSearchWalkFiles = 25000
)

var searchSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	".next":        true,
	".nuxt":        true,
	"dist":         true,
	"build":        true,
	"coverage":     true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".cache":       true,
	".idea":        true,
	".vscode":      true,
}

func isGitProtectedPath(rel string) bool {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
	if rel == "" {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

// resolveLeafInProject validates an existing entry (including symlinks) inside
// root WITHOUT dereferencing the leaf itself, so delete/rename/discard operate
// on a symlink rather than destroying or moving its target directory.
func resolveLeafInProject(root, rel string) (string, error) {
	clean := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/")
	if clean == "" || clean == "." || strings.ContainsRune(clean, 0) {
		return "", errOutsideProject
	}
	candidate := filepath.Join(root, filepath.FromSlash(clean))
	if !within(root, candidate) || candidate == root {
		return "", errOutsideProject
	}
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(candidate))
	if err != nil {
		return "", err
	}
	if !within(root, parentReal) {
		return "", errOutsideProject
	}
	leaf := filepath.Join(parentReal, filepath.Base(candidate))
	if !within(root, leaf) || leaf == root {
		return "", errOutsideProject
	}
	if _, err := os.Lstat(leaf); err != nil {
		return "", err
	}
	return leaf, nil
}

// resolveNewPathInProject validates a target path whose intermediate parent
// folders may not exist yet (e.g. for mkdir or moving into a new folder).
// It walks up to the deepest existing ancestor, verifies that ancestor (with
// symlinks resolved) is strictly inside root, and appends the remaining clean
// relative segments.
func resolveNewPathInProject(root, rel string) (string, error) {
	clean := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/")
	if clean == "" || clean == "." || strings.ContainsRune(clean, 0) {
		return "", errOutsideProject
	}
	candidate := filepath.Join(root, filepath.FromSlash(clean))
	if !within(root, candidate) {
		return "", errOutsideProject
	}

	// Walk up until we find an existing ancestor so symlinks cannot escape root.
	cur := candidate
	var tail []string
	for {
		realCur, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if !within(root, realCur) {
				return "", errOutsideProject
			}
			for i := len(tail) - 1; i >= 0; i-- {
				realCur = filepath.Join(realCur, tail[i])
			}
			if !within(root, realCur) {
				return "", errOutsideProject
			}
			return realCur, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if cur == root {
			return "", errOutsideProject
		}
		tail = append(tail, filepath.Base(cur))
		next := filepath.Dir(cur)
		if next == cur {
			return "", errOutsideProject
		}
		cur = next
	}
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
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
	if strings.TrimSpace(body.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	target, err := resolveNewPathInProject(root, body.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rel := relTo(root, target)
	if rel == "" || isGitProtectedPath(rel) {
		writeError(w, http.StatusForbidden, "cannot create folders inside .git")
		return
	}
	if info, err := os.Stat(target); err == nil {
		if info.IsDir() {
			writeError(w, http.StatusConflict, "folder already exists")
			return
		}
		writeError(w, http.StatusConflict, "a file already exists at that path")
		return
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Match owner on newly created directories.
	for p := target; p != root && within(root, p); p = filepath.Dir(p) {
		chownLike(root, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": rel})
}

func (s *Server) handleRenameFile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeBody(r, 16384, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.From) == "" || strings.TrimSpace(body.To) == "" {
		writeError(w, http.StatusBadRequest, "from and to paths are required")
		return
	}
	src, err := resolveLeafInProject(root, body.From)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dst, err := resolveNewPathInProject(root, body.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fromRel := relTo(root, src)
	toRel := relTo(root, dst)
	if fromRel == "" || toRel == "" || isGitProtectedPath(fromRel) || isGitProtectedPath(toRel) {
		writeError(w, http.StatusForbidden, "cannot rename project root or .git entries")
		return
	}
	if fromRel == toRel {
		writeJSON(w, http.StatusOK, map[string]any{"from": fromRel, "to": toRel})
		return
	}
	if strings.HasPrefix(toRel, fromRel+"/") {
		writeError(w, http.StatusBadRequest, "cannot move a folder into itself")
		return
	}
	if _, err := os.Stat(dst); err == nil {
		writeError(w, http.StatusConflict, "a file or folder already exists at the destination")
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(src, dst); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fromRel == ".sld/config.yaml" || toRel == ".sld/config.yaml" {
		_, _ = s.scan(true)
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": fromRel, "to": toRel})
}

func (s *Server) handleDuplicateFile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Path string `json:"path"`
		To   string `json:"to,omitempty"`
	}
	if err := decodeBody(r, 16384, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	src, err := resolveInProject(root, body.Path, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	srcRel := relTo(root, src)
	if srcRel == "" || isGitProtectedPath(srcRel) {
		writeError(w, http.StatusForbidden, "cannot duplicate project root or .git entries")
		return
	}
	info, err := os.Stat(src)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "duplicating folders is not supported; duplicate individual files")
		return
	}
	if info.Size() > maxUploadFileSize {
		writeError(w, http.StatusRequestEntityTooLarge, "file is too large to duplicate")
		return
	}

	var dst string
	if strings.TrimSpace(body.To) != "" {
		dst, err = resolveNewPathInProject(root, body.To)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, err := os.Stat(dst); err == nil {
			writeError(w, http.StatusConflict, "destination already exists")
			return
		}
	} else {
		dir := filepath.Dir(src)
		base := filepath.Base(src)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		if stem == "" {
			// Dotfiles like .env -> .env.copy
			stem = base
			ext = ""
		}
		for i := 1; i <= 99; i++ {
			suffix := " copy"
			if i > 1 {
				suffix = fmt.Sprintf(" copy %d", i)
			}
			cand := filepath.Join(dir, stem+suffix+ext)
			if _, statErr := os.Stat(cand); errors.Is(statErr, fs.ErrNotExist) {
				dst = cand
				break
			}
		}
		if dst == "" {
			writeError(w, http.StatusConflict, "could not find an available duplicate filename")
			return
		}
	}
	dstRel := relTo(root, dst)
	if isGitProtectedPath(dstRel) {
		writeError(w, http.StatusForbidden, "cannot write inside .git")
		return
	}
	data, err := os.ReadFile(src)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.writeProjectFile(r.Context(), root, dst, data); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": dstRel})
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	relParam := strings.TrimSpace(r.URL.Query().Get("path"))
	if relParam == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	target, err := resolveLeafInProject(root, relParam)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rel := relTo(root, target)
	if rel == "" || isGitProtectedPath(rel) {
		writeError(w, http.StatusForbidden, "cannot delete project root or .git entries")
		return
	}
	if err := os.RemoveAll(target); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rel == ".sld/config.yaml" || rel == ".sld" {
		_, _ = s.scan(true)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": rel})
}

func (s *Server) handleRawFile(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	relParam := strings.TrimSpace(r.URL.Query().Get("path"))
	if relParam == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	target, err := resolveInProject(root, relParam, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "path is a folder")
		return
	}
	if info.Size() > maxRawPreviewSize {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds raw limit (%d bytes)", maxRawPreviewSize))
		return
	}

	f, err := os.Open(target)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()

	ext := strings.ToLower(filepath.Ext(target))
	ctype := mime.TypeByExtension(ext)
	if ctype == "" {
		var head [512]byte
		n, _ := f.Read(head[:])
		_, _ = f.Seek(0, io.SeekStart)
		ctype = http.DetectContentType(head[:n])
	}
	// Never let uploaded/project HTML or SVG run scripts in the dashboard origin.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))

	if r.URL.Query().Get("download") == "1" {
		name := filepath.Base(target)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("Content-Type", ctype)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (s *Server) handleUploadFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadRequest)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	dirParam := strings.TrimSpace(r.FormValue("dir"))
	targetDir, err := resolveInProject(root, dirParam, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dirRel := relTo(root, targetDir)
	if isGitProtectedPath(dirRel) {
		writeError(w, http.StatusForbidden, "cannot upload files into .git")
		return
	}
	if info, err := os.Stat(targetDir); err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "destination is not a folder")
		return
	}

	headers := r.MultipartForm.File["file"]
	if len(headers) == 0 {
		headers = r.MultipartForm.File["files"]
	}
	if len(headers) == 0 {
		writeError(w, http.StatusBadRequest, "no files provided")
		return
	}

	uploaded := make([]string, 0, len(headers))
	for _, fh := range headers {
		if fh.Size > maxUploadFileSize {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("%s exceeds %d MiB limit", fh.Filename, maxUploadFileSize>>20))
			return
		}
		name := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		name = strings.TrimSpace(name)
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
			writeError(w, http.StatusBadRequest, "invalid filename: "+fh.Filename)
			return
		}
		destRel := name
		if dirRel != "" {
			destRel = dirRel + "/" + name
		}
		dest, err := resolveInProject(root, destRel, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if isGitProtectedPath(relTo(root, dest)) {
			writeError(w, http.StatusForbidden, "cannot upload into .git")
			return
		}
		src, err := fh.Open()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		data, readErr := io.ReadAll(io.LimitReader(src, maxUploadFileSize+1))
		_ = src.Close()
		if readErr != nil {
			writeError(w, http.StatusInternalServerError, readErr.Error())
			return
		}
		if int64(len(data)) > maxUploadFileSize {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("%s exceeds %d MiB limit", name, maxUploadFileSize>>20))
			return
		}
		if err := s.writeProjectFile(r.Context(), root, dest, data); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		uploaded = append(uploaded, relTo(root, dest))
	}

	writeJSON(w, http.StatusOK, map[string]any{"uploaded": uploaded})
}

type fileNameMatch struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	score int
}

type fileContentMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Text   string `json:"text"`
}

func (s *Server) handleSearchFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "name"
	}
	caseSensitive := r.URL.Query().Get("case") == "1" || r.URL.Query().Get("case") == "true"
	useRegex := r.URL.Query().Get("regex") == "1" || r.URL.Query().Get("regex") == "true"
	wholeWord := r.URL.Query().Get("whole_word") == "1" || r.URL.Query().Get("whole_word") == "true"
	includes := parseGlobList(r.URL.Query().Get("include"))
	excludes := parseGlobList(r.URL.Query().Get("exclude"))

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if mode == "content" {
		if len(q) < 1 {
			writeJSON(w, http.StatusOK, map[string]any{
				"mode": "content", "query": q, "matches": []fileContentMatch{}, "truncated": false,
			})
			return
		}
		matcher, err := buildSearchMatcher(q, caseSensitive, useRegex, wholeWord)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid search pattern: "+err.Error())
			return
		}
		var matches []fileContentMatch
		matchedFiles := map[string]bool{}
		truncated := false
		walked := 0

		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if ctx.Err() != nil {
				truncated = true
				return filepath.SkipAll
			}
			if d.IsDir() {
				name := d.Name()
				if path != root && searchSkipDirs[name] {
					return filepath.SkipDir
				}
				rel := relTo(root, path)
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
				truncated = true
				return filepath.SkipAll
			}
			rel := relTo(root, path)
			if !filePassesGlobs(rel, includes, excludes) {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() == 0 || info.Size() > maxSearchFileSize {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			// Skip binary files (NUL byte in first 8 KiB).
			probe := data
			if len(probe) > 8192 {
				probe = probe[:8192]
			}
			if bytes.IndexByte(probe, 0) >= 0 {
				return nil
			}
			scanner := bufio.NewScanner(bytes.NewReader(data))
			scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
			lineNum := 0
			for scanner.Scan() {
				lineNum++
				line := scanner.Text()
				loc := matcher.FindStringIndex(line)
				if loc == nil {
					continue
				}
				idx := loc[0]
				if !matchedFiles[rel] && len(matchedFiles) >= maxContentHitFiles {
					truncated = true
					return filepath.SkipAll
				}
				matchedFiles[rel] = true
				snippet := strings.TrimRight(line, "\r\n")
				if len(snippet) > 220 {
					start := idx - 60
					if start < 0 {
						start = 0
					}
					end := start + 220
					if end > len(snippet) {
						end = len(snippet)
					}
					snippet = snippet[start:end]
				}
				matches = append(matches, fileContentMatch{
					Path:   rel,
					Line:   lineNum,
					Column: idx + 1,
					Text:   snippet,
				})
				if len(matches) >= maxContentHits {
					truncated = true
					return filepath.SkipAll
				}
			}
			return nil
		})
		if matches == nil {
			matches = []fileContentMatch{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":      "content",
			"query":     q,
			"matches":   matches,
			"truncated": truncated,
		})
		return
	}

	// Default mode=name: Quick Open / filename fuzzy & substring search.
	qLow := strings.ToLower(q)
	terms := strings.Fields(qLow)
	var hits []fileNameMatch
	walked := 0
	truncated := false

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			truncated = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && searchSkipDirs[name] {
				return filepath.SkipDir
			}
			rel := relTo(root, path)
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
			truncated = true
			return filepath.SkipAll
		}
		rel := relTo(root, path)
		name := d.Name()
		relLow := strings.ToLower(rel)
		nameLow := strings.ToLower(name)
		score := 0
		if len(terms) > 0 {
			for _, t := range terms {
				if !strings.Contains(relLow, t) {
					return nil
				}
			}
			if nameLow == qLow {
				score += 200
			} else if strings.HasPrefix(nameLow, qLow) {
				score += 120
			} else if strings.Contains(nameLow, qLow) {
				score += 80
			} else {
				score += 30
			}
		}
		// Prefer shallower files on ties.
		depth := strings.Count(rel, "/")
		score -= depth * 3

		var size int64
		if info, err := d.Info(); err == nil {
			size = info.Size()
		}
		hits = append(hits, fileNameMatch{
			Path:  rel,
			Name:  name,
			Size:  size,
			score: score,
		})
		return nil
	})

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return strings.ToLower(hits[i].Path) < strings.ToLower(hits[j].Path)
	})
	if len(hits) > maxNameSearchHits {
		hits = hits[:maxNameSearchHits]
		truncated = true
	}
	if hits == nil {
		hits = []fileNameMatch{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      "name",
		"query":     q,
		"files":     hits,
		"truncated": truncated,
	})
}

func (s *Server) handleFilesGitStatus(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"is_git":   false,
			"branch":   "",
			"files":    map[string]string{},
			"staged":   map[string]string{},
			"unstaged": map[string]string{},
		})
		return
	}
	branch, _ := readGitBranch(root)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "safe.directory=*", "-C", root, "status", "--porcelain=v1", "-b", "-uall", "-z")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"is_git":     true,
			"branch":     branch,
			"upstream":   "",
			"ahead":      0,
			"behind":     0,
			"has_remote": false,
			"files":      map[string]string{},
			"staged":     map[string]string{},
			"unstaged":   map[string]string{},
		})
		return
	}

	files := map[string]string{}
	staged := map[string]string{}
	unstaged := map[string]string{}
	upstream := ""
	ahead, behind := 0, 0
	parts := bytes.Split(out, []byte{0})
	for i := 0; i < len(parts); i++ {
		entry := string(parts[i])
		if strings.HasPrefix(entry, "## ") {
			var parsedBranch string
			parsedBranch, upstream, ahead, behind = parseGitBranchHeader(entry)
			if parsedBranch != "" {
				branch = parsedBranch
			}
			continue
		}
		if len(entry) < 4 {
			continue
		}
		xy := entry[:2]
		p := filepath.ToSlash(entry[3:])
		// For renames/copies in -z mode, the next NUL record is the original path.
		if xy[0] == 'R' || xy[0] == 'C' {
			i++
		}
		if xy == "??" {
			files[p] = "U"
			unstaged[p] = "U"
			continue
		}
		x, y := xy[0], xy[1]
		if x != ' ' && x != '?' {
			staged[p] = string(x)
		}
		if y != ' ' && y != '?' {
			unstaged[p] = string(y)
		}
		status := "M"
		switch {
		case x == 'A' || y == 'A':
			status = "A"
		case x == 'D' || y == 'D':
			status = "D"
		case x == 'R' || y == 'R':
			status = "R"
		default:
			status = "M"
		}
		files[p] = status
	}
	hasRemote := upstream != ""
	if !hasRemote {
		if cfg, err := os.ReadFile(filepath.Join(root, ".git", "config")); err == nil && bytes.Contains(cfg, []byte("[remote ")) {
			hasRemote = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_git":     true,
		"branch":     branch,
		"upstream":   upstream,
		"ahead":      ahead,
		"behind":     behind,
		"has_remote": hasRemote,
		"files":      files,
		"staged":     staged,
		"unstaged":   unstaged,
	})
}

func (s *Server) handleFileDiff(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	relParam := strings.TrimSpace(r.URL.Query().Get("path"))
	if relParam == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	target, err := resolveInProject(root, relParam, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rel := relTo(root, target)
	if isGitProtectedPath(rel) {
		writeError(w, http.StatusForbidden, "cannot diff .git files")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "safe.directory=*", "-C", root, "show", "HEAD:"+rel)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		// Untracked or newly added file (not in HEAD yet)
		writeJSON(w, http.StatusOK, map[string]any{
			"path":     rel,
			"original": "",
			"is_new":   true,
		})
		return
	}
	if len(out) > maxEditableFile || bytes.IndexByte(out, 0) >= 0 {
		writeError(w, http.StatusUnsupportedMediaType, "binary or oversized file cannot be diffed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     rel,
		"original": string(out),
		"is_new":   false,
	})
}
