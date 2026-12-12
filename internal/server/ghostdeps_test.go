package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyTreeSkipsNestedDependencies(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	writeTree(t, src, map[string]string{
		"backend/composer.json":                   "{}",
		"backend/vendor/autoload.php":             "<?php",
		"backend/resources/views/vendor/mail.php": "keep", // no composer.json: not dependencies
		"frontend/package.json":                   "{}",
		"frontend/node_modules/x/package.json":    "{}",
		"frontend/node_modules/x/node_modules/y":  "",
		"frontend/src/main.ts":                    "",
	})
	copied, err := copyTree(src, dst, nil)
	if err != nil || strings.Join(copied.deps, ",") != "backend/vendor,frontend/node_modules" {
		t.Fatalf("deps = %q, err = %v", copied.deps, err)
	}
	for p, want := range map[string]bool{
		"backend/vendor": false, "frontend/node_modules": false,
		"backend/resources/views/vendor/mail.php": true, "frontend/src/main.ts": true,
	} {
		_, err := os.Stat(filepath.Join(dst, filepath.FromSlash(p)))
		if got := err == nil; got != want {
			t.Errorf("%s copied = %v, want %v", p, got, want)
		}
	}
	if n, err := countFiles(t.Context(), src); err != nil || n != 4 {
		t.Errorf("countFiles = %d, %v; want 4", n, err)
	}
}

func TestInstalledOnStart(t *testing.T) {
	const compose = `
services:
  web:
    ports: !override ["8080:80"]
    volumes: ["./backend:/srv:ro"]
  app:
    volumes:
      - ./backend:/var/www
      - vendor:/var/www/vendor
  frontend:
    volumes:
      - {type: bind, source: ./frontend, target: /app}
      - /app/node_modules
  admin:
    volumes: ["./admin:/app"]
volumes: {vendor: {}}
`
	for name, files := range map[string]map[string]string{
		"compose file only": {"docker-compose.yml": compose},
		"compose app": {"docker-compose.yml": compose,
			".sld/config.yaml": "version: 2\nname: x\napps:\n  web: {runtime: compose, service: web, port: 80}\n"},
	} {
		root := t.TempDir()
		writeTree(t, root, files)
		for dep, want := range map[string]bool{
			"backend/vendor": true, "frontend/node_modules": true, "admin/node_modules": false, "vendor": false,
		} {
			if got := installedOnStart(root, dep); got != want {
				t.Errorf("%s: %s = %v, want %v", name, dep, got, want)
			}
		}
	}

	root := t.TempDir()
	writeTree(t, root, map[string]string{".sld/config.yaml": "version: 2\nname: x\napps:\n" +
		"  web: {runtime: php, version: \"8.3\"}\n  ui: {runtime: node, path: ui, command: npm run dev, port: 3000}\n"})
	for dep, want := range map[string]bool{"ui/node_modules": true, "node_modules": false, "vendor": false} {
		if got := installedOnStart(root, dep); got != want {
			t.Errorf("sld apps: %s = %v, want %v", dep, got, want)
		}
	}
}

func TestWorkspacePackagesInstallWithRoot(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "other/package.json": "{}"})
	deps := []string{"node_modules", "other/app/node_modules", "other/node_modules"}
	if !inWorkspaceRoot(root, "other/node_modules", deps) || inWorkspaceRoot(root, "node_modules", deps) {
		t.Error("only packages below a workspace root install with it")
	}
	if inWorkspaceRoot(filepath.Join(root, "other"), "app/node_modules", []string{"node_modules", "app/node_modules"}) {
		t.Error("a package below an ordinary package must be installed itself")
	}
}
