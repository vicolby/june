package check_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

const moduleMsg = "A domain module holds routes.py, schemas.py, service.py and a mirrored tests folder. Fix: add the missing entry."

// layoutRules are the structure rules of a fastapi-style service, written beside the fixture Python rules.
var layoutRules = map[string]string{
	".june/rules/LAYOUT01.yml": `id: LAYOUT01
kind: structure
severity: error
message: "` + moduleMsg + `"
note: Every module is laid out the same way.
match: app/{module}/
ignores: [app/core]
require: [routes.py, schemas.py, service.py, "/tests/{module}/"]
`,
	".june/rules/rule-tests/LAYOUT01-test.yml": `id: LAYOUT01
valid:
  - [app/orders/routes.py, app/orders/schemas.py, app/orders/service.py, tests/orders/test_service.py]
invalid:
  - [app/orders/routes.py, app/orders/schemas.py, tests/orders/test_service.py]
`,
	".june/rules/LAYOUT02.yml": `id: LAYOUT02
kind: structure
severity: warning
message: "The app folder holds main.py and module folders only. Fix: move the file into a module."
match: app/
require: [main.py]
allow: [__init__.py, "*/"]
extra: error
`,
	".june/rules/rule-tests/LAYOUT02-test.yml": `id: LAYOUT02
valid:
  - [app/main.py, app/orders/routes.py]
invalid:
  - [app/main.py, app/helpers.py]
`,
}

// orders is a complete module with its mirrored tests.
var orders = map[string]string{
	"app/main.py": "x = 1\n", "app/orders/routes.py": "x = 1\n", "app/orders/schemas.py": "x = 1\n",
	"app/orders/service.py": "x = 1\n", "tests/orders/test_service.py": "x = 1\n",
}

func layout(t *testing.T, more map[string]string) check.Env {
	t.Helper()
	files := map[string]string{}
	for _, m := range []map[string]string{layoutRules, orders, more} {
		for k, v := range m {
			files[k] = v
		}
	}
	return repo(t, files)
}

func remove(t *testing.T, env check.Env, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(env.Dir, name)); err != nil {
		t.Fatal(err)
	}
}

// legacyRequest judges against main and also lists the legacy violations.
func legacyRequest() check.Request { return check.Request{Base: "main", Legacy: true} }

func TestNewModuleMissingAFileFails(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	for _, f := range []string{"routes.py", "schemas.py"} {
		write(t, filepath.Join(env.Dir, "app/billing", f), "x = 1\n")
	}
	write(t, filepath.Join(env.Dir, "tests/billing/test_x.py"), "x = 1\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, "app/billing:1:1: LAYOUT01 missing app/billing/service.py. "+moduleMsg+"\n  note: Every module is laid out the same way.\n")
	if got, want := summaryOf(res), "june: 1 error, 0 warnings, 0 opt-outs; checked 3 files, 3 changed lines; structure: 2 directories checked"; !strings.HasPrefix(got, want) {
		t.Errorf("summary = %q, want it to start with %q", got, want)
	}
}

func TestUntouchedOldViolationNeverFails(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{"app/old/routes.py": "x = 1\n"}) // an old module missing schemas.py, service.py and its tests
	write(t, filepath.Join(env.Dir, "app/orders/models.py"), "x = 1\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 0, "")
	if strings.Contains(string(res.Out), "app/old") {
		t.Errorf("Out mentions the untouched directory:\n%s", res.Out)
	}
}

func TestLegacyListsUntouchedDirectoriesAsInformation(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{"app/old/routes.py": "x = 1\n"})
	write(t, filepath.Join(env.Dir, "app/orders/models.py"), "x = 1\n")
	commit(t, env)
	res, err := check.Change(context.Background(), env, legacyRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "legacy: app/old:1:1: LAYOUT01 missing app/old/schemas.py. " + moduleMsg + "\n" +
		"legacy: app/old:1:1: LAYOUT01 missing app/old/service.py. " + moduleMsg + "\n" +
		"legacy: app/old:1:1: LAYOUT01 missing tests/old/. " + moduleMsg + "\n"
	if res.Exit != 0 || !strings.HasPrefix(string(res.Out), want) || !strings.Contains(summaryOf(res), "3 legacy violations listed") {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0, the three legacy lines and their count", res.Exit, res.Out)
	}
}

func TestDeletedRequiredFileFails(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	remove(t, env, "app/orders/service.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders:1:1: LAYOUT01 missing app/orders/service.py. "+moduleMsg+"\n  note: Every module is laid out the same way.\n")
}

func TestDeletingOnlyTheMirroredTestsDoesNotActivateTheModule(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	remove(t, env, "tests/orders/test_service.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestEditingARequiredFileTouchesNothing(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{"app/old/routes.py": "x = 1\n"})
	write(t, filepath.Join(env.Dir, "app/old/routes.py"), "x = 2\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestWholeModuleRemovedIsFine(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	for f := range orders {
		if strings.HasPrefix(f, "app/orders/") {
			remove(t, env, f)
		}
	}
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "") // nothing is left of the module to judge
}

func TestWarningStructureRuleReportsWithoutFailing(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/helpers.py"), "x = 1\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 0, "app/helpers.py:1:1: LAYOUT02 unexpected app/helpers.py. The app folder holds main.py and module folders only. Fix: move the file into a module.\n")
	if !strings.Contains(summaryOf(res), "0 errors, 1 warning,") {
		t.Errorf("summary = %q, want one warning", summaryOf(res))
	}
}

func TestUntrackedAndUnstagedChangesAreJudged(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n") // untracked
	remove(t, env, "app/orders/schemas.py")                              // deleted in the worktree, not staged
	res := against(t, env, "main")
	if res.Exit != 1 {
		t.Fatalf("Exit = %d, want 1:\n%s", res.Exit, res.Out)
	}
	for _, want := range []string{"app/billing:1:1: LAYOUT01 missing app/billing/schemas.py", "app/orders:1:1: LAYOUT01 missing app/orders/schemas.py"} {
		if !strings.Contains(string(res.Out), want) {
			t.Errorf("Out lacks %q:\n%s", want, res.Out)
		}
	}
}

func TestStagedChangeIsJudgedOnItsIndex(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	git(t, env.Dir, "add", "app/billing/routes.py")
	write(t, filepath.Join(env.Dir, "app/billing/schemas.py"), "x = 1\n") // untracked, so not in the commit
	res := infer(t, hook(env, nil))
	if res.Exit != 1 || !strings.Contains(string(res.Out), "missing app/billing/schemas.py") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the staged module judged without its untracked file", res.Exit, res.Out)
	}
}

func TestChangedLinesNamesAddedAndDeletedPaths(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{"app/old/routes.py": "x = 1\n"})
	remove(t, env, "app/orders/service.py")
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	res := change(t, env, "app/orders/service.py:deleted\napp/billing/routes.py:added\napp/billing/routes.py:1\n")
	if res.Exit != 1 {
		t.Fatalf("Exit = %d, want 1:\n%s", res.Exit, res.Out)
	}
	out := string(res.Out)
	for _, want := range []string{"app/orders:1:1: LAYOUT01 missing app/orders/service.py", "app/billing:1:1: LAYOUT01 missing app/billing/schemas.py"} {
		if !strings.Contains(out, want) {
			t.Errorf("Out lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "app/old") {
		t.Errorf("Out names the untouched directory:\n%s", out)
	}
}

func TestChangedLinesWithoutPathStatusesJudgesNoStructure(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	remove(t, env, "app/orders/service.py")
	expect(t, change(t, env, "app/main.py:1\n"), 0, "")
}

func TestChangedLinesOutsideGit(t *testing.T) {
	t.Parallel()
	env := tree(t, layoutRules)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	res := change(t, env, "app/billing/routes.py:added\n")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "app/billing:1:1: LAYOUT01 missing app/billing/schemas.py") {
		t.Errorf("Exit = %d, Out =\n%s", res.Exit, res.Out)
	}
}

func TestChangedLinesRefusesAStatusWithoutAPathInTheRepository(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	res := change(t, env, "../x.py:added\n")
	if res.Exit != 2 {
		t.Errorf("Exit = %d, want 2:\n%s", res.Exit, res.Out)
	}
}

func TestStructureFindingsFlowThroughEveryFormat(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	commit(t, env)
	run := func(f diag.Format) check.Result {
		res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: f})
		if err != nil {
			t.Fatal(err)
		}
		if res.Exit != 1 {
			t.Fatalf("%s: Exit = %d, want 1:\n%s", f, res.Exit, res.Out)
		}
		return res
	}
	var doc struct {
		Diagnostics []struct{ Kind, Severity, File, Rule, Message, Note string }
	}
	if err := json.Unmarshal(run(diag.JSON).Out, &doc); err != nil {
		t.Fatal(err)
	}
	var first []string
	for _, d := range doc.Diagnostics {
		first = append(first, d.Kind+" "+d.Severity+" "+d.File+" "+d.Rule)
	}
	if got, want := strings.Join(first, ";"), "finding error app/billing LAYOUT01;finding error app/billing LAYOUT01;finding error app/billing LAYOUT01"; got != want {
		t.Errorf("json = %q, want %q", got, want)
	}
	for f, want := range map[diag.Format]string{
		diag.GitHub: "::error file=app/billing,line=1,col=1,title=LAYOUT01::missing app/billing/schemas.py.",
		diag.SARIF:  `"uri": "app/billing"`,
	} {
		if out := string(run(f).Out); !strings.Contains(out, want) {
			t.Errorf("%s output lacks %q:\n%s", f, want, out)
		}
	}
	res := run(diag.GitLab)
	var report []struct {
		CheckName   string `json:"check_name"`
		Fingerprint string
		Severity    string
		Location    struct{ Path string }
	}
	if len(res.Files) != 1 {
		t.Fatalf("gitlab files = %v", res.Files)
	}
	if err := json.Unmarshal(res.Files[0].Data, &report); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range report {
		if e.CheckName != "LAYOUT01" || e.Severity != "major" || e.Location.Path != "app/billing" || len(e.Fingerprint) != 64 || seen[e.Fingerprint] {
			t.Errorf("entry = %+v, want a distinct fingerprint for each of three LAYOUT01 findings on app/billing", e)
		}
		seen[e.Fingerprint] = true
	}
	if len(report) != 3 {
		t.Errorf("gitlab report holds %d entries, want 3", len(report))
	}
}

func TestStructureFingerprintsSurviveRewordingJunesWords(t *testing.T) {
	t.Parallel()
	// COMPATIBILITY.md: the fingerprint hashes the repository-root path, the rule id, the rule's message and the missing
	// path, and not june's own words.
	gitlab := func(data []byte) []string {
		var report []struct{ Description, Fingerprint string }
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		var prints []string
		for _, e := range report {
			prints = append(prints, e.Fingerprint)
		}
		return prints
	}
	run := func(env check.Env) ([]string, check.Result) {
		res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.GitLab})
		if err != nil || res.Exit != 1 || len(res.Files) != 1 {
			t.Fatalf("Change = %d, %v, %v", res.Exit, res.Files, err)
		}
		return gitlab(res.Files[0].Data), res
	}
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	commit(t, env)
	prints, res := run(env)
	if len(prints) != 3 {
		t.Fatalf("fingerprints = %v, want one for each of three missing paths", prints)
	}
	reworded := slices.Clone(res.Diags)
	for i, d := range reworded {
		if !strings.HasPrefix(d.Msg, "missing ") {
			t.Fatalf("diagnostic %+v is not a missing-path finding", d)
		}
		reworded[i].Msg = "required but absent: " + strings.TrimPrefix(d.Msg, "missing ")
	}
	_, files := diag.Render(reworded, "", diag.GitLab)
	if got := gitlab(files[0].Data); !slices.Equal(got, prints) {
		t.Errorf("rewording june's words changed the fingerprints: %v, want %v", got, prints)
	}
	if prints[0] == prints[1] || prints[1] == prints[2] || prints[0] == prints[2] {
		t.Errorf("fingerprints = %v, want each missing path to give its own", prints)
	}
	other := layout(t, map[string]string{".june/rules/LAYOUT01.yml": strings.Replace(layoutRules[".june/rules/LAYOUT01.yml"], moduleMsg, "Modules mirror the template. Fix: add the missing entry.", 1)})
	write(t, filepath.Join(other.Dir, "app/billing/routes.py"), "x = 1\n")
	commit(t, other)
	for _, p := range func() []string { p, _ := run(other); return p }() {
		if slices.Contains(prints, p) {
			t.Errorf("fingerprint %s survived a change to the rule's message", p)
		}
	}
}

func TestStructureFromASubdirectoryUsesRepositoryRootPaths(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	commit(t, env)
	env.Dir = filepath.Join(env.Dir, "app")
	res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.GitHub})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"::error file=app/billing,", "billing:1:1: LAYOUT01 missing app/billing/schemas.py."} {
		if !strings.Contains(string(res.Out), want) {
			t.Errorf("Out lacks %q:\n%s", want, res.Out)
		}
	}
}

func TestStructureHonoursExcludes(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/billing/routes.py"), "x = 1\n")
	commit(t, env)
	res, err := check.Change(context.Background(), env, check.Request{Base: "main", Exclude: []string{"app/billing"}})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, res, 0, "")
}

func TestNonStructureRunsAreUnchangedByStructureRules(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	write(t, filepath.Join(env.Dir, "app/orders/routes.py"), "x = 1\n"+old)
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/routes.py:2:9: "+py012)
}

func TestVerifyCountsStructureRulesAndExamples(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	res, err := check.Verify(context.Background(), env, check.VerifyRequest{})
	if err != nil || res.Exit != 0 || !strings.Contains(string(res.Out), "verified 7 rules,") {
		t.Errorf("Verify = %d, %q, %v, want the five Python and two structure rules", res.Exit, res.Out, err)
	}
}

func TestVerifyRefusesStructureExamplesThatMisbehave(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{".june/rules/rule-tests/LAYOUT02-test.yml": "id: LAYOUT02\nvalid: [[app/helpers.py]]\ninvalid: [[app/main.py]]\n"})
	res, err := check.Verify(context.Background(), env, check.VerifyRequest{Format: diag.JSON})
	if err != nil || res.Exit != 2 {
		t.Fatalf("Verify = %d, %v, want 2", res.Exit, err)
	}
	var doc struct {
		Diagnostics []struct {
			Kind, File, Rule string
			Example          struct {
				List  string
				Index int
			}
		}
	}
	if err := json.Unmarshal(res.Out, &doc); err != nil {
		t.Fatal(err)
	}
	lists := map[string]int{}
	for _, d := range doc.Diagnostics {
		if d.File != ".june/rules/rule-tests/LAYOUT02-test.yml" || d.Rule != "LAYOUT02" {
			t.Errorf("diagnostic = %+v, want the examples file and the rule", d)
		}
		lists[d.Example.List] = d.Example.Index
	}
	if len(doc.Diagnostics) != 2 || lists["valid"] != 1 || lists["invalid"] != 1 {
		t.Errorf("diagnostics = %+v, want the valid and the invalid example named", doc.Diagnostics)
	}
}

func TestRenamedRequiredFileFails(t *testing.T) {
	t.Parallel()
	env := layout(t, nil)
	git(t, env.Dir, "mv", "app/orders/service.py", "app/orders/svc.py")
	commit(t, env)
	res := against(t, env, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "app/orders:1:1: LAYOUT01 missing app/orders/service.py.") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the renamed-away file reported missing", res.Exit, res.Out)
	}
}

func TestOldExtraEntryDoesNotFailWhenAnotherIsAdded(t *testing.T) {
	t.Parallel()
	env := layout(t, map[string]string{"app/utils.py": "x = 1\n"}) // an old stray file in app/
	write(t, filepath.Join(env.Dir, "app/orders/models.py"), "x = 1\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestStructureNormalizesDeletedRequiredIndexEntries(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "core.ignorestat"} {
		for _, name := range []string{"app/orders/service.py", "app/orders/manifest.json"} {
			t.Run(flag+"/"+name, func(t *testing.T) {
				env := layout(t, map[string]string{
					"app/orders/manifest.json":                 "{}\n",
					".june/rules/LAYOUT01.yml":                 strings.Replace(layoutRules[".june/rules/LAYOUT01.yml"], "service.py,", "service.py, manifest.json,", 1),
					".june/rules/rule-tests/LAYOUT01-test.yml": strings.ReplaceAll(layoutRules[".june/rules/rule-tests/LAYOUT01-test.yml"], "tests/orders/test_service.py]", "app/orders/manifest.json, tests/orders/test_service.py]"),
				})
				if flag == "core.ignorestat" {
					git(t, env.Dir, "config", flag, "true")
					git(t, env.Dir, "update-index", "--really-refresh")
				} else {
					git(t, env.Dir, "update-index", "--"+flag, "--", name)
				}
				indexPath := filepath.Join(env.Dir, ".git", "index")
				before, err := os.ReadFile(indexPath)
				if err != nil {
					t.Fatal(err)
				}
				remove(t, env, name)
				for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app")} {
					res := against(t, check.Env{Dir: dir}, "main")
					if res.Exit != 1 || !strings.Contains(string(res.Out), "LAYOUT01 missing "+name+".") {
						t.Errorf("Exit = %d, Out =\n%s\nwant the required deletion reported from %s", res.Exit, res.Out, dir)
					}
				}
				after, err := os.ReadFile(indexPath)
				if err != nil || string(after) != string(before) {
					t.Fatalf("structure check changed the caller's index: %v", err)
				}
			})
		}
	}
}

func TestExternalChangesLeaveOldIncompleteModuleSilent(t *testing.T) {
	for _, action := range []string{"add", "delete", "rename"} {
		t.Run(action, func(t *testing.T) {
			env := layout(t, map[string]string{"app/legacy/routes.py": "x = 1\n", "tests/legacy/test_old.py": "x = 1\n"})
			switch action {
			case "add":
				write(t, filepath.Join(env.Dir, "tests/legacy/test_routes.py"), "x = 1\n")
			case "delete":
				remove(t, env, "tests/legacy/test_old.py")
			case "rename":
				git(t, env.Dir, "mv", "tests/legacy/test_old.py", "tests/legacy/test_routes.py")
			}
			commit(t, env)
			res := against(t, env, "main")
			expect(t, res, 0, "")
			if strings.Contains(summaryOf(res), "structure:") {
				t.Errorf("summary = %q, want no matched directories activated", summaryOf(res))
			}
		})
	}
}

func TestExistingExtraDirectoryRemainsLegacyAfterDescendantChanges(t *testing.T) {
	for _, action := range []string{"add", "rename", "replace"} {
		t.Run(action, func(t *testing.T) {
			env := layout(t, map[string]string{
				"app/helpers/old.py":       "x = 1\n",
				".june/rules/LAYOUT01.yml": strings.Replace(layoutRules[".june/rules/LAYOUT01.yml"], "ignores: [app/core]", "ignores: [app/core, app/helpers]", 1),
				".june/rules/LAYOUT02.yml": strings.Replace(strings.Replace(layoutRules[".june/rules/LAYOUT02.yml"], "severity: warning", "severity: error", 1), `allow: [__init__.py, "*/"]`, "allow: [__init__.py, orders/]", 1),
			})
			if action == "rename" {
				git(t, env.Dir, "mv", "app/helpers/old.py", "app/helpers/new.py")
			} else {
				write(t, filepath.Join(env.Dir, "app/helpers/new.py"), "x = 1\n")
				if action == "replace" {
					remove(t, env, "app/helpers/old.py")
				}
			}
			commit(t, env)
			expect(t, against(t, env, "main"), 0, "")
			res, err := check.Change(context.Background(), env, legacyRequest())
			if err != nil || res.Exit != 0 || !strings.Contains(string(res.Out), "legacy: app/helpers:1:1: LAYOUT02 unexpected app/helpers/.") {
				t.Errorf("legacy = %d, %s, %v, want the old directory listed as information", res.Exit, res.Out, err)
			}
		})
	}
}

func TestStructurePreservesSparseRequiredFiles(t *testing.T) {
	env := layout(t, nil)
	git(t, env.Dir, "sparse-checkout", "init", "--no-cone")
	git(t, env.Dir, "sparse-checkout", "set", "--no-cone", "/.june/", "/app/main.py", "/app/orders/routes.py", "/app/orders/schemas.py", "/tests/")
	missing := filepath.Join(env.Dir, "app/orders/service.py")
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("required file is not absent from sparse checkout: %v", err)
	}
	write(t, filepath.Join(env.Dir, "app/orders/models.py"), "x = 1\n")
	indexPath := filepath.Join(env.Dir, ".git", "index")
	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, against(t, env, "main"), 0, "")
	for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app")} {
		expect(t, change(t, check.Env{Dir: dir}, "app/orders/models.py:added\n"), 0, "")
	}
	after, err := os.ReadFile(indexPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("structure check changed the sparse index: %v", err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("structure check restored a sparse file: %v", err)
	}
}

func TestStructureRefRangeUsesItsCommitTree(t *testing.T) {
	env := layout(t, nil)
	remove(t, env, "app/orders/service.py")
	commit(t, env)
	tip := revParse(t, env.Dir, "HEAD")
	write(t, filepath.Join(env.Dir, "app/orders/service.py"), "x = 1\n")
	refs := hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": tip})
	res := infer(t, refs)
	if res.Exit != 1 || !strings.Contains(string(res.Out), "LAYOUT01 missing app/orders/service.py.") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the committed deletion despite the restored worktree file", res.Exit, res.Out)
	}
}

func TestStructureScopePreservesDirectoryHistory(t *testing.T) {
	for _, snapshot := range []string{"local", "assumed", "ignorestat", "committed", "staged", "refs", "list"} {
		for _, scope := range []string{"exclude", "config", "paths", "subdirectory"} {
			for _, old := range []bool{false, true} {
				name := snapshot + "/" + scope + "/new"
				if old {
					name = snapshot + "/" + scope + "/old"
				}
				t.Run(name, func(t *testing.T) {
					files := map[string]string{
						"app/main.py":                            "x = 1\n",
						".june/rules/LAYOUT.yml":                 "id: LAYOUT\nkind: structure\nseverity: error\nmessage: 'Fix: move the extra entry'\nmatch: app/\nrequire: [main.py]\nextra: error\n",
						".june/rules/rule-tests/LAYOUT-test.yml": "id: LAYOUT\nvalid: [[app/main.py]]\ninvalid: [[app/main.py, app/stray.py]]\n",
					}
					if old {
						files["app/helpers/generated.py"] = "x = 1\n"
					}
					if scope == "config" {
						files[".june/config.yml"] = "exclude: ['**/generated.py']\n"
					}
					env := repo(t, files)
					if snapshot == "assumed" && old {
						git(t, env.Dir, "update-index", "--assume-unchanged", "app/helpers/generated.py")
					}
					if snapshot == "ignorestat" {
						git(t, env.Dir, "config", "core.ignorestat", "true")
						git(t, env.Dir, "update-index", "--really-refresh")
					}
					status := "added"
					if old {
						remove(t, env, "app/helpers/generated.py")
						status = "deleted"
					} else {
						write(t, filepath.Join(env.Dir, "app/helpers/generated.py"), "x = 1\n")
					}
					write(t, filepath.Join(env.Dir, "app/helpers/manual/inside.py"), "x = 1\n")
					req := check.Request{Base: "main", Legacy: true}
					switch snapshot {
					case "committed":
						commit(t, env)
					case "staged":
						git(t, env.Dir, "add", "-A")
						env.Vars = map[string]string{"PRE_COMMIT": "1"}
						req.Base = ""
					case "refs":
						commit(t, env)
						env.Vars = map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"}
						req.Base = ""
					case "list":
						req.Base = ""
						req.Changed = strings.NewReader("app/helpers/generated.py:" + status + "\napp/helpers/manual/inside.py:added\n")
					}
					switch scope {
					case "exclude":
						req.Exclude = []string{"**/generated.py"}
					case "paths":
						req.Paths = []string{"app/helpers/manual"}
					case "subdirectory":
						env.Dir = filepath.Join(env.Dir, "app/helpers/manual")
					}
					res, err := check.Change(context.Background(), env, req)
					if err != nil {
						t.Fatal(err)
					}
					if old {
						if res.Exit != 0 {
							t.Errorf("Exit = %d, Out =\n%s\nwant existing helpers directory to remain legacy", res.Exit, res.Out)
						}
						if scope == "exclude" || scope == "config" {
							if len(res.Diags) != 1 || res.Diags[0].Kind != diag.Legacy || res.Diags[0].Path != "app/helpers" {
								t.Errorf("diagnostics = %+v, want the existing directory listed as legacy", res.Diags)
							}
						}
					} else if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Path != "app/helpers/manual/inside.py" || res.Diags[0].Kind != diag.Finding {
						t.Errorf("Exit = %d, diagnostics = %+v, Out =\n%s\nwant the new extra directory reported on its in-scope added file", res.Exit, res.Diags, res.Out)
					}
				})
			}
		}
	}
}

func TestStructureSuppliedListUsesCurrentEntryKinds(t *testing.T) {
	for _, replacement := range []string{"file-to-directory", "file-to-empty-directory", "directory-to-file", "deleted-file", "file", "directory", "symlink"} {
		for _, state := range []string{"unstaged", "staged", "assumed"} {
			if state == "assumed" && replacement != "file-to-directory" && replacement != "deleted-file" {
				continue
			}
			for _, subdir := range []bool{false, true} {
				name := replacement + "/" + state + "/root"
				if subdir {
					name = replacement + "/" + state + "/subdirectory"
				}
				t.Run(name, func(t *testing.T) {
					required := "config"
					original := "app/config"
					if replacement == "directory-to-file" || replacement == "directory" {
						required += "/"
						original += "/settings.yml"
					}
					env := repo(t, map[string]string{
						original:                                "settings\n",
						".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore the required entry'\nmatch: app/\nrequire: [" + required + "]\n",
						".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[" + original + "]]\ninvalid: [[app/keep.txt]]\n",
					})
					if state == "assumed" {
						git(t, env.Dir, "update-index", "--assume-unchanged", original)
					}
					list := "app/changed.txt:added\n"
					write(t, filepath.Join(env.Dir, "app/changed.txt"), "change\n")
					wantExit := 0
					switch replacement {
					case "file-to-directory", "file-to-empty-directory":
						remove(t, env, original)
						if replacement == "file-to-directory" {
							write(t, filepath.Join(env.Dir, "app/config/settings.yml"), "settings\n")
							list += "app/config/settings.yml:added\n"
						} else if err := os.Mkdir(filepath.Join(env.Dir, "app/config"), 0o755); err != nil {
							t.Fatal(err)
						}
						list += "app/config:deleted\n"
						wantExit = 1
					case "directory-to-file":
						remove(t, env, original)
						remove(t, env, "app/config")
						write(t, filepath.Join(env.Dir, "app/config"), "settings\n")
						list += "app/config/settings.yml:deleted\napp/config:added\n"
						wantExit = 1
					case "deleted-file":
						remove(t, env, original)
						list += "app/config:deleted\n"
						wantExit = 1
					case "symlink":
						remove(t, env, original)
						if err := os.Symlink("missing-target", filepath.Join(env.Dir, original)); err != nil {
							t.Fatal(err)
						}
					}
					if state == "staged" {
						git(t, env.Dir, "add", "-A")
					}
					indexPath := filepath.Join(env.Dir, ".git/index")
					before, err := os.ReadFile(indexPath)
					if err != nil {
						t.Fatal(err)
					}
					if subdir {
						env.Dir = filepath.Join(env.Dir, "app")
					}
					res := change(t, env, list)
					if res.Exit != wantExit {
						t.Fatalf("Exit = %d, Out =\n%s\nwant %d for actual worktree entry kind", res.Exit, res.Out, wantExit)
					}
					if wantExit == 1 && (len(res.Diags) != 1 || res.Diags[0].Path != "app" || res.Diags[0].Msg != "missing app/"+required+". Fix: restore the required entry") {
						t.Errorf("diagnostics = %+v, want only the missing required entry", res.Diags)
					}
					after, err := os.ReadFile(indexPath)
					if err != nil || string(before) != string(after) {
						t.Fatalf("supplied-list check changed the caller's index: %v", err)
					}
				})
			}
		}
	}
}

func TestStructureRejectsDescendantsBelowSymlinkReplacements(t *testing.T) {
	for _, rule := range []string{"require", "allow"} {
		for _, sparse := range []bool{false, true} {
			for _, dangling := range []bool{false, true} {
				name := rule
				if sparse {
					name += "/sparse"
				}
				if dangling {
					name += "/dangling"
				}
				t.Run(name, func(t *testing.T) {
					body := "require: [config/]\n"
					valid := "[app/config/settings.yml]"
					if rule == "allow" {
						body = "require: [main.py]\nallow: ['*/']\nextra: error\n"
						valid = "[app/main.py, app/config/settings.yml]"
					}
					env := repo(t, map[string]string{
						"app/main.py": "x = 1\n", "app/config/settings.yml": "settings\n",
						".june/rules/LINK.yml":                 "id: LINK\nkind: structure\nseverity: error\nmessage: 'Fix: restore the directory'\nmatch: app/\n" + body,
						".june/rules/rule-tests/LINK-test.yml": "id: LINK\nvalid: [" + valid + "]\ninvalid: [[app/wrong.txt]]\n",
					})
					if sparse {
						git(t, env.Dir, "update-index", "--skip-worktree", "app/config/settings.yml")
					}
					if err := os.Mkdir(filepath.Join(env.Dir, "configs"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(filepath.Join(env.Dir, "app/config/settings.yml"), filepath.Join(env.Dir, "configs/settings.yml")); err != nil {
						t.Fatal(err)
					}
					remove(t, env, "app/config")
					target := "../configs"
					if dangling {
						target = "../missing"
					}
					if err := os.Symlink(target, filepath.Join(env.Dir, "app/config")); err != nil {
						t.Fatal(err)
					}
					write(t, filepath.Join(env.Dir, "app/other/keep.txt"), "keep\n")
					for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app")} {
						for _, excluded := range []string{"", "**/settings.yml", "config"} {
							req := check.Request{Changed: strings.NewReader("app/config/settings.yml:deleted\napp/config:added\nconfigs/settings.yml:added\napp/other/keep.txt:added\n")}
							if excluded != "" {
								pattern := excluded
								if excluded == "config" && dir == env.Dir {
									pattern = "app/config"
								}
								req.Exclude = []string{pattern}
							}
							res, err := check.Change(context.Background(), check.Env{Dir: dir}, req)
							if err != nil {
								t.Fatal(err)
							}
							if rule == "allow" && excluded == "config" {
								if res.Exit != 0 || len(res.Diags) != 0 {
									t.Errorf("excluded symlink: Exit = %d, Out = %s, want a clean verdict", res.Exit, res.Out)
								}
								continue
							}
							want := "missing app/config/. Fix: restore the directory"
							if rule == "allow" {
								want = "unexpected app/config. Fix: restore the directory"
							}
							if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Msg != want {
								t.Errorf("Exit = %d, diagnostics = %+v, Out =\n%s\nwant the symlink treated as a leaf from %s with exclude %q", res.Exit, res.Diags, res.Out, dir, excluded)
							}
						}
					}
				})
			}
		}
	}
}

func TestStructureDiscoveryIgnoresInaccessibleExcludedDirectories(t *testing.T) {
	for _, mode := range []string{"nongit", "list", "git", "sparse-list", "sparse-git"} {
		for _, config := range []bool{false, true} {
			for _, active := range []bool{false, true} {
				name := mode
				if config {
					name += "/config"
				} else {
					name += "/flag"
				}
				if active {
					name += "/active"
				} else {
					name += "/content-only"
				}
				t.Run(name, func(t *testing.T) {
					files := map[string]string{
						"app/main.py": "x = 1\n", "vendor/hidden.py": "x = 1\n",
						".june/rules/ACCESS.yml":                 "id: ACCESS\nkind: structure\nseverity: error\nmessage: 'Fix: restore main'\nmatch: app/\nrequire: [main.py]\n",
						".june/rules/rule-tests/ACCESS-test.yml": "id: ACCESS\nvalid: [[app/main.py]]\ninvalid: [[app/other.txt]]\n",
					}
					if config {
						files[".june/config.yml"] = "exclude: [vendor]\n"
					}
					var env check.Env
					if mode == "nongit" {
						env = tree(t, files)
					} else {
						env = repo(t, files)
					}
					if strings.HasPrefix(mode, "sparse-") {
						git(t, env.Dir, "update-index", "--skip-worktree", "vendor/hidden.py")
					}
					list := "app/main.py:1\n"
					if active {
						write(t, filepath.Join(env.Dir, "app/new.txt"), "new\n")
						list += "app/new.txt:added\n"
					}
					vendor := filepath.Join(env.Dir, "vendor")
					if err := os.Chmod(vendor, 0); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(vendor, 0o755) })
					if _, err := os.ReadDir(vendor); err == nil {
						t.Skip("permissions do not prevent directory reads on this platform")
					}
					for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app")} {
						if dir != env.Dir && (!config || mode == "nongit") {
							continue
						}
						req := check.Request{Changed: strings.NewReader(list)}
						if strings.HasSuffix(mode, "git") && mode != "nongit" {
							req.Base, req.Changed = "main", nil
						}
						if !config {
							req.Exclude = []string{"vendor"}
						}
						res, err := check.Change(context.Background(), check.Env{Dir: dir}, req)
						if err != nil || res.Exit != 0 || len(res.Diags) != 0 {
							t.Errorf("Change = %d, %s, %v, want excluded inaccessible paths to leave a clean verdict from %s", res.Exit, res.Out, err, dir)
						}
					}
				})
			}
		}
	}
}

func TestStructureDiscoveryRefusesInaccessibleIncludedDirectories(t *testing.T) {
	for _, mode := range []string{"nongit", "list", "sparse-git"} {
		t.Run(mode, func(t *testing.T) {
			files := map[string]string{
				"app/main.py": "x = 1\n", "vendor/hidden.py": "x = 1\n",
				".june/rules/ACCESS.yml":                 "id: ACCESS\nkind: structure\nseverity: error\nmessage: 'Fix: restore main'\nmatch: app/\nrequire: [main.py]\n",
				".june/rules/rule-tests/ACCESS-test.yml": "id: ACCESS\nvalid: [[app/main.py]]\ninvalid: [[app/other.txt]]\n",
			}
			var env check.Env
			if mode == "nongit" {
				env = tree(t, files)
			} else {
				env = repo(t, files)
			}
			if mode == "sparse-git" {
				git(t, env.Dir, "update-index", "--skip-worktree", "vendor/hidden.py")
			}
			vendor := filepath.Join(env.Dir, "vendor")
			if err := os.Chmod(vendor, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(vendor, 0o755) })
			if _, err := os.ReadDir(vendor); err == nil {
				t.Skip("permissions do not prevent directory reads on this platform")
			}
			req := check.Request{Changed: strings.NewReader("app/main.py:1\n")}
			if mode == "sparse-git" {
				req.Base, req.Changed = "main", nil
			}
			res, err := check.Change(context.Background(), env, req)
			if err != nil || res.Exit != 2 {
				t.Errorf("Change = %d, %s, %v, want a refusal for inaccessible included paths", res.Exit, res.Out, err)
			}
		})
	}
}

func TestStructureNonGitExclusionsPreserveEntryMembership(t *testing.T) {
	for _, requirement := range []string{"main.py", "config/"} {
		for _, viaConfig := range []bool{false, true} {
			name := requirement + "/flag"
			if viaConfig {
				name = requirement + "/config"
			}
			t.Run(name, func(t *testing.T) {
				entry := "app/" + requirement
				if strings.HasSuffix(entry, "/") {
					entry += "settings.yml"
				}
				files := map[string]string{
					entry:                                   "settings\n",
					".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore entry'\nmatch: app/\nrequire: [" + requirement + "]\n",
					".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[" + entry + "]]\ninvalid: [[app/other.txt]]\n",
				}
				pattern := "app/" + strings.TrimSuffix(requirement, "/")
				if viaConfig {
					files[".june/config.yml"] = "exclude: [" + pattern + "]\n"
				}
				env := tree(t, files)
				write(t, filepath.Join(env.Dir, "app/new.txt"), "new\n")
				req := check.Request{Changed: strings.NewReader("app/new.txt:added\n")}
				if !viaConfig {
					req.Exclude = []string{pattern}
				}
				res, err := check.Change(context.Background(), env, req)
				if err != nil || res.Exit != 0 || len(res.Diags) != 0 {
					t.Errorf("Change = %d, %s, %v, want excluded existing requirements retained", res.Exit, res.Out, err)
				}
			})
		}
	}
	for _, old := range []bool{false, true} {
		for _, excluded := range []string{"app/helpers/generated.py", "app/helpers/generated"} {
			name := excluded + "/new"
			if old {
				name = excluded + "/old"
			}
			t.Run(name, func(t *testing.T) {
				entry := excluded
				if strings.HasSuffix(excluded, "/generated") {
					entry += "/data.txt"
				}
				files := map[string]string{
					"app/main.py":                           "main\n",
					".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: move extra entry'\nmatch: app/\nrequire: [main.py]\nextra: error\n",
					".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[app/main.py]]\ninvalid: [[app/main.py, app/extra.txt]]\n",
				}
				if old {
					files[entry] = "old\n"
				}
				env := tree(t, files)
				list := "app/helpers/manual.py:added\n"
				if !old {
					list += entry + ":added\n"
					write(t, filepath.Join(env.Dir, entry), "new\n")
				}
				write(t, filepath.Join(env.Dir, "app/helpers/manual.py"), "x = 1\n")
				res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader(list), Exclude: []string{excluded}, Legacy: true})
				if err != nil {
					t.Fatal(err)
				}
				if old {
					if res.Exit != 0 || len(res.Diags) != 1 || res.Diags[0].Kind != diag.Legacy {
						t.Errorf("Change = %d, %s, want old extra directory to remain legacy", res.Exit, res.Out)
					}
				} else if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Path != "app/helpers/manual.py" {
					t.Errorf("Change = %d, %s, want new extra directory reported on its in-scope addition", res.Exit, res.Out)
				}
			})
		}
	}
}

func TestStructureLocalGitRejectsSparseDescendantsOfReplacements(t *testing.T) {
	for _, rule := range []string{"require", "allow"} {
		for _, kind := range []string{"sparse", "dangling-symlink", "directory-symlink", "file"} {
			t.Run(rule+"/"+kind, func(t *testing.T) {
				body := "require: [config/]\n"
				valid := "[app/config/settings.yml]"
				if rule == "allow" {
					body = "require: [main.py]\nallow: ['*/']\nextra: error\n"
					valid = "[app/main.py, app/config/settings.yml]"
				}
				env := repo(t, map[string]string{
					"app/main.py": "x = 1\n", "app/config/settings.yml": "settings\n",
					".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore directory'\nmatch: app/\n" + body,
					".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [" + valid + "]\ninvalid: [[app/other.txt]]\n",
				})
				git(t, env.Dir, "update-index", "--skip-worktree", "app/config/settings.yml")
				remove(t, env, "app/config/settings.yml")
				remove(t, env, "app/config")
				if kind == "file" {
					write(t, filepath.Join(env.Dir, "app/config"), "config\n")
				} else if kind != "sparse" {
					target := "../missing"
					if kind == "directory-symlink" {
						write(t, filepath.Join(env.Dir, "configs/settings.yml"), "settings\n")
						target = "../configs"
					}
					if err := os.Symlink(target, filepath.Join(env.Dir, "app/config")); err != nil {
						t.Fatal(err)
					}
				}
				write(t, filepath.Join(env.Dir, "app/other/keep.txt"), "keep\n")
				alias := filepath.Join(env.Dir, "nested-alias")
				if err := os.Symlink("app/other", alias); err != nil {
					t.Fatal(err)
				}
				indexPath := filepath.Join(env.Dir, ".git/index")
				before, err := os.ReadFile(indexPath)
				if err != nil {
					t.Fatal(err)
				}
				for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app"), filepath.Join(env.Dir, "app/other"), alias} {
					for _, excluded := range []bool{false, true} {
						req := check.Request{Base: "main"}
						if excluded {
							req.Exclude = []string{"**/settings.yml"}
						}
						res, err := check.Change(context.Background(), check.Env{Dir: dir}, req)
						if err != nil {
							t.Fatal(err)
						}
						if kind == "sparse" || rule == "allow" && (dir == filepath.Join(env.Dir, "app/other") || dir == alias) {
							if res.Exit != 0 || len(res.Diags) != 0 {
								t.Errorf("Change = %d, %s, want a clean verdict for sparse absence or out-of-scope extras from %s, excluded=%v", res.Exit, res.Out, dir, excluded)
							}
							continue
						}
						want := "missing app/config/. Fix: restore directory"
						if rule == "allow" {
							want = "unexpected app/config. Fix: restore directory"
						}
						if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Msg != want {
							t.Errorf("Change = %d, %s, want the replacement treated as a leaf from %s", res.Exit, res.Out, dir)
						}
					}
				}
				after, err := os.ReadFile(indexPath)
				if err != nil || string(before) != string(after) {
					t.Fatalf("check changed caller index: %v", err)
				}
			})
		}
	}
}

func TestStructureExcludedAncestorsCannotKeepReplacedDescendants(t *testing.T) {
	for _, mode := range []string{"git", "list"} {
		for _, kind := range []string{"sparse", "file", "symlink", "directory"} {
			t.Run(mode+"/"+kind, func(t *testing.T) {
				required, original := "config/", "app/config/settings.yml"
				if kind == "directory" {
					required, original = "config", "app/config"
				}
				env := repo(t, map[string]string{
					"app/main.py": "x = 1\n", original: "settings\n",
					".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore entry'\nmatch: app/\nrequire: [" + required + "]\n",
					".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[" + original + "]]\ninvalid: [[app/main.py]]\n",
				})
				git(t, env.Dir, "update-index", "--skip-worktree", original)
				remove(t, env, original)
				if kind != "directory" {
					remove(t, env, "app/config")
				}
				list := "app/new.txt:added\n"
				switch kind {
				case "file":
					write(t, filepath.Join(env.Dir, "app/config"), "replacement\n")
					list += "app/config:added\n"
				case "symlink":
					if err := os.Symlink("../missing", filepath.Join(env.Dir, "app/config")); err != nil {
						t.Fatal(err)
					}
					list += "app/config:added\n"
				case "directory":
					write(t, filepath.Join(env.Dir, "app/config/new.yml"), "replacement\n")
					list += "app/config/new.yml:added\n"
				}
				write(t, filepath.Join(env.Dir, "app/new.txt"), "new\n")
				for _, dir := range []string{env.Dir, filepath.Join(env.Dir, "app")} {
					excluded := "app/config"
					if dir != env.Dir {
						excluded = "config"
					}
					req := check.Request{Exclude: []string{excluded}}
					if mode == "list" {
						req.Changed = strings.NewReader(list)
					} else {
						req.Base = "main"
					}
					res, err := check.Change(context.Background(), check.Env{Dir: dir}, req)
					if err != nil {
						t.Fatal(err)
					}
					if kind == "sparse" {
						if res.Exit != 0 {
							t.Errorf("sparse absence: Exit = %d, Out = %s", res.Exit, res.Out)
						}
					} else if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Msg != "missing app/"+required+". Fix: restore entry" {
						t.Errorf("Change = %d, %s, want excluded replacement to invalidate the old entry kind", res.Exit, res.Out)
					}
				}
			})
		}
	}
}

func TestStructurePreservesUnreadableExcludedDirectoryMembership(t *testing.T) {
	for _, rule := range []string{"require", "extra"} {
		t.Run(rule, func(t *testing.T) {
			body, valid, hidden, addition := "require: [config/]\n", "[app/config/settings.yml]", "app/config", "app/new.txt"
			if rule == "extra" {
				body, valid, hidden, addition = "require: [main.py]\nextra: error\n", "[app/main.py]", "app/helpers/generated", "app/helpers/manual.py"
			}
			env := tree(t, map[string]string{
				"app/main.py": "x = 1\n", hidden + "/settings.yml": "settings\n",
				".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore entry'\nmatch: app/\n" + body,
				".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [" + valid + "]\ninvalid: [[app/wrong.txt]]\n",
			})
			write(t, filepath.Join(env.Dir, addition), "x = 1\n")
			hiddenPath := filepath.Join(env.Dir, hidden)
			if err := os.Chmod(hiddenPath, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(hiddenPath, 0o755) })
			if _, err := os.ReadDir(hiddenPath); err == nil {
				t.Skip("permissions do not prevent directory reads")
			}
			res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader(addition + ":added\n"), Exclude: []string{hidden}, Legacy: true})
			if err != nil || res.Exit != 0 {
				t.Errorf("Change = %d, %s, %v, want known directory membership preserved", res.Exit, res.Out, err)
			}
			if rule == "extra" && (len(res.Diags) != 1 || res.Diags[0].Kind != diag.Legacy) {
				t.Errorf("diagnostics = %+v, want the existing extra directory to stay legacy", res.Diags)
			}
		})
	}
}

func TestStructureRefusesWhatAnUnreadableExcludedDirectoryHides(t *testing.T) {
	for _, tc := range []struct{ name, body, valid, hidden, existing, list, want string }{
		{
			"require", "require: [config/settings.yml]\n", "[app/config/settings.yml]", "app/config", "app/config/settings.yml",
			"app/new.txt:added\n", "structure rule ENTRY cannot tell whether app/config/settings.yml exists, because",
		},
		{
			"extra", "require: [main.py]\nextra: error\n", "[app/main.py]", "app/helpers/generated", "app/helpers/generated/data.txt",
			"app/helpers/generated/data.txt:added\napp/helpers/manual.py:added\n", "structure rule ENTRY cannot tell whether app/helpers/ existed before the change, because",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := tree(t, map[string]string{
				"app/main.py": "x = 1\n", "app/new.txt": "new\n", tc.existing: "x = 1\n",
				".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore entry'\nmatch: app/\n" + tc.body,
				".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [" + tc.valid + "]\ninvalid: [[app/wrong.txt]]\n",
			})
			if tc.name == "extra" {
				write(t, filepath.Join(env.Dir, "app/helpers/manual.py"), "x = 1\n")
			}
			hiddenPath := filepath.Join(env.Dir, tc.hidden)
			if err := os.Chmod(hiddenPath, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(hiddenPath, 0o755) })
			if _, err := os.ReadDir(hiddenPath); err == nil {
				t.Skip("permissions do not prevent directory reads")
			}
			res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader(tc.list), Exclude: []string{tc.hidden}})
			if err != nil || res.Exit != 2 || !strings.Contains(string(res.Out), tc.want) {
				t.Errorf("Change = %d, %s, %v, want a refusal containing %q", res.Exit, res.Out, err, tc.want)
			}
		})
	}
}

func TestStructureLegacyListingIgnoresWhatAnUnreadableExcludedDirectoryHides(t *testing.T) {
	env := tree(t, map[string]string{
		"app/orders/config/settings.yml": "x = 1\n", "app/billing/config/settings.yml": "x = 1\n",
		".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: restore entry'\nmatch: app/{module}/\nrequire: [config/settings.yml]\n",
		".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[app/a/config/settings.yml]]\ninvalid: [[app/a/wrong.txt]]\n",
	})
	write(t, filepath.Join(env.Dir, "app/orders/new.py"), "x = 1\n")
	hidden := filepath.Join(env.Dir, "app/billing/config")
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(hidden, 0o755) })
	if _, err := os.ReadDir(hidden); err == nil {
		t.Skip("permissions do not prevent directory reads")
	}
	for _, legacy := range []bool{false, true} {
		req := check.Request{Changed: strings.NewReader("app/orders/new.py:added\n"), Exclude: []string{"app/billing/config"}, Legacy: legacy}
		res, err := check.Change(context.Background(), env, req)
		if err != nil || res.Exit != 0 || len(res.Diags) != 0 {
			t.Errorf("legacy=%v: Change = %d, %s, %v, want an untouched directory to leave a clean verdict", legacy, res.Exit, res.Out, err)
		}
	}
}

func TestStructureUntrackedNestedRepositoryIsAKnownDirectory(t *testing.T) {
	env := repo(t, map[string]string{
		"app/main.py":                           "x = 1\n",
		".june/rules/ENTRY.yml":                 "id: ENTRY\nkind: structure\nseverity: error\nmessage: 'Fix: remove it'\nmatch: app/\nrequire: [main.py]\nextra: error\n",
		".june/rules/rule-tests/ENTRY-test.yml": "id: ENTRY\nvalid: [[app/main.py]]\ninvalid: [[app/main.py, app/wrong.txt]]\n",
	})
	nested := filepath.Join(env.Dir, "app/nested")
	write(t, filepath.Join(nested, "inner.py"), "x = 1\n")
	git(t, nested, "init", "-q")
	git(t, nested, "add", "-A")
	git(t, nested, "-c", "user.name=june", "-c", "user.email=june@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "inner")
	for _, mode := range []string{"git", "list"} {
		req := check.Request{Base: "main"}
		if mode == "list" {
			req = check.Request{Changed: strings.NewReader("app/nested:added\n")}
		}
		res, err := check.Change(context.Background(), env, req)
		if err != nil || res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Path != "app/nested" || res.Diags[0].Msg != "unexpected app/nested/. Fix: remove it" {
			t.Errorf("%s: Change = %d, %s, %v, want the new nested repository reported as an unexpected directory", mode, res.Exit, res.Out, err)
		}
	}
}

func TestStructureEmbeddedRepositoryIsADirectoryInEveryMode(t *testing.T) {
	for _, mode := range []string{"untracked", "staged", "committed", "refs", "list"} {
		t.Run(mode, func(t *testing.T) {
			env := repo(t, map[string]string{
				"libs/a.py":                             "x = 1\n",
				".june/rules/EXTRA.yml":                 "id: EXTRA\nkind: structure\nseverity: error\nmessage: 'Fix: remove it'\nmatch: libs/\nrequire: [a.py]\nextra: error\nallow: [\"*/\"]\n",
				".june/rules/rule-tests/EXTRA-test.yml": "id: EXTRA\nvalid: [[libs/a.py, libs/sub/x.py]]\ninvalid: [[libs/a.py, libs/b.txt]]\n",
				".june/rules/NEED.yml":                  "id: NEED\nkind: structure\nseverity: error\nmessage: 'Fix: add it'\nmatch: libs/\nrequire: [sub/]\n",
				".june/rules/rule-tests/NEED-test.yml":  "id: NEED\nvalid: [[libs/sub/x.py]]\ninvalid: [[libs/a.py]]\n",
			})
			sub := filepath.Join(env.Dir, "libs/sub")
			write(t, filepath.Join(sub, "inner.py"), "x = 1\n")
			git(t, sub, "init", "-q")
			git(t, sub, "add", "-A")
			git(t, sub, "-c", "user.name=june", "-c", "user.email=june@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "inner")
			req := check.Request{Base: "main"}
			switch mode {
			case "staged":
				git(t, env.Dir, "add", "libs/sub")
				env.Vars = map[string]string{"PRE_COMMIT": "1"}
				req.Base = ""
			case "committed":
				commit(t, env)
			case "refs":
				commit(t, env)
				env.Vars = map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"}
				req.Base = ""
			case "list":
				commit(t, env)
				req = check.Request{Changed: strings.NewReader("libs/sub:added\n")}
			}
			res, err := check.Change(context.Background(), env, req)
			if err != nil || res.Exit != 0 || len(res.Diags) != 0 || !strings.Contains(string(res.Out), "structure: 2 directories checked") {
				t.Errorf("Change = %d, %s, %v, want the embedded repository judged as an allowed, present directory", res.Exit, res.Out, err)
			}
		})
	}
}

func TestStructureNonGitRootSymlinkIsTraversed(t *testing.T) {
	env := tree(t, layoutRules)
	write(t, filepath.Join(env.Dir, "app/orders/routes.py"), "x = 1\n")
	alias := filepath.Join(t.TempDir(), "service-link")
	if err := os.Symlink(env.Dir, alias); err != nil {
		t.Fatal(err)
	}
	res := change(t, check.Env{Dir: alias}, "app/orders/routes.py:added\n")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "missing app/orders/service.py.") {
		t.Errorf("Change = %d, %s, want the project under the root symlink checked", res.Exit, res.Out)
	}
}

func TestContentOnlyCheckDoesNotDiscoverStructureSnapshot(t *testing.T) {
	content := repo(t, map[string]string{"app.py": "x = 1\n"})
	write(t, filepath.Join(content.Dir, "app.py"), old)
	structural := layout(t, nil)
	remove(t, structural, "app/orders/service.py")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "git-calls")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+quote(log)+"\nexec "+quote(real)+" \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	astGrep, err := exec.LookPath("ast-grep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(astGrep, filepath.Join(bin, "ast-grep")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	res := against(t, content, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "PY012") {
		t.Fatalf("content check = %d, %s, want the normal content finding", res.Exit, res.Out)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.Fields(call)
		if len(args) > 0 && args[0] == "ls-tree" {
			t.Errorf("content-only check enumerated the base tree: %v", args)
		}
		for _, arg := range args {
			if arg == "--diff-filter=ADT" || arg == "--full-name" {
				t.Errorf("content-only check ran structure discovery: %v", args)
			}
		}
	}
	write(t, log, "")
	res = against(t, structural, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "missing app/orders/service.py.") {
		t.Fatalf("structure check = %d, %s", res.Exit, res.Out)
	}
	calls, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.Fields(call)
		if len(args) > 0 && args[0] == "ls-tree" {
			listed++
		}
	}
	if listed != 1 {
		t.Errorf("structure check enumerated %d base trees, want 1", listed)
	}
}

func TestSubmoduleIgnoreSettingsDoNotHideAGitlink(t *testing.T) {
	t.Parallel()
	env := repo(t, map[string]string{
		".june/rules/FLAT01.yml": `id: FLAT01
kind: structure
severity: error
message: "The app folder holds python files only. Fix: move the entry out."
match: app/
allow: ["*.py"]
extra: error
`,
		".june/rules/rule-tests/FLAT01-test.yml": "id: FLAT01\nvalid: [[app/main.py]]\ninvalid: [[app/main.py, app/vendored/x.txt]]\n",
		"app/main.py":                            "x = 1\n",
	})
	git(t, env.Dir, "config", "diff.ignoreSubmodules", "all")
	git(t, env.Dir, "config", "submodule.vendored.ignore", "all")
	nested := filepath.Join(env.Dir, "app", "vendored") // a real nested repository, as git submodule add leaves
	write(t, filepath.Join(nested, "lib.txt"), "x\n")
	git(t, nested, "init", "-q", "-b", "main")
	git(t, nested, "-c", "user.name=june", "-c", "user.email=june@example.com", "-c", "commit.gpgsign=false", "add", "-A")
	git(t, nested, "-c", "user.name=june", "-c", "user.email=june@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "nested")
	git(t, env.Dir, "add", "app/vendored")
	git(t, env.Dir, "commit", "-q", "-m", "gitlink")
	res := against(t, env, "main")
	if res.Exit != 1 || !strings.Contains(string(res.Out), "app/vendored:1:1: FLAT01 unexpected app/vendored/.") {
		t.Errorf("Exit = %d, Out =\n%s\nwant the added gitlink reported although git is set to ignore submodule changes", res.Exit, res.Out)
	}
}
