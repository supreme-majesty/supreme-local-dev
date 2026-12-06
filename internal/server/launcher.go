package server

// Desktop System Tray & Global Quick Launcher API: returns a compact, fast
// payload tailored for the Tauri companion tray menu and Cmd/Ctrl+Shift+Space
// spotlight launcher.

import (
	"net/http"
	"sort"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
)

type launcherProject struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Domain     string `json:"domain,omitempty"`
	PrimaryURL string `json:"primary_url,omitempty"`
	TLS        bool   `json:"tls,omitempty"`
	GitBranch  string `json:"git_branch,omitempty"`
	Configured bool   `json:"configured"`
}

type launcherQuickLink struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

func (s *Server) registerLauncher(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/launcher", s.handleLauncher)
}

func (s *Server) handleLauncher(w http.ResponseWriter, r *http.Request) {
	scanned, _ := s.scan(false)
	items := make([]launcherProject, 0, len(scanned))
	running := 0
	for _, p := range scanned {
		v := s.view(r.Context(), p)
		if v.Status == "running" || v.Status == "partial" {
			running++
		}
		domain := ""
		primaryURL := ""
		if len(v.Apps) > 0 {
			domain = v.Apps[0].Domain
			primaryURL = v.Apps[0].URL
		}
		items = append(items, launcherProject{
			ID:         v.ID,
			Name:       v.Name,
			Status:     v.Status,
			Domain:     domain,
			PrimaryURL: primaryURL,
			TLS:        v.TLS,
			GitBranch:  v.GitBranch,
			Configured: v.Configured,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		ri := items[i].Status == "running" || items[i].Status == "partial"
		rj := items[j].Status == "running" || items[j].Status == "partial"
		if ri != rj {
			return ri
		}
		return items[i].Name < items[j].Name
	})

	ver := s.opts.Version
	if ver == "" {
		ver = "dev"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":        ver,
		"tld":            config.DefaultTLD(),
		"running_count":  running,
		"total_projects": len(items),
		"projects":       items,
		"quick_links": []launcherQuickLink{
			{Label: "Dashboard", Path: "/"},
			{Label: "Projects", Path: "/projects"},
			{Label: "Service Topology Map", Path: "/topology"},
			{Label: "Security Radar", Path: "/security"},
			{Label: "X-Ray & OTel Traces", Path: "/xray"},
			{Label: "Database Studio", Path: "/database"},
			{Label: "Redis Browser", Path: "/redis"},
			{Label: "Object Storage (S3)", Path: "/storage"},
			{Label: "Mail Inbox", Path: "/mail"},
			{Label: "Settings", Path: "/settings"},
		},
	})
}

