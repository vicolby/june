// Package check decides one change: which lines are touched, which findings land on them, and the exit code.
package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vicolby/june/internal/diag"
	"github.com/vicolby/june/internal/rules"
)

const defaultRules = ".june/rules"

// june's own diagnostic codes. They sit in the namespace the rules package keeps from rule ids, so a user's rule can never share one.
const (
	codeEncoding = "june/encoding" // a file was not scanned because it is not readable as text
	codeParse    = "june/parse"    // a touched line sits in a syntax error, so rules saw less than it seems
	codeOptOut   = "june/opt-out"  // an opt-out comment is malformed and suppresses nothing
	codeImports  = "june/imports"  // import statements resolved to nothing because a root is missing or wrong
)

// Env is a snapshot of the caller's environment. The rest of the process environment is still read:
// git and ast-grep are located through the process PATH, ast-grep inherits the process environment, and scratch directories go under TMPDIR.
type Env struct {
	Dir  string
	Vars map[string]string
}

// Request describes one change to judge.
type Request struct {
	// Base is a git ref; the touched lines are those changed since its merge base with HEAD,
	// worktree changes and untracked files included. It is exclusive with Changed: Change refuses the pair.
	Base string
	// Changed is the supplied touched-line list, one "path:7" or "path:7-12" per line.
	Changed io.Reader
	// Rules lists the rules directories, merged into one set; empty means the rules of .june/config.yml, else .june/rules.
	// Default directories resolve from the repository root, or the working directory outside git.
	// A directory named twice counts once, and a rule id defined in two files is a rule fault.
	Rules []string
	// Format is the output format, one of diag's; empty is inferred: GitHub under GitHub Actions, GitLab under GitLab CI, else text.
	Format diag.Format
	// Exclude lists path globs, relative to the working directory, that keep files out of the check.
	// They add to the exclude list of .june/config.yml.
	Exclude []string
	// Paths narrows the check to these files and directories, relative to the working directory; empty means everything.
	// An absolute path, a path that does not exist, or a path outside the working directory is a refusal.
	Paths []string
	// Legacy also lists rule matches on untouched lines of the checked files, as information only.
	// They never change Exit; off by default.
	Legacy bool
	// IgnoreSpace treats a line whose only change is whitespace (git diff -w semantics) as untouched.
	// It applies to a git-derived change and is off by default: a touched line that violates a rule always fails.
	// It is meaningless with Changed, whose lines the caller already chose, so Change refuses the pair.
	IgnoreSpace bool
}

// validate refuses the field pairs that contradict each other, before any work is done.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func (r Request) validate() error {
	switch {
	case r.Changed != nil && r.Base != "":
		return refusef("--base has no effect on --changed-lines, which already names the touched lines. Fix: drop --base, or drop --changed-lines to let june read git")
	case r.Changed != nil && r.IgnoreSpace:
		return refusef("--ignore-whitespace has no effect on --changed-lines, which already names the touched lines. Fix: drop --ignore-whitespace, or drop --changed-lines to let june read git")
	}
	return nil
}

// Result is the verdict and its rendering.
type Result struct {
	Exit  int
	Out   []byte
	Files []diag.File
	Diags []diag.Diagnostic
}

// Change judges one change and renders its verdict in Out.
// Exit codes follow the contract in COMPATIBILITY.md.
// An empty Env.Dir or cancellation returns an error.
func Change(ctx context.Context, env Env, req Request) (Result, error) {
	if env.Dir == "" {
		return Result{}, errors.New("check: Env.Dir is empty")
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ci := parseCI(env)
	out := output{format: formatFor(ci, req.Format), stepSummary: env.Vars["GITHUB_STEP_SUMMARY"]}
	if err := req.validate(); err != nil {
		return out.settle(ctx, err)
	}
	proj, err := findProject(ctx, env)
	if err != nil {
		return out.settle(ctx, err)
	}
	out.root = proj.prefix
	skip, err := excludes(env, proj, req.Exclude, req.Paths)
	if err != nil {
		return out.settle(ctx, err)
	}
	rs, err := load(ctx, env, proj, req.Rules, "")
	if err != nil {
		return out.settle(ctx, err)
	}

	// A staged or ref run scans the post-image of its diff, which post holds until Change returns.
	post := &postImage{}
	defer func() { _ = post.Close() }()
	touched, sc, err := findTouched(ctx, env, ci, req.Base, req.Changed, proj, gitOptions{skip: skip, ignoreSpace: req.IgnoreSpace, snapshot: rs.HasStructure() || rs.HasImports()}, post)
	if err != nil {
		return out.settle(ctx, err)
	}

	root := env.Dir
	if dir := post.Dir(); dir != "" {
		root = dir
	}
	changedPython := touched.pythonFiles()
	files, excluded := skip.filter(changedPython)
	scanned, err := rs.Scan(ctx, root, proj.prefix, files)
	if err != nil {
		var unreadable *rules.ReadError
		if errors.As(err, &unreadable) {
			err = refusef("changed file %s cannot be read. Fix: check its permissions", unreadable.File)
		} else {
			err = refusef("ast-grep failed while scanning (%v). Fix: run ast-grep scan on the changed files to see why", err)
		}
		return out.settle(ctx, err)
	}

	var tree repoTree
	if rs.HasStructure() || rs.HasImports() {
		if tree, err = readTree(ctx, env, proj, skip, sc); err != nil {
			return out.settle(ctx, err)
		}
	}
	var structure structureVerdict
	if rs.HasStructure() {
		if structure, err = judgeStructure(proj, req.Legacy, tree, skip, rs); err != nil {
			return out.settle(ctx, err)
		}
	}
	var imported rules.ImportsScan
	if rs.HasImports() {
		imported, err = rs.Imports(ctx, rules.ImportsRequest{Root: root, At: proj.prefix, Files: files, Tree: tree.files, Roots: proj.importRoots()})
		if err != nil {
			var unreadable *rules.ReadError
			if errors.As(err, &unreadable) {
				err = refusef("changed file %s cannot be read. Fix: check its permissions", unreadable.File)
			} else {
				err = refusef("ast-grep failed while reading imports (%v). Fix: run ast-grep scan on the changed files to see why", err)
			}
			return out.settle(ctx, err)
		}
		scanned.Matches = mergeMatches(scanned.Matches, imported.Matches)
	}

	v := adjudicate(judgment{
		scanned: scanned, touched: touched, files: files, structure: structure, imports: imported, scope: sc,
		excluded: excluded, legacy: req.Legacy, pullRequest: ci.pullRequest(),
	})
	if v.emptyPullRequest {
		if base := pullBase(ci, sc); base != "" {
			same, err := headIsBase(ctx, env, base)
			if err != nil {
				return Result{}, err
			}
			if same {
				return out.refuse(fmt.Sprintf("HEAD is the base %q of this pull request, so nothing was judged. Fix: check out the change under review (with pull_request_target, set ref on actions/checkout to the pull request head), or run june on pull_request", base)), nil
			}
		}
	}
	return out.verdict(v.exit, v.diags, summaryFor(v.counts)), nil
}

// pullBase is the base a pull request that judged no line is checked against, "" when none is known.
func pullBase(ci ciContext, sc scope) string {
	if sc.base == "" || sc.source == sourceRefs || sc.source == sourceStaged {
		// Supplied lines and pre-commit scopes do not identify the PR base.
		return ci.pullBase
	}
	return sc.base
}

// VerifyRequest describes one verification of rule examples.
type VerifyRequest struct {
	// Rules lists the rules directories, with the same defaults as Request.Rules.
	Rules []string
	// Rule is the id of the one rule to verify, empty for all of them.
	Rule string
	// Format is the output format, as for Request. Verify has no findings, so GitLab renders as text.
	Format diag.Format
}

// Verify verifies every example of every rule in v.Rules, using Request.Rules defaults when none are given, or of the
// one rule v.Rule. Exit 0 means every example behaved. Any rule fault is Exit 2. A failing example is a failure that names the
// examples file and the rule, so a machine-readable format tells a rule author what to fix. A rule id that no rule has is a fault.
func Verify(ctx context.Context, env Env, v VerifyRequest) (Result, error) {
	if env.Dir == "" {
		return Result{}, errors.New("check: Env.Dir is empty")
	}
	out := output{format: formatFor(parseCI(env), v.Format)}
	if out.format == diag.GitLab {
		out.format = diag.Text // verify has no findings, and an empty report would stand for a clean check
	}
	proj, err := findProject(ctx, env)
	if err != nil {
		return out.settle(ctx, err)
	}
	rs, err := load(ctx, env, proj, v.Rules, v.Rule)
	if err != nil {
		return out.settle(ctx, err)
	}
	return out.verdict(0, nil, fmt.Sprintf("june: verified %s, %s with ast-grep %s", count(rs.Rules(), "rule"), count(rs.Examples(), "example"), rs.Version())), nil
}

// New writes a minimal rule and its examples for id into the one rules directory, which verify accepts as written.
// An existing rule is never overwritten. Exit 2 reports invalid input or a file-creation failure.
func New(ctx context.Context, env Env, dirs []string, id string) (Result, error) {
	if env.Dir == "" {
		return Result{}, errors.New("check: Env.Dir is empty")
	}
	out := output{format: diag.Text}
	proj, err := findProject(ctx, env)
	if err != nil {
		return out.settle(ctx, err)
	}
	if len(dirs) == 0 {
		dirs = proj.rulesDirs(env)
	}
	dirs = distinct(env.Dir, dirs)
	if len(dirs) > 1 {
		return out.refuse("june new writes into one rules directory, and " + strconv.Itoa(len(dirs)) + " were given. Fix: pass --rules once"), nil
	}
	dir := dirs[0]
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	made, fault := rules.Scaffold(resolve(env.Dir, dir), id)
	if fault != nil {
		return out.refuseWith(faultDiagnostics(env.Dir, []string{dir}, []rules.Fault{*fault})...), nil
	}
	var b strings.Builder
	for _, m := range made {
		fmt.Fprintf(&b, "created %s\n", label(env.Dir, dir, m))
	}
	fmt.Fprintf(&b, "next: edit the rule and its examples, then run june verify --rules %s --rule %s\n", shellQuote(dir), id)
	return Result{Out: []byte(b.String())}, nil
}

// ASTGrep describes the ast-grep on PATH for june --version: its version, and a note when june would refuse it.
func ASTGrep(ctx context.Context) string {
	bin, err := exec.LookPath("ast-grep")
	if err != nil {
		return "ast-grep not found on PATH"
	}
	v, err := rules.Version(ctx, bin)
	if err != nil {
		return "ast-grep version unreadable (" + err.Error() + ")"
	}
	if !rules.Supported(v) {
		return fmt.Sprintf("ast-grep %s (unsupported: june needs %s or newer)", v, rules.MinVersion)
	}
	return "ast-grep " + v
}

// load verifies the rules in dirs, or the examples of only the one rule with that id when it is not empty.
// A missing rules directory or a rule fault comes back as a refusal.
func load(ctx context.Context, env Env, proj project, dirs []string, only string) (*rules.RuleSet, error) {
	if len(dirs) == 0 {
		dirs = proj.rulesDirs(env)
		if len(proj.cfg.Rules) == 0 {
			if _, err := os.Stat(resolve(env.Dir, dirs[0])); errors.Is(err, fs.ErrNotExist) {
				return nil, refusef("no rules to run: june ships no rules. Fix: supply rules with --rules DIR, list them under rules in %s, or put them in %s", defaultConfig, defaultRules)
			}
		}
	}
	dirs = distinct(env.Dir, dirs)
	abs := make([]string, len(dirs))
	for i, d := range dirs {
		abs[i] = resolve(env.Dir, d)
	}
	var rs *rules.RuleSet
	var faults []rules.Fault
	if only != "" {
		rs, faults = rules.LoadRule(ctx, only, abs...)
	} else {
		rs, faults = rules.Load(ctx, abs...)
	}
	if len(faults) > 0 {
		return nil, faultRefusal(faultDiagnostics(env.Dir, dirs, faults))
	}
	return rs, nil
}

// distinct drops a directory that an earlier one already names, so the same directory never conflicts with itself.
func distinct(base string, dirs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		if d == "" {
			d = defaultRules
		}
		key := resolve(base, d)
		if real, err := filepath.EvalSymlinks(key); err == nil {
			key = real
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, d)
		}
	}
	return out
}

// formatFor is the requested format, else the native one of the CI that ci says it runs in.
func formatFor(ci ciContext, requested diag.Format) diag.Format {
	if requested != "" {
		return requested
	}
	switch {
	case ci.github:
		return diag.GitHub
	case ci.gitlab:
		return diag.GitLab
	}
	return diag.Text
}

// findTouched picks the touched-line adapter: the supplied list changed, else git against base or an inferred base.
// The scope is zero for a supplied list. The touched set is never "every line": what cannot be known is refused.
func findTouched(ctx context.Context, env Env, ci ciContext, base string, changed io.Reader, proj project, opts gitOptions, post *postImage) (touchedSet, scope, error) {
	if changed == nil {
		choice, err := resolveBase(ctx, env, ci, base, proj.cfg)
		if err != nil {
			return nil, scope{}, err
		}
		return gitTouched(ctx, env, proj, choice, opts, post)
	}
	var touched touchedSet
	var paths pathChanges
	var readErr error
	read := make(chan struct{})
	go func() {
		touched, paths, readErr = readTouched(proj, changed, opts.skip)
		close(read)
	}()
	select {
	case <-ctx.Done():
		return nil, scope{}, ctx.Err()
	case <-read:
	}
	if err := ctx.Err(); err != nil {
		return nil, scope{}, err
	}
	if readErr != nil {
		return nil, scope{}, readErr
	}
	return touched, scope{paths: paths}, nil
}

// refusal is the error for a run that cannot produce a verdict, as opposed to an internal failure.
// msg is a complete "<cause>. Fix: <instruction>" sentence; diags, when set, are the failures that already carry
// the file and rule they concern, and replace msg in the rendering.
type refusal struct {
	msg   string
	diags []diag.Diagnostic
}

func (r *refusal) Error() string { return r.msg }

// refusef is a refusal worded by format and a.
func refusef(format string, a ...any) error {
	return &refusal{msg: fmt.Sprintf(format, a...)}
}

// faultRefusal is the refusal for rule faults, which keep their own file and rule in the report.
func faultRefusal(ds []diag.Diagnostic) error {
	msgs := make([]string, len(ds))
	for i, d := range ds {
		msgs[i] = d.Msg
	}
	return &refusal{msg: strings.Join(msgs, "; "), diags: ds}
}

// output is how one run renders its verdict: the format, and the two places that shape every rendering.
// It is set up once per entry point and never carries the caller's request.
type output struct {
	format diag.Format
	// root is the working directory's path under the repository root, with a trailing slash, "" at the root or outside git.
	// It gives every located diagnostic its repository-root path, which the GitHub, GitLab and SARIF formats read.
	root string
	// stepSummary is the path of the GitHub job summary, "" when there is none.
	stepSummary string
}

// settle is the one place a failed run becomes a result or an error.
// Cancellation wins, since it explains any failure it caused: it comes back as the context's error.
// Otherwise a refusal is rendered as the verdict of exit 2, and anything else is an internal error.
func (o output) settle(ctx context.Context, err error) (Result, error) {
	if cerr := ctx.Err(); cerr != nil {
		return Result{}, cerr
	}
	var r *refusal
	if errors.As(err, &r) {
		if r.diags != nil {
			return o.refuseWith(r.diags...), nil
		}
		return o.refuse(r.msg), nil
	}
	return Result{}, err
}

// refuse explains why there is no verdict. A GitLab refusal is text only, since a report would read as a clean run;
// GitHub annotates it as an error.
func (o output) refuse(msgs ...string) Result {
	ds := make([]diag.Diagnostic, len(msgs))
	for i, m := range msgs {
		ds[i] = diag.Diagnostic{Kind: diag.Failure, Sev: diag.Error, Msg: m}
	}
	return o.refuseWith(ds...)
}

// refuseWith is refuse for failures that already carry the file and rule they concern.
func (o output) refuseWith(ds ...diag.Diagnostic) Result {
	if o.format == diag.GitLab {
		o.format = diag.Text
	}
	return o.verdict(2, ds, "")
}

// verdict renders ds and summary in the format of o, with the given exit code.
func (o output) verdict(exit int, ds []diag.Diagnostic, summary string) Result {
	shown := ds
	if o.root != "" {
		shown = make([]diag.Diagnostic, len(ds))
		for i, d := range ds {
			if d.File != "" && d.Path == "" {
				d.Path = o.root + d.File
			}
			shown[i] = d
		}
	}
	out, files := diag.Render(shown, summary, o.format)
	if o.stepSummary != "" {
		files = append(files, diag.File{Path: o.stepSummary, Data: diag.StepSummary(shown, summary), Append: true})
	}
	return Result{Exit: exit, Out: out, Files: files, Diags: ds}
}

func resolve(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// faultDiagnostics words rule faults as failures reading "<cause>. Fix: <instruction>" with a rules-directory label.
// A fault that concerns no directory, such as a missing ast-grep, has no label.
// A failure carries the labelled file and the rule id for machine-readable formats.
// display holds the directories as the caller spelled them, indexed like Fault.At.Dir.
// base is the working directory used to shorten absolute paths within it.
func faultDiagnostics(base string, display []string, faults []rules.Fault) []diag.Diagnostic {
	ds := make([]diag.Diagnostic, len(faults))
	for i, f := range faults {
		cause := f.Cause
		if f.Also != nil {
			cause += " (also defined in " + label(base, display[f.Also.Dir], f.Also.Path) + ")"
		}
		d := diag.Diagnostic{Kind: diag.Failure, Sev: diag.Error, Code: f.Rule, ExampleList: f.ExampleList, ExampleIndex: f.ExampleIndex}
		if f.At == nil {
			d.Msg = cause + ". Fix: " + f.Fix
		} else {
			d.File = label(base, display[f.At.Dir], f.At.Path)
			d.Msg = d.File + ": " + cause + ". Fix: " + f.Fix
		}
		ds[i] = d
	}
	return ds
}

// label names a file under a rules directory the way the caller spelled it.
// An absolute directory below base is made relative to it. One outside base stays absolute, since a path
// that climbs out of base with ".." only names a place relative to a directory the reader may not be in.
func label(base, display, path string) string {
	where := filepath.Clean(display)
	if filepath.IsAbs(where) {
		if rel, err := filepath.Rel(base, where); err == nil && filepath.IsLocal(rel) {
			where = rel
		}
	}
	if path != "" {
		where = filepath.Join(where, path)
	}
	return filepath.ToSlash(where)
}
