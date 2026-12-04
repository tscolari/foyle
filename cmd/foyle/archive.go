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
	"github.com/tscolari/foyle/internal/tmpl"
	"github.com/tscolari/foyle/internal/transcript"
)

// errReported is returned once the failures have been printed, so main
// exits 1 without printing anything more.
var errReported = errors.New("failures reported")

// The config's defaults for an unset (or empty) path and remote.
const (
	defaultPath   = "{{.repo}}/{{.ticket}}"
	defaultRemote = "origin"
)

type archiveOpts struct {
	worktree, repoDir, repo, branch, ticket, dest string
	imports                                       []string
	dryRun, force                                 bool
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
	f.StringVar(&o.repoDir, "repo-dir", "", "the main repository, for the repo name and the remote (default: found from the worktree)")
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
// stderr; with --force as a warning and exit 0, otherwise exit 1. A cancelled
// context (Ctrl-C, SIGTERM) means stop: it's fatal even with --force, and the
// failures so far are reported as plain errors.
func (o *archiveOpts) run(ctx context.Context, stdout, stderr io.Writer) error {
	failures := o.archive(ctx, stdout, stderr)
	cancelled := ctx.Err() != nil
	for _, err := range failures {
		if o.force && !cancelled {
			fmt.Fprintf(stderr, "warning: %v\n", err)
		} else {
			fmt.Fprintln(stderr, err)
		}
	}
	if cancelled {
		return context.Cause(ctx)
	}
	if len(failures) > 0 && !o.force {
		return errReported
	}
	return nil
}

// session is one read session and the ref it came from.
type session struct {
	t   transcript.Transcript
	ref harness.SessionRef
}

// dedupe keeps one session per harness and id, the one with the later ended
// time, in first-seen order, and reports each other copy as a duplicate on
// w.
func dedupe(w io.Writer, sessions []session) []session {
	type key struct{ harness, id string }
	var kept []session
	byKey := map[key]int{}
	for _, s := range sessions {
		k := key{s.t.Harness, s.t.ID}
		i, seen := byKey[k]
		if !seen {
			byKey[k] = len(kept)
			kept = append(kept, s)
			continue
		}
		loser := s
		if s.t.Ended.After(kept[i].t.Ended) {
			loser, kept[i] = kept[i], s
		}
		fmt.Fprintf(w, "duplicate %s\n", loser.ref.Name)
	}
	return kept
}

// archive does the work and returns its failures. A failure that leaves
// nothing to do (no destination, the ticket refusal, a broken config or
// template) ends it before any session is read, with nothing printed on
// stdout; the others are per item, and every writable session is
// still written. Files Find skipped are noted on stderr and never fail;
// files Read finds no session in yet are noted and counted as skipped.
// When ctx is cancelled it stops early, without a summary; run makes that
// fatal.
func (o *archiveOpts) archive(ctx context.Context, stdout, stderr io.Writer) []error {
	h, err := ompHarness()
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
	cfgPath, cfg, err := o.config()
	if err != nil {
		return []error{err}
	}
	dest := cfg.Dest
	if dest == "" {
		return []error{errors.New("no destination: pass --dest or set dest in ~/.config/foyle/config")}
	}
	tmpls, data, err := o.templates(cfgPath, cfg, worktree, meta)
	if err != nil {
		return []error{err}
	}
	if meta.Dir, err = tmpls.RenderPath(data); err != nil {
		return []error{inConfig(cfgPath, err)}
	}
	meta.TemplateSHA = tmpls.FrontmatterSHA()

	var failures []error
	refs, err := h.Find(ctx, worktree)
	if ctx.Err() != nil {
		return nil
	}
	var fe *harness.FindError
	switch {
	case errors.As(err, &fe):
		failures = append(failures, fe.Failed...)
		for _, e := range fe.Skipped {
			fmt.Fprintf(stderr, "note: %v\n", e)
		}
	case err != nil:
		failures = append(failures, err)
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
		refs = append(refs, imported...)
	}

	var read []session
	skipped := 0
	for _, ref := range refs {
		if ctx.Err() != nil {
			return failures
		}
		t, err := h.Read(ref)
		if errors.Is(err, harness.ErrNoSession) {
			// A copy taken while the harness was creating the file.
			fmt.Fprintf(stderr, "note: %v\n", err)
			skipped++
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if len(t.Turns) == 0 && len(t.Abandoned) == 0 {
			skipped++
			continue
		}
		read = append(read, session{t: t, ref: ref})
	}
	kept := dedupe(stdout, read)

	meta.Archived = time.Now().UTC()
	data.Archived = meta.Archived
	counts := map[archive.Result]int{}
	for _, s := range kept {
		if ctx.Err() != nil {
			return failures
		}
		m := meta
		if m.User, err = tmpls.RenderFrontmatter(data, s.t); err != nil {
			failures = append(failures, fmt.Errorf("%s: archive: %w", s.ref.Name, err))
			continue
		}
		path, res, err := archive.Write(dest, m, s.t, o.dryRun)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: archive: %w", s.ref.Name, err))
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

// resolve fills in the worktree and the archive metadata, asking git only
// for what the flags left out: the pre-end hook may run after the worktree
// directory is gone, with --worktree, --repo (or --repo-dir) and --branch
// (or --ticket) given. With --ticket given, the branch is only recorded, so
// failing to find it (a detached HEAD, a removed worktree) leaves it empty.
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
		from := worktree
		if o.repoDir != "" {
			from = o.repoDir
		}
		if m.Repo, err = gitinfo.RepoName(from); err != nil {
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

// config reads the configuration file, which every run does, and returns
// its path and the settings with the defaults applied and --dest, made
// absolute, in place of dest. A missing file gives the defaults, and so
// does a missing HOME, which means there is no config file (and "" for its
// path).
func (o *archiveOpts) config() (string, config.Config, error) {
	var cfg config.Config
	path, err := config.DefaultPath()
	if err == nil {
		if cfg, err = config.Load(path); err != nil {
			return "", config.Config{}, err
		}
	}
	if o.dest != "" {
		if cfg.Dest, err = filepath.Abs(o.dest); err != nil {
			return "", config.Config{}, fmt.Errorf("--dest %q: %w", o.dest, err)
		}
	}
	if cfg.Path == "" {
		cfg.Path = defaultPath
	}
	if cfg.Remote == "" {
		cfg.Remote = defaultRemote
	}
	return path, cfg, nil
}

// templates loads and validates the path and frontmatter templates and
// returns them with the run's data, before any session is read. Git is
// asked for the remote only when a template reads .remote. Errors in path
// name the config file, since tmpl names only "path".
func (o *archiveOpts) templates(cfgPath string, cfg config.Config, worktree string, m archive.Meta) (*tmpl.Templates, tmpl.RunData, error) {
	data := tmpl.RunData{Repo: m.Repo, Ticket: m.Ticket, Branch: m.Branch, Workspace: m.Workspace}
	// path alone first, so its errors can be told from the frontmatter's.
	pathOnly, err := tmpl.Load(cfg.Path, "")
	if err == nil {
		err = pathOnly.Validate()
	}
	if err != nil {
		return nil, data, inConfig(cfgPath, err)
	}
	t, err := tmpl.Load(cfg.Path, cfg.Frontmatter)
	if err != nil {
		return nil, data, err
	}
	if err := t.Validate(); err != nil {
		return nil, data, err
	}
	if t.UsesRemote() {
		if data.Remote, err = o.remote(worktree, cfg.Remote); err != nil {
			return nil, data, err
		}
	}
	return t, data, nil
}

// remote is the named remote of --repo-dir or, without it, of the
// worktree's repository (linked worktrees share their remotes). A worktree
// git can't find, as on the recovery path, gives an empty remote. Only the
// parsed, redacted URL is kept.
func (o *archiveOpts) remote(worktree, name string) (gitinfo.Remote, error) {
	dir := o.repoDir
	if dir == "" {
		// Any Toplevel error counts as "main repo not found": the worktree
		// is gone, or git can't place it.
		if _, err := gitinfo.Toplevel(worktree); err != nil {
			return gitinfo.Remote{}, nil
		}
		dir = worktree
	}
	raw, err := gitinfo.RemoteURL(dir, name)
	if err != nil || raw == "" {
		return gitinfo.Remote{}, err
	}
	return gitinfo.ParseRemote(raw), nil
}

// inConfig prefixes an error in path with the config file's path, when
// there is one.
func inConfig(cfgPath string, err error) error {
	if cfgPath == "" {
		return err
	}
	return fmt.Errorf("%s: %w", cfgPath, err)
}

// ompHarness reads from FOYLE_OMP_HOME, or ~/.omp, made absolute so the
// sessions' names are.
func ompHarness() (harness.Harness, error) {
	home := os.Getenv("FOYLE_OMP_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("omp home: %w", err)
		}
		home = filepath.Join(userHome, ".omp")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("omp home: %w", err)
	}
	return omp.New(home), nil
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
