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
	structurepkg "github.com/vicolby/june/internal/structure"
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

// repoTree is the files that exist after the change and the paths it added and deleted, which structure and imports rules judge.
// unlisted are directories whose entries cannot be listed.
type repoTree struct {
	files, unlisted []string
	paths           pathChanges
}

// readTree reads the tree a git run already listed, or lists the worktree of a run that has no git scope.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func readTree(ctx context.Context, env Env, proj project, skip *excluder, sc scope) (repoTree, error) {
	t := repoTree{files: sc.files, paths: sc.paths}
	if t.files != nil {
		return t, nil
	}
	var err error
	t.files, t.unlisted, err = worktreeFiles(ctx, env, proj, skip, &t.paths)
	return t, err
}

// judgeStructure evaluates the structure rules over the files that exist after the change and the paths it added or deleted.
// Only changes below the working directory and outside the excluded paths count, as for every other rule.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func judgeStructure(proj project, legacy bool, tree repoTree, skip *excluder, rs *rules.RuleSet) (structureVerdict, error) {
	var v structureVerdict
	// A path is in scope when it is below the working directory and no exclude or narrowing keeps it out.
	inScope := func(p string) bool {
		rel, ok := strings.CutPrefix(p, proj.prefix)
		return ok && !skip.excluded(rel)
	}
	found, checked := rs.Structure(structurepkg.NewTree(tree.files, tree.unlisted), structurepkg.Changes{Added: tree.paths.added, Deleted: tree.paths.deleted, InScope: inScope})
	v.checked = checked
	for _, f := range found {
		d := diag.Diagnostic{
			File: skip.fromRoot(f.Path), Path: f.Path, Line: 1, Col: 1, Code: f.Rule, Sev: diag.Warning, Kind: diag.Finding,
			Msg: f.Msg, Authored: f.Authored, Note: f.Note, URL: f.URL,
		}
		if f.Legacy && (f.Unknown || !legacy || !inScope(f.Path)) {
			continue
		}
		if f.Unknown {
			return structureVerdict{}, refusef("structure rule %s %s, because an excluded directory there cannot be read. Fix: make that directory readable so june can list it", f.Rule, f.Msg)
		}
		if f.Legacy {
			d.Kind, d.Note, d.URL = diag.Legacy, "", ""
			v.legacy++
		} else if f.Fails {
			d.Sev = diag.Error
			v.errs++
		} else {
			v.warns++
		}
		v.diags = append(v.diags, d)
	}
	return v, nil
}

// pathsFailure is the refusal for a git command that could not list the paths of the change.
func pathsFailure(command string, err error) error {
	return refusef("git could not list the paths of the change (%s). Fix: run %s to see why", gitCause(err), command)
}

// gitStructure reads the files that exist after the change a git run judged, and the paths it added and deleted.
// The files are the merge base's tree with those paths applied, so they agree with the change by construction:
// a local run sees the worktree and untracked files, a staged run the index, a ref run the to-ref.
func gitStructure(ctx context.Context, env Env, r gitRange) (files []string, paths pathChanges, err error) {
	listing, err := git(ctx, env, "", "ls-tree", "-r", "--full-tree", "-z", r.mergeBase)
	if err != nil {
		return nil, pathChanges{}, pathsFailure("git ls-tree "+r.mergeBase, err)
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
		return nil, pathChanges{}, pathsFailure("git diff "+r.mergeBase, err)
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
			return nil, pathChanges{}, pathsFailure("git ls-files --others", err)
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
	files, _ = reconcileEntries(slices.Sorted(maps.Keys(inBase)), proven)
	after := map[string]bool{}
	for _, p := range files {
		after[p] = true
		if !before[p] {
			paths.added = append(paths.added, p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(before)) {
		if !after[p] {
			paths.deleted = append(paths.deleted, p)
		}
	}
	return files, paths, nil
}

// worktreeFiles lists the files of the project as they are now: tracked and untracked ones that git does not ignore
// inside a repository, every file outside one. Outside one, unlisted are the excluded directories that cannot be read.
func worktreeFiles(ctx context.Context, env Env, proj project, skip *excluder, paths *pathChanges) (files, unlisted []string, err error) {
	if !proj.git {
		root, err := filepath.EvalSymlinks(proj.dir)
		if err != nil {
			return nil, nil, refusef("the project tree cannot be listed (%v). Fix: check its permissions", err)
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
			return nil, nil, refusef("the project tree cannot be listed (%v). Fix: check its permissions", err)
		}
		return files, unlisted, nil
	}
	listed, err := git(ctx, env, "", "ls-files", "-t", "-s", "-z", "--cached", "--others", "--exclude-standard", "--full-name", "--", ":/")
	if err != nil {
		return nil, nil, treeFailure(err)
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
			return nil, nil, treeFailure(err)
		}
		if info.IsDir() == strings.HasSuffix(p, "/") {
			files = append(files, p)
			proven = append(proven, p)
		}
	}
	files, removed := reconcileEntries(files, proven)
	paths.deleted = sortUnique(append(paths.deleted, removed...))
	return sortUnique(files), nil, nil
}

// treeFailure is the refusal for a git listing of the files of the tree that failed.
func treeFailure(err error) error {
	return refusef("git could not list the files of the tree (%s). Fix: run git ls-files to see why", gitCause(err))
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

func sortUnique(files []string) []string {
	sort.Strings(files)
	return slices.Compact(files)
}

func splitNUL(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == 0 })
}
