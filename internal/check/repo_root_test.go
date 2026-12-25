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

const scopedRule = "id: SCOPED\nlanguage: python\nseverity: error\nmessage: 'No lists in svc. Fix: use a tuple.'\nfiles: ['svc/**']\nignores: ['svc/legacy/**']\nrule:\n  kind: list\n"

// scopedRepo is a repository whose SCOPED rule only applies below svc/, except svc/legacy, and whose topic branch
// adds one list to each of svc/app.py, svc/legacy/old.py and other/app.py.
func scopedRepo(t *testing.T) check.Env {
	t.Helper()
	env := repo(t, map[string]string{"keep.py": "x = 1\n"})
	write(t, filepath.Join(env.Dir, ".june", "rules", "SCOPED.yml"), scopedRule)
	write(t, filepath.Join(env.Dir, ".june", "rules", "rule-tests", "SCOPED-test.yml"), "id: SCOPED\nvalid: ['x = (1,)']\ninvalid: ['x = [1]']\n")
	git(t, env.Dir, "add", "-A")
	git(t, env.Dir, "commit", "-q", "-m", "rule")
	git(t, env.Dir, "branch", "-q", "-f", "main")
	for _, f := range []string{"svc/app.py", "svc/legacy/old.py", "other/app.py"} {
		write(t, filepath.Join(env.Dir, f), "x = [1]\n")
	}
	commit(t, env)
	return env
}

func at(env check.Env, dir string) check.Env {
	env.Dir = filepath.Join(env.Dir, dir)
	return env
}

// A rule judges a file by its repository-root path from any directory; a subdirectory run checks only the changes below it.
func TestRuleFilesAndIgnoresAreRepositoryRootRelativeFromASubdirectory(t *testing.T) {
	t.Parallel()
	env := scopedRepo(t)
	const finding = "No lists in svc. Fix: use a tuple.\n"
	expect(t, against(t, env, "main"), 1, "svc/app.py:1:5: SCOPED "+finding)
	expect(t, against(t, at(env, "svc"), "main"), 1, "app.py:1:5: SCOPED "+finding)
	expect(t, against(t, at(env, "svc/legacy"), "main"), 0, "")
	expect(t, against(t, at(env, "other"), "main"), 0, "")
}

func TestChangedLinesAreRepositoryRootRelativeFromASubdirectory(t *testing.T) {
	t.Parallel()
	env := scopedRepo(t)
	sub := at(env, "svc")
	expect(t, change(t, sub, "svc/app.py:1\n"), 1, "app.py:1:5: SCOPED No lists in svc. Fix: use a tuple.\n")
	// A line outside the working directory is not part of the check.
	res := change(t, sub, "other/app.py:1\n")
	expect(t, res, 0, "")
	if got := summaryOf(res); !strings.Contains(got, "checked 0 files, 0 changed lines") {
		t.Errorf("summary = %q, want nothing checked", got)
	}
	// Paths are never read against the working directory: a list written relative to it names no file and is refused.
	for list, missing := range map[string]string{
		"svc/gone.py:1\n":                   "svc/gone.py",
		"app.py:1\n":                        "app.py",
		"other/app.py:1\nother/gone.py:1\n": "other/gone.py",
	} {
		res = change(t, sub, list)
		want := "changed-lines names " + missing + ", which is not a file in the tree"
		if res.Exit != 2 || !strings.Contains(string(res.Out), want) {
			t.Errorf("list %q: Exit = %d, Out = %q, want a refusal containing %q", list, res.Exit, res.Out, want)
		}
	}
}

type codeQuality struct {
	CheckName   string `json:"check_name"`
	Fingerprint string `json:"fingerprint"`
	Location    struct {
		Path string `json:"path"`
	} `json:"location"`
}

func gitlabReport(t *testing.T, env check.Env) []codeQuality {
	t.Helper()
	env.Vars = map[string]string{"GITLAB_CI": "true"}
	res, err := check.Change(context.Background(), env, check.Request{Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Path != diag.GitLabReport {
		t.Fatalf("Files = %v, want the Code Quality report", res.Files)
	}
	var got []codeQuality
	if err := json.Unmarshal(res.Files[0].Data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A GitLab report names repository-root paths and the same fingerprints wherever the job runs.
func TestGitLabReportIdentityIsTheSameFromASubdirectory(t *testing.T) {
	t.Parallel()
	env := scopedRepo(t)
	root := gitlabReport(t, env)
	sub := gitlabReport(t, at(env, "svc"))
	if len(root) != 1 || len(sub) != 1 {
		t.Fatalf("reports = %+v and %+v, want one finding each", root, sub)
	}
	if sub[0].Location.Path != "svc/app.py" || root[0].Location.Path != "svc/app.py" {
		t.Errorf("paths = %q and %q, want svc/app.py", root[0].Location.Path, sub[0].Location.Path)
	}
	if root[0].Fingerprint != sub[0].Fingerprint {
		t.Errorf("fingerprints differ: %s from the root, %s from svc", root[0].Fingerprint, sub[0].Fingerprint)
	}
}

func sarifFingerprint(t *testing.T, env check.Env, req check.Request) string {
	t.Helper()
	req.Format = diag.SARIF
	res, err := check.Change(context.Background(), env, req)
	if err != nil {
		t.Fatal(err)
	}
	var log struct {
		Runs []struct {
			Results []struct {
				PartialFingerprints map[string]string `json:"partialFingerprints"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(res.Out, &log); err != nil || len(log.Runs) != 1 || len(log.Runs[0].Results) != 1 {
		t.Fatalf("SARIF = %s (%v), want one result", res.Out, err)
	}
	return log.Runs[0].Results[0].PartialFingerprints["june/v1"]
}

// SARIF fingerprints are the same value as GitLab's.
func TestSARIFFingerprintIsTheSameFromASubdirectory(t *testing.T) {
	t.Parallel()
	env := scopedRepo(t)
	req := check.Request{Base: "main"}
	if root, sub := sarifFingerprint(t, env, req), sarifFingerprint(t, at(env, "svc"), req); root == "" || root != sub {
		t.Errorf("fingerprints = %q from the root, %q from svc, want the same", root, sub)
	}
}

// A legacy match hashes the rule's message like a finding does, so it keeps the fingerprint it gets once touched.
func TestLegacySARIFFingerprintHashesTheRuleMessage(t *testing.T) {
	t.Parallel()
	env := tree(t, map[string]string{"app.py": "def f(a=[]): pass\nx = 1\n"})
	legacy := sarifFingerprint(t, env, check.Request{Changed: strings.NewReader("app.py:2\n"), Legacy: true})
	finding := sarifFingerprint(t, env, check.Request{Changed: strings.NewReader("app.py:1\n")})
	if legacy == "" || legacy != finding {
		t.Errorf("fingerprints = %q as legacy, %q as a finding, want the same", legacy, finding)
	}
}

// Text and JSON keep the path relative to the working directory, for people.
func TestTextAndJSONPathsStayWorkingDirectoryRelative(t *testing.T) {
	t.Parallel()
	env := at(scopedRepo(t), "svc")
	res, err := check.Change(context.Background(), env, check.Request{Base: "main", Format: diag.JSON})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Out), `"file": "app.py"`) {
		t.Errorf("JSON = %s, want file app.py", res.Out)
	}
}
