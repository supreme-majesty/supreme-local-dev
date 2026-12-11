package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/project"
)

func TestUseOwnDatabase(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		".sld/ghost-of":            "/workspace/shop\n",
		".env":                     "A=1\nDB_DATABASE=\"shop_db\"\nDATABASE_URL=mysql://u:p@db:3306/shop_db?x=1\n",
		"backend/.env":             "DB_DATABASE=shop_db\r\n",
		"reports/.env":             "DB_DATABASE=reports\n",
		"lite/.env":                "DB_DATABASE=/app/database/database.sqlite\n",
		"lite/artisan":             "",
		"lite/database/app.sqlite": "data",
	})
	srv := New(Options{Env: hostenv.Host(t.TempDir())})
	if err := srv.useOwnDatabase(t.Context(), &Job{updated: make(chan struct{})}, root, "shop-exp"); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		".env":                     "A=1\nDB_DATABASE=\"shop_exp_db\"\nDATABASE_URL=mysql://u:p@db:3306/shop_exp_db?x=1\n",
		"backend/.env":             "DB_DATABASE=shop_exp_db\r\n",
		"reports/.env":             "DB_DATABASE=shop_exp_reports_db\n",
		"lite/.env":                "DB_DATABASE=/app/database/database.sqlite\n",
		"lite/database/app.sqlite": "",
	} {
		if got, _ := os.ReadFile(filepath.Join(root, file)); string(got) != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	ghost, err := project.LoadGhost(root)
	if err != nil || ghost.Database != "shop_exp_db" || !ghost.Seed || ghost.Renames["reports"] != "shop_exp_reports_db" {
		t.Errorf("ghost = %+v, %v", ghost, err)
	}
}

func TestPrepareLaravelDirs(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"api/artisan":                    "",
		"api/bootstrap/cache/config.php": "<?php // the original's settings",
		"api/storage/app/x.txt":          "x",
		"api/storage/oauth-private.key":  "k",
	})
	prepareLaravelDirs(&Job{updated: make(chan struct{})}, root)
	if _, err := os.Stat(filepath.Join(root, "api/bootstrap/cache/config.php")); err == nil {
		t.Error("the original's cached config was kept")
	}
	for p, want := range map[string]os.FileMode{"api/storage/framework/views": 0o777, "api/storage/app/x.txt": 0o666, "api/storage/oauth-private.key": 0o644} {
		info, err := os.Stat(filepath.Join(root, p))
		if err != nil || (info.Mode().Perm() != want && os.PathSeparator == '/') {
			t.Errorf("%s: %v, %v; want %v", p, info, err, want)
		}
	}
}

func TestRemoveGhostFolderKeepsMarkerUntilLast(t *testing.T) {
	if os.Getuid() <= 0 {
		t.Skip("needs a non-root Unix user")
	}
	root := filepath.Join(t.TempDir(), "shop-exp")
	writeTree(t, root, map[string]string{".sld/ghost-of": "/w/shop\n", "app/x.php": "", "locked/in/use.txt": ""})
	locked := filepath.Join(root, "locked", "in")
	if err := os.Chmod(locked, 0o500); err != nil { // its file cannot be deleted
		t.Fatal(err)
	}
	if err := removeGhostFolder(root); err == nil {
		t.Fatal("no error for a file that cannot be deleted")
	}
	if _, err := os.Stat(filepath.Join(root, ".sld", "ghost-of")); err != nil {
		t.Fatalf("the marker went with the failed discard: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "app")); err == nil {
		t.Error("deletable folders were kept")
	}

	// Once the problem is gone, discarding again removes everything.
	if err := os.Chmod(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := removeGhostFolder(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
}

func TestGhostKeepsHTTPS(t *testing.T) {
	ws := t.TempDir()
	cfg := "version: 2\nname: %s\ndomain: {name: %s.test%s}\napps:\n  web: {runtime: static}\n"
	writeTree(t, ws, map[string]string{
		"shop/.sld/config.yaml":     fmt.Sprintf(cfg, "shop", "shop", ", tls: true"),
		"exp/.sld/config.yaml":      fmt.Sprintf(cfg, "exp", "exp", ""),
		"blog/.sld/config.yaml":     fmt.Sprintf(cfg, "blog", "blog", ""),
		"blog-exp/.sld/config.yaml": fmt.Sprintf(cfg, "blog-exp", "blog-exp", ""),
	})
	srv := New(Options{Env: hostenv.Host(t.TempDir())})
	for _, c := range []struct {
		source, clone string
		want          bool
	}{{"shop", "exp", true}, {"blog", "blog-exp", false}} {
		if err := srv.keepGhostHTTPS(t.Context(), filepath.Join(ws, c.source), filepath.Join(ws, c.clone)); err != nil {
			t.Fatal(err)
		}
		got, err := config.LoadFromFile(filepath.Join(ws, c.clone))
		if err != nil || got.Domain.TLS != c.want || got.Domain.Name != c.clone+".test" {
			t.Errorf("%s: %+v, %v", c.clone, got, err)
		}
	}
}
