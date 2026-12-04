package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestParseCronAndNextAfter(t *testing.T) {
	// Every 15 minutes
	expr, err := parseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("parse */15: %v", err)
	}
	base := time.Date(2026, 6, 10, 14, 7, 0, 0, time.UTC)
	next := expr.nextAfter(base)
	want := time.Date(2026, 6, 10, 14, 15, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("expected %v, got %v", want, next)
	}
	if !expr.matches(want) || expr.matches(base) {
		t.Fatalf("matches mismatch")
	}

	// Weekly Sunday 03:00 (dow 7 == 0)
	weekly, err := parseCron("0 3 * * 7")
	if err != nil {
		t.Fatalf("parse weekly: %v", err)
	}
	wed := time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC) // Wednesday
	sun := weekly.nextAfter(wed)
	if sun.Weekday() != time.Sunday || sun.Hour() != 3 || sun.Minute() != 0 {
		t.Fatalf("expected Sunday 03:00, got %v (%s)", sun, sun.Weekday())
	}

	// Shorthand @daily
	daily, err := parseCron("@daily")
	if err != nil {
		t.Fatalf("parse @daily: %v", err)
	}
	if !daily.matches(time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("@daily should match midnight")
	}

	// Invalid expressions rejected
	for _, bad := range []string{"", "* * *", "60 * * * *", "* 25 * * *", "*/0 * * * *"} {
		if _, err := parseCron(bad); err == nil {
			t.Fatalf("expected error for bad cron %q", bad)
		}
	}
}

type fakeScheduleEngine struct {
	fakeEngine
	pruned docker.PruneOptions
}

func (e *fakeScheduleEngine) DiskUsage(context.Context) (*docker.DiskUsage, error) {
	return &docker.DiskUsage{}, nil
}

func (e *fakeScheduleEngine) PruneSafe(_ context.Context, opts docker.PruneOptions) (*docker.PruneResult, error) {
	e.pruned = opts
	return &docker.PruneResult{
		ImagesDeleted:     2,
		BuildCacheDeleted: 4,
		TotalReclaimed:    50 << 20,
	}, nil
}

func TestSchedulesCRUDAndExecution(t *testing.T) {
	dataDir := t.TempDir()
	eng := &fakeScheduleEngine{}
	srv := New(Options{Engine: eng, Env: hostenv.Host(dataDir)})
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Create a docker_prune schedule
	body := `{
		"name": "Nightly Safe Cleanup",
		"enabled": true,
		"cron": "0 3 * * *",
		"kind": "docker_prune",
		"prune_options": {"dangling_images": true, "build_cache": true, "stopped_containers": false}
	}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/schedules", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create schedule: %d %s", rec.Code, rec.Body.String())
	}
	var created Schedule
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created: %v %+v", err, created)
	}
	if created.NextRunAt.IsZero() {
		t.Fatal("expected NextRunAt to be populated")
	}

	// 2. Run directly via executeSchedule
	summary, err := srv.executeSchedule(context.Background(), created)
	if err != nil {
		t.Fatalf("executeSchedule: %v", err)
	}
	if !strings.Contains(summary, "2 images") || !eng.pruned.DanglingImages || !eng.pruned.BuildCache {
		t.Fatalf("unexpected prune summary=%q opts=%+v", summary, eng.pruned)
	}

	// 3. Toggle disabled and switch kind via PUT — stale prune_options must be cleared.
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/api/v2/schedules/"+created.ID, strings.NewReader(`{"enabled": false, "kind": "db_checkpoint", "project_id": "proj-1", "label": "nightly"}`)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("update schedule: %d %s", putRec.Code, putRec.Body.String())
	}
	var updated Schedule
	_ = json.Unmarshal(putRec.Body.Bytes(), &updated)
	if updated.Enabled || updated.Kind != "db_checkpoint" || updated.PruneOptions != nil {
		t.Fatalf("expected disabled db_checkpoint with nil PruneOptions, got %+v", updated)
	}

	// 4. Delete
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v2/schedules/"+created.ID, nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete schedule: %d %s", delRec.Code, delRec.Body.String())
	}

	// 5. Verify list is empty
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v2/schedules", nil))
	var list []Schedule
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list) != 0 {
		t.Fatalf("expected 0 schedules, got %d", len(list))
	}
}

