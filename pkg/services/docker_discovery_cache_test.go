package services

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoverDatabasesSlowDocker(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	result := []DiscoveredDatabase{{ID: "db1", Networks: []string{"net"}}}
	d := &DockerDiscoveryService{discover: func(ctx context.Context) ([]DiscoveredDatabase, error) {
		runs.Add(1)
		<-release
		return result, nil
	}}

	// Docker is slower than the caller waits: no result yet, an error.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	if _, err := d.DiscoverDatabaseContainers(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	cancel()
	// A second caller joins the run in flight instead of starting another.
	done := make(chan []DiscoveredDatabase)
	go func() {
		dbs, _ := d.DiscoverDatabaseContainers(context.Background())
		done <- dbs
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if dbs := <-done; len(dbs) != 1 || dbs[0].ID != "db1" {
		t.Fatalf("dbs = %+v", dbs)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}

	// Reused while fresh, and callers get their own copy.
	dbs, _ := d.DiscoverDatabaseContainers(context.Background())
	dbs[0].Networks[0] = "changed"
	if again, _ := d.DiscoverDatabaseContainers(context.Background()); again[0].Networks[0] != "net" || runs.Load() != 1 {
		t.Fatalf("cache: %+v, runs %d", again, runs.Load())
	}

	// Once stale, a slow refresh does not hide what was found before.
	d.dbMu.Lock()
	d.dbCacheAt = time.Now().Add(-time.Minute)
	d.dbMu.Unlock()
	slow := make(chan struct{})
	d.discover = func(ctx context.Context) ([]DiscoveredDatabase, error) {
		<-slow
		return nil, errors.New("docker gone")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if dbs, err := d.DiscoverDatabaseContainers(ctx); err != nil || len(dbs) != 1 {
		t.Fatalf("stale = %+v, %v", dbs, err)
	}
	close(slow)
}
