// Package harness defines what a coding-agent harness gives foyle: where its
// sessions are, and how to read one into a transcript.
package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/tscolari/foyle/internal/transcript"
)

// SessionRef points at one session file.
type SessionRef struct {
	FS     fs.FS  // where the file is: the local home, or the import
	Path   string // path within FS
	Source string // "local" or "import:<path>"
	// Name is the file's human-facing name: its absolute path for a local
	// session, "<source>:<path>" for an imported one. Errors about the
	// file start with it.
	Name string
}

// FindError reports the session files Find couldn't judge. Failed are files
// in the worktree's own session directory; Skipped are files in directories
// that only match by prefix, whose owner can't be known. Each error starts
// with the file's name.
type FindError struct {
	Failed  []error
	Skipped []error
}

func (e *FindError) Error() string {
	return fmt.Sprintf("%d session files failed, %d skipped: %v", len(e.Failed), len(e.Skipped), errors.Join(append(append([]error(nil), e.Failed...), e.Skipped...)...))
}

// ErrNoSession is wrapped by Read's error for a file that holds no session
// yet: empty, or with no session record and no records with ids, as in a
// copy taken while the harness was creating the file. There's nothing to
// archive, so it's a note, not a failure.
var ErrNoSession = errors.New("no session yet")

// Harness finds and reads one harness's sessions.
type Harness interface {
	// Name is the harness's name, as written in the archive ("omp").
	Name() string
	// Find lists the sessions in the harness's local home whose working
	// directory is worktree or below it. It returns every ref it matched
	// even when err != nil: per-file problems come back as a *FindError,
	// and any other error is fatal.
	Find(ctx context.Context, worktree string) ([]SessionRef, error)
	// Imported lists every top-level session in a copied session
	// directory; source is recorded on each ref.
	Imported(fsys fs.FS, source string) ([]SessionRef, error)
	// Read returns the conversation of one session. Its errors start with
	// ref.Name; for a file with no session yet, the error wraps
	// ErrNoSession.
	Read(ref SessionRef) (transcript.Transcript, error)
}
