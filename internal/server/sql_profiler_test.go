package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestAnalyzeSQLSamplesDetectsNPlusOneAndNormalizes(t *testing.T) {
	now := time.Now().UTC()
	var samples []sqlSampleEvent
	for i := 1; i <= 7; i++ {
		samples = append(samples, sqlSampleEvent{
			Query:     "SELECT * FROM order_items WHERE order_id = " + string(rune('0'+i)) + " AND status = 'active'",
			Time:      now.Add(time.Duration(i*10) * time.Millisecond),
			TraceID:   "trace-abc-123",
			DurationM: 12.5,
		})
	}
	digests, alerts := analyzeSQLSamples(samples, "otel")
	if len(digests) != 1 {
		t.Fatalf("expected 1 normalized digest, got %+v", digests)
	}
	if digests[0].Fingerprint != "SELECT * FROM order_items WHERE order_id = ? AND status = ?" || digests[0].Count != 7 {
		t.Fatalf("unexpected digest: %+v", digests[0])
	}
	if len(alerts) != 1 || alerts[0].Count != 7 {
		t.Fatalf("expected 1 N+1 alert for 7 calls, got %+v", alerts)
	}
}

func TestSQLProfilerMySQLLiveProfileAndExplain(t *testing.T) {
	srv, ws, fe := newTestServer(t)
	projDir := filepath.Join(ws, "shop-sql")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM php:8.3-fpm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: shop-sql\napps:\n  app:\n    runtime: php\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("DB_DATABASE=shop_db\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	psDigest := base64.StdEncoding.EncodeToString([]byte("SELECT * FROM orders WHERE email = ?"))
	var seenResetSQL string
	eng := &failedJobsFakeEngine{
		fakeEngine: fe,
		onExec: func(container string, cmd []string) (string, int, error) {
			joined := strings.Join(cmd, " ")
			if strings.Contains(joined, "SELECT @@GLOBAL.general_log, @@GLOBAL.log_output") {
				return "0\tFILE\n", 0, nil
			}
			if strings.Contains(joined, "SELECT @@GLOBAL.general_log") {
				return "1\n", 0, nil
			}
			if strings.Contains(joined, "TRUNCATE TABLE mysql.general_log") {
				seenResetSQL = joined
			}
			if strings.Contains(joined, "events_statements_summary_by_digest") {
				return psDigest + "\t12\t960.00\t80.00\t140.00\t4800\t12\n", 0, nil
			}
			if strings.Contains(joined, "EXPLAIN ") {
				return "1\tSIMPLE\torders\tALL\tNULL\tNULL\tNULL\tNULL\t4800\tUsing where\n", 0, nil
			}
			return "", 0, nil
		},
	}
	eng.containers = []*reconcile.ActualContainer{
		{
			ID: "db1", Name: "sld-" + ident.ID + "-db", Service: "db", Image: "mariadb:11", State: "running",
			Labels: map[string]string{docker.LabelProject: ident.ID},
		},
	}
	srv.opts.Engine = eng

	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Profile returns slow query & missing-index hint.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+ident.ID+"/sql-profiler", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prof SQLProfileResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatal(err)
	}
	if !prof.Available || len(prof.Digests) != 1 || !prof.Digests[0].IsSlow || len(prof.IndexHints) != 1 {
		t.Fatalf("unexpected sql profile: %+v", prof)
	}

	// 2. EXPLAIN rejects parameterized ? and mutations, succeeds on concrete SELECT.
	badBody, _ := json.Marshal(map[string]any{"sql": "SELECT * FROM orders WHERE id = ?"})
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/sql-profiler/explain", bytes.NewReader(badBody)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for placeholder ?, got %d", recBad.Code)
	}

	okBody, _ := json.Marshal(map[string]any{"sql": "SELECT * FROM orders WHERE id = 5"})
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/sql-profiler/explain", bytes.NewReader(okBody)))
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), "SIMPLE") {
		t.Fatalf("explain status=%d body=%s", recOK.Code, recOK.Body.String())
	}

	// 3. Reset pauses general_log before TRUNCATE when active.
	recReset := httptest.NewRecorder()
	mux.ServeHTTP(recReset, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/sql-profiler/reset", nil))
	if recReset.Code != http.StatusOK || !strings.Contains(seenResetSQL, "SET GLOBAL general_log = 'OFF'; TRUNCATE TABLE mysql.general_log; SET GLOBAL general_log = 'ON'") {
		t.Fatalf("expected safe general_log toggle around TRUNCATE, status=%d sql=%q", recReset.Code, seenResetSQL)
	}
}

