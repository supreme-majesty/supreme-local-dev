package server

// SQL Query & N+1 Profiler: inspects live MySQL/MariaDB performance_schema,
// mysql.general_log, PostgreSQL pg_stat_statements / seq-scan tables, and
// captured OpenTelemetry DB spans to surface slow queries, missing indexes,
// N+1 bursts, and on-demand EXPLAIN query plans per project.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultSlowQueryMs = 50.0

// SQLDigestEntry is one normalized SQL fingerprint with aggregated latency & index metrics.
type SQLDigestEntry struct {
	Fingerprint  string  `json:"fingerprint"`
	ExampleQuery string  `json:"example_query,omitempty"`
	Count        int     `json:"count"`
	TotalMs      float64 `json:"total_ms"`
	AvgMs        float64 `json:"avg_ms"`
	MaxMs        float64 `json:"max_ms"`
	RowsExamined int64   `json:"rows_examined"`
	NoIndexUsed  int64   `json:"no_index_used"`
	Source       string  `json:"source"` // performance_schema | general_log | pg_stat_statements | otel
	IsSlow       bool    `json:"is_slow,omitempty"`
}

// SQLNPlusOneAlert identifies repeated queries within a single trace or short burst window.
type SQLNPlusOneAlert struct {
	Fingerprint string  `json:"fingerprint"`
	SampleQuery string  `json:"sample_query"`
	Count       int     `json:"count"`
	TotalMs     float64 `json:"total_ms"`
	Severity    string  `json:"severity"` // high | medium
	WindowLabel string  `json:"window_label"`
	Suggestion  string  `json:"suggestion"`
}

// SQLIndexHint flags tables/queries doing full table scans without indexes.
type SQLIndexHint struct {
	Target  string `json:"target"` // table name or SQL fingerprint
	Detail  string `json:"detail"`
	Source  string `json:"source"`
	Suggest string `json:"suggestion"`
}

// SQLProfileResponse is returned by GET /api/v2/projects/{id}/sql-profiler.
type SQLProfileResponse struct {
	ProjectID      string             `json:"project_id"`
	Container      string             `json:"container,omitempty"`
	Engine         string             `json:"engine,omitempty"`
	Database       string             `json:"database,omitempty"`
	Available      bool               `json:"available"`
	GeneralLogOn   bool               `json:"general_log_on"`
	Summary        SQLProfileSummary  `json:"summary"`
	Digests        []SQLDigestEntry   `json:"digests"`
	NPlusOneAlerts []SQLNPlusOneAlert `json:"n_plus_one"`
	IndexHints     []SQLIndexHint     `json:"index_hints"`
	Note           string             `json:"note,omitempty"`
}

type SQLProfileSummary struct {
	UniqueFingerprints int     `json:"unique_fingerprints"`
	TotalExecutions    int     `json:"total_executions"`
	SlowQueries        int     `json:"slow_queries"`
	NPlusOneCount      int     `json:"n_plus_one_count"`
	NoIndexQueries     int     `json:"no_index_queries"`
	SlowestAvgMs       float64 `json:"slowest_avg_ms"`
}

type sqlSampleEvent struct {
	Query     string
	Time      time.Time
	TraceID   string
	DurationM float64
}

var (
	sqlWhitespaceRe = regexp.MustCompile(`\s+`)
	sqlSingleStrRe  = regexp.MustCompile(`'(?:[^'\\]|\\.)*'`)
	sqlDoubleStrRe  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	sqlNumberRe     = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	sqlInListRe     = regexp.MustCompile(`(?i)\bIN\s*\(\s*\?(?:\s*,\s*\?)+\s*\)`)
	sqlValuesListRe = regexp.MustCompile(`(?i)\bVALUES\s*(?:\(\s*\?(?:\s*,\s*\?)*\s*\)\s*,?\s*){2,}`)
	sqlCommentRe    = regexp.MustCompile(`(?s)/\*.*?\*/|--[^\r\n]*`)
)

// normalizeSQLFingerprint strips comments, literals, and repeated IN/VALUES lists.
func normalizeSQLFingerprint(raw string) string {
	s := sqlCommentRe.ReplaceAllString(raw, " ")
	s = sqlSingleStrRe.ReplaceAllString(s, "?")
	s = sqlDoubleStrRe.ReplaceAllString(s, "?")
	s = sqlNumberRe.ReplaceAllString(s, "?")
	s = sqlWhitespaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	s = sqlInListRe.ReplaceAllString(s, "IN (?+)")
	s = sqlValuesListRe.ReplaceAllString(s, "VALUES (?+)")
	if len(s) > 320 {
		s = s[:320] + "…"
	}
	return s
}

func isInternalSystemQuery(sql string) bool {
	u := strings.ToUpper(strings.TrimSpace(sql))
	if u == "" {
		return true
	}
	for _, skip := range []string{
		"INFORMATION_SCHEMA",
		"PERFORMANCE_SCHEMA",
		"MYSQL.GENERAL_LOG",
		"PG_STAT_",
		"SHOW VARIABLES",
		"SET GLOBAL ",
		"SELECT @@",
		"SELECT 1",
		"PING",
		"QUIT",
		"BEGIN",
		"COMMIT",
	} {
		if strings.Contains(u, skip) {
			return true
		}
	}
	return false
}

// analyzeSQLSamples aggregates raw query samples into digests and detects N+1 bursts.
func analyzeSQLSamples(samples []sqlSampleEvent, source string) ([]SQLDigestEntry, []SQLNPlusOneAlert) {
	type agg struct {
		digest  SQLDigestEntry
		byTrace map[string][]sqlSampleEvent
		times   []sqlSampleEvent
	}
	groups := map[string]*agg{}
	for _, s := range samples {
		if isInternalSystemQuery(s.Query) {
			continue
		}
		fp := normalizeSQLFingerprint(s.Query)
		if fp == "" {
			continue
		}
		g := groups[fp]
		if g == nil {
			g = &agg{
				digest: SQLDigestEntry{
					Fingerprint:  fp,
					ExampleQuery: strings.TrimSpace(s.Query),
					Source:       source,
				},
				byTrace: map[string][]sqlSampleEvent{},
			}
			groups[fp] = g
		}
		g.digest.Count++
		g.digest.TotalMs += s.DurationM
		if s.DurationM > g.digest.MaxMs {
			g.digest.MaxMs = s.DurationM
		}
		if s.TraceID != "" {
			g.byTrace[s.TraceID] = append(g.byTrace[s.TraceID], s)
		}
		if !s.Time.IsZero() {
			g.times = append(g.times, s)
		}
	}

	var digests []SQLDigestEntry
	var alerts []SQLNPlusOneAlert
	for _, g := range groups {
		if g.digest.Count > 0 {
			g.digest.AvgMs = g.digest.TotalMs / float64(g.digest.Count)
			if g.digest.AvgMs >= defaultSlowQueryMs || g.digest.MaxMs >= defaultSlowQueryMs*2 {
				g.digest.IsSlow = true
			}
		}
		digests = append(digests, g.digest)

		if !strings.HasPrefix(strings.ToUpper(g.digest.Fingerprint), "SELECT ") {
			continue
		}
		// 1. Check per-trace N+1 repetition first.
		bestCount := 0
		bestMs := 0.0
		windowLabel := ""
		for tid, evs := range g.byTrace {
			if len(evs) >= 5 && len(evs) > bestCount {
				bestCount = len(evs)
				sum := 0.0
				for _, e := range evs {
					sum += e.DurationM
				}
				bestMs = sum
				short := tid
				if len(short) > 10 {
					short = short[:10]
				}
				windowLabel = "trace " + short
			}
		}
		// 2. Otherwise check sliding 2-second burst window across general_log timestamps.
		if bestCount == 0 && len(g.times) >= 5 {
			sort.Slice(g.times, func(i, j int) bool { return g.times[i].Time.Before(g.times[j].Time) })
			left := 0
			for right := range g.times {
				for g.times[right].Time.Sub(g.times[left].Time) > 2*time.Second {
					left++
				}
				winCount := right - left + 1
				if winCount >= 5 && winCount > bestCount {
					bestCount = winCount
					bestMs = g.digest.TotalMs
					windowLabel = fmt.Sprintf("%d identical SELECTs within 2s", winCount)
				}
			}
		}

		if bestCount >= 5 {
			sev := "medium"
			if bestCount >= 10 {
				sev = "high"
			}
			alerts = append(alerts, SQLNPlusOneAlert{
				Fingerprint: g.digest.Fingerprint,
				SampleQuery: g.digest.ExampleQuery,
				Count:       bestCount,
				TotalMs:     bestMs,
				Severity:    sev,
				WindowLabel: windowLabel,
				Suggestion:  "N+1 query pattern detected: eager-load this relation (e.g. Laravel ->with(...)) or batch using WHERE ... IN (...).",
			})
		}
	}

	sort.Slice(digests, func(i, j int) bool { return digests[i].TotalMs > digests[j].TotalMs })
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Count > alerts[j].Count })
	return digests, alerts
}

func (s *Server) registerSQLProfiler(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/projects/{id}/sql-profiler", s.handleSQLProfiler)
	mux.HandleFunc("POST /api/v2/projects/{id}/sql-profiler/toggle", s.handleSQLProfilerToggle)
	mux.HandleFunc("POST /api/v2/projects/{id}/sql-profiler/reset", s.handleSQLProfilerReset)
	mux.HandleFunc("POST /api/v2/projects/{id}/sql-profiler/explain", s.handleSQLProfilerExplain)
}

func (s *Server) handleSQLProfiler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	writeJSON(w, http.StatusOK, s.collectSQLProfile(r.Context(), id, p.Root))
}

func (s *Server) collectSQLProfile(ctx context.Context, projectID, root string) SQLProfileResponse {
	resp := SQLProfileResponse{
		ProjectID:      projectID,
		Digests:        []SQLDigestEntry{},
		NPlusOneAlerts: []SQLNPlusOneAlert{},
		IndexHints:     []SQLIndexHint{},
	}

	// Merge any DB spans from SLD's OpenTelemetry trace store matching this project.
	projFolder := strings.ToLower(filepath.Base(root))
	var otelSamples []sqlSampleEvent
	if s.otel != nil {
		for _, sp := range s.otel.dbSpansForService("") {
			svc := strings.ToLower(sp.Service)
			if svc == projFolder || strings.Contains(svc, projFolder) || strings.Contains(projFolder, svc) {
				otelSamples = append(otelSamples, sqlSampleEvent{
					Query:     sp.DBStatement,
					Time:      time.Unix(0, sp.StartNano),
					TraceID:   sp.TraceID,
					DurationM: sp.DurationMs,
				})
			}
		}
	}
	if len(otelSamples) > 0 {
		oDigests, oAlerts := analyzeSQLSamples(otelSamples, "otel")
		resp.Digests = append(resp.Digests, oDigests...)
		resp.NPlusOneAlerts = append(resp.NPlusOneAlerts, oAlerts...)
	}

	servers, envDB := s.projectDBServers(ctx, root)
	var activeSrv *DBServer
	for _, srv := range servers {
		if srv.State == "running" {
			activeSrv = srv
			break
		}
	}
	if activeSrv == nil {
		if len(servers) == 0 {
			resp.Note = "No dedicated database container detected for this project."
		} else {
			resp.Note = fmt.Sprintf("Database container %s is stopped — start the project to profile live SQL.", servers[0].Container)
		}
		summarizeSQLProfile(&resp)
		return resp
	}

	dbName := envDB
	if dbName == "" {
		dbName = activeSrv.Main
	}
	if dbName == "" {
		if err := s.loadDatabases(ctx, activeSrv, envDB); err == nil && activeSrv.Main != "" {
			dbName = activeSrv.Main
		}
	}
	resp.Container = activeSrv.Container
	resp.Engine = activeSrv.Engine
	resp.Database = dbName
	resp.Available = true

	if dbName == "" {
		resp.Note = "Connected to DB container, waiting for a selected database."
		summarizeSQLProfile(&resp)
		return resp
	}

	if activeSrv.Engine == "postgres" {
		s.collectPostgresProfile(ctx, activeSrv, dbName, &resp)
	} else {
		s.collectMySQLProfile(ctx, activeSrv, dbName, &resp)
	}
	summarizeSQLProfile(&resp)
	return resp
}

func summarizeSQLProfile(resp *SQLProfileResponse) {
	sort.Slice(resp.Digests, func(i, j int) bool { return resp.Digests[i].TotalMs > resp.Digests[j].TotalMs })
	sort.Slice(resp.NPlusOneAlerts, func(i, j int) bool { return resp.NPlusOneAlerts[i].Count > resp.NPlusOneAlerts[j].Count })
	var sum SQLProfileSummary
	sum.UniqueFingerprints = len(resp.Digests)
	sum.NPlusOneCount = len(resp.NPlusOneAlerts)
	for _, d := range resp.Digests {
		sum.TotalExecutions += d.Count
		if d.IsSlow {
			sum.SlowQueries++
		}
		if d.NoIndexUsed > 0 {
			sum.NoIndexQueries++
		}
		if d.AvgMs > sum.SlowestAvgMs {
			sum.SlowestAvgMs = d.AvgMs
		}
	}
	resp.Summary = sum
}

func (s *Server) collectMySQLProfile(ctx context.Context, srv *DBServer, dbName string, resp *SQLProfileResponse) {
	safeDB := strings.ReplaceAll(dbName, "'", "''")

	// 1. Check whether general_log TABLE logging is active.
	if out, err := s.dbQueryInDB(ctx, srv, dbName, "SELECT @@GLOBAL.general_log, @@GLOBAL.log_output"); err == nil {
		line := strings.ToUpper(strings.TrimSpace(out))
		resp.GeneralLogOn = (strings.HasPrefix(line, "1\t") || strings.HasPrefix(line, "ON\t")) && strings.Contains(line, "TABLE")
	}

	// 2. Read aggregated query digests from performance_schema (low overhead, always available if perf schema on).
	psSQL := fmt.Sprintf(
		"SELECT COALESCE(REPLACE(REPLACE(TO_BASE64(DIGEST_TEXT), '\\n', ''), '\\r', ''), ''), "+
			"COUNT_STAR, ROUND(SUM_TIMER_WAIT/1000000000, 2), ROUND(AVG_TIMER_WAIT/1000000000, 2), ROUND(MAX_TIMER_WAIT/1000000000, 2), "+
			"SUM_ROWS_EXAMINED, SUM_NO_INDEX_USED "+
			"FROM performance_schema.events_statements_summary_by_digest "+
			"WHERE SCHEMA_NAME = '%s' AND DIGEST_TEXT IS NOT NULL "+
			"ORDER BY SUM_TIMER_WAIT DESC LIMIT 50",
		safeDB,
	)
	gotPerfSchema := false
	if tsv, err := s.dbQueryInDB(ctx, srv, dbName, psSQL); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(tsv), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			cols := strings.Split(line, "\t")
			if len(cols) < 7 {
				continue
			}
			fp := strings.TrimSpace(decodeBase64BestEffort(cols[0]))
			if fp == "" || isInternalSystemQuery(fp) {
				continue
			}
			gotPerfSchema = true
			cnt, _ := strconv.Atoi(strings.TrimSpace(cols[1]))
			totalMs, _ := strconv.ParseFloat(strings.TrimSpace(cols[2]), 64)
			avgMs, _ := strconv.ParseFloat(strings.TrimSpace(cols[3]), 64)
			maxMs, _ := strconv.ParseFloat(strings.TrimSpace(cols[4]), 64)
			rowsEx, _ := strconv.ParseInt(strings.TrimSpace(cols[5]), 10, 64)
			noIdx, _ := strconv.ParseInt(strings.TrimSpace(cols[6]), 10, 64)

			entry := SQLDigestEntry{
				Fingerprint:  fp,
				Count:        cnt,
				TotalMs:      totalMs,
				AvgMs:        avgMs,
				MaxMs:        maxMs,
				RowsExamined: rowsEx,
				NoIndexUsed:  noIdx,
				Source:       "performance_schema",
				IsSlow:       avgMs >= defaultSlowQueryMs || maxMs >= defaultSlowQueryMs*2,
			}
			resp.Digests = append(resp.Digests, entry)
			if noIdx > 0 && strings.HasPrefix(strings.ToUpper(fp), "SELECT ") {
				resp.IndexHints = append(resp.IndexHints, SQLIndexHint{
					Target:  fp,
					Detail:  fmt.Sprintf("%d full table scan execution(s) (%d rows examined)", noIdx, rowsEx),
					Source:  "performance_schema",
					Suggest: "Inspect the WHERE / JOIN columns with EXPLAIN and add a composite index.",
				})
			}
		}
	}

	// 3. When live general_log capture is ON, analyze recent raw queries for N+1 bursts.
	if resp.GeneralLogOn {
		glSQL := "SELECT DATE_FORMAT(event_time, '%Y-%m-%dT%H:%i:%sZ'), " +
			"COALESCE(REPLACE(REPLACE(TO_BASE64(argument), '\\n', ''), '\\r', ''), '') " +
			"FROM mysql.general_log WHERE command_type IN ('Query','Execute') " +
			"ORDER BY event_time DESC LIMIT 250"
		if glOut, err := s.dbQueryInDB(ctx, srv, dbName, glSQL); err == nil {
			var samples []sqlSampleEvent
			for _, line := range strings.Split(strings.TrimSpace(glOut), "\n") {
				tsStr, b64, ok := strings.Cut(line, "\t")
				if !ok {
					continue
				}
				sqlText := decodeBase64BestEffort(b64)
				t, _ := time.Parse(time.RFC3339, strings.TrimSpace(tsStr))
				samples = append(samples, sqlSampleEvent{Query: sqlText, Time: t})
			}
			glDigests, glAlerts := analyzeSQLSamples(samples, "general_log")
			if !gotPerfSchema {
				resp.Digests = append(resp.Digests, glDigests...)
			}
			resp.NPlusOneAlerts = append(resp.NPlusOneAlerts, glAlerts...)
		}
	}
}

func (s *Server) collectPostgresProfile(ctx context.Context, srv *DBServer, dbName string, resp *SQLProfileResponse) {
	// 1. Check pg_stat_user_tables for missing indexes (high sequential scans).
	tblSQL := "SELECT COALESCE(json_agg(t), '[]'::json) FROM (" +
		"SELECT relname AS table_name, seq_scan, COALESCE(idx_scan, 0) AS idx_scan, seq_tup_read " +
		"FROM pg_stat_user_tables WHERE seq_scan > 50 AND (COALESCE(idx_scan, 0) = 0 OR seq_scan > idx_scan * 10) " +
		"ORDER BY seq_tup_read DESC LIMIT 15) t"
	if raw, err := s.dbQueryInDB(ctx, srv, dbName, tblSQL); err == nil {
		var rows []struct {
			Table      string `json:"table_name"`
			SeqScan    int64  `json:"seq_scan"`
			IdxScan    int64  `json:"idx_scan"`
			SeqTupRead int64  `json:"seq_tup_read"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(raw)), &rows) == nil {
			for _, row := range rows {
				resp.IndexHints = append(resp.IndexHints, SQLIndexHint{
					Target:  row.Table,
					Detail:  fmt.Sprintf("%d sequential scans vs %d index scans (%d rows read)", row.SeqScan, row.IdxScan, row.SeqTupRead),
					Source:  "pg_stat_user_tables",
					Suggest: fmt.Sprintf("Consider indexing frequently filtered columns on table %q.", row.Table),
				})
			}
		}
	}

	// 2. Read pg_stat_statements if extension is loaded.
	pgSQL := "SELECT COALESCE(json_agg(t), '[]'::json) FROM (" +
		"SELECT query, calls, ROUND(total_exec_time::numeric, 2) AS total_ms, " +
		"ROUND(mean_exec_time::numeric, 2) AS avg_ms, ROUND(max_exec_time::numeric, 2) AS max_ms, rows " +
		"FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) " +
		"ORDER BY total_exec_time DESC LIMIT 50) t"
	if raw, err := s.dbQueryInDB(ctx, srv, dbName, pgSQL); err == nil {
		var rows []struct {
			Query   string  `json:"query"`
			Calls   int     `json:"calls"`
			TotalMs float64 `json:"total_ms"`
			AvgMs   float64 `json:"avg_ms"`
			MaxMs   float64 `json:"max_ms"`
			Rows    int64   `json:"rows"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(raw)), &rows) == nil {
			for _, r := range rows {
				if isInternalSystemQuery(r.Query) {
					continue
				}
				resp.Digests = append(resp.Digests, SQLDigestEntry{
					Fingerprint:  normalizeSQLFingerprint(r.Query),
					ExampleQuery: r.Query,
					Count:        r.Calls,
					TotalMs:      r.TotalMs,
					AvgMs:        r.AvgMs,
					MaxMs:        r.MaxMs,
					RowsExamined: r.Rows,
					Source:       "pg_stat_statements",
					IsSlow:       r.AvgMs >= defaultSlowQueryMs || r.MaxMs >= defaultSlowQueryMs*2,
				})
			}
		}
	} else {
		resp.Note = "Tip: enable pg_stat_statements (or OpenTelemetry DB spans) for per-query Postgres latency digests."
	}
}

func (s *Server) handleSQLProfilerToggle(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeBody(r, 4096, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, "")
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if srv.Engine == "postgres" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"engine":  "postgres",
			"message": "PostgreSQL inspects pg_stat_statements and pg_stat_user_tables without general_log.",
		})
		return
	}
	val := "OFF"
	if req.Enabled {
		val = "ON"
	}
	cmd := "SET GLOBAL log_output = 'TABLE'; SET GLOBAL general_log = '" + val + "'"
	if _, err := s.dbQueryInDB(r.Context(), srv, dbName, cmd); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "general_log_on": req.Enabled})
}

func (s *Server) handleSQLProfilerReset(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, "")
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if srv.Engine == "postgres" {
		_, _ = s.dbQueryInDB(r.Context(), srv, dbName, "SELECT pg_stat_statements_reset()")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	// MySQL forbids TRUNCATE TABLE mysql.general_log while general_log=ON (ERROR 1580).
	wasOn := false
	if out, err := s.dbQueryInDB(r.Context(), srv, dbName, "SELECT @@GLOBAL.general_log"); err == nil {
		upper := strings.ToUpper(strings.TrimSpace(out))
		wasOn = upper == "1" || upper == "ON"
	}
	_, _ = s.dbQueryInDB(r.Context(), srv, dbName, "TRUNCATE TABLE performance_schema.events_statements_summary_by_digest")
	if wasOn {
		_, _ = s.dbQueryInDB(r.Context(), srv, dbName, "SET GLOBAL general_log = 'OFF'; TRUNCATE TABLE mysql.general_log; SET GLOBAL general_log = 'ON'")
	} else {
		_, _ = s.dbQueryInDB(r.Context(), srv, dbName, "TRUNCATE TABLE mysql.general_log")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSQLProfilerExplain(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		SQL string `json:"sql"`
	}
	if err := decodeBody(r, 16384, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	clean, err := validateReadOnlySQL(req.SQL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Strip an existing EXPLAIN prefix before running EXPLAIN cleanly.
	upper := strings.ToUpper(clean)
	if strings.HasPrefix(upper, "EXPLAIN ") {
		clean = strings.TrimSpace(clean[len("EXPLAIN "):])
	}
	if strings.Contains(strings.TrimSpace(clean), "?") {
		writeError(w, http.StatusBadRequest, "replace ? placeholders with concrete example values before running EXPLAIN")
		return
	}
	srv, dbName, err := s.resolveSQLSourceRef(r.Context(), p.Root, "")
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	explainPrefix := "EXPLAIN "
	if srv.Engine == "postgres" {
		explainPrefix = "EXPLAIN (FORMAT TEXT) "
	} else {
		// Force clean readable vertical/tabbed output; base64 not needed for EXPLAIN.
		_ = base64.StdEncoding
	}
	out, err := s.dbQueryInDB(r.Context(), srv, dbName, explainPrefix+clean)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"engine":   srv.Engine,
		"database": dbName,
		"plan":     strings.TrimSpace(out),
	})
}

