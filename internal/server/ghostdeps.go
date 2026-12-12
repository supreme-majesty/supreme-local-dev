package server

// Dependencies of ghost clones. Dependency folders are not copied (tens of
// thousands of small files); they are installed again in the clone instead.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/runtime"
)

// ghostDepsTimeout limits one install: a hanging one must not block the clone.
const ghostDepsTimeout = 20 * time.Minute

// ghostDepManifest maps a dependency folder to the file it is installed from.
var ghostDepManifest = map[string]string{"node_modules": "package.json", "vendor": "composer.json"}

// isDependencyDir reports whether p is a folder that can be installed again:
// a node_modules or vendor folder next to its manifest. Others (such as
// resources/views/vendor) are ordinary project folders.
func isDependencyDir(p string, d fs.DirEntry) bool {
	manifest, ok := ghostDepManifest[d.Name()]
	return ok && d.IsDir() && hasFile(filepath.Dir(p), manifest)
}

func hasFile(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !info.IsDir()
}

// reinstallDeps installs the dependency folders (slash paths relative to the
// clone) that were left out of the copy. A failed install is reported but
// does not fail the clone.
func (s *Server) reinstallDeps(ctx context.Context, out io.Writer, target string, deps []string) {
	var failed []string
	for _, dep := range deps {
		dir := path.Dir(dep)
		switch {
		case inWorkspaceRoot(target, dep, deps):
			continue // installed along with its workspace root
		case installedOnStart(target, dep):
			fmt.Fprintf(out, "[SLD] %s lives in a Docker volume: the clone's containers provide it when started\n", dep)
			continue
		}
		image, script := depsInstall(filepath.Join(target, filepath.FromSlash(dir)), path.Base(dep))
		fmt.Fprintf(out, "[SLD] Installing %s\n", dep)
		installCtx, cancel := context.WithTimeout(ctx, ghostDepsTimeout)
		// The whole clone is mounted, so local packages (file:../shared) resolve.
		err := s.runScaffold(installCtx, out, target, image, []string{"sh", "-c", `cd "$1" && ` + script, "sh", dir})
		cancel()
		if err != nil {
			fmt.Fprintf(out, "[SLD] ⚠️  could not install %s: %v\n", dep, err)
			failed = append(failed, dep)
		}
	}
	if len(failed) > 0 {
		fmt.Fprintf(out, "[SLD] ⚠️  install these yourself before starting the clone: %s\n", strings.Join(failed, ", "))
	}
}

// depsInstall returns the image and shell command that install kind
// (node_modules or vendor) in dir.
func depsInstall(dir, kind string) (image, script string) {
	if kind == "vendor" {
		// The app's PHP extensions are missing here, so neither check for
		// them nor run scripts, which would boot the app.
		return composerImage, "composer install --no-interaction --prefer-dist --no-progress --ignore-platform-reqs --no-scripts"
	}
	const corepack = "export COREPACK_ENABLE_DOWNLOAD_PROMPT=0; "
	switch {
	case hasFile(dir, "pnpm-lock.yaml"):
		return nodeImage, corepack + "corepack pnpm install --store-dir /tmp/pnpm-store"
	case hasFile(dir, "yarn.lock"):
		return nodeImage, corepack + "corepack yarn install"
	case hasFile(dir, "package-lock.json"), hasFile(dir, "npm-shrinkwrap.json"):
		return nodeImage, "npm ci --no-audit --no-fund"
	}
	return nodeImage, "npm install --no-audit --no-fund"
}

// inWorkspaceRoot reports whether dep is the node_modules of a JavaScript
// workspace package whose root is installed as well.
func inWorkspaceRoot(target, dep string, deps []string) bool {
	if path.Base(dep) != "node_modules" {
		return false
	}
	dir := path.Dir(dep)
	for dir != "." {
		dir = path.Dir(dir)
		if slices.Contains(deps, path.Join(dir, "node_modules")) && isWorkspace(filepath.Join(target, filepath.FromSlash(dir))) {
			return true
		}
	}
	return false
}

func isWorkspace(dir string) bool {
	if hasFile(dir, "pnpm-workspace.yaml") {
		return true
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	return err == nil && json.Unmarshal(data, &pkg) == nil && len(pkg.Workspaces) > 0
}

// installedOnStart reports whether the clone's containers use a Docker volume
// in place of dep, so a copy in the folder would be slow to make and unused.
func installedOnStart(target, dep string) bool {
	dir := path.Dir(dep)
	var composeFiles []string
	addCompose := func(dir string, names []string) {
		if len(names) == 0 {
			names = runtime.DefaultComposeFiles(dir)
		}
		for _, name := range names {
			composeFiles = append(composeFiles, filepath.Join(dir, filepath.FromSlash(name)))
		}
	}
	if cfg, err := config.LoadFromFile(target); err != nil {
		addCompose(target, nil)
	} else {
		for _, app := range cfg.Apps {
			switch app.Runtime {
			case config.RuntimeNode: // its install runs on start, into a volume
				if path.Base(dep) == "node_modules" && path.Clean(filepath.ToSlash(app.Path)) == dir {
					return true
				}
			case config.RuntimeCompose:
				addCompose(filepath.Join(target, filepath.FromSlash(app.Path)), app.ComposeFiles)
			}
		}
	}
	for _, file := range composeFiles {
		if base, err := filepath.Rel(target, filepath.Dir(file)); err == nil && composeMasks(file, filepath.ToSlash(base), dep) {
			return true
		}
	}
	return false
}

// composeMasks reports whether a service of the compose file mounts a volume
// over dep. base is the file's folder; base and dep are relative to the project.
func composeMasks(file, base, dep string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var doc struct {
		Services map[string]struct {
			Volumes []yaml.Node `yaml:"volumes"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return false
	}
	for _, svc := range doc.Services {
		binds := map[string]string{} // project folder -> container folder
		volumes := map[string]bool{} // container folders backed by a volume
		for _, node := range svc.Volumes {
			src, dst := composeVolume(node)
			switch {
			case dst == "" || strings.Contains(src+dst, "$"):
			case strings.HasPrefix(src, "."):
				binds[path.Join(base, src)] = path.Clean(dst)
			case !strings.ContainsAny(src, `/\~`): // named, or anonymous ("")
				volumes[path.Clean(dst)] = true
			}
		}
		for src, dst := range binds {
			rel, ok := strings.CutPrefix(dep, src+"/")
			if src == "." {
				rel, ok = dep, true
			}
			if ok && volumes[path.Join(dst, rel)] {
				return true
			}
		}
	}
	return false
}

// composeVolume returns the source ("" if anonymous) and target of a service
// volume in short ("src:dst:ro") or long form.
func composeVolume(node yaml.Node) (src, dst string) {
	if node.Kind == yaml.ScalarNode {
		parts := strings.Split(node.Value, ":")
		if len(parts) == 1 {
			return "", parts[0]
		}
		return parts[0], parts[1]
	}
	var long struct{ Type, Source, Target string }
	if node.Decode(&long) != nil || (long.Type != "bind" && long.Type != "volume") {
		return "", ""
	}
	return long.Source, long.Target
}
