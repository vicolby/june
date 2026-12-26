package check

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// scope names the base a git run judged against and where june got it.
// scanDir is a temporary tree of the diff post-image for a staged or ref run; empty means the worktree.
// The caller removes scanDir when it is set.
type scope struct {
	base, source, scanDir string
	// notRegular counts changed .py paths june left out because they are not regular files.
	notRegular int
	notPresent int
	// diffs says which trees a git run compared, so structure rules can read the paths it added and deleted. Nil for a supplied list.
	diffs *gitRange
	// paths are the added and deleted paths a supplied list names, for structure rules.
	paths pathChanges
}

// gitRange is the change a git run judged: the merge base, and whether the other side is the index or a commit
// instead of the worktree.
type gitRange struct {
	mergeBase string
	staged    bool
	toRef     string
}

// fullDepth is the fix for a GitLab clone too shallow to hold the merge request diff base.
const fullDepth = "clone the full history, with GIT_DEPTH: 0 in the GitLab CI job variables"

const (
	sourceFlag     = "--base"
	sourceConfig   = "base in .june/config.yml"
	sourceMR       = "merge request diff base"
	sourceUpstream = "upstream branch"
	sourceDefault  = "remote default branch"
	sourcePull     = "pull request base"
	sourceMerge    = "merge group base"
	sourceRefs     = "pre-commit refs"
	sourceStaged   = "staged diff"
)

// onGitHub reports whether env is a GitHub Actions run.
func onGitHub(env Env) bool { return env.Vars["GITHUB_ACTIONS"] == "true" }

// eventBase is the base a GitHub event names: the remote-tracking ref of the branch a pull request
// targets (actions/checkout fetches it with fetch-depth: 0), or the commit a merge group is queued on.
// It returns an empty base outside those events and an error for an unreadable or invalid merge group payload.
func eventBase(env Env) (base, source string, err error) {
	if !onGitHub(env) {
		return "", "", nil
	}
	switch env.Vars["GITHUB_EVENT_NAME"] {
	case "pull_request", "pull_request_target":
		if ref := env.Vars["GITHUB_BASE_REF"]; ref != "" {
			return "origin/" + ref, sourcePull, nil
		}
	case "merge_group":
		// GITHUB_BASE_REF is empty for a merge group; the event payload has merge_group.base_sha.
		data, err := os.ReadFile(env.Vars["GITHUB_EVENT_PATH"])
		if err != nil {
			return "", "", fmt.Errorf("the merge group event payload cannot be read (%w). Fix: provide a readable GITHUB_EVENT_PATH, or pass --base REF", err)
		}
		var payload struct {
			MergeGroup struct {
				BaseSHA string `json:"base_sha"`
			} `json:"merge_group"`
		}
		if json.Unmarshal(data, &payload) != nil || !isObjectID(payload.MergeGroup.BaseSHA) {
			return "", "", errors.New("the merge group event payload has no valid merge_group.base_sha. Fix: provide the merge_group event payload in GITHUB_EVENT_PATH, or pass --base REF")
		}
		return payload.MergeGroup.BaseSHA, sourceMerge, nil
	}
	return "", "", nil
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

func pullRequestEvent(env Env) bool {
	if !onGitHub(env) {
		return false
	}
	event := env.Vars["GITHUB_EVENT_NAME"]
	return event == "pull_request" || event == "pull_request_target"
}

// gitTouched finds the lines a change added or edited.
// An empty base follows the inference order documented in README.md under Usage.
// Refs and the staged diff are read from the Env, never from the process.
// A ref run reads the to-ref from the object store. A staged or ref run scans that diff's
// post-image, not the worktree. A local run includes the worktree and untracked files.
// source says where a non-empty base came from, so a refusal can name the right fix.
// ignoreSpace reads the patch with git diff -w, so a line that differs from its old self only in whitespace is not touched.
// Paths are relative to env.Dir. The returned message is a complete "<cause>. Fix: <instruction>" refusal.
// A cancelled context returns its error.
func gitTouched(ctx context.Context, env Env, base, source string, ignoreSpace bool, skip *excluder) (touchedSet, scope, *string, error) {
	sc := scope{base: base, source: source}
	staged := false
	toRef := ""
	scanDir := ""
	keepScan := false
	defer func() {
		if !keepScan && scanDir != "" {
			_ = os.RemoveAll(scanDir)
		}
	}()
	refuse := func(format string, a ...any) (touchedSet, scope, *string, error) {
		msg := fmt.Sprintf(format, a...)
		return nil, scope{}, &msg, nil
	}
	// A caller-resolved GitLab or config base must still yield to pre-commit refs or a GitHub event base.
	if source != sourceFlag {
		from, to := env.Vars["PRE_COMMIT_FROM_REF"], env.Vars["PRE_COMMIT_TO_REF"]
		if from != "" && to != "" {
			base, toRef = from, to
			sc = scope{base: base, source: sourceRefs}
		} else {
			eb, src, err := eventBase(env)
			if err != nil {
				return refuse("%s", err)
			}
			if eb != "" {
				base = eb
				sc = scope{base: base, source: src}
			}
		}
	}
	if strings.HasPrefix(base, "-") {
		return refuse("the base %q is not a git ref. Fix: pass a branch, tag or commit to --base", base)
	}

	if _, err := git(ctx, env, "", "rev-parse", "--is-inside-work-tree"); err != nil {
		if ctx.Err() != nil {
			return nil, scope{}, nil, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return refuse("git was not found, so the touched lines cannot be found. Fix: install git and put it on PATH, or pass --changed-lines FILE")
		}
		said := gitSaid(err)
		if root, ok := dubiousRoot(said); ok {
			return refuse("git refuses to use this repository (%s). Fix: git config --global --add safe.directory %s", said, shellQuote(root))
		}
		if !strings.Contains(said, "dubious ownership") && (said == "" || strings.Contains(said, "not a git repository")) {
			return refuse("the touched lines cannot be found because %s is not inside a git work tree. Fix: run june inside the repository, or pass --changed-lines FILE", filepath.Base(env.Dir))
		}
		return refuse("git could not inspect the repository (%s). Fix: run git rev-parse --is-inside-work-tree to see why", said)
	}
	if base == "" {
		if env.Vars["PRE_COMMIT"] == "1" {
			staged = true
			sc = scope{base: "HEAD", source: sourceStaged}
		} else {
			// actions/checkout makes the pushed branch track itself, so an upstream there would be HEAD and judge nothing.
			pushed := onGitHub(env) && env.Vars["GITHUB_EVENT_NAME"] == "push"
			inferred, got := "", ""
			if !pushed {
				inferred, got = inferBase(ctx, env)
			}
			if err := ctx.Err(); err != nil {
				return nil, scope{}, nil, err
			}
			if inferred == "" && onGitHub(env) {
				event := env.Vars["GITHUB_EVENT_NAME"]
				return refuse("a %s event has no pull request base, so the touched lines cannot be found. Fix: pass --base REF (for example --base origin/main) with fetch-depth: 0 on actions/checkout, or run june on pull_request", event)
			}
			if inferred == "" {
				return refuse("no base branch can be inferred because the current branch has no upstream and the repository has no remote default branch. Fix: pass --base REF, or --changed-lines FILE")
			}
			base = inferred
			sc = scope{base: base, source: got}
		}
	}

	var mb string
	if staged {
		if head, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
			mb = head
		} else if ctx.Err() != nil {
			return nil, scope{}, nil, ctx.Err()
		} else {
			id, err := git(ctx, env, "", "hash-object", "-t", "tree", "--stdin")
			if err != nil {
				if ctx.Err() != nil {
					return nil, scope{}, nil, ctx.Err()
				}
				return refuse("git could not name the empty tree (%v). Fix: run git hash-object -t tree --stdin to see why", err)
			}
			mb = strings.TrimSpace(id)
			sc.base = mb
		}
	} else {
		if _, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return nil, scope{}, nil, ctx.Err()
			}
			if sc.source == sourcePull {
				return refuse("the base %q is not a commit in this repository. Fix: set fetch-depth: 0 on actions/checkout so the pull request base is fetched, or pass an existing branch, tag or commit to --base", base)
			}
			if sc.source == sourceMerge {
				return refuse("the merge group base %s is not a commit in this repository. Fix: set fetch-depth: 0 on actions/checkout so the merge group base is fetched", base)
			}
			if sc.source == sourceMR {
				return refuse("the merge request diff base %s is not a commit in this repository. Fix: %s", base, fullDepth)
			}
			return refuse("the base %q is not a commit in this repository. Fix: fetch it, or pass an existing branch, tag or commit to --base", base)
		}
		end := "HEAD"
		if toRef != "" {
			if _, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", toRef+"^{commit}"); err != nil {
				if ctx.Err() != nil {
					return nil, scope{}, nil, ctx.Err()
				}
				return refuse("pre-commit's to-ref %q is not a commit in this repository. Fix: fetch it, or pass --base REF or --changed-lines FILE", toRef)
			}
			end = toRef
		}
		var err error
		if mb, err = git(ctx, env, "", "merge-base", base, end); err != nil {
			if ctx.Err() != nil {
				return nil, scope{}, nil, ctx.Err()
			}
			if sc.source == sourceMR {
				return refuse("HEAD and the merge request diff base %s have no merge base, so the touched lines are unknowable. Fix: %s", base, fullDepth)
			}
			return refuse("%s and %q have no merge base, so the touched lines are unknowable. Fix: fetch full history (git fetch --unshallow) or pass a base that shares history with %s", end, base, end)
		}
	}

	prefix, err := git(ctx, env, "", "rev-parse", "--show-prefix")
	if err != nil {
		if ctx.Err() != nil {
			return nil, scope{}, nil, ctx.Err()
		}
		return refuse("git could not locate the working directory (%s). Fix: run git status to see why", gitCause(err))
	}
	prefix = strings.TrimSuffix(prefix, "\n")
	// A local run (no staged diff, no ref range) judges the worktree, so it also sees untracked files,
	// and a tracked file that is absent because of a sparse checkout.
	local := !staged && toRef == ""
	absent := map[string]bool{}
	excluded := touchedSet{}
	if local {
		fresh, notRegular, bad, err := untrackedPython(ctx, env, skip, excluded)
		if bad != nil || err != nil {
			return nil, scope{}, bad, err
		}
		sc.notRegular += notRegular
		var flagged []string
		if absent, flagged, bad, err = indexFlags(ctx, env, prefix, skip); bad != nil || err != nil {
			return nil, scope{}, bad, err
		}
		// Preserve the caller's index unless untracked files, flags or exclusions need a private overlay.
		hasGlobs := len(skip.globs)+len(skip.rootGlobs) > 0
		if len(fresh) > 0 || len(flagged) > 0 || hasGlobs {
			dir, err := os.MkdirTemp("", "june-git-")
			if err != nil {
				return refuse("a temporary git index cannot be created. Fix: check temporary directory permissions and run june again")
			}
			defer func() { _ = os.RemoveAll(dir) }()
			var bad *string
			if env, bad, err = overlayIndex(ctx, env, dir, prefix, fresh, flagged); bad != nil || err != nil {
				return nil, scope{}, bad, err
			}
			if hasGlobs {
				if err := maskExcluded(ctx, env, skip, excluded); err != nil {
					if ctx.Err() != nil {
						return nil, scope{}, nil, ctx.Err()
					}
					return refuse("excluded files cannot be masked in the temporary git index (%s). Fix: run git status and check temporary directory permissions", gitCause(err))
				}
			}
		}
	}
	// -M forces rename detection whatever diff.renames says, so a pure rename shows no hunk.
	// --no-textconv and --no-ext-diff keep the diff a pure function of the trees.
	// A staged run diffs the index itself, which pre-commit points at the tree the commit will hold,
	// and the scan reads those index blobs.
	// A ref run diffs the to-ref and the scan reads that commit's blobs, so the worktree and the index do not join.
	var cached, tip []string
	switch {
	case staged:
		cached = []string{"--cached"}
	case toRef != "":
		tip = []string{toRef}
	}
	nameArgs := append(append([]string{"diff"}, cached...), "--name-status", "--diff-filter=d", "-z", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", "-M", strings.TrimSpace(mb))
	changes, err := git(ctx, env, "", append(append(nameArgs, tip...), "--")...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, scope{}, nil, ctx.Err()
		}
		return refuse("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", sc.base, err, sc.base)
	}
	// The names are all the patch needs to be told. Each Python destination has one source that the
	// full diff paired it with, or none; a patch limited to Python files can pair it otherwise,
	// when its source is not Python or another file competes for it, so those are diffed as pairs below.
	type origin struct {
		from string // "" unless the file was renamed
		pure bool   // renamed with no change of content
	}
	want := map[string]origin{}
	for records := strings.Split(changes, "\x00"); len(records) >= 2; {
		status, source := records[0], records[1]
		records = records[2:]
		destination := source
		o := origin{}
		if strings.HasPrefix(status, "R") {
			destination = records[0]
			records = records[1:]
			o = origin{from: source, pure: status == "R100"}
		}
		if path.Ext(destination) == ".py" && strings.HasPrefix(destination, prefix) {
			if rel := strings.TrimPrefix(destination, prefix); skip.excluded(rel) {
				excluded[rel] = nil
				continue
			}
			want[destination] = o
		}
	}
	parsed := touchedSet{}
	if len(want) > 0 {
		// Without exclusions or positional narrowing, one Python patch suffices. Filtered runs use the bounded pair batches
		// below so discarded destinations and unrelated deletions never enter a content patch.
		args := append(append([]string{"-c", "core.quotepath=off", "diff"}, cached...), patchFlags...)
		if ignoreSpace {
			args = append(args, "-w")
		}
		args = append(append(args, strings.TrimSpace(mb)), tip...)
		got := map[string]string{}
		if !skip.active() {
			patch, err := git(ctx, env, "", append(args, "--", pythonPathspec)...)
			if err != nil {
				if ctx.Err() != nil {
					return nil, scope{}, nil, ctx.Err()
				}
				return refuse("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", sc.base, err, sc.base)
			}
			parsed = parsePatch(patch)
			got = renamedFrom(patch)
		}
		var redo []rename
		for destination, o := range want {
			if !skip.active() && got[destination] == o.from {
				continue
			}
			delete(parsed, destination)
			if !o.pure { // a pure rename has no hunk to read
				redo = append(redo, rename{o.from, destination})
			}
		}
		sort.Slice(redo, func(i, j int) bool { return redo[i].to < redo[j].to })
		for start := 0; start < len(redo); {
			end, size := start, 0
			for end < len(redo) && (end == start || size+redo[end].size() <= pathspecBudget) {
				size += redo[end].size()
				end++
			}
			var specs []string
			for _, r := range redo[start:end] {
				if r.from != "" {
					specs = append(specs, exactPathspec(r.from))
				}
				specs = append(specs, exactPathspec(r.to))
			}
			patch, err := git(ctx, env, "", append(append(args, "--"), specs...)...)
			if err != nil {
				if ctx.Err() != nil {
					return nil, scope{}, nil, ctx.Err()
				}
				return refuse("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", sc.base, err, sc.base)
			}
			// Git pairs renames across every pathspec of one process, so a file in the batch can take
			// the source of another. A pairing that is not the full diff's is diffed again with no
			// other file in the process, where it can only pair with its own source.
			spans, got := parsePatch(patch), renamedFrom(patch)
			for _, r := range redo[start:end] {
				if got[r.to] == r.from {
					if s, ok := spans[r.to]; ok {
						parsed[r.to] = s
					}
					continue
				}
				specs := []string{exactPathspec(r.to)}
				if r.from != "" {
					specs = append(specs, exactPathspec(r.from))
				}
				alone, err := git(ctx, env, "", append(append(args, "--"), specs...)...)
				if err != nil {
					if ctx.Err() != nil {
						return nil, scope{}, nil, ctx.Err()
					}
					return refuse("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", sc.base, err, sc.base)
				}
				if s, ok := parsePatch(alone)[r.to]; ok {
					parsed[r.to] = s
				}
			}
			start = end
		}
	}
	var post map[string]postBlob
	if staged || toRef != "" {
		rawArgs := append(append([]string{"diff"}, cached...), "--raw", "--abbrev=64", "--diff-filter=d", "-z", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", "-M", strings.TrimSpace(mb))
		raw, err := git(ctx, env, "", append(append(rawArgs, tip...), "--")...)
		if err != nil {
			if ctx.Err() != nil {
				return nil, scope{}, nil, ctx.Err()
			}
			return refuse("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", sc.base, err, sc.base)
		}
		post = parseRaw(raw)
	}
	var blobs map[string][]byte
	if post != nil {
		// One process reads every post-image blob, however many files changed.
		var shas []string
		for _, name := range parsed.pythonFiles() {
			if _, ok := want[name]; !ok {
				continue
			}
			if blob, ok := post[name]; ok && strings.HasPrefix(name, prefix) && strings.HasPrefix(blob.mode, "100") {
				shas = append(shas, blob.sha)
			}
		}
		var err error
		if blobs, err = readBlobs(ctx, env, shas); err != nil {
			if ctx.Err() != nil {
				return nil, scope{}, nil, ctx.Err()
			}
			return refuse("git could not read the changed files (%v). Fix: run git status to see why", err)
		}
	}
	set := excluded
	for _, name := range parsed.pythonFiles() {
		if _, ok := want[name]; !ok {
			continue
		}
		rel := strings.TrimPrefix(name, prefix)
		if post != nil {
			blob, ok := post[name]
			if !ok {
				return refuse("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
			}
			if !strings.HasPrefix(blob.mode, "100") {
				sc.notRegular++
				continue
			}
			content, ok := blobs[blob.sha]
			if !ok {
				return refuse("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
			}
			if err := writeScanFile(&scanDir, rel, content); err != nil {
				return refuse("a temporary copy of %q cannot be created. Fix: check temporary directory permissions and run june again", rel)
			}
		} else {
			abs := filepath.Join(env.Dir, filepath.FromSlash(rel))
			info, err := os.Lstat(abs)
			if os.IsNotExist(err) && absent[name] {
				sc.notPresent++
				continue
			}
			if err != nil {
				return refuse("changed file %q cannot be inspected. Fix: check its permissions and run june again", rel)
			}
			if !info.Mode().IsRegular() {
				sc.notRegular++
				continue
			}
			if _, err = os.ReadFile(abs); err != nil {
				return refuse("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
			}
		}
		set[rel] = parsed[name]
	}
	if err := ctx.Err(); err != nil {
		return nil, scope{}, nil, err
	}
	sc.scanDir = scanDir
	sc.diffs = &gitRange{mergeBase: strings.TrimSpace(mb), staged: staged, toRef: toRef}
	keepScan = true
	return set, sc, nil, nil
}

// patchFlags make the zero-context patch a pure function of the trees.
var patchFlags = []string{"--text", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "-M", "--unified=0", "--inter-hunk-context=0"}

// pythonPathspec limits a diff to Python files, whatever their number: a pathspec per file would
// overflow argv on a large change. A patch without it would read every changed file, binary assets included.
const pythonPathspec = ":(top,glob)**/*.py"

// pathspecBudget bounds the pathspec bytes of one git process, far below the smallest argv limit.
const pathspecBudget = 48 << 10

// rename is a file to diff against its own source, or by itself when from is empty.
type rename struct{ from, to string }

func (r rename) size() int { return 2*(len(r.from)+len(r.to)) + 2*len(":(top,glob)") + 2 }

// untrackedPython lists the regular untracked Python files below env.Dir, ignored files excluded.
// The returned message is a complete "<cause>. Fix: <instruction>" refusal.
func untrackedPython(ctx context.Context, env Env, skip *excluder, excluded touchedSet) ([]string, int, *string, error) {
	refuse := func(format string, a ...any) ([]string, int, *string, error) {
		msg := fmt.Sprintf(format, a...)
		return nil, 0, &msg, nil
	}
	untracked, err := git(ctx, env, "", "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, nil, ctx.Err()
		}
		return refuse("git could not list untracked files (%v). Fix: run git status to see why", err)
	}
	var names []string
	var notRegular int
	if untracked == "" {
		return nil, 0, nil, nil
	}
	for _, name := range strings.Split(strings.TrimSuffix(untracked, "\x00"), "\x00") {
		if path.Ext(name) != ".py" {
			continue
		}
		if skip.matched(name) {
			excluded[name] = nil
			continue
		}
		info, err := os.Lstat(filepath.Join(env.Dir, filepath.FromSlash(name)))
		if err != nil {
			return refuse("untracked file %q cannot be inspected. Fix: check its permissions and run june again", name)
		}
		if info.Mode().IsRegular() {
			names = append(names, name)
		} else if !skip.outside(name) {
			notRegular++
		}
	}
	return names, notRegular, nil, nil
}

// maskExcluded keeps index blobs available for rename pairing while preventing git from opening
// excluded worktree files. env must point at a private index. Plumbing diff-files without rename
// detection reports stat changes without comparing content; stdin keeps the index update bounded.
func maskExcluded(ctx context.Context, env Env, skip *excluder, excluded touchedSet) error {
	changed, err := git(ctx, env, "", "diff-files", "--raw", "--no-renames", "-z", "--")
	if err != nil {
		return err
	}
	post := map[string]postBlob{}
	for name, blob := range parseRaw(changed) {
		post[skip.fromRoot(name)] = blob
	}
	for name := range post {
		if path.Ext(name) == ".py" && skip.matched(name) {
			excluded[name] = nil
		}
	}
	listing, err := git(ctx, env, "", "ls-files", "-z", "--", ":/")
	if err != nil {
		return err
	}
	var names strings.Builder
	for _, name := range strings.Split(listing, "\x00") {
		// A deletion has no worktree content to hide, and must remain a rename source.
		if name != "" && skip.matched(name) && post[name].mode != "000000" {
			names.WriteString(name)
			names.WriteByte(0)
		}
	}
	if names.Len() == 0 {
		return nil
	}
	_, err = git(ctx, env, names.String(), "update-index", "--skip-worktree", "-z", "--stdin")
	return err
}

// indexFlags reads how the caller's index marks its tracked files, in one listing.
// absent holds the repository paths that a sparse checkout left out of the worktree.
// flagged lists the entries a diff against the worktree would misread: one marked assume-unchanged,
// or skip-worktree while its file is present, hides edits. Each is an index line "mode sha stage<TAB>path".
func indexFlags(ctx context.Context, env Env, prefix string, skip *excluder) (absent map[string]bool, flagged []string, bad *string, err error) {
	refuse := func(format string, a ...any) (map[string]bool, []string, *string, error) {
		msg := fmt.Sprintf(format, a...)
		return nil, nil, &msg, nil
	}
	listing, err := git(ctx, env, "", "ls-files", "--stage", "-t", "-v", "-z", "--", ":/")
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		return refuse("git could not list tracked files (%s). Fix: run git status to see why", gitCause(err))
	}
	absent = map[string]bool{}
	for _, record := range strings.Split(listing, "\x00") {
		if len(record) < 3 {
			continue
		}
		tag, entry := record[0], record[2:]
		assumed := tag >= 'a' && tag <= 'z'
		if tag != 'S' && tag != 's' && !assumed {
			continue
		}
		_, name, _ := strings.Cut(entry, "\t")
		if skip.matched(name) {
			continue
		}
		if tag == 'S' || tag == 's' {
			_, err := os.Lstat(filepath.Join(env.Dir, filepath.FromSlash(name)))
			if os.IsNotExist(err) {
				absent[path.Join(prefix, name)] = true // skip-worktree: a diff never looks at the worktree for it
				continue
			}
			if err != nil {
				return refuse("sparse file %q cannot be inspected. Fix: check its permissions and run june again", name)
			}
		}
		flagged = append(flagged, metaOf(entry)+"\t"+path.Join(prefix, name))
	}
	return absent, flagged, nil, nil
}

// metaOf is the "mode sha stage" part of an index line.
func metaOf(entry string) string {
	meta, _, _ := strings.Cut(entry, "\t")
	return meta
}

// overlayIndex returns env pointing at a private copy of the caller's index, which keeps its stat cache,
// changed so that a diff of the worktree against a tree sees the worktree as it is:
//   - each untracked Python file is a tracked, empty one, so the diff reports its whole content as added,
//     and can pair it with a deleted file as a rename;
//   - each flagged entry is replaced by a plain one with no stat data, so git reads the file instead of trusting a flag.
//
// Only those files are read, so the cost follows them and not the size of the repository.
// dir holds the copy and is the caller's to remove.
func overlayIndex(ctx context.Context, env Env, dir, prefix string, fresh, flagged []string) (Env, *string, error) {
	fail := func(msg string) (Env, *string, error) {
		if ctx.Err() != nil {
			return env, nil, ctx.Err()
		}
		return env, &msg, nil
	}
	const prepare = "a temporary git index cannot be prepared. Fix: run git status and check temporary directory permissions"
	located, err := git(ctx, env, "", "rev-parse", "--git-path", "index")
	if err != nil {
		return fail(fmt.Sprintf("git could not locate its index (%s). Fix: run git status to see why", gitCause(err)))
	}
	real := strings.TrimSuffix(located, "\n")
	if !filepath.IsAbs(real) {
		real = filepath.Join(env.Dir, real)
	}
	copyTo := filepath.Join(dir, "index")
	if data, err := os.ReadFile(real); err == nil {
		if err := os.WriteFile(copyTo, data, 0o600); err != nil {
			return fail(prepare)
		}
	} else if !os.IsNotExist(err) {
		return fail(prepare)
	}
	vars := make(map[string]string, len(env.Vars)+1)
	for k, v := range env.Vars {
		vars[k] = v
	}
	vars["GIT_INDEX_FILE"] = copyTo
	env.Vars = vars

	var entries strings.Builder
	for _, entry := range flagged {
		entries.WriteString(entry)
		entries.WriteByte(0)
	}
	if len(fresh) > 0 {
		empty, err := git(ctx, env, "", "hash-object", "--stdin")
		if err != nil {
			return fail(fmt.Sprintf("git could not prepare untracked files (%s). Fix: run git status to see why", gitCause(err)))
		}
		for _, name := range fresh {
			mode := "100644"
			if info, err := os.Lstat(filepath.Join(env.Dir, filepath.FromSlash(name))); err == nil && info.Mode().Perm()&0o111 != 0 {
				mode = "100755"
			}
			fmt.Fprintf(&entries, "%s %s 0\t%s%s\x00", mode, strings.TrimSpace(empty), prefix, name)
		}
	}
	if _, err := git(ctx, env, entries.String(), "-c", "core.ignorestat=false", "update-index", "--no-split-index", "-z", "--index-info"); err != nil {
		return fail(fmt.Sprintf("a temporary git index cannot be prepared (%s). Fix: run git status and check temporary directory permissions", gitCause(err)))
	}
	return env, nil, nil
}

// postBlob is one destination in a raw diff: mode is the git file mode and sha is the post-image blob.
type postBlob struct{ mode, sha string }

// parseRaw reads a -z --raw diff into the post-image of each destination path.
func parseRaw(raw string) map[string]postBlob {
	out := map[string]postBlob{}
	records := strings.Split(raw, "\x00")
	for len(records) >= 2 && records[0] != "" {
		meta, path := records[0], records[1]
		records = records[2:]
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			break
		}
		status := fields[4]
		dest := path
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if len(records) == 0 || records[0] == "" {
				break
			}
			dest = records[0]
			records = records[1:]
		}
		out[dest] = postBlob{mode: fields[1], sha: fields[3]}
	}
	return out
}

// writeScanFile stores content where a later scan reads it, under the repo-relative path.
func writeScanFile(dir *string, rel string, content []byte) error {
	if *dir == "" {
		d, err := os.MkdirTemp("", "june-post-")
		if err != nil {
			return err
		}
		*dir = d
	}
	path := filepath.Join(*dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

// inferBase picks the base of a bare run: the upstream branch of HEAD, else the default branch of origin.
// It returns "" when neither exists. Both are local reads; nothing is fetched.
func inferBase(ctx context.Context, env Env) (base, source string) {
	if out, err := git(ctx, env, "", "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		if name := strings.TrimSpace(out); name != "" {
			return name, sourceUpstream
		}
	}
	if out, err := git(ctx, env, "", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if name := strings.TrimSpace(out); name != "" {
			return name, sourceDefault
		}
	}
	return "", ""
}

func exactPathspec(name string) string {
	var pattern strings.Builder
	pattern.WriteString(":(top,glob)")
	for i := 0; i < len(name); i++ {
		if name[i] != '/' {
			pattern.WriteByte('\\')
		}
		pattern.WriteByte(name[i])
	}
	return pattern.String()
}

// scrubbedVars are the caller's git variables that change what a diff or a pathspec means.
// git drops them so the touched lines depend on the trees, not on the caller's shell.
var scrubbedVars = map[string]bool{
	"GIT_DIFF_OPTS":         true,
	"GIT_EXTERNAL_DIFF":     true,
	"GIT_GLOB_PATHSPECS":    true,
	"GIT_ICASE_PATHSPECS":   true,
	"GIT_LITERAL_PATHSPECS": true,
	"GIT_NOGLOB_PATHSPECS":  true,
}

// gitCommand prepares git to run in env.Dir with a scrubbed, read-only, non-interactive environment.
func gitCommand(ctx context.Context, env Env, input string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = env.Dir
	cmd.Env = make([]string, 0, len(env.Vars)+4)
	for k, v := range env.Vars {
		if !scrubbedVars[k] {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	// Later entries win, so these fix the language and keep git read-only and non-interactive.
	cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(input)
	return cmd
}

// readBlobs reads the contents of the given blobs with one git process, by object id.
// An id git does not have is absent from the result.
func readBlobs(ctx context.Context, env Env, shas []string) (map[string][]byte, error) {
	blobs := make(map[string][]byte, len(shas))
	if len(shas) == 0 {
		return blobs, nil
	}
	var want strings.Builder
	for _, sha := range shas {
		want.WriteString(sha)
		want.WriteByte('\n')
	}
	cmd := gitCommand(ctx, env, want.String(), "cat-file", "--batch")
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(out, 1<<16)
	var readErr error
	for range shas {
		header, err := r.ReadString('\n')
		if err != nil {
			readErr = err
			break
		}
		fields := strings.Fields(header) // "<id> <type> <size>", or "<id> missing"
		if len(fields) != 3 {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 {
			readErr = fmt.Errorf("unexpected cat-file header %q", strings.TrimSpace(header))
			break
		}
		content := make([]byte, size+1) // the object, then the newline that ends it
		if _, err := io.ReadFull(r, content); err != nil {
			readErr = err
			break
		}
		if fields[1] == "blob" {
			blobs[fields[0]] = content[:size]
		}
	}
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return nil, &gitError{err: waitErr, stderr: firstLine(msg)}
		}
		return nil, waitErr
	}
	return blobs, nil
}

// git runs git in env.Dir and returns its standard output.
func git(ctx context.Context, env Env, input string, args ...string) (string, error) {
	cmd := gitCommand(ctx, env, input, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return "", &gitError{err: err, stderr: firstLine(msg)}
		}
		return "", err
	}
	return out.String(), nil
}

// gitError is a failed git run with the first line of what git said on standard error.
type gitError struct {
	err    error
	stderr string
}

func (e *gitError) Error() string { return e.err.Error() + ": " + e.stderr }
func (e *gitError) Unwrap() error { return e.err }

// gitSaid returns the first line git printed on standard error for err, or "" when git said nothing.
func gitSaid(err error) string {
	var ge *gitError
	if errors.As(err, &ge) {
		return ge.stderr
	}
	return ""
}

// gitCause names why a git command failed, in git's own words when it gave any.
func gitCause(err error) string {
	if said := gitSaid(err); said != "" {
		return said
	}
	return err.Error()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// dubiousRoot is the repository path from "detected dubious ownership in repository at '<root>'".
// Git wraps that path in single quotes and leaves a quote inside the path unescaped.
func dubiousRoot(line string) (string, bool) {
	const marker = "detected dubious ownership in repository at '"
	_, rest, ok := strings.Cut(line, marker)
	if !ok || !strings.HasSuffix(rest, "'") {
		return "", false
	}
	root := strings.TrimSuffix(rest, "'")
	if root == "" {
		return "", false
	}
	return root, true
}

// shellQuote quotes s so a POSIX shell passes it as one literal argument.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parsePatch reads a zero-context unified diff into the post-image lines it adds or edits.
// Deletions, mode changes and pure renames carry no added lines and so touch nothing.
func parsePatch(patch string) touchedSet {
	set := touchedSet{}
	var file string // "" while in a header or a file that does not count
	inHunk := false
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			file = ""
			inHunk = false
		case strings.HasPrefix(line, "+++ ") && !inHunk:
			file = postImagePath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "@@ ") && file != "":
			inHunk = true
			if sp, ok := parseHunk(line); ok {
				set[file] = append(set[file], sp)
			}
		}
	}
	return set
}

// renamedFrom reads which source each destination of a patch was paired with.
func renamedFrom(patch string) map[string]string {
	out := map[string]string{}
	var from string
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			from = ""
		case strings.HasPrefix(line, "rename from "):
			from = unquotePath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			out[unquotePath(strings.TrimPrefix(line, "rename to "))] = from
		}
	}
	return out
}

// unquotePath decodes a path that git quoted, if it did.
func unquotePath(s string) string {
	if strings.HasPrefix(s, `"`) {
		if unquoted, err := strconv.Unquote(s); err == nil {
			return unquoted
		}
	}
	return s
}

// postImagePath decodes the "+++" path of a diff, or "" for /dev/null.
func postImagePath(s string) string {
	if strings.HasPrefix(s, `"`) {
		unquoted, err := strconv.Unquote(s)
		if err != nil {
			return ""
		}
		s = unquoted
	} else {
		s = strings.TrimSuffix(s, "\t") // git marks a name with spaces by a trailing tab
	}
	if s == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(s, "b/")
}

// parseHunk reads the post-image range of "@@ -a,b +c,d @@". A hunk that adds no lines reports false.
func parseHunk(header string) (span, bool) {
	fields := strings.Fields(header)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "+") {
		return span{}, false
	}
	start, count, hasCount := strings.Cut(strings.TrimPrefix(fields[2], "+"), ",")
	from, err := strconv.Atoi(start)
	if err != nil {
		return span{}, false
	}
	n := 1
	if hasCount {
		if n, err = strconv.Atoi(count); err != nil {
			return span{}, false
		}
	}
	// A hunk that adds no lines, or one git could not have written, touches nothing.
	if n <= 0 || from < 1 || from > math.MaxInt-n {
		return span{}, false
	}
	return span{from, from + n - 1}, true
}
