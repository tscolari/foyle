# foyle

foyle archives the coding-agent conversations of one git worktree as readable
markdown, one file per session, in a folder per ticket.

More and more work happens in conversations with a coding agent, and two kinds
of reader want those conversations once the work is done:

- an auditor checking that the model's proposals were reviewed before they
  shipped;
- you, catching up on how a piece of work went.

Neither wants the model's thinking or its tool calls. They want what you asked
and what the agent answered. That lives in the harness's own session files,
mixed with everything else, and when a workspace ends nothing keeps its
conversations together. foyle picks out the worktree's sessions, keeps only
the conversation, and writes it to a directory you choose: a synced folder
(Google Drive for desktop, say) works well, because every write is atomic.

foyle reads [omp](#harnesses) sessions today. It knows nothing about the tools
that call it: everything it needs arrives as flags.

I wire foyle to my [worktool](https://github.com/tscolari/worktool)'s hooks,
so that as soon as I'm done with a branch/worktree, the transcripts are archived
automatically ([instructions](https://github.com/tscolari/foyle#wiring-it-to-worktool)). 

## Install

### Nix

```
nix run github:tscolari/foyle -- archive --dry-run   # try it
nix profile install github:tscolari/foyle            # keep it
```

As a flake input, with the Home Manager module:

```nix
{
  inputs.foyle.url = "github:tscolari/foyle";

  # ... then in your Home Manager config:
  imports = [ inputs.foyle.homeManagerModules.default ];

  programs.foyle = {
    enable = true;
    dest = "~/archive/agent-transcripts";
  };
}
```

That installs the binary and writes `~/.config/foyle/config` for you. There
is also `nixosModules.default` (`programs.foyle.enable`) for a system-wide
install, and an `overlays.default` exposing `pkgs.foyle`. Shell completions
are installed as real files, and `git` is added to foyle's `PATH` as a
fallback when your own isn't there.

### Go

With Go 1.26 or later:

```sh
go install github.com/tscolari/foyle/cmd/foyle@latest
```

Or from a checkout, which builds `dist/foyle`:

```sh
make build
```

`foyle --version` prints the version, `dev` unless it was set at build time
with `-ldflags "-X main.version=<version>"`. The same value goes in each
file's `foyle` field.

## Configuration

`~/.config/foyle/config` holds one `key=value` per line. Blank lines and lines
starting with `#` are ignored. The file is optional, and foyle reads it only
when `--dest` isn't given. Its one key is `dest`, the directory archives go
under. A leading `~` is expanded to your home directory. `dest` must be an
absolute path once `~` is expanded; a relative `--dest` is taken from the
current directory.

```
# where foyle archive writes
dest=~/archive
```

An unknown key or a line without `=` is an error.

The environment variable `FOYLE_OMP_HOME` points foyle at another omp home
than `~/.omp`.

## `foyle archive`

```
foyle archive [--worktree <dir>] [--repo <name>] [--branch <name>] [--ticket <id>]
              [--dest <dir>] [--import <harness>=<dir|tar>]... [--dry-run] [--force]
```

Run inside a worktree with no flags, foyle asks git for what it needs:

| flag | default |
|---|---|
| `--worktree` | the top level of the current directory's worktree (`git rev-parse --show-toplevel`) |
| `--repo` | the main repository's directory name: the parent of `git rev-parse --path-format=absolute --git-common-dir` |
| `--branch` | the worktree's current branch; a detached HEAD is an error |
| `--ticket` | the branch's second `/` segment when it has three or more (`me/1234/fix-cache` gives `1234`) |
| `--dest` | `dest` in the configuration file |
| `--import` | none; repeatable |
| `--dry-run` | off: find and read everything, but write nothing |
| `--force` | off: report failures as warnings and exit 0 |

foyle only asks git for what the flags leave out. With `--worktree`, `--repo`
and a non-empty `--branch` it never runs git, so it works after the worktree
directory is gone. With `--ticket` given, the branch is only recorded: when
`--branch` is missing or empty foyle still asks git for it, and when git
can't tell it (a detached HEAD, a removed worktree) the `branch` field is left
empty instead of failing the run.

foyle refuses to run when it can't name the folder:

- `cannot tell the ticket from branch <b>; pass --ticket` for a branch without
  a ticket segment;
- `no destination: pass --dest or set dest in ~/.config/foyle/config`;
- an `invalid repo …` or `invalid ticket …` error (`must be a single path
  segment`) for a value that is empty, holds `/`, `\` or NUL, or is `.` or
  `..`, so nothing is ever written outside `--dest`.

### Which sessions

foyle archives every session whose working directory is the worktree or a
directory below it. `…/1234-fix-cache` and a sibling `…/1234-fix-cache-v2` stay
apart. Subagent transcripts are left out: they're conversations between
agents, and their results already show in the main conversation.

`--import omp=<path>` adds sessions copied from somewhere else, such as a
remote machine. `<path>` is a directory or a tar (gzip-compressed or not) of
one omp session directory. Every top-level `*.jsonl` in it belongs to this
worktree; subdirectories are ignored. `omp` is the only harness name
accepted.

When the same session turns up locally and in an import, the copy with the
later `ended` time is archived, and the other is reported as a `duplicate`.

### What's kept and dropped

Only what you said or asked for, and the agent's text replies:

| omp record | becomes |
|---|---|
| `type: "message"`, `role: "user"`: its `text` parts, plus `[image]` for each `image` part | a **You** turn |
| `type: "custom_message"`, `customType: "skill-prompt"`, `attribution: "user"` | a **You** turn: `invoked <name>: <args>`, or `invoked <name>` without args, plus `[image]` for each attached image. The skill's body is left out: it's a known file and adds nothing to the record |
| `type: "custom_message"`, `customType: "collab-prompt"`, `attribution: "user"` | a **You** turn: its text, prefixed with `from <from>: ` when `details.from` is set. In a collab room it can be another person's prompt, which an auditor wants to see |
| `type: "message"`, `role: "assistant"`: its `text` parts | an **Agent** turn |

Everything else is dropped: `thinking` and `toolCall` parts, tool results,
agent-attributed `custom_message` records (background-job results, plan-mode
context, nudges), `developer` and `custom` role messages, `bashExecution`
(your `!cmd` runs), `custom` records (reminders, prompt digests),
`branch_summary` and `model_usage`. User-attributed `custom_message` records
with `display: false` are dropped too: they're omp's own companions to your
messages. An unknown record type is dropped, but a displayed user-attributed
`custom_message` of an unknown `customType` fails the session: that's text you
may have written, and foyle won't lose it silently.

Consecutive agent texts, split by tool calls in between, merge into one turn
with the first one's time. A session with no kept turns is skipped and
counted.

A rewind leaves an abandoned branch in the session file. The main body follows
the conversation omp would resume. Every other branch with kept turns goes, in
file order, in a final `## Abandoned branches` section: a proposal you rewound
past can matter to an audit, so it stays, kept apart from the real
conversation. A kept turn foyle can't place on either (a message without an
id, a duplicate id, a cycle) fails the session rather than being dropped.

### Files

```
<dest>/<repo>/<ticket>/<started>-<harness>-<session id>.md
```

`<started>` is the session's first kept turn, in UTC, as
`2026-11-26T14-44-56Z`. Every workspace of a ticket shares the folder, and the
frontmatter says which workspace a file came from:

```markdown
---
harness: omp
session: <session id>
title: Fix the cache eviction
repo: app
ticket: "1234"
workspace: 1234-fix-cache
branch: me/1234/fix-cache
cwd: /home/me/work/1234-fix-cache
source: local
started: 2026-11-26T14:44:56Z
ended: 2026-11-26T16:10:03Z
models: [claude-opus-5-5]
source_sha256: 3f2a…
archived: 2026-11-27T15:02:11Z
foyle: dev
---

# Fix the cache eviction

### You · 2026-11-26 14:44:56 UTC

Why does the cache evict early?

### Agent · 2026-11-26 14:45:00 UTC

The TTL is in seconds, not milliseconds.

## Abandoned branches

### Branch after 2026-11-26 14:45:00 UTC

#### You · 2026-11-26 14:47:10 UTC

…
```

- `workspace` is the worktree's directory name; `cwd` is the working
  directory the harness recorded.
- `source` is `local`, or `import:<absolute path>` for an imported session.
- `started` and `ended` are the first and last kept turns; `models` are the
  models of the kept agent replies, in order of first use.
- `source_sha256` is the hash of the session file's bytes.
- The `# <title>` line is there when the session has a title.
- Turn text is written as it was, with two exceptions: a line outside a code
  block that would read as a turn heading (`### You · …`) gets its `#`
  escaped as `\#`, and a code block left open at the end of a turn is closed.

## Output, reruns and failures

stdout has one line per session, then a summary:

```
wrote /home/me/archive/app/1234/2026-11-26T14-44-56Z-omp-<session id>.md
unchanged /home/me/archive/app/1234/2026-11-25T09-12-30Z-omp-<session id>.md
1 written, 0 updated, 1 unchanged, 0 skipped, 0 failed
```

| line | meaning |
|---|---|
| `wrote <path>` | a new file |
| `updated <path>` | the file existed with another (or no readable) `source_sha256`, and was rewritten |
| `unchanged <path>` | the file's `source_sha256` matches the session: left alone |
| `would write <path>`, `would update <path>` | `--dry-run`'s `wrote` and `updated` |
| `duplicate <session file>` | the older copy of a session found twice |
| `no sessions` | nothing found, and nothing failed (exit 0) |

The summary counts `would write` as written and `would update` as updated.

**Reruns** are safe and cheap: an unchanged session isn't rewritten, and a
file whose session has since disappeared from the source is kept. The archive
only grows. Writes are atomic (a temporary file in the same directory, then a
rename), so a synced folder never uploads half a file, and two runs at once
leave whole files only.

**Failures** are reported on stderr, one per item: an unwritable destination,
a session file that can't be read or parsed, an import that can't be opened.
The sessions that can be written still are, and foyle exits 1. A failure that
leaves nothing to do, such as no destination or the ticket refusal, stops the
run before anything is printed on stdout. foyle reads an omp session while omp
may still be writing it: a truncated last line is left out, and the complete
lines are archived.

A session file whose owner can't be known (it sits in a directory that only
looks like this worktree's, and its header can't be read, or it has records
but no `session` record) is skipped with a `note:` line on stderr and never
fails the run. Another workspace's broken file doesn't block this one. The
same file in the worktree's own directory is a failure. A file with nothing
in it yet (empty, or no `session` record and no record with an id, as in a
tar taken while omp was creating it) is passed over locally, and noted and
counted as skipped in an import.

**`--force`** reports every failure after flag parsing (the refusals above
included) on stderr as `warning: <failure>`, and exits 0. A bad flag or a
stray argument still exits 1.

**`--dry-run`** finds and reads everything, then prints `would write`,
`would update` or `unchanged` without creating or writing anything. Read
failures are reported as in a real run.

**Interrupts** stop foyle even with `--force`: Ctrl-C or SIGTERM ends the run
without a summary, reports the failures so far as errors, and exits 130
(SIGINT) or 143 (SIGTERM). A second Ctrl-C kills it outright.

## Wiring it to worktool

foyle is meant to run as worktool's global `pre-end` hook, so a workspace's
conversations are archived before `work end` deletes it. worktool's README,
section *Global hooks*, describes the hook directory, its variables and its
contract. [`examples/worktool-pre-end`](examples/worktool-pre-end) is a
ready-made hook for sessions on this machine:

```sh
#!/bin/sh
# worktool global pre-end hook: archive the workspace's agent sessions before
# `work end` deletes it. Install as ~/.config/work/hooks/pre-end (mode 0755).
set -eu

# Where the archives go. Delete this line (and --dest below) to use `dest`
# from ~/.config/foyle/config instead. It must be an absolute path.
dest="$HOME/archive/agent-transcripts"

# worktool leaves empty WORK_* variables out: WORK_BRANCH is unset when `end`
# can't find the branch.
set -- archive --dest "$dest" \
	--worktree "$WORK_PATH" \
	--repo "$(basename "$WORK_REPO")" \
	--branch "${WORK_BRANCH:-}"
[ "${WORK_DRY_RUN:-}" = 1 ] && set -- "$@" --dry-run
[ "${WORK_FORCE:-}" = 1 ] && set -- "$@" --force
exec foyle "$@"
```

Set `dest` to your archive folder before installing it, or delete that line
and the `--dest` argument if `~/.config/foyle/config` already sets `dest`.

Install it as `~/.config/work/hooks/pre-end` and make it executable:

```sh
install -m 0755 examples/worktool-pre-end ~/.config/work/hooks/pre-end
```

How it behaves under worktool:

- Install foyle before the hook. When `foyle` isn't on the hook's `PATH`,
  the hook exits non-zero, and worktool aborts `work end` on any non-zero
  `pre-end`, even with `--force`.
- Exit omp before `work end`. omp may still be running while the hook runs,
  and a reply that finishes after the hook isn't archived.
- It passes the worktree, repo and branch, so foyle doesn't need git for
  them: it works on `end`'s recovery path, when the worktree directory is
  already gone.
- `work end --dry-run` runs foyle with `--dry-run`, which changes nothing.
- A failure makes the hook exit 1, which aborts `work end` and keeps the
  workspace, so no session is lost by accident. `work end --force` passes
  `--force` on, and foyle then warns and lets `end` go ahead.
- When `end` can't find the branch, worktool leaves `WORK_BRANCH` out, and
  the hook passes an empty `--branch`. foyle then asks git for the branch in
  the worktree, which is gone, so it fails (`branch of <worktree>: git
  symbolic-ref …`), the hook exits 1, and `end` stops. `work end --force`
  gets past it: foyle prints that failure as a `warning:` and exits 0.
  Archive by hand first, with `--ticket`, if you want those sessions.
- The hook runs last among the `pre-end` hooks, so it's rerun when one of
  `end`'s later teardown steps fails and you run `end` again. That's
  harmless: the archived files come back `unchanged`.

Sessions copied from elsewhere go in as imports. For a workspace on a jaunt
beam, jaunt keeps a copy of the beam's omp sessions at
`~/.local/state/jaunt/<repo>/<workspace>/omp-sessions.tar`. Add these two lines
before `exec` and the beam's sessions are archived next to the local ones:

```sh
tar="$HOME/.local/state/jaunt/$(basename "$WORK_REPO")/$WORK_NAME/omp-sessions.tar"
[ -f "$tar" ] && set -- "$@" --import "omp=$tar"
```

foyle itself knows nothing about jaunt: the tar is just an import.

Run by hand, foyle needs no hook at all:

```sh
cd ~/work/1234-fix-cache
foyle archive --dry-run
foyle archive
```

## Harnesses

omp is the only harness today. Its sessions are the JSONL files under
`~/.omp/agent/sessions/<dir>/`. The directory name encodes the working
directory, but it can't tell `-` from `/`, so foyle uses it only to narrow the
search and matches each session by the `cwd` in its header.

Adding a harness (Claude Code, Codex) means implementing `harness.Harness` in
its own package, `internal/harness/<name>`, as `internal/harness/omp` does:

```go
type Harness interface {
	Name() string // "omp"
	Find(ctx context.Context, worktree string) ([]SessionRef, error)
	Imported(fsys fs.FS, source string) ([]SessionRef, error)
	Read(ref SessionRef) (transcript.Transcript, error)
}
```

`Find` lists the local sessions of a worktree, `Imported` lists the sessions
in a copied session directory, and `Read` turns one session into a
transcript. Everything after `Read` is shared: the layout, the markdown, the
rerun check and the output. The new harness then needs wiring into
`cmd/foyle/archive.go`, which constructs the omp harness and accepts only
`omp` in `--import`.

## Development

```sh
make test     # go test -race ./... and the privacy check's own tests
make lint     # golangci-lint run
make privacy  # scripts/privacy-check.sh
```
