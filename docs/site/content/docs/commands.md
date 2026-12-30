---
title: "Commands"
seoTitle: "vtc commands, flags and exit codes · vtc"
description: "Every vtc command with its flags and what its exit status means, and the three commands that help most after the first run."
updated: "2026-12-29"
---

Three things to do after the first run:

```sh
vtc run --filter ./internal/...       # only the Go packages that match; a split step is still checked for completeness
vtc plan --affected                   # what a change since the default branch reaches, and the rule for each step
vtc verify                            # every package and test of a split step is in exactly one shard
```

`vtc run` without a flag runs a trusted `go test` step only on the packages that changed since that step last passed on this machine; `--all` runs every package. `--affected` narrows a step only when its selection is trusted. Trust is earned by `vtc shadow`, which runs the selection and the full check on one tree and compares them (see [Selection and trust](/docs/select-and-trust)). Until then `--affected` says why a step still runs whole.

`vtc` with no arguments, `vtc --help` and `vtc <command> --help` print the help on standard output and exit 0. `run`, `plan` (with `--shards` too), `ls`, `report`, `compare`, `shadow status`, `verify`, `check`, `inputs`, `history`, `times` (the view), `explain`, `flaky`, `doctor`, `cache status`, `version` and `schema` take `--json`; `vtc schema` prints the versioned shape of every JSON document. Colours appear only on a terminal and never when `NO_COLOR` is set. A usage error prints one line and `(see vtc <command> --help)`. With `--json`, an error is instead one JSON line on standard error with a stable code (`VTC-E0xx`), its cause and its fix; `vtc explain <code>` prints them and `vtc explain --codes` lists every code. Agents: [AGENTS.md](https://github.com/versatile-sh/vtc/blob/main/AGENTS.md).

## Watching a run

On a terminal `vtc run` opens an interactive view; `--ui tui|stream|auto` chooses it (default `auto`: the view when stdin and stdout are terminals and `CI` is not set, otherwise the plain start and end lines, which are unchanged). `--ui tui` where the view cannot run falls back to the stream with one warning, and `--json` always streams. The view shows one row per step and per shard (state, time, a bar of the elapsed time against the planned time, packages done of planned, tests passed, failed and skipped), the ETA of the run from the planned times of the shards, and the tests that fail, as they fail; the log of a shard is the output of its `go test -json` stream. It repaints at most 10 times a second from what the run has written, reads each log by offset into a bounded buffer and never blocks the run. Up and down select a shard or a failure, tab moves between the two lists, enter opens the log, `?` lists the keys, `c` then `y` cancels the run and `q` quits (a running run is cancelled first). A passed run closes the view; a failed one stays on its summary until `q`. Either way the summary (wall time, CPU time, the peak memory of the largest step, the slowest shard and the spread between the slowest and the fastest) is printed on the normal screen, and the exit status is the one `--ui stream` gives. The terminal is restored when the run ends, on a panic and on an interrupt, and the view follows a resize.

```text
vtc  24.0s  eta 39.0s  running 2  passed 3  failed 0  tests ✓1210 ✗2 ○4
─ shards 3/6 done ──────────────────────────────────────────────────────────────────────────
    build                             passed        2.8s [██████]
    lint                              passed        3.5s [██████]
  ▾ test 1/4                          running      21.0s [███···]    29/50 ✓1210 ✗2 ○4
    test#1                            running      21.0s [███···]     9/14 ✓412 ✗0 ○3
>   test#2                            running      21.0s [███···]     7/12 ✓268 ✗2 ○1
    test#3                            passed       31.0s [██████]    13/13 ✓530 ✗0 ○0
    test#4                            pending            [······]     0/11
─ failures 2 ───────────────────────────────────────────────────────────────────────────────
  example.com/shop/store TestSaveOrder  order_test.go:41: want 3 rows, got 2
  example.com/shop/store TestLoadOrder  order_test.go:77: record is nil
test#2  running 21.0s
full log: .vtc/runs/20261208T101500Z-4f3a9c1-parallel/steps/test#2.log
=== RUN   TestSaveOrder
    order_test.go:41: want 3 rows, got 2
--- FAIL: TestSaveOrder (0.01s)
=== RUN   TestListOrders
up/down select  enter log  tab failures  / filter  e failed  c cancel  ? keys  q quit
```

## Exit status

| Exit status | Meaning |
|---|---|
| 0 | Every step that ran passed, or nothing was affected; `compare`: every step is the same; `verify`: every split is complete; `shadow`: the selection agreed and the full run passed; `test`: the shard passed; `check`: every planned unit ran exactly once and every shard passed |
| 1 | A step failed, timed out, was cancelled or skipped; `compare`: a step differs; `verify`: a split drops or doubles a unit; `shadow`: a miss, a differ, an unproven step, or the full run failed; also when the runs saw different trees; `test`: the shard failed or was cancelled; `check`: a unit was dropped or doubled, a record is missing, doubled or from another tree or flags, or a shard failed |
| 2 | Usage or configuration error, an unknown `--base` revision; nothing ran. Every error of this status carries a code ([AGENTS.md](https://github.com/versatile-sh/vtc/blob/main/AGENTS.md#error-codes)) |

## Commands


### `vtc init`

`vtc init [--from <source>:<arg>] [--expand t,t|all] [--independent t,t|all] [--force]`

Writes `vtc.yml`. `--from mise:<step>` expands a mise step; `--expand` and `--independent` give one step per command of a nested step ([From mise](/docs/configuration)). Without `--from`, a `mise.toml` with a `check` step is used, otherwise a commented starter file is written. Refuses to overwrite without `--force`. Writes `.vtc/.gitignore` (`*`) so run records never show in `git status`; the project's own `.gitignore` is never edited

### `vtc run`

`vtc run [step...] [--gate <name>]`

Runs the gate: every step, split and balanced ([run flags](/docs/commands)), or the steps named and the steps they need

### `vtc plan`

`vtc plan [--units] [--gate <name>]`

Prints the plan: the waves, each split step's shards with their estimates and balance, a table of each shard's units, estimate and distance from the mean with the spread between the slowest and fastest (`--units` lists every unit; `--json` carries them all), the selection with `--affected`, the filter. Takes the flags of `run` that shape a plan. With `--shards`, it writes a plan for a CI matrix instead ([CI sharding](/docs/ci-matrix))

### `vtc plan`

`vtc plan <step> --shards <n> [--out <file>] [--times <file>] [--build] [--affected [--base <rev>] [--force-selection] | --select-from <file|->]`

Freezes the packages of a split `go test` step and the top-level tests of each, assigns them to `n` shards by recorded time and writes the plan with the tree hash, the flags and the listing digest. Prints the predicted slowest shard and the ideal. `--build` also builds and vets every test binary once into `build/` beside the plan, for the shards to run instead of compiling With `--affected`, plans only the packages the change since `--base` reaches, as `run --affected` selects them; a step the change does not reach plans no unit, and its empty shards start no `go test` ([CI sharding](/docs/ci-matrix)). With `--select-from`, plans only the units of a `vtc.selection/1` document an external selector wrote ([the selection contract](/docs/selection-contract))

### `vtc test --shard`

`vtc test --shard <i> [--workers <n>] [--plan <file>] [--out <dir>] [--cover] [--results <file>] [--flaky <n> [--flaky-pass]] [--junit <file>] [--summary <file>]`

Runs exactly shard `i` of the plan on this machine and writes its record, and with `--junit` and `--summary` that shard's own JUnit XML and Markdown summary; refuses when the commit, the tree hash, the flags, `GOFLAGS`, the go toolchain, the build environment or the vtc build differ from the plan's. `--workers` fans the shard into lanes that run at once (opt-in, default 1: the shard is one go test, run through the vxtest engine like `vtc run` unless `engine: go`, `VTC_ENGINE=go`, a wrapper `command` or `plan --build` says otherwise; it runs twice GOMAXPROCS packages at once, unless `-p` is in the flags or `GOFLAGS`, because tests that wait would otherwise hold every slot while the rest of the shard waits to compile), cuts a heavy package by test across lanes only when the plan's estimates say the slowest lane shrinks by more than one process overhead, and never cuts a package that has a `TestMain`; the processes of a cut package run at once on this machine, so its tests must not share files, ports or databases outside a `TestMain`; it pays only with a heavy package and costs memory (60 to 80 percent more peak RSS measured on runners); `run` and its `--cpus`/`--mem` are unchanged

### `vtc times`

`vtc times [filter] [--top <n>] [--sort wall|cpu] [--runs <n>] [--steps] [--packages] [--tests]`

The slowest packages and tests (or, with `--steps`, steps) of the latest run, against the median of the earlier `--runs` runs, with a sparkline of them. `--sort cpu` needs `--steps`: CPU time is recorded per step

### `vtc times merge`

`vtc times merge <file|record dir...> [--out <file>] [--keep-plans <n>] [--task <task>]`

Merges the timing files of many shards, and the previous merged file, into one for the next plan; drops the units none of the last `n` plans listed (default 5). Skips, with a warning naming the file, an input it cannot read and the timings of another step

### `vtc check`

`vtc check <plan> <record...> [--junit <file>] [--summary <file>] [--cover <file>] [--results <file>]`

Fails when a planned package or test ran in no shard or in two, a shard has no record or two, or a record ran on another commit, tree, toolchain, build environment or with other flags; writes the merged JUnit XML, a Markdown summary and the merged coverage. Exit 1 when the check fails or any shard failed

### `vtc deps warm`

`vtc deps warm [--race] [--cover] [--covermode <mode>] [--tags <list>] [--flags <go test flags>] [package...]`

Compiles the dependencies of the tests of the packages (default `./...`), the standard library included and the module's own packages left out, into the go build cache with the build flags of the test run, so a test job or a shard that restores that cache compiles only the module; prints the packages compiled and already cached. Idempotent

### `vtc go-test`

`vtc go-test <go test words>`

Runs `go test -json -count=1` with the test binaries of unchanged packages kept in `.vxc/vtc/testbin` of the project, linked again only when their build changes; any other form runs `go test` itself. The shards of a split step with `binaries: reuse` run through it. With `-engine=vxtest` first, as the shards of a step that runs through vxtest (the default when a binary is found), it runs the words with the `vxtest` binary (`VTC_VXTEST`, else on `PATH`) and falls back to `go test` (or the `binaries: reuse` route after `-binaries=reuse`)

### `vtc config check`

`vtc config check [--json]`, `vtc config schema`

`check` loads `vtc.yml` with the rules `run` applies and prints every problem with file, line, key and fix, exit 2 on any; `schema` prints the JSON Schema editors use ([Configuration](/docs/configuration))

### `vtc ls`

`vtc ls [--packages]`

Lists the steps with their dependencies, split, selector, folder and commands; `--packages` adds the Go packages of each `go test` step

### `vtc shadow`

`vtc shadow [--base <rev>]`

Runs the selection and the full gate on the same tree, compares them step by step, package by package and test by test, and appends one line to `.vtc/shadow/ledger.jsonl`. `--base` defaults to the default branch (`origin/HEAD`, then `main`, then `master`); `--since` is an alias. `--independent-full` reruns every step instead of reusing identical ones; `--confirm=false` skips the rerun of a disagreement

### `vtc shadow status`

Per step: agreements in a row since the last miss, whether that reaches `trust`, agreements, misses, flaky disagreements and the time the selection saved

### `vtc verify`

Checks, without running a step, that every split step runs each unit exactly once; exit 1 when a unit is dropped or doubled

### `vtc report`

`vtc report [run]`

Prints the last run, or the named one; `--html [--out <dir>] [--runs <n>]` writes an offline HTML page of the run history and `summary.md` instead (see [Profiling for agents](/docs/records))

### `vtc compare`

`vtc compare [runA] [runB]`

`SAME` or `DIFF` per step; a split step is one row, compared package by package and test by test. With no run named, it compares the newest serial run with the newest parallel run that selected nothing; with one, that run with the newest other run. `--allow-different-tree` accepts runs of different trees and says so in the output ([Proving a parallel gate](/docs/proof))

### `vtc inputs`

`vtc inputs <step> [--format list|turbo|vtc] [--hash] [--plan <file> --shard <i>]`

Prints what a step reads, repo-relative and sorted ([Under a task runner](/docs/commands)): for a `go test` step, every file of the project packages its tests build (the Go files of every dependency, embeds, `testdata`, every file in a package folder and in its subfolders that hold no other package, except files git ignores), `go.mod`, `go.sum`, the configuration and the files its `inputs` select, then the variables that change the result as `$NAME`; for another step, the files its `inputs` select. `--format turbo` prints the `inputs` and `env` of a `turbo.json` task, `--format vtc` the `go` and `inputs` keys of a task runner step. `--hash` prints one digest of the files, the values of those variables, the Go version and the vtc version. With `--plan` and `--shard`, it prints what that shard of a [CI sharding](/docs/ci-matrix) plan reads

### `vtc playwright plan|test|check|times`

The CI flow of a split Playwright step ([Split steps](/docs/split-go))

### `vtc spec plan|test|check|times`

The CI flow of a step split by `spec` or `cypress` ([Split steps](/docs/spec-runners))

### `vtc jest run|check|times`

Shards a Jest suite by recorded time, on one machine (`--workers k`) or as one CI shard (`--shard i/n`), checks and merges ([Split steps](/docs/split-go))

### `vtc explain`

`vtc explain <task|package|package.TestName|code> [--affected] [--base <rev>] [--codes]`

Why a package or test runs, or is left out, in the next run: the step, the decision and its rule (the same selection `run` takes), the last pass of the step and the last result recorded. A task of the gate prints what it runs, its needs, inputs, split and selector, whether it runs whole, narrowed or not at all and why, and its last pass; `./name` always names a package. An error code such as `VTC-E010` prints its exit status, cause and fix; `--codes` lists them all

### `vtc flaky`

`vtc flaky [--top <n>]`

Tests that failed and then passed on one tree across runs, and the tests a shard rerun labelled flaky or passes-alone

### `vtc profile`

`vtc profile [step...] [--top <n>] [--runs <n>] [--rerun <n>] [--out <dir>] [--last] [--prompt]`

Runs the gate (or, with `--last`, reads the last finished run) and writes `report.json` and `report.md`: where the time goes, what drifted from its history and what to fix first; see [Profiling for agents](/docs/records)

### `vtc cache status`

`vtc cache status [--json]`

The kept test binaries of `binaries: reuse` in `.vxc/vtc/testbin`: per store its build flags, binaries, size and last use, and any store earlier versions left in the user cache

### `vtc clean`

`vtc clean [--all]`

Deletes this project's `.vxc/vtc` folder and prints the bytes freed; `--all` also deletes the test-binary stores earlier versions kept in the user cache, never the shinsoku runner's `results`

### `vtc doctor`

Go, `GOFLAGS`, `GOCACHE`, `TMPDIR`, the state folder, cgroup limits, CPUs, the configuration and git, each ok, warn or fail with a fix line; exit 1 when a check fails. It runs `go` in the project with its environment and writes nothing: a folder that does not exist yet is checked through its nearest parent

### `vtc history`

`vtc history [-n <count>]`

The past runs and CI shard records, newest first: when, commit (`+` when the tree was dirty), mode, shards, wall, CPU, largest peak memory of a step, verdict (a CI shard accepted by `--flaky-pass` reads `passed by flaky-pass`, or `flaky-pass unchecked` when its plan is gone), tests run and failed tests; a package that failed with no failing test shows only in the verdict

### `vtc runs`

`vtc runs [run | trends] [-n <count>] [--runs <n>] [--top <n>]`

Reads the [run records](/docs/records): with no argument the newest records (when, run, commit, branch, status, wall, CPU, largest peak memory, tests, failed tests, cache hit rate); with a run name that record, its steps, slowest tests and hints; `trends` the slowest tests over the last `--runs` records (default 20) by their median, with their series, and the flaky tests: a test that failed and passed in records of the same tree hash (or the same commit on a clean tree), the same OS and architecture and the same kind and mode of run, or that a shard rerun labelled; a test is its package and name, so tests of one name in two packages stay apart. `-n` and `--runs` read at most 1000 records. A dirty tree with no hash never counts, so a test fixed between two runs of an edited tree is not flaky. Only a run name as `runs` lists it is accepted, never a path; a record that cannot be read is skipped with one warning on stderr `history`, `times` and `flaky` read the run folders and shard records as before

### `vtc version`

The version (the module version of the build, a tag or a pseudo-version such as `v1.0.1-0.20261214184107-e86161526eb4` for a `go install ...@<rev>`, else `devel+<commit>`, with `+dirty` for a modified tree, else `devel`), commit, build date, Go version and platform; set the commit and date with `-ldflags "-X github.com/versatile-sh/vtc/app.Commit=<sha> -X github.com/versatile-sh/vtc/app.Date=<UTC time>"`, or let a `go build` inside the repository stamp the commit, its dirty mark and its time (`committed`); the build date stays `unknown` without `-ldflags`; the version itself is always read from the build information, and a `-X` on `app.Version` is overwritten

### `vtc schema`

`vtc schema [name] [--json]`

The name, version and key paths with their types of every JSON document vtc prints, or of the one named; a shape never changes within a version ([AGENTS.md](https://github.com/versatile-sh/vtc/blob/main/AGENTS.md#json-schemas))

### `vtc --version`

Prints one line, the version

### `vtc help`

`vtc help <command>`

The flags of a command and an example of it

## Flags of `run` and `plan`

| Flag | Does |
|---|---|
| `--filter <pattern>` | Run only the Go packages that match: an import path, a `./dir/...` pattern relative to the project root, or any `go list` pattern. Repeatable. Narrows each `go test` step (one with a `gotest` `select` or `split`) to its matching packages, keeps the steps they depend on whole, and drops steps without packages. A split step's completeness check judges the shards against the filtered packages |
| `--affected` | Run only what the change since `--base` reaches, on the steps whose selection is trusted ([Selection](/docs/select-and-trust)). With `--filter`, a step runs the packages both keep, or the filtered ones when they share none |
| `--base <rev>` | The revision `--affected` measures from; default the default branch. Needs `--affected` |
| `--since <rev>` | Alias of `--affected --base <rev>` |
| `--force-selection` | With `--affected`, narrow untrusted steps too; recorded in the report |
| `--concurrency <n\|N%>`, `--jobs` | The jobs limit; default half the CPUs. `--concurrency 1` runs one step at a time but still splits |
| `--cpus <n>` | `run` only. CPU budget in cores. Default: the machine's CPUs, or its cgroup CPU quota when lower; `budget: {cpus: …}` in `vtc.yml` overrides the default and the flag overrides both; `0` turns the CPU budget off. A step starts only when the cores it used in its last five passed runs (CPU time over wall time, p75, read from the newest 32 runs of the gate) fit what the running steps leave, so the steps never ask for more cores than the budget. A step with no passed run counts as 1 core and no memory, not as the whole budget: a first run, or a CI machine with no history, then starts steps as the jobs limit allows. A step above the budget starts only when nothing else runs. The jobs limit still applies, a budget that never binds starts steps in the order they start without one, and no ready step is passed over for more than twice the jobs limit starts. `--serial` takes no budget |
| `--mem <size>` | `run` only. Memory budget such as `512M` or `2G`; `0` turns it off. Default: the memory the machine has available when the run starts (`MemAvailable`), or what the cgroup memory limit leaves when lower (the limit less the memory in use, its reclaimable page cache, `inactive_file`, not counted); none where neither can be read (macOS, Windows). `budget: {mem: …}` overrides the default and the flag overrides both. The same rule with the p75 peak memory of the last five passed runs. A step's recorded peak memory is its largest single process, so a step that runs several processes at once (`go test` with `-p` above 1) is counted under what it holds |
| `--all` | Run every package of every `go test` step: without it, a trusted `go test` step runs only what changed since its last pass ([Selection](/docs/select-and-trust)). Refuses `--affected`; `affected: false` in the file does the same for every run |
| `--force` | Run every package of every `go test` step, as `--all` does |
| `--serial` | The reference run: one step at a time, in file order, split steps unsplit. Refuses `--affected` and `--filter` |
| `--failure-first[=false]` | Start the ready steps and shards that failed in the recent run records first ([Failure-first order](/docs/records)); default on, `=false` or `failure-first: false` in the file keeps plan order, and `--serial` always does. `run` only |
| `--label <text>`, `--allow-dirty`, `--keep-tmp`, `--json`, `--executor local` | `run` takes all of them, `plan` only `--json`. Name the run; run isolated steps on a dirty tree ([Isolation](/docs/configuration)); keep the `TMPDIR` of failed steps (a split `go test` step's until its next run); print the report as JSON; the executor |

A run always keeps going after a failure, so one run reports every failing step; steps that depend on a failed one are skipped. The live lines print the start and end of each step, and the logs on disk and the report hold the rest.

The default gate is the only one in the file, or the one called `check`. A run is named by its folder name or its path.

## Under a task runner

A runner that caches results, such as [shinsoku](https://shinsoku.versatile.sh), can skip a test step, or one CI shard, when nothing it reads changed. `vtc inputs <step> --hash` names everything the step reads in one digest, in about 30 ms once the package listing is remembered: put it in a variable the runner keys on. A step reruns when any file it reads, the Go version, a build variable or the vtc version changes. A file the tests open outside their package folders and the step's `inputs` is not seen: add it to `inputs`. The listing is remembered under the user cache folder, never in the project, and is listed again when any Go file, module file or file name of the project changes.

```sh
VTC_INPUTS=$(vtc inputs test --hash) turbo run test
```

```json
{
  "tasks": {
    "test": {
      "env": ["VTC_INPUTS", "GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT"],
      "inputs": ["$TURBO_ROOT$/*", "$TURBO_ROOT$/internal/*", "$TURBO_ROOT$/internal/testdata/**"],
      "outputs": []
    }
  }
}
```

`vtc inputs test --format turbo` prints the `inputs` and `env` of that task for the current packages. A list of files is a picture of today's imports, so keep `VTC_INPUTS` in `env`: a new import changes the digest even before the list is printed again. A task runner that lists Go packages itself takes the `go` and `inputs` keys from `vtc inputs test --format vtc`:

```yaml
      - id: test
        run: vtc run test
        go:
          packages: ["./..."]
          flags: "-count=1"
        inputs: ["*", "internal/*", "internal/testdata/**"]
```

A CI cache key needs no runner:

```sh
echo "key=test-$(vtc inputs test --hash)" >> "$GITHUB_OUTPUT"
```
