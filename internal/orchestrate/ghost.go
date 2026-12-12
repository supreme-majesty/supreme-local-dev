package orchestrate

// Ghost clones of compose projects. The clone's compose files are the
// original's, so every name they fix (containers, volumes, networks, the
// compose project) would be the original's too: the clone could not start
// beside it, or would share, and on discard delete, its data.

import (
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
)

var composeNameRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// ghostComposeProject is the compose project name of a clone's stack. For a
// stack in the project folder it equals compose's default.
func ghostComposeProject(root string, stack *appruntime.ComposeStack) string {
	name := filepath.Base(root)
	if rel, err := filepath.Rel(root, stack.Dir); err == nil && rel != "." {
		name += "-" + filepath.ToSlash(rel)
	}
	name = composeNameRe.ReplaceAllString(strings.ToLower(strings.ReplaceAll(name, "/", "-")), "")
	return strings.TrimLeft(name, "_-")
}

// ghostNames are the names a clone's override replaces.
type ghostNames struct {
	containers map[string]string   // service -> container name
	aliases    map[string][]string // service -> host names it must still answer to
	volumes    map[string]string   // volume key -> name
	networks   map[string]string   // network key -> name
	shared     []string            // external volumes and networks, which stay shared
}

// ghostRenames works out the names for the clone's stack. Containers keep
// answering to their old names inside the clone's own networks, as other
// services may connect to them by these.
func ghostRenames(composeProject string, resolved *composeConfig) *ghostNames {
	g := &ghostNames{containers: map[string]string{}, aliases: map[string][]string{}}
	for name, svc := range resolved.Services {
		if svc.ContainerName == "" {
			continue
		}
		g.containers[name] = composeProject + "-" + name
		g.aliases[name] = []string{svc.ContainerName}
	}
	rename := func(kind string, all map[string]composeResource) map[string]string {
		out := map[string]string{}
		for key, r := range all {
			switch own := composeProject + "_" + key; {
			case r.External:
				g.shared = append(g.shared, kind+" "+key)
			case r.Name != "" && r.Name != own:
				out[key] = own
			}
		}
		return out
	}
	g.volumes = rename("volume", resolved.Volumes)
	g.networks = rename("network", resolved.Networks)
	sort.Strings(g.shared)
	return g
}

// Variables that create a database server's database, and those that only name it.
var (
	dbServerVars = []string{"MYSQL_DATABASE", "MARIADB_DATABASE", "POSTGRES_DB"}
	dbNameVars   = append([]string{"DB_DATABASE", "DB_NAME", "PGDATABASE", "WORDPRESS_DB_NAME"}, dbServerVars...)
	dbURLVars    = []string{"DATABASE_URL", "DB_URL"}
)

// ghostDatabaseEnv returns, per service, the variables that must change for
// the clone to use its own database.
func ghostDatabaseEnv(ghost *project.Ghost, resolved *composeConfig) map[string]map[string]string {
	out := map[string]map[string]string{}
	if ghost.Database == "" {
		return out
	}
	renames := map[string]string{}
	for from, to := range ghost.Renames {
		renames[from] = to
	}
	// No name in the project's env files: take the database server's.
	if len(renames) == 0 {
		for _, name := range resolved.serviceNames() {
			for _, key := range dbServerVars {
				if v := resolved.Services[name].Environment[key]; v != nil && *v != "" && len(renames) == 0 {
					renames[*v] = ghost.Database
				}
			}
		}
	}
	for name, svc := range resolved.Services {
		env := map[string]string{}
		for _, key := range dbNameVars {
			if v := svc.Environment[key]; v != nil && renames[*v] != "" {
				env[key] = renames[*v]
			}
		}
		for _, key := range dbURLVars {
			if v := svc.Environment[key]; v != nil {
				if renamed, ok := RenameDatabaseURL(*v, renames); ok {
					env[key] = renamed
				}
			}
		}
		if len(env) > 0 {
			out[name] = env
		}
	}
	return out
}

// RenameDatabaseURL changes the database a connection URL names, if it is
// among renames.
func RenameDatabaseURL(raw string, renames map[string]string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw, false
	}
	to := renames[strings.TrimPrefix(u.Path, "/")]
	if to == "" {
		return raw, false
	}
	u.Path = "/" + to
	return u.String(), true
}
