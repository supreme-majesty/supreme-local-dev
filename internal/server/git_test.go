package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadGitBranch(t *testing.T) {
	// Standard repo branch.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/feat/checkout-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, detached := readGitBranch(repo); branch != "feat/checkout-v2" || detached {
		t.Errorf("got (%q, %v), want (feat/checkout-v2, false)", branch, detached)
	}

	// Detached HEAD commit SHA.
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, detached := readGitBranch(repo); branch != "0123456" || !detached {
		t.Errorf("got (%q, %v), want (0123456, true)", branch, detached)
	}

	// Non-hex garbage in HEAD must be ignored (not treated as commit SHA).
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("root:x:0:0:root:/root:/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, detached := readGitBranch(repo); branch != "" || detached {
		t.Errorf("non-hex HEAD got (%q, %v), want ('', false)", branch, detached)
	}

	// Worktree .git file pointing to external gitdir.
	wt := t.TempDir()
	ext := filepath.Join(wt, "realgit")
	if err := os.MkdirAll(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext, "HEAD"), []byte("ref: refs/heads/hotfix/db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: realgit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, detached := readGitBranch(wt); branch != "hotfix/db" || detached {
		t.Errorf("worktree got (%q, %v), want (hotfix/db, false)", branch, detached)
	}

	// Non-git folder.
	if branch, detached := readGitBranch(t.TempDir()); branch != "" || detached {
		t.Errorf("non-git got (%q, %v), want ('', false)", branch, detached)
	}
}

