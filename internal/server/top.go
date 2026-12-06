package server

import (
	"net/http"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

func (s *Server) registerContainerTop(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/containers/{name}/top", s.handleContainerTop)
}

func (s *Server) handleContainerTop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.PathValue("name")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	identity, err := s.opts.Env.ProjectIdentity(p.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	containers, err := s.opts.Engine.ListProjectContainers(r.Context(), identity.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var targetID string
	var state string
	for _, c := range containers {
		if c.Name == name {
			targetID = c.ID
			state = c.State
			break
		}
	}
	if targetID == "" {
		writeError(w, http.StatusNotFound, "container not found in project")
		return
	}
	if state != "running" {
		writeError(w, http.StatusConflict, "container is not running")
		return
	}
	inspector, ok := s.opts.Engine.(docker.ProcessInspector)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"supported": false,
			"container": name,
			"titles":    []string{},
			"processes": [][]string{},
		})
		return
	}
	res, err := inspector.ContainerTop(r.Context(), targetID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not inspect container processes: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"supported": true,
		"container": name,
		"titles":    res.Titles,
		"processes": res.Processes,
		"count":     len(res.Processes),
	})
}

