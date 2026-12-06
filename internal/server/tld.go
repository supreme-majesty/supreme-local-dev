package server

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
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

func (s *Server) registerTLD(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/system/tld", s.handleSetTLD)
}

func (s *Server) handleSetTLD(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TLD            string `json:"tld"`
		UpdateProjects *bool  `json:"update_projects"`
		RestartRunning *bool  `json:"restart_running"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	wantTLD := strings.Trim(strings.ToLower(strings.TrimSpace(req.TLD)), ".")
	if len(wantTLD) < 2 || len(wantTLD) > 24 {
		writeError(w, http.StatusBadRequest, "TLD must be 2–24 characters (e.g. test or localhost)")
		return
	}
	for i, ch := range wantTLD {
		ok := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || (ch == '-' && i > 0 && i < len(wantTLD)-1)
		if !ok {
			writeError(w, http.StatusBadRequest, "TLD may contain only lowercase letters, digits and hyphens")
			return
		}
	}
	updateProjects := true
	if req.UpdateProjects != nil {
		updateProjects = *req.UpdateProjects
	}
	restartRunning := true
	if req.RestartRunning != nil {
		restartRunning = *req.RestartRunning
	}

	job, err := s.jobs.Start("system-tld", "system-tld", func(ctx context.Context, job *Job) error {
		env := s.opts.Env
		prevRaw, prevExisted := env.SnapshotTLD()
		prevSaved, hadSaved := env.SavedTLD()
		prevTLD := config.DefaultTLD()

		fmt.Fprintf(job, "[SLD] Switching TLD from .%s to .%s…\n", prevTLD, wantTLD)
		normalized, err := env.SetTLD(wantTLD)
		if err != nil {
			return err
		}
		config.SetActiveTLD(normalized)

		if err := s.newRunner(job).Init(ctx); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  Failed to initialize .%s infrastructure: %v\n", normalized, err)
			_ = env.RestoreTLD(prevRaw, prevExisted)
			if hadSaved {
				config.SetActiveTLD(prevSaved)
			} else {
				config.SetActiveTLD("")
			}
			fmt.Fprintf(job, "[SLD] Restoring previous TLD (.%s)…\n", prevTLD)
			_ = s.newRunner(job).Init(context.Background())
			_ = s.syncMockRoutes(context.Background())
			s.invalidateScan()
			return fmt.Errorf("could not switch to .%s (restored .%s): %w", normalized, prevTLD, err)
		}

		_ = s.syncMockRoutes(ctx)
		s.invalidateScan()

		projects, scanErr := s.scan(true)
		if scanErr != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  Could not scan projects: %v\n", scanErr)
			return nil
		}

		// Record running projects BEFORE rewriting configs (status is determined by live containers).
		var runningTargets []v2.ScanResult
		for _, p := range projects {
			if p.Status == "undetected" || p.Status == "not-configured" || p.Status == "invalid" {
				continue
			}
			v := s.view(ctx, p)
			if v.Status == "running" || v.Status == "partial" {
				runningTargets = append(runningTargets, p)
			}
		}

		if updateProjects && prevTLD != normalized {
			updated := 0
			for _, p := range projects {
				cfgPath := filepath.Join(p.Root, ".sld", "config.yaml")
				raw, err := os.ReadFile(cfgPath)
				if err != nil {
					continue
				}
				rewritten, changed, err := rewriteConfigTLD(raw, prevTLD, normalized)
				if err != nil {
					fmt.Fprintf(job, "[SLD] ⚠️  Skipped %s config rewrite: %v\n", p.Name, err)
					continue
				}
				if !changed {
					continue
				}
				if err := s.writeProjectFile(ctx, p.Root, cfgPath, rewritten); err != nil {
					fmt.Fprintf(job, "[SLD] ⚠️  Could not update %s: %v\n", p.Name, err)
					continue
				}
				updated++
			}
			fmt.Fprintf(job, "[SLD] Updated %d project config(s) from .%s to .%s.\n", updated, prevTLD, normalized)
		}

		s.invalidateScan()

		if !restartRunning || len(runningTargets) == 0 {
			fmt.Fprintf(job, "[SLD] ✅ Active TLD is now .%s.\n", normalized)
			return nil
		}

		sort.Slice(runningTargets, func(i, j int) bool { return runningTargets[i].Name < runningTargets[j].Name })
		fmt.Fprintf(job, "[SLD] Restarting %d running project(s) with .%s domains…\n", len(runningTargets), normalized)
		var failed []string
		for _, p := range runningTargets {
			fmt.Fprintf(job, "\n[SLD] Updating %s…\n", p.Name)
			if err := s.newRunner(job).Start(ctx, p.Root); err != nil {
				fmt.Fprintf(job, "[SLD] ⚠️  Failed to update %s: %v\n", p.Name, err)
				failed = append(failed, p.Name)
			}
		}
		s.invalidateScan()
		if len(failed) > 0 {
			return fmt.Errorf("TLD switched to .%s, but some projects failed to restart: %v", normalized, failed)
		}
		fmt.Fprintf(job, "\n[SLD] ✅ Active TLD is now .%s and all running projects were updated.\n", normalized)
		return nil
	})
	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  "TLD is already being updated",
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

// rewriteConfigTLD rewrites domain.name and domain.aliases ending in .oldTLD
// to .newTLD while preserving YAML comments and formatting.
func rewriteConfigTLD(data []byte, oldTLD, newTLD string) ([]byte, bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, false, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return data, false, nil
	}
	root := doc.Content[0]
	oldSuffix := "." + strings.ToLower(oldTLD)
	newSuffix := "." + strings.ToLower(newTLD)
	changed := false

	replaceHost := func(n *yaml.Node) {
		if n.Kind != yaml.ScalarNode {
			return
		}
		lower := strings.ToLower(strings.TrimSpace(n.Value))
		if strings.HasSuffix(lower, oldSuffix) && len(lower) > len(oldSuffix) {
			n.Value = n.Value[:len(n.Value)-len(oldSuffix)] + newSuffix
			changed = true
		}
	}

	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "domain" {
			continue
		}
		domain := root.Content[i+1]
		if domain.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(domain.Content); j += 2 {
			switch domain.Content[j].Value {
			case "name":
				replaceHost(domain.Content[j+1])
			case "aliases":
				if domain.Content[j+1].Kind == yaml.SequenceNode {
					for _, item := range domain.Content[j+1].Content {
						replaceHost(item)
					}
				}
			}
		}
	}
	if !changed {
		return data, false, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, false, err
	}
	_ = enc.Close()
	return buf.Bytes(), true, nil
}

