package server

// Per-project runtime controls: switch an app's runtime version (PHP 8.1-8.5,
// Node 18-24, Python 3.10-3.13, etc.) or toggle PHP Xdebug directly from the
// dashboard, updating .sld/config.yaml while preserving comments and
// reconciling running containers automatically.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
)

func (s *Server) registerRuntimeSettings(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/runtime", s.handleGetRuntime)
	mux.HandleFunc("PUT /api/v2/projects/{id}/runtime", s.handlePutRuntime)
	mux.HandleFunc("GET /api/v2/projects/{id}/profile-files/{name}", s.handleDownloadProfileFile)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/profile-files/{name}", s.handleDeleteProfileFile)
}

type profileFileInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

type appRuntimeView struct {
	Name                   string            `json:"name"`
	Runtime                string            `json:"runtime"`
	Version                string            `json:"version,omitempty"`
	Xdebug                 bool              `json:"xdebug"`
	DebugMode              string            `json:"debug_mode"` // off | debug | profile
	DebugPort              int               `json:"debug_port,omitempty"`
	Memory                 string            `json:"memory,omitempty"`
	CPUs                   float64           `json:"cpus,omitempty"`
	PHPIni                 map[string]string `json:"php_ini,omitempty"`
	PHPExtensions          []string          `json:"php_extensions,omitempty"`
	AvailablePHPExtensions []string          `json:"available_php_extensions,omitempty"`
	SupportsVersion        bool              `json:"supports_version"`
	SupportsXdebug         bool              `json:"supports_xdebug"`
	SupportsDebug          bool              `json:"supports_debug"`
	SupportsProfile        bool              `json:"supports_profile"`
	SupportsLimits         bool              `json:"supports_limits"`
	Versions               []string          `json:"versions,omitempty"`
	HostPath               string            `json:"host_path,omitempty"`
}

var allowedPHPIniKeys = map[string]bool{
	"memory_limit":                    true,
	"upload_max_filesize":             true,
	"post_max_size":                   true,
	"max_execution_time":              true,
	"max_input_time":                  true,
	"max_input_vars":                  true,
	"display_errors":                  true,
	"error_reporting":                 true,
	"date.timezone":                   true,
	"opcache.enable":                  true,
	"opcache.memory_consumption":      true,
	"opcache.interned_strings_buffer": true,
	"opcache.max_accelerated_files":   true,
	"opcache.validate_timestamps":     true,
	"opcache.revalidate_freq":         true,
	"opcache.enable_file_override":    true,
	"realpath_cache_size":             true,
	"realpath_cache_ttl":              true,
}

var commonPHPExtensions = []string{
	"redis", "imagick", "gd", "intl", "bcmath", "zip", "soap", "exif",
	"pcntl", "sockets", "opcache", "pdo_mysql", "pdo_pgsql", "mongodb", "amqp", "swoole",
}

var phpExtNameRe = regexp.MustCompile(`^[a-z0-9_]{2,32}$`)

func versionsForRuntime(rt string) []string {
	switch rt {
	case config.RuntimePHP:
		return append([]string(nil), config.SupportedPHPVersions...)
	case config.RuntimeNode:
		return []string{"18", "20", "22", "24"}
	case config.RuntimePython:
		return []string{"3.10", "3.11", "3.12", "3.13"}
	case config.RuntimeRuby:
		return []string{"3.1", "3.2", "3.3", "3.4"}
	case config.RuntimeGo:
		return []string{"1.22", "1.23", "1.24", "1.25"}
	default:
		return nil
	}
}

func (s *Server) buildRuntimeViews(root string, cfg *config.Config) []appRuntimeView {
	out := make([]appRuntimeView, 0, len(cfg.Apps))
	for _, app := range cfg.Apps {
		versions := versionsForRuntime(app.Runtime)
		// If the project already specifies a custom tag (e.g. "22-alpine"), include it in the dropdown.
		if app.Version != "" && len(versions) > 0 {
			found := false
			for _, v := range versions {
				if v == app.Version {
					found = true
					break
				}
			}
			if !found {
				versions = append([]string{app.Version}, versions...)
			}
		}
		appDir := root
		if app.Path != "" && app.Path != "." {
			appDir = filepath.Join(root, filepath.FromSlash(app.Path))
		}
		hostPath := appDir
		if s.opts.Env.InContainer() {
			if hp, err := s.opts.Env.HostPath(appDir); err == nil {
				hostPath = hp
			}
		}
		effectiveVersion := app.Version
		if effectiveVersion == "" {
			if app.Runtime == config.RuntimePHP {
				effectiveVersion = "8.3"
			} else if def := config.DefaultVersions[app.Runtime]; def != "" {
				effectiveVersion = def
			}
		}
		supportsLimits := app.Runtime != config.RuntimeProxy && app.Runtime != config.RuntimeCompose
		dbgMode := app.EffectiveDebugMode()
		if dbgMode == "" {
			dbgMode = "off"
		}
		supportsDebug := app.Runtime == config.RuntimePHP || app.Runtime == config.RuntimeNode || app.Runtime == config.RuntimePython || app.Runtime == config.RuntimeGo
		var availExts []string
		if app.Runtime == config.RuntimePHP {
			availExts = commonPHPExtensions
		}
		out = append(out, appRuntimeView{
			Name:                   app.Name,
			Runtime:                app.Runtime,
			Version:                effectiveVersion,
			Xdebug:                 app.Runtime == config.RuntimePHP && (app.Xdebug || dbgMode != "off"),
			DebugMode:              dbgMode,
			DebugPort:              app.EffectiveDebugPort(),
			Memory:                 app.Memory,
			CPUs:                   app.CPUs,
			PHPIni:                 app.PHPIni,
			PHPExtensions:          app.PHPExtensions,
			AvailablePHPExtensions: availExts,
			SupportsVersion:        len(versions) > 0,
			SupportsXdebug:         app.Runtime == config.RuntimePHP,
			SupportsDebug:          supportsDebug,
			SupportsProfile:        supportsDebug,
			SupportsLimits:         supportsLimits,
			Versions:               versions,
			HostPath:               hostPath,
		})
	}
	return out
}

func listProjectProfileFiles(root string) []profileFileInfo {
	dir := filepath.Join(root, ".sld", "profiles")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []profileFileInfo{}
	}
	out := make([]profileFileInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, profileFileInfo{
			Name:      e.Name(),
			Size:      info.Size(),
			UpdatedAt: info.ModTime().UTC(),
		})
	}
	return out
}

func (s *Server) handleGetRuntime(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	cfg, err := config.LoadFromFile(p.Root)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "apps": []appRuntimeView{}, "profile_files": []profileFileInfo{}})
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":    true,
		"apps":          s.buildRuntimeViews(p.Root, cfg),
		"profile_files": listProjectProfileFiles(p.Root),
	})
}

func (s *Server) resolveProfileFile(root, name string) (string, error) {
	clean := filepath.Base(strings.TrimSpace(name))
	if clean == "" || clean == "." || clean == ".." || clean != name || strings.ContainsAny(clean, `/\"'`+"\r\n\x00") {
		return "", errors.New("invalid profile filename")
	}
	dir := filepath.Join(root, ".sld", "profiles")
	full := filepath.Join(dir, clean)
	if !within(dir, full) {
		return "", errors.New("profile path escapes .sld/profiles")
	}
	return full, nil
}

func (s *Server) handleDownloadProfileFile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	full, err := s.resolveProfileFile(p.Root, r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if fi, err := os.Lstat(full); err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusNotFound, "profile file not found")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(full)}))
	http.ServeFile(w, r, full)
}

func (s *Server) handleDeleteProfileFile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	full, err := s.resolveProfileFile(p.Root, r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := os.Remove(full); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "profile file not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": filepath.Base(full)})
}

func setAppRuntimeYAML(data []byte, appName string, version *string, xdebug *bool, debugMode *string, debugPort *int, memory *string, cpus *float64, phpIni *map[string]string, phpExtensions *[]string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML configuration: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the config is not a YAML mapping")
	}
	root := doc.Content[0]

	var appsNode *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "apps" {
			appsNode = root.Content[i+1]
			break
		}
	}
	if appsNode == nil || appsNode.Kind != yaml.MappingNode {
		return nil, errors.New("config has no apps mapping (v1 configs must be saved as v2 first)")
	}

	var appNode *yaml.Node
	for i := 0; i+1 < len(appsNode.Content); i += 2 {
		if appsNode.Content[i].Value == appName {
			appNode = appsNode.Content[i+1]
			break
		}
	}
	if appNode == nil || appNode.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("app %q not found in config", appName)
	}

	setScalar := func(key, tag, val string) {
		for i := 0; i+1 < len(appNode.Content); i += 2 {
			if appNode.Content[i].Value == key {
				appNode.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: val}
				return
			}
		}
		appNode.Content = append(appNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: val},
		)
	}
	delKey := func(key string) {
		for i := 0; i+1 < len(appNode.Content); i += 2 {
			if appNode.Content[i].Value == key {
				appNode.Content = append(appNode.Content[:i], appNode.Content[i+2:]...)
				return
			}
		}
	}

	if version != nil {
		v := strings.TrimSpace(*version)
		if v == "" {
			delKey("version")
		} else {
			setScalar("version", "!!str", v)
		}
	}
	if xdebug != nil {
		if *xdebug {
			setScalar("xdebug", "!!bool", "true")
		} else {
			delKey("xdebug")
			if debugMode == nil {
				delKey("debug_mode")
			}
		}
	}
	if debugMode != nil {
		dm := strings.ToLower(strings.TrimSpace(*debugMode))
		if dm == "" || dm == "off" {
			delKey("debug_mode")
			delKey("xdebug")
		} else {
			setScalar("debug_mode", "!!str", dm)
		}
	}
	if debugPort != nil {
		if *debugPort <= 0 {
			delKey("debug_port")
		} else {
			setScalar("debug_port", "!!int", strconv.Itoa(*debugPort))
		}
	}
	if memory != nil {
		m := strings.TrimSpace(*memory)
		if m == "" {
			delKey("memory")
		} else {
			setScalar("memory", "!!str", m)
		}
	}
	if cpus != nil {
		if *cpus <= 0 {
			delKey("cpus")
		} else {
			setScalar("cpus", "!!float", strconv.FormatFloat(*cpus, 'f', -1, 64))
		}
	}
	if phpIni != nil {
		if len(*phpIni) == 0 {
			delKey("php_ini")
		} else {
			mapNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			keys := make([]string, 0, len(*phpIni))
			for k := range *phpIni {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := strings.TrimSpace((*phpIni)[k])
				if v == "" {
					continue
				}
				mapNode.Content = append(mapNode.Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v},
				)
			}
			if len(mapNode.Content) == 0 {
				delKey("php_ini")
			} else {
				replaced := false
				for i := 0; i+1 < len(appNode.Content); i += 2 {
					if appNode.Content[i].Value == "php_ini" {
						appNode.Content[i+1] = mapNode
						replaced = true
						break
					}
				}
				if !replaced {
					appNode.Content = append(appNode.Content,
						&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "php_ini"},
						mapNode,
					)
				}
			}
		}
	}
	if phpExtensions != nil {
		if len(*phpExtensions) == 0 {
			delKey("php_extensions")
		} else {
			seqNode := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for _, ext := range *phpExtensions {
				seqNode.Content = append(seqNode.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ext})
			}
			replaced := false
			for i := 0; i+1 < len(appNode.Content); i += 2 {
				if appNode.Content[i].Value == "php_extensions" {
					appNode.Content[i+1] = seqNode
					replaced = true
					break
				}
			}
			if !replaced {
				appNode.Content = append(appNode.Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "php_extensions"},
					seqNode,
				)
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func (s *Server) handlePutRuntime(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		App           string             `json:"app"`
		Version       *string            `json:"version"`
		Xdebug        *bool              `json:"xdebug"`
		DebugMode     *string            `json:"debug_mode"`
		DebugPort     *int               `json:"debug_port"`
		Memory        *string            `json:"memory"`
		CPUs          *float64           `json:"cpus"`
		PHPIni        *map[string]string `json:"php_ini"`
		PHPExtensions *[]string          `json:"php_extensions"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.App = strings.TrimSpace(req.App)
	if req.App == "" {
		writeError(w, http.StatusBadRequest, "app is required")
		return
	}
	if req.Version == nil && req.Xdebug == nil && req.DebugMode == nil && req.DebugPort == nil && req.Memory == nil && req.CPUs == nil && req.PHPIni == nil && req.PHPExtensions == nil {
		writeError(w, http.StatusBadRequest, "version, xdebug, debug_mode, debug_port, memory, cpus, php_ini, or php_extensions must be provided")
		return
	}
	if req.DebugMode != nil {
		dm := strings.ToLower(strings.TrimSpace(*req.DebugMode))
		if dm != "" && dm != "off" && dm != "debug" && dm != "profile" {
			writeError(w, http.StatusBadRequest, "debug_mode must be off, debug, or profile")
			return
		}
	}
	if req.DebugPort != nil && (*req.DebugPort < 0 || *req.DebugPort > 65535) {
		writeError(w, http.StatusBadRequest, "debug_port must be between 0 (default) and 65535")
		return
	}
	if req.CPUs != nil && (math.IsNaN(*req.CPUs) || math.IsInf(*req.CPUs, 0) || *req.CPUs < 0 || *req.CPUs > 64) {
		writeError(w, http.StatusBadRequest, "cpus must be between 0 (unlimited) and 64")
		return
	}

	path := filepath.Join(p.Root, ".sld", "config.yaml")
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusConflict, p.Name+" is not set up yet; set it up first")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Verify app exists and check runtime compatibility.
	curCfg, err := config.LoadFromBytes(old, filepath.Base(p.Root))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var foundApp *config.App
	for i := range curCfg.Apps {
		if curCfg.Apps[i].Name == req.App {
			foundApp = &curCfg.Apps[i]
			break
		}
	}
	if foundApp == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("app %q not found", req.App))
		return
	}
	if req.Xdebug != nil && foundApp.Runtime != config.RuntimePHP {
		writeError(w, http.StatusBadRequest, "Xdebug is only supported for PHP apps")
		return
	}
	if (req.PHPIni != nil || req.PHPExtensions != nil) && foundApp.Runtime != config.RuntimePHP {
		writeError(w, http.StatusBadRequest, "php_ini and php_extensions are only supported for PHP apps")
		return
	}
	if req.PHPIni != nil {
		clean := map[string]string{}
		for k, v := range *req.PHPIni {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if !allowedPHPIniKeys[k] {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported php.ini directive %q", k))
				return
			}
			if len(v) > 64 || strings.ContainsAny(v, "\r\n;`\"'") {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid value for php.ini directive %q", k))
				return
			}
			clean[k] = v
		}
		req.PHPIni = &clean
	}
	if req.PHPExtensions != nil {
		seen := map[string]bool{}
		clean := []string{}
		for _, ext := range *req.PHPExtensions {
			ext = strings.ToLower(strings.TrimSpace(ext))
			if ext == "" || seen[ext] {
				continue
			}
			if !phpExtNameRe.MatchString(ext) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid PHP extension name %q", ext))
				return
			}
			seen[ext] = true
			clean = append(clean, ext)
		}
		sort.Strings(clean)
		req.PHPExtensions = &clean
	}
	if req.DebugMode != nil || req.DebugPort != nil {
		switch foundApp.Runtime {
		case config.RuntimePHP, config.RuntimeNode, config.RuntimePython, config.RuntimeGo:
		default:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("debug/profiler mode is not supported for %s apps", foundApp.Runtime))
			return
		}
	}
	if (req.Memory != nil || req.CPUs != nil) && (foundApp.Runtime == config.RuntimeProxy || foundApp.Runtime == config.RuntimeCompose) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("resource limits are not supported for %s apps", foundApp.Runtime))
		return
	}

	updated, err := setAppRuntimeYAML(old, req.App, req.Version, req.Xdebug, req.DebugMode, req.DebugPort, req.Memory, req.CPUs, req.PHPIni, req.PHPExtensions)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nextCfg, err := config.LoadFromBytes(updated, filepath.Base(p.Root))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	running := false
	if v := s.view(r.Context(), p); v.Status == "running" || v.Status == "partial" {
		running = true
	}

	if !bytes.Equal(old, updated) {
		if err := s.writeProjectFile(r.Context(), p.Root, path, updated); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.DebugMode != nil && strings.EqualFold(strings.TrimSpace(*req.DebugMode), "profile") {
		_ = os.MkdirAll(filepath.Join(p.Root, ".sld", "profiles"), 0o755)
	}
	s.invalidateScan()
	views := s.buildRuntimeViews(p.Root, nextCfg)

	if !running {
		writeJSON(w, http.StatusOK, map[string]any{"apps": views})
		return
	}

	job, err := s.jobs.Start("runtime", id, func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] Applying runtime changes for %s (%s)…\n", p.Name, req.App)
		err := s.newRunner(job).Start(ctx, p.Root)
		s.mu.Lock()
		s.scannedAt = time.Time{}
		s.mu.Unlock()
		return err
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  "the config is saved, but another operation is running; restart the project when it is done",
			"job_id": busy.JobID,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jv, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, map[string]any{"apps": views, "job": jv})
}

