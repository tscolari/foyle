package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/config"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestLoadMissingIsEmpty(t *testing.T) {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "missing"))
	require.NoError(t, err)
	require.Equal(t, config.Config{}, cfg)
}

func TestLoadDestExpandsTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := config.Load(writeConfig(t, "dest=~/notes/sessions\n"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "notes", "sessions"), cfg.Dest)
}

func TestLoadIgnoresCommentsAndBlankLines(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, "# where archives go\n\n   \n  dest = /srv/archive  \n# trailing\n"))
	require.NoError(t, err)
	require.Equal(t, "/srv/archive", cfg.Dest)
}

func TestLoadRejectsMalformedLine(t *testing.T) {
	path := writeConfig(t, "# comment\ndest=/srv/archive\nnot a pair\n")
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "line 3")
}

// The hook runs inside the worktree it's about to delete: a relative dest
// would put the archive there.
func TestLoadRejectsRelativeDest(t *testing.T) {
	path := writeConfig(t, "# comment\ndest=archive\n")
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), path+" line 2")
	require.Contains(t, err.Error(), "absolute")
}

func TestDefaultPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path, err := config.DefaultPath()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, ".config", "foyle", "config"), path)
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	_, err := config.Load(writeConfig(t, "dset=/srv/archive\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "line 1")
	require.Contains(t, err.Error(), "dset")
}
