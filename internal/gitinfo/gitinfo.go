// Package gitinfo asks git about a worktree: its top level, its main
// repository's name, its branch, the ticket a branch names, and its remotes.
package gitinfo

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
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

// Remote is a git remote's URL split into its parts. A URL foyle can't parse
// keeps only URL.
type Remote struct {
	URL, Host, Owner, Name string
}

// RemoteURL returns the URL of remote name in repoDir, or "" when there is no
// such remote.
func RemoteURL(repoDir, name string) (string, error) {
	out, stderr, err := run(repoDir, "remote", "get-url", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 && strings.Contains(stderr, "No such remote") {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("remote %s of %s: %w", name, repoDir, gitError([]string{"remote", "get-url", name}, stderr, err))
	}
	return out, nil
}

// ParseRemote splits a remote URL: the scp form (git@host:owner/name.git),
// URLs with a host (https://host/owner/name, ssh://git@host:22/owner/name),
// and local repositories (file:// URLs and paths, which have no host or
// owner). Userinfo is dropped from URLs so a token never reaches an archive.
func ParseRemote(raw string) Remote {
	if isLocalPath(raw) {
		return Remote{URL: raw, Name: repoName(filepath.Base(raw))}
	}
	if host, path, ok := scp(raw); ok {
		return split(Remote{URL: raw, Host: host}, path)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return Remote{URL: raw}
	}
	u.User = nil
	r := Remote{URL: u.String()}
	if u.Scheme == "file" {
		if u.Host != "" || u.Path == "" {
			return r
		}
		r.Name = repoName(filepath.Base(u.Path))
		return r
	}
	if u.Hostname() == "" {
		return r
	}
	r.Host = u.Hostname()
	return split(r, u.Path)
}

// isLocalPath reports whether raw is a path rather than a URL or scp form.
func isLocalPath(raw string) bool {
	return strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || raw == "." || raw == ".."
}

// scp splits git's scp-like syntax, [user@]host:path, which git recognises
// when there is a colon before any slash.
func scp(raw string) (host, path string, ok bool) {
	colon := strings.Index(raw, ":")
	if colon < 0 || strings.Contains(raw[:colon], "/") || strings.HasPrefix(raw[colon+1:], "//") {
		return "", "", false
	}
	host = raw[:colon]
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	if host == "" || strings.ContainsAny(host, " \t") {
		return "", "", false
	}
	return host, raw[colon+1:], true
}

// split fills r's Owner and Name from a path of owner segments and a name.
// A path with empty segments or without a name leaves r as only its URL.
func split(r Remote, path string) Remote {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for _, s := range segs {
		if s == "" {
			return Remote{URL: r.URL}
		}
	}
	r.Owner = strings.Join(segs[:len(segs)-1], "/")
	r.Name = repoName(segs[len(segs)-1])
	if r.Name == "" {
		return Remote{URL: r.URL}
	}
	return r
}

// repoName strips the .git suffix from a repository's last path segment.
func repoName(seg string) string {
	return strings.TrimSuffix(seg, ".git")
}

// git runs git in dir and returns its trimmed stdout.
func git(dir string, args ...string) (string, error) {
	out, stderr, err := run(dir, args...)
	if err != nil {
		return "", gitError(args, stderr, err)
	}
	return out, nil
}

// run runs git in dir and returns its trimmed stdout and stderr.
func run(dir string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return strings.TrimSpace(out.String()), strings.TrimSpace(errOut.String()), err
}

// gitError describes a failed git command by its stderr, or by err when
// git printed nothing.
func gitError(args []string, stderr string, err error) error {
	if stderr != "" {
		return fmt.Errorf("git %s: %s", strings.Join(args, " "), stderr)
	}
	return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
}
