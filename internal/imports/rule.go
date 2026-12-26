// Package imports evaluates import rules: which files a file may import. A rule names the importing files and the
// repository paths they must not, or may only, import. ast-grep cannot say where an import points, because that needs the
// importer's own path, the other files of the repository and Python's lookup order, so june resolves each import
// statement against the file set and judges the resulting edges.
//
// The package is pure: it reads no file, runs no process and knows nothing of git or ast-grep. Its callers extract the
// statements and list the files.
package imports

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vicolby/june/internal/pathglob"
)

// Kind is the value of the kind key that makes a rule document an imports rule.
const Kind = "imports"

// Keys are the top-level keys of an imports rule document. The first six are shared with ordinary rules.
var Keys = []string{"id", "kind", "severity", "message", "note", "url", "from", "forbid", "allow", "ignores", "skip"}

// Later are keys of the design that this release does not read yet. They are refused by name, never ignored.
var Later = []string{"match", "public", "among"}

// The values of the skip key: import statements that are not edges.
const (
	SkipTypeChecking  = "type_checking"
	SkipFunctionLocal = "function_local"
	SkipConditional   = "conditional"
)

// Error is an imports rule that cannot be used. Cause reads after "rule ID " and Fix is an instruction.
type Error struct{ Cause, Fix string }

// Rule is a parsed imports rule. Its zero value is not usable; get one from Parse.
type Rule struct {
	from    pattern
	forbid  []pattern
	allow   []pattern
	ignores [][]string
	skip    map[string]bool
}

// pattern is a path glob in which a whole segment may be a {name} capture.
type pattern struct{ segs []segment }

type segment struct {
	glob    string // a path.Match pattern, or "**" for any number of whole segments
	capture string // the name, when the segment is {name}
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type document struct {
	From    yaml.Node `yaml:"from"`
	Forbid  yaml.Node `yaml:"forbid"`
	Allow   yaml.Node `yaml:"allow"`
	Ignores yaml.Node `yaml:"ignores"`
	Skip    yaml.Node `yaml:"skip"`
}

// Parse reads the imports keys of a rule document. The shared keys (id, severity, message, note, url) are the caller's.
func Parse(raw []byte) (*Rule, *Error) {
	var doc document
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, &Error{"is not a valid imports rule", "keep one YAML mapping with the keys " + strings.Join(Keys, ", ")}
	}
	r := &Rule{skip: map[string]bool{}}
	text, ok := scalar(doc.From)
	switch {
	case doc.From.Kind == 0:
		return nil, &Error{"has no from, so it names no importing files", "set from to a path glob of the importing files, such as app/{module}/service.py"}
	case !ok || strings.TrimSpace(text) == "":
		return nil, &Error{"has a from that is not one path glob", "write from as one repository-root path glob, such as app/{module}/service.py or app/core/**"}
	}
	var bad *Error
	if r.from, bad = parsePattern("from", text, nil); bad != nil {
		return nil, bad
	}
	bound := map[string]bool{}
	for _, s := range r.from.segs {
		if s.capture != "" {
			if bound[s.capture] {
				return nil, &Error{fmt.Sprintf("has a from %q that captures %s twice", text, s.capture), "capture each name once in from, so a target can refer to it unambiguously"}
			}
			bound[s.capture] = true
		}
	}
	for _, list := range []struct {
		name string
		node yaml.Node
		dst  *[]pattern
	}{{"forbid", doc.Forbid, &r.forbid}, {"allow", doc.Allow, &r.allow}} {
		entries, bad := entries(list.name, list.node)
		if bad != nil {
			return nil, bad
		}
		for _, e := range entries {
			p, bad := parsePattern(list.name+" entry", e, bound)
			if bad != nil {
				return nil, bad
			}
			*list.dst = append(*list.dst, p)
		}
	}
	if len(r.forbid) == 0 && len(r.allow) == 0 {
		return nil, &Error{"has neither forbid nor allow, so it judges nothing", "list the targets the importer must not import under forbid, or the only targets it may import under allow"}
	}
	list, bad := entries("ignores", doc.Ignores)
	if bad != nil {
		return nil, bad
	}
	for _, g := range list {
		if strings.ContainsAny(g, "{}") {
			return nil, &Error{fmt.Sprintf("has an ignores entry %q with a { or }, but ignores take plain path globs", g), "write ignores as path globs without captures, such as tests/** or app/legacy"}
		}
		segs, ok := pathglob.Parse(g)
		if !ok {
			return nil, &Error{fmt.Sprintf("has an ignores entry %q that is not a valid glob", g), "write path globs relative to the repository root, such as tests/** or app/legacy"}
		}
		r.ignores = append(r.ignores, segs)
	}
	list, bad = entries("skip", doc.Skip)
	if bad != nil {
		return nil, bad
	}
	for _, v := range list {
		if !slices.Contains([]string{SkipTypeChecking, SkipFunctionLocal, SkipConditional}, v) {
			return nil, &Error{fmt.Sprintf("has a skip value %q that is not %s, %s or %s", v, SkipTypeChecking, SkipFunctionLocal, SkipConditional), "list the import kinds that are not edges, such as skip: [type_checking, function_local]"}
		}
		r.skip[v] = true
	}
	return r, nil
}

func scalar(n yaml.Node) (string, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", false
	}
	return n.Value, true
}

// entries reads a key that holds a list of strings. A key that is absent has no entries; one that is present has at least one.
func entries(name string, n yaml.Node) ([]string, *Error) {
	if n.Kind == 0 {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, &Error{"has a " + name + " that is not a list of " + noun(name), "write " + name + " as a YAML list, such as " + example(name)}
	}
	if len(n.Content) == 0 {
		return nil, &Error{"has an empty " + name + ", which would do nothing", "list at least one entry, such as " + example(name) + ", or remove " + name}
	}
	out := make([]string, len(n.Content))
	for i, c := range n.Content {
		s, ok := scalar(*c)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, &Error{"has a " + name + " that is not a list of " + noun(name), "write " + name + " as a YAML list of strings, such as " + example(name)}
		}
		out[i] = s
	}
	return out, nil
}

func noun(name string) string {
	if name == "skip" {
		return "import kinds"
	}
	return "path globs"
}

func example(name string) string {
	switch name {
	case "skip":
		return "[type_checking, function_local]"
	case "ignores":
		return "[tests/**]"
	}
	return "[app/infra/]"
}

// parsePattern reads a path glob with {name} captures. A trailing / means the directory and everything below it.
// bound lists the captures it may use; nil means the pattern is a from, which binds them.
func parsePattern(what, text string, bound map[string]bool) (pattern, *Error) {
	invalid := func() (pattern, *Error) {
		return pattern{}, &Error{fmt.Sprintf("has a %s %q that is not a valid glob", what, text),
			"write a repository-root path glob of literal names, * within a segment, ** across segments and {name} for a whole segment, such as app/{module}/routes.py"}
	}
	dir := strings.HasSuffix(text, "/")
	trimmed := strings.TrimSuffix(strings.TrimPrefix(text, "./"), "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return invalid()
	}
	var p pattern
	for _, s := range strings.Split(trimmed, "/") {
		switch {
		case s == "" || s == "." || s == "..":
			return invalid()
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") && identRe.MatchString(s[1:len(s)-1]):
			name := s[1 : len(s)-1]
			if bound != nil && !bound[name] {
				return pattern{}, &Error{fmt.Sprintf("has a %s %q that uses the capture {%s}, which from does not capture", what, text, name),
					"capture the name in from, such as from: app/{" + name + "}/service.py, or write a literal name"}
			}
			p.segs = append(p.segs, segment{capture: name})
		case strings.ContainsAny(s, "{}"):
			return pattern{}, &Error{fmt.Sprintf("has a %s %q with a { or } that is not a whole-segment {name} capture", what, text),
				"write a capture as a whole segment such as app/{module}/service.py, and not as part of a name"}
		default:
			if _, err := path.Match(s, ""); err != nil {
				return invalid()
			}
			p.segs = append(p.segs, segment{glob: s})
		}
	}
	if dir {
		p.segs = append(p.segs, segment{glob: "**"})
	}
	return p, nil
}

// match matches the pattern against a slash-separated path. With bind, a capture binds the segment it meets and the
// bindings come back; without it, a capture must meet the segment binds already holds.
func (p pattern) match(file string, binds map[string]string, bind bool) (map[string]string, bool) {
	return matchSegments(p.segs, strings.Split(file, "/"), binds, bind)
}

func matchSegments(pat []segment, segs []string, binds map[string]string, bind bool) (map[string]string, bool) {
	for len(pat) > 0 {
		s := pat[0]
		switch {
		case s.glob == "**":
			for len(pat) > 1 && pat[1].glob == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				return binds, true
			}
			for i := 0; i <= len(segs); i++ {
				if b, ok := matchSegments(pat[1:], segs[i:], binds, bind); ok {
					return b, true
				}
			}
			return nil, false
		case len(segs) == 0:
			return nil, false
		case s.capture != "":
			if !bind {
				if binds[s.capture] != segs[0] {
					return nil, false
				}
				break
			}
			next := make(map[string]string, len(binds)+1)
			for k, v := range binds {
				next[k] = v
			}
			next[s.capture] = segs[0]
			binds = next
		default:
			if ok, _ := path.Match(s.glob, segs[0]); !ok {
				return nil, false
			}
		}
		pat, segs = pat[1:], segs[1:]
	}
	return binds, len(segs) == 0
}

func (r *Rule) ignored(file string) bool {
	return pathglob.MatchesAnyPrefix(r.ignores, strings.Split(file, "/"))
}

// Judges reports whether the rule judges the imports of the file: it matches from and no ignores entry spares it.
// file is a slash-separated path relative to the repository root.
func (r *Rule) Judges(file string) bool {
	_, ok := r.from.match(file, map[string]string{}, true)
	return ok && !r.ignored(file)
}

// Skips reports whether the rule leaves the statement out because of its skip key.
func (r *Rule) Skips(st Statement) bool {
	return r.skip[SkipTypeChecking] && st.TypeChecking || r.skip[SkipFunctionLocal] && st.Local || r.skip[SkipConditional] && st.Conditional
}

// Violations are the targets of the statement that the rule forbids, sorted and without repeats, or nil when the rule
// does not judge the statement. targets are the repository-root paths the statement resolves to. An import of the file
// by itself is no edge, and an edge is not judged when its importer or its target is ignored.
func (r *Rule) Violations(st Statement, targets []string) []string {
	binds, ok := r.from.match(st.File, map[string]string{}, true)
	if !ok || r.ignored(st.File) || r.Skips(st) {
		return nil
	}
	var out []string
	for _, t := range targets {
		if t == st.File || r.ignored(t) {
			continue
		}
		if r.forbids(t, binds) || len(r.allow) > 0 && !r.allows(t, binds) {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (r *Rule) forbids(target string, binds map[string]string) bool {
	return slices.ContainsFunc(r.forbid, func(p pattern) bool { _, ok := p.match(target, binds, false); return ok })
}

func (r *Rule) allows(target string, binds map[string]string) bool {
	return slices.ContainsFunc(r.allow, func(p pattern) bool { _, ok := p.match(target, binds, false); return ok })
}
