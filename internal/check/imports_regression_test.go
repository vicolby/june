package check_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

func TestImportOptOutCountsExistingAndCreatedMatches(t *testing.T) {
	t.Parallel()
	for _, deleted := range []bool{false, true} {
		for _, edited := range []bool{false, true} {
			for _, legacy := range []bool{false, true} {
				t.Run("deleted="+strconv.FormatBool(deleted)+"/edited="+strconv.FormatBool(edited)+"/legacy="+strconv.FormatBool(legacy), func(t *testing.T) {
					t.Parallel()
					target := "widgets.py"
					if deleted {
						target = "__init__.py"
					}
					ruleFiles := map[string]string{
						".june/rules/FWD01.yml":                 "id: FWD01\nkind: imports\nseverity: error\nmessage: 'Fix: use the public API.'\nfrom: app/**\nforbid: [app/orders/service.py, app/orders/" + target + "]\n",
						".june/rules/rule-tests/FWD01-test.yml": "id: FWD01\nvalid:\n  - files: {app/core/db.py: 'import os'}\ninvalid:\n  - files: {app/core/db.py: 'import app.orders.service', app/orders/service.py: ''}\n",
					}
					line := "import app.orders.service; from app.orders import widgets  # june: ignore[FWD01] exception\n"
					files := map[string]string{"app/core/db.py": line + "x = 1\n", "app/orders/service.py": "x = 1\n"}
					if deleted {
						files["app/orders/widgets.py"] = "W = 1\n"
					}
					env := small(t, ruleFiles, files)
					if deleted {
						gitRemove(t, env, "app/orders/widgets.py")
					} else {
						edit(t, env, "app/orders/widgets.py", "W = 1\n")
					}
					if edited {
						edit(t, env, "app/core/db.py", line+"x = 2\n")
					}
					res, err := check.Change(context.Background(), env, check.Request{Base: "main", Legacy: legacy})
					if err != nil {
						t.Fatal(err)
					}
					findings, old := 0, 0
					for _, d := range res.Diags {
						switch d.Kind {
						case diag.Finding:
							findings++
							if d.File != "app/core/db.py" || d.Line != 1 || d.Col <= 1 || !strings.Contains(d.Msg, "imports app/orders/"+target+".") {
								t.Errorf("created finding = %+v, want the second statement importing %s", d, target)
							}
						case diag.Legacy:
							old++
						}
					}
					wantOld := 0
					if edited && legacy {
						wantOld = 1
					}
					if res.Exit != 1 || findings != 1 || old != wantOld {
						t.Errorf("Exit = %d, findings = %d, legacy = %d, Out =\n%s\nwant exit 1, one created finding and %d legacy findings", res.Exit, findings, old, res.Out, wantOld)
					}
				})
			}
		}
	}
}

func TestImportSummaryCountsStatementsSharingALine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source string
		want         int
	}{
		{"touched", "import os; import sys\n", 2},
		{"moved", "import app.orders.service; from app.orders import widgets\n", 2},
		{"one created", "import os; import app.orders.service; from app.orders import widgets\n", 1},
		{"two created", "from app.orders import widgets; import app.orders.widgets\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := small(t, widgetRule, map[string]string{"app/core/db.py": tc.source, "app/orders/service.py": "x = 1\n"})
			var res check.Result
			switch tc.name {
			case "touched":
				res = change(t, env, "app/core/db.py:1\n")
			case "moved":
				mv(t, env, "app/core/db.py", "app/core/new.py")
				res = against(t, env, "main")
			default:
				edit(t, env, "app/orders/widgets.py", "W = 1\n")
				res = against(t, env, "main")
			}
			noun := "statements"
			if tc.want == 1 {
				noun = "statement"
			}
			if want := "imports: " + strconv.Itoa(tc.want) + " " + noun + " checked"; !strings.Contains(summaryOf(res), want) {
				t.Errorf("summary = %q, want %d eligible statements counted", summaryOf(res), tc.want)
			}
		})
	}
}

func TestImportCoverageReportsSkippedImporters(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"worktree", "supplied", "staged", "refs"} {
		for _, kind := range []string{"sparse", "unreadable", "symlink", "dangling symlink", "submodule", "binary", "large"} {
			t.Run(mode+"/"+kind, func(t *testing.T) {
				t.Parallel()
				ruleFiles := map[string]string{}
				for name, body := range widgetRule {
					ruleFiles[name] = strings.ReplaceAll(body, "from: app/**", "from: app/core/db.py")
				}
				source := "from app.orders import widgets\n"
				if kind == "binary" {
					source += "# \x00\n"
				}
				if kind == "large" {
					source = "#" + strings.Repeat(" ", 4*1024*1024) + "\n" + source
				}
				env := small(t, ruleFiles, map[string]string{"app/core/db.py": source})
				name := filepath.Join(env.Dir, "app/core/db.py")
				switch kind {
				case "sparse":
					git(t, env.Dir, "sparse-checkout", "init", "--no-cone")
					git(t, env.Dir, "sparse-checkout", "set", "--no-cone", "/.june/", "/app/orders/")
					if _, err := os.Lstat(name); !os.IsNotExist(err) {
						t.Fatalf("importer is not absent from sparse checkout: %v", err)
					}
				case "unreadable":
					git(t, env.Dir, "config", "core.trustctime", "false")
					git(t, env.Dir, "config", "core.checkStat", "minimal")
					stamp := time.Unix(1, 0)
					if err := os.Chtimes(name, stamp, stamp); err != nil {
						t.Fatal(err)
					}
					git(t, env.Dir, "add", "app/core/db.py")
					if err := os.Chmod(name, 0); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.Chmod(name, 0o644); err != nil {
							t.Error(err)
						}
					})
					if _, err := os.ReadFile(name); err == nil {
						t.Skip("file permissions do not prevent reads for this user")
					}
				case "symlink", "dangling symlink", "submodule":
					if err := os.Remove(name); err != nil {
						t.Fatal(err)
					}
					if kind == "submodule" {
						if err := os.Mkdir(name, 0o755); err != nil {
							t.Fatal(err)
						}
						git(t, env.Dir, "update-index", "--cacheinfo", "160000,"+revParse(t, env.Dir, "HEAD")+",app/core/db.py")
					} else {
						target := "../orders/widgets.py"
						if kind == "dangling symlink" {
							target = "../orders/missing.py"
						}
						if err := os.Symlink(target, name); err != nil {
							t.Fatal(err)
						}
						git(t, env.Dir, "add", "app/core/db.py")
					}
					git(t, env.Dir, "commit", "-q", "-m", "non-regular importer")
					git(t, env.Dir, "branch", "-f", "main", "HEAD")
				}
				edit(t, env, "app/orders/widgets.py", "W = 1\n")
				var res check.Result
				switch mode {
				case "supplied":
					res = change(t, env, "app/orders/widgets.py:1\napp/orders/widgets.py:added\n")
				case "staged", "refs":
					git(t, env.Dir, "add", "app/orders/widgets.py")
					if mode == "refs" {
						git(t, env.Dir, "commit", "-q", "-m", "widgets")
						res = infer(t, hook(env, map[string]string{"PRE_COMMIT_FROM_REF": "main", "PRE_COMMIT_TO_REF": "HEAD"}))
					} else {
						res = infer(t, hook(env, nil))
					}
				default:
					res = against(t, env, "main")
				}
				if kind == "large" || ((kind == "sparse" || kind == "unreadable") && (mode == "staged" || mode == "refs")) {
					if res.Exit != 1 || len(res.Diags) != 1 || res.Diags[0].Kind != diag.Finding {
						t.Errorf("Exit = %d, Out =\n%s\nwant the importer from the judged image to fail", res.Exit, res.Out)
					}
					return
				}
				if res.Exit != 0 || len(res.Diags) != 1 {
					t.Fatalf("Exit = %d, Out =\n%s\nwant exit 0 and one skipped-importer notice", res.Exit, res.Out)
				}
				d := res.Diags[0]
				if d.File != "app/core/db.py" || d.Code != "june/encoding" || d.Kind != diag.Notice || d.Sev != diag.Warning {
					t.Errorf("diagnostic = %+v, want an existing coverage warning for app/core/db.py", d)
				}
				reason := "not a regular file"
				switch kind {
				case "sparse":
					reason = "absent from the worktree"
				case "unreadable":
					reason = "cannot be read"
				case "binary":
					reason = "NUL bytes"
				}
				if !strings.Contains(d.Msg, reason) {
					t.Errorf("notice = %q, want the reason %q", d.Msg, reason)
				}
				wantSkippedSummary(t, res, 1)
			})
		}
	}
}
