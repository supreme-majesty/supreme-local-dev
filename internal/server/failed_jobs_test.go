package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type failedJobsFakeEngine struct {
	*fakeEngine
	execLog []string
	onExec  func(container string, cmd []string) (string, int, error)
}

func (f *failedJobsFakeEngine) Exec(ctx context.Context, containerName string, opts docker.ExecOptions) (int, error) {
	f.execLog = append(f.execLog, containerName+":"+strings.Join(opts.Cmd, " "))
	if f.onExec != nil {
		out, code, err := f.onExec(containerName, opts.Cmd)
		if opts.Stdout != nil && out != "" {
			_, _ = opts.Stdout.Write([]byte(out))
		}
		return code, err
	}
	return 0, nil
}

func (f *failedJobsFakeEngine) RunEphemeral(ctx context.Context, desired *reconcile.DesiredContainer, opts docker.ExecOptions) (int, error) {
	return 0, nil
}

func TestFailedJobsSQLAndRabbitMQListRetryForgetFlush(t *testing.T) {
	srv, ws, fe := newTestServer(t)
	projDir := filepath.Join(ws, "orders")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM php:8.3-fpm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: orders\napps:\n  app:\n    runtime: php\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "artisan"), []byte("#!/usr/bin/env php\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("DB_DATABASE=orders_db\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	payloadJSON := `{"displayName":"App\\Jobs\\SendReceipt","data":{"order":42}}`
	excText := "RuntimeException: SMTP timeout\n#0 /app/Jobs/SendReceipt.php(18)"
	tsvRow := "7\t550e8400-e29b-41d4-a716-446655440000\tdatabase\temails\t" +
		base64.StdEncoding.EncodeToString([]byte(payloadJSON)) + "\t" +
		base64.StdEncoding.EncodeToString([]byte(excText)) + "\t2026-12-06 10:00:00\n"

	execEng := &failedJobsFakeEngine{
		fakeEngine: fe,
		onExec: func(container string, cmd []string) (string, int, error) {
			joined := strings.Join(cmd, " ")
			if strings.Contains(joined, "information_schema.TABLES") {
				return "1\n", 0, nil
			}
			if strings.Contains(joined, "TO_BASE64") {
				return tsvRow, 0, nil
			}
			if strings.Contains(joined, "queue:retry") {
				return "The failed job [550e8400-e29b-41d4-a716-446655440000] has been pushed back onto the queue!\n", 0, nil
			}
			return "", 0, nil
		},
	}
	execEng.containers = []*reconcile.ActualContainer{
		{
			ID: "c-app", Name: "sld-" + ident.ID + "-app", Service: "app", Image: "insightifytech/sld-php:8.3", State: "running",
			Labels: map[string]string{docker.LabelProject: ident.ID},
		},
		{
			ID: "c-db", Name: "sld-" + ident.ID + "-db", Service: "db", Image: "mariadb:11", State: "running",
			Labels: map[string]string{docker.LabelProject: ident.ID},
		},
	}
	srv.opts.Engine = execEng

	// Stub RabbitMQ management API with one DLQ.
	purgedDLQ := false
	rmqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/queues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "orders.dlq", "vhost": "/", "messages": 1, "arguments": map[string]any{}},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/get"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"payload":     `{"name":"ChargeCard","order":99}`,
					"exchange":    "orders.dlx",
					"routing_key": "orders.dlq",
					"properties":  map[string]any{"message_id": "msg-99"},
				},
			})
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/contents"):
			purgedDLQ = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rmqSrv.Close()
	srv.rabbitURL = rmqSrv.URL

	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. List failed jobs across SQL + RabbitMQ DLQ.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+ident.ID+"/failed-jobs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		HasArtisan bool              `json:"has_artisan"`
		Sources    []FailedJobSource `json:"sources"`
		Jobs       []FailedJobItem   `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if !listResp.HasArtisan {
		t.Fatalf("expected has_artisan=true")
	}
	if len(listResp.Jobs) != 2 {
		t.Fatalf("expected 2 failed jobs (1 sql + 1 rabbitmq), got %+v", listResp.Jobs)
	}
	if listResp.Jobs[0].JobName != `App\Jobs\SendReceipt` || !strings.Contains(listResp.Jobs[0].Exception, "SMTP timeout") {
		t.Fatalf("unexpected sql job: %+v", listResp.Jobs[0])
	}
	if listResp.Jobs[1].Source != "rabbitmq" || listResp.Jobs[1].JobName != "ChargeCard" {
		t.Fatalf("unexpected rabbitmq job: %+v", listResp.Jobs[1])
	}

	// 2. Retry SQL job via artisan.
	retryBody, _ := json.Marshal(map[string]any{
		"source": "sql",
		"uuid":   "550e8400-e29b-41d4-a716-446655440000",
	})
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/retry", bytes.NewReader(retryBody)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("retry status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Forget SQL job rejects SQL injection and accepts valid numeric ID.
	badForget, _ := json.Marshal(map[string]any{"source": "sql", "id": "7 OR 1=1"})
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/forget", bytes.NewReader(badForget)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid id, got %d", recBad.Code)
	}

	goodForget, _ := json.Marshal(map[string]any{"source": "sql", "source_ref": "sld-" + ident.ID + "-db:orders_db", "id": "7"})
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/forget", bytes.NewReader(goodForget)))
	if rec3.Code != http.StatusOK {
		t.Fatalf("forget status=%d body=%s", rec3.Code, rec3.Body.String())
	}

	// 4. Flush RabbitMQ DLQ succeeds; flushing a non-DLQ queue is rejected.
	badRMQ, _ := json.Marshal(map[string]any{"source": "rabbitmq", "source_ref": "/|orders.live"})
	recBadRMQ := httptest.NewRecorder()
	mux.ServeHTTP(recBadRMQ, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/flush", bytes.NewReader(badRMQ)))
	if recBadRMQ.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 flushing non-DLQ queue, got %d body=%s", recBadRMQ.Code, recBadRMQ.Body.String())
	}

	flushBody, _ := json.Marshal(map[string]any{"source": "rabbitmq", "source_ref": "/|orders.dlq"})
	rec4 := httptest.NewRecorder()
	mux.ServeHTTP(rec4, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/flush", bytes.NewReader(flushBody)))
	if rec4.Code != http.StatusOK || !purgedDLQ {
		t.Fatalf("flush rabbit status=%d purged=%v body=%s", rec4.Code, purgedDLQ, rec4.Body.String())
	}

	// 5. Redis guards: reject unknown container and non-failed key.
	badRedisCont, _ := json.Marshal(map[string]any{"source": "redis", "source_ref": "some-other-container:bull:q:failed"})
	recBadRC := httptest.NewRecorder()
	mux.ServeHTTP(recBadRC, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/flush", bytes.NewReader(badRedisCont)))
	if recBadRC.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-redis container, got %d body=%s", recBadRC.Code, recBadRC.Body.String())
	}

	// Add a valid project Redis container and verify non-failed key is still blocked.
	execEng.containers = append(execEng.containers, &reconcile.ActualContainer{
		ID: "c-redis", Name: "sld-" + ident.ID + "-redis", Service: "redis", Image: "redis:7-alpine", State: "running",
		Labels: map[string]string{docker.LabelProject: ident.ID},
	})
	badRedisKey, _ := json.Marshal(map[string]any{"source": "redis", "source_ref": "sld-" + ident.ID + "-redis:users:sessions"})
	recBadRK := httptest.NewRecorder()
	mux.ServeHTTP(recBadRK, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/failed-jobs/flush", bytes.NewReader(badRedisKey)))
	if recBadRK.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-failed redis key, got %d body=%s", recBadRK.Code, recBadRK.Body.String())
	}
}

func TestDecodeBase64BestEffortHandlesMySQLWrappedEscapes(t *testing.T) {
	longStack := strings.Repeat("RuntimeException: database deadlock at /var/www/html/app/Jobs/SyncOrders.php:142\n", 4)
	encoded := base64.StdEncoding.EncodeToString([]byte(longStack))
	// Simulate MySQL -B escaping TO_BASE64's 76-char newline wraps as literal "\n".
	var wrapped strings.Builder
	for i := 0; i < len(encoded); i += 76 {
		end := i + 76
		if end > len(encoded) {
			end = len(encoded)
		}
		if i > 0 {
			wrapped.WriteString(`\n`)
		}
		wrapped.WriteString(encoded[i:end])
	}
	if got := decodeBase64BestEffort(wrapped.String()); got != longStack {
		t.Fatalf("wrapped base64 did not decode cleanly: got %q", got)
	}
}

