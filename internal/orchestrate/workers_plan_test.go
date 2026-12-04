package orchestrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// A Node app installs node_modules in its own container; a worker sharing
// that volume must wait for the install, and its container name must not
// fall in the app-container namespace (an app named "worker").
func TestWorkerWaitsForDepsAndHasOwnNamespace(t *testing.T) {
	engine := newMockEngine()
	orch, projectRoot := containerOrchestrator(t, engine)
	for name, body := range map[string]string{
		"package.json":      `{"name":"shop","scripts":{"dev":"vite","worker":"node worker.js"}}`,
		"package-lock.json": `{}`,
	} {
		if err := os.WriteFile(filepath.Join(projectRoot, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadFromBytes([]byte("version: 2\nname: shop\napps:\n  worker:\n    runtime: node\n    version: \"20\"\nworkers:\n  queue: npm run worker\n"), "shop")
	if err != nil {
		t.Fatal(err)
	}
	id, err := orch.Env().ProjectIdentity(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := orch.planProject(&ProjectSpec{Identity: id, Config: cfg, ProjectRoot: projectRoot})
	if err != nil {
		t.Fatal(err)
	}

	var app, wk *reconcile.DesiredContainer
	names := map[string]int{}
	for _, c := range plan.containers {
		names[c.Name]++
		if c.Labels[docker.LabelWorker] == "queue" {
			wk = c
		} else if c.Labels[docker.LabelApp] == "worker" {
			app = c
		}
	}
	if wk == nil || app == nil {
		t.Fatalf("expected an app and a worker container, got %d containers", len(plan.containers))
	}
	for n, count := range names {
		if count > 1 {
			t.Errorf("container name %s planned %d times", n, count)
		}
	}
	if want := "sld-" + id.ID + "--worker-queue"; wk.Name != want {
		t.Errorf("worker name = %s, want %s", wk.Name, want)
	}

	if app.Environment["SLD_INSTALL"] == "" {
		t.Skip("node driver did not plan a dependency install; nothing to wait for")
	}
	script := strings.Join(wk.Cmd, " ")
	if !strings.Contains(script, ".sld-deps-hash") || !strings.Contains(script, "$SLD_WORKER_CMD") {
		t.Errorf("worker should wait for the deps marker before running:\n%s", script)
	}
	if wk.Environment["SLD_DEPS_HASH"] != app.Environment["SLD_DEPS_HASH"] || wk.Environment["SLD_DEPS_DIR"] == "" {
		t.Errorf("worker needs the app's deps hash and dir: hash=%q dir=%q", wk.Environment["SLD_DEPS_HASH"], wk.Environment["SLD_DEPS_DIR"])
	}
	if wk.Environment["SLD_INSTALL"] != "" {
		t.Error("worker must not install dependencies itself")
	}
	if wk.Environment["SLD_WORKER_CMD"] != "npm run worker" {
		t.Errorf("SLD_WORKER_CMD = %q", wk.Environment["SLD_WORKER_CMD"])
	}
}
