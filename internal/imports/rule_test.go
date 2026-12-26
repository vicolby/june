package imports_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/imports"
)

func mustParse(t *testing.T, doc string) *imports.Rule {
	t.Helper()
	r, bad := imports.Parse([]byte(doc))
	if bad != nil {
		t.Fatalf("Parse refused the rule: rule ID %s. Fix: %s\n%s", bad.Cause, bad.Fix, doc)
	}
	return r
}

const layer01 = `kind: imports
from: app/{module}/service.py
forbid: ["app/{module}/routes.py"]
`

const layer02 = `kind: imports
from: app/core/**
allow: [app/core/**]
`

func violations(t *testing.T, doc string, st imports.Statement, targets ...string) []string {
	t.Helper()
	return mustParse(t, doc).Violations(st, targets)
}

func TestForbidJudgesTheCaptureOfTheImporter(t *testing.T) {
	t.Parallel()
	svc := plain("app/orders/service.py")
	if got, want := violations(t, layer01, svc, "app/orders/routes.py"), []string{"app/orders/routes.py"}; !slices.Equal(got, want) {
		t.Errorf("a service importing its routes = %v, want %v", got, want)
	}
	if got := violations(t, layer01, svc, "app/payments/routes.py"); got != nil {
		t.Errorf("a service importing another module's routes = %v, want none", got)
	}
	if got := violations(t, layer01, svc, "app/orders/models.py", "app/core/db.py"); got != nil {
		t.Errorf("a service importing other files = %v, want none", got)
	}
	if got := violations(t, layer01, plain("app/orders/routes.py"), "app/orders/routes.py"); got != nil {
		t.Errorf("a file the rule does not name = %v, want none", got)
	}
}

func TestAllowFlagsEveryOtherInternalTarget(t *testing.T) {
	t.Parallel()
	core := plain("app/core/db.py")
	if got, want := violations(t, layer02, core, "app/orders/models.py"), []string{"app/orders/models.py"}; !slices.Equal(got, want) {
		t.Errorf("core importing a module = %v, want %v", got, want)
	}
	if got := violations(t, layer02, core, "app/core/config.py", "app/core/sub/x.py"); got != nil {
		t.Errorf("core importing core = %v, want none", got)
	}
}

func TestForbidAndAllowTogether(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/core/**\nallow: [app/core/**, app/shared/]\nforbid: [app/core/secrets.py]\n"
	core := plain("app/core/db.py")
	got := violations(t, doc, core, "app/core/secrets.py", "app/shared/x.py", "app/orders/models.py", "app/core/db.py")
	if want := []string{"app/core/secrets.py", "app/orders/models.py"}; !slices.Equal(got, want) {
		t.Errorf("violations = %v, want %v (forbid inside allow, and outside allow)", got, want)
	}
}

func TestTrailingSlashMeansTheDirectoryAndEverythingBelow(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/domain/\nforbid: [app/infra/]\n"
	st := plain("app/domain/deep/model.py")
	if got, want := violations(t, doc, st, "app/infra/db.py", "app/infra/pg/conn.py", "app/infrastructure/x.py"), []string{"app/infra/db.py", "app/infra/pg/conn.py"}; !slices.Equal(got, want) {
		t.Errorf("violations = %v, want %v", got, want)
	}
	if got := violations(t, doc, plain("app/other/x.py"), "app/infra/db.py"); got != nil {
		t.Errorf("an importer outside from = %v, want none", got)
	}
}

func TestGlobsInFromAndTargets(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: \"app/*/models.py\"\nforbid: [\"app/**/routes.py\"]\n"
	if got := violations(t, doc, plain("app/orders/models.py"), "app/orders/v2/routes.py"); len(got) != 1 {
		t.Errorf("a ** target = %v, want one violation", got)
	}
	if got := violations(t, doc, plain("app/orders/v2/models.py"), "app/orders/routes.py"); got != nil {
		t.Errorf("a * importer matching one segment only = %v, want none", got)
	}
}

func TestCapturesBindOneWholeSegment(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/{module}/{layer}/handler.py\nforbid: [\"app/{module}/legacy/{layer}/handler.py\"]\n"
	if got := violations(t, doc, plain("app/orders/v1/handler.py"), "app/orders/legacy/v1/handler.py", "app/orders/legacy/v2/handler.py", "app/payments/legacy/v1/handler.py"); !slices.Equal(got, []string{"app/orders/legacy/v1/handler.py"}) {
		t.Errorf("violations = %v, want only the target that repeats both captures", got)
	}
}

func TestIgnoresSpareTheImporterOrTheTarget(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/**\nforbid: [app/infra/]\nignores: [app/main.py, app/legacy, app/infra/shared.py]\n"
	cases := []struct {
		name, file, target string
		want               bool
	}{
		{"a plain edge", "app/domain/a.py", "app/infra/db.py", true},
		{"an ignored importer", "app/main.py", "app/infra/db.py", false},
		{"below an ignored directory", "app/legacy/old/a.py", "app/infra/db.py", false},
		{"an ignored target", "app/domain/a.py", "app/infra/shared.py", false},
	}
	for _, c := range cases {
		got := violations(t, doc, plain(c.file), c.target)
		if (got != nil) != c.want {
			t.Errorf("%s: violations = %v, want a violation: %v", c.name, got, c.want)
		}
	}
	if r := mustParse(t, doc); r.Judges("app/main.py") || !r.Judges("app/domain/a.py") || r.Judges("tests/a.py") {
		t.Errorf("Judges must follow from and ignores")
	}
}

func TestSkipLeavesOutImportKindsThatAreNotEdges(t *testing.T) {
	t.Parallel()
	base := "kind: imports\nfrom: app/**\nforbid: [app/infra/]\n"
	typing := imports.Statement{File: "app/a.py", TypeChecking: true, Conditional: true}
	local := imports.Statement{File: "app/a.py", Local: true}
	cond := imports.Statement{File: "app/a.py", Conditional: true}
	cases := []struct {
		name string
		skip string
		st   imports.Statement
		want bool // whether the statement is judged
	}{
		{"no skip judges everything", "", typing, true},
		{"type_checking skips a TYPE_CHECKING import", "skip: [type_checking]\n", typing, false},
		{"type_checking judges a plain conditional", "skip: [type_checking]\n", cond, true},
		{"function_local skips a local import", "skip: [function_local]\n", local, false},
		{"function_local judges a module-level import", "skip: [function_local]\n", plain("app/a.py"), true},
		{"conditional skips a try or if import", "skip: [conditional]\n", cond, false},
		{"conditional also skips a TYPE_CHECKING import", "skip: [conditional]\n", typing, false},
		{"several values", "skip: [type_checking, function_local]\n", local, false},
	}
	for _, c := range cases {
		r := mustParse(t, base+c.skip)
		got := r.Violations(c.st, []string{"app/infra/db.py"})
		if (got != nil) != c.want {
			t.Errorf("%s: violations = %v, want judged: %v", c.name, got, c.want)
		}
		if r.Skips(c.st) == c.want {
			t.Errorf("%s: Skips = %v, want %v", c.name, r.Skips(c.st), !c.want)
		}
	}
}

func TestAnImportOfItselfIsNoEdge(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/**\nallow: [app/core/]\n"
	if got := violations(t, doc, plain("app/orders/__init__.py"), "app/orders/__init__.py"); got != nil {
		t.Errorf("violations = %v, want none for a file importing itself", got)
	}
}

func TestViolationsAreSortedAndDistinct(t *testing.T) {
	t.Parallel()
	doc := "kind: imports\nfrom: app/**\nforbid: [app/infra/]\n"
	got := violations(t, doc, plain("app/a.py"), "app/infra/z.py", "app/infra/a.py", "app/infra/z.py")
	if want := []string{"app/infra/a.py", "app/infra/z.py"}; !slices.Equal(got, want) {
		t.Errorf("violations = %v, want %v", got, want)
	}
}

// refusals pair a rule document with the words its refusal must carry. The cause reads after "rule ID ".
func TestParseRefusesAMalformedRule(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, doc, cause string }{
		{"no from", "forbid: [app/infra/]\n", "has no from"},
		{"from that is a list", "from: [app/a.py]\nforbid: [app/b.py]\n", "has a from that is not one path glob"},
		{"from that is empty", "from: \"\"\nforbid: [app/b.py]\n", "has a from that is not one path glob"},
		{"neither forbid nor allow", "from: app/**\n", "has neither forbid nor allow"},
		{"an empty forbid", "from: app/**\nforbid: []\n", "has an empty forbid"},
		{"an empty allow", "from: app/**\nallow: []\n", "has an empty allow"},
		{"an empty ignores", "from: app/**\nforbid: [x/]\nignores: []\n", "has an empty ignores"},
		{"an empty skip", "from: app/**\nforbid: [x/]\nskip: []\n", "has an empty skip"},
		{"forbid that is not a list", "from: app/**\nforbid: app/infra/\n", "has a forbid that is not a list of path globs"},
		{"forbid entry that is not a string", "from: app/**\nforbid: [1]\n", "has a forbid that is not a list of path globs"},
		{"a capture that from does not bind", "from: app/{module}/service.py\nforbid: [\"app/{other}/routes.py\"]\n", "uses the capture {other}, which from does not capture"},
		{"a capture in allow that from does not bind", "from: app/**\nallow: [\"app/{module}/\"]\n", "uses the capture {module}, which from does not capture"},
		{"a capture that is not a whole segment", "from: app/{module}/service.py\nforbid: [\"app/{module}_x/routes.py\"]\n", "with a { or } that is not a whole-segment {name} capture"},
		{"a capture in from that is not a whole segment", "from: app/x{module}/service.py\nforbid: [app/y.py]\n", "has a from \"app/x{module}/service.py\" with a { or } that is not a whole-segment {name} capture"},
		{"a capture twice in from", "from: app/{m}/{m}/x.py\nforbid: [app/y.py]\n", "captures m twice"},
		{"a capture in ignores", "from: app/{m}/x.py\nforbid: [y.py]\nignores: [\"app/{m}/z.py\"]\n", "has an ignores entry"},
		{"an invalid glob in from", "from: \"app/[a\"\nforbid: [x.py]\n", "has a from \"app/[a\" that is not a valid glob"},
		{"an invalid glob in forbid", "from: app/**\nforbid: [\"app/[a\"]\n", "has a forbid entry \"app/[a\" that is not a valid glob"},
		{"an absolute glob", "from: app/**\nforbid: [/app/x.py]\n", "has a forbid entry \"/app/x.py\" that is not a valid glob"},
		{"an invalid glob in ignores", "from: app/**\nforbid: [x.py]\nignores: [\"[\"]\n", "has an ignores entry \"[\" that is not a valid glob"},
		{"an unknown skip value", "from: app/**\nforbid: [x.py]\nskip: [never]\n", "has a skip value \"never\" that is not type_checking, function_local or conditional"},
		{"skip that is not a list", "from: app/**\nforbid: [x.py]\nskip: type_checking\n", "has a skip that is not a list"},
		{"not a mapping", "- from\n", "is not a valid imports rule"},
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

func TestParseAcceptsEveryDocumentedForm(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		layer01, layer02,
		"kind: imports\nfrom: app/{module}/service.py\nforbid: [\"app/{module}/routes.py\", app/infra/]\nallow: [\"app/{module}/\"]\nignores: [tests/**]\nskip: [type_checking, function_local, conditional]\n",
		"kind: imports\nfrom: ./app/domain/\nforbid: [./app/infra/]\n",
	} {
		mustParse(t, doc)
	}
}

func TestKeysAreTheSliceOneVocabulary(t *testing.T) {
	t.Parallel()
	want := []string{"id", "kind", "severity", "message", "note", "url", "from", "forbid", "allow", "ignores", "skip"}
	if !slices.Equal(imports.Keys, want) {
		t.Errorf("Keys = %v, want %v", imports.Keys, want)
	}
	for _, k := range []string{"match", "public", "among"} {
		if !slices.Contains(imports.Later, k) || slices.Contains(imports.Keys, k) {
			t.Errorf("%s must be named as a later-slice key and not accepted", k)
		}
	}
}
