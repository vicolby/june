package check_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

const apiMsg = "Import another module only through its package or service.py. Fix: import from app.<module> or app.<module>.service, or export the name there."

// outside is the text API01 gives for an import of a payments file that is not public.
func outside(targets string) string {
	return "imports " + targets + ", outside the public API of app/payments/ (__init__.py, service.py). " + apiMsg
}

// boundaryRules are the boundary rule of the report on the fastapi layout: other code reaches a module only through its package or service.py.
var boundaryRules = map[string]string{
	".june/rules/API01.yml": `id: API01
kind: imports
severity: error
message: "` + apiMsg + `"
note: Modules talk through their public API.
match: "app/{module}/"
public: [__init__.py, service.py]
ignores: [tests/**, app/main.py, app/core/**]
`,
	".june/rules/rule-tests/API01-test.yml": `id: API01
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
`,
}

// bounded is the service with only the boundary rule, so a module may import another's routes and models only if API01 allows it.
func bounded(t *testing.T, more map[string]string) check.Env {
	t.Helper()
	files := map[string]string{"app/payments/models.py": "x = 1\n"}
	for _, m := range []map[string]string{boundaryRules, service, more} {
		for k, v := range m {
			files[k] = v
		}
	}
	return repo(t, files)
}

func TestAModuleImportingAnotherModulesInternalsFails(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/routes.py", "from . import service\n\nfrom app.payments.models import x\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, "app/orders/routes.py:3:1: API01 "+outside("app/payments/models.py")+"\n  note: Modules talk through their public API.\n")
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 1 file, 1 changed line; imports: 1 statement checked; base main"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestEverySpellingOfAnInternalImportBreaksTheBoundary(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"from import of a submodule": "from app.payments import models",
		"from import of a module":    "from app.payments.models import x",
		"dotted import":              "import app.payments.models",
		"dotted import with alias":   "import app.payments.models as m",
		"relative from the module":   "from ..payments.models import x",
		"relative package":           "from ..payments import models",
		"star import":                "from app.payments.models import *",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := bounded(t, nil)
			edit(t, env, "app/orders/routes.py", line+"\n")
			commit(t, env)
			expect(t, against(t, env, "main"), 1, "app/orders/routes.py:1:1: API01 "+outside("app/payments/models.py")+"\n  note: Modules talk through their public API.\n")
		})
	}
}

func TestTheNamesOfThePublicApiAreQuiet(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/payments/__init__.py": "from .service import charge\n", "app/payments/service.py": "def charge(): pass\n"})
	edit(t, env, "app/orders/routes.py", "from app.payments import charge\nfrom app.payments import service\nfrom app.payments.service import charge as c\nimport app.payments\nimport app.payments.service\nfrom ..payments import service as s\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestImportsInsideOneUnitInstanceAreNeverJudged(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/routes.py", "from .models import x\nfrom .schemas import x as s\nimport app.orders.models\nfrom app.orders import schemas\nfrom . import models\n")
	edit(t, env, "app/orders/service.py", "from .routes import router\nfrom app.orders.models import x\n")
	edit(t, env, "app/orders/sub/deep.py", "from ..models import x\nfrom ... import orders\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestSiblingInstancesAreOutsideEachOther(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/__init__.py", "from app.payments.routes import x\n")
	edit(t, env, "app/payments/service.py", "from app.orders.models import x\nfrom .routes import x as r\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1,
		"app/orders/__init__.py:1:1: API01 imports app/payments/routes.py, outside the public API of app/payments/ (__init__.py, service.py). "+apiMsg+"\n  note: Modules talk through their public API.\n"+
			"app/payments/service.py:1:1: API01 imports app/orders/models.py, outside the public API of app/orders/ (__init__.py, service.py). "+apiMsg+"\n  note: Modules talk through their public API.\n")
}

func TestTestsMainAndTheSharedCoreAreIgnored(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "tests/test_orders.py", "from app.orders.models import x\nfrom app.payments.models import x as p\n")
	edit(t, env, "app/main.py", "from app.orders.routes import router\n")
	edit(t, env, "app/core/db.py", "from app.orders.models import x\n")
	edit(t, env, "app/orders/routes.py", "from app.core import db\nfrom app.core.db import connect\n") // core as a target is ignored too
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestOneFindingPerStatementNamesEveryOffendingTarget(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/routes.py", "from app.payments import models, routes, service\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/routes.py:1:1: API01 "+outside("app/payments/models.py, app/payments/routes.py")+"\n  note: Modules talk through their public API.\n")
}

func TestAStatementThatReachesTwoUnitsNamesBoth(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/billing/__init__.py": "", "app/billing/models.py": "x = 1\n"})
	edit(t, env, "app/orders/routes.py", "import app.payments.models, app.billing.models\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/routes.py:1:1: API01 imports app/billing/models.py, app/payments/models.py, outside the public API of app/billing/ and app/payments/ (__init__.py, service.py). "+apiMsg+"\n  note: Modules talk through their public API.\n")
}

func TestAnOldBoundaryViolationNeverFailsAndLegacyListsIt(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/orders/routes.py": "from app.payments.models import x\ny = 1\n"})
	edit(t, env, "app/orders/routes.py", "from app.payments.models import x\ny = 2\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "legacy: app/orders/routes.py:1:1: API01 " + outside("app/payments/models.py") + "\n"
	if res.Exit != 0 || !strings.HasPrefix(string(res.Out), want) {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0 and the legacy line", res.Exit, res.Out)
	}
}

func TestAnOptOutSuppressesABoundaryFinding(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/routes.py", "from app.payments.models import x  # june: ignore[API01] the model is shared on purpose\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "app/orders/routes.py:1:36: API01 opt-out: the model is shared on purpose\n")
}

func TestSkipLeavesOutTypeOnlyImportsOfABoundaryRule(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{".june/rules/API01.yml": boundaryRules[".june/rules/API01.yml"] + "skip: [type_checking]\n"})
	edit(t, env, "app/orders/routes.py", "if TYPE_CHECKING:\n    from app.payments.models import x\nfrom app.payments.routes import y\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/routes.py:3:1: API01 imports app/payments/routes.py, outside the public API of app/payments/ (__init__.py, service.py). "+apiMsg+"\n  note: Modules talk through their public API.\n")
}

func TestABoundaryFindingFollowsTheJSONReport(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	edit(t, env, "app/orders/routes.py", "from app.payments.models import x\n")
	commit(t, env)
	res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.JSON})
	if err != nil || res.Exit != 1 {
		t.Fatalf("Exit = %d, err = %v, Out =\n%s", res.Exit, err, res.Out)
	}
	var report struct {
		Diagnostics []struct {
			Kind, Rule, File, Message string
			Line, Column              int
		}
	}
	if err := json.Unmarshal(res.Out, &report); err != nil {
		t.Fatalf("JSON report: %v\n%s", err, res.Out)
	}
	d := report.Diagnostics[0]
	if len(report.Diagnostics) != 1 || d.Kind != "finding" || d.Rule != "API01" || d.File != "app/orders/routes.py" || d.Line != 1 || d.Column != 1 || d.Message != outside("app/payments/models.py") {
		t.Errorf("diagnostics = %+v", report.Diagnostics)
	}
}

func TestTheFingerprintOfABoundaryFindingNamesTheTargetAndNeverTheLine(t *testing.T) {
	t.Parallel()
	prints := func(body string) string {
		env := bounded(t, nil)
		edit(t, env, "app/orders/routes.py", body)
		commit(t, env)
		res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.GitLab})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range res.Files {
			if f.Path == diag.GitLabReport {
				var entries []struct{ Fingerprint string }
				if err := json.Unmarshal(f.Data, &entries); err != nil || len(entries) != 1 {
					t.Fatalf("report = %s, %v", f.Data, err)
				}
				return entries[0].Fingerprint
			}
		}
		t.Fatal("no Code Quality report")
		return ""
	}
	models := prints("from app.payments.models import x\n")
	if got := prints("import os\n\n\nfrom app.payments.models import x\n"); got != models {
		t.Errorf("fingerprints differ with the line: %s vs %s", models, got)
	}
	if got := prints("from app.payments import models\n"); got != models {
		t.Errorf("fingerprints differ with the spelling of the same edge: %s vs %s", models, got)
	}
	if got := prints("from app.payments.routes import x\n"); got == models {
		t.Errorf("fingerprint of another target is the same: %s", got)
	}
}

func TestAMovedFileIsJudgedAsAnImporterOfItsNewModule(t *testing.T) {
	t.Parallel()
	// A rename touches no line, yet the file now sits in app/payments and reaches into app/orders.
	env := bounded(t, map[string]string{"app/core/helpers.py": "from app.orders.models import x\n"})
	git(t, env.Dir, "mv", "app/core/helpers.py", "app/payments/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/payments/helpers.py:1:1: API01 imports app/orders/models.py, outside the public API of app/orders/ (__init__.py, service.py). "+apiMsg+"\n  note: Modules talk through their public API.\n")
}

func TestVerifyChecksBoundaryExamples(t *testing.T) {
	t.Parallel()
	env := bounded(t, nil)
	res, err := check.Verify(context.Background(), env, check.VerifyRequest{})
	if err != nil || res.Exit != 0 {
		t.Fatalf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
	}
	edit(t, env, ".june/rules/rule-tests/API01-test.yml", "id: API01\nvalid:\n  - files: {app/orders/routes.py: \"from app.payments.models import x\", app/payments/models.py: \"\"}\ninvalid:\n  - files: {app/orders/routes.py: \"from app.payments.service import x\", app/payments/service.py: \"\"}\n")
	res, err = check.Verify(context.Background(), env, check.VerifyRequest{})
	want := "rule API01 valid example #1 (app/orders/routes.py, app/payments/models.py) is reported by the rule (app/orders/routes.py:1 imports app/payments/models.py, outside the public API of app/payments/ (__init__.py, service.py))"
	if err != nil || res.Exit != 2 || !strings.Contains(string(res.Out), want) || !strings.Contains(string(res.Out), "rule API01 invalid example #1 (app/orders/routes.py, app/payments/service.py) is not reported by the rule") {
		t.Errorf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
	}
}

func TestMalformedBoundaryRulesRefuseTheWholeRun(t *testing.T) {
	t.Parallel()
	api := boundaryRules[".june/rules/API01.yml"]
	for name, c := range map[string]struct{ rule, cause string }{
		"public without match": {strings.Replace(api, "match: \"app/{module}/\"\n", "", 1), "rule API01 has public but no match"},
		"match without public": {strings.Replace(api, "public: [__init__.py, service.py]\n", "", 1), "rule API01 has a match but no public"},
		"match with from":      {api + "from: app/**\n", "rule API01 has match together with from"},
		"an empty public":      {strings.Replace(api, "[__init__.py, service.py]", "[]", 1), "rule API01 has an empty public"},
		"a bad capture":        {strings.Replace(api, "app/{module}/", "app/{module}x/", 1), "rule API01 has a match \"app/{module}x/\" with a { or } that is not a whole-segment {name} capture"},
		"a bad glob":           {strings.Replace(api, "[__init__.py, service.py]", "[\"[\"]", 1), "rule API01 has a public entry \"[\" that is not a valid glob"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := bounded(t, map[string]string{".june/rules/API01.yml": c.rule})
			edit(t, env, "app/orders/routes.py", "x = 2\n")
			commit(t, env)
			res := against(t, env, "main")
			if res.Exit != 2 || !strings.Contains(string(res.Out), c.cause) || !strings.Contains(string(res.Out), "Fix:") {
				t.Errorf("Exit = %d, Out =\n%s\nwant a refusal containing %q", res.Exit, res.Out, c.cause)
			}
		})
	}
}
