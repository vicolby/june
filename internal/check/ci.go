package check

import (
	"encoding/json"
	"os"
)

// ciContext is what the environment says about the CI provider and pre-commit run june is in.
// It is parsed once per run, so no later step probes the environment variables again.
type ciContext struct {
	github bool
	// event is GITHUB_EVENT_NAME, "" outside GitHub Actions.
	event string
	// pullBase is the remote-tracking ref of the branch a pull request targets (actions/checkout fetches it
	// with fetch-depth: 0), "" outside a pull request event or when the event names no branch.
	pullBase string
	// mergeGroupBase is the commit a merge group is queued on, read from the event payload.
	// mergeGroupErr is the refusal for an unreadable or invalid payload; it surfaces only when the base is needed.
	mergeGroupBase string
	mergeGroupErr  error

	gitlab bool
	// mrBase is the diff base of a detached merge request pipeline, "" when the pipeline names none.
	mrBase string
	// mrFirstParent is true for a merged-results or merge train pipeline, which judges from HEAD's first parent.
	// CI_MERGE_REQUEST_TARGET_BRANCH_SHA is never used: it is the target branch tip, which on a later
	// merge train car sits behind the first parent and would blame this merge request for the cars ahead of it.
	mrFirstParent bool

	// preCommit is true under pre-commit. preCommitFrom and preCommitTo are the refs of a range run, "" when
	// pre-commit names no range.
	preCommit                  bool
	preCommitFrom, preCommitTo string
}

// parseCI reads the CI provider and pre-commit variables of env.
func parseCI(env Env) ciContext {
	v := env.Vars
	ci := ciContext{
		github:        v["GITHUB_ACTIONS"] == "true",
		gitlab:        v["GITLAB_CI"] == "true",
		preCommit:     v["PRE_COMMIT"] == "1",
		preCommitFrom: v["PRE_COMMIT_FROM_REF"],
		preCommitTo:   v["PRE_COMMIT_TO_REF"],
	}
	if ci.github {
		ci.event = v["GITHUB_EVENT_NAME"]
		switch ci.event {
		case "pull_request", "pull_request_target":
			if ref := v["GITHUB_BASE_REF"]; ref != "" {
				ci.pullBase = "origin/" + ref
			}
		case "merge_group":
			// GITHUB_BASE_REF is empty for a merge group; the event payload has merge_group.base_sha.
			ci.mergeGroupBase, ci.mergeGroupErr = mergeGroupBase(v["GITHUB_EVENT_PATH"])
		}
	}
	if ci.gitlab {
		switch v["CI_MERGE_REQUEST_EVENT_TYPE"] {
		case "merged_result", "merge_train":
			ci.mrFirstParent = true
		default:
			ci.mrBase = v["CI_MERGE_REQUEST_DIFF_BASE_SHA"]
		}
	}
	return ci
}

// mergeGroupBase reads merge_group.base_sha from the event payload at path.
func mergeGroupBase(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", refusef("the merge group event payload cannot be read (%v). Fix: provide a readable GITHUB_EVENT_PATH, or pass --base REF", err)
	}
	var payload struct {
		MergeGroup struct {
			BaseSHA string `json:"base_sha"`
		} `json:"merge_group"`
	}
	if json.Unmarshal(data, &payload) != nil || !isObjectID(payload.MergeGroup.BaseSHA) {
		return "", refusef("the merge group event payload has no valid merge_group.base_sha. Fix: provide the merge_group event payload in GITHUB_EVENT_PATH, or pass --base REF")
	}
	return payload.MergeGroup.BaseSHA, nil
}

// isObjectID reports whether s is a full git object name in hex, SHA-1 or SHA-256.
func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// pullRequest reports whether this is a GitHub pull request event, whether or not it names a base.
func (ci ciContext) pullRequest() bool {
	return ci.github && (ci.event == "pull_request" || ci.event == "pull_request_target")
}

// preCommitRange reports whether pre-commit names a range of commits to judge.
func (ci ciContext) preCommitRange() bool { return ci.preCommitFrom != "" && ci.preCommitTo != "" }

// eventBase is the base a GitHub event names: the branch a pull request targets, or the commit a merge group
// is queued on. It returns an empty ref outside those events and a refusal for an unreadable or invalid merge group payload.
func (ci ciContext) eventBase() (ref string, source baseSource, err error) {
	switch {
	case ci.pullBase != "":
		return ci.pullBase, sourcePull, nil
	case ci.mergeGroupErr != nil:
		return "", sourceNone, ci.mergeGroupErr
	case ci.mergeGroupBase != "":
		return ci.mergeGroupBase, sourceMerge, nil
	}
	return "", sourceNone, nil
}
