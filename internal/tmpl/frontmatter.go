package tmpl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/tscolari/foyle/internal/transcript"
)

// frontmatter is a parsed frontmatter file: its top-level mapping and one
// template per string scalar.
type frontmatter struct {
	file  string
	root  *yaml.Node
	tmpls map[*yaml.Node]*template.Template
	sha   string
}

func loadFrontmatter(file string) (*frontmatter, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	sum := sha256.Sum256(raw)

	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: empty, want a mapping", file)
		}
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("%s: empty, want a mapping", file)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s:%d: the top level is %s, want a mapping", file, root.Line, kindName(root))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		return nil, fmt.Errorf("%s:%d: more than one YAML document", file, extra.Line)
	}

	f := &frontmatter{
		file:  file,
		root:  root,
		tmpls: map[*yaml.Node]*template.Template{},
		sha:   hex.EncodeToString(sum[:]),
	}
	if err := f.parse(root, "", true); err != nil {
		return nil, err
	}
	return f, nil
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a scalar"
	case yaml.AliasNode:
		return "an alias"
	}
	return "not a mapping"
}

func (f *frontmatter) errorf(n *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", f.file, n.Line, fmt.Sprintf(format, args...))
}

// parse checks n and everything below it, and parses every string scalar
// value as a template. name is the key path, for template errors.
func (f *frontmatter) parse(n *yaml.Node, name string, top bool) error {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return f.errorf(n, "anchors (&) and aliases (*) are not allowed")
	}
	switch n.Kind {
	case yaml.MappingNode:
		seen := map[string]int{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Anchor != "" || k.Kind == yaml.AliasNode {
				return f.errorf(k, "anchors (&) and aliases (*) are not allowed")
			}
			if k.Kind != yaml.ScalarNode {
				return f.errorf(k, "a key must be a scalar")
			}
			if k.ShortTag() == "!!merge" {
				return f.errorf(k, "merge keys (<<) are not allowed")
			}
			if first, ok := seen[k.Value]; ok {
				return f.errorf(k, "duplicate key %q (first at line %d)", k.Value, first)
			}
			seen[k.Value] = k.Line
			if top && k.Value == "foyle" {
				return f.errorf(k, "the top-level key %q is foyle's own", k.Value)
			}
			if err := f.parse(v, join(name, k.Value), false); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if err := f.parse(c, name+"["+strconv.Itoa(i)+"]", false); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		if n.ShortTag() != "!!str" {
			return nil
		}
		tp, err := newTemplate(name, n.Value)
		if err != nil {
			return f.errorf(n, "%v", err)
		}
		f.tmpls[n] = tp
	}
	return nil
}

func join(name, key string) string {
	if name == "" {
		return key
	}
	return name + "." + key
}

// RenderFrontmatter renders the frontmatter file for one transcript: a copy
// of its mapping with every string scalar rendered and tagged !!str, so it
// encodes quoted whenever it would otherwise read back as another type (in
// YAML 1.1 too: yes, no, on, off, y, n), and
// without the template's comments. It returns nil without a frontmatter file.
func (t *Templates) RenderFrontmatter(r RunData, tr transcript.Transcript) (*yaml.Node, error) {
	if t.fm == nil {
		return nil, nil
	}
	return t.fm.render(t.fm.root, SessionData(r, tr))
}

func (f *frontmatter) render(n *yaml.Node, data map[string]any) (*yaml.Node, error) {
	c := *n
	// The template's own comments are notes for its author, not archive content.
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	if tp := f.tmpls[n]; tp != nil {
		var b strings.Builder
		if err := tp.Execute(&b, data); err != nil {
			return nil, f.errorf(n, "%v", err)
		}
		c.Tag = "!!str"
		c.Value = b.String()
		// yaml.v3 can't encode every value in block styles (a leading tab is
		// invalid, folding alters tabs), and plain or single-quoted can't
		// hold a newline or tab safely: double quotes escape both.
		c.Style &^= yaml.TaggedStyle | yaml.LiteralStyle | yaml.FoldedStyle
		if strings.ContainsAny(c.Value, "\n\t") {
			c.Style = yaml.DoubleQuotedStyle
		} else if c.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) == 0 && yaml11Bools[c.Value] {
			// yaml.v3 writes these plain, but YAML 1.1 readers take them
			// for booleans.
			c.Style = yaml.DoubleQuotedStyle
		}
		return &c, nil
	}
	if len(n.Content) > 0 {
		c.Content = make([]*yaml.Node, len(n.Content))
		for i, k := range n.Content {
			var err error
			if c.Content[i], err = f.render(k, data); err != nil {
				return nil, err
			}
		}
	}
	return &c, nil
}

// yaml11Bools are the plain scalars YAML 1.1 reads as booleans.
var yaml11Bools = map[string]bool{
	"y": true, "Y": true, "yes": true, "Yes": true, "YES": true,
	"n": true, "N": true, "no": true, "No": true, "NO": true,
	"true": true, "True": true, "TRUE": true,
	"false": true, "False": true, "FALSE": true,
	"on": true, "On": true, "ON": true,
	"off": true, "Off": true, "OFF": true,
}
