package services

import "strings"

// quoteMy quotes a MySQL/MariaDB identifier (database, table or column name),
// doubling any backtick inside it, so names containing quotes or spaces work
// and cannot end the identifier early.
func quoteMy(ident string) string {
	return "`" + strings.ReplaceAll(ident, "`", "``") + "`"
}

// quotePG quotes a PostgreSQL identifier, doubling any double quote inside it.
func quotePG(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

// returnsRows reports whether a statement produces a result set, looking past
// leading whitespace, comments and parentheses (so "WITH …", "(SELECT …)",
// "-- note\nSELECT …", "INSERT … RETURNING …", and "CALL …" are recognised).
func returnsRows(query string) bool {
	s := stripLeadingSQLNoise(query)
	if s == "" {
		return false
	}
	word := strings.ToUpper(s)
	if i := strings.IndexAny(word, " \t\r\n(;"); i >= 0 {
		word = word[:i]
	}
	switch word {
	case "SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "VALUES", "TABLE", "PRAGMA", "ANALYZE", "CHECK", "CHECKSUM", "OPTIMIZE", "REPAIR", "CALL":
		return true
	case "INSERT", "UPDATE", "DELETE", "MERGE":
		return hasTopLevelKeyword(s, "RETURNING")
	case "WITH":
		// WITH ... INSERT/UPDATE/DELETE without RETURNING is DML (returns RowsAffected, not rows).
		mainKw := cteMainKeyword(s)
		if mainKw == "INSERT" || mainKw == "UPDATE" || mainKw == "DELETE" || mainKw == "MERGE" {
			return hasTopLevelKeyword(s, "RETURNING")
		}
		return true
	}
	return false
}

// stripLeadingSQLNoise trims whitespace, comments, and leading '(' while
// unwrapping MySQL conditional comments /*!50000 ... */.
func stripLeadingSQLNoise(query string) string {
	s := query
	for {
		s = strings.TrimLeft(s, " \t\r\n(")
		switch {
		case strings.HasPrefix(s, "--"), strings.HasPrefix(s, "#"):
			i := strings.IndexByte(s, '\n')
			if i < 0 {
				return ""
			}
			s = s[i+1:]
		case strings.HasPrefix(s, "/*!"):
			// Skip /*!digits prefix so inner SQL keyword is inspected.
			j := 3
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			s = s[j:]
		case strings.HasPrefix(s, "/*"):
			i := strings.Index(s, "*/")
			if i < 0 {
				return ""
			}
			s = s[i+2:]
		default:
			return s
		}
	}
}

// hasTopLevelKeyword reports whether kw appears as a standalone keyword at
// parenthesis depth 0 outside quotes and comments.
func hasTopLevelKeyword(sqlText, kw string) bool {
	tokens := topLevelSQLWords(sqlText)
	for _, tok := range tokens {
		if strings.EqualFold(tok, kw) {
			return true
		}
	}
	return false
}

// cteMainKeyword finds the main statement keyword following a WITH (...) CTE header.
func cteMainKeyword(sqlText string) string {
	tokens := topLevelSQLWords(sqlText)
	for i := 1; i < len(tokens); i++ {
		switch strings.ToUpper(tokens[i]) {
		case "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "VALUES":
			return strings.ToUpper(tokens[i])
		}
	}
	return ""
}

// topLevelSQLWords extracts unquoted identifier/keyword words at parenthesis depth 0.
func topLevelSQLWords(s string) []string {
	var words []string
	depth := 0
	inSingle, inDouble, inBacktick := false, false, false
	i, n := 0, len(s)
	for i < n {
		ch := s[i]
		if inSingle {
			if ch == '\\' && i+1 < n {
				i += 2
				continue
			}
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i += 2
					continue
				}
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i += 2
					continue
				}
				inDouble = false
			}
			i++
			continue
		}
		if inBacktick {
			if ch == '`' {
				inBacktick = false
			}
			i++
			continue
		}
		if ch == '\'' {
			inSingle = true
			i++
			continue
		}
		if ch == '"' {
			inDouble = true
			i++
			continue
		}
		if ch == '`' {
			inBacktick = true
			i++
			continue
		}
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			nl := strings.IndexByte(s[i:], '\n')
			if nl < 0 {
				break
			}
			i += nl + 1
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		if ch == '(' {
			depth++
			i++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			i++
			continue
		}
		if depth == 0 && ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_') {
			j := i + 1
			for j < n && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= '0' && s[j] <= '9') || s[j] == '_') {
				j++
			}
			words = append(words, s[i:j])
			i = j
			continue
		}
		i++
	}
	return words
}

// escapeLike escapes the LIKE wildcards in s, so a search for "50%" or "a_b"
// matches those characters literally. Use with ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
