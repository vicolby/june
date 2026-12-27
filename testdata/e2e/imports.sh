#!/bin/sh
# End to end check of import rules with the real june binary on a fastapi-style repository.
#
#   imports.sh   verify the rules, then judge changes against main: a service that imports its routes fails in
#                every spelling, core that imports a module fails, an old violation on an untouched line does not
#                (--legacy lists it), an opt-out suppresses one finding, and a rename of a file judges all of its
#                imports under the new path, as does an added or deleted file that retargets an import nobody touched.
#                A module's public API (API01) lets other code import only its package and
#                service.py, treats sibling modules as outside each other and spares tests, main and core.
#                A src layout needs roots, and a root that is wrong is a notice, never a failure.
#                An import cycle (CYC01) between modules fails on the statement that closes it, in a three-module circle too, whether a
#                line closed it or a move did; an old cycle stays quiet (--legacy lists it), a second statement into it fails, a staged
#                run reads the index, and a cycle that function-local or TYPE_CHECKING imports break is no cycle.
#
# JUNE is the binary to run (default: june on PATH).
set -eu

june=${JUNE:-june}
here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
out="$dir.out"
trap 'rm -rf "$dir" "$out"' EXIT

fail() {
	echo "imports.sh: $*" >&2
	exit 1
}

# expect_exit WANT ARGS...: run june in the repository and keep its output in $out.
expect_exit() {
	want=$1
	shift
	status=0
	(cd "$dir" && "$june" "$@") > "$out" 2>&1 || status=$?
	cat "$out"
	[ "$status" = "$want" ] || fail "june $*: exit $status, want $want"
}

git -C "$dir" init -q -b main
git -C "$dir" config user.name june
git -C "$dir" config user.email june@example.com
git -C "$dir" config commit.gpgsign false
mkdir -p "$dir/.june"
cp -R "$here/imports" "$dir/.june/rules"

# main: two modules, a shared core, and an old module whose service already imports its routes.
mkdir -p "$dir/app/core" "$dir/app/orders" "$dir/app/payments" "$dir/app/legacy" "$dir/tests"
: > "$dir/app/__init__.py"
printf 'from app.orders import routes\n' > "$dir/app/main.py"
printf 'from app.orders.models import Model\n' > "$dir/tests/test_orders.py"
: > "$dir/app/core/__init__.py"
printf 'import sqlite3\n' > "$dir/app/core/db.py"
for m in orders payments legacy; do
	: > "$dir/app/$m/__init__.py"
	printf 'router = object()\n' > "$dir/app/$m/routes.py"
	printf 'class Model: pass\n' > "$dir/app/$m/models.py"
	printf 'from .models import Model\n' > "$dir/app/$m/service.py"
done
printf 'from .routes import router\nfrom .models import Model\n\nx = 1\n' > "$dir/app/legacy/service.py"
printf 'from app.orders.models import Model\nrouter = object()\n' > "$dir/app/legacy/routes.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m base

expect_exit 0 verify
grep -q 'verified 3 rules, 12 examples' "$out" || fail "verify did not count the imports rules and examples"

# A service that imports its routes fails, in every spelling, on the first line of the statement.
git -C "$dir" checkout -q -b routes
printf 'from .models import Model\nfrom .routes import router\n' > "$dir/app/orders/service.py"
printf 'import app.payments.routes\nfrom app.payments import routes as r\nfrom ..payments.routes import router\n' > "$dir/app/payments/service.py"
git -C "$dir" commit -q -a -m routes
expect_exit 1 --base main
grep -q '^app/orders/service.py:2:1: LAYER01 imports app/orders/routes.py\. A service must not import its routes\.' "$out" || fail "the relative import was not reported"
grep -q '^app/payments/service.py:1:1: LAYER01 imports app/payments/routes.py\.' "$out" || fail "the dotted import was not reported"
grep -q '^app/payments/service.py:2:1: LAYER01 imports app/payments/routes.py\.' "$out" || fail "the from import was not reported"
grep -q '^app/payments/service.py:3:1: LAYER01 imports app/payments/routes.py\.' "$out" || fail "the parent-relative import was not reported"
grep -q 'note: Layers point one way' "$out" || fail "the note was not printed"
grep -q 'imports: 4 statements checked' "$out" || fail "the summary did not count the statements"
grep -q '^legacy:' "$out" && fail "an untouched old violation was reported"

# The old violation stays quiet until someone edits its line, and --legacy lists it as information only.
git -C "$dir" checkout -q -f -b old main
printf 'from .routes import router\nfrom .models import Model\n\nx = 2\n' > "$dir/app/legacy/service.py"
git -C "$dir" commit -q -a -m edit
expect_exit 0 --base main
grep -q LAYER01 "$out" && fail "an untouched old violation failed the check"
expect_exit 0 --base main --legacy
grep -q '^legacy: app/legacy/service.py:1:1: LAYER01 imports app/legacy/routes.py' "$out" || fail "--legacy did not list the old violation"

# core may import only core.
git -C "$dir" checkout -q -f -b core main
printf 'import sqlite3\nfrom app.orders.models import Model\nfrom .config import settings\n' > "$dir/app/core/db.py"
printf 'settings = 1\n' > "$dir/app/core/config.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m core
expect_exit 1 --base main
grep -q '^app/core/db.py:2:1: LAYER02 imports app/orders/models.py\. app/core must not depend on a module\.' "$out" || fail "core importing a module was not reported"
grep -q 'db.py:3' "$out" && fail "core importing core was reported"

# An opt-out on the statement suppresses its finding and is itself reported.
printf 'import sqlite3\nfrom app.orders.models import Model  # june: ignore[LAYER02] seeding the demo data\nfrom .config import settings\n' > "$dir/app/core/db.py"
git -C "$dir" commit -q -a -m optout
expect_exit 0 --base main
grep -q 'opt-out: seeding the demo data' "$out" || fail "the opt-out was not reported"

# The JSON report names the rule, the file and the statement's first line.
git -C "$dir" checkout -q -f -b json main
printf 'from . import (\n    models,\n    routes,\n)\n' > "$dir/app/orders/service.py"
git -C "$dir" commit -q -a -m json
expect_exit 1 --base main --format json
jq -e '
	[.diagnostics[] | select(.kind == "finding")] as $f |
	($f | length) == 1 and $f[0].rule == "LAYER01" and $f[0].file == "app/orders/service.py" and
	$f[0].line == 1 and $f[0].column == 1 and ($f[0].message | startswith("imports app/orders/routes.py. "))
' "$out" > /dev/null || fail "the JSON report is wrong"

# A rename touches no line, yet the imports a moved file brings are judged under its new path: core may import only core.
git -C "$dir" checkout -q -f -b move main
printf 'from app.orders.models import Model\n' > "$dir/app/legacy/helpers.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m helpers
git -C "$dir" branch -f main HEAD
git -C "$dir" mv app/legacy/helpers.py app/core/helpers.py
git -C "$dir" commit -q -m move
expect_exit 1 --base main
grep -q '^app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py\. app/core must not depend on a module\.' "$out" || fail "the moved file was not judged under its new path"
grep -q 'imports: 1 statement checked' "$out" || fail "the summary did not count the statement of the moved file"
grep -q 'no changed Python files' "$out" && fail "the summary said that nothing changed"
# A list that cannot say a path came or went judges the touched lines only; with the two entries it finds the moved file.
status=0
(cd "$dir" && printf '' | "$june" --changed-lines -) > "$out" 2>&1 || status=$?
[ "$status" = 0 ] || fail "an empty list failed"
status=0
(cd "$dir" && printf 'app/core/helpers.py:added\napp/legacy/helpers.py:deleted\n' | "$june" --changed-lines -) > "$out" 2>&1 || status=$?
cat "$out"
[ "$status" = 1 ] || fail "the list with added and deleted entries did not judge the moved file"
grep -q '^app/core/helpers.py:1:1: LAYER02 imports app/orders/models.py\.' "$out" || fail "the list did not report the moved file"
# Moving the file out of core again creates no violation.
git -C "$dir" branch -f main HEAD
git -C "$dir" mv app/core/helpers.py app/orders/helpers.py
git -C "$dir" commit -q -m "move out"
expect_exit 0 --base main
grep -q LAYER02 "$out" && fail "a move out of core created a violation"

# Adding a file retargets an import nobody touched: from app.billing import routes is the package until routes.py exists.
git -C "$dir" checkout -q -f -b retarget main
mkdir -p "$dir/app/billing"
: > "$dir/app/billing/__init__.py"
printf 'router = object()\n' > "$dir/app/billing/models.py"
printf 'from app.billing import routes\n' > "$dir/app/billing/service.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m billing
git -C "$dir" branch -f main HEAD
printf 'router = object()\n' > "$dir/app/billing/routes.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m routes
expect_exit 1 --base main
grep -q '^app/billing/service.py:1:1: LAYER01 imports app/billing/routes.py\. A service must not import its routes\.' "$out" || fail "the retargeted import was not reported"
# An unrelated new file leaves every import where it was.
git -C "$dir" checkout -q -f -b unrelated main
printf 'x = 1\n' > "$dir/app/billing/schemas.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m schemas
expect_exit 0 --base main
grep -q LAYER01 "$out" && fail "an unrelated file created an edge"
# Deleting the file retargets the import back to the package, which is not routes.py: nothing is created.
git -C "$dir" checkout -q -f -b deleted retarget
git -C "$dir" branch -f main HEAD
git -C "$dir" rm -q app/billing/routes.py
git -C "$dir" commit -q -m "drop routes"
expect_exit 0 --base main

# A module's public API: other code imports its package and service.py, nothing else.
git -C "$dir" checkout -q -f -b api main
printf 'from . import service\nfrom app.payments import create_payment\nfrom app.payments import service as pay\nfrom app.payments.models import Model\n' > "$dir/app/orders/routes.py"
printf 'from .models import Model\nfrom app.orders import models, routes as r\n' > "$dir/app/payments/routes.py"
git -C "$dir" commit -q -a -m api
expect_exit 1 --base main
grep -q '^app/orders/routes.py:4:1: API01 imports app/payments/models.py, outside the public API of app/payments/ (__init__.py, service.py)\. Import another module only through its package or service.py\.' "$out" || fail "the import of another module's model was not reported"
grep -q '^app/payments/routes.py:2:1: API01 imports app/orders/models.py, app/orders/routes.py, outside the public API of app/orders/ (__init__.py, service.py)\.' "$out" || fail "the sibling module was not outside"
grep -q "note: A module's package and service.py are its public API" "$out" || fail "the note was not printed"
grep -q '^app/orders/routes.py:[123]:' "$out" && fail "a public import or an import inside the module was reported"
grep -q '^app/payments/routes.py:1:' "$out" && fail "an import inside the module was reported"
grep -q 'imports: 6 statements checked' "$out" || fail "the summary did not count the statements"

# Tests, main and the shared core may import anything; they are named in ignores.
git -C "$dir" checkout -q -f -b ignored main
printf 'from app.orders.models import Model\nfrom app.payments.models import Model as P\n' > "$dir/tests/test_orders.py"
printf 'from app.orders.routes import router\nfrom app.payments.routes import router as r\n' > "$dir/app/main.py"
git -C "$dir" commit -q -a -m ignored
expect_exit 0 --base main
grep -q API01 "$out" && fail "an ignored importer was judged"

# The old violation of app/legacy/routes.py stays quiet until its line is edited; --legacy lists it.
git -C "$dir" checkout -q -f -b oldapi main
printf 'from app.orders.models import Model\nrouter = 1\n' > "$dir/app/legacy/routes.py"
git -C "$dir" commit -q -a -m touch
expect_exit 0 --base main
grep -q API01 "$out" && fail "an untouched old boundary violation failed the check"
expect_exit 0 --base main --legacy
grep -q '^legacy: app/legacy/routes.py:1:1: API01 imports app/orders/models.py, outside the public API of app/orders/' "$out" || fail "--legacy did not list the old boundary violation"

# An opt-out suppresses one finding, and the JSON report names the rule, the statement and the full text.
git -C "$dir" checkout -q -f -b apioptout main
printf 'from app.payments.models import Model  # june: ignore[API01] the model is shared on purpose\n' > "$dir/app/orders/routes.py"
git -C "$dir" commit -q -a -m optout
expect_exit 0 --base main
grep -q 'opt-out: the model is shared on purpose' "$out" || fail "the boundary opt-out was not reported"
git -C "$dir" checkout -q -f -b apijson main
printf 'from app.payments import models, routes\n' > "$dir/app/orders/routes.py"
git -C "$dir" commit -q -a -m json
expect_exit 1 --base main --format json
jq -e '
	[.diagnostics[] | select(.kind == "finding")] as $f |
	($f | length) == 1 and $f[0].rule == "API01" and $f[0].file == "app/orders/routes.py" and $f[0].line == 1 and
	($f[0].message | startswith("imports app/payments/models.py, app/payments/routes.py, outside the public API of app/payments/ (__init__.py, service.py). "))
' "$out" > /dev/null || fail "the boundary JSON report is wrong"

# A src layout: absolute imports resolve only under a root, which is configured and never guessed.
src=$(mktemp -d)
trap 'rm -rf "$dir" "$out" "$src"' EXIT
git -C "$src" init -q -b main
git -C "$src" config user.name june
git -C "$src" config user.email june@example.com
git -C "$src" config commit.gpgsign false
mkdir -p "$src/.june/rules/rule-tests" "$src/src/app/domain" "$src/src/app/infra"
cat > "$src/.june/rules/DOM01.yml" <<'RULE'
id: DOM01
kind: imports
severity: error
message: "Domain must not import infra. Fix: depend on a protocol that infra implements."
from: src/app/domain/**
forbid: [src/app/infra/]
RULE
cat > "$src/.june/rules/rule-tests/DOM01-test.yml" <<'TEST'
id: DOM01
valid:
  - files: {src/app/domain/model.py: "x = 1"}
invalid:
  - files: {src/app/domain/model.py: "from ..infra import db", src/app/infra/db.py: ""}
TEST
: > "$src/src/app/__init__.py"
: > "$src/src/app/domain/__init__.py"
printf 'x = 1\n' > "$src/src/app/domain/model.py"
: > "$src/src/app/infra/__init__.py"
printf 'x = 1\n' > "$src/src/app/infra/db.py"
git -C "$src" add -A
git -C "$src" commit -q -m base
git -C "$src" checkout -q -b topic
printf 'from app.infra import db\n' > "$src/src/app/domain/model.py"
git -C "$src" commit -q -a -m domain

src_exit() {
	want=$1
	shift
	status=0
	(cd "$src" && "$june" "$@") > "$out" 2>&1 || status=$?
	cat "$out"
	[ "$status" = "$want" ] || fail "june $*: exit $status, want $want"
}

# Without roots nothing resolves; the notice says where the import would resolve, and the exit stays 0.
src_exit 0 --base main
grep -q '^src/app/domain/model.py:1:1: june/imports 1 import resolves to nothing, but would under src, which is not in roots\.' "$out" || fail "the missing root was not named"
# A root that holds nothing is a notice too.
printf 'roots: [srcs]\n' > "$src/.june/config.yml"
src_exit 0 --base main
grep -q 'june/imports roots names srcs, which holds no file in the repository' "$out" || fail "the empty root was not named"
# The right root makes the import an edge, and the finding fails.
printf 'roots: [src]\n' > "$src/.june/config.yml"
src_exit 1 --base main
grep -q '^src/app/domain/model.py:1:1: DOM01 imports src/app/infra/db.py\.' "$out" || fail "the absolute import was not resolved under the root"
grep -q 'june/imports' "$out" && fail "a notice was printed with the right root"

# Import cycles: the nodes are the modules, and the whole graph is read when the change touches an import or a path.
cyc=$(mktemp -d)
trap 'rm -rf "$dir" "$out" "$src" "$cyc"' EXIT
git -C "$cyc" init -q -b main
git -C "$cyc" config user.name june
git -C "$cyc" config user.email june@example.com
git -C "$cyc" config commit.gpgsign false
mkdir -p "$cyc/.june"
cp -R "$here/cycles" "$cyc/.june/rules"
mkdir -p "$cyc/app/core" "$cyc/app/orders" "$cyc/app/payments" "$cyc/app/billing" "$cyc/app/shared" "$cyc/tests"
: > "$cyc/app/__init__.py"
: > "$cyc/app/core/__init__.py"
printf 'from app.orders import routes\n' > "$cyc/app/main.py"
printf 'from app.orders import service\n' > "$cyc/tests/test_orders.py"
for m in orders payments billing; do
	: > "$cyc/app/$m/__init__.py"
	printf 'router = object()\n' > "$cyc/app/$m/routes.py"
	printf 'class Model: pass\n' > "$cyc/app/$m/models.py"
	printf 'from .models import Model\n' > "$cyc/app/$m/service.py"
done
: > "$cyc/app/shared/__init__.py"
printf 'from app.orders import models\n' > "$cyc/app/shared/helpers.py"
git -C "$cyc" add -A
git -C "$cyc" commit -q -m base
base=$(git -C "$cyc" rev-parse HEAD)

cyc_exit() {
	want=$1
	shift
	status=0
	(cd "$cyc" && "$june" "$@") > "$out" 2>&1 || status=$?
	cat "$out"
	[ "$status" = "$want" ] || fail "june $*: exit $status, want $want"
}

(cd "$cyc" && "$june" verify) > "$out" 2>&1 || { cat "$out"; fail "the cycles rule examples did not verify"; }
grep -q 'verified 1 rule, 5 examples' "$out" || fail "verify did not count the cycles rule and its examples"

# The statement that closes a circle of two modules fails, on both sides, with the circle in the finding.
git -C "$cyc" checkout -q -b circle
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
printf 'from app.orders import routes\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m circle
cyc_exit 1 --base main
grep -q '^app/orders/service.py:1:1: CYC01 import cycle app/orders -> app/payments -> app/orders\. Modules must not import each other in a circle\.' "$out" || fail "the first side of the circle was not reported"
grep -q '^app/payments/service.py:1:1: CYC01 import cycle app/payments -> app/orders -> app/payments\.' "$out" || fail "the second side of the circle was not reported"
grep -q 'note: A circle makes the import order matter' "$out" || fail "the note was not printed"
grep -q 'cycles: [0-9]* files in the import graph' "$out" || fail "the summary did not say the graph was read"

# A circle of three modules fails on the statement that closes it.
git -C "$cyc" checkout -q -f -b three main
printf 'from app.orders import models\n' > "$cyc/app/billing/service.py"
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
printf 'from app.billing import service\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m three
cyc_exit 1 --base main
grep -q '^app/orders/service.py:1:1: CYC01 import cycle app/orders -> app/payments -> app/billing -> app/orders\.' "$out" || fail "the circle of three was not reported"

# Imports that run only inside a function, or under TYPE_CHECKING, are no edges.
git -C "$cyc" checkout -q -f -b local main
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
printf 'from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    from app.orders import routes\n\n\ndef f():\n    from app.orders import models\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m local
cyc_exit 0 --base main
grep -q CYC01 "$out" && fail "a skipped import closed a circle"

# The shared core and the tests are ignored: orders -> core -> orders is no circle.
git -C "$cyc" checkout -q -f -b core main
printf 'from app.core import db\n' > "$cyc/app/orders/service.py"
printf 'from app.orders import service\n' > "$cyc/app/core/db.py"
git -C "$cyc" add -A
git -C "$cyc" commit -q -m core
cyc_exit 0 --base main

# A move closes a circle on a line nobody touched: shared imports orders, and in payments the same line makes a circle.
git -C "$cyc" checkout -q -f -b move main
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
git -C "$cyc" commit -q -a -m "orders imports payments"
git -C "$cyc" branch -f main HEAD
git -C "$cyc" mv app/shared/helpers.py app/payments/helpers.py
git -C "$cyc" commit -q -m move
cyc_exit 1 --base main
grep -q '^app/payments/helpers.py:1:1: CYC01 import cycle app/payments -> app/orders -> app/payments\.' "$out" || fail "the moved file was not judged under its new module"

# An old circle stays quiet until someone adds to it; --legacy lists it, and a second statement into it fails.
git -C "$cyc" checkout -q -f -b old main
printf 'from app.orders import models\n\nx = 1\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m "an old circle"
git -C "$cyc" branch -f main HEAD
printf 'from app.orders import models\n\nx = 2\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m "edit a line of the circle"
cyc_exit 0 --base main
grep -q CYC01 "$out" && fail "an untouched old circle failed the check"
cyc_exit 0 --base main --legacy
grep -q '^legacy: app/payments/service.py:1:1: CYC01 import cycle app/payments -> app/orders -> app/payments' "$out" || fail "--legacy did not list the old circle"
git -C "$cyc" checkout -q -f -b second old
git -C "$cyc" branch -f main HEAD
printf 'from app.payments import routes\n' > "$cyc/app/orders/routes.py"
git -C "$cyc" commit -q -a -m "a second edge into the circle"
cyc_exit 1 --base main
grep -q '^app/orders/routes.py:1:1: CYC01 import cycle app/orders -> app/payments -> app/orders\.' "$out" || fail "a second edge into an old circle was not reported"

git -C "$cyc" branch -f main "$base"
# A staged run reads the index, not the worktree: the circle is closed in the index although the worktree drops it.
git -C "$cyc" checkout -q -f -b staged main
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
git -C "$cyc" commit -q -a -m "orders imports payments"
git -C "$cyc" branch -f main HEAD
printf 'from app.orders import models\n' > "$cyc/app/payments/service.py"
git -C "$cyc" add app/payments/service.py
printf 'x = 1\n' > "$cyc/app/orders/service.py"
status=0
# Runner CI bases and inherited hook ranges must not override this staged invocation.
(cd "$cyc" && env -u GITHUB_ACTIONS -u GITLAB_CI -u PRE_COMMIT_FROM_REF -u PRE_COMMIT_TO_REF PRE_COMMIT=1 "$june") > "$out" 2>&1 || status=$?
cat "$out"
[ "$status" = 1 ] || fail "the staged run did not read the index: exit $status, want 1"
grep -q '^app/payments/service.py:1:1: CYC01 import cycle app/payments -> app/orders -> app/payments\.' "$out" || fail "the staged run did not report the circle"

git -C "$cyc" branch -f main "$base"
# An opt-out on the statement suppresses its finding; the other statement still fails.
git -C "$cyc" checkout -q -f -b optout main
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
git -C "$cyc" commit -q -a -m "orders imports payments"
git -C "$cyc" branch -f main HEAD
printf 'from app.orders import models  # june: ignore[CYC01] broken in the next change\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m optout
cyc_exit 0 --base main
grep -q 'opt-out: broken in the next change' "$out" || fail "the opt-out was not reported"

# The JSON report names the rule, the file, the statement and the circle.
git -C "$cyc" branch -f main "$base"
git -C "$cyc" checkout -q -f -b json main
printf 'from app.payments import service\n' > "$cyc/app/orders/service.py"
git -C "$cyc" commit -q -a -m "orders imports payments"
git -C "$cyc" branch -f main HEAD
printf 'from app.orders import models\n' > "$cyc/app/payments/service.py"
git -C "$cyc" commit -q -a -m json
cyc_exit 1 --base main --format json
jq -e '
	[.diagnostics[] | select(.kind == "finding")] as $f |
	($f | length) == 1 and $f[0].rule == "CYC01" and $f[0].file == "app/payments/service.py" and $f[0].line == 1 and $f[0].column == 1 and
	($f[0].message | startswith("import cycle app/payments -> app/orders -> app/payments. "))
' "$out" > /dev/null || fail "the cycles JSON report is wrong"

echo "imports.sh: ok"
