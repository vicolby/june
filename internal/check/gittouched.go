package check

import (
	"context"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// scope names the base a git run judged against and where june got it, and what it left out.
type scope struct {
	base   string
	source baseSource
	// notRegular counts changed .py paths june left out because they are not regular files.
	notRegular int
	notPresent int
	files      []string
	paths      pathChanges
	// image is the range of a staged or ref run, whose files are read from the index or the to-ref and not the worktree.
	image *gitRange
}

// gitRange is the change a git run judged: the base, the merge base, and whether the other side is the index or a commit
// instead of the worktree.
type gitRange struct {
	// base is the ref the run judged against, or the id of the empty tree when a staged run has no HEAD.
	base      string
	mergeBase string
	staged    bool
	toRef     string
}

// local reports that the run judges the worktree, so it also sees untracked files,
// and a tracked file that is absent because of a sparse checkout.
func (r gitRange) local() bool { return !r.staged && r.toRef == "" }

// cached is the diff flag that makes a staged run diff the index, which pre-commit points at the tree the commit will hold.
func (r gitRange) cached() []string {
	if r.staged {
		return []string{"--cached"}
	}
	return nil
}

// tip is the diff argument that ends a ref run at its to-ref, whose blobs the scan reads, so the worktree and the index do not join.
func (r gitRange) tip() []string {
	if !r.staged && r.toRef != "" {
		return []string{r.toRef}
	}
	return nil
}

// gitOptions are the choices of the caller that shape a git run, not the change it judges.
type gitOptions struct {
	// skip keeps files out of the check.
	skip *excluder
	// ignoreSpace reads the patch with git diff -w, so a line that differs from its old self only in whitespace is not touched.
	ignoreSpace bool
	// snapshot reads the structure snapshot of the change.
	snapshot bool
}

// fullDepth is the fix for a GitLab clone too shallow to hold the merge request diff base.
const fullDepth = "clone the full history, with GIT_DEPTH: 0 in the GitLab CI job variables"

// gitTouched finds the lines a change added or edited, against the base resolveBase chose.
// Refs and the staged diff are read from the Env, never from the process.
// A ref run reads the to-ref from the object store. A staged or ref run scans that diff's
// post-image, not the worktree: it is staged in post, which the caller owns and closes whatever the outcome.
// A local run includes the worktree and untracked files.
// choice.source says where the base came from, so a refusal can name the right fix.
// Paths are relative to env.Dir. A refusal is a complete "<cause>. Fix: <instruction>" sentence.
// A git failure that a cancelled context caused is left for the caller to settle as the cancellation.
func gitTouched(ctx context.Context, env Env, proj project, choice baseChoice, opts gitOptions, post *postImage) (touchedSet, scope, error) {
	rng, err := findMergeBase(ctx, env, choice)
	if err != nil {
		return nil, scope{}, err
	}
	view := workView{env: env, excluded: touchedSet{}}
	if rng.local() {
		if view, err = prepareIndex(ctx, env, proj, opts.skip); err != nil {
			return nil, scope{}, err
		}
	}
	defer func() { _ = view.Close() }()

	change, err := diffTouched(ctx, view.env, rng, proj.prefix, opts)
	if err != nil {
		return nil, scope{}, err
	}
	var kept admitted
	if rng.local() {
		kept, err = checkWorktree(env.Dir, proj.prefix, change, view.absent)
	} else {
		kept, err = stagePostImage(ctx, env, rng, proj.prefix, change, post)
	}
	if err != nil {
		return nil, scope{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, scope{}, err
	}
	sc := scope{base: rng.base, source: choice.source, notRegular: view.notRegular + kept.notRegular, notPresent: kept.notPresent}
	if !rng.local() {
		sc.image = &rng
	}
	if opts.snapshot {
		if sc.files, sc.paths, err = gitStructure(ctx, view.env, rng); err != nil {
			return nil, scope{}, err
		}
	}
	set := touchedSet{}
	maps.Copy(set, view.excluded)
	maps.Copy(set, change.excluded)
	maps.Copy(set, kept.set)
	return set, sc, nil
}

// findMergeBase names the range the run judges: the merge base of the chosen base and the end of the change,
// or for a staged run in a repository with no commit, the empty tree.
func findMergeBase(ctx context.Context, env Env, choice baseChoice) (gitRange, error) {
	rng := gitRange{base: choice.ref, staged: choice.staged, toRef: choice.toRef}
	if choice.staged {
		if head, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
			rng.mergeBase = strings.TrimSpace(head)
			return rng, nil
		}
		id, err := git(ctx, env, "", "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return gitRange{}, refusef("git could not name the empty tree (%v). Fix: run git hash-object -t tree --stdin to see why", err)
		}
		rng.mergeBase = strings.TrimSpace(id)
		rng.base = rng.mergeBase
		return rng, nil
	}
	if _, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", choice.ref+"^{commit}"); err != nil {
		return gitRange{}, baseNotACommit(choice)
	}
	end := "HEAD"
	if choice.toRef != "" {
		if _, err := git(ctx, env, "", "rev-parse", "--verify", "--quiet", choice.toRef+"^{commit}"); err != nil {
			return gitRange{}, refusef("pre-commit's to-ref %q is not a commit in this repository. Fix: fetch it, or pass --base REF or --changed-lines FILE", choice.toRef)
		}
		end = choice.toRef
	}
	mb, err := git(ctx, env, "", "merge-base", choice.ref, end)
	if err != nil {
		return gitRange{}, noMergeBase(choice, end)
	}
	rng.mergeBase = strings.TrimSpace(mb)
	return rng, nil
}

// baseNotACommit is the refusal for a base that names no commit, with the fix its source calls for.
func baseNotACommit(choice baseChoice) error {
	switch choice.source {
	case sourcePull:
		return refusef("the base %q is not a commit in this repository. Fix: set fetch-depth: 0 on actions/checkout so the pull request base is fetched, or pass an existing branch, tag or commit to --base", choice.ref)
	case sourceMerge:
		return refusef("the merge group base %s is not a commit in this repository. Fix: set fetch-depth: 0 on actions/checkout so the merge group base is fetched", choice.ref)
	case sourceMR:
		return refusef("the merge request diff base %s is not a commit in this repository. Fix: %s", choice.ref, fullDepth)
	}
	return refusef("the base %q is not a commit in this repository. Fix: fetch it, or pass an existing branch, tag or commit to --base", choice.ref)
}

// noMergeBase is the refusal for a base that shares no history with end.
func noMergeBase(choice baseChoice, end string) error {
	if choice.source == sourceMR {
		return refusef("HEAD and the merge request diff base %s have no merge base, so the touched lines are unknowable. Fix: %s", choice.ref, fullDepth)
	}
	return refusef("%s and %q have no merge base, so the touched lines are unknowable. Fix: fetch full history (git fetch --unshallow) or pass a base that shares history with %s", end, choice.ref, end)
}

// workView is what a local run's diff reads in place of the caller's index and worktree, and what it set aside on the way.
// Close removes the private index, if one was needed.
type workView struct {
	// env is the caller's, or points at a private copy of its index when untracked files, flags or exclusions need an overlay.
	env Env
	// absent holds the repository paths that a sparse checkout left out of the worktree.
	absent map[string]bool
	// excluded holds the Python files the exclusions kept out, which still count in the summary.
	excluded touchedSet
	// notRegular counts untracked .py paths left out because they are not regular files.
	notRegular int
	// dir holds the private index, "" when the caller's is used.
	dir string
}

// Close removes the private index.
func (v workView) Close() error {
	if v.dir == "" {
		return nil
	}
	return os.RemoveAll(v.dir)
}

// prepareIndex builds the view of a local run: the untracked files, flagged entries and exclusions it must see.
// The caller's index is always preserved. When a private overlay is needed, the caller removes it with Close.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func prepareIndex(ctx context.Context, env Env, proj project, skip *excluder) (workView, error) {
	view := workView{env: env, excluded: touchedSet{}}
	fresh, notRegular, err := untrackedPython(ctx, env, skip, view.excluded)
	if err != nil {
		return workView{}, err
	}
	view.notRegular = notRegular
	absent, flagged, err := indexFlags(ctx, env, proj.dir, proj.prefix, skip)
	if err != nil {
		return workView{}, err
	}
	view.absent = absent
	hasGlobs := len(skip.globs)+len(skip.rootGlobs) > 0
	if len(fresh) == 0 && len(flagged) == 0 && !hasGlobs {
		return view, nil
	}
	dir, err := os.MkdirTemp("", "june-git-")
	if err != nil {
		return workView{}, refusef("a temporary git index cannot be created. Fix: check temporary directory permissions and run june again")
	}
	view.dir = dir
	if view.env, err = overlayIndex(ctx, env, dir, proj.prefix, fresh, flagged); err != nil {
		_ = view.Close()
		return workView{}, err
	}
	if hasGlobs {
		if err := maskExcluded(ctx, view.env, skip, view.excluded); err != nil {
			_ = view.Close()
			return workView{}, refusef("excluded files cannot be masked in the temporary git index (%s). Fix: run git status and check temporary directory permissions", gitCause(err))
		}
	}
	return view, nil
}

// origin is where a changed Python file came from: "" unless it was renamed, and whether the rename changed no content.
type origin struct {
	from string
	pure bool
}

// diffed is the change as git diff reports it, below the working directory.
type diffed struct {
	// want holds the changed Python destinations that count, with the source each was renamed from.
	want map[string]origin
	// parsed holds the lines each of them added or edited, from the patch.
	parsed touchedSet
	// excluded holds the destinations the exclusions kept out, which still count in the summary.
	excluded touchedSet
}

// candidates lists the changed Python files that have touched lines, sorted.
func (d diffed) candidates() []string {
	var names []string
	for _, name := range d.parsed.pythonFiles() {
		if _, ok := d.want[name]; ok {
			names = append(names, name)
		}
	}
	return names
}

// diffTouched reads the change between rng's merge base and its end: which Python files it touches, and the lines.
// -M forces rename detection whatever diff.renames says, so a pure rename shows no hunk.
// --no-textconv and --no-ext-diff keep the diff a pure function of the trees.
func diffTouched(ctx context.Context, env Env, rng gitRange, prefix string, opts gitOptions) (diffed, error) {
	nameArgs := append(append([]string{"diff"}, rng.cached()...), "--name-status", "--diff-filter=d", "-z", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", "-M", rng.mergeBase)
	changes, err := git(ctx, env, "", append(append(nameArgs, rng.tip()...), "--")...)
	if err != nil {
		return diffed{}, mergeBaseDiffFailure(rng.base, err)
	}
	d := diffed{parsed: touchedSet{}}
	d.want, d.excluded = parseNameStatus(changes, prefix, opts.skip)
	if len(d.want) == 0 {
		return d, nil
	}
	// Without exclusions or positional narrowing, one Python patch suffices. Filtered runs use the bounded pair batches
	// below so discarded destinations and unrelated deletions never enter a content patch.
	args := append(append([]string{"-c", "core.quotepath=off", "diff"}, rng.cached()...), patchFlags...)
	if opts.ignoreSpace {
		args = append(args, "-w")
	}
	args = append(append(args, rng.mergeBase), rng.tip()...)
	got := map[string]string{}
	if !opts.skip.active() {
		patch, err := git(ctx, env, "", append(args, "--", pythonPathspec)...)
		if err != nil {
			return diffed{}, mergeBaseDiffFailure(rng.base, err)
		}
		d.parsed = parsePatch(patch)
		got = renamedFrom(patch)
	}
	var redo []rename
	for destination, o := range d.want {
		if !opts.skip.active() && got[destination] == o.from {
			continue
		}
		delete(d.parsed, destination)
		if !o.pure { // a pure rename has no hunk to read
			redo = append(redo, rename{o.from, destination})
		}
	}
	sort.Slice(redo, func(i, j int) bool { return redo[i].to < redo[j].to })
	if err := diffPairs(ctx, env, args, redo, d.parsed); err != nil {
		return diffed{}, mergeBaseDiffFailure(rng.base, err)
	}
	return d, nil
}

// parseNameStatus reads a -z --name-status diff into the Python destinations below prefix that count, each with
// the source it was renamed from, and those the exclusions kept out. The names are all the patch needs to be told.
// Each Python destination has one source that the full diff paired it with, or none; a patch limited to Python files
// can pair it otherwise, when its source is not Python or another file competes for it, so those are diffed as pairs.
func parseNameStatus(changes, prefix string, skip *excluder) (want map[string]origin, excluded touchedSet) {
	want = map[string]origin{}
	excluded = touchedSet{}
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
	return want, excluded
}

// diffPairs adds to parsed the lines of each pair of redo, diffed in batches under the argv budget.
// args is the patch command without its pathspecs. An error is a failed git run for the caller to word.
func diffPairs(ctx context.Context, env Env, args []string, redo []rename, parsed touchedSet) error {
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
			return err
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
				return err
			}
			if s, ok := parsePatch(alone)[r.to]; ok {
				parsed[r.to] = s
			}
		}
		start = end
	}
	return nil
}

// admitted is the changed files a run will scan, and the changed .py paths it left out.
type admitted struct {
	// set holds the touched lines of each file to scan, by path relative to the working directory.
	set        touchedSet
	notRegular int
	notPresent int
}

// checkWorktree admits the changed files of a local run that the worktree holds as readable regular files.
// A file a sparse checkout left out is counted, not refused.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func checkWorktree(dir, prefix string, d diffed, absent map[string]bool) (admitted, error) {
	out := admitted{set: touchedSet{}}
	for _, name := range d.candidates() {
		rel := strings.TrimPrefix(name, prefix)
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if os.IsNotExist(err) && absent[name] {
			out.notPresent++
			continue
		}
		if err != nil {
			return admitted{}, refusef("changed file %q cannot be inspected. Fix: check its permissions and run june again", rel)
		}
		if !info.Mode().IsRegular() {
			out.notRegular++
			continue
		}
		if _, err = os.ReadFile(abs); err != nil {
			return admitted{}, refusef("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
		}
		out.set[rel] = d.parsed[name]
	}
	return out, nil
}

// stagePostImage admits the changed files of a staged or ref run that are regular files in the diff's post-image,
// and stages their contents in post, where the scan reads them. One process reads every blob, however many files changed.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func stagePostImage(ctx context.Context, env Env, rng gitRange, prefix string, d diffed, post *postImage) (admitted, error) {
	rawArgs := append(append([]string{"diff"}, rng.cached()...), "--raw", "--abbrev=64", "--diff-filter=d", "-z", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", "-M", rng.mergeBase)
	raw, err := git(ctx, env, "", append(append(rawArgs, rng.tip()...), "--")...)
	if err != nil {
		return admitted{}, mergeBaseDiffFailure(rng.base, err)
	}
	blobsOf := parseRaw(raw)
	names := d.candidates()
	var shas []string
	for _, name := range names {
		if blob, ok := blobsOf[name]; ok && strings.HasPrefix(name, prefix) && strings.HasPrefix(blob.mode, "100") {
			shas = append(shas, blob.sha)
		}
	}
	contents, err := readBlobs(ctx, env, shas)
	if err != nil {
		return admitted{}, refusef("git could not read the changed files (%v). Fix: run git status to see why", err)
	}
	out := admitted{set: touchedSet{}}
	for _, name := range names {
		rel := strings.TrimPrefix(name, prefix)
		blob, ok := blobsOf[name]
		if !ok {
			return admitted{}, refusef("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
		}
		if !strings.HasPrefix(blob.mode, "100") {
			out.notRegular++
			continue
		}
		content, ok := contents[blob.sha]
		if !ok {
			return admitted{}, refusef("changed file %q cannot be read. Fix: check its permissions and run june again", rel)
		}
		if err := post.write(rel, content); err != nil {
			return admitted{}, refusef("a temporary copy of %q cannot be created. Fix: check temporary directory permissions and run june again", rel)
		}
		out.set[rel] = d.parsed[name]
	}
	return out, nil
}

// postImage is the temporary tree of the post-image of a staged or ref run, which the scan reads in place of the worktree.
// The directory is made when the first file is written, so a run that stages nothing makes none.
// One owner creates the value and closes it, whatever the run's outcome; nothing else removes the directory.
type postImage struct{ dir string }

// Dir is the root of the tree, or "" when no file was staged and the scan reads the worktree.
func (p *postImage) Dir() string { return p.dir }

// write stores content where a later scan reads it, under the path relative to the working directory.
func (p *postImage) write(rel string, content []byte) error {
	if p.dir == "" {
		dir, err := os.MkdirTemp("", "june-post-")
		if err != nil {
			return err
		}
		p.dir = dir
	}
	file := filepath.Join(p.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, content, 0o644)
}

// Close removes the tree. It is safe to call when nothing was staged, and more than once.
func (p *postImage) Close() error {
	dir := p.dir
	p.dir = ""
	if dir == "" {
		return nil
	}
	return os.RemoveAll(dir)
}
