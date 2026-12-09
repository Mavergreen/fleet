#!/bin/sh
# platform: host-agnostic
set -eu

get_x()
{
  # spec: internal/drift/drift_test.go get x, for foxtrot
  url="$1"
  out="$2"
  # spec: internal/drift/drift_test.go fetch it
  curl -fsSL -o "$out.tmp" "$url"
  [ -s "$out.tmp" ] || return 1
  [ -z "${3:-}" ] || get_x "$3" "$out.2"
  mv "$out.tmp" "$out"
}
