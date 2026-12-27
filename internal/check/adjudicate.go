package check

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/vicolby/june/internal/diag"
	"github.com/vicolby/june/internal/rules"
)

// judgment is everything adjudicate needs to decide one change, already gathered: it holds no git, ast-grep or rendering.
type judgment struct {
	scanned rules.Scanned
	touched touchedSet
	// files are the changed Python files that were scanned, after exclusion and narrowing.
	files []string
	// structure is what the structure rules found; its diagnostics lead the report.
	structure structureVerdict
	// imports is what the imports rules found; its matches are already among scanned.Matches.
	imports rules.ImportsScan
	// scope is how the change was bounded, for the summary.
	scope scope
	// excluded counts the changed files the exclude list kept out.
	excluded int
	// legacy also lists matches on untouched lines, as information only.
	legacy bool
	// pullRequest is true for a GitHub pull request event, where a change that judged no line deserves a notice.
	pullRequest bool
}

// verdict is the decision on one change: the diagnostics in report order, the counts behind the summary, and the exit code.
type verdict struct {
	diags  []diag.Diagnostic
	counts counts
	exit   int
	// emptyPullRequest is a pull request that judged no line at all, which may mean the checkout is the base itself.
	emptyPullRequest bool
}

// counts is what the summary says. It carries every clause's input, so summaryFor needs nothing else.
type counts struct {
	errs, warns, optOuts int
	// legacy counts the listed matches on untouched lines.
	legacy int
	// files and lines are the coverage: the files read as text and the touched lines in them.
	files, lines int
	// scanned counts the changed Python files given to the scan, including unreadable ones.
	scanned int
	// unreadable counts the files that were skipped because they could not be read as text, or at all.
	unreadable int
	// notRegular and notPresent count changed .py paths left out because they are not regular files or are absent from a sparse checkout.
	notRegular, notPresent int
	// structureDirs counts the directories the structure rules checked.
	structureDirs int
	// importStatements counts the import statements that the imports rules judged on touched lines, and those with an edge the change created by a path.
	importStatements int
	// graphFiles counts the files read as text for the import graph of the cycles rules, 0 when the graph was not read.
	graphFiles int
	// excluded counts the files the exclude list kept out.
	excluded int
	// base and source name where the touched lines were measured from, "" and sourceNone for a supplied list.
	base   string
	source baseSource
}

// site is a rule on one line of one file, the unit an opt-out covers.
type site struct {
	file string
	line int
	rule string
}

// adjudicate decides one change according to the exit-code contract in COMPATIBILITY.md.
// It is pure: the same judgment always gives the same verdict.
func adjudicate(j judgment) verdict {
	st := j.structure
	v := verdict{
		diags: append([]diag.Diagnostic(nil), st.diags...),
		counts: counts{
			errs: st.errs, warns: st.warns, legacy: st.legacy, structureDirs: st.checked,
			scanned: len(j.files), unreadable: len(j.scanned.Skipped), excluded: j.excluded,
			notRegular: j.scope.notRegular, notPresent: j.scope.notPresent, base: j.scope.base, source: j.scope.source,
		},
	}
	if st.errs > 0 {
		v.exit = 1
	}
	unreadable := v.unreadableFiles(j.scanned.Skipped)
	optedOut, legacyOptedOut := v.optOuts(j)
	v.matches(j, optedOut, legacyOptedOut)
	v.parseNotices(j)
	v.importNotices(j)
	v.counts.graphFiles = j.imports.Graph
	v.coverage(j, unreadable)
	if j.pullRequest && v.counts.lines == 0 && v.counts.importStatements == 0 {
		v.emptyPullRequest = true
		v.counts.warns++
		v.diags = append(v.diags, diag.Diagnostic{Kind: diag.Notice, Sev: diag.Warning,
			Msg: "this pull request judged 0 changed lines. Fix: if it changes Python files, check that the checkout is the change under review (pull_request_target checks out the base branch by default)"})
	}
	return v
}

// unreadableFiles is a warning for each file that cannot be read as text, and the set of those files.
// A file left out is left out loudly: a warning naming it, and a count in the summary.
// Scan reports the slash-separated path it was given, already relative to the working directory.
func (v *verdict) unreadableFiles(skipped []rules.Skipped) map[string]bool {
	out := map[string]bool{}
	for _, s := range skipped {
		out[s.File] = true
		v.counts.warns++
		v.diags = append(v.diags, diag.Diagnostic{File: s.File, Line: 1, Col: 1, Code: codeEncoding, Sev: diag.Warning, Kind: diag.Notice,
			Msg: "file not scanned: " + s.Reason + ". Fix: " + cmp.Or(s.Fix, "add a PEP 263 coding declaration for a supported encoding, or save it as UTF-8")})
	}
	return out
}

// optOuts reports each opt-out on a touched line and decides which sites it suppresses.
// An opt-out covers a line with exactly one match of its rule. optedOut holds the sites it suppresses on touched lines;
// legacyOptedOut holds those on untouched lines, where a valid opt-out silently suppresses legacy and path-created matches.
func (v *verdict) optOuts(j judgment) (optedOut, legacyOptedOut map[site]bool) {
	found := map[site]int{} // matches per line and rule
	for _, m := range j.scanned.Matches {
		found[site{m.File, m.Line, m.Rule}]++
	}
	optedOut = map[site]bool{}
	legacyOptedOut = map[site]bool{}
	for _, o := range j.scanned.OptOuts {
		s := site{o.File, o.Line, o.Rule}
		if !j.touched.has(o.File, o.Line) {
			if o.Problem == "" && found[s] == 1 {
				legacyOptedOut[s] = true
			}
			continue
		}
		d := diag.Diagnostic{File: o.File, Line: o.Line, Col: o.Col, Code: o.Rule, Sev: diag.Warning, Kind: diag.OptOut}
		if o.Problem == "" {
			d.Authored = o.Reason
		}
		switch {
		case o.Problem != "":
			d.Code = codeOptOut
			d.Msg = "malformed opt-out suppresses nothing: " + o.Problem
		case found[s] == 1:
			optedOut[s] = true
			d.Msg = "opt-out: " + o.Reason
		case found[s] > 1:
			d.Msg = fmt.Sprintf("opt-out: %s (suppresses nothing: %d %s findings on this line, an opt-out covers exactly one. Fix: fix a violation or split the line)", o.Reason, found[s], o.Rule)
		default:
			d.Msg = "opt-out: " + o.Reason + " (suppresses nothing: no " + o.Rule + " finding on this line)"
		}
		v.diags = append(v.diags, d)
		v.counts.optOuts++
	}
	return optedOut, legacyOptedOut
}

// matches turns each rule match into a finding on a touched line or when the change created its edge by a path, a legacy
// listing on an untouched one, or nothing when an opt-out covers it.
func (v *verdict) matches(j judgment, optedOut, legacyOptedOut map[site]bool) {
	for _, m := range j.scanned.Matches {
		s := site{m.File, m.Line, m.Rule}
		untouched := !j.touched.has(m.File, m.Line)
		if untouched && !m.Created {
			if j.legacy && slices.Contains(j.files, m.File) && !legacyOptedOut[s] {
				msg, _ := m.Description()
				v.diags = append(v.diags, diag.Diagnostic{File: m.File, Line: m.Line, Col: m.Col, Code: m.Rule, Sev: diag.Warning, Kind: diag.Legacy, Msg: msg, Authored: msg})
				v.counts.legacy++
			}
			continue
		}
		// An edge the change created by a path counts on its untouched line, where only an opt-out that is already there excuses it.
		if optedOut[s] || untouched && legacyOptedOut[s] {
			continue
		}
		sev := diag.Warning
		if m.Fails {
			sev = diag.Error
			v.exit = 1
			v.counts.errs++
		} else {
			v.counts.warns++
		}
		msg, authored := m.Description()
		v.diags = append(v.diags, diag.Diagnostic{File: m.File, Line: m.Line, Col: m.Col, Code: m.Rule, Sev: sev, Kind: diag.Finding, Msg: msg, Authored: cmp.Or(authored, msg), Note: m.Note, URL: m.URL})
	}
}

// parseNotices warns once per file whose touched line sits inside a syntax error, or whose imports were checked for path-caused edges.
func (v *verdict) parseNotices(j judgment) {
	warned := map[string]bool{}
	for _, pe := range j.scanned.ParseErrors {
		line, ok := j.touched.firstIn(pe.File, pe.From, pe.To)
		msg := "a touched line is inside a syntax error, so rules may have checked less than they appear to. Fix: fix the syntax error and run june again"
		if !ok && slices.Contains(j.imports.Expanded, pe.File) {
			line, ok = pe.From, true
			msg = "file contains a syntax error, so imports may have been missed. Fix: fix the syntax error and run june again"
		}
		if !ok || warned[pe.File] {
			continue
		}
		warned[pe.File] = true
		v.counts.warns++
		v.diags = append(v.diags, diag.Diagnostic{File: pe.File, Line: line, Col: 1, Code: codeParse, Sev: diag.Warning, Kind: diag.Notice,
			Msg: msg})
	}
}

// importNotices counts judged statements on touched lines or with path-created edges and says when a root probably hides edges:
// a configured root that holds no file, and imports that would resolve under a directory that is not a root. They are warnings
// and never change the exit, since an edge june cannot see only costs a finding. Each is placed on the first statement it concerns.
func (v *verdict) importNotices(j judgment) {
	var first *rules.Position
	expanded := make(map[string]bool, len(j.imports.Expanded))
	for _, f := range j.imports.Expanded {
		expanded[f] = true
	}
	created := map[rules.Position]int{}
	for _, p := range j.imports.Created {
		created[p]++
	}
	for _, p := range j.imports.Judged {
		if created[p] > 0 || j.touched.has(p.File, p.Line) {
			if created[p] > 0 {
				created[p]--
			}
			v.counts.importStatements++
			if first == nil {
				first = &p
			}
		}
		if first == nil && expanded[p.File] {
			first = &p
		}
	}
	for _, p := range j.imports.Coverage {
		if first == nil && expanded[p.File] {
			first = &p
		}
	}
	if first == nil {
		return
	}
	notice := func(at rules.Position, msg string) {
		v.counts.warns++
		v.diags = append(v.diags, diag.Diagnostic{File: at.File, Line: at.Line, Col: 1, Code: codeImports, Sev: diag.Warning, Kind: diag.Notice, Msg: msg})
	}
	if roots := j.imports.EmptyRoots; len(roots) > 0 {
		verb, pronoun := "holds", "it"
		if len(roots) > 1 {
			verb, pronoun = "hold", "them"
		}
		notice(*first, fmt.Sprintf("roots names %s, which %s no file in the repository, so imports resolve to nothing under %s. Fix: set roots in %s to the directories your packages live under, such as roots: [src]",
			strings.Join(roots, ", "), verb, pronoun, defaultConfig))
	}
	var at *rules.Position
	dirs := map[string]bool{}
	n := 0
	for _, m := range j.imports.Missed {
		if !j.touched.has(m.File, m.Line) && !expanded[m.File] {
			continue
		}
		n++
		if at == nil {
			at = &m.Position
		}
		for _, d := range m.Dirs {
			dirs[d] = true
		}
	}
	if n == 0 {
		return
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Strings(list)
	subject, are := "1 import resolves", "is"
	if n > 1 {
		subject = fmt.Sprintf("%d imports resolve", n)
	}
	if len(list) > 1 {
		are = "are"
	}
	notice(*at, fmt.Sprintf("%s to nothing, but would under %s, which %s not in roots. Fix: list %s under roots in %s, such as roots: [%s]",
		subject, strings.Join(list, ", "), are, strings.Join(list, ", "), defaultConfig, strings.Join(list, ", ")))
}

// mergeMatches joins two lists of matches in the order Scan reports them: by file, line, column and rule.
func mergeMatches(a, b []rules.Match) []rules.Match {
	if len(b) == 0 {
		return a
	}
	all := append(slices.Clone(a), b...)
	slices.SortStableFunc(all, rules.CompareMatches)
	return all
}

// coverage counts the files that were read as text and the touched lines in them.
func (v *verdict) coverage(j judgment, unreadable map[string]bool) {
	for _, f := range j.files {
		if !unreadable[f] {
			v.counts.files++
			v.counts.lines += j.touched.lineCount(f)
		}
	}
}

// summaryFor is the closing line of a verdict: finding counts, the scope that was covered, and what was left out.
func summaryFor(c counts) string {
	sum := fmt.Sprintf("june: %s, %s, %s; checked %s, %s",
		count(c.errs, "error"), count(c.warns, "warning"), count(c.optOuts, "opt-out"),
		count(c.files, "file"), count(c.lines, "changed line"))
	if c.unreadable > 0 {
		sum += "; " + count(c.unreadable, "file") + " skipped, could not be read"
	}
	if c.notRegular > 0 {
		sum += "; " + count(c.notRegular, "changed .py path") + " skipped, not regular files (symlink or submodule)"
	}
	if c.notPresent > 0 {
		sum += "; " + count(c.notPresent, "changed .py path") + " skipped, absent from sparse checkout"
	}
	// With any file excluded the count below says why nothing may have been checked. The accounting of what else was
	// left out (narrowing, the working directory, deletions, non-regular paths) is not complete enough to claim more.
	if c.structureDirs > 0 {
		sum += "; structure: " + plural(c.structureDirs, "directory", "directories") + " checked"
	}
	if c.importStatements > 0 {
		sum += "; imports: " + count(c.importStatements, "statement") + " checked"
	}
	if c.graphFiles > 0 {
		sum += "; cycles: " + count(c.graphFiles, "file") + " in the import graph"
	}
	if c.structureDirs == 0 && c.scanned == 0 && c.excluded == 0 && c.importStatements == 0 {
		sum += "; note: no changed Python files found - june reads .py files only, not .pyi or scripts without an extension - so if some were expected, check --base and the checkout"
	}
	if c.base != "" {
		sum += "; base " + c.base + " (" + c.source.String() + ")"
	}
	if c.excluded > 0 {
		sum += "; " + count(c.excluded, "file") + " excluded"
	}
	if c.legacy > 0 {
		sum += "; " + count(c.legacy, "legacy violation") + " listed"
	}
	return sum
}

// count is n of noun, with the regular plural.
func count(n int, noun string) string { return plural(n, noun, noun+"s") }

// plural is n of the singular, or of the irregular plural when n is not one.
func plural(n int, singular, many string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, many)
}
