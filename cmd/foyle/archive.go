package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tscolari/foyle/internal/archive"
	"github.com/tscolari/foyle/internal/config"
	"github.com/tscolari/foyle/internal/gitinfo"
	"github.com/tscolari/foyle/internal/harness"
	"github.com/tscolari/foyle/internal/harness/omp"
	"github.com/tscolari/foyle/internal/source"
	"github.com/tscolari/foyle/internal/transcript"
)

// errReported is returned once the failures have been printed, so main
// exits 1 without printing anything more.
var errReported = errors.New("failures reported")

type archiveOpts struct {
	worktree, repo, branch, ticket, dest string
	imports                              []string
	dryRun, force                        bool
}

func newArchiveCmd() *cobra.Command {
	var o archiveOpts
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Archive the worktree's sessions as markdown",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return o.run(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.worktree, "worktree", "", "the worktree (default: the top level of the current directory's worktree)")
	f.StringVar(&o.repo, "repo", "", "the repository's name (default: the main repository's directory name)")
	f.StringVar(&o.branch, "branch", "", "the branch (default: the worktree's current branch)")
	f.StringVar(&o.ticket, "ticket", "", "the ticket (default: the branch's second segment)")
	f.StringVar(&o.dest, "dest", "", "the archive directory (default: dest in ~/.config/foyle/config)")
	f.StringArrayVar(&o.imports, "import", nil, "sessions copied from elsewhere, as <harness>=<dir|tar> (repeatable)")
	f.BoolVar(&o.dryRun, "dry-run", false, "find and read everything, but write nothing")
	f.BoolVar(&o.force, "force", false, "report failures as warnings and exit 0")
	return cmd
}

// run archives and reports. Every failure after flag parsing is reported on
// stderr; with --force as a warning and exit 0, otherwise exit 1.
func (o *archiveOpts) run(ctx context.Context, stdout, stderr io.Writer) error {
	failures := o.archive(ctx, stdout)
	for _, err := range failures {
		if o.force {
			fmt.Fprintf(stderr, "warning: %v\n", err)
		} else {
			fmt.Fprintln(stderr, err)
		}
	}
	if len(failures) > 0 && !o.force {
		return errReported
	}
	return nil
}

// session is one read session and the name messages give it.
type session struct {
	t    transcript.Transcript
	name string // for messages: an absolute path, or <import path>:<entry>
}

// archive does the work and returns its failures. A failure that leaves
// nothing to do (no destination, the ticket refusal) ends it with nothing
// printed on stdout; the others are per item, and every writable session is
// still written.
func (o *archiveOpts) archive(ctx context.Context, stdout io.Writer) []error {
	h, sessionsDir, err := ompHarness()
	if err != nil {
		return []error{err}
	}
	worktree, meta, err := o.resolve()
	if err != nil {
		return []error{err}
	}
	// Refuse an unsafe repo or ticket before anything is read or written;
	// archive.Path is the one place that knows what's safe.
	if _, err := archive.Path(".", meta, transcript.Transcript{Harness: h.Name(), ID: "check"}); err != nil {
		return []error{err}
	}
	dest, err := o.destination()
	if err != nil {
		return []error{err}
	}

	type found struct {
		ref  harness.SessionRef
		name string
	}
	var refs []found
	local, err := h.Find(ctx, worktree)
	failures := appendErrs(nil, err)
	for _, ref := range local {
		refs = append(refs, found{ref, filepath.Join(sessionsDir, filepath.FromSlash(ref.Path))})
	}
	for _, spec := range o.imports {
		path, err := parseImport(spec, h.Name())
		if err != nil {
			failures = append(failures, err)
			continue
		}
		fsys, closeFn, err := source.Open(path)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		defer func() { _ = closeFn() }()
		imported, err := h.Imported(fsys, "import:"+path)
		if err != nil {
			failures = append(failures, fmt.Errorf("import %s: %w", path, err))
			continue
		}
		for _, ref := range imported {
			refs = append(refs, found{ref, path + ":" + ref.Path})
		}
	}

	var kept []session
	byID := map[string]int{}
	skipped := 0
	for _, f := range refs {
		if err := ctx.Err(); err != nil {
			return append(failures, err)
		}
		t, err := h.Read(f.ref)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", f.name, err))
			continue
		}
		if len(t.Turns) == 0 && len(t.Abandoned) == 0 {
			skipped++
			continue
		}
		s := session{t: t, name: f.name}
		i, seen := byID[t.ID]
		if !seen {
			byID[t.ID] = len(kept)
			kept = append(kept, s)
			continue
		}
		loser := s
		if t.Ended.After(kept[i].t.Ended) {
			loser, kept[i] = kept[i], s
		}
		fmt.Fprintf(stdout, "duplicate %s %s\n", loser.t.Source, loser.t.ID)
	}

	meta.Archived = time.Now().UTC()
	counts := map[archive.Result]int{}
	for _, s := range kept {
		path, res, err := archive.Write(dest, meta, s.t, o.dryRun)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: archive: %w", s.name, err))
			continue
		}
		counts[res]++
		fmt.Fprintf(stdout, "%s %s\n", res, path)
	}

	if len(refs) == 0 && len(failures) == 0 {
		fmt.Fprintln(stdout, "no sessions")
	} else {
		fmt.Fprintf(stdout, "%d written, %d updated, %d unchanged, %d skipped, %d failed\n",
			counts[archive.Wrote]+counts[archive.WouldWrite],
			counts[archive.Updated]+counts[archive.WouldUpdate],
			counts[archive.Unchanged], skipped, len(failures))
	}
	return failures
}

// appendErrs appends err to errs, one entry per error when err joins several
// (a harness reporting per-file failures alongside the refs it did find).
func appendErrs(errs []error, err error) []error {
	if err == nil {
		return errs
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range j.Unwrap() {
			errs = appendErrs(errs, e)
		}
		return errs
	}
	return append(errs, err)
}

// resolve fills in the worktree and the archive metadata, asking git only
// for what the flags left out: the pre-end hook may run after the worktree
// directory is gone, with --worktree, --repo and --branch (or --ticket)
// given. With --ticket given, the branch is only recorded, so failing to
// find it (a detached HEAD, a removed worktree) leaves it empty.
func (o *archiveOpts) resolve() (string, archive.Meta, error) {
	worktree := o.worktree
	if worktree == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", archive.Meta{}, err
		}
		if worktree, err = gitinfo.Toplevel(cwd); err != nil {
			return "", archive.Meta{}, err
		}
	}
	worktree, err := filepath.Abs(worktree)
	if err != nil {
		return "", archive.Meta{}, err
	}

	m := archive.Meta{Repo: o.repo, Branch: o.branch, Ticket: o.ticket, Workspace: filepath.Base(worktree), Version: version}
	if m.Repo == "" {
		if m.Repo, err = gitinfo.RepoName(worktree); err != nil {
			return "", archive.Meta{}, err
		}
	}
	if m.Branch == "" {
		if m.Branch, err = gitinfo.Branch(worktree); err != nil && m.Ticket == "" {
			return "", archive.Meta{}, err
		}
	}
	if m.Ticket == "" {
		if m.Ticket, err = gitinfo.Ticket(m.Branch); err != nil {
			return "", archive.Meta{}, err
		}
	}
	return worktree, m, nil
}

// destination is --dest, or dest in the configuration file.
func (o *archiveOpts) destination() (string, error) {
	if o.dest != "" {
		return o.dest, nil
	}
	path, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return "", err
	}
	if cfg.Dest == "" {
		return "", errors.New("no destination: pass --dest or set dest in ~/.config/foyle/config")
	}
	return cfg.Dest, nil
}

// ompHarness reads from FOYLE_OMP_HOME, or ~/.omp. sessionsDir is the
// absolute directory its local refs' paths are relative to, for naming
// sessions in messages.
func ompHarness() (h harness.Harness, sessionsDir string, err error) {
	home := os.Getenv("FOYLE_OMP_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, "", fmt.Errorf("omp home: %w", err)
		}
		home = filepath.Join(userHome, ".omp")
	}
	if home, err = filepath.Abs(home); err != nil {
		return nil, "", fmt.Errorf("omp home: %w", err)
	}
	return omp.New(home), filepath.Join(home, "agent", "sessions"), nil
}

// parseImport returns the absolute path of one <harness>=<path>; known is
// the only harness there is.
func parseImport(spec, known string) (string, error) {
	name, path, ok := strings.Cut(spec, "=")
	if !ok || name == "" || path == "" {
		return "", fmt.Errorf("--import %q: want <harness>=<path>", spec)
	}
	if name != known {
		return "", fmt.Errorf("--import %q: unknown harness %q", spec, name)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("--import %q: %w", spec, err)
	}
	return abs, nil
}
