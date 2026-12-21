package services

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

type fakeSQLResult int64

func (f fakeSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (f fakeSQLResult) RowsAffected() (int64, error) { return int64(f), nil }

type fakeScriptRunner struct {
	executed []string
	failOn   string
	affected map[string]int64
}

func (f *fakeScriptRunner) QueryContext(_ context.Context, query string, _ ...interface{}) (*sql.Rows, error) {
	f.executed = append(f.executed, "QUERY:"+leadingSQLKeyword(query))
	if f.failOn != "" && strings.Contains(query, f.failOn) {
		return nil, errors.New("boom query")
	}
	// Avoid nil *sql.Rows by returning an error? No, test Exec paths & split separately,
	// or only return error when failOn matches. Wait: scanSQLRows expects a real *sql.Rows.
	return nil, errors.New("unexpected real QueryContext in unit mock")
}

func (f *fakeScriptRunner) ExecContext(_ context.Context, query string, _ ...interface{}) (sql.Result, error) {
	kw := leadingSQLKeyword(query)
	f.executed = append(f.executed, "EXEC:"+kw)
	if f.failOn != "" && strings.Contains(query, f.failOn) {
		return nil, errors.New("boom exec")
	}
	return fakeSQLResult(f.affected[kw]), nil
}

func TestSplitSQLStatements_MultiStatementScriptAndDollarQuotes(t *testing.T) {
	script := `
-- =============================================================================
-- Fix: Prevent POS / Add Sale from duplicating rows for the same product
-- =============================================================================

-- STEP 1 (Read-only inspection)
SELECT id, name, item_addition_method
FROM business
ORDER BY id;

SELECT p.business_id, b.name AS business_name, p.enable_sr_no, COUNT(*) AS product_count
FROM products p
JOIN business b ON b.id = p.business_id
GROUP BY p.business_id, b.name, p.enable_sr_no
ORDER BY p.business_id, p.enable_sr_no;

-- STEP 2 (Transactional fix)
SET @target_business_id = (
    SELECT id FROM business WHERE name LIKE '%Farmershaus%' ORDER BY id LIMIT 1
);

SELECT @target_business_id AS resolved_business_id;

START TRANSACTION;

-- 1. Disable IMEI / Serial Number mode
UPDATE products
SET enable_sr_no = 0
WHERE business_id = @target_business_id
  AND enable_sr_no = 1;

-- 2. Ensure Sales Item Addition Method is 1
UPDATE business
SET item_addition_method = 1
WHERE id = @target_business_id
  AND item_addition_method != 1;

COMMIT;

-- STEP 3 (Post-fix verification)
SELECT id, name, item_addition_method
FROM business
WHERE id = @target_business_id;

SELECT enable_sr_no, COUNT(*) AS product_count
FROM products
WHERE business_id = @target_business_id
GROUP BY enable_sr_no;
`
	stmts, err := splitSQLStatements(strings.NewReader(script))
	if err != nil {
		t.Fatalf("splitSQLStatements error: %v", err)
	}
	wantKeywords := []string{
		"SELECT", "SELECT", "SET", "SELECT",
		"START", "UPDATE", "UPDATE", "COMMIT",
		"SELECT", "SELECT",
	}
	if len(stmts) != len(wantKeywords) {
		t.Fatalf("got %d statements, want %d: %#v", len(stmts), len(wantKeywords), stmts)
	}
	for i, want := range wantKeywords {
		if got := leadingSQLKeyword(stmts[i]); got != want {
			t.Errorf("stmt[%d] keyword = %q, want %q (stmt=%q)", i, got, want, stmts[i])
		}
	}

	// Verify PostgreSQL dollar-quoted blocks stay intact (not split on internal semicolons).
	pgScript := `
--comment without space; don't split
/* outer /* nested ; */ still comment */
DO $$
BEGIN
  PERFORM 1;
  PERFORM 2;
END
$$;
SELECT data #>> '{user,name}' FROM events WHERE path = 'C:\';
SELECT foo$bar$baz FROM items;
`
	pgStmts, err := splitSQLStatementsFor(strings.NewReader(pgScript), "postgres")
	if err != nil {
		t.Fatalf("pg split error: %v", err)
	}
	if len(pgStmts) != 3 {
		t.Fatalf("got %d pg stmts, want 3: %#v", len(pgStmts), pgStmts)
	}
	if !strings.HasPrefix(pgStmts[0], "DO $$") || !strings.HasSuffix(pgStmts[0], "$$") {
		t.Errorf("dollar-quoted statement mangled: %q", pgStmts[0])
	}
	if !strings.Contains(pgStmts[1], `#>> '{user,name}'`) || !strings.Contains(pgStmts[1], `'C:\'`) {
		t.Errorf("postgres JSONB / backslash literal mangled: %q", pgStmts[1])
	}
	if !strings.Contains(pgStmts[2], "foo$bar$baz") {
		t.Errorf("identifier with $ mangled: %q", pgStmts[2])
	}

	// Verify GuardCatalogSQL blocks comment-prefixed DROP DATABASE and allows ALTER TABLE RENAME TO test.
	if err := GuardCatalogSQL("/*x*/ DROP DATABASE mysql;"); err == nil {
		t.Errorf("GuardCatalogSQL should block comment-prefixed DROP DATABASE mysql")
	}
	if err := GuardCatalogSQL("ALTER TABLE orders RENAME TO test;"); err != nil {
		t.Errorf("GuardCatalogSQL falsely blocked ALTER TABLE RENAME TO test: %v", err)
	}

	// Verify returnsRows handles RETURNING, CALL, and WITH ... UPDATE.
	if !returnsRows("INSERT INTO users (name) VALUES ('a') RETURNING id") {
		t.Errorf("expected INSERT ... RETURNING to return rows")
	}
	if !returnsRows("CALL my_proc(1)") {
		t.Errorf("expected CALL to return rows")
	}
	if returnsRows("WITH c AS (SELECT 1) UPDATE t SET x = 1") {
		t.Errorf("expected WITH ... UPDATE without RETURNING to use Exec")
	}

	// Verify inline comment between tokens does not glue tokens together.
	inlineComment := "SELECT id -- inline\nFROM business;"
	icStmts, err := splitSQLStatements(strings.NewReader(inlineComment))
	if err != nil || len(icStmts) != 1 {
		t.Fatalf("inline comment split = %v, %v", icStmts, err)
	}
	if strings.Contains(icStmts[0], "idFROM") {
		t.Errorf("tokens glued across comment: %q", icStmts[0])
	}
}

func TestExecuteSQLScript_MultiExecAndRollbackOnError(t *testing.T) {
	t.Run("runs multi-statement DML script sequentially and sums affected rows", func(t *testing.T) {
		runner := &fakeScriptRunner{affected: map[string]int64{"UPDATE": 4}}
		script := `
SET @target_business_id = 1;
START TRANSACTION;
UPDATE products SET enable_sr_no = 0 WHERE business_id = @target_business_id;
UPDATE business SET item_addition_method = 1 WHERE id = @target_business_id;
COMMIT;
`
		res, err := executeSQLScript(context.Background(), runner, script, true)
		if err != nil {
			t.Fatalf("executeSQLScript error: %v", err)
		}
		if res.AffectedRows != 8 {
			t.Errorf("AffectedRows = %d, want 8", res.AffectedRows)
		}
		if len(res.Results) != 5 {
			t.Errorf("Results len = %d, want 5", len(res.Results))
		}
		wantOrder := []string{"EXEC:SET", "EXEC:START", "EXEC:UPDATE", "EXEC:UPDATE", "EXEC:COMMIT"}
		if strings.Join(runner.executed, ",") != strings.Join(wantOrder, ",") {
			t.Errorf("executed = %v, want %v", runner.executed, wantOrder)
		}
	})

	t.Run("rolls back open script transaction on mid-script failure", func(t *testing.T) {
		runner := &fakeScriptRunner{failOn: "business"}
		script := `
START TRANSACTION;
UPDATE products SET enable_sr_no = 0;
UPDATE business SET item_addition_method = 1;
COMMIT;
`
		_, err := executeSQLScript(context.Background(), runner, script, true)
		if err == nil || !strings.Contains(err.Error(), "statement 3 of 4") {
			t.Fatalf("expected statement 3 of 4 error, got: %v", err)
		}
		wantOrder := []string{"EXEC:START", "EXEC:UPDATE", "EXEC:UPDATE", "EXEC:ROLLBACK"}
		if strings.Join(runner.executed, ",") != strings.Join(wantOrder, ",") {
			t.Errorf("executed = %v, want %v", runner.executed, wantOrder)
		}
	})

	t.Run("comment-only script returns empty success", func(t *testing.T) {
		runner := &fakeScriptRunner{}
		res, err := executeSQLScript(context.Background(), runner, "-- just a comment\n/* another */", true)
		if err != nil {
			t.Fatalf("comment-only error: %v", err)
		}
		if len(res.Rows) != 0 || len(runner.executed) != 0 {
			t.Errorf("unexpected execution on comments: res=%+v exec=%v", res, runner.executed)
		}
	})

	t.Run("executes large scripts (>50 statements) completely without bloating Results", func(t *testing.T) {
		runner := &fakeScriptRunner{affected: map[string]int64{"INSERT": 1}}
		var b strings.Builder
		for i := 0; i < 120; i++ {
			b.WriteString("INSERT INTO logs VALUES (1);\n")
		}
		res, err := executeSQLScript(context.Background(), runner, b.String(), true)
		if err != nil {
			t.Fatalf("large script error: %v", err)
		}
		if res.TotalStatements != 120 {
			t.Errorf("TotalStatements = %d, want 120", res.TotalStatements)
		}
		if res.AffectedRows != 120 {
			t.Errorf("AffectedRows = %d, want 120", res.AffectedRows)
		}
		if len(runner.executed) != 120 {
			t.Errorf("executed = %d, want 120", len(runner.executed))
		}
		if len(res.Results) != 0 {
			t.Errorf("expected empty Results for >50 non-row DML statements, got %d", len(res.Results))
		}
	})
}

