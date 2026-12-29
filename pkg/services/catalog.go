package services

import (
	"fmt"
	"regexp"
	"strings"
)

// SystemDatabases are engine/tool catalogs that must not appear as project
// databases in SLD or phpMyAdmin, and must not be created, dropped, or renamed
// through the management APIs.
var SystemDatabases = []string{
	"information_schema",
	"performance_schema",
	"mysql",
	"sys",
	"phpmyadmin",
	"test",
	"postgres",
	"template0",
	"template1",
}

var (
	identPattern     = regexp.MustCompile(`(?i)^[\x60"'\[\]]*([A-Za-z0-9_]+)[\x60"'\[\]]*$`)
	dropDatabaseRE   = regexp.MustCompile(`(?is)^DROP\s+(?:DATABASE|SCHEMA)\s+(?:IF\s+EXISTS\s+)?([^\s;]+)`)
	createDatabaseRE = regexp.MustCompile(`(?is)^CREATE\s+(?:DATABASE|SCHEMA)\s+(?:IF\s+NOT\s+EXISTS\s+)?([^\s;]+)`)
	alterDatabaseRE  = regexp.MustCompile(`(?is)^ALTER\s+(?:DATABASE|SCHEMA)\s+([^\s;]+)`)
	renameToRE       = regexp.MustCompile(`(?is)\bRENAME\s+TO\s+([^\s;]+)`)
)

// IsSystemDatabase reports whether name is a reserved catalog.
func IsSystemDatabase(name string) bool {
	n := normalizeCatalogName(name)
	if n == "" {
		return false
	}
	for _, sys := range SystemDatabases {
		if n == sys {
			return true
		}
	}
	return false
}

// FilterUserDatabases drops reserved catalogs from a server listing.
func FilterUserDatabases(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if IsSystemDatabase(name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// RejectSystemDatabase returns an error if name is reserved.
func RejectSystemDatabase(name string) error {
	if IsSystemDatabase(name) {
		return fmt.Errorf("database %q is a system catalog and cannot be managed here", normalizeCatalogName(name))
	}
	return nil
}

// GuardCatalogSQL blocks CREATE/DROP/ALTER DATABASE (and ALTER DATABASE ... RENAME TO)
// against reserved system catalogs using the default MySQL dialect.
func GuardCatalogSQL(query string) error {
	return GuardCatalogSQLFor(query, "mysql")
}

// GuardCatalogSQLFor blocks CREATE/DROP/ALTER DATABASE (and ALTER DATABASE ... RENAME TO)
// against reserved system catalogs across multi-statement scripts and comments,
// using the dialect-specific SQL lexer ("mysql" or "postgres") so Postgres operators
// like #> / #>> cannot be abused to hide DDL behind a MySQL # comment.
func GuardCatalogSQLFor(query, dialect string) error {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	if dialect == "" {
		dialect = "mysql"
	}
	stmts, err := splitSQLStatementsFor(strings.NewReader(query), dialect)
	if err != nil {
		stmts = []string{query}
	}
	for _, raw := range stmts {
		stmt := stripLeadingSQLNoise(raw)
		if stmt == "" {
			continue
		}
		for _, re := range []*regexp.Regexp{dropDatabaseRE, createDatabaseRE} {
			if m := re.FindStringSubmatch(stmt); len(m) >= 2 {
				if err := RejectSystemDatabase(m[1]); err != nil {
					return err
				}
			}
		}
		if m := alterDatabaseRE.FindStringSubmatch(stmt); len(m) >= 2 {
			if err := RejectSystemDatabase(m[1]); err != nil {
				return err
			}
			// Only inspect RENAME TO when this statement is actually ALTER DATABASE/SCHEMA.
			if rm := renameToRE.FindStringSubmatch(stmt); len(rm) >= 2 {
				if err := RejectSystemDatabase(rm[1]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// PhpMyAdminHideDbPattern is a PMA hide_db regex matching SystemDatabases.
func PhpMyAdminHideDbPattern() string {
	parts := make([]string, 0, len(SystemDatabases))
	for _, name := range SystemDatabases {
		parts = append(parts, regexp.QuoteMeta(name))
	}
	return "^(?:" + strings.Join(parts, "|") + ")$"
}

func normalizeCatalogName(name string) string {
	name = strings.TrimSpace(name)
	if m := identPattern.FindStringSubmatch(name); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	name = strings.Trim(name, "`\"'[]")
	return strings.ToLower(strings.TrimSpace(name))
}
