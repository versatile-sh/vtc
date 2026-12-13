#!/usr/bin/env bash
set -euo pipefail

base=${1:?usage: actionlint-new.sh <base-ref>}
cd "$(git rev-parse --show-toplevel)"

keys() {
  (cd "$1" && actionlint -format "{{range \$e := .}}{{\$e.Filepath}}: {{\$e.Kind}}: {{\$e.Message}}\\n{{end}}" || true) | sort -u
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/base/.git"
git archive "$base" .github | tar -x -C "$tmp/base"

keys "$tmp/base" >"$tmp/before"
keys . >"$tmp/after"
new=$(comm -13 "$tmp/before" "$tmp/after")
[ -z "$new" ] || { echo "new actionlint findings:" >&2; echo "$new" >&2; exit 1; }
echo "no new actionlint findings"
