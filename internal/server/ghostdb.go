package server

// The own database of a ghost clone: named after the clone, created empty by
// its database server, then migrated and seeded once the clone runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// ghostStartTimeout limits starting (which may build images) and seeding.
const ghostStartTimeout = 45 * time.Minute

// useOwnDatabase points the clone's env files at a database named after the
// clone and marks it to be seeded. Compose stacks follow on start.
func (s *Server) useOwnDatabase(ctx context.Context, out io.Writer, target, name string) error {
	ghost := &project.Ghost{Database: project.DefaultDatabaseName(name), Renames: map[string]string{}, Seed: true}
	for _, pattern := range []string{".env", "*/.env", "*/*/.env"} {
		files, _ := filepath.Glob(filepath.Join(globEscape(target), pattern))
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			updated := renameEnvDatabases(string(raw), ghost)
			if updated == string(raw) {
				continue
			}
			if err := s.writeProjectFile(ctx, target, file, []byte(updated)); err != nil {
				return err
			}
			rel, _ := filepath.Rel(target, file)
			fmt.Fprintf(out, "[SLD] %s now uses the clone's own database\n", filepath.ToSlash(rel))
		}
	}
	for _, dir := range laravelDirs(target) {
		files, _ := filepath.Glob(filepath.Join(globEscape(dir), "database", "*.sqlite"))
		for _, file := range files {
			if err := os.Truncate(file, 0); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(out, "[SLD] Database of the clone: %s\n", ghost.Database)
	return s.saveGhost(ctx, target, ghost)
}

// globEscape quotes the characters of dir that filepath.Glob treats specially.
func globEscape(dir string) string {
	if filepath.Separator == '\\' {
		return dir // no escapes on Windows
	}
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(dir)
}

func (s *Server) saveGhost(ctx context.Context, root string, ghost *project.Ghost) error {
	data, err := json.MarshalIndent(ghost, "", "  ")
	if err != nil {
		return err
	}
	return s.writeProjectFile(ctx, root, filepath.Join(root, filepath.FromSlash(project.GhostFile)), append(data, '\n'))
}

// renameEnvDatabases changes the databases an env file names, recording each
// in ghost.Renames. The first one becomes ghost.Database; others (a second
// service's, say) get a name derived from it. SQLite paths are left alone:
// the file is in the clone already.
func renameEnvDatabases(content string, ghost *project.Ghost) string {
	lines := strings.Split(content, "\n")
	for _, urls := range []bool{false, true} { // names first: URLs follow them
		for i, line := range lines {
			key, value, ok := parseEnvLine(line)
			if !ok || value == "" || strings.Contains(value, "$") {
				continue
			}
			renamed := ""
			switch {
			case !urls && key == "DB_DATABASE" && !strings.ContainsAny(value, `/\.:`):
				if renamed = ghost.Renames[value]; renamed == "" {
					renamed = ghost.Database
					if len(ghost.Renames) > 0 {
						renamed = project.DefaultDatabaseName(strings.TrimSuffix(ghost.Database, "_db") + "_" + strings.TrimSuffix(value, "_db"))
					}
					ghost.Renames[value] = renamed
				}
			case urls && (key == "DB_URL" || key == "DATABASE_URL"):
				renamed, _ = orchestrate.RenameDatabaseURL(value, ghost.Renames)
			}
			if renamed != "" && renamed != value {
				at := strings.Index(line, "=")
				lines[i] = line[:at+1] + strings.Replace(line[at+1:], value, renamed, 1)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// laravelDirs are the folders of target that hold a Laravel app.
func laravelDirs(target string) []string {
	var dirs []string
	for _, pattern := range []string{"artisan", "*/artisan", "*/*/artisan"} {
		files, _ := filepath.Glob(filepath.Join(globEscape(target), pattern))
		for _, f := range files {
			dirs = append(dirs, filepath.Dir(f))
		}
	}
	return dirs
}

// prepareLaravelDirs makes a copied Laravel app able to run: its container
// may use another user than the one owning the copy, caches were not copied,
// and a cached config would still hold the original's settings.
func prepareLaravelDirs(out io.Writer, target string) {
	for _, dir := range laravelDirs(target) {
		_ = os.Remove(filepath.Join(dir, "bootstrap", "cache", "config.php"))
		for _, sub := range []string{"bootstrap/cache", "storage/logs", "storage/framework/cache/data", "storage/framework/sessions", "storage/framework/views"} {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o755); err != nil {
				fmt.Fprintf(out, "[SLD] ⚠️  could not create %s: %v\n", sub, err)
			}
		}
		for _, sub := range []string{"bootstrap/cache", "storage"} {
			_ = filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(sub)), func(p string, d fs.DirEntry, err error) error {
				switch {
				case err != nil:
					return nil
				case d.IsDir():
					_ = os.Chmod(p, 0o777)
				case d.Type().IsRegular() && filepath.Ext(p) != ".key": // private keys must stay private
					_ = os.Chmod(p, 0o666)
				}
				return nil
			})
		}
	}
}

// seedGhostScript migrates and seeds in an app container. $1 is the clone's
// database: whatever the project's settings say, only that one is touched,
// because DB_DATABASE in the environment wins over .env, and a config cache
// (which would ignore both) is not used.
const seedGhostScript = `
n=0
until [ -f vendor/autoload.php ]; do
  [ $n -gt 0 ] || echo "[SLD] Waiting for the app to install its dependencies..."
  n=$((n+1)); [ $n -le 240 ] || { echo "dependencies were not installed in time"; exit 1; }
  sleep 5
done
export APP_CONFIG_CACHE=/tmp/sld-ghost-no-config.php
conn=${DB_CONNECTION:-$(sed -n 's/^DB_CONNECTION=//p' .env 2>/dev/null | tail -n 1 | tr -d "\"'\r ")}
case "$conn" in
  sqlite) ;;
  "") echo "DB_CONNECTION is not set, so it is not certain which database would be used"; exit 1 ;;
  *) export DB_DATABASE="$1" DB_URL= DATABASE_URL= ;;
esac
n=0
log=$(mktemp)
while :; do
  # Through tee, to show the output live and look at it afterwards.
  { php artisan migrate --force 2>&1; echo $? > "$log.code"; } | tee "$log"
  [ "$(cat "$log.code")" = 0 ] && break
  n=$((n+1))
  if [ $n -gt 30 ] || ! grep -qE '\[2002\]|\[08006\]|Connection refused' "$log"; then
    exit 1
  fi
  sleep 3 # the database server is still starting
done
php artisan db:seed --force
`

// seedGhost migrates and seeds the database of a running ghost clone that
// has not been yet. Problems are reported to out only: the clone works.
func (s *Server) seedGhost(ctx context.Context, out io.Writer, root string) {
	ghost, err := project.LoadGhost(root)
	if err != nil {
		fmt.Fprintf(out, "[SLD] ⚠️  could not read the clone's settings: %v\n", err)
		return
	}
	if ghost == nil || !ghost.Seed || ghost.Database == "" {
		return
	}
	if err := s.runGhostSeed(ctx, out, root, ghost); err != nil {
		fmt.Fprintf(out, "[SLD] ⚠️  the clone's database was not seeded: %v\n", err)
		return
	}
	fmt.Fprintf(out, "[SLD] ✅ Database %s migrated and seeded\n", ghost.Database)
}

func (s *Server) runGhostSeed(ctx context.Context, out io.Writer, root string, ghost *project.Ghost) error {
	executor, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		return errors.New("docker engine cannot run commands in containers")
	}
	// Only once: seeding again would add everything twice.
	ghost.Seed = false
	if err := s.saveGhost(ctx, root, ghost); err != nil {
		return err
	}
	if len(laravelDirs(root)) == 0 {
		return errors.New("only Laravel is seeded automatically; run this project's own migrations")
	}
	identity, err := s.opts.Env.ProjectIdentity(root)
	if err != nil {
		return err
	}
	containers, err := s.opts.Engine.ListProjectContainers(ctx, identity.ID)
	if err != nil {
		return err
	}
	for _, c := range seedOrder(containers) {
		code, err := executor.Exec(ctx, c.Name, docker.ExecOptions{
			Cmd: []string{"sh", "-c", "test -f artisan && command -v php"}, Stdout: io.Discard, Stderr: io.Discard,
		})
		if err != nil || code != 0 {
			continue // not the app (a database, web server...)
		}
		opts := docker.ExecOptions{Cmd: []string{"sh", "-c", seedGhostScript, "sh", ghost.Database}, Stdout: out, Stderr: out}
		if runsAsOwner(c) {
			opts.User = projectOwner(root)
			opts.Env = []string{"HOME=/tmp"}
		}
		fmt.Fprintf(out, "[SLD] Migrating and seeding %s in %s...\n", ghost.Database, c.Name)
		if code, err = executor.Exec(ctx, c.Name, opts); err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("exit code %d; fix the problem, then run `php artisan migrate --seed` in %s", code, c.Name)
		}
		return nil
	}
	return errors.New("no running container with the Laravel app was found")
}

// seedOrder returns the running containers, workers last: the app's own
// container is the one that installs dependencies.
func seedOrder(containers []*reconcile.ActualContainer) []*reconcile.ActualContainer {
	var running []*reconcile.ActualContainer
	for _, c := range containers {
		if c.State == "running" {
			running = append(running, c)
		}
	}
	worker := func(c *reconcile.ActualContainer) int {
		if slices.ContainsFunc([]string{"queue", "worker", "horizon", "schedul", "cron"}, func(w string) bool {
			return strings.Contains(strings.ToLower(c.Labels[docker.LabelService]+c.Service), w)
		}) {
			return 1
		}
		return 0
	}
	sort.SliceStable(running, func(i, j int) bool { return worker(running[i]) < worker(running[j]) })
	return running
}
