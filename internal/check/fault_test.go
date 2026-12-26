package check

import (
	"testing"

	"github.com/vicolby/june/internal/rules"
)

func TestFaultDiagnosticsLabelsOnlyAFaultThatHasADirectory(t *testing.T) {
	display := []string{"first", "second"}
	tests := []struct {
		name     string
		fault    rules.Fault
		wantFile string
		wantMsg  string
	}{
		{"zero location has no label", rules.Fault{Cause: "ast-grep was not found", Fix: "install it"}, "", "ast-grep was not found. Fix: install it"},
		{"first directory itself", rules.Fault{At: &rules.Place{}, Cause: "it holds no rules", Fix: "add one"}, "first", "first: it holds no rules. Fix: add one"},
		{"file in a later directory", rules.Fault{At: &rules.Place{Dir: 1, Path: "R.yml"}, Cause: "bad", Fix: "fix"}, "second/R.yml", "second/R.yml: bad. Fix: fix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := faultDiagnostics("/base", display, []rules.Fault{tt.fault})
			if len(ds) != 1 || ds[0].File != tt.wantFile || ds[0].Msg != tt.wantMsg {
				t.Errorf("faultDiagnostics = %+v, want file %q and message %q", ds, tt.wantFile, tt.wantMsg)
			}
		})
	}
}
