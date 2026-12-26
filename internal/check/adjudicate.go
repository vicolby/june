package check

import (
	"fmt"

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
	// scanned is the number of changed Python files given to the scan, excluded and unreadable ones apart.
	scanned int
	// unreadable counts the files that could not be read as text.
	unreadable int
	// notRegular and notPresent count changed .py paths left out because they are not regular files or are absent from a sparse checkout.
	notRegular, notPresent int
	// structureDirs counts the directories the structure rules checked.
	structureDirs int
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

// adjudicate decides one change. Exit is 1 if and only if an unsuppressed error-severity match is anchored on a touched line,
// or the structure rules found an error. It is pure: the same judgment always gives the same verdict.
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
	v.coverage(j, unreadable)
	if j.pullRequest && v.counts.lines == 0 {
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
			Msg: "file not scanned: " + s.Reason + ". Fix: add a PEP 263 coding declaration for a supported encoding, or save it as UTF-8"})
	}
	return out
}

// optOuts reports each opt-out on a touched line and decides which sites it suppresses.
// An opt-out covers a line with exactly one match of its rule. optedOut holds the sites it suppresses on touched lines;
// legacyOptedOut holds those on untouched lines, where a valid opt-out hides the legacy match silently.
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

// matches turns each rule match into a finding on a touched line, a legacy listing on an untouched one, or nothing when an opt-out covers it.
func (v *verdict) matches(j judgment, optedOut, legacyOptedOut map[site]bool) {
	for _, m := range j.scanned.Matches {
		s := site{m.File, m.Line, m.Rule}
		if !j.touched.has(m.File, m.Line) {
			if j.legacy && !legacyOptedOut[s] {
				v.diags = append(v.diags, diag.Diagnostic{File: m.File, Line: m.Line, Col: m.Col, Code: m.Rule, Sev: diag.Warning, Kind: diag.Legacy, Msg: m.Msg, Authored: m.Msg})
				v.counts.legacy++
			}
			continue
		}
		if optedOut[s] {
			continue
		}
		sev := diag.Warning
		if m.Severity == "error" {
			sev = diag.Error
			v.exit = 1
			v.counts.errs++
		} else {
			v.counts.warns++
		}
		v.diags = append(v.diags, diag.Diagnostic{File: m.File, Line: m.Line, Col: m.Col, Code: m.Rule, Sev: sev, Kind: diag.Finding, Msg: m.Msg, Authored: m.Msg, Note: m.Note, URL: m.URL})
	}
}

// parseNotices warns once per file whose touched line sits inside a syntax error: it was judged on whatever the parser recovered.
func (v *verdict) parseNotices(j judgment) {
	warned := map[string]bool{}
	for _, pe := range j.scanned.ParseErrors {
		line, ok := j.touched.firstIn(pe.File, pe.From, pe.To)
		if !ok || warned[pe.File] {
			continue
		}
		warned[pe.File] = true
		v.counts.warns++
		v.diags = append(v.diags, diag.Diagnostic{File: pe.File, Line: line, Col: 1, Code: codeParse, Sev: diag.Warning, Kind: diag.Notice,
			Msg: "a touched line is inside a syntax error, so rules may have checked less than they appear to. Fix: fix the syntax error and run june again"})
	}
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
		sum += "; " + count(c.unreadable, "file") + " skipped, not readable as text"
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
	} else if c.scanned == 0 && c.excluded == 0 {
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
