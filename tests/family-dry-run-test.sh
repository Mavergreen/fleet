#!/bin/sh
# platform: host-agnostic
# spec: .superpowers/plans/2026-12-07-fast-enforcement.md Task 6 -- the dry run prints one TSV row per repo
#       (repo, rules, new, old, first finding) and exits 1 when fleet check and the old shell gate disagree.
#       Two local fixture repos stand in for the org (FLEET_DRY_RUN_REPOS), and stubs stand in for both checks.
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d "${TMPDIR:-/tmp}/family-dry-run-test.XXXXXX")"
trap 'rm -rf "$T"' EXIT
fails=0
fail() { echo "FAIL: $*"; fails=$((fails + 1)); }
mkrepo() {  # mkrepo NAME [FILE...]: a git repo holding the named marker files
  mkdir -p "$T/src/$1"; (cd "$T/src/$1" && git init -q && shift && for f in README "$@"; do : > "$f"; done &&
    git add . && git -c user.name=t -c user.email=t@example.invalid commit -qm init)
}
mkrepo good || exit 1
mkrepo bad BAD OLDBAD || exit 1
mkdir -p "$T/bin" "$T/old/scripts"
cat > "$T/bin/mavergreen-fleet" <<'EOF'
#!/bin/sh
[ "$1" = check ] || exit 2
shift; while [ "$1" = --rule ]; do echo "$2" >> "$STUB_LOG"; shift 2; done
[ -e "$1/BAD" ] || exit 0
echo ".github/workflows/release.yml:7: no-tag-trigger: a planted finding"; echo "second finding"; exit 1
EOF
printf '#!/bin/sh\n[ -e OLDBAD ] && { echo "check-family-conventions: old says no" >&2; exit 1; }\nexit 0\n' > "$T/old/scripts/check-family-conventions.sh"
chmod +x "$T/bin/mavergreen-fleet"
FLEET_DRY_RUN_REPOS="good=$T/src/good bad=$T/src/bad"; FLEET_DRY_RUN_CACHE="$T/cache"
MAVERGREEN_FLEET="$T/bin/mavergreen-fleet"; STUB_LOG="$T/rules"
export FLEET_DRY_RUN_REPOS FLEET_DRY_RUN_CACHE MAVERGREEN_FLEET STUB_LOG
dry() { rc=0; sh "$here/../scripts/family-dry-run.sh" "$@" > "$T/out" 2> "$T/err" || rc=$?; }

dry --rule no-tag-trigger --old "$T/old"
[ "$rc" -eq 0 ] || { fail "agreeing checks must exit 0, got $rc"; cat "$T/err"; }
printf 'good\tno-tag-trigger\tpass\tpass\t\nbad\tno-tag-trigger\tfail\tfail\t.github/workflows/release.yml:7: no-tag-trigger: a planted finding\n' > "$T/want"
cmp -s "$T/out" "$T/want" || { fail "TSV rows differ:"; diff "$T/want" "$T/out" || :; }
[ "$(cat "$T/rules")" = "no-tag-trigger
no-tag-trigger" ] || fail "--rule must reach fleet check for every repo: $(cat "$T/rules" | tr '\n' ' ')"
[ -d "$T/cache/good/.git" ] || fail "each repo is cloned into the cache"

(cd "$T/src/good" && : > OLDBAD && git add OLDBAD && git -c user.name=t -c user.email=t@example.invalid commit -qm old) || exit 1
dry --old "$T/old"
[ "$rc" -eq 1 ] || fail "a disagreement must exit 1, got $rc"
grep -q "^good	all	pass	fail	" "$T/out" || fail "the cache is fast-forwarded and the disagreeing row reads new pass, old fail: $(cat "$T/out")"

dry
[ "$rc" -eq 1 ] || fail "with no --old, any finding exits 1, got $rc"
grep -q "^good	all	pass	n/a	$" "$T/out" || fail "with no --old the old column is n/a: $(cat "$T/out")"

rc=0; sh "$here/../scripts/family-dry-run.sh" --rule 2>/dev/null || rc=$?
[ "$rc" -eq 2 ] || fail "--rule with no name is a usage error, got $rc"

[ "$fails" -eq 0 ] || exit 1
echo "PASS: family-dry-run"
