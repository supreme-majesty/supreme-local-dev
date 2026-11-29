package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"

	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

func (s *Server) registerRouterPorts(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/system/router/ports", s.handleSetRouterPorts)
}

func (s *Server) handleSetRouterPorts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HTTPPort       int   `json:"http_port"`
		HTTPSPort      int   `json:"https_port"`
		RestartRunning *bool `json:"restart_running"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.HTTPPort < 1 || req.HTTPPort > 65535 || req.HTTPSPort < 1 || req.HTTPSPort > 65535 {
		writeError(w, http.StatusBadRequest, "HTTP and HTTPS ports must be between 1 and 65535")
		return
	}
	if req.HTTPPort == req.HTTPSPort {
		writeError(w, http.StatusBadRequest, "HTTP and HTTPS ports must be different")
		return
	}
	restartRunning := true
	if req.RestartRunning != nil {
		restartRunning = *req.RestartRunning
	}

	job, err := s.jobs.Start("router-ports", "system-router", func(ctx context.Context, job *Job) error {
		env := s.opts.Env
		prevRaw, prevExisted := env.SnapshotRouterPorts()
		prevHTTP, prevHTTPS := env.HTTPPort(), env.HTTPSPort()

		fmt.Fprintf(job, "[SLD] Switching router ports from %d/%d to %d/%d…\n", prevHTTP, prevHTTPS, req.HTTPPort, req.HTTPSPort)
		if err := env.SetRouterPorts(req.HTTPPort, req.HTTPSPort); err != nil {
			return err
		}

		if err := s.newRunner(job).Init(ctx); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  Failed to bind ports %d/%d: %v\n", req.HTTPPort, req.HTTPSPort, err)
			_ = env.RestoreRouterPorts(prevRaw, prevExisted)
			if prevHTTP != req.HTTPPort || prevHTTPS != req.HTTPSPort {
				fmt.Fprintf(job, "[SLD] Restoring router on previous ports %d/%d…\n", prevHTTP, prevHTTPS)
				if restoreErr := s.newRunner(job).Init(context.Background()); restoreErr != nil {
					fmt.Fprintf(job, "[SLD] ⚠️  Could not restore previous router: %v\n", restoreErr)
				}
			}
			s.invalidateScan()
			return fmt.Errorf("could not bind router ports %d/%d (restored %d/%d): %w", req.HTTPPort, req.HTTPSPort, prevHTTP, prevHTTPS, err)
		}

		s.invalidateScan()

		if !restartRunning {
			fmt.Fprintln(job, "[SLD] Router ports updated. Restart running projects when ready to update their APP_URL.")
			return nil
		}

		projects, scanErr := s.scan(true)
		if scanErr != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  Could not scan running projects: %v\n", scanErr)
			return nil
		}
		var targets []v2.ScanResult
		for _, p := range projects {
			if p.Status == "undetected" || p.Status == "not-configured" || p.Status == "invalid" {
				continue
			}
			v := s.view(ctx, p)
			if v.Status == "running" || v.Status == "partial" {
				targets = append(targets, p)
			}
		}
		sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })

		if len(targets) == 0 {
			fmt.Fprintln(job, "[SLD] ✅ Router ports updated (no running projects needed restarting).")
			return nil
		}

		fmt.Fprintf(job, "[SLD] Updating %d running project(s) with the new URLs…\n", len(targets))
		var failed []string
		for _, p := range targets {
			fmt.Fprintf(job, "\n[SLD] Updating %s…\n", p.Name)
			if err := s.newRunner(job).Start(ctx, p.Root); err != nil {
				fmt.Fprintf(job, "[SLD] ⚠️  Failed to update %s: %v\n", p.Name, err)
				failed = append(failed, p.Name)
			}
		}
		s.invalidateScan()
		if len(failed) > 0 {
			return fmt.Errorf("router moved to %d/%d, but some projects failed to restart: %v", req.HTTPPort, req.HTTPSPort, failed)
		}
		fmt.Fprintf(job, "\n[SLD] ✅ Router is now on ports %d/%d and all running projects were updated.\n", req.HTTPPort, req.HTTPSPort)
		return nil
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  "router ports are already being updated",
			"job_id": busy.JobID,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, view)
}

