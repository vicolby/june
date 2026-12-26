package check_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

const (
	serviceMsg = "A service must not import its routes. Fix: move what both need into models.py or schemas.py."
	coreMsg    = "app/core must not depend on a module. Fix: pass the value in as an argument, or move the code out of core."
)

// layerRules are the two edge rules of the report on the fastapi layout: a service must not import its routes, and the shared base imports nothing above it.
var layerRules = map[string]string{
	".june/rules/LAYER01.yml": `id: LAYER01
kind: imports
severity: error
message: "` + serviceMsg + `"
note: Layers point one way.
from: app/{module}/service.py
forbid: ["app/{module}/routes.py"]
`,
	".june/rules/rule-tests/LAYER01-test.yml": `id: LAYER01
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
`,
	".june/rules/LAYER02.yml": `id: LAYER02
kind: imports
severity: error
message: "` + coreMsg + `"
from: app/core/**
allow: [app/core/**]
`,
	".june/rules/rule-tests/LAYER02-test.yml": `id: LAYER02
valid:
  - files:
      app/core/db.py: "from .config import settings"
      app/core/config.py: ""
invalid:
  - files:
      app/core/db.py: "from app.orders.models import Order"
      app/orders/models.py: ""
`,
}

// service is a small fastapi service: modules with a package init, a shared core, a main that wires the routers and a test.
var service = map[string]string{
	"app/__init__.py":          "",
	"app/main.py":              "from app.orders import routes\n",
	"app/core/__init__.py":     "",
	"app/core/db.py":           "import sqlite3\n\n\ndef connect():\n    return sqlite3.connect(':memory:')\n",
	"app/orders/__init__.py":   "from .service import create_order\n",
	"app/orders/routes.py":     "from . import service\n\nrouter = object()\n",
	"app/orders/schemas.py":    "x = 1\n",
	"app/orders/models.py":     "x = 1\n",
	"app/orders/service.py":    "from .models import x\n\n\ndef create_order():\n    return x\n",
	"app/payments/__init__.py": "",
	"app/payments/routes.py":   "x = 1\n",
	"app/payments/service.py":  "from .routes import x\n",
	"tests/test_orders.py":     "from app.orders import routes\n",
}

func layered(t *testing.T, more map[string]string) check.Env {
	t.Helper()
	files := map[string]string{}
	for _, m := range []map[string]string{layerRules, service, more} {
		for k, v := range m {
			files[k] = v
		}
	}
	return repo(t, files)
}

func edit(t *testing.T, env check.Env, name, body string) {
	t.Helper()
	write(t, filepath.Join(env.Dir, filepath.FromSlash(name)), body)
}

func TestAServiceImportingItsRoutesFails(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .models import x\nfrom .routes import router\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, "app/orders/service.py:2:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 1 file, 1 changed line; imports: 1 statement checked; base main"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestEverySpellingOfTheImportIsTheSameEdge(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"relative module":      "from .routes import router",
		"relative package":     "from . import routes",
		"absolute module":      "import app.orders.routes",
		"absolute alias":       "import app.orders.routes as r",
		"absolute from module": "from app.orders.routes import router",
		"absolute from name":   "from app.orders import routes",
		"parent relative":      "from ..orders import routes",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := layered(t, nil)
			edit(t, env, "app/orders/service.py", line+"\n")
			commit(t, env)
			expect(t, against(t, env, "main"), 1, "app/orders/service.py:1:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
		})
	}
}

func TestAnImportThatTheRuleAllowsIsQuiet(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .models import x\nfrom ..payments import service\nfrom ..payments.routes import x as y\nfrom ..core.db import connect\nimport fastapi\n")
	edit(t, env, "app/orders/routes.py", "from .service import create_order\n") // a route may import its service
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestTheSharedBaseMayImportOnlyItself(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/core/db.py", "import sqlite3\nfrom app.orders.models import x\nfrom .config import settings\n")
	edit(t, env, "app/core/config.py", "settings = 1\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/core/db.py:2:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
}

func TestAnOldViolationNeverFailsAndLegacyListsIt(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/payments/service.py": "from .routes import x\nfrom app.payments import routes\n"})
	edit(t, env, "app/payments/service.py", "from .routes import x\nfrom app.payments import routes\ny = 1\n") // touches only an unrelated line
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "legacy: app/payments/service.py:1:1: LAYER01 imports app/payments/routes.py. " + serviceMsg + "\n" +
		"legacy: app/payments/service.py:2:1: LAYER01 imports app/payments/routes.py. " + serviceMsg + "\n"
	if res.Exit != 0 || !strings.HasPrefix(string(res.Out), want) || !strings.Contains(summaryOf(res), "2 legacy violations listed") {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0 and the two legacy lines", res.Exit, res.Out)
	}
}

func TestOnlyTheFirstLineOfAStatementIsJudged(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/service.py": "from . import (\n    models,\n    routes,\n)\n"})
	edit(t, env, "app/orders/service.py", "from . import (\n    models,\n    routes,  # edited\n)\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	edit(t, env, "app/orders/service.py", "from . import (  # edited\n    models,\n    routes,\n)\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/service.py:1:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
}

func TestAnOptOutOnTheStatementSuppressesItsFinding(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .routes import router  # june: ignore[LAYER01] the router is a lazy proxy\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 0, "app/orders/service.py:1:29: LAYER01 opt-out: the router is a lazy proxy\n")
	if got := summaryOf(res); !strings.Contains(got, "0 errors, 0 warnings, 1 opt-out") {
		t.Errorf("summary = %q", got)
	}
}

func TestAWarningRuleReportsWithoutFailing(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{".june/rules/LAYER01.yml": strings.Replace(layerRules[".june/rules/LAYER01.yml"], "severity: error", "severity: warning", 1)})
	edit(t, env, "app/orders/service.py", "from .routes import router\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 0, "app/orders/service.py:1:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
	if got := summaryOf(res); !strings.HasPrefix(got, "june: 0 errors, 1 warning, 0 opt-outs") {
		t.Errorf("summary = %q", got)
	}
}

func TestAMovedFileKeepsItsUntouchedImportsQuiet(t *testing.T) {
	t.Parallel()
	// The known gap of this slice: a rename touches no line, so the imports it makes core's are not judged.
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	git(t, env.Dir, "mv", "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestANewFileJudgesEveryStatement(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/core/helpers.py", "import os\nfrom app.orders.models import x\nfrom app.payments import routes\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/core/helpers.py:2:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\napp/core/helpers.py:3:1: LAYER02 imports app/payments/routes.py. "+coreMsg+"\n")
}

func TestARuleSetWithoutImportRulesShowsNoImportsSummary(t *testing.T) {
	t.Parallel()
	env := repo(t, map[string]string{"app.py": old + "x = 1\n"})
	edit(t, env, "app.py", old+"import os\n")
	commit(t, env)
	if got := summaryOf(against(t, env, "main")); strings.Contains(got, "imports:") {
		t.Errorf("summary = %q, want no imports clause", got)
	}
}

func TestImportsAreResolvedAgainstThePostImageOfAStagedRun(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/helpers.py", "x = 1\n")
	edit(t, env, "app/orders/service.py", "from . import helpers\nfrom .routes import router\n")
	git(t, env.Dir, "add", "-A")
	// The worktree no longer holds what the index does; the staged run must read the index.
	if err := os.Remove(filepath.Join(env.Dir, "app/orders/routes.py")); err != nil {
		t.Fatal(err)
	}
	res := infer(t, hook(env, nil))
	expect(t, res, 1, "app/orders/service.py:2:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
}

func TestImportsAreResolvedAgainstTheToRefOfARefRun(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .routes import router\n")
	commit(t, env)
	tip := revParse(t, env.Dir, "HEAD")
	git(t, env.Dir, "rm", "-q", "app/orders/routes.py") // a later change in the worktree that the ref run must not see
	res := infer(t, hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": tip}))
	expect(t, res, 1, "app/orders/service.py:1:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
}

func TestASuppliedListJudgesTheTouchedLinesAgainstTheTree(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .models import x\nfrom .routes import router\n")
	run := func(list string) check.Result {
		res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader(list)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	expect(t, run("app/orders/service.py:2\n"), 1, "app/orders/service.py:2:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
	expect(t, run("app/orders/service.py:1\n"), 0, "")
}

func TestARunFromASubdirectoryResolvesAgainstTheWholeRepository(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	// A second rule that names the service folder by its repository path.
	edit(t, env, ".june/rules/SVC.yml", "id: SVC\nkind: imports\nseverity: error\nmessage: Orders must not import payments.\nfrom: app/orders/**\nforbid: [app/payments/]\n")
	edit(t, env, ".june/rules/rule-tests/SVC-test.yml", "id: SVC\nvalid:\n  - files: {app/orders/a.py: \"x = 1\"}\ninvalid:\n  - files: {app/orders/a.py: \"import app.payments.service\", app/payments/service.py: \"\"}\n")
	git(t, env.Dir, "add", "-A")
	git(t, env.Dir, "commit", "-q", "-m", "rule")
	git(t, env.Dir, "branch", "-f", "main", "HEAD")
	edit(t, env, "app/orders/service.py", "from ..payments import service\nfrom .routes import router\n")
	edit(t, env, "app/payments/service.py", "from ..orders import routes\n")
	commit(t, env)
	sub := env
	sub.Dir = filepath.Join(env.Dir, "app", "orders")
	res := against(t, sub, "main")
	expect(t, res, 1, "service.py:1:1: SVC imports app/payments/service.py. Orders must not import payments.\nservice.py:2:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
	if strings.Contains(string(res.Out), "payments/service.py:1") {
		t.Errorf("Out judges an importer outside the working directory:\n%s", res.Out)
	}
}

func TestAnExcludedImporterIsNotJudgedAndAnExcludedTargetStillResolves(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .routes import router\n")
	edit(t, env, "app/orders/models.py", "import app.orders.routes\n")
	commit(t, env)
	res := againstExcluding(t, env, "main", "app/orders/routes.py")
	expect(t, res, 1, "app/orders/service.py:1:1: LAYER01 imports app/orders/routes.py. "+serviceMsg+"\n  note: Layers point one way.\n")
	res = againstExcluding(t, env, "main", "app/orders/service.py")
	expect(t, res, 0, "")
}

func TestAFileThatIsNotReadableAsTextIsLeftToTheEncodingNotice(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	if err := os.WriteFile(filepath.Join(env.Dir, "app/orders/service.py"), []byte("from .routes import router\n\xff\xfe"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit(t, env)
	res := against(t, env, "main")
	if res.Exit != 0 || !strings.Contains(string(res.Out), "june/encoding") || strings.Contains(string(res.Out), "LAYER01") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the encoding notice and no verdict on the file", res.Exit, res.Out)
	}
}

func TestAnImportsFindingFollowsEveryOutputFormat(t *testing.T) {
	t.Parallel()
	env := layered(t, nil)
	edit(t, env, "app/orders/service.py", "from .routes import router\n")
	commit(t, env)
	for _, format := range []diag.Format{diag.Text, diag.GitHub, diag.GitLab, diag.JSON, diag.SARIF} {
		res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: format})
		if err != nil || res.Exit != 1 || !strings.Contains(string(res.Out)+fileData(res), "LAYER01") {
			t.Errorf("%s: Exit = %d, err = %v, Out =\n%s", format, res.Exit, err, res.Out)
		}
	}
	res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.JSON})
	if err != nil {
		t.Fatal(err)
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
	if len(report.Diagnostics) != 1 || d.Kind != "finding" || d.Rule != "LAYER01" || d.File != "app/orders/service.py" || d.Line != 1 || d.Column != 1 || !strings.HasPrefix(d.Message, "imports app/orders/routes.py. ") {
		t.Errorf("diagnostics = %+v", report.Diagnostics)
	}
}

func fileData(res check.Result) string {
	var b strings.Builder
	for _, f := range res.Files {
		b.Write(f.Data)
	}
	return b.String()
}

func TestTheFingerprintOfAnImportsFindingNeverDependsOnItsLine(t *testing.T) {
	t.Parallel()
	prints := func(body string) string {
		env := layered(t, nil)
		edit(t, env, "app/orders/service.py", body)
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
	if a, b := prints("from .routes import router\n"), prints("import os\n\n\nfrom .routes import router\n"); a != b {
		t.Errorf("fingerprints differ with the line: %s vs %s", a, b)
	}
	if a, b := prints("from .routes import router\n"), prints("from . import routes\n"); a != b {
		t.Errorf("fingerprints differ with the spelling of the same edge: %s vs %s", a, b)
	}
}

const srcLayout = ".june/rules/SRC01.yml"

// srcRules judge the layout under src/, where absolute imports resolve only with a source root.
var srcRules = map[string]string{
	srcLayout: `id: SRC01
kind: imports
severity: error
message: "Domain must not import infra. Fix: depend on a protocol."
from: src/app/domain/**
forbid: [src/app/infra/]
`,
	".june/rules/rule-tests/SRC01-test.yml": `id: SRC01
valid:
  - files: {src/app/domain/a.py: "x = 1"}
invalid:
  - files: {src/app/domain/a.py: "from ..infra import db", src/app/infra/db.py: ""}
`,
	"src/app/__init__.py":        "",
	"src/app/domain/__init__.py": "",
	"src/app/domain/model.py":    "x = 1\n",
	"src/app/infra/__init__.py":  "",
	"src/app/infra/db.py":        "x = 1\n",
}

func srcChange(t *testing.T, config string) check.Result {
	t.Helper()
	files := map[string]string{}
	for k, v := range srcRules {
		files[k] = v
	}
	if config != "" {
		files[".june/config.yml"] = config
	}
	env := repo(t, files)
	edit(t, env, "src/app/domain/model.py", "from app.infra import db\n")
	commit(t, env)
	return against(t, env, "main")
}

func TestRootsLetAnAbsoluteImportResolveInASrcLayout(t *testing.T) {
	t.Parallel()
	res := srcChange(t, "roots: [src]\n")
	expect(t, res, 1, "src/app/domain/model.py:1:1: SRC01 imports src/app/infra/db.py. Domain must not import infra. Fix: depend on a protocol.\n")
}

func TestWithoutRootsAnAbsoluteImportOfASrcPackageFollowsNothingAndTheNoticeNamesTheRoot(t *testing.T) {
	t.Parallel()
	res := srcChange(t, "")
	want := "src/app/domain/model.py:1:1: june/imports 1 import resolves to nothing, but would under src, which is not in roots. Fix: list src under roots in .june/config.yml, such as roots: [src]\n"
	expect(t, res, 0, want)
	if got := summaryOf(res); !strings.HasPrefix(got, "june: 0 errors, 1 warning, 0 opt-outs") {
		t.Errorf("summary = %q, want the notice counted as a warning", got)
	}
}

func TestARootThatHoldsNoFileIsANoticeAndNeverChangesTheExit(t *testing.T) {
	t.Parallel()
	res := srcChange(t, "roots: [srcs]\n")
	want := "src/app/domain/model.py:1:1: june/imports roots names srcs, which holds no file in the repository, so imports resolve to nothing under it. Fix: set roots in .june/config.yml to the directories your packages live under, such as roots: [src]\n"
	if res.Exit != 0 || !strings.Contains(string(res.Out), want) {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0 and the notice", res.Exit, res.Out)
	}
}

func TestMalformedRootsRefuseTheConfig(t *testing.T) {
	t.Parallel()
	for name, roots := range map[string]string{
		"absolute":      "roots: [/src]\n",
		"outside":       "roots: [../src]\n",
		"empty entry":   "roots: [\"\"]\n",
		"not a list":    "roots: src\n",
		"climbing back": "roots: [src/../../x]\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := srcChange(t, roots)
			if res.Exit != 2 || !strings.Contains(string(res.Out), ".june/config.yml") || !strings.Contains(string(res.Out), "Fix:") {
				t.Errorf("Exit = %d, Out =\n%s\nwant a refusal naming the config", res.Exit, res.Out)
			}
		})
	}
}

func TestLaterKeysOfAnImportsRuleRefuseTheWholeRun(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{".june/rules/LAYER01.yml": layerRules[".june/rules/LAYER01.yml"] + "public: [__init__.py]\n"})
	edit(t, env, "app/orders/service.py", "x = 2\n")
	commit(t, env)
	res := against(t, env, "main")
	if res.Exit != 2 || !strings.Contains(string(res.Out), `rule LAYER01 has the key "public", which an imports rule does not read in this release. Fix: remove it`) {
		t.Errorf("Exit = %d, Out =\n%s", res.Exit, res.Out)
	}
}

func TestVerifyCountsAndChecksImportsExamples(t *testing.T) {
	t.Parallel()
	count := func(env check.Env) string {
		res, err := check.Verify(context.Background(), env, check.VerifyRequest{})
		if err != nil || res.Exit != 0 {
			t.Fatalf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
		}
		return string(res.Out)
	}
	plainOut, layeredEnv := count(repo(t, service)), layered(t, nil)
	var plainRules, plainExamples int
	if _, err := fmt.Sscanf(plainOut, "june: verified %d rules, %d examples", &plainRules, &plainExamples); err != nil {
		t.Fatalf("Verify output %q: %v", plainOut, err)
	}
	if got, want := count(layeredEnv), fmt.Sprintf("june: verified %d rules, %d examples", plainRules+2, plainExamples+5); !strings.HasPrefix(got, want) {
		t.Errorf("Verify = %q, want it to start with %q", got, want)
	}
	edit(t, layeredEnv, ".june/rules/rule-tests/LAYER02-test.yml", "id: LAYER02\nvalid:\n  - files: {app/core/db.py: \"from app.orders.models import Order\", app/orders/models.py: \"\"}\ninvalid:\n  - files: {app/core/db.py: \"x = 1\"}\n")
	res, err := check.Verify(context.Background(), layeredEnv, check.VerifyRequest{})
	if err != nil || res.Exit != 2 || !strings.Contains(string(res.Out), "rule LAYER02 valid example #1 (app/core/db.py, app/orders/models.py) is reported by the rule (app/core/db.py:1 imports app/orders/models.py)") {
		t.Errorf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
	}
}
