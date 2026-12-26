package check

import (
	"context"
	"errors"
	"strings"
)

// baseSource says where the base of a run came from. Its String is what the summary names.
type baseSource int

const (
	// sourceNone is the zero value: no base, as for a supplied list of changed lines.
	sourceNone baseSource = iota
	sourceFlag
	sourceConfig
	sourceMR
	sourceUpstream
	sourceDefault
	sourcePull
	sourceMerge
	sourceRefs
	sourceStaged
	// sourceInfer means no rule named a base, so git is asked for the upstream branch or the remote default
	// branch. resolveBase replaces it with sourceUpstream or sourceDefault.
	sourceInfer
)

func (s baseSource) String() string {
	switch s {
	case sourceFlag:
		return "--base"
	case sourceConfig:
		return "base in .june/config.yml"
	case sourceMR:
		return "merge request diff base"
	case sourceUpstream:
		return "upstream branch"
	case sourceDefault:
		return "remote default branch"
	case sourcePull:
		return "pull request base"
	case sourceMerge:
		return "merge group base"
	case sourceRefs:
		return "pre-commit refs"
	case sourceStaged:
		return "staged diff"
	case sourceInfer:
		return "inferred base"
	}
	return ""
}

// baseChoice is the base a change is judged against.
type baseChoice struct {
	// ref is the base. It is empty for sourceInfer, which git has yet to name.
	ref    string
	source baseSource
	// staged is true when the other side of the diff is the index, not the worktree.
	staged bool
	// toRef is the commit the diff ends at instead of HEAD and the worktree, "" unless pre-commit names a range.
	toRef string
	// firstParent is true when ref is HEAD^1, which resolveBase pins to a commit id when git can name one.
	firstParent bool
}

// errPushNoBase is the refusal for a GitHub push event, which has no pull request base and whose upstream branch
// would be HEAD itself. resolveBase reports it after the work tree check, so a run outside git still says so.
var errPushNoBase = refusef("a push event has no pull request base, so the touched lines cannot be found. Fix: pass --base REF (for example --base origin/main) with fetch-depth: 0 on actions/checkout, or run june on pull_request")

// chooseBase picks the base a change is judged against, from the environment alone. docs/reference.md documents the
// order: the first hit wins.
//
//  1. --base
//  2. pre-commit refs (a --base still beats them)
//  3. the CI event base: a GitHub pull request or merge group
//  4. a GitLab merge request base
//  5. pre-commit's staged diff
//  6. base in .june/config.yml, unless pre-commit is running
//  7. the upstream branch, else the remote default branch (git names it: sourceInfer)
//
// Pre-commit's staged diff comes after the merge request base and the config base is skipped under pre-commit,
// so what the reference lists as "staged diff, then config" is the same order.
// A GitHub push event reaches step 7 with nothing to infer from and is refused.
func chooseBase(ci ciContext, req Request, cfg config) (baseChoice, error) {
	choice, err := chooseNamedBase(ci, req, cfg)
	if err != nil {
		return baseChoice{}, err
	}
	if strings.HasPrefix(choice.ref, "-") {
		return baseChoice{}, refusef("the base %q is not a git ref. Fix: pass a branch, tag or commit to --base", choice.ref)
	}
	if choice.source == sourceInfer && ci.github && ci.event == "push" {
		return baseChoice{}, errPushNoBase
	}
	return choice, nil
}

func chooseNamedBase(ci ciContext, req Request, cfg config) (baseChoice, error) {
	if req.Base != "" {
		return baseChoice{ref: req.Base, source: sourceFlag}, nil
	}
	if ci.preCommitRange() {
		return baseChoice{ref: ci.preCommitFrom, source: sourceRefs, toRef: ci.preCommitTo}, nil
	}
	ref, source, err := ci.eventBase()
	if err != nil {
		return baseChoice{}, err
	}
	if ref != "" {
		return baseChoice{ref: ref, source: source}, nil
	}
	if ci.gitlab && ci.mrFirstParent {
		return baseChoice{ref: "HEAD^1", source: sourceMR, firstParent: true}, nil
	}
	if ci.gitlab && ci.mrBase != "" {
		return baseChoice{ref: ci.mrBase, source: sourceMR}, nil
	}
	if ci.preCommit {
		return baseChoice{ref: "HEAD", source: sourceStaged, staged: true}, nil
	}
	if cfg.Base != "" {
		return baseChoice{ref: cfg.Base, source: sourceConfig}, nil
	}
	return baseChoice{source: sourceInfer}, nil
}

// resolveBase is chooseBase plus the three answers only git has: that the directory is a work tree, the
// commit a merged-results merge request pipeline judges from, and the upstream or default branch of a bare run.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func resolveBase(ctx context.Context, env Env, ci ciContext, req Request, cfg config) (baseChoice, error) {
	choice, err := chooseBase(ci, req, cfg)
	if err != nil && !errors.Is(err, errPushNoBase) {
		return baseChoice{}, err
	}
	if err := requireWorkTree(ctx, env); err != nil {
		return baseChoice{}, err
	}
	if err != nil {
		return baseChoice{}, err
	}
	if choice.firstParent {
		// An unresolvable first parent stays "HEAD^1", which the git adapter refuses with a named fix.
		if out, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", "HEAD^1^{commit}"); err == nil {
			if sha := strings.TrimSpace(out); sha != "" {
				choice.ref = sha
			}
		}
	}
	if choice.source == sourceInfer {
		ref, source := inferBase(ctx, env)
		if ref == "" && ci.github {
			return baseChoice{}, refusef("a %s event has no pull request base, so the touched lines cannot be found. Fix: pass --base REF (for example --base origin/main) with fetch-depth: 0 on actions/checkout, or run june on pull_request", ci.event)
		}
		if ref == "" {
			return baseChoice{}, refusef("no base branch can be inferred because the current branch has no upstream and the repository has no remote default branch. Fix: pass --base REF, or --changed-lines FILE")
		}
		choice.ref, choice.source = ref, source
	}
	return choice, nil
}
