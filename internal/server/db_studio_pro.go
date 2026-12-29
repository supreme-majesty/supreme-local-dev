package server

// Phase P5: TablePlus-style Database Studio Pro features:
//   - Staged inline edit diff preview & single-transaction commit (BEGIN/COMMIT)
//   - Two-database Schema Diff with runnable ALTER TABLE / CREATE TABLE SQL
//   - Native SQLite file browser & query runner (using sqlite3 CLI, zero CGO)
//   - Persistent Saved Query Library (<dataDir>/saved-queries.json)

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const savedQueriesFileName = "saved-queries.json"

var safeSQLIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_$]{0,63}$`)

type SavedSQLQuery struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Project     string    `json:"project,omitempty"`
	Database    string    `json:"database,omitempty"`
	Engine      string    `json:"engine,omitempty"`
	SQL         string    `json:"sql"`
	Description string    `json:"description,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type savedQueryStore struct {
	mu    sync.Mutex
	path  string
	items map[string]SavedSQLQuery
}

func (s *Server) ensureSavedQueries() *savedQueryStore {
	s.savedQueriesOnce.Do(func() {
		p := filepath.Join(s.opts.Env.DataDir(), savedQueriesFileName)
		st := &savedQueryStore{path: p, items: map[string]SavedSQLQuery{}}
		if raw, err := os.ReadFile(p); err == nil {
			var list []SavedSQLQuery
			if json.Unmarshal(raw, &list) == nil {
				for _, q := range list {
					if q.ID != "" {
						st.items[q.ID] = q
					}
				}
			}
		}
		s.savedQueries = st
	})
	return s.savedQueries
}

func (st *savedQueryStore) saveLocked() error {
	list := make([]SavedSQLQuery, 0, len(st.items))
	for _, q := range st.items {
		list = append(list, q)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
		return err
	}
	return writeJSONFileAtomic(st.path, raw)
}

func writeJSONFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Server) registerDBStudioPro(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/db/saved-queries", s.handleListSavedQueries)
	mux.HandleFunc("POST /api/v2/db/saved-queries", s.handleSaveQuery)
	mux.HandleFunc("DELETE /api/v2/db/saved-queries/{id}", s.handleDeleteSavedQuery)

	mux.HandleFunc("POST /api/v2/projects/{id}/db/commit-edits", s.handleDBCommitEdits)
	mux.HandleFunc("POST /api/v2/projects/{id}/db/schema-diff", s.handleDBSchemaDiff)
	mux.HandleFunc("GET /api/v2/projects/{id}/db/sqlite", s.handleDBSQLiteList)
	mux.HandleFunc("POST /api/v2/projects/{id}/db/sqlite/query", s.handleDBSQLiteQuery)
}

// --- Saved Query Library ---

func (s *Server) handleListSavedQueries(w http.ResponseWriter, r *http.Request) {
	st := s.ensureSavedQueries()
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	st.mu.Lock()
	out := make([]SavedSQLQuery, 0, len(st.items))
	for _, q := range st.items {
		if project != "" && q.Project != "" && q.Project != project {
			continue
		}
		out = append(out, q)
	}
	st.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"queries": out})
}

func (s *Server) handleSaveQuery(w http.ResponseWriter, r *http.Request) {
	var body SavedSQLQuery
	if err := decodeBody(r, 128<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.SQL = strings.TrimSpace(body.SQL)
	if body.Name == "" || body.SQL == "" {
		writeError(w, http.StatusBadRequest, "name and sql are required")
		return
	}
	if body.ID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		body.ID = "q-" + hex.EncodeToString(b[:])
	}
	body.UpdatedAt = time.Now().UTC()

	st := s.ensureSavedQueries()
	st.mu.Lock()
	st.items[body.ID] = body
	err := st.saveLocked()
	st.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, body)
}

func (s *Server) handleDeleteSavedQuery(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	st := s.ensureSavedQueries()
	st.mu.Lock()
	_, existed := st.items[id]
	delete(st.items, id)
	var err error
	if existed {
		err = st.saveLocked()
	}
	st.mu.Unlock()
	if !existed {
		writeError(w, http.StatusNotFound, "saved query not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

// --- Staged Inline Edit Diff & Transactional Commit ---

type stagedEditOp struct {
	Op     string         `json:"op"` // update | insert | delete
	Table  string         `json:"table"`
	Set    map[string]any `json:"set,omitempty"`
	Where  map[string]any `json:"where,omitempty"`
	Values map[string]any `json:"values,omitempty"`
}

func validateSQLIdent(name string) error {
	if !safeSQLIdentRe.MatchString(name) {
		return fmt.Errorf("invalid SQL identifier %q", name)
	}
	return nil
}

func formatStagedLiteral(engine string, v any) string {
	if v == nil {
		return "NULL"
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "TRUE"
		}
		return "FALSE"
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case string:
		return escapeStagedString(engine, x)
	default:
		raw, _ := json.Marshal(x)
		return escapeStagedString(engine, string(raw))
	}
}

func escapeStagedString(engine, s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if engine == "postgres" || engine == "sqlite" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	// MySQL/MariaDB treat backslashes as escape characters by default.
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`''`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\x1a':
			b.WriteString(`\Z`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func buildStagedTransactionSQL(engine string, ops []stagedEditOp) ([]string, string, error) {
	if len(ops) == 0 {
		return nil, "", errors.New("at least one staged operation is required")
	}
	if len(ops) > 200 {
		return nil, "", errors.New("maximum 200 operations per transaction")
	}
	stmts := make([]string, 0, len(ops))
	for i, op := range ops {
		if err := validateSQLIdent(op.Table); err != nil {
			return nil, "", fmt.Errorf("operation %d: %w", i+1, err)
		}
		tbl := quoteSQLIdent(engine, op.Table)
		switch strings.ToLower(strings.TrimSpace(op.Op)) {
		case "update":
			if len(op.Set) == 0 {
				return nil, "", fmt.Errorf("operation %d: update requires at least one column in set", i+1)
			}
			if len(op.Where) == 0 {
				return nil, "", fmt.Errorf("operation %d: update requires a where clause (primary key)", i+1)
			}
			setKeys := sortedMapKeys(op.Set)
			setParts := make([]string, 0, len(setKeys))
			for _, k := range setKeys {
				if err := validateSQLIdent(k); err != nil {
					return nil, "", fmt.Errorf("operation %d: %w", i+1, err)
				}
				setParts = append(setParts, fmt.Sprintf("%s = %s", quoteSQLIdent(engine, k), formatStagedLiteral(engine, op.Set[k])))
			}
			whereClause, err := buildWhereClause(engine, op.Where)
			if err != nil {
				return nil, "", fmt.Errorf("operation %d: %w", i+1, err)
			}
			stmts = append(stmts, fmt.Sprintf("UPDATE %s SET %s WHERE %s;", tbl, strings.Join(setParts, ", "), whereClause))

		case "insert":
			if len(op.Values) == 0 {
				return nil, "", fmt.Errorf("operation %d: insert requires values", i+1)
			}
			cols := sortedMapKeys(op.Values)
			qCols := make([]string, 0, len(cols))
			vals := make([]string, 0, len(cols))
			for _, k := range cols {
				if err := validateSQLIdent(k); err != nil {
					return nil, "", fmt.Errorf("operation %d: %w", i+1, err)
				}
				qCols = append(qCols, quoteSQLIdent(engine, k))
				vals = append(vals, formatStagedLiteral(engine, op.Values[k]))
			}
			stmts = append(stmts, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);", tbl, strings.Join(qCols, ", "), strings.Join(vals, ", ")))

		case "delete":
			if len(op.Where) == 0 {
				return nil, "", fmt.Errorf("operation %d: delete requires a where clause (primary key)", i+1)
			}
			whereClause, err := buildWhereClause(engine, op.Where)
			if err != nil {
				return nil, "", fmt.Errorf("operation %d: %w", i+1, err)
			}
			stmts = append(stmts, fmt.Sprintf("DELETE FROM %s WHERE %s;", tbl, whereClause))

		default:
			return nil, "", fmt.Errorf("operation %d: unsupported op %q (use update, insert, delete)", i+1, op.Op)
		}
	}

	begin := "START TRANSACTION;"
	if engine == "postgres" || engine == "sqlite" {
		begin = "BEGIN;"
	}
	var b strings.Builder
	b.WriteString(begin)
	b.WriteString("\n")
	for _, st := range stmts {
		b.WriteString(st)
		b.WriteString("\n")
	}
	b.WriteString("COMMIT;\n")
	return stmts, b.String(), nil
}

func buildWhereClause(engine string, where map[string]any) (string, error) {
	keys := sortedMapKeys(where)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if err := validateSQLIdent(k); err != nil {
			return "", err
		}
		v := where[k]
		if v == nil {
			parts = append(parts, fmt.Sprintf("%s IS NULL", quoteSQLIdent(engine, k)))
		} else {
			parts = append(parts, fmt.Sprintf("%s = %s", quoteSQLIdent(engine, k), formatStagedLiteral(engine, v)))
		}
	}
	return strings.Join(parts, " AND "), nil
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (s *Server) handleDBCommitEdits(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Container  string         `json:"container"`
		Database   string         `json:"database"`
		Engine     string         `json:"engine"`
		Preview    bool           `json:"preview"`
		ReadOnly   bool           `json:"read_only"`
		Operations []stagedEditOp `json:"operations"`
	}
	if err := decodeBody(r, 512<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.ReadOnly && !body.Preview {
		writeError(w, http.StatusForbidden, "read-only safe mode is enabled; disable it to commit edits")
		return
	}
	if body.Preview && body.Engine != "" {
		stmts, txSQL, err := buildStagedTransactionSQL(body.Engine, body.Operations)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"preview":         true,
			"engine":          body.Engine,
			"statements":      stmts,
			"transaction_sql": txSQL,
			"operation_count": len(stmts),
		})
		return
	}

	pc, ok := s.projectDB(r.Context(), w, r, true)
	if !ok {
		return
	}
	srv, err := pc.server(body.Container)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dbName := strings.TrimSpace(body.Database)
	if dbName == "" {
		dbName = srv.Main
	}
	if dbName == "" {
		writeError(w, http.StatusBadRequest, "database name is required")
		return
	}
	if !hasDatabase(srv, dbName) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("no database %q on %s", dbName, srv.Container))
		return
	}
	stmts, txSQL, err := buildStagedTransactionSQL(srv.Engine, body.Operations)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Preview {
		writeJSON(w, http.StatusOK, map[string]any{
			"preview":         true,
			"engine":          srv.Engine,
			"database":        dbName,
			"statements":      stmts,
			"transaction_sql": txSQL,
			"operation_count": len(stmts),
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var args []string
	if srv.Engine == "postgres" {
		args = []string{"-v", "ON_ERROR_STOP=1", "-d", dbName}
	} else {
		args = []string{dbName}
	}
	if err := s.dbRun(ctx, srv, "client", args, strings.NewReader(txSQL), nil); err != nil {
		writeError(w, http.StatusBadRequest, "transaction rolled back: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"committed":       true,
		"engine":          srv.Engine,
		"database":        dbName,
		"statements":      stmts,
		"transaction_sql": txSQL,
		"operation_count": len(stmts),
	})
}

// --- Database Schema Diff ---

type schemaCol struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable"`
	DefaultVal string `json:"default_val,omitempty"`
}

type schemaColDiff struct {
	Table  string     `json:"table"`
	Column string     `json:"column"`
	Kind   string     `json:"kind"` // added | removed | modified
	Source *schemaCol `json:"source,omitempty"`
	Target *schemaCol `json:"target,omitempty"`
	SQL    string     `json:"sql"`
}

type schemaDiffResult struct {
	Engine        string          `json:"engine"`
	SourceDB      string          `json:"source_db"`
	TargetDB      string          `json:"target_db"`
	AddedTables   []string        `json:"added_tables"`
	RemovedTables []string        `json:"removed_tables"`
	ColumnDiffs   []schemaColDiff `json:"column_diffs"`
	MigrationSQL  string          `json:"migration_sql"`
	InSync        bool            `json:"in_sync"`
}

func computeSchemaDiff(engine, sourceDB, targetDB string, src, dst map[string]map[string]schemaCol) schemaDiffResult {
	res := schemaDiffResult{
		Engine:        engine,
		SourceDB:      sourceDB,
		TargetDB:      targetDB,
		AddedTables:   []string{},
		RemovedTables: []string{},
		ColumnDiffs:   []schemaColDiff{},
	}
	var sqlLines []string

	srcTables := make([]string, 0, len(src))
	for t := range src {
		srcTables = append(srcTables, t)
	}
	sort.Strings(srcTables)

	dstTables := make([]string, 0, len(dst))
	for t := range dst {
		dstTables = append(dstTables, t)
	}
	sort.Strings(dstTables)

	for _, t := range srcTables {
		if _, ok := dst[t]; !ok {
			res.AddedTables = append(res.AddedTables, t)
			cols := make([]schemaCol, 0, len(src[t]))
			for _, c := range src[t] {
				cols = append(cols, c)
			}
			sort.Slice(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
			defs := make([]string, 0, len(cols))
			for _, c := range cols {
				defs = append(defs, "  "+formatColDef(engine, c))
			}
			sqlLines = append(sqlLines, fmt.Sprintf("CREATE TABLE %s (\n%s\n);", quoteSQLIdent(engine, t), strings.Join(defs, ",\n")))
			continue
		}
		// Compare columns in common table.
		srcCols := src[t]
		dstCols := dst[t]
		colNames := map[string]bool{}
		for k := range srcCols {
			colNames[k] = true
		}
		for k := range dstCols {
			colNames[k] = true
		}
		sortedCols := make([]string, 0, len(colNames))
		for k := range colNames {
			sortedCols = append(sortedCols, k)
		}
		sort.Strings(sortedCols)

		for _, cName := range sortedCols {
			sc, inSrc := srcCols[cName]
			dc, inDst := dstCols[cName]
			if inSrc && !inDst {
				stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s;", quoteSQLIdent(engine, t), formatColDef(engine, sc))
				scCopy := sc
				res.ColumnDiffs = append(res.ColumnDiffs, schemaColDiff{
					Table: t, Column: cName, Kind: "added", Source: &scCopy, SQL: stmt,
				})
				sqlLines = append(sqlLines, stmt)
			} else if !inSrc && inDst {
				stmt := fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", quoteSQLIdent(engine, t), quoteSQLIdent(engine, cName))
				dcCopy := dc
				res.ColumnDiffs = append(res.ColumnDiffs, schemaColDiff{
					Table: t, Column: cName, Kind: "removed", Target: &dcCopy, SQL: stmt,
				})
				sqlLines = append(sqlLines, "-- Review before dropping:\n"+stmt)
			} else if sc.Type != dc.Type || sc.Nullable != dc.Nullable || sc.DefaultVal != dc.DefaultVal {
				var stmt string
				if engine == "postgres" {
					var actions []string
					qCol := quoteSQLIdent(engine, cName)
					if sc.Type != dc.Type {
						actions = append(actions, fmt.Sprintf("ALTER COLUMN %s TYPE %s", qCol, sc.Type))
					}
					if sc.Nullable != dc.Nullable {
						if !sc.Nullable {
							actions = append(actions, fmt.Sprintf("ALTER COLUMN %s SET NOT NULL", qCol))
						} else {
							actions = append(actions, fmt.Sprintf("ALTER COLUMN %s DROP NOT NULL", qCol))
						}
					}
					if sc.DefaultVal != dc.DefaultVal {
						if sc.DefaultVal != "" {
							actions = append(actions, fmt.Sprintf("ALTER COLUMN %s SET DEFAULT %s", qCol, sc.DefaultVal))
						} else {
							actions = append(actions, fmt.Sprintf("ALTER COLUMN %s DROP DEFAULT", qCol))
						}
					}
					stmt = fmt.Sprintf("ALTER TABLE %s %s;", quoteSQLIdent(engine, t), strings.Join(actions, ", "))
				} else {
					stmt = fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s;", quoteSQLIdent(engine, t), formatColDef(engine, sc))
				}
				scCopy, dcCopy := sc, dc
				res.ColumnDiffs = append(res.ColumnDiffs, schemaColDiff{
					Table: t, Column: cName, Kind: "modified", Source: &scCopy, Target: &dcCopy, SQL: stmt,
				})
				sqlLines = append(sqlLines, stmt)
			}
		}
	}

	for _, t := range dstTables {
		if _, ok := src[t]; !ok {
			res.RemovedTables = append(res.RemovedTables, t)
			sqlLines = append(sqlLines, fmt.Sprintf("-- Table %s only exists in %s:\n-- DROP TABLE %s;", t, targetDB, quoteSQLIdent(engine, t)))
		}
	}

	res.MigrationSQL = strings.Join(sqlLines, "\n\n")
	res.InSync = len(res.AddedTables) == 0 && len(res.RemovedTables) == 0 && len(res.ColumnDiffs) == 0
	return res
}

func formatColDef(engine string, c schemaCol) string {
	var b strings.Builder
	b.WriteString(quoteSQLIdent(engine, c.Name))
	b.WriteString(" ")
	b.WriteString(c.Type)
	if !c.Nullable {
		b.WriteString(" NOT NULL")
	}
	if c.DefaultVal != "" {
		b.WriteString(" DEFAULT ")
		b.WriteString(c.DefaultVal)
	}
	return b.String()
}

func (s *Server) loadDatabaseSchema(ctx context.Context, srv *DBServer, dbName string) (map[string]map[string]schemaCol, error) {
	if !safeSQLIdentRe.MatchString(dbName) {
		return nil, fmt.Errorf("invalid database name %q", dbName)
	}
	var out string
	var err error
	if srv.Engine == "postgres" {
		q := `SELECT table_name || chr(9) || column_name || chr(9) || data_type || chr(9) || is_nullable || chr(9) || COALESCE(column_default, '') FROM information_schema.columns WHERE table_schema = 'public' ORDER BY table_name, ordinal_position`
		var buf bytes.Buffer
		err = s.dbRun(ctx, srv, "client", []string{"-At", "-d", dbName, "-c", q}, nil, &buf)
		out = buf.String()
	} else {
		q := fmt.Sprintf("SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COALESCE(COLUMN_DEFAULT, '') FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = '%s' ORDER BY TABLE_NAME, ORDINAL_POSITION", strings.ReplaceAll(dbName, "'", "''"))
		out, err = s.dbQuery(ctx, srv, q)
	}
	if err != nil {
		return nil, err
	}
	schema := map[string]map[string]schemaCol{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		tbl, col, typ := parts[0], parts[1], parts[2]
		nullable := strings.EqualFold(parts[3], "YES")
		defVal := ""
		if len(parts) >= 5 {
			defVal = strings.TrimSpace(parts[4])
		}
		if schema[tbl] == nil {
			schema[tbl] = map[string]schemaCol{}
		}
		schema[tbl][col] = schemaCol{Name: col, Type: typ, Nullable: nullable, DefaultVal: defVal}
	}
	return schema, nil
}

func (s *Server) handleDBSchemaDiff(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Container string `json:"container"`
		SourceDB  string `json:"source_db"`
		TargetDB  string `json:"target_db"`
	}
	if err := decodeBody(r, 8192, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.SourceDB) == "" || strings.TrimSpace(body.TargetDB) == "" {
		writeError(w, http.StatusBadRequest, "source_db and target_db are required")
		return
	}
	pc, ok := s.projectDB(r.Context(), w, r, true)
	if !ok {
		return
	}
	srv, err := pc.server(body.Container)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	srcSchema, err := s.loadDatabaseSchema(ctx, srv, body.SourceDB)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not inspect "+body.SourceDB+": "+err.Error())
		return
	}
	dstSchema, err := s.loadDatabaseSchema(ctx, srv, body.TargetDB)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not inspect "+body.TargetDB+": "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, computeSchemaDiff(srv.Engine, body.SourceDB, body.TargetDB, srcSchema, dstSchema))
}

// --- Native SQLite File Browser & Query Runner ---

type sqliteFileInfo struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Tables  []string  `json:"tables"`
}

func isSQLiteFile(absPath string) bool {
	ext := strings.ToLower(filepath.Ext(absPath))
	if ext != ".sqlite" && ext != ".sqlite3" && ext != ".db" {
		return false
	}
	f, err := os.Open(absPath)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [16]byte
	n, _ := f.Read(hdr[:])
	// Empty .sqlite file (e.g. fresh Laravel `touch database/database.sqlite`) or valid SQLite header.
	return n == 0 || string(hdr[:n]) == "SQLite format 3\x00"
}

func (s *Server) handleDBSQLiteList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	sqliteBin, binErr := exec.LookPath("sqlite3")
	files := []sqliteFileInfo{}
	_ = filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" || name == ".sld" || name == "storage" {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(p.Root, path)
			if rel != "." && strings.Count(filepath.ToSlash(rel), "/") >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		if !isSQLiteFile(path) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(p.Root, path)
		if err != nil {
			return nil
		}
		entry := sqliteFileInfo{
			Path:    filepath.ToSlash(rel),
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
			Tables:  []string{},
		}
		if binErr == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			cmd := exec.CommandContext(ctx, sqliteBin, "--safe", "-readonly", "--", path)
			cmd.Stdin = strings.NewReader("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name;\n")
			out, cmdErr := cmd.Output()
			cancel()
			if cmdErr == nil {
				for _, t := range strings.Split(strings.TrimSpace(string(out)), "\n") {
					t = strings.TrimSpace(t)
					if t != "" {
						entry.Tables = append(entry.Tables, t)
					}
				}
			}
		}
		files = append(files, entry)
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	writeJSON(w, http.StatusOK, map[string]any{
		"sqlite_available": binErr == nil,
		"files":            files,
	})
}

var sqliteWriteRe = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|DROP|ALTER|CREATE|REPLACE|TRUNCATE|VACUUM|ATTACH|DETACH|PRAGMA\s+\w+\s*=)\b`)

func hasSQLiteDotCommand(sql string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(sql, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ".") {
			return true
		}
	}
	return false
}

func (s *Server) handleDBSQLiteQuery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var body struct {
		Path     string `json:"path"`
		SQL      string `json:"sql"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := decodeBody(r, 128<<10, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.SQL = strings.TrimSpace(body.SQL)
	if body.Path == "" || body.SQL == "" {
		writeError(w, http.StatusBadRequest, "path and sql are required")
		return
	}
	if hasSQLiteDotCommand(body.SQL) {
		writeError(w, http.StatusForbidden, "SQLite CLI dot-commands (e.g. .shell, .output, .read) are not allowed")
		return
	}
	if body.ReadOnly && sqliteWriteRe.MatchString(body.SQL) {
		writeError(w, http.StatusForbidden, "read-only safe mode blocks write SQL statements")
		return
	}
	absPath, err := resolveInProject(p.Root, body.Path, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !isSQLiteFile(absPath) {
		writeError(w, http.StatusBadRequest, "file is not a SQLite database")
		return
	}
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "sqlite3 CLI is not installed in the SLD container")
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	args := []string{"--safe", "-json"}
	if body.ReadOnly {
		args = append(args, "-readonly")
	}
	args = append(args, "--", absPath)
	cmd := exec.CommandContext(ctx, sqliteBin, args...)
	cmd.Stdin = strings.NewReader(body.SQL + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	raw := strings.TrimSpace(stdout.String())
	rows := []map[string]any{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			writeError(w, http.StatusInternalServerError, "could not parse sqlite JSON output: "+err.Error())
			return
		}
	}
	colSet := map[string]bool{}
	cols := []string{}
	for _, row := range rows {
		for k := range row {
			if !colSet[k] {
				colSet[k] = true
				cols = append(cols, k)
			}
		}
	}
	sort.Strings(cols)
	writeJSON(w, http.StatusOK, map[string]any{
		"columns":     cols,
		"rows":        rows,
		"row_count":   len(rows),
		"duration_ms": time.Since(start).Milliseconds(),
	})
}
