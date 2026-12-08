#!/usr/bin/env bash
# usage: run.sh <fixtures-dir> <vtc-bin> <n-small> <n-large> <out.tsv> [<base-vtc-bin>]; interleaved microsecond-resolution measurements.
# With a base binary every vtc case also runs it in the same repetition, so the delta between the two is not runner noise.
set -uo pipefail
D=$1 VTC=$2 N=$3 NLARGE=$4 OUT=$5 BASE=${6:-}
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
export GOFLAGS=
: > "$OUT"

timed() {
  python3 -I "$HERE/measure.py" "$@"
}

yml() {
  local mode=$1 flags=$2 shards=${3:-4}
  {
    printf 'version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test %s ./...\n' "$flags"
    if [ "$mode" = split ]; then
      printf '        split:\n          by: gotest\n          shards: %s\n          tests: true\n' "$shards"
      if [ -n "$flags" ]; then printf '          flags: "%s"\n' "$flags"; fi
    fi
  } > shinsoku.yml
}

reset() {
  rm -rf .shinsoku/runs .shinsoku/cache .shinsoku/shards .shinsoku/plan.json
}

combine() {
  awk -f "$HERE/combine.awk"
}

report() {
  local fixture=$1 scenario=$2 tool=$3 rep=$4 line=$5 w c r rc
  read -r w c r rc <<< "$line"
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$fixture" "$scenario" "$tool" "$rep" "$w" "$c" "$r" "$rc" >> "$OUT"
}

cold() {
  rm -rf "${XDG_CACHE_HOME:-$HOME/.cache}/shinsoku/testbin"
}

variants() {
  if [ -n "$BASE" ]; then printf 'main %s\n' "$BASE"; fi
  printf 'PR %s\n' "$VTC"
}

single_off() {
  local rep=$1 fixture=$2 label bin base
  base=$(timed go test -count=1 ./...)
  report "$fixture" "single machine, cache off, split k=4, cold" "go test" "$rep" "$base"
  report "$fixture" "single machine, cache off, split k=4, warm" "go test" "$rep" "$base"
  report "$fixture" "single machine, cache off, unsplit" "go test" "$rep" "$base"
  while read -r label bin; do
    yml split "-count=1" 4; reset; cold
    report "$fixture" "single machine, cache off, split k=4, cold" "$label" "$rep" "$(timed "$bin" run --all)"
    reset; "$bin" run --all >/dev/null 2>&1
    reset
    report "$fixture" "single machine, cache off, split k=4, warm" "$label" "$rep" "$(timed "$bin" run --all)"
    yml unsplit "-count=1"; reset
    report "$fixture" "single machine, cache off, unsplit" "$label" "$rep" "$(timed "$bin" run --all)"
  done < <(variants)
}

single_cached() {
  local rep=$1 fixture=$2
  go test ./... >/dev/null 2>&1
  report "$fixture" "single machine, nothing changed" "go test" "$rep" "$(timed go test ./...)"
  yml unsplit ""; reset; "$VTC" run >/dev/null 2>&1
  report "$fixture" "single machine, nothing changed" "vtc unsplit" "$rep" "$(timed "$VTC" run)"
  if [ -n "$BASE" ]; then
    reset; "$BASE" run >/dev/null 2>&1
    report "$fixture" "single machine, nothing changed" "main unsplit" "$rep" "$(timed "$BASE" run)"
  fi
  yml split "" 4; reset; "$VTC" run >/dev/null 2>&1
  report "$fixture" "single machine, nothing changed" "vtc split k=4" "$rep" "$(timed "$VTC" run)"
  if [ -n "$BASE" ]; then
    reset; "$BASE" run >/dev/null 2>&1
    report "$fixture" "single machine, nothing changed" "main split k=4" "$rep" "$(timed "$BASE" run)"
  fi
}

trusted_setup() {
  local fixture=$1 bin=$2 tag=$3 src dst file
  src=$D/$fixture dst=$D/$fixture-trusted-$tag
  rm -rf "$dst"; cp -a "$src" "$dst"; cd "$dst" || return 1
  printf 'version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: test\n        run: go test ./...\n        select: gotest\n        split:\n          by: gotest\n          shards: 4\n          tests: true\n' > shinsoku.yml
  git add shinsoku.yml
  git -c user.email=bench@example.invalid -c user.name=bench commit -qm trusted
  go test ./... >/dev/null 2>&1
  reset; rm -rf .shinsoku/passed .shinsoku/shadow
  "$bin" run >/dev/null 2>&1
  file=$(git ls-files '*.go' | grep -v _test | head -n 1)
  printf '\nvar _ = 1\n' >> "$file"
  "$bin" shadow --base HEAD >/dev/null 2>&1
  git checkout -q -- "$file"
  "$bin" run >/dev/null 2>&1
  if "$bin" run 2>&1 | grep -E 'NOTHING AFFECTED|nothing changed since the last pass' | sed "s/^/$fixture ($tag): /" >&2; [ "${PIPESTATUS[1]}" = 0 ]; then TRUSTED[$fixture-$tag]=1; else echo "trust not earned on $fixture ($tag)" >&2; fi
  cd "$D/$fixture" || return 1
}

trusted_cached() {
  local rep=$1 fixture=$2
  [ "${TRUSTED[$fixture-pr]:-}" = 1 ] || return 0
  cd "$D/$fixture-trusted-pr" || return 1
  report "$fixture" "single machine, nothing changed, trusted" "go test" "$rep" "$(timed go test ./...)"
  report "$fixture" "single machine, nothing changed, trusted" "vtc trusted" "$rep" "$(timed "$VTC" run)"
  if [ "${TRUSTED[$fixture-main]:-}" = 1 ]; then
    cd "$D/$fixture-trusted-main" || return 1
    report "$fixture" "single machine, nothing changed, trusted" "main trusted" "$rep" "$(timed "$BASE" run)"
  fi
  cd "$D/$fixture" || return 1
}

shard_run() {
  local bin=$1 k=$2 i times=() parts
  yml split "-count=1" "$k"
  if [ -f .shinsoku/times.json ]; then times=(--times .shinsoku/times.json); fi
  parts=$(timed "$bin" plan test --shards "$k" --out .shinsoku/plan.json "${times[@]}")
  for ((i = 0; i < k; i++)); do
    parts+=$'\n'$(timed "$bin" test --shard "$i" --plan .shinsoku/plan.json)
  done
  combine <<< "$parts"
}

shards() {
  local rep=$1 fixture=$2 k=$3 label bin
  while read -r label bin; do
    reset; cold
    report "$fixture" "CI shards sequential, k=$k, cold" "$label" "$rep" "$(shard_run "$bin" "$k")"
    reset; shard_run "$bin" "$k" >/dev/null
    reset
    report "$fixture" "CI shards sequential, k=$k, warm" "$label" "$rep" "$(shard_run "$bin" "$k")"
  done < <(variants)
}

warm_shards() {
  local k=$1 i
  yml split "-count=1" "$k"
  reset
  "$VTC" plan test --shards "$k" --out .shinsoku/plan.json >/dev/null 2>&1
  for ((i = 0; i < k; i++)); do "$VTC" test --shard "$i" --plan .shinsoku/plan.json >/dev/null 2>&1; done
  "$VTC" times merge .shinsoku/shards/* --out .shinsoku/times.json >/dev/null 2>&1
}

declare -A TRUSTED
for fixture in echo cobra synth; do
  (cd "$D/$fixture" && go test -count=1 ./... >/dev/null 2>&1)
  trusted_setup "$fixture" "$VTC" pr
  if [ -n "$BASE" ]; then trusted_setup "$fixture" "$BASE" main; fi
done

for rep in $(seq 1 "$N"); do
  for fixture in echo cobra synth; do
    cd "$D/$fixture" || exit 1
    if [ "$rep" = 1 ]; then
      warm_shards 4
      warm_shards 8
    fi
    single_cached "$rep" "$fixture"
    trusted_cached "$rep" "$fixture"
    if [ "$fixture" = synth ] && [ "$rep" -gt "$NLARGE" ]; then continue; fi
    single_off "$rep" "$fixture"
    base=$(timed go test -count=1 ./...)
    for k in 4 8; do
      report "$fixture" "CI shards sequential, k=$k, cold" "go test" "$rep" "$base"
      report "$fixture" "CI shards sequential, k=$k, warm" "go test" "$rep" "$base"
      shards "$rep" "$fixture" "$k"
    done
  done
done
