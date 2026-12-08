#!/bin/sh
# platform: host-agnostic
#   usage: time-check.sh BIN DIR...
#          Runs BIN check DIR five times for each DIR and prints "DIR median_seconds", the
#          median of /usr/bin/time -p's real time. Exit 2 on usage, 1 when a run cannot be timed.
set -eu
[ $# -ge 2 ] || { echo "usage: time-check.sh BIN DIR..." >&2; exit 2; }
bin="$1"; shift
tmp="$(mktemp -d "${TMPDIR:-/tmp}/time-check.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
for dir in "$@"; do
  : > "$tmp/times"
  for _ in 1 2 3 4 5; do
    /usr/bin/time -p "$bin" check "$dir" > /dev/null 2> "$tmp/err" || true
    awk '$1 == "real" { print $2; found = 1 } END { exit !found }' "$tmp/err" >> "$tmp/times" \
      || { echo "time-check: could not time $bin check $dir" >&2; cat "$tmp/err" >&2; exit 1; }
  done
  printf '%s %s\n' "$dir" "$(sort -n "$tmp/times" | sed -n 3p)"
done
