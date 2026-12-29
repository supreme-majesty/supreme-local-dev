package server

// Local MCP Server (Model Context Protocol): exposes SLD workspace state,
// container logs, cross-project log search, failed jobs, read-only SQL queries,
// SQL/N+1 profiler insights, OpenTelemetry traces, and project lifecycle controls
// over standard JSON-RPC 2.0 (POST /api/v2/mcp) and `sld mcp` stdio transport.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
)

const mcpProtocolVersion = "2024-11-05"

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpResourceDef struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

func (s *Server) registerMCP(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/mcp", s.handleMCP)
	mux.HandleFunc("GET /api/v2/mcp/config", s.handleMCPConfig)
}

func mcpToolsCatalog() []mcpToolDef {
	return []mcpToolDef{
		{
			Name:        "list_projects",
			Description: "List all SLD projects with status, local URLs, running container counts, problems, and Git branches.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"refresh": map[string]any{"type": "boolean", "description": "Force a fresh workspace scan"},
				},
			},
		},
		{
			Name:        "get_project",
			Description: "Inspect detailed status, services, URLs, and .sld/config.yaml for a single project (by ID, name, or folder).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
				},
			},
		},
		{
			Name:        "control_project",
			Description: "Start, stop, or restart an SLD project asynchronously and return its job status.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project", "action"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
					"action":  map[string]any{"type": "string", "enum": []string{"start", "stop", "restart"}},
				},
			},
		},
		{
			Name:        "get_project_logs",
			Description: "Fetch recent stdout/stderr logs from a project's running container (optional service filter).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
					"service": map[string]any{"type": "string", "description": "Optional service/container name"},
					"tail":    map[string]any{"type": "integer", "description": "Number of lines (1-500, default 120)"},
				},
			},
		},
		{
			Name:        "search_logs",
			Description: "Search across all running project, plugin, and SLD infrastructure container logs by keyword or regex.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Search text or regex pattern"},
					"regex": map[string]any{"type": "boolean", "description": "Interpret query as case-insensitive regex"},
					"level": map[string]any{"type": "string", "enum": []string{"all", "error", "warning", "info", "debug"}},
					"scope": map[string]any{"type": "string", "enum": []string{"all", "projects", "sld"}},
					"tail":  map[string]any{"type": "integer", "description": "Tail lines per container (default 200)"},
				},
			},
		},
		{
			Name:        "get_failed_jobs",
			Description: "List failed background jobs and dead-letter queue entries for a project across SQL, Redis, and RabbitMQ.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
					"source":  map[string]any{"type": "string", "enum": []string{"all", "sql", "redis", "rabbitmq"}},
					"query":   map[string]any{"type": "string", "description": "Optional substring filter"},
				},
			},
		},
		{
			Name:        "retry_failed_job",
			Description: "Requeue a single failed SQL/BullMQ job (or all SQL failed jobs) for a project.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project":    map[string]any{"type": "string", "description": "Project ID, name, or folder"},
					"source":     map[string]any{"type": "string", "enum": []string{"sql", "redis"}},
					"source_ref": map[string]any{"type": "string", "description": "Required for redis (container:key)"},
					"id":         map[string]any{"type": "string"},
					"uuid":       map[string]any{"type": "string"},
					"all":        map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name:        "get_db_overview",
			Description: "Inspect a project's database servers, databases, sizes, active branch, and checkpoints.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
				},
			},
		},
		{
			Name:        "query_project_sql",
			Description: "Execute a safe read-only SQL query (SELECT, SHOW, DESCRIBE, or EXPLAIN only) inside a project's running database container.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project", "sql"},
				"properties": map[string]any{
					"project":   map[string]any{"type": "string", "description": "Project ID, name, or folder"},
					"sql":       map[string]any{"type": "string", "description": "Single read-only SQL statement"},
					"container": map[string]any{"type": "string", "description": "Optional DB container name"},
					"database":  map[string]any{"type": "string", "description": "Optional target database name"},
				},
			},
		},
		{
			Name:        "get_sql_profile",
			Description: "Analyze live SQL fingerprints, slow queries, missing indexes, and N+1 bursts for a project's database.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project ID, name, or folder"},
				},
			},
		},
		{
			Name:        "get_otel_traces",
			Description: "Inspect recent OpenTelemetry traces, root durations, error counts, and slow/DB spans captured by SLD's local OTLP collector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service": map[string]any{"type": "string", "description": "Optional service.name filter"},
					"limit":   map[string]any{"type": "integer", "description": "Max traces to return (default 20)"},
				},
			},
		},
		{
			Name:        "get_system_health",
			Description: "Get SLD system status, TLD, router/DNS state, installed plugins, active chaos rules, and mock routes.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
}

func mcpResourcesCatalog() []mcpResourceDef {
	return []mcpResourceDef{
		{
			URI:         "sld://projects",
			Name:        "SLD Workspace Projects",
			Description: "Live inventory of all discovered SLD projects and container states",
			MimeType:    "application/json",
		},
		{
			URI:         "sld://system",
			Name:        "SLD Control Plane System Status",
			Description: "Active TLD, workspaces, plugins, OTLP endpoint, and health status",
			MimeType:    "application/json",
		},
	}
}

func (s *Server) handleMCPConfig(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:2025"
	}
	baseURL := scheme + "://" + host
	mcpURL := baseURL + "/api/v2/mcp"
	containerName := "sld-app-1"
	if s.opts.Env != nil && s.opts.Env.ContainerName() != "" {
		containerName = s.opts.Env.ContainerName()
	}

	httpSnippet := map[string]any{
		"mcpServers": map[string]any{
			"supreme-local-dev": map[string]any{
				"url": mcpURL,
				"headers": map[string]string{
					"Authorization": "Bearer <YOUR_SLD_ADMIN_TOKEN>",
				},
			},
		},
	}
	stdioDockerSnippet := map[string]any{
		"mcpServers": map[string]any{
			"supreme-local-dev": map[string]any{
				"command": "docker",
				"args":    []string{"exec", "-i", "-e", "SLD_TOKEN=<YOUR_SLD_ADMIN_TOKEN>", containerName, "sld", "mcp"},
			},
		},
	}
	stdioHostSnippet := map[string]any{
		"mcpServers": map[string]any{
			"supreme-local-dev": map[string]any{
				"command": "sld",
				"args":    []string{"mcp"},
				"env": map[string]string{
					"SLD_URL":   baseURL,
					"SLD_TOKEN": "<YOUR_SLD_ADMIN_TOKEN>",
				},
			},
		},
	}

	httpJSON, _ := json.MarshalIndent(httpSnippet, "", "  ")
	dockerJSON, _ := json.MarshalIndent(stdioDockerSnippet, "", "  ")
	hostJSON, _ := json.MarshalIndent(stdioHostSnippet, "", "  ")

	tools := mcpToolsCatalog()
	writeJSON(w, http.StatusOK, map[string]any{
		"protocol_version": mcpProtocolVersion,
		"http_url":         mcpURL,
		"container_name":   containerName,
		"tools":            tools,
		"resources":        mcpResourcesCatalog(),
		"configs": map[string]string{
			"http":         string(httpJSON),
			"stdio_docker": string(dockerJSON),
			"stdio_host":   string(hostJSON),
		},
	})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32700, Message: "failed to read request"},
		})
		return
	}
	var req mcpRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusOK, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}
	// JSON-RPC notification (no ID or null ID, e.g. notifications/initialized).
	idStr := strings.TrimSpace(string(req.ID))
	if strings.HasPrefix(req.Method, "notifications/") && (idStr == "" || idStr == "null") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	resp := s.dispatchMCP(r.Context(), req)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) dispatchMCP(ctx context.Context, req mcpRPCRequest) mcpRPCResponse {
	ok := func(res any) mcpRPCResponse {
		return mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	}
	rpcErr := func(code int, msg string) mcpRPCResponse {
		return mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpRPCError{Code: code, Message: msg}}
	}

	switch req.Method {
	case "initialize":
		ver := s.opts.Version
		if ver == "" {
			ver = "dev"
		}
		return ok(map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "supreme-local-dev",
				"version": ver,
			},
		})
	case "ping":
		return ok(map[string]any{})
	case "tools/list":
		return ok(map[string]any{"tools": mcpToolsCatalog()})
	case "resources/list":
		return ok(map[string]any{"resources": mcpResourcesCatalog()})
	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErr(-32602, "invalid params")
		}
		txt, mime, err := s.readMCPResource(ctx, params.URI)
		if err != nil {
			return rpcErr(-32602, err.Error())
		}
		return ok(map[string]any{
			"contents": []map[string]any{
				{"uri": params.URI, "mimeType": mime, "text": txt},
			},
		})
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErr(-32602, "invalid tool call params")
		}
		if params.Arguments == nil {
			params.Arguments = map[string]any{}
		}
		payload, toolErr := s.callMCPTool(ctx, params.Name, params.Arguments)
		if toolErr != nil {
			return ok(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": toolErr.Error()}},
			})
		}
		pretty, _ := json.MarshalIndent(payload, "", "  ")
		return ok(map[string]any{
			"content":           []map[string]any{{"type": "text", "text": string(pretty)}},
			"structuredContent": payload,
		})
	default:
		return rpcErr(-32601, "method not found: "+req.Method)
	}
}

func (s *Server) readMCPResource(ctx context.Context, uri string) (string, string, error) {
	switch strings.TrimSpace(uri) {
	case "sld://projects":
		list, err := s.mcpListProjects(ctx, false)
		if err != nil {
			return "", "", err
		}
		raw, _ := json.MarshalIndent(list, "", "  ")
		return string(raw), "application/json", nil
	case "sld://system":
		info, err := s.mcpSystemHealth(ctx)
		if err != nil {
			return "", "", err
		}
		raw, _ := json.MarshalIndent(info, "", "  ")
		return string(raw), "application/json", nil
	default:
		return "", "", fmt.Errorf("unknown resource %q", uri)
	}
}

func (s *Server) resolveProjectRef(ctx context.Context, ref string) (string, string, error) {
	needle := strings.ToLower(strings.TrimSpace(ref))
	if needle == "" {
		return "", "", errors.New("project identifier is required")
	}
	if _, ok := s.lookup(ref); ok {
		return ref, ref, nil
	}
	scanned, err := s.scan(false)
	if err != nil {
		return "", "", err
	}
	for _, r := range scanned {
		ident, err := s.opts.Env.ProjectIdentity(r.Root)
		if err != nil {
			continue
		}
		folder := strings.ToLower(filepath.ToSlash(s.relFolder(r.Root)))
		if strings.ToLower(ident.ID) == needle || strings.ToLower(r.Name) == needle || folder == needle {
			return ident.ID, r.Root, nil
		}
	}
	return "", "", fmt.Errorf("project %q not found", ref)
}

func (s *Server) mcpListProjects(ctx context.Context, refresh bool) ([]ProjectView, error) {
	scanned, err := s.scan(refresh)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectView, 0, len(scanned))
	for _, r := range scanned {
		out = append(out, s.view(ctx, r))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func mcpArgString(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func mcpArgBool(args map[string]any, key string) bool {
	b, _ := args[key].(bool)
	return b
}

func mcpArgInt(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return fallback
}

var (
	mcpSQLCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/|--[^\r\n]*`)
	mcpSQLReadOnlyRe = regexp.MustCompile(`(?i)^(select|show|describe|desc|explain)\b`)
)

func validateReadOnlySQL(raw string) (string, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", errors.New("sql query is required")
	}
	// Trim trailing single semicolon.
	q = strings.TrimSpace(strings.TrimRight(q, "; \t\r\n"))
	// Reject PostgreSQL dollar-quoting ($$...$$ / $tag$...$tag$) and MySQL # line
	// comments which can confuse string-literal stripping across dialects.
	if strings.Contains(q, "$") && (strings.Contains(q, "$$") || regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*\$`).MatchString(q)) {
		return "", errors.New("dollar-quoted SQL literals are not allowed in read-only queries")
	}
	stripped := strings.TrimSpace(mcpSQLCommentRe.ReplaceAllString(q, " "))
	if stripped == "" {
		return "", errors.New("sql query is empty")
	}
	// Strip string literals before scanning for statement-chaining semicolons.
	noStrings := sqlSingleStrRe.ReplaceAllString(stripped, "''")
	noStrings = sqlDoubleStrRe.ReplaceAllString(noStrings, `""`)
	if strings.Contains(noStrings, ";") || strings.Contains(noStrings, "#") {
		return "", errors.New("multiple SQL statements or # comments are not allowed")
	}
	if !mcpSQLReadOnlyRe.MatchString(stripped) {
		return "", errors.New("only read-only SELECT, SHOW, DESCRIBE, or EXPLAIN queries are permitted via MCP")
	}
	lower := strings.ToLower(noStrings)
	if strings.HasPrefix(lower, "explain") && regexp.MustCompile(`\banalyze\b`).MatchString(lower) {
		return "", errors.New("EXPLAIN ANALYZE is not allowed in read-only queries")
	}
	if strings.Contains(lower, "into outfile") || strings.Contains(lower, "into dumpfile") {
		return "", errors.New("file export clauses are not allowed")
	}
	return q, nil
}

func (s *Server) callMCPTool(ctx context.Context, name string, args map[string]any) (any, error) {
	switch name {
	case "list_projects":
		list, err := s.mcpListProjects(ctx, mcpArgBool(args, "refresh"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"count": len(list), "projects": list}, nil

	case "get_project":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		resp := map[string]any{"project": s.view(ctx, p)}
		if raw, err := os.ReadFile(filepath.Join(p.Root, ".sld", "config.yaml")); err == nil {
			resp["config"] = string(raw)
		}
		return resp, nil

	case "control_project":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		action := strings.ToLower(mcpArgString(args, "action"))
		if action != "start" && action != "stop" && action != "restart" {
			return nil, fmt.Errorf("action must be start, stop, or restart (got %q)", action)
		}
		fn := s.projectActionFunc(p, action, false)
		if fn == nil {
			return nil, fmt.Errorf("unsupported action %q", action)
		}
		job, err := s.startProjectJob(pid, action, fn)
		if err != nil {
			return nil, err
		}
		view, _ := job.Snapshot(0)
		return map[string]any{"project_id": pid, "action": action, "job": view}, nil

	case "get_project_logs":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		containers, err := s.opts.Engine.ListProjectContainers(ctx, pid)
		if err != nil {
			return nil, err
		}
		if len(containers) == 0 {
			return nil, errors.New("project has no containers")
		}
		service := strings.ToLower(mcpArgString(args, "service"))
		var targetName string
		for _, c := range containers {
			if service != "" && (strings.EqualFold(c.Service, service) || strings.EqualFold(c.Name, service)) {
				targetName = c.Name
				break
			}
			if service == "" && targetName == "" && c.State == "running" {
				targetName = c.Name
			}
		}
		if targetName == "" && service == "" {
			targetName = containers[0].Name
		}
		if targetName == "" {
			return nil, fmt.Errorf("service %q not found in project", service)
		}
		tail := mcpArgInt(args, "tail", 120)
		if tail <= 0 || tail > 500 {
			tail = 120
		}
		rc, err := s.opts.Engine.ContainerLogs(ctx, targetName, container.LogsOptions{
			ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail), Timestamps: true,
		})
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		raw, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
		var buf bytes.Buffer
		if _, err := stdcopy.StdCopy(&buf, &buf, bytes.NewReader(raw)); err != nil || buf.Len() == 0 {
			buf.Reset()
			buf.Write(raw)
		}
		cleaned := ansiCSIRe.ReplaceAllString(buf.String(), "")
		return map[string]any{
			"container": targetName,
			"lines":     tail,
			"logs":      cleaned,
		}, nil

	case "search_logs":
		lvl := strings.ToLower(mcpArgString(args, "level"))
		if lvl == "all" {
			lvl = ""
		}
		scope := strings.ToLower(mcpArgString(args, "scope"))
		tail := mcpArgInt(args, "tail", 200)
		scanned, matches, err := s.searchContainerLogs(
			ctx,
			mcpArgString(args, "query"),
			mcpArgBool(args, "regex"),
			lvl,
			scope,
			tail,
			nil,
		)
		if err != nil {
			return nil, err
		}
		if len(matches) > 100 {
			matches = matches[:100]
		}
		return map[string]any{
			"containers_scanned": scanned,
			"returned":           len(matches),
			"matches":            matches,
		}, nil

	case "get_failed_jobs":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		srcFilter := strings.ToLower(mcpArgString(args, "source"))
		query := strings.ToLower(mcpArgString(args, "query"))
		hasArtisan := s.findArtisanContainer(ctx, p.Root) != ""
		sources := []FailedJobSource{}
		jobs := []FailedJobItem{}
		if srcFilter == "" || srcFilter == "all" || srcFilter == "sql" {
			ss, sj := s.inspectSQLFailedJobs(ctx, p.Root, hasArtisan, 50)
			sources = append(sources, ss...)
			jobs = append(jobs, sj...)
		}
		if srcFilter == "" || srcFilter == "all" || srcFilter == "redis" {
			rs, rj := s.inspectRedisFailedJobs(ctx, p.Root)
			sources = append(sources, rs...)
			jobs = append(jobs, rj...)
		}
		if srcFilter == "" || srcFilter == "all" || srcFilter == "rabbitmq" {
			qs, qj := s.inspectRabbitDLQ(ctx)
			sources = append(sources, qs...)
			jobs = append(jobs, qj...)
		}
		if query != "" {
			kept := jobs[:0]
			for _, j := range jobs {
				if strings.Contains(strings.ToLower(j.Queue+j.JobName+j.Payload+j.Exception), query) {
					kept = append(kept, j)
				}
			}
			jobs = kept
		}
		return map[string]any{"project_id": pid, "sources": sources, "jobs": jobs}, nil

	case "retry_failed_job":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		src := strings.ToLower(mcpArgString(args, "source"))
		if src == "" || src == "sql" {
			cn := s.findArtisanContainer(ctx, p.Root)
			if cn == "" {
				return nil, errors.New("no running Artisan container found")
			}
			target := "all"
			if !mcpArgBool(args, "all") {
				if u := mcpArgString(args, "uuid"); failedJobUUIDRe.MatchString(u) {
					target = u
				} else if idStr := mcpArgString(args, "id"); failedJobIntIDRe.MatchString(idStr) {
					target = idStr
				} else {
					return nil, errors.New("provide id, uuid, or all=true")
				}
			}
			out, err := s.execArtisanInContainer(ctx, p.Root, cn, "queue:retry", target)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "output": strings.TrimSpace(out)}, nil
		}
		return nil, fmt.Errorf("use dashboard UI for %q retries (requires source_ref)", src)

	case "get_db_overview":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		servers, envDB := s.projectDBServers(ctx, p.Root)
		for _, srv := range servers {
			if srv.State == "running" {
				_ = s.loadDatabases(ctx, srv, envDB)
			}
		}
		return map[string]any{
			"project_id":  pid,
			"servers":     servers,
			"checkpoints": s.listCheckpoints(pid),
		}, nil

	case "query_project_sql":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		sqlStr, err := validateReadOnlySQL(mcpArgString(args, "sql"))
		if err != nil {
			return nil, err
		}
		wantRef := ""
		if c := mcpArgString(args, "container"); c != "" {
			wantRef = c + ":" + mcpArgString(args, "database")
		} else if d := mcpArgString(args, "database"); d != "" {
			wantRef = ":" + d
		}
		srv, dbName, err := s.resolveSQLSourceRef(ctx, p.Root, wantRef)
		if err != nil {
			return nil, err
		}
		roSQL := sqlStr
		if srv.Engine == "postgres" {
			roSQL = "BEGIN TRANSACTION READ ONLY; " + sqlStr + "; ROLLBACK;"
		} else if srv.Engine == "mysql" || srv.Engine == "mariadb" {
			roSQL = "SET SESSION TRANSACTION READ ONLY; " + sqlStr + ";"
		}
		out, err := s.dbQueryInDB(ctx, srv, dbName, roSQL)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"container": srv.Container,
			"engine":    srv.Engine,
			"database":  dbName,
			"output":    strings.TrimSpace(out),
		}, nil

	case "get_sql_profile":
		pid, _, err := s.resolveProjectRef(ctx, mcpArgString(args, "project"))
		if err != nil {
			return nil, err
		}
		p, ok := s.lookup(pid)
		if !ok {
			return nil, errors.New("project not found")
		}
		return s.collectSQLProfile(ctx, pid, p.Root), nil

	case "get_otel_traces":
		limit := mcpArgInt(args, "limit", 20)
		return s.otel.list(mcpArgString(args, "service"), limit), nil

	case "get_system_health":
		return s.mcpSystemHealth(ctx)

	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func (s *Server) mcpSystemHealth(ctx context.Context) (map[string]any, error) {
	services, _ := s.infraServices(ctx)
	projects, _ := s.mcpListProjects(ctx, false)
	running := 0
	for _, p := range projects {
		if p.Status == "running" || p.Status == "partial" {
			running++
		}
	}
	var chaosCount, mockCount int
	if s.chaos != nil {
		s.chaos.mu.Lock()
		chaosCount = len(s.chaos.rules)
		s.chaos.mu.Unlock()
	}
	if s.mocks != nil {
		s.mocks.mu.Lock()
		mockCount = len(s.mocks.routes)
		s.mocks.mu.Unlock()
	}
	return map[string]any{
		"tld":              config.DefaultTLD(),
		"services":         services,
		"projects_total":   len(projects),
		"projects_running": running,
		"chaos_rules":      chaosCount,
		"mock_routes":      mockCount,
	}, nil
}
