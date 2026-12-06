package v2

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanWithWriteConfigCallbackAndPermissionIsolation(t *testing.T) {
	ws := t.TempDir()

	// Project A: writable via WriteConfig callback.
	projA := filepath.Join(ws, "alpha")
	if err := os.MkdirAll(filepath.Join(projA, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, "index.html"), []byte("<h1>Alpha</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Project B: simulates a root-owned folder whose .sld write fails with permission denied.
	projB := filepath.Join(ws, "beta")
	if err := os.MkdirAll(filepath.Join(projB, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "index.html"), []byte("<h1>Beta</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	var called []string
	results, err := ScanWith(ws, ScanOptions{
		Write: true,
		WriteConfig: func(root, configPath string, data []byte) error {
			called = append(called, filepath.Base(root))
			if filepath.Base(root) == "beta" {
				return fs.ErrPermission
			}
			if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
				return err
			}
			return os.WriteFile(configPath, data, 0o644)
		},
	})
	if err != nil {
		t.Fatalf("ScanWith should not abort workspace scan on one unwritable project, got err: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 scanned projects, got %d: %+v", len(results), results)
	}
	if len(called) != 2 {
		t.Fatalf("expected WriteConfig called for both projects, got %v", called)
	}

	byName := map[string]ScanResult{}
	for _, r := range results {
		byName[filepath.Base(r.Root)] = r
	}
	if byName["alpha"].Status != "written" {
		t.Errorf("alpha status = %q, want written", byName["alpha"].Status)
	}
	if _, err := os.Stat(filepath.Join(projA, ".sld", "config.yaml")); err != nil {
		t.Errorf("alpha .sld/config.yaml not written: %v", err)
	}
	if byName["beta"].Status != "new" {
		t.Errorf("beta status = %q, want new", byName["beta"].Status)
	}
	foundPerm := false
	for _, p := range byName["beta"].Problems {
		if strings.Contains(strings.ToLower(p), "permission") {
			foundPerm = true
		}
	}
	if !foundPerm {
		t.Errorf("expected beta Problems to report permission error, got %v", byName["beta"].Problems)
	}
}
