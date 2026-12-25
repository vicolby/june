package diag_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/diag"
)

// noticeDiags is one located and one unlocated notice beside a finding that shares the located notice's file.
func noticeDiags() []diag.Diagnostic {
	return []diag.Diagnostic{
		{Kind: diag.Notice, File: "a.py", Line: 1, Col: 1, Code: "june/encoding", Sev: diag.Warning, Msg: "file not scanned"},
		{Kind: diag.Notice, Sev: diag.Warning, Msg: "judged 0 changed lines"},
		{Kind: diag.Finding, File: "a.py", Line: 2, Col: 3, Code: "PY012", Sev: diag.Error, Msg: "bad"},
	}
}

func TestNoticeRendersAsTextLikeFindingsAndFailures(t *testing.T) {
	out, _ := diag.Render(noticeDiags(), "", diag.Text)
	want := "june: warning: judged 0 changed lines\n" +
		"a.py:1:1: june/encoding file not scanned\n" +
		"a.py:2:3: PY012 bad\n"
	if string(out) != want {
		t.Errorf("out =\n%s\nwant\n%s", out, want)
	}
}

func TestNoticeSortsWithFindingsByLocation(t *testing.T) {
	ds := []diag.Diagnostic{
		{Kind: diag.Finding, File: "a.py", Line: 1, Col: 1, Code: "PY012", Sev: diag.Warning, Msg: "m"},
		{Kind: diag.Notice, File: "a.py", Line: 1, Col: 1, Code: "june/parse", Sev: diag.Warning, Msg: "n"},
		{Kind: diag.Finding, File: "a.py", Line: 2, Col: 1, Code: "PY012", Sev: diag.Warning, Msg: "m"},
	}
	want := "a.py:1:1: PY012 m\na.py:1:1: june/parse n\na.py:2:1: PY012 m\n"
	for _, in := range [][]diag.Diagnostic{ds, {ds[2], ds[1], ds[0]}} {
		if out, _ := diag.Render(in, "", diag.Text); string(out) != want {
			t.Errorf("out =\n%s\nwant\n%s", out, want)
		}
	}
}

func TestNoticeIsItsOwnJSONKind(t *testing.T) {
	out, _ := diag.Render(noticeDiags(), "", diag.JSON)
	var doc struct {
		Diagnostics []struct {
			Kind, Severity, File, Rule, Message string
			Line, Column                        int
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	type row struct {
		kind, sev, file, rule string
		line, col             int
	}
	var got []row
	for _, d := range doc.Diagnostics {
		got = append(got, row{d.Kind, d.Severity, d.File, d.Rule, d.Line, d.Column})
	}
	want := []row{
		{"notice", "warning", "", "", 0, 0},
		{"notice", "warning", "a.py", "june/encoding", 1, 1},
		{"finding", "error", "a.py", "PY012", 2, 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}

func TestNoticeAnnotatesGitHubAtItsSeverity(t *testing.T) {
	out, _ := diag.Render(noticeDiags(), "", diag.GitHub)
	for _, want := range []string{
		"::warning title=june::judged 0 changed lines\n",
		"::warning file=a.py,line=1,col=1,title=june/encoding::file not scanned\n",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("out lacks %q:\n%s", want, out)
		}
	}
}

func TestNoticeReachesGitLabOnlyWhenLocated(t *testing.T) {
	_, files := diag.Render(noticeDiags(), "", diag.GitLab)
	var got []qualityEntry
	if err := json.Unmarshal(files[0].Data, &got); err != nil {
		t.Fatalf("report is not JSON: %v\n%s", err, files[0].Data)
	}
	if len(got) != 2 || got[0].CheckName != "june/encoding" || got[0].Severity != "minor" || got[0].Location.Path != "a.py" || got[1].CheckName != "PY012" {
		t.Errorf("report = %+v, want the located notice as a minor june/encoding entry and the finding", got)
	}
}

func TestNoticeInSARIFKeepsItsOwnRuleAndNeverFailsTheRun(t *testing.T) {
	out, _ := diag.Render(noticeDiags(), "", diag.SARIF)
	var log sarifLog
	if err := json.Unmarshal(out, &log); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	run := log.Runs[0]
	var ids []string
	for _, r := range run.Tool.Driver.Rules {
		ids = append(ids, r.ID)
	}
	if want := []string{"june/encoding", "PY012"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("rules = %v, want %v", ids, want)
	}
	if len(run.Results) != 2 || run.Results[0].RuleID != "june/encoding" || run.Results[0].Level != "warning" {
		t.Errorf("results = %+v, want the located notice first as a warning", run.Results)
	}
	inv := run.Invocations[0]
	if !inv.ExecutionSuccessful || len(inv.ToolExecutionNotifications) != 1 || inv.ToolExecutionNotifications[0].Level != "warning" {
		t.Errorf("invocation = %+v, want a successful run with the unlocated notice as one warning notification", inv)
	}
}

func TestNoticeIsATableRowInTheStepSummary(t *testing.T) {
	got := string(diag.StepSummary(noticeDiags(), ""))
	for _, want := range []string{
		"| warning |  |  | judged 0 changed lines |\n",
		"| warning | `a.py:1:1` | june/encoding | file not scanned |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}
