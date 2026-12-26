package check

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/vicolby/june/internal/diag"
	"github.com/vicolby/june/internal/rules"
)

// pathChanges are the paths a change added or deleted, relative to the repository root. A supplied list names them with
// "path:added" and "path:deleted"; git reports them itself.
type pathChanges struct{ added, deleted []string }

// structureVerdict is what the structure rules found in one change.
type structureVerdict struct {
	diags           []diag.Diagnostic
	errs, warns     int
	legacy, checked int
}

// judgeStructure evaluates the structure rules over the files that exist after the change and the paths it added or deleted.
// Only changes below the working directory and outside the excluded paths count, as for every other rule.
// The returned message is a complete "<cause>. Fix: <instruction>" refusal.
func judgeStructure(ctx context.Context, env Env, proj project, req Request, sc scope, skip *excluder, rs *rules.RuleSet) (structureVerdict, *string, error) {
	var v structureVerdict
	files, paths := sc.files, sc.paths
	var unlisted []string
	var bad *string
	var err error
	if files == nil {
		files, unlisted, bad, err = worktreeFiles(ctx, env, proj, skip, &paths)
	}
	if bad != nil || err != nil {
		return v, bad, err
	}
	// A path is in scope when it is below the working directory and no exclude or narrowing keeps it out.
	inScope := func(p string) bool {
		rel, ok := strings.CutPrefix(p, proj.prefix)
		return ok && !skip.excluded(rel)
	}
	found, checked := rs.Structure(files, unlisted, paths.added, paths.deleted, inScope)
	v.checked = checked
	for _, f := range found {
		d := diag.Diagnostic{
			File: skip.fromRoot(f.Path), Path: f.Path, Line: 1, Col: 1, Code: f.Rule, Sev: diag.Warning, Kind: diag.Finding,
			Msg: f.Msg, Authored: f.Authored, Note: f.Note, URL: f.URL,
		}
		if f.Legacy && (f.Unknown || !req.Legacy || !inScope(f.Path)) {
			continue
		}
		if f.Unknown {
			msg := "structure rule " + f.Rule + " " + f.Msg + ", because an excluded directory there cannot be read. Fix: make that directory readable so june can list it"
			return structureVerdict{}, &msg, nil
		}
		if f.Legacy {
			d.Kind, d.Note, d.URL = diag.Legacy, "", ""
			v.legacy++
		} else if f.Severity == "error" {
			d.Sev = diag.Error
			v.errs++
		} else {
			v.warns++
		}
		v.diags = append(v.diags, d)
	}
	return v, nil, nil
}

// gitStructure reads the files that exist after the change a git run judged, and the paths it added and deleted.
// The files are the merge base's tree with those paths applied, so they agree with the change by construction:
// a local run sees the worktree and untracked files, a staged run the index, a ref run the to-ref.
func gitStructure(ctx context.Context, env Env, r gitRange) (files []string, paths pathChanges, bad *string, err error) {
	refuse := func(cause string, err error) ([]string, pathChanges, *string, error) {
		if ctx.Err() != nil {
			return nil, pathChanges{}, nil, ctx.Err()
		}
		msg := "git could not list the paths of the change (" + gitCause(err) + "). Fix: run " + cause + " to see why"
		return nil, pathChanges{}, &msg, nil
	}
	listing, err := git(ctx, env, "", "ls-tree", "-r", "--full-tree", "-z", r.mergeBase)
	if err != nil {
		return refuse("git ls-tree "+r.mergeBase, err)
	}
	inBase := map[string]bool{}
	for _, record := range splitNUL(listing) {
		if meta, p, ok := strings.Cut(record, "\t"); ok {
			inBase[gitEntry(strings.Fields(meta)[0], p)] = true
		}
	}
	before := maps.Clone(inBase)
	// --ignore-submodules=dirty overrides diff.ignoreSubmodules and submodule.<name>.ignore, so an added, deleted
	// or retyped gitlink stays visible, yet skips the per-submodule dirt scan, whose M records are filtered out anyway.
	args := []string{"diff"}
	if r.staged {
		args = append(args, "--cached")
	}
	args = append(args, "--raw", "--diff-filter=ADT", "-z", "--no-renames", "--ignore-submodules=dirty", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv", r.mergeBase)
	if r.toRef != "" {
		args = append(args, r.toRef)
	}
	diff, err := git(ctx, env, "", append(args, "--")...)
	if err != nil {
		return refuse("git diff "+r.mergeBase, err)
	}
	var gone, came []string
	for records := splitNUL(diff); len(records) >= 2; records = records[2:] {
		meta, p := strings.Fields(strings.TrimPrefix(records[0], ":")), records[1]
		if len(meta) < 5 {
			continue
		}
		if meta[4] != "A" {
			gone = append(gone, gitEntry(meta[0], p))
		}
		if meta[4] != "D" {
			came = append(came, gitEntry(meta[1], p))
		}
	}
	proven := came
	if !r.staged && r.toRef == "" {
		untracked, err := git(ctx, env, "", "ls-files", "--others", "--exclude-standard", "-z", "--full-name", "--", ":/")
		if err != nil {
			return refuse("git ls-files --others", err)
		}
		proven = splitNUL(untracked)
		came = append(came, proven...)
	}
	// A path that left the index but stayed in the worktree is both deleted and untracked: it did not change.
	here := map[string]bool{}
	for _, p := range came {
		here[p] = true
	}
	for _, p := range gone {
		if !here[p] {
			delete(inBase, p)
		}
	}
	for _, p := range came {
		inBase[p] = true
	}
	files, _ = reconcileEntries(sortedKeys(inBase), proven)
	after := map[string]bool{}
	for _, p := range files {
		after[p] = true
		if !before[p] {
			paths.added = append(paths.added, p)
		}
	}
	for _, p := range sortedKeys(before) {
		if !after[p] {
			paths.deleted = append(paths.deleted, p)
		}
	}
	return files, paths, nil, nil
}

// worktreeFiles lists the files of the project as they are now: tracked and untracked ones that git does not ignore
// inside a repository, every file outside one. Outside one, unlisted are the excluded directories that cannot be read.
func worktreeFiles(ctx context.Context, env Env, proj project, skip *excluder, paths *pathChanges) (files, unlisted []string, bad *string, err error) {
	refuse := func(msg string) ([]string, []string, *string, error) { return nil, nil, &msg, nil }
	if !proj.git {
		root, err := filepath.EvalSymlinks(proj.dir)
		if err != nil {
			return refuse("the project tree cannot be listed (" + err.Error() + "). Fix: check its permissions")
		}
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return relErr
			}
			rel = filepath.ToSlash(rel)
			if err != nil {
				if skip.matched(rel) {
					if d != nil && d.IsDir() && rel != "." {
						unlisted = append(unlisted, rel)
					}
					return nil
				}
				return err
			}
			if !d.IsDir() {
				files = append(files, rel)
			}
			return nil
		})
		if err != nil {
			return refuse("the project tree cannot be listed (" + err.Error() + "). Fix: check its permissions")
		}
		return files, unlisted, nil, nil
	}
	fail := func(err error) ([]string, []string, *string, error) {
		if ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		return refuse("git could not list the files of the tree (" + gitCause(err) + "). Fix: run git ls-files to see why")
	}
	listed, err := git(ctx, env, "", "ls-files", "-t", "-s", "-z", "--cached", "--others", "--exclude-standard", "--full-name", "--", ":/")
	if err != nil {
		return fail(err)
	}
	gone := map[string]bool{}
	for _, p := range paths.deleted {
		gone[p] = true
	}
	for _, p := range paths.added {
		delete(gone, p)
	}
	var proven []string
	for _, record := range splitNUL(listed) {
		p := record[2:]
		if meta, name, ok := strings.Cut(p, "\t"); ok && record[0] != '?' {
			p = gitEntry(strings.Fields(meta)[0], name)
		}
		info, excluded, err := lstatWorktree(proj.dir, strings.TrimSuffix(p, "/"), skip)
		if excluded {
			if !gone[strings.TrimSuffix(p, "/")] {
				files = append(files, p)
				if record[0] == '?' {
					proven = append(proven, p)
				}
			}
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			if record[0] == 'S' {
				files = append(files, p)
			}
			continue
		}
		if errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if info.IsDir() == strings.HasSuffix(p, "/") {
			files = append(files, p)
			proven = append(proven, p)
		}
	}
	files, removed := reconcileEntries(files, proven)
	paths.deleted = compact(append(paths.deleted, removed...))
	return compact(files), nil, nil, nil
}

// gitEntry spells a path git lists with its mode as a structure entry: a gitlink, a nested repository, is a directory.
func gitEntry(mode, p string) string {
	if mode == "160000" {
		return p + "/"
	}
	return p
}

func reconcileEntries(entries, proven []string) (kept, removed []string) {
	leaves, parents := map[string]bool{}, map[string]bool{}
	for _, p := range proven {
		leaves[p] = true
		for q := path.Dir(p); q != "."; q = path.Dir(q) {
			parents[q] = true
		}
	}
	kept = make([]string, 0, len(entries))
	for _, p := range entries {
		conflict := parents[p]
		for q := path.Dir(p); !conflict && q != "."; q = path.Dir(q) {
			conflict = leaves[q]
		}
		if conflict {
			removed = append(removed, p)
		} else {
			kept = append(kept, p)
		}
	}
	return kept, removed
}

func lstatWorktree(root, name string, skip *excluder) (info fs.FileInfo, excluded bool, err error) {
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		if skip.matched(skip.fromRoot(prefix)) {
			return nil, true, nil
		}
		p := filepath.Join(root, filepath.FromSlash(prefix))
		info, err = os.Lstat(p)
		if err != nil {
			return nil, false, err
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, false, &os.PathError{Op: "lstat", Path: p, Err: syscall.ENOTDIR}
		}
	}
	return info, false, nil
}

func compact(files []string) []string {
	sort.Strings(files)
	return slices.Compact(files)
}

func splitNUL(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == 0 })
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
