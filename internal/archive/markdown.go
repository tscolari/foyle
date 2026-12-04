package archive

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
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
	// Dir is the rendered path below dest, one folder per segment; empty
	// means today's <repo>/<ticket>.
	Dir []string
	// User is the rendered frontmatter template, a mapping, or nil without
	// a template.
	User *yaml.Node
	// TemplateSHA is the sha256 of the frontmatter template file, "" without
	// one.
	TemplateSHA string
}

// Render returns the markdown file for t: YAML frontmatter, the title, the
// turns and, when there are any, the abandoned branches. Without m.User the
// frontmatter is foyle's keys alone; with it, the user's keys come first and
// foyle's go under a single foyle: key.
func Render(m Meta, t transcript.Transcript) ([]byte, error) {
	fm, err := frontmatter(m, t)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(fm); err != nil {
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
		text, open := escapeText(turn.Text)
		buf.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			buf.WriteByte('\n')
		}
		if open != "" {
			buf.WriteString(open + "\n")
		}
		buf.WriteByte('\n')
	}
}

// fakeTurn is a line that would render as a turn heading: an ATX heading,
// indented up to 3 spaces, whose text starts like writeTurns' own.
var fakeTurn = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(You|Agent) · `)

// escapeText returns text with the first # of every line outside a fenced
// code block that matches fakeTurn escaped as \#, so turn text never forges
// a turn heading, and the fence (e.g. "```") of a fenced code block left open
// at the end of text, or "" when every fence is closed. Lines end at "\n",
// "\r\n" or a bare "\r", and keep their endings.
func escapeText(text string) (escaped, open string) {
	var b strings.Builder
	for rest := text; rest != ""; {
		line, eol := rest, ""
		if i := strings.IndexAny(rest, "\r\n"); i >= 0 {
			line, eol = rest[:i], rest[i:i+1]
			if strings.HasPrefix(rest[i:], "\r\n") {
				eol = "\r\n"
			}
		}
		rest = rest[len(line)+len(eol):]
		if open == "" && fakeTurn.MatchString(line) {
			k := strings.IndexByte(line, '#')
			b.WriteString(line[:k] + `\` + line[k:])
		} else {
			b.WriteString(line)
		}
		b.WriteString(eol)
		open = nextFence(open, line)
	}
	return b.String(), open
}

// nextFence applies one line to open, the fence of the fenced code block the
// line is in ("" for none), and returns the fence after it. Fences follow
// CommonMark: up to 3 spaces of indent, then 3 or more backticks or tildes.
// A closer uses the same character, is at least as long and is followed by
// nothing but spaces or tabs; a backtick opener's info string has no backtick.
func nextFence(open, line string) string {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 || rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return open
	}
	after := strings.TrimLeft(rest, rest[:1])
	run := rest[:len(rest)-len(after)]
	switch {
	case len(run) < 3:
		return open
	case open != "":
		if run[0] == open[0] && len(run) >= len(open) && strings.Trim(after, " \t") == "" {
			return ""
		}
		return open
	case run[0] == '`' && strings.Contains(after, "`"):
		return ""
	default:
		return run
	}
}

// frontmatter builds the mapping node directly so the key order is exact.
// m.User is only read, never changed, so one node can serve many sessions.
func frontmatter(m Meta, t transcript.Transcript) (*yaml.Node, error) {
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
	}
	own := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, f := range fields {
		own.Content = append(own.Content, str(f.key), f.value)
	}
	if m.User == nil {
		own.Content = append(own.Content, str("foyle"), str(m.Version))
		return own, nil
	}

	if err := checkUser(m); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(m.User.Content)/2)
	for i := 0; i+1 < len(m.User.Content); i += 2 {
		k := m.User.Content[i]
		if k.Kind != yaml.ScalarNode {
			continue
		}
		if k.Value == "foyle" {
			return nil, errors.New(`frontmatter template must not set the "foyle" key`)
		}
		if seen[k.Value] {
			return nil, fmt.Errorf("frontmatter template has duplicate key %q", k.Value)
		}
		seen[k.Value] = true
	}
	own.Content = append(own.Content,
		str("version"), str(m.Version),
		str("template_sha256"), str(m.TemplateSHA))
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = make([]*yaml.Node, 0, len(m.User.Content)+2)
	node.Content = append(node.Content, m.User.Content...)
	node.Content = append(node.Content, str("foyle"), own)
	return node, nil
}

// checkUser refuses a template frontmatter that is not a mapping or has no
// template hash: without the hash, a later run without a template would
// leave the file unchanged.
func checkUser(m Meta) error {
	if m.User == nil {
		return nil
	}
	if m.User.Kind != yaml.MappingNode {
		return errors.New("frontmatter template must render to a mapping")
	}
	if m.TemplateSHA == "" {
		return errors.New("frontmatter template given without its template_sha256")
	}
	return nil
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
