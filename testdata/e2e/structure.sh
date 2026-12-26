#!/bin/sh
# End to end check of structure rules with the real june binary on a fastapi-style repository.
#
#   structure.sh   verify the rules, then judge three changes against main: a new module that misses
#                  service.py fails, an old module that misses files and is not touched does not, and
#                  a deleted required file fails. The same deletion is judged from a supplied list.
#
# JUNE is the binary to run (default: june on PATH).
set -eu

june=${JUNE:-june}
here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
out="$dir.out"
trap 'rm -rf "$dir" "$out"' EXIT

fail() {
	echo "structure.sh: $*" >&2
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
cp -R "$here/structure" "$dir/.june/rules"

# main: one complete module, and an old module that already breaks the layout.
mkdir -p "$dir/app/orders" "$dir/tests/orders" "$dir/app/legacy_billing"
: > "$dir/app/main.py"
for f in routes schemas service; do : > "$dir/app/orders/$f.py"; done
: > "$dir/tests/orders/test_service.py"
: > "$dir/app/legacy_billing/routes.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m base

expect_exit 0 verify
grep -q 'verified 2 rules, 6 examples' "$out" || fail "verify did not count the structure rules and examples"

# A new module without service.py fails. The old module is not touched and stays quiet.
git -C "$dir" checkout -q -b new-module
mkdir -p "$dir/app/users" "$dir/tests/users"
: > "$dir/app/users/routes.py"
: > "$dir/app/users/schemas.py"
: > "$dir/tests/users/test_routes.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m users
expect_exit 1 --base main
grep -q '^app/users:1:1: LAYOUT01 missing app/users/service.py\.' "$out" || fail "the missing service.py was not reported on app/users"
grep -q legacy_billing "$out" && fail "an untouched old violation was reported"

# The same module with service.py passes, and --legacy lists the old violation as information only.
: > "$dir/app/users/service.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m service
expect_exit 0 --base main
grep -q legacy_billing "$out" && fail "an untouched old violation was reported"
expect_exit 0 --base main --legacy
grep -q '^legacy: app/legacy_billing:1:1: LAYOUT01 missing app/legacy_billing/service.py' "$out" || fail "--legacy did not list the old violation"

# Deleting a required file fails, as a branch from main and as a supplied list.
git -C "$dir" checkout -q -b delete-service main
git -C "$dir" rm -q app/orders/service.py
git -C "$dir" commit -q -m drop
expect_exit 1 --base main --format json
jq -e '
	[.diagnostics[] | select(.kind == "finding")] as $f |
	($f | length) == 1 and $f[0].rule == "LAYOUT01" and $f[0].file == "app/orders" and
	($f[0].message | startswith("missing app/orders/service.py."))
' "$out" > /dev/null || fail "the JSON report is wrong"

git -C "$dir" checkout -q -b list main
rm "$dir/app/orders/service.py"
printf 'app/orders/service.py:deleted\n' > "$dir/changed.txt"
expect_exit 1 --changed-lines changed.txt
grep -q '^app/orders:1:1: LAYOUT01 missing app/orders/service.py\.' "$out" || fail "the supplied deletion was not reported"
expect_exit 0 --changed-lines /dev/null

echo "structure.sh: ok"
