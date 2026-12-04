package server

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

type checklistItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // "pass" | "warn" | "info"
	Detail string `json:"detail"`
}

type checklistResponse struct {
	Project         string          `json:"project"`
	ReadyCount      int             `json:"ready_count"`
	TotalCount      int             `json:"total_count"`
	RequiredPlugins []string        `json:"required_plugins"`
	Items           []checklistItem `json:"items"`
	Markdown        string          `json:"markdown"`
}

func (s *Server) registerChecklist(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/checklist", s.handleProjectChecklist)
}

func (s *Server) handleProjectChecklist(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}

	items := []checklistItem{}
	var cfg *config.Config
	var rawCfg []byte

	cfgPath := filepath.Join(p.Root, ".sld", "config.yaml")
	if raw, err := os.ReadFile(cfgPath); errors.Is(err, fs.ErrNotExist) {
		items = append(items, checklistItem{
			ID:     "config",
			Title:  "Portable .sld/config.yaml",
			Status: "warn",
			Detail: "Missing .sld/config.yaml — click Set up so teammates can run this project with one command.",
		})
	} else if err != nil {
		items = append(items, checklistItem{
			ID:     "config",
			Title:  "Portable .sld/config.yaml",
			Status: "warn",
			Detail: err.Error(),
		})
	} else {
		rawCfg = raw
		loaded, err := config.LoadFromBytes(raw, filepath.Base(p.Root))
		if err != nil {
			items = append(items, checklistItem{
				ID:     "config",
				Title:  "Portable .sld/config.yaml",
				Status: "warn",
				Detail: "Config validation error: " + err.Error(),
			})
		} else {
			cfg = loaded
			if cfg.SourceVersion < config.CurrentVersion {
				items = append(items, checklistItem{
					ID:     "config",
					Title:  "Portable .sld/config.yaml",
					Status: "warn",
					Detail: "Using v1 schema — save as version 2 in the Config tab for workers and multi-app portability.",
				})
			} else {
				items = append(items, checklistItem{
					ID:     "config",
					Title:  "Portable .sld/config.yaml",
					Status: "pass",
					Detail: fmt.Sprintf("Valid v2 config (%s)", cfg.Describe()),
				})
			}
		}
	}

	// Environment parity (.env vs .env.example)
	envVars, envRaw, hasEnv, _ := readProjectEnvVars(p.Root, ".env")
	exVars, exRaw, hasEx, _ := readProjectEnvVars(p.Root, ".env.example")
	switch {
	case !hasEnv && !hasEx:
		items = append(items, checklistItem{
			ID:     "env",
			Title:  "Environment template (.env.example)",
			Status: "info",
			Detail: "No .env or .env.example files detected.",
		})
	case hasEnv && !hasEx:
		items = append(items, checklistItem{
			ID:     "env",
			Title:  "Environment template (.env.example)",
			Status: "warn",
			Detail: "Has .env but no .env.example — teammates won't know which env keys are required.",
		})
	case !hasEnv && hasEx:
		items = append(items, checklistItem{
			ID:     "env",
			Title:  "Environment template (.env.example)",
			Status: "warn",
			Detail: ".env.example exists, but local .env has not been created yet (create it in Environment tab).",
		})
	default:
		diff := computeEnvDiff(envVars, exVars, hasEnv, hasEx)
		if len(diff.MissingInEnv) == 0 && len(diff.ExtraInEnv) == 0 {
			items = append(items, checklistItem{
				ID:     "env",
				Title:  "Environment parity (.env vs .env.example)",
				Status: "pass",
				Detail: fmt.Sprintf("All %d environment keys match .env.example.", len(envVars)),
			})
		} else {
			parts := []string{}
			if len(diff.MissingInEnv) > 0 {
				parts = append(parts, fmt.Sprintf("%d missing in .env", len(diff.MissingInEnv)))
			}
			if len(diff.ExtraInEnv) > 0 {
				parts = append(parts, fmt.Sprintf("%d undocumented in .env.example", len(diff.ExtraInEnv)))
			}
			items = append(items, checklistItem{
				ID:     "env",
				Title:  "Environment parity (.env vs .env.example)",
				Status: "warn",
				Detail: strings.Join(parts, ", ") + " — sync in the Environment tab.",
			})
		}
	}

	// Required shared plugins
	requiredPlugins := detectPluginRefs(string(rawCfg), string(envRaw), string(exRaw))
	if requiredPlugins == nil {
		requiredPlugins = []string{}
	}
	if len(requiredPlugins) > 0 {
		containers, _ := s.opts.Engine.ListAllContainers(r.Context())
		stack := s.selfComposeProject(r.Context())
		var stopped []string
		for _, pid := range requiredPlugins {
			if pd, ok := findPlugin(pid); ok {
				c := matchPluginContainer(containers, stack, pd)
				if c == nil || c.State != "running" {
					stopped = append(stopped, pd.Name)
				}
			}
		}
		if len(stopped) == 0 {
			items = append(items, checklistItem{
				ID:     "plugins",
				Title:  "Shared SLD plugins",
				Status: "pass",
				Detail: fmt.Sprintf("All referenced plugins running (%s).", strings.Join(requiredPlugins, ", ")),
			})
		} else {
			items = append(items, checklistItem{
				ID:     "plugins",
				Title:  "Shared SLD plugins",
				Status: "warn",
				Detail: fmt.Sprintf("Referenced plugins not running: %s (enable on the Plugins page).", strings.Join(stopped, ", ")),
			})
		}
	}

	// Workers summary
	if cfg != nil && len(cfg.Workers) > 0 {
		names := make([]string, 0, len(cfg.Workers))
		for _, wk := range cfg.Workers {
			names = append(names, wk.Name)
		}
		items = append(items, checklistItem{
			ID:     "workers",
			Title:  "Background workers",
			Status: "pass",
			Detail: fmt.Sprintf("%d worker(s) declared in config (%s).", len(cfg.Workers), strings.Join(names, ", ")),
		})
	}

	// HTTPS CA check
	if cfg != nil && cfg.Domain.TLS {
		if certMgr, err := tls.NewManager(s.opts.Env.DataDir()); err == nil && certMgr.HasCA() {
			items = append(items, checklistItem{
				ID:     "tls",
				Title:  "Local HTTPS certificate authority",
				Status: "pass",
				Detail: "SLD CA is initialized for HTTPS.",
			})
		} else {
			items = append(items, checklistItem{
				ID:     "tls",
				Title:  "Local HTTPS certificate authority",
				Status: "warn",
				Detail: "HTTPS is enabled in config, but SLD's CA is not initialized yet (run Setup).",
			})
		}
	}

	readyCount := 0
	for _, it := range items {
		if it.Status == "pass" || it.Status == "info" {
			readyCount++
		}
	}

	md := buildTeamChecklistMarkdown(p.Name, cfg, requiredPlugins, hasEx)
	writeJSON(w, http.StatusOK, checklistResponse{
		Project:         p.Name,
		ReadyCount:      readyCount,
		TotalCount:      len(items),
		RequiredPlugins: requiredPlugins,
		Items:           items,
		Markdown:        md,
	})
}

func buildTeamChecklistMarkdown(projectName string, cfg *config.Config, plugins []string, hasExample bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Local Development Setup — %s (SLD)\n\n", projectName)
	step := 1
	fmt.Fprintf(&b, "%d. Install Docker Desktop and start **Supreme Local Dev (SLD)**.\n", step)
	step++
	if len(plugins) > 0 {
		fmt.Fprintf(&b, "%d. Enable required shared plugins on the SLD **Plugins** page: `%s`.\n", step, strings.Join(plugins, "`, `"))
		step++
	}
	if hasExample {
		fmt.Fprintf(&b, "%d. Copy `.env.example` to `.env` (or click **New file → .env (from .env.example)** in SLD).\n", step)
		step++
	}
	fmt.Fprintf(&b, "%d. Start the project from SLD Dashboard (**Projects → Start**) or run `sld start` in the project directory.\n", step)
	if cfg != nil {
		if len(cfg.Apps) > 0 {
			b.WriteString("\n### Apps & URLs\n")
			scheme := "http"
			if cfg.Domain.TLS {
				scheme = "https"
			}
			for _, app := range cfg.Apps {
				ver := ""
				if app.Version != "" {
					ver = " " + app.Version
				}
				fmt.Fprintf(&b, "- **%s** (`%s%s`): `%s://%s`\n", app.Name, app.Runtime, ver, scheme, app.Domain)
			}
		}
		if len(cfg.Workers) > 0 {
			b.WriteString("\n### Background Workers (auto-managed by SLD)\n")
			for _, wk := range cfg.Workers {
				fmt.Fprintf(&b, "- **%s**: `%s`\n", wk.Name, wk.Command)
			}
		}
	}
	return b.String()
}

