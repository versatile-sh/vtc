#!/usr/bin/env bash
set -euo pipefail

shinsoku="${1:?usage: modules-bench.sh <shinsoku> <vxtest> <workdir> [shards]}"
vxtest="${2:?vxtest binary}"
work="${3:?work directory}"
shards="${4:-4}"
modules=7
out="$work-out"

rm -rf "$work" "$out"
mkdir -p "$work" "$out"
cd "$work"
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local

for m in $(seq 1 "$modules"); do
  mkdir -p "m$m"
  printf 'module example.com/m%s\n\ngo 1.21\n' "$m" > "m$m/go.mod"
  for p in $(seq 1 4); do
    pkg="m$m/p$p"
    mkdir -p "$pkg"
    printf 'package p%s\n\nfunc F(n int) int { return n + 1 }\n' "$p" > "$pkg/p.go"
    ms=$((40 * m * p))
    {
      printf 'package p%s\n\nimport (\n\t"testing"\n\t"time"\n)\n\n' "$p"
      printf 'func TestA(t *testing.T) { time.Sleep(%s * time.Millisecond); if F(1) != 2 { t.Fatal() } }\n\n' "$ms"
      printf 'func TestB(t *testing.T) { time.Sleep(%s * time.Millisecond); if F(2) != 3 { t.Fatal() } }\n' "$((ms / 2))"
    } > "$pkg/p_test.go"
  done
done
mkdir -p m7/spawn
printf 'package spawn\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestUntraced(t *testing.T) {\n\tif os.Getenv("VXTEST_SPAWNTRACE") != "off" {\n\t\tt.Fatal("the package rule did not reach this package")\n\t}\n}\n' > m7/spawn/s_test.go

list=""
for m in $(seq 1 "$modules"); do list="$list, m$m"; done
cat > shinsoku.yml <<EOF
version: 1
gates:
  check:
    steps:
      - id: test
        run: $vxtest --all ./... -- -count=1
        split:
          by: gotest
          shards: $shards
          tests: true
          flags: "-count=1"
          command: "$vxtest --all {packages} -- {flags}"
          modules: [${list#, }]
          package-env: ["example.com/m7/spawn=VXTEST_SPAWNTRACE=off"]
EOF
git init -q
git config user.email bench@example.com
git config user.name bench
printf '.shinsoku/\n' > .gitignore
git add -A
git commit -q -m fixture

now() { date +%s%3N; }

start=$(now)
: > "$out/serial.jsonl"
for m in $(seq 1 "$modules"); do
  if [ "$m" = 7 ]; then
    (cd "m$m" && VXTEST_SPAWNTRACE=off go test -json -count=1 ./... >> "$out/serial.jsonl")
  else
    (cd "m$m" && go test -json -count=1 ./... >> "$out/serial.jsonl")
  fi
done
serial_ms=$(($(now) - start))

round() {
  "$shinsoku" plan test --shards "$shards" > "$out/plan-$1.txt"
  walls=""
  for i in $(seq 0 $((shards - 1))); do
    "$shinsoku" test --shard "$i" > /dev/null
    walls="$walls $(jq .wall_ms ".shinsoku/shards/$i/record.json")"
  done
  echo "$walls"
}

stats() {
  printf '%s\n' "$@" | tr ' ' '\n' | awk 'NF { n++; s += $1; if ($1 > m) m = $1 } END { printf "%d %.0f %.2f", m, s / n, m / (s / n) }'
}

first=$(round 1)
"$shinsoku" times merge .shinsoku/shards/* > /dev/null
second=$(round 2)
"$shinsoku" check .shinsoku/plan.json .shinsoku/shards/* | tee "$out/check.txt"

units() {
  jq -r 'select(.Test != null and (.Action == "pass" or .Action == "fail" or .Action == "skip")) | "\(.Package) \(.Test) \(.Action)"' "$@" | sort
}
units "$out/serial.jsonl" > "$out/serial.units"
units .shinsoku/shards/*/test.json > "$out/shards.units"
if ! diff -q "$out/serial.units" "$out/shards.units" > /dev/null; then
  diff "$out/serial.units" "$out/shards.units" | head -20
  echo "the union of the shards differs from the serial run" >&2
  exit 1
fi

read -r max1 mean1 ratio1 <<< "$(stats "$first")"
read -r max2 mean2 ratio2 <<< "$(stats "$second")"
{
  echo "### $modules modules, $shards shards, vxtest --all"
  echo
  echo "| Run | Slowest shard ms | Mean shard ms | Max over mean |"
  echo "|---|---|---|---|"
  echo "| Serial, one go test per module | $serial_ms | | |"
  echo "| Shards, no timings | $max1 | $mean1 | $ratio1 |"
  echo "| Shards, after one learning run | $max2 | $mean2 | $ratio2 |"
  echo
  echo "Tests in the serial run and in the union of the shards: $(wc -l < "$out/serial.units") and $(wc -l < "$out/shards.units"), identical."
  echo
  echo '```'
  cat "$out/plan-2.txt"
  echo '```'
}
