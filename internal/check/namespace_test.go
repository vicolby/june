package check_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/check"
	"github.com/vicolby/june/internal/diag"
)

// june's own diagnostics carry codes in the reserved june/ namespace and the notice kind, so none can be mistaken for a user rule's finding.
func TestOwnDiagnosticsAreNamespacedAndNotFindings(t *testing.T) {
	t.Parallel()
	env := tree(t, map[string]string{
		"bad.py":  "x = 1\ndef broken(:\n    return (1,\n",
		"enc.py":  "x = '\xe9'\n",
		"opt.py":  "x = 1  # june: ignore[PY012]\n",
		"rule.py": "def f(a=[]): pass\n",
	})
	res, err := check.Change(context.Background(), env, check.Request{
		Changed: strings.NewReader("bad.py:2\nenc.py:1\nopt.py:1\nrule.py:1\n"), Format: diag.JSON})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Diagnostics []struct{ Kind, Severity, File, Rule string }
	}
	if err := json.Unmarshal(res.Out, &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, res.Out)
	}
	type row struct{ kind, sev, file, rule string }
	var got []row
	for _, d := range doc.Diagnostics {
		got = append(got, row{d.Kind, d.Severity, d.File, d.Rule})
	}
	want := []row{
		{"opt-out", "warning", "opt.py", "june/opt-out"},
		{"notice", "warning", "bad.py", "june/parse"},
		{"notice", "warning", "enc.py", "june/encoding"},
		{"finding", "error", "rule.py", "PY012"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
	if res.Exit != 1 {
		t.Errorf("Exit = %d, want 1 from the PY012 finding alone", res.Exit)
	}
}

func TestOwnDiagnosticsNeverChangeTheExitCode(t *testing.T) {
	t.Parallel()
	env := tree(t, map[string]string{"bad.py": "def broken(:\n", "enc.py": "x = '\xe9'\n"})
	res := change(t, env, "bad.py:1\nenc.py:1\n")
	if res.Exit != 0 {
		t.Errorf("Exit = %d, want 0: notices are warnings\n%s", res.Exit, res.Out)
	}
}

// A user rule may take a name june used before the namespace, because only the june prefix is reserved now.
func TestUserRulesNamedLikeTheOldBuiltInCodesAreOrdinaryFindings(t *testing.T) {
	t.Parallel()
	env := tree(t, map[string]string{"a.py": "x = [1]\n"})
	for _, id := range []string{"ENCODING", "PARSE", "OPTOUT"} {
		rules := filepath.Join(env.Dir, id)
		lst01(t, rules, id+".yml", id, "No lists.")
		res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader("a.py:1\n"), Rules: []string{rules}})
		if err != nil {
			t.Fatal(err)
		}
		if want := "a.py:1:5: " + id + " "; res.Exit != 1 || !strings.Contains(string(res.Out), want) {
			t.Errorf("rule %s: Exit = %d, Out =\n%s\nwant a finding %q", id, res.Exit, res.Out, want)
		}
	}
}

func TestUserRuleInTheJuneNamespaceIsRefusedWithAFix(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"june-x", "JUNE001", "june", "june-parse-error"} {
		env := tree(t, map[string]string{"a.py": "x = [1]\n"})
		rules := filepath.Join(env.Dir, "mine")
		lst01(t, rules, "r.yml", id, "No lists.")
		res, err := check.Change(context.Background(), env, check.Request{Changed: strings.NewReader("a.py:1\n"), Rules: []string{rules}})
		if err != nil {
			t.Fatal(err)
		}
		out := string(res.Out)
		if res.Exit != 2 || !strings.Contains(out, "the rule id "+id+" is reserved") || !strings.Contains(out, "Fix: rename the rule so its id does not start with june") {
			t.Errorf("rule %s: Exit = %d, Out =\n%s\nwant a reserved-id refusal with a Fix", id, res.Exit, out)
		}
	}
}
