package server

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/scanner"
	"go/token"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"gopkg.in/yaml.v3"
)

type fileDiagnostic struct {
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndLine   int    `json:"end_line"`
	EndColumn int    `json:"end_column"`
	Severity  string `json:"severity"` // "error" | "warning"
	Message   string `json:"message"`
	Source    string `json:"source"`
}

var (
	yamlLineRe = regexp.MustCompile(`line (\d+):`)
	phpLintRe  = regexp.MustCompile(`(?i)(?:Parse|Fatal)\s+error:\s*(.+?)\s+in\s+.+?\s+on\s+line\s+(\d+)`)
	rubyLintRe = regexp.MustCompile(`:(\d+):\s*(syntax error.+|unexpected.+)`)
	pyLintRe   = regexp.MustCompile(`line (\d+)`)
)

// POST /api/v2/projects/{id}/file/diagnostics
// Runs fast syntax checks (built-in JSON/YAML/Go, plus container php -l / ruby -c / py_compile
// when a matching container is running) and returns Monaco-compatible markers.
func (s *Server) handleFileDiagnostics(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeBody(r, maxEditableFile+16384, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	abs, err := resolveInProject(root, body.Path, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rel := relTo(root, abs)
	lower := strings.ToLower(rel)
	ext := strings.ToLower(filepath.Ext(lower))

	diags := []fileDiagnostic{}
	checker := ""

	switch {
	case ext == ".json":
		checker = "json"
		var v any
		if jerr := json.Unmarshal([]byte(body.Content), &v); jerr != nil {
			line, col := 1, 1
			var syn *json.SyntaxError
			if errors.As(jerr, &syn) {
				line, col = offsetToLineCol(body.Content, int(syn.Offset))
			}
			diags = append(diags, fileDiagnostic{
				Line:      line,
				Column:    col,
				EndLine:   line,
				EndColumn: col + 1,
				Severity:  "error",
				Message:   jerr.Error(),
				Source:    "json",
			})
		}

	case ext == ".yaml" || ext == ".yml":
		checker = "yaml"
		var node yaml.Node
		if yerr := yaml.Unmarshal([]byte(body.Content), &node); yerr != nil {
			line := 1
			if m := yamlLineRe.FindStringSubmatch(yerr.Error()); len(m) > 1 {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
					line = n
				}
			}
			diags = append(diags, fileDiagnostic{
				Line:      line,
				Column:    1,
				EndLine:   line,
				EndColumn: 80,
				Severity:  "error",
				Message:   strings.TrimPrefix(yerr.Error(), "yaml: "),
				Source:    "yaml",
			})
		}

	case ext == ".go":
		checker = "go/parser"
		fset := token.NewFileSet()
		if _, perr := parser.ParseFile(fset, filepath.Base(rel), body.Content, parser.AllErrors); perr != nil {
			var list scanner.ErrorList
			if errors.As(perr, &list) {
				for _, e := range list {
					if len(diags) >= 20 {
						break
					}
					line := max(1, e.Pos.Line)
					col := max(1, e.Pos.Column)
					diags = append(diags, fileDiagnostic{
						Line:      line,
						Column:    col,
						EndLine:   line,
						EndColumn: col + 1,
						Severity:  "error",
						Message:   e.Msg,
						Source:    "go",
					})
				}
			} else {
				diags = append(diags, fileDiagnostic{
					Line: 1, Column: 1, EndLine: 1, EndColumn: 80,
					Severity: "error", Message: perr.Error(), Source: "go",
				})
			}
		}

	case ext == ".php" && !strings.HasSuffix(lower, ".blade.php"):
		if out, used := s.runContainerLint(r.Context(), root, []string{"php", "-l"}, body.Content); used {
			checker = "php -l"
			for _, line := range strings.Split(out, "\n") {
				if m := phpLintRe.FindStringSubmatch(line); len(m) > 2 {
					ln, _ := strconv.Atoi(m[2])
					if ln < 1 {
						ln = 1
					}
					diags = append(diags, fileDiagnostic{
						Line: ln, Column: 1, EndLine: ln, EndColumn: 120,
						Severity: "error", Message: strings.TrimSpace(m[1]), Source: "php",
					})
				}
			}
		}

	case ext == ".rb" || filepath.Base(lower) == "gemfile" || filepath.Base(lower) == "rakefile":
		if out, used := s.runContainerLint(r.Context(), root, []string{"ruby", "-c", "-"}, body.Content); used {
			checker = "ruby -c"
			for _, line := range strings.Split(out, "\n") {
				if m := rubyLintRe.FindStringSubmatch(line); len(m) > 2 {
					ln, _ := strconv.Atoi(m[1])
					if ln < 1 {
						ln = 1
					}
					diags = append(diags, fileDiagnostic{
						Line: ln, Column: 1, EndLine: ln, EndColumn: 120,
						Severity: "error", Message: strings.TrimSpace(m[2]), Source: "ruby",
					})
				}
			}
		}

	case ext == ".py":
		if out, used := s.runContainerLint(r.Context(), root, []string{"python3", "-c", "import sys, ast; ast.parse(sys.stdin.read())"}, body.Content); used {
			checker = "python3"
			trimmed := strings.TrimSpace(out)
			if trimmed != "" {
				ln := 1
				if m := pyLintRe.FindStringSubmatch(trimmed); len(m) > 1 {
					if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
						ln = n
					}
				}
				lines := strings.Split(trimmed, "\n")
				msg := strings.TrimSpace(lines[len(lines)-1])
				diags = append(diags, fileDiagnostic{
					Line: ln, Column: 1, EndLine: ln, EndColumn: 120,
					Severity: "error", Message: msg, Source: "python",
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"diagnostics": diags,
		"checker":     checker,
	})
}

func offsetToLineCol(s string, offset int) (int, int) {
	if offset < 0 {
		return 1, 1
	}
	if offset > len(s) {
		offset = len(s)
	}
	line := 1
	lastNL := -1
	for i := 0; i < offset; i++ {
		if s[i] == '\n' {
			line++
			lastNL = i
		}
	}
	return line, offset - lastNL
}

// runContainerLint pipes source code via stdin into a fast linter inside the
// project's first running app container so unsaved edits can be checked cleanly.
func (s *Server) runContainerLint(ctx context.Context, root string, cmd []string, content string) (string, bool) {
	executor, hasExec := s.opts.Engine.(docker.Executor)
	if !hasExec || s.opts.Env == nil {
		return "", false
	}
	lctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	id, err := s.opts.Env.ProjectIdentity(root)
	if err != nil {
		return "", false
	}
	containers, err := s.opts.Engine.ListProjectContainers(lctx, id.ID)
	if err != nil {
		return "", false
	}
	target, _ := pickShellContainer(containers, "")
	if target == nil || target.State != "running" {
		return "", false
	}
	stdout := &limitedBuffer{max: 256 << 10}
	stderr := &limitedBuffer{max: 256 << 10}
	execOpts := docker.ExecOptions{
		Cmd:    cmd,
		Stdin:  strings.NewReader(content),
		Stdout: stdout,
		Stderr: stderr,
	}
	if runsAsOwner(target) {
		execOpts.User = projectOwner(root)
		execOpts.Env = []string{"HOME=/tmp"}
	}
	code, err := executor.Exec(lctx, target.ID, execOpts)
	combined := strings.TrimSpace(stdout.buf.String() + "\n" + stderr.buf.String())
	if strings.Contains(combined, "executable file not found") || strings.Contains(combined, "not found in $PATH") {
		return "", false
	}
	if err == nil && code == 0 {
		return "", true
	}
	return combined, true
}
