package services

import (
	"bufio"
	"compress/gzip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
)

// maxFallbackImportBytes caps decompressed SQL bytes read into memory when
// falling back to Go-side SQL execution (CLI imports stream directly).
const maxFallbackImportBytes = 256 << 20 // 256 MiB

// openMaybeGzip opens a plain .sql file or transparently decompresses a gzipped .sql.gz file.
func openMaybeGzip(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	// Peek magic bytes (0x1f 0x8b) so both .sql.gz and misnamed gzip files work seamlessly
	br := bufio.NewReader(f)
	magic, err := br.Peek(2)
	if err == nil && len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("failed to read gzip SQL file: %w", err)
		}
		return &multiCloser{Reader: gz, closers: []io.Closer{gz, f}}, nil
	}

	return &multiCloser{Reader: br, closers: []io.Closer{f}}, nil
}

type multiCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *multiCloser) Close() error {
	var firstErr error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// buildMySQLCLIArgs constructs mysql/mysqldump CLI arguments and environment for cfg.
// Password is passed via MYSQL_PWD rather than CLI flags to avoid exposing secrets or escaping bugs.
func buildMySQLCLIArgs(cfg ConnectionConfig, extraArgs ...string) (args []string, env []string) {
	user := cfg.User
	if user == "" {
		user = MySQLUser()
	}
	host := cfg.Host
	port := cfg.Port
	pass := cfg.Password

	// If no explicit target config was supplied, fall back to environment defaults
	if cfg.Host == "" && cfg.Port == "" && cfg.User == "" && cfg.Socket == "" {
		host = MySQLHost()
		port = MySQLPort()
		pass = MySQLPassword()
	}

	if cfg.Socket != "" {
		args = append(args, "-S", cfg.Socket)
	} else {
		if host == "" {
			host = "127.0.0.1"
		}
		if port == "" {
			port = "3306"
		}
		args = append(args, "--protocol=TCP", "-h", host, "-P", port)
	}
	args = append(args, "-u", user)
	args = append(args, extraArgs...)

	env = append([]string{}, os.Environ()...)
	if pass != "" {
		env = append(env, "MYSQL_PWD="+pass)
	}
	return args, env
}

// buildPostgresCLIArgs constructs psql/pg_dump CLI arguments and environment for cfg.
func buildPostgresCLIArgs(cfg ConnectionConfig, extraArgs ...string) (args []string, env []string) {
	user := cfg.User
	if user == "" {
		user = PostgresUser()
	}
	host := cfg.Host
	port := cfg.Port
	pass := cfg.Password

	if cfg.Host == "" && cfg.Port == "" && cfg.User == "" {
		host = PostgresHost()
		port = PostgresPort()
		pass = PostgresPassword()
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = "5432"
	}

	args = append(args, "-h", host, "-p", port, "-U", user)
	args = append(args, extraArgs...)

	env = append([]string{}, os.Environ()...)
	if pass != "" {
		env = append(env, "PGPASSWORD="+pass)
	}
	return args, env
}

// splitSQLStatements splits a MySQL/MariaDB SQL stream into individual statements.
func splitSQLStatements(r io.Reader) ([]string, error) {
	return splitSQLStatementsFor(r, "mysql")
}

// splitSQLStatementsFor splits a SQL stream into individual executable statements
// using dialect-accurate lexing ("mysql" or "postgres").
func splitSQLStatementsFor(r io.Reader, dialect string) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFallbackImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFallbackImportBytes {
		return nil, fmt.Errorf("SQL script exceeds %d MiB in-memory limit (use CLI import for larger dumps)", maxFallbackImportBytes>>20)
	}

	isPG := strings.EqualFold(dialect, "postgres") || strings.EqualFold(dialect, "postgresql")
	src := strings.TrimPrefix(string(data), "\uFEFF")

	var stmts []string
	var cur strings.Builder

	delimiter := ";"
	inSingle := false
	singleEscape := false // true for MySQL strings or PostgreSQL E'...'
	inDouble := false
	inBacktick := false
	inLineComment := false
	blockCommentDepth := 0
	dollarTag := ""

	i := 0
	n := len(src)
	atLineStart := true

	for i < n {
		ch := src[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
				atLineStart = true
				if cur.Len() > 0 {
					cur.WriteByte('\n')
				}
			}
			i++
			continue
		}

		if blockCommentDepth > 0 {
			if isPG && ch == '/' && i+1 < n && src[i+1] == '*' {
				blockCommentDepth++
				i += 2
				continue
			}
			if ch == '*' && i+1 < n && src[i+1] == '/' {
				blockCommentDepth--
				if blockCommentDepth == 0 && cur.Len() > 0 {
					cur.WriteByte(' ')
				}
				i += 2
				continue
			}
			i++
			continue
		}

		if dollarTag != "" {
			if i+len(dollarTag) <= n && src[i:i+len(dollarTag)] == dollarTag {
				cur.WriteString(dollarTag)
				i += len(dollarTag)
				dollarTag = ""
				atLineStart = false
				continue
			}
			cur.WriteByte(ch)
			atLineStart = (ch == '\n')
			i++
			continue
		}

		// Handle MySQL DELIMITER directive ONLY at statement start (empty buffer) outside quotes.
		if !isPG && atLineStart && !inSingle && !inDouble && !inBacktick && strings.TrimSpace(cur.String()) == "" {
			j := i
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r') {
				j++
			}
			if j+9 <= n && strings.EqualFold(src[j:j+9], "DELIMITER") && (j+9 == n || src[j+9] == ' ' || src[j+9] == '\t') {
				lineEnd := strings.IndexByte(src[j:], '\n')
				var line string
				if lineEnd < 0 {
					line = src[j:]
					i = n
				} else {
					line = src[j : j+lineEnd]
					i = j + lineEnd + 1
				}
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					delimiter = fields[1]
				}
				atLineStart = true
				continue
			}
		}

		// Detect comments outside quotes
		if !inSingle && !inDouble && !inBacktick {
			// '#' is a MySQL comment, NOT a PostgreSQL comment (PG uses # / #> / #>> for JSONB & bitwise ops).
			if !isPG && ch == '#' {
				inLineComment = true
				i++
				continue
			}
			if ch == '-' && i+1 < n && src[i+1] == '-' {
				if isPG || i+2 == n || src[i+2] == ' ' || src[i+2] == '\t' || src[i+2] == '\r' || src[i+2] == '\n' {
					inLineComment = true
					i += 2
					continue
				}
			}
			if ch == '/' && i+1 < n && src[i+1] == '*' {
				// Preserve MySQL conditional comments /*!40101 ... */ except MariaDB sandbox directive /*M!999999\- ... */
				if !isPG && i+2 < n && src[i+2] == '!' {
					cur.WriteByte(ch)
					i++
					atLineStart = false
					continue
				}
				blockCommentDepth = 1
				i += 2
				continue
			}
		}

		// Quote handling
		if inSingle {
			if singleEscape && ch == '\\' && i+1 < n {
				cur.WriteByte(ch)
				cur.WriteByte(src[i+1])
				i += 2
				atLineStart = false
				continue
			}
			if ch == '\'' {
				// Doubled '' escapes a literal quote inside standard SQL strings.
				if i+1 < n && src[i+1] == '\'' {
					cur.WriteString("''")
					i += 2
					atLineStart = false
					continue
				}
				inSingle = false
				singleEscape = false
			}
			cur.WriteByte(ch)
			atLineStart = (ch == '\n')
			i++
			continue
		}
		if inDouble {
			if !isPG && ch == '\\' && i+1 < n {
				cur.WriteByte(ch)
				cur.WriteByte(src[i+1])
				i += 2
				atLineStart = false
				continue
			}
			if ch == '"' {
				if i+1 < n && src[i+1] == '"' {
					cur.WriteString(`""`)
					i += 2
					atLineStart = false
					continue
				}
				inDouble = false
			}
			cur.WriteByte(ch)
			atLineStart = (ch == '\n')
			i++
			continue
		}
		if inBacktick {
			if ch == '`' {
				if i+1 < n && src[i+1] == '`' {
					cur.WriteString("``")
					i += 2
					atLineStart = false
					continue
				}
				inBacktick = false
			}
			cur.WriteByte(ch)
			atLineStart = (ch == '\n')
			i++
			continue
		}

		// Entering quotes (outside quotes)
		if ch == '\'' {
			inSingle = true
			if isPG {
				// Only E'...' / e'...' uses backslash escapes under standard_conforming_strings=on.
				singleEscape = i > 0 && (src[i-1] == 'E' || src[i-1] == 'e') && (i == 1 || !isIdentChar(src[i-2]))
			} else {
				singleEscape = true
			}
			cur.WriteByte(ch)
			i++
			atLineStart = false
			continue
		}
		if ch == '"' {
			inDouble = true
			cur.WriteByte(ch)
			i++
			atLineStart = false
			continue
		}
		if !isPG && ch == '`' {
			inBacktick = true
			cur.WriteByte(ch)
			i++
			atLineStart = false
			continue
		}
		// PostgreSQL dollar-quoted string ($tag$...$tag$ or $$...$$) only when not inside an identifier.
		if isPG && ch == '$' && (i == 0 || !isIdentChar(src[i-1])) {
			if tag := matchDollarQuoteTag(src[i:]); tag != "" {
				dollarTag = tag
				cur.WriteString(tag)
				i += len(tag)
				atLineStart = false
				continue
			}
		}

		// Delimiter match outside quotes
		if len(delimiter) > 0 && i+len(delimiter) <= n && src[i:i+len(delimiter)] == delimiter {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
			i += len(delimiter)
			atLineStart = false
			continue
		}

		cur.WriteByte(ch)
		atLineStart = (ch == '\n')
		i++
	}

	if tail := strings.TrimSpace(cur.String()); tail != "" {
		stmts = append(stmts, tail)
	}

	return stmts, nil
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
}

// matchDollarQuoteTag checks if s starts with a PostgreSQL dollar-quote tag
// such as "$$" or "$body$".
func matchDollarQuoteTag(s string) string {
	if len(s) < 2 || s[0] != '$' {
		return ""
	}
	if s[1] == '$' {
		return "$$"
	}
	c := s[1]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
		return ""
	}
	for j := 2; j < len(s); j++ {
		ch := s[j]
		if ch == '$' {
			return s[:j+1]
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return ""
		}
	}
	return ""
}

// execSQLFileFallback executes SQL statements from a file over a single pinned
// *sql.Conn so session-scoped statements (SET FOREIGN_KEY_CHECKS=0, LOCK TABLES,
// SET search_path) apply consistently across the dump.
func execSQLFileFallback(db *sql.DB, filePath string) error {
	return execSQLFileFallbackFor(db, filePath, "mysql")
}

func execSQLFileFallbackFor(db *sql.DB, filePath, dialect string) error {
	rc, err := openMaybeGzip(filePath)
	if err != nil {
		return fmt.Errorf("failed to open SQL file: %w", err)
	}
	defer rc.Close()

	stmts, err := splitSQLStatementsFor(rc, dialect)
	if err != nil {
		return fmt.Errorf("failed to parse SQL file: %w", err)
	}

	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire DB connection: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	for idx, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			preview := stmt
			if len(preview) > 120 {
				preview = preview[:120] + "..."
			}
			return fmt.Errorf("SQL error at statement %d (%s): %w", idx+1, preview, err)
		}
	}
	return nil
}

// parseSnapshotDBName extracts the database name from a snapshot filename.
// Handles both table snapshots (db__table_YYYYMMDD_HHMMSS.sql) and full DB snapshots (db_YYYYMMDD_HHMMSS.sql).
func parseSnapshotDBName(filename string) (string, error) {
	name := strings.TrimSuffix(filename, ".sql")
	if strings.Contains(name, "__") {
		parts := strings.SplitN(name, "__", 2)
		if parts[0] != "" {
			return parts[0], nil
		}
	}
	parts := strings.Split(name, "_")
	if len(parts) < 3 {
		return "", fmt.Errorf("invalid snapshot filename: %s", filename)
	}
	return strings.Join(parts[:len(parts)-2], "_"), nil
}
