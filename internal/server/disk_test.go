package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

type fakeDiskEngine struct {
	fakeEngine
	usage     docker.DiskUsage
	lastPrune docker.PruneOptions
	pruneRes  docker.PruneResult
}

func (e *fakeDiskEngine) DiskUsage(context.Context) (*docker.DiskUsage, error) {
	cp := e.usage
	return &cp, nil
}

func (e *fakeDiskEngine) PruneSafe(_ context.Context, opts docker.PruneOptions) (*docker.PruneResult, error) {
	e.lastPrune = opts
	if opts.DanglingImages {
		e.usage.Images.ReclaimableBytes = 0
	}
	if opts.BuildCache {
		e.usage.BuildCache.ReclaimableBytes = 0
	}
	e.usage.Reclaimable = e.usage.Images.ReclaimableBytes + e.usage.Containers.ReclaimableBytes + e.usage.BuildCache.ReclaimableBytes
	cp := e.pruneRes
	return &cp, nil
}

func TestDiskUsageAndSafePruneAPI(t *testing.T) {
	eng := &fakeDiskEngine{
		usage: docker.DiskUsage{
			Images:      docker.DiskCategory{TotalCount: 10, ActiveCount: 6, TotalBytes: 2 << 30, ReclaimableBytes: 400 << 20},
			Containers:  docker.DiskCategory{TotalCount: 8, ActiveCount: 5, TotalBytes: 50 << 20, ReclaimableBytes: 10 << 20},
			Volumes:     docker.DiskCategory{TotalCount: 12, ActiveCount: 12, TotalBytes: 1 << 30, ReclaimableBytes: 0},
			BuildCache:  docker.DiskCategory{TotalCount: 30, ActiveCount: 2, TotalBytes: 600 << 20, ReclaimableBytes: 550 << 20},
			TotalBytes:  (2 << 30) + (50 << 20) + (1 << 30) + (600 << 20),
			Reclaimable: (400 << 20) + (10 << 20) + (550 << 20),
		},
		pruneRes: docker.PruneResult{
			ImagesDeleted:       4,
			ImagesReclaimed:     400 << 20,
			BuildCacheDeleted:   28,
			BuildCacheReclaimed: 550 << 20,
			TotalReclaimed:      950 << 20,
		},
	}

	auth, token := newAuth(t)
	srv := New(Options{Engine: eng, Env: hostenv.Host(t.TempDir()), Auth: auth, Workspaces: []string{t.TempDir()}, Version: "test"})
	mux := http.NewServeMux()
	srv.Register(mux)
	h := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// GET /api/v2/system/disk returns breakdown and marks volumes non-reclaimable.
	rec := call("GET", "/api/v2/system/disk", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET disk = %d: %s", rec.Code, rec.Body)
	}
	var du struct {
		Supported   bool                `json:"supported"`
		Volumes     docker.DiskCategory `json:"volumes"`
		Reclaimable int64               `json:"reclaimable_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &du); err != nil || !du.Supported || du.Volumes.ReclaimableBytes != 0 || du.Reclaimable <= 0 {
		t.Fatalf("unexpected disk usage: %+v (%v)", du, err)
	}

	// Reject empty prune request.
	if rec := call("POST", "/api/v2/system/disk/prune", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty prune = %d, want 400", rec.Code)
	}

	// Safe prune runs only selected categories and returns updated usage.
	rec = call("POST", "/api/v2/system/disk/prune", `{"dangling_images":true,"build_cache":true,"stopped_containers":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prune = %d: %s", rec.Code, rec.Body)
	}
	if !eng.lastPrune.DanglingImages || !eng.lastPrune.BuildCache || eng.lastPrune.StoppedContainers {
		t.Errorf("unexpected prune options forwarded: %+v", eng.lastPrune)
	}
	if !strings.Contains(rec.Body.String(), `"images_deleted":4`) || !strings.Contains(rec.Body.String(), `"build_cache_deleted":28`) {
		t.Errorf("unexpected prune response: %s", rec.Body)
	}
}

