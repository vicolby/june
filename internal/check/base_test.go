package check

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mergeGroupSHA = "0123456789abcdef0123456789abcdef01234567"

// TestChooseBaseFollowsTheDocumentedOrder pins every row of the precedence list in docs/reference.md under Usage,
// and each override of a lower row by a higher one, without git.
func TestChooseBaseFollowsTheDocumentedOrder(t *testing.T) {
	t.Parallel()
	pullRequest := ciContext{github: true, event: "pull_request", pullBase: "origin/main"}
	preCommitRange := ciContext{preCommit: true, preCommitFrom: "from", preCommitTo: "to"}
	mergeRequest := ciContext{gitlab: true, mrBase: "mrsha"}
	tests := []struct {
		name string
		ci   ciContext
		base string // --base
		cfg  string // base in the config file
		want baseChoice
	}{
		{name: "flag", base: "dev", want: baseChoice{ref: "dev", source: sourceFlag}},
		{name: "flag over config", base: "dev", cfg: "origin/main", want: baseChoice{ref: "dev", source: sourceFlag}},
		{name: "flag over pre-commit refs", ci: preCommitRange, base: "dev", want: baseChoice{ref: "dev", source: sourceFlag}},
		{name: "flag over the event base", ci: pullRequest, base: "dev", want: baseChoice{ref: "dev", source: sourceFlag}},
		{name: "flag over a merge request base", ci: mergeRequest, base: "dev", want: baseChoice{ref: "dev", source: sourceFlag}},
		{name: "flag over a bad merge group payload", ci: ciContext{github: true, event: "merge_group", mergeGroupErr: refusef("bad")}, base: "dev", want: baseChoice{ref: "dev", source: sourceFlag}},

		{name: "pre-commit refs", ci: preCommitRange, want: baseChoice{ref: "from", source: sourceRefs, toRef: "to"}},
		{name: "pre-commit refs over config", ci: preCommitRange, cfg: "origin/main", want: baseChoice{ref: "from", source: sourceRefs, toRef: "to"}},
		{name: "pre-commit refs over the event base", ci: ciContext{github: true, event: "pull_request", pullBase: "origin/main", preCommit: true, preCommitFrom: "from", preCommitTo: "to"},
			want: baseChoice{ref: "from", source: sourceRefs, toRef: "to"}},
		{name: "pre-commit refs over a merge request base", ci: ciContext{gitlab: true, mrBase: "mrsha", preCommitFrom: "from", preCommitTo: "to"},
			want: baseChoice{ref: "from", source: sourceRefs, toRef: "to"}},
		{name: "pre-commit refs over a bad merge group payload", ci: ciContext{github: true, event: "merge_group", mergeGroupErr: refusef("bad"), preCommitFrom: "from", preCommitTo: "to"},
			want: baseChoice{ref: "from", source: sourceRefs, toRef: "to"}},

		{name: "pull request base", ci: pullRequest, want: baseChoice{ref: "origin/main", source: sourcePull}},
		{name: "pull request base over config", ci: pullRequest, cfg: "dev", want: baseChoice{ref: "origin/main", source: sourcePull}},
		{name: "pull request base over staged diff", ci: ciContext{github: true, event: "pull_request", pullBase: "origin/main", preCommit: true}, want: baseChoice{ref: "origin/main", source: sourcePull}},
		{name: "pull request base over a merge request base", ci: ciContext{github: true, event: "pull_request", pullBase: "origin/main", gitlab: true, mrBase: "mrsha"}, want: baseChoice{ref: "origin/main", source: sourcePull}},
		{name: "merge group base", ci: ciContext{github: true, event: "merge_group", mergeGroupBase: mergeGroupSHA}, cfg: "dev", want: baseChoice{ref: mergeGroupSHA, source: sourceMerge}},
		{name: "a pull request event with no base falls to config", ci: ciContext{github: true, event: "pull_request"}, cfg: "dev", want: baseChoice{ref: "dev", source: sourceConfig}},
		{name: "a pull request event with no base infers", ci: ciContext{github: true, event: "pull_request"}, want: baseChoice{source: sourceInfer}},

		{name: "merge request diff base", ci: mergeRequest, want: baseChoice{ref: "mrsha", source: sourceMR}},
		{name: "merge request diff base over config", ci: mergeRequest, cfg: "dev", want: baseChoice{ref: "mrsha", source: sourceMR}},
		{name: "merge request diff base over staged diff", ci: ciContext{gitlab: true, mrBase: "mrsha", preCommit: true}, want: baseChoice{ref: "mrsha", source: sourceMR}},
		{name: "merged results judge from the first parent", ci: ciContext{gitlab: true, mrFirstParent: true}, cfg: "dev", want: baseChoice{ref: "HEAD^1", source: sourceMR, firstParent: true}},
		{name: "a merge request pipeline with no base falls to config", ci: ciContext{gitlab: true}, cfg: "dev", want: baseChoice{ref: "dev", source: sourceConfig}},
		{name: "a GitLab job with a mr base outside GitLab is ignored", ci: ciContext{mrBase: "mrsha"}, want: baseChoice{source: sourceInfer}},

		{name: "staged diff", ci: ciContext{preCommit: true}, want: baseChoice{ref: "HEAD", source: sourceStaged, staged: true}},
		{name: "staged diff over config", ci: ciContext{preCommit: true}, cfg: "dev", want: baseChoice{ref: "HEAD", source: sourceStaged, staged: true}},
		{name: "a range needs both refs", ci: ciContext{preCommit: true, preCommitFrom: "from"}, want: baseChoice{ref: "HEAD", source: sourceStaged, staged: true}},
		{name: "a range needs both refs outside pre-commit", ci: ciContext{preCommitTo: "to"}, want: baseChoice{source: sourceInfer}},

		{name: "config", cfg: "dev", want: baseChoice{ref: "dev", source: sourceConfig}},
		{name: "config on a push event", ci: ciContext{github: true, event: "push"}, cfg: "dev", want: baseChoice{ref: "dev", source: sourceConfig}},

		{name: "upstream or default branch", want: baseChoice{source: sourceInfer}},
		{name: "upstream or default branch on a GitHub schedule", ci: ciContext{github: true, event: "schedule"}, want: baseChoice{source: sourceInfer}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := chooseBase(tc.ci, Request{Base: tc.base}, config{Base: tc.cfg})
			if err != nil {
				t.Fatalf("chooseBase = %v", err)
			}
			if got != tc.want {
				t.Errorf("chooseBase = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestChooseBaseRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		ci   ciContext
		base string
		cfg  string
		want string // a substring of the refusal
	}{
		{name: "a push event has no base", ci: ciContext{github: true, event: "push"}, want: "a push event has no pull request base"},
		{name: "a push event under pre-commit has the staged diff", ci: ciContext{github: true, event: "push", preCommit: true}},
		{name: "a bad merge group payload", ci: ciContext{github: true, event: "merge_group", mergeGroupErr: refusef("the merge group event payload cannot be read")}, cfg: "dev", want: "the merge group event payload cannot be read"},
		{name: "a flag that is an option", base: "--output=x", want: `the base "--output=x" is not a git ref`},
		{name: "a config base that is an option", cfg: "-x", want: `the base "-x" is not a git ref`},
		{name: "a pre-commit ref that is an option", ci: ciContext{preCommitFrom: "-x", preCommitTo: "to"}, want: `the base "-x" is not a git ref`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := chooseBase(tc.ci, Request{Base: tc.base}, config{Base: tc.cfg})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("chooseBase = %v, want a base", err)
				}
				return
			}
			var r *refusal
			if !errors.As(err, &r) || !strings.Contains(r.Error(), tc.want) {
				t.Errorf("chooseBase error = %v, want a refusal containing %q", err, tc.want)
			}
		})
	}
}

func TestChooseBaseOnlyAPushIsRefusedWithNothingToInfer(t *testing.T) {
	t.Parallel()
	_, err := chooseBase(ciContext{github: true, event: "push"}, Request{}, config{})
	if !errors.Is(err, errPushNoBase) {
		t.Errorf("chooseBase error = %v, want errPushNoBase", err)
	}
}

func TestBaseSourceNamesWhatTheSummaryShows(t *testing.T) {
	t.Parallel()
	want := map[baseSource]string{
		sourceNone:     "",
		sourceFlag:     "--base",
		sourceConfig:   "base in .june/config.yml",
		sourceMR:       "merge request diff base",
		sourceUpstream: "upstream branch",
		sourceDefault:  "remote default branch",
		sourcePull:     "pull request base",
		sourceMerge:    "merge group base",
		sourceRefs:     "pre-commit refs",
		sourceStaged:   "staged diff",
	}
	for source, name := range want {
		if got := source.String(); got != name {
			t.Errorf("baseSource(%d).String() = %q, want %q", source, got, name)
		}
	}
}

func TestParseCI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	payload := filepath.Join(dir, "event.json")
	if err := os.WriteFile(payload, []byte(`{"merge_group":{"base_sha":"`+mergeGroupSHA+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"merge_group":{"base_sha":"main"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := func(kv ...string) Env {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return Env{Vars: m}
	}
	t.Run("none", func(t *testing.T) {
		t.Parallel()
		if got := parseCI(vars()); got != (ciContext{}) {
			t.Errorf("parseCI = %+v, want the zero value", got)
		}
	})
	t.Run("pull request", func(t *testing.T) {
		t.Parallel()
		for _, event := range []string{"pull_request", "pull_request_target"} {
			ci := parseCI(vars("GITHUB_ACTIONS", "true", "GITHUB_EVENT_NAME", event, "GITHUB_BASE_REF", "main"))
			if !ci.github || !ci.pullRequest() || ci.pullBase != "origin/main" || ci.event != event {
				t.Errorf("%s: parseCI = %+v", event, ci)
			}
		}
	})
	t.Run("pull request with no base ref", func(t *testing.T) {
		t.Parallel()
		ci := parseCI(vars("GITHUB_ACTIONS", "true", "GITHUB_EVENT_NAME", "pull_request"))
		if !ci.pullRequest() || ci.pullBase != "" {
			t.Errorf("parseCI = %+v", ci)
		}
	})
	t.Run("GitHub variables outside GitHub Actions", func(t *testing.T) {
		t.Parallel()
		ci := parseCI(vars("GITHUB_EVENT_NAME", "pull_request", "GITHUB_BASE_REF", "main"))
		if ci.github || ci.pullRequest() || ci.pullBase != "" {
			t.Errorf("parseCI = %+v", ci)
		}
	})
	t.Run("merge group", func(t *testing.T) {
		t.Parallel()
		ci := parseCI(vars("GITHUB_ACTIONS", "true", "GITHUB_EVENT_NAME", "merge_group", "GITHUB_EVENT_PATH", payload))
		if ci.mergeGroupBase != mergeGroupSHA || ci.mergeGroupErr != nil {
			t.Errorf("parseCI = %+v", ci)
		}
	})
	t.Run("merge group with an unreadable or invalid payload", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{filepath.Join(dir, "missing.json"), bad} {
			ci := parseCI(vars("GITHUB_ACTIONS", "true", "GITHUB_EVENT_NAME", "merge_group", "GITHUB_EVENT_PATH", path))
			if ci.mergeGroupBase != "" || ci.mergeGroupErr == nil {
				t.Errorf("%s: parseCI = %+v", path, ci)
			}
		}
	})
	t.Run("GitLab", func(t *testing.T) {
		t.Parallel()
		ci := parseCI(vars("GITLAB_CI", "true", "CI_MERGE_REQUEST_DIFF_BASE_SHA", "mrsha"))
		if !ci.gitlab || ci.mrBase != "mrsha" || ci.mrFirstParent {
			t.Errorf("parseCI = %+v", ci)
		}
		for _, kind := range []string{"merged_result", "merge_train"} {
			ci := parseCI(vars("GITLAB_CI", "true", "CI_MERGE_REQUEST_EVENT_TYPE", kind, "CI_MERGE_REQUEST_DIFF_BASE_SHA", "mrsha"))
			if !ci.mrFirstParent || ci.mrBase != "" {
				t.Errorf("%s: parseCI = %+v", kind, ci)
			}
		}
	})
	t.Run("pre-commit", func(t *testing.T) {
		t.Parallel()
		ci := parseCI(vars("PRE_COMMIT", "1", "PRE_COMMIT_FROM_REF", "a", "PRE_COMMIT_TO_REF", "b"))
		if !ci.preCommit || !ci.preCommitRange() || ci.preCommitFrom != "a" || ci.preCommitTo != "b" {
			t.Errorf("parseCI = %+v", ci)
		}
	})
}
