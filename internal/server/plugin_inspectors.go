package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
)

var meiliIndexUIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (s *Server) registerPluginInspectors(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/meili/overview", s.handleMeiliOverview)
	mux.HandleFunc("POST /api/v2/meili/search", s.handleMeiliSearch)
	mux.HandleFunc("DELETE /api/v2/meili/indexes/{uid}", s.handleMeiliDeleteIndex)

	mux.HandleFunc("GET /api/v2/rabbit/overview", s.handleRabbitOverview)
	mux.HandleFunc("POST /api/v2/rabbit/publish", s.handleRabbitPublish)
	mux.HandleFunc("POST /api/v2/rabbit/queues/purge", s.handleRabbitPurge)

	s.registerSoketi(mux)
}

func (s *Server) ensureSLDOnGlobalNet(ctx context.Context) {
	if s.opts.Engine != nil && s.opts.Env != nil && s.opts.Env.InContainer() && s.opts.Env.ContainerID() != "" {
		_ = s.opts.Engine.ConnectNetwork(ctx, orchestrate.GlobalNetwork, s.opts.Env.ContainerID())
	}
}

// --- Meilisearch ---

func (s *Server) resolveMeili(ctx context.Context) (baseURL, apiKey string, err error) {
	if s.meiliURL != "" {
		return strings.TrimRight(s.meiliURL, "/"), "sld-local-master-key", nil
	}
	def, _ := findPlugin("meilisearch")
	c, err := s.pluginContainer(ctx, def)
	if err != nil {
		return "", "", err
	}
	if c == nil || c.State != "running" {
		return "", "", errors.New("Meilisearch plugin is not running — install & start it above")
	}
	var cfgEnv []string
	if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil && info.Config != nil {
		cfgEnv = info.Config.Env
	}
	key := envValue(cfgEnv, "MEILI_MASTER_KEY")
	if key == "" {
		key = "sld-local-master-key"
	}
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		s.ensureSLDOnGlobalNet(ctx)
		return fmt.Sprintf("http://%s:7700", c.Name), key, nil
	}
	return "http://127.0.0.1:7700", key, nil
}

func (s *Server) doMeili(ctx context.Context, method, endpoint string, body any) ([]byte, int, error) {
	base, key, err := s.resolveMeili(ctx)
	if err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+endpoint, reader)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("could not reach Meilisearch: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, nil
}

func (s *Server) handleMeiliOverview(w http.ResponseWriter, r *http.Request) {
	statsRaw, code, err := s.doMeili(r.Context(), http.MethodGet, "/stats", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": err.Error(), "indexes": []any{}})
		return
	}
	if code >= 300 {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": fmt.Sprintf("Meilisearch HTTP %d: %s", code, string(statsRaw)), "indexes": []any{}})
		return
	}
	var stats struct {
		DatabaseSize int64 `json:"databaseSize"`
		Indexes      map[string]struct {
			NumberOfDocuments int  `json:"numberOfDocuments"`
			IsIndexing        bool `json:"isIndexing"`
		} `json:"indexes"`
	}
	_ = json.Unmarshal(statsRaw, &stats)

	type meiliIndexView struct {
		UID        string `json:"uid"`
		Documents  int    `json:"documents"`
		IsIndexing bool   `json:"is_indexing"`
	}
	indexes := make([]meiliIndexView, 0, len(stats.Indexes))
	for uid, info := range stats.Indexes {
		indexes = append(indexes, meiliIndexView{
			UID:        uid,
			Documents:  info.NumberOfDocuments,
			IsIndexing: info.IsIndexing,
		})
	}
	sort.Slice(indexes, func(i, j int) bool { return indexes[i].UID < indexes[j].UID })

	var tasksResp struct {
		Results []map[string]any `json:"results"`
	}
	if tRaw, tCode, tErr := s.doMeili(r.Context(), http.MethodGet, "/tasks?limit=10", nil); tErr == nil && tCode < 300 {
		_ = json.Unmarshal(tRaw, &tasksResp)
	}
	if tasksResp.Results == nil {
		tasksResp.Results = []map[string]any{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"available":     true,
		"database_size": stats.DatabaseSize,
		"indexes":       indexes,
		"recent_tasks":  tasksResp.Results,
	})
}

func (s *Server) handleMeiliSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Index string `json:"index"`
		Q     string `json:"q"`
		Limit int    `json:"limit"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if !meiliIndexUIDRe.MatchString(req.Index) {
		writeError(w, http.StatusBadRequest, "invalid index uid")
		return
	}
	if req.Limit <= 0 || req.Limit > 100 {
		req.Limit = 20
	}
	raw, code, err := s.doMeili(r.Context(), http.MethodPost, "/indexes/"+req.Index+"/search", map[string]any{
		"q":     req.Q,
		"limit": req.Limit,
	})
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

func (s *Server) handleMeiliDeleteIndex(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	if !meiliIndexUIDRe.MatchString(uid) {
		writeError(w, http.StatusBadRequest, "invalid index uid")
		return
	}
	path := "/indexes/" + uid
	if r.URL.Query().Get("documents_only") == "1" {
		path += "/documents"
	}
	raw, code, err := s.doMeili(r.Context(), http.MethodDelete, path, nil)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	if code >= 300 {
		writeError(w, code, string(raw))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "uid": uid})
}

// --- RabbitMQ ---

func (s *Server) resolveRabbit(ctx context.Context) (baseURL, user, pass string, err error) {
	if s.rabbitURL != "" {
		return strings.TrimRight(s.rabbitURL, "/"), "sld", "sld", nil
	}
	def, _ := findPlugin("rabbitmq")
	c, err := s.pluginContainer(ctx, def)
	if err != nil {
		return "", "", "", err
	}
	if c == nil || c.State != "running" {
		return "", "", "", errors.New("RabbitMQ plugin is not running — install & start it above")
	}
	var cfgEnv []string
	if info, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil && info.Config != nil {
		cfgEnv = info.Config.Env
	}
	user = envValue(cfgEnv, "RABBITMQ_DEFAULT_USER")
	if user == "" {
		user = "sld"
	}
	pass = envValue(cfgEnv, "RABBITMQ_DEFAULT_PASS")
	if pass == "" {
		pass = "sld"
	}
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		s.ensureSLDOnGlobalNet(ctx)
		return fmt.Sprintf("http://%s:15672", c.Name), user, pass, nil
	}
	return "http://127.0.0.1:15672", user, pass, nil
}

func (s *Server) doRabbit(ctx context.Context, method, endpoint string, body any) ([]byte, int, error) {
	base, user, pass, err := s.resolveRabbit(ctx)
	if err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+endpoint, reader)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	req.SetBasicAuth(user, pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("could not reach RabbitMQ Management API: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, nil
}

func (s *Server) handleRabbitOverview(w http.ResponseWriter, r *http.Request) {
	ovRaw, code, err := s.doRabbit(r.Context(), http.MethodGet, "/api/overview", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": err.Error(), "queues": []any{}, "exchanges": []any{}})
		return
	}
	if code >= 300 {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": fmt.Sprintf("RabbitMQ HTTP %d", code), "queues": []any{}, "exchanges": []any{}})
		return
	}
	var ov struct {
		RabbitMQVersion string `json:"rabbitmq_version"`
		ClusterName     string `json:"cluster_name"`
	}
	_ = json.Unmarshal(ovRaw, &ov)

	type rabbitQueue struct {
		Name        string `json:"name"`
		VHost       string `json:"vhost"`
		State       string `json:"state"`
		Messages    int    `json:"messages"`
		Ready       int    `json:"messages_ready"`
		Unacked     int    `json:"messages_unacknowledged"`
		Consumers   int    `json:"consumers"`
	}
	var queues []rabbitQueue
	if qRaw, qCode, qErr := s.doRabbit(r.Context(), http.MethodGet, "/api/queues", nil); qErr == nil && qCode < 300 {
		_ = json.Unmarshal(qRaw, &queues)
	}
	if queues == nil {
		queues = []rabbitQueue{}
	}

	type rabbitExchange struct {
		Name  string `json:"name"`
		VHost string `json:"vhost"`
		Type  string `json:"type"`
	}
	var rawExchanges []rabbitExchange
	if eRaw, eCode, eErr := s.doRabbit(r.Context(), http.MethodGet, "/api/exchanges", nil); eErr == nil && eCode < 300 {
		_ = json.Unmarshal(eRaw, &rawExchanges)
	}
	exchanges := make([]rabbitExchange, 0, len(rawExchanges))
	for _, ex := range rawExchanges {
		if ex.Name == "" {
			ex.Name = "(default)"
		}
		exchanges = append(exchanges, ex)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"available": true,
		"version":   ov.RabbitMQVersion,
		"queues":    queues,
		"exchanges": exchanges,
	})
}

func (s *Server) handleRabbitPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VHost      string `json:"vhost"`
		Exchange   string `json:"exchange"`
		RoutingKey string `json:"routing_key"`
		Payload    string `json:"payload"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.VHost == "" {
		req.VHost = "/"
	}
	if req.Exchange == "" || req.Exchange == "(default)" {
		req.Exchange = "amq.default"
	}
	if strings.TrimSpace(req.RoutingKey) == "" {
		writeError(w, http.StatusBadRequest, "routing_key is required")
		return
	}
	endpoint := fmt.Sprintf("/api/exchanges/%s/%s/publish", url.PathEscape(req.VHost), url.PathEscape(req.Exchange))
	raw, code, err := s.doRabbit(r.Context(), http.MethodPost, endpoint, map[string]any{
		"properties":       map[string]any{"content_type": "application/json"},
		"routing_key":      req.RoutingKey,
		"payload":          req.Payload,
		"payload_encoding": "string",
	})
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	if code >= 300 {
		writeError(w, code, string(raw))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleRabbitPurge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VHost string `json:"vhost"`
		Name  string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.VHost == "" {
		req.VHost = "/"
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "queue name is required")
		return
	}
	endpoint := fmt.Sprintf("/api/queues/%s/%s/contents", url.PathEscape(req.VHost), url.PathEscape(req.Name))
	raw, code, err := s.doRabbit(r.Context(), http.MethodDelete, endpoint, nil)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	if code >= 300 {
		writeError(w, code, string(raw))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purged": true, "name": req.Name})
}

