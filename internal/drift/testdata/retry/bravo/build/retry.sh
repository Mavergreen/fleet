#!/bin/sh
# platform: host-agnostic
# spec: internal/drift/drift_test.go usage: retry.sh CMD...
# spec: internal/drift/drift_test.go tries three times
n=0
until "$@"; do

  # spec: internal/drift/drift_test.go count
  n=$((n+1))
  [ $n -lt 3 ] || exit 1
done
