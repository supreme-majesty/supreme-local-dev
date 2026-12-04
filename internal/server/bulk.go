package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// maxBulkProjects bounds one bulk request.
const maxBulkProjects = 200

// handleBulkAction starts, stops or restarts several projects one after
// another. Each project runs as its own normal job (so its page shows the
// progress and per-project locking still applies); the bulk job reports the
// overall result.
func (s *Server) handleBulkAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	switch req.Action {
	case "start", "stop", "restart":
	default:
		writeError(w, http.StatusBadRequest, "action must be start, stop or restart")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "no projects selected")
		return
	}
	if len(req.IDs) > maxBulkProjects {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d projects at once", maxBulkProjects))
		return
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range req.IDs {
		if id == "" || seen[id] {
			continue
		}
		if _, ok := s.lookup(id); !ok {
			writeError(w, http.StatusNotFound, "project not found: "+id)
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "no projects selected")
		return
	}

	action := req.Action
	job, err := s.jobs.Start("bulk-"+action, "", func(ctx context.Context, job *Job) error {
		failed := 0
		for i, id := range ids {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			res, ok := s.lookup(id)
			if !ok {
				fmt.Fprintf(job, "[SLD] (%d/%d) %s: no longer found, skipped\n", i+1, len(ids), id)
				continue
			}
			fmt.Fprintf(job, "[SLD] (%d/%d) %s %s...\n", i+1, len(ids), actionVerb(action), res.Name)
			pj, err := s.startProjectJob(id, action, s.projectActionFunc(res, action, false))
			var busy ErrBusy
			if errors.As(err, &busy) {
				fmt.Fprintf(job, "[SLD]   skipped: another operation is running (job %s)\n", busy.JobID)
				failed++
				continue
			}
			if err != nil {
				fmt.Fprintf(job, "[SLD]   ❌ %v\n", err)
				failed++
				continue
			}
			if view := waitJob(ctx, pj); view.Status == JobFailed {
				fmt.Fprintf(job, "[SLD]   ❌ %s\n", view.Error)
				failed++
			} else {
				fmt.Fprintf(job, "[SLD]   ✅ done\n")
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d projects failed", failed, len(ids))
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, view)
}

func actionVerb(action string) string {
	switch action {
	case "start":
		return "Starting"
	case "stop":
		return "Stopping"
	case "restart":
		return "Restarting"
	}
	return action
}
