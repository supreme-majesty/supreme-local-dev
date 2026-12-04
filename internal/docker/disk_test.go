package docker

import (
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
)

func TestSummarizeDiskUsageDeduplicatesImagesAndScopesContainers(t *testing.T) {
	du := types.DiskUsage{
		LayersSize: 1500, // deduplicated across images (less than 1000+1000+600)
		Images: []*image.Summary{
			{RepoTags: []string{"php:8.3"}, Size: 1000, SharedSize: 500, Containers: 1},
			{RepoTags: []string{"<none>:<none>"}, Size: 1000, SharedSize: 700, Containers: 0}, // 300 unique reclaimable
			{RepoTags: []string{"node:22"}, Size: 600, SharedSize: 200, Containers: 0},        // tagged, not dangling
		},
		Containers: []*types.Container{
			{State: "running", SizeRw: 100, Labels: map[string]string{LabelSLD: "true"}},
			{State: "exited", SizeRw: 250, Labels: map[string]string{LabelSLD: "true"}},  // SLD stopped: reclaimable
			{State: "exited", SizeRw: 400, Labels: map[string]string{"other": "project"}}, // non-SLD: NOT reclaimable
		},
		Volumes: []*volume.Volume{
			{UsageData: &volume.UsageData{Size: 900, RefCount: 0}}, // never reclaimable
		},
		BuildCache: []*types.BuildCache{
			{Size: 200, InUse: true},
			{Size: 350, InUse: false},
		},
	}

	got := summarizeDiskUsage(du)
	if got.Images.TotalBytes != 1500 {
		t.Errorf("Images.TotalBytes = %d, want 1500 (LayersSize)", got.Images.TotalBytes)
	}
	if got.Images.ReclaimableBytes != 300 {
		t.Errorf("Images.ReclaimableBytes = %d, want 300 (Size - SharedSize)", got.Images.ReclaimableBytes)
	}
	if got.Containers.TotalBytes != 750 {
		t.Errorf("Containers.TotalBytes = %d, want 750", got.Containers.TotalBytes)
	}
	if got.Containers.ReclaimableBytes != 250 {
		t.Errorf("Containers.ReclaimableBytes = %d, want 250 (SLD-managed only)", got.Containers.ReclaimableBytes)
	}
	if got.Volumes.ReclaimableBytes != 0 {
		t.Errorf("Volumes.ReclaimableBytes = %d, want 0", got.Volumes.ReclaimableBytes)
	}
	if got.BuildCache.ReclaimableBytes != 350 {
		t.Errorf("BuildCache.ReclaimableBytes = %d, want 350", got.BuildCache.ReclaimableBytes)
	}
	if got.Reclaimable != 300+250+350 {
		t.Errorf("Reclaimable = %d, want 900", got.Reclaimable)
	}
}

