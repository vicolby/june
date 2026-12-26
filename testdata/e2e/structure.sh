#!/bin/sh
# End to end check of structure rules with the real june binary on a fastapi-style repository.
#
#   structure.sh   verify the rules, then judge three changes against main: a new module that misses
#                  service.py fails, an old module that misses files and is not touched does not, and
#                  a deleted required file fails. The same deletion is judged from a supplied list. A forbidden
#                  name is judged per added path: a new utils.py fails, an old one never does.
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

# main: one complete module, and an old module that already breaks the layout and holds a utils.py.
mkdir -p "$dir/app/orders" "$dir/tests/orders" "$dir/app/legacy_billing"
: > "$dir/app/legacy_billing/utils.py"
: > "$dir/app/main.py"
for f in routes schemas service; do : > "$dir/app/orders/$f.py"; done
: > "$dir/tests/orders/test_service.py"
: > "$dir/app/legacy_billing/routes.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m base

expect_exit 0 verify
grep -q 'verified 3 rules, 9 examples' "$out" || fail "verify did not count the structure rules and examples"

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

# A new utils.py fails, at any depth and at the repository root, and is reported on the added path.
git -C "$dir" checkout -q -f -b new-utils main
: > "$dir/app/orders/utils.py"
: > "$dir/utils.py"
git -C "$dir" add -A
git -C "$dir" commit -q -m utils
expect_exit 1 --base main
grep -q '^app/orders/utils.py:1:1: NOUTILS forbidden app/orders/utils.py\.' "$out" || fail "the new nested utils.py was not reported"
grep -q '^utils.py:1:1: NOUTILS forbidden utils.py\.' "$out" || fail "the new root utils.py was not reported"
grep -q 'legacy_billing' "$out" && fail "the old utils.py was reported"
grep -q LAYOUT "$out" && fail "a layout rule reported on a change that only adds utils.py"

# An old utils.py never fails, even when its module is touched. --legacy lists it as information only.
git -C "$dir" checkout -q -f -b old-utils main
echo 'x = 1' >> "$dir/app/legacy_billing/utils.py"
git -C "$dir" commit -q -a -m edit
expect_exit 0 --base main
grep -q NOUTILS "$out" && fail "an old utils.py was reported"
expect_exit 0 --base main --legacy
grep -q '^legacy: app/legacy_billing/utils.py:1:1: NOUTILS forbidden app/legacy_billing/utils.py' "$out" || fail "--legacy did not list the old utils.py"

# The same finding from a supplied list.
printf 'app/orders/utils.py:added\n' > "$dir/changed.txt"
: > "$dir/app/orders/utils.py"
expect_exit 1 --changed-lines changed.txt
grep -q '^app/orders/utils.py:1:1: NOUTILS forbidden app/orders/utils.py\.' "$out" || fail "the supplied utils.py was not reported"

echo "structure.sh: ok"
