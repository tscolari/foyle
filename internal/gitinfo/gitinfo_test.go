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
