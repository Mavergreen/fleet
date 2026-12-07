#!/bin/sh
# platform: host-agnostic
#   usage: family-dry-run.sh [--rule NAME]... [--old SHIPYARD_DIR]
#          Runs mavergreen-fleet check (MAVERGREEN_FLEET, default the one on PATH) over every unarchived
#          Mavergreen repo, cloned or fast-forwarded into $FLEET_DRY_RUN_CACHE (default
#          ~/.cache/fleet-dry-run)/<repo>. With --old, also runs SHIPYARD_DIR's
#          scripts/check-family-conventions.sh in the same repo. Prints one TSV row per repo:
#          repo, rules (comma-joined, or "all"), new (pass|fail), old (pass|fail|n/a), first finding.
#          FLEET_DRY_RUN_REPOS ("name=url ...") replaces the org's repo list, so nothing asks gh.
#          Exit 1 when a row's new and old differ, or, with no --old, when any repo fails; 2 on usage.
set -eu
usage() { echo "usage: family-dry-run.sh [--rule NAME]... [--old SHIPYARD_DIR]" >&2; exit 2; }
fleet="${MAVERGREEN_FLEET:-mavergreen-fleet}"
cache="${FLEET_DRY_RUN_CACHE:-$HOME/.cache/fleet-dry-run}"
rules=""; label=""; old=""
while [ $# -gt 0 ]; do
  case "$1" in
    --rule) [ $# -ge 2 ] && [ -n "$2" ] || usage; rules="$rules --rule $2"; label="${label:+$label,}$2"; shift 2 ;;
    --old) [ $# -ge 2 ] && [ -f "$2/scripts/check-family-conventions.sh" ] || usage; old="$(cd "$2" && pwd)"; shift 2 ;;
    *) usage ;;
  esac
done
repos="${FLEET_DRY_RUN_REPOS:-}"
if [ -z "$repos" ]; then
  repos="$(gh repo list Mavergreen --no-archived --limit 500 --json name,url -q '.[] | "\(.name)=\(.url)"')" ||
    { echo "family-dry-run: could not list Mavergreen's repos" >&2; exit 1; }
fi
mkdir -p "$cache"
status=0
for entry in $repos; do
  name="${entry%%=*}"; url="${entry#*=}"; d="$cache/$name"
  if [ -d "$d/.git" ]; then
    git -C "$d" pull -q --ff-only </dev/null || { echo "family-dry-run: could not fast-forward $d" >&2; status=1; continue; }
  else
    git clone -q --filter=blob:none "$url" "$d" </dev/null || { echo "family-dry-run: could not clone $url" >&2; status=1; continue; }
  fi
  new=pass
  # shellcheck disable=SC2086  # rules is a deliberate word-split list of --rule NAME pairs
  out="$("$fleet" check $rules "$d" 2>&1 </dev/null)" || new=fail
  first=""; [ "$new" = pass ] || first="$(printf '%s\n' "$out" | head -n 1)"
  o=n/a
  if [ -n "$old" ]; then
    o=pass; (cd "$d" && sh "$old/scripts/check-family-conventions.sh" >/dev/null 2>&1 </dev/null) || o=fail
    [ "$o" = "$new" ] || status=1
  else
    [ "$new" = pass ] || status=1
  fi
  printf '%s\t%s\t%s\t%s\t%s\n' "$name" "${label:-all}" "$new" "$o" "$first"
done
exit "$status"
