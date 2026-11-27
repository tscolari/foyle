package omp_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/harness"
	"github.com/tscolari/foyle/internal/harness/omp"
	"github.com/tscolari/foyle/internal/transcript"
)

// base is the synthetic sessions' clock; at(n) is n seconds after it.
var base = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func at(n int) time.Time { return base.Add(time.Duration(n) * time.Second) }

func ts(n int) string { return at(n).Format("2006-01-02T15:04:05.000Z") }

type rec = map[string]any

func header(cwd string) rec {
	return rec{"type": "session", "version": 3, "id": "sess-0001", "timestamp": ts(0), "cwd": cwd, "title": "header title", "titleSource": "auto"}
}

func title(s string) rec {
	return rec{"type": "title", "v": 1, "title": s, "source": "auto", "updatedAt": ts(0), "pad": "    "}
}

func parentOf(parent string) any {
	if parent == "" {
		return nil
	}
	return parent
}

func text(s string) rec { return rec{"type": "text", "text": s} }
func thinking(s string) rec {
	return rec{"type": "thinking", "thinking": s, "thinkingSignature": "sig"}
}
func toolCall(name string) rec {
	return rec{"type": "toolCall", "id": "call-" + name, "name": name, "arguments": rec{"path": "x"}, "intent": "doing"}
}

func message(id, parent string, n int, role, model string, parts ...rec) rec {
	m := rec{"role": role, "content": parts, "timestamp": at(n).UnixMilli()}
	if role == "user" {
		m["attribution"] = "user"
	}
	if model != "" {
		m["model"] = model
		m["provider"] = "synthetic"
		m["api"] = "synthetic"
	}
	return rec{"type": "message", "id": id, "parentId": parentOf(parent), "timestamp": ts(n), "message": m}
}

func user(id, parent string, n int, s string) rec {
	return message(id, parent, n, "user", "", text(s))
}

func assistant(id, parent string, n int, model string, parts ...rec) rec {
	return message(id, parent, n, "assistant", model, parts...)
}

func toolResult(id, parent string, n int) rec {
	return message(id, parent, n, "toolResult", "", text("tool output"))
}

func customMessage(id, parent string, n int, customType, attribution string, details rec) rec {
	r := rec{"type": "custom_message", "id": id, "parentId": parentOf(parent), "timestamp": ts(n), "customType": customType, "attribution": attribution, "content": "custom body", "display": true}
	if details != nil {
		r["details"] = details
	}
	return r
}

func custom(id, parent string, n int, customType string) rec {
	return rec{"type": "custom", "id": id, "parentId": parentOf(parent), "timestamp": ts(n), "customType": customType, "data": rec{"x": 1}}
}

func modelUsage(id, parent string, n int, model, purpose string) rec {
	return rec{"type": "model_usage", "id": id, "parentId": parentOf(parent), "timestamp": ts(n), "model": model, "provider": "synthetic", "api": "synthetic", "purpose": purpose, "usage": rec{"input": 1}}
}

func modelChange(id string, n int) rec {
	return rec{"type": "model_change", "id": id, "parentId": nil, "timestamp": ts(n), "model": "synthetic/model-a"}
}

func jsonl(t *testing.T, recs ...rec) []byte {
	t.Helper()
	var b strings.Builder
	for _, r := range recs {
		line, err := json.Marshal(r)
		require.NoError(t, err)
		b.Write(line)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

func read(t *testing.T, data []byte) (transcript.Transcript, error) {
	t.Helper()
	ref := harness.SessionRef{FS: fstest.MapFS{"s.jsonl": {Data: data}}, Path: "s.jsonl", Source: "local"}
	return omp.New(t.TempDir()).Read(ref)
}

func writeFile(t *testing.T, p string, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, data, 0o600))
}

// session writes a minimal session file for cwd into the omp home's dir.
func session(t *testing.T, home, dir, name, cwd string) {
	t.Helper()
	data := jsonl(t, title("t"), header(cwd), modelChange("m1", 1), user("u1", "m1", 2, "hi"))
	writeFile(t, filepath.Join(home, "agent", "sessions", dir, name), data)
}

func paths(refs []harness.SessionRef) []string {
	var out []string
	for _, r := range refs {
		out = append(out, r.Path)
	}
	return out
}

func TestName(t *testing.T) {
	require.Equal(t, "omp", omp.New(t.TempDir()).Name())
}

func TestFindByRecordedCwd(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	session(t, home, "-1234-x-internal", "b.jsonl", "/w/1234-x/internal")
	session(t, home, "-1234-x-v2", "c.jsonl", "/w/1234-x-v2")
	session(t, home, "-2382-y", "d.jsonl", "/w/2382-y")
	// A directory name that passes the prefix filter but whose sessions
	// were recorded elsewhere is filtered out by cwd.
	session(t, home, "-1234-x", "e.jsonl", "/w/1234-x-v2")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.NoError(t, err)
	require.Equal(t, []string{"-1234-x/a.jsonl", "-1234-x-internal/b.jsonl"}, paths(refs))
	for _, r := range refs {
		require.Equal(t, "local", r.Source)
		_, err := omp.New(home).Read(r)
		require.NoError(t, err)
	}
}

func TestFindOutsideHome(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "--opt-1234-x--", "a.jsonl", "/opt/1234-x")
	session(t, home, "--opt-1234-x-internal--", "b.jsonl", "/opt/1234-x/internal")
	session(t, home, "--opt-1234-x-v2--", "c.jsonl", "/opt/1234-x-v2")

	refs, err := omp.New(home).Find(t.Context(), "/opt/1234-x")
	require.NoError(t, err)
	require.Equal(t, []string{"--opt-1234-x--/a.jsonl", "--opt-1234-x-internal--/b.jsonl"}, paths(refs))
}

func TestFindResolvesSymlinks(t *testing.T) {
	userHome := t.TempDir() // on macOS itself behind the /var -> /private/var link
	t.Setenv("HOME", userHome)
	t.Setenv("TMPDIR", "/no-such-tmp") // userHome is under the real temp root
	real, err := filepath.EvalSymlinks(userHome)
	require.NoError(t, err)
	wt := filepath.Join(real, "work", "1234-x")
	require.NoError(t, os.MkdirAll(filepath.Join(wt, "internal"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(real, "work"), filepath.Join(real, "link")))

	home := t.TempDir()
	session(t, home, "-work-1234-x", "a.jsonl", wt)
	// cwd recorded through the link resolves to the worktree too.
	session(t, home, "-work-1234-x", "b.jsonl", filepath.Join(real, "link", "1234-x", "internal"))
	session(t, home, "-work-1234-x-v2", "c.jsonl", wt+"-v2")

	refs, err := omp.New(home).Find(t.Context(), filepath.Join(userHome, "link", "1234-x")+"/")
	require.NoError(t, err)
	require.Equal(t, []string{"-work-1234-x/a.jsonl", "-work-1234-x/b.jsonl"}, paths(refs))
}

// A worktree deleted after its sessions were recorded, reached through a
// symlinked parent, still resolves through its longest existing ancestor.
func TestFindDeletedWorktreeUnderSymlink(t *testing.T) {
	for name, recordVia := range map[string]bool{"cwd resolved": false, "cwd via link": true} {
		t.Run(name, func(t *testing.T) {
			userHome := t.TempDir()
			t.Setenv("HOME", userHome)
			t.Setenv("TMPDIR", "/no-such-tmp")
			real, err := filepath.EvalSymlinks(userHome)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(real, "work"), 0o700))
			require.NoError(t, os.Symlink(filepath.Join(real, "work"), filepath.Join(real, "link")))
			wt := filepath.Join(real, "work", "1234-x") // never created: deleted
			cwd := wt
			if recordVia {
				cwd = filepath.Join(userHome, "link", "1234-x")
			}

			home := t.TempDir()
			session(t, home, "-work-1234-x", "a.jsonl", cwd)
			session(t, home, "-work-1234-x-v2", "c.jsonl", wt+"-v2")

			refs, err := omp.New(home).Find(t.Context(), filepath.Join(userHome, "link", "1234-x"))
			require.NoError(t, err)
			require.Equal(t, []string{"-work-1234-x/a.jsonl"}, paths(refs))
		})
	}
}

func TestFindSkipsSubagentDirs(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	session(t, home, filepath.Join("-1234-x", "a"), "sub.jsonl", "/w/1234-x")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.NoError(t, err)
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
}

func TestFindNoSessionsDir(t *testing.T) {
	t.Setenv("HOME", "/w")
	refs, err := omp.New(t.TempDir()).Find(t.Context(), "/w/1234-x")
	require.NoError(t, err)
	require.Empty(t, refs)
}

func TestImportedSkipsSubdirs(t *testing.T) {
	data := jsonl(t, header("/elsewhere"), user("u1", "", 1, "hi"))
	fsys := fstest.MapFS{
		"a.jsonl":       {Data: data},
		"b.jsonl":       {Data: data},
		"notes.txt":     {Data: []byte("x")},
		"a/sub.jsonl":   {Data: data},
		"dir.jsonl/x.y": {Data: data},
	}
	refs, err := omp.New(t.TempDir()).Imported(fsys, "import:/tmp/s.tar")
	require.NoError(t, err)
	require.Equal(t, []string{"a.jsonl", "b.jsonl"}, paths(refs))
	for _, r := range refs {
		require.Equal(t, "import:/tmp/s.tar", r.Source)
		require.Equal(t, fsys, r.FS)
	}
}

func conversation(t *testing.T) []byte {
	return jsonl(t,
		title("Synthetic title"),
		header("/w/1234-x"),
		modelChange("m1", 1),
		custom("c1", "m1", 2, "date-cwd-reminder"),
		message("d1", "c1", 3, "developer", "", text("developer text")),
		user("u1", "d1", 4, "hi"),
		customMessage("s1", "u1", 5, "skill-prompt", "user", rec{"name": "brainstorming", "args": "a website", "path": "/skills/b.md", "prompt": "SKILL BODY", "lineCount": 3}),
		assistant("a1", "s1", 6, "synthetic/model-a", thinking("pondering"), toolCall("read")),
		toolResult("r1", "a1", 7),
		customMessage("x1", "r1", 8, "async-result", "agent", rec{"jobId": "j"}),
		message("k1", "x1", 9, "custom", "", text("custom role text")),
		modelUsage("mu1", "k1", 10, "synthetic/side", "title"),
		assistant("a2", "mu1", 11, "synthetic/model-a", thinking("more"), text("answer")),
		rec{"type": "brand_new_kind", "id": "n1", "parentId": "a2", "timestamp": ts(12), "text": "unknown"},
	)
}

func TestReadKeepsOnlyConversation(t *testing.T) {
	data := conversation(t)
	tr, err := read(t, data)
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(4), Text: "hi"},
		{Who: "You", At: at(5), Text: "invoked brainstorming: a website"},
		{Who: "Agent", At: at(11), Text: "answer"},
	}, tr.Turns)
	require.Empty(t, tr.Abandoned)
	require.Equal(t, "omp", tr.Harness)
	require.Equal(t, "sess-0001", tr.ID)
	require.Equal(t, "Synthetic title", tr.Title)
	require.Equal(t, "/w/1234-x", tr.Cwd)
	require.Equal(t, "local", tr.Source)
	require.Equal(t, at(4), tr.Started)
	require.Equal(t, at(11), tr.Ended)
	require.Equal(t, []string{"synthetic/model-a"}, tr.Models)
	require.Len(t, tr.SourceSHA256, 64)
}

func TestReadSourceSHA256(t *testing.T) {
	data := conversation(t)
	tr, err := read(t, data)
	require.NoError(t, err)
	// sha256 of the bytes, computed independently.
	sum := sha256.Sum256(data)
	require.Equal(t, hex.EncodeToString(sum[:]), tr.SourceSHA256)
}

func TestReadSkillWithoutArgs(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		customMessage("s1", "", 1, "skill-prompt", "user", rec{"name": "brainstorming", "path": "/skills/b.md", "prompt": "SKILL BODY"}),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{{Who: "You", At: at(1), Text: "invoked brainstorming"}}, tr.Turns)
}

func TestReadUnknownUserCustomMessageFails(t *testing.T) {
	_, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		customMessage("x1", "u1", 2, "mystery-kind", "user", nil),
	))
	require.Error(t, err)
	require.Contains(t, err.Error(), "mystery-kind")
	require.Contains(t, err.Error(), "line 3")
}

func TestReadMergesAgentTexts(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("first"), toolCall("read")),
		toolResult("r1", "a1", 3),
		assistant("a2", "r1", 4, "synthetic/model-a", text("second")),
		user("u2", "a2", 5, "thanks"),
		assistant("a3", "u2", 6, "synthetic/model-a", text("third")),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "first\n\nsecond"},
		{Who: "You", At: at(5), Text: "thanks"},
		{Who: "Agent", At: at(6), Text: "third"},
	}, tr.Turns)
}

func TestReadModelsFromKeptRepliesOnly(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		modelUsage("mu1", "u1", 2, "synthetic/side", "cache-warm"),
		assistant("a1", "mu1", 3, "synthetic/tools-only", toolCall("read")),
		toolResult("r1", "a1", 4),
		assistant("a2", "r1", 5, "synthetic/model-b", text("one")),
		user("u2", "a2", 6, "again"),
		assistant("a3", "u2", 7, "synthetic/model-a", text("two")),
		user("u3", "a3", 8, "more"),
		assistant("a4", "u3", 9, "synthetic/model-b", text("three")),
	))
	require.NoError(t, err)
	require.Equal(t, []string{"synthetic/model-b", "synthetic/model-a"}, tr.Models)
}

func TestReadAbandonedBranch(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		modelChange("m1", 1),
		user("u1", "m1", 2, "hi"),
		assistant("a1", "u1", 3, "synthetic/model-a", text("hello")),
		user("u2", "a1", 4, "propose something"),
		assistant("a2", "u2", 5, "synthetic/model-a", text("earlier proposal")),
		// rewind: u3 re-parents onto a1, abandoning u2/a2.
		user("u3", "a1", 6, "propose something else"),
		assistant("a3", "u3", 7, "synthetic/model-a", text("later proposal")),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(2), Text: "hi"},
		{Who: "Agent", At: at(3), Text: "hello"},
		{Who: "You", At: at(6), Text: "propose something else"},
		{Who: "Agent", At: at(7), Text: "later proposal"},
	}, tr.Turns)
	require.Equal(t, []transcript.Branch{{
		After: at(3),
		Turns: []transcript.Turn{
			{Who: "You", At: at(4), Text: "propose something"},
			{Who: "Agent", At: at(5), Text: "earlier proposal"},
		},
	}}, tr.Abandoned)
	require.Equal(t, at(2), tr.Started)
	require.Equal(t, at(7), tr.Ended)
}

func TestReadAbandonedBranchWithoutKeptTurnsIsDropped(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", toolCall("read")),
		toolResult("r1", "a1", 3),
		assistant("a2", "u1", 4, "synthetic/model-a", text("reply")),
	))
	require.NoError(t, err)
	require.Empty(t, tr.Abandoned)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(4), Text: "reply"},
	}, tr.Turns)
}

func TestReadFirstPromptRewound(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		modelChange("m1", 1),
		user("u1", "m1", 2, "first try"),
		user("u2", "m1", 3, "second try"),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{{Who: "You", At: at(3), Text: "second try"}}, tr.Turns)
	// No turn before the split: After is the record it split off from.
	require.Equal(t, []transcript.Branch{{After: at(1), Turns: []transcript.Turn{{Who: "You", At: at(2), Text: "first try"}}}}, tr.Abandoned)
}

func TestReadTruncatedLastLine(t *testing.T) {
	data := jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("answer")),
	)
	data = append(data, []byte(`{"type":"message","id":"u2","parentId":"a1","timest`)...)
	tr, err := read(t, data)
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "answer"},
	}, tr.Turns)
}

func TestReadMalformedLineFails(t *testing.T) {
	data := jsonl(t, header("/w/1234-x"), user("u1", "", 1, "hi"))
	data = append(data, []byte("{not json\n")...)
	data = append(data, jsonl(t, user("u2", "u1", 2, "again"))...)
	_, err := read(t, data)
	require.Error(t, err)
	require.Contains(t, err.Error(), "line 3")
}

func TestReadMalformedLastLineWithNewlineFails(t *testing.T) {
	data := jsonl(t, header("/w/1234-x"), user("u1", "", 1, "hi"))
	data = append(data, []byte("{not json\n")...)
	_, err := read(t, data)
	require.Error(t, err)
	require.Contains(t, err.Error(), "line 3")
}

func TestReadNoTurns(t *testing.T) {
	tr, err := read(t, jsonl(t,
		title("t"),
		header("/w/1234-x"),
		modelChange("m1", 1),
		custom("c1", "m1", 2, "date-cwd-reminder"),
	))
	require.NoError(t, err)
	require.Empty(t, tr.Turns)
	require.Empty(t, tr.Abandoned)
	require.Equal(t, "sess-0001", tr.ID)
}

func TestFindUnderTempDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", "/w")
	canonTmp, err := filepath.EvalSymlinks(tmp)
	require.NoError(t, err)
	wt := filepath.Join(canonTmp, "1234-x")
	require.NoError(t, os.MkdirAll(wt, 0o700))

	home := t.TempDir()
	session(t, home, "-tmp-1234-x", "a.jsonl", wt)
	session(t, home, "-tmp-1234-x-internal", "b.jsonl", filepath.Join(wt, "internal"))
	session(t, home, "-tmp-1234-x-v2", "c.jsonl", wt+"-v2")

	refs, err := omp.New(home).Find(t.Context(), filepath.Join(tmp, "1234-x"))
	require.NoError(t, err)
	require.Equal(t, []string{"-tmp-1234-x/a.jsonl", "-tmp-1234-x-internal/b.jsonl"}, paths(refs))
}

func TestReadLeafFromActiveLeafID(t *testing.T) {
	side := modelUsage("mu1", "a1", 5, "synthetic/side", "recap")
	side["activeLeafId"] = "a2"
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("hello")),
		user("u2", "a1", 3, "more"),
		assistant("a2", "u2", 4, "synthetic/model-a", text("final reply")),
		side,
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "hello"},
		{Who: "You", At: at(3), Text: "more"},
		{Who: "Agent", At: at(4), Text: "final reply"},
	}, tr.Turns)
	require.Empty(t, tr.Abandoned)
}

func TestReadNullActiveLeafID(t *testing.T) {
	side := modelUsage("mu1", "a1", 3, "synthetic/side", "title")
	side["activeLeafId"] = nil
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("hello")),
		side,
	))
	require.NoError(t, err)
	require.Empty(t, tr.Turns)
	require.Equal(t, []transcript.Branch{{Turns: []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "hello"},
	}}}, tr.Abandoned)
}

func TestReadHiddenUserCompanionsDropped(t *testing.T) {
	notice := customMessage("x1", "u1", 2, "ultrathink-notice", "user", nil)
	notice["display"] = false
	img := customMessage("x2", "x1", 3, "image-attachment", "user", nil)
	img["display"] = false
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		notice,
		img,
		assistant("a1", "x2", 5, "synthetic/model-a", text("answer")),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(5), Text: "answer"},
	}, tr.Turns)
}

func TestReadImageParts(t *testing.T) {
	image := rec{"type": "image", "data": "AAAA", "mimeType": "image/png"}
	skill := customMessage("s1", "u2", 4, "skill-prompt", "user", rec{"name": "review", "args": "this", "prompt": "SKILL BODY"})
	skill["content"] = []rec{text("SKILL BODY"), image}
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		message("u1", "", 1, "user", "", text("look"), image),
		assistant("a1", "u1", 2, "synthetic/model-a", text("seen")),
		message("u2", "a1", 3, "user", "", image),
		skill,
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "look\n\n[image]"},
		{Who: "Agent", At: at(2), Text: "seen"},
		{Who: "You", At: at(3), Text: "[image]"},
		{Who: "You", At: at(4), Text: "invoked review: this\n\n[image]"},
	}, tr.Turns)
}

func TestReadBranchSummaryKeepsTree(t *testing.T) {
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("hello")),
		rec{"type": "branch_summary", "id": "b1", "parentId": "a1", "timestamp": ts(3), "summary": "summary text", "fromId": "a1"},
		user("u2", "b1", 4, "next"),
		assistant("a2", "u2", 5, "synthetic/model-a", text("done")),
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "hello"},
		{Who: "You", At: at(4), Text: "next"},
		{Who: "Agent", At: at(5), Text: "done"},
	}, tr.Turns)
	require.Empty(t, tr.Abandoned)
}

func TestReadDanglingActiveLeafIDFallsBack(t *testing.T) {
	side := modelUsage("mu1", "u1", 3, "synthetic/side", "title")
	side["activeLeafId"] = "missing"
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("hello")),
		side,
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "hello"},
	}, tr.Turns)
	require.Empty(t, tr.Abandoned)
}

func TestReadDanglingActiveLeafIDFallsBackToSelfSelected(t *testing.T) {
	u1 := user("u1", "", 1, "hi")
	u1["activeLeafId"] = "u1" // self-selected
	a1 := assistant("a1", "u1", 2, "synthetic/model-a", text("hello"))
	a1["activeLeafId"] = "u1" // selects another record
	side := modelUsage("mu1", "a1", 3, "synthetic/side", "title")
	side["activeLeafId"] = "missing"
	tr, err := read(t, jsonl(t, header("/w/1234-x"), u1, a1, side))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{{Who: "You", At: at(1), Text: "hi"}}, tr.Turns)
}

func TestReadDanglingActiveLeafIDWithoutFallbackIsEmpty(t *testing.T) {
	u1 := user("u1", "", 1, "hi")
	u1["activeLeafId"] = "mu1"
	side := modelUsage("mu1", "u1", 2, "synthetic/side", "title")
	side["activeLeafId"] = "missing"
	tr, err := read(t, jsonl(t, header("/w/1234-x"), u1, side))
	require.NoError(t, err)
	require.Empty(t, tr.Turns)
}

func TestReadNonStringActiveLeafIDFallsBack(t *testing.T) {
	side := modelUsage("mu1", "u1", 3, "synthetic/side", "title")
	side["activeLeafId"] = 7
	tr, err := read(t, jsonl(t,
		header("/w/1234-x"),
		user("u1", "", 1, "hi"),
		assistant("a1", "u1", 2, "synthetic/model-a", text("hello")),
		side,
	))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "Agent", At: at(2), Text: "hello"},
	}, tr.Turns)
}

func TestFindCorruptFileInOwnDirOutsideHomeFails(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "--opt-1234-x--", "a.jsonl", "/opt/1234-x")
	bad := corrupt(t, home, "--opt-1234-x--", "b.jsonl")

	refs, err := omp.New(home).Find(t.Context(), "/opt/1234-x")
	require.Equal(t, []string{"--opt-1234-x--/a.jsonl"}, paths(refs))
	fe := findError(t, err)
	require.Len(t, fe.Failed, 1)
	require.Empty(t, fe.Skipped)
	require.True(t, strings.HasPrefix(fe.Failed[0].Error(), bad+": "), fe.Failed[0].Error())
}

func TestReadOpenErrorNamesFileOnce(t *testing.T) {
	ref := harness.SessionRef{FS: fstest.MapFS{}, Path: "-d/gone.jsonl", Source: "local", Name: "/abs/-d/gone.jsonl"}
	_, err := omp.New(t.TempDir()).Read(ref)
	require.Error(t, err)
	require.Equal(t, "/abs/-d/gone.jsonl: file does not exist", err.Error())
}

func TestReadCollabPrompt(t *testing.T) {
	withFrom := customMessage("c1", "u1", 2, "collab-prompt", "user", rec{"from": "peer-1"})
	withFrom["content"] = "please check"
	bare := customMessage("c2", "c1", 3, "collab-prompt", "user", nil)
	bare["content"] = []rec{text("second"), text("part")}
	tr, err := read(t, jsonl(t, header("/w/1234-x"), user("u1", "", 1, "hi"), withFrom, bare))
	require.NoError(t, err)
	require.Equal(t, []transcript.Turn{
		{Who: "You", At: at(1), Text: "hi"},
		{Who: "You", At: at(2), Text: "from peer-1: please check"},
		{Who: "You", At: at(3), Text: "second\n\npart"},
	}, tr.Turns)
}

func TestReadSkillWithoutNameFails(t *testing.T) {
	_, err := read(t, jsonl(t,
		header("/w/1234-x"),
		customMessage("s1", "", 1, "skill-prompt", "user", rec{"args": "x"}),
	))
	require.Error(t, err)
	require.Contains(t, err.Error(), "line 2")
}

func TestReadErrorStartsWithImportedName(t *testing.T) {
	data := append(jsonl(t, header("/w/1234-x")), []byte("{corrupt\n")...)
	fsys := fstest.MapFS{"a.jsonl": {Data: data}}
	h := omp.New(t.TempDir())
	refs, err := h.Imported(fsys, "import:/x/s.tar")
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.Equal(t, "import:/x/s.tar:a.jsonl", refs[0].Name)
	_, err = h.Read(refs[0])
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), "import:/x/s.tar:a.jsonl: line 2"), err.Error())
}

func corrupt(t *testing.T, home, dir, name string) string {
	t.Helper()
	p := filepath.Join(home, "agent", "sessions", dir, name)
	writeFile(t, p, []byte("{corrupt\n"+`{"type":"session","cwd":"/w/1234-x"}`+"\n"))
	return p
}

func findError(t *testing.T, err error) *harness.FindError {
	t.Helper()
	var fe *harness.FindError
	require.ErrorAs(t, err, &fe)
	return fe
}

func TestFindCorruptFileInOwnDirFails(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	bad := corrupt(t, home, "-1234-x", "b.jsonl")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
	require.Equal(t, filepath.Join(home, "agent", "sessions", "-1234-x", "a.jsonl"), refs[0].Name)
	fe := findError(t, err)
	require.Len(t, fe.Failed, 1)
	require.Empty(t, fe.Skipped)
	require.True(t, strings.HasPrefix(fe.Failed[0].Error(), bad+": "), fe.Failed[0].Error())
}

func TestFindCorruptFileInSiblingDirSkipped(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	bad := corrupt(t, home, "-1234-x-v2", "c.jsonl")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
	fe := findError(t, err)
	require.Empty(t, fe.Failed)
	require.Len(t, fe.Skipped, 1)
	require.True(t, strings.HasPrefix(fe.Skipped[0].Error(), bad+": "), fe.Skipped[0].Error())
}

func TestFindUnreadableFileInOwnDirFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-0 files")
	}
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	session(t, home, "-1234-x", "b.jsonl", "/w/1234-x")
	bad := filepath.Join(home, "agent", "sessions", "-1234-x", "b.jsonl")
	require.NoError(t, os.Chmod(bad, 0))

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
	fe := findError(t, err)
	require.Len(t, fe.Failed, 1)
	require.True(t, strings.HasPrefix(fe.Failed[0].Error(), bad+": "), fe.Failed[0].Error())
}

// headerless writes a file with records but no session record, as when the
// header line was lost.
func headerless(t *testing.T, home, dir, name string) string {
	t.Helper()
	p := filepath.Join(home, "agent", "sessions", dir, name)
	writeFile(t, p, jsonl(t, title("t"), user("u1", "", 1, "hi")))
	return p
}

func TestFindHeaderlessFileInOwnDirFails(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	bad := headerless(t, home, "-1234-x", "b.jsonl")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
	fe := findError(t, err)
	require.Empty(t, fe.Skipped)
	require.Len(t, fe.Failed, 1)
	require.Equal(t, bad+": no session record", fe.Failed[0].Error())
}

func TestFindHeaderlessFileInSiblingDirSkipped(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	bad := headerless(t, home, "-1234-x-v2", "c.jsonl")

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
	fe := findError(t, err)
	require.Empty(t, fe.Failed)
	require.Len(t, fe.Skipped, 1)
	require.Equal(t, bad+": no session record", fe.Skipped[0].Error())
}

// A file omp has only just created holds nothing to archive yet.
func TestFindFileWithoutRecordsYetIgnored(t *testing.T) {
	t.Setenv("HOME", "/w")
	home := t.TempDir()
	session(t, home, "-1234-x", "a.jsonl", "/w/1234-x")
	dir := filepath.Join(home, "agent", "sessions", "-1234-x")
	writeFile(t, filepath.Join(dir, "b.jsonl"), nil)
	writeFile(t, filepath.Join(dir, "c.jsonl"), jsonl(t, title("t")))
	writeFile(t, filepath.Join(dir, "d.jsonl"), []byte(`{"type":"sess`))

	refs, err := omp.New(home).Find(t.Context(), "/w/1234-x")
	require.NoError(t, err)
	require.Equal(t, []string{"-1234-x/a.jsonl"}, paths(refs))
}

// An imported file with no session record and no id-bearing records (a tar
// taken mid-write) has no session yet; with id-bearing records, it's broken.
func TestReadNoSessionYet(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":     nil,
		"blank":     []byte("\n\n"),
		"title":     jsonl(t, title("t")),
		"truncated": []byte(`{"type":"session","id":"sess-0001","cw`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read(t, data)
			require.ErrorIs(t, err, harness.ErrNoSession)
			require.True(t, strings.HasPrefix(err.Error(), "s.jsonl: "), err.Error())
		})
	}
	_, err := read(t, jsonl(t, title("t"), user("u1", "", 1, "hi")))
	require.EqualError(t, err, "s.jsonl: no session record")
	require.NotErrorIs(t, err, harness.ErrNoSession)
}

// A kept turn must land on the main path or in an abandoned branch; when the
// tree can't place it, Read fails rather than drop it.
func TestReadUnplacedTurnFails(t *testing.T) {
	cases := []struct {
		name string
		recs []rec
		want string
	}{
		{"duplicate id", []rec{
			header("/w/1234-x"),
			user("u1", "", 1, "hi"),
			assistant("a1", "u1", 2, "synthetic/model-a", text("first")),
			assistant("a1", "u1", 3, "synthetic/model-a", text("second")),
			user("u2", "a1", 4, "next"),
		}, "s.jsonl: line 3: "},
		{"cycle", []rec{
			header("/w/1234-x"),
			user("u0", "", 1, "root"),
			user("u1", "u2", 2, "looped"),
			user("u2", "u1", 3, "looped too"),
			user("u3", "u0", 4, "next"),
		}, "s.jsonl: line 3: "},
		{"no id", []rec{
			header("/w/1234-x"),
			user("u1", "", 1, "hi"),
			user("", "u1", 2, "lost"),
		}, "s.jsonl: line 3: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := read(t, jsonl(t, c.recs...))
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), c.want), err.Error())
		})
	}
}
