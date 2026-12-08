#!/usr/bin/env bash
# Builds vxlint from the vxc commit in VXLINT_REV once, caches it by revision and runs it.
set -euo pipefail

rev="${VXLINT_REV:?VXLINT_REV is not set}"
dir="${XDG_CACHE_HOME:-$HOME/.cache}/vtc/vxlint/$rev"
bin="$dir/vxlint"

if [ ! -x "$bin" ]; then
  mkdir -p "$dir"
  src="$(mktemp -d "$dir/src.XXXXXX")"
  trap 'rm -rf "$src"' EXIT
  git -C "$src" init -q
  git -C "$src" fetch -q --depth 1 https://github.com/versatile-sh/vxc "$rev"
  git -C "$src" checkout -q FETCH_HEAD
  (cd "$src" && env -u GOFLAGS go build -o "$dir/vxlint.$$" ./lint/cmd/vxlint)
  mv -f "$dir/vxlint.$$" "$bin"
  rm -rf "$src"
  trap - EXIT
fi

exec "$bin" "$@"
