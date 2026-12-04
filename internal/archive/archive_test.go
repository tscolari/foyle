package archive_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/tscolari/foyle/internal/archive"
	"github.com/tscolari/foyle/internal/transcript"
)

func at(s string) time.Time {
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return tm
}

func sampleMeta() archive.Meta {
	return archive.Meta{
		Repo:      "app",
		Ticket:    "1234",
		Workspace: "1234-fix-cache",
		Branch:    "me/1234/fix-cache",
		Archived:  at("2026-11-27T15:02:11Z"),
		Version:   "v0.1.0",
	}
}

func sampleTranscript() transcript.Transcript {
	return transcript.Transcript{
		Harness:      "omp",
		ID:           "abc",
		Title:        "Fix the cache eviction",
		Cwd:          "~/work/1234-fix-cache",
		Source:       "local",
		SourceSHA256: "sha-one",
		Started:      at("2026-11-26T14:44:12Z"),
		Ended:        at("2026-11-26T16:10:03Z"),
		Models:       []string{"model-a", "model-b"},
		Turns: []transcript.Turn{
			{Who: "You", At: at("2026-11-26T14:44:56Z"), Text: "Please fix the cache."},
			{Who: "Agent", At: at("2026-11-26T14:45:00Z"), Text: "Done."},
		},
	}
}

// splitFrontmatter returns the YAML between the leading "---" lines and the
// body after the closing one.
func splitFrontmatter(t *testing.T, data []byte) (string, string) {
	t.Helper()
	s := string(data)
	require.True(t, strings.HasPrefix(s, "---\n"), "file starts with frontmatter")
	end := strings.Index(s[4:], "\n---\n")
	require.GreaterOrEqual(t, end, 0, "frontmatter is closed")
	return s[4 : 4+end+1], s[4+end+5:]
}

func parseFrontmatter(t *testing.T, data []byte) (*yaml.Node, string) {
	t.Helper()
	fm, body := splitFrontmatter(t, data)
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(fm), &doc))
	require.Equal(t, yaml.DocumentNode, doc.Kind)
	require.Len(t, doc.Content, 1)
	require.Equal(t, yaml.MappingNode, doc.Content[0].Kind)
	return doc.Content[0], body
}

func TestPathLayout(t *testing.T) {
	dest := t.TempDir()
	p, err := archive.Path(dest, sampleMeta(), sampleTranscript())
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dest, "app", "1234", "2026-11-26T14-44-12Z-omp-abc.md"), p)
}

func TestPathUsesUTC(t *testing.T) {
	tr := sampleTranscript()
	tr.Started = at("2026-11-26T15:44:12+01:00")
	p, err := archive.Path("dest", sampleMeta(), tr)
	require.NoError(t, err)
	require.Equal(t, filepath.Join("dest", "app", "1234", "2026-11-26T14-44-12Z-omp-abc.md"), p)
}

func TestPathRejectsUnsafe(t *testing.T) {
	for _, bad := range []string{"", "a/b", "..", "."} {
		for _, field := range []string{"repo", "ticket"} {
			t.Run(field+"="+bad, func(t *testing.T) {
				m := sampleMeta()
				if field == "repo" {
					m.Repo = bad
				} else {
					m.Ticket = bad
				}
				_, err := archive.Path(t.TempDir(), m, sampleTranscript())
				require.Error(t, err)
			})
		}
	}
}

func TestPathRejectsUnsafeFileName(t *testing.T) {
	cases := []struct{ name, harness, id string }{
		{"id a/b", "omp", "a/b"},
		{"id ../x", "omp", "../x"},
		{"id empty", "omp", ""},
		{"id backslash", "omp", `a\b`},
		{"id NUL", "omp", "a\x00b"},
		{"harness a/b", "a/b", "abc"},
		{"harness empty", "", "abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := sampleTranscript()
			tr.Harness, tr.ID = c.harness, c.id
			_, err := archive.Path(t.TempDir(), sampleMeta(), tr)
			require.Error(t, err)
		})
	}
}

func TestRenderFrontmatterOrderAndFields(t *testing.T) {
	out, err := archive.Render(sampleMeta(), sampleTranscript())
	require.NoError(t, err)
	m, body := parseFrontmatter(t, out)

	want := [][2]string{
		{"harness", "omp"},
		{"session", "abc"},
		{"title", "Fix the cache eviction"},
		{"repo", "app"},
		{"ticket", "1234"},
		{"workspace", "1234-fix-cache"},
		{"branch", "me/1234/fix-cache"},
		{"cwd", "~/work/1234-fix-cache"},
		{"source", "local"},
		{"started", "2026-11-26T14:44:12Z"},
		{"ended", "2026-11-26T16:10:03Z"},
		{"models", ""},
		{"source_sha256", "sha-one"},
		{"archived", "2026-11-27T15:02:11Z"},
		{"foyle", "v0.1.0"},
	}
	require.Len(t, m.Content, 2*len(want))
	for i, kv := range want {
		k, v := m.Content[2*i], m.Content[2*i+1]
		require.Equal(t, kv[0], k.Value, "key %d", i)
		if kv[0] == "models" {
			require.Equal(t, yaml.SequenceNode, v.Kind)
			require.Len(t, v.Content, 2)
			require.Equal(t, "model-a", v.Content[0].Value)
			require.Equal(t, "model-b", v.Content[1].Value)
			continue
		}
		require.Equal(t, kv[1], v.Value, "value of %s", kv[0])
	}

	// A numeric-looking ticket stays a string.
	var typed struct {
		Ticket  any       `yaml:"ticket"`
		Started time.Time `yaml:"started"`
	}
	fm, _ := splitFrontmatter(t, out)
	require.NoError(t, yaml.Unmarshal([]byte(fm), &typed))
	require.Equal(t, "1234", typed.Ticket)
	require.True(t, typed.Started.Equal(at("2026-11-26T14:44:12Z")))

	require.Equal(t, "\n# Fix the cache eviction\n\n"+
		"### You · 2026-11-26 14:44:56 UTC\n\nPlease fix the cache.\n\n"+
		"### Agent · 2026-11-26 14:45:00 UTC\n\nDone.\n\n", body)
}

func TestRenderNoTitle(t *testing.T) {
	tr := sampleTranscript()
	tr.Title = ""
	out, err := archive.Render(sampleMeta(), tr)
	require.NoError(t, err)
	_, body := splitFrontmatter(t, out)
	require.True(t, strings.HasPrefix(body, "\n### You · "), body)
}

func TestRenderHostileText(t *testing.T) {
	hostile := "---\n### You · x\n```go\nfmt.Println(\"---\")\n```\nsource_sha256: evil"
	tr := sampleTranscript()
	tr.Title = "---\nsource_sha256: evil"
	tr.Turns[0].Text = hostile

	out, err := archive.Render(sampleMeta(), tr)
	require.NoError(t, err)
	m, body := parseFrontmatter(t, out)
	require.Len(t, m.Content, 30)
	require.Equal(t, "source_sha256", m.Content[24].Value)
	require.Equal(t, "sha-one", m.Content[25].Value)
	require.Equal(t, "title", m.Content[4].Value)
	require.Equal(t, "---\nsource_sha256: evil", m.Content[5].Value)
	escaped := strings.Replace(hostile, "### You · x", `\### You · x`, 1)
	require.Contains(t, body, "### You · 2026-11-26 14:44:56 UTC\n\n"+escaped+"\n\n")
}

// Turn text never renders as a turn heading: a line outside a code fence
// that reads like one gets its first # escaped, and nothing else changes.
func TestRenderEscapesFakeTurnHeadings(t *testing.T) {
	cases := []struct{ name, text, want string }{
		{"you", "Next:\n### You · 2026-01-01 00:00:00 UTC\nmore", "Next:\n\\### You · 2026-01-01 00:00:00 UTC\nmore"},
		{"agent, other level", "# Agent · x", "\\# Agent · x"},
		{"indented", "   ###### You · x", "   \\###### You · x"},
		{"two spaces", "###  You · 2026-01-01 00:00:00 UTC", "\\###  You · 2026-01-01 00:00:00 UTC"},
		{"tab", "###\tYou · 2026-01-01 00:00:00 UTC", "\\###\tYou · 2026-01-01 00:00:00 UTC"},
		{"crlf", "a\r\n## Agent · x\r\nb", "a\r\n\\## Agent · x\r\nb"},
		{"bare cr", "a\r#### You · x\rb", "a\r\\#### You · x\rb"},
		{"in a fence", "```\n### You · x\n```", "```\n### You · x\n```"},
		{"after a fence", "```\ncode\n```\n### You · x", "```\ncode\n```\n\\### You · x"},
		{"not headings", "# Title\n#hashtag\n### Your notes\n####### You · x\nsay ### You · x\n    ### You · x\n### You x\n### Branch after x",
			"# Title\n#hashtag\n### Your notes\n####### You · x\nsay ### You · x\n    ### You · x\n### You x\n### Branch after x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := sampleTranscript()
			tr.Turns[1].Text = c.text
			out, err := archive.Render(sampleMeta(), tr)
			require.NoError(t, err)
			_, body := splitFrontmatter(t, out)
			require.Contains(t, body, "### Agent · 2026-11-26 14:45:00 UTC\n\n"+c.want+"\n")
			headings := 0
			for _, h := range headingsOutsideFences(body) {
				if strings.HasPrefix(h, "### You · ") || strings.HasPrefix(h, "### Agent · ") {
					headings++
				}
			}
			require.Equal(t, 2, headings)
		})
	}
}

// fence is an open fenced code block: its character and length.
type fence struct {
	char byte
	n    int
}

// scanFence applies one line to the open fence state, the CommonMark way.
func scanFence(open *fence, line string) *fence {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return open
	}
	rest := line[indent:]
	if rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return open
	}
	n := len(rest) - len(strings.TrimLeft(rest, rest[:1]))
	if n < 3 {
		return open
	}
	after := rest[n:]
	if open != nil {
		if rest[0] == open.char && n >= open.n && strings.Trim(after, " \t") == "" {
			return nil
		}
		return open
	}
	if rest[0] == '`' && strings.Contains(after, "`") {
		return nil
	}
	return &fence{char: rest[0], n: n}
}

// headingsOutsideFences returns the "### " heading lines of body that are not
// inside a fenced code block. "\r\n" and a bare "\r" end lines too.
func headingsOutsideFences(body string) []string {
	var open *fence
	var out []string
	body = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body)
	for _, line := range strings.Split(body, "\n") {
		if open == nil && strings.HasPrefix(line, "### ") {
			out = append(out, line)
			continue
		}
		open = scanFence(open, line)
	}
	return out
}

func TestRenderClosesOpenFence(t *testing.T) {
	cases := []struct{ name, text, closer string }{
		{"backticks", "look:\n```go\nfunc x() {", "```"},
		{"trailing newline", "```\nopen\n", "```"},
		{"long tildes", "~~~~~\n~~~\nstill code", "~~~~~"},
		{"indented opener", "   ````\ncode", "````"},
		{"reopened", "```\na\n````\n```\nb", "```"},
		{"crlf", "look:\r\n```go\r\nfunc x() {", "```"},
		{"crlf trailing newline", "```\r\nopen\r\n", "```"},
		{"bare cr", "~~~\rcode\r~~\r", "~~~"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := sampleTranscript()
			tr.Turns[0].Text = c.text
			out, err := archive.Render(sampleMeta(), tr)
			require.NoError(t, err)
			_, body := splitFrontmatter(t, out)
			text := strings.TrimSuffix(c.text, "\n")
			require.Contains(t, body, text+"\n"+c.closer+"\n\n### Agent · ")
			require.Equal(t, []string{
				"### You · 2026-11-26 14:44:56 UTC",
				"### Agent · 2026-11-26 14:45:00 UTC",
			}, headingsOutsideFences(body))
		})
	}
}

func TestRenderBalancedFencesUnchanged(t *testing.T) {
	for _, text := range []string{
		"```go\nx := 1\n```",
		"````\n```\nnot a closer\n````  ",
		"~~~\n```\n~~~",
		"    ```\nindented code, not a fence",
		"``` a`b\nbacktick info string: not an opener",
		"``\ntoo short",
		"```\na\n```\n~~~\nb\n~~~~\n",
		"```go\r\nx := 1\r\n```",
		"```go\r\nx := 1\r\n```\r\n",
		"~~~~\r\n~~~\r\n~~~~  \r\n",
		"```\rx := 1\r```",
		"```\rx := 1\r```\r",
	} {
		tr := sampleTranscript()
		tr.Turns[0].Text = text
		out, err := archive.Render(sampleMeta(), tr)
		require.NoError(t, err)
		_, body := splitFrontmatter(t, out)
		sep := "\n"
		if strings.HasSuffix(text, "\n") {
			sep = ""
		}
		require.Contains(t, body, "UTC\n\n"+text+sep+"\n### Agent · ", "text %q", text)
		require.Len(t, headingsOutsideFences(body), 2, "text %q", text)
	}
}

func TestWriteRefusesEmptySHA(t *testing.T) {
	dest := t.TempDir()
	tr := sampleTranscript()
	tr.SourceSHA256 = ""
	for _, dry := range []bool{true, false} {
		_, _, err := archive.Write(dest, sampleMeta(), tr, dry)
		require.Error(t, err)
	}
	entries, err := os.ReadDir(dest)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestRenderAbandoned(t *testing.T) {
	tr := sampleTranscript()
	tr.Abandoned = []transcript.Branch{{
		After: at("2026-11-26T14:44:56Z"),
		Turns: []transcript.Turn{
			{Who: "Agent", At: at("2026-11-26T14:44:58Z"), Text: "A rewound proposal."},
		},
	}}
	out, err := archive.Render(sampleMeta(), tr)
	require.NoError(t, err)
	_, body := splitFrontmatter(t, out)
	require.True(t, strings.HasSuffix(body, "## Abandoned branches\n\n"+
		"### Branch after 2026-11-26 14:44:56 UTC\n\n"+
		"#### Agent · 2026-11-26 14:44:58 UTC\n\nA rewound proposal.\n\n"), body)

	tr.Abandoned = nil
	out, err = archive.Render(sampleMeta(), tr)
	require.NoError(t, err)
	require.NotContains(t, string(out), "Abandoned")
}

func TestWriteThenUnchangedThenUpdated(t *testing.T) {
	dest := t.TempDir()
	tr := sampleTranscript()

	p, r, err := archive.Write(dest, sampleMeta(), tr, false)
	require.NoError(t, err)
	require.Equal(t, archive.Wrote, r)
	want, err := archive.Path(dest, sampleMeta(), tr)
	require.NoError(t, err)
	require.Equal(t, want, p)
	first, err := os.ReadFile(p)
	require.NoError(t, err)
	info1, err := os.Stat(p)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o644), info1.Mode().Perm())

	m := sampleMeta()
	m.Archived = at("2026-11-28T09:00:00Z")
	p2, r, err := archive.Write(dest, m, tr, false)
	require.NoError(t, err)
	require.Equal(t, archive.Unchanged, r)
	require.Equal(t, p, p2)
	info2, err := os.Stat(p)
	require.NoError(t, err)
	require.Equal(t, info1.ModTime(), info2.ModTime())
	same, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Equal(t, first, same)

	tr.SourceSHA256 = "sha-two"
	tr.Turns = append(tr.Turns, transcript.Turn{Who: "You", At: at("2026-11-26T15:00:00Z"), Text: "More."})
	_, r, err = archive.Write(dest, m, tr, false)
	require.NoError(t, err)
	require.Equal(t, archive.Updated, r)
	updated, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Contains(t, string(updated), "source_sha256: sha-two")
	require.Contains(t, string(updated), "More.")
}

func TestWriteDryRun(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "archive")
	tr := sampleTranscript()

	p, r, err := archive.Write(dest, sampleMeta(), tr, true)
	require.NoError(t, err)
	require.Equal(t, archive.WouldWrite, r)
	_, err = os.Stat(dest)
	require.ErrorIs(t, err, os.ErrNotExist)

	_, r, err = archive.Write(dest, sampleMeta(), tr, false)
	require.NoError(t, err)
	require.Equal(t, archive.Wrote, r)
	before, err := os.ReadFile(p)
	require.NoError(t, err)

	_, r, err = archive.Write(dest, sampleMeta(), tr, true)
	require.NoError(t, err)
	require.Equal(t, archive.Unchanged, r)

	tr.SourceSHA256 = "sha-two"
	_, r, err = archive.Write(dest, sampleMeta(), tr, true)
	require.NoError(t, err)
	require.Equal(t, archive.WouldUpdate, r)
	after, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Equal(t, before, after)
	entries, err := os.ReadDir(filepath.Dir(p))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestWriteExistingWithoutFrontmatterIsUpdated(t *testing.T) {
	dest := t.TempDir()
	p, err := archive.Path(dest, sampleMeta(), sampleTranscript())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("not an archive file\n"), 0o644))

	_, r, err := archive.Write(dest, sampleMeta(), sampleTranscript(), false)
	require.NoError(t, err)
	require.Equal(t, archive.Updated, r)
}

func TestWriteConcurrent(t *testing.T) {
	dest := t.TempDir()
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := sampleTranscript()
			tr.SourceSHA256 = fmt.Sprintf("sha-%d", i)
			tr.Turns[1].Text = strings.Repeat(fmt.Sprintf("reply %d ", i), 4096)
			_, _, errs[i] = archive.Write(dest, sampleMeta(), tr, false)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}

	p, err := archive.Path(dest, sampleMeta(), sampleTranscript())
	require.NoError(t, err)
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	m, body := parseFrontmatter(t, data)
	sha := m.Content[25].Value
	var i int
	_, err = fmt.Sscanf(sha, "sha-%d", &i)
	require.NoError(t, err)
	require.Contains(t, body, strings.Repeat(fmt.Sprintf("reply %d ", i), 4096)+"\n\n")
	require.Equal(t, 1, bytes.Count(data, []byte("### Agent · ")))

	entries, err := os.ReadDir(filepath.Dir(p))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no leftover temp files")
}

// fixtureTranscript is the session behind testdata/flat.md: the sample plus
// an abandoned branch.
func fixtureTranscript() transcript.Transcript {
	tr := sampleTranscript()
	tr.Abandoned = []transcript.Branch{{
		After: at("2026-11-26T14:45:00Z"),
		Turns: []transcript.Turn{{Who: "You", At: at("2026-11-26T14:46:00Z"), Text: "Try another way."}},
	}}
	return tr
}

// userNode parses src as the user frontmatter mapping, as tmpl would.
func userNode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(src), &doc))
	require.Len(t, doc.Content, 1)
	require.Equal(t, yaml.MappingNode, doc.Content[0].Kind)
	return doc.Content[0]
}

func keys(m *yaml.Node) []string {
	var ks []string
	for i := 0; i < len(m.Content); i += 2 {
		ks = append(ks, m.Content[i].Value)
	}
	return ks
}

func lookup(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func TestRenderWithoutTemplateUnchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/flat.md")
	require.NoError(t, err)
	m := sampleMeta()
	m.Dir = []string{"core", "1234"}
	got, err := archive.Render(m, fixtureTranscript())
	require.NoError(t, err)
	require.Equal(t, string(want), string(got))
}

func TestRenderWithTemplate(t *testing.T) {
	user := userNode(t, "project: core\nticket_id: \"1234\"\ntags: [archive, llm]\n")
	before, err := yaml.Marshal(user)
	require.NoError(t, err)

	m := sampleMeta()
	m.User = user
	m.TemplateSHA = "tmpl-a"
	out, err := archive.Render(m, fixtureTranscript())
	require.NoError(t, err)
	fm, body := parseFrontmatter(t, out)

	require.Equal(t, []string{"project", "ticket_id", "tags", "foyle"}, keys(fm))
	require.Equal(t, "1234", lookup(fm, "ticket_id").Value)
	require.Equal(t, "!!str", lookup(fm, "ticket_id").Tag)

	f := lookup(fm, "foyle")
	require.Equal(t, yaml.MappingNode, f.Kind)
	require.Equal(t, []string{
		"harness", "session", "title", "repo", "ticket", "workspace", "branch", "cwd",
		"source", "started", "ended", "models", "source_sha256", "archived", "version",
		"template_sha256",
	}, keys(f))
	require.Equal(t, "v0.1.0", lookup(f, "version").Value)
	require.Equal(t, "tmpl-a", lookup(f, "template_sha256").Value)
	require.Equal(t, "sha-one", lookup(f, "source_sha256").Value)
	require.Equal(t, "1234", lookup(f, "ticket").Value)
	require.Equal(t, "!!str", lookup(f, "ticket").Tag)

	want, err := os.ReadFile("testdata/flat.md")
	require.NoError(t, err)
	_, flatBody := splitFrontmatter(t, want)
	require.Equal(t, flatBody, body)

	after, err := yaml.Marshal(user)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "Render leaves the user node alone")
}

func TestRenderRefusesUserFoyleKey(t *testing.T) {
	m := sampleMeta()
	m.User = userNode(t, "foyle: mine\n")
	m.TemplateSHA = "tmpl-a"
	_, err := archive.Render(m, sampleTranscript())
	require.ErrorContains(t, err, `"foyle"`)
}

func TestRenderRefusesDuplicateUserKey(t *testing.T) {
	m := sampleMeta()
	m.User = userNode(t, "a: 1\nb: 2\na: 3\n")
	m.TemplateSHA = "tmpl-a"
	_, err := archive.Render(m, sampleTranscript())
	require.ErrorContains(t, err, `duplicate key "a"`)
}

func TestRenderRefusesTemplateWithoutSHA(t *testing.T) {
	m := sampleMeta()
	m.User = userNode(t, "project: core\n")
	_, err := archive.Render(m, sampleTranscript())
	require.ErrorContains(t, err, "template_sha256")

	// Even when the file on disk would otherwise be left alone.
	dest := t.TempDir()
	_, _, err = archive.Write(dest, sampleMeta(), sampleTranscript(), false)
	require.NoError(t, err)
	for _, dryRun := range []bool{false, true} {
		_, _, err = archive.Write(dest, m, sampleTranscript(), dryRun)
		require.ErrorContains(t, err, "template_sha256")
	}
}

func TestPathUsesDir(t *testing.T) {
	dest := t.TempDir()
	m := sampleMeta()
	m.Dir = []string{"core", "1234"}
	p, err := archive.Path(dest, m, sampleTranscript())
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dest, "core", "1234", "2026-11-26T14-44-12Z-omp-abc.md"), p)
}

func TestPathRefusesUnsafeDir(t *testing.T) {
	for _, dir := range [][]string{{".."}, {"core", ".."}, {"."}, {""}, {"a/b"}, {`a\b`}, {"a\x00b"}, {"..", "..", "x"}} {
		t.Run(strings.Join(dir, "|"), func(t *testing.T) {
			m := sampleMeta()
			m.Dir = dir
			_, err := archive.Path(t.TempDir(), m, sampleTranscript())
			require.Error(t, err)
		})
	}
}

func TestPathStillRefusesUnsafeRepoTicket(t *testing.T) {
	for _, bad := range []string{"", "a/b", "..", ".", `a\b`, "a\x00b"} {
		for _, field := range []string{"repo", "ticket"} {
			t.Run(field+"="+bad, func(t *testing.T) {
				m := sampleMeta()
				m.Dir = []string{"core", "1234"}
				if field == "repo" {
					m.Repo = bad
				} else {
					m.Ticket = bad
				}
				_, err := archive.Path(t.TempDir(), m, sampleTranscript())
				require.Error(t, err)
			})
		}
	}
}

func TestRerunTable(t *testing.T) {
	flat := func(*testing.T) archive.Meta { return sampleMeta() }
	tmpl := func(sha string) func(*testing.T) archive.Meta {
		return func(t *testing.T) archive.Meta {
			m := sampleMeta()
			m.User = userNode(t, "project: core\n")
			m.TemplateSHA = sha
			return m
		}
	}
	cases := []struct {
		name        string
		todaysFile  bool // the existing file is testdata/flat.md, from today's code
		file, rerun func(*testing.T) archive.Meta
		changed     bool // the session's source changed between runs
		want        archive.Result
	}{
		{"today's flat file, no template", true, nil, flat, false, archive.Unchanged},
		{"today's flat file, no template, source changed", true, nil, flat, true, archive.Updated},
		{"today's flat file, a template", true, nil, tmpl("tmpl-a"), false, archive.Updated},
		{"no template, no template", false, flat, flat, false, archive.Unchanged},
		{"no template, a template", false, flat, tmpl("tmpl-a"), false, archive.Updated},
		{"template A, template A", false, tmpl("tmpl-a"), tmpl("tmpl-a"), false, archive.Unchanged},
		{"template A, template A, source changed", false, tmpl("tmpl-a"), tmpl("tmpl-a"), true, archive.Updated},
		{"template A, template B", false, tmpl("tmpl-a"), tmpl("tmpl-b"), false, archive.Updated},
		{"template A, no template", false, tmpl("tmpl-a"), flat, false, archive.Updated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dest := t.TempDir()
			tr := fixtureTranscript()
			if c.todaysFile {
				data, err := os.ReadFile("testdata/flat.md")
				require.NoError(t, err)
				p, err := archive.Path(dest, sampleMeta(), tr)
				require.NoError(t, err)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, data, 0o644))
			} else {
				_, r, err := archive.Write(dest, c.file(t), tr, false)
				require.NoError(t, err)
				require.Equal(t, archive.Wrote, r)
			}
			if c.changed {
				tr.SourceSHA256 = "sha-two"
			}
			rerun := c.rerun(t)
			p, r, err := archive.Write(dest, rerun, tr, false)
			require.NoError(t, err)
			require.Equal(t, c.want, r)

			// An updated file is what the rerun's config renders, and a
			// third run leaves it alone.
			if c.want == archive.Updated {
				got, err := os.ReadFile(p)
				require.NoError(t, err)
				want, err := archive.Render(rerun, tr)
				require.NoError(t, err)
				require.Equal(t, string(want), string(got))
			}
			_, r, err = archive.Write(dest, rerun, tr, false)
			require.NoError(t, err)
			require.Equal(t, archive.Unchanged, r)
		})
	}
}
