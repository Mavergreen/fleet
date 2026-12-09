#!/bin/sh
# platform: host-agnostic
fetch_x() {
  url="$1"
  out="$2"
  # spec: internal/drift/drift_test.go fetch it
  curl -fsSL -o "$out.tmp" "$url"
  [ -s "$out.tmp" ] || return 1
  [ -z "${3:-}" ] || fetch_x "$3" "$out.2"
  mv "$out.tmp" "$out"
}
fetch_x "$@"
