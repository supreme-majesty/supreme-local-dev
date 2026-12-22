package server

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type gitBlameLine struct {
	Line         int    `json:"line"`
	Hash         string `json:"hash"`
	ShortHash    string `json:"short_hash"`
	Author       string `json:"author"`
	Timestamp    int64  `json:"timestamp"`
	RelativeDate string `json:"relative_date"`
	Summary      string `json:"summary"`
	Uncommitted  bool   `json:"uncommitted,omitempty"`
}

func formatRelativeUnix(ts int64, now time.Time) string {
	if ts <= 0 {
		return ""
	}
	d := now.Sub(time.Unix(ts, 0))
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%dy ago", int(d.Hours()/(24*365)))
	}
}

// GET /api/v2/projects/{id}/file/blame?path=...
func (s *Server) handleFileGitBlame(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"supported": false, "lines": []any{}})
		return
	}
	relParam := strings.TrimSpace(r.URL.Query().Get("path"))
	if relParam == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	abs, err := resolveInProject(root, relParam, true)
	if err != nil {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	rel := relTo(root, abs)
	if isGitProtectedPath(rel) {
		writeError(w, http.StatusForbidden, "cannot blame .git files")
		return
	}

	out, err := runFilesGitReadOnly(r.Context(), root, "blame", "--line-porcelain", "--", rel)
	if err != nil {
		// Untracked file or unborn HEAD
		writeJSON(w, http.StatusOK, map[string]any{"supported": false, "lines": []any{}})
		return
	}

	now := time.Now()
	lines := make([]gitBlameLine, 0, 128)
	var cur gitBlameLine
	inEntry := false

	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		raw := sc.Text()
		if !inEntry {
			fields := strings.Fields(raw)
			if len(fields) >= 3 && len(fields[0]) == 40 {
				lineNum, _ := strconv.Atoi(fields[2])
				uncommitted := strings.Trim(fields[0], "0") == ""
				short := fields[0][:7]
				if uncommitted {
					short = "uncommitted"
				}
				cur = gitBlameLine{
					Line:        lineNum,
					Hash:        fields[0],
					ShortHash:   short,
					Uncommitted: uncommitted,
				}
				inEntry = true
			}
			continue
		}
		if strings.HasPrefix(raw, "\t") {
			if cur.Uncommitted {
				cur.Author = "Not Committed Yet"
				cur.RelativeDate = "working tree"
			} else if cur.Timestamp > 0 {
				cur.RelativeDate = formatRelativeUnix(cur.Timestamp, now)
			}
			lines = append(lines, cur)
			inEntry = false
			if len(lines) >= 5000 {
				break
			}
			continue
		}
		switch {
		case strings.HasPrefix(raw, "author "):
			cur.Author = strings.TrimPrefix(raw, "author ")
		case strings.HasPrefix(raw, "author-time "):
			cur.Timestamp, _ = strconv.ParseInt(strings.TrimPrefix(raw, "author-time "), 10, 64)
		case strings.HasPrefix(raw, "summary "):
			cur.Summary = strings.TrimPrefix(raw, "summary ")
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"supported": true,
		"path":      rel,
		"lines":     lines,
	})
}

