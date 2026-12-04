package gitinfo_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/gitinfo"
)

func TestTicket(t *testing.T) {
	for _, tc := range []struct {
		branch, want, err string
	}{
		{branch: "me/1234/x", want: "1234"},
		{branch: "me/SOM-123/x", want: "SOM-123"},
		{branch: "me/1234/x/y", want: "1234"},
		{branch: "main", err: "cannot tell the ticket from branch main; pass --ticket"},
		{branch: "a/b", err: "cannot tell the ticket from branch a/b; pass --ticket"},
		{branch: "a//b", err: "cannot tell the ticket from branch a//b; pass --ticket"},
	} {
		t.Run(tc.branch, func(t *testing.T) {
			got, err := gitinfo.Ticket(tc.branch)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// git runs git in dir with a fixed identity and no user configuration.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=foyle test", "-c", "user.email=test@users.noreply.github.com"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// linkedWorktree makes <root>/app with one commit on main and a linked
// worktree <root>/wt on branch me/1234/fix-cache, and returns root.
func linkedWorktree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	app := filepath.Join(root, "app")
	require.NoError(t, os.Mkdir(app, 0o755))
	git(t, app, "init", "-q", "-b", "main")
	git(t, app, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, app, "worktree", "add", "-q", "-b", "me/1234/fix-cache", filepath.Join(root, "wt"))
	return root
}

func TestRepoNameFromLinkedWorktree(t *testing.T) {
	root := linkedWorktree(t)

	name, err := gitinfo.RepoName(filepath.Join(root, "wt"))
	require.NoError(t, err)
	require.Equal(t, "app", name)

	name, err = gitinfo.RepoName(filepath.Join(root, "app"))
	require.NoError(t, err)
	require.Equal(t, "app", name)
}

func TestToplevelAndBranch(t *testing.T) {
	root := linkedWorktree(t)
	wt := filepath.Join(root, "wt")
	sub := filepath.Join(wt, "internal")
	require.NoError(t, os.Mkdir(sub, 0o755))

	top, err := gitinfo.Toplevel(sub)
	require.NoError(t, err)
	require.Equal(t, wt, top)

	branch, err := gitinfo.Branch(wt)
	require.NoError(t, err)
	require.Equal(t, "me/1234/fix-cache", branch)
}

func TestNotARepository(t *testing.T) {
	dir := t.TempDir()
	_, err := gitinfo.Toplevel(dir)
	require.Error(t, err)
	_, err = gitinfo.RepoName(dir)
	require.Error(t, err)
	_, err = gitinfo.Branch(dir)
	require.Error(t, err)
}

func TestParseRemote(t *testing.T) {
	scp := "git" + "@" + "example.com:acme/core"
	withToken := "https://" + "user:token" + "@" + "example.com/acme/core.git"
	sshPort := "ssh://" + "git" + "@" + "example.com:2222/a/b/core.git"
	for _, tc := range []struct {
		name, url string
		want      gitinfo.Remote
	}{
		{name: "scp with .git", url: scp + ".git", want: gitinfo.Remote{URL: scp + ".git", Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "scp without .git", url: scp, want: gitinfo.Remote{URL: scp, Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "https", url: "https://example.com/acme/core", want: gitinfo.Remote{URL: "https://example.com/acme/core", Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "https trailing slash", url: "https://example.com/acme/core.git/", want: gitinfo.Remote{URL: "https://example.com/acme/core.git/", Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "ssh with port and nested owner", url: sshPort, want: gitinfo.Remote{URL: "ssh://example.com:2222/a/b/core.git", Host: "example.com", Owner: "a/b", Name: "core"}},
		{name: "https with userinfo", url: withToken, want: gitinfo.Remote{URL: "https://example.com/acme/core.git", Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "local path", url: "/srv/git/app.git", want: gitinfo.Remote{URL: "/srv/git/app.git", Name: "app"}},
		{name: "relative path", url: "../app", want: gitinfo.Remote{URL: "../app", Name: "app"}},
		{name: "file url", url: "file:///srv/git/app.git", want: gitinfo.Remote{URL: "file:///srv/git/app.git", Name: "app"}},
		{name: "garbage", url: "not a remote", want: gitinfo.Remote{URL: "not a remote"}},
		{name: "no host", url: "https:///acme/core", want: gitinfo.Remote{URL: "https:///acme/core"}},
		{name: "garbage with userinfo", url: "https://" + "user:token" + "@" + "example.com", want: gitinfo.Remote{URL: "https://example.com"}},
		{name: "empty", url: "", want: gitinfo.Remote{}},
		{name: "query and fragment dropped", url: "https://example.com/acme/core.git?private_" + "token=tok#frag", want: gitinfo.Remote{URL: "https://example.com/acme/core.git", Host: "example.com", Owner: "acme", Name: "core"}},
		{name: "transport prefix", url: "persistent-https::https://example.com/acme/core", want: gitinfo.Remote{URL: "persistent-https::https://example.com/acme/core", Host: "example.com", Owner: "acme", Name: "core"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, gitinfo.ParseRemote(tc.url))
		})
	}
}

func TestParseRemoteNeverLeaksCredentials(t *testing.T) {
	creds := "u:" + "tok"
	for _, url := range []string{
		"https://" + "u:tok%zz" + "@" + "example.com/acme/core.git",
		"https://" + creds + "@" + "example.com:abc/acme/core.git",
		"https://" + "u:t ok" + "@" + "example.com/acme/core.git",
		"persistent-https::https://" + creds + "@" + "example.com/acme/core",
		creds + "@" + "example.com:acme/core.git",
		"ssh://" + creds + "@" + "example.com:2222/acme/core.git",
		"https://example.com/acme/core.git?private_" + "token=tok",
	} {
		t.Run(url, func(t *testing.T) {
			r := gitinfo.ParseRemote(url)
			for _, field := range []string{r.URL, r.Host, r.Owner, r.Name} {
				require.NotContains(t, field, "tok")
				require.NotContains(t, field, "t ok")
			}
		})
	}
}

func TestRemoteURLMissingIsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := linkedWorktree(t)

	url, err := gitinfo.RemoteURL(filepath.Join(root, "app"), "origin")
	require.NoError(t, err)
	require.Empty(t, url)
}

func TestRemoteURLMissingIsEmptyInAnyLocale(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("LANGUAGE", "de")
	root := linkedWorktree(t)

	url, err := gitinfo.RemoteURL(filepath.Join(root, "app"), "origin")
	require.NoError(t, err)
	require.Empty(t, url)
}

func TestRemoteURLNameIsNotAnOption(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := linkedWorktree(t)

	url, err := gitinfo.RemoteURL(filepath.Join(root, "app"), "--all")
	require.NoError(t, err)
	require.Empty(t, url)
}

func TestRemoteURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := linkedWorktree(t)
	app := filepath.Join(root, "app")
	git(t, app, "remote", "add", "origin", "https://example.com/acme/core.git")

	url, err := gitinfo.RemoteURL(app, "origin")
	require.NoError(t, err)
	require.Equal(t, "https://example.com/acme/core.git", url)

	url, err = gitinfo.RemoteURL(filepath.Join(root, "wt"), "origin")
	require.NoError(t, err)
	require.Equal(t, "https://example.com/acme/core.git", url)
}

func TestRemoteURLNotARepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, err := gitinfo.RemoteURL(t.TempDir(), "origin")
	require.Error(t, err)
}
