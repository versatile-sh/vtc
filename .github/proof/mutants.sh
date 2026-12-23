#!/usr/bin/env bash
set -euo pipefail

caught=0 lived=0
mutant() {
  local what=$1 file=$2 from=$3 to=$4 package=$5 tests=$6
  python3 - "$file" "$from" "$to" <<'PY'
import sys
name, old, new = sys.argv[1:]
with open(name) as f:
    text = f.read()
if text.count(old) != 1:
    sys.exit(f"{name}: {text.count(old)} times: {old}")
with open(name, "w") as f:
    f.write(text.replace(old, new))
PY
  go build ./...
  if go test -race -count=1 -run "$tests" "$package" > "$RUNNER_TEMP/mutant.txt" 2>&1; then
    lived=$((lived + 1))
    echo "LIVED   $what"
  else
    caught=$((caught + 1))
    echo "caught  $what: $(grep -m1 -oE '^ *--- FAIL: [A-Za-z]+|DATA RACE' "$RUNNER_TEMP/mutant.txt")"
  fi
  git checkout -q -- "$file"
}

mutant "both use the display given from outside, and one folder for what Cypress builds" app/spec_shard.go 'r.target.atOnce > 1' 'r.target.atOnce > 99' ./app '^TestShardsAtOnceKeep'
mutant "a shard writes what it tells while another one does" app/spec_workers.go 'filepath.Join(cmp.Or(s.out, specShardDir), strconv.Itoa(shard)), &told)' 'filepath.Join(cmp.Or(s.out, specShardDir), strconv.Itoa(shard)), stdout)' ./app '^TestShardsAtOnceTell'
mutant "the times do not say that two ran at once" app/spec.go 'run.AtOnce = atOnce' 'run.AtOnce = 0' ./app '^TestShardsAtOnceKeep'
mutant "the plan mixes both kinds of times" app/spec.go 'f = f.LikeNewest()' 'f = timing.File(f)' ./app '^TestThePlanReadsAllTimes'
mutant "a shard that fails stops the ones that wait" app/spec_workers.go 'free <- struct{}{}' 'if free <- struct{}{}; ctx.Err() != nil { break }' ./app '^TestACancelLeavesTheRecordOfEveryShard'
mutant "one shard at a time" app/spec_workers.go 'make(chan struct{}, s.workers)' 'make(chan struct{}, 1)' ./app '^TestShardsAtOnceKeep'
mutant "the folder of the user is not linked" internal/split/spec/cypress_apart.go 'if e.Name() == cypressHome {' 'if e.Name() != "" {' ./internal/split/spec '^TestCypressApart'
mutant "what Cypress built is shared" internal/split/spec/cypress_apart.go 'if e.Name() == cypressHome {' 'if e.Name() == "" {' ./internal/split/spec '^TestCypressApart'
mutant "records two folders down are not found" app/spec_records.go 'foldersOfAJobAndItsShards = 2' 'foldersOfAJobAndItsShards = 1' ./app '^TestTheCheckTakesTheFolder'
mutant "a file that a test downloaded counts as a record" app/spec_records.go ' && e.Name() != spec.MediaDir' '' ./app '^TestTheCheckTakesTheFolder'
mutant "a port in args is not refused" app/spec_workers.go 's.target.opts.SetsPort()' 'false' ./app '^TestShardsThatCannotRun'
mutant "every folder is read" internal/split/spec/list.go 'folder && w.leads(p)' 'folder' ./internal/split/spec '^TestFiles'
mutant "the folders above the start of a glob are not read" internal/split/spec/list.go ' || inside(s, p)' '' ./internal/split/spec '^TestFiles'
mutant "a glob starts after its first special character" internal/split/spec/glob.go '`*?[(\`' '`*`' ./internal/split/spec '^TestFiles'
mutant "the lookup is built for each spec" internal/split/spec/junit.go 'return &matcher{Index: in,' 'var again []string; for p := range in.listed { again = append(again, p) }; in = o.Index(again); return &matcher{Index: in,' ./internal/split/spec '^TestReadingTheResult'
echo "$caught caught, $lived lived"
[ "$lived" -eq 0 ]
