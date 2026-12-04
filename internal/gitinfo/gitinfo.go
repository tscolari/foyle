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
	args := []string{"remote", "get-url", "--", name}
	out, stderr, err := run(repoDir, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 {
		// git remote get-url exits 2 only for "no such remote"; usage
		// errors exit 129 and other failures 128.
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("remote %s of %s: %w", name, repoDir, gitError(args, stderr, err))
	}
	return out, nil
}

// ParseRemote splits a remote URL: the scp form (git@host:owner/name.git),
// URLs with a host (https://host/owner/name, ssh://git@host:22/owner/name),
// git's <transport>::<address> form, and local repositories (file:// URLs and
// paths, which have no host or owner). URL is always redact's result, so a
// credential never reaches an archive.
func ParseRemote(raw string) Remote {
	if transport, address, ok := transportForm(raw); ok {
		r := ParseRemote(address)
		r.URL = transport + "::" + r.URL
		return r
	}
	red := redact(raw)
	if isLocalPath(raw) {
		return Remote{URL: red, Name: repoName(filepath.Base(raw))}
	}
	if !strings.Contains(raw, "://") {
		if host, path, ok := scp(raw); ok {
			return split(Remote{URL: red, Host: host}, path)
		}
		return Remote{URL: red}
	}
	u, err := url.Parse(red)
	if err != nil {
		return Remote{URL: red}
	}
	r := Remote{URL: red}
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

// redact removes what may carry a credential from a remote URL, by plain
// string rules that don't depend on the URL being well formed: for
// scheme://, the userinfo (up to the last @ before the next /), the query
// and the fragment; for <transport>::<address>, the same inside the
// address; for anything else, everything up to the last @ before the first
// / when it isn't a valid scp-form user (an @ after the scp colon).
func redact(raw string) string {
	if transport, address, ok := transportForm(raw); ok {
		return transport + "::" + redact(address)
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		authority := rest
		if slash := strings.Index(rest, "/"); slash >= 0 {
			authority = rest[:slash]
		}
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			rest = rest[at+1:]
		}
		if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
			rest = rest[:cut]
		}
		return raw[:i+3] + rest
	}
	if invalidSCPUser(raw) {
		head := raw
		if slash := strings.Index(raw, "/"); slash >= 0 {
			head = raw[:slash]
		}
		return raw[strings.LastIndex(head, "@")+1:]
	}
	return raw
}

// transportForm splits git's <transport>::<address> syntax.
func transportForm(raw string) (transport, address string, ok bool) {
	i := strings.Index(raw, "::")
	if i <= 0 {
		return "", "", false
	}
	for j, c := range raw[:i] {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		other := c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'
		if !letter && (j == 0 || !other) {
			return "", "", false
		}
	}
	return raw[:i], raw[i+2:], true
}

// invalidSCPUser reports whether raw has an @ before its first / but not
// before its first colon: user:secret@host:path, which isn't a valid scp
// form and would put the secret in the host or path.
func invalidSCPUser(raw string) bool {
	head := raw
	if slash := strings.Index(raw, "/"); slash >= 0 {
		head = raw[:slash]
	}
	if !strings.Contains(head, "@") {
		return false
	}
	colon := strings.Index(raw, ":")
	return colon >= 0 && !strings.Contains(raw[:colon], "@")
}

// isLocalPath reports whether raw is a path rather than a URL or scp form.
func isLocalPath(raw string) bool {
	return strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || raw == "." || raw == ".."
}

// scp splits git's scp-like syntax, [user@]host:path, which git recognises
// when there is a colon before any slash.
func scp(raw string) (host, path string, ok bool) {
	colon := strings.Index(raw, ":")
	if colon < 0 || strings.Contains(raw[:colon], "/") || invalidSCPUser(raw) {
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
