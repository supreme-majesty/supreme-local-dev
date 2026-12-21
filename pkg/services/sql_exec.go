package services

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

func newTxID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "tx_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("tx_%d", time.Now().UnixNano())
}

// maxDetailedStatementResults bounds how many per-statement result entries are
// returned in QueryResult.Results so huge DML scripts (e.g. 2,000 INSERTs)
// still execute completely without bloating the JSON payload with thousands of
// empty statement objects.
const maxDetailedStatementResults = 50

// maxQueryResultRows caps rows buffered per single SELECT result set in RAM.
const maxQueryResultRows = 10000

// sqlStmtRunner is satisfied by both *sql.Conn and *sql.Tx so multi-statement
// SQL scripts can run sequentially on a single pinned database connection
// (preserving session variables like @var, temp tables, and START TRANSACTION).
type sqlStmtRunner interface {
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

func executeSQLScript(ctx context.Context, run sqlStmtRunner, query string, rollbackOnErr bool) (*QueryResult, error) {
	return executeSQLScriptFor(ctx, run, query, "mysql", rollbackOnErr)
}

func executeSQLScriptFor(ctx context.Context, run sqlStmtRunner, query, dialect string, rollbackOnErr bool) (*QueryResult, error) {
	stmts, err := splitSQLStatementsFor(strings.NewReader(query), dialect)
	if err != nil {
		return nil, fmt.Errorf("failed to parse SQL: %w", err)
	}
	if len(stmts) == 0 {
		return &QueryResult{
			Columns: []string{},
			Rows:    []map[string]interface{}{},
		}, nil
	}

	start := time.Now()
	keepAll := len(stmts) <= maxDetailedStatementResults
	results := make([]StatementResult, 0, min(len(stmts), maxDetailedStatementResults))
	var lastRowResult *StatementResult
	var totalAffected int64
	inScriptTx := false

	rollbackOpenTx := func() {
		if rollbackOnErr && inScriptTx {
			rbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = run.ExecContext(rbCtx, "ROLLBACK")
			cancel()
			inScriptTx = false
		}
	}

	for idx, stmt := range stmts {
		stmtStart := time.Now()
		kw := leadingSQLKeyword(stmt)
		switch kw {
		case "START", "BEGIN":
			inScriptTx = true
		case "COMMIT":
			inScriptTx = false
		case "ROLLBACK":
			// "ROLLBACK TO [SAVEPOINT] sp" keeps the transaction open!
			if !isRollbackToSavepoint(stmt) {
				inScriptTx = false
			}
		}

		if returnsRows(stmt) {
			rows, err := run.QueryContext(ctx, stmt)
			if err != nil {
				rollbackOpenTx()
				return nil, formatStmtError(idx, len(stmts), stmt, err)
			}
			cols, data, scanErr := scanSQLRows(rows)
			_ = rows.Close()
			if scanErr != nil {
				rollbackOpenTx()
				return nil, formatStmtError(idx, len(stmts), stmt, scanErr)
			}
			sr := StatementResult{
				StatementIndex:  idx + 1,
				Statement:       stmtPreview(stmt),
				Columns:         cols,
				Rows:            data,
				RowCount:        len(data),
				ExecutionTimeMs: time.Since(stmtStart).Milliseconds(),
			}
			lastRowResult = &sr
			if keepAll || len(results) < maxDetailedStatementResults {
				results = append(results, sr)
			} else {
				copy(results, results[1:])
				results[len(results)-1] = sr
			}
		} else {
			res, err := run.ExecContext(ctx, stmt)
			if err != nil {
				rollbackOpenTx()
				return nil, formatStmtError(idx, len(stmts), stmt, err)
			}
			aff, _ := res.RowsAffected()
			if aff > 0 {
				totalAffected += aff
			}
			if keepAll {
				results = append(results, StatementResult{
					StatementIndex:  idx + 1,
					Statement:       stmtPreview(stmt),
					Columns:         []string{},
					Rows:            []map[string]interface{}{},
					AffectedRows:    aff,
					ExecutionTimeMs: time.Since(stmtStart).Milliseconds(),
				})
			}
		}
	}

	// If a script opened START TRANSACTION / BEGIN without a COMMIT (and is not
	// running inside an explicit UI txId), roll back so we never leak locks.
	rollbackOpenTx()

	out := &QueryResult{
		Columns:         []string{},
		Rows:            []map[string]interface{}{},
		AffectedRows:    totalAffected,
		ExecutionTimeMs: time.Since(start).Milliseconds(),
	}
	if lastRowResult != nil {
		out.Columns = lastRowResult.Columns
		out.Rows = lastRowResult.Rows
		out.RowCount = lastRowResult.RowCount
	}
	if len(stmts) > 1 {
		out.TotalStatements = len(stmts)
		if len(results) > 0 {
			out.Results = results
		}
	}
	return out, nil
}

func isRollbackToSavepoint(stmt string) bool {
	fields := strings.Fields(strings.ToUpper(stmt))
	if len(fields) < 2 || fields[0] != "ROLLBACK" {
		return false
	}
	// ROLLBACK TO ... or ROLLBACK WORK TO ... or ROLLBACK TRANSACTION TO ...
	for _, f := range fields[1:min(len(fields), 4)] {
		if f == "TO" {
			return true
		}
	}
	return false
}

func scanSQLRows(rows *sql.Rows) ([]string, []map[string]interface{}, error) {
	rawCols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	// Disambiguate duplicate column names (e.g. SELECT u.id, p.id FROM ...)
	// so earlier columns are never silently overwritten in the row map.
	cols := make([]string, len(rawCols))
	seen := make(map[string]int, len(rawCols))
	for i, c := range rawCols {
		seen[c]++
		if seen[c] == 1 {
			cols[i] = c
		} else {
			cols[i] = fmt.Sprintf("%s_%d", c, seen[c])
		}
	}

	data := make([]map[string]interface{}, 0)
	for rows.Next() {
		if len(data) >= maxQueryResultRows {
			break
		}
		values := make([]interface{}, len(cols))
		valuePtrs := make([]interface{}, len(cols))
		for i := range values {
			valuePtrs[i] = &values[i]
		}
		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, nil, err
		}
		row := make(map[string]interface{}, len(cols))
		for i, col := range cols {
			val := values[i]
			if b, ok := val.([]byte); ok {
				row[col] = string(b)
			} else {
				row[col] = val
			}
		}
		data = append(data, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Drain any remaining result sets (e.g. from stored procedure CALL) so the
	// underlying connection stays synchronized.
	for rows.NextResultSet() {
		for rows.Next() {
		}
	}
	return cols, data, nil
}

func leadingSQLKeyword(stmt string) string {
	s := stripLeadingSQLNoise(stmt)
	if i := strings.IndexAny(s, " \t\r\n(;"); i >= 0 {
		s = s[:i]
	}
	return strings.ToUpper(s)
}

func stmtPreview(stmt string) string {
	collapsed := strings.Join(strings.Fields(stmt), " ")
	if len(collapsed) > 96 {
		return collapsed[:93] + "..."
	}
	return collapsed
}

func formatStmtError(idx, total int, stmt string, err error) error {
	if total <= 1 {
		return err
	}
	return fmt.Errorf("statement %d of %d (%s): %w", idx+1, total, stmtPreview(stmt), err)
}
