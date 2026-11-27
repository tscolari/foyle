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
//
// Find returns every ref it matched even when err != nil. A file whose
// header can't be read, or that has id-bearing records but no session
// record, is reported in a *harness.FindError: in Failed when it's in the
// worktree's own directory, in Skipped when its directory only matches the
// prefix (a subdirectory of the worktree or a sibling), since its owner
// can't be known. A file with neither (empty, or just created) is passed
// over. Any other error is fatal.
func (h *Harness) Find(ctx context.Context, worktree string) ([]harness.SessionRef, error) {
	wt, err := canonical(worktree)
	if err != nil {
		return nil, fmt.Errorf("find omp sessions: %w", err)
	}
	prefix, own, err := dirPrefix(wt)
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
	var (
		refs []harness.SessionRef
		fe   harness.FindError
	)
	for _, d := range dirs {
		if !d.IsDir() || (d.Name() != prefix && !strings.HasPrefix(d.Name(), prefix+"-")) {
			continue
		}
		problem := func(name string, err error) {
			err = fmt.Errorf("%s: %w", name, unwrapPath(err))
			if d.Name() == own {
				fe.Failed = append(fe.Failed, err)
			} else {
				fe.Skipped = append(fe.Skipped, err)
			}
		}
		files, err := sessionFiles(fsys, d.Name())
		if err != nil {
			problem(filepath.Join(root, d.Name()), err)
			continue
		}
		for _, p := range files {
			if err := ctx.Err(); err != nil {
				return refs, err
			}
			name := filepath.Join(root, filepath.FromSlash(p))
			cwd, ok, err := headerCwd(fsys, p)
			if err != nil {
				problem(name, err)
				continue
			}
			if !ok {
				continue
			}
			c, err := canonical(cwd)
			if err != nil {
				continue
			}
			if c == wt || strings.HasPrefix(c, wt+string(filepath.Separator)) {
				refs = append(refs, harness.SessionRef{FS: fsys, Path: p, Source: "local", Name: name})
			}
		}
	}
	if len(fe.Failed) > 0 || len(fe.Skipped) > 0 {
		return refs, &fe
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
		refs = append(refs, harness.SessionRef{FS: fsys, Path: p, Source: source, Name: source + ":" + p})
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

// canonical returns p absolute and cleaned, with symlinks resolved. For a
// path that doesn't exist (a deleted worktree), the longest existing
// ancestor is resolved and the rest appended, so /tmp/gone still becomes
// /private/tmp/gone on macOS.
func canonical(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	dir, rest := abs, ""
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// dirPrefix returns omp's directory name for the canonical worktree wt
// (own) and the prefix that names wt and the paths below it: "-tmp-" plus
// the path relative to the system temp directory for a path under it, else
// "-" plus the path relative to $HOME for a path in $HOME, with own equal
// to the prefix; else "--" plus the absolute path, with own being the
// prefix plus "--". "/" and ":" are encoded as "-". A session directory
// belongs to wt or below it when its name is the prefix or starts with the
// prefix and "-".
func dirPrefix(wt string) (prefix, own string, err error) {
	encode := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace
	tmp, err := canonical(os.TempDir())
	if err != nil {
		return "", "", err
	}
	if rel, ok := within(tmp, wt); ok {
		if rel == "" {
			return "-tmp", "-tmp", nil
		}
		p := "-tmp-" + encode(rel)
		return p, p, nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	home, err := canonical(userHome)
	if err != nil {
		return "", "", err
	}
	if rel, ok := within(home, wt); ok {
		p := "-" + encode(rel)
		return p, p, nil
	}
	p := "--" + encode(strings.TrimPrefix(wt, string(filepath.Separator)))
	return p, p + "--", nil
}

// within returns p relative to base ("" for base itself) when p is base or
// below it.
func within(base, p string) (string, bool) {
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return rel, true
}

// errNoHeader is a file with records but no session record: it can't be
// matched to a worktree, but it isn't a file omp has only just created.
var errNoHeader = errors.New("no session record")

// headerCwd returns the cwd of the file's "session" record. ok is false when
// the file has none yet: it's empty, or holds no id-bearing record. A file
// with id-bearing records but no session record is errNoHeader.
func headerCwd(fsys fs.FS, p string) (cwd string, ok bool, err error) {
	f, err := fsys.Open(p)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	sawID := false
	for n := 1; ; n++ {
		line, readErr := r.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", false, readErr
		}
		complete := readErr == nil
		if len(bytes.TrimSpace(line)) > 0 {
			var rec struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Cwd  string `json:"cwd"`
			}
			if err := json.Unmarshal(line, &rec); err != nil {
				if complete {
					return "", false, fmt.Errorf("line %d: %w", n, err)
				}
				// a truncated last line: omp is still writing it
			} else if rec.Type == "session" {
				return rec.Cwd, true, nil
			}
			sawID = sawID || rec.ID != ""
		}
		if !complete {
			if sawID {
				return "", false, errNoHeader
			}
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
	// ActiveLeafID, on the last record, names the session's leaf: a string
	// id, or null for an empty main path.
	ActiveLeafID json.RawMessage `json:"activeLeafId"`
}

// node is one record in the id/parentId tree.
type node struct {
	id, parent string
	idx        int // in file order among nodes
	line       int // in the file, for errors
	at         time.Time
	turn       *transcript.Turn
	model      string          // for an Agent turn
	leaf       json.RawMessage // the record's activeLeafId, if any
}

// selects is the leaf the record selects: its activeLeafId when that's a
// string, its own id when it has none. ok is false for a null or
// non-string activeLeafId.
func (nd *node) selects() (id string, ok bool) {
	if len(nd.leaf) == 0 {
		return nd.id, true
	}
	if err := json.Unmarshal(nd.leaf, &id); err != nil {
		return "", false
	}
	return id, true
}

// unwrapPath drops an *fs.PathError's op and path, which the caller's own
// prefix already names.
func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Read returns the session's conversation: turnOf decides which records are
// kept, the main body is the path from the root to the leaf mainPathOf
// finds, and every other branch with kept turns is abandoned. A kept turn
// the tree can't place (no id, a duplicate id, a cycle) is an error, never
// dropped. A file with no session record and no id-bearing records is
// harness.ErrNoSession. Errors start with ref.Name (ref.Path when Name is
// empty).
func (h *Harness) Read(ref harness.SessionRef) (transcript.Transcript, error) {
	name := ref.Name
	if name == "" {
		name = ref.Path
	}
	data, err := fs.ReadFile(ref.FS, ref.Path)
	if err != nil {
		return transcript.Transcript{}, fmt.Errorf("%s: %w", name, unwrapPath(err))
	}
	sum := sha256.Sum256(data)
	tr := transcript.Transcript{
		Harness:      h.Name(),
		Source:       ref.Source,
		SourceSHA256: hex.EncodeToString(sum[:]),
	}
	fail := func(n int, format string, args ...any) (transcript.Transcript, error) {
		return transcript.Transcript{}, fmt.Errorf("%s: line %d: %s", name, n, fmt.Sprintf(format, args...))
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
		text, who, model, err := turnOf(env.Type, line)
		if err != nil {
			return fail(n, "%v", err)
		}
		if env.ID == "" {
			if who != "" {
				return fail(n, "%s turn without an id", who)
			}
			continue
		}
		nd := &node{id: env.ID, parent: env.ParentID, idx: len(nodes), line: n, leaf: env.ActiveLeafID}
		if t, err := time.Parse(time.RFC3339Nano, env.Timestamp); err == nil {
			nd.at = t.UTC()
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
		if len(nodes) == 0 {
			return transcript.Transcript{}, fmt.Errorf("%s: %w", name, harness.ErrNoSession)
		}
		return transcript.Transcript{}, fmt.Errorf("%s: %w", name, errNoHeader)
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
	mainPath := mainPathOf(nodes, byID, ancestry)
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
	// Every node is claimed but those no leaf reaches: behind a duplicate
	// id or in a cycle. A kept turn there would be lost.
	for _, nd := range nodes {
		if nd.turn != nil && !claimed[nd] {
			return fail(nd.line, "%s turn on no branch: duplicate id %q or a cycle", nd.turn.Who, nd.id)
		}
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

// turnOf applies the kept-records table to one record. You turns: a user
// message's text parts and an "[image]" per image part; a user's
// skill-prompt as "invoked <name>[: <args>]" plus its images; a user's
// collab-prompt as "from <from>: <text>". Agent turns: an assistant
// message's text parts. Everything else is dropped (who is empty),
// including user-attributed custom_messages with display: false. A
// displayed user-attributed custom_message of an unknown type, or a
// skill-prompt without a name, is an error.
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
		text, err := contentText(r.Message.Content, who == you)
		if err != nil || strings.TrimSpace(text) == "" {
			return "", "", "", err
		}
		return text, who, model, nil
	case "custom_message":
		var r struct {
			CustomType  string          `json:"customType"`
			Attribution string          `json:"attribution"`
			Display     *bool           `json:"display"`
			Content     json.RawMessage `json:"content"`
			Details     json.RawMessage `json:"details"`
		}
		if err := json.Unmarshal(line, &r); err != nil {
			return "", "", "", err
		}
		// Agent-attributed records and omp's hidden companions to a user
		// message aren't mine.
		if r.Attribution != "user" || (r.Display != nil && !*r.Display) {
			return "", "", "", nil
		}
		var details struct {
			Name string `json:"name"`
			Args string `json:"args"`
			From string `json:"from"`
		}
		if len(r.Details) > 0 && string(r.Details) != "null" {
			if err := json.Unmarshal(r.Details, &details); err != nil {
				return "", "", "", fmt.Errorf("%s details: %w", r.CustomType, err)
			}
		}
		switch r.CustomType {
		case "skill-prompt":
			if details.Name == "" {
				return "", "", "", errors.New("skill-prompt without details.name")
			}
			parts := []string{"invoked " + details.Name}
			if details.Args != "" {
				parts[0] += ": " + details.Args
			}
			// The skill body is a known file; only attached images are kept.
			images, err := imageParts(r.Content)
			if err != nil {
				return "", "", "", err
			}
			return strings.Join(append(parts, images...), "\n\n"), you, "", nil
		case "collab-prompt":
			text, err := contentText(r.Content, false)
			if err != nil || strings.TrimSpace(text) == "" {
				return "", "", "", err
			}
			if details.From != "" {
				text = "from " + details.From + ": " + text
			}
			return text, you, "", nil
		}
		return "", "", "", fmt.Errorf("user custom_message of unknown customType %q", r.CustomType)
	}
	return "", "", "", nil
}

// mainPathOf finds the session's leaf the way omp does, from the last
// id-bearing record: an empty path when its activeLeafId is null; the
// record it selects when that names a record; otherwise (a dangling or
// non-string activeLeafId) the last self-selected record, one with no
// activeLeafId or with its own id, or an empty path when there's none. It
// returns the root-to-leaf path.
func mainPathOf(nodes []*node, byID map[string]*node, ancestry func(*node) []*node) []*node {
	last := nodes[len(nodes)-1]
	if strings.TrimSpace(string(last.leaf)) == "null" {
		return nil
	}
	if id, ok := last.selects(); ok {
		if leaf, found := byID[id]; found {
			return ancestry(leaf)
		}
	}
	for i := len(nodes) - 1; i >= 0; i-- {
		if id, ok := nodes[i].selects(); ok && id == nodes[i].id {
			return ancestry(nodes[i])
		}
	}
	return nil
}

type part struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// decodeParts reads a content that's either a string (one text part) or a
// list of typed parts.
func decodeParts(content json.RawMessage) ([]part, error) {
	s := strings.TrimSpace(string(content))
	if s == "" || s == "null" {
		return nil, nil
	}
	if strings.HasPrefix(s, `"`) {
		var text string
		err := json.Unmarshal(content, &text)
		return []part{{Type: "text", Text: text}}, err
	}
	var parts []part
	err := json.Unmarshal(content, &parts)
	return parts, err
}

// contentText joins a message's text parts, in order, by blank lines; with
// images, each image part counts as the text "[image]".
func contentText(content json.RawMessage, images bool) (string, error) {
	parts, err := decodeParts(content)
	if err != nil {
		return "", err
	}
	var texts []string
	for _, p := range parts {
		switch {
		case p.Type == "text" && strings.TrimSpace(p.Text) != "":
			texts = append(texts, p.Text)
		case p.Type == "image" && images:
			texts = append(texts, "[image]")
		}
	}
	return strings.Join(texts, "\n\n"), nil
}

// imageParts is an "[image]" for each image part of content.
func imageParts(content json.RawMessage) ([]string, error) {
	parts, err := decodeParts(content)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range parts {
		if p.Type == "image" {
			out = append(out, "[image]")
		}
	}
	return out, nil
}

func reverse(s []*node) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
