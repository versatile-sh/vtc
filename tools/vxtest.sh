#!/usr/bin/env bash
# Builds vxtest from the vxc commit in VXTEST_REV once, caches it by revision and prints its path.
set -euo pipefail

rev="${VXTEST_REV:?VXTEST_REV is not set}"
dir="${XDG_CACHE_HOME:-$HOME/.cache}/vtc/vxtest/$rev"
bin="$dir/vxtest"

if [ ! -x "$bin" ]; then
  mkdir -p "$dir"
  src="$(mktemp -d "$dir/src.XXXXXX")"
  trap 'rm -rf "$src"' EXIT
  git -C "$src" init -q
  git -C "$src" fetch -q --depth 1 https://github.com/versatile-sh/vxc "$rev"
  git -C "$src" checkout -q FETCH_HEAD
  (cd "$src/test" && env -u GOFLAGS go build -trimpath -o "$dir/vxtest.$$" ./cmd/vxtest)
  mv -f "$dir/vxtest.$$" "$bin"
  rm -rf "$src"
  trap - EXIT
fi

printf '%s\n' "$bin"
