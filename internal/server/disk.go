package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

func (s *Server) registerDisk(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/system/disk", s.handleDiskUsage)
	mux.HandleFunc("POST /api/v2/system/disk/prune", s.handleDiskPrune)
}

func diskUsagePayload(du *docker.DiskUsage) map[string]any {
	if du == nil {
		return nil
	}
	return map[string]any{
		"supported":         true,
		"images":            du.Images,
		"containers":        du.Containers,
		"volumes":           du.Volumes,
		"build_cache":       du.BuildCache,
		"total_bytes":       du.TotalBytes,
		"reclaimable_bytes": du.Reclaimable,
	}
}

func (s *Server) handleDiskUsage(w http.ResponseWriter, r *http.Request) {
	inspector, ok := s.opts.Engine.(docker.DiskInspector)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"supported": false})
		return
	}
	du, err := inspector.DiskUsage(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, diskUsagePayload(du))
}

func (s *Server) handleDiskPrune(w http.ResponseWriter, r *http.Request) {
	inspector, ok := s.opts.Engine.(docker.DiskInspector)
	if !ok {
		writeError(w, http.StatusNotImplemented, "Docker disk cleanup is not supported by this engine")
		return
	}
	var opts docker.PruneOptions
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&opts); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if !opts.DanglingImages && !opts.BuildCache && !opts.StoppedContainers {
		writeError(w, http.StatusBadRequest, "select at least one cleanup category (dangling_images, build_cache, or stopped_containers)")
		return
	}
	res, err := inspector.PruneSafe(r.Context(), opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	du, _ := inspector.DiskUsage(r.Context())
	resp := map[string]any{"result": res}
	if payload := diskUsagePayload(du); payload != nil {
		resp["disk"] = payload
	}
	writeJSON(w, http.StatusOK, resp)
}

