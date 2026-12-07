package server

// Phase P5: Interactive Tinker / REPL Scratchpad.
// Executes ad-hoc code snippets inside a project's running app container
// (Laravel Tinker, PHP, Node.js, Python) with bounded timeout and saves
// reusable scratchpad snippets in <dataDir>/repl-snippets.json.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

const (
	replSnippetsFileName = "repl-snippets.json"
	maxReplOutputBytes   = 256 << 10 // 256 KiB cap per stream
)

type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			l.buf.Write(p)
		} else {
			l.buf.Write(p[:rem])
			l.truncated = true
		}
	} else if len(p) > 0 {
		l.truncated = true
	}
	return len(p), nil
}

type ReplSnippet struct {
	ID        string    `json:"id"`
	Project   string    `json:"project"`
	Name      string    `json:"name"`
	Mode      string    `json:"mode"` // tinker | php | node | python
	Code      string    `json:"code"`
	UpdatedAt time.Time `json:"updated_at"`
}

type replSnippetStore struct {
	mu    sync.Mutex
	path  string
	items map[string]ReplSnippet
}

func (s *Server) ensureReplSnippets() *replSnippetStore {
	s.replSnippetsOnce.Do(func() {
		p := filepath.Join(s.opts.Env.DataDir(), replSnippetsFileName)
		st := &replSnippetStore{path: p, items: map[string]ReplSnippet{}}
		if raw, err := os.ReadFile(p); err == nil {
			var list []ReplSnippet
			if json.Unmarshal(raw, &list) == nil {
				for _, sn := range list {
					if sn.ID != "" {
						st.items[sn.ID] = sn
					}
				}
			}
		}
		s.replSnippets = st
	})
	return s.replSnippets
}

func (st *replSnippetStore) saveLocked() error {
	list := make([]ReplSnippet, 0, len(st.items))
	for _, sn := range st.items {
		list = append(list, sn)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
		return err
	}
	return writeJSONFileAtomic(st.path, raw)
}

func (s *Server) registerRepl(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/projects/{id}/repl/eval", s.handleReplEval)
	mux.HandleFunc("GET /api/v2/projects/{id}/repl/snippets", s.handleListReplSnippets)
	mux.HandleFunc("POST /api/v2/projects/{id}/repl/snippets", s.handleSaveReplSnippet)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/repl/snippets/{sid}", s.handleDeleteReplSnippet)
}

func replCommandForMode(mode, code string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "tinker":
		return []string{"php", "artisan", "tinker", "--execute", code}, nil
	case "php":
		return []string{"php", "-r", code}, nil
	case "node", "js":
		return []string{"node", "-e", code}, nil
	case "python", "py":
		return []string{"python3", "-c", code}, nil
	default:
		return nil, fmt.Errorf("unsupported REPL mode %q (use tinker, php, node, python)", mode)
	}
}

func (s *Server) handleReplEval(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var body struct {
		App  string `json:"app"`
		Mode string `json:"mode"`
		Code string `json:"code"`
	}
	if err := decodeBody(r, 128<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Code = strings.TrimSpace(body.Code)
	if body.Code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	if body.Mode == "" {
		body.Mode = "tinker"
	}
	cmd, err := replCommandForMode(body.Mode, body.Code)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	executor, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "docker engine cannot execute commands")
		return
	}
	identity, err := s.opts.Env.ProjectIdentity(p.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	containers, err := s.opts.Engine.ListProjectContainers(r.Context(), identity.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Pick best matching running container.
	var target *reconcile.ActualContainer
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		if body.App != "" && c.Labels[docker.LabelApp] == body.App && c.Service != docker.ServiceNginx {
			target = c
			break
		}
		if body.App == "" && (c.Service == docker.ServicePHP || c.Service == "app" || c.Service == "web") {
			target = c
			if c.Service == docker.ServicePHP && (body.Mode == "tinker" || body.Mode == "php") {
				break
			}
		}
	}
	if target == nil {
		for _, c := range containers {
			if c.State == "running" && c.Service != docker.ServiceNginx && dbEngine(c.Image) == "" {
				target = c
				break
			}
		}
	}
	if target == nil {
		writeError(w, http.StatusBadRequest, "no running app container found; start the project first")
		return
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	stdout := &limitedBuffer{max: maxReplOutputBytes}
	stderr := &limitedBuffer{max: maxReplOutputBytes}
	opts := docker.ExecOptions{
		Cmd:    cmd,
		Stdout: stdout,
		Stderr: stderr,
	}
	if runsAsOwner(target) {
		opts.User = projectOwner(p.Root)
		opts.Env = []string{
			"HOME=/tmp",
			"XDG_CONFIG_HOME=/tmp/.config",
			"PSYSH_CONFIG=/tmp/.psysh",
		}
	}
	code, execErr := executor.Exec(ctx, target.Name, opts)
	if execErr != nil {
		writeError(w, http.StatusInternalServerError, execErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"container":   target.Name,
		"mode":        body.Mode,
		"exit_code":   code,
		"stdout":      stdout.buf.String(),
		"stderr":      stderr.buf.String(),
		"truncated":   stdout.truncated || stderr.truncated,
		"duration_ms": time.Since(start).Milliseconds(),
	})
}

func (s *Server) handleListReplSnippets(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st := s.ensureReplSnippets()
	st.mu.Lock()
	out := make([]ReplSnippet, 0)
	for _, sn := range st.items {
		if sn.Project == "" || sn.Project == id {
			out = append(out, sn)
		}
	}
	st.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"snippets": out})
}

func (s *Server) handleSaveReplSnippet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body ReplSnippet
	if err := decodeBody(r, 128<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.Code = strings.TrimSpace(body.Code)
	if body.Name == "" || body.Code == "" {
		writeError(w, http.StatusBadRequest, "name and code are required")
		return
	}
	if body.Mode == "" {
		body.Mode = "tinker"
	}
	if _, err := replCommandForMode(body.Mode, body.Code); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.ID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		body.ID = "sn-" + hex.EncodeToString(b[:])
	}
	body.Project = id
	body.UpdatedAt = time.Now().UTC()

	st := s.ensureReplSnippets()
	st.mu.Lock()
	st.items[body.ID] = body
	err := st.saveLocked()
	st.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, body)
}

func (s *Server) handleDeleteReplSnippet(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.PathValue("sid"))
	st := s.ensureReplSnippets()
	st.mu.Lock()
	_, existed := st.items[sid]
	delete(st.items, sid)
	var err error
	if existed {
		err = st.saveLocked()
	}
	st.mu.Unlock()
	if !existed {
		writeError(w, http.StatusNotFound, "snippet not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": sid})
}

