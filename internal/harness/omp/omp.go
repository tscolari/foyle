// Package omp finds and reads oh-my-pi (omp) sessions: JSONL files under
// <home>/agent/sessions/<dir>/, one record per line.
package omp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tscolari/foyle/internal/harness"
	"github.com/tscolari/foyle/internal/transcript"
)

const (
	you   = "You"
	agent = "Agent"
)

var _ harness.Harness = (*Harness)(nil)

// Harness is the omp harness, reading from one omp home.
type Harness struct {
	home string
}

// New returns the harness for the omp home (production: ~/.omp).
func New(home string) *Harness { return &Harness{home: home} }

// Name is "omp".
func (h *Harness) Name() string { return "omp" }

// Find lists the top-level sessions under agent/sessions whose recorded cwd
// is worktree or below it. Directory names only narrow the search: omp
// encodes the cwd with "/" turned into "-", which can't tell the two apart.
func (h *Harness) Find(ctx context.Context, worktree string) ([]harness.SessionRef, error) {
	wt, err := canonical(worktree)
	if err != nil {
		return nil, fmt.Errorf("find omp sessions: %w", err)
	}
	prefix, err := dirPrefix(wt)
	if err != nil {
		return nil, fmt.Errorf("find omp sessions: %w", err)
	}
	root := filepath.Join(h.home, "agent", "sessions")
	fsys := os.DirFS(root)
	dirs, err := fs.ReadDir(fsys, ".")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find omp sessions: %w", err)
	}
	var refs []harness.SessionRef
	for _, d := range dirs {
		if !d.IsDir() || (d.Name() != prefix && !strings.HasPrefix(d.Name(), prefix+"-")) {
			continue
		}
		files, err := sessionFiles(fsys, d.Name())
		if err != nil {
			return nil, fmt.Errorf("find omp sessions: %w", err)
		}
		for _, p := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cwd, ok, err := headerCwd(fsys, p)
			if err != nil {
				return nil, fmt.Errorf("find omp sessions: %s: %w", filepath.Join(root, p), err)
			}
			if !ok {
				continue
			}
			c, err := canonical(cwd)
			if err != nil {
				continue
			}
			if c == wt || strings.HasPrefix(c, wt+string(filepath.Separator)) {
				refs = append(refs, harness.SessionRef{FS: fsys, Path: p, Source: "local"})
			}
		}
	}
	return refs, nil
}

// Imported lists every top-level *.jsonl in fsys; subdirectories hold
// subagent transcripts and are skipped.
func (h *Harness) Imported(fsys fs.FS, source string) ([]harness.SessionRef, error) {
	files, err := sessionFiles(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("list imported omp sessions: %w", err)
	}
	refs := make([]harness.SessionRef, 0, len(files))
	for _, p := range files {
		refs = append(refs, harness.SessionRef{FS: fsys, Path: p, Source: source})
	}
	return refs, nil
}

// sessionFiles lists the *.jsonl files directly in dir, in name order.
func sessionFiles(fsys fs.FS, dir string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		out = append(out, path.Join(dir, e.Name()))
	}
	return out, nil
}

// canonical returns p absolute and cleaned, with symlinks resolved when p
// exists.
func canonical(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// dirPrefix is omp's directory name for the canonical worktree wt, without
// any trailing marker: "-" plus the path relative to $HOME for a path in
// $HOME, "--" plus the absolute path otherwise, with "/" and ":" as "-".
// A session directory belongs to wt or below it when its name is the prefix
// or starts with the prefix and "-".
func dirPrefix(wt string) (string, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home, err := canonical(userHome)
	if err != nil {
		return "", err
	}
	encode := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace
	rel, err := filepath.Rel(home, wt)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if rel == "." {
			return "-", nil
		}
		return "-" + encode(rel), nil
	}
	return "--" + encode(strings.TrimPrefix(wt, string(filepath.Separator))), nil
}

// headerCwd returns the cwd of the file's "session" record. ok is false when
// the file has none (yet).
func headerCwd(fsys fs.FS, p string) (cwd string, ok bool, err error) {
	f, err := fsys.Open(p)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, readErr := r.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", false, readErr
		}
		complete := readErr == nil
		if len(bytes.TrimSpace(line)) > 0 {
			var rec struct {
				Type string `json:"type"`
				Cwd  string `json:"cwd"`
			}
			if err := json.Unmarshal(line, &rec); err != nil {
				if !complete {
					return "", false, nil // truncated last line
				}
				return "", false, fmt.Errorf("line %d: %w", n, err)
			}
			if rec.Type == "session" {
				return rec.Cwd, true, nil
			}
		}
		if !complete {
			return "", false, nil
		}
	}
}

// envelope is what every record has.
type envelope struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ParentID  string `json:"parentId"`
	Timestamp string `json:"timestamp"`
}

// node is one record in the id/parentId tree.
type node struct {
	id, parent string
	idx        int
	at         time.Time
	turn       *transcript.Turn
	model      string // for an Agent turn
}

// Read returns the session's conversation. See the package's kept-records
// rules in turnOf; the main body is the path from the last record back to
// the root, and every other branch with kept turns is abandoned.
func (h *Harness) Read(ref harness.SessionRef) (transcript.Transcript, error) {
	data, err := fs.ReadFile(ref.FS, ref.Path)
	if err != nil {
		return transcript.Transcript{}, fmt.Errorf("read omp session %s: %w", ref.Path, err)
	}
	sum := sha256.Sum256(data)
	tr := transcript.Transcript{
		Harness:      h.Name(),
		Source:       ref.Source,
		SourceSHA256: hex.EncodeToString(sum[:]),
	}
	fail := func(n int, format string, args ...any) (transcript.Transcript, error) {
		return transcript.Transcript{}, fmt.Errorf("read omp session %s: line %d: %s", ref.Path, n, fmt.Sprintf(format, args...))
	}

	var nodes []*node
	sawHeader := false
	lines := bytes.Split(data, []byte("\n"))
	for i, line := range lines {
		n := i + 1
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var env envelope
		if err := json.Unmarshal(line, &env); err != nil {
			if i == len(lines)-1 {
				break // truncated last line: omp is still writing it
			}
			return fail(n, "%v", err)
		}
		switch env.Type {
		case "session":
			var hdr struct {
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal(line, &hdr); err != nil {
				return fail(n, "%v", err)
			}
			tr.ID, tr.Cwd, sawHeader = env.ID, hdr.Cwd, true
			continue
		case "title":
			var t struct {
				Title string `json:"title"`
			}
			if err := json.Unmarshal(line, &t); err != nil {
				return fail(n, "%v", err)
			}
			tr.Title = t.Title
			continue
		}
		if env.ID == "" {
			continue
		}
		nd := &node{id: env.ID, parent: env.ParentID, idx: len(nodes)}
		if t, err := time.Parse(time.RFC3339Nano, env.Timestamp); err == nil {
			nd.at = t.UTC()
		}
		text, who, model, err := turnOf(env.Type, line)
		if err != nil {
			return fail(n, "%v", err)
		}
		if who != "" {
			if nd.at.IsZero() {
				return fail(n, "bad timestamp %q", env.Timestamp)
			}
			nd.turn = &transcript.Turn{Who: who, At: nd.at, Text: text}
			nd.model = model
		}
		nodes = append(nodes, nd)
	}
	if !sawHeader {
		return transcript.Transcript{}, fmt.Errorf("read omp session %s: no session record", ref.Path)
	}
	if len(nodes) == 0 {
		return tr, nil
	}

	byID := make(map[string]*node, len(nodes))
	hasChild := make(map[string]bool, len(nodes))
	for _, nd := range nodes {
		byID[nd.id] = nd
	}
	for _, nd := range nodes {
		if _, ok := byID[nd.parent]; ok {
			hasChild[nd.parent] = true
		}
	}

	// ancestry returns the path from the root down to nd.
	ancestry := func(nd *node) []*node {
		var up []*node
		seen := map[*node]bool{}
		for cur := nd; cur != nil && !seen[cur]; cur = byID[cur.parent] {
			seen[cur] = true
			up = append(up, cur)
		}
		reverse(up)
		return up
	}

	claimed := map[*node]bool{}
	mainPath := ancestry(nodes[len(nodes)-1])
	for _, nd := range mainPath {
		claimed[nd] = true
	}
	tr.Turns = turns(mainPath)

	type branch struct {
		first int
		b     transcript.Branch
	}
	var branches []branch
	for _, leaf := range nodes {
		if hasChild[leaf.id] || claimed[leaf] {
			continue
		}
		var up []*node
		cur := leaf
		for ; cur != nil && !claimed[cur]; cur = byID[cur.parent] {
			claimed[cur] = true
			up = append(up, cur)
		}
		reverse(up)
		bt := turns(up)
		if len(bt) == 0 {
			continue
		}
		branches = append(branches, branch{first: up[0].idx, b: transcript.Branch{After: splitTime(cur, ancestry), Turns: bt}})
	}
	sort.Slice(branches, func(i, j int) bool { return branches[i].first < branches[j].first })
	for _, b := range branches {
		tr.Abandoned = append(tr.Abandoned, b.b)
	}

	seenModel := map[string]bool{}
	for _, nd := range nodes {
		if claimed[nd] && nd.model != "" && !seenModel[nd.model] {
			seenModel[nd.model] = true
			tr.Models = append(tr.Models, nd.model)
		}
	}

	all := append([]transcript.Turn(nil), tr.Turns...)
	for _, b := range tr.Abandoned {
		all = append(all, b.Turns...)
	}
	for _, t := range all {
		if tr.Started.IsZero() || t.At.Before(tr.Started) {
			tr.Started = t.At
		}
		if t.At.After(tr.Ended) {
			tr.Ended = t.At
		}
	}
	return tr, nil
}

// splitTime is the time of the last kept turn up to and including split, the
// node a branch split off from; with no turn before it, split's own time.
func splitTime(split *node, ancestry func(*node) []*node) time.Time {
	if split == nil {
		return time.Time{}
	}
	if t := turns(ancestry(split)); len(t) > 0 {
		return t[len(t)-1].At
	}
	return split.at
}

// turns collects the kept turns of a path, merging consecutive agent texts
// into one turn at the first one's time.
func turns(path []*node) []transcript.Turn {
	var out []transcript.Turn
	for _, nd := range path {
		if nd.turn == nil {
			continue
		}
		if last := len(out) - 1; last >= 0 && nd.turn.Who == agent && out[last].Who == agent {
			out[last].Text += "\n\n" + nd.turn.Text
			continue
		}
		out = append(out, *nd.turn)
	}
	return out
}

// turnOf applies the kept-records table to one record: user message text and
// a user's skill call become You turns, assistant message text an Agent turn,
// everything else is dropped. who is empty for a dropped record. A
// user-attributed custom_message of an unknown type is an error.
func turnOf(typ string, line []byte) (text, who, model string, err error) {
	switch typ {
	case "message":
		var r struct {
			Message struct {
				Role    string          `json:"role"`
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &r); err != nil {
			return "", "", "", err
		}
		switch r.Message.Role {
		case "user":
			who = you
		case "assistant":
			who, model = agent, r.Message.Model
		default:
			return "", "", "", nil
		}
		text, err := textParts(r.Message.Content)
		if err != nil || strings.TrimSpace(text) == "" {
			return "", "", "", err
		}
		return text, who, model, nil
	case "custom_message":
		var r struct {
			Details struct {
				Name string `json:"name"`
				Args string `json:"args"`
			} `json:"details"`
		}
		var head struct {
			CustomType  string `json:"customType"`
			Attribution string `json:"attribution"`
		}
		if err := json.Unmarshal(line, &head); err != nil {
			return "", "", "", err
		}
		if head.Attribution != "user" {
			return "", "", "", nil
		}
		if head.CustomType != "skill-prompt" {
			return "", "", "", fmt.Errorf("user custom_message of unknown customType %q", head.CustomType)
		}
		if err := json.Unmarshal(line, &r); err != nil {
			return "", "", "", err
		}
		text := "invoked " + r.Details.Name
		if r.Details.Args != "" {
			text += ": " + r.Details.Args
		}
		return text, you, "", nil
	}
	return "", "", "", nil
}

// textParts joins a message content's text parts; content is either a
// string or a list of typed parts.
func textParts(content json.RawMessage) (string, error) {
	if len(content) == 0 || string(content) == "null" {
		return "", nil
	}
	if content[0] == '"' {
		var s string
		err := json.Unmarshal(content, &s)
		return s, err
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &parts); err != nil {
		return "", err
	}
	var texts []string
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n\n"), nil
}

func reverse(s []*node) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
