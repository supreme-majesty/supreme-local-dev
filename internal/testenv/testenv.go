package testenv

// Laravel / PHPUnit / Pest test database isolation.
//
// SLD injects DB_DATABASE=<project>_db and DATABASE_URL=mysql://.../<project>_db
// into app containers so web requests work out of the box. However, Laravel's
// default phpunit.xml defines <env name="DB_DATABASE" value="testing"/> WITHOUT
// force="true", so PHPUnit will not override OS-level container env vars — causing
// RefreshDatabase to wipe the primary development database.
//
// This package detects PHP test invocations (artisan test, phpunit, pest,
// composer test) and wraps them with `env -u DATABASE_URL -u DB_URL` plus the
// resolved test database (`testing` by default, or the project's explicit
// .env.testing / phpunit.xml / caller override).

import (
	"encoding/xml"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	DefaultTestingDB = "testing"
	// DisabledConfigCachePath points Laravel's APP_CONFIG_CACHE at a
	// non-existent path during test runs so a cached bootstrap/cache/config.php
	// (e.g. from `php artisan optimize`) cannot override DB_DATABASE=testing
	// without deleting the developer's web config cache.
	DisabledConfigCachePath = "/tmp/sld-phpunit-no-config-cache.php"
)

// Config is the resolved test database configuration for a PHP project.
type Config struct {
	DBConnection string
	DBDatabase   string
	DatabaseURL  string
	Source       string // "caller" | ".env.testing" | "phpunit.xml" | "phpunit.xml.dist" | "default"
}

// IsPHPTestCommand reports whether an argv slice invokes Laravel Artisan test,
// PHPUnit, Pest, or `composer test`.
func IsPHPTestCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	// Skip leading KEY=VAL env assignments or `env` wrapper.
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "env" {
			i++
			for i < len(args) && (strings.HasPrefix(args[i], "-") || isEnvAssign(args[i])) {
				if args[i] == "-u" && i+1 < len(args) {
					i += 2
					continue
				}
				i++
			}
			continue
		}
		if isEnvAssign(tok) {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	cmd := path.Base(strings.ReplaceAll(args[i], `\`, "/"))
	rest := args[i+1:]

	switch cmd {
	case "phpunit", "pest":
		return true
	case "artisan":
		return len(rest) > 0 && rest[0] == "test"
	case "composer":
		if len(rest) == 0 {
			return false
		}
		if rest[0] == "test" {
			return true
		}
		if (rest[0] == "run" || rest[0] == "run-script") && len(rest) > 1 && rest[1] == "test" {
			return true
		}
		return false
	case "php":
		// Skip PHP flags like -d memory_limit=1G before the script argument.
		j := 0
		for j < len(rest) && strings.HasPrefix(rest[j], "-") {
			if (rest[j] == "-d" || rest[j] == "-c") && j+1 < len(rest) {
				j += 2
				continue
			}
			j++
		}
		if j >= len(rest) {
			return false
		}
		script := path.Base(strings.ReplaceAll(rest[j], `\`, "/"))
		switch script {
		case "phpunit", "pest":
			return true
		case "artisan":
			return j+1 < len(rest) && rest[j+1] == "test"
		}
	}
	return false
}

// IsShellPHPTestCommand reports whether a shell command string (executed via
// `sh -c`) invokes a PHP/Laravel test runner.
func IsShellPHPTestCommand(shellCmd string) bool {
	for _, seg := range splitShellSegments(shellCmd) {
		fields := strings.Fields(seg)
		if IsPHPTestCommand(fields) {
			return true
		}
	}
	return false
}

// ResolvePHPTestConfig determines the safe test database settings for
// projectRoot by checking (in order):
//  1. Explicit caller env overrides (e.g. DB_DATABASE=custom)
//  2. <projectRoot>/.env.testing
//  3. <projectRoot>/phpunit.xml (then phpunit.xml.dist)
//  4. Default: DB_DATABASE="testing"
func ResolvePHPTestConfig(projectRoot string, callerEnv []string) Config {
	callerMap := parseEnvSlice(callerEnv)
	if v, ok := callerMap["DB_DATABASE"]; ok && v != "" {
		return Config{
			DBConnection: callerMap["DB_CONNECTION"],
			DBDatabase:   v,
			DatabaseURL:  firstNonEmpty(callerMap["DATABASE_URL"], callerMap["DB_URL"]),
			Source:       "caller",
		}
	}

	if projectRoot != "" {
		if raw, err := os.ReadFile(filepath.Join(projectRoot, ".env.testing")); err == nil {
			m := parseDotEnv(string(raw))
			db := m["DB_DATABASE"]
			conn := m["DB_CONNECTION"]
			dbURL := firstNonEmpty(m["DATABASE_URL"], m["DB_URL"])
			if db != "" || conn != "" || dbURL != "" {
				if db == "" && dbURL == "" {
					if conn == "sqlite" {
						db = ":memory:"
					} else {
						db = DefaultTestingDB
					}
				}
				return Config{
					DBConnection: conn,
					DBDatabase:   db,
					DatabaseURL:  dbURL,
					Source:       ".env.testing",
				}
			}
		}

		for _, xmlName := range []string{"phpunit.xml", "phpunit.xml.dist"} {
			if cfg, ok := parsePHPUnitXML(filepath.Join(projectRoot, xmlName)); ok {
				cfg.Source = xmlName
				return cfg
			}
		}
	}

	return Config{
		DBDatabase: DefaultTestingDB,
		Source:     "default",
	}
}

// WrapExecCommand wraps a PHP test argv command with `env -u DATABASE_URL -u DB_URL`
// and isolated DB_DATABASE / APP_ENV variables so container-injected production
// DB vars can never leak into PHPUnit/Pest. Non-test commands are returned unchanged.
func WrapExecCommand(projectRoot string, cmd []string, callerEnv []string) ([]string, bool, string) {
	if !IsPHPTestCommand(cmd) {
		return cmd, false, ""
	}
	cfg := ResolvePHPTestConfig(projectRoot, callerEnv)
	wrapped := []string{"env", "-u", "DATABASE_URL", "-u", "DB_URL"}

	if _, hasAppEnv := parseEnvSlice(callerEnv)["APP_ENV"]; !hasAppEnv {
		wrapped = append(wrapped, "APP_ENV=testing")
	}
	if _, hasCfgCache := parseEnvSlice(callerEnv)["APP_CONFIG_CACHE"]; !hasCfgCache {
		wrapped = append(wrapped, "APP_CONFIG_CACHE="+DisabledConfigCachePath)
	}
	if cfg.DBConnection != "" {
		wrapped = append(wrapped, "DB_CONNECTION="+cfg.DBConnection)
	}
	if cfg.DBDatabase != "" {
		wrapped = append(wrapped, "DB_DATABASE="+cfg.DBDatabase)
	}
	if cfg.DatabaseURL != "" {
		wrapped = append(wrapped, "DATABASE_URL="+cfg.DatabaseURL)
	}
	wrapped = append(wrapped, cmd...)

	summary := formatSummary(cfg)
	return wrapped, true, summary
}

// WrapShellCommand wraps a `sh -c` shell command string when it runs PHP tests.
// If the user already wrote an inline `DB_DATABASE=...` assignment in the shell
// command, that explicit override is preserved.
func WrapShellCommand(projectRoot string, shellCmd string) (string, bool, string) {
	if !IsShellPHPTestCommand(shellCmd) {
		return shellCmd, false, ""
	}
	inline := extractInlineEnv(shellCmd)
	var callerEnv []string
	for k, v := range inline {
		callerEnv = append(callerEnv, k+"="+v)
	}
	cfg := ResolvePHPTestConfig(projectRoot, callerEnv)

	var parts []string
	parts = append(parts, "unset DATABASE_URL DB_URL")
	if _, ok := inline["APP_ENV"]; !ok {
		parts = append(parts, "export APP_ENV=testing")
	}
	if _, ok := inline["APP_CONFIG_CACHE"]; !ok {
		parts = append(parts, "export APP_CONFIG_CACHE="+shellQuote(DisabledConfigCachePath))
	}
	if cfg.DBConnection != "" {
		if _, ok := inline["DB_CONNECTION"]; !ok {
			parts = append(parts, "export DB_CONNECTION="+shellQuote(cfg.DBConnection))
		}
	}
	if cfg.DBDatabase != "" {
		if _, ok := inline["DB_DATABASE"]; !ok {
			parts = append(parts, "export DB_DATABASE="+shellQuote(cfg.DBDatabase))
		}
	}
	if cfg.DatabaseURL != "" {
		if _, ok := inline["DATABASE_URL"]; !ok {
			parts = append(parts, "export DATABASE_URL="+shellQuote(cfg.DatabaseURL))
		}
	}
	return strings.Join(parts, "; ") + "; " + shellCmd, true, formatSummary(cfg)
}

func formatSummary(cfg Config) string {
	var bits []string
	if cfg.DBConnection != "" {
		bits = append(bits, "DB_CONNECTION="+cfg.DBConnection)
	}
	if cfg.DBDatabase != "" {
		bits = append(bits, "DB_DATABASE="+cfg.DBDatabase)
	}
	if cfg.DatabaseURL == "" {
		bits = append(bits, "unset DATABASE_URL, DB_URL")
	}
	return fmt.Sprintf("%s (from %s)", strings.Join(bits, ", "), cfg.Source)
}

type phpunitXMLDoc struct {
	PHP struct {
		Env []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"env"`
		Server []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"server"`
	} `xml:"php"`
}

func parsePHPUnitXML(path string) (Config, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, false
	}
	var doc phpunitXMLDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return Config{}, false
	}
	vals := map[string]string{}
	for _, s := range doc.PHP.Server {
		if s.Name != "" {
			vals[s.Name] = s.Value
		}
	}
	for _, e := range doc.PHP.Env {
		if e.Name != "" {
			vals[e.Name] = e.Value
		}
	}
	conn := strings.TrimSpace(vals["DB_CONNECTION"])
	db := strings.TrimSpace(vals["DB_DATABASE"])
	dbURL := firstNonEmpty(strings.TrimSpace(vals["DATABASE_URL"]), strings.TrimSpace(vals["DB_URL"]))
	if conn == "" && db == "" && dbURL == "" {
		return Config{}, false
	}
	if db == "" && dbURL == "" {
		if conn == "sqlite" {
			db = ":memory:"
		} else {
			db = DefaultTestingDB
		}
	}
	return Config{
		DBConnection: conn,
		DBDatabase:   db,
		DatabaseURL:  dbURL,
	}, true
}

func parseDotEnv(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	return out
}

func parseEnvSlice(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func extractInlineEnv(shellCmd string) map[string]string {
	out := map[string]string{}
	for _, tok := range strings.Fields(shellCmd) {
		if !isEnvAssign(tok) {
			break
		}
		k, v, _ := strings.Cut(tok, "=")
		out[k] = strings.Trim(v, `"'`)
	}
	return out
}

func isEnvAssign(tok string) bool {
	k, _, ok := strings.Cut(tok, "=")
	if !ok || k == "" {
		return false
	}
	for i, r := range k {
		if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func splitShellSegments(s string) []string {
	var segs []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == ';' {
			segs = append(segs, cur.String())
			cur.Reset()
			continue
		}
		if i+1 < len(s) && ((s[i] == '&' && s[i+1] == '&') || (s[i] == '|' && s[i+1] == '|')) {
			segs = append(segs, cur.String())
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(s[i])
	}
	if cur.Len() > 0 {
		segs = append(segs, cur.String())
	}
	return segs
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

