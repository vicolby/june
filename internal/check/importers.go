package check

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/vicolby/june/internal/rules"
)

// blobsPerRead bounds how many blobs one git process reads and one batch holds in memory.
const blobsPerRead = 2000

// judgeImports evaluates the imports rules over the changed files, and over the importers a path change retargeted. It
// merges their matches into scanned, with the opt-outs and coverage of the importers that no scan read. root holds the changed files.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func judgeImports(ctx context.Context, env Env, rs *rules.RuleSet, proj project, skip *excluder, tree repoTree, sc scope, files []string, root string, post *postImage, scanned *rules.Scanned) (rules.ImportsScan, error) {
	change, err := pathChange(ctx, env, proj, skip, tree, sc, files, post)
	if err != nil {
		return rules.ImportsScan{}, err
	}
	if dir := post.Dir(); dir != "" {
		root = dir // a staged or ref run read its importers there too
	}
	imported, err := rs.Imports(ctx, rules.ImportsRequest{Root: root, At: proj.prefix, Files: files, Tree: tree.files, Roots: proj.importRoots(), Paths: change})
	if err != nil {
		return rules.ImportsScan{}, importsFailure(err, "reading imports")
	}
	scanned.Matches = mergeMatches(scanned.Matches, imported.Matches)
	for _, s := range imported.Skipped {
		if !slices.Contains(files, s.File) {
			scanned.Skipped = append(scanned.Skipped, s)
		}
	}
	beyond := slices.DeleteFunc(slices.Clone(imported.Expanded), func(f string) bool { return slices.Contains(files, f) })
	if len(beyond) > 0 {
		more, err := rs.Scan(ctx, root, proj.prefix, beyond)
		if err != nil {
			return rules.ImportsScan{}, importsFailure(err, "reading importers")
		}
		scanned.OptOuts = append(scanned.OptOuts, more.OptOuts...)
		scanned.ParseErrors = append(scanned.ParseErrors, more.ParseErrors...)
		scanned.Skipped = append(scanned.Skipped, more.Skipped...)
	}
	return imported, nil
}

// importsFailure is the refusal for an imports run that failed while doing what.
func importsFailure(err error, what string) error {
	var unreadable *rules.ReadError
	if errors.As(err, &unreadable) {
		return refusef("changed file %s cannot be read. Fix: check its permissions", unreadable.File)
	}
	return refusef("ast-grep failed while %s (%v). Fix: run ast-grep scan on the changed files to see why", what, err)
}

// touchesPython reports whether the change added, renamed or deleted a .py path, the only change that can retarget an import
// whose own line nobody touched. A rename is a deleted path and an added one.
func (c pathChanges) touchesPython() bool {
	isPython := func(p string) bool { return path.Ext(p) == ".py" }
	return slices.ContainsFunc(c.added, isPython) || slices.ContainsFunc(c.deleted, isPython)
}

// pathChange is what the imports rules need to find the edges a path change created: the files before it, and the
// importers it did not touch. The caller owns the staged post-image the importers were written to and closes it.
// Importers are relative to the working directory, below it and not excluded. A refusal is a complete
// "<cause>. Fix: <instruction>" sentence.
func pathChange(ctx context.Context, env Env, proj project, skip *excluder, tree repoTree, sc scope, touched []string, post *postImage) (*rules.PathChange, error) {
	if !tree.paths.touchesPython() {
		return nil, nil
	}
	before := map[string]bool{}
	for _, p := range tree.files {
		before[p] = true
	}
	for _, p := range tree.paths.added {
		delete(before, p)
	}
	for _, p := range tree.paths.deleted {
		before[p] = true
	}
	changed := map[string]bool{}
	for _, f := range touched {
		changed[f] = true
	}
	var others []string
	for _, p := range tree.files {
		rel, ok := strings.CutPrefix(p, proj.prefix)
		rel = strings.TrimSuffix(rel, "/")
		if ok && path.Ext(rel) == ".py" && !changed[rel] && !skip.excluded(rel) {
			others = append(others, rel)
		}
	}
	var err error
	var skipped []rules.Skipped
	if sc.image != nil {
		others, skipped, err = stageImporters(ctx, env, *sc.image, proj.prefix, others, post)
	}
	if err != nil {
		return nil, err
	}
	return &rules.PathChange{Before: slices.Sorted(maps.Keys(before)), Others: others, Skipped: skipped}, nil
}

// stageImporters writes the files of a staged or ref run as the change leaves them, from the index or the to-ref and never
// from the worktree, into post, and returns those that were regular files. One process reads each batch of blobs.
func stageImporters(ctx context.Context, env Env, rng gitRange, prefix string, files []string, post *postImage) ([]string, []rules.Skipped, error) {
	listing, err := afterBlobs(ctx, env, rng)
	if err != nil {
		return nil, nil, err
	}
	var staged []string
	var skipped []rules.Skipped
	for start := 0; start < len(files); start += blobsPerRead {
		batch := files[start:min(start+blobsPerRead, len(files))]
		var shas []string
		for _, f := range batch {
			if blob, ok := listing[prefix+f]; ok && strings.HasPrefix(blob.mode, "100") {
				shas = append(shas, blob.sha)
			}
		}
		contents, err := readBlobs(ctx, env, shas)
		if err != nil {
			return nil, nil, refusef("git could not read the files that import (%v). Fix: run git status to see why", err)
		}
		for _, f := range batch {
			blob, ok := listing[prefix+f]
			content, read := contents[blob.sha]
			if !ok || !strings.HasPrefix(blob.mode, "100") || !read {
				reason := "its Git blob cannot be read"
				if !ok {
					reason = "it is absent from the selected Git snapshot"
				} else if !strings.HasPrefix(blob.mode, "100") {
					reason = "it is not a regular file in the selected Git snapshot"
				}
				skipped = append(skipped, rules.Skipped{File: f, Reason: reason, Fix: "restore a readable regular file in the index or selected ref"})
				continue
			}
			if err := post.write(f, content); err != nil {
				return nil, nil, refusef("a temporary copy of %q cannot be created. Fix: check temporary directory permissions and run june again", f)
			}
			staged = append(staged, f)
		}
	}
	return staged, skipped, nil
}

// afterBlobs lists the files of the tree a staged or ref run judges with their mode and blob: the index, or the to-ref.
func afterBlobs(ctx context.Context, env Env, rng gitRange) (map[string]postBlob, error) {
	args := []string{"ls-files", "--stage", "-z", "--full-name", "--", ":/"}
	if rng.toRef != "" {
		args = []string{"ls-tree", "-r", "-z", "--full-tree", rng.toRef}
	}
	listing, err := git(ctx, env, "", args...)
	if err != nil {
		return nil, pathsFailure("git "+args[0], err)
	}
	out := map[string]postBlob{}
	for _, record := range splitNUL(listing) {
		meta, name, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			continue
		}
		if rng.toRef != "" { // mode type sha
			out[name] = postBlob{mode: fields[0], sha: fields[2]}
		} else if fields[2] == "0" { // mode sha stage; a conflicted path has no stage 0
			out[name] = postBlob{mode: fields[0], sha: fields[1]}
		}
	}
	return out, nil
}
