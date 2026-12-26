package rules_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/rules"
)

const layerRule = `id: LAYER01
kind: imports
severity: error
message: "A service must not import its routes. Fix: move what both need into models.py."
note: Services sit below routes.
url: https://example.com/layers
from: app/{module}/service.py
forbid: ["app/{module}/routes.py"]
`

const layerExamples = `id: LAYER01
valid:
  - files:
      app/orders/routes.py: "from . import service"
      app/orders/service.py: "from .models import Order"
      app/orders/models.py: ""
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .routes import router"
    reports: [app/orders/service.py:1]
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from app.orders import routes"
`

func layerFiles() map[string]string {
	return map[string]string{"LAYER01.yml": layerRule, "rule-tests/LAYER01-test.yml": layerExamples}
}

func faultsOf(t *testing.T, files map[string]string) []rules.Fault {
	t.Helper()
	rs, faults := loadDir(t, files)
	if len(faults) == 0 || rs != nil {
		t.Fatalf("Load = %v, %v, want faults and no rule set", rs, faults)
	}
	return faults
}

func TestLoadImportsRuleCountsItAndItsExamples(t *testing.T) {
	rs, faults := loadDir(t, layerFiles())
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 1 || rs.Examples() != 3 || !rs.HasImports() || rs.HasStructure() {
		t.Errorf("Rules, Examples, HasImports, HasStructure = %d, %d, %v, %v, want 1, 3, true, false", rs.Rules(), rs.Examples(), rs.HasImports(), rs.HasStructure())
	}
}

func TestLoadImportsRuleBesideOrdinaryAndStructureRules(t *testing.T) {
	files := layerFiles()
	files["STRUCT01.yml"], files["rule-tests/STRUCT01-test.yml"] = moduleRule, moduleExamples
	files["LST01.yml"], files["rule-tests/LST01-test.yml"] = readFixture(t, "good/LST01.yml"), readFixture(t, "good/rule-tests/LST01-test.yml")
	rs, faults := loadDir(t, files)
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, want a rule set", faults)
	}
	if rs.Rules() != 3 || rs.Examples() != 7 || !rs.HasImports() || !rs.HasStructure() {
		t.Errorf("Rules, Examples = %d, %d, want 3, 7 with both kinds present", rs.Rules(), rs.Examples())
	}
}

func TestLoadRefusesTheKeyOfALaterSliceByName(t *testing.T) {
	for _, key := range []string{"among"} {
		files := layerFiles()
		files["LAYER01.yml"] = layerRule + key + ": app/{module}/\n"
		faults := faultsOf(t, files)
		want := "rule LAYER01 has the key \"" + key + "\", which an imports rule does not read in this release"
		if len(faults) != 1 || faults[0].Cause != want || faults[0].Rule != "LAYER01" || faults[0].Fix == "" {
			t.Errorf("%s: faults = %+v, want one with the cause %q", key, faults, want)
		}
	}
}

func TestLoadRefusesAnUnknownKeyOfAnImportsRuleByName(t *testing.T) {
	files := layerFiles()
	files["LAYER01.yml"] = layerRule + "forbidden: [x]\nlanguage: python\n"
	faults := faultsOf(t, files)
	if len(faults) != 1 || !strings.Contains(faults[0].Cause, `the key "forbidden" and the key "language", which june does not use`) {
		t.Errorf("faults = %+v, want the unknown keys named", faults)
	}
}

func TestLoadRefusesAMalformedImportsRuleByName(t *testing.T) {
	cases := []struct{ name, rule, cause string }{
		{"no from", strings.Replace(layerRule, "from: app/{module}/service.py\n", "", 1), "rule LAYER01 has neither from nor match, so it names no importing files"},
		{"neither forbid nor allow", strings.Replace(layerRule, "forbid: [\"app/{module}/routes.py\"]\n", "", 1), "rule LAYER01 has neither forbid nor allow, so it judges nothing"},
		{"a capture from does not bind", strings.Replace(layerRule, "app/{module}/routes.py", "app/{other}/routes.py", 1), "rule LAYER01 has a forbid entry \"app/{other}/routes.py\" that uses the capture {other}, which from does not capture"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := layerFiles()
			files["LAYER01.yml"] = c.rule
			faults := faultsOf(t, files)
			if len(faults) != 1 || faults[0].Cause != c.cause || faults[0].Fix == "" || faults[0].Rule != "LAYER01" {
				t.Errorf("faults = %+v, want one with the cause %q and a fix", faults, c.cause)
			}
		})
	}
}

func TestLoadRefusesAnImportsRuleWithoutBothKindsOfExamples(t *testing.T) {
	files := layerFiles()
	files["rule-tests/LAYER01-test.yml"] = "id: LAYER01\nvalid:\n  - files: {app/a.py: \"\"}\n"
	if f := faultsOf(t, files); f[0].Cause != "rule LAYER01 needs both valid and invalid examples" {
		t.Errorf("fault = %+v", f[0])
	}
	delete(files, "rule-tests/LAYER01-test.yml")
	if f := faultsOf(t, files); f[0].Cause != "rule LAYER01 has no examples" {
		t.Errorf("fault = %+v", f[0])
	}
}

func TestLoadRefusesMalformedImportsExamples(t *testing.T) {
	cases := []struct{ name, examples, cause string }{
		{"a path that is not a .py file", "valid:\n  - files: {app/README.md: \"\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has the path "app/README.md", which is not a clean .py path relative to the repository root`},
		{"an unclean path", "valid:\n  - files: {app/../a.py: \"\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has the path "app/../a.py", which is not a clean .py path relative to the repository root`},
		{"an absolute path", "valid:\n  - files: {/app/a.py: \"\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has the path "/app/a.py", which is not a clean .py path relative to the repository root`},
		{"a source that is not a string", "valid:\n  - files: {app/a.py: 1}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has a source for "app/a.py" that is not a string`},
		{"a null source", "valid:\n  - files: {app/a.py: }\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has a source for "app/a.py" that is not a string`},
		{"no files", "valid:\n  - {}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has no files map`},
		{"files that is a list", "valid:\n  - files: [app/a.py]\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has no files map`},
		{"an example that is a list of paths", "valid:\n  - [app/a.py]\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has no files map`},
		{"a path twice", "valid:\n  - files: {app/a.py: \"\", app/a.py: \"x\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 lists the path "app/a.py" twice`},
		{"a reports entry that is not path:line", "valid:\n  - files: {app/a.py: \"\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n    reports: [app/a.py]\n",
			`rule LAYER01 invalid example #1 has a reports entry "app/a.py" that is not path:line`},
		{"a reports line of zero", "valid:\n  - files: {app/a.py: \"\"}\ninvalid:\n  - files: {app/a.py: \"\"}\n    reports: [\"app/a.py:0\"]\n",
			`rule LAYER01 invalid example #1 has a reports entry "app/a.py:0" that is not path:line`},
		{"reports on a valid example", "valid:\n  - files: {app/a.py: \"\"}\n    reports: [\"app/a.py:1\"]\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has the key "reports", which only an invalid example reads`},
		{"an unknown key", "valid:\n  - files: {app/a.py: \"\"}\n    file: x\ninvalid:\n  - files: {app/a.py: \"\"}\n",
			`rule LAYER01 valid example #1 has the key "file", which june does not read`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := layerFiles()
			files["rule-tests/LAYER01-test.yml"] = "id: LAYER01\n" + c.examples
			faults := faultsOf(t, files)
			if !strings.Contains(faults[0].Cause, c.cause) || faults[0].Fix == "" || faults[0].At == nil || faults[0].At.Path != "rule-tests/LAYER01-test.yml" {
				t.Errorf("fault = %+v, want a cause containing %q and a fix at the examples file", faults[0], c.cause)
			}
		})
	}
}

func TestLoadNamesEveryMisbehavingImportsExample(t *testing.T) {
	examples := `id: LAYER01
valid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .models import Order"
      app/orders/models.py: ""
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .routes import router"
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .routes import router"
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .models import Order"
      app/orders/models.py: ""
`
	files := layerFiles()
	files["rule-tests/LAYER01-test.yml"] = examples
	faults := faultsOf(t, files)
	if len(faults) != 2 {
		t.Fatalf("faults = %+v, want one per misbehaving example", faults)
	}
	wantValid := "rule LAYER01 valid example #2 (app/orders/routes.py, app/orders/service.py) is reported by the rule (app/orders/service.py:1 imports app/orders/routes.py)"
	wantInvalid := "rule LAYER01 invalid example #2 (app/orders/models.py, app/orders/routes.py, app/orders/service.py) is not reported by the rule"
	if faults[0].Cause != wantValid || faults[0].ExampleList != "valid" || faults[0].ExampleIndex != 2 {
		t.Errorf("fault 1 = %+v, want %q", faults[0], wantValid)
	}
	if faults[1].Cause != wantInvalid || faults[1].ExampleList != "invalid" || faults[1].ExampleIndex != 2 {
		t.Errorf("fault 2 = %+v, want %q", faults[1], wantInvalid)
	}
	for _, f := range faults {
		if f.At == nil || f.At.Path != "rule-tests/LAYER01-test.yml" || f.Rule != "LAYER01" || f.Fix == "" {
			t.Errorf("fault %+v lacks its place, rule or fix", f)
		}
	}
}

func TestLoadRefusesAnInvalidExampleWhoseReportsDisagree(t *testing.T) {
	examples := `id: LAYER01
valid:
  - files: {app/orders/service.py: ""}
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "x = 1\nfrom .routes import router"
    reports: [app/orders/service.py:1]
`
	files := layerFiles()
	files["rule-tests/LAYER01-test.yml"] = examples
	faults := faultsOf(t, files)
	want := "rule LAYER01 invalid example #1 (app/orders/routes.py, app/orders/service.py) is reported at app/orders/service.py:2, but its reports names app/orders/service.py:1"
	if len(faults) != 1 || faults[0].Cause != want || faults[0].ExampleIndex != 1 {
		t.Errorf("faults = %+v, want %q", faults, want)
	}
}

func TestLoadAcceptsReportsInAnyOrderAcrossLineDigits(t *testing.T) {
	service := `x = 1\nfrom .routes import a\n` + strings.Repeat(`x = 1\n`, 7) + `from .routes import b`
	examples := `id: LAYER01
valid:
  - files: {app/orders/service.py: ""}
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "` + service + `"
    reports: [app/orders/service.py:2, app/orders/service.py:10]
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "` + service + `"
    reports: [app/orders/service.py:10, app/orders/service.py:2]
`
	files := layerFiles()
	files["rule-tests/LAYER01-test.yml"] = examples
	if rs, faults := loadDir(t, files); len(faults) != 0 || rs == nil {
		t.Errorf("Load = %v, %+v, want the reports of lines 2 and 10 accepted in either order", rs, faults)
	}
}

func TestLoadResolvesEachExampleInItsOwnRepository(t *testing.T) {
	examples := `id: LAYER01
valid:
  - files: {app/orders/service.py: "from .routes import router"}
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .routes import router"
    reports: [app/orders/service.py:1]
`
	files := layerFiles()
	files["rule-tests/LAYER01-test.yml"] = examples
	if rs, faults := loadDir(t, files); len(faults) != 0 || rs == nil {
		t.Errorf("Load = %v, %+v, want the valid example to see no routes.py of the invalid one", rs, faults)
	}
}

func TestLoadRuleVerifiesOnlyTheNamedImportsRule(t *testing.T) {
	files := layerFiles()
	files["LAYER02.yml"] = strings.NewReplacer("LAYER01", "LAYER02").Replace(layerRule)
	files["rule-tests/LAYER02-test.yml"] = "id: LAYER02\nvalid:\n  - files: {app/orders/service.py: \"from .routes import x\", app/orders/routes.py: \"\"}\ninvalid:\n  - files: {app/orders/service.py: \"\"}\n"
	if _, faults := loadDir(t, files); len(faults) != 2 {
		t.Fatalf("Load faults = %+v, want the two misbehaving examples of LAYER02", faults)
	}
	rs, faults := rules.LoadRule(context.Background(), "LAYER01", rulesDir(t, files))
	if len(faults) != 0 || rs == nil || rs.Rules() != 1 || !rs.HasImports() {
		t.Errorf("LoadRule = %v, %v, want a set of LAYER01 alone", rs, faults)
	}
}

// tree writes files under a new directory and returns it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, body)
	}
	return dir
}

const domainRule = `id: DOM01
kind: imports
severity: error
message: "Domain must not import infra. Fix: depend on a protocol."
from: app/domain/**
forbid: [app/infra/]
`

// domainSet loads the domain rule, with the extra lines added to the rule and the examples every rule needs.
func domainSet(t *testing.T, extra string) *rules.RuleSet {
	t.Helper()
	files := map[string]string{
		"DOM01.yml": domainRule + extra,
		"rule-tests/DOM01-test.yml": `id: DOM01
valid:
  - files: {app/domain/a.py: "x = 1", app/infra/db.py: ""}
invalid:
  - files: {app/domain/a.py: "import app.infra.db", app/infra/db.py: ""}
`,
	}
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	return rs
}

var infraTree = []string{"app/infra/__init__.py", "app/infra/db.py", "app/domain/a.py", "app/domain/b.py", "app/domain/__init__.py"}

// lines runs the rule set over one domain file holding source and reports the lines it flags, each as line:col.
func lines(t *testing.T, rs *rules.RuleSet, source string) []string {
	t.Helper()
	root := tree(t, map[string]string{"app/domain/a.py": source})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/domain/a.py"}, Tree: infraTree})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range res.Matches {
		if m.File != "app/domain/a.py" || m.Rule != "DOM01" {
			t.Errorf("match %+v is not DOM01 on app/domain/a.py", m)
		}
		got = append(got, strconv.Itoa(m.Line)+":"+strconv.Itoa(m.Col))
	}
	return got
}

func TestImportsExtractsEveryStatementForm(t *testing.T) {
	rs := domainSet(t, "")
	cases := []struct {
		name, source string
		want         []string
	}{
		{"absolute plain import", "import app.infra.db\n", []string{"1:1"}},
		{"plain import with an alias", "import app.infra.db as d\n", []string{"1:1"}},
		{"several names in one import", "import os, app.infra.db as d, sys\n", []string{"1:1"}},
		{"from import of a submodule", "from app.infra import db\n", []string{"1:1"}},
		{"from import of a name", "from app.infra.db import Session as S, other\n", []string{"1:1"}},
		{"from import of a package attribute", "from app.infra import connect\n", []string{"1:1"}},
		{"star import", "from app.infra.db import *\n", []string{"1:1"}},
		{"parenthesised names with a comment", "from app.infra import (\n    connect,  # why\n    db,\n)\n", []string{"1:1"}},
		{"a backslash continuation", "from \\\n    app.infra import db\n", []string{"1:1"}},
		{"a relative import", "from ..infra import db\n", []string{"1:1"}},
		{"a relative import of the package", "from .. import infra\n", []string{"1:1"}},
		{"a relative import that stays in the domain", "from . import b\n", nil},
		{"several statements", "import os\n\nimport app.infra.db\nfrom . import b\nfrom ..infra import db\n", []string{"3:1", "5:1"}},
		{"two statements on one line", "import os; import app.infra.db\n", []string{"1:12"}},
		{"an indented statement", "def f():\n    import app.infra.db\n", []string{"2:5"}},
		{"external imports", "import os\nimport fastapi\nfrom typing import Any\n", nil},
		{"a statement in a comment or a string", "# import app.infra.db\ns = 'import app.infra.db'\n", nil},
		{"an ast-grep suppression comment hides nothing", "# ast-grep-ignore\nimport app.infra.db  # ast-grep-ignore\n", []string{"2:1"}},
		{"an empty file", "", nil},
		{"a syntax error leaves the rest readable", "def (:\nimport app.infra.db\n", []string{"2:1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := lines(t, rs, c.source); !slices.Equal(got, c.want) {
				t.Errorf("flagged = %v, want %v for\n%s", got, c.want, c.source)
			}
		})
	}
}

func TestImportsSkipFlagsFollowTheSyntaxOfTheStatement(t *testing.T) {
	const typing = "if TYPE_CHECKING:\n    import app.infra.db\nelse:\n    import app.infra.db as d\n"
	cases := []struct {
		name, skip, source string
		want               []string
	}{
		{"no skip judges every import", "", typing, []string{"2:5", "4:5"}},
		{"type_checking skips the TYPE_CHECKING body only", "skip: [type_checking]\n", typing, []string{"4:5"}},
		{"type_checking through typing", "skip: [type_checking]\n", "import typing\nif typing.TYPE_CHECKING:\n    import app.infra.db\n", nil},
		{"type_checking judges the body of a negated test", "skip: [type_checking]\n", "if not TYPE_CHECKING:\n    import app.infra.db\n", []string{"2:5"}},
		{"type_checking judges an unrelated if", "skip: [type_checking]\n", "if DEBUG:\n    import app.infra.db\n", []string{"2:5"}},
		{"type_checking skips a same-line suite", "skip: [type_checking]\n", "if TYPE_CHECKING: import app.infra.db\n", nil},
		{"type_checking skips a same-line suite through typing", "skip: [type_checking]\n", "import typing\nif typing.TYPE_CHECKING: import app.infra.db\n", nil},
		{"type_checking skips the body of an elif TYPE_CHECKING", "skip: [type_checking]\n", "if DEBUG:\n    pass\nelif TYPE_CHECKING:\n    import app.infra.db\n", nil},
		{"type_checking skips a same-line elif suite", "skip: [type_checking]\n", "if DEBUG:\n    pass\nelif TYPE_CHECKING: import app.infra.db\n", nil},
		{"type_checking judges the else after an elif TYPE_CHECKING", "skip: [type_checking]\n", "if DEBUG:\n    pass\nelif TYPE_CHECKING:\n    pass\nelse:\n    import app.infra.db\n", []string{"6:5"}},
		{"type_checking judges the other branches around an elif TYPE_CHECKING", "skip: [type_checking]\n", "if DEBUG:\n    import app.infra.db\nelif TYPE_CHECKING:\n    import app.infra.db as t\nelif OTHER:\n    import app.infra.db as o\n", []string{"2:5", "6:5"}},
		{"type_checking judges a same-line suite of a negated test", "skip: [type_checking]\n", "if not TYPE_CHECKING: import app.infra.db\n", []string{"1:23"}},
		{"type_checking judges the body of a negated elif", "skip: [type_checking]\n", "if DEBUG:\n    pass\nelif not TYPE_CHECKING:\n    import app.infra.db\n", []string{"4:5"}},
		{"type_checking judges a same-line else", "skip: [type_checking]\n", "if TYPE_CHECKING: pass\nelse: import app.infra.db\n", []string{"2:7"}},
		{"type_checking reaches a nested statement", "skip: [type_checking]\n", "if TYPE_CHECKING:\n    try:\n        import app.infra.db\n    except ImportError:\n        pass\n", nil},
		{"function_local skips a function body", "skip: [function_local]\n", "def f():\n    import app.infra.db\nimport app.infra.db as top\n", []string{"3:1"}},
		{"function_local skips an async function and a method", "skip: [function_local]\n", "async def f():\n    import app.infra.db\nclass C:\n    def m(self):\n        import app.infra.db\n", nil},
		{"function_local skips a class body", "skip: [function_local]\n", "class C:\n    import app.infra.db\n", nil},
		{"function_local judges a module-level import", "skip: [function_local]\n", "import app.infra.db\n", []string{"1:1"}},
		{"conditional skips a try", "skip: [conditional]\n", "try:\n    import app.infra.db\nexcept ImportError:\n    import app.infra.db as d\nimport app.infra.db as top\n", []string{"5:1"}},
		{"conditional skips an if and an else", "skip: [conditional]\n", "if X:\n    import app.infra.db\nelse:\n    import app.infra.db as d\n", nil},
		{"conditional skips TYPE_CHECKING bodies too", "skip: [conditional]\n", typing, nil},
		{"every skip together", "skip: [type_checking, function_local, conditional]\n", "def f():\n    import app.infra.db\nif X:\n    import app.infra.db\nimport app.infra.db as top\n", []string{"5:1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := lines(t, domainSet(t, c.skip), c.source); !slices.Equal(got, c.want) {
				t.Errorf("flagged = %v, want %v for\n%s", got, c.want, c.source)
			}
		})
	}
}

func TestImportsMatchCarriesTheWordsOfTheFinding(t *testing.T) {
	rs := domainSet(t, "note: Keep the core pure.\nurl: https://example.com/dom\n")
	root := tree(t, map[string]string{"app/domain/a.py": "from app.infra import db, connect\nimport os\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/domain/a.py"}, Tree: infraTree})
	if err != nil || len(res.Matches) != 1 {
		t.Fatalf("Imports = %+v, %v, want one match", res, err)
	}
	m := res.Matches[0]
	if m.Msg != "imports app/infra/__init__.py, app/infra/db.py. Domain must not import infra. Fix: depend on a protocol." || !m.Fails || m.Note != "Keep the core pure." || m.URL != "https://example.com/dom" {
		t.Errorf("match = %+v", m)
	}
	if want := "Domain must not import infra. Fix: depend on a protocol.\x00app/infra/__init__.py\napp/infra/db.py"; m.Authored != want {
		t.Errorf("Authored = %q, want %q", m.Authored, want)
	}
	if want := []rules.Position{{File: "app/domain/a.py", Line: 1}, {File: "app/domain/a.py", Line: 2}}; !slices.Equal(res.Judged, want) {
		t.Errorf("Judged = %v, want every statement of a judged file: %v", res.Judged, want)
	}
}

func TestImportsJudgesByRepositoryPathWhenRunBelowTheRoot(t *testing.T) {
	files := map[string]string{
		"SVC01.yml":                 "id: SVC01\nkind: imports\nseverity: error\nmessage: no.\nfrom: svc/app/domain/**\nforbid: [svc/app/infra/]\n",
		"rule-tests/SVC01-test.yml": "id: SVC01\nvalid:\n  - files: {svc/app/domain/a.py: \"x = 1\"}\ninvalid:\n  - files: {svc/app/domain/a.py: \"from ..infra import db\", svc/app/infra/db.py: \"\"}\n",
	}
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	root := tree(t, map[string]string{"app/domain/a.py": "from ..infra import db\n"})
	req := rules.ImportsRequest{Root: root, At: "svc/", Files: []string{"app/domain/a.py"}, Tree: []string{"svc/app/infra/db.py", "svc/app/domain/a.py"}}
	res, err := rs.Imports(context.Background(), req)
	if err != nil || len(res.Matches) != 1 || res.Matches[0].File != "app/domain/a.py" || res.Matches[0].Msg != "imports svc/app/infra/db.py. no." {
		t.Fatalf("Imports = %+v, %v, want one match on the working-directory path naming the repository path", res, err)
	}
	req.At = ""
	if res, err = rs.Imports(context.Background(), req); err != nil || len(res.Matches) != 0 || len(res.Judged) != 0 {
		t.Errorf("Imports without the prefix = %+v, %v, want nothing: app/domain/a.py is not below svc", res, err)
	}
}

func TestImportsLeavesFilesNoRuleJudgesUnread(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/a.py": "import app.infra.db\n", "app/other.py": "import app.infra.db\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/other.py", "app/domain/a.py", "README.md"}, Tree: infraTree})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].File != "app/domain/a.py" {
		t.Errorf("Imports = %+v, %v, want one match in the domain file", res, err)
	}
}

func TestImportsSkipsAFileThatIsNotReadableAsText(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/a.py": "import app.infra.db\n"})
	if err := os.WriteFile(filepath.Join(root, "app/domain/b.py"), []byte("import app.infra.db\n\xff\xfe"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/domain/a.py", "app/domain/b.py"}, Tree: infraTree})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].File != "app/domain/a.py" {
		t.Errorf("Imports = %+v, %v, want the readable file judged and the other left to the encoding notice", res, err)
	}
}

func TestImportsReportsAnUnreadableFileAsAnError(t *testing.T) {
	rs := domainSet(t, "")
	_, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: t.TempDir(), Files: []string{"app/domain/a.py"}, Tree: infraTree})
	var read *rules.ReadError
	if !errors.As(err, &read) || read.File != "app/domain/a.py" {
		t.Errorf("err = %v, want a ReadError for the missing file", err)
	}
}

func TestImportsNamesTheRootsThatResolveNothing(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/a.py": "import app.infra.db\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/domain/a.py"}, Tree: infraTree, Roots: []string{"srcs", "."}})
	if err != nil || !slices.Equal(res.EmptyRoots, []string{"srcs"}) {
		t.Errorf("EmptyRoots = %v, %v, want [srcs]", res.EmptyRoots, err)
	}
}

func TestImportsNamesWhereAnUnresolvedImportWouldResolve(t *testing.T) {
	files := map[string]string{
		"SRC01.yml":                 "id: SRC01\nkind: imports\nseverity: error\nmessage: no.\nfrom: src/app/domain/**\nforbid: [src/app/infra/]\n",
		"rule-tests/SRC01-test.yml": "id: SRC01\nvalid:\n  - files: {src/app/domain/a.py: \"x = 1\"}\ninvalid:\n  - files: {src/app/domain/a.py: \"from ..infra import db\", src/app/infra/db.py: \"\"}\n",
	}
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	root := tree(t, map[string]string{"src/app/domain/a.py": "import app.infra.db\nimport os\n"})
	req := rules.ImportsRequest{Root: root, Files: []string{"src/app/domain/a.py"}, Tree: []string{"src/app/infra/db.py", "src/app/domain/a.py"}}
	res, err := rs.Imports(context.Background(), req)
	want := []rules.Missed{{Position: rules.Position{File: "src/app/domain/a.py", Line: 1}, Dirs: []string{"src"}}}
	if err != nil || !slices.EqualFunc(res.Missed, want, func(a, b rules.Missed) bool { return a.Position == b.Position && slices.Equal(a.Dirs, b.Dirs) }) {
		t.Errorf("Missed = %+v, %v, want %+v", res.Missed, err, want)
	}
	if len(res.Matches) != 0 {
		t.Errorf("Matches = %+v, want none: src is not a root, so nothing resolved", res.Matches)
	}
	req.Roots = []string{"src"}
	if res, err = rs.Imports(context.Background(), req); err != nil || len(res.Missed) != 0 || len(res.Matches) != 1 {
		t.Errorf("with the root set: Imports = %+v, %v, want the finding and no hint", res, err)
	}
}

const apiRule = `id: API01
kind: imports
severity: error
message: "Import another module only through its package or service.py. Fix: import from app.<module> or app.<module>.service, or export the name there."
note: Modules talk through their public API.
match: "app/{module}/"
public: [__init__.py, service.py]
ignores: [tests/**, app/main.py, app/core/**]
`

const apiExamples = `id: API01
valid:
  - files:
      app/orders/routes.py: "from . import service\nfrom .models import Order"
      app/orders/service.py: ""
      app/orders/models.py: ""
  - files:
      app/orders/routes.py: "from app.payments import create_payment\nfrom app.payments.service import charge"
      app/payments/__init__.py: ""
      app/payments/service.py: ""
  - files:
      tests/test_orders.py: "from app.orders.models import Order"
      app/orders/models.py: ""
invalid:
  - files:
      app/orders/routes.py: "x = 1\nfrom app.payments.models import Payment"
      app/payments/models.py: ""
    reports: [app/orders/routes.py:2]
  - files:
      app/orders/routes.py: "from app.payments import models"
      app/payments/__init__.py: ""
      app/payments/models.py: ""
`

func apiFiles() map[string]string {
	return map[string]string{"API01.yml": apiRule, "rule-tests/API01-test.yml": apiExamples}
}

func TestLoadBoundaryRuleCountsItAndItsExamples(t *testing.T) {
	rs, faults := loadDir(t, apiFiles())
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 1 || rs.Examples() != 5 || !rs.HasImports() || rs.HasStructure() {
		t.Errorf("Rules, Examples, HasImports, HasStructure = %d, %d, %v, %v, want 1, 5, true, false", rs.Rules(), rs.Examples(), rs.HasImports(), rs.HasStructure())
	}
}

func TestLoadRefusesAMalformedBoundaryRuleByName(t *testing.T) {
	cases := []struct{ name, rule, cause string }{
		{"public without match", strings.Replace(apiRule, "match: \"app/{module}/\"\n", "", 1), "rule API01 has public but no match, so there is no unit for it to describe"},
		{"match without public", strings.Replace(apiRule, "public: [__init__.py, service.py]\n", "", 1), "rule API01 has a match but no public, so it judges nothing"},
		{"match with from", apiRule + "from: app/**\n", "rule API01 has match together with from, which is two forms of one rule"},
		{"match with forbid and allow", apiRule + "forbid: [app/infra/]\nallow: [app/core/]\n", "rule API01 has match together with forbid and allow, which is two forms of one rule"},
		{"an empty public", strings.Replace(apiRule, "public: [__init__.py, service.py]", "public: []", 1), "rule API01 has an empty public, which would do nothing"},
		{"a capture that is not a whole segment", strings.Replace(apiRule, "app/{module}/", "app/x{module}/", 1), "rule API01 has a match \"app/x{module}/\" with a { or } that is not a whole-segment {name} capture"},
		{"an invalid glob", strings.Replace(apiRule, "[__init__.py, service.py]", "[\"[\"]", 1), "rule API01 has a public entry \"[\" that is not a valid glob"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := apiFiles()
			files["API01.yml"] = c.rule
			faults := faultsOf(t, files)
			if len(faults) != 1 || faults[0].Cause != c.cause || faults[0].Fix == "" || faults[0].Rule != "API01" {
				t.Errorf("faults = %+v, want one with the cause %q and a fix", faults, c.cause)
			}
		})
	}
}

func TestLoadNamesEveryMisbehavingBoundaryExample(t *testing.T) {
	examples := `id: API01
valid:
  - files:
      app/orders/routes.py: "from app.payments.models import Payment"
      app/payments/models.py: ""
invalid:
  - files:
      app/orders/routes.py: "from app.payments.service import charge"
      app/payments/service.py: ""
  - files:
      app/orders/routes.py: "x = 1\nfrom app.payments.models import Payment"
      app/payments/models.py: ""
    reports: [app/orders/routes.py:1]
`
	files := apiFiles()
	files["rule-tests/API01-test.yml"] = examples
	faults := faultsOf(t, files)
	if len(faults) != 3 {
		t.Fatalf("faults = %+v, want one per misbehaving example", faults)
	}
	wants := []string{
		"rule API01 valid example #1 (app/orders/routes.py, app/payments/models.py) is reported by the rule (app/orders/routes.py:1 imports app/payments/models.py, outside the public API of app/payments/ (__init__.py, service.py))",
		"rule API01 invalid example #1 (app/orders/routes.py, app/payments/service.py) is not reported by the rule",
		"rule API01 invalid example #2 (app/orders/routes.py, app/payments/models.py) is reported at app/orders/routes.py:2, but its reports names app/orders/routes.py:1",
	}
	for i, want := range wants {
		if faults[i].Cause != want {
			t.Errorf("fault %d = %q, want %q", i+1, faults[i].Cause, want)
		}
	}
}

// boundarySet loads the API01 rule with the extra lines added to the rule.
func boundarySet(t *testing.T, extra string) *rules.RuleSet {
	t.Helper()
	files := apiFiles()
	files["API01.yml"] = apiRule + extra
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	return rs
}

var ordersTree = []string{
	"app/__init__.py", "app/main.py", "app/core/db.py",
	"app/orders/__init__.py", "app/orders/routes.py", "app/orders/service.py", "app/orders/models.py",
	"app/payments/__init__.py", "app/payments/routes.py", "app/payments/service.py", "app/payments/models.py",
	"tests/test_orders.py",
}

func TestImportsBoundaryFindingCarriesTheWordsOfTheRule(t *testing.T) {
	rs := boundarySet(t, "")
	root := tree(t, map[string]string{"app/orders/routes.py": "import os\nfrom app.payments import models, create_payment\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/orders/routes.py"}, Tree: ordersTree})
	if err != nil || len(res.Matches) != 1 {
		t.Fatalf("Imports = %+v, %v, want one match", res, err)
	}
	m := res.Matches[0]
	const msg = "Import another module only through its package or service.py. Fix: import from app.<module> or app.<module>.service, or export the name there."
	want := "imports app/payments/models.py, outside the public API of app/payments/ (__init__.py, service.py). " + msg
	if m.Msg != want || m.Line != 2 || m.Col != 1 || m.Rule != "API01" || !m.Fails || m.Note != "Modules talk through their public API." {
		t.Errorf("match = %+v, want the message %q", m, want)
	}
}

func TestImportsBoundaryJudgesPublicEntriesAndTheirOwnUnit(t *testing.T) {
	rs := boundarySet(t, "")
	cases := []struct {
		name, file, source string
		want               []string
	}{
		{"the package init", "app/orders/routes.py", "from app.payments import create_payment\n", nil},
		{"a public submodule", "app/orders/routes.py", "from app.payments import service\nimport app.payments.service\n", nil},
		{"a non-public submodule by from import", "app/orders/routes.py", "from app.payments import models\n", []string{"1:1"}},
		{"a non-public submodule by dotted import", "app/orders/routes.py", "import app.payments.models as m\n", []string{"1:1"}},
		{"a non-public module by relative import", "app/orders/routes.py", "from ..payments.models import Payment\n", []string{"1:1"}},
		{"the own unit", "app/orders/routes.py", "from . import models\nfrom .service import x\nimport app.orders.models\n", nil},
		{"a sibling instance", "app/orders/__init__.py", "from app.payments.routes import router\n", []string{"1:1"}},
		{"two statements, one offending", "app/orders/routes.py", "from app.payments import service\nfrom app.payments.routes import r\n", []string{"2:1"}},
		{"an external import", "app/orders/routes.py", "import fastapi\nfrom typing import Any\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := tree(t, map[string]string{c.file: c.source})
			res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{c.file}, Tree: ordersTree})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range res.Matches {
				got = append(got, strconv.Itoa(m.Line)+":"+strconv.Itoa(m.Col))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("flagged = %v, want %v for\n%s", got, c.want, c.source)
			}
		})
	}
}

func TestImportsBoundaryIgnoresSpareTestsMainAndCore(t *testing.T) {
	rs := boundarySet(t, "")
	root := tree(t, map[string]string{
		"tests/test_orders.py": "from app.orders.models import Order\n",
		"app/main.py":          "from app.orders.routes import router\n",
		"app/core/db.py":       "from app.orders.models import Order\n",
		"app/orders/routes.py": "from app.core.db import connect\n",
		"scripts/seed.py":      "from app.orders.models import Order\n",
	})
	tr := append([]string{"scripts/seed.py"}, ordersTree...)
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"tests/test_orders.py", "app/main.py", "app/core/db.py", "app/orders/routes.py", "scripts/seed.py"}, Tree: tr})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].File != "scripts/seed.py" {
		t.Errorf("Imports = %+v, %v, want only scripts/seed.py flagged", res.Matches, err)
	}
	if want := []rules.Position{{File: "app/orders/routes.py", Line: 1}, {File: "scripts/seed.py", Line: 1}}; !slices.Equal(res.Judged, want) {
		t.Errorf("Judged = %v, want %v: ignored importers are not judged", res.Judged, want)
	}
}

func TestImportsBoundarySkipWorksAsInEdgeRules(t *testing.T) {
	rs := boundarySet(t, "skip: [type_checking]\n")
	root := tree(t, map[string]string{"app/orders/routes.py": "if TYPE_CHECKING:\n    from app.payments.models import Payment\nfrom app.payments.routes import r\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/orders/routes.py"}, Tree: ordersTree})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].Line != 3 {
		t.Errorf("Imports = %+v, %v, want only line 3", res.Matches, err)
	}
}

func TestImportsBoundaryAndEdgeRulesRunTogether(t *testing.T) {
	files := layerFiles()
	files["API01.yml"], files["rule-tests/API01-test.yml"] = apiRule, apiExamples
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	root := tree(t, map[string]string{"app/orders/service.py": "from app.orders import routes\nfrom app.payments import models\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/orders/service.py"}, Tree: ordersTree})
	if err != nil || len(res.Matches) != 2 || res.Matches[0].Rule != "LAYER01" || res.Matches[1].Rule != "API01" {
		t.Errorf("Imports = %+v, %v, want a LAYER01 finding on line 1 and an API01 finding on line 2", res.Matches, err)
	}
}

// pathChangeAfter is the tree after a change that added app/infra/db.py: a domain file that imports "from app.infra import db"
// resolved to app/infra/__init__.py before, and resolves to app/infra/db.py now.
var (
	pathChangeAfter  = []string{"app/infra/__init__.py", "app/infra/db.py", "app/domain/a.py", "app/domain/b.py", "app/domain/__init__.py"}
	pathChangeBefore = []string{"app/infra/__init__.py", "app/domain/a.py", "app/domain/b.py", "app/domain/__init__.py"}
)

func TestImportsMarksAnEdgeThatAPathChangeCreatedAndReadsTheOtherFiles(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{
		"app/domain/a.py": "from app.infra import db\n",
		"app/domain/b.py": "import os\nfrom app.infra import db\n",
	})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Files: []string{"app/domain/a.py"}, Tree: pathChangeAfter,
		Paths: &rules.PathChange{Before: pathChangeBefore, Others: []string{"app/domain/b.py"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range res.Matches {
		got = append(got, m.File+":"+strconv.Itoa(m.Line)+" created="+strconv.FormatBool(m.Created))
	}
	want := []string{"app/domain/a.py:1 created=true", "app/domain/b.py:2 created=true"}
	if !slices.Equal(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}
	if want := []rules.Position{{File: "app/domain/a.py", Line: 1}, {File: "app/domain/b.py", Line: 2}}; !slices.Equal(res.Created, want) {
		t.Errorf("Created = %v, want %v", res.Created, want)
	}
	if want := []rules.Position{{File: "app/domain/a.py", Line: 1}, {File: "app/domain/b.py", Line: 1}, {File: "app/domain/b.py", Line: 2}}; !slices.Equal(res.Judged, want) {
		t.Errorf("Judged = %v, want every scanned statement for coverage: %v", res.Judged, want)
	}
	if want := []string{"app/domain/a.py", "app/domain/b.py"}; !slices.Equal(res.Expanded, want) {
		t.Errorf("Expanded = %v, want %v", res.Expanded, want)
	}
}

func TestImportsRetainsUnchangedMatchesWithoutMarkingThemCreated(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{
		"app/domain/a.py": "x = 1\n",
		"app/domain/b.py": "import app.infra.db\n", // the same edge before and after: an old violation
	})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Files: []string{"app/domain/a.py"}, Tree: pathChangeAfter,
		Paths: &rules.PathChange{Before: append(slices.Clone(pathChangeBefore), "app/infra/db.py"), Others: []string{"app/domain/b.py"}},
	})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].Created || len(res.Created) != 0 {
		t.Errorf("Imports = %+v, %v, want one existing match and no created edge", res, err)
	}
}

func TestImportsMarksEveryEdgeOfANewPathAsCreated(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/b.py": "import app.infra.db\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Tree: pathChangeAfter,
		Paths: &rules.PathChange{Before: []string{"app/infra/__init__.py", "app/infra/db.py", "app/legacy/b.py"}, Others: []string{"app/domain/b.py"}},
	})
	if err != nil || len(res.Matches) != 1 || !res.Matches[0].Created {
		t.Errorf("Imports = %+v, %v, want one created match, the old violation under the old path included", res, err)
	}
}

func TestImportsWithoutAPathChangeMarksNothingCreated(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/a.py": "from app.infra import db\n", "app/domain/b.py": "import app.infra.db\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{Root: root, Files: []string{"app/domain/a.py"}, Tree: pathChangeAfter})
	if err != nil || len(res.Matches) != 1 || res.Matches[0].Created || len(res.Created) != 0 {
		t.Errorf("Imports = %+v, %v, want one match that is not created", res, err)
	}
}

func TestImportsRetainsMatchesForOptOutCardinality(t *testing.T) {
	rs := domainSet(t, "")
	root := tree(t, map[string]string{"app/domain/a.py": "import app.infra; from app.infra import db  # june: ignore[DOM01] exception\n"})
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Tree: pathChangeAfter,
		Paths: &rules.PathChange{Before: pathChangeBefore, Others: []string{"app/domain/a.py"}},
	})
	if err != nil || len(res.Matches) != 2 {
		t.Fatalf("Imports = %+v, %v, want both matches for line-level opt-out eligibility", res, err)
	}
	if res.Matches[0].Created || !res.Matches[1].Created || res.Matches[0].Line != 1 || res.Matches[1].Line != 1 || res.Matches[0].Col >= res.Matches[1].Col {
		t.Errorf("Matches = %+v, want the existing and created statements on the same line", res.Matches)
	}
}
