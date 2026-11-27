package archive

import (
	"bytes"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/tscolari/foyle/internal/transcript"
)

// turnLayout is the time format of turn and branch headings.
const turnLayout = "2006-01-02 15:04:05 UTC"

// Meta is what an archived file records beyond the transcript itself.
type Meta struct {
	Repo      string
	Ticket    string
	Workspace string
	Branch    string
	Archived  time.Time
	Version   string
}

// Render returns the markdown file for t: YAML frontmatter, the title, the
// turns and, when there are any, the abandoned branches.
func Render(m Meta, t transcript.Transcript) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("---\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(frontmatter(m, t)); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	buf.WriteString("---\n\n")

	if t.Title != "" {
		buf.WriteString("# " + strings.Join(strings.Fields(t.Title), " ") + "\n\n")
	}
	writeTurns(&buf, "###", t.Turns)
	if len(t.Abandoned) > 0 {
		buf.WriteString("## Abandoned branches\n\n")
		for _, b := range t.Abandoned {
			buf.WriteString("### Branch after " + b.After.UTC().Format(turnLayout) + "\n\n")
			writeTurns(&buf, "####", b.Turns)
		}
	}
	return buf.Bytes(), nil
}

func writeTurns(buf *bytes.Buffer, level string, turns []transcript.Turn) {
	for _, turn := range turns {
		buf.WriteString(level + " " + turn.Who + " · " + turn.At.UTC().Format(turnLayout) + "\n\n")
		buf.WriteString(turn.Text)
		if !strings.HasSuffix(turn.Text, "\n") {
			buf.WriteByte('\n')
		}
		if open := openFence(turn.Text); open != "" {
			buf.WriteString(open + "\n")
		}
		buf.WriteByte('\n')
	}
}

// openFence returns the fence (e.g. "```") of a fenced code block left open
// at the end of text, or "" when every fence is closed. Fences follow
// CommonMark: up to 3 spaces of indent, then 3 or more backticks or tildes.
// A closer uses the same character, is at least as long and is followed by
// nothing but spaces or tabs; a backtick opener's info string has no backtick.
// Lines end at "\n", "\r\n" or a bare "\r"; blank lines never matter here.
func openFence(text string) string {
	open := ""
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		rest := strings.TrimLeft(line, " ")
		if len(line)-len(rest) > 3 || rest == "" || (rest[0] != '`' && rest[0] != '~') {
			continue
		}
		after := strings.TrimLeft(rest, rest[:1])
		run := rest[:len(rest)-len(after)]
		if len(run) < 3 {
			continue
		}
		switch {
		case open != "":
			if run[0] == open[0] && len(run) >= len(open) && strings.Trim(after, " \t") == "" {
				open = ""
			}
		case run[0] == '`' && strings.Contains(after, "`"):
		default:
			open = run
		}
	}
	return open
}

// frontmatter builds the mapping node directly so the key order is exact.
func frontmatter(m Meta, t transcript.Transcript) *yaml.Node {
	models := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, model := range t.Models {
		models.Content = append(models.Content, str(model))
	}
	fields := []struct {
		key   string
		value *yaml.Node
	}{
		{"harness", str(t.Harness)},
		{"session", str(t.ID)},
		{"title", str(t.Title)},
		{"repo", str(m.Repo)},
		{"ticket", str(m.Ticket)},
		{"workspace", str(m.Workspace)},
		{"branch", str(m.Branch)},
		{"cwd", str(t.Cwd)},
		{"source", str(t.Source)},
		{"started", timestamp(t.Started)},
		{"ended", timestamp(t.Ended)},
		{"models", models},
		{"source_sha256", str(t.SourceSHA256)},
		{"archived", timestamp(m.Archived)},
		{"foyle", str(m.Version)},
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, f := range fields {
		node.Content = append(node.Content, str(f.key), f.value)
	}
	return node
}

// str is a string scalar; the encoder quotes it when it would otherwise read
// back as another type (a numeric ticket, say).
func str(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

// timestamp is a UTC RFC 3339 timestamp, or null for the zero time.
func timestamp(v time.Time) *yaml.Node {
	if v.IsZero() {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: v.UTC().Format(time.RFC3339)}
}
