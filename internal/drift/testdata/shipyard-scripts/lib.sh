#!/bin/sh
# platform: host-agnostic
e_x() {
  [ -n "$1" ] || return 1
  for f in "$@"; do
    [ -f "$f" ] || continue
    shasum -a 256 "$f"
  done | sort
}
