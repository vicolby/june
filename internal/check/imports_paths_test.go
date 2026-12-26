package check_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

// Path-caused edges: an import rule judges every edge the change creates, even when the changed path rather than the line created it.

const (
	widgetMsg = "Nobody outside orders may use widgets. Fix: import the orders package instead."
	initMsg   = "Code outside orders must not import the orders package itself. Fix: import its service."
)

// widgetRule forbids the importers under app/ the file app/orders/widgets.py. Without that file, an import of widgets
// resolves to the package init, which the rule allows.
var widgetRule = map[string]string{
	".june/rules/FWD01.yml": `id: FWD01
kind: imports
severity: error
message: "` + widgetMsg + `"
from: app/**
forbid: [app/orders/widgets.py]
`,
	".june/rules/rule-tests/FWD01-test.yml": `id: FWD01
valid:
  - files:
      app/core/db.py: "from app.orders import service"
      app/orders/service.py: ""
invalid:
  - files:
      app/core/db.py: "from app.orders import widgets"
      app/orders/widgets.py: ""
`,
}

// initRule forbids the importers under app/ the package init of orders. Without a submodule of that name, an import of it resolves there.
var initRule = map[string]string{
	".june/rules/INIT01.yml": `id: INIT01
kind: imports
severity: error
message: "` + initMsg + `"
from: app/core/**
forbid: [app/orders/__init__.py]
`,
	".june/rules/rule-tests/INIT01-test.yml": `id: INIT01
valid:
  - files:
      app/core/db.py: "from app.orders import service"
      app/orders/__init__.py: ""
      app/orders/service.py: ""
invalid:
  - files:
      app/core/db.py: "from app.orders import service"
      app/orders/__init__.py: ""
`,
}

// small is a repository with only the given rules and the files of a tiny service, so no other rule speaks.
func small(t *testing.T, rules map[string]string, files map[string]string) check.Env {
	t.Helper()
	all := map[string]string{
		"app/__init__.py":        "",
		"app/core/__init__.py":   "",
		"app/orders/__init__.py": "",
	}
	for _, m := range []map[string]string{rules, files} {
		for k, v := range m {
			all[k] = v
		}
	}
	return repo(t, all)
}

func gitRemove(t *testing.T, env check.Env, name string) {
	t.Helper()
	git(t, env.Dir, "rm", "-q", name)
}

func TestAMovedImporterIsJudgedUnderItsNewPath(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, "app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; imports: 1 statement checked; base main"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestAMovedImporterWithAnEditedLineIsJudgedOnEveryStatement(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\nfrom app.payments import routes\ny = 1\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	edit(t, env, "app/core/helpers.py", "from app.orders.models import x\nfrom app.payments import routes\ny = 2\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\napp/core/helpers.py:2:1: LAYER02 imports app/payments/routes.py. "+coreMsg+"\n")
}

func TestAMoveRejudgesTheOldViolationsOfTheFile(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/core/old.py": "from app.orders.models import x\n"})
	mv(t, env, "app/core/old.py", "app/core/new.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/core/new.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
}

func TestAMoveOutOfAForbiddenLayerCreatesNoViolation(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/core/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/core/helpers.py", "app/orders/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, res, 0, "")
}

func TestAnExistingOptOutOnAMovedLineSuppressesTheCreatedEdge(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x  # june: ignore[LAYER02] seeding the demo data\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestAMovedImporterThatIsOutsideTheWorkingDirectoryIsNotJudged(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	sub := env
	sub.Dir = filepath.Join(env.Dir, "app", "orders")
	expect(t, against(t, sub, "main"), 0, "")
	sub.Dir = filepath.Join(env.Dir, "app", "core")
	expect(t, against(t, sub, "main"), 1, "helpers.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
}

func TestAnExcludedMovedImporterIsNotJudged(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	expect(t, againstExcluding(t, env, "main", "app/core/helpers.py"), 0, "")
}

func TestAddingAFileThatRetargetsAnImportFailsOnTheUntouchedLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, line string }{
		"package import":                         {"app/core/db.py", "from app.orders import widgets"},
		"relative package import":                {"app/orders/service.py", "from . import widgets"},
		"parent relative package import":         {"app/core/db.py", "from ..orders import widgets"},
		"module import that resolved to nothing": {"app/core/db.py", "from app.orders.widgets import W"},
		"plain import that resolved to nothing":  {"app/core/db.py", "import app.orders.widgets"},
		"relative module import":                 {"app/orders/service.py", "from .widgets import W"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := small(t, widgetRule, map[string]string{c.file: c.line + "\n"})
			edit(t, env, "app/orders/widgets.py", "W = 1\n")
			commit(t, env)
			res := against(t, env, "main")
			expect(t, res, 1, c.file+":1:1: FWD01 imports app/orders/widgets.py. "+widgetMsg+"\n")
			if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 1 file, 1 changed line; imports: 1 statement checked; base main"; !strings.HasPrefix(got, want) {
				t.Errorf("summary = %q, want it to start with %q", got, want)
			}
		})
	}
}

func TestDeletingAFileThatRetargetsAnImportFailsOnTheUntouchedLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, line string }{
		"package import":          {"app/core/db.py", "from app.orders import service"},
		"relative package import": {"app/core/db.py", "from ..orders import service"},
		"star import":             {"app/core/db.py", "from app.orders.service import *"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := small(t, initRule, map[string]string{c.file: c.line + "\n", "app/orders/service.py": "x = 1\n"})
			gitRemove(t, env, "app/orders/service.py")
			commit(t, env)
			res := against(t, env, "main")
			want := 1
			text := c.file + ":1:1: INIT01 imports app/orders/__init__.py. " + initMsg + "\n"
			if name == "star import" {
				want, text = 0, "" // the star import of a missing module resolves to nothing, not to the package
			}
			expect(t, res, want, text)
		})
	}
}

func TestARenamedTargetRetargetsTheImportsOfIt(t *testing.T) {
	t.Parallel()
	env := small(t, initRule, map[string]string{"app/core/db.py": "from app.orders import service\n", "app/orders/service.py": "x = 1\n"})
	mv(t, env, "app/orders/service.py", "app/orders/svc.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/core/db.py:1:1: INIT01 imports app/orders/__init__.py. "+initMsg+"\n")
}

func TestAChangeThatLeavesResolutionAloneStaysSilent(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/payments/service.py": "from .routes import x\nfrom app.payments import routes\n"})
	edit(t, env, "app/payments/extra.py", "x = 1\n")
	gitRemove(t, env, "app/orders/schemas.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	// The old violations sit in a file the change did not touch, which no run checks.
	expect(t, res, 0, "")
	if strings.Contains(summaryOf(res), "imports:") {
		t.Errorf("summary = %q, want no statement judged", summaryOf(res))
	}
}

func TestAnAddedFileThatLeavesOldResolutionAloneDoesNotCreateAnEdge(t *testing.T) {
	t.Parallel()
	env := small(t, widgetRule, map[string]string{"app/core/db.py": "from app.orders import service\n", "app/orders/service.py": "x = 1\n"})
	edit(t, env, "app/orders/widgets.py", "W = 1\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestAnEdgeThatTheChangeDidNotCreateIsStillLegacy(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/core/db.py": "from app.orders.models import x\nz = 1\n", "app/orders/helpers.py": "from app.orders.models import x\n"})
	edit(t, env, "app/core/db.py", "from app.orders.models import x\nz = 2\n") // touches only an unrelated line
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py. " + coreMsg + "\n" +
		"legacy: app/core/db.py:1:1: LAYER02 imports app/orders/models.py. " + coreMsg + "\n"
	if res.Exit != 1 || !strings.HasPrefix(string(res.Out), want) || !strings.Contains(summaryOf(res), "1 legacy violation listed") {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 1, the created edge and the legacy line", res.Exit, res.Out)
	}
	// Without the created edge the same run only informs.
	env = layered(t, map[string]string{"app/core/db.py": "from app.orders.models import x\nz = 1\n", "app/orders/helpers.py": "x = 1\n"})
	edit(t, env, "app/core/db.py", "from app.orders.models import x\nz = 2\n")
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	if res, err = check.Change(context.Background(), env, legacyRequest()); err != nil {
		t.Fatal(err)
	}
	if res.Exit != 0 || !strings.HasPrefix(string(res.Out), "legacy: app/core/db.py:1:1: LAYER02") {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0 and only the legacy line", res.Exit, res.Out)
	}
}

func TestACreatedEdgeKeepsTheFormatAndFingerprintOfALineFinding(t *testing.T) {
	t.Parallel()
	moved := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, moved, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, moved)
	typed := layered(t, nil)
	edit(t, typed, "app/core/helpers.py", "from app.orders.models import x\n")
	commit(t, typed)
	a := against(t, moved, "main")
	b := against(t, typed, "main")
	if len(a.Diags) != 1 || len(b.Diags) != 1 {
		t.Fatalf("diagnostics = %+v and %+v, want one each", a.Diags, b.Diags)
	}
	x, y := a.Diags[0], b.Diags[0]
	if x.Code != y.Code || x.Msg != y.Msg || x.Authored != y.Authored || x.File != y.File || x.Line != y.Line || x.Col != y.Col || x.Kind != y.Kind || x.Sev != y.Sev {
		t.Errorf("a created edge = %+v, a typed one = %+v, want the same finding", x, y)
	}
}

func TestABoundaryRuleJudgesAnImporterWhoseTargetBecamePrivate(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/orders/routes.py": "from app.payments import extra\n"})
	edit(t, env, "app/payments/extra.py", "x = 1\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/routes.py:1:1: API01 "+outside("app/payments/extra.py")+"\n  note: Modules talk through their public API.\n")
}

func TestABoundaryRuleJudgesAFileMovedIntoAModule(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/core/helpers.py": "from app.payments.models import x\n"})
	mv(t, env, "app/core/helpers.py", "app/orders/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/helpers.py:1:1: API01 "+outside("app/payments/models.py")+"\n  note: Modules talk through their public API.\n")
}

func TestABoundaryRuleLetsAFileMoveOutToTheSharedCore(t *testing.T) {
	t.Parallel()
	env := bounded(t, map[string]string{"app/orders/helpers.py": "from app.payments.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestAListWithoutAddedAndDeletedJudgesEdgesOnTouchedLinesOnly(t *testing.T) {
	t.Parallel()
	env := small(t, widgetRule, map[string]string{"app/core/db.py": "from app.orders import widgets\n"})
	edit(t, env, "app/orders/widgets.py", "W = 1\n")
	expect(t, change(t, env, "app/orders/widgets.py:1\n"), 0, "")
	res := change(t, env, "app/orders/widgets.py:1\napp/orders/widgets.py:added\n")
	expect(t, res, 1, "app/core/db.py:1:1: FWD01 imports app/orders/widgets.py. "+widgetMsg+"\n")
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 1 file, 1 changed line; imports: 1 statement checked"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestAListThatNamesTheRenameJudgesTheMovedImporter(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	expect(t, change(t, env, ""), 0, "")
	expect(t, change(t, env, "app/core/helpers.py:added\napp/orders/helpers.py:deleted\n"), 1, "app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
}

func TestAListThatNamesADeletionJudgesTheRetargetedImporter(t *testing.T) {
	t.Parallel()
	env := small(t, initRule, map[string]string{"app/core/db.py": "from app.orders import service\n", "app/orders/service.py": "x = 1\n"})
	if err := os.Remove(filepath.Join(env.Dir, "app/orders/service.py")); err != nil {
		t.Fatal(err)
	}
	expect(t, change(t, env, "app/orders/__init__.py:1\n"), 0, "")
	expect(t, change(t, env, "app/orders/__init__.py:1\napp/orders/service.py:deleted\n"), 1, "app/core/db.py:1:1: INIT01 imports app/orders/__init__.py. "+initMsg+"\n")
}

func TestAStagedRunJudgesTheIndexForTheImportersTheChangeDidNotTouch(t *testing.T) {
	t.Parallel()
	env := small(t, initRule, map[string]string{"app/core/db.py": "from app.orders import service\n", "app/orders/service.py": "x = 1\n"})
	gitRemove(t, env, "app/orders/service.py")
	// The worktree no longer holds what the index does for the importer: the staged run must read the index.
	edit(t, env, "app/core/db.py", "import os\n")
	res := infer(t, hook(env, nil))
	expect(t, res, 1, "app/core/db.py:1:1: INIT01 imports app/orders/__init__.py. "+initMsg+"\n")
}

func TestAStagedRenameIsJudgedUnderItsNewPath(t *testing.T) {
	t.Parallel()
	env := layered(t, map[string]string{"app/orders/helpers.py": "from app.orders.models import x\n"})
	mv(t, env, "app/orders/helpers.py", "app/core/helpers.py")
	edit(t, env, "app/core/helpers.py", "import os\n") // the worktree differs from the index
	res := infer(t, hook(env, nil))
	expect(t, res, 1, "app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py. "+coreMsg+"\n")
}

func TestARefRunJudgesTheToRefForTheImportersTheChangeDidNotTouch(t *testing.T) {
	t.Parallel()
	env := small(t, initRule, map[string]string{"app/core/db.py": "from app.orders import service\n", "app/orders/service.py": "x = 1\n"})
	gitRemove(t, env, "app/orders/service.py")
	commit(t, env)
	tip := revParse(t, env.Dir, "HEAD")
	edit(t, env, "app/core/db.py", "import os\n") // a later change in the worktree that the ref run must not see
	res := infer(t, hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": tip}))
	expect(t, res, 1, "app/core/db.py:1:1: INIT01 imports app/orders/__init__.py. "+initMsg+"\n")
}

func TestAnOptOutCommentOnTheUntouchedLineSuppressesTheRetargetedEdge(t *testing.T) {
	t.Parallel()
	env := small(t, initRule, map[string]string{"app/core/db.py": "from app.orders import service  # june: ignore[INIT01] the package re-exports it\n", "app/orders/service.py": "x = 1\n"})
	gitRemove(t, env, "app/orders/service.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestPathImportScanReportsIncompleteTextCoverage(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"worktree", "staged", "refs", "supplied"} {
		for _, tc := range []struct {
			name, source, code string
		}{
			{"invalid UTF-8", "from app.orders import widgets\n# \xff\n", "june/encoding"},
			{"syntax error with an import", "from app.orders import service\ndef broken(:\n    return (1,\n", "june/parse"},
			{"syntax error without an import", "def broken(:\n    return (1,\n", "june/parse"},
			{"syntax error with an opted-out created edge", "from app.orders import widgets  # june: ignore[FWD01] temporary boundary exception\ndef broken(:\n    return (1,\n", "june/parse"},
			{"missing parameter token with an opted-out created edge", "from app.orders import widgets  # june: ignore[FWD01] temporary boundary exception\ndef broken(:\n", "june/parse"},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				env := small(t, widgetRule, map[string]string{"app/core/db.py": tc.source})
				edit(t, env, "app/orders/widgets.py", "W = 1\n")
				var res check.Result
				switch mode {
				case "staged":
					git(t, env.Dir, "add", "app/orders/widgets.py")
					edit(t, env, "app/core/db.py", "import os\n")
					res = infer(t, hook(env, nil))
				case "refs":
					commit(t, env)
					tip := revParse(t, env.Dir, "HEAD")
					edit(t, env, "app/core/db.py", "import os\n")
					res = infer(t, hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": tip}))
				case "supplied":
					res = change(t, env, "app/orders/widgets.py:1\napp/orders/widgets.py:added\n")
				default:
					res = against(t, env, "main")
				}
				if res.Exit != 0 || len(res.Diags) != 1 {
					t.Fatalf("Exit = %d, Out =\n%s\nwant exit 0 and one coverage notice", res.Exit, res.Out)
				}
				d := res.Diags[0]
				if d.File != "app/core/db.py" || d.Code != tc.code || d.Kind != diag.Notice || d.Sev != diag.Warning {
					t.Errorf("diagnostic = %+v, want %s warning notice for app/core/db.py", d, tc.code)
				}
				if tc.code == "june/encoding" {
					wantSkippedSummary(t, res, 1)
				}
			})
		}
	}
}

func TestPathImportScanReportsMissingRootsWithoutCreatedEdges(t *testing.T) {
	t.Parallel()
	for _, config := range []string{"", "roots: [srcs]\n"} {
		for _, importerState := range []string{"unchanged", "moved", "edited"} {
			t.Run(config+"/"+importerState, func(t *testing.T) {
				t.Parallel()
				files := map[string]string{}
				for name, source := range srcRules {
					files[name] = source
				}
				files["src/app/domain/model.py"] = "from app.infra import db\n"
				if config != "" {
					files[".june/config.yml"] = config
				}
				env := repo(t, files)
				importer := "src/app/domain/model.py"
				if importerState == "moved" {
					mv(t, env, importer, "src/app/domain/entity.py")
					importer = "src/app/domain/entity.py"
				} else {
					gitRemove(t, env, "src/app/infra/db.py")
					edit(t, env, "src/app/infra/db/__init__.py", "x = 1\n")
					if importerState == "edited" {
						edit(t, env, importer, "from app.infra import db\nx = 1\n")
					}
				}
				commit(t, env)
				res := against(t, env, "main")
				want := importer + ":1:1: june/imports 1 import resolves to nothing, but would under src, which is not in roots. Fix: list src under roots in .june/config.yml, such as roots: [src]\n"
				if config != "" {
					want += importer + ":1:1: june/imports roots names srcs, which holds no file in the repository, so imports resolve to nothing under it. Fix: set roots in .june/config.yml to the directories your packages live under, such as roots: [src]\n"
				}
				expect(t, res, 0, want)
				for _, d := range res.Diags {
					if d.Kind != diag.Notice || d.Sev != diag.Warning {
						t.Errorf("diagnostic = %+v, want a warning notice", d)
					}
				}
				if strings.Contains(summaryOf(res), "imports:") {
					t.Errorf("summary = %q, want no touched or created statement counted", summaryOf(res))
				}
			})
		}
	}
}

func TestPathImportScanReportsSyntaxErrorsAwayFromTouchedLines(t *testing.T) {
	t.Parallel()
	env := small(t, widgetRule, map[string]string{"app/core/db.py": "from app.orders import service\nbroken = )\nx = 1\n"})
	edit(t, env, "app/core/db.py", "from app.orders import service\nbroken = )\nx = 2\n")
	edit(t, env, "app/orders/widgets.py", "W = 1\n")
	expect(t, change(t, env, "app/core/db.py:3\n"), 0, "")
	res := change(t, env, "app/core/db.py:3\napp/orders/widgets.py:1\napp/orders/widgets.py:added\n")
	expect(t, res, 0, "app/core/db.py:2:1: june/parse file contains a syntax error, so imports may have been missed. Fix: fix the syntax error and run june again\n")
}

func TestPathImportScanKeepsCoverageWithinItsScope(t *testing.T) {
	t.Parallel()
	env := small(t, widgetRule, map[string]string{"app/core/db.py": "from app.orders import widgets\n# \xff\n"})
	edit(t, env, "app/orders/widgets.py", "W = 1\n")
	expect(t, againstExcluding(t, env, "main", "app/core/db.py"), 0, "")
}
