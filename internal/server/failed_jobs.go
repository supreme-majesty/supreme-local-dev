package server

// Failed Jobs & Dead-Letter Queue (DLQ) Viewer: inspects, searches, retries,
// forgets, and flushes failed background jobs across:
//   1. SQL `failed_jobs` tables (Laravel / generic MySQL, MariaDB, PostgreSQL)
//   2. Redis failed/dead ZSETs (BullMQ `bull:*:failed`, Sidekiq `dead`, Horizon)
//   3. RabbitMQ Dead-Letter Queues (`*dlq*`, `*dead*`, `*failed*`, or DLX targets)

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

var (
	failedJobIntIDRe = regexp.MustCompile(`^[0-9]{1,20}$`)
	failedJobUUIDRe  = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
)

// FailedJobSource describes one discovered failed-job backend for a project.
type FailedJobSource struct {
	Kind      string `json:"kind"`      // sql | redis | rabbitmq
	Ref       string `json:"ref"`       // container:db | container:key | vhost:queue
	Label     string `json:"label"`     // human-friendly label
	Count     int    `json:"count"`
	CanRetry  bool   `json:"can_retry"`
	CanForget bool   `json:"can_forget"`
	CanFlush  bool   `json:"can_flush"`
	Error     string `json:"error,omitempty"`
}

// FailedJobItem is a normalized failed job / DLQ message across all backends.
type FailedJobItem struct {
	ID         string `json:"id"`
	UUID       string `json:"uuid,omitempty"`
	Source     string `json:"source"`     // sql | redis | rabbitmq
	SourceRef  string `json:"source_ref"` // matches FailedJobSource.Ref
	Connection string `json:"connection,omitempty"`
	Queue      string `json:"queue"`
	JobName    string `json:"job_name"`
	Payload    string `json:"payload"`
	Exception  string `json:"exception,omitempty"`
	FailedAt   string `json:"failed_at,omitempty"`
	CanRetry   bool   `json:"can_retry"`
	CanForget  bool   `json:"can_forget"`
}

// redisFailedJobsLua scans up to 50 failed/dead keys and returns normalized items as JSON.
const redisFailedJobsLua = `
local cursor = "0"
local keys = {}
local seen = {}
local function collect(pattern)
  cursor = "0"
  for iter = 1, 10 do
    local res = redis.call('SCAN', cursor, 'MATCH', pattern, 'COUNT', 200)
    cursor = res[1]
    for _, k in ipairs(res[2]) do
      if not seen[k] and #keys < 40 then
        seen[k] = true
        table.insert(keys, k)
      end
    end
    if cursor == "0" or #keys >= 40 then break end
  end
end
collect('*failed*')
collect('dead')
collect('*:dead')

local out = {}
for _, k in ipairs(keys) do
  local t = redis.call('TYPE', k)['ok']
  if t == 'zset' then
    local len = redis.call('ZCARD', k)
    if len > 0 then
      local items = redis.call('ZREVRANGE', k, 0, 49, 'WITHSCORES')
      local bullPrefix = string.match(k, '^(bull:.-):failed$')
      for i = 1, #items, 2 do
        local member = items[i]
        local score = items[i+1]
        if bullPrefix then
          local h = redis.call('HGETALL', bullPrefix .. ':' .. member)
          local fields = {}
          for j = 1, #h, 2 do fields[h[j]] = h[j+1] end
          table.insert(out, {
            key = k,
            kind = 'bullmq',
            queue = string.sub(bullPrefix, 6),
            id = member,
            job_name = fields['name'] or member,
            payload = fields['data'] or '',
            exception = (fields['failedReason'] or '') .. (fields['stacktrace'] and ('\n' .. fields['stacktrace']) or ''),
            score = score
          })
        else
          table.insert(out, {
            key = k,
            kind = 'zset',
            queue = k,
            id = member,
            payload = member,
            score = score
          })
        end
      end
    end
  end
end
if #out == 0 then
  return '[]'
end
return cjson.encode(out)
`

// redisBullRetryLua moves one failed BullMQ job ID back to its wait list.
const redisBullRetryLua = `
local failedKey = KEYS[1]
local waitKey = KEYS[2]
local jobKey = KEYS[3]
local jobId = ARGV[1]
local removed = redis.call('ZREM', failedKey, jobId)
if removed == 0 then
  return 0
end
redis.call('HDEL', jobKey, 'failedReason', 'finishedOn', 'stacktrace')
redis.call('RPUSH', waitKey, jobId)
return 1
`

func (s *Server) registerFailedJobs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/failed-jobs", s.handleListFailedJobs)
	mux.HandleFunc("POST /api/v2/projects/{id}/failed-jobs/retry", s.handleRetryFailedJob)
	mux.HandleFunc("POST /api/v2/projects/{id}/failed-jobs/forget", s.handleForgetFailedJob)
	mux.HandleFunc("POST /api/v2/projects/{id}/failed-jobs/flush", s.handleFlushFailedJobs)
}

func (s *Server) handleListFailedJobs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}

	sourceFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}

	artisanContainer := s.findArtisanContainer(r.Context(), p.Root)
	hasArtisan := artisanContainer != ""

	sources := []FailedJobSource{}
	jobs := []FailedJobItem{}

	// 1. SQL failed_jobs
	if sourceFilter == "" || sourceFilter == "all" || sourceFilter == "sql" {
		sqlSources, sqlJobs := s.inspectSQLFailedJobs(r.Context(), p.Root, hasArtisan, limit)
		sources = append(sources, sqlSources...)
		jobs = append(jobs, sqlJobs...)
	}

	// 2. Redis failed/dead queues
	if sourceFilter == "" || sourceFilter == "all" || sourceFilter == "redis" {
		redisSources, redisJobs := s.inspectRedisFailedJobs(r.Context(), p.Root)
		sources = append(sources, redisSources...)
		jobs = append(jobs, redisJobs...)
	}

	// 3. RabbitMQ dead-letter queues
	if sourceFilter == "" || sourceFilter == "all" || sourceFilter == "rabbitmq" {
		rmqSources, rmqJobs := s.inspectRabbitDLQ(r.Context())
		sources = append(sources, rmqSources...)
		jobs = append(jobs, rmqJobs...)
	}

	// Apply search filter.
	if search != "" {
		filtered := jobs[:0]
		for _, j := range jobs {
			if strings.Contains(strings.ToLower(j.Queue), search) ||
				strings.Contains(strings.ToLower(j.JobName), search) ||
				strings.Contains(strings.ToLower(j.Payload), search) ||
				strings.Contains(strings.ToLower(j.Exception), search) ||
				strings.Contains(strings.ToLower(j.ID), search) ||
				strings.Contains(strings.ToLower(j.UUID), search) {
				filtered = append(filtered, j)
			}
		}
		jobs = filtered
	}
	if len(jobs) > limit {
		jobs = jobs[:limit]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"project_id":  id,
		"has_artisan": hasArtisan,
		"sources":     sources,
		"jobs":        jobs,
		"total":       len(jobs),
	})
}

func (s *Server) findArtisanContainer(ctx context.Context, root string) string {
	if _, err := os.Stat(filepath.Join(root, "artisan")); err != nil {
		return ""
	}
	ident, err := s.opts.Env.ProjectIdentity(root)
	if err != nil {
		return ""
	}
	containers, err := s.opts.Engine.ListProjectContainers(ctx, ident.ID)
	if err != nil {
		return ""
	}
	var fallback string
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		if c.Service == "app" || c.Service == "php" || strings.Contains(strings.ToLower(c.Image), "php") {
			return c.Name
		}
		if fallback == "" && !strings.HasPrefix(c.Service, "worker-") && dbEngine(c.Image) == "" && !isRedisImage(c.Image) {
			fallback = c.Name
		}
	}
	return fallback
}

func (s *Server) projectDBServers(ctx context.Context, root string) ([]*DBServer, string) {
	_, envDB := projectEnvDatabase(root)
	ident, err := s.opts.Env.ProjectIdentity(root)
	if err != nil {
		return nil, envDB
	}
	containers, err := s.opts.Engine.ListProjectContainers(ctx, ident.ID)
	if err != nil {
		return nil, envDB
	}
	var servers []*DBServer
	for _, c := range containers {
		eng := dbEngine(c.Image)
		if eng == "" {
			continue
		}
		srv := &DBServer{
			Container: c.Name,
			Engine:    eng,
			Image:     c.Image,
			State:     c.State,
		}
		if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil && info.Config != nil {
			srv.cred = credentialsFromEnv(eng, info.Config.Env)
			if envDB == "" {
				if eng == "postgres" {
					srv.Main = envValue(info.Config.Env, "POSTGRES_DB")
				} else {
					srv.Main = envValue(info.Config.Env, "MARIADB_DATABASE", "MYSQL_DATABASE")
				}
			}
		} else {
			srv.cred = credentialsFromEnv(eng, nil)
		}
		if envDB != "" {
			srv.Main = envDB
		}
		servers = append(servers, srv)
	}
	return servers, envDB
}

func (s *Server) dbQueryInDB(ctx context.Context, srv *DBServer, dbName, sql string) (string, error) {
	var out bytes.Buffer
	var args []string
	if srv.Engine == "postgres" {
		if dbName == "" {
			dbName = "postgres"
		}
		args = []string{"-d", dbName, "-At", "-v", "ON_ERROR_STOP=1", "-c", sql}
	} else {
		args = []string{"-N", "-B"}
		if dbName != "" {
			args = append(args, dbName)
		}
		args = append(args, "-e", sql)
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.dbRun(qctx, srv, "client", args, nil, &out); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (s *Server) inspectSQLFailedJobs(ctx context.Context, root string, hasArtisan bool, limit int) ([]FailedJobSource, []FailedJobItem) {
	servers, envDB := s.projectDBServers(ctx, root)
	var sources []FailedJobSource
	var jobs []FailedJobItem

	for _, srv := range servers {
		if srv.State != "running" {
			continue
		}
		dbName := envDB
		if dbName == "" {
			dbName = srv.Main
		}
		if dbName == "" {
			if err := s.loadDatabases(ctx, srv, envDB); err == nil && srv.Main != "" {
				dbName = srv.Main
			}
		}
		if dbName == "" {
			continue
		}
		ref := srv.Container + ":" + dbName
		label := fmt.Sprintf("SQL (%s · %s)", srv.Engine, dbName)

		// Check whether `failed_jobs` table exists.
		var checkSQL string
		if srv.Engine == "postgres" {
			checkSQL = "SELECT CASE WHEN to_regclass('public.failed_jobs') IS NULL THEN '0' ELSE '1' END"
		} else {
			checkSQL = "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'failed_jobs'"
		}
		existsOut, err := s.dbQueryInDB(ctx, srv, dbName, checkSQL)
		if err != nil {
			sources = append(sources, FailedJobSource{Kind: "sql", Ref: ref, Label: label, Error: err.Error()})
			continue
		}
		if strings.TrimSpace(existsOut) == "" || strings.TrimSpace(existsOut) == "0" {
			continue
		}

		// Fetch rows losslessly.
		var parsed []FailedJobItem
		if srv.Engine == "postgres" {
			q := fmt.Sprintf(
				"SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id::text AS id, COALESCE(uuid::text, '') AS uuid, COALESCE(connection, '') AS connection, COALESCE(queue, '') AS queue, COALESCE(payload, '') AS payload, COALESCE(exception, '') AS exception, COALESCE(failed_at::text, '') AS failed_at FROM failed_jobs ORDER BY id DESC LIMIT %d) t",
				limit,
			)
			rawJSON, err := s.dbQueryInDB(ctx, srv, dbName, q)
			if err != nil {
				// Retry without uuid column for older schemas.
				qNoUUID := fmt.Sprintf(
					"SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id::text AS id, '' AS uuid, COALESCE(connection, '') AS connection, COALESCE(queue, '') AS queue, COALESCE(payload, '') AS payload, COALESCE(exception, '') AS exception, COALESCE(failed_at::text, '') AS failed_at FROM failed_jobs ORDER BY id DESC LIMIT %d) t",
					limit,
				)
				rawJSON, err = s.dbQueryInDB(ctx, srv, dbName, qNoUUID)
			}
			if err != nil {
				sources = append(sources, FailedJobSource{Kind: "sql", Ref: ref, Label: label, Error: err.Error()})
				continue
			}
			var rows []struct {
				ID         string `json:"id"`
				UUID       string `json:"uuid"`
				Connection string `json:"connection"`
				Queue      string `json:"queue"`
				Payload    string `json:"payload"`
				Exception  string `json:"exception"`
				FailedAt   string `json:"failed_at"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &rows) == nil {
				for _, r := range rows {
					parsed = append(parsed, FailedJobItem{
						ID:         r.ID,
						UUID:       r.UUID,
						Source:     "sql",
						SourceRef:  ref,
						Connection: r.Connection,
						Queue:      r.Queue,
						JobName:    extractJobDisplayName(r.Payload, "Job #"+r.ID),
						Payload:    r.Payload,
						Exception:  r.Exception,
						FailedAt:   r.FailedAt,
						CanRetry:   hasArtisan,
						CanForget:  true,
					})
				}
			}
		} else {
			// MySQL / MariaDB: strip TO_BASE64's 76-char line wraps so -B batch output stays single-line.
			q := fmt.Sprintf(
				"SELECT id, COALESCE(uuid,''), COALESCE(connection,''), COALESCE(queue,''), COALESCE(REPLACE(REPLACE(TO_BASE64(payload), '\\n', ''), '\\r', ''),''), COALESCE(REPLACE(REPLACE(TO_BASE64(exception), '\\n', ''), '\\r', ''),''), COALESCE(failed_at,'') FROM failed_jobs ORDER BY id DESC LIMIT %d",
				limit,
			)
			tsv, err := s.dbQueryInDB(ctx, srv, dbName, q)
			if err != nil {
				qNoUUID := fmt.Sprintf(
					"SELECT id, '', COALESCE(connection,''), COALESCE(queue,''), COALESCE(REPLACE(REPLACE(TO_BASE64(payload), '\\n', ''), '\\r', ''),''), COALESCE(REPLACE(REPLACE(TO_BASE64(exception), '\\n', ''), '\\r', ''),''), COALESCE(failed_at,'') FROM failed_jobs ORDER BY id DESC LIMIT %d",
					limit,
				)
				tsv, err = s.dbQueryInDB(ctx, srv, dbName, qNoUUID)
			}
			if err != nil {
				sources = append(sources, FailedJobSource{Kind: "sql", Ref: ref, Label: label, Error: err.Error()})
				continue
			}
			for _, line := range strings.Split(strings.TrimSpace(tsv), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				cols := strings.Split(line, "\t")
				if len(cols) < 7 {
					continue
				}
				payload := decodeBase64BestEffort(cols[4])
				exc := decodeBase64BestEffort(cols[5])
				parsed = append(parsed, FailedJobItem{
					ID:         cols[0],
					UUID:       cols[1],
					Source:     "sql",
					SourceRef:  ref,
					Connection: cols[2],
					Queue:      cols[3],
					JobName:    extractJobDisplayName(payload, "Job #"+cols[0]),
					Payload:    payload,
					Exception:  exc,
					FailedAt:   cols[6],
					CanRetry:   hasArtisan,
					CanForget:  true,
				})
			}
		}

		sources = append(sources, FailedJobSource{
			Kind:      "sql",
			Ref:       ref,
			Label:     label,
			Count:     len(parsed),
			CanRetry:  hasArtisan,
			CanForget: true,
			CanFlush:  true,
		})
		jobs = append(jobs, parsed...)
	}
	return sources, jobs
}

func decodeBase64BestEffort(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "NULL" {
		return ""
	}
	// Strip literal \n / \r escapes produced by MySQL -B mode if TO_BASE64 wrapped lines.
	cleaned := strings.NewReplacer(`\n`, "", `\r`, "", "\n", "", "\r", "").Replace(s)
	b, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return s
	}
	return string(b)
}

func extractJobDisplayName(payload, fallback string) string {
	var obj map[string]any
	if json.Unmarshal([]byte(payload), &obj) == nil {
		for _, k := range []string{"displayName", "job", "class", "name", "type"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return fallback
}

func (s *Server) inspectRedisFailedJobs(ctx context.Context, root string) ([]FailedJobSource, []FailedJobItem) {
	// Discover project-owned Redis first; fall back to shared Redis if the project references Redis.
	instances := s.listRedisInstances(ctx)
	if len(instances) == 0 {
		return nil, nil
	}
	projID := ""
	if ident, err := s.opts.Env.ProjectIdentity(root); err == nil {
		projID = ident.ID
	}
	var targets []redisInstance
	for _, inst := range instances {
		if inst.State != "running" {
			continue
		}
		if projID != "" && inst.Project == projID {
			targets = append(targets, inst)
		}
	}
	if len(targets) == 0 {
		// Check if project .env or config references Redis before scanning shared Redis.
		_, envRaw, _, _ := readProjectEnvVars(root, ".env")
		cfgRaw, _ := os.ReadFile(filepath.Join(root, ".sld", "config.yaml"))
		joined := strings.ToLower(string(envRaw) + "\n" + string(cfgRaw))
		if strings.Contains(joined, "redis") || strings.Contains(joined, "bull") || strings.Contains(joined, "sidekiq") || strings.Contains(joined, "horizon") {
			for _, inst := range instances {
				if inst.State == "running" && inst.Shared {
					targets = append(targets, inst)
					break
				}
			}
		}
	}

	var sources []FailedJobSource
	var jobs []FailedJobItem

	for _, inst := range targets {
		raw, err := s.redisExec(ctx, inst.ID, 0, "EVAL", redisFailedJobsLua, "0")
		if err != nil {
			continue
		}
		var rows []struct {
			Key       string `json:"key"`
			Kind      string `json:"kind"`
			Queue     string `json:"queue"`
			ID        string `json:"id"`
			JobName   string `json:"job_name"`
			Payload   string `json:"payload"`
			Exception string `json:"exception"`
			Score     string `json:"score"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &rows); err != nil || len(rows) == 0 {
			continue
		}
		byKey := map[string]*FailedJobSource{}
		for _, r := range rows {
			ref := inst.ID + ":" + r.Key
			src := byKey[ref]
			if src == nil {
				src = &FailedJobSource{
					Kind:      "redis",
					Ref:       ref,
					Label:     fmt.Sprintf("Redis (%s · %s)", inst.Label, r.Key),
					CanRetry:  r.Kind == "bullmq",
					CanForget: true,
					CanFlush:  true,
				}
				byKey[ref] = src
			}
			src.Count++

			jobName := r.JobName
			queue := r.Queue
			exc := strings.TrimSpace(r.Exception)
			payload := r.Payload
			failedAt := formatUnixScore(r.Score)

			// Parse Sidekiq dead JSON payloads cleanly.
			if r.Kind == "zset" {
				var sk map[string]any
				if json.Unmarshal([]byte(r.Payload), &sk) == nil {
					if c, ok := sk["class"].(string); ok && c != "" {
						jobName = c
					}
					if q, ok := sk["queue"].(string); ok && q != "" {
						queue = q
					}
					if ec, ok := sk["error_class"].(string); ok && ec != "" {
						em, _ := sk["error_message"].(string)
						exc = strings.TrimSpace(ec + ": " + em)
					}
				}
			}
			if jobName == "" {
				jobName = extractJobDisplayName(payload, r.ID)
			}

			jobs = append(jobs, FailedJobItem{
				ID:         r.ID,
				Source:     "redis",
				SourceRef:  ref,
				Connection: inst.ID,
				Queue:      queue,
				JobName:    jobName,
				Payload:    payload,
				Exception:  exc,
				FailedAt:   failedAt,
				CanRetry:   r.Kind == "bullmq",
				CanForget:  true,
			})
		}
		for _, src := range byKey {
			sources = append(sources, *src)
		}
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Ref < sources[j].Ref })
	return sources, jobs
}

func formatUnixScore(score string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(score), 64)
	if err != nil || f <= 0 {
		return ""
	}
	// BullMQ uses ms timestamps (> 1e12), Sidekiq uses seconds.
	if f > 1e12 {
		return time.UnixMilli(int64(f)).UTC().Format(time.RFC3339)
	}
	if f > 1e9 {
		return time.Unix(int64(f), 0).UTC().Format(time.RFC3339)
	}
	return ""
}

func isFailedRedisKey(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" {
		return false
	}
	lower := strings.ToLower(k)
	return strings.Contains(lower, "failed") || lower == "dead" || strings.HasSuffix(lower, ":dead")
}

func (s *Server) validateProjectRedisContainer(ctx context.Context, root, containerName string) error {
	containerName = strings.TrimSpace(containerName)
	if containerName == "" {
		return errors.New("redis container name is required")
	}
	projID := ""
	if ident, err := s.opts.Env.ProjectIdentity(root); err == nil {
		projID = ident.ID
	}
	for _, inst := range s.listRedisInstances(ctx) {
		if inst.ID != containerName {
			continue
		}
		if inst.State != "running" {
			return fmt.Errorf("Redis container %s is %s", inst.ID, inst.State)
		}
		if inst.Shared || (projID != "" && inst.Project == projID) {
			return nil
		}
		return fmt.Errorf("Redis container %s does not belong to this project", containerName)
	}
	return fmt.Errorf("unknown Redis container %q", containerName)
}

func isRabbitDLQName(name string, dlxTargets map[string]bool) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	return dlxTargets[lower] || strings.Contains(lower, "dlq") || strings.Contains(lower, "dead") || strings.Contains(lower, "failed")
}

func (s *Server) isRabbitDLQ(ctx context.Context, vhost, qName string) bool {
	if isRabbitDLQName(qName, nil) {
		return true
	}
	raw, code, err := s.doRabbit(ctx, http.MethodGet, "/api/queues", nil)
	if err != nil || code >= 300 {
		return false
	}
	var queues []struct {
		Vhost     string         `json:"vhost"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(raw, &queues) != nil {
		return false
	}
	dlxTargets := map[string]bool{}
	for _, q := range queues {
		qv := q.Vhost
		if qv == "" {
			qv = "/"
		}
		if qv != vhost {
			continue
		}
		if rk, ok := q.Arguments["x-dead-letter-routing-key"].(string); ok && rk != "" {
			dlxTargets[strings.ToLower(rk)] = true
		}
	}
	return isRabbitDLQName(qName, dlxTargets)
}

func (s *Server) inspectRabbitDLQ(ctx context.Context) ([]FailedJobSource, []FailedJobItem) {
	raw, code, err := s.doRabbit(ctx, http.MethodGet, "/api/queues", nil)
	if err != nil || code >= 300 {
		return nil, nil
	}
	var queues []struct {
		Name      string         `json:"name"`
		Vhost     string         `json:"vhost"`
		Messages  int            `json:"messages"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(raw, &queues) != nil {
		return nil, nil
	}

	dlxTargets := map[string]bool{}
	for _, q := range queues {
		if rk, ok := q.Arguments["x-dead-letter-routing-key"].(string); ok && rk != "" {
			dlxTargets[strings.ToLower(rk)] = true
		}
	}

	var sources []FailedJobSource
	var jobs []FailedJobItem
	for _, q := range queues {
		if !isRabbitDLQName(q.Name, dlxTargets) {
			continue
		}
		vhost := q.Vhost
		if vhost == "" {
			vhost = "/"
		}
		ref := vhost + "|" + q.Name
		src := FailedJobSource{
			Kind:      "rabbitmq",
			Ref:       ref,
			Label:     fmt.Sprintf("RabbitMQ DLQ (%s)", q.Name),
			Count:     q.Messages,
			CanRetry:  false,
			CanForget: false,
			CanFlush:  true,
		}
		if q.Messages > 0 {
			ep := fmt.Sprintf("/api/queues/%s/%s/get", url.PathEscape(vhost), url.PathEscape(q.Name))
			msgRaw, msgCode, err := s.doRabbit(ctx, http.MethodPost, ep, map[string]any{
				"count":    25,
				"ackmode":  "ack_requeue_true",
				"encoding": "auto",
			})
			if err == nil && msgCode < 300 {
				var msgs []struct {
					Payload    string         `json:"payload"`
					Exchange   string         `json:"exchange"`
					RoutingKey string         `json:"routing_key"`
					Properties map[string]any `json:"properties"`
				}
				if json.Unmarshal(msgRaw, &msgs) == nil {
					for i, m := range msgs {
						id := fmt.Sprintf("%s#%d", q.Name, i+1)
						if mid, ok := m.Properties["message_id"].(string); ok && mid != "" {
							id = mid
						}
						jobs = append(jobs, FailedJobItem{
							ID:         id,
							Source:     "rabbitmq",
							SourceRef:  ref,
							Connection: vhost,
							Queue:      q.Name,
							JobName:    extractJobDisplayName(m.Payload, m.RoutingKey),
							Payload:    m.Payload,
							Exception:  fmt.Sprintf("exchange=%s routing_key=%s", m.Exchange, m.RoutingKey),
							CanRetry:   false,
							CanForget:  false,
						})
					}
				}
			}
		}
		sources = append(sources, src)
	}
	return sources, jobs
}

// --- Retry / Forget / Flush ---

func (s *Server) handleRetryFailedJob(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Source    string `json:"source"`
		SourceRef string `json:"source_ref"`
		ID        string `json:"id"`
		UUID      string `json:"uuid"`
		All       bool   `json:"all"`
	}
	if err := decodeBody(r, 8192, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Source)) {
	case "", "sql":
		containerName := s.findArtisanContainer(r.Context(), p.Root)
		if containerName == "" {
			writeError(w, http.StatusConflict, "no running Laravel/Artisan container found to retry SQL jobs (start the project first)")
			return
		}
		target := "all"
		if !req.All {
			if failedJobUUIDRe.MatchString(req.UUID) {
				target = req.UUID
			} else if failedJobIntIDRe.MatchString(req.ID) {
				target = req.ID
			} else {
				writeError(w, http.StatusBadRequest, "provide a valid numeric id, uuid, or all=true")
				return
			}
		}
		out, err := s.execArtisanInContainer(r.Context(), p.Root, containerName, "queue:retry", target)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": strings.TrimSpace(out)})

	case "redis":
		containerName, key, ok := strings.Cut(req.SourceRef, ":")
		if !ok || !strings.HasPrefix(key, "bull:") || !strings.HasSuffix(key, ":failed") {
			writeError(w, http.StatusBadRequest, "Redis retry is currently supported for BullMQ bull:<queue>:failed queues")
			return
		}
		if err := s.validateProjectRedisContainer(r.Context(), p.Root, containerName); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.ID) == "" {
			writeError(w, http.StatusBadRequest, "job id is required")
			return
		}
		prefix := strings.TrimSuffix(key, ":failed")
		waitKey := prefix + ":wait"
		jobKey := prefix + ":" + req.ID
		out, err := s.redisExec(r.Context(), containerName, 0, "EVAL", redisBullRetryLua, "3", key, waitKey, jobKey, req.ID)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if strings.TrimSpace(out) == "0" {
			writeError(w, http.StatusNotFound, "job was not found in "+key)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requeued": req.ID})

	default:
		writeError(w, http.StatusBadRequest, "retry is supported for sql and redis (BullMQ) sources")
	}
}

func (s *Server) handleForgetFailedJob(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Source    string `json:"source"`
		SourceRef string `json:"source_ref"`
		ID        string `json:"id"`
		UUID      string `json:"uuid"`
	}
	if err := decodeBody(r, 8192, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Source)) {
	case "", "sql":
		var where string
		switch {
		case failedJobIntIDRe.MatchString(req.ID):
			where = "id = " + req.ID
		case failedJobUUIDRe.MatchString(req.UUID):
			where = "uuid = '" + req.UUID + "'"
		default:
			writeError(w, http.StatusBadRequest, "valid numeric id or uuid is required")
			return
		}
		srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, req.SourceRef)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if _, err := s.dbQueryInDB(r.Context(), srv, dbName, "DELETE FROM failed_jobs WHERE "+where); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	case "redis":
		containerName, key, ok := strings.Cut(req.SourceRef, ":")
		if !ok || containerName == "" || key == "" || req.ID == "" {
			writeError(w, http.StatusBadRequest, "source_ref (container:key) and id are required")
			return
		}
		if err := s.validateProjectRedisContainer(r.Context(), p.Root, containerName); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !isFailedRedisKey(key) {
			writeError(w, http.StatusBadRequest, "refusing to modify non-failed Redis key")
			return
		}
		if _, err := s.redisExec(r.Context(), containerName, 0, "ZREM", key, req.ID); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if strings.HasPrefix(key, "bull:") && strings.HasSuffix(key, ":failed") {
			prefix := strings.TrimSuffix(key, ":failed")
			_, _ = s.redisExec(r.Context(), containerName, 0, "DEL", prefix+":"+req.ID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	default:
		writeError(w, http.StatusBadRequest, "forget is supported for sql and redis sources")
	}
}

func (s *Server) handleFlushFailedJobs(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Source    string `json:"source"`
		SourceRef string `json:"source_ref"`
	}
	if err := decodeBody(r, 8192, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Source)) {
	case "", "sql":
		srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, req.SourceRef)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if _, err := s.dbQueryInDB(r.Context(), srv, dbName, "DELETE FROM failed_jobs"); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	case "redis":
		containerName, key, ok := strings.Cut(req.SourceRef, ":")
		if !ok || containerName == "" || key == "" {
			writeError(w, http.StatusBadRequest, "source_ref (container:key) is required")
			return
		}
		if err := s.validateProjectRedisContainer(r.Context(), p.Root, containerName); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !isFailedRedisKey(key) {
			writeError(w, http.StatusBadRequest, "refusing to flush non-failed Redis key")
			return
		}
		if _, err := s.redisExec(r.Context(), containerName, 0, "DEL", key); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	case "rabbitmq":
		vhost, qName, ok := strings.Cut(req.SourceRef, "|")
		if !ok || qName == "" {
			writeError(w, http.StatusBadRequest, "source_ref (vhost|queue) is required")
			return
		}
		if vhost == "" {
			vhost = "/"
		}
		if !s.isRabbitDLQ(r.Context(), vhost, qName) {
			writeError(w, http.StatusBadRequest, "refusing to flush non-DLQ RabbitMQ queue")
			return
		}
		ep := fmt.Sprintf("/api/queues/%s/%s/contents", url.PathEscape(vhost), url.PathEscape(qName))
		raw, code, err := s.doRabbit(r.Context(), http.MethodDelete, ep, nil)
		if err != nil {
			writeError(w, code, err.Error())
			return
		}
		if code >= 300 {
			writeError(w, code, string(raw))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	default:
		writeError(w, http.StatusBadRequest, "unsupported source")
	}
}

func (s *Server) resolveSQLSourceRef(ctx context.Context, root, ref string) (*DBServer, string, error) {
	servers, envDB := s.projectDBServers(ctx, root)
	if len(servers) == 0 {
		return nil, "", errors.New("no database container found for this project")
	}
	wantContainer, wantDB, hasColon := strings.Cut(ref, ":")
	for _, srv := range servers {
		if srv.State != "running" {
			continue
		}
		if hasColon && wantContainer != "" && srv.Container != wantContainer {
			continue
		}
		dbName := wantDB
		if dbName == "" {
			dbName = envDB
		}
		if dbName == "" {
			dbName = srv.Main
		}
		if dbName != "" {
			return srv, dbName, nil
		}
	}
	return nil, "", errors.New("matching running database container not found")
}

func (s *Server) execArtisanInContainer(ctx context.Context, root, containerName string, artisanArgs ...string) (string, error) {
	executor, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		return "", errors.New("Docker engine does not support container exec")
	}
	workdir := "/var/www/html"
	if cfg, err := config.LoadFromFile(root); err == nil {
		if pa := cfg.PrimaryApp(); pa != nil && pa.Path != "" && pa.Path != "." {
			workdir = "/var/www/html/" + strings.TrimPrefix(filepath.ToSlash(pa.Path), "/")
		}
	}
	cmd := append([]string{"php", "artisan"}, artisanArgs...)
	ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code, err := executor.Exec(ectx, containerName, docker.ExecOptions{
		Cmd:        cmd,
		WorkingDir: workdir,
		Stdout:     &stdout,
		Stderr:     &stderr,
	})
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

// Compile-time check that reconcile.ActualContainer stays imported if used in tests.
var _ *reconcile.ActualContainer

