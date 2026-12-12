package server

// Creating and cloning projects. Templates run their scaffolding tool
// (composer, npx, git) in a throwaway container as the folder's owner, so
// neither the host nor the SLD image needs PHP, Node or Git.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/detect"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
	v2 "github.com/supreme-majesty/supreme-local-dev/internal/v2"
	"github.com/supreme-majesty/supreme-local-dev/pkg/daemon"
	"github.com/supreme-majesty/supreme-local-dev/pkg/services"
)

const (
	// ghostMarker marks a folder made by Ghost Mode (holds the source path).
	ghostMarker   = project.GhostMarker
	composerImage = "composer:2.8"
	nodeImage     = "node:22-bookworm-slim"
)

func (s *Server) registerCreate(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/templates", s.handleTemplates)
	mux.HandleFunc("POST /api/projects/create", s.handleCreate)
	mux.HandleFunc("POST /api/projects/ghost", s.handleGhost)
	mux.HandleFunc("POST /api/projects/ghost/discard", s.handleGhostDiscard)
	mux.HandleFunc("GET /api/system/directories", s.handleDirectories)
}

type template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
}

var templates = []template{
	{ID: "laravel", Name: "Laravel", Description: "Modern PHP framework for web artisans", Icon: "laravel"},
	{ID: "wordpress", Name: "WordPress", Description: "The world's most popular CMS", Icon: "wordpress"},
	{ID: "react", Name: "React", Description: "A JavaScript library for building user interfaces", Icon: "react"},
	{ID: "vue", Name: "Vue.js", Description: "The Progressive JavaScript Framework", Icon: "vue"},
	{ID: "nextjs", Name: "Next.js", Description: "The React Framework for the Web", Icon: "nextjs"},
	{ID: "nodejs", Name: "Node.js", Description: "Basic Node.js project", Icon: "nodejs"},
	{ID: "static", Name: "Static HTML", Description: "Simple HTML/CSS/JS project", Icon: "html"},
	{ID: "custom", Name: "Custom (Git)", Description: "Clone from a Git repository", Icon: "git"},
}

func (s *Server) handleTemplates(w http.ResponseWriter, r *http.Request) {
	all := make([]template, 0, len(templates)+4)
	all = append(all, templates...)
	for _, bp := range s.loadBlueprints() {
		all = append(all, template{
			ID:          "blueprint:" + bp.ID,
			Name:        bp.Name,
			Description: bp.Description,
			Icon:        "blueprint",
		})
	}
	writeJSON(w, http.StatusOK, all)
}

var projectNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

// gitURLRe accepts https://, ssh:// and scp-style (git@host:path) URLs only,
// so a "repository" can never be read as a git option or a local path.
var gitURLRe = regexp.MustCompile(`^(https://|ssh://|git@[A-Za-z0-9.-]+:)[^\s]+$`)

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type       string `json:"type"`
		Name       string `json:"name"`
		Directory  string `json:"directory"`
		Repository string `json:"repository"`
		StartAfter bool   `json:"start_after"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !projectNameRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "invalid project name: letters, digits, '.', '_' and '-' only")
		return
	}
	if req.Type == "custom" && !gitURLRe.MatchString(req.Repository) {
		writeError(w, http.StatusBadRequest, "repository must be an https://, ssh:// or git@host:path URL")
		return
	}
	known := false
	for _, t := range templates {
		known = known || t.ID == req.Type
	}
	var bp *Blueprint
	if !known && strings.HasPrefix(req.Type, "blueprint:") {
		loaded, err := s.getBlueprint(strings.TrimPrefix(req.Type, "blueprint:"))
		if err != nil {
			writeError(w, http.StatusNotFound, "blueprint not found: "+req.Type)
			return
		}
		bp = loaded
		known = true
	}
	if !known {
		writeError(w, http.StatusBadRequest, "unsupported project type: "+req.Type)
		return
	}
	dir := req.Directory
	if dir == "" && len(s.opts.Workspaces) > 0 {
		dir = s.opts.Workspaces[0]
	}
	base, err := s.inWorkspace(dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target := filepath.Join(base, req.Name)
	if _, err := os.Stat(target); err == nil {
		writeError(w, http.StatusConflict, "folder already exists: "+target)
		return
	}

	job, err := s.jobs.Start("create", "", func(ctx context.Context, job *Job) error {
		defer s.invalidateScan()
		fmt.Fprintf(job, "[SLD] Creating %s project %s in %s\n", req.Type, req.Name, base)
		if bp != nil {
			files := map[string]string{
				".sld/config.yaml": renderBlueprintConfig(bp, req.Name, config.DefaultTLD()),
				"README.md":        fmt.Sprintf("# %s\n\nCreated from SLD blueprint **%s**.\n", req.Name, bp.Name),
			}
			if bp.EnvExample != "" {
				files[".env.example"] = bp.EnvExample
				files[".env"] = bp.EnvExample
			}
			if err := s.writeScaffoldFiles(ctx, job, base, req.Name, files); err != nil {
				s.cleanupIncompleteScaffold(job, base, req.Name, target)
				return err
			}
		} else if err := s.scaffold(ctx, job, req.Type, base, req.Name, req.Repository); err != nil {
			s.cleanupIncompleteScaffold(job, base, req.Name, target)
			return err
		}
		if changed, oldDB, newDB, err := s.ensureProjectEnvDB(ctx, target, req.Name, true); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not normalize .env DB_DATABASE: %v\n", err)
		} else if changed && newDB != "" {
			fmt.Fprintf(job, "[SLD] Set .env DB_DATABASE=%s (was %q)\n", newDB, oldDB)
		}
		if err := s.ensureDetectedConfig(ctx, job, target); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not write .sld/config.yaml: %v\n", err)
		}
		if err := s.ensureListed(target); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not link %s into Projects: %v\n", req.Name, err)
		}
		if req.StartAfter {
			fmt.Fprintf(job, "\n[SLD] Starting %s…\n", req.Name)
			if err := s.newRunner(job).Start(ctx, target); err != nil {
				return fmt.Errorf("project was created at %s, but starting it failed: %w", target, err)
			}
			return nil
		}
		fmt.Fprintf(job, "[SLD] ✅ Created %s. It is ready on the Projects page — click Start to run it.\n", target)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "message": "Project creation started", "job_id": view.ID})
}

// scaffold creates base/name from a template.
func (s *Server) scaffold(ctx context.Context, out io.Writer, kind, base, name, repo string) error {
	switch kind {
	case "static":
		return s.writeScaffoldFiles(ctx, out, base, name, map[string]string{"index.html": staticIndex(name)})
	case "nodejs":
		return s.writeScaffoldFiles(ctx, out, base, name, map[string]string{
			"package.json": fmt.Sprintf(`{
  "name": %q,
  "version": "1.0.0",
  "private": true,
  "scripts": { "start": "node server.js", "dev": "node server.js" }
}
`, strings.ToLower(name)),
			"server.js": `const http = require("http");
const port = process.env.PORT || 3000;
http
  .createServer((req, res) => res.end("Hello from Node.js\n"))
  .listen(port, "0.0.0.0", () => console.log("listening on " + port));
`,
		})
	case "wordpress":
		fmt.Fprintln(out, "[SLD] Downloading WordPress")
		return s.downloadWordPress(ctx, out, base, name)
	case "laravel":
		return s.runScaffold(ctx, out, base, composerImage,
			[]string{"composer", "create-project", "laravel/laravel", name, "--prefer-dist", "--no-interaction"})
	case "react", "vue":
		return s.runScaffold(ctx, out, base, nodeImage,
			[]string{"npx", "-y", "create-vite@latest", name, "--template", kind})
	case "nextjs":
		return s.runScaffold(ctx, out, base, nodeImage,
			[]string{"npx", "-y", "create-next-app@latest", name, "--ts", "--tailwind", "--eslint", "--app",
				"--no-src-dir", "--import-alias", "@/*", "--use-npm", "--yes"})
	case "custom":
		return s.runScaffold(ctx, out, base, composerImage, []string{"git", "clone", "--", repo, name})
	}
	return fmt.Errorf("unsupported project type: %s", kind)
}

// ensureListed makes sure a newly created or ghost-cloned folder appears on the
// Projects and Sites pages (SLD's scan only lists dockerized or parked/linked
// folders).
func (s *Server) ensureListed(target string) error {
	if v2.HasDockerFiles(target) || parkedIn(s.settings.Get().Parked, target) != "" {
		return nil
	}
	return s.park(target)
}

// cleanupIncompleteScaffold removes a partially created folder if scaffolding
// fails midway so retrying with the same project name never hits "already exists".
func (s *Server) cleanupIncompleteScaffold(out io.Writer, base, name, target string) {
	if _, err := os.Stat(target); err != nil {
		return
	}
	if err := os.RemoveAll(target); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			_ = s.runScaffold(context.Background(), io.Discard, base, orchestrate.ComposeImage, []string{"rm", "-rf", "--", name})
		}
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(out, "[SLD] Cleaned up incomplete folder %s so you can retry.\n", target)
	}
}

// ensureDetectedConfig writes .sld/config.yaml for a newly created project
// when one is not already present (e.g. a cloned repo that already ships one).
func (s *Server) ensureDetectedConfig(ctx context.Context, out io.Writer, root string) error {
	cfgPath := filepath.Join(root, ".sld", "config.yaml")
	if _, err := os.Stat(cfgPath); err == nil {
		return nil
	}
	detected, err := detect.Project(root, detect.Options{})
	if err != nil {
		return err
	}
	data, err := config.Marshal(detected.Config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil && !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if err := s.writeProjectFile(ctx, root, cfgPath, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "[SLD] Configured %s (%s)\n", detected.Config.Domain.Name, detected.Config.Describe())
	return nil
}

// writeScaffoldFiles writes files into base/name directly, falling back to an
// ephemeral helper container running as base's owner when SLD's container user
// lacks write permission on the host mount (common on Linux).
func (s *Server) writeScaffoldFiles(ctx context.Context, out io.Writer, base, name string, files map[string]string) error {
	target := filepath.Join(base, name)
	err := writeFiles(target, files)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	var script strings.Builder
	script.WriteString("set -e\nmkdir -p \"$1\"\n")
	args := []string{"sh", "-c", "", "sh", name}
	for i, rel := range names {
		idx := i + 2
		b64 := base64.StdEncoding.EncodeToString([]byte(files[rel]))
		fmt.Fprintf(&script, "mkdir -p \"$1/$(dirname %q)\" && printf '%%s' \"$%d\" | base64 -d > \"$1/%s\"\n", rel, idx, rel)
		args = append(args, b64)
	}
	args[2] = script.String()
	return s.runScaffold(ctx, out, base, orchestrate.ComposeImage, args)
}

func (s *Server) downloadWordPress(ctx context.Context, out io.Writer, base, name string) error {
	target := filepath.Join(base, name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		if !errors.Is(err, fs.ErrPermission) {
			return err
		}
		// Fallback on Linux hosts where /workspace is owned by uid 1000 (0755):
		// download & extract in a helper container running as base's owner.
		return s.runScaffold(ctx, out, base, composerImage, []string{
			"sh", "-c", `set -e; mkdir -p "$1"; curl -fsSL https://wordpress.org/latest.tar.gz | tar -xz --strip-components=1 -C "$1"`, "sh", name,
		})
	}
	return downloadWordPress(ctx, target)
}

// runScaffold runs cmd in image with base mounted as the working directory,
// as base's owner so the new files belong to the developer.
func (s *Server) runScaffold(ctx context.Context, out io.Writer, base, image string, cmd []string) error {
	executor, ok := s.opts.Engine.(docker.Executor)
	if !ok {
		return errors.New("docker engine does not support helper containers")
	}
	orch := orchestrate.NewOrchestrator(s.opts.Engine)
	orch.SetEnv(s.opts.Env)
	mount, workDir, err := s.opts.Env.MirrorMount(base, false)
	if err != nil {
		return err
	}
	uid, gid := orch.ProjectOwner(base)
	fmt.Fprintf(out, "[SLD] %s: %s\n", image, strings.Join(cmd, " "))
	if eng, ok := s.opts.Engine.(interface {
		EnsureImage(context.Context, string) error
	}); ok {
		if err := eng.EnsureImage(ctx, image); err != nil {
			return err
		}
	}
	code, err := executor.RunEphemeral(ctx, &reconcile.DesiredContainer{
		Image:      image,
		WorkingDir: workDir,
		User:       uid + ":" + gid,
		Mounts:     []reconcile.Mount{mount},
		Environment: map[string]string{
			"HOME": "/tmp", "COMPOSER_HOME": "/tmp/composer", "npm_config_cache": "/tmp/npm",
			"npm_config_update_notifier": "false", "CI": "1",
		},
	}, docker.ExecOptions{Cmd: cmd, Stdout: out, Stderr: out})
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s exited with code %d", cmd[0], code)
	}
	return nil
}

func writeFiles(dir string, files map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func staticIndex(name string) string {
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>%[1]s</title>
  <style>
    body { font-family: system-ui, sans-serif; display: flex; justify-content: center; align-items: center; height: 100vh; margin: 0; background: #f0f2f5; }
    .card { background: white; padding: 2rem; border-radius: 8px; box-shadow: 0 4px 6px rgba(0,0,0,0.1); text-align: center; }
  </style>
</head>
<body>
  <div class="card"><h1>Welcome to %[1]s</h1><p>Your static site is ready!</p></div>
</body>
</html>
`, name)
}

// downloadWordPress extracts the latest WordPress release into target.
func downloadWordPress(ctx context.Context, target string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://wordpress.org/latest.tar.gz", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		// Strip the leading "wordpress/" and refuse anything escaping target.
		rel := strings.TrimPrefix(filepath.ToSlash(h.Name), "wordpress/")
		if rel == "" || rel == h.Name {
			continue
		}
		dest := filepath.Join(target, filepath.FromSlash(rel))
		if !strings.HasPrefix(dest, filepath.Clean(target)+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path in archive: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, 256<<20))
			f.Close()
			if err != nil {
				return err
			}
		}
	}
}

// --- ghost clones ---

// ghostSkip are top-level folders not copied into a clone, besides dependency
// folders at any depth (isDependencyDir): those and caches are rebuilt. The
// repository is kept, so branches can be switched in the clone, but not the
// original's worktrees, which belong to the original.
var ghostSkip = map[string]bool{
	"node_modules": true, "vendor": true, ".git/worktrees": true, ".sld": true,
	"storage/logs": true, "storage/framework/cache": true, "storage/framework/sessions": true, "storage/framework/views": true,
}

func (s *Server) handleGhost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourcePath string `json:"source_path"`
		TargetName string `json:"target_name"`
		// Database is "fresh" (the clone's own, migrated and seeded), "copy"
		// (a copy of the original's) or "none".
		Database string `json:"database"`
		CloneDB  bool   `json:"clone_db"` // older clients: "copy"
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	source, err := s.inWorkspace(req.SourcePath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Database {
	case "":
		req.Database = "none"
		if req.CloneDB {
			req.Database = "copy"
		}
	case "fresh", "copy", "none":
	default:
		writeError(w, http.StatusBadRequest, "database must be fresh, copy or none")
		return
	}
	if req.TargetName == "" {
		req.TargetName = filepath.Base(source) + "-ghost"
	}
	if !projectNameRe.MatchString(req.TargetName) {
		writeError(w, http.StatusBadRequest, "invalid clone name")
		return
	}
	target := filepath.Join(filepath.Dir(source), req.TargetName)
	if _, err := os.Stat(target); err == nil {
		writeError(w, http.StatusConflict, "folder already exists: "+target)
		return
	}

	job, err := s.jobs.Start("ghost", "", func(ctx context.Context, job *Job) (err error) {
		// Copying a big project may outlast the job's time limit, which must
		// not fail (and so remove) a finished copy.
		ctx = context.WithoutCancel(ctx)
		defer s.invalidateScan()
		fmt.Fprintf(job, "[SLD] Copying %s to %s\n", source, target)
		// Mkdir (not MkdirAll) so a folder that appeared meanwhile is never
		// taken over, nor removed by the cleanup below.
		if err := os.Mkdir(target, 0o755); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				s.cleanupIncompleteScaffold(job, filepath.Dir(target), req.TargetName, target)
			}
		}()
		copied, err := copyTreeWithProgress(ctx, job, source, target)
		if err != nil {
			return err
		}
		denied := copied.denied
		if len(denied) > 0 {
			fmt.Fprintf(job, "[SLD] Copying %d item(s) SLD's user may not read through a root helper\n", len(denied))
			if err := s.copyAsRoot(ctx, source, target, denied); err != nil {
				return fmt.Errorf("%s: permission denied (and copying it as root failed: %w)", filepath.Join(source, denied[0]), err)
			}
		}
		prepareLaravelDirs(job, target)
		switch req.Database {
		case "copy":
			cloneGhostDatabase(job, target, req.TargetName)
		case "fresh":
			if err := s.useOwnDatabase(ctx, job, target, req.TargetName); err != nil {
				return err
			}
		}
		// Point the copy at its own domain and give it its own SLD config.
		oldName := filepath.Base(source)
		rewriteEnv(target, func(content string) string {
			for _, tld := range []string{".localhost", ".test", "." + config.DefaultTLD()} {
				content = strings.ReplaceAll(content, oldName+tld, req.TargetName+tld)
			}
			return content
		})
		if changed, oldDB, newDB, err := s.ensureProjectEnvDB(ctx, target, req.TargetName, true); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not normalize .env DB_DATABASE: %v\n", err)
		} else if changed && newDB != "" {
			fmt.Fprintf(job, "[SLD] Set .env DB_DATABASE=%s (was %q)\n", newDB, oldDB)
		}
		if err := s.ensureDetectedConfig(ctx, job, target); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not detect the clone's stack: %v\n", err)
		} else if err := s.keepGhostHTTPS(ctx, source, target); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not turn on HTTPS like the original's: %v\n", err)
		}
		excludeGhostFiles(target)
		ghostPath := filepath.Join(target, ghostMarker)
		if err := os.MkdirAll(filepath.Dir(ghostPath), 0o755); err != nil && !errors.Is(err, fs.ErrPermission) {
			return err
		}
		if err := s.writeProjectFile(ctx, target, ghostPath, []byte(source+"\n")); err != nil {
			return err
		}
		if err := s.ensureListed(target); err != nil {
			fmt.Fprintf(job, "[SLD] ⚠️  could not link clone into Projects: %v\n", err)
		}
		s.reinstallDeps(ctx, job, target, copied.deps)
		fmt.Fprintf(job, "[SLD] Clone ready: %s (Projects page)\n", req.TargetName)
		if req.Database == "fresh" {
			// From here on the clone is usable, so problems are only reported.
			startCtx, cancel := context.WithTimeout(ctx, ghostStartTimeout)
			defer cancel()
			fmt.Fprintln(job, "[SLD] Starting the clone to create and seed its database...")
			if err := s.newRunner(job).Start(startCtx, target); err != nil {
				fmt.Fprintf(job, "[SLD] ⚠️  the clone could not be started; its database is seeded when you start it: %v\n", err)
			} else {
				s.seedGhost(startCtx, job, target)
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, _ := job.Snapshot(0)
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "message": "Ghost clone started", "job_id": view.ID})
}

// copyTreeWithProgress is copyTree reporting its progress to job.
func copyTreeWithProgress(ctx context.Context, job *Job, src, dst string) (copyResult, error) {
	// Files are counted while copying, so the copy does not have to wait.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var total atomic.Int64
	go func() {
		if n, err := countFiles(ctx, src); err == nil {
			total.Store(n)
		}
	}()

	var done, size int64
	started := time.Now()
	copied, err := copyTree(src, dst, func(rel string, n int64) {
		job.SetProgress(&JobProgress{Item: filepath.ToSlash(rel), Done: done, Total: total.Load(), Bytes: size})
		done++
		size += n
	})
	job.SetProgress(nil)
	if err == nil {
		fmt.Fprintf(job, "[SLD] Copied %d files (%s) in %s\n", done, humanBytes(size), time.Since(started).Round(time.Second))
	}
	return copied, err
}

// countFiles counts the files copyTree would copy from src.
func countFiles(ctx context.Context, src string) (n int64, err error) {
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d == nil {
			return err
		}
		if err != nil {
			return nil // unreadable: copyTree reports it
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		skip := ghostSkip[filepath.ToSlash(rel)] || isDependencyDir(path, d)
		switch {
		case skip && d.IsDir():
			return filepath.SkipDir
		case !skip && !d.IsDir():
			n++
		}
		return nil
	})
	return n, err
}

// copyResult lists what copyTree left out, relative to the source.
type copyResult struct {
	denied []string // files and folders the current user may not read
	deps   []string // dependency folders to install again (slash paths)
}

// copyTree copies src to dst without the ghostSkip and dependency folders.
// onFile, when set, is called before each file is copied.
func copyTree(src, dst string, onFile func(rel string, size int64)) (res copyResult, err error) {
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		// deny records path when err is about reading it (not writing the copy).
		deny := func(err error) error {
			var pathErr *fs.PathError
			if rel == "." || !errors.Is(err, fs.ErrPermission) || !errors.As(err, &pathErr) || pathErr.Path != path {
				return err
			}
			res.denied = append(res.denied, rel)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			return deny(err)
		}
		isDeps := isDependencyDir(path, d)
		if isDeps {
			res.deps = append(res.deps, filepath.ToSlash(rel))
		}
		if isDeps || ghostSkip[filepath.ToSlash(rel)] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		out := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return deny(err)
		}
		if onFile != nil && !d.IsDir() {
			onFile(rel, info.Size())
		}
		switch {
		case d.IsDir():
			// Chmod: the umask must not take away access an app's container
			// (running as another user) has to the original.
			if err := os.MkdirAll(out, 0o755); err != nil {
				return err
			}
			return os.Chmod(out, info.Mode().Perm()|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return deny(err)
			}
			return os.Symlink(link, out)
		case d.Type().IsRegular():
			if err := copyFile(path, out, info.Mode().Perm()); err != nil {
				return deny(err)
			}
		}
		return nil // sockets, devices: skip
	})
	return res, err
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil { // undo the umask
		out.Close()
		return err
	}
	return out.Close()
}

func rewriteEnv(dir string, fn func(string) string) {
	path := filepath.Join(dir, ".env")
	if data, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(path, []byte(fn(string(data))), 0o644)
	}
}

// cloneGhostDatabase copies the database named in the clone's .env.
func cloneGhostDatabase(out io.Writer, target, name string) {
	data, err := os.ReadFile(filepath.Join(target, ".env"))
	if err != nil {
		return
	}
	var source string
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "DB_DATABASE="); ok {
			source = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	if source == "" {
		return
	}
	d, err := daemon.GetClient()
	if err != nil {
		fmt.Fprintf(out, "[SLD] ⚠️  database manager unavailable: %v\n", err)
		return
	}
	dbName := strings.ReplaceAll(name, "-", "_") + "_db"
	fmt.Fprintf(out, "[SLD] Cloning database %s → %s\n", source, dbName)
	err = d.DatabaseService.CloneDatabase(source, dbName, services.CloneOptions{
		Mode: "both", CreateDatabase: true, AddAutoIncrement: true, AddConstraints: true,
	})
	if err != nil {
		fmt.Fprintf(out, "[SLD] ⚠️  database clone failed: %v\n", err)
		return
	}
	rewriteEnv(target, func(c string) string {
		return strings.Replace(c, "DB_DATABASE="+source, "DB_DATABASE="+dbName, 1)
	})
}

func (s *Server) handleGhostDiscard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path   string `json:"path"`
		DBName string `json:"db_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	path, err := s.inWorkspace(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Only folders created as ghost clones may be deleted from here.
	if _, err := os.Stat(filepath.Join(path, ghostMarker)); err != nil {
		writeError(w, http.StatusBadRequest, path+" is not a ghost clone; only clones made with Ghost Mode can be discarded")
		return
	}
	// Remove its containers first, then the folder and (optionally) its database.
	if err := s.newRunner(io.Discard).Destroy(r.Context(), path, true, true); err != nil {
		fmt.Printf("[SLD] ghost discard: %v\n", err)
	}
	if req.DBName != "" {
		if d, err := daemon.GetClient(); err == nil {
			_ = d.DatabaseService.DeleteDatabase(req.DBName)
		}
	}
	if err := removeGhostFolder(path); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error()+" (the clone is still marked as one: discard it again once that is fixed)")
		return
	}
	// Remove an explicit link for this discarded ghost folder (never unpark a parent folder).
	_, _ = s.settings.Update(func(st *Settings) {
		st.Parked = slices.DeleteFunc(st.Parked, func(p string) bool { return p == path })
	})
	s.invalidateScan()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Ghost project discarded"})
}

// excludeGhostFiles keeps the clone's own files out of `git status` in its
// copy of the repository (.git/info/exclude is local to it).
func excludeGhostFiles(target string) {
	info := filepath.Join(target, ".git", "info")
	if st, err := os.Stat(filepath.Dir(info)); err != nil || !st.IsDir() {
		return // not a repository, or .git is a file (a worktree)
	}
	if err := os.MkdirAll(info, 0o755); err != nil {
		return
	}
	path := filepath.Join(info, "exclude")
	old, _ := os.ReadFile(path)
	add := ""
	for _, line := range []string{"/" + project.GhostMarker, "/" + project.GhostFile} {
		if !strings.Contains(string(old), line) {
			add += line + "\n"
		}
	}
	if add == "" {
		return
	}
	add = "# SLD ghost clone\n" + add
	if len(old) > 0 && !strings.HasSuffix(string(old), "\n") {
		add = "\n" + add
	}
	_ = os.WriteFile(path, append(old, add...), 0o644)
}

// keepGhostHTTPS turns HTTPS on for a clone whose original has it: its SLD
// config is detected anew (.sld is not copied), which leaves HTTPS off.
func (s *Server) keepGhostHTTPS(ctx context.Context, source, target string) error {
	orig, err := config.LoadFromFile(source)
	if err != nil || !orig.Domain.TLS {
		return nil // no SLD config, or plain HTTP: nothing to keep
	}
	clone, err := config.LoadFromFile(target)
	if err != nil || clone.Domain.TLS {
		return err
	}
	clone.Domain.TLS = true
	data, err := config.Marshal(clone)
	if err != nil {
		return err
	}
	return s.writeProjectFile(ctx, target, filepath.Join(target, ".sld", "config.yaml"), data)
}

// removeGhostFolder deletes a ghost clone's folder, its .sld folder (which
// holds the ghost marker) last: if anything cannot be deleted (a file in use,
// say), what is left is still a ghost clone, so discarding it can be retried.
func removeGhostFolder(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.Name() != ".sld" {
			errs = append(errs, os.RemoveAll(filepath.Join(path, e.Name())))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func (s *Server) handleDirectories(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	if dir == "" && len(s.opts.Workspaces) > 0 {
		dir = s.opts.Workspaces[0]
	}
	path, err := s.inWorkspace(dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dirs := []string{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	writeJSON(w, http.StatusOK, dirs)
}
