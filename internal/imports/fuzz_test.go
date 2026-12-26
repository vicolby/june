package imports_test

import (
	"strings"
	"testing"

	"github.com/vicolby/june/internal/imports"
)

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		layer01, layer02, api01,
		"kind: imports\nmatch: \"{a}/{b}/\"\npublic: [__init__.py, \"api/\", \"**/*.py\"]\nskip: [conditional]\n",
		"match: [\npublic: {}\n",
		"kind: imports\nfrom: app/**\nforbid: [app/infra/]\nignores: [tests/**]\nskip: [type_checking]\n",
		"kind: imports\nfrom: \"app/{a}/{b}/x.py\"\nallow: [\"app/{b}/\"]\n",
		"from: [",
		"from: {}\nforbid: x\n",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, doc string) {
		r, bad := imports.Parse([]byte(doc))
		if (r == nil) == (bad == nil) {
			t.Fatalf("Parse(%q) = %v, %v, want exactly one of a rule and a refusal", doc, r, bad)
		}
		if bad != nil {
			if bad.Cause == "" || bad.Fix == "" {
				t.Fatalf("Parse(%q) refused without a cause or a fix: %+v", doc, bad)
			}
			return
		}
		// A parsed rule judges any statement without panicking.
		st := imports.Statement{File: "app/orders/service.py", Line: 1, Col: 1}
		r.Judges(st.File)
		r.Reason(r.Violations(st, []string{"app/orders/routes.py", "app/infra/db.py", "app/payments/models.py", st.File}))
	})
}

func FuzzResolve(f *testing.F) {
	for _, seed := range []string{".", "..", "...", "app.orders", ".routes", "..core.db", "....", ".a.", "a..b", "", "app/orders", "é.x"} {
		f.Add(seed, "routes", true)
		f.Add(seed, "*", false)
	}
	r := imports.NewResolver(fastapi, []string{".", "src"})
	f.Fuzz(func(t *testing.T, module, name string, from bool) {
		st := imports.Statement{File: "app/orders/service.py", Line: 1, Col: 1, From: from, Module: module, Names: []string{name}}
		got := r.Resolve(st)
		for _, target := range got {
			if !strings.HasSuffix(target, ".py") {
				t.Fatalf("Resolve(%+v) = %v, want only .py files", st, got)
			}
		}
		r.Elsewhere(st)
	})
}
