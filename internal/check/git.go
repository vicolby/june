package check

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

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
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func untrackedPython(ctx context.Context, env Env, skip *excluder, excluded touchedSet) ([]string, int, error) {
	untracked, err := git(ctx, env, "", "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return nil, 0, refusef("git could not list untracked files (%v). Fix: run git status to see why", err)
	}
	var names []string
	var notRegular int
	if untracked == "" {
		return nil, 0, nil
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
			return nil, 0, refusef("untracked file %q cannot be inspected. Fix: check its permissions and run june again", name)
		}
		if info.Mode().IsRegular() {
			names = append(names, name)
		} else if !skip.outside(name) {
			notRegular++
		}
	}
	return names, notRegular, nil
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
func indexFlags(ctx context.Context, env Env, root, prefix string, skip *excluder) (absent map[string]bool, flagged []string, err error) {
	listing, err := git(ctx, env, "", "ls-files", "--stage", "-t", "-v", "-z", "--", ":/")
	if err != nil {
		return nil, nil, refusef("git could not list tracked files (%s). Fix: run git status to see why", gitCause(err))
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
		meta, name, _ := strings.Cut(entry, "\t")
		if tag == 'S' || tag == 's' {
			_, excluded, err := lstatWorktree(root, path.Join(prefix, name), skip)
			if excluded {
				continue
			}
			if os.IsNotExist(err) {
				absent[path.Join(prefix, name)] = true // skip-worktree: a diff never looks at the worktree for it
				continue
			}
			if err != nil && !errors.Is(err, syscall.ENOTDIR) {
				return nil, nil, refusef("sparse file %q cannot be inspected. Fix: check its permissions and run june again", name)
			}
		}
		flagged = append(flagged, meta+"\t"+path.Join(prefix, name))
	}
	return absent, flagged, nil
}

// mergeBaseDiffFailure is the refusal for a diff against the merge base with base that git could not run.
func mergeBaseDiffFailure(base string, err error) error {
	return refusef("git could not diff against the merge base with %q (%v). Fix: run git diff %s to see why", base, err, base)
}

// overlayIndex returns env pointing at a private copy of the caller's index, which keeps its stat cache,
// changed so that a diff of the worktree against a tree sees the worktree as it is:
//   - each untracked Python file is a tracked, empty one, so the diff reports its whole content as added,
//     and can pair it with a deleted file as a rename;
//   - each flagged entry is replaced by a plain one with no stat data, so git reads the file instead of trusting a flag.
//
// Only those files are read, so the cost follows them and not the size of the repository.
// dir holds the copy and is the caller's to remove.
func overlayIndex(ctx context.Context, env Env, dir, prefix string, fresh, flagged []string) (Env, error) {
	const prepare = "a temporary git index cannot be prepared. Fix: run git status and check temporary directory permissions"
	located, err := git(ctx, env, "", "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return Env{}, refusef("git could not locate its index (%s). Fix: run git status to see why", gitCause(err))
	}
	real := strings.TrimSuffix(located, "\n")
	copyTo := filepath.Join(dir, "index")
	if data, err := os.ReadFile(real); err == nil {
		info, err := os.Stat(real)
		if err != nil {
			return Env{}, refusef(prepare)
		}
		if err := os.WriteFile(copyTo, data, 0o600); err != nil {
			return Env{}, refusef(prepare)
		}
		// Git uses the index timestamp to recognize entries whose cached stat data
		// may hide a same-size edit. Keep it until update-index can check those entries.
		if err := os.Chtimes(copyTo, info.ModTime(), info.ModTime()); err != nil {
			return Env{}, refusef(prepare)
		}
	} else if !os.IsNotExist(err) {
		return Env{}, refusef(prepare)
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
			return Env{}, refusef("git could not prepare untracked files (%s). Fix: run git status to see why", gitCause(err))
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
		return Env{}, refusef("a temporary git index cannot be prepared (%s). Fix: run git status and check temporary directory permissions", gitCause(err))
	}
	return env, nil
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

// requireWorkTree refuses a directory that is not inside a git work tree, or that git cannot inspect.
func requireWorkTree(ctx context.Context, env Env) error {
	if _, err := git(ctx, env, "", "rev-parse", "--is-inside-work-tree"); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return refusef("git was not found, so the touched lines cannot be found. Fix: install git and put it on PATH, or pass --changed-lines FILE")
		}
		said := gitSaid(err)
		if root, ok := dubiousRoot(said); ok {
			return refusef("git refuses to use this repository (%s). Fix: git config --global --add safe.directory %s", said, shellQuote(root))
		}
		if !strings.Contains(said, "dubious ownership") && (said == "" || strings.Contains(said, "not a git repository")) {
			return refusef("the touched lines cannot be found because %s is not inside a git work tree. Fix: run june inside the repository, or pass --changed-lines FILE", filepath.Base(env.Dir))
		}
		return refusef("git could not inspect the repository (%s). Fix: run git rev-parse --is-inside-work-tree to see why", said)
	}
	return nil
}

// inferBase picks the base of a bare run: the upstream branch of HEAD, else the default branch of origin.
// It returns "" when neither exists. Both are local reads; nothing is fetched.
func inferBase(ctx context.Context, env Env) (base string, source baseSource) {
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
	return "", sourceNone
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

// headIsBase reports whether HEAD and base name the same commit. A ref git cannot resolve is not the same commit.
// Only cancellation is an error.
func headIsBase(ctx context.Context, env Env, base string) (bool, error) {
	head, herr := git(ctx, env, "", "rev-parse", "HEAD^{commit}")
	target, terr := git(ctx, env, "", "rev-parse", base+"^{commit}")
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return herr == nil && terr == nil && strings.TrimSpace(head) == strings.TrimSpace(target), nil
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
