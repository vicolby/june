package rules_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/rules"
)

func fixture(name string) string {
	abs, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		panic(err)
	}
	return abs
}

func TestLoadGood(t *testing.T) {
	rs, faults := rules.Load(context.Background(), fixture("good"))
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
}

func TestLoadCountsRulesAndExamples(t *testing.T) {
	rs, _ := rules.Load(context.Background(), fixture("good"))
	if rs == nil {
		t.Fatal("Load returned no rule set")
	}
	if rs.Rules() != 1 || rs.Examples() != 2 {
		t.Errorf("Rules, Examples = %d, %d, want 1, 2", rs.Rules(), rs.Examples())
	}
}

// Every misbehaving example is its own fault, so an author sees all of them at once.
func TestLoadNamesEveryMisbehavingExample(t *testing.T) {
	_, faults := rules.Load(context.Background(), fixture("bad_example"))
	if len(faults) != 2 {
		t.Fatalf("faults = %v, want 2", faults)
	}
	want := []string{
		`rule LST01 valid example #1 "x = [1]" is reported by the rule`,
		`rule LST01 invalid example #1 "x = (1,)" is not reported by the rule`,
	}
	for i, f := range faults {
		if pathOf(f) != "rule-tests/LST01-test.yml" || f.Cause != want[i] {
			t.Errorf("fault %d = %+v, want path rule-tests/LST01-test.yml and cause %q", i, f, want[i])
		}
	}
}

func TestLoadRefusesUnverifiedRules(t *testing.T) {
	tests := []struct {
		dir       string
		wantPath  string
		wantCause string
	}{
		{"bad_example", "rule-tests/LST01-test.yml", "valid example #1 \"x = [1]\" is reported"},
		{"empty_message", "LST01.yml", "empty message"},
		{"no_examples", "LST01.yml", "no examples"},
		{"one_sided", "rule-tests/LST01-test.yml", "both valid and invalid"},
		{"unparseable", "LST01.yml", `the key "bogus_key", which june does not use`},
		{"empty", "", "holds no rules"},
		{"missing", "", "does not exist"},
	}
	for _, tt := range tests {
		t.Run(tt.dir, func(t *testing.T) {
			rs, faults := rules.Load(context.Background(), fixture(tt.dir))
			if rs != nil {
				t.Fatal("Load returned a rule set alongside faults")
			}
			if len(faults) == 0 {
				t.Fatal("Load returned no faults")
			}
			f := faults[0]
			if pathOf(f) != tt.wantPath {
				t.Errorf("Path = %q, want %q", pathOf(f), tt.wantPath)
			}
			if !strings.Contains(f.Cause, tt.wantCause) {
				t.Errorf("Cause = %q, want it to contain %q", f.Cause, tt.wantCause)
			}
			if f.Fix == "" {
				t.Error("Fix is empty")
			}
			for _, s := range []string{pathOf(f), f.Cause, f.Fix} {
				if strings.Contains(s, os.TempDir()) || strings.Contains(s, fixture(".")) {
					t.Errorf("fault leaks an absolute path: %q", s)
				}
			}
		})
	}
}

func TestLoadMissingAstGrep(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	rs, faults := rules.Load(context.Background(), fixture("good"))
	if rs != nil || len(faults) != 1 || !strings.Contains(faults[0].Cause, "ast-grep was not found") {
		t.Fatalf("Load = %v, %v, want one missing ast-grep fault", rs, faults)
	}
}

func TestScanAnchorsAtFirstLine(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	py := filepath.Join(dir, "a.py")
	write(t, py, "x = (1,\n     [2,\n      3],\n     4)\ny = []\n")
	txt := filepath.Join(dir, "notes.txt")
	write(t, txt, "x = []\n")

	got, err := scanFiles(context.Background(), rs, py, txt)
	if err != nil {
		t.Fatal(err)
	}
	type at struct {
		file      string
		line, col int
	}
	var have []at
	for _, m := range got.Matches {
		if m.Rule != "LST01" || !m.Fails || !strings.Contains(m.Msg, "Fix: use a tuple") {
			t.Errorf("match = %+v, want rule LST01, severity error and the message", m)
		}
		have = append(have, at{m.File, m.Line, m.Col})
	}
	want := []at{{py, 2, 6}, {py, 5, 5}}
	if len(have) != len(want) || have[0] != want[0] || have[1] != want[1] {
		t.Errorf("matches at %v, want %v", have, want)
	}
}

func TestScanReadsOnlyGivenPythonFiles(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "other.py"), "x = [1]\n")
	got, err := scanFiles(context.Background(), rs)
	if err != nil || len(got.Matches) != 0 {
		t.Errorf("Scan(nil) = %+v, %v, want nothing", got, err)
	}
	got, err = scanFiles(context.Background(), rs, filepath.Join(dir, "notes.md"))
	if err != nil || len(got.Matches) != 0 {
		t.Errorf("Scan(non-python) = %+v, %v, want nothing", got, err)
	}
}

func TestScanCancelled(t *testing.T) {
	rs := loadGood(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	py := filepath.Join(t.TempDir(), "a.py")
	write(t, py, "x = [1]\n")
	if _, err := scanFiles(ctx, rs, py); err == nil {
		t.Error("Scan with a cancelled context returned no error")
	}
}

func loadGood(t *testing.T) *rules.RuleSet {
	t.Helper()
	rs, faults := rules.Load(context.Background(), fixture("good"))
	if rs == nil {
		t.Fatalf("Load: %v", faults)
	}
	return rs
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsMismatchedIdentityAndExtraDocuments(t *testing.T) {
	rule, err := os.ReadFile(filepath.Join(fixture("good"), "LST01.yml"))
	if err != nil {
		t.Fatal(err)
	}
	examples, err := os.ReadFile(filepath.Join(fixture("good"), "rule-tests", "LST01-test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, rule, examples, other, cause string
	}{
		{"mismatched id", string(rule), strings.ReplaceAll(string(examples), "LST01", "OTHER"), "", "id does not match"},
		{"missing id", string(rule), "valid: ['x = (1,)']\ninvalid: ['x = [1]']\n", "", "id does not match"},
		{"other loaded rule id", string(rule), string(examples), strings.ReplaceAll(strings.ReplaceAll(string(rule), "LST01", "OTHER"), "kind: list", "kind: tuple"), "id does not match"},
		{"extra rule", string(rule) + "\n---\n" + strings.ReplaceAll(string(rule), "LST01", "EXTRA"), string(examples), "", "one valid YAML document"},
		{"empty extra rule", string(rule) + "\n---\n", string(examples), "", "one valid YAML document"},
		{"extra examples", string(rule), string(examples) + "\n---\nid: LST01\nvalid: ['x = []']\n", "", "one valid YAML document"},
		{"empty extra examples", string(rule), string(examples) + "\n---\n", "", "one valid YAML document"},
		{"duplicate rule id", string(rule), string(examples), string(rule), "duplicated"},
		{"path in id", strings.ReplaceAll(string(rule), "LST01", "../OTHER"), string(examples), "", "not a filename"},
		{"other language", strings.ReplaceAll(string(rule), "python", "javascript"), string(examples), "", "not Python"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "LST01.yml"), tc.rule)
			write(t, filepath.Join(dir, "rule-tests", "LST01-test.yml"), tc.examples)
			if tc.other != "" {
				write(t, filepath.Join(dir, "OTHER.yml"), tc.other)
				write(t, filepath.Join(dir, "rule-tests", "OTHER-test.yml"), string(examples))
			}
			rs, faults := rules.Load(context.Background(), dir)
			if rs != nil || len(faults) == 0 || !strings.Contains(faults[0].Cause, tc.cause) {
				t.Fatalf("Load = %v, %v, want refusal containing %q", rs, faults, tc.cause)
			}
		})
	}
}

func TestScanRefusesIncompleteInput(t *testing.T) {
	rs := loadGood(t)
	for _, name := range []string{"missing", "unreadable", "directory"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			good := filepath.Join(dir, "good.py")
			bad := filepath.Join(dir, "bad.py")
			write(t, good, "x = []\n")
			switch name {
			case "unreadable":
				write(t, bad, "x = []\n")
				if err := os.Chmod(bad, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(bad, 0o644); err != nil {
						t.Error(err)
					}
				})
			case "directory":
				if err := os.Mkdir(bad, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got, err := scanFiles(context.Background(), rs, good, bad)
			if err == nil || len(got.Matches) != 0 {
				t.Fatalf("Scan = %+v, %v, want an error and no partial matches", got, err)
			}
			if strings.Contains(err.Error(), dir) {
				t.Errorf("error exposes an absolute path: %v", err)
			}
			var readErr *rules.ReadError
			if !errors.As(err, &readErr) || readErr.File != filepath.Base(bad) {
				t.Errorf("error = %v, want *rules.ReadError for %s", err, filepath.Base(bad))
			}
		})
	}
}

func TestScanTranscodesDeclaredEncodings(t *testing.T) {
	rs := loadGood(t)
	for name, tc := range map[string]struct{ src, want string }{
		"latin-1 first line":  {"# -*- coding: latin-1 -*-\nx = '\xe9'\ny = []\n", ""},
		"iso-8859-1 line two": {"#!/usr/bin/env python\n# vim: set fileencoding=iso-8859-1 :\nx = '\xe9'\ny = []\n", ""},
		"cp1252":              {"# coding=cp1252\nx = '\x93q\x94'\ny = []\n", ""},
		"latin-1 but UTF-8":   {"# coding: latin-1\nx = '\u00e9'\ny = []\n", ""},
		"ascii":               {"# coding: ascii\nx = 1\ny = []\n", ""},
		"crlf latin-1":        {"# -*- coding: latin-1 -*-\r\nx = '\xe9'\r\ny = []\r\n", ""},
		"crlf utf-8":          {"x = 1\r\ny = []\r\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			py := filepath.Join(t.TempDir(), "legacy.py")
			write(t, py, tc.src)
			got, err := scanFiles(context.Background(), rs, py)
			if err != nil || len(got.Skipped) != 0 || len(got.Matches) != 1 || got.Matches[0].Line != strings.Count(tc.src, "\n") {
				t.Fatalf("Scan = %+v, %v, want one finding on the last line", got, err)
			}
		})
	}
}

func TestScanSkipsUnreadableTextAndKeepsOtherFiles(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.py")
	write(t, good, "x = []\n")
	for name, src := range map[string]string{
		"no declaration":   "x = '\xe9'\ny = []\n",
		"NUL":              "\x00\nx = []\n",
		"unsupported":      "# coding: shift_jis\nx = []\n",
		"declared utf-8":   "# coding: utf-8\nx = '\xe9'\ny = []\n",
		"cp1252 undefined": "# coding: cp1252\nx = '\x81'\n",
		"ascii high byte":  "# coding: ascii\nx = '\xe9'\n",
		"BOM with latin-1": "\xef\xbb\xbf# coding: latin-1\nx = []\n",
		"declaration late": "x = 1\n# coding: latin-1\ny = '\xe9'\n",
		"bare cr":          "x = 1\ry = []\n",
		"bare cr only":     "x = 1\ry = []\r",
		"bare cr latin-1":  "# coding: latin-1\r# caf\xe9\r\ny = []\n",
	} {
		t.Run(name, func(t *testing.T) {
			bad := filepath.Join(dir, "bad.py")
			write(t, bad, src)
			got, err := scanFiles(context.Background(), rs, bad, good)
			if err != nil || len(got.Skipped) != 1 || got.Skipped[0].File != bad || got.Skipped[0].Reason == "" || strings.Contains(got.Skipped[0].Reason, dir) {
				t.Fatalf("Scan = %+v, %v, want only %s skipped with a reason", got, err, bad)
			}
			if len(got.Matches) != 1 || got.Matches[0].File != good {
				t.Errorf("Matches = %+v, want the finding in the readable file", got.Matches)
			}
			if strings.HasPrefix(name, "bare cr") && !strings.Contains(got.Skipped[0].Reason, "carriage return") {
				t.Errorf("Reason = %q, want the bare carriage return named", got.Skipped[0].Reason)
			}
		})
	}
}

func TestScanOnlyUnreadableFilesIsNotAFailure(t *testing.T) {
	rs := loadGood(t)
	bad := filepath.Join(t.TempDir(), "bad.py")
	write(t, bad, "x = '\xe9'\n")
	got, err := scanFiles(context.Background(), rs, bad)
	if err != nil || len(got.Skipped) != 1 || len(got.Matches) != 0 {
		t.Fatalf("Scan = %+v, %v, want one skipped file and no error", got, err)
	}
}

func TestScanLargeFile(t *testing.T) {
	rs := loadGood(t)
	py := filepath.Join(t.TempDir(), "large.py")
	write(t, py, "#"+strings.Repeat(" ", 4*1024*1024)+"\nx = []\n")
	got, err := scanFiles(context.Background(), rs, py)
	if err != nil || len(got.Matches) != 1 || got.Matches[0].Line != 2 {
		t.Fatalf("Scan = %+v, %v, want the finding after the large comment", got, err)
	}
}

func TestScanPreservesDirectiveTextInStrings(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "TEXT01.yml"), "id: TEXT01\nlanguage: python\nseverity: error\nmessage: 'Fix: use other text'\nrule:\n  kind: string\n  regex: ast-grep-ignore\n")
	write(t, filepath.Join(dir, "rule-tests", "TEXT01-test.yml"), "id: TEXT01\nvalid: ['x = 1']\ninvalid: [\"x = 'ast-grep-ignore'\"]\n")
	rs, faults := rules.Load(context.Background(), dir)
	if rs == nil {
		t.Fatalf("Load: %v", faults)
	}
	py := filepath.Join(dir, "app.py")
	source := "x = '# ast-grep-ignore'\ntext = '''\n# ast-grep-ignore\n'''\n# ast-grep-ignore\n"
	write(t, py, source)
	got, err := scanFiles(context.Background(), rs, py)
	if err != nil || len(got.Matches) != 2 || got.Matches[0].Line != 1 || got.Matches[1].Line != 2 {
		t.Fatalf("Scan = %+v, %v, want both original string literals", got, err)
	}
	data, err := os.ReadFile(py)
	if err != nil || string(data) != source {
		t.Fatalf("source file changed: %q, %v", data, err)
	}
}

func TestScanUnavailableEngine(t *testing.T) {
	bin, err := exec.LookPath("ast-grep")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "ast-grep")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	rs := loadGood(t)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(dir, "app.py")
	write(t, py, "x = []\n")
	got, err := scanFiles(context.Background(), rs, py)
	if err == nil || len(got.Matches) != 0 || strings.Contains(err.Error(), dir) {
		t.Fatalf("Scan = %+v, %v, want a refusal without absolute paths", got, err)
	}
}

func TestLoadQuotesEachExampleWhenAnotherRulePasses(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "AAA.yml"), "id: AAA\nlanguage: python\nseverity: warning\nmessage: 'Fix: use a tuple'\nrule:\n  kind: list\n")
	write(t, filepath.Join(dir, "rule-tests", "AAA-test.yml"), "id: AAA\nvalid:\n  - \"x = (1,)\"\ninvalid:\n  - \"x = [1]\"\n")
	write(t, filepath.Join(dir, "ZZZ.yml"), "id: ZZZ\nlanguage: python\nseverity: error\nmessage: 'Fix: use a tuple'\nrule:\n  kind: list\n")
	write(t, filepath.Join(dir, "rule-tests", "ZZZ-test.yml"), "id: ZZZ\nvalid:\n  - \"x = [1]\"\ninvalid:\n  - \"x = (1,)\"\n")

	rs, faults := rules.Load(context.Background(), dir)
	if rs != nil {
		t.Fatal("Load returned a rule set")
	}
	want := []string{
		`rule ZZZ valid example #1 "x = [1]" is reported by the rule`,
		`rule ZZZ invalid example #1 "x = (1,)" is not reported by the rule`,
	}
	if len(faults) != len(want) {
		t.Fatalf("faults = %+v, want %d", faults, len(want))
	}
	for i, f := range faults {
		if pathOf(f) != "rule-tests/ZZZ-test.yml" || f.Cause != want[i] {
			t.Errorf("fault %d = %+v, want path rule-tests/ZZZ-test.yml and cause %q", i, f, want[i])
		}
	}
}

func TestLoadExecutesWarningRuleExamples(t *testing.T) {
	const draft = "id: DRAFT\nlanguage: python\nseverity: warning\nmessage: 'Fix: use a tuple'\nrule:\n  kind: list\n"
	const py = "id: PY012\nlanguage: python\nseverity: error\nmessage: 'Fix: use a tuple'\nrule:\n  kind: list\n"
	const pyExamples = "id: PY012\nvalid:\n  - \"x = (1,)\"\ninvalid:\n  - \"x = [1]\"\n"
	goodDraft := "id: DRAFT\nvalid:\n  - \"x = (1,)\"\ninvalid:\n  - \"x = [1]\"\n"
	badDraft := "id: DRAFT\nvalid:\n  - \"x = [1]\"\ninvalid:\n  - \"x = (1,)\"\n"

	t.Run("failing example", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "PY012.yml"), py)
		write(t, filepath.Join(dir, "rule-tests", "PY012-test.yml"), pyExamples)
		write(t, filepath.Join(dir, "DRAFT.yml"), draft)
		write(t, filepath.Join(dir, "rule-tests", "DRAFT-test.yml"), badDraft)

		rs, faults := rules.Load(context.Background(), dir)
		if rs != nil {
			t.Fatal("Load returned a rule set")
		}
		want := []string{
			`rule DRAFT valid example #1 "x = [1]" is reported by the rule`,
			`rule DRAFT invalid example #1 "x = (1,)" is not reported by the rule`,
		}
		if len(faults) != len(want) {
			t.Fatalf("faults = %+v, want %d", faults, len(want))
		}
		for i, f := range faults {
			if pathOf(f) != "rule-tests/DRAFT-test.yml" || f.Cause != want[i] {
				t.Errorf("fault %d = %+v, want path rule-tests/DRAFT-test.yml and cause %q", i, f, want[i])
			}
		}
	})

	t.Run("passing example", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "PY012.yml"), py)
		write(t, filepath.Join(dir, "rule-tests", "PY012-test.yml"), pyExamples)
		write(t, filepath.Join(dir, "DRAFT.yml"), draft)
		write(t, filepath.Join(dir, "rule-tests", "DRAFT-test.yml"), goodDraft)

		rs, faults := rules.Load(context.Background(), dir)
		if len(faults) != 0 || rs == nil || rs.Rules() != 2 || rs.Examples() != 4 {
			t.Fatalf("Load = %v, %v, want 2 rules and 4 examples", rs, faults)
		}
	})

	t.Run("passing alone", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "DRAFT.yml"), draft)
		write(t, filepath.Join(dir, "rule-tests", "DRAFT-test.yml"), goodDraft)

		rs, faults := rules.Load(context.Background(), dir)
		if len(faults) != 0 || rs == nil || rs.Rules() != 1 || rs.Examples() != 2 {
			t.Fatalf("Load = %v, %v, want 1 rule and 2 examples", rs, faults)
		}
	})
}

func TestRunIgnoresProjectConfigInWorkingDirectory(t *testing.T) {
	rs := loadGood(t)
	cwd := t.TempDir()
	write(t, filepath.Join(cwd, "sgconfig.yml"), "ruleDirs: [rules]\nutilDirs: [missing]\n")
	t.Chdir(cwd)

	py := filepath.Join(t.TempDir(), "a.py")
	write(t, py, "x = [1]  # ast-grep-ignore\ny = [2]\n")
	got, err := scanFiles(context.Background(), rs, py)
	if err != nil {
		t.Fatalf("Scan with a project sgconfig.yml in the working directory: %v", err)
	}
	if len(got.Matches) != 2 {
		t.Errorf("matches = %+v, want both lists", got.Matches)
	}
}

func TestScanFindsOptOuts(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	py := filepath.Join(dir, "a.py")
	write(t, py, `a = []  # june: ignore[LST01] legacy shape
b = []  # june:ignore[LST01] no space
c = []  #june: ignore[LST01] why
d = []  # june: ignore[LST01]
e = []  # june: ignore[]  why
f = []  # june: ignore[LST01, LST02] why
g = []  # june: ignore[NOPE] why
h = []  # june: ignore LST01 why
i = []  # june: ignore[LST01 why
j = []  # june: suppress[LST01] why
k = "# june: ignore[LST01] in a string"
l = []  # note june: ignore[LST01] not at the start
m = []  # ast-grep-ignore
n = []  # june: ignore[ LST01] why
o = []  # june: ignore[LST01 ] why
p = []  # june: ignore[LST01]why
q = []  #june:ignore[ LST01 ]why
r = []  #	june: ignore[LST01] why
s = []  # june:	ignore[LST01] why
t = []  # june: ignore[LST01]	why
u = []  #  june: ignore[LST01] why
v = []  # june:  ignore[LST01] why
w = []  # june: ignore[	LST01	] why
x = []  # noqa: E501  # june: ignore[LST01] after another comment
y = []  # type: ignore # june: ignore[LST01]
z = []  # noqa: E501 june: ignore[LST01] no hash before the marker
`)
	got, err := scanFiles(context.Background(), rs, py)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		line         int
		rule, reason string
		bad          bool
	}
	var have []row
	for _, o := range got.OptOuts {
		if o.File != py {
			t.Errorf("opt-out file = %q, want %q", o.File, py)
		}
		if o.Col != 9 {
			t.Errorf("line %d: Col = %d, want 9", o.Line, o.Col)
		}
		if (o.Problem != "") && !strings.Contains(o.Problem, "Fix:") {
			t.Errorf("line %d: Problem %q has no Fix", o.Line, o.Problem)
		}
		have = append(have, row{o.Line, o.Rule, o.Reason, o.Problem != ""})
	}
	want := []row{
		{1, "LST01", "legacy shape", false},
		{2, "", "", true},
		{3, "", "", true},
		{4, "LST01", "", true},
		{5, "", "", true},
		{6, "", "", true},
		{7, "NOPE", "", true},
		{8, "", "", true},
		{9, "", "", true},
		{10, "", "", true},
		{12, "", "", true},
		{14, "", "", true},
		{15, "", "", true},
		{16, "LST01", "", true},
		{17, "", "", true},
		{18, "", "", true},
		{19, "", "", true},
		{20, "LST01", "", true},
		{21, "", "", true},
		{22, "", "", true},
		{23, "", "", true},
		{24, "LST01", "after another comment", false},
		{25, "LST01", "", true},
		{26, "", "", true},
	}
	if fmt.Sprint(have) != fmt.Sprint(want) {
		t.Errorf("opt-outs = %v, want %v", have, want)
	}
	for _, m := range got.Matches {
		if m.Line == 13 {
			return
		}
	}
	t.Error("an ast-grep-ignore comment suppressed a match")
}

func TestLoadMergesDirectories(t *testing.T) {
	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(other, "T01.yml"), "id: T01\nlanguage: python\nseverity: error\nmessage: No dicts.\nrule:\n  kind: dictionary\n")
	write(t, filepath.Join(other, "rule-tests", "T01-test.yml"), "id: T01\nvalid:\n  - \"x = 1\"\ninvalid:\n  - \"x = {}\"\n")
	rs, faults := rules.Load(context.Background(), fixture("good"), other)
	if rs == nil || len(faults) != 0 {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 2 || rs.Examples() != 4 {
		t.Errorf("Rules, Examples = %d, %d, want 2, 4", rs.Rules(), rs.Examples())
	}
}

func TestLoadDuplicateIDAcrossDirectoriesNamesBothPlaces(t *testing.T) {
	_, faults := rules.Load(context.Background(), fixture("good"), fixture("good"))
	if len(faults) != 1 {
		t.Fatalf("faults = %v, want 1", faults)
	}
	f := faults[0]
	if dirOf(f) != 1 || pathOf(f) != "LST01.yml" || f.Also == nil || *f.Also != (rules.Place{Dir: 0, Path: "LST01.yml"}) || !strings.Contains(f.Cause, "duplicated") {
		t.Errorf("fault = %+v, want dir 1 LST01.yml duplicated with Also dir 0 LST01.yml", f)
	}
}

func TestLoadCaseVariantIDIsADuplicate(t *testing.T) {
	one := t.TempDir()
	two := t.TempDir()
	// Foo's valid example is a list the rule matches, so admitting it unverified would hide a failing example.
	writeRule(t, one, "Foo.yml", "Foo", "x = [1]")
	writeRule(t, two, "foo.yml", "foo", "x = (1,)")
	rs, faults := rules.Load(context.Background(), one, two)
	if rs != nil || len(faults) != 1 {
		t.Fatalf("Load = %v, %v, want one duplicate fault and no rule set", rs, faults)
	}
	f := faults[0]
	if dirOf(f) != 1 || pathOf(f) != "foo.yml" || f.Also == nil || *f.Also != (rules.Place{Dir: 0, Path: "Foo.yml"}) || !strings.Contains(f.Cause, "duplicated") {
		t.Errorf("fault = %+v, want dir 1 foo.yml duplicated with Also dir 0 Foo.yml", f)
	}
}

func TestLoadRefusesIDsThatShareAScratchFilename(t *testing.T) {
	const nfc = "Caf\u00e9"
	const nfd = "Cafe\u0301"
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, nfc), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(probe, nfd), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(probe, nfc))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "2" {
		t.Skip("this filesystem stores the two names as different files")
	}
	one := t.TempDir()
	two := t.TempDir()
	writeRule(t, one, "rule.yml", nfc, "x = [1]")
	writeRule(t, two, "rule.yml", nfd, "x = (1,)")
	rs, faults := rules.Load(context.Background(), one, two)
	if rs != nil || len(faults) != 1 {
		t.Fatalf("Load = %v, %v, want one duplicate fault and no rule set", rs, faults)
	}
	f := faults[0]
	if dirOf(f) != 1 || pathOf(f) != "rule.yml" || f.Also == nil || *f.Also != (rules.Place{Dir: 0, Path: "rule.yml"}) || !strings.Contains(f.Cause, "duplicated") || !strings.Contains(f.Cause, nfd) {
		t.Errorf("fault = %+v, want dir 1 rule.yml duplicated with Also dir 0 rule.yml", f)
	}
}

func writeRule(t *testing.T, dir, file, id, valid string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, file), "id: "+id+"\nlanguage: python\nseverity: error\nmessage: No lists.\nrule:\n  kind: list\n")
	write(t, filepath.Join(dir, "rule-tests", id+"-test.yml"), "id: "+id+"\nvalid:\n  - \""+valid+"\"\ninvalid:\n  - \"x = [1]\"\n")
}

func TestLoadReportsEveryBadDirectory(t *testing.T) {
	_, faults := rules.Load(context.Background(), fixture("missing"), fixture("good"), fixture("empty"))
	if len(faults) != 2 || dirOf(faults[0]) != 0 || dirOf(faults[1]) != 2 {
		t.Fatalf("faults = %+v, want one each for dirs 0 and 2", faults)
	}
}

func TestLoadWithoutDirectoriesIsAFault(t *testing.T) {
	if rs, faults := rules.Load(context.Background()); rs != nil || len(faults) != 1 {
		t.Fatalf("Load = %v, %v, want one fault", rs, faults)
	}
}

// scanFiles scans files that share one directory, and reports their matches under the absolute paths it was given,
// so a test reads like the files it wrote. A skipped file is named by that same path.
func scanFiles(ctx context.Context, rs *rules.RuleSet, files ...string) (rules.Scanned, error) {
	if len(files) == 0 {
		return rs.Scan(ctx, "", "", nil)
	}
	root := filepath.Dir(files[0])
	rel := make([]string, len(files))
	for i, f := range files {
		rel[i] = filepath.Base(f)
	}
	got, err := rs.Scan(ctx, root, "", rel)
	for i := range got.Matches {
		got.Matches[i].File = filepath.Join(root, got.Matches[i].File)
	}
	for i := range got.OptOuts {
		got.OptOuts[i].File = filepath.Join(root, got.OptOuts[i].File)
	}
	for i := range got.Skipped {
		got.Skipped[i].File = filepath.Join(root, got.Skipped[i].File)
	}
	return got, err
}

// manyRules writes n rules, each matching its own call target_NNN() and padded to size bytes,
// with the sidecar examples Load requires.
func manyRules(t *testing.T, n, size int) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("BIG%03d", i)
		head := fmt.Sprintf("id: %s\nlanguage: python\nseverity: error\nrule:\n  pattern: target_%03d()\nmessage: 'Fix: ", id, i)
		pad := strings.Repeat("x", max(0, size-len(head)-1))
		write(t, filepath.Join(dir, id+".yml"), head+pad+"'\n")
		write(t, filepath.Join(dir, "rule-tests", id+"-test.yml"),
			fmt.Sprintf("id: %s\nvalid: ['other()']\ninvalid: ['target_%03d()']\n", id, i))
	}
	return dir
}

// Linux caps one argv string at 128 KiB and macOS the whole argv at 1 MiB; a rule set must not depend on either.
func TestScanRuleSetsBeyondArgvLimits(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rules, size int
	}{
		{"270 rules just over the Linux string limit", 270, 500},
		{"300 rules over the macOS total limit", 300, 4500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs, faults := rules.Load(context.Background(), manyRules(t, tc.rules, tc.size))
			if rs == nil {
				t.Fatalf("Load: %v", faults)
			}
			dir := t.TempDir()
			write(t, filepath.Join(dir, "app.py"), "target_007()\nother()\ntarget_269()\n")
			got, err := rs.Scan(context.Background(), dir, "", []string{"app.py"})
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if len(got.Matches) != 2 || got.Matches[0].Rule != "BIG007" || got.Matches[0].Line != 1 || got.Matches[1].Rule != "BIG269" || got.Matches[1].Line != 3 {
				t.Fatalf("matches = %+v, want BIG007 on line 1 and BIG269 on line 3", got.Matches)
			}
		})
	}
}

// A failed scan says why in ast-grep's own first line, without the scratch path it ran in.
func TestScanErrorCarriesAstGrepReason(t *testing.T) {
	real, err := exec.LookPath("ast-grep")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Load reads --version before any scan, so the double must answer it and still fail a scan.
	script := "#!/bin/sh\n[ \"$1\" = test ] || [ \"$1\" = --version ] && exec " + real + " \"$@\"\necho \"Error: boom at $PWD/rules\" >&2\necho 'second line' >&2\nexit 2\n"
	write(t, filepath.Join(bin, "ast-grep"), script)
	if err := os.Chmod(filepath.Join(bin, "ast-grep"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	rs := loadGood(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "app.py"), "x = []\n")
	_, err = rs.Scan(context.Background(), dir, "", []string{"app.py"})
	if err == nil || !strings.Contains(err.Error(), "ast-grep could not complete the scan: Error: boom at") || strings.Contains(err.Error(), "second line") {
		t.Fatalf("Scan error = %v, want ast-grep's first stderr line only", err)
	}
	if strings.Contains(err.Error(), os.TempDir()) || strings.Contains(err.Error(), dir) {
		t.Errorf("error exposes an absolute path: %v", err)
	}
}

// countingAstGrep puts an ast-grep on PATH that logs each subcommand it runs and then runs the real one.
// It returns the log; read it after the code under test has run.
func countingAstGrep(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("ast-grep")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	write(t, filepath.Join(bin, "ast-grep"), "#!/bin/sh\necho \"$1\" >> '"+log+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "ast-grep"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return log
}

// One scan and one comment-extraction run serve all files, keeping subprocess counts independent of file count.
// The property is the number of ast-grep runs, so the test counts them and does not time them.
func TestScanThreeThousandFilesIsOneScanAndOneRun(t *testing.T) {
	log := countingAstGrep(t)
	rs := loadGood(t)
	if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := make([]string, 3000)
	for i := range files {
		files[i] = fmt.Sprintf("pkg%d/mod%d.py", i%50, i)
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(files[i])), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, files[i]), "x = []\ny = 1  # june: ignore[LST01] kept\n")
	}
	ctx := context.Background()
	got, err := rs.Scan(ctx, dir, "", files)
	if err != nil {
		t.Fatalf("scanning %d files: %v", len(files), err)
	}
	if len(got.Matches) != len(files) || len(got.OptOuts) != len(files) {
		t.Fatalf("got %d matches and %d opt-outs, want %d of each", len(got.Matches), len(got.OptOuts), len(files))
	}
	for i, m := range got.Matches {
		if m.File != files[i] {
			t.Fatalf("match %d is in %s, want results in the order files were given (%s)", i, m.File, files[i])
		}
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	ran := strings.Fields(string(calls))
	slices.Sort(ran)
	if want := []string{"run", "scan"}; !slices.Equal(ran, want) {
		t.Fatalf("ast-grep ran %q for %d files, want exactly one run and one scan %q", ran, len(files), want)
	}
}

// A file keeps its identity however its path looks to ast-grep: dot directories are scanned, a path given
// twice is reported twice, and a name that is not UTF-8 cannot be lost or mistaken for another file.
func TestScanStagesEveryPathFaithfully(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	names := []string{".hidden/.deeper/a.py", "sp ace/q\"uote.py", "plain.py", "plain.py"}
	odd := "bad\xffname.py"
	if err := os.WriteFile(filepath.Join(dir, odd), []byte("x = []\n"), 0o644); err == nil {
		names = append(names, odd)
	}
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(n)), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, n), "x = []\n")
	}
	got, err := rs.Scan(context.Background(), dir, "", names)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, m := range got.Matches {
		have = append(have, m.File)
	}
	if strings.Join(have, "|") != strings.Join(names, "|") {
		t.Fatalf("matches in %q, want one per given path in order %q", have, names)
	}
}

func TestScanRefusesPathsOutsideRoot(t *testing.T) {
	rs := loadGood(t)
	outer := t.TempDir()
	root := filepath.Join(outer, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(outer, "escape.py"), "x = []\n")
	for _, f := range []string{"../escape.py", filepath.Join(outer, "escape.py")} {
		if got, err := rs.Scan(context.Background(), root, "", []string{f}); err == nil || len(got.Matches) != 0 {
			t.Errorf("Scan(%q) = %+v, %v, want a refusal", f, got, err)
		}
	}
}

// A rule's files and ignores are matched against the real path of each scanned file, relative to the scanned root.
func TestScanAppliesRulePathFilters(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "PATH01.yml"), "id: PATH01\nlanguage: python\nseverity: error\nmessage: 'Fix: no lists'\nfiles: ['src/**']\nignores: ['src/legacy/**']\nrule:\n  kind: list\n")
	write(t, filepath.Join(dir, "rule-tests", "PATH01-test.yml"), "id: PATH01\nvalid: ['x = 1']\ninvalid: ['x = [1]']\n")
	rs, faults := rules.Load(context.Background(), dir)
	if rs == nil {
		t.Fatalf("Load: %v", faults)
	}
	src := t.TempDir()
	files := []string{"src/a.py", "src/legacy/b.py", "tests/c.py", "vendor/src/d.py", "e.py"}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Join(src, filepath.Dir(f)), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(src, f), "x = [1]\n")
	}
	got, err := rs.Scan(context.Background(), src, "", files)
	if err != nil {
		t.Fatal(err)
	}
	var hit []string
	for _, m := range got.Matches {
		hit = append(hit, m.File)
	}
	if want := []string{"src/a.py"}; !slices.Equal(hit, want) {
		t.Errorf("matched files = %v, want %v", hit, want)
	}
}

// A rule key june does not honour must fail verification, so nothing is dropped silently.
func TestLoadRefusesRuleKeysJuneIgnores(t *testing.T) {
	tests := []struct{ name, extra, wantCause string }{
		{"fix", "fix: x = ()\n", `the key "fix", which june does not use`},
		{"labels", "labels:\n  x: {style: primary}\n", `the key "labels"`},
		{"metadata", "metadata:\n  a: 1\n", `the key "metadata"`},
		{"bad glob", "files: ['[unclosed']\n", "not a valid glob"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "LST01.yml"), "id: LST01\nlanguage: python\nseverity: error\nmessage: 'Fix: no lists'\nrule:\n  kind: list\n"+tt.extra)
			write(t, filepath.Join(dir, "rule-tests", "LST01-test.yml"), "id: LST01\nvalid: ['x = 1']\ninvalid: ['x = [1]']\n")
			rs, faults := rules.Load(context.Background(), dir)
			if rs != nil || len(faults) != 1 || !strings.Contains(faults[0].Cause, tt.wantCause) {
				t.Fatalf("Load = %v, %+v, want one fault containing %q", rs, faults, tt.wantCause)
			}
		})
	}
}

// A file that cannot be staged at its own path would be judged by the filters against a stand-in path,
// so a scan with scoped rules refuses it, and an unscoped rule set still scans it.
func TestScanRefusesStandInPathsForScopedRules(t *testing.T) {
	load := func(extra string) *rules.RuleSet {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "SC01.yml"), "id: SC01\nlanguage: python\nseverity: error\nmessage: 'Fix: no lists'\nrule:\n  kind: list\n"+extra)
		write(t, filepath.Join(dir, "rule-tests", "SC01-test.yml"), "id: SC01\nvalid: ['x = 1']\ninvalid: ['x = [1]']\n")
		rs, faults := rules.Load(context.Background(), dir)
		if rs == nil {
			t.Fatalf("Load: %v", faults)
		}
		return rs
	}
	src := t.TempDir()
	// A directory named like the scan configuration takes the path the file needs, so it falls back to a stand-in.
	if err := os.MkdirAll(filepath.Join(src, "sgconfig.yml"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "sgconfig.yml", "x.py"), "x = [1]\n")
	files := []string{"sgconfig.yml/x.py"}
	if _, err := load("ignores: ['vendor/**']\n").Scan(context.Background(), src, "", files); err == nil {
		t.Error("Scan with scoped rules: want a refusal")
	}
	if got, err := load("").Scan(context.Background(), src, "", files); err != nil || len(got.Matches) != 1 {
		t.Errorf("Scan with unscoped rules = %+v, %v, want one match", got.Matches, err)
	}
}

func TestLoadRefusesIDsInTheReservedJuneNamespace(t *testing.T) {
	for _, id := range []string{"june-parse-error", "JUNE-Parse-Error", "june", "JUNE001", "June_x", "june/encoding", "june/parse", "june/opt-out", "junebug"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "r.yml"), "id: \""+id+"\"\nlanguage: python\nseverity: error\nmessage: No lists.\nrule:\n  kind: list\n")
			rs, faults := rules.Load(context.Background(), dir)
			if rs != nil || len(faults) != 1 || pathOf(faults[0]) != "r.yml" || faults[0].Rule != id ||
				!strings.Contains(faults[0].Cause, "reserved") || !strings.Contains(faults[0].Fix, "does not start with june") {
				t.Fatalf("Load = %v, %+v, want one reserved-id fault naming the rule and a Fix, and no rule set", rs, faults)
			}
		})
	}
}

func TestLoadKeepsIDsThatOnlyContainJune(t *testing.T) {
	for _, id := range []string{"MY_JUNE", "PY-june", "ju", "jun"} {
		dir := t.TempDir()
		writeRule(t, dir, "r.yml", id, "x = (1,)")
		if rs, faults := rules.Load(context.Background(), dir); rs == nil || len(faults) != 0 {
			t.Errorf("Load(%q) = %v, %+v, want a rule set: only a leading june is reserved", id, rs, faults)
		}
	}
}

func TestScanReportsSyntaxErrorSpans(t *testing.T) {
	rs := loadGood(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "bad.py"), "x = 1\ndef broken(:\n    return (1,\n")
	write(t, filepath.Join(dir, "ok.py"), "x = []\n")
	got, err := rs.Scan(context.Background(), dir, "", []string{"bad.py", "ok.py"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ParseErrors) != 1 || got.ParseErrors[0].File != "bad.py" || got.ParseErrors[0].From > 2 || got.ParseErrors[0].To < 3 {
		t.Errorf("ParseErrors = %+v, want one span in bad.py covering lines 2-3", got.ParseErrors)
	}
	for _, m := range got.Matches {
		if m.Rule == "june-parse-error" {
			t.Errorf("the built-in rule leaked into Matches: %+v", m)
		}
	}
}

// Python requires a closing parenthesis in function parameters. Parser recovery
// must produce a coverage notice even without an ERROR node; valid empty
// parameters and empty string defaults must remain free of parse warnings.
func TestScanReportsMissingParameterTokens(t *testing.T) {
	rs := loadGood(t)
	for _, tc := range []struct {
		name, source string
		invalid      bool
	}{
		{"incomplete function", "def broken(:\n", true},
		{"function with a body", "def broken(arg:\n    pass\n", true},
		{"async function", "async def broken(:\n    pass\n", true},
		{"empty parameters", "def valid():\n    pass\n", false},
		{"empty string default", "def valid(arg=''):\n    pass\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "function.py"), tc.source)
			got, err := rs.Scan(context.Background(), dir, "", []string{"function.py"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.invalid {
				if len(got.ParseErrors) != 1 || got.ParseErrors[0].File != "function.py" || got.ParseErrors[0].From != 1 {
					t.Errorf("ParseErrors = %+v, want one span starting on line 1 of function.py", got.ParseErrors)
				}
			} else if len(got.ParseErrors) != 0 {
				t.Errorf("ParseErrors = %+v, want none for valid Python", got.ParseErrors)
			}
		})
	}
}

// writeRuleSet lays out a rules directory: files maps a path under dir to its text.
func writeRuleSet(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, path, body)
	}
	return dir
}

const listRule = "id: %s\nlanguage: python\nseverity: error\nmessage: 'Fix: no lists'\n%srule:\n  kind: list\n"

func listRuleFiles(id, extra string) map[string]string {
	return map[string]string{
		id + ".yml":                      fmt.Sprintf(listRule, id, extra),
		"rule-tests/" + id + "-test.yml": "id: " + id + "\nvalid: ['x = (1,)']\ninvalid: ['x = [1]']\n",
	}
}

func TestScanCarriesNoteAndURLOfTheRule(t *testing.T) {
	dir := writeRuleSet(t, listRuleFiles("LST01", "note: |\n  Use a tuple.\n  Lists are mutable.\nurl: https://example.com/LST01\n"))
	rs, faults := rules.Load(context.Background(), dir)
	if rs == nil {
		t.Fatalf("Load: %+v", faults)
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "a.py"), "x = [1]\n")
	got, err := rs.Scan(context.Background(), root, "", []string{"a.py"})
	if err != nil || len(got.Matches) != 1 {
		t.Fatalf("Scan = %+v, %v, want one match", got, err)
	}
	if m := got.Matches[0]; m.Note != "Use a tuple.\nLists are mutable." || m.URL != "https://example.com/LST01" {
		t.Errorf("Note, URL = %q, %q", m.Note, m.URL)
	}
}

func TestScanLeavesNoteAndURLEmptyWhenTheRuleHasNone(t *testing.T) {
	rs := loadGood(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "a.py"), "x = [1]\n")
	got, err := rs.Scan(context.Background(), root, "", []string{"a.py"})
	if err != nil || len(got.Matches) != 1 || got.Matches[0].Note != "" || got.Matches[0].URL != "" {
		t.Fatalf("Scan = %+v, %v, want one match without note or url", got, err)
	}
}

func TestScanAcceptsOptionalMetadataStrings(t *testing.T) {
	for _, tt := range []struct{ name, extra, note, url string }{
		{"empty", "note: ''\nurl: ''\n", "", ""},
		{"whitespace", "note: '  '\nurl: \" \\t\\n \"\n", "", ""},
		{"relative url", "note: ' Use a tuple. '\nurl: docs/rules/LST01\n", "Use a tuple.", "docs/rules/LST01"},
		{"other scheme", "url: file:///docs/LST01\n", "", "file:///docs/LST01"},
		{"alias", "note: &text 'Use a tuple.'\nurl: *text\n", "Use a tuple.", "Use a tuple."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rs, faults := rules.Load(context.Background(), writeRuleSet(t, listRuleFiles("LST01", tt.extra)))
			if rs == nil {
				t.Fatalf("Load = %+v", faults)
			}
			root := t.TempDir()
			write(t, filepath.Join(root, "a.py"), "x = [1]\n")
			got, err := rs.Scan(context.Background(), root, "", []string{"a.py"})
			if err != nil || len(got.Matches) != 1 {
				t.Fatalf("Scan = %+v, %v, want one match", got, err)
			}
			if m := got.Matches[0]; m.Note != tt.note || m.URL != tt.url {
				t.Errorf("Note, URL = %q, %q, want %q, %q", m.Note, m.URL, tt.note, tt.url)
			}
		})
	}
}

func TestLoadRefusesNonStringMetadata(t *testing.T) {
	for _, field := range []string{"note", "url"} {
		for _, value := range []string{"[]", "{}", "123", "true"} {
			t.Run(field+"/"+value, func(t *testing.T) {
				dir := writeRuleSet(t, listRuleFiles("LST01", field+": "+value+"\n"))
				rs, faults := rules.Load(context.Background(), dir)
				if rs != nil || len(faults) != 1 || pathOf(faults[0]) != "LST01.yml" || !strings.Contains(faults[0].Cause, field+" that is not a string") {
					t.Fatalf("Load = %v, %+v, want a fault naming %s", rs, faults, field)
				}
			})
		}
	}
}

// A broken rule elsewhere refuses the run, but a broken example of another rule does not hide the one author is working on.
func TestLoadRuleVerifiesOnlyTheNamedRule(t *testing.T) {
	files := listRuleFiles("LST01", "")
	for name, body := range listRuleFiles("LST02", "") {
		files[name] = body
	}
	files["rule-tests/LST02-test.yml"] = "id: LST02\nvalid: ['x = [1]']\ninvalid: ['x = [1]']\n"
	dir := writeRuleSet(t, files)
	if _, faults := rules.Load(context.Background(), dir); len(faults) == 0 {
		t.Fatal("Load accepted a rule whose example misbehaves")
	}
	rs, faults := rules.LoadRule(context.Background(), "LST01", dir)
	if rs == nil || rs.Rules() != 1 || rs.Examples() != 2 {
		t.Fatalf("LoadRule = %v, %+v, want a set of the one rule", rs, faults)
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "a.py"), "x = [1]\n")
	if got, err := rs.Scan(context.Background(), root, "", []string{"a.py"}); err != nil || len(got.Matches) != 1 || got.Matches[0].Rule != "LST01" {
		t.Fatalf("Scan = %+v, %v, want only LST01", got, err)
	}
	_, faults = rules.LoadRule(context.Background(), "LST02", dir)
	if len(faults) != 1 || faults[0].Rule != "LST02" || pathOf(faults[0]) != "rule-tests/LST02-test.yml" {
		t.Errorf("faults = %+v, want one for the examples of LST02", faults)
	}
}

func TestLoadRuleValidatesUnselectedDefinitions(t *testing.T) {
	for _, tt := range []struct{ name, matcher, extra, utility, cause, path string }{
		{"kind", "kind: no_such_python_kind", "", "", "Kind `no_such_python_kind` is invalid.", "LST02.yml"},
		{"missing utility", "matches: absent", "", "", "not defined", "LST02.yml"},
		{"files glob", "kind: list", "files: ['[unclosed']\n", "", "not a valid glob", "LST02.yml"},
		{"ignores glob", "kind: list", "ignores: ['[unclosed']\n", "", "not a valid glob", "LST02.yml"},
		{"utility", "matches: shared", "", "id: shared\nlanguage: python\nrule:\n  kind: no_such_python_kind\n", "the examples cannot be run", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selected := writeRuleSet(t, listRuleFiles("LST01", ""))
			files := listRuleFiles("LST02", tt.extra)
			files["LST02.yml"] = "id: LST02\nlanguage: python\nseverity: error\nmessage: no lists\nrule:\n  " + tt.matcher + "\n" + tt.extra
			if tt.utility != "" {
				files["utils/shared.yml"] = tt.utility
			}
			rs, faults := rules.LoadRule(context.Background(), "LST01", selected, writeRuleSet(t, files))
			if rs != nil || len(faults) != 1 || pathOf(faults[0]) != tt.path || !strings.Contains(faults[0].Cause, tt.cause) {
				t.Fatalf("LoadRule = %v, %+v, want fault at %s containing %q", rs, faults, tt.path, tt.cause)
			}
			if tt.path != "" && (dirOf(faults[0]) != 1 || faults[0].Rule != "LST02") {
				t.Errorf("fault = %+v, want the unselected rule in the second directory", faults[0])
			}
		})
	}
}

func TestLoadRuleUnknownIDListsTheRulesThereAre(t *testing.T) {
	dir := writeRuleSet(t, listRuleFiles("LST01", ""))
	rs, faults := rules.LoadRule(context.Background(), "NOPE", dir)
	if rs != nil || len(faults) != 1 || faults[0].At != nil || !strings.Contains(faults[0].Cause, "no rule has the id NOPE (rules found: LST01)") {
		t.Errorf("LoadRule = %v, %+v, want one fault naming the known ids", rs, faults)
	}
}

func TestLoadFaultNamesTheExampleNumber(t *testing.T) {
	files := listRuleFiles("LST01", "")
	files["rule-tests/LST01-test.yml"] = "id: LST01\nvalid: ['x = (1,)', 'y = [2]']\ninvalid: ['x = [1]', 'z = (3,)']\n"
	_, faults := rules.Load(context.Background(), writeRuleSet(t, files))
	want := []string{
		`rule LST01 valid example #2 "y = [2]" is reported by the rule`,
		`rule LST01 invalid example #2 "z = (3,)" is not reported by the rule`,
	}
	if len(faults) != 2 {
		t.Fatalf("faults = %+v, want 2", faults)
	}
	for i, f := range faults {
		if f.Cause != want[i] || f.Rule != "LST01" {
			t.Errorf("fault %d = %+v, want cause %q for rule LST01", i, f, want[i])
		}
	}
	for i, list := range []string{"valid", "invalid"} {
		if faults[i].ExampleList != list || faults[i].ExampleIndex != 2 {
			t.Errorf("fault %d example = %q #%d, want %s #2", i, faults[i].ExampleList, faults[i].ExampleIndex, list)
		}
	}
}

func TestLoadNumbersWhitespaceDistinctAndRepeatedExamples(t *testing.T) {
	files := listRuleFiles("LST01", "")
	files["rule-tests/LST01-test.yml"] = `id: LST01
valid:
  - "x = (1,)"
  - "x = [1]"
  - "x  = [1]"
  - " x = [1]"
  - "x = [1] "
  - "x = [1]\n"
  - "x = [1]\n\n"
  - "x = [\n  1]\n"
  - "x = [\n\t1]\n"
  - "x = [\r\n  1]\r\n"
  - "x = [1]"
invalid:
  - "x = [1]"
  - "x = (1,)"
  - "x  = (1,)"
  - "x = (1,)\n"
  - "x = (\n  1,)\n"
  - "x = (1,)"
`
	_, faults := rules.Load(context.Background(), writeRuleSet(t, files))
	want := []string{
		`valid example #2 "x = [1]"`,
		`valid example #3 "x = [1]"`,
		`valid example #4 "x = [1]"`,
		`valid example #5 "x = [1]"`,
		`valid example #6 "x = [1]"`,
		`valid example #7 "x = [1]"`,
		`valid example #8 "x = [ 1]"`,
		`valid example #9 "x = [ 1]"`,
		`valid example #10 "x = [ 1]"`,
		`valid example #11 "x = [1]"`,
		`invalid example #2 "x = (1,)"`,
		`invalid example #3 "x = (1,)"`,
		`invalid example #4 "x = (1,)"`,
		`invalid example #5 "x = ( 1,)"`,
		`invalid example #6 "x = (1,)"`,
	}
	if len(faults) != len(want) {
		t.Fatalf("faults = %+v, want %d", faults, len(want))
	}
	for i, f := range faults {
		if !strings.Contains(f.Cause, want[i]) {
			t.Errorf("fault %d = %+v, want %s", i, f, want[i])
		}
	}
}

func TestLoadSharesUtilityRulesAcrossRules(t *testing.T) {
	files := map[string]string{
		"utils/is-list.yml": "id: is-list\nlanguage: python\nrule:\n  kind: list\n",
	}
	for _, id := range []string{"LST01", "LST02"} {
		files[id+".yml"] = "id: " + id + "\nlanguage: python\nseverity: error\nmessage: 'Fix: no lists'\nrule:\n  matches: is-list\n"
		files["rule-tests/"+id+"-test.yml"] = "id: " + id + "\nvalid: ['x = (1,)']\ninvalid: ['x = [1]']\n"
	}
	rs, faults := rules.Load(context.Background(), writeRuleSet(t, files))
	if rs == nil {
		t.Fatalf("Load: %+v", faults)
	}
	if rs.Rules() != 2 {
		t.Errorf("Rules = %d, want 2: a utility rule is not a rule that is run", rs.Rules())
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "a.py"), "x = [1]\n")
	got, err := rs.Scan(context.Background(), root, "", []string{"a.py"})
	if err != nil || len(got.Matches) != 2 {
		t.Fatalf("Scan = %+v, %v, want one match per rule through the shared utility", got, err)
	}
}

func TestLoadUtilityRuleFaults(t *testing.T) {
	util := "id: is-list\nlanguage: python\nrule:\n  kind: list\n"
	tests := []struct {
		name  string
		utils map[string]string
		cause string
		path  string
	}{
		{"unreadable yaml", map[string]string{"utils/a.yml": "rule: [\n"}, "one valid YAML document", "utils/a.yml"},
		{"no id", map[string]string{"utils/a.yml": "language: python\nrule:\n  kind: list\n"}, "no id", "utils/a.yml"},
		{"unparseable", map[string]string{"utils/a.yml": "id: a\nlanguage: python\nrule:\n  kind: list\n  bogus: 1\n"}, "unknown field `bogus`", ""},
		{"duplicate", map[string]string{"utils/a.yml": util, "utils/b.yml": util}, "utility rule id is-list is duplicated", "utils/b.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := listRuleFiles("LST01", "")
			for name, body := range tt.utils {
				files[name] = body
			}
			rs, faults := rules.Load(context.Background(), writeRuleSet(t, files))
			// ast-grep does not say which utility rule it cannot read, so that fault has no path.
			if rs != nil || len(faults) != 1 || pathOf(faults[0]) != tt.path || !strings.Contains(faults[0].Cause, tt.cause) {
				t.Fatalf("Load = %v, %+v, want one fault at %s containing %q", rs, faults, tt.path, tt.cause)
			}
		})
	}
}

func TestLoadFileAsRulesDirectoryIsNotMissing(t *testing.T) {
	dir := writeRuleSet(t, listRuleFiles("LST01", ""))
	_, faults := rules.Load(context.Background(), filepath.Join(dir, "LST01.yml"))
	if len(faults) != 1 || !strings.Contains(faults[0].Cause, "is a file, not a directory") || !strings.Contains(faults[0].Fix, "not at one rule file") {
		t.Errorf("faults = %+v, want one saying the path is a file", faults)
	}
}

// A fault about ast-grep belongs to no rules directory, so it must not be labelled with one.
func TestLoadEnvironmentFaultsConcernNoDirectory(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, faults := rules.Load(context.Background(), fixture("good"))
	if len(faults) != 1 || faults[0].At != nil {
		t.Errorf("faults = %+v, want one with no directory", faults)
	}
	_, faults = rules.Load(context.Background())
	if len(faults) != 1 || faults[0].At != nil {
		t.Errorf("faults = %+v, want one with no directory", faults)
	}
}

func TestScaffoldWritesARuleThatVerifies(t *testing.T) {
	for _, id := range []string{"MY001", "null", "Null", "NULL", "true", "123"} {
		t.Run(id, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "new", "rules")
			made, fault := rules.Scaffold(dir, id)
			if fault != nil || !slices.Equal(made, []string{id + ".yml", "rule-tests/" + id + "-test.yml"}) {
				t.Fatalf("Scaffold = %v, %+v", made, fault)
			}
			rs, faults := rules.Load(context.Background(), dir)
			if rs == nil || rs.Rules() != 1 || rs.Examples() != 2 {
				t.Fatalf("the scaffold does not verify: %v, %+v", rs, faults)
			}
			root := t.TempDir()
			write(t, filepath.Join(root, "a.py"), "print(1)\n")
			if got, err := rs.Scan(context.Background(), root, "", []string{"a.py"}); err != nil || len(got.Matches) != 1 {
				t.Errorf("Scan = %+v, %v, want the scaffolded rule to find print", got, err)
			}
		})
	}
}

func TestScaffoldNeverOverwrites(t *testing.T) {
	dir := writeRuleSet(t, listRuleFiles("LST01", ""))
	before, err := os.ReadFile(filepath.Join(dir, "LST01.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if made, fault := rules.Scaffold(dir, "LST01"); made != nil || fault == nil || pathOf(*fault) != "LST01.yml" {
		t.Errorf("Scaffold = %v, %+v, want a fault at LST01.yml", made, fault)
	}
	// A leftover examples file alone also blocks, and nothing half-written is left behind.
	orphan := t.TempDir()
	write(t, filepath.Join(orphan, "x"), "")
	if err := os.Mkdir(filepath.Join(orphan, "rule-tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(orphan, "rule-tests", "MY001-test.yml"), "keep")
	if _, fault := rules.Scaffold(orphan, "MY001"); fault == nil || pathOf(*fault) != "rule-tests/MY001-test.yml" {
		t.Errorf("fault = %+v, want one at the examples file", fault)
	}
	if _, err := os.Stat(filepath.Join(orphan, "MY001.yml")); err == nil {
		t.Error("a rule file was written next to an existing examples file")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "LST01.yml"))
	if string(after) != string(before) {
		t.Error("the existing rule was changed")
	}
}

func TestScaffoldRefusesUnusableIDs(t *testing.T) {
	for _, id := range []string{"", "a/b", "../x", "a b", "a: b", "-x", ".", "june-parse-error", "JUNE-Parse-Error", "june", "June001", "JUNE_x", "junebug", "june/new"} {
		dir := t.TempDir()
		if made, fault := rules.Scaffold(dir, id); made != nil || fault == nil {
			t.Errorf("Scaffold(%q) = %v, %+v, want a fault", id, made, fault)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("Scaffold(%q) wrote %d entries", id, len(entries))
		}
	}
	file := filepath.Join(t.TempDir(), "f")
	write(t, file, "")
	if _, fault := rules.Scaffold(file, "MY001"); fault == nil || !strings.Contains(fault.Cause, "is a file") {
		t.Errorf("fault = %+v, want one saying the path is a file", fault)
	}
}

func TestLoadResolvesSeverityAliases(t *testing.T) {
	const examples = "id: SEV02\nvalid:\n  - \"x = (1,)\"\ninvalid:\n  - \"x = [1]\"\n"
	tests := []struct {
		name, value string
		ok          bool
	}{
		{"alias of error", "error", true},
		{"alias of warning", "warning", true},
		{"alias of info", "info", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
				t.Fatal(err)
			}
			// The anchor sits on the note, so severity must follow its alias to reach the scalar.
			// YAML forbids an anchor on an alias, so one hop always reaches the scalar.
			write(t, filepath.Join(dir, "SEV02.yml"), "id: SEV02\nlanguage: python\nnote: &sev "+tt.value+"\nseverity: *sev\nmessage: 'Fix: use a tuple'\nrule:\n  kind: list\n")
			write(t, filepath.Join(dir, "rule-tests", "SEV02-test.yml"), examples)
			rs, faults := rules.Load(context.Background(), dir)
			if tt.ok && (rs == nil || len(faults) != 0) {
				t.Fatalf("Load = %v, %+v, want the rule to load", rs, faults)
			}
			if !tt.ok && (rs != nil || len(faults) != 1 || !strings.Contains(faults[0].Cause, `severity "`+tt.value+`"`)) {
				t.Fatalf("Load = %v, %+v, want a fault naming severity %q", rs, faults, tt.value)
			}
		})
	}
}

func TestLoadRefusesRulesThatCannotFailACheck(t *testing.T) {
	const examples = "id: SEV01\nvalid:\n  - \"x = (1,)\"\ninvalid:\n  - \"x = [1]\"\n"
	tests := []struct {
		name, severity, wantCause string
	}{
		{"missing", "", "has no severity"},
		{"info", "severity: info\n", `severity "info"`},
		{"hint", "severity: hint\n", `severity "hint"`},
		{"off", "severity: off\n", `severity "off"`},
		{"unknown", "severity: fatal\n", `severity "fatal"`},
		{"empty", "severity: \"\"\n", "has no severity"},
		{"null", "severity: null\n", "has no severity"},
		{"mapping", "severity: {level: error}\n", "severity that is not a string"},
		{"sequence", "severity: [error]\n", "severity that is not a string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "rule-tests"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "SEV01.yml"), "id: SEV01\nlanguage: python\n"+tt.severity+"message: 'Fix: use a tuple'\nrule:\n  kind: list\n")
			write(t, filepath.Join(dir, "rule-tests", "SEV01-test.yml"), examples)
			rs, faults := rules.Load(context.Background(), dir)
			if rs != nil || len(faults) != 1 {
				t.Fatalf("Load = %v, %+v, want one fault", rs, faults)
			}
			f := faults[0]
			if pathOf(f) != "SEV01.yml" || f.Rule != "SEV01" || !strings.Contains(f.Cause, "SEV01") || !strings.Contains(f.Cause, tt.wantCause) || !strings.Contains(f.Fix, "severity to error") || !strings.Contains(f.Fix, "warning") {
				t.Errorf("fault = %+v, want path SEV01.yml, a cause naming the rule and containing %q, and a fix naming error and warning", f, tt.wantCause)
			}
		})
	}
}

// pathOf is where in its rules directory f sits, empty when f concerns no directory or the directory itself.
func pathOf(f rules.Fault) string {
	if f.At == nil {
		return ""
	}
	return f.At.Path
}

// dirOf is the index of the rules directory f concerns, or -1 when it concerns none.
func dirOf(f rules.Fault) int {
	if f.At == nil {
		return -1
	}
	return f.At.Dir
}

func TestZeroFaultConcernsNoDirectory(t *testing.T) {
	if f := (rules.Fault{Cause: "c", Fix: "f"}); f.At != nil || dirOf(f) != -1 {
		t.Errorf("zero-location fault = %+v, want no directory", f)
	}
}
