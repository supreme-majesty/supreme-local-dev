package server

import (
	"net/http"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

func (s *Server) registerPorts(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/system/ports", s.handleSystemPorts)
}

func (s *Server) handleSystemPorts(w http.ResponseWriter, r *http.Request) {
	inspector, ok := s.opts.Engine.(docker.PortInspector)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"supported": false, "ports": []docker.PublishedPort{}})
		return
	}
	ports, err := inspector.PublishedPorts(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	names := s.projectNames()
	stack := s.selfComposeProject(r.Context())
	type portKey struct {
		port  uint16
		proto string
	}
	owners := map[portKey]map[string]bool{}
	for i := range ports {
		if ports[i].ProjectID != "" {
			if n := names[ports[i].ProjectID]; n != "" {
				ports[i].Project = n
			}
		}
		if stack != "" && ports[i].ComposeProject == stack {
			ports[i].SLDManaged = true
		}
		k := portKey{ports[i].HostPort, ports[i].Protocol}
		if owners[k] == nil {
			owners[k] = map[string]bool{}
		}
		owners[k][ports[i].Container] = true
	}
	for i := range ports {
		if len(owners[portKey{ports[i].HostPort, ports[i].Protocol}]) > 1 {
			ports[i].Conflict = true
		}
	}
	if ports == nil {
		ports = []docker.PublishedPort{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"supported": true,
		"ports":     ports,
	})
}

