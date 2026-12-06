package docker

import "context"

// ContainerTopResult is the process table returned by Docker's container top API.
type ContainerTopResult struct {
	Titles    []string   `json:"titles"`
	Processes [][]string `json:"processes"`
}

// ProcessInspector is an optional capability on EngineClient for listing live
// processes inside a running container (`docker top`).
type ProcessInspector interface {
	ContainerTop(ctx context.Context, containerID string) (ContainerTopResult, error)
}

// ContainerTop lists live processes inside a running container, trying `ps aux`
// first for CPU/MEM columns and falling back to Docker's default `ps -ef`
// (for minimal Alpine/BusyBox containers).
func (e *DockerEngine) ContainerTop(ctx context.Context, containerID string) (ContainerTopResult, error) {
	body, err := e.cli.ContainerTop(ctx, containerID, []string{"aux"})
	if err != nil {
		body, err = e.cli.ContainerTop(ctx, containerID, nil)
		if err != nil {
			return ContainerTopResult{}, err
		}
	}
	titles := body.Titles
	if titles == nil {
		titles = []string{}
	}
	procs := body.Processes
	if procs == nil {
		procs = [][]string{}
	}
	return ContainerTopResult{
		Titles:    titles,
		Processes: procs,
	}, nil
}

