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
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

type fakeRedisEngine struct {
	fakeEngine
	execCount int
}

func (e *fakeRedisEngine) Exec(_ context.Context, _ string, opts docker.ExecOptions) (int, error) {
	e.execCount++
	cmd := strings.Join(opts.Cmd, " ")
	switch {
	case strings.Contains(cmd, "EVAL") && strings.Contains(cmd, "SCAN"):
		_, _ = opts.Stdout.Write([]byte(`{"cursor":"0","dbsize":2,"keys":[{"key":"laravel_cache:users","type":"string","ttl":120},{"key":"queues:default","type":"list","ttl":-1}]}` + "\n"))
	case strings.Contains(cmd, "EVAL") && strings.Contains(cmd, "HGETALL"):
		_, _ = opts.Stdout.Write([]byte(`{"key":"user:1","type":"hash","ttl":60,"length":1,"value":{"bio":"line1\nline2"}}` + "\n"))
	case strings.Contains(cmd, "INFO memory"):
		_, _ = opts.Stdout.Write([]byte("used_memory_human:1.25M\n"))
	case strings.Contains(cmd, "DEL"):
		_, _ = opts.Stdout.Write([]byte("1\n"))
	case strings.Contains(cmd, "FLUSHDB"):
		_, _ = opts.Stdout.Write([]byte("OK\n"))
	}
	return 0, nil
}

func (e *fakeRedisEngine) RunEphemeral(_ context.Context, _ *reconcile.DesiredContainer, _ docker.ExecOptions) (int, error) {
	return 0, nil
}

func TestRedisBrowserAPI(t *testing.T) {
	eng := &fakeRedisEngine{
		fakeEngine: fakeEngine{
			containers: []*reconcile.ActualContainer{
				{ID: "r1", Name: "sld-plugin-redis", Image: "redis:7-alpine", State: "running", Labels: map[string]string{pluginLabel: "redis"}},
				{ID: "r2", Name: "sld-stopped-redis", Image: "redis:7-alpine", State: "exited", Service: docker.ServiceRedis, Labels: map[string]string{docker.LabelProject: "p1"}},
			},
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

	// List instances.
	rec := call("GET", "/api/v2/redis/instances", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sld-plugin-redis"`) {
		t.Fatalf("GET instances = %d: %s", rec.Code, rec.Body)
	}

	// Stopped container returns 409 consistently on detail/delete/flush.
	if rec := call("GET", "/api/v2/redis/key?instance=sld-stopped-redis&db=0&key=a", ""); rec.Code != http.StatusConflict {
		t.Fatalf("stopped redis key = %d, want 409", rec.Code)
	}
	if rec := call("GET", "/api/v2/redis/keys?instance=sld-plugin-redis&db=abc", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid db param = %d, want 400", rec.Code)
	}

	// Scan keys executes at most 2 docker execs (1 Lua SCAN+TYPE+TTL+DBSIZE + 1 INFO memory).
	eng.execCount = 0
	rec = call("GET", "/api/v2/redis/keys?instance=sld-plugin-redis&db=0&match=*", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET keys = %d: %s", rec.Code, rec.Body)
	}
	if eng.execCount > 2 {
		t.Errorf("GET keys ran %d docker execs, want <= 2", eng.execCount)
	}
	var keysResp struct {
		DBSize     int64             `json:"dbsize"`
		UsedMemory string            `json:"used_memory"`
		Keys       []redisKeySummary `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keysResp); err != nil {
		t.Fatal(err)
	}
	if keysResp.DBSize != 2 || keysResp.UsedMemory != "1.25M" || len(keysResp.Keys) != 2 {
		t.Fatalf("unexpected keys response: %+v", keysResp)
	}

	// Inspect hash key with embedded newline preserves value losslessly in 1 exec.
	eng.execCount = 0
	rec = call("GET", "/api/v2/redis/key?instance=sld-plugin-redis&db=0&key=user:1", "")
	if rec.Code != http.StatusOK || eng.execCount != 1 {
		t.Fatalf("GET key = %d (execs=%d): %s", rec.Code, eng.execCount, rec.Body)
	}
	var detail redisKeyDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	m, _ := detail.Value.(map[string]any)
	if m["bio"] != "line1\nline2" {
		t.Errorf("hash value corrupted: %+v", detail.Value)
	}

	// Delete key & flush DB.
	if rec := call("DELETE", "/api/v2/redis/key?instance=sld-plugin-redis&db=0&key=user:1", ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE key = %d: %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/v2/redis/flush", `{"instance":"sld-plugin-redis","db":0}`); rec.Code != http.StatusOK {
		t.Fatalf("POST flush = %d: %s", rec.Code, rec.Body)
	}
}
