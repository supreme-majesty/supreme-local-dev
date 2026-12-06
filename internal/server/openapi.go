package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

const maxOpenAPISpecBytes = 4 << 20 // 4 MiB

// OpenAPIEndpoint is one parsed operation from an OpenAPI 3.x or Swagger 2.0 spec.
type OpenAPIEndpoint struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	Summary     string   `json:"summary,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	OperationID string   `json:"operation_id,omitempty"`
	Deprecated  bool     `json:"deprecated,omitempty"`
	SampleBody  string   `json:"sample_body,omitempty"`
}

// OpenAPIDiscovery is returned by GET /api/v2/projects/{id}/openapi.
type OpenAPIDiscovery struct {
	Found       bool              `json:"found"`
	Source      string            `json:"source,omitempty"`
	SpecVersion string            `json:"spec_version,omitempty"`
	Title       string            `json:"title,omitempty"`
	Version     string            `json:"version,omitempty"`
	Description string            `json:"description,omitempty"`
	BasePath    string            `json:"base_path,omitempty"`
	Host        string            `json:"host,omitempty"`
	Scheme      string            `json:"scheme,omitempty"`
	Endpoints   []OpenAPIEndpoint `json:"endpoints"`
	Error       string            `json:"error,omitempty"`
}

var openAPICandidateFiles = []string{
	"openapi.yaml",
	"openapi.yml",
	"openapi.json",
	"swagger.yaml",
	"swagger.yml",
	"swagger.json",
	"docs/openapi.yaml",
	"docs/openapi.yml",
	"docs/openapi.json",
	"docs/swagger.yaml",
	"docs/swagger.json",
	"public/openapi.yaml",
	"public/openapi.json",
	"public/swagger.json",
	"public/docs/openapi.yaml",
	"public/docs/api-docs.json",
	"storage/api-docs/api-docs.json",
	"api/openapi.yaml",
	"api/openapi.json",
	"spec/openapi.yaml",
	"spec/openapi.json",
}

var openAPILivePaths = []string{
	"/openapi.json",
	"/openapi.yaml",
	"/swagger.json",
	"/docs/api-docs.json",
	"/api/docs.json",
}

var openAPIHTTPMethods = []string{"get", "post", "put", "patch", "delete", "head", "options"}

func (s *Server) registerOpenAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/openapi", s.handleProjectOpenAPI)
}

func (s *Server) handleProjectOpenAPI(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	probeLive := queryBoolDefault(r, "probe_live", false)

	hosts := preferredProjectHosts(p.AppList)
	primaryHost := ""
	if len(hosts) > 0 {
		primaryHost = hosts[0]
	}
	scheme := "http"
	if p.TLS {
		scheme = "https"
	}

	// 1. Check well-known spec files inside the project directory.
	for _, rel := range openAPICandidateFiles {
		abs, err := resolveInProject(p.Root, rel, false)
		if err != nil {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || st.IsDir() || st.Size() == 0 || st.Size() > maxOpenAPISpecBytes {
			continue
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		disc, ok := parseOpenAPISpec(raw, rel, primaryHost, scheme)
		if ok {
			writeJSON(w, http.StatusOK, disc)
			return
		}
	}

	// 2. Optionally probe live spec URLs via the SLD router across all project app domains.
	if probeLive && len(hosts) > 0 {
		for _, h := range hosts {
			if disc, ok := s.probeLiveOpenAPI(r.Context(), h, scheme); ok {
				writeJSON(w, http.StatusOK, disc)
				return
			}
		}
	}

	writeJSON(w, http.StatusOK, OpenAPIDiscovery{
		Found:     false,
		Host:      primaryHost,
		Scheme:    scheme,
		Endpoints: []OpenAPIEndpoint{},
	})
}

func preferredProjectHosts(apps []v2.AppInfo) []string {
	var apiHosts, otherHosts []string
	seen := map[string]bool{}
	for _, a := range apps {
		d := strings.TrimSpace(a.Domain)
		if d == "" || seen[strings.ToLower(d)] {
			continue
		}
		seen[strings.ToLower(d)] = true
		lowerName := strings.ToLower(a.Name)
		lowerDom := strings.ToLower(d)
		if lowerName == "api" || lowerName == "backend" || strings.HasPrefix(lowerDom, "api.") {
			apiHosts = append(apiHosts, d)
		} else {
			otherHosts = append(otherHosts, d)
		}
	}
	return append(apiHosts, otherHosts...)
}

func (s *Server) probeLiveOpenAPI(ctx context.Context, host, scheme string) (OpenAPIDiscovery, bool) {
	bases := s.replayRouterBases()
	client := &http.Client{Timeout: 2 * time.Second}
	for _, base := range bases {
		for _, specPath := range openAPILivePaths {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+specPath, nil)
			if err != nil {
				continue
			}
			req.Host = host
			req.Header.Set("Accept", "application/json, application/yaml, text/yaml, */*")
			if scheme == "https" {
				req.Header.Set("X-Forwarded-Proto", "https")
			}
			resp, err := client.Do(req)
			if err != nil {
				break // this base is unreachable; try next base
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPISpecBytes))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if disc, ok := parseOpenAPISpec(raw, scheme+"://"+host+specPath, host, scheme); ok {
					return disc, true
				}
			}
		}
	}
	return OpenAPIDiscovery{}, false
}

func parseOpenAPISpec(raw []byte, source, host, scheme string) (OpenAPIDiscovery, bool) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return OpenAPIDiscovery{}, false
		}
	}
	if doc == nil {
		return OpenAPIDiscovery{}, false
	}
	specVer := strVal(doc["openapi"])
	if specVer == "" {
		specVer = strVal(doc["swagger"])
	}
	pathsMap := asStringMap(doc["paths"])
	if specVer == "" && len(pathsMap) == 0 {
		return OpenAPIDiscovery{}, false
	}

	disc := OpenAPIDiscovery{
		Found:       true,
		Source:      source,
		SpecVersion: specVer,
		Host:        host,
		Scheme:      scheme,
		Endpoints:   []OpenAPIEndpoint{},
	}

	if info := asStringMap(doc["info"]); info != nil {
		disc.Title = strVal(info["title"])
		disc.Version = strVal(info["version"])
		disc.Description = strVal(info["description"])
	}

	// Base path (Swagger 2.0 basePath or first OpenAPI 3.x server path).
	basePath := strings.TrimRight(strVal(doc["basePath"]), "/")
	if basePath == "" {
		if servers, ok := doc["servers"].([]any); ok && len(servers) > 0 {
			if first := asStringMap(servers[0]); first != nil {
				if rawURL := strVal(first["url"]); rawURL != "" {
					if u, err := url.Parse(rawURL); err == nil && u.Path != "" && u.Path != "/" {
						basePath = strings.TrimRight(u.Path, "/")
					}
				}
			}
		}
	}
	disc.BasePath = basePath

	for rawPath, itemAny := range pathsMap {
		item := asStringMap(itemAny)
		if item == nil {
			continue
		}
		fullPath := rawPath
		if basePath != "" && !strings.HasPrefix(rawPath, basePath+"/") && rawPath != basePath {
			if strings.HasPrefix(rawPath, "/") {
				fullPath = basePath + rawPath
			} else {
				fullPath = basePath + "/" + rawPath
			}
		}
		for _, m := range openAPIHTTPMethods {
			op := asStringMap(item[m])
			if op == nil {
				continue
			}
			ep := OpenAPIEndpoint{
				Method:      strings.ToUpper(m),
				Path:        fullPath,
				Summary:     strVal(op["summary"]),
				Description: strVal(op["description"]),
				OperationID: strVal(op["operationId"]),
			}
			if dep, ok := op["deprecated"].(bool); ok {
				ep.Deprecated = dep
			}
			if rawTags, ok := op["tags"].([]any); ok {
				for _, t := range rawTags {
					if ts := strVal(t); ts != "" {
						ep.Tags = append(ep.Tags, ts)
					}
				}
			}
			ep.SampleBody = extractSampleJSONBody(doc, op)
			disc.Endpoints = append(disc.Endpoints, ep)
		}
	}

	sort.Slice(disc.Endpoints, func(i, j int) bool {
		if disc.Endpoints[i].Path != disc.Endpoints[j].Path {
			return disc.Endpoints[i].Path < disc.Endpoints[j].Path
		}
		return disc.Endpoints[i].Method < disc.Endpoints[j].Method
	})

	// Sanity check: keep reasonable response size if huge spec.
	if len(disc.Endpoints) > 300 {
		disc.Endpoints = disc.Endpoints[:300]
	}
	// Clean filepath separator on Windows.
	disc.Source = filepath.ToSlash(disc.Source)
	return disc, true
}

func resolveOpenAPIRef(doc, node map[string]any, depth int) map[string]any {
	cur := node
	for step := 0; step < 6 && cur != nil; step++ {
		ref := strVal(cur["$ref"])
		if !strings.HasPrefix(ref, "#/") {
			break
		}
		parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
		var target any = doc
		for _, p := range parts {
			key := strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
			m := asStringMap(target)
			if m == nil {
				target = nil
				break
			}
			target = m[key]
		}
		next := asStringMap(target)
		if next == nil || depth > 6 {
			break
		}
		cur = next
	}
	return cur
}

func extractSampleJSONBody(doc, op map[string]any) string {
	// 1. OpenAPI 3.x requestBody
	if rb := resolveOpenAPIRef(doc, asStringMap(op["requestBody"]), 0); rb != nil {
		if content := asStringMap(rb["content"]); content != nil {
			var media map[string]any
			for k, v := range content {
				if strings.Contains(strings.ToLower(k), "json") {
					media = asStringMap(v)
					break
				}
			}
			if media != nil {
				if ex, ok := media["example"]; ok && ex != nil {
					if b, err := json.MarshalIndent(ex, "", "  "); err == nil {
						return string(b)
					}
				}
				if schema := asStringMap(media["schema"]); schema != nil {
					if sample := sampleFromSchema(doc, schema, 0); sample != nil {
						if b, err := json.MarshalIndent(sample, "", "  "); err == nil {
							return string(b)
						}
					}
				}
			}
		}
	}

	// 2. Swagger 2.0 parameters with in == "body"
	if params, ok := op["parameters"].([]any); ok {
		for _, rawParam := range params {
			param := resolveOpenAPIRef(doc, asStringMap(rawParam), 0)
			if param == nil || strVal(param["in"]) != "body" {
				continue
			}
			if schema := asStringMap(param["schema"]); schema != nil {
				if sample := sampleFromSchema(doc, schema, 0); sample != nil {
					if b, err := json.MarshalIndent(sample, "", "  "); err == nil {
						return string(b)
					}
				}
			}
		}
	}
	return ""
}

func sampleFromSchema(doc, schema map[string]any, depth int) any {
	schema = resolveOpenAPIRef(doc, schema, depth)
	if schema == nil || depth > 4 {
		return nil
	}
	if ex, ok := schema["example"]; ok && ex != nil {
		return ex
	}
	if def, ok := schema["default"]; ok && def != nil {
		return def
	}
	if allOf, ok := schema["allOf"].([]any); ok && len(allOf) > 0 {
		merged := map[string]any{}
		for _, sub := range allOf {
			if m, ok := sampleFromSchema(doc, asStringMap(sub), depth+1).(map[string]any); ok {
				for k, v := range m {
					merged[k] = v
				}
			}
		}
		if len(merged) > 0 {
			return merged
		}
	}
	if props := asStringMap(schema["properties"]); len(props) > 0 {
		out := map[string]any{}
		for k, v := range props {
			out[k] = sampleFromSchema(doc, asStringMap(v), depth+1)
		}
		return out
	}
	switch strVal(schema["type"]) {
	case "string":
		if enum, ok := schema["enum"].([]any); ok && len(enum) > 0 {
			return enum[0]
		}
		if strVal(schema["format"]) == "email" {
			return "user@example.test"
		}
		return "string"
	case "integer":
		return 1
	case "number":
		return 1.5
	case "boolean":
		return true
	case "array":
		if items := asStringMap(schema["items"]); items != nil {
			return []any{sampleFromSchema(doc, items, depth+1)}
		}
		return []any{}
	case "object":
		return map[string]any{}
	}
	return nil
}

func asStringMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

