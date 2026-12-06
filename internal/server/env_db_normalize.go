package server

// Ensures every old or new project's .env file uses a canonical *_db database
// name for DB_DATABASE (e.g. insightifytech -> insightifytech_db), while
// preserving custom *_db names (e.g. ugel_finance_db), active DB branches
// (e.g. shop_db__feature), and SQLite file paths.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

var (
	genericDBNames = map[string]bool{
		"":          true,
		"laravel":   true,
		"app":       true,
		"database":  true,
		"homestead": true,
		"forge":     true,
		"wordpress": true,
		"mysql":     true,
		"mariadb":   true,
		"postgres":  true,
		"db":        true,
		"project":   true,
	}
	nonSQLIdentRe = regexp.MustCompile(`[^a-zA-Z0-9_]+`)
)

// normalizeEnvDBName returns the canonical *_db name for a project's DB_DATABASE
// value and whether it differs from current.
func normalizeEnvDBName(current, projectName string) (desired string, changed bool) {
	cur := strings.TrimSpace(current)
	// Preserve active DB branches (e.g. shop_db__experiment) and already-compliant *_db names.
	if strings.Contains(cur, branchSep) || strings.HasSuffix(strings.ToLower(cur), "_db") {
		return cur, false
	}
	// Preserve file-path values (e.g. SQLite paths like /app/database/database.sqlite).
	if strings.ContainsAny(cur, `/\`) || strings.HasSuffix(strings.ToLower(cur), ".sqlite") || strings.HasSuffix(strings.ToLower(cur), ".sqlite3") || strings.HasSuffix(strings.ToLower(cur), ".db") {
		return cur, false
	}
	if genericDBNames[strings.ToLower(cur)] {
		desired = project.DefaultDatabaseName(projectName)
	} else {
		cleaned := strings.Trim(nonSQLIdentRe.ReplaceAllString(strings.ToLower(cur), "_"), "_")
		if cleaned == "" {
			desired = project.DefaultDatabaseName(projectName)
		} else {
			desired = cleaned + "_db"
		}
	}
	return desired, desired != cur
}

// ensureProjectEnvDB updates DB_DATABASE in <root>/.env so it ends with "_db".
// When createFromExample is true and .env does not exist yet, it copies
// .env.example first if present.
func (s *Server) ensureProjectEnvDB(ctx context.Context, root, projectName string, createFromExample bool) (changed bool, oldVal, newVal string, err error) {
	if projectName == "" {
		projectName = filepath.Base(root)
	}
	envPath := filepath.Join(root, ".env")
	if fi, stErr := os.Lstat(envPath); stErr == nil && (fi.IsDir() || fi.Mode()&os.ModeSymlink != 0) {
		return false, "", "", nil
	}

	raw, rErr := os.ReadFile(envPath)
	if errors.Is(rErr, os.ErrNotExist) {
		if !createFromExample {
			return false, "", "", nil
		}
		exRaw, exErr := os.ReadFile(filepath.Join(root, ".env.example"))
		if exErr != nil {
			return false, "", "", nil
		}
		raw = exRaw
	} else if rErr != nil {
		return false, "", "", rErr
	}

	vars := parseEnv(raw)
	dbConn := ""
	hasDBLine := false
	for _, v := range vars {
		switch v.Key {
		case "DB_CONNECTION":
			dbConn = strings.ToLower(strings.TrimSpace(v.Value))
		case "DB_DATABASE":
			hasDBLine = true
		}
	}
	// Do not touch pure SQLite projects unless DB_DATABASE is explicitly a non-path identifier on a non-sqlite project.
	if dbConn == "sqlite" || dbConn == "sqlite3" {
		return false, "", "", nil
	}

	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	updated := false
	commentedIdx := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			uncommented := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if strings.HasPrefix(uncommented, "DB_DATABASE=") && commentedIdx == -1 {
				commentedIdx = i
			}
			continue
		}
		if k, valPart, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(strings.TrimPrefix(k, "export ")) == "DB_DATABASE" {
			valTrim := strings.TrimSpace(valPart)
			quote := ""
			if len(valTrim) >= 2 && ((valTrim[0] == '"' && valTrim[len(valTrim)-1] == '"') || (valTrim[0] == '\'' && valTrim[len(valTrim)-1] == '\'')) {
				quote = string(valTrim[0])
				valTrim = valTrim[1 : len(valTrim)-1]
			}
			desired, need := normalizeEnvDBName(valTrim, projectName)
			if !need {
				return false, valTrim, valTrim, nil
			}
			prefix := "DB_DATABASE="
			if strings.HasPrefix(trimmed, "export ") {
				prefix = "export DB_DATABASE="
			}
			lines[i] = prefix + quote + desired + quote
			oldVal, newVal = valTrim, desired
			updated = true
			break
		}
	}

	// If DB_DATABASE was commented out (e.g. fresh Laravel .env) or missing while
	// DB_CONNECTION is mysql/mariadb/pgsql, add DB_DATABASE=<slug>_db.
	if !updated && !hasDBLine && (dbConn == "mysql" || dbConn == "mariadb" || dbConn == "pgsql" || dbConn == "postgres" || dbConn == "postgresql") {
		desired := project.DefaultDatabaseName(projectName)
		if commentedIdx >= 0 {
			lines[commentedIdx] = "DB_DATABASE=" + desired
		} else {
			if len(lines) > 0 && lines[len(lines)-1] == "" {
				lines = append(lines[:len(lines)-1], "DB_DATABASE="+desired, "")
			} else {
				lines = append(lines, "DB_DATABASE="+desired)
			}
		}
		oldVal, newVal = "", desired
		updated = true
	}

	if !updated {
		if createFromExample && errors.Is(rErr, os.ErrNotExist) {
			if wErr := s.writeProjectFile(ctx, root, envPath, raw); wErr != nil {
				return false, "", "", wErr
			}
			return true, "", "", nil
		}
		return false, "", "", nil
	}

	if !errors.Is(rErr, os.ErrNotExist) {
		if ident, idErr := s.opts.Env.ProjectIdentity(root); idErr == nil {
			_ = s.backupEnv(ident.ID, ".env", raw)
		}
	}

	out := strings.Join(lines, "\n")
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if err := s.writeProjectFile(ctx, root, envPath, []byte(out)); err != nil {
		return false, oldVal, newVal, err
	}
	fmt.Printf("[SLD] Normalized %s .env DB_DATABASE: %q -> %q\n", projectName, oldVal, newVal)
	return true, oldVal, newVal, nil
}

