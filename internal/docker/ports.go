package docker

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/container"
)

// PublishedPort describes one host-to-container published port binding on a
// running Docker container.
type PublishedPort struct {
	HostIP         string `json:"host_ip"`
	HostPort       uint16 `json:"host_port"`
	ContainerPort  uint16 `json:"container_port"`
	Protocol       string `json:"protocol"`
	Container      string `json:"container"`
	Image          string `json:"image"`
	ProjectID      string `json:"project_id,omitempty"`
	Project        string `json:"project,omitempty"`
	Service        string `json:"service,omitempty"`
	ComposeProject string `json:"-"`
	SLDManaged     bool   `json:"sld_managed"`
	Conflict       bool   `json:"conflict,omitempty"`
}

// PortInspector is an optional capability on EngineClient for listing all
// active published host ports across running Docker containers.
type PortInspector interface {
	PublishedPorts(ctx context.Context) ([]PublishedPort, error)
}

var _ PortInspector = (*DockerEngine)(nil)

// PublishedPorts lists every published host port across running containers on
// the Docker host (including non-SLD containers so port conflicts are visible).
func (e *DockerEngine) PublishedPorts(ctx context.Context) ([]PublishedPort, error) {
	containers, err := e.cli.ContainerList(ctx, container.ListOptions{All: false})
	if err != nil {
		return nil, fmt.Errorf("failed to list running containers: %w", err)
	}
	seen := map[string]bool{}
	var out []PublishedPort
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		sldManaged := c.Labels[LabelSLD] == "true" || c.Labels["com.docker.compose.project"] == "sld" || c.Labels["com.supreme.sld.plugin"] != ""
		svc := c.Labels[LabelService]
		if svc == "" {
			svc = c.Labels["com.supreme.sld.plugin"]
		}
		if svc == "" {
			svc = c.Labels["com.docker.compose.service"]
		}
		for _, p := range c.Ports {
			if p.PublicPort == 0 {
				continue
			}
			ip := p.IP
			if ip == "" {
				ip = "0.0.0.0"
			}
			// Deduplicate IPv4/IPv6 dual bindings on the same container & port
			// only when IP is identical; keep 0.0.0.0 vs :: distinct if both exist.
			key := fmt.Sprintf("%s|%s|%d|%d|%s", name, ip, p.PublicPort, p.PrivatePort, p.Type)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, PublishedPort{
				HostIP:         ip,
				HostPort:       p.PublicPort,
				ContainerPort:  p.PrivatePort,
				Protocol:       p.Type,
				Container:      name,
				Image:          c.Image,
				ProjectID:      c.Labels[LabelProject],
				Service:        svc,
				ComposeProject: c.Labels["com.docker.compose.project"],
				SLDManaged:     sldManaged,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostPort != out[j].HostPort {
			return out[i].HostPort < out[j].HostPort
		}
		if out[i].Protocol != out[j].Protocol {
			return out[i].Protocol < out[j].Protocol
		}
		return out[i].Container < out[j].Container
	})
	return out, nil
}
