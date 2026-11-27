// Package harness defines what a coding-agent harness gives foyle: where its
// sessions are, and how to read one into a transcript.
package harness

import (
	"context"
	"io/fs"

	"github.com/tscolari/foyle/internal/transcript"
)

// SessionRef points at one session file.
type SessionRef struct {
	FS     fs.FS  // where the file is: the local home, or the import
	Path   string // path within FS
	Source string // "local" or "import:<path>"
}

// Harness finds and reads one harness's sessions.
type Harness interface {
	// Name is the harness's name, as written in the archive ("omp").
	Name() string
	// Find lists the sessions in the harness's local home whose working
	// directory is worktree or below it.
	Find(ctx context.Context, worktree string) ([]SessionRef, error)
	// Imported lists every top-level session in a copied session
	// directory; source is recorded on each ref.
	Imported(fsys fs.FS, source string) ([]SessionRef, error)
	// Read returns the conversation of one session.
	Read(ref SessionRef) (transcript.Transcript, error)
}
