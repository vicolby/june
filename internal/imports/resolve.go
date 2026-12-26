package imports

import (
	"path"
	"slices"
	"sort"
	"strings"
)

// Statement is one import statement of a Python file, as the parser read it.
type Statement struct {
	// File is the repository-root path of the importing file. Line and Col are one-based and name the statement's first character.
	File      string
	Line, Col int
	// From is true for "from Module import Names" and false for "import Names".
	From bool
	// Module is the text between from and import with its leading dots, such as "..payments.models", "." or "app.core".
	// It is empty for a plain import.
	Module string
	// Names are what the statement imports, without "as" aliases: for a plain import the dotted module names, for a
	// from import the names taken from the module, "*" for a star import.
	Names []string
	// TypeChecking is true inside the body of "if TYPE_CHECKING:" or "elif TYPE_CHECKING:". Local is true inside a function
	// or class body. Conditional is true inside a try or an if.
	TypeChecking, Local, Conditional bool
}

// Resolver turns import statements into edges: the Python files of the repository they point to. It reads only the list of
// files, so it is a pure function of the file set, the statements and the roots.
type Resolver struct {
	files map[string]bool
	dirs  map[string]bool // every directory that holds a file, at any depth
	roots []string
}

// NewResolver indexes the repository-root paths of the files of the repository after a change. roots are the
// repository-root directories absolute imports resolve against, in order; none means the repository root itself.
func NewResolver(files, roots []string) *Resolver {
	r := &Resolver{files: map[string]bool{}, dirs: map[string]bool{}}
	for _, f := range files {
		if !strings.HasSuffix(f, ".py") {
			continue
		}
		r.files[f] = true
		for d := path.Dir(f); !r.dirs[d]; d = path.Dir(d) {
			r.dirs[d] = true
			if d == "." {
				break
			}
		}
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	for _, root := range roots {
		r.roots = append(r.roots, cleanRoot(root))
	}
	return r
}

// cleanRoot spells a directory as "" for the repository root and without a trailing slash otherwise.
func cleanRoot(dir string) string {
	if dir = path.Clean(dir); dir == "." {
		return ""
	}
	return dir
}

// EmptyRoots are the roots that hold no file of the repository, sorted: nothing can resolve under them.
func (r *Resolver) EmptyRoots() []string {
	var out []string
	for _, root := range r.roots {
		if root != "" && !r.dirs[root] {
			out = append(out, root)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// module is the file the dotted path parts name under dir: a package's __init__.py, else a module. Python looks for the
// package first. A directory without __init__.py is a namespace package and is never a file. No parts name the package of dir itself.
func (r *Resolver) module(dir string, parts []string) string {
	base := strings.Join(parts, "/")
	if dir != "" {
		base = strings.Join(append([]string{dir}, parts...), "/")
	}
	candidates := []string{base + "/__init__.py", base + ".py"}
	switch {
	case len(parts) == 0 && base == "":
		candidates = []string{"__init__.py"}
	case len(parts) == 0:
		candidates = candidates[:1]
	}
	for _, candidate := range candidates {
		if r.files[candidate] {
			return candidate
		}
	}
	return ""
}

// Resolve is the files the statement imports, sorted, or nil when it imports nothing in the repository:
// the standard library, third-party packages and names that resolve to no file are never edges.
//
//   - A dotted name resolves under the first root that holds it. A relative import starts at the directory of the
//     importing file, goes up one directory per dot beyond the first, and must stay inside the root of the importer.
//   - import a.b.c is an edge to the file of a.b.c only, not to the parent packages that run with it.
//   - from M import n is an edge to the file of M.n when it is a module or package, else to the file of M, where n is
//     defined. A star import is an edge to the file of M.
func (r *Resolver) Resolve(st Statement) []string {
	var out []string
	add := func(f string) {
		if f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	if !st.From {
		for _, name := range st.Names {
			add(r.absolute(strings.Split(name, ".")))
		}
		sort.Strings(out)
		return out
	}
	level := len(st.Module) - len(strings.TrimLeft(st.Module, "."))
	var parts []string
	if rest := st.Module[level:]; rest != "" {
		parts = strings.Split(rest, ".")
	}
	lookup := func(sub []string) string { return r.absolute(sub) }
	if level > 0 {
		dir, ok := r.relativeBase(st.File, level)
		if !ok {
			return nil
		}
		lookup = func(sub []string) string { return r.module(dir, sub) }
	} else if len(parts) == 0 {
		return nil
	}
	home := lookup(parts)
	for _, name := range st.Names {
		if name != "*" {
			if f := lookup(append(slices.Clone(parts), name)); f != "" {
				add(f)
				continue
			}
		}
		add(home)
	}
	sort.Strings(out)
	return out
}

// absolute is the file of the dotted path under the first root that holds it.
func (r *Resolver) absolute(parts []string) string {
	for _, root := range r.roots {
		if f := r.module(root, parts); f != "" {
			return f
		}
	}
	return ""
}

// relativeBase is the directory a relative import of the given level starts from, and false when that leaves the root
// of the importer. A file outside every root is bounded by the repository root.
func (r *Resolver) relativeBase(file string, level int) (string, bool) {
	bound := ""
	for _, root := range r.roots {
		if root == "" || file == root || strings.HasPrefix(file, root+"/") {
			bound = root
			break
		}
	}
	dir := path.Dir(file)
	if dir == "." {
		dir = ""
	}
	for i := 1; i < level; i++ {
		if dir == bound {
			return "", false
		}
		if dir = path.Dir(dir); dir == "." {
			dir = ""
		}
	}
	return dir, true
}

// Elsewhere names the directories, sorted and "." for the repository root, where an absolute import that resolves to
// nothing would resolve to a file other than the importer: the directories above the importing file that are neither
// roots nor packages. It is what a coverage notice needs to say that a root is missing. An import that resolves, a
// relative import and an import of an external package have none.
func (r *Resolver) Elsewhere(st Statement) []string {
	if st.From && strings.HasPrefix(st.Module, ".") || len(r.Resolve(st)) > 0 {
		return nil
	}
	var out []string
	for dir := path.Dir(st.File); ; dir = path.Dir(dir) {
		d := cleanRoot(dir)
		hits := slices.DeleteFunc(r.under(d).Resolve(st), func(f string) bool { return f == st.File })
		if !slices.Contains(r.roots, d) && r.module(d, nil) == "" && len(hits) > 0 {
			if d == "" {
				d = "."
			}
			out = append(out, d)
		}
		if dir == "." || dir == "/" {
			break
		}
	}
	sort.Strings(out)
	return out
}

// under is r with the single root dir, sharing its index.
func (r *Resolver) under(dir string) *Resolver {
	return &Resolver{files: r.files, dirs: r.dirs, roots: []string{dir}}
}
