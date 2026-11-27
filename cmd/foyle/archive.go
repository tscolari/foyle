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

func (o *archiveOpts) run(ctx context.Context, stdout, stderr io.Writer) error {
	h, err := ompHarness()
	if err != nil {
		return err
	}
	imports, err := parseImports(o.imports, h.Name())
	if err != nil {
		return err
	}
	worktree, meta, err := o.resolve()
	if err != nil {
		return err
	}
	// Refuse an unsafe repo or ticket before anything is read or written;
	// archive.Path is the one place that knows what's safe.
	if _, err := archive.Path(".", meta, transcript.Transcript{Harness: h.Name(), ID: "check"}); err != nil {
		return err
	}
	dest, err := o.destination()
	if err != nil {
		return err
	}

	var failures []error
	refs, err := h.Find(ctx, worktree)
	if err != nil {
		failures = append(failures, err)
	}
	for _, path := range imports {
		fsys, closeFn, err := source.Open(path)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		defer func() { _ = closeFn() }()
		r, err := h.Imported(fsys, "import:"+path)
		if err != nil {
			failures = append(failures, fmt.Errorf("import %s: %w", path, err))
			continue
		}
		refs = append(refs, r...)
	}

	var kept []transcript.Transcript
	byID := map[string]int{}
	skipped := 0
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := h.Read(ref)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if len(t.Turns) == 0 && len(t.Abandoned) == 0 {
			skipped++
			continue
		}
		i, seen := byID[t.ID]
		if !seen {
			byID[t.ID] = len(kept)
			kept = append(kept, t)
			continue
		}
		loser := t
		if t.Ended.After(kept[i].Ended) {
			loser, kept[i] = kept[i], t
		}
		fmt.Fprintf(stdout, "duplicate %s %s\n", loser.Source, loser.ID)
	}

	meta.Archived = time.Now().UTC()
	counts := map[archive.Result]int{}
	for _, t := range kept {
		path, res, err := archive.Write(dest, meta, t, o.dryRun)
		if err != nil {
			failures = append(failures, fmt.Errorf("archive session %s: %w", t.ID, err))
			continue
		}
		counts[res]++
		fmt.Fprintf(stdout, "%s %s\n", res, path)
	}

	if len(refs) == 0 {
		fmt.Fprintln(stdout, "no sessions")
	} else {
		fmt.Fprintf(stdout, "%d written, %d updated, %d unchanged, %d skipped\n",
			counts[archive.Wrote]+counts[archive.WouldWrite],
			counts[archive.Updated]+counts[archive.WouldUpdate],
			counts[archive.Unchanged], skipped)
	}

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

// ompHarness reads from FOYLE_OMP_HOME, or ~/.omp.
func ompHarness() (harness.Harness, error) {
	home := os.Getenv("FOYLE_OMP_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("omp home: %w", err)
		}
		home = filepath.Join(userHome, ".omp")
	}
	return omp.New(home), nil
}

// parseImports returns the path of each <harness>=<path>; known is the only
// harness there is.
func parseImports(specs []string, known string) ([]string, error) {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		name, path, ok := strings.Cut(s, "=")
		if !ok || name == "" || path == "" {
			return nil, fmt.Errorf("--import %q: want <harness>=<path>", s)
		}
		if name != known {
			return nil, fmt.Errorf("--import %q: unknown harness %q", s, name)
		}
		out = append(out, path)
	}
	return out, nil
}
