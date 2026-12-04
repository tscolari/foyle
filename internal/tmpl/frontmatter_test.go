package tmpl_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/tscolari/foyle/internal/tmpl"
	"github.com/tscolari/foyle/internal/transcript"
)

// render loads fm, validates, renders it for the sample run, and returns the
// encoded YAML and its decoded form.
func render(t *testing.T, fm string, r tmpl.RunData, tr transcript.Transcript) (string, map[string]any) {
	t.Helper()
	tp, err := tmpl.Load("{{.repo}}/{{.ticket}}", writeFile(t, "frontmatter.yaml", fm))
	require.NoError(t, err)
	require.NoError(t, tp.Validate())
	node, err := tp.RenderFrontmatter(r, tr)
	require.NoError(t, err)
	require.Equal(t, yaml.MappingNode, node.Kind)
	out, err := yaml.Marshal(node)
	require.NoError(t, err)
	var back map[string]any
	require.NoError(t, yaml.Unmarshal(out, &back), string(out))
	return string(out), back
}

func TestFrontmatterRendersNestedAndLists(t *testing.T) {
	// The double quotes inside the second value would be a YAML error in a
	// double-quoted scalar, so use the single-quoted form the user would.
	fm := `Origin: "[[{{.remote.name | default .repo}} {{.ticket}}]]"
Created At: '[[{{.archived | date "2006-01-02"}}]]'
Tags:
  - llm-archive
Nested:
  Who: "{{.harness}}"
  Models: ["{{index .models 0}}"]
`
	_, back := render(t, fm, runData(), sampleTranscript())
	require.Equal(t, map[string]any{
		"Origin":     "[[core 1234]]",
		"Created At": "[[2026-12-04]]",
		"Tags":       []any{"llm-archive"},
		"Nested": map[string]any{
			"Who":    "omp",
			"Models": []any{"m1"},
		},
	}, back)
}

func TestFrontmatterKeepsOrder(t *testing.T) {
	tp, err := tmpl.Load("{{.repo}}", writeFile(t, "fm.yaml", "b: x\na: y\nc: z\n"))
	require.NoError(t, err)
	node, err := tp.RenderFrontmatter(runData(), sampleTranscript())
	require.NoError(t, err)
	var keys []string
	for i := 0; i < len(node.Content); i += 2 {
		keys = append(keys, node.Content[i].Value)
	}
	require.Equal(t, []string{"b", "a", "c"}, keys)
}

func TestFrontmatterKeepsNonStrings(t *testing.T) {
	out, back := render(t, "Count: 3\nDone: true\nNothing: null\nRatio: 1.5\n", runData(), sampleTranscript())
	require.Equal(t, map[string]any{"Count": 3, "Done": true, "Nothing": nil, "Ratio": 1.5}, back)
	require.Equal(t, "Count: 3\nDone: true\nNothing: null\nRatio: 1.5\n", out)
}

func TestFrontmatterStringsStayStrings(t *testing.T) {
	r := runData()
	r.Branch = "true"
	r.Workspace = "null"
	fm := `Ticket: "{{.ticket}}"
Branch: "{{.branch}}"
Workspace: "{{.workspace}}"
Day: '{{.archived | date "2006-01-02"}}'
Float: "1.5"
List: ["{{.ticket}}"]
`
	r.Archived = at("2026-01-01T00:00:00Z")
	out, back := render(t, fm, r, sampleTranscript())
	require.Equal(t, map[string]any{
		"Ticket":    "1234",
		"Branch":    "true",
		"Workspace": "null",
		"Day":       "2026-01-01",
		"Float":     "1.5",
		"List":      []any{"1234"},
	}, back, out)
	require.Contains(t, out, `Ticket: "1234"`)
}

func TestFrontmatterQuotesYAML11Booleans(t *testing.T) {
	// A plain value that renders to a YAML 1.1 boolean must be quoted, or a
	// YAML 1.1 reader (Obsidian's, PyYAML) takes it as a boolean.
	for _, word := range []string{
		"y", "Y", "yes", "Yes", "YES", "n", "N", "no", "No", "NO",
		"true", "True", "TRUE", "false", "False", "FALSE",
		"on", "On", "ON", "off", "Off", "OFF",
	} {
		t.Run(word, func(t *testing.T) {
			fm := "P: " + word[:1] + `{{"` + word[1:] + `"}}` + "\n"
			out, back := render(t, fm, runData(), sampleTranscript())
			require.Equal(t, map[string]any{"P": word}, back, out)
			require.Equal(t, `P: "`+word+`"`+"\n", out)
		})
	}
	out, back := render(t, "P: n{{\"o\"}}\nQ: o{{\"n\"}}\nR: no{{\"pe\"}}\n", runData(), sampleTranscript())
	require.Equal(t, map[string]any{"P": "no", "Q": "on", "R": "nope"}, back, out)
	require.Equal(t, "P: \"no\"\nQ: \"on\"\nR: nope\n", out)
}

func TestFrontmatterHostileTitle(t *testing.T) {
	tr := sampleTranscript()
	// Each source style, and what it appends to the rendered title.
	styles := []struct{ name, src, suffix string }{
		{"double", "Title: \"{{.title}}\"\n", ""},
		{"literal", "Title: |\n  {{.title}}\n", "\n"},
		{"literal strip", "Title: |-\n  {{.title}}\n", ""},
		{"folded", "Title: >\n  {{.title}}\n", "\n"},
		{"folded strip", "Title: >-\n  {{.title}}\n", ""},
	}
	for _, title := range []string{
		"Fix \"cache\": now\nsecond line",
		"trailing newline\n",
		"- looks like a list",
		"#comment",
		"  spaces  ",
		"key: value",
		"{flow: map}",
		"*alias",
		"\tleading tab",
		"x\n\ty",
		"multi\n\tline\twith\ttabs\n",
	} {
		for _, s := range styles {
			t.Run(s.name+"/"+title, func(t *testing.T) {
				tr.Title = title
				out, back := render(t, s.src, runData(), tr)
				require.Equal(t, map[string]any{"Title": title + s.suffix}, back, out)
			})
		}
	}
}

func TestFrontmatterTopLevelMustBeMapping(t *testing.T) {
	for name, content := range map[string]string{
		"list":    "- a\n- b\n",
		"scalar":  "just text\n",
		"empty":   "",
		"comment": "# nothing here\n",
	} {
		t.Run(name, func(t *testing.T) {
			fm := writeFile(t, "frontmatter.yaml", content)
			_, err := tmpl.Load("{{.repo}}", fm)
			require.Error(t, err)
			require.Contains(t, err.Error(), fm)
			require.Contains(t, err.Error(), "mapping")
		})
	}
}

func TestFrontmatterRejectsMultipleDocuments(t *testing.T) {
	fm := writeFile(t, "frontmatter.yaml", "a: b\n---\nc: d\n")
	_, err := tmpl.Load("{{.repo}}", fm)
	require.Error(t, err)
	require.Contains(t, err.Error(), fm)
}

func TestFrontmatterRejectsFoyleKey(t *testing.T) {
	fm := writeFile(t, "frontmatter.yaml", "a: b\nfoyle: x\n")
	_, err := tmpl.Load("{{.repo}}", fm)
	require.Error(t, err)
	require.Contains(t, err.Error(), fm+":2")
	require.Contains(t, err.Error(), "foyle")

	// Nested foyle keys are the user's own.
	_, err = tmpl.Load("{{.repo}}", writeFile(t, "ok.yaml", "a:\n  foyle: x\n"))
	require.NoError(t, err)
}

func TestFrontmatterRejectsDuplicateKeys(t *testing.T) {
	for name, c := range map[string]struct {
		content string
		line    string
	}{
		"top-level": {"a: 1\nb: 2\na: 3\n", ":3"},
		"nested":    {"a:\n  x: 1\n  y: 2\n  x: 3\n", ":4"},
		"in list":   {"a:\n  - x: 1\n    x: 2\n", ":3"},
	} {
		t.Run(name, func(t *testing.T) {
			fm := writeFile(t, "frontmatter.yaml", c.content)
			_, err := tmpl.Load("{{.repo}}", fm)
			require.Error(t, err)
			require.Contains(t, err.Error(), fm+c.line)
			require.Contains(t, err.Error(), "duplicate")
		})
	}
}

func TestFrontmatterRejectsAnchorsAliasesAndMerges(t *testing.T) {
	for name, c := range map[string]struct {
		content, line, word string
	}{
		"anchor": {"a: b\nc: &x \"{{.repo}}\"\n", ":2", "anchor"},
		"alias":  {"a: b\nc: &x \"{{.repo}}\"\nd: *x\n", ":2", "alias"},
		"merge":  {"a: b\nm:\n  <<: {foyle: x}\n", ":3", "merge"},
	} {
		t.Run(name, func(t *testing.T) {
			fm := writeFile(t, "frontmatter.yaml", c.content)
			_, err := tmpl.Load("{{.repo}}", fm)
			require.Error(t, err)
			require.Contains(t, err.Error(), fm+c.line)
			require.Contains(t, err.Error(), c.word)
		})
	}

	// An alias before any anchor is still refused, naming the file.
	fm := writeFile(t, "frontmatter.yaml", "a:\n  - *x\n  - &x y\n")
	_, err := tmpl.Load("{{.repo}}", fm)
	require.Error(t, err)
	require.Contains(t, err.Error(), fm)
}

func TestValidateNamesFileAndLine(t *testing.T) {
	load := func(path, content string) (string, error) {
		fm := writeFile(t, "frontmatter.yaml", content)
		tp, err := tmpl.Load(path, fm)
		if err != nil {
			return fm, err
		}
		return fm, tp.Validate()
	}

	t.Run("typo", func(t *testing.T) {
		fm, err := load("{{.repo}}", "a: b\nOrigin: \"{{.tickt}}\"\n")
		require.Error(t, err)
		require.Contains(t, err.Error(), fm+":2")
		require.Contains(t, err.Error(), "tickt")
	})
	t.Run("unknown helper", func(t *testing.T) {
		fm, err := load("{{.repo}}", "a: b\nc:\n  - \"{{nope .ticket}}\"\n")
		require.Error(t, err)
		require.Contains(t, err.Error(), fm+":3")
		require.Contains(t, err.Error(), "nope")
	})
	t.Run("yaml syntax", func(t *testing.T) {
		fm, err := load("{{.repo}}", "a: b\nc: [unclosed\n")
		require.Error(t, err)
		require.Contains(t, err.Error(), fm)
		require.Contains(t, err.Error(), "line")
	})
	t.Run("path typo", func(t *testing.T) {
		_, err := load("{{.tickt}}", "a: b\n")
		require.Error(t, err)
		require.Contains(t, err.Error(), "path")
		require.Contains(t, err.Error(), "tickt")
	})
	t.Run("path unknown helper", func(t *testing.T) {
		_, err := load("{{nope .repo}}", "a: b\n")
		require.Error(t, err)
		require.Contains(t, err.Error(), "path")
		require.Contains(t, err.Error(), "nope")
	})
	t.Run("missing file", func(t *testing.T) {
		_, err := tmpl.Load("{{.repo}}", "/nonexistent/frontmatter.yaml")
		require.Error(t, err)
		require.Contains(t, err.Error(), "/nonexistent/frontmatter.yaml")
	})
}

func TestFrontmatterSHA(t *testing.T) {
	content := "Origin: \"{{.repo}}\"\n"
	fm := writeFile(t, "frontmatter.yaml", content)
	tp, err := tmpl.Load("{{.repo}}", fm)
	require.NoError(t, err)
	raw, err := os.ReadFile(fm)
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	require.Equal(t, hex.EncodeToString(sum[:]), tp.FrontmatterSHA())

	tp, err = tmpl.Load("{{.repo}}", "")
	require.NoError(t, err)
	require.Empty(t, tp.FrontmatterSHA())
	node, err := tp.RenderFrontmatter(runData(), sampleTranscript())
	require.NoError(t, err)
	require.Nil(t, node)
}

func TestRenderFrontmatterDoesNotMutate(t *testing.T) {
	tp, err := tmpl.Load("{{.repo}}", writeFile(t, "fm.yaml", "T: \"{{.title}}\"\n"))
	require.NoError(t, err)
	tr := sampleTranscript()
	first, err := tp.RenderFrontmatter(runData(), tr)
	require.NoError(t, err)
	tr.Title = "other"
	second, err := tp.RenderFrontmatter(runData(), tr)
	require.NoError(t, err)
	require.Equal(t, "Fix the cache", first.Content[1].Value)
	require.Equal(t, "other", second.Content[1].Value)
}

func TestFrontmatterDropsComments(t *testing.T) {
	fm := `# ~/.config/foyle/frontmatter.yaml

# head of Origin
Origin: "[[{{.remote.name}} {{.ticket}}]]" # inline note
X: "1234" # note
Tags:
  # inside the list
  - llm-archive # item note
  - "{{.harness}}"
  # foot of the list
Nested:
  A: 1 # number note
# foot of the file
`
	tp, err := tmpl.Load("{{.repo}}", writeFile(t, "frontmatter.yaml", fm))
	require.NoError(t, err)
	for range 2 {
		node, err := tp.RenderFrontmatter(runData(), sampleTranscript())
		require.NoError(t, err)
		out, err := yaml.Marshal(node)
		require.NoError(t, err)
		require.NotContains(t, string(out), "#", string(out))
		var back map[string]any
		require.NoError(t, yaml.Unmarshal(out, &back))
		require.Equal(t, map[string]any{
			"Origin": "[[core 1234]]",
			"X":      "1234",
			"Tags":   []any{"llm-archive", "omp"},
			"Nested": map[string]any{"A": 1},
		}, back)
	}
}
