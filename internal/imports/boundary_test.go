package imports_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/imports"
)

const api01 = `kind: imports
match: app/{module}/
public: [__init__.py, service.py]
ignores: [tests/**, app/main.py, app/core/**]
`

func TestBoundaryFlagsAnEdgeFromOutsideTheUnitToANonPublicFile(t *testing.T) {
	t.Parallel()
	routes := plain("app/orders/routes.py")
	if got, want := violations(t, api01, routes, "app/payments/models.py"), []string{"app/payments/models.py"}; !slices.Equal(got, want) {
		t.Errorf("a module importing another module's models = %v, want %v", got, want)
	}
	if got := violations(t, api01, routes, "app/payments/service.py", "app/payments/__init__.py"); got != nil {
		t.Errorf("a module importing the public entries of another = %v, want none", got)
	}
}

func TestBoundaryNeverJudgesAnEdgeInsideOneUnitInstance(t *testing.T) {
	t.Parallel()
	if got := violations(t, api01, plain("app/orders/routes.py"), "app/orders/models.py", "app/orders/service.py", "app/orders/sub/deep.py"); got != nil {
		t.Errorf("edges inside app/orders = %v, want none", got)
	}
	if got := violations(t, api01, plain("app/orders/sub/deep.py"), "app/orders/models.py"); got != nil {
		t.Errorf("an importer deeper inside the unit = %v, want none", got)
	}
}

func TestBoundaryCountsSiblingInstancesAsOutsideEachOther(t *testing.T) {
	t.Parallel()
	pkg := plain("app/orders/__init__.py")
	if got, want := violations(t, api01, pkg, "app/payments/models.py"), []string{"app/payments/models.py"}; !slices.Equal(got, want) {
		t.Errorf("app/orders importing app/payments = %v, want %v", got, want)
	}
	if got := violations(t, api01, plain("app/orders/routes.py"), "app/orders/models.py"); got != nil {
		t.Errorf("app/orders/routes.py importing app/orders/models.py = %v, want none", got)
	}
}

func TestBoundaryJudgesImportersOutsideEveryUnit(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nmatch: app/{module}/\npublic: [__init__.py]\n"
	if got, want := violations(t, doc, plain("app/main.py"), "app/orders/routes.py"), []string{"app/orders/routes.py"}; !slices.Equal(got, want) {
		t.Errorf("main importing a module's routes = %v, want %v", got, want)
	}
	if got, want := violations(t, doc, plain("tests/test_orders.py"), "app/orders/routes.py"), []string{"app/orders/routes.py"}; !slices.Equal(got, want) {
		t.Errorf("a test importing a module's routes = %v, want %v", got, want)
	}
}

func TestBoundaryIgnoresSpareTheImporterOrTheTarget(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, target string
		want               bool
	}{
		{"a plain edge", "app/orders/routes.py", "app/payments/models.py", true},
		{"a test as importer", "tests/test_orders.py", "app/orders/models.py", false},
		{"main as importer", "app/main.py", "app/orders/models.py", false},
		{"core as importer", "app/core/db.py", "app/orders/models.py", false},
		{"core as target", "app/orders/routes.py", "app/core/db.py", false},
	}
	for _, c := range cases {
		got := violations(t, api01, plain(c.file), c.target)
		if (got != nil) != c.want {
			t.Errorf("%s: violations = %v, want a violation: %v", c.name, got, c.want)
		}
	}
	if r := mustParse(t, api01); r.Judges("app/main.py") || r.Judges("tests/a.py") || !r.Judges("app/orders/routes.py") || !r.Judges("scripts/seed.py") {
		t.Errorf("Judges must follow ignores alone: every file that is not ignored imports across the boundary")
	}
}

func TestBoundaryDoesNotJudgeTargetsOutsideEveryUnit(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nmatch: app/{module}/\npublic: [__init__.py]\n"
	for _, target := range []string{"app/main.py", "app/__init__.py", "app/orders.py", "lib/util.py"} {
		if got := violations(t, doc, plain("app/orders/routes.py"), target); got != nil {
			t.Errorf("a target %s that is in no unit = %v, want none", target, got)
		}
	}
}

func TestBoundaryResolvesTheInitSemanticsOfAPackageImport(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nmatch: app/{module}/\npublic: [__init__.py]\n"
	// from app.orders import create_order resolves to app/orders/__init__.py, the public entry.
	if got := violations(t, doc, plain("app/payments/routes.py"), "app/orders/__init__.py"); got != nil {
		t.Errorf("an import of the package init = %v, want none", got)
	}
	// from app.orders import service resolves to the submodule, which this rule does not make public.
	if got, want := violations(t, doc, plain("app/payments/routes.py"), "app/orders/service.py"), []string{"app/orders/service.py"}; !slices.Equal(got, want) {
		t.Errorf("an import of a submodule that is not public = %v, want %v", got, want)
	}
}

func TestBoundaryPublicEntriesAreGlobsRelativeToTheUnit(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nmatch: app/{module}/\npublic: [__init__.py, \"api/\", \"*_service.py\", \"schemas/**/*.py\"]\n"
	importer := plain("tests/x.py")
	for _, c := range []struct {
		target string
		bad    bool
	}{
		{"app/orders/__init__.py", false},
		{"app/orders/api/v1/routes.py", false},
		{"app/orders/api/__init__.py", false},
		{"app/orders/order_service.py", false},
		{"app/orders/schemas/a/b.py", false},
		{"app/orders/schemas/a.py", false},
		{"app/orders/sub/order_service.py", true},
		{"app/orders/models.py", true},
		{"app/orders/apis.py", true},
	} {
		got := violations(t, doc, importer, c.target)
		if (got != nil) != c.bad {
			t.Errorf("%s: violations = %v, want a violation: %v", c.target, got, c.bad)
		}
	}
}

func TestBoundaryUnitsCanBeNestedDeeperAndLiteral(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nmatch: \"services/{domain}/{module}/\"\npublic: [__init__.py]\n"
	if got := violations(t, doc, plain("services/shop/orders/a.py"), "services/shop/orders/b.py"); got != nil {
		t.Errorf("the same unit = %v, want none", got)
	}
	if got := violations(t, doc, plain("services/shop/orders/a.py"), "services/shop/payments/b.py"); got == nil {
		t.Errorf("a sibling in the same domain = none, want a violation")
	}
	if got := violations(t, doc, plain("services/shop/orders/a.py"), "services/billing/orders/b.py"); got == nil {
		t.Errorf("the same module name in another domain = none, want a violation")
	}
	if got := violations(t, doc, plain("services/shop/a.py"), "services/shop/orders/b.py"); got == nil {
		t.Errorf("a file between the unit levels importing into a unit = none, want a violation")
	}
	lit := "kind: imports\nmatch: app/billing/\npublic: [__init__.py]\n"
	if got := violations(t, lit, plain("app/orders/a.py"), "app/billing/models.py"); got == nil {
		t.Errorf("a literal unit = none, want a violation")
	}
	if got := violations(t, lit, plain("app/billing/a.py"), "app/billing/models.py"); got != nil {
		t.Errorf("inside a literal unit = %v, want none", got)
	}
	if got := violations(t, lit, plain("app/orders/a.py"), "app/payments/models.py"); got != nil {
		t.Errorf("a target outside a literal unit = %v, want none", got)
	}
}

func TestBoundarySkipAndSelfImportBehaveAsInSliceOne(t *testing.T) {
	t.Parallel()
	doc := api01 + "skip: [type_checking]\n"
	typing := imports.Statement{File: "app/orders/routes.py", TypeChecking: true}
	if got := violations(t, doc, typing, "app/payments/models.py"); got != nil {
		t.Errorf("a skipped TYPE_CHECKING import = %v, want none", got)
	}
	if got := violations(t, doc, plain("app/orders/routes.py"), "app/payments/models.py"); got == nil {
		t.Errorf("the same import without the skip = none, want a violation")
	}
	if got := violations(t, api01, plain("app/orders/models.py"), "app/orders/models.py"); got != nil {
		t.Errorf("a file importing itself = %v, want none", got)
	}
}

func TestBoundaryViolationsAreSortedAndDistinct(t *testing.T) {
	t.Parallel()
	got := violations(t, api01, plain("app/orders/routes.py"), "app/payments/models.py", "app/payments/models.py", "app/billing/models.py")
	if want := []string{"app/billing/models.py", "app/payments/models.py"}; !slices.Equal(got, want) {
		t.Errorf("violations = %v, want %v", got, want)
	}
}

func TestBoundaryReasonNamesTheUnitAndItsPublicEntries(t *testing.T) {
	t.Parallel()
	r := mustParse(t, api01)
	if got, want := r.Reason([]string{"app/payments/models.py"}), "outside the public API of app/payments/ (__init__.py, service.py)"; got != want {
		t.Errorf("Reason = %q, want %q", got, want)
	}
	if got, want := r.Reason([]string{"app/payments/models.py", "app/payments/routes.py", "app/billing/x.py"}), "outside the public API of app/billing/ and app/payments/ (__init__.py, service.py)"; got != want {
		t.Errorf("Reason across units = %q, want %q", got, want)
	}
	if got, want := r.Reason([]string{"app/a/x.py", "app/b/x.py", "app/c/x.py"}), "outside the public API of app/a/, app/b/ and app/c/ (__init__.py, service.py)"; got != want {
		t.Errorf("Reason across three units = %q, want %q", got, want)
	}
	if got := mustParse(t, layer01).Reason([]string{"app/orders/routes.py"}); got != "" {
		t.Errorf("an edge rule has Reason %q, want none", got)
	}
}

func TestBoundaryRefusesAMalformedRule(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, doc, cause string }{
		{"public without match", "public: [__init__.py]\n", "has public but no match"},
		{"public with from", "from: app/**\npublic: [__init__.py]\n", "has public but no match"},
		{"match without public", "match: app/{module}/\n", "has a match but no public"},
		{"match mixed with from", "match: app/{module}/\npublic: [__init__.py]\nfrom: app/**\n", "has match together with from"},
		{"match mixed with forbid", "match: app/{module}/\npublic: [__init__.py]\nforbid: [app/infra/]\n", "has match together with forbid"},
		{"match mixed with allow", "match: app/{module}/\npublic: [__init__.py]\nallow: [app/core/]\n", "has match together with allow"},
		{"match mixed with all three", "match: app/{module}/\npublic: [__init__.py]\nfrom: app/**\nforbid: [a/]\nallow: [b/]\n", "has match together with from, forbid and allow"},
		{"an empty public", "match: app/{module}/\npublic: []\n", "has an empty public"},
		{"public that is not a list", "match: app/{module}/\npublic: __init__.py\n", "has a public that is not a list of path globs"},
		{"a public entry that is not a string", "match: app/{module}/\npublic: [1]\n", "has a public that is not a list of path globs"},
		{"an invalid glob in public", "match: app/{module}/\npublic: [\"[\"]\n", "has a public entry \"[\" that is not a valid glob"},
		{"an absolute glob in public", "match: app/{module}/\npublic: [/__init__.py]\n", "has a public entry \"/__init__.py\" that is not a valid glob"},
		{"a capture in public", "match: app/{module}/\npublic: [\"{module}.py\"]\n", "has a public entry \"{module}.py\" with a { or }"},
		{"a capture segment in public", "match: app/{module}/\npublic: [\"{module}/x.py\"]\n", "has a public entry \"{module}/x.py\" with a { or }"},
		{"a match that is a list", "match: [\"app/{module}/\"]\npublic: [__init__.py]\n", "has a match that is not one directory path"},
		{"a match that is empty", "match: \"\"\npublic: [__init__.py]\n", "has a match that is not one directory path"},
		{"a capture that is not a whole segment", "match: \"app/x{module}/\"\npublic: [__init__.py]\n", "has a match \"app/x{module}/\" with a { or } that is not a whole-segment {name} capture"},
		{"a capture suffix", "match: \"app/{module}_x/\"\npublic: [__init__.py]\n", "has a match \"app/{module}_x/\" with a { or } that is not a whole-segment {name} capture"},
		{"a capture twice", "match: \"app/{m}/{m}/\"\npublic: [__init__.py]\n", "that captures m twice"},
		{"a glob in match", "match: \"app/*/\"\npublic: [__init__.py]\n", "that has a glob character in a segment"},
		{"a double star in match", "match: \"app/**\"\npublic: [__init__.py]\n", "that has a glob character in a segment"},
		{"an absolute match", "match: /app/{module}/\npublic: [__init__.py]\n", "that starts with /"},
		{"a leading dot segment in match", "match: ./app/{module}/\npublic: [__init__.py]\n", "has a match \"./app/{module}/\" that has an empty, . or .. segment"},
		{"a dot segment in match", "match: app/../{module}/\npublic: [__init__.py]\n", "that has an empty, . or .. segment"},
		{"a capture in ignores", "match: app/{m}/\npublic: [__init__.py]\nignores: [\"app/{m}/z.py\"]\n", "has an ignores entry"},
		{"an unknown skip", "match: app/{m}/\npublic: [__init__.py]\nskip: [never]\n", "has a skip value \"never\""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, bad := imports.Parse([]byte("kind: imports\n" + c.doc))
			if bad == nil {
				t.Fatalf("Parse accepted %q: %+v", c.doc, r)
			}
			if !strings.Contains(bad.Cause, c.cause) || bad.Fix == "" {
				t.Errorf("Parse refused with cause %q, fix %q; want a cause containing %q and a fix", bad.Cause, bad.Fix, c.cause)
			}
		})
	}
}

func TestParseAcceptsTheBoundaryForm(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		api01,
		"kind: imports\nmatch: app/{module}/\npublic: [./__init__.py]\n",
		"kind: imports\nmatch: app/orders\npublic: [\"*.py\"]\nskip: [type_checking, function_local, conditional]\n",
		"kind: imports\nmatch: \"{app}/{module}/\"\npublic: [__init__.py, api/]\n",
	} {
		mustParse(t, doc)
	}
}
