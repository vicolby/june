package rules_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/rules"
)

const cycleRule = `id: CYC01
kind: cycles
severity: error
message: "Modules must not import each other in a circle. Fix: move the shared code to app/core."
note: Cycles make import order matter.
url: https://example.com/cycles
among: app/{module}/
ignores: [tests/**, app/core/**]
skip: [type_checking, function_local]
`

const cycleExamples = `id: CYC01
valid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.core import db"
      app/core/db.py: ""
  - files:                       # a cycle through a function-local import is no cycle
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "def f():\n    from app.orders import service"
invalid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
    reports: [app/orders/service.py:1, app/payments/service.py:1]
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "import os\nfrom ..orders import service"
      app/payments/models.py: ""
`

func cycleFiles() map[string]string {
	return map[string]string{"CYC01.yml": cycleRule, "rule-tests/CYC01-test.yml": cycleExamples}
}

func TestLoadCyclesRuleCountsItAndItsExamples(t *testing.T) {
	rs, faults := loadDir(t, cycleFiles())
	if len(faults) != 0 || rs == nil {
		t.Fatalf("Load = %v, %v, want a rule set", rs, faults)
	}
	if rs.Rules() != 1 || rs.Examples() != 4 || !rs.HasImports() || rs.HasStructure() {
		t.Errorf("Rules, Examples, HasImports, HasStructure = %d, %d, %v, %v, want 1, 4, true, false", rs.Rules(), rs.Examples(), rs.HasImports(), rs.HasStructure())
	}
}

func TestLoadCyclesRuleBesideImportsRules(t *testing.T) {
	files := cycleFiles()
	files["LAYER01.yml"], files["rule-tests/LAYER01-test.yml"] = layerRule, layerExamples
	rs, faults := loadDir(t, files)
	if len(faults) != 0 || rs == nil || rs.Rules() != 2 || rs.Examples() != 7 {
		t.Errorf("Load = %v, %+v, want a set of the two rules and 7 examples", rs, faults)
	}
}

func TestLoadRefusesAmongOnAnImportsRuleAndNamesTheKind(t *testing.T) {
	files := layerFiles()
	files["LAYER01.yml"] = layerRule + "among: app/{module}/\n"
	faults := faultsOf(t, files)
	want := `rule LAYER01 has the key "among", which belongs to kind: cycles and not to an imports rule`
	if len(faults) != 1 || faults[0].Cause != want || faults[0].Rule != "LAYER01" || !strings.Contains(faults[0].Fix, "kind: cycles") {
		t.Errorf("faults = %+v, want one with the cause %q", faults, want)
	}
}

func TestLoadRefusesTheKeysOfAnImportsRuleOnACyclesRuleByName(t *testing.T) {
	for _, key := range []string{"from: app/**", "forbid: [app/infra/]", "allow: [app/core/**]", "match: app/{module}/", "public: [__init__.py]"} {
		files := cycleFiles()
		files["CYC01.yml"] = cycleRule + key + "\n"
		faults := faultsOf(t, files)
		name := key[:strings.Index(key, ":")]
		want := `rule CYC01 has "` + name + `", which a cycles rule does not read: they belong to kind: imports`
		if len(faults) != 1 || faults[0].Cause != want || faults[0].Rule != "CYC01" || faults[0].Fix == "" {
			t.Errorf("%s: faults = %+v, want one with the cause %q", key, faults, want)
		}
	}
}

func TestLoadRefusesAnUnknownKeyOfACyclesRuleByName(t *testing.T) {
	files := cycleFiles()
	files["CYC01.yml"] = cycleRule + "depth: 3\n"
	faults := faultsOf(t, files)
	if len(faults) != 1 || faults[0].Cause != `rule CYC01 has the key "depth", which june does not use` || !strings.Contains(faults[0].Fix, "june reads only id, kind, severity, message, note, url, among, ignores, skip") {
		t.Errorf("faults = %+v, want the unknown key named", faults)
	}
}

func TestLoadRefusesAMalformedCyclesRuleByName(t *testing.T) {
	cases := []struct{ name, edit, cause string }{
		{"among is a glob", "among: app/**/", `rule CYC01 has an among "app/**/" that has a glob character in a segment`},
		{"among is part of a segment", "among: app/x{module}/", `rule CYC01 has an among "app/x{module}/" with a { or } that is not a whole-segment {name} capture`},
		{"among has no capture", "among: app/orders/", `rule CYC01 has an among "app/orders/" without a {name} capture`},
		{"among is a list", "among: [\"app/{module}/\"]", `rule CYC01 has an among that is not one directory path`},
		{"skip is unknown", "skip: [never]", `rule CYC01 has a skip value "never"`},
		{"ignores is empty", "ignores: []", `rule CYC01 has an empty ignores`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := cycleFiles()
			key := c.edit[:strings.Index(c.edit, ":")]
			var kept []string
			for _, line := range strings.Split(cycleRule, "\n") {
				if !strings.HasPrefix(line, key+":") {
					kept = append(kept, line)
				}
			}
			files["CYC01.yml"] = strings.Join(kept, "\n") + c.edit + "\n"
			faults := faultsOf(t, files)
			if len(faults) != 1 || !strings.HasPrefix(faults[0].Cause, c.cause) || faults[0].Fix == "" || faults[0].Rule != "CYC01" {
				t.Errorf("faults = %+v, want one with the cause starting %q and a fix", faults, c.cause)
			}
		})
	}
}

func TestLoadRefusesACyclesRuleWithoutBothKindsOfExamples(t *testing.T) {
	files := cycleFiles()
	files["rule-tests/CYC01-test.yml"] = "id: CYC01\nvalid:\n  - files: {app/a.py: \"\"}\n"
	if f := faultsOf(t, files); f[0].Cause != "rule CYC01 needs both valid and invalid examples" {
		t.Errorf("fault = %+v", f[0])
	}
}

func TestLoadNamesEveryMisbehavingCyclesExample(t *testing.T) {
	files := cycleFiles()
	files["rule-tests/CYC01-test.yml"] = `id: CYC01
valid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
invalid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: ""
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
    reports: [app/orders/service.py:1]
`
	faults := faultsOf(t, files)
	want := []string{
		"rule CYC01 valid example #1 (app/orders/service.py, app/payments/service.py) is reported by the rule (app/orders/service.py:1 import cycle app/orders -> app/payments -> app/orders)",
		"rule CYC01 invalid example #1 (app/orders/service.py, app/payments/service.py) is not reported by the rule",
		"rule CYC01 invalid example #2 (app/orders/service.py, app/payments/service.py) is reported at app/orders/service.py:1, app/payments/service.py:1, but its reports names app/orders/service.py:1",
	}
	if len(faults) != len(want) {
		t.Fatalf("faults = %+v, want %d", faults, len(want))
	}
	for i, f := range faults {
		if f.Cause != want[i] || f.Rule != "CYC01" || f.At == nil || f.At.Path != "rule-tests/CYC01-test.yml" {
			t.Errorf("fault %d = %+v, want the cause %q", i+1, f, want[i])
		}
	}
}

// cyclesSet loads CYC01 with the extra lines added after the rule.
func cyclesSet(t *testing.T, rule string) *rules.RuleSet {
	t.Helper()
	files := cycleFiles()
	files["CYC01.yml"] = rule
	if !strings.Contains(rule, "skip:") { // the examples then see function-local imports as edges
		files["rule-tests/CYC01-test.yml"] = strings.Replace(cycleExamples, `      app/payments/service.py: "def f():\n    from app.orders import service"`, `      app/payments/service.py: "from app.core import db"`, 1)
	}
	rs, faults := loadDir(t, files)
	if len(faults) != 0 {
		t.Fatalf("Load = %+v", faults)
	}
	return rs
}

// ring is a small service whose orders and payments modules import each other.
var ringFiles = map[string]string{
	"app/__init__.py":          "",
	"app/orders/__init__.py":   "",
	"app/orders/service.py":    "from app.payments import service\n",
	"app/payments/__init__.py": "",
	"app/payments/service.py":  "import os\nfrom app.orders import service\n",
	"app/core/__init__.py":     "",
	"app/core/db.py":           "from app.orders import service\n",
	"tests/test_orders.py":     "from app.orders import service\n",
}

func names(files map[string]string) []string {
	var out []string
	for name := range files {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func touchedOn(file string, lines ...int) func(string, int) bool {
	return func(f string, line int) bool { return f == file && slices.Contains(lines, line) }
}

func positionsOf(res rules.ImportsScan) []string {
	var got []string
	for _, m := range res.Matches {
		got = append(got, m.File+":"+strconv.Itoa(m.Line)+":"+strconv.Itoa(m.Col)+" created="+strconv.FormatBool(m.Created))
	}
	return got
}

func TestImportsFindsTheStatementsOnACycleWithTheCycleInTheWords(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	root := tree(t, ringFiles)
	rest := func() ([]string, []rules.Skipped, error) {
		return slices.DeleteFunc(names(ringFiles), func(f string) bool { return f == "app/orders/service.py" }), nil, nil
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Files: []string{"app/orders/service.py"}, Tree: names(ringFiles),
		Touched: touchedOn("app/orders/service.py", 1), Rest: rest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := positionsOf(res), []string{"app/orders/service.py:1:1 created=false"}; !slices.Equal(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}
	m := res.Matches[0]
	msg, authored := m.Description()
	if want := "import cycle app/orders -> app/payments -> app/orders. Modules must not import each other in a circle. Fix: move the shared code to app/core."; msg != want || !m.Fails || m.Note != "Cycles make import order matter." || m.URL != "https://example.com/cycles" {
		t.Errorf("match = %+v, want the message %q with the rule's note and url", m, want)
	}
	if want := "Modules must not import each other in a circle. Fix: move the shared code to app/core.\x00app/orders -> app/payments -> app/orders"; authored != want {
		t.Errorf("Authored = %q, want the message and the cycle, never the line: %q", authored, want)
	}
	if res.Graph != 5 {
		t.Errorf("Graph = %d, want the 5 files read: two services and three inits, but not core and tests, which the rule ignores", res.Graph)
	}
}

func TestImportsReadsNoGraphWhenNoImportLineIsTouched(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	root := tree(t, ringFiles)
	called := false
	rest := func() ([]string, []rules.Skipped, error) {
		called = true
		return nil, nil, errors.New("must not be read")
	}
	// Line 1 is the import; the touched line 2 of payments is an import too, so use a file whose touched line is not one.
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: root, Files: []string{"app/payments/service.py"}, Tree: names(ringFiles),
		Touched: touchedOn("app/payments/service.py", 1), Rest: rest,
	})
	if err != nil || called || len(res.Matches) != 0 || res.Graph != 0 {
		t.Errorf("Imports = %+v, %v (graph read: %v), want nothing judged and the rest of the repository unread", res, err, called)
	}
}

func TestCyclesDoNotMaterializeAnUnrelatedLegacyRing(t *testing.T) {
	rs := cyclesSet(t, strings.Replace(cycleRule, "among: app/{module}/\n", "", 1))
	const n = 1024
	files := map[string]string{"added.py": ""}
	var before []string
	for i := range n {
		file := "m" + strconv.Itoa(i) + ".py"
		files[file] = "import m" + strconv.Itoa((i+1)%n) + "\n"
		before = append(before, file)
	}
	root := tree(t, files)
	for _, legacy := range []bool{false, true} {
		t.Run("legacy="+strconv.FormatBool(legacy), func(t *testing.T) {
			res, err := rs.Imports(context.Background(), rules.ImportsRequest{
				Root: root, Files: []string{"added.py"}, Tree: names(files), Legacy: legacy,
				Paths: &rules.PathChange{Before: before, Others: before},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Matches) != 0 || res.Graph != n+1 {
				t.Errorf("matches = %d, graph files = %d, want no retained matches from the %d-file legacy ring", len(res.Matches), res.Graph, n)
			}
		})
	}
}

func TestImportsReadsTheGraphForAnUntouchedFileOnlyWithLegacy(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	root := tree(t, ringFiles)
	rest := func() ([]string, []rules.Skipped, error) {
		return slices.DeleteFunc(names(ringFiles), func(f string) bool { return f == "app/payments/service.py" }), nil, nil
	}
	req := rules.ImportsRequest{Root: root, Files: []string{"app/payments/service.py"}, Tree: names(ringFiles), Touched: touchedOn("app/payments/service.py", 1), Rest: rest}
	res, err := rs.Imports(context.Background(), req)
	if err != nil || len(res.Matches) != 0 {
		t.Fatalf("Imports = %+v, %v, want the untouched cycle unread without legacy", res, err)
	}
	req.Legacy = true
	res, err = rs.Imports(context.Background(), req)
	if got, want := positionsOf(res), []string{"app/payments/service.py:2:1 created=false"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("legacy matches = %v, %v, want %v", got, err, want)
	}
}

func TestImportsDoesNotJudgeAnEdgeOffTheCycle(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	files := map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "x = 1\n",
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: tree(t, files), Files: []string{"app/orders/service.py"}, Tree: names(files), Touched: touchedOn("app/orders/service.py", 1),
		Rest: func() ([]string, []rules.Skipped, error) { return []string{"app/payments/service.py"}, nil, nil },
	})
	if err != nil || len(res.Matches) != 0 || res.Graph != 2 {
		t.Errorf("Imports = %+v, %v, want the graph read and no cycle", res, err)
	}
}

func TestImportsSkipBreaksTheCycle(t *testing.T) {
	files := map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "def f():\n    from app.orders import service\n",
	}
	run := func(rs *rules.RuleSet) rules.ImportsScan {
		res, err := rs.Imports(context.Background(), rules.ImportsRequest{
			Root: tree(t, files), Files: []string{"app/orders/service.py"}, Tree: names(files), Touched: touchedOn("app/orders/service.py", 1),
			Rest: func() ([]string, []rules.Skipped, error) { return []string{"app/payments/service.py"}, nil, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := run(cyclesSet(t, cycleRule)); len(res.Matches) != 0 {
		t.Errorf("with skip: [function_local] = %v, want none", positionsOf(res))
	}
	if res := run(cyclesSet(t, strings.Replace(cycleRule, "skip: [type_checking, function_local]\n", "", 1))); len(res.Matches) != 1 {
		t.Errorf("without skip = %v, want the cycle", positionsOf(res))
	}
}

// helperRing is a file-level cycle that exists only because helpers.py is new: before it, from app.orders import helpers
// resolved to the package init.
func helperRing(t *testing.T) (rules.ImportsRequest, *rules.RuleSet) {
	t.Helper()
	rs := cyclesSet(t, strings.Replace(cycleRule, "among: app/{module}/\n", "", 1))
	files := map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "from app.orders import helpers\n",
		"app/orders/helpers.py":   "from app.orders import service\n",
	}
	after := append(names(files), "app/orders/__init__.py", "app/payments/__init__.py")
	before := []string{"app/orders/__init__.py", "app/orders/service.py", "app/payments/__init__.py", "app/payments/service.py"}
	return rules.ImportsRequest{
		Root: tree(t, files), Files: []string{"app/orders/helpers.py"}, Tree: after, Touched: touchedOn("app/orders/helpers.py", 1),
		Paths: &rules.PathChange{Before: before, Others: []string{"app/orders/service.py", "app/payments/service.py"}},
	}, rs
}

func TestImportsMarksTheEdgesAPathChangeCreatedAndReadsTheWholeGraph(t *testing.T) {
	req, rs := helperRing(t)
	res, err := rs.Imports(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"app/orders/helpers.py:1:1 created=true", "app/payments/service.py:1:1 created=true"}
	if got := positionsOf(res); !slices.Equal(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}
	msg, _ := res.Matches[1].Description()
	if want := "import cycle app/payments/service.py -> app/orders/helpers.py -> app/orders/service.py -> app/payments/service.py. "; !strings.HasPrefix(msg, want) {
		t.Errorf("message = %q, want it to start with %q", msg, want)
	}
	if want := []string{"app/orders/helpers.py", "app/orders/service.py", "app/payments/service.py"}; !slices.Equal(res.Expanded, want) {
		t.Errorf("Expanded = %v, want %v", res.Expanded, want)
	}
	if want := []rules.Position{{File: "app/orders/helpers.py", Line: 1}, {File: "app/payments/service.py", Line: 1}}; !slices.Equal(res.Created, want) {
		t.Errorf("Created = %v, want %v", res.Created, want)
	}
}

func TestImportsRescansOnlyTheOtherFilesWithACreatedCycleEdge(t *testing.T) {
	req, rs := helperRing(t)
	res, err := rs.Imports(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"app/payments/service.py"}; !slices.Equal(res.Rescan, want) {
		t.Errorf("Rescan = %v, want only the other file with a created match, for its opt-outs: %v", res.Rescan, want)
	}
}

func TestImportsRetainsOnlyRelevantOldCycleMatches(t *testing.T) {
	req, rs := helperRing(t)
	req.Paths.Before = append(req.Paths.Before, "app/orders/helpers.py") // the file existed: nothing is created
	res, err := rs.Imports(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := positionsOf(res), []string{"app/orders/helpers.py:1:1 created=false"}; !slices.Equal(got, want) {
		t.Errorf("matches = %v, want only the touched statement: %v", got, want)
	}
}

func TestCyclesRetainsSameLineSiblingsWithoutTheirDescriptions(t *testing.T) {
	rs := cyclesSet(t, strings.Replace(cycleRule, "among: app/{module}/\n", "", 1))
	files := map[string]string{
		"a.py": "import b; import c # june: ignore[CYC01] exception\n",
		"b.py": "import a\n",
		"c.py": "import a # june: ignore[CYC01] exception\n",
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: tree(t, files), Files: []string{"c.py"}, Tree: names(files), Touched: touchedOn("c.py", 1),
		Paths: &rules.PathChange{Before: []string{"a.py", "b.py"}, Others: []string{"a.py", "b.py"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a.py:1:1 created=false", "a.py:1:11 created=true", "c.py:1:1 created=true"}
	if got := positionsOf(res); !slices.Equal(got, want) {
		t.Fatalf("matches = %v, want the created matches and their same-line sibling: %v", got, want)
	}
	if msg, authored := res.Matches[0].Description(); msg != "" || authored != "" {
		t.Errorf("existing sibling description = %q, %q, want no rendered description", msg, authored)
	}
	if msg, _ := res.Matches[1].Description(); !strings.HasPrefix(msg, "import cycle a.py -> c.py -> a.py.") {
		t.Errorf("created match description = %q, want the new cycle", msg)
	}
}

func TestImportsReportsTheFilesTheGraphCouldNotRead(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	files := map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "x = 1\n# \xff\n",
		"app/payments/broken.py":  "x = (\n",
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: tree(t, files), Files: []string{"app/orders/service.py"}, Tree: names(files), Touched: touchedOn("app/orders/service.py", 1),
		Rest: func() ([]string, []rules.Skipped, error) {
			return []string{"app/payments/service.py", "app/payments/broken.py"}, []rules.Skipped{{File: "app/payments/gone.py", Reason: "it is absent from the selected Git snapshot"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var skipped []string
	for _, s := range res.Skipped {
		skipped = append(skipped, s.File)
	}
	slices.Sort(skipped)
	if want := []string{"app/payments/gone.py", "app/payments/service.py"}; !slices.Equal(skipped, want) {
		t.Errorf("Skipped = %v, want %v", skipped, want)
	}
	if len(res.ParseErrors) != 1 || res.ParseErrors[0].File != "app/payments/broken.py" {
		t.Errorf("ParseErrors = %+v, want the syntax error of broken.py", res.ParseErrors)
	}
	if !slices.Contains(res.Expanded, "app/payments/broken.py") || slices.Contains(res.Expanded, "app/payments/service.py") {
		t.Errorf("Expanded = %v, want the readable files of the graph", res.Expanded)
	}
}

func TestImportsIgnoresRemoveTheEdgesOfIgnoredFiles(t *testing.T) {
	rs := cyclesSet(t, cycleRule)
	// orders -> core -> orders is a cycle, but app/core/** is ignored, and so is the test importing orders.
	files := map[string]string{
		"app/orders/service.py": "from app.core import db\n",
		"app/core/db.py":        "from app.orders import service\n",
		"tests/test_orders.py":  "from app.orders import service\n",
	}
	res, err := rs.Imports(context.Background(), rules.ImportsRequest{
		Root: tree(t, files), Files: []string{"app/orders/service.py"}, Tree: names(files), Touched: touchedOn("app/orders/service.py", 1),
		Rest: func() ([]string, []rules.Skipped, error) {
			return []string{"app/core/db.py", "tests/test_orders.py"}, nil, nil
		},
	})
	if err != nil || len(res.Matches) != 0 {
		t.Errorf("Imports = %v, %v, want no cycle through an ignored file", positionsOf(res), err)
	}
}
