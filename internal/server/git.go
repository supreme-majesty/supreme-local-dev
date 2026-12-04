package server

import (
	"os"
	"path/filepath"
	"strings"
)

// readGitBranch inspects <root>/.git/HEAD (supporting both standard repos and
// gitdir worktrees) without invoking the `git` binary, so it works inside
// minimal containers with near-zero overhead.
func readGitBranch(projectRoot string) (branch string, detached bool) {
	if projectRoot == "" {
		return "", false
	}
	dotGit := filepath.Join(projectRoot, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	gitDir := dotGit
	if !info.IsDir() {
		raw, err := os.ReadFile(dotGit)
		if err != nil {
			return "", false
		}
		line := strings.TrimSpace(string(raw))
		dir, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return "", false
		}
		dir = strings.TrimSpace(dir)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(projectRoot, dir)
		}
		gitDir = filepath.Clean(dir)
	}

	headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	head := strings.TrimSpace(string(headRaw))
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok && b != "" {
			return b, false
		}
		if b, ok := strings.CutPrefix(ref, "refs/tags/"); ok && b != "" {
			return b, true
		}
		return ref, false
	}
	if isHexSHA(head) {
		return head[:7], true
	}
	return "", false
}

func isHexSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

