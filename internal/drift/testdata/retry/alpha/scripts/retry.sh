#!/bin/sh
# platform: host-agnostic
# spec: internal/drift/drift_test.go retry a command
n=0

until "$@"; do
  n=$((n+1))
  [ $n -lt 3 ] || exit 1
done
