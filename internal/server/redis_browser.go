package server

// Redis Browser & Queue Inspector: discovers SLD's shared Redis (compose stack
// or plugin) plus every project's own Redis container, and inspects keys/values
// using non-blocking SCAN + Lua cjson in a single `docker exec redis-cli` call
// so listing is fast and multi-line values are 100% lossless.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

type redisInstance struct {
	ID      string `json:"id"`      // container name
	Label   string `json:"label"`   // human-friendly label
	Project string `json:"project"` // "" for shared SLD Redis
	State   string `json:"state"`
	Shared  bool   `json:"shared,omitempty"`
}

type redisKeySummary struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	TTL  int64  `json:"ttl"` // -1 = no expiry, -2 = missing, >= 0 seconds
}

type redisKeyDetail struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	TTL   int64  `json:"ttl"`
	Value any    `json:"value"`
	Len   int    `json:"length"`
}

// redisScanLua scans keys and returns cursor, dbsize, and up to 100 key
// summaries ({key, type, ttl}) as a single JSON payload in one docker exec.
const redisScanLua = `
local res = redis.call('SCAN', ARGV[1], 'MATCH', ARGV[2], 'COUNT', ARGV[3])
local cursor = res[1]
local raw = res[2]
local dbsize = redis.call('DBSIZE')
local limit = math.min(#raw, 100)
local items = {}
for i = 1, limit do
  local k = raw[i]
  local t = redis.call('TYPE', k)['ok']
  local ttl = redis.call('TTL', k)
  table.insert(items, { key = k, type = t, ttl = ttl })
end
if #items == 0 then
  return cjson.encode({ cursor = cursor, dbsize = dbsize })
end
return cjson.encode({ cursor = cursor, dbsize = dbsize, keys = items })
`

// redisInspectLua fetches type, ttl, length, and value for KEYS[1] as JSON in
// one docker exec, preserving embedded newlines and special characters.
const redisInspectLua = `
local k = KEYS[1]
local t = redis.call('TYPE', k)['ok']
if not t or t == 'none' then
  return cjson.encode({ missing = true })
end
local ttl = redis.call('TTL', k)
if t == 'string' then
  local v = redis.call('GET', k)
  return cjson.encode({ key = k, type = t, ttl = ttl, length = #v, value = v })
elseif t == 'hash' then
  local flat = redis.call('HGETALL', k)
  local map = {}
  local n = 0
  for i = 1, #flat, 2 do
    map[flat[i]] = flat[i+1]
    n = n + 1
  end
  return cjson.encode({ key = k, type = t, ttl = ttl, length = n, value = map })
elseif t == 'list' then
  local len = redis.call('LLEN', k)
  local arr = redis.call('LRANGE', k, 0, 199)
  if #arr == 0 then
    return cjson.encode({ key = k, type = t, ttl = ttl, length = len, empty_list = true })
  end
  return cjson.encode({ key = k, type = t, ttl = ttl, length = len, value = arr })
elseif t == 'set' then
  local len = redis.call('SCARD', k)
  local arr = redis.call('SMEMBERS', k)
  if #arr == 0 then
    return cjson.encode({ key = k, type = t, ttl = ttl, length = len, empty_list = true })
  end
  return cjson.encode({ key = k, type = t, ttl = ttl, length = len, value = arr })
elseif t == 'zset' then
  local len = redis.call('ZCARD', k)
  local flat = redis.call('ZRANGE', k, 0, 199, 'WITHSCORES')
  local pairs = {}
  for i = 1, #flat, 2 do
    table.insert(pairs, { member = flat[i], score = flat[i+1] })
  end
  if #pairs == 0 then
    return cjson.encode({ key = k, type = t, ttl = ttl, length = len, empty_list = true })
  end
  return cjson.encode({ key = k, type = t, ttl = ttl, length = len, value = pairs })
end
return cjson.encode({ key = k, type = t, ttl = ttl, length = 0, value = '(unsupported Redis type: ' .. t .. ')' })
`

func (s *Server) registerRedisBrowser(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/redis/instances", s.handleRedisInstances)
	mux.HandleFunc("GET /api/v2/redis/keys", s.handleRedisKeys)
	mux.HandleFunc("GET /api/v2/redis/key", s.handleRedisKeyDetail)
	mux.HandleFunc("DELETE /api/v2/redis/key", s.handleRedisDeleteKey)
	mux.HandleFunc("POST /api/v2/redis/flush", s.handleRedisFlushDB)
}

func isRedisImage(img string) bool {
	base := strings.ToLower(path.Base(img))
	if i := strings.Index(base, ":"); i >= 0 {
		base = base[:i]
	}
	return base == "redis" || base == "valkey" || base == "dragonfly" || strings.HasPrefix(base, "redis-")
}

func (s *Server) listRedisInstances(ctx context.Context) []redisInstance {
	seen := map[string]bool{}
	var out []redisInstance

	addShared := func(name, label string) {
		if name == "" || seen[name] {
			return
		}
		info, err := s.opts.Engine.InspectContainer(ctx, name)
		if err != nil || info.ContainerJSONBase == nil || info.State == nil {
			return
		}
		cn := strings.TrimPrefix(info.Name, "/")
		if cn == "" {
			cn = name
		}
		if seen[cn] {
			return
		}
		seen[cn] = true
		out = append(out, redisInstance{
			ID:     cn,
			Label:  label,
			State:  info.State.Status,
			Shared: true,
		})
	}

	if stack := s.selfComposeProject(ctx); stack != "" {
		addShared(stack+"-redis-1", "Shared SLD Redis ("+stack+")")
	}
	addShared("sld-redis-1", "Shared SLD Redis")
	addShared("sld-plugin-redis", "Shared SLD Redis (plugin)")

	projNames := s.projectNames()
	if all, err := s.opts.Engine.ListAllContainers(ctx); err == nil {
		for _, c := range all {
			if seen[c.Name] {
				continue
			}
			if c.Labels[pluginLabel] == "redis" {
				seen[c.Name] = true
				out = append(out, redisInstance{
					ID:     c.Name,
					Label:  "Shared SLD Redis (plugin)",
					State:  c.State,
					Shared: true,
				})
				continue
			}
			if c.Service == docker.ServiceRedis || isRedisImage(c.Image) {
				seen[c.Name] = true
				pid := c.Labels[docker.LabelProject]
				pname := projNames[pid]
				if pname == "" {
					pname = pid
				}
				lbl := c.Name
				if pname != "" {
					lbl = pname + " (" + c.Name + ")"
				}
				out = append(out, redisInstance{
					ID:      c.Name,
					Label:   lbl,
					Project: pname,
					State:   c.State,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func (s *Server) resolveRunningRedis(ctx context.Context, w http.ResponseWriter, name string) (redisInstance, bool) {
	instances := s.listRedisInstances(ctx)
	if len(instances) == 0 {
		writeError(w, http.StatusNotFound, "no Redis containers found (enable Redis on the Plugins page or in a project)")
		return redisInstance{}, false
	}
	name = strings.TrimSpace(name)
	var found *redisInstance
	if name == "" {
		for i := range instances {
			if instances[i].State == "running" {
				found = &instances[i]
				break
			}
		}
		if found == nil {
			found = &instances[0]
		}
	} else {
		for i := range instances {
			if instances[i].ID == name {
				found = &instances[i]
				break
			}
		}
	}
	if found == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown Redis container %q", name))
		return redisInstance{}, false
	}
	if found.State != "running" {
		writeError(w, http.StatusConflict, found.ID+" is "+found.State+"; start it first")
		return redisInstance{}, false
	}
	return *found, true
}

func parseRedisDBParam(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	db, err := strconv.Atoi(raw)
	if err != nil || db < 0 || db > 15 {
		return 0, errors.New("db must be between 0 and 15")
	}
	return db, nil
}

func (s *Server) redisExec(ctx context.Context, containerName string, db int, args ...string) (string, error) {
	executor, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		return "", errors.New("Docker engine does not support container exec")
	}
	if db < 0 || db > 15 {
		return "", errors.New("db must be between 0 and 15")
	}
	cmd := append([]string{"redis-cli", "-n", strconv.Itoa(db), "--raw"}, args...)
	execCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code, err := executor.Exec(execCtx, containerName, docker.ExecOptions{
		Cmd:    cmd,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = fmt.Sprintf("redis-cli exited with code %d", code)
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func parseRedisInfoField(info, field string) string {
	prefix := field + ":"
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}

func (s *Server) handleRedisInstances(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"instances": s.listRedisInstances(r.Context())})
}

func (s *Server) handleRedisKeys(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.resolveRunningRedis(r.Context(), w, r.URL.Query().Get("instance"))
	if !ok {
		return
	}
	db, err := parseRedisDBParam(r.URL.Query().Get("db"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	match := strings.TrimSpace(r.URL.Query().Get("match"))
	if match == "" {
		match = "*"
	}
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	if cursor == "" {
		cursor = "0"
	}
	if _, err := strconv.ParseUint(cursor, 10, 64); err != nil {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return
	}
	count := 100
	if c, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil && c > 0 && c <= 200 {
		count = c
	}

	rawJSON, err := s.redisExec(r.Context(), inst.ID, db, "EVAL", redisScanLua, "0", cursor, match, strconv.Itoa(count))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var scanned struct {
		Cursor string            `json:"cursor"`
		DBSize int64             `json:"dbsize"`
		Keys   []redisKeySummary `json:"keys"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &scanned); err != nil {
		writeError(w, http.StatusBadGateway, "invalid Redis scan output: "+err.Error())
		return
	}
	if scanned.Keys == nil {
		scanned.Keys = []redisKeySummary{}
	}
	if scanned.Cursor == "" {
		scanned.Cursor = "0"
	}

	infoMem, _ := s.redisExec(r.Context(), inst.ID, db, "INFO", "memory")
	usedMem := parseRedisInfoField(infoMem, "used_memory_human")

	writeJSON(w, http.StatusOK, map[string]any{
		"instance":    inst,
		"db":          db,
		"dbsize":      scanned.DBSize,
		"used_memory": usedMem,
		"next_cursor": scanned.Cursor,
		"keys":        scanned.Keys,
	})
}

func (s *Server) handleRedisKeyDetail(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.resolveRunningRedis(r.Context(), w, r.URL.Query().Get("instance"))
	if !ok {
		return
	}
	db, err := parseRedisDBParam(r.URL.Query().Get("db"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		writeError(w, http.StatusBadRequest, "key is required")
		return
	}

	rawJSON, err := s.redisExec(r.Context(), inst.ID, db, "EVAL", redisInspectLua, "1", key)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var inspected struct {
		Missing   bool   `json:"missing"`
		EmptyList bool   `json:"empty_list"`
		Key       string `json:"key"`
		Type      string `json:"type"`
		TTL       int64  `json:"ttl"`
		Len       int    `json:"length"`
		Value     any    `json:"value"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &inspected); err != nil {
		writeError(w, http.StatusBadGateway, "invalid Redis key output: "+err.Error())
		return
	}
	if inspected.Missing {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}
	val := inspected.Value
	if inspected.EmptyList {
		val = []any{}
	}
	writeJSON(w, http.StatusOK, redisKeyDetail{
		Key:   inspected.Key,
		Type:  inspected.Type,
		TTL:   inspected.TTL,
		Len:   inspected.Len,
		Value: val,
	})
}

func (s *Server) handleRedisDeleteKey(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.resolveRunningRedis(r.Context(), w, r.URL.Query().Get("instance"))
	if !ok {
		return
	}
	db, err := parseRedisDBParam(r.URL.Query().Get("db"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		writeError(w, http.StatusBadRequest, "key is required")
		return
	}
	out, err := s.redisExec(r.Context(), inst.ID, db, "DEL", key)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	deleted, _ := strconv.Atoi(strings.TrimSpace(out))
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}

func (s *Server) handleRedisFlushDB(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Instance string `json:"instance"`
		DB       int    `json:"db"`
	}
	if err := decodeBody(r, 4096, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.DB < 0 || body.DB > 15 {
		writeError(w, http.StatusBadRequest, "db must be between 0 and 15")
		return
	}
	inst, ok := s.resolveRunningRedis(r.Context(), w, body.Instance)
	if !ok {
		return
	}
	if _, err := s.redisExec(r.Context(), inst.ID, body.DB, "FLUSHDB"); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"flushed": true, "db": body.DB})
}
