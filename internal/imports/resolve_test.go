package imports_test

import (
	"slices"
	"testing"

	"github.com/vicolby/june/internal/imports"
)

// fastapi is the file set of a small service: modules with a package init that re-exports, a shared core and tests.
var fastapi = []string{
	"app/__init__.py", "app/main.py",
	"app/core/__init__.py", "app/core/db.py",
	"app/orders/__init__.py", "app/orders/routes.py", "app/orders/service.py", "app/orders/models.py",
	"app/payments/__init__.py", "app/payments/service.py",
	"tests/test_orders.py",
}

func from(file, module string, names ...string) imports.Statement {
	return imports.Statement{File: file, Line: 1, Col: 1, From: true, Module: module, Names: names}
}

func plain(file string, names ...string) imports.Statement {
	return imports.Statement{File: file, Line: 1, Col: 1, Names: names}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files []string
		roots []string
		st    imports.Statement
		want  []string
	}{
		{"absolute module", fastapi, nil, plain("app/main.py", "app.core.db"), []string{"app/core/db.py"}},
		{"absolute package is its init", fastapi, nil, plain("app/main.py", "app.orders"), []string{"app/orders/__init__.py"}},
		{"several names", fastapi, nil, plain("app/main.py", "app.core.db", "app.orders.routes"), []string{"app/core/db.py", "app/orders/routes.py"}},
		{"parent packages are not edges", fastapi, nil, plain("app/main.py", "app.orders.routes"), []string{"app/orders/routes.py"}},
		{"standard library", fastapi, nil, plain("app/main.py", "os", "os.path"), nil},
		{"third party", fastapi, nil, from("app/main.py", "fastapi", "FastAPI"), nil},
		{"unknown module of the project", fastapi, nil, plain("app/main.py", "app.missing"), nil},

		{"from import of a submodule", fastapi, nil, from("app/main.py", "app.orders", "routes"), []string{"app/orders/routes.py"}},
		{"from import of an attribute is an edge to the package", fastapi, nil, from("app/main.py", "app.orders", "create_order"), []string{"app/orders/__init__.py"}},
		{"submodule wins over a same-named attribute", fastapi, nil, from("app/main.py", "app.orders", "models"), []string{"app/orders/models.py"}},
		{"a statement can yield several edges", fastapi, nil, from("app/main.py", "app.orders", "routes", "create_order"), []string{"app/orders/__init__.py", "app/orders/routes.py"}},
		{"the same target twice is one edge", fastapi, nil, from("app/main.py", "app.orders", "routes", "routes"), []string{"app/orders/routes.py"}},
		{"from a module imports an attribute of that module", fastapi, nil, from("app/main.py", "app.core.db", "Session"), []string{"app/core/db.py"}},
		{"from an unknown module", fastapi, nil, from("app/main.py", "app.missing", "x"), nil},

		{"star import is an edge to the module", fastapi, nil, from("app/main.py", "app.core.db", "*"), []string{"app/core/db.py"}},
		{"star import of a package is an edge to its init", fastapi, nil, from("app/main.py", "app.core", "*"), []string{"app/core/__init__.py"}},
		{"star import of an external module", fastapi, nil, from("app/main.py", "os", "*"), nil},

		{"relative sibling module", fastapi, nil, from("app/orders/service.py", ".routes", "router"), []string{"app/orders/routes.py"}},
		{"relative dot names a sibling module", fastapi, nil, from("app/orders/routes.py", ".", "service"), []string{"app/orders/service.py"}},
		{"relative dot with an attribute is an edge to the package init", fastapi, nil, from("app/orders/routes.py", ".", "VERSION"), []string{"app/orders/__init__.py"}},
		{"relative parent package", fastapi, nil, from("app/orders/service.py", "..core", "db"), []string{"app/core/db.py"}},
		{"relative two levels with a module path", fastapi, nil, from("app/orders/service.py", "..core.db", "Session"), []string{"app/core/db.py"}},
		{"relative parent names a sibling package", fastapi, nil, from("app/orders/service.py", "..", "core"), []string{"app/core/__init__.py"}},
		{"relative in a package init starts at its own directory", fastapi, nil, from("app/orders/__init__.py", ".", "service"), []string{"app/orders/service.py"}},
		{"relative star", fastapi, nil, from("app/orders/service.py", ".", "*"), []string{"app/orders/__init__.py"}},
		{"relative above the repository root", fastapi, nil, from("app/main.py", "...", "x"), nil},
		{"relative beyond the top level", fastapi, nil, from("app/orders/service.py", "....core", "db"), nil},
		{"relative to a directory that does not exist", fastapi, nil, from("app/orders/service.py", ".nothing", "x"), nil},

		{"namespace package submodule by dotted name", []string{"app/ns/sub.py"}, nil, plain("app/main.py", "app.ns.sub"), []string{"app/ns/sub.py"}},
		{"namespace package submodule by from import", []string{"app/ns/sub.py"}, nil, from("app/main.py", "app.ns", "sub"), []string{"app/ns/sub.py"}},
		{"namespace package attribute has no edge", []string{"app/ns/sub.py"}, nil, from("app/main.py", "app.ns", "x"), nil},
		{"a namespace directory is never a target", []string{"app/ns/sub.py"}, nil, plain("app/main.py", "app.ns"), nil},
		{"relative import from a namespace directory", []string{"ns/a.py", "ns/b.py"}, nil, from("ns/a.py", ".", "b"), []string{"ns/b.py"}},

		{"a package wins over a module of the same name", []string{"app/x.py", "app/x/__init__.py"}, nil, plain("app/main.py", "app.x"), []string{"app/x/__init__.py"}},

		{"a src root", []string{"src/app/core/__init__.py", "src/app/main.py"}, []string{"src"}, plain("src/app/main.py", "app.core"), []string{"src/app/core/__init__.py"}},
		{"the default root does not see into src", []string{"src/app/core/__init__.py", "src/app/main.py"}, nil, plain("src/app/main.py", "app.core"), nil},
		{"the repository root as a root spells src", []string{"src/app/core/__init__.py"}, []string{"."}, plain("tests/t.py", "src.app.core"), []string{"src/app/core/__init__.py"}},
		{"the first root with a hit wins", []string{"a/m.py", "b/m.py"}, []string{"a", "b"}, plain("x.py", "m"), []string{"a/m.py"}},
		{"a later root is tried when the first has no hit", []string{"b/m.py"}, []string{"a", "b"}, plain("x.py", "m"), []string{"b/m.py"}},
		{"a root that holds nothing resolves nothing", fastapi, []string{"srcs"}, plain("app/main.py", "app.core"), nil},
		{"relative imports stay inside the root of the importer", []string{"src/app/a.py", "src/b.py"}, []string{"src"}, from("src/app/a.py", "...", "b"), nil},
		{"relative imports of a file outside every root are bounded by the repository", []string{"tests/a.py", "tests/b.py"}, []string{"src"}, from("tests/a.py", ".", "b"), []string{"tests/b.py"}},
		{"a module file at a root", []string{"m.py"}, nil, plain("app.py", "m"), []string{"m.py"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := imports.NewResolver(c.files, c.roots).Resolve(c.st)
			if !slices.Equal(got, c.want) {
				t.Errorf("Resolve(%+v) = %v, want %v", c.st, got, c.want)
			}
		})
	}
}

func TestEmptyRootsNamesRootsThatHoldNoFile(t *testing.T) {
	t.Parallel()
	r := imports.NewResolver(fastapi, []string{".", "srcs", "app/core", "app/core/", "app/missing"})
	if got, want := r.EmptyRoots(), []string{"app/missing", "srcs"}; !slices.Equal(got, want) {
		t.Errorf("EmptyRoots = %v, want %v", got, want)
	}
	if got := imports.NewResolver(fastapi, nil).EmptyRoots(); got != nil {
		t.Errorf("EmptyRoots of the default root = %v, want none", got)
	}
}

func TestElsewhereNamesNoPackageAndNotTheImporterItself(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files []string
		st    imports.Statement
	}{
		{"a wrapper module named like the standard library", []string{"app/__init__.py", "app/core/__init__.py", "app/core/logging.py"}, plain("app/core/logging.py", "logging")},
		{"a wrapper module in a namespace package", []string{"proj/celery.py", "proj/tasks.py"}, from("proj/celery.py", "celery", "Celery")},
		{"a sibling named like a third-party package", []string{"app/__init__.py", "app/core/__init__.py", "app/core/cache.py", "app/core/redis.py"}, plain("app/core/cache.py", "redis")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := imports.NewResolver(c.files, nil).Elsewhere(c.st); got != nil {
				t.Errorf("Elsewhere = %v, want none", got)
			}
		})
	}
}

func TestElsewhereNamesTheDirectoryWhereAnUnresolvedImportWouldResolve(t *testing.T) {
	t.Parallel()
	src := []string{"src/app/__init__.py", "src/app/core/db.py", "src/app/orders/service.py"}
	r := imports.NewResolver(src, nil)
	st := from("src/app/orders/service.py", "app.core", "db")
	if got := r.Resolve(st); got != nil {
		t.Fatalf("Resolve = %v, want nothing, because src is not a root", got)
	}
	if got, want := r.Elsewhere(st), []string{"src"}; !slices.Equal(got, want) {
		t.Errorf("Elsewhere = %v, want %v", got, want)
	}
	if got := r.Elsewhere(from("src/app/orders/service.py", "fastapi", "FastAPI")); got != nil {
		t.Errorf("Elsewhere of an external import = %v, want none", got)
	}
	if got := r.Elsewhere(from("src/app/orders/service.py", ".service", "x")); got != nil {
		t.Errorf("Elsewhere of a relative import = %v, want none", got)
	}
	right := imports.NewResolver(src, []string{"src"})
	if got := right.Elsewhere(from("src/app/orders/service.py", "fastapi", "x")); got != nil {
		t.Errorf("Elsewhere with the right root = %v, want none", got)
	}
}
