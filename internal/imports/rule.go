// Package imports evaluates import rules: which files a file may import. An edge rule names the importing files and the
// repository paths they must not, or may only, import. A boundary rule names a unit directory and the entries of it that
// code outside the unit may import, its public API. ast-grep cannot say where an import points, because that needs the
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
var Keys = []string{"id", "kind", "severity", "message", "note", "url", "from", "forbid", "allow", "match", "public", "ignores", "skip"}

// Later are keys of the design that an imports rule does not read. They are refused by name, never ignored. among belongs
// to a cycles rule.
var Later = []string{"among"}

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

	// A boundary rule has a unit and its public entries instead of from, forbid and allow.
	boundary   bool
	unit       pattern   // literal names and captures, one segment per directory of the unit
	public     []pattern // relative to the unit
	publicText []string  // as written, for the finding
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
	Match   yaml.Node `yaml:"match"`
	Public  yaml.Node `yaml:"public"`
	Among   yaml.Node `yaml:"among"`
	Ignores yaml.Node `yaml:"ignores"`
	Skip    yaml.Node `yaml:"skip"`
}

// Parse reads the imports keys of a rule document. The shared keys (id, severity, message, note, url) are the caller's.
func Parse(raw []byte) (*Rule, *Error) {
	var doc document
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, &Error{"is not a valid imports rule", "keep one YAML mapping with the keys " + strings.Join(Keys, ", ")}
	}
	r := &Rule{}
	var bad *Error
	if doc.Match.Kind != 0 || doc.Public.Kind != 0 {
		r.boundary = true
		bad = r.parseBoundary(doc)
	} else {
		bad = r.parseEdges(doc)
	}
	if bad != nil {
		return nil, bad
	}
	if r.ignores, r.skip, bad = parseScope(doc); bad != nil {
		return nil, bad
	}
	return r, nil
}

// parseScope reads the ignores and skip keys, which edge rules, boundary rules and cycles rules share.
func parseScope(doc document) (ignores [][]string, skip map[string]bool, bad *Error) {
	list, bad := entries("ignores", doc.Ignores)
	if bad != nil {
		return nil, nil, bad
	}
	for _, g := range list {
		if strings.ContainsAny(g, "{}") {
			return nil, nil, &Error{fmt.Sprintf("has an ignores entry %q with a { or }, but ignores take plain path globs", g), "write ignores as path globs without captures, such as tests/** or app/legacy"}
		}
		segs, ok := pathglob.Parse(g)
		if !ok {
			return nil, nil, &Error{fmt.Sprintf("has an ignores entry %q that is not a valid glob", g), "write path globs relative to the repository root, such as tests/** or app/legacy"}
		}
		ignores = append(ignores, segs)
	}
	list, bad = entries("skip", doc.Skip)
	if bad != nil {
		return nil, nil, bad
	}
	skip = map[string]bool{}
	for _, v := range list {
		if !slices.Contains([]string{SkipTypeChecking, SkipFunctionLocal, SkipConditional}, v) {
			return nil, nil, &Error{fmt.Sprintf("has a skip value %q that is not %s, %s or %s", v, SkipTypeChecking, SkipFunctionLocal, SkipConditional), "list the import kinds that are not edges, such as skip: [type_checking, function_local]"}
		}
		skip[v] = true
	}
	return ignores, skip, nil
}

// parseEdges reads the from, forbid and allow of an edge rule.
func (r *Rule) parseEdges(doc document) *Error {
	text, ok := scalar(doc.From)
	switch {
	case doc.From.Kind == 0:
		return &Error{"has neither from nor match, so it names no importing files", "set from to a path glob of the importing files, such as app/{module}/service.py, or match to a unit directory with public for its public API"}
	case !ok || strings.TrimSpace(text) == "":
		return &Error{"has a from that is not one path glob", "write from as one repository-root path glob, such as app/{module}/service.py or app/core/**"}
	}
	var bad *Error
	if r.from, bad = parsePattern("from", text, nil); bad != nil {
		return bad
	}
	bound := map[string]bool{}
	for _, s := range r.from.segs {
		if s.capture != "" {
			if bound[s.capture] {
				return &Error{fmt.Sprintf("has a from %q that captures %s twice", text, s.capture), "capture each name once in from, so a target can refer to it unambiguously"}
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
			return bad
		}
		for _, e := range entries {
			p, bad := parsePattern(list.name+" entry", e, bound)
			if bad != nil {
				return bad
			}
			*list.dst = append(*list.dst, p)
		}
	}
	if len(r.forbid) == 0 && len(r.allow) == 0 {
		return &Error{"has neither forbid nor allow, so it judges nothing", "list the targets the importer must not import under forbid, or the only targets it may import under allow"}
	}
	return nil
}

// parseBoundary reads the match and public of a boundary rule.
func (r *Rule) parseBoundary(doc document) *Error {
	if doc.Match.Kind == 0 {
		return &Error{"has public but no match, so there is no unit for it to describe", "set match to the unit directory, such as app/{module}/, or remove public"}
	}
	var mixed []string
	for _, k := range []struct {
		name string
		node yaml.Node
	}{{"from", doc.From}, {"forbid", doc.Forbid}, {"allow", doc.Allow}} {
		if k.node.Kind != 0 {
			mixed = append(mixed, k.name)
		}
	}
	if len(mixed) > 0 {
		return &Error{"has match together with " + joinWords(mixed) + ", which is two forms of one rule", "use match with public to name a module's public API, or from with forbid or allow to name the layers, in separate rules"}
	}
	if doc.Public.Kind == 0 {
		return &Error{"has a match but no public, so it judges nothing", "list the entries, relative to the unit, that code outside it may import under public, such as public: [__init__.py, service.py]"}
	}
	text, ok := scalar(doc.Match)
	if !ok || strings.TrimSpace(text) == "" {
		return &Error{"has a match that is not one directory path", "set match to a repository-root directory path such as app/{module}/"}
	}
	var bad *Error
	if r.unit, bad = parseUnit("match", text); bad != nil {
		return bad
	}
	list, bad := entries("public", doc.Public)
	if bad != nil {
		return bad
	}
	for _, e := range list {
		if strings.ContainsAny(e, "{}") {
			return &Error{fmt.Sprintf("has a public entry %q with a { or }, but public takes plain globs relative to the unit", e), "write public entries without captures, such as __init__.py, service.py or api/"}
		}
		p, bad := parsePattern("public entry", e, map[string]bool{})
		if bad != nil {
			return bad
		}
		r.public = append(r.public, p)
		r.publicText = append(r.publicText, e)
	}
	return nil
}

// joinWords joins names as "a", "a and b" or "a, b and c".
func joinWords(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// parseUnit reads the directory a boundary rule (key match) or a cycles rule (key among) names: literal names and
// whole-segment {name} captures, as in a structure rule.
func parseUnit(key, text string) (pattern, *Error) {
	refuse := func(why string) (pattern, *Error) {
		return pattern{}, &Error{fmt.Sprintf("has a%s %s %q %s", map[bool]string{true: "n", false: ""}[key == "among"], key, text, why),
			"set " + key + " to a repository-root directory path of literal names and {name} captures, such as app/{module}/; use ignores for globs"}
	}
	if strings.HasPrefix(text, "/") {
		return refuse("that starts with /, but it is already relative to the repository root")
	}
	var p pattern
	seen := map[string]bool{}
	for _, s := range strings.Split(strings.TrimSuffix(text, "/"), "/") {
		switch {
		case s == "" || s == "." || s == "..":
			return refuse("that has an empty, . or .. segment")
		case strings.ContainsAny(s, "*?[]\\"):
			return refuse("that has a glob character in a segment")
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") && identRe.MatchString(s[1:len(s)-1]):
			name := s[1 : len(s)-1]
			if seen[name] {
				return refuse("that captures " + name + " twice")
			}
			seen[name] = true
			p.segs = append(p.segs, segment{capture: name})
		case strings.ContainsAny(s, "{}"):
			return refuse("with a { or } that is not a whole-segment {name} capture")
		default:
			p.segs = append(p.segs, segment{glob: s})
		}
	}
	return p, nil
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
	case "public":
		return "[__init__.py, service.py]"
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

// Judges reports whether the rule judges the imports of the file: no ignores entry spares it, and for an edge rule
// it matches from. A boundary rule considers importers both inside and outside its units.
// file is a slash-separated path relative to the repository root.
func (r *Rule) Judges(file string) bool {
	if r.boundary {
		return !r.ignored(file)
	}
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
	var binds map[string]string
	if !r.boundary {
		var ok bool
		if binds, ok = r.from.match(st.File, map[string]string{}, true); !ok {
			return nil
		}
	}
	if r.ignored(st.File) || r.Skips(st) {
		return nil
	}
	var out []string
	for _, t := range targets {
		if t == st.File || r.ignored(t) {
			continue
		}
		if r.boundary && r.crosses(st.File, t) || !r.boundary && (r.forbids(t, binds) || len(r.allow) > 0 && !r.allows(t, binds)) {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// unitOf is the unit instance the file belongs to, as its directory without a trailing slash, and the path of the file
// within it. A file outside every matching unit directory belongs to none.
func (r *Rule) unitOf(file string) (unit, rel string, ok bool) {
	segs := strings.Split(file, "/")
	n := len(r.unit.segs)
	if len(segs) <= n {
		return "", "", false
	}
	if _, ok := matchSegments(r.unit.segs, segs[:n], map[string]string{}, true); !ok {
		return "", "", false
	}
	return strings.Join(segs[:n], "/"), strings.Join(segs[n:], "/"), true
}

// crosses reports whether the edge from the importer into the target breaks the boundary: the target is in a unit
// instance that does not hold the importer, and is not one of the public entries of the unit.
func (r *Rule) crosses(importer, target string) bool {
	unit, rel, ok := r.unitOf(target)
	if !ok {
		return false
	}
	if strings.HasPrefix(importer, unit+"/") {
		return false
	}
	return !slices.ContainsFunc(r.public, func(p pattern) bool { _, ok := p.match(rel, nil, false); return ok })
}

// Reason says why the targets that Violations returned break the rule, such as "outside the public API of
// app/payments/ (__init__.py, service.py)", or is empty for an edge rule, whose message alone says why.
func (r *Rule) Reason(targets []string) string {
	if !r.boundary {
		return ""
	}
	var units []string
	for _, t := range targets {
		if unit, _, ok := r.unitOf(t); ok {
			units = append(units, unit+"/")
		}
	}
	sort.Strings(units)
	return "outside the public API of " + joinWords(slices.Compact(units)) + " (" + strings.Join(r.publicText, ", ") + ")"
}

func (r *Rule) forbids(target string, binds map[string]string) bool {
	return slices.ContainsFunc(r.forbid, func(p pattern) bool { _, ok := p.match(target, binds, false); return ok })
}

func (r *Rule) allows(target string, binds map[string]string) bool {
	return slices.ContainsFunc(r.allow, func(p pattern) bool { _, ok := p.match(target, binds, false); return ok })
}
