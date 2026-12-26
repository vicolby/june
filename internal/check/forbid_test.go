package check_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

const noUtilsMsg = "Name the module after what it holds. Fix: rename utils.py."

// forbidRules forbid utils.py anywhere, beside the layout rules.
var forbidRules = map[string]string{
	".june/rules/NOUTILS.yml": `id: NOUTILS
kind: structure
severity: error
message: "` + noUtilsMsg + `"
forbid: ["utils.py"]
`,
	".june/rules/rule-tests/NOUTILS-test.yml": `id: NOUTILS
valid:
  - [app/orders/service.py]
invalid:
  - [app/orders/service.py, app/utils.py]
  - [utils.py]
`,
}

func forbidRepo(t *testing.T, more map[string]string) check.Env {
	t.Helper()
	files := map[string]string{"app/main.py": "x = 1\n"}
	for _, m := range []map[string]string{forbidRules, more} {
		for k, v := range m {
			files[k] = v
		}
	}
	return repo(t, files)
}

func TestAddedForbiddenFileFails(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, nil)
	write(t, filepath.Join(env.Dir, "app/orders/utils.py"), "x = 1\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 1, "app/orders/utils.py:1:1: NOUTILS forbidden app/orders/utils.py. "+noUtilsMsg+"\n")
	if got, want := summaryOf(res), "1 error, 0 warnings"; !strings.Contains(got, want) {
		t.Errorf("summary = %q, want it to contain %q", got, want)
	}
}

func TestAddedForbiddenFileAtTheRepositoryRootFails(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, nil)
	write(t, filepath.Join(env.Dir, "utils.py"), "x = 1\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "utils.py:1:1: NOUTILS forbidden utils.py. "+noUtilsMsg+"\n")
}

func TestOldForbiddenFileNeverFailsAndIsLegacyInformation(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, map[string]string{"app/utils.py": "x = 1\n"})
	write(t, filepath.Join(env.Dir, "app/orders/service.py"), "x = 1\n")
	commit(t, env)
	res := against(t, env, "main")
	expect(t, res, 0, "")
	res, err := check.Change(context.Background(), env, legacyRequest("main"))
	if err != nil {
		t.Fatal(err)
	}
	want := "legacy: app/utils.py:1:1: NOUTILS forbidden app/utils.py. " + noUtilsMsg + "\n"
	if res.Exit != 0 || !strings.HasPrefix(string(res.Out), want) || !strings.Contains(summaryOf(res), "1 legacy violation listed") {
		t.Errorf("Exit = %d, Out =\n%s\nwant exit 0, the legacy line and its count", res.Exit, res.Out)
	}
}

func TestRenameAwayFromAForbiddenNamePasses(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, map[string]string{"app/utils.py": "x = 1\n"})
	git(t, env.Dir, "mv", "app/utils.py", "app/tools.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestRenameToAForbiddenNameFails(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, map[string]string{"app/helpers.py": "x = 1\n"})
	git(t, env.Dir, "mv", "app/helpers.py", "app/utils.py")
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/utils.py:1:1: NOUTILS forbidden app/utils.py. "+noUtilsMsg+"\n")
}

func TestEditingAnOldForbiddenFileIsNotAStructureChange(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, map[string]string{"app/utils.py": "x = 1\n"})
	write(t, filepath.Join(env.Dir, "app/utils.py"), "x = 2\n")
	commit(t, env)
	expect(t, against(t, env, "main"), 0, "")
}

func TestForbiddenDirectoryFailsOnTheFirstAddedPathBelowIt(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, map[string]string{
		".june/rules/NOLEGACY.yml": `id: NOLEGACY
kind: structure
severity: error
message: "Do not add to legacy folders. Fix: move the code out."
match: app/
forbid: ["legacy/"]
`,
		".june/rules/rule-tests/NOLEGACY-test.yml": "id: NOLEGACY\nvalid: [[app/orders/service.py]]\ninvalid: [[app/orders/legacy/a.py]]\n",
		"app/orders/legacy/old.py":                 "x = 1\n",
	})
	write(t, filepath.Join(env.Dir, "app/orders/legacy/b.py"), "x = 1\n")
	write(t, filepath.Join(env.Dir, "app/orders/legacy/a.py"), "x = 1\n")
	write(t, filepath.Join(env.Dir, "legacy/outside.py"), "x = 1\n") // outside the matched app/
	commit(t, env)
	expect(t, against(t, env, "main"), 1, "app/orders/legacy/a.py:1:1: NOLEGACY forbidden app/orders/legacy/. Do not add to legacy folders. Fix: move the code out.\n")
}

func TestForbidFromASuppliedChangeList(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, nil)
	write(t, filepath.Join(env.Dir, "app/utils.py"), "x = 1\n")
	res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader("app/utils.py:added\n")})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, res, 1, "app/utils.py:1:1: NOUTILS forbidden app/utils.py. "+noUtilsMsg+"\n")
}

func TestForbidFindingsFlowThroughEveryFormat(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, nil)
	write(t, filepath.Join(env.Dir, "app/utils.py"), "x = 1\n")
	write(t, filepath.Join(env.Dir, "app/orders/utils.py"), "x = 1\n")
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
		Diagnostics []struct{ Kind, Severity, File, Rule string }
	}
	if err := json.Unmarshal(run(diag.JSON).Out, &doc); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range doc.Diagnostics {
		got = append(got, d.Kind+" "+d.Severity+" "+d.File+" "+d.Rule)
	}
	if want := "finding error app/orders/utils.py NOUTILS;finding error app/utils.py NOUTILS"; strings.Join(got, ";") != want {
		t.Errorf("json = %q, want %q", strings.Join(got, ";"), want)
	}
	for f, want := range map[diag.Format]string{
		diag.GitHub: "::error file=app/utils.py,line=1,col=1,title=NOUTILS::forbidden app/utils.py.",
		diag.SARIF:  `"uri": "app/utils.py"`,
	} {
		if out := string(run(f).Out); !strings.Contains(out, want) {
			t.Errorf("%s output lacks %q:\n%s", f, want, out)
		}
	}
	res := run(diag.GitLab)
	var report []struct {
		CheckName   string `json:"check_name"`
		Fingerprint string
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
		if e.CheckName != "NOUTILS" || len(e.Fingerprint) != 64 || seen[e.Fingerprint] {
			t.Errorf("entry = %+v, want a distinct fingerprint for each finding", e)
		}
		seen[e.Fingerprint] = true
	}
	if len(report) != 2 {
		t.Errorf("gitlab report holds %d entries, want 2", len(report))
	}
	// The fingerprint is stable: the same change judged again gives the same one.
	again := run(diag.GitLab)
	if string(again.Files[0].Data) != string(res.Files[0].Data) {
		t.Errorf("gitlab report changed between identical runs")
	}
}

func TestForbidVerifiesItsExamples(t *testing.T) {
	t.Parallel()
	env := forbidRepo(t, nil)
	res, err := check.Verify(context.Background(), env, check.VerifyRequest{})
	if err != nil || res.Exit != 0 {
		t.Errorf("Verify = %d, %q, %v, want the forbid rule's examples to pass", res.Exit, res.Out, err)
	}
}
