package imports_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/imports"
)

const (
	cycFile  = "kind: cycles\n"
	cycUnits = "kind: cycles\namong: app/{module}/\n"
)

func mustParseCycles(t *testing.T, doc string) *imports.CycleRule {
	t.Helper()
	r, bad := imports.ParseCycles([]byte(doc))
	if bad != nil {
		t.Fatalf("ParseCycles refused the rule: rule ID %s. Fix: %s\n%s", bad.Cause, bad.Fix, doc)
	}
	return r
}

// link is a statement of file that resolves to the targets.
func link(file string, targets ...string) imports.Link {
	return imports.Link{Statement: plain(file), Targets: targets}
}

// cyclesOf is the cycles the statement of file lies on, in a repository whose statements are links.
func cyclesOf(t *testing.T, doc, file string, links ...imports.Link) []string {
	t.Helper()
	g := mustParseCycles(t, doc).Graph(links)
	for _, l := range links {
		if l.Statement.File == file {
			return g.Cycles(l.Statement, l.Targets)
		}
	}
	t.Fatalf("no link for %s", file)
	return nil
}

func TestTwoFilesThatImportEachOtherAreACycle(t *testing.T) {
	t.Parallel()
	a, b := "app/payments/service.py", "app/orders/service.py"
	got := cyclesOf(t, cycFile, a, link(a, b), link(b, a))
	if want := []string{a + " -> " + b + " -> " + a}; !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestThreeFilesInACircleAreOneCycleFromEachStatement(t *testing.T) {
	t.Parallel()
	a, b, c := "a.py", "b.py", "c.py"
	links := []imports.Link{link(a, b), link(b, c), link(c, a)}
	for file, want := range map[string]string{a: "a.py -> b.py -> c.py -> a.py", b: "b.py -> c.py -> a.py -> b.py", c: "c.py -> a.py -> b.py -> c.py"} {
		if got := cyclesOf(t, cycFile, file, links...); !slices.Equal(got, []string{want}) {
			t.Errorf("cycles of %s = %v, want %v", file, got, want)
		}
	}
}

func TestAnEdgeOffTheCycleIsNotOnIt(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("a.py", "b.py"), link("b.py", "a.py"), link("c.py", "a.py"), link("a.py", "d.py")}
	if got := cyclesOf(t, cycFile, "c.py", links...); got != nil {
		t.Errorf("an importer of a cycle = %v, want none", got)
	}
	// a.py has two statements; the one to d.py is not on a cycle, but the one to b.py is.
	g := mustParseCycles(t, cycFile).Graph(links)
	if got := g.Cycles(plain("a.py"), []string{"d.py"}); got != nil {
		t.Errorf("the edge to a file that imports nothing back = %v, want none", got)
	}
	if got, want := g.Cycles(plain("a.py"), []string{"b.py", "d.py"}), []string{"a.py -> b.py -> a.py"}; !slices.Equal(got, want) {
		t.Errorf("a statement with one edge on a cycle = %v, want %v", got, want)
	}
}

func TestASecondEdgeInsideACycleIsOnIt(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("a.py", "b.py"), link("b.py", "a.py"), link("a.py", "b.py")}
	if got, want := cyclesOf(t, cycFile, "a.py", links...), []string{"a.py -> b.py -> a.py"}; !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestAFileImportingItselfIsNoCycle(t *testing.T) {
	t.Parallel()
	if got := cyclesOf(t, cycFile, "a.py", link("a.py", "a.py")); got != nil {
		t.Errorf("a file importing itself = %v, want none", got)
	}
}

func TestTheCycleIsTheShortestWayBack(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("a.py", "b.py"), link("b.py", "c.py"), link("b.py", "d.py"), link("c.py", "e.py"), link("e.py", "a.py"), link("d.py", "a.py")}
	if got, want := cyclesOf(t, cycFile, "a.py", links...), []string{"a.py -> b.py -> d.py -> a.py"}; !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestSeveralEdgesOnCyclesListEachOnce(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("a.py", "b.py", "c.py"), link("b.py", "a.py"), link("c.py", "a.py")}
	want := []string{"a.py -> b.py -> a.py", "a.py -> c.py -> a.py"}
	if got := cyclesOf(t, cycFile, "a.py", links...); !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestUnitsAreTheNodes(t *testing.T) {
	t.Parallel()
	a, b := "app/payments/service.py", "app/orders/service.py"
	// Two different files of each unit: no file-level cycle, but the units import each other.
	links := []imports.Link{link(a, "app/orders/models.py"), link(b, "app/payments/models.py")}
	if got := cyclesOf(t, cycFile, a, links...); got != nil {
		t.Errorf("file level = %v, want none", got)
	}
	if got, want := cyclesOf(t, cycUnits, a, links...), []string{"app/payments -> app/orders -> app/payments"}; !slices.Equal(got, want) {
		t.Errorf("unit level = %v, want %v", got, want)
	}
}

func TestEdgesInsideOneUnitAreNotEdges(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("app/orders/routes.py", "app/orders/service.py"), link("app/orders/service.py", "app/orders/routes.py")}
	if got := cyclesOf(t, cycUnits, "app/orders/routes.py", links...); got != nil {
		t.Errorf("a cycle inside one unit = %v, want none", got)
	}
	if got := cyclesOf(t, cycFile, "app/orders/routes.py", links...); len(got) != 1 {
		t.Errorf("the same files at file level = %v, want one cycle", got)
	}
}

func TestTheSameUnitNameUnderAnotherCaptureIsAnotherNode(t *testing.T) {
	t.Parallel()
	doc := "kind: cycles\namong: \"{area}/{module}/\"\n"
	links := []imports.Link{link("app/orders/a.py", "lib/orders/a.py"), link("lib/orders/a.py", "app/orders/a.py")}
	if got, want := cyclesOf(t, doc, "app/orders/a.py", links...), []string{"app/orders -> lib/orders -> app/orders"}; !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestFilesOutsideEveryUnitAreNoNodes(t *testing.T) {
	t.Parallel()
	links := []imports.Link{link("app/main.py", "app/orders/routes.py"), link("app/orders/routes.py", "app/main.py")}
	if got := cyclesOf(t, cycUnits, "app/orders/routes.py", links...); got != nil {
		t.Errorf("a cycle through a file outside the units = %v, want none", got)
	}
}

func TestIgnoresRemoveTheEdgesOfTheirImporterOrTarget(t *testing.T) {
	t.Parallel()
	doc := "kind: cycles\nignores: [tests/**, app/core/**]\n"
	// orders -> core -> payments -> orders closes through core; ignoring core breaks it.
	links := []imports.Link{link("app/orders/a.py", "app/core/x.py"), link("app/core/x.py", "app/payments/a.py"), link("app/payments/a.py", "app/orders/a.py")}
	if got := cyclesOf(t, cycFile, "app/orders/a.py", links...); len(got) != 1 {
		t.Fatalf("without ignores = %v, want one cycle", got)
	}
	if got := cyclesOf(t, doc, "app/orders/a.py", links...); got != nil {
		t.Errorf("through an ignored file = %v, want none", got)
	}
	// An ignored importer is not judged either, though its edges would close a cycle.
	pair := []imports.Link{link("tests/test_a.py", "app/a.py"), link("app/a.py", "tests/test_a.py")}
	if got := cyclesOf(t, doc, "tests/test_a.py", pair...); got != nil {
		t.Errorf("an ignored importer = %v, want none", got)
	}
}

func TestSkippedStatementsAreNotEdges(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		skip string
		mark func(*imports.Statement)
	}{
		"type_checking":  {"type_checking", func(s *imports.Statement) { s.TypeChecking = true }},
		"function_local": {"function_local", func(s *imports.Statement) { s.Local = true }},
		"conditional":    {"conditional", func(s *imports.Statement) { s.Conditional = true }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			back := imports.Link{Statement: plain("b.py"), Targets: []string{"a.py"}}
			tc.mark(&back.Statement)
			links := []imports.Link{link("a.py", "b.py"), back}
			if got := cyclesOf(t, cycFile, "a.py", links...); len(got) != 1 {
				t.Errorf("without skip = %v, want one cycle", got)
			}
			if got := cyclesOf(t, "kind: cycles\nskip: ["+tc.skip+"]\n", "a.py", links...); got != nil {
				t.Errorf("with skip: [%s] = %v, want none", tc.skip, got)
			}
			// The statement that is skipped is itself not judged.
			g := mustParseCycles(t, "kind: cycles\nskip: ["+tc.skip+"]\n").Graph(links)
			if got := g.Cycles(back.Statement, back.Targets); got != nil {
				t.Errorf("the skipped statement = %v, want none", got)
			}
		})
	}
}

func TestACycleThroughAnInitReExport(t *testing.T) {
	t.Parallel()
	// orders/__init__ re-exports from service; service imports the package back for a name.
	links := []imports.Link{link("app/orders/__init__.py", "app/orders/service.py"), link("app/orders/service.py", "app/orders/__init__.py")}
	if got, want := cyclesOf(t, cycFile, "app/orders/service.py", links...), []string{"app/orders/service.py -> app/orders/__init__.py -> app/orders/service.py"}; !slices.Equal(got, want) {
		t.Errorf("cycles = %v, want %v", got, want)
	}
}

func TestACycleIsFoundInALargeChain(t *testing.T) {
	t.Parallel()
	var links []imports.Link
	const n = 200000
	name := func(i int) string {
		return "m" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "/" + itoa(i) + ".py"
	}
	for i := range n {
		links = append(links, link(name(i), name((i+1)%n)))
	}
	if got := cyclesOf(t, cycFile, name(0), links...); len(got) != 1 {
		t.Errorf("cycles = %d, want the one ring", len(got))
	}
}

func TestCycleMembershipDoesNotEnumerateReturnPaths(t *testing.T) {
	const n = 10000
	var links []imports.Link
	for i := range n {
		links = append(links, link("m"+itoa(i)+".py", "m"+itoa((i+1)%n)+".py"))
	}
	g := mustParseCycles(t, cycFile).Graph(links)
	st, targets := plain("m0.py"), []string{"m1.py"}
	allocations := testing.AllocsPerRun(1, func() {
		if !g.HasCycle(st, targets) {
			t.Fatal("the edge m0.py -> m1.py must lie on the ring")
		}
	})
	if allocations > 32 {
		t.Errorf("cycle membership allocated %g objects, want at most 32 regardless of the %d-node return path", allocations, n)
	}
	if g.HasCycle(st, []string{"absent.py"}) || g.HasCycle(st, []string{"m0.py"}) {
		t.Error("an unresolved edge or self import must not lie on a cycle")
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func TestParseCyclesRefusesByName(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ doc, cause string }{
		"among is a glob":              {"among: app/**\n", "among"},
		"among has a star":             {"among: app/*/\n", "among"},
		"among is a list":              {"among: [app/{module}/]\n", "among"},
		"among is empty":               {"among: \"\"\n", "among"},
		"among starts with a slash":    {"among: /app/{module}/\n", "among"},
		"among has a dot segment":      {"among: app/../{module}/\n", "among"},
		"capture is part of a segment": {"among: app/x{module}/\n", "whole-segment"},
		"capture is twice":             {"among: \"{a}/{a}/\"\n", "twice"},
		"among has no capture":         {"among: app/orders/\n", "capture"},
		"ignores is not a list":        {"ignores: tests\n", "ignores"},
		"ignores is empty":             {"ignores: []\n", "ignores"},
		"ignores has a capture":        {"ignores: [\"app/{m}/\"]\n", "ignores"},
		"skip is unknown":              {"skip: [never]\n", "skip"},
		"skip is empty":                {"skip: []\n", "skip"},
		"from":                         {"from: app/**\n", "from"},
		"forbid":                       {"forbid: [app/infra/]\n", "forbid"},
		"allow":                        {"allow: [app/core/**]\n", "allow"},
		"match":                        {"match: app/{module}/\n", "match"},
		"public":                       {"public: [__init__.py]\n", "public"},
		"two of the imports-only keys": {"from: app/**\nforbid: [x/]\n", "from"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, bad := imports.ParseCycles([]byte("kind: cycles\n" + tc.doc))
			if r != nil || bad == nil {
				t.Fatalf("ParseCycles = %v, %v, want a refusal", r, bad)
			}
			if bad.Fix == "" || !strings.Contains(bad.Cause+bad.Fix, tc.cause) {
				t.Errorf("refusal = %+v, want it to name %q and carry a fix", bad, tc.cause)
			}
		})
	}
}

func TestParseCyclesAcceptsTheDocumentedRule(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		cycFile,
		cycUnits,
		"kind: cycles\namong: app/{module}\nignores: [tests/**, app/core/**]\nskip: [type_checking, function_local, conditional]\n",
		"kind: cycles\namong: \"src/{pkg}/{module}/\"\n",
	} {
		mustParseCycles(t, doc)
	}
}
