package server

// Staging-to-Local Anonymized DB Pull: inspects a remote MySQL/MariaDB or
// PostgreSQL staging database read-only, auto-detects PII columns, and streams
// schema + gofakeit-anonymized rows straight over an io.Pipe into the project's
// local DB container (after taking an automatic local safety checkpoint) so
// real PII never touches local disk.

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brianvoe/gofakeit/v6"
	"github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
)

const (
	defaultPullMaxRows = 5000
	hardPullMaxRows    = 100000
	pullPreviewTimeout = 15 * time.Second
	// Valid bcrypt-shaped placeholder hash ("password" replacement that never contains real credentials).
	anonymizedBcryptPlaceholder = "$2y$10$SLDAnonymizedPasswordHash00000000000000000000000000000"
)

// Supported PII anonymization strategies.
var validPullStrategies = map[string]bool{
	"keep":        true,
	"email":       true,
	"name":        true,
	"first_name":  true,
	"last_name":   true,
	"username":    true,
	"phone":       true,
	"address":     true,
	"city":        true,
	"zip":         true,
	"ip":          true,
	"credit_card": true,
	"dob":         true,
	"ssn":         true,
	"password":    true,
	"redact":      true,
	"null":        true,
}

var (
	piiUserTableRe = regexp.MustCompile(`(?i)(user|customer|member|account|person|people|contact|employee|profile|lead|patient|client|guest|author)`)
)

type dbPullColumnRule struct {
	Name       string `json:"name"`
	DataType   string `json:"data_type"`
	Nullable   bool   `json:"nullable"`
	Strategy   string `json:"strategy"`
	AutoReason string `json:"auto_reason,omitempty"`
}

type dbPullTablePreview struct {
	Name       string             `json:"name"`
	ApproxRows int64              `json:"approx_rows"`
	Columns    []dbPullColumnRule `json:"columns"`
	PIICount   int                `json:"pii_count"`
}

type dbPullLocalTarget struct {
	Container string `json:"container"`
	Engine    string `json:"engine"`
	Database  string `json:"database"`
	State     string `json:"state"`
}

type dbPullPreviewResponse struct {
	Engine       string               `json:"engine"`
	SourceHost   string               `json:"source_host"`
	SourceDB     string               `json:"source_db"`
	Tables       []dbPullTablePreview `json:"tables"`
	TotalTables  int                  `json:"total_tables"`
	TotalPIICols int                  `json:"total_pii_columns"`
	LocalTarget  *dbPullLocalTarget   `json:"local_target,omitempty"`
	Strategies   []string             `json:"strategies"`
}

type parsedStagingDSN struct {
	Engine   string // "mysql" | "postgres"
	Driver   string // "mysql" | "postgres"
	ConnStr  string // driver-specific DSN
	Hostname string
	Host     string
	Port     string
	Database string
	User     string
	Password string
	SSLMode  string
}

func (s *Server) registerDBPull(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/projects/{id}/db/pull/preview", s.handleDBPullPreview)
	mux.HandleFunc("POST /api/v2/projects/{id}/db/pull", s.handleDBPullExecute)
}

func parseStagingDSN(raw string) (*parsedStagingDSN, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("staging DSN is required (mysql://... or postgres://...)")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid DSN URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("DSN must include a hostname")
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || strings.Contains(dbName, "/") {
		return nil, errors.New("DSN must include a database name in the path")
	}
	user := ""
	pass := ""
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}

	switch scheme {
	case "mysql", "mariadb":
		port := u.Port()
		if port == "" {
			port = "3306"
		}
		cfg := mysql.NewConfig()
		cfg.User = user
		cfg.Passwd = pass
		cfg.Net = "tcp"
		cfg.Addr = host + ":" + port
		cfg.DBName = dbName
		cfg.ParseTime = false
		cfg.Timeout = 10 * time.Second
		cfg.ReadTimeout = 30 * time.Second
		cfg.WriteTimeout = 15 * time.Second
		cfg.Params = map[string]string{"charset": "utf8mb4"}
		if tlsMode := strings.TrimSpace(u.Query().Get("tls")); tlsMode != "" {
			cfg.TLSConfig = tlsMode
		} else if sslMode := strings.ToLower(strings.TrimSpace(u.Query().Get("ssl-mode"))); sslMode == "required" || sslMode == "true" {
			cfg.TLSConfig = "skip-verify"
		}
		return &parsedStagingDSN{
			Engine:   "mysql",
			Driver:   "mysql",
			ConnStr:  cfg.FormatDSN(),
			Hostname: host,
			Host:     host + ":" + port,
			Port:     port,
			Database: dbName,
			User:     user,
			Password: pass,
		}, nil

	case "postgres", "postgresql":
		port := u.Port()
		if port == "" {
			port = "5432"
		}
		q := u.Query()
		if q.Get("connect_timeout") == "" {
			q.Set("connect_timeout", "10")
		}
		if q.Get("sslmode") == "" {
			q.Set("sslmode", "prefer")
		}
		q.Set("default_transaction_read_only", "on")
		uCopy := *u
		uCopy.Scheme = "postgres"
		uCopy.RawQuery = q.Encode()
		return &parsedStagingDSN{
			Engine:   "postgres",
			Driver:   "postgres",
			ConnStr:  uCopy.String(),
			Hostname: host,
			Host:     host + ":" + port,
			Port:     port,
			Database: dbName,
			User:     user,
			Password: pass,
			SSLMode:  q.Get("sslmode"),
		}, nil

	default:
		return nil, fmt.Errorf("unsupported DSN scheme %q (use mysql:// or postgres://)", scheme)
	}
}

// detectPIIStrategy classifies a column name and SQL data type into a default
// gofakeit anonymization strategy.
func detectPIIStrategy(tableName, colName, dataType string) (strategy, reason string) {
	lc := strings.ToLower(strings.TrimSpace(colName))
	dt := strings.ToLower(strings.TrimSpace(dataType))

	// Never mangle primary/foreign ID columns or pure booleans/enums unless explicitly overridden.
	if lc == "id" || strings.HasSuffix(lc, "_id") || dt == "boolean" || dt == "bool" || dt == "tinyint(1)" {
		return "keep", ""
	}
	// Numeric-only types shouldn't receive arbitrary string PII unless specifically named.
	isNumeric := strings.Contains(dt, "int") || strings.Contains(dt, "decimal") || strings.Contains(dt, "numeric") || strings.Contains(dt, "float") || strings.Contains(dt, "double")
	if isNumeric {
		return "keep", ""
	}

	switch {
	case strings.Contains(lc, "password") || lc == "passwd" || lc == "pwd_hash":
		return "password", "credential/password hash"
	case strings.Contains(lc, "email") || lc == "e_mail":
		return "email", "email address"
	case lc == "first_name" || lc == "firstname" || lc == "fname" || lc == "given_name":
		return "first_name", "personal first name"
	case lc == "last_name" || lc == "lastname" || lc == "lname" || lc == "surname" || lc == "family_name":
		return "last_name", "personal last name"
	case lc == "username" || lc == "user_name" || lc == "login_name":
		return "username", "account username"
	case lc == "full_name" || lc == "fullname" || lc == "display_name" || lc == "contact_name" || lc == "customer_name" || (lc == "name" && piiUserTableRe.MatchString(tableName)):
		return "name", "person full name"
	case strings.Contains(lc, "phone") || strings.Contains(lc, "mobile") || lc == "tel" || lc == "telephone" || lc == "fax":
		return "phone", "phone number"
	case lc == "ip" || lc == "ip_address" || lc == "last_ip" || lc == "client_ip" || lc == "remote_ip" || lc == "ip_addr":
		return "ip", "IP address"
	case strings.Contains(lc, "street") || strings.Contains(lc, "address") || lc == "addr1" || lc == "addr2":
		return "address", "street address"
	case lc == "city" || lc == "town" || lc == "locality":
		return "city", "city"
	case lc == "zip" || lc == "zipcode" || lc == "zip_code" || lc == "postal_code" || lc == "postcode":
		return "zip", "postal code"
	case strings.Contains(lc, "credit_card") || strings.Contains(lc, "card_number") || lc == "cc_num" || lc == "iban" || lc == "bank_account":
		return "credit_card", "payment/financial identifier"
	case lc == "dob" || lc == "date_of_birth" || lc == "birth_date" || lc == "birthday":
		return "dob", "date of birth"
	case lc == "ssn" || strings.Contains(lc, "social_security") || lc == "tax_id" || lc == "national_id" || strings.Contains(lc, "passport"):
		return "ssn", "government/tax identifier"
	case strings.Contains(lc, "secret") || strings.Contains(lc, "token") || strings.Contains(lc, "api_key") || strings.Contains(lc, "apikey") || strings.Contains(lc, "recovery_code") || strings.Contains(lc, "two_factor"):
		return "redact", "secret or auth token"
	}
	return "keep", ""
}

func anonymizeValue(faker *gofakeit.Faker, strategy string, orig any, rowIdx int, tableName, colName string) any {
	if strategy == "" || strategy == "keep" {
		return orig
	}
	if strategy == "null" {
		return nil
	}
	// Preserve NULL values for nullable columns unless strategy is password/redact.
	if orig == nil {
		return nil
	}

	switch strategy {
	case "email":
		// Deterministic unique .test email prevents UNIQUE constraint failures.
		local := strings.ToLower(regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(faker.FirstName(), ""))
		if local == "" {
			local = "user"
		}
		return fmt.Sprintf("%s.%d@example.test", local, rowIdx)
	case "first_name":
		return faker.FirstName()
	case "last_name":
		return faker.LastName()
	case "name":
		return faker.Name()
	case "username":
		return fmt.Sprintf("user_%s_%d", strings.ToLower(faker.LetterN(4)), rowIdx)
	case "phone":
		return faker.PhoneFormatted()
	case "address":
		return faker.Street()
	case "city":
		return faker.City()
	case "zip":
		return faker.Zip()
	case "ip":
		return faker.IPv4Address()
	case "credit_card":
		return faker.CreditCardNumber(&gofakeit.CreditCardOptions{Types: []string{"visa", "mastercard"}})
	case "dob":
		start := time.Date(1955, 1, 1, 0, 0, 0, 0, time.UTC)
		end := time.Date(2004, 12, 31, 0, 0, 0, 0, time.UTC)
		return faker.DateRange(start, end).Format("2006-01-02")
	case "ssn":
		return fmt.Sprintf("000-00-%04d", rowIdx%10000)
	case "password":
		return anonymizedBcryptPlaceholder
	case "redact":
		return fmt.Sprintf("redacted_%s_%d", colName, rowIdx)
	default:
		return orig
	}
}

func quoteSQLIdent(engine, ident string) string {
	if engine == "postgres" {
		return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(ident, "`", "``") + "`"
}

func formatSQLLiteral(engine string, val any) string {
	if val == nil {
		return "NULL"
	}
	switch v := val.(type) {
	case bool:
		if v {
			return "TRUE"
		}
		return "FALSE"
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case time.Time:
		return "'" + v.UTC().Format("2006-01-02 15:04:05") + "'"
	case []byte:
		// Check if valid UTF-8 text without control/NUL bytes; otherwise hex literal.
		if isLikelyUTF8Text(v) {
			return escapeSQLString(engine, string(v))
		}
		if engine == "postgres" {
			return `'\x` + hex.EncodeToString(v) + `'`
		}
		return "0x" + hex.EncodeToString(v)
	case string:
		return escapeSQLString(engine, v)
	default:
		return escapeSQLString(engine, fmt.Sprint(v))
	}
}

func isLikelyUTF8Text(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c < 0x09 || (c > 0x0d && c < 0x20) {
			return false
		}
	}
	return true
}

func escapeSQLString(engine, s string) string {
	if engine == "postgres" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	repl := strings.NewReplacer(
		`\`, `\\`,
		`'`, `\'`,
		"\n", `\n`,
		"\r", `\r`,
		"\x00", `\0`,
	)
	return "'" + repl.Replace(s) + "'"
}

func inspectRemoteSchema(ctx context.Context, db *sql.DB, dsn *parsedStagingDSN) ([]dbPullTablePreview, error) {
	tables := []dbPullTablePreview{}
	tableIndex := map[string]int{}

	if dsn.Engine == "mysql" {
		rows, err := db.QueryContext(ctx,
			`SELECT TABLE_NAME, COALESCE(TABLE_ROWS, 0) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME`,
			dsn.Database)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var name string
			var cnt int64
			if err := rows.Scan(&name, &cnt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			tableIndex[name] = len(tables)
			tables = append(tables, dbPullTablePreview{Name: name, ApproxRows: cnt, Columns: []dbPullColumnRule{}})
		}
		_ = rows.Close()

		crows, err := db.QueryContext(ctx,
			`SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, ORDINAL_POSITION`,
			dsn.Database)
		if err != nil {
			return nil, err
		}
		for crows.Next() {
			var tName, cName, cType, isNull string
			if err := crows.Scan(&tName, &cName, &cType, &isNull); err != nil {
				_ = crows.Close()
				return nil, err
			}
			idx, ok := tableIndex[tName]
			if !ok {
				continue
			}
			strat, reason := detectPIIStrategy(tName, cName, cType)
			if strat != "keep" {
				tables[idx].PIICount++
			}
			tables[idx].Columns = append(tables[idx].Columns, dbPullColumnRule{
				Name:       cName,
				DataType:   cType,
				Nullable:   strings.EqualFold(isNull, "YES"),
				Strategy:   strat,
				AutoReason: reason,
			})
		}
		_ = crows.Close()
		return tables, nil
	}

	// PostgreSQL (public schema)
	rows, err := db.QueryContext(ctx,
		`SELECT c.relname, GREATEST(COALESCE(c.reltuples::bigint, 0), 0)
		 FROM pg_class c
		 JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'public' AND c.relkind IN ('r','p')
		 ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var cnt int64
		if err := rows.Scan(&name, &cnt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		tableIndex[name] = len(tables)
		tables = append(tables, dbPullTablePreview{Name: name, ApproxRows: cnt, Columns: []dbPullColumnRule{}})
	}
	_ = rows.Close()

	crows, err := db.QueryContext(ctx,
		`SELECT table_name, column_name, data_type, is_nullable
		 FROM information_schema.columns
		 WHERE table_schema = 'public'
		 ORDER BY table_name, ordinal_position`)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var tName, cName, cType, isNull string
		if err := crows.Scan(&tName, &cName, &cType, &isNull); err != nil {
			_ = crows.Close()
			return nil, err
		}
		idx, ok := tableIndex[tName]
		if !ok {
			continue
		}
		strat, reason := detectPIIStrategy(tName, cName, cType)
		if strat != "keep" {
			tables[idx].PIICount++
		}
		tables[idx].Columns = append(tables[idx].Columns, dbPullColumnRule{
			Name:       cName,
			DataType:   cType,
			Nullable:   strings.EqualFold(isNull, "YES"),
			Strategy:   strat,
			AutoReason: reason,
		})
	}
	_ = crows.Close()
	return tables, nil
}

func sortedPullStrategies() []string {
	out := make([]string, 0, len(validPullStrategies))
	for k := range validPullStrategies {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Server) resolvePullTargetServer(ctx context.Context, root, desiredContainer, desiredDB, stagingEngine string) (*DBServer, string, error) {
	servers, envDB := s.projectDBServers(ctx, root)
	var chosen *DBServer
	for _, srv := range servers {
		if desiredContainer != "" && srv.Container != desiredContainer {
			continue
		}
		if srv.State != "running" {
			continue
		}
		compatible := (stagingEngine == "postgres" && srv.Engine == "postgres") ||
			(stagingEngine == "mysql" && (srv.Engine == "mysql" || srv.Engine == "mariadb"))
		if compatible {
			chosen = srv
			break
		}
	}
	if chosen == nil {
		return nil, "", fmt.Errorf("no running local %s database container found for this project", stagingEngine)
	}
	dbName := strings.TrimSpace(desiredDB)
	if dbName == "" {
		dbName = envDB
	}
	if dbName == "" {
		dbName = chosen.Main
	}
	if dbName == "" {
		_ = s.loadDatabases(ctx, chosen, envDB)
		dbName = chosen.Main
	}
	if dbName == "" {
		return nil, "", errors.New("could not determine target local database name")
	}
	return chosen, dbName, nil
}

func (s *Server) handleDBPullPreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		DSN string `json:"dsn"`
	}
	if err := decodeBody(r, 16<<10, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	parsed, err := parseStagingDSN(req.DSN)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), pullPreviewTimeout)
	defer cancel()

	db, err := sql.Open(parsed.Driver, parsed.ConnStr)
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not open remote DB: "+redactSecretsInText(err.Error()))
		return
	}
	defer db.Close()
	db.SetMaxOpenConns(2)

	if err := db.PingContext(ctx); err != nil {
		writeError(w, http.StatusBadGateway, "could not connect to staging DB: "+redactSecretsInText(err.Error()))
		return
	}

	tables, err := inspectRemoteSchema(ctx, db, parsed)
	if err != nil {
		writeError(w, http.StatusBadGateway, "schema inspection failed: "+redactSecretsInText(err.Error()))
		return
	}

	totalPII := 0
	for _, t := range tables {
		totalPII += t.PIICount
	}

	var target *dbPullLocalTarget
	if srv, dbName, err := s.resolvePullTargetServer(ctx, p.Root, "", "", parsed.Engine); err == nil {
		target = &dbPullLocalTarget{
			Container: srv.Container,
			Engine:    srv.Engine,
			Database:  dbName,
			State:     srv.State,
		}
	}

	writeJSON(w, http.StatusOK, dbPullPreviewResponse{
		Engine:       parsed.Engine,
		SourceHost:   parsed.Host,
		SourceDB:     parsed.Database,
		Tables:       tables,
		TotalTables:  len(tables),
		TotalPIICols: totalPII,
		LocalTarget:  target,
		Strategies:   sortedPullStrategies(),
	})
}

func (s *Server) handleDBPullExecute(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		DSN             string                       `json:"dsn"`
		Container       string                       `json:"container"`
		Database        string                       `json:"database"`
		MaxRowsPerTable int                          `json:"max_rows_per_table"`
		TruncateFirst   *bool                        `json:"truncate_first"`
		TakeCheckpoint  *bool                        `json:"take_checkpoint"`
		CreateSchema    *bool                        `json:"create_schema"`
		ExcludeTables   []string                     `json:"exclude_tables"`
		Rules           map[string]map[string]string `json:"rules"`
	}
	if err := decodeBody(r, 256<<10, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	parsed, err := parseStagingDSN(req.DSN)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Validate any explicit column rule overrides.
	for tbl, cols := range req.Rules {
		for col, strat := range cols {
			if !validPullStrategies[strat] {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid anonymization strategy %q for %s.%s", strat, tbl, col))
				return
			}
		}
	}

	maxRows := req.MaxRowsPerTable
	if maxRows <= 0 {
		maxRows = defaultPullMaxRows
	}
	if maxRows > hardPullMaxRows {
		maxRows = hardPullMaxRows
	}
	boolDef := func(b *bool, def bool) bool {
		if b == nil {
			return def
		}
		return *b
	}
	truncateFirst := boolDef(req.TruncateFirst, true)
	takeCP := boolDef(req.TakeCheckpoint, true)
	createSchema := boolDef(req.CreateSchema, true)

	srv, targetDB, err := s.resolvePullTargetServer(r.Context(), p.Root, req.Container, req.Database, parsed.Engine)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	excluded := map[string]bool{}
	for _, t := range req.ExcludeTables {
		excluded[strings.TrimSpace(t)] = true
	}

	job, err := s.jobs.Start("db-pull", id+"#db", func(ctx context.Context, job *Job) error {
		fmt.Fprintf(job, "[SLD] Starting anonymized DB pull: %s (%s/%s) -> local %s (%s)\n",
			parsed.Engine, parsed.Host, parsed.Database, srv.Container, targetDB)

		// 1. Ensure local target database exists and take a safety checkpoint if it already existed.
		targetExists, existsErr := s.dbExists(ctx, srv, targetDB)
		if existsErr != nil {
			return fmt.Errorf("check local target database %s: %w", targetDB, existsErr)
		}
		if !targetExists {
			if cErr := s.createDatabase(ctx, srv, targetDB, ""); cErr != nil {
				return fmt.Errorf("create local target database %s: %w", targetDB, cErr)
			}
			fmt.Fprintf(job, "[SLD] Created missing local target database %s\n", targetDB)
		} else if takeCP {
			cp, cpErr := s.takeCheckpoint(ctx, job, id, srv, targetDB, "before staging pull", true)
			if cpErr != nil {
				return fmt.Errorf("safety checkpoint failed (aborting destructive pull): %w", cpErr)
			}
			fmt.Fprintf(job, "[SLD] ✅ Safety checkpoint created: %s\n", cp.ID)
		}

		// 2. Connect read-only to staging DB.
		remoteDB, err := sql.Open(parsed.Driver, parsed.ConnStr)
		if err != nil {
			return fmt.Errorf("open staging DB: %s", redactSecretsInText(err.Error()))
		}
		defer remoteDB.Close()
		remoteDB.SetMaxOpenConns(2)

		if err := remoteDB.PingContext(ctx); err != nil {
			return fmt.Errorf("connect to staging DB: %s", redactSecretsInText(err.Error()))
		}

		tables, err := inspectRemoteSchema(ctx, remoteDB, parsed)
		if err != nil {
			return fmt.Errorf("inspect remote schema: %s", redactSecretsInText(err.Error()))
		}
		fmt.Fprintf(job, "[SLD] Discovered %d table(s) in staging database %s (cap: %d rows/table)\n",
			len(tables), parsed.Database, maxRows)

		// 3. Stream schema + anonymized rows over io.Pipe straight into local DB client.
		pr, pw := io.Pipe()
		writeErrCh := make(chan error, 1)

		go func() {
			bw := bufio.NewWriterSize(pw, 64<<10)
			err := streamAnonymizedSQL(ctx, job, remoteDB, parsed, tables, excluded, req.Rules, maxRows, truncateFirst, createSchema, bw)
			if flushErr := bw.Flush(); err == nil {
				err = flushErr
			}
			_ = pw.CloseWithError(err)
			writeErrCh <- err
		}()

		loadErr := s.dbRun(ctx, srv, "client", loadArgs(srv.Engine, targetDB), pr, job)
		_ = pr.Close()
		streamErr := <-writeErrCh
		if streamErr != nil {
			return fmt.Errorf("anonymized stream failed: %w", streamErr)
		}
		if loadErr != nil {
			return fmt.Errorf("local DB import failed: %w", loadErr)
		}
		fmt.Fprintf(job, "[SLD] ✅ Anonymized staging pull complete into %s (%s).\n", targetDB, srv.Container)
		return nil
	})

	var busy ErrBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  "another operation is already running on this project",
			"job_id": busy.JobID,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jv, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, jv)
}

func streamAnonymizedSQL(
	ctx context.Context,
	logOut io.Writer,
	remoteDB *sql.DB,
	dsn *parsedStagingDSN,
	tables []dbPullTablePreview,
	excluded map[string]bool,
	overrides map[string]map[string]string,
	maxRows int,
	truncateFirst bool,
	createSchema bool,
	w io.Writer,
) error {
	faker := gofakeit.New(time.Now().UnixNano())

	if dsn.Engine == "mysql" {
		if _, err := io.WriteString(w, "SET NAMES utf8mb4;\nSET FOREIGN_KEY_CHECKS = 0;\nSET SQL_MODE = 'NO_AUTO_VALUE_ON_ZERO';\n"); err != nil {
			return err
		}
	} else {
		if _, err := io.WriteString(w, "SET session_replication_role = 'replica';\n"); err != nil {
			return err
		}
		if createSchema {
			// Try pg_dump --schema-only (available inside SLD container via postgresql-client) for faithful Postgres DDL.
			if ddl, err := fetchPostgresSchemaDDL(ctx, dsn, truncateFirst); err == nil && len(ddl) > 0 {
				if _, wErr := w.Write(ddl); wErr != nil {
					return wErr
				}
				if _, wErr := io.WriteString(w, "\n"); wErr != nil {
					return wErr
				}
			}
		}
	}

	totalRows := 0
	totalAnonCols := 0

	for _, tbl := range tables {
		if excluded[tbl.Name] || len(tbl.Columns) == 0 {
			continue
		}
		qTable := quoteSQLIdent(dsn.Engine, tbl.Name)

		if dsn.Engine == "mysql" && createSchema {
			var tName, createSQL string
			if err := remoteDB.QueryRowContext(ctx, "SHOW CREATE TABLE "+qTable).Scan(&tName, &createSQL); err == nil && createSQL != "" {
				if truncateFirst {
					if _, err := fmt.Fprintf(w, "DROP TABLE IF EXISTS %s;\n", qTable); err != nil {
						return err
					}
				} else {
					createSQL = strings.Replace(createSQL, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ", 1)
				}
				if _, err := fmt.Fprintf(w, "%s;\n", createSQL); err != nil {
					return err
				}
			}
		} else if truncateFirst {
			if dsn.Engine == "postgres" {
				if _, err := fmt.Fprintf(w, "TRUNCATE TABLE %s CASCADE;\n", qTable); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprintf(w, "TRUNCATE TABLE %s;\n", qTable); err != nil {
					return err
				}
			}
		}

		// Resolve per-column anonymization strategy.
		colNames := make([]string, len(tbl.Columns))
		qCols := make([]string, len(tbl.Columns))
		strategies := make([]string, len(tbl.Columns))
		anonCols := 0
		for i, col := range tbl.Columns {
			colNames[i] = col.Name
			qCols[i] = quoteSQLIdent(dsn.Engine, col.Name)
			strat := col.Strategy
			if tblOv, ok := overrides[tbl.Name]; ok {
				if ov, ok2 := tblOv[col.Name]; ok2 && validPullStrategies[ov] {
					strat = ov
				}
			}
			strategies[i] = strat
			if strat != "" && strat != "keep" {
				anonCols++
			}
		}
		totalAnonCols += anonCols

		selQuery := fmt.Sprintf("SELECT %s FROM %s LIMIT %d", strings.Join(qCols, ", "), qTable, maxRows)
		rows, err := remoteDB.QueryContext(ctx, selQuery)
		if err != nil {
			return fmt.Errorf("query %s: %w", tbl.Name, err)
		}

		vals := make([]any, len(tbl.Columns))
		ptrs := make([]any, len(tbl.Columns))
		for i := range vals {
			ptrs[i] = &vals[i]
		}

		rowCount := 0
		batch := make([]string, 0, 100)
		flushBatch := func() error {
			if len(batch) == 0 {
				return nil
			}
			if _, err := fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES\n%s;\n",
				qTable, strings.Join(qCols, ", "), strings.Join(batch, ",\n")); err != nil {
				return err
			}
			batch = batch[:0]
			return nil
		}

		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan %s: %w", tbl.Name, err)
			}
			rowCount++
			lits := make([]string, len(vals))
			for i, v := range vals {
				if b, isBytes := v.([]byte); isBytes && strategies[i] != "keep" {
					v = string(b)
				}
				anon := anonymizeValue(faker, strategies[i], v, rowCount, tbl.Name, colNames[i])
				lits[i] = formatSQLLiteral(dsn.Engine, anon)
			}
			batch = append(batch, "("+strings.Join(lits, ", ")+")")
			if len(batch) >= 100 {
				if err := flushBatch(); err != nil {
					_ = rows.Close()
					return err
				}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate %s: %w", tbl.Name, err)
		}
		_ = rows.Close()
		if err := flushBatch(); err != nil {
			return err
		}

		totalRows += rowCount
		fmt.Fprintf(logOut, "  • %-28s %6d row(s) · %d PII column(s) anonymized\n", tbl.Name, rowCount, anonCols)
	}

	if dsn.Engine == "mysql" {
		if _, err := io.WriteString(w, "SET FOREIGN_KEY_CHECKS = 1;\n"); err != nil {
			return err
		}
	} else {
		if _, err := io.WriteString(w, "SET session_replication_role = 'origin';\n"); err != nil {
			return err
		}
	}
	fmt.Fprintf(logOut, "[SLD] Streamed %d total anonymized row(s) (%d PII columns scrubbed in memory).\n", totalRows, totalAnonCols)
	return nil
}

func validateCLIArgValue(label, val string) error {
	if strings.HasPrefix(val, "-") || strings.ContainsAny(val, "\x00\r\n") {
		return fmt.Errorf("invalid %s in staging DSN", label)
	}
	return nil
}

func fetchPostgresSchemaDDL(ctx context.Context, dsn *parsedStagingDSN, truncateFirst bool) ([]byte, error) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		return nil, err
	}
	if err := validateCLIArgValue("host", dsn.Hostname); err != nil {
		return nil, err
	}
	if err := validateCLIArgValue("database", dsn.Database); err != nil {
		return nil, err
	}
	if dsn.User != "" {
		if err := validateCLIArgValue("user", dsn.User); err != nil {
			return nil, err
		}
	}
	if portNum, err := strconv.Atoi(dsn.Port); err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("invalid port %q in staging DSN", dsn.Port)
	}
	pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	args := []string{
		"--schema-only", "--no-owner", "--no-acl",
		"--host=" + dsn.Hostname,
		"--port=" + dsn.Port,
		"--dbname=" + dsn.Database,
	}
	if dsn.User != "" {
		args = append(args, "--username="+dsn.User)
	}
	if truncateFirst {
		args = append(args, "--clean", "--if-exists")
	}
	cmd := exec.CommandContext(pctx, "pg_dump", args...)
	env := append([]string(nil), os.Environ()...)
	if dsn.Password != "" {
		env = append(env, "PGPASSWORD="+dsn.Password)
	}
	if dsn.SSLMode != "" {
		env = append(env, "PGSSLMODE="+dsn.SSLMode)
	}
	cmd.Env = env
	return cmd.Output()
}
