package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
)

// interactiveShellBootstrap configures readline completion, prefix history
// search, persistent history, colored aliases, and a fast git-aware prompt
// before exec'ing interactive bash (or falling back cleanly to POSIX sh).
const interactiveShellBootstrap = `
_sld_uid="$(id -u 2>/dev/null || echo 0)"
_sld_inputrc="/tmp/.sld-inputrc-${_sld_uid}-$$"
_sld_bashrc="/tmp/.sld-bashrc-${_sld_uid}-$$"
export HISTFILE="/tmp/.sld-shell-history-${_sld_uid}"
export INPUTRC="${_sld_inputrc}"
trap 'rm -f "${_sld_inputrc}" "${_sld_bashrc}"' EXIT

cat > "${_sld_inputrc}" <<'SLD_INPUTRC'
set completion-ignore-case on
set completion-map-case on
set show-all-if-ambiguous on
set show-all-if-unmodified on
set colored-stats on
set colored-completion-prefix on
set mark-symlinked-directories on
set match-hidden-files off
set page-completions off
set completion-query-items 150
"\e[A": history-search-backward
"\e[B": history-search-forward
"\e[1;5C": forward-word
"\e[1;5D": backward-word
SLD_INPUTRC

if command -v bash >/dev/null 2>&1; then
cat > "${_sld_bashrc}" <<'SLD_BASHRC'
[ -r /etc/bash.bashrc ] && . /etc/bash.bashrc 2>/dev/null
[ -r /usr/share/bash-completion/bash_completion ] && . /usr/share/bash-completion/bash_completion 2>/dev/null
[ -r /etc/bash_completion ] && . /etc/bash_completion 2>/dev/null

export HISTFILE="/tmp/.sld-shell-history-$(id -u 2>/dev/null || echo 0)"
export HISTSIZE=2000
export HISTFILESIZE=4000
export HISTCONTROL=ignoreboth:erasedups
export INPUTRC="/tmp/.sld-inputrc-$(id -u 2>/dev/null || echo 0)"
export LS_COLORS='rs=0:di=01;34:ln=01;36:mh=00:pi=33:so=01;35:do=01;35:bd=01;33:cd=01;33:or=01;31:mi=00:su=37;41:sg=30;43:ca=00:tw=01;34:ow=01;34:st=01;34:ex=01;32:*.tar=01;31:*.tgz=01;31:*.zip=01;31:*.gz=01;31:*.bz2=01;31:*.xz=01;31:*.zst=01;31:*.jpg=01;35:*.jpeg=01;35:*.png=01;35:*.gif=01;35:*.webp=01;35:*.svg=01;35:*.mp4=01;35:*.mp3=00;36:*.log=00;90'
shopt -s histappend checkwinsize cdspell dirspell 2>/dev/null || true

__sld_git_branch() {
  local head=""
  if [ -f .git/HEAD ]; then
    read -r head < .git/HEAD 2>/dev/null || return
  elif [ -f /app/.git/HEAD ]; then
    read -r head < /app/.git/HEAD 2>/dev/null || return
  else
    return
  fi
  case "$head" in
    ref:\ refs/heads/*) printf ' \001\033[35m\002(%s)\001\033[0m\002' "${head#ref: refs/heads/}" ;;
    *) [ -n "$head" ] && printf ' \001\033[35m\002(%s)\001\033[0m\002' "${head:0:7}" ;;
  esac
}

__sld_prompt_cmd() {
  local rc=$?
  history -a 2>/dev/null || true
  local sym_color='\[\e[32m\]'
  [ "$rc" -ne 0 ] && sym_color='\[\e[31m\]'
  local proj="${SLD_SHELL_PROJECT:-app}"
  local svc="${SLD_SHELL_SERVICE:-shell}"
  PS1="\[\e[1;36m\]${proj}\[\e[90m\]:\[\e[34m\]${svc}\[\e[0m\] \[\e[1;32m\]\w\[\e[0m\]\$(__sld_git_branch)\n${sym_color}❯\[\e[0m\] "
}
PROMPT_COMMAND=__sld_prompt_cmd

if ls --color=auto /dev/null >/dev/null 2>&1; then
  alias ls='ls --color=auto'
  alias ll='ls -alFh --color=auto'
  alias la='ls -A --color=auto'
else
  alias ll='ls -al'
  alias la='ls -A'
fi
if grep --color=auto '' /dev/null >/dev/null 2>&1; then
  alias grep='grep --color=auto'
fi
alias pa='php artisan'
alias pat='DB_DATABASE=testing DATABASE_URL= DB_URL= APP_CONFIG_CACHE=/tmp/sld-phpunit-no-config-cache.php php artisan test'
alias gs='git status -sb'
alias gl='git log --oneline -15'
alias gd='git diff --stat'
SLD_BASHRC
exec bash --rcfile "${_sld_bashrc}" -i
else
export PS1="${SLD_SHELL_PROJECT:-app}:${SLD_SHELL_SERVICE:-shell} \w \$ "
exec sh -i
fi
`

func sanitizeShellLabel(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return b.String()
}

// ShellSuggestion is an intelligent command completion item surfaced in WebShell.
type ShellSuggestion struct {
	Command     string `json:"command"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Category    string `json:"category"`
	InsertOnly  bool   `json:"insert_only,omitempty"`
}

type artisanCacheEntry struct {
	fetchedAt time.Time
	items     []ShellSuggestion
}

var (
	artisanCacheMu sync.Mutex
	artisanCache   = map[string]artisanCacheEntry{}
)

// handleShellSuggestions inspects the project workspace and active container
// to return stack-aware, project-specific IntelliSense commands:
// GET /api/v2/projects/{id}/shell/suggestions?container=<name>
func (s *Server) handleShellSuggestions(w http.ResponseWriter, r *http.Request) {
	proj, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	id, err := s.opts.Env.ProjectIdentity(proj.Root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	containers, _ := s.opts.Engine.ListProjectContainers(r.Context(), id.ID)
	requested := strings.TrimSpace(r.URL.Query().Get("container"))
	target, _ := pickShellContainer(containers, requested)

	serviceName := ""
	containerName := ""
	if target != nil {
		serviceName = target.Service
		containerName = target.Name
	}

	projName := proj.Name
	if projName == "" {
		projName = filepath.Base(proj.Root)
	}
	suggestions := s.collectShellSuggestions(r.Context(), id.ID, proj.Root, target)
	writeJSON(w, http.StatusOK, map[string]any{
		"project":     projName,
		"container":   containerName,
		"service":     serviceName,
		"suggestions": suggestions,
	})
}

func (s *Server) collectShellSuggestions(ctx context.Context, projectID, root string, target *reconcile.ActualContainer) []ShellSuggestion {
	seen := map[string]bool{}
	var out []ShellSuggestion
	add := func(item ShellSuggestion) {
		key := strings.TrimSpace(item.Command)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, item)
	}

	svc := ""
	if target != nil {
		svc = strings.ToLower(target.Service)
	}

	cfg, _, _ := v2.LoadProjectConfig(root)

	// Sidecar-specific suggestions when shelled into db, redis, or nginx containers.
	if svc == "db" || svc == "mysql" || svc == "mariadb" || svc == "postgres" || svc == "postgresql" {
		dbType := svc
		if dbType == "db" && cfg != nil && cfg.Services.Database.Type != "" {
			dbType = strings.ToLower(cfg.Services.Database.Type)
		}
		if dbType == "postgres" || dbType == "postgresql" {
			add(ShellSuggestion{Command: `psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"`, Label: "psql (project DB)", Description: "Open interactive PostgreSQL shell on this project's database", Category: "database"})
			add(ShellSuggestion{Command: `psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "\dt"`, Label: "List tables (\\dt)", Description: "List all tables in the project database", Category: "database"})
			add(ShellSuggestion{Command: `psql -U "$POSTGRES_USER" -d postgres -c "\l"`, Label: "List databases (\\l)", Description: "List all databases on this Postgres server", Category: "database"})
		} else {
			add(ShellSuggestion{Command: `cli=mysql; command -v mariadb >/dev/null 2>&1 && cli=mariadb; "$cli" -u root -p"${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}" "${MYSQL_DATABASE:-$MARIADB_DATABASE}"`, Label: "MySQL/MariaDB shell", Description: "Open interactive SQL prompt on this project's database", Category: "database"})
			add(ShellSuggestion{Command: `cli=mysql; command -v mariadb >/dev/null 2>&1 && cli=mariadb; "$cli" -u root -p"${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}" -e "SHOW DATABASES;"`, Label: "Show databases", Description: "List all databases on this server", Category: "database"})
			add(ShellSuggestion{Command: `cli=mysql; command -v mariadb >/dev/null 2>&1 && cli=mariadb; "$cli" -u root -p"${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}" "${MYSQL_DATABASE:-$MARIADB_DATABASE}" -e "SHOW TABLES;"`, Label: "Show tables", Description: "List all tables in the project database", Category: "database"})
		}
		add(ShellSuggestion{Command: "env | sort", Label: "Show environment", Description: "Print container environment variables", Category: "system"})
		return out
	}
	if svc == "redis" || svc == "valkey" {
		add(ShellSuggestion{Command: "redis-cli", Label: "redis-cli", Description: "Open interactive Redis prompt", Category: "redis"})
		add(ShellSuggestion{Command: "redis-cli MONITOR", Label: "Monitor commands", Description: "Stream every Redis command in real time", Category: "redis"})
		add(ShellSuggestion{Command: "redis-cli DBSIZE", Label: "Key count", Description: "Show number of keys in current Redis DB", Category: "redis"})
		add(ShellSuggestion{Command: "redis-cli INFO stats", Label: "Redis stats", Description: "Inspect throughput, hits, misses, and evictions", Category: "redis"})
		add(ShellSuggestion{Command: "redis-cli FLUSHDB", Label: "Flush current DB", Description: "Delete all keys in the selected Redis database", Category: "redis", InsertOnly: true})
		return out
	}
	if svc == "nginx" || svc == "caddy" {
		add(ShellSuggestion{Command: "nginx -t", Label: "Test Nginx config", Description: "Validate nginx configuration syntax", Category: "nginx"})
		add(ShellSuggestion{Command: "nginx -s reload", Label: "Reload Nginx", Description: "Gracefully reload nginx configuration", Category: "nginx"})
		add(ShellSuggestion{Command: "cat /etc/nginx/conf.d/default.conf", Label: "View vhost config", Description: "Inspect active site nginx server block", Category: "nginx"})
		return out
	}

	// 1. Custom tasks configured in .sld/config.yaml
	if cfg != nil {
		for _, t := range cfg.Tasks {
			desc := t.Description
			if desc == "" {
				desc = "Configured task in .sld/config.yaml"
			}
			add(ShellSuggestion{
				Command:     t.Command,
				Label:       t.Name,
				Description: desc,
				Category:    "task",
			})
		}
	}

	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	}

	// 2. Laravel / PHP
	if exists("artisan") {
		add(ShellSuggestion{
			Command:     "DB_DATABASE=testing DATABASE_URL= DB_URL= APP_CONFIG_CACHE=/tmp/sld-phpunit-no-config-cache.php php artisan test",
			Label:       "artisan test (isolated)",
			Description: "Run Laravel test suite safely against the isolated testing database",
			Category:    "artisan",
		})
		add(ShellSuggestion{Command: "php artisan tinker", Label: "artisan tinker", Description: "Interactive Laravel REPL", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan migrate", Label: "artisan migrate", Description: "Run pending database migrations", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan migrate:status", Label: "artisan migrate:status", Description: "Check which migrations have run", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan optimize:clear", Label: "artisan optimize:clear", Description: "Clear config, route, view, event, and app caches", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan route:list", Label: "artisan route:list", Description: "List all registered HTTP routes", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan about", Label: "artisan about", Description: "Show Laravel environment, cache, and driver status", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan queue:work --tries=3", Label: "artisan queue:work", Description: "Process queued jobs interactively", Category: "artisan"})
		add(ShellSuggestion{Command: "php artisan make:model ", Label: "artisan make:model <Name>", Description: "Generate an Eloquent model (add -mfsc for migration/factory/seeder/controller)", Category: "artisan", InsertOnly: true})
		add(ShellSuggestion{Command: "php artisan make:migration ", Label: "artisan make:migration <name>", Description: "Create a new database migration file", Category: "artisan", InsertOnly: true})
		add(ShellSuggestion{Command: "php artisan make:controller ", Label: "artisan make:controller <Name>", Description: "Create a new HTTP controller class", Category: "artisan", InsertOnly: true})
		add(ShellSuggestion{Command: "php artisan db:seed", Label: "artisan db:seed", Description: "Run database seeders", Category: "artisan"})

		// Discover live custom & package Artisan commands from the running container (cached 60s).
		if target != nil && target.State == "running" {
			for _, item := range s.discoverArtisanCommands(ctx, projectID, root, target) {
				add(item)
			}
		}
	}

	if exists("composer.json") {
		for _, item := range parseComposerScripts(filepath.Join(root, "composer.json")) {
			add(item)
		}
		add(ShellSuggestion{Command: "composer install", Label: "composer install", Description: "Install PHP dependencies from composer.lock", Category: "composer"})
		add(ShellSuggestion{Command: "composer dump-autoload", Label: "composer dump-autoload", Description: "Regenerate Composer PSR-4 autoloader", Category: "composer"})
		add(ShellSuggestion{Command: "composer require ", Label: "composer require <pkg>", Description: "Install a new Composer package", Category: "composer", InsertOnly: true})
	}

	// 3. Node / Frontend (package.json)
	if exists("package.json") {
		pm := detectNodePM(root)
		for _, item := range parsePackageJSONScripts(filepath.Join(root, "package.json"), pm) {
			add(item)
		}
		add(ShellSuggestion{Command: pm + " install", Label: pm + " install", Description: "Install JavaScript dependencies", Category: "npm"})
	}

	// 4. Ruby / Rails
	if exists("bin/rails") || exists("Gemfile") {
		if exists("bin/rails") {
			add(ShellSuggestion{Command: "bin/rails console", Label: "rails console", Description: "Interactive Rails IRB console", Category: "rails"})
			add(ShellSuggestion{Command: "bin/rails db:migrate", Label: "rails db:migrate", Description: "Run pending ActiveRecord migrations", Category: "rails"})
			add(ShellSuggestion{Command: "bin/rails db:migrate:status", Label: "rails db:migrate:status", Description: "Show migration status", Category: "rails"})
			add(ShellSuggestion{Command: "bin/rails routes", Label: "rails routes", Description: "List all Rails routes", Category: "rails"})
			add(ShellSuggestion{Command: "bin/rails test", Label: "rails test", Description: "Run Minitest suite", Category: "rails"})
			add(ShellSuggestion{Command: "bin/rails generate ", Label: "rails generate <type> <Name>", Description: "Generate model, controller, or migration", Category: "rails", InsertOnly: true})
			add(ShellSuggestion{Command: "bin/rails db:seed", Label: "rails db:seed", Description: "Seed database from db/seeds.rb", Category: "rails"})
		}
		if exists("spec") {
			add(ShellSuggestion{Command: "bundle exec rspec", Label: "rspec", Description: "Run RSpec test suite", Category: "rails"})
		}
		add(ShellSuggestion{Command: "bundle install", Label: "bundle install", Description: "Install Ruby gems from Gemfile", Category: "rails"})
	}

	// 5. Python / Django / FastAPI
	if exists("manage.py") {
		add(ShellSuggestion{Command: "python manage.py shell", Label: "django shell", Description: "Open interactive Django shell", Category: "python"})
		add(ShellSuggestion{Command: "python manage.py migrate", Label: "django migrate", Description: "Apply Django database migrations", Category: "python"})
		add(ShellSuggestion{Command: "python manage.py makemigrations", Label: "django makemigrations", Description: "Create migrations for model changes", Category: "python"})
		add(ShellSuggestion{Command: "python manage.py test", Label: "django test", Description: "Run Django test suite", Category: "python"})
	}
	if exists("pyproject.toml") || exists("requirements.txt") {
		add(ShellSuggestion{Command: "pytest", Label: "pytest", Description: "Run Python tests with pytest", Category: "python"})
	}

	// 6. Go
	if exists("go.mod") {
		add(ShellSuggestion{Command: "go test ./...", Label: "go test ./...", Description: "Run all Go package tests", Category: "go"})
		add(ShellSuggestion{Command: "go vet ./...", Label: "go vet ./...", Description: "Run Go static analyzer", Category: "go"})
		add(ShellSuggestion{Command: "go mod tidy", Label: "go mod tidy", Description: "Clean up go.mod and go.sum", Category: "go"})
	}

	// 7. Makefile targets
	if exists("Makefile") {
		for _, item := range parseMakefileTargets(filepath.Join(root, "Makefile")) {
			add(item)
		}
	}

	// 8. Git & System diagnostics
	if exists(".git") {
		add(ShellSuggestion{Command: "git status -sb", Label: "git status", Description: "Short working tree and branch status", Category: "git"})
		add(ShellSuggestion{Command: "git log --oneline -15", Label: "git log", Description: "Show last 15 commits", Category: "git"})
		add(ShellSuggestion{Command: "git diff --stat", Label: "git diff --stat", Description: "Summarize unstaged file changes", Category: "git"})
	}
	add(ShellSuggestion{Command: "ls -la", Label: "ls -la", Description: "List directory contents with permissions", Category: "system"})
	add(ShellSuggestion{Command: "env | sort", Label: "env | sort", Description: "Inspect sorted container environment variables", Category: "system"})
	add(ShellSuggestion{Command: "ps aux", Label: "ps aux", Description: "Show running processes in this container", Category: "system"})

	return out
}

func (s *Server) discoverArtisanCommands(ctx context.Context, projectID, root string, target *reconcile.ActualContainer) []ShellSuggestion {
	artisanCacheMu.Lock()
	if entry, ok := artisanCache[projectID]; ok && time.Since(entry.fetchedAt) < 60*time.Second {
		items := append([]ShellSuggestion(nil), entry.items...)
		artisanCacheMu.Unlock()
		return items
	}
	artisanCacheMu.Unlock()

	execer, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		return nil
	}
	ectx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	var stdout bytes.Buffer
	opts := docker.ExecOptions{
		Cmd:    []string{"php", "artisan", "list", "--format=json", "--no-ansi"},
		Stdout: &stdout,
		Stderr: bytes.NewBuffer(nil),
	}
	if runsAsOwner(target) {
		opts.User = projectOwner(root)
		opts.Env = []string{"HOME=/tmp"}
	}
	exitCode, err := execer.Exec(ectx, target.ID, opts)
	if err != nil || exitCode != 0 || stdout.Len() == 0 {
		return nil
	}

	var parsed struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return nil
	}

	items := make([]ShellSuggestion, 0, len(parsed.Commands))
	for _, c := range parsed.Commands {
		if c.Hidden || c.Name == "" || strings.HasPrefix(c.Name, "_") {
			continue
		}
		insertOnly := strings.HasPrefix(c.Name, "make:") || strings.HasPrefix(c.Name, "db:wipe") || strings.HasPrefix(c.Name, "migrate:fresh")
		cmd := "php artisan " + c.Name
		if strings.HasPrefix(c.Name, "make:") {
			cmd += " "
		}
		items = append(items, ShellSuggestion{
			Command:     cmd,
			Label:       "artisan " + c.Name,
			Description: c.Description,
			Category:    "artisan",
			InsertOnly:  insertOnly,
		})
	}

	artisanCacheMu.Lock()
	artisanCache[projectID] = artisanCacheEntry{fetchedAt: time.Now(), items: items}
	artisanCacheMu.Unlock()
	return items
}

func detectNodePM(root string) string {
	for _, pair := range [][2]string{
		{"pnpm-lock.yaml", "pnpm"},
		{"yarn.lock", "yarn"},
		{"bun.lockb", "bun"},
		{"bun.lock", "bun"},
	} {
		if _, err := os.Stat(filepath.Join(root, pair[0])); err == nil {
			return pair[1]
		}
	}
	return "npm"
}

func parsePackageJSONScripts(path, pm string) []ShellSuggestion {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil || len(pkg.Scripts) == 0 {
		return nil
	}
	names := make([]string, 0, len(pkg.Scripts))
	for name := range pkg.Scripts {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ShellSuggestion, 0, len(names))
	for _, name := range names {
		runPrefix := pm + " run "
		if pm == "yarn" {
			runPrefix = "yarn "
		}
		out = append(out, ShellSuggestion{
			Command:     runPrefix + name,
			Label:       pm + " " + name,
			Description: pkg.Scripts[name],
			Category:    "npm",
		})
	}
	return out
}

func parseComposerScripts(path string) []ShellSuggestion {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Scripts) == 0 {
		return nil
	}
	names := make([]string, 0, len(doc.Scripts))
	for name := range doc.Scripts {
		// Skip internal Composer lifecycle hooks
		if strings.HasPrefix(name, "post-") || strings.HasPrefix(name, "pre-") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ShellSuggestion, 0, len(names))
	for _, name := range names {
		desc := "composer.json script"
		switch v := doc.Scripts[name].(type) {
		case string:
			desc = v
		case []any:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				desc = strings.Join(parts, " && ")
			}
		}
		out = append(out, ShellSuggestion{
			Command:     "composer " + name,
			Label:       "composer " + name,
			Description: desc,
			Category:    "composer",
		})
	}
	return out
}

var makeTargetRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]*):(?:\s|$)`)

func parseMakefileTargets(path string) []ShellSuggestion {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []ShellSuggestion
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if m := makeTargetRe.FindStringSubmatch(line); len(m) == 2 {
			target := m[1]
			if strings.HasPrefix(target, ".") || seen[target] {
				continue
			}
			seen[target] = true
			out = append(out, ShellSuggestion{
				Command:     "make " + target,
				Label:       "make " + target,
				Description: "Makefile target",
				Category:    "make",
			})
			if len(out) >= 25 {
				break
			}
		}
	}
	return out
}
