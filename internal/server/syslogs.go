package server

// System Logs: the logs of every container SLD runs, SLD's own services
// (control plane, router, database server, plugins, share tunnels) and each
// project's containers, streamed from Docker. Only containers in the source
// list can be read.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
)

func (s *Server) registerSystemLogs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/logs/sources", s.handleLogSources)
	mux.HandleFunc("GET /api/v2/logs/stream", s.handleLogStream)
	mux.HandleFunc("GET /api/v2/logs/search", s.handleLogSearch)
}

// LogSource is one container whose logs can be read.
type LogSource struct {
	Container string `json:"container"`
	Label     string `json:"label"`
	Group     string `json:"group"` // "SLD", "Shares" or the project name
	State     string `json:"state"`
}

const sldGroup = "SLD"

func (s *Server) logSources(ctx context.Context) ([]LogSource, error) {
	containers, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	stack := s.selfComposeProject(ctx)
	selfID := s.opts.Env.ContainerID()
	names := s.projectNames()

	out := []LogSource{}
	for _, c := range containers {
		src := LogSource{Container: c.Name, State: c.State, Label: c.Name}
		switch {
		case selfID != "" && strings.HasPrefix(c.ID, selfID):
			src.Group, src.Label = sldGroup, "Control plane (this dashboard)"
		case c.Name == orchestrate.RouterContainer:
			src.Group, src.Label = sldGroup, "Router (Traefik)"
		case c.Labels[pluginLabel] != "":
			src.Group, src.Label = sldGroup, c.Labels[pluginLabel]
		case stack != "" && c.Labels[composeProjectLabel] == stack:
			src.Group, src.Label = sldGroup, c.Labels[composeServiceLabel]
		case c.Labels[shareLabel] != "":
			src.Group, src.Label = "Shares", c.Labels[shareLabel]+" tunnel"
		case c.Labels[shareProxyLabel] != "":
			src.Group, src.Label = "Shares", c.Labels[shareProxyLabel]+" proxy"
		case c.Labels[docker.LabelProject] != "":
			id := c.Labels[docker.LabelProject]
			src.Group = names[id]
			if src.Group == "" {
				src.Group = filepath.Base(c.Labels[docker.LabelProjectPath])
			}
			if svc := firstNonEmptyLabel(c.Labels[composeServiceLabel], c.Labels[docker.LabelService]); svc != "" {
				src.Label = svc
			}
		default:
			continue
		}
		out = append(out, src)
	}
	sort.SliceStable(out, func(i, j int) bool {
		gi, gj := groupRank(out[i].Group), groupRank(out[j].Group)
		if gi != gj {
			return gi < gj
		}
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}

func groupRank(g string) int {
	switch g {
	case sldGroup:
		return 0
	case "Shares":
		return 2
	}
	return 1
}

func firstNonEmptyLabel(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// projectNames maps project ids to names from the last scan.
func (s *Server) projectNames() map[string]string {
	_, _ = s.scan(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.projects))
	for id, p := range s.projects {
		out[id] = p.Name
	}
	return out
}

func (s *Server) handleLogSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.logSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handleLogStream streams one container's logs as text, one line per entry,
// each prefixed with its RFC 3339 timestamp. ?tail=N (default 200),
// ?follow=1 keeps the stream open.
func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("container")
	list, err := s.logSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	known := false
	for _, src := range list {
		known = known || src.Container == name
	}
	if !known {
		writeError(w, http.StatusNotFound, "no log source named "+name)
		return
	}
	tail := r.URL.Query().Get("tail")
	if n, err := strconv.Atoi(tail); err != nil || n <= 0 || n > 5000 {
		tail = "200"
	}
	follow := r.URL.Query().Get("follow") == "1"
	reader, err := s.opts.Engine.ContainerLogs(r.Context(), name, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: tail, Timestamps: true,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	out := io.Writer(w)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
		if follow {
			out = flushWriter{w: w, f: f}
		}
	}
	_, _ = stdcopy.StdCopy(out, out, reader)
}

// LogSearchMatch is a single matched line returned by GET /api/v2/logs/search.
type LogSearchMatch struct {
	Container string `json:"container"`
	Group     string `json:"group"`
	Label     string `json:"label"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	sortTime  time.Time
}

var (
	ansiCSIRe       = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	logLevelErrRe   = regexp.MustCompile(`(?i)\b(error|err|fatal|crit(ical)?|emerg(ency)?|alert|exception|panic)\b|"level"\s*:\s*"error"|\.error:`)
	logLevelWarnRe  = regexp.MustCompile(`(?i)\b(warn(ing)?)\b|"level"\s*:\s*"warn|\.warning:`)
	logLevelDebugRe = regexp.MustCompile(`(?i)\b(debug|trace)\b|"level"\s*:\s*"debug"`)
	logLevelInfoRe  = regexp.MustCompile(`(?i)\b(info|notice)\b|"level"\s*:\s*"info"|\.info:`)
)

func inferLogLevel(msg string) string {
	switch {
	case logLevelErrRe.MatchString(msg):
		return "error"
	case logLevelWarnRe.MatchString(msg):
		return "warning"
	case logLevelDebugRe.MatchString(msg):
		return "debug"
	case logLevelInfoRe.MatchString(msg):
		return "info"
	default:
		return "unknown"
	}
}

// handleLogSearch searches the recent logs of multiple running containers
// concurrently (projects, plugins, SLD services) with level + text/regex filtering.
func (s *Server) handleLogSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	useRegex := queryBoolDefault(r, "regex", false)
	levelFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("level")))
	if levelFilter == "" || levelFilter == "all" {
		levelFilter = ""
	}
	scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope"))) // "", "all", "projects", "sld"
	tailN := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && n > 0 && n <= 500 {
		tailN = n
	}

	explicit := map[string]bool{}
	if raw := strings.TrimSpace(r.URL.Query().Get("containers")); raw != "" {
		for _, c := range strings.Split(raw, ",") {
			if c = strings.TrimSpace(c); c != "" {
				explicit[c] = true
			}
		}
	}

	scanned, matches, err := s.searchContainerLogs(r.Context(), q, useRegex, levelFilter, scope, tailN, explicit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"containers_scanned": scanned,
		"total":              len(matches),
		"matches":            matches,
	})
}

func (s *Server) searchContainerLogs(ctx context.Context, q string, useRegex bool, levelFilter, scope string, tailN int, explicit map[string]bool) (int, []LogSearchMatch, error) {
	if tailN <= 0 || tailN > 500 {
		tailN = 200
	}
	var re *regexp.Regexp
	if useRegex && q != "" {
		var err error
		re, err = regexp.Compile("(?i)" + q)
		if err != nil {
			return 0, nil, fmt.Errorf("invalid regular expression: %w", err)
		}
	}
	qLower := strings.ToLower(q)

	sources, err := s.logSources(ctx)
	if err != nil {
		return 0, nil, err
	}

	var targets []LogSource
	for _, src := range sources {
		if len(explicit) > 0 {
			if !explicit[src.Container] {
				continue
			}
		} else {
			if src.State != "running" {
				continue
			}
			if scope == "projects" && (src.Group == sldGroup || src.Group == "Shares") {
				continue
			}
			if scope == "sld" && src.Group != sldGroup {
				continue
			}
		}
		targets = append(targets, src)
		if len(targets) >= 25 {
			break
		}
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		matches []LogSearchMatch
	)
	tailStr := strconv.Itoa(tailN)

	for _, src := range targets {
		wg.Add(1)
		go func(src LogSource) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			rc, err := s.opts.Engine.ContainerLogs(cctx, src.Container, container.LogsOptions{
				ShowStdout: true, ShowStderr: true, Tail: tailStr, Timestamps: true,
			})
			if err != nil {
				return
			}
			defer rc.Close()

			raw, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
			if len(raw) == 0 {
				return
			}
			var buf bytes.Buffer
			if _, err := stdcopy.StdCopy(&buf, &buf, bytes.NewReader(raw)); err != nil || buf.Len() == 0 {
				// Fallback for TTY / non-multiplexed container log streams.
				buf.Reset()
				buf.Write(raw)
			}

			local := make([]LogSearchMatch, 0, 32)
			sc := bufio.NewScanner(&buf)
			sc.Buffer(make([]byte, 32<<10), 512<<10)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				ts := ""
				msg := line
				var parsedTime time.Time
				if sp := strings.IndexByte(line, ' '); sp > 0 {
					if t, err := time.Parse(time.RFC3339Nano, line[:sp]); err == nil {
						ts = line[:sp]
						msg = line[sp+1:]
						parsedTime = t
					}
				}
				msg = ansiCSIRe.ReplaceAllString(msg, "")
				lvl := inferLogLevel(msg)
				if levelFilter != "" && lvl != levelFilter {
					continue
				}
				if q != "" {
					if re != nil {
						if !re.MatchString(msg) && !re.MatchString(src.Group) && !re.MatchString(src.Label) {
							continue
						}
					} else if !strings.Contains(strings.ToLower(msg), qLower) &&
						!strings.Contains(strings.ToLower(src.Group), qLower) &&
						!strings.Contains(strings.ToLower(src.Label), qLower) {
						continue
					}
				}
				local = append(local, LogSearchMatch{
					Container: src.Container,
					Group:     src.Group,
					Label:     src.Label,
					Timestamp: ts,
					Level:     lvl,
					Message:   msg,
					sortTime:  parsedTime,
				})
			}
			if len(local) > 0 {
				mu.Lock()
				matches = append(matches, local...)
				mu.Unlock()
			}
		}(src)
	}
	wg.Wait()

	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].sortTime.After(matches[j].sortTime)
	})
	if len(matches) > 500 {
		matches = matches[:500]
	}
	if matches == nil {
		matches = []LogSearchMatch{}
	}
	return len(targets), matches, nil
}
