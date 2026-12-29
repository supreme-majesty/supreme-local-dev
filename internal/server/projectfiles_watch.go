package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	maxWatchDirs       = 64
	maxWatchFiles      = 32
	defaultWatchPollMs = 1200
	minWatchPollMs     = 200
	maxWatchPollMs     = 5000
)

type watchEntrySig struct {
	isDir   bool
	size    int64
	modNano int64
}

type watchFileSig struct {
	exists  bool
	isDir   bool
	size    int64
	modNano int64
	modTime time.Time
}

type watchSnapshot struct {
	dirs   map[string]map[string]watchEntrySig
	files  map[string]watchFileSig
	gitSig string
}

type fileWatchDelta struct {
	Dirs         []string          `json:"dirs,omitempty"`
	ChangedFiles []string          `json:"changed_files,omitempty"`
	DeletedFiles []string          `json:"deleted_files,omitempty"`
	FileModTimes map[string]string `json:"file_mod_times,omitempty"`
	GitChanged   bool              `json:"git_changed,omitempty"`
}

func (d fileWatchDelta) empty() bool {
	return len(d.Dirs) == 0 && len(d.ChangedFiles) == 0 && len(d.DeletedFiles) == 0 && !d.GitChanged
}

func captureWatchSnapshot(root string, dirs, files []string) watchSnapshot {
	snap := watchSnapshot{
		dirs:  make(map[string]map[string]watchEntrySig, len(dirs)),
		files: make(map[string]watchFileSig, len(files)),
	}

	for _, relDir := range dirs {
		absDir, err := resolveInProject(root, relDir, true)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		m := make(map[string]watchEntrySig, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue
			}
			m[e.Name()] = watchEntrySig{
				isDir:   e.IsDir(),
				size:    info.Size(),
				modNano: info.ModTime().UnixNano(),
			}
		}
		snap.dirs[relDir] = m
	}

	for _, relFile := range files {
		absFile, err := resolveInProject(root, relFile, true)
		if err != nil {
			snap.files[relFile] = watchFileSig{exists: false}
			continue
		}
		info, err := os.Stat(absFile)
		if err != nil {
			snap.files[relFile] = watchFileSig{exists: false}
			continue
		}
		snap.files[relFile] = watchFileSig{
			exists:  true,
			isDir:   info.IsDir(),
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
			modTime: info.ModTime(),
		}
	}

	// Lightweight Git fingerprint: stat .git/HEAD and .git/index (no subprocess).
	var gitParts []string
	for _, gf := range []string{".git/HEAD", ".git/index"} {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(gf))); err == nil {
			gitParts = append(gitParts, fmt.Sprintf("%s:%d:%d", gf, info.Size(), info.ModTime().UnixNano()))
		}
	}
	snap.gitSig = strings.Join(gitParts, "|")
	return snap
}

func diffWatchSnapshots(prev, curr watchSnapshot) fileWatchDelta {
	var delta fileWatchDelta

	dirSet := map[string]bool{}
	for d, currEntries := range curr.dirs {
		prevEntries, existed := prev.dirs[d]
		if !existed || !dirMapsEqual(prevEntries, currEntries) {
			dirSet[d] = true
		}
	}
	for d := range prev.dirs {
		if _, exists := curr.dirs[d]; !exists {
			dirSet[d] = true
		}
	}
	if len(dirSet) > 0 {
		delta.Dirs = make([]string, 0, len(dirSet))
		for d := range dirSet {
			delta.Dirs = append(delta.Dirs, d)
		}
		sort.Strings(delta.Dirs)
	}

	for f, currSig := range curr.files {
		prevSig := prev.files[f]
		if prevSig.exists && !currSig.exists {
			delta.DeletedFiles = append(delta.DeletedFiles, f)
		} else if currSig.exists && (!prevSig.exists || prevSig.size != currSig.size || prevSig.modNano != currSig.modNano || prevSig.isDir != currSig.isDir) {
			delta.ChangedFiles = append(delta.ChangedFiles, f)
			if delta.FileModTimes == nil {
				delta.FileModTimes = map[string]string{}
			}
			delta.FileModTimes[f] = currSig.modTime.UTC().Format(time.RFC3339Nano)
		}
	}
	sort.Strings(delta.ChangedFiles)
	sort.Strings(delta.DeletedFiles)

	if prev.gitSig != curr.gitSig || len(delta.Dirs) > 0 || len(delta.ChangedFiles) > 0 || len(delta.DeletedFiles) > 0 {
		if curr.gitSig != "" || prev.gitSig != "" {
			delta.GitChanged = true
		}
	}
	return delta
}

func dirMapsEqual(a, b map[string]watchEntrySig) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}

// handleWatchFiles streams real-time Server-Sent Events whenever files or
// folders inside the project change on disk (whether edited in a host IDE on
// Windows/macOS/Linux, generated via CLI, or modified in a container shell).
//
// Combines fsnotify (sub-150ms native notifications) with a lightweight
// stat/readdir delta scan (~1.2s) so Windows Docker Desktop bind mounts — where
// Linux inotify often misses host-side writes — stay seamlessly in sync.
//
// GET /api/v2/projects/{id}/files/watch?dir=&dir=app&file=app/User.php
func (s *Server) handleWatchFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	// Parse & strictly validate watched dirs (always include project root "").
	dirSeen := map[string]bool{"": true}
	dirs := []string{""}
	for _, raw := range r.URL.Query()["dir"] {
		if len(dirs) >= maxWatchDirs {
			break
		}
		abs, err := resolveInProject(root, raw, true)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			continue
		}
		rel := relTo(root, abs)
		if !dirSeen[rel] {
			dirSeen[rel] = true
			dirs = append(dirs, rel)
		}
	}

	// Parse & validate watched open files (may not exist yet or may get deleted).
	fileSeen := map[string]bool{}
	var files []string
	for _, raw := range r.URL.Query()["file"] {
		if len(files) >= maxWatchFiles {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := resolveInProject(root, trimmed, false)
		if err != nil {
			continue
		}
		rel := relTo(root, abs)
		if rel != "" && !isGitProtectedPath(rel) && !fileSeen[rel] {
			fileSeen[rel] = true
			files = append(files, rel)
		}
	}

	pollMs := defaultWatchPollMs
	if rawMs := strings.TrimSpace(r.URL.Query().Get("interval_ms")); rawMs != "" {
		if parsed, err := strconv.Atoi(rawMs); err == nil {
			if parsed < minWatchPollMs {
				parsed = minWatchPollMs
			} else if parsed > maxWatchPollMs {
				parsed = maxWatchPollMs
			}
			pollMs = parsed
		}
	}

	// Clear write deadline so long-lived SSE connections stay open.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Best-effort fsnotify watcher for instant native notifications; falls back
	// transparently to the lightweight delta ticker if unavailable or silent.
	var watcher *fsnotify.Watcher
	var fsEvents <-chan fsnotify.Event
	var fsErrors <-chan error
	if wch, err := fsnotify.NewWatcher(); err == nil {
		watcher = wch
		defer watcher.Close()
		for _, relDir := range dirs {
			if abs, err := resolveInProject(root, relDir, true); err == nil {
				_ = watcher.Add(abs)
			}
		}
		if gitDir := filepath.Join(root, ".git"); func() bool {
			info, err := os.Stat(gitDir)
			return err == nil && info.IsDir()
		}() {
			_ = watcher.Add(gitDir)
		}
		fsEvents = watcher.Events
		fsErrors = watcher.Errors
	}

	prev := captureWatchSnapshot(root, dirs, files)

	readyPayload, _ := json.Marshal(map[string]any{
		"watching_dirs":  len(dirs),
		"watching_files": len(files),
	})
	if _, err := fmt.Fprintf(w, "event: ready\ndata: %s\n\n", readyPayload); err != nil {
		return
	}
	flusher.Flush()

	pollTicker := time.NewTicker(time.Duration(pollMs) * time.Millisecond)
	defer pollTicker.Stop()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	flushDelta := func() bool {
		curr := captureWatchSnapshot(root, dirs, files)
		delta := diffWatchSnapshots(prev, curr)
		prev = curr
		if delta.empty() {
			return true
		}
		payload, err := json.Marshal(delta)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: change\ndata: %s\n\n", payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return

		case _, ok := <-fsEvents:
			if !ok {
				fsEvents = nil
				continue
			}
			// Coalesce bursty editor writes (temp file + atomic rename) into one push.
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(120 * time.Millisecond)
				debounceCh = debounceTimer.C
			} else {
				debounceTimer.Reset(120 * time.Millisecond)
			}

		case _, ok := <-fsErrors:
			if !ok {
				fsErrors = nil
				continue
			}
			if !flushDelta() {
				return
			}

		case <-debounceCh:
			debounceTimer = nil
			debounceCh = nil
			if !flushDelta() {
				return
			}

		case <-pollTicker.C:
			if !flushDelta() {
				return
			}

		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
