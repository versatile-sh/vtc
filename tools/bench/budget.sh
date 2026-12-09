#!/usr/bin/env bash
# usage: budget.sh <work-dir> <vtc-bin> <base-vtc-bin> <n> <out.tsv>; two heavy and two light steps under a memory budget, against main.
set -euo pipefail
D=$1 VTC=$2 BASE=$3 N=$4 OUT=$5
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
MIB=${MIB:-700} HOLD=${HOLD:-2} BUDGET_MB=${BUDGET_MB:-1024}
SCENARIO="two ${MIB} MB steps and two light ones, 2 jobs, RAM is the whole-tree peak"
: > "$OUT"
mkdir -p "$D"

fixture() {
  local dir=$D/$1
  rm -rf "$dir"
  mkdir -p "$dir"
  cp "$HERE/hold.py" "$dir/hold.py"
  {
    printf 'version: 1\ngates:\n  check:\n    steps:\n'
    for id in heavy1 heavy2; do printf '      - id: %s\n        run: python3 hold.py %s %s\n' "$id" "$MIB" "$HOLD"; done
    for id in light1 light2; do printf '      - id: %s\n        run: python3 hold.py 8 %s\n' "$id" "$HOLD"; done
  } > "$dir/shinsoku.yml"
  git -C "$dir" init -q
  git -C "$dir" add -A
  git -C "$dir" -c user.email=bench@example.invalid -c user.name=bench commit -qm fixture
}

measure() {
  local tool=$1 rep=$2 dir=$3 line
  shift 3
  line=$(cd "$D/$dir" && python3 -I "$HERE/treemeasure.py" "$@")
  printf 'budget\t%s\t%s\t%s\t%s\n' "$SCENARIO" "$tool" "$rep" "${line// /$'\t'}" >> "$OUT"
  echo "$line"
}

for dir in main default budget; do
  fixture "$dir"
  (cd "$D/$dir" && "$VTC" run --concurrency 2 --mem 0 >/dev/null)
done

worst=0
for rep in $(seq 1 "$N"); do
  measure main "$rep" main "$BASE" run --concurrency 2 >/dev/null
  measure "vtc default" "$rep" default "$VTC" run --concurrency 2 >/dev/null
  read -r _ _ peak rc <<< "$(measure "vtc --mem ${BUDGET_MB}M" "$rep" budget "$VTC" run --concurrency 2 --mem "${BUDGET_MB}M")"
  if [ "$rc" != 0 ]; then echo "budgeted run $rep exited $rc" >&2; exit 1; fi
  worst=$(python3 -I -c 'import sys; print(max(map(float, sys.argv[1:])))' "$worst" "$peak")
done

cd "$D/budget"
"$VTC" run --serial --label serial >/dev/null
"$VTC" run --concurrency 2 --mem "${BUDGET_MB}M" --label budgeted >/dev/null
"$VTC" compare
echo "budgeted runs: whole-tree peak ${worst} MB, budget ${BUDGET_MB} MB"
if ! python3 -I -c 'import sys; sys.exit(float(sys.argv[1]) > float(sys.argv[2]))' "$worst" "$BUDGET_MB"; then
  echo "a budgeted run went over the budget" >&2
  exit 1
fi
