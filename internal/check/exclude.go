package check

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vicolby/june/internal/pathglob"
)

const defaultConfig = ".june/config.yml"

// config is the content of .june/config.yml. An unknown key is an error, so nothing in it is silently dropped.
type config struct {
	// Rules lists rules directories, relative to the directory that holds .june. A --rules flag replaces it.
	Rules []string `yaml:"rules"`
	// Base is the git ref to judge against when nothing more specific (a flag, a CI event, pre-commit refs) names one.
	Base string `yaml:"base"`
	// Exclude lists path globs, relative to the directory that holds .june.
	Exclude []string `yaml:"exclude"`
	// Roots lists the directories, relative to the directory that holds .june, that absolute imports resolve against.
	// None means the directory itself. They are never guessed from the layout of the repository.
	Roots []string `yaml:"roots"`
}

// project is where june's own files live: the repository root, or the working directory outside git.
type project struct {
	git    bool // dir is a git repository root
	dir    string
	prefix string // the working directory under dir, slash-separated with a trailing slash, "" when they are the same
	cfg    config
}

// repoLocation is the repository root above env.Dir and env.Dir's path under it, slash-separated with a trailing slash.
// Both are "" outside git. A git that cannot be used is a refusal.
func repoLocation(ctx context.Context, env Env) (root, prefix string, err error) {
	out, err := git(ctx, env, "", "rev-parse", "--show-toplevel", "--show-prefix")
	said := gitSaid(err)
	if strings.HasPrefix(said, "fatal: not a git repository") {
		return "", "", nil
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", refusef("git was not found, so the repository root cannot be found. Fix: install git and put it on PATH")
		}
		if root, ok := dubiousRoot(said); ok {
			return "", "", refusef("git refuses to use this repository (%s). Fix: git config --global --add safe.directory %s", said, shellQuote(root))
		}
		return "", "", refusef("git could not inspect the repository (%s). Fix: run git rev-parse --is-inside-work-tree to see why", gitCause(err))
	}
	top, pre, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	return filepath.Clean(top), pre, nil
}

// findProject locates the project and reads its config.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func findProject(ctx context.Context, env Env) (project, error) {
	p := project{dir: env.Dir}
	root, prefix, err := repoLocation(ctx, env)
	if err != nil {
		return project{}, err
	}
	if root != "" {
		p.dir, p.prefix, p.git = root, prefix, true
	}
	if _, err := os.Lstat(resolve(p.dir, ".june/config.yaml")); err == nil {
		return project{}, refusef(".june/config.yaml is not read. Fix: rename it to %s", defaultConfig)
	}
	raw, err := os.ReadFile(resolve(p.dir, defaultConfig))
	switch {
	case err == nil:
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		err := dec.Decode(&p.cfg)
		if err == nil {
			var extra any
			if next := dec.Decode(&extra); !errors.Is(next, io.EOF) {
				err = errors.New("expected exactly one YAML document")
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return project{}, refusef("%s is not a valid june config (%s). Fix: keep one YAML document whose keys are rules (a list of directories), base (a git ref), exclude (a list of globs) and roots (a list of directories)", defaultConfig, strings.Join(strings.Fields(err.Error()), " "))
		}
		if bad, ok := p.cfg.badRoot(); ok {
			return project{}, refusef("%s is not a valid june config (the roots entry %q is not a directory inside the repository). Fix: write each root as a path relative to the directory that holds .june, such as src, or . for that directory itself", defaultConfig, bad)
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return project{}, refusef("%s cannot be read. Fix: make it a readable file", defaultConfig)
	}
	return p, nil
}

// badRoot is the first roots entry that does not name a directory below the directory that holds .june.
func (c config) badRoot() (string, bool) {
	for _, r := range c.Roots {
		if r == "" || strings.TrimSpace(r) != r || filepath.IsAbs(r) || strings.HasPrefix(r, "/") || !isLocal(path.Clean(filepath.ToSlash(r))) {
			return r, true
		}
	}
	return "", false
}

// importRoots is the roots absolute imports resolve against, as repository-root directories: "." for the repository itself.
func (p project) importRoots() []string {
	roots := make([]string, 0, len(p.cfg.Roots))
	for _, r := range p.cfg.Roots {
		roots = append(roots, path.Clean(filepath.ToSlash(r)))
	}
	if len(roots) == 0 {
		return []string{"."}
	}
	return roots
}

// rulesDirs is the rules directories for a run that named none: the config's, else .june/rules.
// A directory is spelled relative to env.Dir when the project is there, else absolute.
func (p project) rulesDirs(env Env) []string {
	dirs := p.cfg.Rules
	if len(dirs) == 0 {
		dirs = []string{defaultRules}
	}
	if sameDir(p.dir, env.Dir) {
		return dirs
	}
	out := make([]string, len(dirs))
	for i, d := range dirs {
		if d == "" {
			d = defaultRules
		}
		out[i] = resolve(p.dir, d)
	}
	return out
}

// sameDir reports whether a and b are the same directory, including when one spelling follows a symlink.
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	left, err1 := filepath.EvalSymlinks(a)
	right, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && left == right
}

// excludes builds the filter that keeps paths out of the check: the config's globs, the exclude globs given, and the narrowing to paths.
// A refusal is a complete "<cause>. Fix: <instruction>" sentence.
func excludes(env Env, p project, exclude, paths []string) (*excluder, error) {
	ex := &excluder{}
	for _, g := range p.cfg.Exclude {
		seg, ok := pathglob.Parse(g)
		if !ok {
			return nil, badGlob(g)
		}
		ex.rootGlobs = append(ex.rootGlobs, seg)
	}
	if p.prefix != "" {
		ex.prefix = strings.Split(strings.TrimSuffix(p.prefix, "/"), "/")
	}
	for _, g := range exclude {
		seg, ok := pathglob.Parse(g)
		if !ok {
			return nil, badGlob(g)
		}
		ex.globs = append(ex.globs, seg)
	}
	all := false
	for _, arg := range paths {
		if filepath.IsAbs(arg) {
			return nil, refusef("the path %q is not relative to the working directory. Fix: pass a path relative to the working directory", arg)
		}
		rel := path.Clean(filepath.ToSlash(arg))
		if !isLocal(rel) {
			return nil, refusef("the path %q is outside the working directory. Fix: pass files or directories under the working directory, or run june from a directory that holds them", arg)
		}
		if _, err := os.Stat(resolve(env.Dir, rel)); err != nil {
			return nil, refusef("the path %q does not exist. Fix: pass an existing file or directory relative to the working directory", arg)
		}
		if rel == "." {
			all = true
			continue
		}
		ex.only = append(ex.only, strings.Split(rel, "/"))
	}
	if all {
		ex.only = nil
	}
	return ex, nil
}

func badGlob(g string) error {
	return refusef("the exclude pattern %q is not a valid glob. Fix: write a path glob relative to the working directory, such as vendor/** or **/*_pb2.py", g)
}

// excluder is the set of exclude globs and the paths a run is narrowed to.
type excluder struct {
	globs     [][]string // from --exclude, relative to the working directory
	rootGlobs [][]string // from the config, relative to the directory that holds .june, which is prefix above the working directory
	prefix    []string
	only      [][]string // the paths a run is narrowed to, relative to the working directory; none means all
}

// active reports whether anything can keep a file out.
func (e *excluder) active() bool { return len(e.globs)+len(e.rootGlobs)+len(e.only) > 0 }

// outside reports whether narrowing to paths leaves file out.
func (e *excluder) outside(file string) bool {
	if len(e.only) == 0 {
		return false
	}
	segs := strings.Split(file, "/")
	for _, o := range e.only {
		if len(segs) >= len(o) && slices.Equal(segs[:len(o)], o) {
			return false
		}
	}
	return true
}

// matched reports whether an exclude glob keeps file out.
// file is slash-separated and relative to the working directory, so a sibling is spelled with "..".
func (e *excluder) matched(file string) bool {
	segs := strings.Split(file, "/")
	// A glob from --exclude is relative to the working directory, so it cannot name a path that leaves it.
	if isLocal(file) && pathglob.MatchesAnyPrefix(e.globs, segs) {
		return true
	}
	return pathglob.MatchesAnyPrefix(e.rootGlobs, rootSegments(e.prefix, segs))
}

// isLocal reports whether the slash-separated path p is relative and stays under the directory it is relative to.
func isLocal(p string) bool { return filepath.IsLocal(filepath.FromSlash(p)) }

// rootSegments is file, relative to the working directory, resolved against the repository root.
func rootSegments(prefix, segs []string) []string {
	parts := append(slices.Clone(prefix), segs...)
	if len(parts) == 0 {
		return nil
	}
	cleaned := path.Clean(strings.Join(parts, "/"))
	if cleaned == "." {
		return nil
	}
	return strings.Split(cleaned, "/")
}

// fromRoot is a repository-root path relative to the working directory.
func (e *excluder) fromRoot(root string) string {
	if len(e.prefix) == 0 {
		return root
	}
	rootSegs := strings.Split(root, "/")
	i := 0
	for i < len(e.prefix) && i < len(rootSegs) && e.prefix[i] == rootSegs[i] {
		i++
	}
	return strings.Repeat("../", len(e.prefix)-i) + strings.Join(rootSegs[i:], "/")
}

// excluded reports whether file, a slash-separated path relative to the working directory, is left out of the check.
// A glob that matches a directory excludes everything under it.
func (e *excluder) excluded(file string) bool { return e.outside(file) || e.matched(file) }

// filter splits files into those to check and the count excluded by a glob. A file outside the narrowed paths is dropped uncounted.
func (e *excluder) filter(files []string) ([]string, int) {
	if !e.active() {
		return files, 0
	}
	kept := make([]string, 0, len(files))
	n := 0
	for _, f := range files {
		switch {
		case e.outside(f):
		case e.matched(f):
			n++
		default:
			kept = append(kept, f)
		}
	}
	return kept, n
}
