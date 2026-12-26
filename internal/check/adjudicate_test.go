package check

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/vicolby/june/internal/diag"
	"github.com/vicolby/june/internal/rules"
)

const pyFile = "app.py"

func match(line int, severity string) rules.Match {
	return rules.Match{File: pyFile, Line: line, Col: 1, Rule: "r1", Fails: severity == "error", Msg: "r1 message"}
}

func optOut(line int, rule, reason, problem string) rules.OptOut {
	return rules.OptOut{File: pyFile, Line: line, Col: 5, Rule: rule, Reason: reason, Problem: problem}
}

func touching(spans ...span) touchedSet { return touchedSet{pyFile: spans} }

var kindNames = map[diag.Kind]string{
	diag.Finding: "finding", diag.Failure: "failure", diag.OptOut: "opt-out", diag.Legacy: "legacy", diag.Notice: "notice",
}

// kinds lists "kind code line" for each diagnostic, in report order.
func kinds(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, kindNames[d.Kind]+" "+d.Code+" "+strconv.Itoa(d.Line))
	}
	return out
}

func TestAdjudicate(t *testing.T) {
	tests := []struct {
		name  string
		in    judgment
		exit  int
		diags []string
		want  counts
	}{
		{
			name: "an error on a touched line fails",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(3, "error")}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			exit:  1,
			diags: []string{"finding r1 3"},
			want:  counts{errs: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "a warning on a touched line does not fail",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(3, "warning")}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			exit:  0,
			diags: []string{"finding r1 3"},
			want:  counts{warns: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an error on an untouched line is ignored without legacy",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(9, "error")}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			want: counts{files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an untouched match is listed as legacy and never fails",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(9, "error")}},
				touched: touching(span{3, 3}), files: []string{pyFile}, legacy: true,
			},
			diags: []string{"legacy r1 9"},
			want:  counts{legacy: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "touched and untouched matches of one rule are told apart",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(3, "warning"), match(9, "warning")}},
				touched: touching(span{3, 3}), files: []string{pyFile}, legacy: true,
			},
			diags: []string{"finding r1 3", "legacy r1 9"},
			want:  counts{warns: 1, legacy: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an opt-out covering the one match on its line suppresses it",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(3, "error")},
					OptOuts: []rules.OptOut{optOut(3, "r1", "why", "")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			diags: []string{"opt-out r1 3"},
			want:  counts{optOuts: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an opt-out for another rule suppresses nothing",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(3, "error")},
					OptOuts: []rules.OptOut{optOut(3, "r2", "why", "")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			exit:  1,
			diags: []string{"opt-out r2 3", "finding r1 3"},
			want:  counts{errs: 1, optOuts: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an opt-out on a line of two matches suppresses neither",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(3, "error"), match(3, "error")},
					OptOuts: []rules.OptOut{optOut(3, "r1", "why", "")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			exit:  1,
			diags: []string{"opt-out r1 3", "finding r1 3", "finding r1 3"},
			want:  counts{errs: 2, optOuts: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "a malformed opt-out suppresses nothing and is reported under june/opt-out",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(3, "error")},
					OptOuts: []rules.OptOut{optOut(3, "r1", "", "no reason")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			exit:  1,
			diags: []string{"opt-out " + codeOptOut + " 3", "finding r1 3"},
			want:  counts{errs: 1, optOuts: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an opt-out on an untouched line hides its legacy match silently",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(9, "error")},
					OptOuts: []rules.OptOut{optOut(9, "r1", "why", "")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile}, legacy: true,
			},
			want: counts{files: 1, lines: 1, scanned: 1},
		},
		{
			name: "a malformed opt-out on an untouched line does not hide its legacy match",
			in: judgment{
				scanned: rules.Scanned{
					Matches: []rules.Match{match(9, "error")},
					OptOuts: []rules.OptOut{optOut(9, "r1", "", "no reason")},
				},
				touched: touching(span{3, 3}), files: []string{pyFile}, legacy: true,
			},
			diags: []string{"legacy r1 9"},
			want:  counts{legacy: 1, files: 1, lines: 1, scanned: 1},
		},
		{
			name: "a touched line inside a syntax error is noticed once per file",
			in: judgment{
				scanned: rules.Scanned{ParseErrors: []rules.ParseError{{File: pyFile, From: 2, To: 4}, {File: pyFile, From: 3, To: 5}}},
				touched: touching(span{3, 5}), files: []string{pyFile},
			},
			diags: []string{"notice " + codeParse + " 3"},
			want:  counts{warns: 1, files: 1, lines: 3, scanned: 1},
		},
		{
			name: "a syntax error away from the touched lines says nothing",
			in: judgment{
				scanned: rules.Scanned{ParseErrors: []rules.ParseError{{File: pyFile, From: 7, To: 8}}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			want: counts{files: 1, lines: 1, scanned: 1},
		},
		{
			name: "an unreadable file warns and leaves coverage",
			in: judgment{
				scanned: rules.Scanned{Skipped: []rules.Skipped{{File: pyFile, Reason: "not utf-8"}}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			},
			diags: []string{"notice " + codeEncoding + " 1"},
			want:  counts{warns: 1, unreadable: 1, scanned: 1},
		},
		{
			name: "structure errors fail and lead the report",
			in: judgment{
				scanned: rules.Scanned{Matches: []rules.Match{match(3, "warning")}},
				touched: touching(span{3, 3}), files: []string{pyFile},
				structure: structureVerdict{
					diags: []diag.Diagnostic{{Kind: diag.Finding, Code: "s1", Line: 1}},
					errs:  1, legacy: 2, checked: 4,
				},
			},
			exit:  1,
			diags: []string{"finding s1 1", "finding r1 3"},
			want:  counts{errs: 1, warns: 1, legacy: 2, structureDirs: 4, files: 1, lines: 1, scanned: 1},
		},
		{
			name:  "a pull request that judged no line is noticed",
			in:    judgment{pullRequest: true},
			diags: []string{"notice  0"},
			want:  counts{warns: 1},
		},
		{
			name: "no pull request, no notice for an empty change",
			in:   judgment{},
			want: counts{},
		},
		{
			name: "scope is carried into the counts",
			in: judgment{
				touched: touching(span{3, 3}), files: []string{pyFile}, excluded: 2,
				scope: scope{base: "origin/main", source: sourceFlag, notRegular: 1, notPresent: 3},
			},
			want: counts{files: 1, lines: 1, scanned: 1, excluded: 2, base: "origin/main", source: sourceFlag, notRegular: 1, notPresent: 3},
		},
		{
			name: "overlapping touched spans count each line once",
			in:   judgment{touched: touching(span{1, 4}, span{3, 6}), files: []string{pyFile}},
			want: counts{files: 1, lines: 6, scanned: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := adjudicate(tt.in)
			if v.exit != tt.exit {
				t.Errorf("exit = %d, want %d", v.exit, tt.exit)
			}
			if got := kinds(v.diags); !reflect.DeepEqual(got, tt.diags) {
				t.Errorf("diagnostics = %q, want %q", got, tt.diags)
			}
			if v.counts != tt.want {
				t.Errorf("counts = %+v, want %+v", v.counts, tt.want)
			}
			if want := tt.in.pullRequest && tt.want.lines == 0; v.emptyPullRequest != want {
				t.Errorf("emptyPullRequest = %v, want %v", v.emptyPullRequest, want)
			}
		})
	}
}

func TestAdjudicateOptOutMessages(t *testing.T) {
	tests := []struct {
		name    string
		matches []rules.Match
		optOut  rules.OptOut
		want    string
	}{
		{"covering", []rules.Match{match(3, "error")}, optOut(3, "r1", "legacy", ""), "opt-out: legacy"},
		{"nothing to cover", nil, optOut(3, "r1", "legacy", ""), "opt-out: legacy (suppresses nothing: no r1 finding on this line)"},
		{"too many", []rules.Match{match(3, "error"), match(3, "error")}, optOut(3, "r1", "legacy", ""),
			"opt-out: legacy (suppresses nothing: 2 r1 findings on this line, an opt-out covers exactly one. Fix: fix a violation or split the line)"},
		{"malformed", nil, optOut(3, "r1", "", "missing reason"), "malformed opt-out suppresses nothing: missing reason"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := adjudicate(judgment{
				scanned: rules.Scanned{Matches: tt.matches, OptOuts: []rules.OptOut{tt.optOut}},
				touched: touching(span{3, 3}), files: []string{pyFile},
			})
			if v.diags[0].Msg != tt.want {
				t.Errorf("message = %q, want %q", v.diags[0].Msg, tt.want)
			}
		})
	}
}

func TestSummaryFor(t *testing.T) {
	tests := []struct {
		name string
		in   counts
		want string
	}{
		{"nothing, nothing found", counts{scanned: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines"},
		{"singular", counts{errs: 1, warns: 1, optOuts: 1, files: 1, lines: 1, scanned: 1},
			"june: 1 error, 1 warning, 1 opt-out; checked 1 file, 1 changed line"},
		{"plural", counts{errs: 2, warns: 3, optOuts: 4, files: 5, lines: 6, scanned: 5},
			"june: 2 errors, 3 warnings, 4 opt-outs; checked 5 files, 6 changed lines"},
		{"no python files", counts{},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; note: no changed Python files found - june reads .py files only, not .pyi or scripts without an extension - so if some were expected, check --base and the checkout"},
		{"no python files because all were excluded", counts{excluded: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 1 file excluded"},
		{"unreadable", counts{scanned: 1, unreadable: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 1 file skipped, not readable as text"},
		{"unreadable plural", counts{scanned: 2, unreadable: 2},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 2 files skipped, not readable as text"},
		{"not regular", counts{scanned: 1, notRegular: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 1 changed .py path skipped, not regular files (symlink or submodule)"},
		{"not present", counts{scanned: 1, notPresent: 2},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 2 changed .py paths skipped, absent from sparse checkout"},
		{"one structure directory", counts{structureDirs: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; structure: 1 directory checked"},
		{"structure directories", counts{structureDirs: 3, scanned: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; structure: 3 directories checked"},
		{"base", counts{scanned: 1, base: "origin/main", source: sourceFlag},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; base origin/main (--base)"},
		{"excluded", counts{scanned: 1, excluded: 3},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 3 files excluded"},
		{"legacy", counts{scanned: 1, legacy: 1},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 1 legacy violation listed"},
		{"legacy plural", counts{scanned: 1, legacy: 2},
			"june: 0 errors, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; 2 legacy violations listed"},
		{"every clause, in order", counts{
			errs: 1, warns: 2, optOuts: 3, files: 4, lines: 5, scanned: 6, unreadable: 1, notRegular: 2, notPresent: 3,
			structureDirs: 2, excluded: 1, legacy: 7, base: "abc123", source: sourceMerge,
		},
			"june: 1 error, 2 warnings, 3 opt-outs; checked 4 files, 5 changed lines; 1 file skipped, not readable as text; " +
				"2 changed .py paths skipped, not regular files (symlink or submodule); 3 changed .py paths skipped, absent from sparse checkout; " +
				"structure: 2 directories checked; base abc123 (" + sourceMerge.String() + "); 1 file excluded; 7 legacy violations listed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := summaryFor(tt.in); got != tt.want {
				t.Errorf("summaryFor = %q\nwant         %q", got, tt.want)
			}
		})
	}
}
