#!/bin/sh
# platform: host-agnostic
n=0
until "$@"; do
  n=$((n+1))
  [ $n -lt 4 ] || exit 1
done
