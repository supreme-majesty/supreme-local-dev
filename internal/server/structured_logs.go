package server

// Phase P5: Structured Framework Log Viewer.
// Parses Laravel / Symfony / Rails / JSON-lines application log files inside a
// project (e.g. storage/logs/laravel.log) into structured, collapsible entries
// with stack trace frames mapped to host paths for 1-click IDE jump.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxAppLogReadBytes = 512 << 10 // 512 KiB tail

type appLogFileInfo struct {
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

type logStackFrame struct {
	Index         int    `json:"index"`
	File          string `json:"file"`
	Line          int    `json:"line,omitempty"`
	Call          string `json:"call,omitempty"`
	WorkspaceFile string `json:"workspace_file,omitempty"`
	HostFile      string `json:"host_file,omitempty"`
}

type structuredLogEntry struct {
	ID            string          `json:"id"`
	Timestamp     string          `json:"timestamp,omitempty"`
	Channel       string          `json:"channel,omitempty"`
	Level         string          `json:"level"` // error | warning | info | debug
	Message       string          `json:"message"`
	Exception     string          `json:"exception,omitempty"`
	File          string          `json:"file,omitempty"`
	Line          int             `json:"line,omitempty"`
	WorkspaceFile string          `json:"workspace_file,omitempty"`
	HostFile      string          `json:"host_file,omitempty"`
	StackFrames   []logStackFrame `json:"stack_frames,omitempty"`
	Raw           string          `json:"raw,omitempty"`
}

var (
	// Laravel / Monolog: [2026-04-01 12:34:56] local.ERROR: Undefined variable $x {"exception":"..."}
	monologHeaderRe = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}[^\]]*)\]\s+([A-Za-z0-9_.-]+)\.([A-Za-z]+):\s*(.*)$`)
	// PHP stack frame: #0 /app/app/Http/Controllers/UserController.php(42): App\Models\User::find()
	phpFrameRe = regexp.MustCompile(`^#(\d+)\s+([^\(\s]+)\((\d+)\):\s*(.*)$`)
	// Inline exception file:line in Laravel logs: at /app/app/Foo.php:88
	inlineAtFileRe = regexp.MustCompile(`(?:in|at)\s+((?:/|[A-Za-z]:\\)[^\s:\)]+\.[a-zA-Z0-9]+):(\d+)`)
)

func (s *Server) registerStructuredLogs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/app-logs", s.handleGetAppLogs)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/app-logs", s.handleTruncateAppLog)
}

func discoverAppLogFiles(root string) []appLogFileInfo {
	dirs := []string{
		"storage/logs",
		"var/log",
		"logs",
		"log",
	}
	// Also scan one level of sub-folders (monorepos like backend/storage/logs).
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" || e.Name() == "vendor" {
				continue
			}
			for _, sub := range []string{"storage/logs", "var/log", "logs", "log"} {
				dirs = append(dirs, filepath.ToSlash(filepath.Join(e.Name(), sub)))
			}
		}
	}

	seen := map[string]bool{}
	out := []appLogFileInfo{}
	for _, relDir := range dirs {
		absDir, err := resolveInProject(root, relDir, true)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".log") {
				continue
			}
			relPath := relDir + "/" + name
			if seen[relPath] {
				continue
			}
			seen[relPath] = true
			fi, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, appLogFileInfo{
				Path:      relPath,
				Size:      fi.Size(),
				UpdatedAt: fi.ModTime().UTC(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func normalizeLogLevel(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "emergency", "alert", "critical", "error", "err", "fatal", "panic":
		return "error"
	case "warning", "warn", "notice":
		return "warning"
	case "debug", "trace":
		return "debug"
	default:
		return "info"
	}
}

func (s *Server) mapContainerFile(projectRoot, rawFile string) (workspaceFile, hostFile string) {
	f := strings.TrimSpace(rawFile)
	if f == "" {
		return "", ""
	}
	rel := ""
	if strings.HasPrefix(f, "/app/") {
		rel = strings.TrimPrefix(f, "/app/")
	} else if strings.HasPrefix(f, "/var/www/html/") {
		rel = strings.TrimPrefix(f, "/var/www/html/")
	} else if strings.HasPrefix(f, projectRoot) {
		rel = strings.TrimPrefix(strings.TrimPrefix(f, projectRoot), string(filepath.Separator))
	}
	if rel != "" {
		full := filepath.Join(projectRoot, filepath.FromSlash(rel))
		if !within(projectRoot, full) {
			return "", f
		}
		hp := full
		if s.opts.Env.InContainer() {
			if translated, err := s.opts.Env.HostPath(full); err == nil {
				hp = translated
			}
		}
		return full, hp
	}
	return "", f
}

func (s *Server) parseStructuredLogs(projectRoot, content string) []structuredLogEntry {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	entries := []structuredLogEntry{}

	var cur *structuredLogEntry
	var rawBuf []string
	flush := func() {
		if cur == nil {
			return
		}
		cur.Raw = strings.TrimSpace(strings.Join(rawBuf, "\n"))
		if cur.File == "" && len(cur.StackFrames) > 0 {
			cur.File = cur.StackFrames[0].File
			cur.Line = cur.StackFrames[0].Line
			cur.WorkspaceFile = cur.StackFrames[0].WorkspaceFile
			cur.HostFile = cur.StackFrames[0].HostFile
		}
		if cur.File == "" {
			if m := inlineAtFileRe.FindStringSubmatch(cur.Raw); len(m) == 3 {
				cur.File = m[1]
				cur.Line, _ = strconv.Atoi(m[2])
				cur.WorkspaceFile, cur.HostFile = s.mapContainerFile(projectRoot, m[1])
			}
		}
		entries = append(entries, *cur)
		cur = nil
		rawBuf = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if cur != nil {
				rawBuf = append(rawBuf, "")
			}
			continue
		}

		// 1. JSON-line log entry.
		if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil {
				msg := firstStringField(obj, "message", "msg", "error")
				lvl := firstStringField(obj, "level", "level_name", "severity")
				ts := firstStringField(obj, "timestamp", "time", "datetime", "@timestamp")
				if msg != "" || lvl != "" {
					flush()
					e := structuredLogEntry{
						ID:        strconv.Itoa(len(entries) + 1),
						Timestamp: ts,
						Channel:   firstStringField(obj, "channel", "logger", "name"),
						Level:     normalizeLogLevel(lvl),
						Message:   msg,
						Raw:       trimmed,
					}
					if e.Message == "" {
						e.Message = trimmed
					}
					entries = append(entries, e)
					continue
				}
			}
		}

		// 2. Monolog / Laravel header line.
		if m := monologHeaderRe.FindStringSubmatch(line); len(m) == 5 {
			flush()
			msg := strings.TrimSpace(m[4])
			exc := ""
			if idx := strings.Index(msg, `{"exception":`); idx >= 0 {
				exc = strings.TrimSpace(msg[idx:])
				msg = strings.TrimSpace(msg[:idx])
			}
			cur = &structuredLogEntry{
				ID:        strconv.Itoa(len(entries) + 1),
				Timestamp: m[1],
				Channel:   m[2],
				Level:     normalizeLogLevel(m[3]),
				Message:   msg,
				Exception: exc,
			}
			rawBuf = []string{line}
			continue
		}

		// 3. Continuation / stack trace line of current entry.
		if cur != nil {
			rawBuf = append(rawBuf, line)
			if fm := phpFrameRe.FindStringSubmatch(trimmed); len(fm) == 5 {
				idx, _ := strconv.Atoi(fm[1])
				ln, _ := strconv.Atoi(fm[3])
				wsFile, hostFile := s.mapContainerFile(projectRoot, fm[2])
				cur.StackFrames = append(cur.StackFrames, logStackFrame{
					Index:         idx,
					File:          fm[2],
					Line:          ln,
					Call:          strings.TrimSpace(fm[4]),
					WorkspaceFile: wsFile,
					HostFile:      hostFile,
				})
			}
			continue
		}

		// 4. Standalone generic line.
		lvl := "info"
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "error") || strings.Contains(lower, "exception") || strings.Contains(lower, "fatal") {
			lvl = "error"
		} else if strings.Contains(lower, "warn") {
			lvl = "warning"
		}
		entries = append(entries, structuredLogEntry{
			ID:      strconv.Itoa(len(entries) + 1),
			Level:   lvl,
			Message: trimmed,
			Raw:     trimmed,
		})
	}
	flush()

	// Return newest first.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func readFileTail(path string, maxBytes int64) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	truncated := false
	if fi.Size() > maxBytes {
		if _, err := f.Seek(fi.Size()-maxBytes, io.SeekStart); err != nil {
			return "", false, err
		}
		truncated = true
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", false, err
	}
	text := string(raw)
	if truncated {
		// Drop partial first line after seeking.
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	return text, truncated, nil
}

func (s *Server) handleGetAppLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	files := discoverAppLogFiles(p.Root)
	selected := strings.TrimSpace(r.URL.Query().Get("file"))
	if selected == "" && len(files) > 0 {
		selected = files[0].Path
	}
	if selected == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"files":         files,
			"selected_file": "",
			"entries":       []structuredLogEntry{},
			"counts":        map[string]int{"error": 0, "warning": 0, "info": 0, "debug": 0},
		})
		return
	}

	allowed := false
	for _, f := range files {
		if f.Path == selected {
			allowed = true
			break
		}
	}
	if !allowed {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("log file %q not found in project log directories", selected))
		return
	}

	absPath, err := resolveInProject(p.Root, selected, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	text, truncated, err := readFileTail(absPath, maxAppLogReadBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	allEntries := s.parseStructuredLogs(p.Root, text)
	counts := map[string]int{"error": 0, "warning": 0, "info": 0, "debug": 0}
	for _, e := range allEntries {
		counts[e.Level]++
	}

	levelFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("level")))
	limit := 150
	if lq := r.URL.Query().Get("limit"); lq != "" {
		if n, err := strconv.Atoi(lq); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	filtered := make([]structuredLogEntry, 0, len(allEntries))
	for _, e := range allEntries {
		if levelFilter != "" && levelFilter != "all" && e.Level != levelFilter {
			continue
		}
		filtered = append(filtered, e)
		if len(filtered) >= limit {
			break
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"files":         files,
		"selected_file": selected,
		"truncated":     truncated,
		"counts":        counts,
		"entries":       filtered,
	})
}

func (s *Server) handleTruncateAppLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	selected := strings.TrimSpace(r.URL.Query().Get("file"))
	if selected == "" {
		writeError(w, http.StatusBadRequest, "file query parameter is required")
		return
	}
	files := discoverAppLogFiles(p.Root)
	allowed := false
	for _, f := range files {
		if f.Path == selected {
			allowed = true
			break
		}
	}
	if !allowed {
		writeError(w, http.StatusBadRequest, "log file not found in project log directories")
		return
	}
	absPath, err := resolveInProject(p.Root, selected, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.writeProjectFile(r.Context(), p.Root, absPath, []byte{}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"truncated": true, "file": selected})
}

