package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/tls"
)

func (s *Server) registerDoctorTools(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/doctor/fix", s.handleDoctorFix)
	mux.HandleFunc("GET /api/v2/doctor/diagnostics", s.handleDoctorDiagnostics)
}

func (s *Server) runDoctorFix(ctx context.Context, action string) ([]string, error) {
	orch := orchestrate.NewOrchestrator(s.opts.Engine)
	orch.SetEnv(s.opts.Env)

	var steps []string
	doRouter := func() error {
		steps = append(steps, "Ensuring global network, Traefik config, and sld-router…")
		if err := orch.EnsureGlobalInfra(ctx); err != nil {
			return err
		}
		steps = append(steps, "sld-router is ready")
		return nil
	}
	doDNS := func() error {
		steps = append(steps, "Ensuring wildcard DNS container (sld-dns)…")
		if err := orch.EnsureDNS(ctx); err != nil {
			return err
		}
		// If sld-dns is running but UDP probe still fails, restart it once.
		probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		probeErr := orch.CheckDNS(probeCtx)
		cancel()
		if probeErr != nil {
			steps = append(steps, "UDP probe failed; restarting sld-dns…")
			if containers, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
				for _, c := range containers {
					if c.Name == orchestrate.DNSContainer {
						_ = s.opts.Engine.StopContainer(ctx, c.ID, 5)
						if err := s.opts.Engine.StartContainer(ctx, c.ID); err != nil {
							return err
						}
					}
				}
			}
		}
		steps = append(steps, "sld-dns check complete")
		return nil
	}
	doTLS := func() error {
		steps = append(steps, "Ensuring local TLS CA and default certificates…")
		certMgr, err := tls.NewManager(s.opts.Env.DataDir())
		if err != nil {
			return err
		}
		if err := certMgr.EnsureDefault(); err != nil {
			return err
		}
		steps = append(steps, "Local TLS CA and default certificate ready")
		return nil
	}
	doNetwork := func() error {
		if _, err := s.opts.Engine.EnsureNetwork(ctx, orchestrate.GlobalNetwork, nil); err != nil {
			return err
		}
		if s.opts.Env.InContainer() && s.opts.Env.ContainerID() != "" {
			steps = append(steps, "Attaching SLD control plane to "+orchestrate.GlobalNetwork+"…")
			if err := s.opts.Engine.ConnectNetwork(ctx, orchestrate.GlobalNetwork, s.opts.Env.ContainerID()); err != nil {
				return err
			}
			steps = append(steps, "Attached to "+orchestrate.GlobalNetwork)
		} else {
			steps = append(steps, "Running on host; global network verified")
		}
		return nil
	}
	doAutoWake := func() error {
		steps = append(steps, "Syncing Traefik Auto-Wake fallback routes…")
		if err := s.syncAutoWakeRoutes(ctx); err != nil {
			return err
		}
		steps = append(steps, "Auto-Wake routes synced")
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(action)) {
	case "router":
		if err := doRouter(); err != nil {
			return steps, err
		}
	case "dns":
		if err := doDNS(); err != nil {
			return steps, err
		}
	case "tls":
		if err := doTLS(); err != nil {
			return steps, err
		}
	case "network":
		if err := doNetwork(); err != nil {
			return steps, err
		}
	case "autowake":
		if err := doAutoWake(); err != nil {
			return steps, err
		}
	case "all":
		attempted := map[string]bool{}
		for {
			checks := s.doctor(ctx)
			nextAction := ""
			for _, c := range checks {
				if c.Fixable && c.Status != "pass" && c.FixAction != "" && !attempted[c.FixAction] {
					nextAction = c.FixAction
					break
				}
			}
			if nextAction == "" {
				break
			}
			attempted[nextAction] = true
			sub, err := s.runDoctorFix(ctx, nextAction)
			steps = append(steps, sub...)
			if err != nil {
				return steps, fmt.Errorf("%s: %w", nextAction, err)
			}
		}
		if len(attempted) == 0 {
			steps = append(steps, "No fixable issues detected")
		}
	default:
		return nil, fmt.Errorf("unknown doctor fix action %q", action)
	}
	return steps, nil
}

func (s *Server) handleDoctorFix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if strings.TrimSpace(req.Action) == "" {
		req.Action = "all"
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "router", "dns", "tls", "network", "autowake", "all":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown doctor fix action %q", req.Action))
		return
	}
	steps, err := s.runDoctorFix(r.Context(), req.Action)
	checks := s.doctor(r.Context())
	if err != nil {
		// Return 200 with ok=false so clients always receive the steps executed
		// before failure alongside the updated checks.
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     false,
			"error":  err.Error(),
			"steps":  steps,
			"checks": checks,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"steps":  steps,
		"checks": checks,
	})
}

// handleDoctorDiagnostics produces a redacted, support-safe JSON bundle with
// system configuration, doctor checks, container states, port radar, alerts,
// and 30-min metrics summary (zero secrets, tokens, or .env values).
func (s *Server) handleDoctorDiagnostics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	env := s.opts.Env
	checks := s.doctor(ctx)

	type diagProject struct {
		Name       string   `json:"name"`
		Status     string   `json:"status"`
		Configured bool     `json:"configured"`
		TLS        bool     `json:"tls"`
		Domains    []string `json:"domains,omitempty"`
		Problems   []string `json:"problems,omitempty"`
	}
	var projects []diagProject
	if results, err := s.scan(false); err == nil {
		for _, res := range results {
			v := s.view(ctx, res)
			var domains []string
			for _, a := range v.Apps {
				domains = append(domains, a.Domain)
			}
			projects = append(projects, diagProject{
				Name:       v.Name,
				Status:     v.Status,
				Configured: v.Configured,
				TLS:        v.TLS,
				Domains:    domains,
				Problems:   v.Problems,
			})
		}
		sort.Slice(projects, func(i, j int) bool { return projects[i].Name < projects[j].Name })
	}

	type diagContainer struct {
		Name         string `json:"name"`
		Image        string `json:"image"`
		State        string `json:"state"`
		Service      string `json:"service,omitempty"`
		RestartCount int    `json:"restart_count,omitempty"`
		OOMKilled    bool   `json:"oom_killed,omitempty"`
		ExitCode     int    `json:"exit_code,omitempty"`
	}
	var containers []diagContainer
	if all, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
		for _, c := range all {
			dc := diagContainer{Name: c.Name, Image: c.Image, State: c.State, Service: c.Service}
			if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil {
				dc.RestartCount = info.RestartCount
				if info.State != nil {
					dc.OOMKilled = info.State.OOMKilled
					dc.ExitCode = info.State.ExitCode
				}
			}
			containers = append(containers, dc)
		}
		sort.Slice(containers, func(i, j int) bool { return containers[i].Name < containers[j].Name })
	}

	var ports []docker.PublishedPort
	if pi, ok := s.opts.Engine.(docker.PortInspector); ok {
		if list, err := pi.PublishedPorts(ctx); err == nil {
			ports = list
		}
	}

	alerts, _ := s.alerts.list()
	if len(alerts) > 25 {
		alerts = alerts[:25]
	}

	bundle := map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"redacted":     true,
		"system": map[string]any{
			"version":      s.opts.Version,
			"go_version":   runtime.Version(),
			"os":           runtime.GOOS,
			"arch":         runtime.GOARCH,
			"in_container": env.InContainer(),
			"tld":          config.DefaultTLD(),
			"http_port":    env.HTTPPort(),
			"https_port":   env.HTTPSPort(),
			"dns_port":     env.DNSPort(),
			"workspaces":   s.opts.Workspaces,
		},
		"settings":        publicSettings(s.settings.Get()),
		"checks":          checks,
		"projects":        projects,
		"containers":      containers,
		"published_ports": ports,
		"recent_alerts":   alerts,
		"metrics_summary": s.metrics.snapshot().Summary,
	}

	if r.URL.Query().Get("download") == "1" {
		fname := fmt.Sprintf("sld-diagnostics-%s.json", time.Now().UTC().Format("20060102-150405"))
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(bundle)
}

