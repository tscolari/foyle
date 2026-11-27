package source_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/source"
)

type entry struct {
	name string
	body string
	dir  bool
}

func tarBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.dir {
			hdr = &tar.Header{Name: e.name, Mode: 0o700, Typeflag: tar.TypeDir}
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if !e.dir {
			_, err := tw.Write([]byte(e.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, err := gw.Write(data)
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	return buf.Bytes()
}

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.tar")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

var sample = []entry{
	{name: "./", dir: true},
	{name: "./2026-01-02_abc.jsonl", body: "one\n"},
	{name: "./2026-01-02_abc/", dir: true},
	{name: "./2026-01-02_abc/sub.jsonl", body: "sub\n"},
	{name: "other.jsonl", body: "two\n"},
}

func requireSample(t *testing.T, fsys fs.FS) {
	t.Helper()
	data, err := fs.ReadFile(fsys, "2026-01-02_abc.jsonl")
	require.NoError(t, err)
	require.Equal(t, "one\n", string(data))
	data, err = fs.ReadFile(fsys, "2026-01-02_abc/sub.jsonl")
	require.NoError(t, err)
	require.Equal(t, "sub\n", string(data))
	data, err = fs.ReadFile(fsys, "other.jsonl")
	require.NoError(t, err)
	require.Equal(t, "two\n", string(data))

	top, err := fs.ReadDir(fsys, ".")
	require.NoError(t, err)
	var names []string
	for _, d := range top {
		names = append(names, d.Name())
	}
	require.Equal(t, []string{"2026-01-02_abc", "2026-01-02_abc.jsonl", "other.jsonl"}, names)
}

func TestOpenDir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2026-01-02_abc.jsonl"), []byte("one\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "2026-01-02_abc"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2026-01-02_abc", "sub.jsonl"), []byte("sub\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "other.jsonl"), []byte("two\n"), 0o600))

	fsys, closeFn, err := source.Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeFn()) })
	requireSample(t, fsys)
}

func TestOpenTar(t *testing.T) {
	fsys, closeFn, err := source.Open(writeFile(t, tarBytes(t, sample)))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeFn()) })
	requireSample(t, fsys)
}

func TestOpenTarGz(t *testing.T) {
	fsys, closeFn, err := source.Open(writeFile(t, gzipBytes(t, tarBytes(t, sample))))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeFn()) })
	requireSample(t, fsys)
}

func TestOpenTarRejectsEscapes(t *testing.T) {
	for _, name := range []string{"/etc/passwd", "../escape.jsonl", "a/../../escape.jsonl", "..", `..\escape.jsonl`} {
		t.Run(name, func(t *testing.T) {
			path := writeFile(t, tarBytes(t, []entry{
				{name: "ok.jsonl", body: "ok\n"},
				{name: name, body: "bad\n"},
			}))
			fsys, closeFn, err := source.Open(path)
			require.Error(t, err)
			require.ErrorContains(t, err, "refusing")
			require.Nil(t, fsys)
			require.Nil(t, closeFn)
		})
	}
}

func TestOpenNotATar(t *testing.T) {
	_, _, err := source.Open(writeFile(t, []byte("this is not a tar archive at all")))
	require.Error(t, err)
}

func TestOpenMissing(t *testing.T) {
	_, _, err := source.Open(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
	require.ErrorIs(t, err, fs.ErrNotExist)
}
