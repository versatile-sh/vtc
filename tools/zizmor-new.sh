#!/usr/bin/env bash
set -euo pipefail

base=${1:?usage: zizmor-new.sh <base-ref>}
cd "$(git rev-parse --show-toplevel)"

keys() {
  zizmor --offline --min-severity medium --format json --no-exit-codes "$1" |
    jq -r '.[] | [.ident, (.locations[0].symbolic.key.Local.verbatim_path | split("/") | last), (.locations[0].symbolic.route.route | tostring)] | join(" ")' |
    sort -u
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/base"
git archive "$base" .github | tar -x -C "$tmp/base"

keys "$tmp/base/.github" >"$tmp/before"
keys .github >"$tmp/after"
new=$(comm -13 "$tmp/before" "$tmp/after")
[ -z "$new" ] || { echo "new zizmor findings:" >&2; echo "$new" >&2; exit 1; }
echo "no new zizmor findings"
