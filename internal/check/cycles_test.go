package check_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

const cycleMsg = "Modules must not import each other in a circle. Fix: move the shared code to app/core, or import it inside the function that needs it."

// cycleRules is the cycles rule of the report on the fastapi layout: the nodes are the modules, and tests and the shared
// core are left out. Without among each file is a node.
func cycleRules(among string) map[string]string {
	return map[string]string{
		".june/rules/CYC01.yml": `id: CYC01
kind: cycles
severity: error
message: "` + cycleMsg + `"
` + among + `ignores: [tests/**, app/core/**]
skip: [type_checking, function_local]
`,
		".june/rules/rule-tests/CYC01-test.yml": `id: CYC01
valid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.core import db"
      app/core/db.py: ""
invalid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.billing import service"
      app/billing/service.py: "from app.orders import service"
`,
	}
}

const amongModules = "among: app/{module}/\n"

// cycled is the small service with the cycles rule on its modules, and the extra files.
func cycled(t *testing.T, among string, more map[string]string) check.Env {
	t.Helper()
	files := map[string]string{}
	for _, m := range []map[string]string{cycleRules(among), service, more} {
		for k, v := range m {
			files[k] = v
		}
	}
	return repo(t, files)
}

func cycleLine(file string, cycle string) string {
	return file + ":1:1: CYC01 import cycle " + cycle + ". " + cycleMsg + "\n"
}

func TestTwoModulesThatImportEachOtherFailOnBothStatements(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, nil)
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "from app.orders import routes\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, cycleLine("app/orders/service.py", "app/orders -> app/payments -> app/orders")+cycleLine("app/payments/service.py", "app/payments -> app/orders -> app/payments"))
	if got, want := summaryOf(res), "june: 2 errors, 0 warnings, 0 opt-outs; checked 2 files, 2 changed lines; imports: 2 statements checked; cycles: 10 files in the import graph; base main"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestAStatementThatClosesACircleOfThreeModulesFails(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/billing/__init__.py": "",
		"app/billing/service.py":  "from app.orders import models\n",
	})
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "from app.billing import service\n")
	commit(t, env)
	// billing -> orders was there before; payments -> billing and orders -> payments close the circle.
	expect(t, against(t, env, "main"), 1, cycleLine("app/orders/service.py", "app/orders -> app/payments -> app/billing -> app/orders")+cycleLine("app/payments/service.py", "app/payments -> app/billing -> app/orders -> app/payments"))
}

func TestWithoutAmongTheNodesAreFiles(t *testing.T) {
	t.Parallel()
	// The modules import each other through different files: a cycle of modules, but not of files.
	env := cycled(t, "", nil)
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "from app.orders import schemas\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	edit(t, env, "app/payments/service.py", "from app.orders import service\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, cycleLine("app/orders/service.py", "app/orders/service.py -> app/payments/service.py -> app/orders/service.py")+cycleLine("app/payments/service.py", "app/payments/service.py -> app/orders/service.py -> app/payments/service.py"))
}

func TestNarrowedCycleChecksKeepDependenciesOutsideTheSelectedPath(t *testing.T) {
	t.Parallel()
	for _, nodes := range []struct{ name, among, cycle string }{
		{"files", "", "app/orders/extra.py -> app/payments/service.py -> app/orders/extra.py"},
		{"modules", amongModules, "app/orders -> app/payments -> app/orders"},
	} {
		for _, change := range []string{"import", "path"} {
			for _, scope := range []string{"worktree", "staged", "refs", "lines"} {
				t.Run(nodes.name+"/"+change+"/"+scope, func(t *testing.T) {
					t.Parallel()
					const importer = "app/orders/extra.py"
					const dependency = "app/payments/service.py"
					files := map[string]string{dependency: "from app.orders import extra\n"}
					if change == "import" {
						files[importer] = ""
					}
					env := cycled(t, nodes.among, files)
					edit(t, env, importer, "from app.payments import service\n")
					req := check.Request{Paths: []string{importer}}
					switch scope {
					case "worktree":
						req.Base = "main"
					case "staged":
						git(t, env.Dir, "add", "-A")
						env = hook(env, nil)
						edit(t, env, dependency, "x = 1\n")
					case "refs":
						commit(t, env)
						env = hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"})
						edit(t, env, dependency, "x = 1\n")
					case "lines":
						list := importer + ":1\n"
						if change == "path" {
							list += importer + ":added\n"
						}
						req.Changed = strings.NewReader(list)
					}
					res := runJune(t, env, req)
					expect(t, res, 1, cycleLine(importer, nodes.cycle))
					if got := summaryOf(res); !strings.Contains(got, "; imports: 1 statement checked;") {
						t.Errorf("summary = %q, want only the selected statement counted", got)
					}
				})
			}
		}
	}
}

func TestNarrowedCycleChecksRespectExplicitExclusions(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"import", "path"} {
		for _, source := range []string{"flag", "config"} {
			t.Run(change+"/"+source, func(t *testing.T) {
				t.Parallel()
				const importer = "app/orders/extra.py"
				const dependency = "app/payments/service.py"
				files := map[string]string{dependency: "from app.orders import extra\n"}
				if change == "import" {
					files[importer] = ""
				}
				env := cycled(t, "", files)
				edit(t, env, importer, "from app.payments import service\n")
				req := check.Request{Base: "main", Paths: []string{"app/orders"}}
				if source == "flag" {
					req.Exclude = []string{dependency}
				} else {
					edit(t, env, ".june/config.yml", "exclude: ["+dependency+"]\n")
				}
				expect(t, runJune(t, env, req), 0, "")
			})
		}
	}
}

func TestNarrowedCycleChecksDoNotJudgeOtherImportRulesOutsideTheSelectedPath(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"import", "path"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"app/orders/extra.py": "",
				"app/core/db.py":      "from app.orders import widgets\n",
			}
			for _, rules := range []map[string]string{cycleRules(""), widgetRule} {
				for name, body := range rules {
					files[name] = body
				}
			}
			if change == "import" {
				files["app/orders/widgets.py"] = "W = 1\n"
			}
			env := repo(t, files)
			if change == "path" {
				edit(t, env, "app/orders/widgets.py", "W = 1\n")
			}
			edit(t, env, "app/orders/extra.py", "from app.core import db\n")
			res := runJune(t, env, check.Request{Base: "main", Paths: []string{"app/orders/extra.py"}, Legacy: true})
			expect(t, res, 0, "")
			if got := summaryOf(res); !strings.Contains(got, "; imports: 1 statement checked;") {
				t.Errorf("summary = %q, want only the selected statement counted", got)
			}
		})
	}
}

func TestACycleThroughAnInitReExportIsFound(t *testing.T) {
	t.Parallel()
	// orders/__init__.py re-exports from service.py, and the service imports the name back from the package.
	env := cycled(t, "", nil)
	edit(t, env, "app/orders/service.py", "from app.orders import create_order\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, cycleLine("app/orders/service.py", "app/orders/service.py -> app/orders/__init__.py -> app/orders/service.py"))
}

func TestEdgesInsideOneModuleAreNoCycleAtModuleLevel(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, nil)
	edit(t, env, "app/orders/service.py", "from app.orders import routes\n") // routes imports service
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestTypeCheckingAndFunctionLocalImportsBreakTheCycle(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"type_checking":  "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    from app.orders import routes\n",
		"function_local": "def f():\n    from app.orders import routes\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := cycled(t, amongModules, nil)
			edit(t, env, "app/orders/service.py", "from app.payments import service\n")
			edit(t, env, "app/payments/service.py", body)
			commit(t, env)
			expect(t, against(t, env, "main"), 0, "")
		})
	}
}

func TestACycleThroughConditionalImportsIsAnEdgeUnlessSkipped(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, nil)
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "try:\n    from app.orders import routes\nexcept ImportError:\n    routes = None\n")
	commit(t, env)
	res := against(t, env, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "app/orders/service.py:1:1: CYC01 import cycle app/orders -> app/payments -> app/orders.") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the cycle through the try block", res.Exit, res.Out)
	}
}

func TestIgnoredFilesAreNoNodeOfTheCycle(t *testing.T) {
	t.Parallel()
	// orders -> core -> orders, and a test importing orders: core and tests are in ignores.
	env := cycled(t, amongModules, nil)
	edit(t, env, "app/orders/service.py", "from app.core import db\n")
	edit(t, env, "app/core/db.py", "from app.orders import service\n")
	edit(t, env, "tests/test_orders.py", "from app.orders import service\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestASecondEdgeIntoAnExistingCycleFails(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "from app.orders import models\n",
	})
	// The cycle exists on main. Another statement between the same two modules lies on it too.
	edit(t, env, "app/orders/routes.py", "from app.payments import routes\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, cycleLine("app/orders/routes.py", "app/orders -> app/payments -> app/orders"))
}

func TestAnExistingCycleTheChangeDidNotTouchIsLegacy(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":   "from app.payments import service\n\nx = 1\n",
		"app/payments/service.py": "from app.orders import models\n",
	})
	edit(t, env, "app/orders/service.py", "from app.payments import service\n\nx = 2\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	if want := "legacy: " + cycleLine("app/orders/service.py", "app/orders -> app/payments -> app/orders"); res.Exit != 0 || !strings.HasPrefix(string(res.Out), want) {
		t.Errorf("Exit = %d, Out =\n%s\nwant it to start with the legacy listing %q", res.Exit, res.Out, want)
	}
	if got, want := summaryOf(res), "june: 0 errors, 0 warnings, 0 opt-outs; checked 1 file, 1 changed line; cycles: 10 files in the import graph; base main (--base); 1 legacy violation listed"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestAnUntouchedCycleIsNotEvenReadWhenNoImportChanged(t *testing.T) {
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":   "from app.payments import service\n\nx = 1\n",
		"app/payments/service.py": "from app.orders import models\n",
		"app/orders/other.py":     "import os\n\nx = 1\n",
	})
	edit(t, env, "app/orders/other.py", "import os\n\nx = 2\n")
	commit(t, env)
	calls := countingAstGrep(t)
	res := against(t, env, "main")
	expect(t, res, 0, "")
	if strings.Contains(summaryOf(res), "cycles:") {
		t.Errorf("summary = %q, want no graph read", summaryOf(res))
	}
	// The first scan verifies the examples. Then the changed file is read once for its statements and once by the rules, and no other.
	if scans := calls("scan"); len(scans) != 3 || scans[1].files != 1 || scans[2].files != 1 {
		t.Errorf("ast-grep scans = %+v, want the changed file read twice after the examples, and nothing else", scans)
	}
}

func TestARenameThatClosesACycleFailsOnItsUntouchedLine(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":  "from app.payments import service\n",
		"app/shared/__init__.py": "",
		"app/shared/helpers.py":  "from app.orders import models\n",
	})
	// shared is a module that imports orders, and nobody imports shared: no cycle. In payments the same line closes one.
	mv(t, env, "app/shared/helpers.py", "app/payments/helpers.py")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, cycleLine("app/payments/helpers.py", "app/payments -> app/orders -> app/payments"))
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 0 files, 0 changed lines; imports: 1 statement checked; cycles: 12 files in the import graph; base main"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestARenameOutOfACycleCreatesNone(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/helpers.py": "from app.orders import models\n",
	})
	mv(t, env, "app/payments/helpers.py", "app/shared/helpers.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestAnAddedFileThatRetargetsAnImportClosesACycle(t *testing.T) {
	t.Parallel()
	// from app.payments import extra is the package until extra.py exists; then it is that file, which imports orders back.
	env := cycled(t, "", map[string]string{
		"app/orders/service.py":    "from app.payments import extra\n",
		"app/payments/__init__.py": "",
	})
	write(t, filepath.Join(env.Dir, "app/payments/extra.py"), "from app.orders import service\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, cycleLine("app/orders/service.py", "app/orders/service.py -> app/payments/extra.py -> app/orders/service.py")+cycleLine("app/payments/extra.py", "app/payments/extra.py -> app/orders/service.py -> app/payments/extra.py"))
}

func TestDeletingAFileThatBrokeNoCycleAndOneThatDid(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/orders/service.py":   "from app.payments import service\n",
		"app/payments/service.py": "from app.orders import models\n",
	})
	gitRemove(t, env, "app/payments/service.py") // the cycle is gone with the file
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestAStagedRunReadsTheIndexForTheWholeGraph(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{"app/orders/service.py": "from app.payments import service\n"})
	edit(t, env, "app/payments/service.py", "from app.orders import models\n")
	git(t, env.Dir, "add", "app/payments/service.py")
	// The worktree no longer holds what the index does: the orders service that closes the cycle is gone from it.
	edit(t, env, "app/orders/service.py", "x = 1\n")
	res := infer(t, hook(env, nil))
	expect(t, res, 1, cycleLine("app/payments/service.py", "app/payments -> app/orders -> app/payments"))
	// The reverse: staged without the closing import, while the worktree has it.
	git(t, env.Dir, "reset", "-q")
	git(t, env.Dir, "checkout", "-q", "--", ".")
	edit(t, env, "app/payments/service.py", "x = 1\n")
	git(t, env.Dir, "add", "app/payments/service.py")
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "from app.orders import models\n")
	expect(t, infer(t, hook(env, nil)), 0, "")
}

func TestARefRunReadsTheToRefForTheWholeGraph(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{"app/orders/service.py": "from app.payments import service\n"})
	edit(t, env, "app/payments/service.py", "from app.orders import models\n")
	commit(t, env)
	tip := revParse(t, env.Dir, "HEAD")
	edit(t, env, "app/orders/service.py", "x = 1\n") // a later change that the ref run must not see
	res := infer(t, hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": tip}))
	expect(t, res, 1, cycleLine("app/payments/service.py", "app/payments -> app/orders -> app/payments"))
}

func TestASuppliedListJudgesTouchedImportsAndPathsOnly(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{"app/orders/service.py": "from app.payments import service\n"})
	edit(t, env, "app/payments/service.py", "from app.orders import models\n")
	expect(t, change(t, env, "app/payments/service.py:1\n"), 1, cycleLine("app/payments/service.py", "app/payments -> app/orders -> app/payments"))
	expect(t, change(t, env, "app/orders/routes.py:1\n"), 0, "")
}

func TestAnOptOutOnTheStatementSuppressesTheCycle(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, nil)
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	edit(t, env, "app/payments/service.py", "from app.orders import models  # june: ignore[CYC01] the circle is broken in the next change\n")
	commit(t, env)
	res := against(t, env, "main")
	want := "app/payments/service.py:1:32: CYC01 opt-out: the circle is broken in the next change\n" + cycleLine("app/orders/service.py", "app/orders -> app/payments -> app/orders")
	expect(t, res, 1, want)
}

func TestCycleOptOutCountsExistingSiblingStatements(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "app/orders"} {
		for _, scope := range []string{"worktree", "staged", "refs", "lines"} {
			t.Run(dir+"/"+scope, func(t *testing.T) {
				t.Parallel()
				a, b, c := "a.py", "b.py", "c.py"
				imports := "import b; import c # june: ignore[CYC01] exception\n"
				back := "import a\n"
				closing := "import a # june: ignore[CYC01] exception\n"
				file, cycle, col := "a.py", "a.py -> c.py -> a.py", 11
				if dir != "" {
					a, b, c = "app/orders/a.py", "app/payments/b.py", "app/payments/c.py"
					imports = "import app.payments.b; import app.payments.c # june: ignore[CYC01] exception\n"
					back = "from app.orders import a\n"
					closing = "from app.orders import a # june: ignore[CYC01] exception\n"
					cycle, col = "app/orders/a.py -> app/payments/c.py -> app/orders/a.py", 24
				}
				env := cycled(t, "", map[string]string{a: imports, b: back})
				edit(t, env, c, closing)
				var req check.Request
				switch scope {
				case "worktree":
					req.Base = "main"
				case "staged":
					git(t, env.Dir, "add", "-A")
					env = hook(env, nil)
				case "refs":
					commit(t, env)
					env = hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"})
				case "lines":
					req.Changed = strings.NewReader(c + ":added\n" + c + ":1\n")
				}
				res := runJune(t, at(env, dir), req)
				if res.Exit != 1 {
					t.Fatalf("Exit = %d, Out =\n%s\nwant the ambiguous opt-out to suppress nothing", res.Exit, res.Out)
				}
				var findings []diag.Diagnostic
				for _, d := range res.Diags {
					if d.Kind == diag.Finding {
						findings = append(findings, d)
					}
				}
				if len(findings) != 1 || findings[0].File != file || findings[0].Line != 1 || findings[0].Col != col || findings[0].Msg != "import cycle "+cycle+". "+cycleMsg {
					t.Errorf("findings = %+v, want only the newly created cycle at %s:1:%d", findings, file, col)
				}
			})
		}
	}
}

func TestCycleFromSubdirectoryIncludesRepositoryDependencies(t *testing.T) {
	t.Parallel()
	env := cycled(t, "", map[string]string{
		"app/orders/service.py":   "",
		"app/payments/service.py": "from app.orders import service\n",
	})
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	sub := at(env, "app/orders")
	expect(t, against(t, sub, "main"), 1, cycleLine("service.py", "app/orders/service.py -> app/payments/service.py -> app/orders/service.py"))
}

func TestCycleGraphFromSubdirectoryReadsSnapshots(t *testing.T) {
	t.Parallel()
	for _, nodes := range []struct{ name, among, cycle string }{
		{"files", "", "app/orders/extra.py -> app/payments/service.py -> app/orders/extra.py"},
		{"modules", amongModules, "app/orders -> app/payments -> app/orders"},
	} {
		for _, change := range []string{"import", "path"} {
			for _, scope := range []string{"worktree", "staged", "refs", "lines"} {
				t.Run(nodes.name+"/"+change+"/"+scope, func(t *testing.T) {
					t.Parallel()
					const importer = "app/orders/extra.py"
					const dependency = "app/payments/service.py"
					files := map[string]string{dependency: "from app.orders import extra # june: ignore[CYC01] exception\n"}
					if change == "import" {
						files[importer] = ""
					}
					env := cycled(t, nodes.among, files)
					edit(t, env, importer, "from app.payments import service\n")
					req := check.Request{Paths: []string{"extra.py"}}
					switch scope {
					case "worktree":
						req.Base = "main"
					case "staged":
						git(t, env.Dir, "add", "-A")
						env = hook(env, nil)
						edit(t, env, dependency, "x = 1\n")
					case "refs":
						commit(t, env)
						env = hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"})
						edit(t, env, dependency, "x = 1\n")
					case "lines":
						list := importer + ":1\n"
						if change == "path" {
							list += importer + ":added\n"
						}
						req.Changed = strings.NewReader(list)
					}
					expect(t, runJune(t, at(env, "app/orders"), req), 1, cycleLine("extra.py", nodes.cycle))
				})
			}
		}
	}
}

func TestCycleGraphFromSubdirectoryReportsExternalCoverage(t *testing.T) {
	t.Parallel()
	for _, source := range []struct{ name, text, code string }{
		{"encoding", "# \xff\n", "june/encoding"},
		{"syntax", "def f(:\n    return (1,\n", "june/parse"},
		{"symlink", "", "june/encoding"},
	} {
		for _, scope := range []string{"worktree", "staged", "refs", "lines"} {
			t.Run(source.name+"/"+scope, func(t *testing.T) {
				t.Parallel()
				const external = "app/payments/broken.py"
				files := map[string]string{"app/orders/extra.py": ""}
				if source.name != "symlink" {
					files[external] = source.text
				}
				env := cycled(t, "", files)
				if source.name == "symlink" {
					if err := os.Symlink("service.py", filepath.Join(env.Dir, external)); err != nil {
						t.Fatal(err)
					}
					commit(t, env)
					git(t, env.Dir, "branch", "-f", "main", "HEAD")
				}
				edit(t, env, "app/orders/extra.py", "from app.payments import service\n")
				req := check.Request{Format: diag.GitHub}
				switch scope {
				case "worktree":
					req.Base = "main"
				case "staged":
					git(t, env.Dir, "add", "-A")
					env = hook(env, nil)
				case "refs":
					commit(t, env)
					env = hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"})
				case "lines":
					req.Changed = strings.NewReader("app/orders/extra.py:1\n")
				}
				if source.name != "symlink" && (scope == "staged" || scope == "refs") {
					edit(t, env, external, "x = 1\n")
				}
				res := runJune(t, at(env, "app/orders"), req)
				if res.Exit != 0 || len(res.Diags) != 1 {
					t.Fatalf("Exit = %d, Out =\n%s\nwant one non-fatal coverage notice", res.Exit, res.Out)
				}
				d := res.Diags[0]
				if d.File != "../payments/broken.py" || d.Code != source.code || d.Kind != diag.Notice || d.Sev != diag.Warning {
					t.Errorf("diagnostic = %+v, want a %s notice for ../payments/broken.py", d, source.code)
				}
				if !strings.Contains(string(res.Out), "file=app/payments/broken.py,") {
					t.Errorf("Out =\n%s\nwant the coverage annotation at the repository-root path", res.Out)
				}
			})
		}
	}
}

func TestCycleGraphFromSubdirectoryHonorsRootExclusionsAndIgnores(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"exclude", "ignores"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			env := cycled(t, "", map[string]string{"app/payments/service.py": "from app.orders import service\n"})
			edit(t, env, "app/orders/service.py", "from app.payments import service\n")
			if source == "exclude" {
				edit(t, env, ".june/config.yml", "exclude: [app/payments/**]\n")
			} else {
				rule := cycleRules("")[".june/rules/CYC01.yml"]
				edit(t, env, ".june/rules/CYC01.yml", strings.Replace(rule, "ignores: [tests/**, app/core/**]", "ignores: [tests/**, app/core/**, app/payments/service.py]", 1))
				examples := "id: CYC01\nvalid:\n  - files: {a.py: \"\"}\ninvalid:\n  - files: {a.py: \"import b\", b.py: \"import a\"}\n"
				edit(t, env, ".june/rules/rule-tests/CYC01-test.yml", examples)
			}
			expect(t, against(t, at(env, "app/orders"), "main"), 0, "")
		})
	}
}

func TestCycleMissingRootsCoverGraphOutsideFindingScope(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "client"} {
		for _, trigger := range []string{"import", "path"} {
			for _, scope := range []string{"worktree", "staged", "refs", "lines"} {
				t.Run(dir+"/"+trigger+"/"+scope, func(t *testing.T) {
					t.Parallel()
					entry, added, back, where := "entry.py", "new.py", "import entry\n", "src/b.py"
					if dir != "" {
						entry, added, back, where = "client/entry.py", "client/new.py", "import client.entry\n", "../src/b.py"
					}
					files := map[string]string{entry: "", "src/b.py": "import a\n", "src/a.py": back}
					if trigger == "path" {
						files[entry] = "import src.b\n"
					}
					for name, body := range cycleRules("") {
						files[name] = body
					}
					env := repo(t, files)
					list := entry + ":1\n"
					if trigger == "import" {
						edit(t, env, entry, "import src.b\n")
					} else {
						edit(t, env, added, "")
						list = added + ":added\n"
					}
					req := check.Request{Paths: []string{"entry.py"}}
					switch scope {
					case "worktree":
						req.Base = "main"
					case "staged":
						git(t, env.Dir, "add", "-A")
						env = hook(env, nil)
						edit(t, env, "src/b.py", "import os\n")
					case "refs":
						commit(t, env)
						env = hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"})
						edit(t, env, "src/b.py", "import os\n")
					case "lines":
						req.Changed = strings.NewReader(list + "src/b.py:1\n")
					}
					res := runJune(t, at(env, dir), req)
					expect(t, res, 0, where+":1:1: june/imports 1 import resolves to nothing, but would under src, which is not in roots. Fix: list src under roots in .june/config.yml, such as roots: [src]\n")
					if got := summaryOf(res); strings.Contains(got, "; imports:") != (trigger == "import") || trigger == "import" && !strings.Contains(got, "; imports: 1 statement checked;") {
						t.Errorf("summary = %q, want only touched statements within the finding scope counted", got)
					}
				})
			}
		}
	}
}

func TestCycleEmptyRootsNoticeNeedsNoInScopeStatement(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "client"} {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"src/a.py": "import os\n", ".june/config.yml": "roots: [missing]\n"}
			for name, body := range cycleRules("") {
				files[name] = body
			}
			env := repo(t, files)
			added, where := "new.py", "src/a.py"
			if dir != "" {
				added, where = "client/new.py", "../src/a.py"
			}
			edit(t, env, added, "")
			res := runJune(t, at(env, dir), check.Request{Base: "main", Paths: []string{"new.py"}})
			expect(t, res, 0, where+":1:1: june/imports roots names missing, which holds no file in the repository, so imports resolve to nothing under it. Fix: set roots in .june/config.yml to the directories your packages live under, such as roots: [src]\n")
		})
	}
}

func TestACycleFindingFingerprintNamesTheCycleAndNeverTheLine(t *testing.T) {
	t.Parallel()
	prints := func(orders, payments string) string {
		env := cycled(t, amongModules, nil)
		edit(t, env, "app/orders/service.py", orders)
		edit(t, env, "app/payments/service.py", payments)
		commit(t, env)
		res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.GitLab})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range res.Files {
			if f.Path == diag.GitLabReport {
				var entries []struct {
					Fingerprint string
					Location    struct {
						Path string
					}
				}
				if err := json.Unmarshal(f.Data, &entries); err != nil || len(entries) == 0 {
					t.Fatalf("report = %s, %v", f.Data, err)
				}
				for _, e := range entries {
					if e.Location.Path == "app/orders/service.py" {
						return e.Fingerprint
					}
				}
			}
		}
		t.Fatal("no finding for the orders service")
		return ""
	}
	plain := prints("from app.payments import service\n", "from app.orders import routes\n")
	if got := prints("import os\n\n\nfrom app.payments import service\n", "from app.orders import routes\n"); got != plain {
		t.Errorf("fingerprints differ with the line: %s vs %s", plain, got)
	}
	if got := prints("from app.payments import routes\n", "from app.orders import routes\n"); got != plain {
		t.Errorf("fingerprints differ with the file the cycle goes through: %s vs %s", plain, got)
	}
}

func TestACycleRuleWithTheKeysOfAnImportsRuleRefusesTheRun(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"from: app/**", "forbid: [app/core/]", "allow: [app/core/**]", "match: app/{module}/", "public: [__init__.py]"} {
		env := cycled(t, amongModules+key+"\n", nil)
		edit(t, env, "app/orders/service.py", "x = 2\n")
		commit(t, env)
		res := against(t, env, "main")
		name := key[:strings.Index(key, ":")]
		if res.Exit != 2 || !strings.Contains(string(res.Out), `rule CYC01 has "`+name+`", which a cycles rule does not read: they belong to kind: imports. Fix: remove `+name) {
			t.Errorf("%s: Exit = %d, Out =\n%s", key, res.Exit, res.Out)
		}
	}
}

func TestVerifyRunsTheSameGraphAsACheck(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, nil)
	res, err := check.Verify(context.Background(), env, check.VerifyRequest{})
	if err != nil || res.Exit != 0 {
		t.Fatalf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
	}
	edit(t, env, ".june/rules/rule-tests/CYC01-test.yml", "id: CYC01\nvalid:\n  - files: {app/orders/service.py: \"from app.payments import service\", app/payments/service.py: \"from app.orders import service\"}\ninvalid:\n  - files: {app/orders/service.py: \"\"}\n")
	res, err = check.Verify(context.Background(), env, check.VerifyRequest{})
	if err != nil || res.Exit != 2 || !strings.Contains(string(res.Out), "rule CYC01 valid example #1 (app/orders/service.py, app/payments/service.py) is reported by the rule (app/orders/service.py:1 import cycle app/orders -> app/payments -> app/orders)") {
		t.Errorf("Verify = %d, %v, Out =\n%s", res.Exit, err, res.Out)
	}
}

func TestTheGraphReportsWhatItCouldNotRead(t *testing.T) {
	t.Parallel()
	env := cycled(t, amongModules, map[string]string{
		"app/payments/legacy.py": "x = 1\n# \xff\n",
		"app/payments/broken.py": "def f(:\n    return (1,\n",
	})
	edit(t, env, "app/orders/service.py", "from app.payments import service\n")
	commit(t, env)
	res := against(t, env, "main")
	if res.Exit != 0 {
		t.Fatalf("Exit = %d, Out =\n%s", res.Exit, res.Out)
	}
	out := string(res.Out)
	for _, want := range []string{
		"app/payments/legacy.py:1:1: june/encoding file not scanned:",
		"app/payments/broken.py:1:1: june/parse file contains a syntax error, so imports may have been missed. Fix: fix the syntax error and run june again",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Out =\n%s\nwant it to contain %q", out, want)
		}
	}
	for _, d := range res.Diags {
		if d.Kind != diag.Notice || d.Sev != diag.Warning {
			t.Errorf("diagnostic = %+v, want a warning notice", d)
		}
	}
}

func TestACycleRuleOnASrcLayoutNeedsRootsAndSaysSo(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		".june/rules/CYC01.yml":                 cycleRules("")[".june/rules/CYC01.yml"],
		".june/rules/rule-tests/CYC01-test.yml": cycleRules("")[".june/rules/rule-tests/CYC01-test.yml"],
		"src/app/__init__.py":                   "",
		"src/app/a.py":                          "x = 1\n",
		"src/app/b.py":                          "from app import a\n",
	}
	env := repo(t, files)
	edit(t, env, "src/app/a.py", "from app import b\n")
	commit(t, env)
	// Without roots nothing resolves: no cycle, and the notice says where the imports would resolve.
	res := against(t, env, "main")
	if res.Exit != 0 || !strings.Contains(string(res.Out), "june/imports 1 import resolves to nothing, but would under src, which is not in roots. Fix: list src under roots in .june/config.yml, such as roots: [src]") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the missing root named", res.Exit, res.Out)
	}
	edit(t, env, ".june/config.yml", "roots: [src]\n")
	res = against(t, env, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "src/app/a.py:1:1: CYC01 import cycle src/app/a.py -> src/app/b.py -> src/app/a.py.") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the cycle under the right root", res.Exit, res.Out)
	}
}

func TestACycleRunFromASubdirectoryJudgesOnlyBelowIt(t *testing.T) {
	t.Parallel()
	env := cycled(t, "", map[string]string{"app/orders/service.py": "from app.payments import service\n"})
	edit(t, env, "app/payments/service.py", "from app.orders import service\n")
	commit(t, env)
	sub := check.Env{Dir: filepath.Join(env.Dir, "app")}
	res := against(t, sub, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "payments/service.py:1:1: CYC01 import cycle app/payments/service.py -> app/orders/service.py -> app/payments/service.py.") {
		t.Errorf("Exit = %d, Out =\n%s", res.Exit, res.Out)
	}
	expect(t, against(t, at(env, "app/orders"), "main"), 0, "")
	if _, err := os.Stat(env.Dir); err != nil {
		t.Fatal(err)
	}
}
