package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/harness"
	"github.com/tscolari/foyle/internal/transcript"
)

// base is the synthetic sessions' clock; ts(n) is n seconds after it.
var base = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func ts(n int) string { return base.Add(time.Duration(n) * time.Second).Format(time.RFC3339Nano) }

// fixture is a temp git repo <root>/app on main with a linked worktree
// <root>/wt on me/1234/fix-cache, an empty HOME, an omp home given through
// FOYLE_OMP_HOME, and a destination that doesn't exist yet.
type fixture struct {
	root, app, wt, home, omp, dest string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fixture{
		root: root,
		app:  filepath.Join(root, "app"),
		wt:   filepath.Join(root, "wt"),
		home: filepath.Join(root, "home"),
		omp:  filepath.Join(root, "omp"),
		dest: filepath.Join(root, "dest"),
	}
	require.NoError(t, os.Mkdir(f.home, 0o755))
	t.Setenv("HOME", f.home)
	t.Setenv("FOYLE_OMP_HOME", f.omp)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	require.NoError(t, os.Mkdir(f.app, 0o755))
	f.git(t, f.app, "init", "-q", "-b", "main")
	f.git(t, f.app, "commit", "-q", "--allow-empty", "-m", "init")
	f.git(t, f.app, "worktree", "add", "-q", "-b", "me/1234/fix-cache", f.wt)
	require.NoError(t, os.Mkdir(filepath.Join(f.wt, "internal"), 0o755))
	return f
}

func (f *fixture) git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=foyle test", "-c", "user.email=test@users.noreply.github.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// sessionJSONL is an omp session with id, recorded in cwd, with one exchange
// per entry of at: a user message at at[i] seconds and a reply a second later.
func sessionJSONL(t *testing.T, id, cwd string, at ...int) []byte {
	t.Helper()
	recs := []map[string]any{{"type": "session", "version": 3, "id": id, "timestamp": ts(0), "cwd": cwd}}
	parent := any(nil)
	for i, n := range at {
		for j, role := range []string{"user", "assistant"} {
			rid := id + "-" + string(rune('a'+i)) + string(rune('0'+j))
			msg := map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": role + " text"}}}
			if role == "assistant" {
				msg["model"] = "synthetic-model"
			}
			recs = append(recs, map[string]any{"type": "message", "id": rid, "parentId": parent, "timestamp": ts(n + j), "message": msg})
			parent = rid
		}
	}
	var buf bytes.Buffer
	for _, r := range recs {
		line, err := json.Marshal(r)
		require.NoError(t, err)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// ompDir is omp's own session directory for a canonical cwd outside HOME:
// "-tmp-<rel>" inside the temp dir, "--<abs>--" anywhere else, with "/" as
// "-". Where t.TempDir lands relative to os.TempDir differs by platform.
func (f *fixture) ompDir(cwd string) string {
	encode := strings.NewReplacer("/", "-").Replace
	name := "--" + encode(strings.TrimPrefix(cwd, "/")) + "--"
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		tmp = filepath.Clean(os.TempDir())
	}
	if rel, err := filepath.Rel(tmp, cwd); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		name = "-tmp-" + encode(rel)
	}
	return filepath.Join(f.omp, "agent", "sessions", name)
}

// local writes a session file into the omp home's directory for cwd.
func (f *fixture) local(t *testing.T, cwd, file string, data []byte) {
	t.Helper()
	dir := f.ompDir(cwd)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), data, 0o644))
}

// tarOf writes a tar holding the given files at the top level and returns
// its path.
func (f *fixture) tarOf(t *testing.T, files map[string][]byte) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, data := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}))
		_, err := tw.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	p := filepath.Join(f.root, "omp-sessions.tar")
	require.NoError(t, os.WriteFile(p, buf.Bytes(), 0o644))
	return p
}

// archiveFile is the path a session started 10s after base gets for ticket.
func (f *fixture) archiveFile(ticket, id string) string {
	return filepath.Join(f.dest, "app", ticket, "2026-01-02T03-04-15Z-omp-"+id+".md")
}

type result struct {
	stdout, stderr string
	code           int
}

func runArchive(t *testing.T, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(t.Context(), append([]string{"archive"}, args...), &out, &errb)
	return result{stdout: out.String(), stderr: errb.String(), code: code}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(data)
}

func TestArchiveWritesSessions(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	want := f.archiveFile("1234", "sess-0001")
	require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.Empty(t, r.stderr)

	got := readFile(t, want)
	require.Contains(t, got, "\nrepo: app\n")
	require.Contains(t, got, "\nticket: \"1234\"\n")
	require.Contains(t, got, "\nworkspace: wt\n")
	require.Contains(t, got, "\nbranch: me/1234/fix-cache\n")
	require.Contains(t, got, "\nsource: local\n")
	require.Contains(t, got, "\nfoyle: "+version+"\n")
}

func TestArchiveRerunUnchanged(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	require.Equal(t, 0, runArchive(t, "--dest", f.dest).code)
	before := readFile(t, f.archiveFile("1234", "sess-0001"))

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "unchanged "+f.archiveFile("1234", "sess-0001")+"\n0 written, 0 updated, 1 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.Equal(t, before, readFile(t, f.archiveFile("1234", "sess-0001")))

	// The session grows: the file is rewritten.
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10, 20))
	r = runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "updated "+f.archiveFile("1234", "sess-0001")+"\n0 written, 1 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
}

func TestArchiveImportTar(t *testing.T) {
	f := newFixture(t)
	tarPath := f.tarOf(t, map[string][]byte{"s2.jsonl": sessionJSONL(t, "sess-0002", "/beam/wt", 10)})
	t.Chdir(f.wt)

	// A relative import path is recorded as an absolute one.
	r := runArchive(t, "--dest", f.dest, "--import", "omp=../"+filepath.Base(tarPath))
	require.Equal(t, 0, r.code, r.stderr)
	want := f.archiveFile("1234", "sess-0002")
	require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.Contains(t, readFile(t, want), "\nsource: import:"+tarPath+"\n")
}

func TestArchiveImportErrors(t *testing.T) {
	for _, tc := range []struct {
		name, spec, want string
	}{
		{name: "unknown harness", spec: "bogus=x", want: `--import "bogus=x": unknown harness "bogus"`},
		{name: "malformed", spec: "x", want: `--import "x": want <harness>=<path>`},
		{name: "missing", spec: "omp=missing.tar", want: "missing.tar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
			t.Chdir(f.wt)
			wrote := "wrote " + f.archiveFile("1234", "sess-0001") + "\n1 written, 0 updated, 0 unchanged, 0 skipped, 1 failed\n"

			// The import fails; the local session is still written.
			r := runArchive(t, "--dest", f.dest, "--import", tc.spec)
			require.Equal(t, 1, r.code)
			require.Contains(t, r.stderr, tc.want)
			require.Equal(t, wrote, r.stdout)

			require.NoError(t, os.RemoveAll(f.dest))
			r = runArchive(t, "--dest", f.dest, "--import", tc.spec, "--force")
			require.Equal(t, 0, r.code, r.stderr)
			require.True(t, strings.HasPrefix(r.stderr, "warning: "), r.stderr)
			require.Contains(t, r.stderr, tc.want)
			require.Equal(t, wrote, r.stdout)
		})
	}
}

// An unreadable import entry is named <import path>:<entry>.
func TestArchiveUnreadableImportEntry(t *testing.T) {
	f := newFixture(t)
	corrupt := append(sessionJSONL(t, "sess-0003", "/beam/wt", 10), []byte("{not json\n{}\n")...)
	tarPath := f.tarOf(t, map[string][]byte{"s3.jsonl": corrupt})
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest, "--import", "omp="+tarPath)
	require.Equal(t, 1, r.code)
	require.True(t, strings.HasPrefix(r.stderr, "import:"+tarPath+":s3.jsonl: "), r.stderr)
	require.Equal(t, "0 written, 0 updated, 0 unchanged, 0 skipped, 1 failed\n", r.stdout)
}

// A tar taken while omp was creating a file holds an empty one: it's noted
// and skipped, not a failure. A file with records but no header still fails.
func TestArchiveImportNoSessionYet(t *testing.T) {
	f := newFixture(t)
	tarPath := f.tarOf(t, map[string][]byte{
		"s2.jsonl": sessionJSONL(t, "sess-0002", "/beam/wt", 10),
		"s3.jsonl": nil,
	})
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest, "--import", "omp="+tarPath)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "note: import:"+tarPath+":s3.jsonl: no session yet\n", r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0002")+"\n1 written, 0 updated, 0 unchanged, 1 skipped, 0 failed\n", r.stdout)

	headerless := sessionJSONL(t, "sess-0004", "/beam/wt", 10)
	headerless = headerless[bytes.IndexByte(headerless, '\n')+1:]
	tarPath = f.tarOf(t, map[string][]byte{"s4.jsonl": headerless})
	r = runArchive(t, "--dest", f.dest, "--import", "omp="+tarPath)
	require.Equal(t, 1, r.code)
	require.Equal(t, "import:"+tarPath+":s4.jsonl: no session record\n", r.stderr)
}

// With --force, a failure that leaves nothing to do is a warning too.
func TestArchiveForceDowngradesRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  func(f *fixture) string
		args func(f *fixture) []string
		want string
	}{
		{
			name: "no dest",
			dir:  func(f *fixture) string { return f.wt },
			args: func(*fixture) []string { return nil },
			want: "no destination: pass --dest or set dest in ~/.config/foyle/config",
		},
		{
			name: "ticket refusal",
			dir:  func(f *fixture) string { return f.app },
			args: func(f *fixture) []string { return []string{"--dest", f.dest} },
			want: "cannot tell the ticket from branch main; pass --ticket",
		},
		{
			name: "unsafe ticket",
			dir:  func(f *fixture) string { return f.wt },
			args: func(f *fixture) []string { return []string{"--dest", f.dest, "--ticket", "../x"} },
			want: "must be a single path segment",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.local(t, tc.dir(f), "s1.jsonl", sessionJSONL(t, "sess-0001", tc.dir(f), 10))
			t.Chdir(tc.dir(f))

			r := runArchive(t, tc.args(f)...)
			require.Equal(t, 1, r.code)
			require.Contains(t, r.stderr, tc.want)
			require.NotContains(t, r.stderr, "warning:")

			r = runArchive(t, append(tc.args(f), "--force")...)
			require.Equal(t, 0, r.code)
			require.Equal(t, 1, strings.Count(r.stderr, "\n"), r.stderr)
			require.True(t, strings.HasPrefix(r.stderr, "warning: "), r.stderr)
			require.Contains(t, r.stderr, tc.want)
			require.Empty(t, r.stdout)
			require.NoDirExists(t, f.dest)
		})
	}
}

// Cobra's own flag errors stay fatal under --force.
func TestArchiveForceFlagErrorFatal(t *testing.T) {
	f := newFixture(t)
	t.Chdir(f.wt)

	r := runArchive(t, "--force", "--no-such-flag")
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "unknown flag")
}

func TestArchiveDuplicatePrefersLater(t *testing.T) {
	for _, tc := range []struct {
		name              string
		localAt, importAt []int
		importLater       bool
	}{
		{name: "import later", localAt: []int{10}, importAt: []int{10, 60}, importLater: true},
		{name: "local later", localAt: []int{10, 60}, importAt: []int{10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, tc.localAt...))
			tarPath := f.tarOf(t, map[string][]byte{"s1.jsonl": sessionJSONL(t, "sess-0001", "/beam/wt", tc.importAt...)})
			localName := filepath.Join(f.ompDir(f.wt), "s1.jsonl")
			importName := "import:" + tarPath + ":s1.jsonl"
			wantSource, loser := "local", importName
			if tc.importLater {
				wantSource, loser = "import:"+tarPath, localName
			}
			t.Chdir(f.wt)

			r := runArchive(t, "--dest", f.dest, "--import", "omp="+tarPath)
			require.Equal(t, 0, r.code, r.stderr)
			want := f.archiveFile("1234", "sess-0001")
			require.Equal(t, "duplicate "+loser+"\nwrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
			require.Contains(t, readFile(t, want), "\nsource: "+wantSource+"\n")
		})
	}
}

// Two harnesses can use the same id for different sessions: only the same
// harness and id is a duplicate.
func TestDedupeKeyedOnHarnessAndID(t *testing.T) {
	s := func(h, id, name string, ended int) session {
		return session{
			t:   transcript.Transcript{Harness: h, ID: id, Ended: base.Add(time.Duration(ended) * time.Second)},
			ref: harness.SessionRef{Name: name},
		}
	}
	var out bytes.Buffer
	kept := dedupe(&out, []session{
		s("omp", "sess-0001", "omp-local", 1),
		s("other", "sess-0001", "other-local", 1),
		s("omp", "sess-0001", "omp-import", 2),
	})
	var names []string
	for _, k := range kept {
		names = append(names, k.ref.Name)
	}
	require.Equal(t, []string{"omp-import", "other-local"}, names)
	require.Equal(t, "duplicate omp-local\n", out.String())
}

// corruptHeader is a session file whose first record can't be parsed.
var corruptHeader = []byte("{not json\n{}\n")

// A header Find can't read in the worktree's own directory is a failure;
// the other session is still written.
func TestArchiveCorruptHeaderInOwnDir(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.local(t, f.wt, "s2.jsonl", corruptHeader)
	name := filepath.Join(f.ompDir(f.wt), "s2.jsonl")
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 1, r.code)
	require.True(t, strings.HasPrefix(r.stderr, name+": "), r.stderr)
	require.Equal(t, 1, strings.Count(r.stderr, "\n"), r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 1 failed\n", r.stdout)

	r = runArchive(t, "--dest", f.dest, "--force")
	require.Equal(t, 0, r.code)
	require.True(t, strings.HasPrefix(r.stderr, "warning: "+name+": "), r.stderr)
	require.Equal(t, "unchanged "+f.archiveFile("1234", "sess-0001")+"\n0 written, 0 updated, 1 unchanged, 0 skipped, 1 failed\n", r.stdout)
}

// A corrupt file in a sibling workspace's directory can't be attributed: it's
// noted and the run doesn't fail.
func TestArchiveCorruptSiblingNoted(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	sibling := f.wt + "-v2"
	f.local(t, sibling, "s9.jsonl", corruptHeader)
	name := filepath.Join(f.ompDir(sibling), "s9.jsonl")
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.True(t, strings.HasPrefix(r.stderr, "note: "+name+": "), r.stderr)
	require.Equal(t, 1, strings.Count(r.stderr, "\n"), r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.FileExists(t, f.archiveFile("1234", "sess-0001"))
}

func TestArchiveNoSessions(t *testing.T) {
	f := newFixture(t)
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "no sessions\n", r.stdout)
	require.NoDirExists(t, f.dest)
}

func TestArchiveSkipsEmptySessions(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt))
	f.local(t, f.wt, "s2.jsonl", sessionJSONL(t, "sess-0002", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0002")+"\n1 written, 0 updated, 0 unchanged, 1 skipped, 0 failed\n", r.stdout)
}

func TestArchiveNoDest(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t)
	require.Equal(t, 1, r.code)
	require.Equal(t, "no destination: pass --dest or set dest in ~/.config/foyle/config\n", r.stderr)
	require.Empty(t, r.stdout)
}

func TestArchiveDestFromConfig(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	cfg := filepath.Join(f.home, ".config", "foyle", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfg), 0o755))
	require.NoError(t, os.WriteFile(cfg, []byte("dest=~/archive\n"), 0o644))
	t.Chdir(f.wt)

	r := runArchive(t)
	require.Equal(t, 0, r.code, r.stderr)
	require.FileExists(t, filepath.Join(f.home, "archive", "app", "1234", "2026-01-02T03-04-15Z-omp-sess-0001.md"))
}

// A relative --dest is taken from the current directory and made absolute.
func TestArchiveRelativeDest(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", filepath.Join("..", "dest"))
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
}

func TestArchiveTicketRefusal(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.app, "s1.jsonl", sessionJSONL(t, "sess-0001", f.app, 10))
	t.Chdir(f.app)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 1, r.code)
	require.Equal(t, "cannot tell the ticket from branch main; pass --ticket\n", r.stderr)
	require.NoDirExists(t, f.dest)

	r = runArchive(t, "--dest", f.dest, "--ticket", "1234")
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, readFile(t, f.archiveFile("1234", "sess-0001")), "\nbranch: main\n")
}

func TestArchiveUnsafeTicket(t *testing.T) {
	for _, args := range [][]string{
		{"--ticket", "../x"},
		{"--ticket", ".."},
		{"--repo", "../x"},
		{"--repo", "."},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newFixture(t)
			f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
			t.Chdir(f.wt)

			r := runArchive(t, append([]string{"--dest", f.dest}, args...)...)
			require.Equal(t, 1, r.code)
			require.Contains(t, r.stderr, "must be a single path segment")
			require.Empty(t, r.stdout)
			require.NoDirExists(t, f.dest)
			entries, err := os.ReadDir(f.root)
			require.NoError(t, err)
			for _, e := range entries {
				require.Contains(t, []string{"app", "wt", "home", "omp"}, e.Name())
			}
		})
	}
}

func TestArchiveUnreadableSession(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	corrupt := append(sessionJSONL(t, "sess-0002", f.wt, 10), []byte("{not json\n"+`{"type":"title","title":"t"}`+"\n")...)
	f.local(t, f.wt, "s2.jsonl", corrupt)
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 1, r.code)
	name := filepath.Join(f.ompDir(f.wt), "s2.jsonl")
	require.True(t, strings.HasPrefix(r.stderr, name+": "), r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 1 failed\n", r.stdout)
	require.FileExists(t, f.archiveFile("1234", "sess-0001"))

	r = runArchive(t, "--dest", f.dest, "--force")
	require.Equal(t, 0, r.code)
	require.True(t, strings.HasPrefix(r.stderr, "warning: "+name+": "), r.stderr)
	require.Equal(t, "unchanged "+f.archiveFile("1234", "sess-0001")+"\n0 written, 0 updated, 1 unchanged, 0 skipped, 1 failed\n", r.stdout)
}

func TestArchiveDryRun(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest, "--dry-run")
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "would write "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.NoDirExists(t, f.dest)
}

func TestArchiveFromSubdirectory(t *testing.T) {
	f := newFixture(t)
	sub := filepath.Join(f.wt, "internal")
	f.local(t, sub, "s1.jsonl", sessionJSONL(t, "sess-0001", sub, 10))
	t.Chdir(sub)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	want := f.archiveFile("1234", "sess-0001")
	require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.Contains(t, readFile(t, want), "\nworkspace: wt\n")
}

// The pre-end hook may run after the worktree directory is gone: with the
// repo and branch (or ticket) given, no git lookup is needed.
func TestArchiveWorktreeGone(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantBranch string
	}{
		{name: "branch", args: []string{"--branch", "me/1234/fix-cache"}, wantBranch: "me/1234/fix-cache"},
		{name: "ticket", args: []string{"--ticket", "1234"}, wantBranch: `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
			require.NoError(t, os.RemoveAll(f.wt))
			t.Chdir(f.root)

			r := runArchive(t, append([]string{"--dest", f.dest, "--worktree", f.wt, "--repo", "app"}, tc.args...)...)
			require.Equal(t, 0, r.code, r.stderr)
			want := f.archiveFile("1234", "sess-0001")
			require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
			got := readFile(t, want)
			require.Contains(t, got, "\nworkspace: wt\n")
			require.Contains(t, got, "\nbranch: "+tc.wantBranch+"\n")
		})
	}
}

// A gone worktree without --repo still needs git, and says so.
func TestArchiveWorktreeGoneNeedsRepo(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.RemoveAll(f.wt))
	t.Chdir(f.root)

	r := runArchive(t, "--dest", f.dest, "--worktree", f.wt, "--branch", "me/1234/fix-cache")
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "repo name")
}

func runArchiveCtx(ctx context.Context, args ...string) result {
	var out, errb bytes.Buffer
	code := run(ctx, append([]string{"archive"}, args...), &out, &errb)
	return result{stdout: out.String(), stderr: errb.String(), code: code}
}

// A cancelled run stops, and --force doesn't turn that into success.
func TestArchiveCancelledIsFatalUnderForce(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.local(t, f.wt, "s2.jsonl", corruptHeader)
	t.Chdir(f.wt)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	r := runArchiveCtx(ctx, "--dest", f.dest, "--force")
	require.Equal(t, 1, r.code)
	require.Equal(t, "context canceled\n", r.stderr)
	require.Empty(t, r.stdout)
	require.NoDirExists(t, f.dest)
}

// A signal's cancel cause sets the exit code to 128 plus the signal number.
func TestArchiveInterruptedExitCode(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(interrupted{os.Interrupt})

	r := runArchiveCtx(ctx, "--dest", f.dest, "--force")
	require.Equal(t, 130, r.code)
	require.Equal(t, "interrupted: interrupt\n", r.stderr)
	require.NoDirExists(t, f.dest)
}

// vaultPath is the spec's example layout: the remote's name, or the repo's.
const vaultPath = "{{.remote.name | default .repo}}/{{.ticket}}"

// writeConfig writes ~/.config/foyle/config and, when frontmatter isn't "",
// frontmatter.yaml next to it, and returns the config's path.
func (f *fixture) writeConfig(t *testing.T, config, frontmatter string) string {
	t.Helper()
	p := filepath.Join(f.home, ".config", "foyle", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(config), 0o644))
	if frontmatter != "" {
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(p), "frontmatter.yaml"), []byte(frontmatter), 0o644))
	}
	return p
}

// addOrigin gives the main repo an scp-form origin for acme/core, built from
// parts so the privacy check's email pattern doesn't match the source.
func (f *fixture) addOrigin(t *testing.T, name string) {
	t.Helper()
	f.git(t, f.app, "remote", "add", name, "git"+"@"+"example.com:acme/core.git")
}

// startedFile is the file name a session started 10s after base gets.
func startedFile(id string) string { return "2026-01-02T03-04-15Z-omp-" + id + ".md" }

func TestArchiveTemplatedPathAndFrontmatter(t *testing.T) {
	f := newFixture(t)
	f.addOrigin(t, "origin")
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	fm := "Origin: \"[[{{.remote.name | default .repo}} {{.ticket}}]]\"\n" +
		"Created At: \"[[{{.archived | date \\\"2006-01-02\\\"}}]]\"\n" +
		"Tags:\n  - llm-archive\n"
	f.writeConfig(t, "dest="+f.dest+"\npath="+vaultPath+"\nfrontmatter=frontmatter.yaml\n", fm)
	t.Chdir(f.wt)

	r := runArchive(t)
	require.Equal(t, 0, r.code, r.stderr)
	want := filepath.Join(f.dest, "core", "1234", startedFile("sess-0001"))
	require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	got := readFile(t, want)
	require.True(t, strings.HasPrefix(got, "---\nOrigin: \"[[core 1234]]\"\nCreated At: \"[["), got)
	require.Contains(t, got, "\nTags:\n  - llm-archive\nfoyle:\n")
	require.Contains(t, got, "\n  repo: app\n")
	require.Contains(t, got, "\n  version: "+version+"\n")
	sum := sha256.Sum256([]byte(fm))
	require.Contains(t, got, "\n  template_sha256: "+hex.EncodeToString(sum[:])+"\n---\n")

	r = runArchive(t)
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "unchanged "+want+"\n0 written, 0 updated, 1 unchanged, 0 skipped, 0 failed\n", r.stdout)
}

// --dest overrides only dest: the config's path still applies.
func TestArchiveConfigReadWithDest(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.writeConfig(t, "dest="+filepath.Join(f.root, "elsewhere")+"\npath={{.ticket}}/{{.repo}}\n", "")
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.FileExists(t, filepath.Join(f.dest, "1234", "app", startedFile("sess-0001")))
	require.NoDirExists(t, filepath.Join(f.root, "elsewhere"))
}

// Empty path= and remote= mean unset: the defaults apply.
func TestArchiveEmptyConfigValuesAreDefaults(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.writeConfig(t, "path=\nremote=\n", "")
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest)
	require.Equal(t, 0, r.code, r.stderr)
	require.FileExists(t, f.archiveFile("1234", "sess-0001"))
}

// With --dest, an absent config is fine and a broken one is a failure,
// downgraded to a warning by --force; either way nothing is written.
func TestArchiveBrokenConfigWithDest(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest, "--dry-run")
	require.Equal(t, 0, r.code, r.stderr)
	require.Empty(t, r.stderr)

	cfg := f.writeConfig(t, "bogus=1\n", "")
	r = runArchive(t, "--dest", f.dest)
	require.Equal(t, 1, r.code)
	require.Equal(t, cfg+" line 1: unknown key \"bogus\"\n", r.stderr)
	require.Empty(t, r.stdout)
	require.NoDirExists(t, f.dest)

	r = runArchive(t, "--dest", f.dest, "--force")
	require.Equal(t, 0, r.code)
	require.Equal(t, "warning: "+cfg+" line 1: unknown key \"bogus\"\n", r.stderr)
	require.Empty(t, r.stdout)
	require.NoDirExists(t, f.dest)
}

// A template error fails the run before any session is found or read: the
// corrupt session's own error never shows, and nothing is written.
func TestArchiveTemplateErrorBeforeSessions(t *testing.T) {
	for _, tc := range []struct {
		name, config, frontmatter string
		want                      func(cfg string) string
	}{
		{
			name:   "path",
			config: "path={{.tickt}}\n",
			want:   func(cfg string) string { return cfg + ": path: " },
		},
		{
			name:   "path segment",
			config: "path={{.remote.name}}/{{.ticket}}\n",
			want:   func(cfg string) string { return cfg + ": path \"/1234\": unsafe folder \"\"" },
		},
		{
			name:        "frontmatter",
			config:      "frontmatter=frontmatter.yaml\n",
			frontmatter: "Origin: \"{{.tickt}}\"\n",
			want:        func(cfg string) string { return filepath.Join(filepath.Dir(cfg), "frontmatter.yaml") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
			f.local(t, f.wt, "s2.jsonl", corruptHeader)
			cfg := f.writeConfig(t, tc.config, tc.frontmatter)
			t.Chdir(f.wt)

			r := runArchive(t, "--dest", f.dest)
			require.Equal(t, 1, r.code)
			require.True(t, strings.HasPrefix(r.stderr, tc.want(cfg)), r.stderr)
			require.Equal(t, 1, strings.Count(r.stderr, "\n"), r.stderr)
			require.NotContains(t, r.stderr, "s2.jsonl")
			require.Empty(t, r.stdout)
			require.NoDirExists(t, f.dest)

			r = runArchive(t, "--dest", f.dest, "--force")
			require.Equal(t, 0, r.code)
			require.True(t, strings.HasPrefix(r.stderr, "warning: "+tc.want(cfg)), r.stderr)
			require.Equal(t, 1, strings.Count(r.stderr, "\n"), r.stderr)
			require.Empty(t, r.stdout)
			require.NoDirExists(t, f.dest)
		})
	}
}

// The worktree is gone and no --repo-dir says where the main repo is:
// .remote is empty and default falls back to .repo.
func TestArchiveNoRemoteFallsBack(t *testing.T) {
	f := newFixture(t)
	f.addOrigin(t, "origin")
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.writeConfig(t, "path="+vaultPath+"\n", "")
	require.NoError(t, os.RemoveAll(f.wt))
	t.Chdir(f.root)

	r := runArchive(t, "--dest", f.dest, "--worktree", f.wt, "--repo", "app", "--ticket", "1234")
	require.Equal(t, 0, r.code, r.stderr)
	require.Equal(t, "wrote "+f.archiveFile("1234", "sess-0001")+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
}

// On the recovery path --repo-dir finds the main repo: its directory name
// is .repo, and the configured remote is used.
func TestArchiveRepoDirOnRecoveryPath(t *testing.T) {
	f := newFixture(t)
	f.addOrigin(t, "upstream")
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.writeConfig(t, "path="+vaultPath+"\nremote=upstream\n", "")
	require.NoError(t, os.RemoveAll(f.wt))
	t.Chdir(f.root)

	r := runArchive(t, "--dest", f.dest, "--worktree", f.wt, "--repo-dir", "app", "--ticket", "1234")
	require.Equal(t, 0, r.code, r.stderr)
	want := filepath.Join(f.dest, "core", "1234", startedFile("sess-0001"))
	require.Equal(t, "wrote "+want+"\n1 written, 0 updated, 0 unchanged, 0 skipped, 0 failed\n", r.stdout)
	require.Contains(t, readFile(t, want), "\nrepo: app\n")
}

// A --repo-dir whose remote can't be read is a failure, not an empty remote.
func TestArchiveRepoDirNotARepo(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	f.writeConfig(t, "path="+vaultPath+"\n", "")
	t.Chdir(f.wt)

	r := runArchive(t, "--dest", f.dest, "--repo", "app", "--repo-dir", f.home)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "remote origin of "+f.home)
	require.NoDirExists(t, f.dest)
}

// With the flags giving everything and no template reading .remote, no git
// runs: none is on PATH.
func TestArchiveNoGitWithoutRemote(t *testing.T) {
	f := newFixture(t)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Setenv("PATH", filepath.Join(f.root, "no-git"))
	t.Chdir(f.root)

	r := runArchive(t, "--dest", f.dest, "--worktree", f.wt, "--repo", "app", "--branch", "me/1234/fix-cache")
	require.Equal(t, 0, r.code, r.stderr)
	require.FileExists(t, f.archiveFile("1234", "sess-0001"))
}

// Without HOME there is no config file: --dest is enough, and without it the
// run says there's no destination. The worktree sits under TMPDIR because
// omp's Find needs HOME to name a worktree's session directory anywhere
// else.
func TestArchiveNoHomeMeansNoConfig(t *testing.T) {
	f := newFixture(t)
	t.Setenv("TMPDIR", f.root)
	f.local(t, f.wt, "s1.jsonl", sessionJSONL(t, "sess-0001", f.wt, 10))
	t.Setenv("HOME", "")
	t.Chdir(f.root)
	args := []string{"--worktree", f.wt, "--repo", "app", "--branch", "me/1234/fix-cache"}

	r := runArchive(t, args...)
	require.Equal(t, 1, r.code)
	require.Equal(t, "no destination: pass --dest or set dest in ~/.config/foyle/config\n", r.stderr)

	r = runArchive(t, append(args, "--dest", f.dest)...)
	require.Equal(t, 0, r.code, r.stderr)
	require.FileExists(t, f.archiveFile("1234", "sess-0001"))
}
