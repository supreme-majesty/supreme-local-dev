package server

// Shareable Bug-Report Bundles: exports a self-contained JSON or standalone
// dark-mode HTML diagnostic pack combining project metadata, sanitized .env
// parity diff, live container health, recent ANSI-stripped & secret-redacted
// logs, failed jobs/stack traces, SQL N+1 profiler summary, active chaos rules,
// and matching OTel traces.

import (
	"bytes"
	"context"
	"fmt"
	htmltmpl "html/template"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

// BugReportContainerLog holds redacted recent log lines for one container.
type BugReportContainerLog struct {
	Container string `json:"container"`
	Service   string `json:"service"`
	State     string `json:"state"`
	Lines     string `json:"lines"`
}

// BugReportBundle is the structured diagnostic snapshot exported for a project.
type BugReportBundle struct {
	GeneratedAt time.Time               `json:"generated_at"`
	SLDVersion  string                  `json:"sld_version"`
	TLD         string                  `json:"tld"`
	Project     ProjectView             `json:"project"`
	ConfigYAML  string                  `json:"config_yaml,omitempty"`
	EnvDiff     *envDiffResponse        `json:"env_diff,omitempty"`
	Containers  []ContainerHealth       `json:"containers"`
	Logs        []BugReportContainerLog `json:"logs"`
	FailedJobs  []FailedJobItem         `json:"failed_jobs"`
	SQLProfile  *SQLProfileResponse     `json:"sql_profile,omitempty"`
	Traces      []OtelTrace             `json:"traces"`
	ActiveChaos *ChaosRule              `json:"active_chaos,omitempty"`
}

var (
	redactAuthHeaderRe = regexp.MustCompile(`(?i)((?:authorization|proxy-authorization)\s*[:=]\s*(?:bearer|basic|token)\s+)[A-Za-z0-9._~+/=-]{6,}`)
	redactCookieRe     = regexp.MustCompile(`(?i)((?:^|[\r\n])\s*(?:set-cookie|cookie)\s*[:=]\s*)[^\r\n]+`)
	redactKeyValRe     = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:password|passwd|secret|token|api_key|private_key|access_key|client_secret|signing_key)[A-Za-z0-9_]*\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)`)
	redactURLCredsRe   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]+)(@)`)
	redactJWTRe        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	redactKnownKeyRe   = regexp.MustCompile(`\b(?:sk_(?:live|test)_[A-Za-z0-9]{10,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})\b`)
	redactPEMBlockRe   = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
)

// redactSecretsInText scrubs bearer/basic auth, cookies, secret key-value
// pairs, URL passwords, JWTs, well-known API keys, and PEM private keys from
// free-form logs and stack traces before sharing.
func redactSecretsInText(s string) string {
	if s == "" {
		return ""
	}
	s = redactPEMBlockRe.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	s = redactAuthHeaderRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactCookieRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactKeyValRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactURLCredsRe.ReplaceAllString(s, "${1}[REDACTED]${3}")
	s = redactJWTRe.ReplaceAllString(s, "[REDACTED_JWT]")
	s = redactKnownKeyRe.ReplaceAllString(s, "[REDACTED_KEY]")
	return s
}

func isSensitiveAttrKey(k string) bool {
	lk := strings.ToLower(k)
	for _, needle := range []string{"cookie", "authorization", "session", "secret", "password", "passwd", "token", "credential", "api_key", "apikey", "private_key", "access_key"} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}

func redactOtelAttrs(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if isSensitiveAttrKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		sanitized := sanitizeEnvValue(strings.ReplaceAll(strings.ReplaceAll(k, ".", "_"), "-", "_"), v)
		if sanitized == "" && v != "" {
			out[k] = "[REDACTED]"
		} else {
			out[k] = redactSecretsInText(sanitized)
		}
	}
	return out
}

func (s *Server) registerBugReports(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/bug-report", s.handleProjectBugReport)
}

func (s *Server) handleProjectBugReport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}

	report := s.buildBugReport(r.Context(), id, p.Root)
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	download := queryBoolDefault(r, "download", false)
	slug := project.Slugify(report.Project.Name)
	if slug == "" {
		slug = id
	}
	stamp := report.GeneratedAt.Format("20060102-150405")

	if format == "html" {
		htmlBytes, err := renderBugReportHTML(report)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		if download {
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
				"filename": fmt.Sprintf("%s-bug-report-%s.html", slug, stamp),
			}))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(htmlBytes)
		return
	}

	if download {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
			"filename": fmt.Sprintf("%s-bug-report-%s.json", slug, stamp),
		}))
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) buildBugReport(ctx context.Context, id, root string) BugReportBundle {
	p, _ := s.lookup(id)
	view := s.view(ctx, p)
	ver := s.opts.Version
	if ver == "" {
		ver = "dev"
	}

	bundle := BugReportBundle{
		GeneratedAt: time.Now().UTC(),
		SLDVersion:  ver,
		TLD:         config.DefaultTLD(),
		Project:     view,
		Containers:  []ContainerHealth{},
		Logs:        []BugReportContainerLog{},
		FailedJobs:  []FailedJobItem{},
		Traces:      []OtelTrace{},
	}

	// 1. Config YAML (redacted just in case inline secrets were placed in environment).
	if raw, err := os.ReadFile(filepath.Join(root, ".sld", "config.yaml")); err == nil {
		bundle.ConfigYAML = redactSecretsInText(string(raw))
	}

	// 2. Sanitized .env parity diff (never exporting raw secret values!).
	envVars, _, hasEnv, _ := readProjectEnvVars(root, ".env")
	exVars, _, hasEx, _ := readProjectEnvVars(root, ".env.example")
	if hasEnv || hasEx {
		diff := computeEnvDiff(envVars, exVars, hasEnv, hasEx)
		for i := range diff.MissingInEnv {
			diff.MissingInEnv[i].ExampleValue = sanitizeEnvValue(diff.MissingInEnv[i].Key, diff.MissingInEnv[i].ExampleValue)
		}
		bundle.EnvDiff = &diff
	}

	// 3. Container health & last 80 log lines per container.
	if containers, err := s.opts.Engine.ListProjectContainers(ctx, id); err == nil {
		sort.Slice(containers, func(i, j int) bool { return containers[i].Name < containers[j].Name })
		for _, c := range containers {
			h := s.inspectHealth(ctx, c)
			h.LastError = s.lastErrorLine(ctx, c.ID)
			if h.LastError != nil {
				h.LastError.Line = redactSecretsInText(ansiCSIRe.ReplaceAllString(h.LastError.Line, ""))
			}
			bundle.Containers = append(bundle.Containers, h)

			// Grab recent logs cleanly.
			lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			rc, err := s.opts.Engine.ContainerLogs(lctx, c.Name, container.LogsOptions{
				ShowStdout: true, ShowStderr: true, Tail: "80", Timestamps: true,
			})
			if err == nil {
				raw, _ := io.ReadAll(io.LimitReader(rc, 256<<10))
				_ = rc.Close()
				var buf bytes.Buffer
				if _, err := stdcopy.StdCopy(&buf, &buf, bytes.NewReader(raw)); err != nil || buf.Len() == 0 {
					buf.Reset()
					buf.Write(raw)
				}
				cleaned := redactSecretsInText(ansiCSIRe.ReplaceAllString(strings.TrimSpace(buf.String()), ""))
				bundle.Logs = append(bundle.Logs, BugReportContainerLog{
					Container: c.Name,
					Service:   c.Service,
					State:     c.State,
					Lines:     cleaned,
				})
			}
			cancel()
		}
	}

	// 4. Failed jobs (SQL + Redis + RabbitMQ), capped & redacted.
	hasArtisan := s.findArtisanContainer(ctx, root) != ""
	_, sqlJobs := s.inspectSQLFailedJobs(ctx, root, hasArtisan, 20)
	_, redisJobs := s.inspectRedisFailedJobs(ctx, root)
	_, rmqJobs := s.inspectRabbitDLQ(ctx)
	allJobs := append(append(sqlJobs, redisJobs...), rmqJobs...)
	if len(allJobs) > 25 {
		allJobs = allJobs[:25]
	}
	for i := range allJobs {
		allJobs[i].Payload = redactSecretsInText(allJobs[i].Payload)
		allJobs[i].Exception = redactSecretsInText(allJobs[i].Exception)
	}
	bundle.FailedJobs = allJobs

	// 5. SQL Query & N+1 Profiler summary.
	prof := s.collectSQLProfile(ctx, id, root)
	if prof.Available || len(prof.Digests) > 0 || len(prof.NPlusOneAlerts) > 0 {
		bundle.SQLProfile = &prof
	}

	// 6. Active Chaos Simulator rule (if any).
	if s.chaos != nil {
		s.chaos.mu.Lock()
		if rule, ok := s.chaos.rules[id]; ok {
			cp := rule
			bundle.ActiveChaos = &cp
		}
		s.chaos.mu.Unlock()
	}

	// 7. Recent OTel traces (error traces or service matching project name/folder).
	if s.otel != nil {
		listed := s.otel.list("", 30)
		if traces, ok := listed["traces"].([]OtelTrace); ok {
			folder := strings.ToLower(filepath.Base(root))
			name := strings.ToLower(view.Name)
			for _, tr := range traces {
				matched := tr.ErrorCount > 0
				if !matched {
					for _, svc := range tr.Services {
						ls := strings.ToLower(svc)
						if ls == folder || ls == name || strings.Contains(ls, folder) {
							matched = true
							break
						}
					}
				}
				if matched {
					redactedSpans := make([]OtelSpan, len(tr.Spans))
					for i, sp := range tr.Spans {
						sp.DBStatement = redactSecretsInText(sp.DBStatement)
						sp.StatusMsg = redactSecretsInText(sp.StatusMsg)
						sp.Attributes = redactOtelAttrs(sp.Attributes)
						if len(sp.Events) > 0 {
							evts := make([]OtelSpanEvent, len(sp.Events))
							for j, ev := range sp.Events {
								ev.Name = redactSecretsInText(ev.Name)
								ev.Attributes = redactOtelAttrs(ev.Attributes)
								evts[j] = ev
							}
							sp.Events = evts
						}
						redactedSpans[i] = sp
					}
					tr.Spans = redactedSpans
					bundle.Traces = append(bundle.Traces, tr)
					if len(bundle.Traces) >= 10 {
						break
					}
				}
			}
		}
	}

	return bundle
}

var bugReportHTMLTmpl = htmltmpl.Must(htmltmpl.New("bug-report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>SLD Bug Report — {{.Project.Name}}</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; background: #0b101b; color: #e2e8f0; line-height: 1.5; }
  main { max-width: 1040px; margin: 0 auto; padding: 28px 20px 64px; }
  header { border-bottom: 1px solid #1e293b; padding-bottom: 16px; margin-bottom: 24px; }
  h1 { margin: 0 0 6px; font-size: 22px; color: #f8fafc; }
  h2 { font-size: 14px; text-transform: uppercase; letter-spacing: .06em; color: #94a3b8; margin: 28px 0 10px; }
  .meta { font-size: 12px; color: #94a3b8; font-family: ui-monospace, SFMono-Regular, monospace; }
  .card { background: #111827; border: 1px solid #1f2937; border-radius: 10px; padding: 14px 16px; margin-bottom: 12px; }
  .badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 11px; font-family: ui-monospace, monospace; background: #1e293b; color: #cbd5e1; margin-right: 6px; }
  .err { background: rgba(239,68,68,.15); color: #fca5a5; border: 1px solid rgba(239,68,68,.3); }
  .ok { background: rgba(16,185,129,.15); color: #6ee7b7; border: 1px solid rgba(16,185,129,.3); }
  .warn { background: rgba(245,158,11,.15); color: #fcd34d; border: 1px solid rgba(245,158,11,.3); }
  pre { margin: 8px 0 0; padding: 12px; border-radius: 8px; background: #090d16; border: 1px solid #1f2937; overflow-x: auto; font-size: 12px; font-family: ui-monospace, SFMono-Regular, monospace; white-space: pre-wrap; word-break: break-word; }
  table { width: 100%; border-collapse: collapse; font-size: 12px; }
  th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid #1f2937; }
  th { color: #94a3b8; font-size: 11px; text-transform: uppercase; }
</style>
</head>
<body>
<main>
  <header>
    <h1>Supreme Local Dev — Diagnostic Bug Report: {{.Project.Name}}</h1>
    <div class="meta">
      Generated {{.GeneratedAt.Format "2006-01-02 15:04:05 UTC"}} · SLD {{.SLDVersion}} · Status: {{.Project.Status}} · Folder: {{.Project.Folder}}{{if .Project.GitBranch}} · Branch: {{.Project.GitBranch}}{{end}} · TLD: .{{.TLD}}
    </div>
  </header>

  {{if .ActiveChaos}}
  <div class="card err">
    <strong>Active Chaos Simulator Rule:</strong> delay={{.ActiveChaos.DelayMs}}ms (+{{.ActiveChaos.JitterMs}}ms jitter), error_rate={{.ActiveChaos.ErrorRate}}% (HTTP {{.ActiveChaos.ErrorStatus}})
  </div>
  {{end}}

  <h2>Containers ({{len .Containers}})</h2>
  {{if .Containers}}
  <div class="card">
    <table>
      <thead><tr><th>Container</th><th>Service</th><th>State</th><th>Restarts</th><th>Problem / Last Error</th></tr></thead>
      <tbody>
      {{range .Containers}}
        <tr>
          <td><code>{{.Name}}</code></td>
          <td>{{.Service}}</td>
          <td><span class="badge {{if eq .State "running"}}ok{{else}}warn{{end}}">{{.State}}</span></td>
          <td>{{.RestartCount}}</td>
          <td>{{if .Problem}}{{.Problem}}{{else if .LastError}}<code>{{.LastError.Line}}</code>{{else}}—{{end}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </div>
  {{else}}<div class="card">No project containers found.</div>{{end}}

  {{if .EnvDiff}}
  <h2>Environment Parity (.env vs .env.example — Secrets Redacted)</h2>
  <div class="card">
    <span class="badge">Has .env: {{.EnvDiff.HasEnv}}</span>
    <span class="badge">Has .env.example: {{.EnvDiff.HasExample}}</span>
    <span class="badge {{if .EnvDiff.MissingInEnv}}warn{{else}}ok{{end}}">Missing in .env: {{len .EnvDiff.MissingInEnv}}</span>
    <span class="badge">Undocumented in .env.example: {{len .EnvDiff.ExtraInEnv}}</span>
    {{if .EnvDiff.MissingInEnv}}
    <pre>{{range .EnvDiff.MissingInEnv}}MISSING: {{.Key}}={{.ExampleValue}}
{{end}}</pre>
    {{end}}
  </div>
  {{end}}

  {{if .FailedJobs}}
  <h2>Failed Jobs &amp; DLQ ({{len .FailedJobs}})</h2>
  {{range .FailedJobs}}
  <div class="card">
    <div><span class="badge err">{{.Source}}</span> <strong>{{.JobName}}</strong> <span class="meta">queue:{{.Queue}} · #{{.ID}} · {{.FailedAt}}</span></div>
    {{if .Exception}}<pre>{{.Exception}}</pre>{{end}}
  </div>
  {{end}}
  {{end}}

  {{if .SQLProfile}}
  <h2>SQL Query &amp; N+1 Profiler</h2>
  <div class="card">
    <span class="badge">Engine: {{.SQLProfile.Engine}} ({{.SQLProfile.Database}})</span>
    <span class="badge">Digests: {{.SQLProfile.Summary.UniqueFingerprints}}</span>
    <span class="badge {{if gt .SQLProfile.Summary.SlowQueries 0}}warn{{end}}">Slow: {{.SQLProfile.Summary.SlowQueries}}</span>
    <span class="badge {{if gt .SQLProfile.Summary.NPlusOneCount 0}}err{{end}}">N+1 Alerts: {{.SQLProfile.Summary.NPlusOneCount}}</span>
    {{range .SQLProfile.NPlusOneAlerts}}
    <pre>[N+1 {{.Severity}}] {{.Count}}x ({{.WindowLabel}}) — {{.Fingerprint}}</pre>
    {{end}}
  </div>
  {{end}}

  {{if .Traces}}
  <h2>OpenTelemetry Traces ({{len .Traces}})</h2>
  {{range .Traces}}
  <div class="card">
    <div><strong>{{.RootName}}</strong> <span class="meta">trace:{{.TraceID}} · {{.SpanCount}} spans · {{printf "%.1f" .DurationMs}}ms · {{.ErrorCount}} error(s)</span></div>
  </div>
  {{end}}
  {{end}}

  {{if .ConfigYAML}}
  <h2>.sld/config.yaml (Redacted)</h2>
  <div class="card"><pre>{{.ConfigYAML}}</pre></div>
  {{end}}

  <h2>Recent Container Logs (ANSI Stripped &amp; Redacted)</h2>
  {{if .Logs}}
    {{range .Logs}}
    <div class="card">
      <div><strong>{{.Container}}</strong> <span class="badge">{{.Service}}</span> <span class="badge">{{.State}}</span></div>
      <pre>{{if .Lines}}{{.Lines}}{{else}}(no log output){{end}}</pre>
    </div>
    {{end}}
  {{else}}<div class="card">No container logs captured.</div>{{end}}
</main>
</body>
</html>`))

func renderBugReportHTML(report BugReportBundle) ([]byte, error) {
	var buf bytes.Buffer
	if err := bugReportHTMLTmpl.Execute(&buf, report); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

