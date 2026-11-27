// Package source opens the places imported sessions come from: a directory, or
// a tar (optionally gzip-compressed) of one harness session directory.
package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing/fstest"
)

// Open returns the file system at path. A directory is used in place; a
// regular file is read as a tar, gzip-compressed or not, into memory. Tar
// entries with absolute paths or ".." are refused. closeFn releases the
// source and is safe to call once.
func Open(p string) (fsys fs.FS, closeFn func() error, err error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, nil, fmt.Errorf("open import %s: %w", p, err)
	}
	switch {
	case info.IsDir():
		return os.DirFS(p), noClose, nil
	case info.Mode().IsRegular():
		m, err := readTar(p)
		if err != nil {
			return nil, nil, fmt.Errorf("open import %s: %w", p, err)
		}
		return m, noClose, nil
	default:
		return nil, nil, fmt.Errorf("open import %s: not a directory or a tar", p)
	}
}

func noClose() error { return nil }

var gzipMagic = []byte{0x1f, 0x8b}

func readTar(p string) (fstest.MapFS, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var r io.Reader = bytes.NewReader(data)
	if bytes.HasPrefix(data, gzipMagic) {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("gzip: %w", err)
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}

	m := fstest.MapFS{}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return m, nil
		}
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		name, err := cleanName(hdr.Name)
		if err != nil {
			return nil, err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if name != "." {
				m[name] = &fstest.MapFile{Mode: fs.ModeDir | hdr.FileInfo().Mode().Perm(), ModTime: hdr.ModTime}
			}
		case tar.TypeReg:
			if name == "." {
				return nil, fmt.Errorf("tar: refusing file entry %q", hdr.Name)
			}
			body, err := io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("tar: %s: %w", hdr.Name, err)
			}
			m[name] = &fstest.MapFile{Data: body, Mode: hdr.FileInfo().Mode().Perm(), ModTime: hdr.ModTime}
		default:
			// Links, devices and the like are not session files; skip them.
		}
	}
}

// cleanName turns a tar entry name into a clean fs.FS path, refusing
// anything that would point outside the archive's root.
func cleanName(name string) (string, error) {
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return "", fmt.Errorf("tar: refusing entry %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return "", fmt.Errorf("tar: refusing entry %q", name)
		}
	}
	clean := path.Clean(name)
	if !fs.ValidPath(clean) {
		return "", fmt.Errorf("tar: refusing entry %q", name)
	}
	return clean, nil
}
