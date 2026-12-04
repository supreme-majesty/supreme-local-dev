package docker

import (
	"context"
	"fmt"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
)

// DiskCategory summarizes Docker disk usage for one resource category.
type DiskCategory struct {
	TotalCount       int   `json:"total_count"`
	ActiveCount      int   `json:"active_count"`
	TotalBytes       int64 `json:"total_bytes"`
	ReclaimableBytes int64 `json:"reclaimable_bytes"`
}

// DiskUsage reports Docker storage usage across images, containers, volumes,
// and build cache. Volumes are reported for visibility only and are never
// included in ReclaimableBytes so project databases cannot be auto-pruned.
type DiskUsage struct {
	Images      DiskCategory `json:"images"`
	Containers  DiskCategory `json:"containers"`
	Volumes     DiskCategory `json:"volumes"`
	BuildCache  DiskCategory `json:"build_cache"`
	TotalBytes  int64        `json:"total_bytes"`
	Reclaimable int64        `json:"reclaimable_bytes"`
}

// PruneOptions chooses which safe resource categories to clean up.
// Named volumes are intentionally excluded.
type PruneOptions struct {
	DanglingImages    bool `json:"dangling_images"`
	BuildCache        bool `json:"build_cache"`
	StoppedContainers bool `json:"stopped_containers"`
}

// PruneResult summarizes space reclaimed by PruneSafe.
type PruneResult struct {
	ImagesDeleted       int    `json:"images_deleted"`
	ImagesReclaimed     uint64 `json:"images_reclaimed_bytes"`
	BuildCacheDeleted   int    `json:"build_cache_deleted"`
	BuildCacheReclaimed uint64 `json:"build_cache_reclaimed_bytes"`
	ContainersDeleted   int    `json:"containers_deleted"`
	ContainersReclaimed uint64 `json:"containers_reclaimed_bytes"`
	TotalReclaimed      uint64 `json:"total_reclaimed_bytes"`
}

// DiskInspector is an optional capability on EngineClient for inspecting and
// safely pruning Docker disk usage.
type DiskInspector interface {
	DiskUsage(ctx context.Context) (*DiskUsage, error)
	PruneSafe(ctx context.Context, opts PruneOptions) (*PruneResult, error)
}

var _ DiskInspector = (*DockerEngine)(nil)

func isDanglingImage(repoTags []string) bool {
	if len(repoTags) == 0 {
		return true
	}
	for _, tag := range repoTags {
		if tag != "" && tag != "<none>:<none>" {
			return false
		}
	}
	return true
}

// DiskUsage queries Docker Engine for current storage usage.
func (e *DockerEngine) DiskUsage(ctx context.Context) (*DiskUsage, error) {
	du, err := e.cli.DiskUsage(ctx, types.DiskUsageOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to inspect Docker disk usage: %w", err)
	}
	return summarizeDiskUsage(du), nil
}

func summarizeDiskUsage(du types.DiskUsage) *DiskUsage {
	out := &DiskUsage{}

	var summedImageBytes int64
	for _, img := range du.Images {
		out.Images.TotalCount++
		sz := img.Size
		if sz < 0 {
			sz = 0
		}
		summedImageBytes += sz
		if img.Containers > 0 {
			out.Images.ActiveCount++
		} else if isDanglingImage(img.RepoTags) {
			unique := sz
			if img.SharedSize > 0 {
				unique = sz - img.SharedSize
				if unique < 0 {
					unique = 0
				}
			}
			out.Images.ReclaimableBytes += unique
		}
	}
	// Docker reports deduplicated image storage in LayersSize so shared base
	// layers are not double-counted across images.
	if du.LayersSize > 0 {
		out.Images.TotalBytes = du.LayersSize
	} else {
		out.Images.TotalBytes = summedImageBytes
	}

	for _, c := range du.Containers {
		out.Containers.TotalCount++
		sz := c.SizeRw
		if sz < 0 {
			sz = 0
		}
		out.Containers.TotalBytes += sz
		if c.State == "running" {
			out.Containers.ActiveCount++
		} else if c.Labels[LabelSLD] == "true" {
			// Only SLD-managed stopped containers are pruned by PruneSafe.
			out.Containers.ReclaimableBytes += sz
		}
	}

	for _, v := range du.Volumes {
		out.Volumes.TotalCount++
		if v.UsageData != nil {
			if v.UsageData.RefCount > 0 {
				out.Volumes.ActiveCount++
			}
			if v.UsageData.Size > 0 {
				out.Volumes.TotalBytes += v.UsageData.Size
			}
		}
	}

	for _, bc := range du.BuildCache {
		out.BuildCache.TotalCount++
		sz := bc.Size
		if sz < 0 {
			sz = 0
		}
		out.BuildCache.TotalBytes += sz
		if bc.InUse {
			out.BuildCache.ActiveCount++
		} else {
			out.BuildCache.ReclaimableBytes += sz
		}
	}

	out.TotalBytes = out.Images.TotalBytes + out.Containers.TotalBytes + out.Volumes.TotalBytes + out.BuildCache.TotalBytes
	out.Reclaimable = out.Images.ReclaimableBytes + out.Containers.ReclaimableBytes + out.BuildCache.ReclaimableBytes
	return out
}

// PruneSafe removes only the requested safe categories (dangling images, build
// cache, and/or SLD-managed stopped containers). Named volumes and non-SLD
// containers are never pruned.
func (e *DockerEngine) PruneSafe(ctx context.Context, opts PruneOptions) (*PruneResult, error) {
	res := &PruneResult{}

	if opts.StoppedContainers {
		report, err := e.cli.ContainersPrune(ctx, filters.NewArgs(filters.Arg("label", LabelSLD+"=true")))
		if err != nil {
			return nil, fmt.Errorf("failed to prune stopped SLD containers: %w", err)
		}
		res.ContainersDeleted = len(report.ContainersDeleted)
		res.ContainersReclaimed = report.SpaceReclaimed
		res.TotalReclaimed += report.SpaceReclaimed
	}

	if opts.DanglingImages {
		report, err := e.cli.ImagesPrune(ctx, filters.NewArgs(filters.Arg("dangling", "true")))
		if err != nil {
			return nil, fmt.Errorf("failed to prune dangling images: %w", err)
		}
		deleted := 0
		for _, item := range report.ImagesDeleted {
			if item.Deleted != "" {
				deleted++
			}
		}
		res.ImagesDeleted = deleted
		res.ImagesReclaimed = report.SpaceReclaimed
		res.TotalReclaimed += report.SpaceReclaimed
	}

	if opts.BuildCache {
		report, err := e.cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to prune build cache: %w", err)
		}
		res.BuildCacheDeleted = len(report.CachesDeleted)
		res.BuildCacheReclaimed = report.SpaceReclaimed
		res.TotalReclaimed += report.SpaceReclaimed
	}

	return res, nil
}

