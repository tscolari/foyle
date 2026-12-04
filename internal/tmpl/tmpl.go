// Package tmpl renders the user's templates: the folder layout under dest
// (path) and the frontmatter file.
package tmpl

import (
	"fmt"
	"reflect"
	"strings"
	"text/template"
	"text/template/parse"
	"time"

	"github.com/tscolari/foyle/internal/gitinfo"
	"github.com/tscolari/foyle/internal/transcript"
)

// RunData is what a run knows before reading any session.
type RunData struct {
	Repo, Ticket, Branch, Workspace string
	Remote                          gitinfo.Remote
	Archived                        time.Time
}

// PathData is the variable map path sees: the run's names and the remote,
// nothing per session and not .archived.
func PathData(r RunData) map[string]any {
	return map[string]any{
		"repo":      r.Repo,
		"ticket":    r.Ticket,
		"branch":    r.Branch,
		"workspace": r.Workspace,
		"remote": map[string]any{
			"url":   r.Remote.URL,
			"host":  r.Remote.Host,
			"owner": r.Remote.Owner,
			"name":  r.Remote.Name,
		},
	}
}

// SessionData is the full variable map the frontmatter sees.
func SessionData(r RunData, t transcript.Transcript) map[string]any {
	d := PathData(r)
	d["harness"] = t.Harness
	d["session"] = t.ID
	d["title"] = t.Title
	d["cwd"] = t.Cwd
	d["source"] = t.Source
	d["models"] = append([]string{}, t.Models...)
	d["started"] = t.Started.UTC()
	d["ended"] = t.Ended.UTC()
	d["archived"] = r.Archived.UTC()
	return d
}

var funcs = template.FuncMap{
	"date":    date,
	"default": dflt,
	"lower":   strings.ToLower,
	"upper":   strings.ToUpper,
	"trim":    strings.TrimSpace,
	"replace": func(old, repl, s string) string { return strings.ReplaceAll(s, old, repl) },
}

// date formats t with a Go layout; a zero time gives "".
func date(layout string, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(layout)
}

// dflt gives value, or fallback when value is empty.
func dflt(fallback, value any) any {
	v := reflect.ValueOf(value)
	if !v.IsValid() || v.IsZero() {
		return fallback
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array:
		if v.Len() == 0 {
			return fallback
		}
	}
	return value
}

func newTemplate(name, text string) (*template.Template, error) {
	return template.New(name).Funcs(funcs).Option("missingkey=error").Parse(text)
}

// Templates holds the parsed path and, optionally, the frontmatter file.
type Templates struct {
	path *template.Template
	fm   *frontmatter
}

// Load parses pathTmpl and, when frontmatterFile isn't "", the frontmatter
// file. Errors name the file and the YAML line.
func Load(pathTmpl, frontmatterFile string) (*Templates, error) {
	p, err := newTemplate("path", pathTmpl)
	if err != nil {
		return nil, fmt.Errorf("path: %w", err)
	}
	t := &Templates{path: p}
	if frontmatterFile != "" {
		if t.fm, err = loadFrontmatter(frontmatterFile); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// UsesRemote reports whether any template reads .remote, so the caller can
// skip asking git when none does.
func (t *Templates) UsesRemote() bool {
	if usesRemote(t.path) {
		return true
	}
	if t.fm != nil {
		for _, tp := range t.fm.tmpls {
			if usesRemote(tp) {
				return true
			}
		}
	}
	return false
}

func usesRemote(tp *template.Template) bool {
	for _, a := range tp.Templates() {
		if a.Tree != nil && nodeUsesRemote(a.Root, true) {
			return true
		}
	}
	return false
}

// nodeUsesRemote reports whether n may read .remote. rootDot is whether dot
// is still the whole data map there. It errs on the side of true: handing
// the whole map (dot or $) to anything counts, since a false positive only
// costs one git call.
func nodeUsesRemote(n parse.Node, rootDot bool) bool {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, c := range n.Nodes {
			if nodeUsesRemote(c, rootDot) {
				return true
			}
		}
	case *parse.ActionNode:
		return nodeUsesRemote(n.Pipe, rootDot)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, c := range n.Cmds {
			if nodeUsesRemote(c, rootDot) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, a := range n.Args {
			if nodeUsesRemote(a, rootDot) {
				return true
			}
		}
	case *parse.DotNode:
		// {{.}}, {{$x := .}}, {{range .}}, {{index . (…)}}.
		return rootDot
	case *parse.FieldNode:
		return len(n.Ident) > 0 && n.Ident[0] == "remote"
	case *parse.VariableNode:
		// $ is always the whole map.
		return n.Ident[0] == "$" && (len(n.Ident) == 1 || n.Ident[1] == "remote")
	case *parse.ChainNode:
		return nodeUsesRemote(n.Node, rootDot)
	case *parse.IfNode:
		return nodeUsesRemote(n.Pipe, rootDot) || nodeUsesRemote(n.List, rootDot) ||
			nodeUsesRemote(n.ElseList, rootDot)
	case *parse.RangeNode:
		return branchUsesRemote(&n.BranchNode, rootDot)
	case *parse.WithNode:
		return branchUsesRemote(&n.BranchNode, rootDot)
	case *parse.TemplateNode:
		return nodeUsesRemote(n.Pipe, rootDot)
	}
	return false
}

// branchUsesRemote checks a range or with: dot inside its body is the pipe's
// value, not the whole map (a pipe of plain dot already counted).
func branchUsesRemote(b *parse.BranchNode, rootDot bool) bool {
	return nodeUsesRemote(b.Pipe, rootDot) || nodeUsesRemote(b.List, false) ||
		nodeUsesRemote(b.ElseList, rootDot)
}

// sample is the data Validate renders against: every string non-empty, every
// time non-zero, one model.
func sample() (RunData, transcript.Transcript) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := RunData{
		Repo: "sample", Ticket: "sample", Branch: "sample", Workspace: "sample",
		Remote:   gitinfo.Remote{URL: "sample", Host: "sample", Owner: "sample", Name: "sample"},
		Archived: at,
	}
	tr := transcript.Transcript{
		Harness: "sample", ID: "sample", Title: "sample", Cwd: "sample", Source: "sample",
		Started: at, Ended: at, Models: []string{"sample"},
	}
	return r, tr
}

// Validate renders path and the frontmatter against sample data, so an
// unknown variable, a per-session variable in path or a bad helper call
// fails before any session is read.
func (t *Templates) Validate() error {
	r, tr := sample()
	if _, err := t.RenderPath(r); err != nil {
		return err
	}
	_, err := t.RenderFrontmatter(r, tr)
	return err
}

// RenderPath renders path and splits it into folders under dest, refusing
// any segment that could leave dest.
func (t *Templates) RenderPath(r RunData) ([]string, error) {
	var b strings.Builder
	if err := t.path.Execute(&b, PathData(r)); err != nil {
		return nil, fmt.Errorf("path: %w", err)
	}
	s := b.String()
	segs := strings.Split(s, "/")
	for _, seg := range segs {
		if !safeSegment(seg) {
			return nil, fmt.Errorf("path %q: unsafe folder %q", s, seg)
		}
	}
	return segs, nil
}

// safeSegment refuses a folder name that is empty, only whitespace, . or ..,
// or that holds a backslash or a control character.
func safeSegment(seg string) bool {
	if strings.TrimSpace(seg) == "" || seg == "." || seg == ".." {
		return false
	}
	for _, r := range seg {
		if r == '\\' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// FrontmatterSHA is the sha256 of the frontmatter file's bytes, "" without one.
func (t *Templates) FrontmatterSHA() string {
	if t.fm == nil {
		return ""
	}
	return t.fm.sha
}
