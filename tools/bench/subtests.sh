#!/usr/bin/env bash
set -euo pipefail

bin=$(realpath "$1")
out=$(realpath -m "$2")
shards=${3:-4}
work=$(mktemp -d)
mkdir -p "$out"

fixture() {
  local dir=$1 subtests=$2 shards=$3
  mkdir -p "$dir"
  printf 'module example.com/fx\n\ngo 1.22\n' >"$dir/go.mod"
  cat >"$dir/fx_test.go" <<'EOF'
package fx

import (
	"fmt"
	"testing"
	"time"
)

func table(t *testing.T, n int) {
	time.Sleep(300 * time.Millisecond)
	for i := 0; i < n; i++ {
		d := time.Duration(30+(i*37)%271) * time.Millisecond
		t.Run(fmt.Sprintf("case %03d", i), func(t *testing.T) {
			t.Parallel()
			time.Sleep(d)
			t.Run("nested", func(t *testing.T) {})
		})
	}
}

func TestAlpha(t *testing.T) { table(t, 600) }

func TestBeta(t *testing.T) { table(t, 600) }

func TestSmallOne(t *testing.T) { time.Sleep(200 * time.Millisecond) }

func TestSmallTwo(t *testing.T) { time.Sleep(200 * time.Millisecond) }

func TestSmallThree(t *testing.T) { time.Sleep(200 * time.Millisecond) }
EOF
  cat >"$dir/shinsoku.yml" <<EOF
version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -count=1 -timeout=0 ./...
        split:
          by: gotest
          shards: ${shards}
          tests: true
          subtests: ${subtests}
          flags: "-count=1 -timeout=0"
EOF
  printf '.shinsoku/\n' >"$dir/.gitignore"
  git -C "$dir" init -q
  git -C "$dir" -c user.name=bench -c user.email=bench@example.com add -A
  git -C "$dir" -c user.name=bench -c user.email=bench@example.com commit -q -m fixture
}

run_shards() {
  local dir=$1 label=$2
  "$bin" plan test --shards "$shards" --cwd "$dir" | tee "$out/$label-plan.txt"
  for i in $(seq 0 $((shards - 1))); do
    "$bin" test --shard "$i" --cwd "$dir"
  done
  "$bin" check "$dir/.shinsoku/plan.json" "$dir"/.shinsoku/shards/* --cwd "$dir" | tee "$out/$label-check.txt"
  for i in $(seq 0 $((shards - 1))); do
    jq -r '.wall_ms' "$dir/.shinsoku/shards/$i/record.json"
  done >"$out/$label-walls.txt"
}

leaves() {
  jq -r 'select(.Test != null and (.Action == "pass" or .Action == "fail" or .Action == "skip")) | "\(.Test) \(.Action)"' "$@" | sort
}

on="$work/on"
off="$work/off"
fixture "$on" true "$shards"
fixture "$off" false "$shards"

"$bin" plan test --shards "$shards" --cwd "$on" >"$out/learn-plan.txt"
for i in $(seq 0 $((shards - 1))); do
  "$bin" test --shard "$i" --cwd "$on"
done
"$bin" times merge "$on"/.shinsoku/shards/* --cwd "$on" --out "$on/.shinsoku/times.json"
mkdir -p "$off/.shinsoku"
cp "$on/.shinsoku/times.json" "$off/.shinsoku/times.json"
rm -rf "$on/.shinsoku/shards" "$on/.shinsoku/plan.json"

run_shards "$off" unsplit
run_shards "$on" subtests

(cd "$on" && go test -json -count=1 ./... >"$out/full.json" || true)
cat "$on"/.shinsoku/shards/*/test.json >"$out/union.json"
leaves "$out/full.json" | grep -v '^TestAlpha \|^TestBeta ' >"$out/full-leaves.txt"
leaves "$out/union.json" | grep -v '^TestAlpha \|^TestBeta ' >"$out/union-leaves.txt"
cmp "$out/full-leaves.txt" "$out/union-leaves.txt"
cat "$off"/.shinsoku/shards/*/test.json >"$out/off-union.json"
leaves "$out/off-union.json" | grep -v '^TestAlpha \|^TestBeta ' | cmp - "$out/full-leaves.txt"

summary() {
  python3 - "$1" "$2" <<'EOF'
import sys
label, path = sys.argv[1], sys.argv[2]
walls = [int(x) for x in open(path).read().split()]
mean = sum(walls) / len(walls)
print(f"| {label} | {' / '.join(f'{w/1000:.1f}' for w in walls)} | {max(walls)/1000:.1f} | {mean/1000:.1f} | {max(walls)/mean:.3f} |")
EOF
}

{
  echo "| plan | shard walls (s) | max (s) | mean (s) | max/mean |"
  echo "|---|---|---|---|---|"
  summary "whole tests" "$out/unsplit-walls.txt"
  summary "subtest cut" "$out/subtests-walls.txt"
  echo
  echo "Subtests are parallel, so the plan is built from their active time."
  echo "Leaf results compared with the full run: $(wc -l <"$out/full-leaves.txt") tests and subtests, identical in both plans."
} | tee "$out/summary.md"

python3 - "$out/subtests-walls.txt" <<'PY'
import sys
walls = [int(x) for x in open(sys.argv[1]).read().split()]
ratio = max(walls) / (sum(walls) / len(walls))
if ratio > 1.1:
    sys.exit(f"max/mean {ratio:.3f} of the subtest cut is above 1.1")
PY
