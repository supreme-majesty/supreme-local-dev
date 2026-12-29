package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	"github.com/supreme-majesty/supreme-local-dev/pkg/daemon/api"
)

func (s *Server) registerShell(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/shell", s.handleShell)
	mux.HandleFunc("GET /api/v2/projects/{id}/shell/suggestions", s.handleShellSuggestions)
}

var shellUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		return origin == "" || api.SameOrigin(origin, r.Host)
	},
}

func clampInt(raw string, def, minVal, maxVal int) uint {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return uint(def)
	}
	if n < minVal {
		return uint(minVal)
	}
	if n > maxVal {
		return uint(maxVal)
	}
	return uint(n)
}

func isAppShellService(svc string) bool {
	svc = strings.ToLower(svc)
	switch svc {
	case "php", "app", "web", "node", "python", "ruby", "go", "image", "dockerfile":
		return true
	}
	return strings.HasPrefix(svc, "app-")
}

func pickShellContainer(containers []*reconcile.ActualContainer, requested string) (*reconcile.ActualContainer, error) {
	if requested != "" {
		for _, c := range containers {
			if c.Name == requested || c.Service == requested {
				if c.State != "running" {
					return nil, fmt.Errorf("container %s is not running (%s)", c.Name, c.State)
				}
				return c, nil
			}
		}
		return nil, fmt.Errorf("container %q not found in this project", requested)
	}
	// Prefer a running app container over sidecars (nginx / db / redis / mailpit / workers).
	var fallback *reconcile.ActualContainer
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		if isAppShellService(c.Service) {
			return c, nil
		}
		if fallback == nil && !strings.HasPrefix(strings.ToLower(c.Service), "worker-") {
			fallback = c
		}
	}
	if fallback == nil {
		for _, c := range containers {
			if c.State == "running" {
				fallback = c
				break
			}
		}
	}
	if fallback == nil {
		return nil, fmt.Errorf("project has no running containers; start the project first")
	}
	return fallback, nil
}

func (s *Server) handleShell(w http.ResponseWriter, r *http.Request) {
	ptyExec, ok := s.opts.Engine.(docker.PTYExecutor)
	if !ok {
		writeError(w, http.StatusNotImplemented, "interactive shell is not supported by this Docker engine")
		return
	}

	proj, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	id, err := s.opts.Env.ProjectIdentity(proj.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	containers, err := s.opts.Engine.ListProjectContainers(r.Context(), id.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	target, err := pickShellContainer(containers, strings.TrimSpace(r.URL.Query().Get("container")))
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(err.Error(), "not running") || strings.Contains(err.Error(), "no running containers") {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}

	cols := clampInt(r.URL.Query().Get("cols"), 100, 20, 400)
	rows := clampInt(r.URL.Query().Get("rows"), 30, 5, 150)
	size := [2]uint{rows, cols}

	conn, err := shellUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Build a rich interactive shell environment: 256-color / truecolor TERM,
	// smart readline completion (case-insensitive, Up/Down prefix history search),
	// git-aware colored prompt (avoiding "I have no name!"), persistent history,
	// and helpful aliases — while preserving the container's WorkingDir (/app).
	projName := proj.Name
	if projName == "" {
		projName = filepath.Base(proj.Root)
	}
	envVars := []string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"CLICOLOR=1",
		"FORCE_COLOR=1",
		"LS_COLORS=rs=0:di=01;34:ln=01;36:mh=00:pi=33:so=01;35:do=01;35:bd=01;33:cd=01;33:or=01;31:mi=00:su=37;41:sg=30;43:ca=00:tw=01;34:ow=01;34:st=01;34:ex=01;32",
		"SLD_SHELL_PROJECT=" + sanitizeShellLabel(projName),
		"SLD_SHELL_SERVICE=" + sanitizeShellLabel(target.Service),
	}
	if runsAsOwner(target) {
		envVars = append(envVars,
			"HOME=/tmp",
			"COMPOSER_HOME=/tmp/.composer",
			"npm_config_cache=/tmp/.npm",
		)
	}
	execOpts := docker.ExecOptions{
		Cmd:         []string{"sh", "-c", interactiveShellBootstrap},
		Env:         envVars,
		TTY:         true,
		ConsoleSize: &size,
	}
	if runsAsOwner(target) {
		execOpts.User = projectOwner(proj.Root)
	}
	session, err := ptyExec.StartPTY(ctx, target.ID, execOpts)
	if err != nil {
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("\r\n[SLD] Failed to start shell: "+err.Error()+"\r\n"))
		return
	}
	defer session.Close()

	var writeMu sync.Mutex
	writeWS := func(msgType int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(msgType, data)
	}

	// Keepalive ping so proxies/browsers don't drop idle shells.
	conn.SetReadLimit(1 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := writeWS(websocket.PingMessage, nil); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Pump PTY stdout -> WebSocket binary frames.
	ptyDone := make(chan struct{})
	go func() {
		defer close(ptyDone)
		buf := make([]byte, 8192)
		for {
			n, err := session.Read(buf)
			if n > 0 {
				if werr := writeWS(websocket.BinaryMessage, buf[:n]); werr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				if err != io.EOF && ctx.Err() == nil {
					_ = writeWS(websocket.BinaryMessage, []byte("\r\n[SLD] Shell disconnected.\r\n"))
				}
				return
			}
		}
	}()

	// Pump WebSocket frames -> PTY stdin (binary = raw bytes; text = JSON control).
	wsDone := make(chan struct{})
	go func() {
		defer close(wsDone)
		for {
			msgType, payload, err := conn.ReadMessage()
			if err != nil {
				cancel()
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			switch msgType {
			case websocket.BinaryMessage:
				if len(payload) > 0 {
					if _, err := session.Write(payload); err != nil {
						cancel()
						return
					}
				}
			case websocket.TextMessage:
				var ctrl struct {
					Type string `json:"type"`
					Cols uint   `json:"cols"`
					Rows uint   `json:"rows"`
					Data string `json:"data"`
				}
				if err := json.Unmarshal(payload, &ctrl); err == nil {
					switch ctrl.Type {
					case "resize":
						if ctrl.Cols >= 20 && ctrl.Cols <= 400 && ctrl.Rows >= 5 && ctrl.Rows <= 150 {
							_ = session.Resize(ctx, ctrl.Rows, ctrl.Cols)
						}
					case "input":
						if ctrl.Data != "" {
							if _, err := session.Write([]byte(ctrl.Data)); err != nil {
								cancel()
								return
							}
						}
					}
				} else if len(payload) > 0 {
					if _, err := session.Write(payload); err != nil {
						cancel()
						return
					}
				}
			}
		}
	}()

	select {
	case <-ptyDone:
		_ = writeWS(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "shell exited"))
	case <-wsDone:
		// Signal EOF + exit so interactive shells don't linger after tab close.
		_, _ = session.Write([]byte{0x03, 0x04})
	case <-ctx.Done():
		_, _ = session.Write([]byte{0x03, 0x04})
	}
	cancel()
	_ = conn.Close()
	_ = session.Close()
	<-ptyDone
	<-wsDone
}
