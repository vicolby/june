// Package structure evaluates structure rules: assertions about which files and folders exist, which ast-grep cannot make
// because it reads one file at a time. A rule names the directories it governs and what each must hold, and june judges
// them over the file tree and the paths a change added or deleted.
package structure

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vicolby/june/internal/pathglob"
)

// Keys are the top-level keys of a structure rule document. The first six are shared with ordinary rules.
var Keys = []string{"id", "kind", "severity", "message", "note", "url", "match", "ignores", "require", "allow", "extra", "forbid"}

// Kind is the value of the kind key that makes a rule document a structure rule.
const Kind = "structure"

// Error is a structure rule that cannot be used. Cause reads after "rule ID " and Fix is an instruction.
type Error struct{ Cause, Fix string }

// Rule is a parsed structure rule. Its zero value is not usable; get one from Parse.
type Rule struct {
	match   []segment // empty when only forbid is set: the rule then covers the whole repository
	ignores [][]string
	require []requirement
	allow   []namePattern
	forbid  []namePattern
	extra   bool
}

type segment struct{ literal, capture string }

// requirement is a path every matched directory must hold. text is the path as written, without its leading and trailing slash.
type requirement struct {
	text string
	root bool // relative to the repository root and not to the matched directory
	dir  bool // a directory is required, not a file
}

// namePattern is the name of one entry, with * as a wildcard, as allow and forbid write it.
type namePattern struct {
	pattern string
	dir     bool
}

var (
	captureRe = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	identRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type document struct {
	Match   yaml.Node `yaml:"match"`
	Ignores yaml.Node `yaml:"ignores"`
	Require yaml.Node `yaml:"require"`
	Allow   yaml.Node `yaml:"allow"`
	Extra   yaml.Node `yaml:"extra"`
	Forbid  yaml.Node `yaml:"forbid"`
}

// Parse reads the structure keys of a rule document. The shared keys (id, severity, message, note, url) are the caller's.
func Parse(raw []byte) (*Rule, *Error) {
	var doc document
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, &Error{"is not a valid structure rule", "keep one YAML mapping with the keys " + strings.Join(Keys, ", ")}
	}
	r := &Rule{}
	// Only forbid can cover the whole repository: it is judged per added path and so needs no matched directory.
	if doc.Match.Kind == 0 && doc.Forbid.Kind != 0 {
		if doc.Require.Kind != 0 || doc.Allow.Kind != 0 || doc.Extra.Kind != 0 {
			return nil, &Error{"has require, allow or extra but no match", "set match to the directory they judge, such as app/{module}/; only forbid may omit match and then covers the whole repository"}
		}
	} else {
		text, ok := scalar(doc.Match)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, &Error{"has no match, or a match that is not a directory path", "set match to a repository-root directory path such as app/{module}/"}
		}
		var bad *Error
		if r.match, bad = parseMatch(text); bad != nil {
			return nil, bad
		}
	}
	bound := map[string]bool{}
	for _, s := range r.match {
		if s.capture != "" {
			bound[s.capture] = true
		}
	}
	list, ok := strList(doc.Ignores)
	if !ok {
		return nil, &Error{"has an ignores that is not a list of globs", "write ignores as a list of path globs such as app/legacy"}
	}
	for _, g := range list {
		segs, ok := pathglob.Parse(g)
		if !ok {
			return nil, &Error{fmt.Sprintf("has an ignores entry %q that is not a valid glob", g), "write path globs relative to the repository root, such as app/legacy or app/**/internal"}
		}
		r.ignores = append(r.ignores, segs)
	}
	list, ok = strList(doc.Require)
	if !ok {
		return nil, &Error{"has a require that is not a list of paths", "write require as a list of files and directories such as [routes.py, \"/tests/{module}/\"]"}
	}
	for _, p := range list {
		req, bad := parseRequire(p, bound)
		if bad != nil {
			return nil, bad
		}
		r.require = append(r.require, req)
	}
	list, ok = strList(doc.Allow)
	if !ok {
		return nil, &Error{"has an allow that is not a list of names", "write allow as a list of names such as [__init__.py, \"*/\"]"}
	}
	for _, name := range list {
		np, ok := parseName(name)
		if !ok {
			return nil, &Error{fmt.Sprintf("has an allow entry %q that is not one file or directory name", name), "name one entry of the matched directory, with * as a wildcard and a trailing / for a directory, such as \"*.md\" or \"*/\""}
		}
		r.allow = append(r.allow, np)
	}
	if doc.Forbid.Kind != 0 {
		list, ok := strList(doc.Forbid)
		switch {
		case !ok:
			return nil, &Error{"has a forbid that is not a list of names", "write forbid as a list of names such as [utils.py, \"legacy/\"]"}
		case len(list) == 0:
			return nil, &Error{"has an empty forbid, which forbids nothing", "list the names to forbid such as [utils.py, \"legacy/\"], or remove forbid"}
		}
		for _, name := range list {
			np, ok := parseName(name)
			if !ok {
				return nil, &Error{fmt.Sprintf("has a forbid entry %q that is not one file or directory name", name), "name one entry, at any depth, with * as a wildcard and a trailing / for a directory, such as \"utils.py\", \"*_helpers.py\" or \"legacy/\""}
			}
			r.forbid = append(r.forbid, np)
		}
	}
	if extra, set := scalar(doc.Extra); doc.Extra.Kind != 0 && (!set || extra != "error") {
		return nil, &Error{"has an extra that is not error", "write extra: error to fail on files that are neither required nor allowed, or remove it"}
	}
	r.extra = doc.Extra.Kind != 0
	if len(r.allow) > 0 && !r.extra {
		return nil, &Error{"has an allow without extra: error, so allow would change nothing", "add extra: error, or remove allow"}
	}
	if len(r.require) == 0 && !r.extra && len(r.forbid) == 0 {
		return nil, &Error{"has nothing to enforce: it needs require, extra or forbid", "list the paths every matched directory must hold under require, set extra: error with an allow list, or list the names to forbid under forbid"}
	}
	return r, nil
}

// parseName reads one entry name: a name with * as a wildcard and a trailing / for a directory, never a path.
func parseName(name string) (namePattern, bool) {
	pattern := strings.TrimSuffix(name, "/")
	if _, err := path.Match(pattern, ""); err != nil || strings.TrimSpace(pattern) == "" || pattern == "." || pattern == ".." || strings.Contains(pattern, "/") {
		return namePattern{}, false
	}
	return namePattern{pattern, strings.HasSuffix(name, "/")}, true
}

func scalar(n yaml.Node) (string, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", false
	}
	return n.Value, true
}

func strList(n yaml.Node) ([]string, bool) {
	if n.Kind == 0 || n.Tag == "!!null" {
		return nil, true
	}
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	out := make([]string, len(n.Content))
	for i, c := range n.Content {
		s, ok := scalar(*c)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

func parseMatch(text string) ([]segment, *Error) {
	fix := "set match to a repository-root directory path of literal names and {name} captures, such as app/{module}/; use ignores for globs"
	refuse := func(why string) ([]segment, *Error) {
		return nil, &Error{fmt.Sprintf("has a match %q that %s", text, why), fix}
	}
	if strings.HasPrefix(text, "/") {
		return refuse("starts with /, but it is already relative to the repository root")
	}
	var segs []segment
	seen := map[string]bool{}
	for _, s := range strings.Split(strings.TrimSuffix(text, "/"), "/") {
		switch {
		case s == "" || s == "." || s == "..":
			return refuse("has an empty, . or .. segment")
		case strings.ContainsAny(s, "*?[]\\"):
			return refuse("has a glob character in a segment")
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") && identRe.MatchString(s[1:len(s)-1]):
			name := s[1 : len(s)-1]
			if seen[name] {
				return refuse("captures " + name + " twice")
			}
			seen[name] = true
			segs = append(segs, segment{capture: name})
		case strings.ContainsAny(s, "{}"):
			return refuse("has a { or } that is not a whole-segment {name} capture")
		default:
			segs = append(segs, segment{literal: s})
		}
	}
	return segs, nil
}

func parseRequire(text string, bound map[string]bool) (requirement, *Error) {
	fix := "write a file or directory path relative to the matched directory, with a leading / for the repository root and a trailing / for a directory, and {name} for a capture of match"
	req := requirement{root: strings.HasPrefix(text, "/"), dir: strings.HasSuffix(text, "/")}
	req.text = strings.TrimSuffix(strings.TrimPrefix(text, "/"), "/")
	bad := func(why string) (requirement, *Error) {
		return req, &Error{fmt.Sprintf("has a require entry %q that %s", text, why), fix}
	}
	if req.text == "" {
		return bad("names no path")
	}
	for _, s := range strings.Split(req.text, "/") {
		if s == "" || s == "." || s == ".." {
			return bad("has an empty, . or .. segment")
		}
	}
	for _, m := range captureRe.FindAllStringSubmatch(req.text, -1) {
		if !bound[m[1]] {
			return bad("uses the capture {" + m[1] + "}, which match does not capture")
		}
	}
	if strings.ContainsAny(captureRe.ReplaceAllString(req.text, ""), "{}") {
		return bad("has a { or } that is not a {name} capture")
	}
	return req, nil
}

// Changes are the paths a change added or deleted, relative to the repository root, with a trailing slash for a directory.
// A renamed path is a delete and an add. Paths whose content changed are not changes: structure is about which paths exist.
type Changes struct {
	Added, Deleted []string
	InScope        func(string) bool
}

// Finding is one violation of a rule.
type Finding struct {
	// Path is where the finding attaches, relative to the repository root, without a trailing slash:
	// the matched directory when a required entry is missing, else the changed path of an entry that is not allowed
	// or whose name is forbidden.
	Path string
	// Missing is the required path that does not exist, relative to the repository root, with a trailing slash for a directory.
	Missing string
	// Unexpected is the entry of the matched directory that is neither required nor allowed, relative to the
	// repository root, with a trailing slash for a directory.
	Unexpected string
	// Forbidden is the entry whose name the rule forbids, relative to the repository root, with a trailing slash for a
	// directory. It is the added path itself, or a directory above it. Exactly one of Missing, Unexpected and Forbidden is set.
	Forbidden string
	// Legacy is true when the change did not cause the violation: the directory was not touched, or the entry was not added.
	Legacy bool
	// Unknown is true when the tree cannot tell whether this is a violation, because a directory whose entries cannot be
	// listed hides whether the missing path exists, or whether the unexpected entry existed before the change.
	Unknown bool
}

// Detail says what is wrong, in june's words: "missing app/orders/service.py", "unexpected app/helpers.py" or "forbidden app/utils.py".
func (f Finding) Detail() string {
	switch {
	case f.Unknown && f.Missing != "":
		return "cannot tell whether " + f.Missing + " exists"
	case f.Unknown:
		return "cannot tell whether " + f.Unexpected + " existed before the change"
	case f.Missing != "":
		return "missing " + f.Missing
	case f.Forbidden != "":
		return "forbidden " + f.Forbidden
	}
	return "unexpected " + f.Unexpected
}

// Entry is the repository-root path the finding is about, as the rule's author would spell it.
func (f Finding) Entry() string { return cmp.Or(f.Missing, f.Forbidden, f.Unexpected) }

// Tree is the entries of a repository after a change.
type Tree struct{ root *node }

type node struct {
	kids   map[string]*node
	file   bool
	dir    bool
	opaque bool // a directory whose entries cannot be listed
}

func (n *node) isDir() bool { return n.dir || n.opaque || len(n.kids) > 0 }

// NewTree indexes slash-separated entry paths relative to the repository root; a path with a trailing slash is a directory.
// unlisted are directories that exist but whose entries cannot be listed, so what lies below them is unknown.
func NewTree(entries, unlisted []string) *Tree {
	t := &Tree{root: &node{}}
	for _, p := range unlisted {
		t.add(p).opaque = true
	}
	for _, p := range entries {
		if n := t.add(p); strings.HasSuffix(p, "/") {
			n.dir = true
		} else {
			n.file = true
		}
	}
	return t
}

func (t *Tree) add(p string) *node {
	n := t.root
	for _, s := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if n.kids == nil {
			n.kids = map[string]*node{}
		}
		k := n.kids[s]
		if k == nil {
			k = &node{}
			n.kids[s] = k
		}
		n = k
	}
	return n
}

// find is the node at p. When there is none, hidden is true if a directory above p cannot be listed, so p may exist.
func (t *Tree) find(p string) (n *node, hidden bool) {
	n = t.root
	for _, s := range strings.Split(p, "/") {
		hidden = hidden || n.opaque
		if n = n.kids[s]; n == nil {
			return nil, hidden
		}
	}
	return n, false
}

func (n *node) names() []string {
	names := make([]string, 0, len(n.kids))
	for name := range n.kids {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// walk visits every directory the segments match, with its captures.
func (n *node) walk(segs []segment, dir string, binds map[string]string, visit func(dir string, n *node, binds map[string]string)) {
	if len(segs) == 0 {
		visit(dir, n, binds)
		return
	}
	s := segs[0]
	if s.capture == "" {
		if k := n.kids[s.literal]; k != nil && k.isDir() {
			k.walk(segs[1:], join(dir, s.literal), binds, visit)
		}
		return
	}
	for _, name := range n.names() {
		if k := n.kids[name]; k.isDir() {
			next := maps.Clone(binds)
			next[s.capture] = name
			k.walk(segs[1:], join(dir, name), next, visit)
		}
	}
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// changed indexes Changes: every changed path and the directories above it are touched, and the first added path
// at or under a path is what an extra entry is reported on. firstNew is the same for the added paths that did not exist
// before the change, which are the only ones a forbidden name can fail on. unknown holds the paths that may have existed before the change,
// because a directory that cannot be listed hides whether its old entries remain.
type changed struct {
	touched    map[string]bool
	firstAdded map[string]string
	firstNew   map[string]string
	unknown    map[string]bool
}

func index(t *Tree, c Changes) changed {
	ch := changed{touched: map[string]bool{}, firstAdded: map[string]string{}, firstNew: map[string]string{}, unknown: map[string]bool{}}
	// walk visits p and every directory above it.
	walk := func(p string, visit func(string)) {
		for {
			visit(p)
			i := strings.LastIndex(p, "/")
			if i < 0 {
				return
			}
			p = p[:i]
		}
	}
	addedPaths, addedBelow := map[string]bool{}, map[string]bool{}
	added := make([]string, len(c.Added))
	for i, p := range c.Added {
		added[i] = strings.TrimSuffix(p, "/")
	}
	sort.Strings(added)
	for _, p := range added {
		addedPaths[p] = true
		for q := path.Dir(p); q != "."; q = path.Dir(q) {
			addedBelow[q] = true
		}
		if c.InScope != nil && !c.InScope(p) {
			continue
		}
		walk(p, func(q string) {
			ch.touched[q] = true
			if _, seen := ch.firstAdded[q]; !seen {
				ch.firstAdded[q] = p
			}
		})
	}
	for _, p := range c.Deleted {
		if p = strings.TrimSuffix(p, "/"); c.InScope == nil || c.InScope(p) {
			walk(p, func(q string) { ch.touched[q] = true })
		}
	}
	before := slices.Clone(c.Deleted)
	var unlisted, doubt []string
	var retain func(*node, string)
	retain = func(n *node, p string) {
		if !addedPaths[p] {
			if n.file {
				before = append(before, p)
			}
			if n.dir {
				before = append(before, p+"/")
			}
			if n.opaque && addedBelow[p] {
				doubt = append(doubt, p+"/")
			} else if n.opaque {
				unlisted = append(unlisted, p)
			}
		}
		for name, kid := range n.kids {
			retain(kid, join(p, name))
		}
	}
	retain(t.root, "")
	old, unsure := NewTree(before, unlisted), NewTree(doubt, nil)
	for p := range ch.firstAdded {
		prev, hidden := old.find(p)
		now, _ := t.find(p)
		if prev != nil && now != nil && prev.isDir() == now.isDir() {
			delete(ch.firstAdded, p)
		} else if maybe, _ := unsure.find(p); prev == nil && (hidden || maybe != nil) {
			ch.unknown[p] = true
		}
	}
	// firstAdded keeps an added path only when it did not exist before as the same kind of entry.
	for _, p := range added {
		if _, fresh := ch.firstAdded[p]; fresh {
			walk(p, func(q string) {
				if _, seen := ch.firstNew[q]; !seen {
					ch.firstNew[q] = p
				}
			})
		}
	}
	return ch
}

// Check judges every directory the rule matches in t against the change c.
// Findings in a touched directory are the change's to fix, except an entry the change did not add, which is legacy;
// every finding in a directory the change did not touch is legacy. Findings are sorted.
func (r *Rule) Check(t *Tree, c Changes) (findings []Finding, checked int) {
	ch := index(t, c)
	if len(r.match) == 0 {
		if len(ch.touched) > 0 {
			checked = 1
		}
		findings = r.forbidden(t.root, "", ch)
		sortFindings(findings)
		return findings, checked
	}
	t.root.walk(r.match, "", map[string]string{}, func(dir string, n *node, binds map[string]string) {
		if r.ignored(dir) {
			return
		}
		touched := ch.touched[dir]
		if touched {
			checked++
		}
		findings = append(findings, r.forbidden(n, dir, ch)...)
		inside := map[string]bool{}
		for _, req := range r.require {
			abs := resolve(req, dir, binds)
			if rel, ok := strings.CutPrefix(abs, dir+"/"); ok {
				inside[strings.SplitN(rel, "/", 2)[0]] = true
			}
			k, hidden := t.find(abs)
			if req.dir && k != nil && k.isDir() || !req.dir && k != nil && k.file {
				continue
			}
			entry := abs
			if req.dir {
				entry += "/"
			}
			findings = append(findings, Finding{Path: dir, Missing: entry, Legacy: !touched, Unknown: hidden})
		}
		if !r.extra {
			return
		}
		for _, name := range n.names() {
			kid := n.kids[name]
			if inside[name] || r.allows(name, kid.isDir()) {
				continue
			}
			p := join(dir, name)
			entry := p
			if kid.isDir() {
				entry += "/"
			}
			f := Finding{Path: p, Unexpected: entry, Legacy: true}
			if first := ch.firstAdded[p]; first != "" {
				f.Path, f.Legacy, f.Unknown = first, false, ch.unknown[p]
			}
			findings = append(findings, f)
		}
	})
	sortFindings(findings)
	return findings, checked
}

func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Entry() < b.Entry()
	})
}

// forbidden finds the entries below dir, at any depth, whose name the rule forbids. An entry that has an added path at
// or under it fails on the first one; any other is legacy and is not searched further. Ignored paths are skipped with
// everything below them.
func (r *Rule) forbidden(dir *node, base string, ch changed) []Finding {
	if len(r.forbid) == 0 {
		return nil
	}
	var out []Finding
	for _, name := range dir.names() {
		kid := dir.kids[name]
		p := join(base, name)
		if r.ignored(p) {
			continue
		}
		if r.forbids(name, kid.isDir()) {
			entry := p
			if kid.isDir() {
				entry += "/"
			}
			first := ch.firstNew[p]
			if first == "" {
				out = append(out, Finding{Path: p, Forbidden: entry, Legacy: true})
				continue
			}
			out = append(out, Finding{Path: first, Forbidden: entry})
		}
		out = append(out, r.forbidden(kid, p, ch)...)
	}
	return out
}

func (r *Rule) forbids(name string, dir bool) bool {
	return slices.ContainsFunc(r.forbid, func(f namePattern) bool {
		ok, _ := path.Match(f.pattern, name)
		return ok && f.dir == dir
	})
}

func (r *Rule) ignored(dir string) bool {
	return pathglob.MatchesAnyPrefix(r.ignores, strings.Split(dir, "/"))
}

func (r *Rule) allows(name string, dir bool) bool {
	for _, a := range r.allow {
		if ok, _ := path.Match(a.pattern, name); ok && a.dir == dir {
			return true
		}
	}
	return false
}

// resolve is the repository-root path a requirement names inside dir, with the captures filled in.
func resolve(req requirement, dir string, binds map[string]string) string {
	p := captureRe.ReplaceAllStringFunc(req.text, func(m string) string { return binds[m[1:len(m)-1]] })
	if req.root {
		return p
	}
	return join(dir, p)
}

// Misbehavior is an example that disagrees with its list: a valid example the rule reports, or an invalid one it does not.
type Misbehavior struct {
	// List is "valid" or "invalid" and Index the example's number from one in that list.
	List  string
	Index int
	// Detail says the first finding when the rule reported a valid example.
	Detail string
}

// Verify evaluates examples, each a list of file paths forming a virtual tree in which every path was just added.
// A valid example must have no finding and an invalid one at least one.
func (r *Rule) Verify(valid, invalid [][]string) []Misbehavior {
	var out []Misbehavior
	for _, list := range []struct {
		name     string
		examples [][]string
		want     bool // whether the rule must report the example
	}{{"valid", valid, false}, {"invalid", invalid, true}} {
		for i, files := range list.examples {
			fs, _ := r.Check(NewTree(files, nil), Changes{Added: files})
			if (len(fs) > 0) == list.want {
				continue
			}
			m := Misbehavior{List: list.name, Index: i + 1}
			if len(fs) > 0 {
				m.Detail = fs[0].Detail()
			}
			out = append(out, m)
		}
	}
	return out
}
