package structure_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vicolby/june/internal/structure"
)

func parse(t *testing.T, doc string) *structure.Rule {
	t.Helper()
	r, bad := structure.Parse([]byte(strings.TrimSpace(doc)))
	if bad != nil {
		t.Fatalf("Parse: %s. Fix: %s", bad.Cause, bad.Fix)
	}
	return r
}

const module = `
match: app/{module}/
require: [routes.py, schemas.py, service.py, "/tests/{module}/"]
`

// show renders findings one per line, so a test reads as the verdict it expects.
func show(fs []structure.Finding) string {
	var lines []string
	for _, f := range fs {
		l := f.Path + ": "
		switch {
		case f.Missing != "":
			l += "missing " + f.Missing
		case f.Forbidden != "":
			l += "forbidden " + f.Forbidden
		default:
			l += "unexpected " + f.Unexpected
		}
		if f.Legacy {
			l += " (legacy)"
		}
		if f.Unknown {
			l += " (unknown)"
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func check(t *testing.T, r *structure.Rule, files []string, added, deleted []string) string {
	t.Helper()
	fs, _ := r.Check(structure.NewTree(files, nil), structure.Changes{Added: added, Deleted: deleted})
	return show(fs)
}

func TestNewModuleMissingARequiredFileIsReportedOnTheDirectory(t *testing.T) {
	r := parse(t, module)
	files := []string{"app/orders/routes.py", "app/orders/schemas.py", "tests/orders/test_x.py"}
	got := check(t, r, files, []string{"app/orders/routes.py", "app/orders/schemas.py"}, nil)
	if want := "app/orders: missing app/orders/service.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestUntouchedDirectoryIsOnlyLegacy(t *testing.T) {
	r := parse(t, module)
	files := []string{"app/old/routes.py", "app/new/routes.py", "app/new/schemas.py", "app/new/service.py", "tests/new/t.py"}
	got := check(t, r, files, []string{"app/new/routes.py"}, nil)
	want := "app/old: missing app/old/schemas.py (legacy)\n" +
		"app/old: missing app/old/service.py (legacy)\n" +
		"app/old: missing tests/old/ (legacy)"
	if got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestDeletedRequiredFileTouchesTheDirectory(t *testing.T) {
	r := parse(t, module)
	files := []string{"app/orders/routes.py", "app/orders/schemas.py", "tests/orders/t.py"}
	got := check(t, r, files, nil, []string{"app/orders/service.py"})
	if want := "app/orders: missing app/orders/service.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestDeletingARequiredPathOutsideTheDirectoryLeavesItLegacy(t *testing.T) {
	r := parse(t, module)
	files := []string{"app/orders/routes.py", "app/orders/schemas.py", "app/orders/service.py"}
	got := check(t, r, files, nil, []string{"tests/orders/t.py"})
	if want := "app/orders: missing tests/orders/ (legacy)"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestWithoutAddedOrDeletedPathsNothingIsTouched(t *testing.T) {
	r := parse(t, module)
	fs, checked := r.Check(structure.NewTree([]string{"app/old/routes.py"}, nil), structure.Changes{})
	if checked != 0 || len(fs) == 0 {
		t.Fatalf("checked = %d, findings = %d, want 0 checked and the old violations", checked, len(fs))
	}
	for _, f := range fs {
		if !f.Legacy {
			t.Errorf("%s is not legacy, but nothing changed", f.Detail())
		}
	}
}

func TestRemovingAWholeDirectoryReportsNothingForIt(t *testing.T) {
	r := parse(t, module)
	got := check(t, r, []string{"app/other/x.py"}, nil, []string{"app/orders/routes.py", "app/orders/schemas.py", "app/orders/service.py"})
	if strings.Contains(got, "app/orders") {
		t.Errorf("findings = %q, want none for the removed directory", got)
	}
}

const root = `
match: app/
require: [main.py]
allow: [__init__.py, "*/", "*.md"]
extra: error
`

func TestExtraIsReportedOnTheAddedPath(t *testing.T) {
	r := parse(t, root)
	files := []string{"app/main.py", "app/__init__.py", "app/orders/routes.py", "app/helpers.py", "app/README.md"}
	got := check(t, r, files, []string{"app/helpers.py"}, nil)
	if want := "app/helpers.py: unexpected app/helpers.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestOldExtraInATouchedDirectoryIsLegacy(t *testing.T) {
	r := parse(t, root)
	files := []string{"app/main.py", "app/utils.py", "app/orders/routes.py"}
	got := check(t, r, files, []string{"app/orders/routes.py"}, nil)
	if want := "app/utils.py: unexpected app/utils.py (legacy)"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestExtraDirectoryIsReportedOnItsFirstAddedPath(t *testing.T) {
	r := parse(t, `
match: app/{module}/
require: [service.py]
allow: ["*.py"]
extra: error
`)
	files := []string{"app/orders/service.py", "app/orders/helpers/b.py", "app/orders/helpers/a.py"}
	got := check(t, r, files, []string{"app/orders/helpers/b.py", "app/orders/helpers/a.py"}, nil)
	if want := "app/orders/helpers/a.py: unexpected app/orders/helpers/"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestRequiredDirectoryEntryIsNeverExtra(t *testing.T) {
	r := parse(t, `
match: app/{module}/
require: [service.py, schemas/]
extra: error
`)
	files := []string{"app/orders/service.py", "app/orders/schemas/a.py"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none", got)
	}
}

func TestAllowedNamesMustMatchTheKindOfEntry(t *testing.T) {
	r := parse(t, `
match: app/
allow: ["*.py"]
extra: error
`)
	files := []string{"app/a.py", "app/pkg/b.py"}
	if got, want := check(t, r, files, files, nil), "app/pkg/b.py: unexpected app/pkg/"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestIgnoresExcludeDirectoriesFromMatch(t *testing.T) {
	r := parse(t, `
match: app/{module}/
ignores: [app/core, "app/**/internal"]
require: [service.py]
`)
	files := []string{"app/core/x.py", "app/core/deep/y.py", "app/orders/internal/z.py", "app/orders/service.py"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none", got)
	}
}

func TestCapturesCanBeUsedInsideASegment(t *testing.T) {
	r := parse(t, `
match: app/{module}/
require: ["/tests/{module}/test_{module}.py"]
`)
	files := []string{"app/orders/x.py", "tests/orders/test_orders.py", "app/users/x.py", "tests/users/test_user.py"}
	if got, want := check(t, r, files, files, nil), "app/users: missing tests/users/test_users.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestRequiredFileIsNotSatisfiedByADirectoryAndTheOtherWayAround(t *testing.T) {
	r := parse(t, `
match: app/{module}/
require: [service.py, schemas/]
`)
	files := []string{"app/a/service.py/x", "app/a/schemas"}
	got := check(t, r, files, files, nil)
	if !strings.Contains(got, "missing app/a/service.py") || !strings.Contains(got, "missing app/a/schemas/") {
		t.Errorf("findings = %q, want both missing", got)
	}
}

func TestCheckedCountsTouchedDirectoriesOnly(t *testing.T) {
	r := parse(t, module)
	files := []string{"app/a/routes.py", "app/b/routes.py"}
	_, checked := r.Check(structure.NewTree(files, nil), structure.Changes{Added: []string{"app/a/routes.py"}})
	if checked != 1 {
		t.Errorf("checked = %d, want 1", checked)
	}
}

func TestVerifyNamesTheMisbehavingExamples(t *testing.T) {
	r := parse(t, module)
	ok := []string{"app/a/routes.py", "app/a/schemas.py", "app/a/service.py", "tests/a/t.py"}
	bad := []string{"app/a/routes.py"}
	got := r.Verify([][]string{ok, bad}, [][]string{bad, ok})
	var lines []string
	for _, m := range got {
		lines = append(lines, fmt.Sprintf("%s #%d", m.List, m.Index))
	}
	want := "valid #2\ninvalid #2"
	if strings.Join(lines, "\n") != want {
		t.Fatalf("misbehaving =\n%s\nwant\n%s", strings.Join(lines, "\n"), want)
	}
	if !strings.Contains(got[0].Detail, "missing app/a/schemas.py") {
		t.Errorf("valid Detail = %q, want the first finding", got[0].Detail)
	}
	if got[1].Detail != "" {
		t.Errorf("invalid Detail = %q, want none", got[1].Detail)
	}
}

func TestParseRefusals(t *testing.T) {
	for _, c := range []struct{ name, doc, cause string }{
		{"no match", "require: [a.py]", "match"},
		{"match not a string", "match: [a]\nrequire: [a.py]", "match"},
		{"absolute match", "match: /app/\nrequire: [a.py]", "match"},
		{"dotdot match", "match: app/../x/\nrequire: [a.py]", "match"},
		{"glob in match", "match: app/*/\nrequire: [a.py]", "match"},
		{"partial capture in match", "match: app/{m}_api/\nrequire: [a.py]", "match"},
		{"repeated capture", "match: app/{m}/{m}/\nrequire: [a.py]", "match"},
		{"nothing to enforce", "match: app/", "forbid"},
		{"allow without extra", "match: app/\nrequire: [a.py]\nallow: [b.py]", "allow"},
		{"extra other than error", "match: app/\nextra: warning", "extra"},
		{"unbound capture", "match: app/{m}/\nrequire: ['{x}.py']", "capture"},
		{"escaping require", "match: app/\nrequire: ['../x.py']", "require"},
		{"nested allow", "match: app/\nrequire: [a.py]\nallow: ['a/b.py']\nextra: error", "allow"},
		{"bad ignore glob", "match: app/\nrequire: [a.py]\nignores: ['[']", "ignores"},
		{"require not a list", "match: app/\nrequire: a.py", "require"},
		{"empty require entry", "match: app/\nrequire: ['']", "require"},
		{"empty forbid list", "forbid: []", "forbid"},
		{"null forbid", "forbid:", "forbid"},
		{"forbid not a list", "forbid: utils.py", "forbid"},
		{"forbid entry not a string", "forbid: [1]", "forbid"},
		{"empty forbid pattern", "forbid: ['']", "forbid"},
		{"slash only forbid pattern", "forbid: ['/']", "forbid"},
		{"blank forbid pattern", "forbid: ['  ']", "forbid"},
		{"forbid dot", "forbid: ['.']", "forbid"},
		{"forbid dotdot", "forbid: ['../']", "forbid"},
		{"forbid path with a slash", "forbid: ['a/b.py']", "forbid"},
		{"forbid leading slash", "forbid: ['/utils.py']", "forbid"},
		{"forbid directory path", "forbid: ['a/b/']", "forbid"},
		{"forbid bad glob", "forbid: ['[']", "forbid"},
		{"forbid with require and no match", "forbid: [utils.py]\nrequire: [a.py]", "match"},
		{"forbid with extra and no match", "forbid: [utils.py]\nextra: error", "match"},
		{"forbid with allow and no match", "forbid: [utils.py]\nallow: [a.py]\nextra: error", "match"},
	} {
		_, bad := structure.Parse([]byte(c.doc))
		if bad == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if !strings.Contains(bad.Cause, c.cause) || bad.Fix == "" {
			t.Errorf("%s: cause = %q, fix = %q, want cause naming %q and a fix", c.name, bad.Cause, bad.Fix, c.cause)
		}
	}
}

func TestExternalChangesLeaveOldIncompleteModuleLegacy(t *testing.T) {
	r := parse(t, module)
	for name, changes := range map[string]structure.Changes{
		"add":    {Added: []string{"tests/legacy/test_routes.py"}},
		"delete": {Deleted: []string{"tests/legacy/test_old.py"}},
		"rename": {Added: []string{"tests/legacy/test_routes.py"}, Deleted: []string{"tests/legacy/test_old.py"}},
	} {
		t.Run(name, func(t *testing.T) {
			files := []string{"app/legacy/routes.py"}
			files = append(files, changes.Added...)
			fs, checked := r.Check(structure.NewTree(files, nil), changes)
			want := "app/legacy: missing app/legacy/schemas.py (legacy)\napp/legacy: missing app/legacy/service.py (legacy)"
			if name == "delete" {
				want += "\napp/legacy: missing tests/legacy/ (legacy)"
			}
			if got := show(fs); checked != 0 || got != want {
				t.Errorf("checked = %d, findings = %q, want 0 and %q", checked, got, want)
			}
		})
	}
}

func TestExtraEntryNewnessUsesItsPreviousKindAndExistence(t *testing.T) {
	r := parse(t, "match: app/\nextra: error")
	for _, tc := range []struct {
		name                  string
		files, added, deleted []string
		want                  string
	}{
		{"old directory", []string{"app/helpers/old.py", "app/helpers/new.py"}, []string{"app/helpers/new.py"}, nil, "app/helpers: unexpected app/helpers/ (legacy)"},
		{"old directory renamed child", []string{"app/helpers/new.py"}, []string{"app/helpers/new.py"}, []string{"app/helpers/old.py"}, "app/helpers: unexpected app/helpers/ (legacy)"},
		{"old directory replaced children", []string{"app/helpers/a.py", "app/helpers/b.py"}, []string{"app/helpers/b.py", "app/helpers/a.py"}, []string{"app/helpers/old.py"}, "app/helpers: unexpected app/helpers/ (legacy)"},
		{"new directory", []string{"app/helpers/a.py", "app/helpers/b.py"}, []string{"app/helpers/b.py", "app/helpers/a.py"}, nil, "app/helpers/a.py: unexpected app/helpers/"},
		{"file becomes directory", []string{"app/helpers/new.py"}, []string{"app/helpers/new.py"}, []string{"app/helpers"}, "app/helpers/new.py: unexpected app/helpers/"},
		{"directory becomes file", []string{"app/helpers"}, []string{"app/helpers"}, []string{"app/helpers/old.py"}, "app/helpers: unexpected app/helpers"},
		{"old file", []string{"app/old.py", "app/new.py"}, []string{"app/new.py"}, nil, "app/new.py: unexpected app/new.py\napp/old.py: unexpected app/old.py (legacy)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := check(t, r, tc.files, tc.added, tc.deleted); got != tc.want {
				t.Errorf("findings = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestScopeDoesNotChangePreviousEntryMembership(t *testing.T) {
	r := parse(t, "match: app/\nrequire: [main.py]\nextra: error")
	for _, tc := range []struct {
		name                  string
		files, added, deleted []string
		want                  string
	}{
		{"new directory", []string{"app/main.py", "app/helpers/generated.py", "app/helpers/manual.py"}, []string{"app/helpers/generated.py", "app/helpers/manual.py"}, nil, "app/helpers/manual.py: unexpected app/helpers/"},
		{"existing directory", []string{"app/main.py", "app/helpers/manual.py"}, []string{"app/helpers/manual.py"}, []string{"app/helpers/generated.py"}, "app/helpers: unexpected app/helpers/ (legacy)"},
		{"file becomes directory", []string{"app/main.py", "app/helpers/manual.py"}, []string{"app/helpers/manual.py"}, []string{"app/helpers"}, "app/helpers/manual.py: unexpected app/helpers/"},
		{"directory becomes file", []string{"app/main.py", "app/manual.py"}, []string{"app/manual.py"}, []string{"app/manual.py/generated.py"}, "app/manual.py: unexpected app/manual.py"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, checked := r.Check(structure.NewTree(tc.files, nil), structure.Changes{
				Added: tc.added, Deleted: tc.deleted,
				InScope: func(p string) bool { return strings.HasSuffix(p, "/manual.py") },
			})
			if got := show(fs); checked != 1 || got != tc.want {
				t.Errorf("checked = %d, findings = %q, want 1 and %q", checked, got, tc.want)
			}
		})
	}
}

func TestOutOfScopeChangesDoNotActivateOrFailDirectories(t *testing.T) {
	r := parse(t, "match: app/\nrequire: [main.py]\nextra: error")
	for _, tc := range []struct {
		name                  string
		files, added, deleted []string
		want                  string
	}{
		{"added", []string{"app/main.py", "app/helpers/generated.py"}, []string{"app/helpers/generated.py"}, nil, "app/helpers: unexpected app/helpers/ (legacy)"},
		{"deleted", []string{"app/helpers/generated.py"}, nil, []string{"app/main.py"}, "app: missing app/main.py (legacy)\napp/helpers: unexpected app/helpers/ (legacy)"},
		{"renamed", []string{"app/main.py", "app/helpers/generated.py"}, []string{"app/helpers/generated.py"}, []string{"app/helpers/old.py"}, "app/helpers: unexpected app/helpers/ (legacy)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, checked := r.Check(structure.NewTree(tc.files, nil), structure.Changes{
				Added: tc.added, Deleted: tc.deleted,
				InScope: func(string) bool { return false },
			})
			if got := show(fs); checked != 0 || got != tc.want {
				t.Errorf("checked = %d, findings = %q, want 0 and %q", checked, got, tc.want)
			}
		})
	}
}

func TestKnownDirectoryMembershipSurvivesWithoutDescendants(t *testing.T) {
	files := []string{"app/main.py", "app/config/", "app/helpers/generated/", "app/helpers/manual.py"}
	changes := structure.Changes{Added: []string{"app/helpers/manual.py"}}
	for _, required := range []string{"config/", "config"} {
		t.Run(required, func(t *testing.T) {
			r := parse(t, "match: app/\nrequire: ["+required+"]")
			fs, checked := r.Check(structure.NewTree(files, nil), changes)
			if checked != 1 {
				t.Errorf("checked = %d, want 1", checked)
			}
			if required == "config/" {
				if len(fs) != 0 {
					t.Errorf("findings = %s, want the known directory to satisfy the requirement", show(fs))
				}
			} else if got := show(fs); got != "app: missing app/config" {
				t.Errorf("findings = %q, want a directory to fail a file requirement", got)
			}
		})
	}
	r := parse(t, "match: app/\nrequire: [main.py, config/]\nextra: error")
	fs, checked := r.Check(structure.NewTree(files, nil), changes)
	if got := show(fs); checked != 1 || got != "app/helpers: unexpected app/helpers/ (legacy)" {
		t.Errorf("checked = %d, findings = %q, want the existing directory kept as legacy", checked, got)
	}
}

func TestUnlistableDirectoriesLeaveUnknownWhatTheyHide(t *testing.T) {
	inScope := func(p string) bool {
		return p != "app/config" && !strings.HasPrefix(p, "app/config/") && !strings.HasPrefix(p, "app/helpers/generated")
	}
	r := parse(t, "match: app/\nrequire: [config/settings.yml, service.py]")
	fs, _ := r.Check(structure.NewTree([]string{"app/main.py", "app/new.txt"}, []string{"app/config"}), structure.Changes{Added: []string{"app/new.txt"}, InScope: inScope})
	if got, want := show(fs), "app: missing app/config/settings.yml (unknown)\napp: missing app/service.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
	files, unlisted := []string{"app/main.py", "app/helpers/manual.py"}, []string{"app/helpers/generated"}
	added := []string{"app/helpers/generated/data.txt", "app/helpers/manual.py"}
	r = parse(t, "match: app/\nrequire: [main.py]\nextra: error")
	for _, tc := range []struct {
		name    string
		deleted []string
		want    string
	}{
		{"hidden", nil, "app/helpers/manual.py: unexpected app/helpers/ (unknown)"},
		{"known old entry", []string{"app/helpers/old.py"}, "app/helpers: unexpected app/helpers/ (legacy)"},
	} {
		fs, _ := r.Check(structure.NewTree(files, unlisted), structure.Changes{Added: added, Deleted: tc.deleted, InScope: inScope})
		if got := show(fs); got != tc.want {
			t.Errorf("%s: findings = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDirectoriesWithoutAListingAreKnownEntries(t *testing.T) {
	tree, changes := structure.NewTree([]string{"app/main.py", "app/nested/"}, nil), structure.Changes{Added: []string{"app/nested"}}
	for body, want := range map[string]string{
		"require: [main.py]\nextra: error": "app/nested: unexpected app/nested/",
		"require: [nested/x.py]":           "app: missing app/nested/x.py",
	} {
		fs, _ := parse(t, "match: app/\n"+body).Check(tree, changes)
		if got := show(fs); got != want {
			t.Errorf("%s: findings = %q, want %q", body, got, want)
		}
	}
}

func TestDeletingADirectoryEntryTouchesItsParent(t *testing.T) {
	r := parse(t, "match: app/\nrequire: [sub/]")
	fs, checked := r.Check(structure.NewTree([]string{"app/main.py"}, nil), structure.Changes{Deleted: []string{"app/sub/"}})
	if got := show(fs); checked != 1 || got != "app: missing app/sub/" {
		t.Errorf("checked = %d, findings = %q, want the deleted directory to fail its touched parent", checked, got)
	}
}

const noUtils = `forbid: ["utils.py"]`

func TestParseAcceptsForbidAloneWithOrWithoutMatch(t *testing.T) {
	for _, doc := range []string{noUtils, "match: app/{module}/\nforbid: [utils.py]", "ignores: [legacy]\nforbid: [\"*_helpers.py\", \"tmp*\", \"legacy/\"]"} {
		if _, bad := structure.Parse([]byte(doc)); bad != nil {
			t.Errorf("%q refused: %s. Fix: %s", doc, bad.Cause, bad.Fix)
		}
	}
}

func TestForbidIsCombinedWithRequireAndExtra(t *testing.T) {
	r := parse(t, "match: app/\nrequire: [main.py]\nallow: [\"*.py\"]\nextra: error\nforbid: [utils.py]")
	files := []string{"app/utils.py", "app/notes.txt"}
	want := "app: missing app/main.py\napp/notes.txt: unexpected app/notes.txt\napp/utils.py: forbidden app/utils.py"
	if got := check(t, r, files, files, nil); got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbiddenFileNameIsReportedOnTheAddedPathAtAnyDepth(t *testing.T) {
	r := parse(t, noUtils)
	for _, p := range []string{"utils.py", "app/utils.py", "app/orders/deep/er/utils.py"} {
		if got, want := check(t, r, []string{p}, []string{p}, nil), p+": forbidden "+p; got != want {
			t.Errorf("%s: findings = %q, want %q", p, got, want)
		}
	}
}

func TestForbidMatchesTheWholeNameOnly(t *testing.T) {
	r := parse(t, noUtils)
	files := []string{"app/utils.pyc", "app/my_utils.py", "app/utils.py.bak", "app/utils/service.py", "utils.py/x.py"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none", got)
	}
}

func TestForbidWildcards(t *testing.T) {
	r := parse(t, `forbid: ["*_helpers.py", "tmp*", "v?.py"]`)
	files := []string{"app/order_helpers.py", "app/tmp", "app/tmpfile.txt", "app/v1.py", "app/helpers.py", "app/v10.py", "app/atmp"}
	want := "app/order_helpers.py: forbidden app/order_helpers.py\n" +
		"app/tmp: forbidden app/tmp\n" +
		"app/tmpfile.txt: forbidden app/tmpfile.txt\n" +
		"app/v1.py: forbidden app/v1.py"
	if got := check(t, r, files, files, nil); got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbiddenFileNameDoesNotMatchADirectoryOfThatName(t *testing.T) {
	r := parse(t, noUtils)
	files := []string{"app/utils.py/x.py"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none for a directory named utils.py", got)
	}
}

func TestForbiddenDirectoryIsViolatedByAnAddedPathBelowIt(t *testing.T) {
	r := parse(t, `forbid: ["legacy/"]`)
	files := []string{"app/legacy/b.py", "app/legacy/a.py", "app/legacy/deep/c.py", "app/legacy.py", "app/ok.py"}
	added := []string{"app/legacy/b.py", "app/legacy/a.py", "app/legacy/deep/c.py", "app/legacy.py", "app/ok.py"}
	if got, want := check(t, r, files, added, nil), "app/legacy/a.py: forbidden app/legacy/"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestForbiddenDirectoryNameDoesNotMatchAFile(t *testing.T) {
	r := parse(t, `forbid: ["legacy/"]`)
	files := []string{"app/legacy"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none for a file named legacy", got)
	}
}

func TestForbiddenDirectoryAndFileNameBelowItAreTwoFindings(t *testing.T) {
	r := parse(t, `forbid: ["legacy/", "utils.py"]`)
	files := []string{"legacy/utils.py"}
	want := "legacy/utils.py: forbidden legacy/\nlegacy/utils.py: forbidden legacy/utils.py"
	if got := check(t, r, files, files, nil); got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbiddenDirectoryThatAlreadyExistsIsViolatedByANewPathBelowIt(t *testing.T) {
	r := parse(t, `forbid: ["legacy/"]`)
	files := []string{"app/legacy/old.py", "app/legacy/new.py"}
	if got, want := check(t, r, files, []string{"app/legacy/new.py"}, nil), "app/legacy/new.py: forbidden app/legacy/"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestForbiddenGitlinkDirectoryEntryAddedIsViolated(t *testing.T) {
	r := parse(t, `forbid: ["vendor/"]`)
	got := check(t, r, []string{"app/vendor/"}, []string{"app/vendor/"}, nil)
	if want := "app/vendor: forbidden app/vendor/"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestExistingForbiddenNamesNeverFailButAreLegacy(t *testing.T) {
	r := parse(t, `forbid: ["utils.py", "legacy/"]`)
	files := []string{"app/utils.py", "app/legacy/a.py", "app/legacy/b.py", "app/new.py"}
	got := check(t, r, files, []string{"app/new.py"}, nil)
	want := "app/legacy: forbidden app/legacy/ (legacy)\napp/utils.py: forbidden app/utils.py (legacy)"
	if got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbiddenFindingsAreLegacyWithoutAnyChange(t *testing.T) {
	r := parse(t, noUtils)
	fs, checked := r.Check(structure.NewTree([]string{"app/utils.py"}, nil), structure.Changes{})
	if got := show(fs); checked != 0 || got != "app/utils.py: forbidden app/utils.py (legacy)" {
		t.Errorf("checked = %d, findings = %q, want the old name as legacy", checked, got)
	}
}

func TestForbidOnARenameJudgesTheNewName(t *testing.T) {
	r := parse(t, noUtils)
	for _, tc := range []struct {
		name                  string
		files, added, deleted []string
		want                  string
	}{
		{"renamed to the forbidden name", []string{"app/utils.py"}, []string{"app/utils.py"}, []string{"app/helpers.py"}, "app/utils.py: forbidden app/utils.py"},
		{"renamed away from the forbidden name", []string{"app/service.py"}, []string{"app/service.py"}, []string{"app/utils.py"}, ""},
		{"deleted", []string{"app/service.py"}, nil, []string{"app/utils.py"}, ""},
		{"moved between directories", []string{"lib/utils.py"}, []string{"lib/utils.py"}, []string{"app/utils.py"}, "lib/utils.py: forbidden lib/utils.py"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := check(t, r, tc.files, tc.added, tc.deleted); got != tc.want {
				t.Errorf("findings = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestForbidIgnoresAnAddedPathThatAlreadyExisted(t *testing.T) {
	r := parse(t, noUtils)
	// The list names a path as added, but the tree before the change already held it as a file: nothing new.
	got := check(t, r, []string{"app/utils.py"}, []string{"app/utils.py"}, []string{"app/utils.py"})
	if want := "app/utils.py: forbidden app/utils.py (legacy)"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestForbidWithMatchCoversEveryDepthBelowTheMatchedDirectoryOnly(t *testing.T) {
	r := parse(t, "match: app/{module}/\nforbid: [utils.py]")
	files := []string{"app/orders/utils.py", "app/orders/deep/er/utils.py", "app/utils.py", "lib/utils.py", "utils.py"}
	want := "app/orders/deep/er/utils.py: forbidden app/orders/deep/er/utils.py\napp/orders/utils.py: forbidden app/orders/utils.py"
	if got := check(t, r, files, files, nil); got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbidWithMatchDoesNotJudgeTheMatchedDirectoryItself(t *testing.T) {
	r := parse(t, "match: app/{module}/\nforbid: [\"orders/\", utils/]")
	files := []string{"app/orders/service.py"}
	if got := check(t, r, files, files, nil); got != "" {
		t.Errorf("findings = %q, want none: the matched directory is not below itself", got)
	}
}

func TestForbidWithMatchCountsTouchedMatchedDirectories(t *testing.T) {
	r := parse(t, "match: app/{module}/\nforbid: [utils.py]")
	files := []string{"app/a/x.py", "app/b/x.py"}
	_, checked := r.Check(structure.NewTree(files, nil), structure.Changes{Added: []string{"app/a/x.py"}})
	if checked != 1 {
		t.Errorf("checked = %d, want 1", checked)
	}
}

func TestForbidIgnoresNarrowTheRule(t *testing.T) {
	r := parse(t, "ignores: [legacy, \"app/**/vendored\"]\nforbid: [utils.py, \"tmp/\"]")
	files := []string{"legacy/utils.py", "legacy/deep/utils.py", "app/a/vendored/utils.py", "app/a/vendored/tmp/x.py", "app/a/utils.py", "app/b/tmp/x.py"}
	want := "app/a/utils.py: forbidden app/a/utils.py\napp/b/tmp/x.py: forbidden app/b/tmp/"
	if got := check(t, r, files, files, nil); got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbidIgnoresBelowTheMatchedDirectory(t *testing.T) {
	r := parse(t, "match: app/{module}/\nignores: [\"app/*/generated\"]\nforbid: [utils.py]")
	files := []string{"app/orders/generated/utils.py", "app/orders/utils.py"}
	if got, want := check(t, r, files, files, nil), "app/orders/utils.py: forbidden app/orders/utils.py"; got != want {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestForbidHonorsTheChangeScope(t *testing.T) {
	r := parse(t, noUtils)
	files := []string{"app/utils.py", "other/utils.py"}
	fs, _ := r.Check(structure.NewTree(files, nil), structure.Changes{
		Added: files, InScope: func(p string) bool { return strings.HasPrefix(p, "app/") },
	})
	if got, want := show(fs), "app/utils.py: forbidden app/utils.py\nother/utils.py: forbidden other/utils.py (legacy)"; got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestForbidFindingDetailAndEntry(t *testing.T) {
	r := parse(t, noUtils)
	fs, _ := r.Check(structure.NewTree([]string{"app/utils.py"}, nil), structure.Changes{Added: []string{"app/utils.py"}})
	if len(fs) != 1 || fs[0].Detail() != "forbidden app/utils.py" || fs[0].Entry() != "app/utils.py" {
		t.Fatalf("findings = %v, want one forbidden app/utils.py", fs)
	}
}

func TestVerifyForbidExamples(t *testing.T) {
	r := parse(t, noUtils)
	valid := [][]string{{"app/orders/service.py"}}
	invalid := [][]string{{"app/orders/service.py", "app/utils.py"}, {"utils.py"}}
	if got := r.Verify(valid, invalid); len(got) != 0 {
		t.Errorf("Verify = %v, want none", got)
	}
	got := r.Verify(invalid, valid)
	if len(got) != 3 || !strings.Contains(got[0].Detail, "forbidden app/utils.py") {
		t.Errorf("Verify = %v, want the swapped examples named, the first with its finding", got)
	}
}
