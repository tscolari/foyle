// Package gitinfo asks git about a worktree: its top level, its main
// repository's name, its branch, and the ticket a branch names.
package gitinfo

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Toplevel returns the top level of the worktree dir is in.
func Toplevel(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("worktree of %s: %w", dir, err)
	}
	return out, nil
}

// RepoName returns the base name of the main repository: the parent of the
// worktree's common git directory.
func RepoName(worktree string) (string, error) {
	out, err := git(worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("repo name of %s: %w", worktree, err)
	}
	return filepath.Base(filepath.Dir(out)), nil
}

// Branch returns the worktree's current branch. A detached HEAD is an error.
func Branch(worktree string) (string, error) {
	out, err := git(worktree, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("branch of %s: %w", worktree, err)
	}
	return out, nil
}

// Ticket returns the second "/" segment of a branch with three or more
// segments (me/1234/fix-cache gives 1234).
func Ticket(branch string) (string, error) {
	parts := strings.Split(branch, "/")
	if len(parts) < 3 || parts[1] == "" {
		return "", fmt.Errorf("cannot tell the ticket from branch %s; pass --ticket", branch)
	}
	return parts[1], nil
}

// git runs git in dir and returns its trimmed stdout.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(stdout.String()), nil
}
