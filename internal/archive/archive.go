// Package archive lays out and writes archived transcripts under a
// destination directory.
package archive

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/tscolari/foyle/internal/transcript"
)

// startedLayout is the UTC time format of a file name's <started> part.
const startedLayout = "2006-01-02T15-04-05Z"

// Result is what Write did, or would do, to a session's file.
type Result string

const (
	Wrote       Result = "wrote"
	Updated     Result = "updated"
	Unchanged   Result = "unchanged"
	WouldWrite  Result = "would write"
	WouldUpdate Result = "would update"
)

// Path returns <dest>/<repo>/<ticket>/<started>-<harness>-<id>.md. It refuses
// a repo, ticket, harness or id that could escape the ticket folder.
func Path(dest string, m Meta, t transcript.Transcript) (string, error) {
	for _, f := range []struct{ what, v string }{
		{"repo", m.Repo}, {"ticket", m.Ticket}, {"harness", t.Harness}, {"session id", t.ID},
	} {
		if err := checkPart(f.what, f.v); err != nil {
			return "", err
		}
	}
	if m.Repo == "." || m.Repo == ".." || m.Ticket == "." || m.Ticket == ".." {
		return "", fmt.Errorf("invalid repo %q or ticket %q: must be a single path segment", m.Repo, m.Ticket)
	}
	dir := filepath.Join(dest, m.Repo, m.Ticket)
	name := fmt.Sprintf("%s-%s-%s.md", t.Started.UTC().Format(startedLayout), t.Harness, t.ID)
	p := filepath.Join(dir, name)
	if filepath.Dir(p) != dir {
		return "", fmt.Errorf("file name %q escapes %s", name, dir)
	}
	return p, nil
}

// checkPart refuses a value that is empty or holds a path separator or NUL.
func checkPart(what, v string) error {
	if v == "" || strings.ContainsAny(v, "/\\\x00") {
		return fmt.Errorf("invalid %s %q: must be a single path segment", what, v)
	}
	return nil
}

// Write renders t and writes it to its Path under dest, atomically. A file
// whose frontmatter already has t's source_sha256 is left alone. With dryRun
// nothing is created or written.
func Write(dest string, m Meta, t transcript.Transcript, dryRun bool) (string, Result, error) {
	if t.SourceSHA256 == "" {
		return "", "", fmt.Errorf("session %s has no source_sha256", t.ID)
	}
	path, err := Path(dest, m, t)
	if err != nil {
		return "", "", err
	}

	exists := false
	switch existing, err := os.ReadFile(path); {
	case err == nil:
		exists = true
		if sha, ok := frontmatterSHA(existing); ok && sha == t.SourceSHA256 {
			return path, Unchanged, nil
		}
	case !errors.Is(err, os.ErrNotExist):
		return path, "", err
	}

	if dryRun {
		if exists {
			return path, WouldUpdate, nil
		}
		return path, WouldWrite, nil
	}

	data, err := Render(m, t)
	if err != nil {
		return path, "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, "", err
	}
	if err := writeAtomic(path, data); err != nil {
		return path, "", err
	}
	if exists {
		return path, Updated, nil
	}
	return path, Wrote, nil
}

// frontmatterSHA returns the source_sha256 of a rendered file, or false when
// the file has no readable frontmatter.
func frontmatterSHA(data []byte) (string, bool) {
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return "", false
	}
	end := bytes.Index(rest, []byte("\n---\n"))
	if end < 0 {
		return "", false
	}
	var fm struct {
		SourceSHA256 string `yaml:"source_sha256"`
	}
	if err := yaml.Unmarshal(rest[:end+1], &fm); err != nil {
		return "", false
	}
	return fm.SourceSHA256, true
}

// writeAtomic writes data to a temporary file next to path and renames it
// into place, so readers only ever see a whole file.
func writeAtomic(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(0o644); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
