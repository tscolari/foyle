package tmpl_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tscolari/foyle/internal/gitinfo"
	"github.com/tscolari/foyle/internal/tmpl"
	"github.com/tscolari/foyle/internal/transcript"
)

func at(s string) time.Time {
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return tm
}

func runData() tmpl.RunData {
	return tmpl.RunData{
		Repo:      "app",
		Ticket:    "1234",
		Branch:    "me/1234/fix-cache",
		Workspace: "1234-fix-cache",
		Remote: gitinfo.Remote{
			URL:   "https://github.com/acme/core.git",
			Host:  "github.com",
			Owner: "acme",
			Name:  "core",
		},
		Archived: at("2026-12-04T09:12:58Z"),
	}
}

func sampleTranscript() transcript.Transcript {
	return transcript.Transcript{
		Harness: "omp",
		ID:      "s1",
		Title:   "Fix the cache",
		Cwd:     "/work/app",
		Source:  "/home/me/.omp/s1.jsonl",
		Started: at("2026-12-04T08:00:00Z"),
		Ended:   at("2026-12-04T09:00:00Z"),
		Models:  []string{"m1"},
	}
}

// writeFile writes content to name in a temp dir and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func TestRenderPathDefault(t *testing.T) {
	tp, err := tmpl.Load("{{.repo}}/{{.ticket}}", "")
	require.NoError(t, err)
	require.NoError(t, tp.Validate())
	got, err := tp.RenderPath(runData())
	require.NoError(t, err)
	require.Equal(t, []string{"app", "1234"}, got)
}

func TestRenderPathRemoteWithFallback(t *testing.T) {
	tp, err := tmpl.Load("{{.remote.name | default .repo}}/{{.ticket}}", "")
	require.NoError(t, err)
	require.NoError(t, tp.Validate())

	got, err := tp.RenderPath(runData())
	require.NoError(t, err)
	require.Equal(t, []string{"core", "1234"}, got)

	r := runData()
	r.Remote = gitinfo.Remote{}
	got, err = tp.RenderPath(r)
	require.NoError(t, err)
	require.Equal(t, []string{"app", "1234"}, got)
}

func TestRenderPathNestedOwner(t *testing.T) {
	tp, err := tmpl.Load("{{.remote.owner}}/{{.remote.name}}", "")
	require.NoError(t, err)
	r := runData()
	r.Remote.Owner = "a/b"
	got, err := tp.RenderPath(r)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "core"}, got)
}

func TestRenderPathRefusesUnsafe(t *testing.T) {
	for name, ticket := range map[string]string{
		"dotdot":    "..",
		"dot":       ".",
		"empty":     "",
		"backslash": `a\b`,
		"nul":       "a\x00b",
		"space":     " ",
		"spaces":    "  \t ",
		"newline":   "a\nb",
		"tab":       "a\tb",
		"control":   "a\x01b",
		"del":       "a\x7fb",
	} {
		t.Run(name, func(t *testing.T) {
			tp, err := tmpl.Load("{{.repo}}/{{.ticket}}", "")
			require.NoError(t, err)
			r := runData()
			r.Ticket = ticket
			_, err = tp.RenderPath(r)
			require.Error(t, err)
			require.Contains(t, err.Error(), "path")
		})
	}

	t.Run("leading slash", func(t *testing.T) {
		tp, err := tmpl.Load("/{{.repo}}", "")
		require.NoError(t, err)
		_, err = tp.RenderPath(runData())
		require.Error(t, err)
	})
}

func TestPathRejectsSessionVariables(t *testing.T) {
	for _, p := range []string{"{{.title}}", "{{.archived}}", "{{.repo}}/{{.models}}"} {
		t.Run(p, func(t *testing.T) {
			tp, err := tmpl.Load(p, "")
			require.NoError(t, err)
			err = tp.Validate()
			require.Error(t, err)
			require.Contains(t, err.Error(), "path")
		})
	}
}

func TestUsesRemote(t *testing.T) {
	plain := writeFile(t, "plain.yaml", "Origin: \"[[{{.repo}} {{.ticket}}]]\"\nTags: [a]\n")
	remote := writeFile(t, "remote.yaml", "Nested:\n  List:\n    - \"{{.remote.name}}\"\n")
	withRemote := writeFile(t, "with.yaml", "A: \"{{with .remote}}{{.name}}{{end}}\"\n")
	dollar := writeFile(t, "dollar.yaml", "A: \"{{range .models}}{{$.remote.host}}{{end}}\"\n")

	for _, c := range []struct {
		name, path, fm string
		want           bool
	}{
		{"neither", "{{.repo}}/{{.ticket}}", plain, false},
		{"no frontmatter", "{{.repo}}", "", false},
		{"path", "{{.remote.name}}/{{.ticket}}", "", true},
		{"path in default", "{{.repo | default .remote.owner}}", "", true},
		{"path in if", "{{if .remote.name}}x{{else}}y{{end}}", "", true},
		{"frontmatter", "{{.repo}}", remote, true},
		{"frontmatter with", "{{.repo}}", withRemote, true},
		{"frontmatter dollar", "{{.repo}}", dollar, true},
		{"dot", "{{.repo}}/{{.}}", "", true},
		{"dot bound to variable", "{{$x := .}}{{$x.remote.name}}", "", true},
		{"with dot variable", "{{with $x := .}}{{$x.remote.name}}{{end}}", "", true},
		{"range over dot", "{{range $k, $v := .}}{{$v}}{{end}}", "", true},
		{"computed index", `{{index . (print "re" "mote")}}`, "", true},
		{"root variable", `{{index $ "remote"}}`, "", true},
		{"dot inside range is an element", "{{range .models}}{{.}}{{end}}", "", false},
		{"dot inside with is the value", "{{with .repo}}{{.}}{{end}}", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp, err := tmpl.Load(c.path, c.fm)
			require.NoError(t, err)
			require.Equal(t, c.want, tp.UsesRemote())
		})
	}
}

func TestHelpers(t *testing.T) {
	tp, err := tmpl.Load(`{{upper .repo}}-{{lower "AB"}}-{{trim "  x "}}-{{replace "-" "_" .workspace}}`, "")
	require.NoError(t, err)
	got, err := tp.RenderPath(runData())
	require.NoError(t, err)
	require.Equal(t, []string{"APP-ab-x-1234_fix_cache"}, got)
}

func TestDateZeroIsEmpty(t *testing.T) {
	fm := writeFile(t, "fm.yaml", "A: \"x{{.ended | date \\\"2006\\\"}}\"\n")
	tp, err := tmpl.Load("{{.repo}}", fm)
	require.NoError(t, err)
	tr := sampleTranscript()
	tr.Ended = time.Time{}
	node, err := tp.RenderFrontmatter(runData(), tr)
	require.NoError(t, err)
	require.Equal(t, "x", node.Content[1].Value)
}

func TestSessionDataKeys(t *testing.T) {
	d := tmpl.SessionData(runData(), sampleTranscript())
	require.Equal(t, map[string]any{
		"url": "https://github.com/acme/core.git", "host": "github.com", "owner": "acme", "name": "core",
	}, d["remote"])
	require.Equal(t, []string{"m1"}, d["models"])
	require.Equal(t, "s1", d["session"])
	require.IsType(t, time.Time{}, d["started"])
	for _, k := range []string{
		"repo", "ticket", "branch", "workspace", "remote", "harness", "session", "title",
		"cwd", "source", "models", "started", "ended", "archived",
	} {
		require.Contains(t, d, k)
	}
	require.Len(t, d, 14)

	p := tmpl.PathData(runData())
	require.Len(t, p, 5)
	for _, k := range []string{"repo", "ticket", "branch", "workspace", "remote"} {
		require.Contains(t, p, k)
	}
}
