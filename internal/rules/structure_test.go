package rules_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/rules"
	"github.com/vicolby/june/internal/structure"
)

const moduleRule = `id: STRUCT01
kind: structure
severity: error
message: "A module has routes.py, schemas.py and service.py. Fix: add the missing file."
note: Modules are the unit of review.
url: https://example.com/layout
match: app/{module}/
require: [routes.py, schemas.py, service.py]
`

const moduleExamples = `id: STRUCT01
valid:
  - [app/a/routes.py, app/a/schemas.py, app/a/service.py]
invalid:
  - [app/a/routes.py, app/a/schemas.py]
`

// rulesDir writes a rules directory from name to body and returns its path.
func rulesDir(t *testing.T, files map[string]string) string {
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

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func loadDir(t *testing.T, files map[string]string) (*rules.RuleSet, []rules.Fault) {
	t.Helper()
	return rules.Load(context.Background(), rulesDir(t, files))
}

func TestLoadStructureRuleCountsItAndItsExamples(t *testing.T) {
	rs, faults := loadDir(t, map[string]string{"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples})
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 1 || rs.Examples() != 2 || !rs.HasStructure() {
		t.Errorf("Rules, Examples, HasStructure = %d, %d, %v, want 1, 2, true", rs.Rules(), rs.Examples(), rs.HasStructure())
	}
}

func TestLoadStructureRuleBesideOrdinaryRules(t *testing.T) {
	files := map[string]string{
		"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples,
		"LST01.yml": readFixture(t, "good/LST01.yml"), "rule-tests/LST01-test.yml": readFixture(t, "good/rule-tests/LST01-test.yml"),
	}
	rs, faults := loadDir(t, files)
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, want a rule set", faults)
	}
	if rs.Rules() != 2 || rs.Examples() != 4 {
		t.Errorf("Rules, Examples = %d, %d, want 2, 4", rs.Rules(), rs.Examples())
	}
}

func TestLoadNamesEveryMisbehavingStructureExample(t *testing.T) {
	examples := `id: STRUCT01
valid:
  - [app/a/routes.py, app/a/schemas.py, app/a/service.py]
  - [app/b/routes.py]
invalid:
  - [app/a/routes.py, app/a/schemas.py, app/a/service.py]
  - [app/c/routes.py]
`
	_, faults := loadDir(t, map[string]string{"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": examples})
	if len(faults) != 2 {
		t.Fatalf("faults = %+v, want 2", faults)
	}
	want := []struct {
		list  string
		index int
		cause string
	}{
		{"valid", 2, `rule STRUCT01 valid example #2 "app/b/routes.py" is reported by the rule (missing app/b/schemas.py)`},
		{"invalid", 1, `rule STRUCT01 invalid example #1 "app/a/routes.py, app/a/schemas.py, app/a/service.py" is not reported by the rule`},
	}
	for i, f := range faults {
		if pathOf(f) != "rule-tests/STRUCT01-test.yml" || f.Rule != "STRUCT01" || f.ExampleList != want[i].list || f.ExampleIndex != want[i].index || f.Cause != want[i].cause {
			t.Errorf("fault %d = %+v, want %+v", i, f, want[i])
		}
		if f.Fix == "" {
			t.Errorf("fault %d has no fix", i)
		}
	}
}

func TestLoadRefusesBadStructureRules(t *testing.T) {
	for name, c := range map[string]struct{ rule, examples, path, cause string }{
		"unknown key":  {moduleRule + "fix: x\n", moduleExamples, "STRUCT01.yml", `the key "fix", which june does not use`},
		"other kind":   {strings.Replace(moduleRule, "structure", "layers", 1), moduleExamples, "STRUCT01.yml", `kind "layers"`},
		"no severity":  {strings.Replace(moduleRule, "severity: error\n", "", 1), moduleExamples, "STRUCT01.yml", "no severity"},
		"no message":   {strings.Replace(moduleRule, "message:", "msg:", 1), moduleExamples, "STRUCT01.yml", "which june does not use"},
		"empty":        {strings.Replace(moduleRule, `message: "A module has routes.py, schemas.py and service.py. Fix: add the missing file."`, `message: " "`, 1), moduleExamples, "STRUCT01.yml", "empty message"},
		"bad schema":   {strings.Replace(moduleRule, "match: app/{module}/", "match: app/*/", 1), moduleExamples, "STRUCT01.yml", "match"},
		"no examples":  {moduleRule, "", "STRUCT01.yml", "no examples"},
		"one sided":    {moduleRule, "id: STRUCT01\nvalid:\n  - [app/a/routes.py]\n", "rule-tests/STRUCT01-test.yml", "both valid and invalid"},
		"snippets":     {moduleRule, "id: STRUCT01\nvalid:\n  - app/a/routes.py\ninvalid:\n  - [app/a/routes.py]\n", "rule-tests/STRUCT01-test.yml", "lists of file paths"},
		"id mismatch":  {moduleRule, strings.Replace(moduleExamples, "STRUCT01", "OTHER", 1), "rule-tests/STRUCT01-test.yml", "examples id"},
		"absolute":     {moduleRule, "id: STRUCT01\nvalid:\n  - [/app/a/routes.py]\ninvalid:\n  - [app/a/routes.py]\n", "rule-tests/STRUCT01-test.yml", "relative"},
		"dotdot":       {moduleRule, "id: STRUCT01\nvalid:\n  - [app/../a/routes.py]\ninvalid:\n  - [app/a/routes.py]\n", "rule-tests/STRUCT01-test.yml", "relative"},
		"bad metadata": {strings.Replace(moduleRule, "note: Modules are the unit of review.", "note: [a]", 1), moduleExamples, "STRUCT01.yml", "note that is not a string"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"STRUCT01.yml": c.rule}
			if c.examples != "" {
				files["rule-tests/STRUCT01-test.yml"] = c.examples
			}
			rs, faults := loadDir(t, files)
			if rs != nil || len(faults) == 0 {
				t.Fatalf("Load = %v, %v, want faults", rs, faults)
			}
			f := faults[0]
			if pathOf(f) != c.path || !strings.Contains(f.Cause, c.cause) || f.Fix == "" {
				t.Errorf("fault = %+v, want path %q and cause containing %q", f, c.path, c.cause)
			}
		})
	}
}

func TestLoadDuplicateStructureRuleIDIsAFault(t *testing.T) {
	dup := strings.Replace(moduleRule, "match: app/{module}/", "match: lib/{module}/", 1)
	files := map[string]string{
		"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples,
		"other.yml": dup,
	}
	rs, faults := loadDir(t, files)
	if rs != nil || len(faults) != 1 || !strings.Contains(faults[0].Cause, "is duplicated") || faults[0].Also == nil {
		t.Fatalf("Load = %v, %+v, want one duplicate fault naming both files", rs, faults)
	}
}

func TestLoadRuleVerifiesOnlyTheNamedStructureRule(t *testing.T) {
	other := strings.Replace(moduleRule, "STRUCT01", "STRUCT02", 1)
	files := map[string]string{
		"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples,
		"STRUCT02.yml": other, "rule-tests/STRUCT02-test.yml": "id: STRUCT02\nvalid: [[app/a/routes.py]]\ninvalid: [[app/a/routes.py]]\n",
		"LST01.yml": readFixture(t, "good/LST01.yml"), "rule-tests/LST01-test.yml": readFixture(t, "good/rule-tests/LST01-test.yml"),
	}
	dir := rulesDir(t, files)
	rs, faults := rules.LoadRule(context.Background(), "STRUCT01", dir)
	if len(faults) != 0 || rs == nil || rs.Rules() != 1 || rs.Examples() != 2 {
		t.Fatalf("LoadRule = %v, %+v, want one rule and its 2 examples", rs, faults)
	}
	if _, faults := rules.LoadRule(context.Background(), "STRUCT02", dir); len(faults) != 1 {
		t.Errorf("LoadRule(STRUCT02) faults = %+v, want its 1 misbehaving example", faults)
	}
}

func TestLoadRuleOfAnOrdinaryRuleBesideStructureRules(t *testing.T) {
	files := map[string]string{
		"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples,
		"LST01.yml": readFixture(t, "good/LST01.yml"), "rule-tests/LST01-test.yml": readFixture(t, "good/rule-tests/LST01-test.yml"),
	}
	rs, faults := rules.LoadRule(context.Background(), "LST01", rulesDir(t, files))
	if len(faults) != 0 || rs == nil || rs.Rules() != 1 || rs.HasStructure() {
		t.Fatalf("LoadRule = %v, %+v, want only LST01", rs, faults)
	}
}

func TestStructureFindingsCarryTheRulesWords(t *testing.T) {
	rs, faults := loadDir(t, map[string]string{"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples})
	if rs == nil {
		t.Fatal(faults)
	}
	got, checked := rs.Structure(structure.NewTree([]string{"app/a/routes.py", "app/old/routes.py"}, nil), structure.Changes{Added: []string{"app/a/routes.py"}})
	if checked != 1 || len(got) != 4 {
		t.Fatalf("checked = %d, findings = %+v, want 1 directory and 4 findings", checked, got)
	}
	f := got[0]
	want := rules.StructureFinding{
		Path: "app/a", Rule: "STRUCT01", Fails: true,
		Msg:      "missing app/a/schemas.py. A module has routes.py, schemas.py and service.py. Fix: add the missing file.",
		Authored: "A module has routes.py, schemas.py and service.py. Fix: add the missing file.\x00app/a/schemas.py",
		Note:     "Modules are the unit of review.", URL: "https://example.com/layout",
	}
	if f != want {
		t.Errorf("first finding =\n%+v\nwant\n%+v", f, want)
	}
	if !got[2].Legacy || got[2].Path != "app/old" {
		t.Errorf("finding 3 = %+v, want the legacy one for app/old", got[2])
	}
}

func TestStructureRulesAreNotWrittenForAstGrep(t *testing.T) {
	rs, faults := loadDir(t, map[string]string{"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples})
	if rs == nil {
		t.Fatal(faults)
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.py"), "x = [1]\n")
	scanned, err := rs.Scan(context.Background(), dir, "", []string{"a.py"})
	if err != nil || len(scanned.Matches) != 0 {
		t.Errorf("Scan = %+v, %v, want no matches and no error", scanned, err)
	}
}

func TestStructureOnlyRulesValidateUtilities(t *testing.T) {
	for _, only := range []string{"", "STRUCT01"} {
		for name, utility := range map[string]string{
			"valid":    "id: helper\nlanguage: python\nrule: {kind: list}\n",
			"language": "id: helper\nlanguage: unsupported\nrule: {kind: list}\n",
			"matcher":  "id: helper\nlanguage: python\nrule: {kind: list, bogus: 1}\n",
		} {
			t.Run(only+"/"+name, func(t *testing.T) {
				dir := rulesDir(t, map[string]string{
					"STRUCT01.yml": moduleRule, "rule-tests/STRUCT01-test.yml": moduleExamples,
					"utils/helper.yml": utility,
				})
				var rs *rules.RuleSet
				var faults []rules.Fault
				if only == "" {
					rs, faults = rules.Load(context.Background(), dir)
				} else {
					rs, faults = rules.LoadRule(context.Background(), only, dir)
				}
				if name != "valid" {
					if rs != nil || len(faults) == 0 {
						t.Fatalf("Load = %v, %+v, want invalid utility refused", rs, faults)
					}
					return
				}
				if rs == nil || len(faults) != 0 {
					t.Fatalf("Load = %v, %+v, want valid utility accepted", rs, faults)
				}
				root := t.TempDir()
				write(t, filepath.Join(root, "a.py"), "x = [1]\n")
				if _, err := rs.Scan(context.Background(), root, "", []string{"a.py"}); err != nil {
					t.Fatalf("verified rule set cannot scan: %v", err)
				}
			})
		}
	}
}

const forbidRule = `id: NOUTILS
kind: structure
severity: error
message: "Name the module after what it holds. Fix: rename it."
forbid: ["utils.py", "helpers.py"]
`

const forbidExamples = `id: NOUTILS
valid:
  - [app/orders/service.py]
invalid:
  - [app/orders/service.py, app/utils.py]
  - [utils.py]
  - [app/orders/helpers.py]
`

func TestLoadForbidRuleWithoutMatchCountsItAndItsExamples(t *testing.T) {
	rs, faults := loadDir(t, map[string]string{"NOUTILS.yml": forbidRule, "rule-tests/NOUTILS-test.yml": forbidExamples})
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 1 || rs.Examples() != 4 || !rs.HasStructure() {
		t.Errorf("Rules, Examples, HasStructure = %d, %d, %v, want 1, 4, true", rs.Rules(), rs.Examples(), rs.HasStructure())
	}
}

func TestLoadNamesTheForbidExampleThatMisbehaves(t *testing.T) {
	examples := "id: NOUTILS\nvalid:\n  - [app/utils.py]\ninvalid:\n  - [app/service.py]\n"
	_, faults := loadDir(t, map[string]string{"NOUTILS.yml": forbidRule, "rule-tests/NOUTILS-test.yml": examples})
	if len(faults) != 2 {
		t.Fatalf("faults = %+v, want 2", faults)
	}
	if want := `rule NOUTILS valid example #1 "app/utils.py" is reported by the rule (forbidden app/utils.py)`; faults[0].Cause != want {
		t.Errorf("fault 0 cause = %q, want %q", faults[0].Cause, want)
	}
	if want := `rule NOUTILS invalid example #1 "app/service.py" is not reported by the rule`; faults[1].Cause != want {
		t.Errorf("fault 1 cause = %q, want %q", faults[1].Cause, want)
	}
}

func TestLoadRefusesBadForbidRulesByName(t *testing.T) {
	for name, c := range map[string]struct{ forbid, cause string }{
		"empty list":      {"forbid: []", "an empty forbid"},
		"not a list":      {"forbid: utils.py", "a forbid that is not a list"},
		"empty entry":     {`forbid: [""]`, `a forbid entry ""`},
		"slash only":      {`forbid: ["/"]`, `a forbid entry "/"`},
		"path with slash": {`forbid: ["a/b.py"]`, `a forbid entry "a/b.py"`},
		"directory":       {`forbid: ["legacy/"]`, `a forbid entry "legacy/"`},
		"wildcard":        {`forbid: ["*_helpers.py"]`, `a forbid entry "*_helpers.py"`},
		"with require":    {"forbid: [utils.py]\nrequire: [a.py]", "require, allow or extra but no match"},
	} {
		t.Run(name, func(t *testing.T) {
			rule := strings.Replace(forbidRule, `forbid: ["utils.py", "helpers.py"]`, c.forbid, 1)
			rs, faults := loadDir(t, map[string]string{"NOUTILS.yml": rule, "rule-tests/NOUTILS-test.yml": forbidExamples})
			if rs != nil || len(faults) == 0 {
				t.Fatalf("Load = %v, %v, want faults", rs, faults)
			}
			if f := faults[0]; pathOf(f) != "NOUTILS.yml" || f.Rule != "NOUTILS" || !strings.Contains(f.Cause, c.cause) || f.Fix == "" {
				t.Errorf("fault = %+v, want path NOUTILS.yml and cause containing %q", f, c.cause)
			}
		})
	}
}

func TestForbidFindingsCarryTheRulesWords(t *testing.T) {
	rs, faults := loadDir(t, map[string]string{"NOUTILS.yml": forbidRule, "rule-tests/NOUTILS-test.yml": forbidExamples})
	if rs == nil {
		t.Fatal(faults)
	}
	tree := structure.NewTree([]string{"app/utils.py", "old/utils.py"}, nil)
	got, checked := rs.Structure(tree, structure.Changes{Added: []string{"app/utils.py"}})
	if checked != 1 || len(got) != 2 {
		t.Fatalf("checked = %d, findings = %+v, want 1 and 2 findings", checked, got)
	}
	want := rules.StructureFinding{
		Path: "app/utils.py", Rule: "NOUTILS", Fails: true,
		Msg:      "forbidden app/utils.py. Name the module after what it holds. Fix: rename it.",
		Authored: "Name the module after what it holds. Fix: rename it.\x00app/utils.py",
	}
	if got[0] != want {
		t.Errorf("first finding =\n%+v\nwant\n%+v", got[0], want)
	}
	if !got[1].Legacy || got[1].Path != "old/utils.py" {
		t.Errorf("second finding = %+v, want the legacy one for old/utils.py", got[1])
	}
}
