package rules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/vicolby/june/internal/imports"
)

// importsEntry is an imports rule or a cycles rule and what a finding of it says. Exactly one of rule and cycles is set.
type importsEntry struct {
	rule     *imports.Rule
	cycles   *imports.CycleRule
	message  string
	fails    bool
	examples importsExamples
}

// importsRule is a verified imports rule with the words of its findings.
type importsRule struct {
	id, message string
	fails       bool
	meta        ruleMeta
	rule        *imports.Rule
}

// cyclesRule is a verified cycles rule with the words of its findings.
type cyclesRule struct {
	id, message string
	fails       bool
	meta        ruleMeta
	rule        *imports.CycleRule
}

// importsExamples are the virtual repositories of an imports rule.
type importsExamples struct {
	ID      string
	Valid   []importsExample
	Invalid []importsExample
}

// importsExample is a repository in which every file is new and every line is touched.
type importsExample struct {
	files   map[string]string
	reports []Position // only for an invalid example; empty means any finding is enough
}

// names are the files of the example, sorted.
func (e importsExample) names() []string {
	names := make([]string, 0, len(e.files))
	for name := range e.files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// HasImports reports whether the set holds imports or cycles rules, which Scan does not run and Imports does.
func (rs *RuleSet) HasImports() bool { return len(rs.imports) > 0 || len(rs.cycles) > 0 }

// Position is a line of a file, the first line of an import statement.
type Position struct {
	File string
	Line int
}

func (p Position) String() string { return p.File + ":" + strconv.Itoa(p.Line) }

// comparePositions orders positions by file, then line.
func comparePositions(a, b Position) int {
	if c := strings.Compare(a.File, b.File); c != 0 {
		return c
	}
	return a.Line - b.Line
}

// CompareMatches is the order of matches: by file, line, column and rule.
func CompareMatches(a, b Match) int {
	if c := comparePositions(Position{a.File, a.Line}, Position{b.File, b.Line}); c != 0 {
		return c
	}
	if a.Col != b.Col {
		return a.Col - b.Col
	}
	return strings.Compare(a.Rule, b.Rule)
}

// Missed is an import statement that resolved to no file, though the file it names would exist under another directory
// above the importer: a source root is probably missing from the configuration.
type Missed struct {
	Position
	// Dirs are those directories, sorted, "." for the repository root.
	Dirs []string
}

// ImportsRequest asks for the imports rules to judge files.
type ImportsRequest struct {
	// Root is the directory the files are read from. At is where it sits under the repository root, slash-separated
	// with a trailing slash, "" when it is the root. Files are slash-separated paths relative to Root.
	Root, At string
	Files    []string
	InScope  func(file string) bool
	// Tree is the repository-root path of every file that exists after the change; it is what imports resolve against.
	Tree []string
	// Roots are the repository-root directories absolute imports resolve against; none means the repository root.
	Roots []string
	// Paths is set only when the change added, renamed or deleted a .py path. Imports then also finds the edges that
	// path change created, whatever line they sit on.
	Paths *PathChange
	// Touched reports whether the change touched a line of one of Files, which is relative to Root like they are.
	// Without Touched no line is touched.
	Touched func(file string, line int) bool
	// Legacy asks for the cycles that the change did not touch, through the statements of Files, which needs the whole repository read.
	Legacy bool
	// Rest lists the .py files of the repository after the change that Files do not name, relative to Root, with the files
	// among them that could not be staged. A cycles rule calls it only when it needs the whole import graph and Paths is not set,
	// since Paths.Others is the same list. Without Rest the graph holds Files alone.
	Rest func() ([]string, []Skipped, error)
}

// PathChange is what Imports needs to find the edges a change created by adding, renaming or deleting .py paths.
type PathChange struct {
	// Before is the repository-root path of every file that existed before the change.
	Before []string
	// Others are files, relative to Root like Files, whose lines the change did not touch. Their statements are read
	// to find created edges. Matches retain existing violations for opt-out cardinality; the caller omits their legacy listings.
	Others  []string
	Skipped []Skipped
}

// ImportsScan is what the imports rules found in the files of a request.
type ImportsScan struct {
	Expanded []string
	Skipped  []Skipped
	Coverage []Position
	// Matches are the findings, one per statement and rule, in the order Scan reports matches. File is relative to Root.
	Matches []Match
	// Judged lists the first line of every import statement of the files that at least one rule judged.
	// Entries retain statement multiplicity when several statements share a line.
	Judged []Position
	// Rescan lists the files beyond the changed ones whose opt-out comments the caller must read: the other files that an imports rule
	// judges, and those with a cycles finding the change created.
	Rescan []string
	// ParseErrors are the syntax errors in the files a cycles rule read beyond the changed ones and Rescan, which the caller scans anyway.
	ParseErrors []ParseError
	// Graph counts the files read as text for the import graph of the cycles rules, 0 when the change left the graph unread.
	Graph int
	// Created lists the first line of every statement that at least one rule judged and that has an edge the change
	// created by a path: it resolves to a file it did not resolve to before, or its importer is a new path. It may sit on an untouched line,
	// and in a file of Paths.Others.
	Created []Position
	// Missed lists the statements that resolved to no file but would resolve under another directory.
	Missed []Missed
	// EmptyRoots are the configured roots that hold no file of the repository.
	EmptyRoots []string
}

// Imports judges the import statements of the files with every imports rule. It reads only the files a rule judges and
// every statement of them, so the caller can tell the lines a change touched from the lines it did not. A file that cannot
// be read as text is left out and returned in Skipped. A changed file that cannot be read at all is a ReadError.
//
// With req.Paths it also reads the files of Others and resolves every statement against the tree before the change. An
// edge is (importer path, statement, target): one that the tree before did not have, because its importer is a new path
// or because a path that came or went retargeted the statement, is created by the change. A match with a created edge has
// Created set, and the caller fails it on its own line, touched or not.
func (rs *RuleSet) Imports(ctx context.Context, req ImportsRequest) (ImportsScan, error) {
	python := func(f string) bool { return filepath.Ext(f) == pythonExtension }
	inScope := func(f string) bool { return req.InScope == nil || req.InScope(f) }
	edgeJudged := func(f string) bool {
		return inScope(f) && python(f) && slices.ContainsFunc(rs.imports, func(r importsRule) bool { return r.rule.Judges(pathpkg.Join(req.At, f)) })
	}
	graphJudged := func(f string) bool {
		return python(f) && slices.ContainsFunc(rs.cycles, func(r cyclesRule) bool { return !r.rule.Ignored(pathpkg.Join(req.At, f)) })
	}
	judgedFile := func(f string) bool { return edgeJudged(f) || graphJudged(f) }
	var files, others []string
	for _, f := range req.Files {
		if judgedFile(f) {
			files = append(files, f)
		}
	}
	var out ImportsScan
	if req.Paths != nil {
		for _, f := range req.Paths.Others {
			if judgedFile(f) {
				others = append(others, f)
			}
		}
		for _, s := range req.Paths.Skipped {
			if judgedFile(s.File) {
				out.Skipped = append(out.Skipped, s)
			}
		}
	}
	if len(files)+len(others) == 0 {
		return out, nil
	}
	wantParse := len(rs.cycles) > 0
	first, err := rs.extract(ctx, req.Root, req.At, slices.Concat(files, others), others, wantParse)
	if err != nil {
		return ImportsScan{}, err
	}
	statements, parseErrors := first.statements, first.parseErrors
	out.Skipped = append(out.Skipped, first.skipped...)
	resolver := imports.NewResolver(req.Tree, req.Roots)

	// A cycles rule needs the whole repository when the change touched a path, or an import statement that points at a file
	// of the repository, or when the cycles through the changed files are asked for. A path change has read it already.
	graph := len(rs.cycles) > 0 && (req.Paths != nil || rs.opensGraph(req, files, statements, resolver))
	if graph && req.Paths == nil && req.Rest != nil {
		rest, restSkipped, err := req.Rest()
		if err != nil {
			return ImportsScan{}, err
		}
		changedFile := make(map[string]bool, len(files))
		for _, f := range files {
			changedFile[f] = true
		}
		for _, f := range rest {
			if graphJudged(f) && !changedFile[f] {
				others = append(others, f)
			}
		}
		for _, s := range restSkipped {
			if graphJudged(s.File) {
				out.Skipped = append(out.Skipped, s)
			}
		}
		more, err := rs.extract(ctx, req.Root, req.At, others, others, wantParse)
		if err != nil {
			return ImportsScan{}, err
		}
		maps.Copy(statements, more.statements)
		out.Skipped = append(out.Skipped, more.skipped...)
		parseErrors = append(parseErrors, more.parseErrors...)
	}
	all := slices.Concat(files, others)
	changed := make(map[string]bool, len(files))
	for _, f := range files {
		changed[f] = true
	}
	leftOut := map[string]bool{}
	for _, s := range out.Skipped {
		leftOut[s.File] = true
	}
	if req.Paths != nil || graph {
		out.Expanded = slices.DeleteFunc(slices.Clone(all), func(f string) bool { return leftOut[f] })
	}
	for _, f := range others {
		if edgeJudged(f) && !leftOut[f] {
			out.Rescan = append(out.Rescan, f)
		}
	}
	var before *imports.Resolver
	existed := map[string]bool{}
	if req.Paths != nil {
		before = imports.NewResolver(req.Paths.Before, req.Roots)
		for _, f := range req.Paths.Before {
			existed[f] = true
		}
	}
	// A statement of the graph, with the edges the change created, for the cycles rules to judge once the graph is whole.
	type seen struct {
		file             string // relative to Root
		st               imports.Statement
		targets, created []string
		changed          bool
	}
	var graphed []seen
	var links []imports.Link
	for _, f := range all {
		for _, st := range statements[f] {
			targets := resolver.Resolve(st)
			if graph {
				links = append(links, imports.Link{Statement: st, Targets: targets})
			}
			var created []string
			judged := false
			if inScope(f) {
				if before != nil {
					created = createdEdges(st, targets, before, existed)
				}
				for _, r := range rs.imports {
					if !r.rule.Judges(st.File) || r.rule.Skips(st) {
						continue
					}
					judged = true
					bad := r.rule.Violations(st, targets)
					if len(bad) == 0 {
						continue
					}
					isCreated := len(r.rule.Violations(st, created)) > 0
					meta := rs.meta[r.id]
					out.Matches = append(out.Matches, Match{
						File: f, Line: st.Line, Col: st.Col, Rule: r.id, Fails: r.fails, Created: isCreated,
						Msg: importsText(r.rule, bad) + ". " + r.message, Authored: r.message + "\x00" + strings.Join(bad, "\n"),
						Note: meta.note, URL: meta.url,
					})
				}
				if graph {
					graphed = append(graphed, seen{f, st, targets, created, changed[f]})
				}
			}
			judged = judged || slices.ContainsFunc(rs.cycles, func(r cyclesRule) bool { return !r.rule.Ignored(st.File) && !r.rule.Skips(st) })
			if !judged {
				continue
			}
			at := Position{File: f, Line: st.Line}
			out.Coverage = append(out.Coverage, at)
			if inScope(f) {
				if len(created) > 0 {
					out.Created = append(out.Created, at)
				}
				out.Judged = append(out.Judged, at)
			}
			if len(targets) == 0 {
				if dirs := resolver.Elsewhere(st); len(dirs) > 0 {
					out.Missed = append(out.Missed, Missed{Position: at, Dirs: dirs})
				}
			}
		}
	}
	if graph {
		for _, f := range out.Expanded {
			if graphJudged(f) {
				out.Graph++
			}
		}
		rescan := map[string]bool{}
		for _, f := range out.Rescan {
			rescan[f] = true
		}
		for _, r := range rs.cycles {
			g := r.rule.Graph(links)
			meta := rs.meta[r.id]
			reportable := func(s seen, created bool) bool {
				return created || s.changed && (req.Legacy || req.Touched != nil && req.Touched(s.file, s.st.Line))
			}
			sites := map[Position]bool{}
			for _, s := range graphed {
				if !reportable(s, len(s.created) > 0) {
					continue
				}
				if reportable(s, g.HasCycle(s.st, s.created)) && g.HasCycle(s.st, s.targets) {
					sites[Position{File: s.file, Line: s.st.Line}] = true
				}
			}
			for _, s := range graphed {
				if !sites[Position{File: s.file, Line: s.st.Line}] || !g.HasCycle(s.st, s.targets) {
					continue
				}
				isCreated := g.HasCycle(s.st, s.created)
				m := Match{
					File: s.file, Line: s.st.Line, Col: s.st.Col, Rule: r.id, Fails: r.fails, Created: isCreated,
					Note: meta.note, URL: meta.url,
				}
				if reportable(s, isCreated) {
					m.cycle = &cycleMatch{graph: g, statement: s.st, targets: s.targets, message: r.message}
				}
				out.Matches = append(out.Matches, m)
				if isCreated && !s.changed && !rescan[s.file] {
					rescan[s.file] = true
					out.Rescan = append(out.Rescan, s.file)
				}
			}
		}
		for _, pe := range parseErrors {
			if !changed[pe.File] && !rescan[pe.File] {
				out.ParseErrors = append(out.ParseErrors, pe)
			}
		}
	}
	if len(out.Coverage) > 0 {
		out.EmptyRoots = resolver.EmptyRoots()
	}
	slices.SortStableFunc(out.Matches, CompareMatches)
	return out, nil
}

type cycleMatch struct {
	graph     *imports.Graph
	statement imports.Statement
	targets   []string
	message   string
}

// Description returns the message and its authored fingerprint text. Cycle descriptions are rendered on demand so
// unreported matches retained for opt-out cardinality do not construct return paths.
func (m Match) Description() (string, string) {
	if m.cycle == nil {
		return m.Msg, m.Authored
	}
	c := m.cycle
	cycles := c.graph.Cycles(c.statement, c.targets)
	return cyclesText(cycles) + ". " + c.message, c.message + "\x00" + strings.Join(cycles, "\n")
}

// opensGraph reports whether the change makes the cycles rules read the whole repository: a statement of the changed files
// that points at a file of the repository sits on a touched line, or the legacy cycles through them are asked for.
func (rs *RuleSet) opensGraph(req ImportsRequest, files []string, statements map[string][]imports.Statement, resolver *imports.Resolver) bool {
	for _, f := range files {
		for _, st := range statements[f] {
			if !req.Legacy && (req.Touched == nil || !req.Touched(f, st.Line)) {
				continue
			}
			if slices.ContainsFunc(rs.cycles, func(r cyclesRule) bool { return !r.rule.Ignored(st.File) && !r.rule.Skips(st) }) && len(resolver.Resolve(st)) > 0 {
				return true
			}
		}
	}
	return false
}

// cyclesText says which cycles a statement lies on, such as "import cycle app/payments -> app/orders -> app/payments".
func cyclesText(cycles []string) string {
	if len(cycles) == 1 {
		return "import cycle " + cycles[0]
	}
	return "import cycles " + strings.Join(cycles, "; ")
}

// createdEdges are the targets of the statement that its importer did not reach before the change. A statement of a new
// path, a moved file or a new file, has no earlier edge. One of a path that existed is resolved again against the tree
// before, since the text of a statement on an untouched line is the same in both trees.
func createdEdges(st imports.Statement, targets []string, before *imports.Resolver, existed map[string]bool) []string {
	if !existed[st.File] {
		return targets
	}
	was := before.Resolve(st)
	return slices.DeleteFunc(slices.Clone(targets), func(t string) bool { return slices.Contains(was, t) })
}

// The extraction rules ast-grep runs once over the files. The first two find the statements. $MOD keeps the dots of a relative
// import, and $$$NAMES holds the imported names with the commas, parentheses and comments of the statement, which
// importNames drops. The others mark the statements that are not plain module-level imports, joined to them by position.
const (
	extractFromID   = "from"
	extractPlainID  = "plain"
	extractTypingID = "typing"
	extractLocalID  = "local"
	extractCondID   = "conditional"
)

var extractionRules = map[string]string{
	extractFromID:  "rule:\n  pattern: from $MOD import $$$NAMES\n",
	extractPlainID: "rule:\n  pattern: import $$$NAMES\n",
	// The block that is the body of an if or an elif whose condition is TYPE_CHECKING, on its own lines or after the colon. An
	// else branch has another parent, so it is never marked.
	extractTypingID: "rule:\n  kind: block\n  inside:\n    any:\n      - kind: if_statement\n      - kind: elif_clause\n    has:\n      field: condition\n      regex: '^(typing\\.)?TYPE_CHECKING$'\n",
	extractLocalID:  "rule:\n  any:\n    - kind: import_statement\n    - kind: import_from_statement\n  inside:\n    any:\n      - kind: function_definition\n      - kind: class_definition\n    stopBy: end\n",
	extractCondID:   "rule:\n  any:\n    - kind: import_statement\n    - kind: import_from_statement\n  inside:\n    any:\n      - kind: try_statement\n      - kind: if_statement\n    stopBy: end\n",
}

// extraction is what one pass over files found.
type extraction struct {
	// statements are the import statements by file, each file's in source order. A file that cannot be read as text has none.
	statements map[string][]imports.Statement
	skipped    []Skipped
	// parseErrors are the syntax errors of the files, only when the pass was asked for them.
	parseErrors []ParseError
}

// extract reads the import statements of files, which are relative to root and sit at+file under the repository root.
// With parse it also finds the syntax errors that limit what the statements say.
func (rs *RuleSet) extract(ctx context.Context, root, at string, files, others []string, parse bool) (extraction, error) {
	scratch, err := scratchDir()
	if err != nil {
		return extraction{}, errScanSetup
	}
	defer func() { _ = os.RemoveAll(scratch) }() // Best-effort scratch cleanup cannot change the extraction.
	if err := writeConfig(scratch); err != nil {
		return extraction{}, errScanSetup
	}
	if err := writeFile(filepath.Join(scratch, treeDir, "sgconfig.yml"), []byte("ruleDirs: [../rules]\nutilDirs: [../utils]\n")); err != nil {
		return extraction{}, errScanSetup
	}
	for id, body := range extractionRules {
		doc := "id: " + id + "\nlanguage: python\nseverity: hint\nmessage: import\n" + body
		if err := os.WriteFile(filepath.Join(scratch, "rules", id+".yml"), []byte(doc), 0o644); err != nil {
			return extraction{}, errScanSetup
		}
	}
	if parse {
		if err := os.WriteFile(filepath.Join(scratch, "rules", parseErrorID+".yml"), []byte(parseErrorRule), 0o644); err != nil {
			return extraction{}, errScanSetup
		}
	}
	byStaged := map[string]int{}
	staged := 0
	optional := map[string]bool{}
	for _, f := range others {
		optional[f] = true
	}
	var skipped []Skipped
	for i, f := range files {
		own := pathpkg.Join(at, f)
		if pathpkg.IsAbs(f) || !filepath.IsLocal(filepath.FromSlash(own)) {
			return extraction{}, errors.New("a Python file is not inside the scanned tree")
		}
		name := filepath.Join(root, filepath.FromSlash(f))
		if optional[f] {
			info, err := os.Lstat(name)
			if err != nil {
				reason, fix := "it cannot be inspected", "check its permissions and make it accessible"
				if os.IsNotExist(err) {
					reason, fix = "it is absent from the worktree", "restore the file or include its directory in the sparse checkout"
				}
				skipped = append(skipped, Skipped{File: f, Reason: reason, Fix: fix})
				continue
			}
			if !info.Mode().IsRegular() {
				skipped = append(skipped, Skipped{File: f, Reason: "it is not a regular file", Fix: "replace it with a regular Python file, or exclude it"})
				continue
			}
		}
		source, err := os.ReadFile(name)
		if err != nil {
			if optional[f] {
				skipped = append(skipped, Skipped{File: f, Reason: "it cannot be read", Fix: "check its permissions and save it as a readable file"})
				continue
			}
			return extraction{}, &ReadError{File: f}
		}
		source, reason := toUTF8(source)
		if reason != "" {
			skipped = append(skipped, Skipped{File: f, Reason: reason})
			continue
		}
		source = bytes.ReplaceAll(source, []byte(suppressionMarker), []byte("ast_grep_ignore"))
		name, err = stageSource(filepath.Join(scratch, treeDir), own, i, source)
		if err != nil {
			return extraction{}, errScanSetup
		}
		byStaged[name] = i
		staged++
	}
	out := map[string][]imports.Statement{}
	if staged == 0 {
		return extraction{statements: out, skipped: skipped}, nil
	}
	stdout, err := rs.run(ctx, scratch, treeDir, filepath.Join(scratch, treeDir, "sgconfig.yml"), "scan", "--json=stream", ".")
	if err != nil {
		return extraction{}, err
	}
	type found struct {
		imports.Statement
		start, end int
	}
	type block struct{ start, end int }
	var parseErrors []ParseError
	statements := map[int][]found{}
	typing := map[int][]block{}
	marks := map[int]map[string]map[int]bool{} // file, rule, start offset
	dec := json.NewDecoder(bytes.NewReader(stdout))
	for {
		var m struct {
			File   string `json:"file"`
			RuleID string `json:"ruleId"`
			Range  struct {
				ByteOffset struct{ Start, End int }
				Start      struct{ Line, Column int }
				End        struct{ Line, Column int }
			} `json:"range"`
			MetaVariables struct {
				Single map[string]struct{ Text string }
				Multi  map[string][]struct{ Text string }
			} `json:"metaVariables"`
		}
		if err := dec.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return extraction{}, errors.New("ast-grep scan returned unreadable output")
		}
		i, ok := byStaged[strings.TrimPrefix(filepath.ToSlash(m.File), "./")]
		if !ok {
			return extraction{}, errors.New("ast-grep scan returned unreadable output")
		}
		start, end := m.Range.ByteOffset.Start, m.Range.ByteOffset.End
		switch m.RuleID {
		case parseErrorID:
			to := m.Range.End.Line + 1
			if m.Range.End.Column == 0 && m.Range.End.Line > m.Range.Start.Line {
				to = m.Range.End.Line // the node ends at the start of the next line
			}
			parseErrors = append(parseErrors, ParseError{File: files[i], From: m.Range.Start.Line + 1, To: to})
		case extractFromID, extractPlainID:
			st := imports.Statement{File: pathpkg.Join(at, files[i]), Line: m.Range.Start.Line + 1, Col: m.Range.Start.Column + 1, From: m.RuleID == extractFromID}
			var texts []string
			for _, n := range m.MetaVariables.Multi["NAMES"] {
				texts = append(texts, n.Text)
			}
			st.Names = importNames(texts)
			if st.From {
				st.Module = strings.Join(strings.Fields(m.MetaVariables.Single["MOD"].Text), "")
			}
			statements[i] = append(statements[i], found{st, start, end})
		case extractTypingID:
			typing[i] = append(typing[i], block{start, end})
		case extractLocalID, extractCondID:
			if marks[i] == nil {
				marks[i] = map[string]map[int]bool{}
			}
			if marks[i][m.RuleID] == nil {
				marks[i][m.RuleID] = map[int]bool{}
			}
			marks[i][m.RuleID][start] = true
		}
	}
	for i, list := range statements {
		sort.Slice(list, func(a, b int) bool { return list[a].start < list[b].start })
		for _, s := range list {
			s.Local = marks[i][extractLocalID][s.start]
			s.Conditional = marks[i][extractCondID][s.start]
			s.TypeChecking = slices.ContainsFunc(typing[i], func(b block) bool { return b.start <= s.start && s.end <= b.end })
			out[files[i]] = append(out[files[i]], s.Statement)
		}
	}
	return extraction{statements: out, skipped: skipped, parseErrors: parseErrors}, nil
}

// importNames keeps the imported names of the pieces ast-grep captured: it drops the commas, parentheses, line
// continuations and comments of the statement, and the "as" alias of a name.
func importNames(texts []string) []string {
	var names []string
	for _, t := range texts {
		fields := strings.Fields(t)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if name := fields[0]; name == "*" || isDotted(name) {
			names = append(names, name)
		}
	}
	return names
}

// isDotted reports whether s is an identifier or several joined by dots.
func isDotted(s string) bool {
	for _, part := range strings.Split(s, ".") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return false
			}
		}
	}
	return true
}

// readImportsExamples reads the sidecar of an imports rule, whose examples are virtual repositories.
func readImportsExamples(at Place, id string, raw []byte, ix *importsEntry) *Fault {
	fault := func(cause, fix string) *Fault { return &Fault{At: &at, Rule: id, Cause: cause, Fix: fix} }
	var doc struct {
		ID      string    `yaml:"id"`
		Valid   yaml.Node `yaml:"valid"`
		Invalid yaml.Node `yaml:"invalid"`
	}
	if err := decodeDocument(raw, &doc); err != nil {
		return fault("the examples must be one valid YAML document whose valid and invalid entries are lists of files maps", "write each example as a files map from path to source, such as - files: {app/orders/service.py: \"from .routes import router\"}")
	}
	if doc.ID != id {
		return fault("the examples id does not match the rule id", "set the examples id to "+id)
	}
	for _, list := range []struct {
		name string
		node yaml.Node
		dst  *[]importsExample
	}{{"valid", doc.Valid, &ix.examples.Valid}, {"invalid", doc.Invalid, &ix.examples.Invalid}} {
		if list.node.Kind != yaml.SequenceNode {
			continue
		}
		for i, n := range list.node.Content {
			ex, bad := readImportsExample(id, list.name, i+1, n)
			if bad != nil {
				return fault(bad.Cause, bad.Fix)
			}
			*list.dst = append(*list.dst, ex)
		}
	}
	if len(ix.examples.Valid) == 0 || len(ix.examples.Invalid) == 0 {
		return fault(fmt.Sprintf("rule %s needs both valid and invalid examples", id), "add at least one of each")
	}
	return nil
}

var reportRe = regexp.MustCompile(`^(.+):([1-9][0-9]*)$`)

func readImportsExample(id, list string, n int, node *yaml.Node) (importsExample, *imports.Error) {
	where := fmt.Sprintf("rule %s %s example #%d", id, list, n)
	noFiles := &imports.Error{Cause: where + " has no files map", Fix: "write each example as a files map from path to source, such as - files: {app/orders/service.py: \"from .routes import router\"}"}
	ex := importsExample{files: map[string]string{}}
	if node.Kind != yaml.MappingNode {
		return ex, noFiles
	}
	var filesNode *yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		switch {
		case key == "files":
			filesNode = value
		case key == "reports" && list == "invalid":
			if value.Kind != yaml.SequenceNode {
				return ex, &imports.Error{Cause: where + " has a reports that is not a list of path:line", Fix: "write reports as a list such as [app/orders/service.py:1]"}
			}
			for _, r := range value.Content {
				m := reportRe.FindStringSubmatch(r.Value)
				line, bad := 0, r.Kind != yaml.ScalarNode || m == nil
				if !bad {
					var err error
					line, err = strconv.Atoi(m[2])
					bad = err != nil
				}
				if bad {
					return ex, &imports.Error{Cause: fmt.Sprintf("%s has a reports entry %q that is not path:line", where, r.Value), Fix: "write each reports entry as a file path and a line number from 1, such as app/orders/service.py:1"}
				}
				ex.reports = append(ex.reports, Position{File: m[1], Line: line})
			}
		case key == "reports":
			return ex, &imports.Error{Cause: fmt.Sprintf("%s has the key %q, which only an invalid example reads", where, key), Fix: "remove it, or move the example to invalid"}
		default:
			return ex, &imports.Error{Cause: fmt.Sprintf("%s has the key %q, which june does not read", where, key), Fix: "an example has a files map" + map[bool]string{true: " and an optional reports list", false: ""}[list == "invalid"]}
		}
	}
	if filesNode == nil || filesNode.Kind != yaml.MappingNode || len(filesNode.Content) == 0 {
		return ex, noFiles
	}
	for i := 0; i+1 < len(filesNode.Content); i += 2 {
		name, value := filesNode.Content[i], filesNode.Content[i+1]
		if name.Kind != yaml.ScalarNode || name.Value == "" || name.Value != pathpkg.Clean(name.Value) || !filepath.IsLocal(filepath.FromSlash(name.Value)) || !strings.HasSuffix(name.Value, pythonExtension) {
			return ex, &imports.Error{Cause: fmt.Sprintf("%s has the path %q, which is not a clean .py path relative to the repository root", where, name.Value), Fix: "write file paths such as app/orders/service.py, without a leading or trailing / and without . or .. segments"}
		}
		if _, dup := ex.files[name.Value]; dup {
			return ex, &imports.Error{Cause: fmt.Sprintf("%s lists the path %q twice", where, name.Value), Fix: "list each file once"}
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
			return ex, &imports.Error{Cause: fmt.Sprintf("%s has a source for %q that is not a string", where, name.Value), Fix: "write the source as a YAML string, such as \"from .routes import router\", or \"\" for an empty file"}
		}
		ex.files[name.Value] = value.Value
	}
	return ex, nil
}

// verifyImports checks the examples of an imports rule against what runExamples found in them, one fault per
// misbehaving example. found holds the findings of each example, valid ones first; runErr is why none could be run.
func verifyImports(e entry, found [][]exampleFinding, runErr error) []Fault {
	path := filepath.Join(testsDir, e.id+"-test.yml")
	var faults []Fault
	fail := func(list string, index int, ex importsExample, problem string) {
		faults = append(faults, Fault{
			At: &Place{Dir: e.place.Dir, Path: path}, Rule: e.id,
			Cause:        fmt.Sprintf("rule %s %s example #%d (%s) %s", e.id, list, index, strings.Join(ex.names(), ", "), problem),
			Fix:          fmt.Sprintf(exampleFixHint, path),
			ExampleList:  list,
			ExampleIndex: index,
		})
	}
	n := 0
	for _, list := range []struct {
		name     string
		examples []importsExample
	}{{"valid", e.ix.examples.Valid}, {"invalid", e.ix.examples.Invalid}} {
		for i, ex := range list.examples {
			if runErr != nil {
				fail(list.name, i+1, ex, "cannot be run ("+oneLine(runErr.Error())+")")
				continue
			}
			found := found[n]
			n++
			switch {
			case list.name == "valid" && len(found) > 0:
				fail("valid", i+1, ex, "is reported by the rule ("+found[0].detail()+")")
			case list.name == "invalid" && len(found) == 0:
				fail("invalid", i+1, ex, "is not reported by the rule")
			case list.name == "invalid" && len(ex.reports) > 0:
				got := make([]Position, 0, len(found))
				for _, f := range found {
					got = append(got, f.Position)
				}
				slices.SortFunc(got, comparePositions)
				got = slices.Compact(got)
				want := slices.Clone(ex.reports)
				slices.SortFunc(want, comparePositions)
				want = slices.Compact(want)
				if !slices.Equal(got, want) {
					fail("invalid", i+1, ex, fmt.Sprintf("is reported at %s, but its reports names %s", joinPositions(got), joinPositions(want)))
				}
			}
		}
	}
	return faults
}

// importsText says what a statement imports that the rule forbids: the targets, and for a boundary rule why they are out.
func importsText(r *imports.Rule, targets []string) string {
	text := "imports " + strings.Join(targets, ", ")
	if why := r.Reason(targets); why != "" {
		text += ", " + why
	}
	return text
}

// exampleFinding is a statement of an example that the rule reports.
type exampleFinding struct {
	Position
	text string // what the statement imports, as importsText says
}

func (f exampleFinding) detail() string {
	return f.String() + " " + f.text
}

func joinPositions(ps []Position) string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return strings.Join(out, ", ")
}

// runExamples stages every example of the imports rules among entries in one tree, each in a directory of its own, and
// reads them all with one extraction. Each example is then resolved on its own, with its root as the only root, and judged
// with its rule alone, in source order by file. found[i] holds the findings of each example of entries[i], valid ones first.
func (rs *RuleSet) runExamples(ctx context.Context, entries []entry) ([][][]exampleFinding, error) {
	root, err := os.MkdirTemp("", "june-example-")
	if err != nil {
		return nil, errors.New("the temporary directory cannot be written")
	}
	defer func() { _ = os.RemoveAll(root) }() // Best-effort scratch cleanup cannot change verification.
	examples := func(e entry) []importsExample { return slices.Concat(e.ix.examples.Valid, e.ix.examples.Invalid) }
	var files []string
	n := 0
	for _, e := range entries {
		if e.ix == nil {
			continue
		}
		for _, ex := range examples(e) {
			prefix := strconv.Itoa(n) + "/"
			n++
			for _, name := range ex.names() {
				if err := writeFile(filepath.Join(root, filepath.FromSlash(prefix+name)), []byte(ex.files[name])); err != nil {
					return nil, errors.New("the temporary directory cannot be written")
				}
				files = append(files, prefix+name)
			}
		}
	}
	found := make([][][]exampleFinding, len(entries))
	if n == 0 {
		return found, nil
	}
	extracted, err := rs.extract(ctx, root, "", files, nil, false)
	if err != nil {
		return nil, err
	}
	statements := extracted.statements
	n = 0
	for i, e := range entries {
		if e.ix == nil {
			continue
		}
		for _, ex := range examples(e) {
			prefix := strconv.Itoa(n) + "/"
			n++
			names := ex.names()
			resolver := imports.NewResolver(names, nil)
			var out []exampleFinding
			var links []imports.Link
			for _, name := range names {
				for _, st := range statements[prefix+name] {
					st.File = name
					targets := resolver.Resolve(st)
					links = append(links, imports.Link{Statement: st, Targets: targets})
					if e.ix.cycles != nil {
						continue
					}
					if bad := e.ix.rule.Violations(st, targets); len(bad) > 0 {
						out = append(out, exampleFinding{Position: Position{File: name, Line: st.Line}, text: importsText(e.ix.rule, bad)})
					}
				}
			}
			if e.ix.cycles != nil {
				// Every file of an example is new and every line touched, so each statement on a cycle is a finding.
				g := e.ix.cycles.Graph(links)
				for _, l := range links {
					if cycles := g.Cycles(l.Statement, l.Targets); len(cycles) > 0 {
						out = append(out, exampleFinding{Position: Position{File: l.Statement.File, Line: l.Statement.Line}, text: cyclesText(cycles)})
					}
				}
			}
			found[i] = append(found[i], out)
		}
	}
	return found, nil
}
