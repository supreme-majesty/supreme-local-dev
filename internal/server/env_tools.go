package server

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

var secretEnvKeyRe = regexp.MustCompile(`(?i)(secret|password|passwd|pass|pwd|token|key|private|credential|auth|cert|webhook|dsn|salt)`)

// sanitizeEnvValue redacts secret values and strips embedded passwords from
// connection URLs (e.g. DATABASE_URL, REDIS_URL) before writing .env.example
// or saved blueprints.
func sanitizeEnvValue(key, val string) string {
	if secretEnvKeyRe.MatchString(key) {
		return ""
	}
	if strings.Contains(val, "://") {
		if u, err := url.Parse(val); err == nil && u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				if user := u.User.Username(); user != "" {
					u.User = url.User(user)
				} else {
					u.User = nil
				}
				return u.String()
			}
		}
	}
	return val
}

type envDiffItem struct {
	Key          string `json:"key"`
	ExampleValue string `json:"example_value,omitempty"`
}

type envDiffResponse struct {
	HasEnv       bool          `json:"has_env"`
	HasExample   bool          `json:"has_example"`
	MissingInEnv []envDiffItem `json:"missing_in_env"`
	ExtraInEnv   []string      `json:"extra_in_env"`
}

func computeEnvDiff(envVars, exampleVars []envVar, hasEnv, hasExample bool) envDiffResponse {
	resp := envDiffResponse{
		HasEnv:       hasEnv,
		HasExample:   hasExample,
		MissingInEnv: []envDiffItem{},
		ExtraInEnv:   []string{},
	}
	envKeys := map[string]bool{}
	for _, v := range envVars {
		envKeys[v.Key] = true
	}
	exKeys := map[string]bool{}
	for _, v := range exampleVars {
		exKeys[v.Key] = true
		if !envKeys[v.Key] {
			resp.MissingInEnv = append(resp.MissingInEnv, envDiffItem{
				Key:          v.Key,
				ExampleValue: v.Value,
			})
		}
	}
	for _, v := range envVars {
		if !exKeys[v.Key] {
			resp.ExtraInEnv = append(resp.ExtraInEnv, v.Key)
		}
	}
	return resp
}

func readProjectEnvVars(root, name string) ([]envVar, []byte, bool, error) {
	p, err := resolveInProject(root, name, false)
	if err != nil {
		return nil, nil, false, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	return parseEnv(data), data, true, nil
}

// handleEnvDiff compares .env and .env.example so the dashboard can highlight
// drift (missing keys in .env or undocumented keys not in .env.example).
func (s *Server) handleEnvDiff(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	envVars, _, hasEnv, err := readProjectEnvVars(root, ".env")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	exVars, _, hasEx, err := readProjectEnvVars(root, ".env.example")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, computeEnvDiff(envVars, exVars, hasEnv, hasEx))
}

// handleEnvSync syncs missing keys between .env and .env.example.
// direction="from_example" appends keys missing from .env using .env.example values.
// direction="to_example" appends keys missing from .env.example, blanking values of secret-looking keys.
func (s *Server) handleEnvSync(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		Direction string `json:"direction"`
	}
	if err := decodeBody(r, 4096, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	envVars, envRaw, hasEnv, err := readProjectEnvVars(root, ".env")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	exVars, exRaw, hasEx, err := readProjectEnvVars(root, ".env.example")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var targetName string
	var targetRaw []byte
	var merged []envVar
	added := 0

	switch body.Direction {
	case "from_example":
		if !hasEx {
			writeError(w, http.StatusNotFound, ".env.example does not exist in this project")
			return
		}
		targetName = ".env"
		targetRaw = envRaw
		merged = append([]envVar(nil), envVars...)
		have := map[string]bool{}
		for _, v := range envVars {
			have[v.Key] = true
		}
		for _, v := range exVars {
			if !have[v.Key] {
				merged = append(merged, v)
				added++
			}
		}
	case "to_example":
		if !hasEnv {
			writeError(w, http.StatusNotFound, ".env does not exist in this project")
			return
		}
		targetName = ".env.example"
		targetRaw = exRaw
		merged = append([]envVar(nil), exVars...)
		have := map[string]bool{}
		for _, v := range exVars {
			have[v.Key] = true
		}
		for _, v := range envVars {
			if !have[v.Key] {
				merged = append(merged, envVar{Key: v.Key, Value: sanitizeEnvValue(v.Key, v.Value)})
				added++
			}
		}
	default:
		writeError(w, http.StatusBadRequest, "direction must be 'from_example' or 'to_example'")
		return
	}

	if added == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"target": targetName, "added": 0})
		return
	}
	targetPath, err := resolveInProject(root, targetName, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(targetRaw) > 0 {
		if err := s.backupEnv(r.PathValue("id"), targetName, targetRaw); err != nil {
			writeError(w, http.StatusInternalServerError, "backup failed: "+err.Error())
			return
		}
	}
	if err := s.writeProjectFile(r.Context(), root, targetPath, updateEnv(targetRaw, merged)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"target": targetName, "added": added})
}

// handleEnvInjectPlugin upserts a plugin's live .env snippet into a project's
// env file (default ".env"), taking an automatic backup first.
func (s *Server) handleEnvInjectPlugin(w http.ResponseWriter, r *http.Request) {
	root, ok := s.projectRoot(w, r)
	if !ok {
		return
	}
	var body struct {
		PluginID string `json:"plugin_id"`
		Name     string `json:"name"`
	}
	if err := decodeBody(r, 4096, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, found := findPlugin(strings.TrimSpace(body.PluginID))
	if !found {
		writeError(w, http.StatusNotFound, "unknown plugin: "+body.PluginID)
		return
	}
	targetName := strings.TrimSpace(body.Name)
	if targetName == "" {
		targetName = ".env"
	}
	if !slices.Contains(envFileNames, targetName) {
		writeError(w, http.StatusBadRequest, "unknown env file "+targetName)
		return
	}

	// Render the snippet using the plugin's live reachable host & HTTPS scheme.
	c, _ := s.pluginContainer(r.Context(), p)
	serviceHost := "sld-plugin-" + p.ID
	if c != nil && c.Labels[pluginLabel] == "" {
		serviceHost = "host.docker.internal"
	}
	https := false
	if c != nil && p.UIPort > 0 && c.Labels["traefik.enable"] == "true" {
		https = c.Labels["traefik.http.routers.sld-plugin-"+p.ID+"-secure.tls"] == "true"
	} else if c == nil && p.UIPort > 0 {
		if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil && certMgr.HasCA() {
			https = true
		}
	}
	scheme, routerPort := "http", s.opts.Env.HTTPPort()
	if https {
		scheme, routerPort = "https", s.opts.Env.HTTPSPort()
	}
	snippetVars := parseEnv([]byte(pluginEnvFor(p, serviceHost, scheme, routerPort)))
	if len(snippetVars) == 0 {
		writeError(w, http.StatusBadRequest, "plugin has no .env snippet")
		return
	}

	existingVars, raw, hasExisting, err := readProjectEnvVars(root, targetName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	idx := map[string]int{}
	merged := make([]envVar, len(existingVars))
	copy(merged, existingVars)
	for i, v := range merged {
		idx[v.Key] = i
	}
	keys := make([]string, 0, len(snippetVars))
	for _, sv := range snippetVars {
		keys = append(keys, sv.Key)
		if pos, exists := idx[sv.Key]; exists {
			merged[pos].Value = sv.Value
		} else {
			idx[sv.Key] = len(merged)
			merged = append(merged, sv)
		}
	}

	targetPath, err := resolveInProject(root, targetName, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hasExisting {
		if err := s.backupEnv(r.PathValue("id"), targetName, raw); err != nil {
			writeError(w, http.StatusInternalServerError, "backup failed: "+err.Error())
			return
		}
	}
	if err := s.writeProjectFile(r.Context(), root, targetPath, updateEnv(raw, merged)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"target": targetName,
		"plugin": p.ID,
		"keys":   keys,
	})
}

