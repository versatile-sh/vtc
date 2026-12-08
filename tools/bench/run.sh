#!/usr/bin/env bash
# usage: run.sh <fixtures-dir> <n-small> <n-large> <out.tsv> <label=vtc-bin>...; interleaved microsecond-resolution measurements.
set -uo pipefail
D=$1 N=$2 NLARGE=$3 OUT=$4
shift 4
LABELS=() BINS=()
for v in "$@"; do
  LABELS+=("${v%%=*}")
  BINS+=("${v#*=}")
done
KEPT=${XDG_CACHE_HOME:-$HOME/.cache}/shinsoku/testbin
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
  awk '{ if (NR == 1) { pw = $1; pc = $2; pr = $3; rc = $4 } else { if ($1 > mw) mw = $1; sc += $2; if ($3 > mr) mr = $3; if ($4 > rc) rc = $4 } }
       END { if (pr > mr) mr = pr; printf "%.2f %.2f %.2f %d\n", pw + mw, pc + sc, mr, rc }'
}

report() {
  local fixture=$1 scenario=$2 tool=$3 rep=$4 line=$5 w c r rc
  read -r w c r rc <<< "$line"
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$fixture" "$scenario" "$tool" "$rep" "$w" "$c" "$r" "$rc" >> "$OUT"
}

cold() {
  rm -rf "$KEPT"
}

single_off() {
  local rep=$1 fixture=$2 v
  report "$fixture" "single machine, cache off, split k=4, cold" "go test" "$rep" "$(timed go test -count=1 ./...)"
  report "$fixture" "single machine, cache off, split k=4, warm" "go test" "$rep" "$(timed go test -count=1 ./...)"
  report "$fixture" "single machine, cache off, unsplit" "go test" "$rep" "$(timed go test -count=1 ./...)"
  for v in "${!LABELS[@]}"; do
    yml split "-count=1" 4; reset; cold
    report "$fixture" "single machine, cache off, split k=4, cold" "${LABELS[v]}" "$rep" "$(timed "${BINS[v]}" run --all)"
    reset
    report "$fixture" "single machine, cache off, split k=4, warm" "${LABELS[v]}" "$rep" "$(timed "${BINS[v]}" run --all)"
    yml unsplit "-count=1"; reset
    report "$fixture" "single machine, cache off, unsplit" "${LABELS[v]}" "$rep" "$(timed "${BINS[v]}" run --all)"
  done
}

single_cached() {
  local rep=$1 fixture=$2 v
  go test ./... >/dev/null 2>&1
  report "$fixture" "single machine, nothing changed" "go test" "$rep" "$(timed go test ./...)"
  for v in "${!LABELS[@]}"; do
    yml split "" 4; reset; "${BINS[v]}" run >/dev/null 2>&1
    report "$fixture" "single machine, nothing changed" "${LABELS[v]}" "$rep" "$(timed "${BINS[v]}" run)"
  done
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
  local rep=$1 fixture=$2 k=$3 v
  for v in "${!LABELS[@]}"; do
    reset; cold
    report "$fixture" "CI shards sequential, k=$k, cold" "${LABELS[v]}" "$rep" "$(shard_run "${BINS[v]}" "$k")"
    reset
    report "$fixture" "CI shards sequential, k=$k, warm" "${LABELS[v]}" "$rep" "$(shard_run "${BINS[v]}" "$k")"
  done
}

warm_shards() {
  local k=$1 i bin=${BINS[0]}
  yml split "-count=1" "$k"
  reset
  "$bin" plan test --shards "$k" --out .shinsoku/plan.json >/dev/null 2>&1
  for ((i = 0; i < k; i++)); do "$bin" test --shard "$i" --plan .shinsoku/plan.json >/dev/null 2>&1; done
  "$bin" times merge .shinsoku/shards/* --out .shinsoku/times.json >/dev/null 2>&1
}

for fixture in echo cobra synth; do
  (cd "$D/$fixture" && go test -count=1 ./... >/dev/null 2>&1)
done

for rep in $(seq 1 "$N"); do
  for fixture in echo cobra synth; do
    cd "$D/$fixture" || exit 1
    if [ "$rep" = 1 ]; then
      warm_shards 4
      warm_shards 8
    fi
    single_cached "$rep" "$fixture"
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
