# foyle: design

Status: draft for review, 2026-11-27.

## Why

More and more of my work happens in conversations with a coding agent, and two
kinds of reader will want those conversations after the work is done:

- an auditor checking that I reviewed what the model proposed before it
  shipped;
- me, catching up on how a piece of work went.

Neither cares about the model's thinking or its tool calls. They want what I
asked and what the agent answered. Today that lives in the harness's own
session files, mixed with everything else, and `/resume` shows every session
from every directory. When a workspace ends, nothing keeps its conversations
together.

foyle archives the conversations of one worktree as readable markdown, in a
folder per ticket, in a directory I choose: a personal folder in the company
Google Drive, synced by Drive for desktop.

## Goals

- `foyle archive` collects every agent session whose working directory is the
  worktree or below it, and writes one markdown file per session with only my
  messages and the agent's text replies.
- It works with and without jaunt. Sessions copied from a beam come in through
  an import flag, so foyle knows nothing about jaunt.
- Harnesses sit behind an interface. omp is the only one in the first version;
  Claude Code and Codex can follow as one file each.
- It runs from worktool's global `pre-end` hook
  (`worktool/docs/superpowers/specs/2026-11-27-global-hooks-design.md`), and
  also by hand.

## Non-goals

- Retention and deletion. That's my job, in Drive.
- Vault notes. My hook script can add a frontmatter link to the ticket
  folder. foyle doesn't touch the vault.
- Subagent transcripts. They're conversations between agents, and their
  results already show in the main conversation.
- Archiving continuously while the work goes on.

## Anti-goals

- An archive that silently misses a session. Any session foyle finds but
  can't read makes the run fail.
- Any knowledge of worktool or jaunt in the binary. Everything it needs
  arrives as flags.

## Approaches

- **A standalone CLI** *(chosen)*. One binary, harness plugins behind an
  interface, and the same behaviour for local and jaunt workspaces.
- **Inside jaunt.** jaunt already knows beam workspaces and their session
  copies, but local workspaces would need a non-beam mode, which mixes two
  jobs in one tool.
- **An omp command (`/archive`).** Natural to trigger, but it sees only omp's
  side: not the worktree's other sessions, the ticket, or a beam's copy. It
  could come later as a thin wrapper around the CLI.

## Design

### Command

```
foyle archive [--worktree <dir>] [--repo <name>] [--branch <name>] [--ticket <id>]
              [--dest <dir>] [--import <harness>=<dir|tar>]... [--dry-run] [--force]
```

| flag | default |
|---|---|
| `--worktree` | `git rev-parse --show-toplevel` in the current directory |
| `--repo` | the basename of the main repository (the parent of `git rev-parse --path-format=absolute --git-common-dir`) |
| `--branch` | the worktree's current branch |
| `--ticket` | the branch's second segment when it has three or more (`me/1234/fix-cache` → `1234`, worktool's naming); otherwise foyle refuses and asks for `--ticket` *(my call)* |
| `--dest` | `dest` in `~/.config/foyle/config` (one `key=value` per line, `~` expanded; it must be absolute, because the hook runs inside a worktree that is about to be deleted); with neither, foyle refuses. A relative `--dest` is made absolute |

`--import omp=<path>` adds sessions copied from somewhere else, as a directory
or a tar of one harness session directory. Every top-level session file in it
belongs to this worktree, and subdirectories are ignored (subagents). jaunt's
copy of a beam workspace's sessions is exactly that:
`~/.local/state/jaunt/<repo>/<workspace>/omp-sessions.tar`.

### Harness interface

```go
type Harness interface {
	Name() string // "omp"
	// Find lists the sessions in the harness's local home whose working
	// directory is worktree or below it. It returns every match even when
	// err != nil: per-file problems come back as a *FindError.
	Find(ctx context.Context, worktree string) ([]SessionRef, error)
	// Imported lists every session in a copied session directory.
	Imported(fsys fs.FS, source string) ([]SessionRef, error)
	// Read returns the conversation of one session. Its errors start with
	// ref.Name.
	Read(ref SessionRef) (Transcript, error)
}

type SessionRef struct {
	FS     fs.FS  // where the file is: the local home, or the import
	Path   string // path within FS
	Source string // "local" or "import:<absolute path>"
	Name   string // for people: the absolute path, or "<source>:<entry>"
}

// FindError holds Find's per-file problems: Failed ones count as failures,
// Skipped ones are notes (their owner can't be known).
type FindError struct{ Failed, Skipped []error }

type Transcript struct {
	Harness, ID, Title string
	Started, Ended     time.Time
	Models             []string
	Cwd, Source        string // cwd as the harness recorded it
	Turns              []Turn
	Abandoned          []Branch
	SourceSHA256       string // of the session file's bytes
}

type Turn struct {
	Who  string // "You" or "Agent"
	At   time.Time
	Text string
}

type Branch struct {
	After time.Time // the turn it split off after
	Turns []Turn
}
```

Everything after `Read` is shared: the destination layout, the markdown, the
rerun check and the output.

### omp

- **Find:** session files are `~/.omp/agent/sessions/<dir>/*.jsonl`. For a
  working directory under the system temp directory, `<dir>` is `-tmp-` plus
  the path relative to it. Otherwise it's the path relative to `$HOME` with
  `/` turned into `-` (`-work-1234-fix-cache` for `~/work/1234-fix-cache`),
  or `--<absolute path>--` outside `$HOME`. The encoding can't tell
  `-` from `/`, so the directory name is only a prefix filter. A session
  belongs to the worktree when the `cwd` in its `type: "session"` header
  record is the worktree or a path below it (`worktree + "/"`). That keeps
  `…-fix-cache` and `…-fix-cache-v2` apart. Subdirectories next to session
  files hold subagent transcripts and are skipped. Problems are per file *(my call)*:
  a file in this worktree's own directory whose header can't be read is a
  failure for that file only, and the other sessions are still archived. A
  file in a directory that only matches the prefix (a subdirectory of the
  worktree, or a sibling such as `…-v2`) whose header can't be read is
  skipped with a note on stderr, because its owner can't be known. Another
  workspace's broken file never fails this one. A file with no `session`
  record follows the same split when it has id-bearing records. In an
  import, a file that is empty or has neither is skipped with a note: jaunt
  may have copied it mid-write.
- **Read: what's kept** *(decided)*. Only what I said or asked for, and the
  agent's text replies:

  | record | becomes |
  |---|---|
  | `type: "message"`, `role: "user"`: its `text` parts, plus `[image]` for each `image` part | a **You** turn |
  | `type: "custom_message"`, `customType: "skill-prompt"`, `attribution: "user"` | a **You** turn: `invoked <details.name>: <details.args>`; the skill's body (`details.prompt`) is left out, because it's a known file and adds nothing to the record |
  | `type: "custom_message"`, `customType: "collab-prompt"`, `attribution: "user"` | a **You** turn: `from <details.from>: <its text>`. omp treats it as operator text, and in a collab room it can be another person's prompt, which an auditor wants to see *(my call)* |
  | `type: "message"`, `role: "assistant"`: its `text` parts | an **Agent** turn |

  Everything else is dropped: `thinking` and `toolCall` parts, tool results,
  agent-attributed `custom_message` records (background-job results,
  plan-mode context, nudges), `role: "developer"` and `role: "custom"`
  messages, `bashExecution` (my `!cmd` runs), `custom` records (reminders,
  prompt digests), `branch_summary` and `model_usage`. User-attributed
  `custom_message` records with `display: false` are dropped too: omp marks
  its own companions to my messages that way (`<keyword>-notice`,
  `image-attachment`, `image-attachment-description`). An unknown record
  type is dropped, but a displayed user-attributed `custom_message` of an
  unknown `customType` is an error. That's text I may have written, and
  foyle shouldn't silently lose it.
- **Branches** *(my call)*. Records form a tree through `id`/`parentId`, and
  a rewind leaves an abandoned branch in the file. The main body follows the
  path from the root to the session's leaf, found the way omp finds it. A
  record selects `activeLeafId` when it has one, else its own `id`. The leaf
  is what the last id-bearing record selects; a `null` `activeLeafId` there
  means an empty main path. When the selection is not a string or names no
  record, the leaf falls back, as in omp, to the last record that selects
  itself, or to an empty main path when there is none. Side
  jobs (titles, recaps) write `model_usage` records that hang off earlier
  messages, so the last record alone isn't the leaf. Every other branch with
  kept turns goes, in file order, in a final "Abandoned branches" section,
  each headed by the time of the turn it split off after. For an audit, a
  proposal I rewound past can matter, so it stays, kept apart from the real
  conversation.
- **Models** *(my call)*: the `.model` of the assistant messages whose text
  is kept, in order of first use. `model_usage` also counts side jobs
  (titles, cache warming, predictions) on other models, which never wrote a
  reply. The title comes from the `title` record, and times from each
  record's `timestamp`.
- Consecutive agent texts, split by tool calls in between, merge into one
  turn with the first one's time *(my call)*. A session with no kept turns is
  skipped and counted. After the branch walk, every kept turn must sit on the
  main path or in an abandoned branch; a turn that lands nowhere (a duplicate
  or missing id, a cycle) is an error naming its line, never a silent drop.
- Turn text that starts a line with what looks like a turn heading
  (`### You · …`) is escaped (`\###`), so neither side can forge a turn in the
  rendered file.

### Destination and files

`<dest>/<repo>/<ticket>/<started>-<harness>-<id>.md`, where `<started>` is UTC
as `2026-11-26T14-44-12Z`. Every workspace of a ticket shares the folder, and
the frontmatter says which workspace a file came from. My hook links to
`<dest>/<repo>/<ticket>/`.

```markdown
---
harness: omp
session: <session id>
title: "Fix the cache eviction"
repo: app
ticket: "1234"
workspace: 1234-fix-cache
branch: me/1234/fix-cache
cwd: ~/work/1234-fix-cache
source: local
started: 2026-11-26T14:44:12Z
ended: 2026-11-26T16:10:03Z
models: [claude-opus-5-5]
source_sha256: 3f2a…
archived: 2026-11-27T15:02:11Z
foyle: v0.1.0
---

### You · 2026-11-26 14:44:56 UTC

…

### Agent · 2026-11-26 14:45:00 UTC

…
```

`workspace` is the worktree's directory name. `source` is `local` or
`import:<absolute path of the import>`.

- **Writes are atomic:** a temporary file in the same directory, then a
  rename. Drive for desktop then never uploads half a file.
- **Reruns:** when the file exists and its `source_sha256` matches, it's left
  alone (`unchanged`). Otherwise it's rewritten (`updated`). A file whose
  session disappeared from the source is kept: the archive only grows.
- **The same session found locally and in an import:** the newer one wins,
  by `ended` time, and the other is reported as `duplicate` *(my call)*.

### Output, failures, `--dry-run`, `--force`

- One line per session on stdout: `wrote|updated|unchanged|would write
  <path>`, then a summary. With no sessions it prints `no sessions` and exits
  0.
- **A failure** (no destination, an unwritable destination, a session file
  that can't be read or parsed, an import that can't be opened) is reported
  per item. The sessions that can be written still are, and foyle exits 1.
- **`--force`:** the same report, but on stderr as warnings, and exit 0.
- **`--dry-run`:** finds and reads everything, then prints `would write` /
  `unchanged` without writing.

### Wiring (outside the binary)

The global `pre-end` hook from the worktool design, kept in my dotfiles. The
shipped example (`examples/worktool-pre-end`) covers sessions on this machine
and names the destination itself:

```sh
#!/bin/sh
set -eu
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

With `dest` in `~/.config/foyle/config`, the `dest=` line and `--dest` go.
For jaunt workspaces the README adds two lines that pass jaunt's copy of the
beam's sessions as `--import omp=<tar>`. jaunt's `pre-end` should also take a
final copy of the beam's sessions when the beam is reachable, since the copy
can be up to 2 minutes old. That change is tracked in jaunt, not here.

### Tests

- omp `Find`: matching by recorded `cwd`, including a subdirectory of the
  worktree, while a sibling `…-v2` workspace and another ticket's directory
  stay out.
- omp `Read`: each kept and dropped record kind from the table, a skill call
  as `invoked <name>: <args>` without its body, a user-attributed
  `custom_message` of an unknown type failing, consecutive agent texts
  merged, a session with no kept turns skipped, a rewound session with its
  abandoned branch in its own section, and `models` taken from kept replies
  only.
- An import as a tar and as a directory; subdirectories ignored.
- Files: the layout, the frontmatter fields, atomic writes, `unchanged` vs
  `updated`, a vanished session kept, the local/import duplicate.
- Failures: no destination, an unreadable file (others still written, exit
  1), `--force` (exit 0, warnings), `--dry-run` (nothing written).
- The ticket default and its refusal.

## Left to the builder

- Repo layout and packages (`cmd/foyle`, `internal/harness/omp`,
  `internal/archive`, likely), the Go version and the module path, CI and
  privacy checks along the lines of jaunt.
- Exact flag help and messages.
