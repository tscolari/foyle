# foyle templates Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Configurable frontmatter and folder layout through Go `text/template`, with the git remote exposed to templates.

**Architecture:** `internal/gitinfo` parses remote URLs. A new `internal/tmpl` owns the template data, the helpers, parsing, validation and rendering: the path to segments, and the frontmatter YAML to a node. `internal/config` gains `path`, `frontmatter` and `remote`. `internal/archive` takes rendered path segments and an optional user frontmatter node, and nests its own keys under `foyle:` when one is given. `cmd/foyle` loads and validates templates before reading sessions. The spec's homenix part lives in a separate, personal repo and is tracked outside this plan.

**Tech Stack:** Go 1.26, `text/template` + `text/template/parse`, `go.yaml.in/yaml/v3`, cobra, testify `require`.

**Spec:** `docs/superpowers/specs/2026-12-04-templates-design.md`

## Global Constraints

- The repo is public: no emails other than `*@users.noreply.github.com`, no real org, repo, ticket, workspace or path names. Examples use `acme/core`, ticket `1234`, workspace `1234-fix-cache`, repo dir `app`. Run `bash scripts/privacy-check.sh` after staging, before every commit.
- Commit with the repo's configured identity, then check `git log -1 --format='%ae %ce'`. Never push. Don't set `GIT_AUTHOR_*`/`GIT_COMMITTER_*`.
- Tests use testify `require`, `t.Context()` where a context is needed, `t.TempDir()`, `HOME` set to a temp dir, and `FOYLE_OMP_HOME`. Never touch the real `~/.omp` or `~/.config`. No sleeps.
- Before each commit, all of these must pass: `go test -race ./...`, `go vet ./...`, `gofmt -l .` (empty) and `golangci-lint run ./...`. Check exit codes; don't pipe test output through a filter without `set -o pipefail`.
- Exact values from the spec:
  - Config keys `path`, `frontmatter`, `remote`. Defaults: `path={{.repo}}/{{.ticket}}`, no frontmatter, `remote=origin`.
  - Template variables `.repo .ticket .branch .workspace .remote.url .remote.host .remote.owner .remote.name .harness .session .title .cwd .source .models .started .ended .archived`.
  - `path` may use only `.repo .ticket .branch .workspace .remote.*`.
  - Helpers: `date <layout> <time>` (empty for a zero time), `default <fallback> <value>`, `lower`, `upper`, `trim`, `replace <old> <new> <s>`.
  - Templates run with `missingkey=error`.
  - With a frontmatter template, foyle's keys go under a single `foyle:` key in today's order. `version` replaces today's `foyle` key, and `template_sha256` comes last. Without a template, the output is byte-identical to today's.
  - `template_sha256` is the sha256 of the frontmatter file's bytes.
  - New flag `--repo-dir`.

## Review Focus

- A template value that renders to text YAML would read as another type (`"1234"`, `"true"`, `"null"`, a date): it must stay a quoted string (Task 3 test).
- A frontmatter file that is a list or a scalar at the top level, or empty: a clear config error (Task 3 test).
- The rerun check against files written before this change (top-level `source_sha256`, no `foyle:` key), with and without a template now configured (Task 4 test).
- A remote URL with credentials (`https://user:token@host/owner/name`): `.remote.url` must not leak the token into the archive. Strip the userinfo (Task 1 test).
- The config read when `--dest` is given but the config file is absent or broken. Absent is fine. Broken is a failure, and `--force` downgrades it to a warning (Task 5 test).

---

### Task 1: Remote URLs in gitinfo

**Files:**
- Modify: `internal/gitinfo/gitinfo.go`
- Test: `internal/gitinfo/gitinfo_test.go`

**Interfaces:**
- Produces:
  - `type Remote struct { URL, Host, Owner, Name string }`
  - `func ParseRemote(url string) Remote`: handles scp (`git@host:owner/name.git`), `https://`, `ssh://` with a port, and `file://`/local paths (Host empty, Name = last segment). `.git` is stripped from Name. Owner is everything between the host and the last segment. Userinfo is stripped from `URL` (`https://user:token@host/…` → `https://host/…`). Anything unparseable gives `Remote{URL: <stripped url>}`.
  - `func RemoteURL(repoDir, name string) (string, error)`: `git -C <repoDir> remote get-url <name>`. A missing remote returns `"", nil`. Other failures return an error.

- [ ] **Step 1: Write the failing tests:** a `TestParseRemote` table (scp with and without `.git`, https, ssh with a port and a nested owner `a/b`, https with `user:token` userinfo, which `URL` must drop, a local path, garbage); `TestRemoteURLMissingIsEmpty`; `TestRemoteURL` (a temp repo with `origin` set). The privacy check's email pattern matches scp-form and userinfo URLs, so build those fixtures from parts in the test (`"git" + "@" + "example.com:acme/core.git"`) rather than writing them as one literal.
- [ ] **Step 2: Run** `go test -race ./internal/gitinfo/`. Expected: FAIL, undefined.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gitinfo): parse remote URLs`

### Task 2: Config keys

**Files:**
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `Config{ Dest, Path, Frontmatter, Remote string }`.
  - `Path` is the raw template, with no `~` expansion.
  - `Frontmatter` is resolved to an absolute path: `~` expanded, and a relative path joined with `filepath.Dir(<config path as given>)`, without resolving symlinks.
  - `Remote` is the remote name.
  - `Load` keeps its signature. Defaults are applied by the caller (Task 5), not by `Load`.

- [ ] **Step 1: Write the failing tests:** `TestLoadTemplateKeys`; `TestFrontmatterRelativeToConfigDir`; `TestFrontmatterRelativeToSymlinkedConfigPath` (the config is a symlink into another dir, and the frontmatter resolves next to the link, not the target); `TestFrontmatterTilde`; unknown keys still fail.
- [ ] **Step 2: Run** `go test -race ./internal/config/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit** `feat(config): path, frontmatter and remote keys`

### Task 3: The template package

**Files:**
- Create: `internal/tmpl/tmpl.go`, `internal/tmpl/frontmatter.go`
- Test: `internal/tmpl/tmpl_test.go`, `internal/tmpl/frontmatter_test.go`

**Interfaces:**
- Consumes: `gitinfo.Remote` (Task 1), `transcript.Transcript`.
- Produces:
  - `type RunData struct { Repo, Ticket, Branch, Workspace string; Remote gitinfo.Remote; Archived time.Time }`
  - `func SessionData(r RunData, t transcript.Transcript) map[string]any`: the full variable map, keyed as the spec lists (`remote` is a nested map with `url`, `host`, `owner`, `name`; `models` a `[]string`; times `time.Time`).
  - `func PathData(r RunData) map[string]any`: only `repo`, `ticket`, `branch`, `workspace` and `remote`.
  - `type Templates struct { /* parsed path and frontmatter */ }`
  - `func Load(pathTmpl, frontmatterFile string) (*Templates, error)`:
    - parses `pathTmpl` and, when `frontmatterFile != ""`, reads it as YAML;
    - the top level must be a mapping, a top-level key `foyle` is an error, and every string scalar (keys excluded) is parsed as a template;
    - errors name the file and the YAML line;
    - records the sha256 of the frontmatter file's bytes.
  - `func (t *Templates) UsesRemote() bool`: true when any parsed tree has a field chain starting with `remote`, found by walking `parse.Tree`.
  - `func (t *Templates) Validate() error`: renders both against sample data (non-empty strings, non-zero times, one model). Errors name the file and line.
  - `func (t *Templates) RenderPath(r RunData) ([]string, error)`: renders, splits on `/`, and refuses an empty segment, `.`, `..`, or one containing `\` or NUL.
  - `func (t *Templates) RenderFrontmatter(r RunData, tr transcript.Transcript) (*yaml.Node, error)`: a copy of the parsed mapping with every string scalar rendered and given an explicit `!!str` tag, so it encodes quoted when needed. It returns nil when there is no frontmatter file.
  - `func (t *Templates) FrontmatterSHA() string`: `""` when there is no frontmatter file.
  - Helpers: `date`, `default`, `lower`, `upper`, `trim`, `replace`, as in the Global Constraints. `date` accepts a `time.Time` and gives `""` for a zero one.

- [ ] **Step 1: Write the failing tests**
  - `TestRenderPathDefault`: `{{.repo}}/{{.ticket}}` with `app`/`1234` gives `[app 1234]`.
  - `TestRenderPathRemoteWithFallback`: `{{.remote.name | default .repo}}/{{.ticket}}` gives `[core 1234]` when there's a remote and `[app 1234]` without one.
  - `TestRenderPathNestedOwner`: `{{.remote.owner}}/{{.remote.name}}` with owner `a/b` gives three segments.
  - `TestRenderPathRefusesUnsafe`: table over `..`, empty, `a\b`.
  - `TestPathRejectsSessionVariables`: `{{.title}}` or `{{.archived}}` in `path` fails `Validate`.
  - `TestFrontmatterRendersNestedAndLists`: the user's example (`Origin`, `Created At` with `date "2006-01-02"`, a `Tags` list) gives `[[core 1234]]`, `[[2026-12-04]]` and `[llm-archive]`.
  - `TestFrontmatterKeepsNonStrings`: a number, a boolean and a null pass through untouched.
  - `TestFrontmatterStringsStayStrings` (Review Focus): values rendering to `1234`, `true`, `null` and `2026-01-01` encode as quoted strings and read back as strings.
  - `TestFrontmatterHostileTitle`: a title with `"`, `:` and a newline gives valid YAML that reads back exactly.
  - `TestFrontmatterTopLevelMustBeMapping` (Review Focus): a list, a scalar and an empty file each give an error naming the file.
  - `TestFrontmatterRejectsFoyleKey`.
  - `TestValidateNamesFileAndLine`: a typo'd `.tickt` (with `missingkey=error`), an unknown helper, and a YAML syntax error.
  - `TestUsesRemote`: true for `{{.remote.name}}` in either template, false otherwise.
  - `TestFrontmatterSHA`: equals sha256 of the file bytes, and is empty without a file.
- [ ] **Step 2: Run** `go test -race ./internal/tmpl/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit** `feat(tmpl): path and frontmatter templates`

### Task 4: Archive layout and frontmatter

**Files:**
- Modify: `internal/archive/archive.go`, `internal/archive/markdown.go`
- Test: `internal/archive/archive_test.go`

**Interfaces:**
- Consumes: `*yaml.Node` from `tmpl.RenderFrontmatter` (Task 3).
- Produces:
  - `Meta` gains `Dir []string` (the rendered path segments), `User *yaml.Node` (nil without a template) and `TemplateSHA string`. `Repo` and `Ticket` stay, since they still fill foyle's own keys.
  - `Path(dest, m, t)`: joins `dest`, `m.Dir...` and today's file name. `m.Repo` and `m.Ticket` are still checked on their own as today. The backstop is that the result stays under `dest`.
  - `Render`:
    - with `m.User == nil` the output is byte-identical to today's;
    - otherwise the frontmatter is the user mapping, then `foyle:` holding today's keys in order, with `version` in place of `foyle` and `template_sha256` last.
  - `frontmatterSHA` → `func storedHashes(data []byte) (source, template string, ok bool)`: reads `source_sha256` and `template_sha256` from the top level or from under `foyle:`.
  - `Write` returns `Unchanged` only when the source hashes match *and* the stored template hash equals `m.TemplateSHA` (a missing hash counts as `""`).

- [ ] **Step 1: Write the failing tests**
  - `TestRenderWithoutTemplateUnchanged`: the bytes equal a fixture rendered by today's code. Add the fixture as `testdata/flat.md` before changing the code.
  - `TestRenderWithTemplate`: the user keys come first, foyle's are under `foyle:`, `version` is there, and `template_sha256` is last.
  - `TestPathUsesDir`: `Dir [core 1234]` puts the file under `dest/core/1234/`.
  - `TestPathStillRefusesUnsafeRepoTicket`.
  - `TestRerunTable` (Review Focus), one subtest per row of the spec's rerun table. Each writes a file with one config and reruns with another, and checks the `Result`. It includes a flat file from today's code.
- [ ] **Step 2: Run** `go test -race ./internal/archive/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit** `feat(archive): rendered path and user frontmatter`

### Task 5: Wiring in `foyle archive`

**Files:**
- Modify: `cmd/foyle/archive.go`
- Test: `cmd/foyle/archive_test.go`

**Interfaces:**
- Consumes: everything above.
- Produces:
  - Flag `--repo-dir`. When it's not given, it is derived from `--worktree` as today, only when needed, and a failure leaves it empty.
  - The config is loaded on every run, with `--dest` overriding only `dest`. Defaults apply here: `Path` → `{{.repo}}/{{.ticket}}`, `Remote` → `origin`.
  - Before any session is read: `tmpl.Load`, `Validate`, and `RenderPath` against the real run data. When `UsesRemote()`, the remote comes from `gitinfo.RemoteURL(repoDir, cfg.Remote)`; with no `repoDir` (or no remote) `.remote` is empty. Template errors are failures like any other: exit 1, or a `warning:` with exit 0 under `--force`, and nothing is written.
  - When a template uses no `.remote`, no git runs if the flags give everything else.

- [ ] **Step 1: Write the failing tests**
  - `TestArchiveTemplatedPathAndFrontmatter`: a temp config with the user's example and an scp-form `origin` for `acme/core` (built from parts, as in Task 1). The file lands under `dest/core/1234/`, and the frontmatter has `Origin: "[[core 1234]]"`.
  - `TestArchiveConfigReadWithDest`: `--dest` plus a config with `path` uses that path.
  - `TestArchiveBrokenConfigWithDest` (Review Focus): exit 1, and with `--force` a `warning:` and exit 0. An absent config with `--dest` is fine.
  - `TestArchiveTemplateErrorBeforeSessions`: a typo'd template gives exit 1, nothing written, and no session read. Check that by placing a corrupt session that would otherwise produce its own error.
  - `TestArchiveNoRemoteFallsBack`: worktree gone, no `--repo-dir`, and a `default .repo` path gives `dest/app/1234/`.
  - `TestArchiveRepoDirOnRecoveryPath`: worktree gone, `--repo-dir` given, and the remote name is used.
  - `TestArchiveNoGitWithoutRemote`: `PATH` contains no `git`, the flags give everything, and the default template still succeeds.
- [ ] **Step 2: Run** `go test -race ./cmd/foyle/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: templates in foyle archive`

### Task 6: README and example hook

**Files:**
- Modify: `README.md`, `examples/worktool-pre-end`

- [ ] **Step 1:** Add a README "Templates" section:
  - the three config keys and their defaults;
  - the variable table and the helpers;
  - the vault example, with synthetic values;
  - the rerun table;
  - the `foyle:` nesting;
  - `--repo-dir`.

  Update the configuration and flag sections. The example hook and its README copy pass `--repo-dir "$WORK_REPO"` and stay byte-identical to each other.
- [ ] **Step 2:** Check every flag, key, variable and message against the code by running the binary on synthetic data.
- [ ] **Step 3:** Privacy check, then **commit** `docs: templates`

