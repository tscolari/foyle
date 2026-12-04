# foyle templates: design

Status: implemented (branch templates), 2026-12-04.

## Why

foyle's frontmatter and folder layout are fixed today:
`<dest>/<repo>/<ticket>/…md`, with foyle's own 15 keys. I keep the archive
next to an Obsidian vault and link to it from there. The vault has its own
frontmatter conventions (`Origin` as a wikilink to the issue note, `Created At`
as a wikilink to the day, `Tags`), and its tools (search, the notes MCP)
work from those keys. The vault names issue notes after the repo the issue
lives in (`core 1234`), and that repo isn't always the checkout's directory
name: a checkout can live in `app/` while its `origin` is `acme/core`.

Hardcoding my vault into foyle would make it useless for anyone else. foyle
should let its config describe the keys and the folder layout, from
variables it already knows plus the git remote.

## Goals

- A frontmatter template in the config: a YAML file whose string values can
  use template expressions. foyle renders it for each transcript and writes
  the result at the top of the file, before its own keys.
- A folder layout template (`path`) under `dest`, using the same variables.
- The template sees the session, the workspace, and the git remote split
  into its parts.
- Defaults that keep today's output exactly, for anyone without a template.

## Non-goals

- Moving archives that were written under an old `path`. Changing `path`
  starts writing to the new folders; old files stay where they are.
- Templating the transcript body or the file name.
- Templating keys (only values).

## Anti-goals

- A template that can produce invalid YAML, or a file outside `dest`.
- A template mistake that only shows up during some later `work end`.

## Approaches

- **Go `text/template`, applied per YAML value** *(chosen)*. foyle parses the
  template file as YAML, renders each string scalar with `text/template`,
  and encodes the result itself, so no value can break the YAML. Go's
  syntax, plus a few helpers (`date`, `default`, …), covers fallbacks
  without inventing anything.
- **A small placeholder syntax of foyle's own** (`{remote.name}`). Simpler,
  but a fallback ("no remote → directory name") needs new syntax, and so
  would every later need.
- **The whole frontmatter as one free-text template.** Rejected: one title
  with `"` or `:` breaks the YAML, and reruns read that YAML back.

## Design

### Config

Two new keys in `~/.config/foyle/config`:

```
dest=~/.local/share/llm-archive
path={{.remote.name | default .repo}}/{{.ticket}}
frontmatter=frontmatter.yaml
remote=origin
```

- `path` *(default `{{.repo}}/{{.ticket}}`, today's layout)*: a template
  rendered once per run. The result is split on `/`; every segment must be
  non-empty and must not be `.` or `..` or contain `\` or NUL, so nothing is
  written outside `dest`. `--repo` and `--ticket` are still checked on their
  own as today (no `/`, `\`, NUL, `.` or `..`). Variables that can hold `/`,
  `.remote.owner` and `.branch` (`me/1234/fix-cache`), expand into several
  folders, and each one is still checked *(my call)*. The file name stays
  `<started>-<harness>-<id>.md`.
- `frontmatter` *(default: none)*: a YAML file. A relative path is relative to
  the directory of the config path as given, without resolving symlinks, so
  a config that Home Manager links into the Nix store still finds
  `~/.config/foyle/frontmatter.yaml`. Without it, the frontmatter is exactly
  today's.
- `remote` *(default `origin`)*: the git remote whose URL feeds `.remote`.

Unknown keys are still an error. The config file is read on every run, also
when `--dest` is given: `--dest` only overrides `dest`, so a hook that
passes it still gets the templates *(my call)*.

### Variables

All templates get the same data. Missing values are empty strings or zero
times, never an error at render time:

| variable | value |
|---|---|
| `.repo` | the main repository's directory name (today's `repo`) |
| `.ticket` | the ticket (`--ticket`, or the branch's second segment) |
| `.branch` | the branch |
| `.workspace` | the worktree directory's name |
| `.remote.url` | the remote's URL as configured |
| `.remote.host` | `github.com` |
| `.remote.owner` | `acme` (everything between the host and the last segment, so nested groups like `a/b` are kept) |
| `.remote.name` | `core` (the last segment, `.git` stripped) |
| `.harness`, `.session`, `.title`, `.cwd`, `.source` | as in today's frontmatter |
| `.models` | the list of models |
| `.started`, `.ended`, `.archived` | times (UTC) |

`path` is rendered once per run, before any session is read, so it only sees
`.repo`, `.ticket`, `.branch`, `.workspace` and `.remote.*`. `.archived` is
not available to `path` *(my call)*: a path like `{{.archived | date "2006"}}`
would start new folders on a new year and write the whole archive again.
Using a per-session variable or `.archived` in `path` is a config error.

`.remote.*` is parsed from the scp form (`git@host:owner/name.git`) and from
URLs (`https://host/owner/name`, `ssh://git@host:22/owner/name`). A repo
without that remote, or with a URL foyle can't parse, gets empty
`.remote.host`, `.remote.owner` and `.remote.name`. `.remote.url` is still
whatever was configured.

The remote comes from the main repository (`--repo-dir`, below). On
worktool's recovery path the worktree is gone but the main repository isn't.

### Helpers

`text/template`'s built-ins, plus:

- `date <layout> <time>`: Go time layout, empty for a zero time;
- `default <fallback> <value>`: the value, or the fallback when the value is
  empty;
- `lower`, `upper`, `trim`, and `replace <old> <new> <s>`.

With Go's pipe syntax, `{{.archived | date "2006-01-02"}}` and
`{{.remote.name | default .repo}}` read naturally.

### Frontmatter

The template file is YAML: a mapping at the top level, in any shape below
it (lists, nested maps). foyle walks it. Every string scalar, including
list items and nested values, is rendered as a template, and the result
stays a string: `"1234"` doesn't turn into a number. Keys, numbers,
booleans and nulls are left as they are. The rendered mapping comes first,
then foyle's own keys under one `foyle:` key:

```yaml
---
Origin: "[[core 1234]]"
Created At: "[[2026-12-04]]"
Tags:
  - llm-archive
foyle:
  harness: omp
  session: …
  …
  source_sha256: …
  archived: 2026-12-04T09:12:58Z
  version: 0.0.2
  template_sha256: …
---
```

- **With a template,** foyle's keys move under `foyle:` *(my call)*. That keeps
  the vault's properties list to the keys I chose, and means a template key
  can never collide with one of foyle's. A top-level template key called
  `foyle` is a config error.
- **Without a template,** the frontmatter is today's, byte for byte.
- **Reruns:** the rerun check reads `source_sha256` from either place, and
  compares `template_sha256` as described in "Reruns and templates" below:
  editing the frontmatter template refreshes the archive on the next run.

### Validation

Before reading any session, foyle parses `path` and the frontmatter file,
and renders both against sample data (every string non-empty, every time
non-zero). It also renders `path` against the real run data and checks its
segments. A parse error, an unknown variable or helper, a per-session
variable in `path`, or an unsafe segment fails the run with the file and line
in the message. Like any other failure, `--force` turns it into a warning,
and then nothing is written. A mistake shows up on the first run after the
edit, `--dry-run` included.

Templates run with `missingkey=error`, so a typo like `.tickt` fails at
validation instead of rendering empty.

### CLI and hook

- New flag `--repo-dir <dir>`: the main repository, for `.repo` and the
  remote. Default: derived from `--worktree` as today. The worktool hook
  passes `--repo-dir "$WORK_REPO"` alongside `--repo`, so the remote is
  found on the recovery path.
- `--repo` keeps working and wins over the directory name for `.repo`.
- git is asked for the remote only when a template uses `.remote` *(my
  call)*, so a run that doesn't use it still never needs git when the flags
  give everything else. When the main repo can't be found (an old hook on
  the recovery path, without `--repo-dir`), `.remote.*` is empty; `default`
  covers it, and an empty `path` segment is refused as usual.

### Reruns and templates

`template_sha256` is the sha256 of the frontmatter file's bytes, written only
when one is configured *(my call)*. A file's stored hash is compared with the
current one, and a missing hash on either side counts as empty:

| file has | config has | result |
|---|---|---|
| no template (today's flat file) | no template | `unchanged` when `source_sha256` matches |
| no template | a template | `updated` (the template is added) |
| template A | template A | `unchanged` when `source_sha256` matches |
| template A | template B | `updated` |
| template A | no template | `updated` (back to today's flat frontmatter) |

Changing only `path` writes to the new folder, so those files are new
(`wrote`); the old ones stay where they were.

### homenix *(decided)*

My homenix module (`modules/packages/foyle.nix`, in the homenix repo) gains
options alongside `dest`:

- `path`: a string, the vault template below by default; `remote`: a string,
  null by default (foyle's default applies). Each is written into
  `~/.config/foyle/config` when set;
- `frontmatter`: an attribute set, null by default. When set, it is rendered
  to `~/.config/foyle/frontmatter.yaml` with `pkgs.formats.yaml`, and the
  config gets `frontmatter=frontmatter.yaml`. Template expressions are plain
  strings to Nix (`"[[{{.remote.name}} {{.ticket}}]]"`).

The hook it writes passes `--repo-dir "$WORK_REPO"`. homenix's defaults are
my vault's conventions, since it's my personal config:

```nix
path = "{{.remote.name | default .repo}}/{{.ticket}}";
frontmatter = {
  Origin = "[[{{.remote.name | default .repo}} {{.ticket}}]]";
  "Created At" = "[[{{.archived | date \"2006-01-02\"}}]]";
  Tags = [ "llm-archive" ];
};
```

`pkgs.formats.yaml` sorts keys, so the vault keys come out in alphabetical
order. That's fine for Obsidian, which reads them as properties.

### Docs

- README: a "Templates" section with the config keys, the variables, the
  helpers, a vault example, and the rerun table.
- The example hook passes `--repo-dir`.

## Tests

- Config: `path`, `frontmatter` (relative to the config path as given, also
  when the config is a symlink elsewhere), `remote`, defaults, unknown keys,
  and the config read when `--dest` is passed.
- Remote parsing: scp, https, ssh with a port, `.git` suffix, nested owner,
  no remote, an unparseable URL.
- Frontmatter:
  - list and nested values rendered;
  - numbers and booleans untouched;
  - a title with `"`, `:` and a newline gives valid YAML;
  - foyle's keys under `foyle:`;
  - no template gives byte-identical output;
  - a top-level `foyle` key is an error.
- Path:
  - the default path gives today's layout;
  - a remote-name path;
  - a segment rendering to `..`, empty or with `\` is refused;
  - `--ticket a/b` is refused as today, while a nested `.remote.owner`
    gives several folders;
  - a per-session variable or `.archived` in `path` is refused.
- Validation: a typo'd variable, an unknown helper, and a YAML syntax error,
  each failing before any session is read and naming the file and line;
  `--force` turns it into a warning and nothing is written.
- Reruns: every row of the rerun table, and an old file with top-level
  `source_sha256` is still read.
- git: a template that doesn't use `.remote` runs no git when the flags give
  everything else.
- Recovery path:
  - worktree gone, `--repo-dir` given: `.remote.name` is still resolved;
  - worktree gone, no `--repo-dir`: `.remote.*` is empty, and `default`
    falls back.
- homenix: evaluating the module renders `frontmatter.yaml` and the config
  lines; the hook passes `--repo-dir`.

## Left to the builder

- Package layout (a new `internal/tmpl`, likely).
- Exact error wording.
- Whether `date` accepts a string time as well as a `time.Time`.
