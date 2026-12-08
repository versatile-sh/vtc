# shinsoku

`shinsoku` runs a Go project's check as parallel tasks and records the status, wall time, CPU time, peak memory and log of every task. It splits a long `go test` task into shards that finish together, from the times of earlier runs. It runs only the tasks and packages a change reaches, once that selection has agreed with the full run often enough. Each faster path is compared with the full one, test by test. The command surface follows Turborepo's (`run`, `--filter`, `--affected`, `--dry`, `turbo.json`-shaped `shinsoku.json`), for Go projects only.

## Status

The tool is new. What is proven, and what is not:

- **Proven:** the race-enabled test suite of this repository (unit tests of every package, and command tests that run real shell steps), and end-to-end runs of the quick start, `--filter`, `--affected` and `shadow` against a two-package Go module with real `go test`.
- **Not proven:** a run on a large real project; macOS (only Linux has run it); trust earned on a real commit history; Windows (not supported).

## Install

Requires Go 1.27 or later. Built for Linux and macOS; only Linux is tested.

```sh
go install github.com/versatile-sh/shinsoku/cmd/shinsoku@latest
```

## Quick start

```sh
shinsoku init --from mise:check            # writes shinsoku.yml from the mise task `check`
shinsoku run --dry                         # the tasks in waves: what can run together
shinsoku run --serial --label reference    # the reference run, one task at a time, in file order
shinsoku run                               # the parallel run
shinsoku compare                           # the reference against the parallel run: SAME or DIFF per task
```

A long serial check fails late, one step at a time, and leaves no record of which step failed or how long each took. `shinsoku` runs what can run together, keeps going after a failure so one run reports every failing task, and keeps every run on disk. `shinsoku report` prints the last run: slowest tasks, failures with the end of their logs.

A run prints one line when a step starts and one when it ends:

```text
check: 4 steps, parallel, 8 jobs, run .shinsoku/runs/20261207T200626Z-nogit-parallel
start    build
ok       build  300ms
start    lint
start    unit
ok       lint  500ms
ok       unit  600ms
start    integration
FAIL     integration  400ms  "sleep 0.4 && test -z \"$BREAK\"" exited 1  log .shinsoku/runs/20261207T200626Z-nogit-parallel/steps/integration.log
FAILED in 1.31s: shinsoku report 20261207T200626Z-nogit-parallel
```

`shinsoku compare` prints one line per step and a verdict:

```text
comparing 20261207T200623Z-nogit-serial-reference (serial) with 20261207T200626Z-nogit-parallel (parallel)
SAME  build
SAME  lint
SAME  unit
DIFF  integration: status passed vs failed
DIFF: 1 of 4 steps differ between 20261207T200623Z-nogit-serial-reference and 20261207T200626Z-nogit-parallel
```

`shinsoku` with no arguments, `shinsoku --help` and `shinsoku <command> --help` print the help on standard output and exit 0. `run`, `ls`, `report`, `compare` and `shadow status` take `--json`. A usage error prints one line and `(see shinsoku <command> --help)`.

| Exit status | Meaning |
|---|---|
| 0 | Every step that ran passed, or nothing was affected; `compare`: every step is the same; `verify`: every split is complete; `shadow`: the selection agreed and the full run passed |
| 1 | A step failed, timed out, was cancelled or skipped; `compare`: a step differs; `verify`: a split drops or doubles a unit; `shadow`: a miss, a differ, an unproven step, or the full run failed; also when the runs saw different trees |
| 2 | Usage or configuration error, an unknown `--base` revision; nothing ran |

### Commands

| Command | Does |
|---|---|
| `shinsoku init [--from <source>:<arg>] [--format yml\|json] [--expand t,t\|all] [--independent t,t\|all] [--force]` | Writes `shinsoku.yml`, or `shinsoku.json` with `--format json` (the default when a `shinsoku.json` or a `turbo.json` is there). `--from mise:<task>` expands a mise task; `--expand` and `--independent` give one task per command of a nested task ([From mise](#from-mise)). Without `--from`, a `mise.toml` with a `check` task is used, otherwise a commented starter file is written. Refuses to overwrite without `--force`, and never writes one format while the other's file exists. Writes `.shinsoku/.gitignore` (`*`) so run records never show in `git status`; the project's own `.gitignore` is never edited |
| `shinsoku run [task...]` | Runs the named tasks with the tasks they depend on, or every task ([run flags](#run-flags)) |
| `shinsoku plan` | The same as `shinsoku run --dry`; takes every flag of `run` |
| `shinsoku ls [--packages]` | Lists the tasks with their dependencies, split, selector, folder and commands; `--packages` adds the Go packages of each `go test` task |
| `shinsoku shadow [--base <rev>]` | Runs the selection and the full gate on the same tree, compares them task by task, package by package and test by test, and appends one line to `.shinsoku/shadow/ledger.jsonl`. `--base` defaults to the default branch (`origin/HEAD`, then `main`, then `master`); `--since` is an alias. `--independent-full` reruns every task instead of reusing identical ones; `--confirm=false` skips the rerun of a disagreement |
| `shinsoku shadow status` | Per task: agreements in a row since the last miss, whether that reaches `trust`, agreements, misses, flaky disagreements and the time the selection saved |
| `shinsoku verify` | Checks, without running a task, that every split task runs each unit exactly once; exit 1 when a unit is dropped or doubled |
| `shinsoku report [run]` | Prints the last run, or the named one |
| `shinsoku compare [runA] [runB]` | `SAME` or `DIFF` per task; a split task is one row, compared package by package and test by test. With no run named, it compares the newest serial run with the newest parallel run that selected nothing; with one, that run with the newest other run. `--allow-different-tree` accepts runs of different trees and says so in the output ([Proving a parallel gate](#proving-a-parallel-gate)) |
| `shinsoku --version` | Prints the version |

Every command takes `--cwd <dir>` (run as if started there: read its configuration, keep its records under its `.shinsoku`) and `--gate <name>` where it reads a gate. `--concurrency` takes a count or a percentage of the CPUs (`50%`), with `--jobs` as an alias.

### Run flags

| Flag | Does |
|---|---|
| `task...` | Run these tasks and the tasks they depend on. A split task's name runs all its shards |
| `--only` | Run only the named tasks, without their dependencies |
| `--filter <pattern>` | Run only the Go packages that match: an import path, a `./dir/...` pattern relative to the project root, or any `go list` pattern. Repeatable. Narrows each `go test` task (one with a `gotest` `select` or `split`) to its matching packages, keeps the tasks they depend on whole, and drops tasks without packages unless named. A split task's completeness check judges the shards against the filtered packages |
| `--affected` | Run only what the change since `--base` reaches, on the tasks whose selection is trusted ([Selection](#selection-and-how-it-earns-trust)). With `--filter`, a task runs the packages both keep, or the filtered ones when they share none |
| `--base <rev>` | The revision `--affected` measures from; default the default branch. Needs `--affected` |
| `--since <rev>` | Alias of `--affected --base <rev>` |
| `--force-selection` | With `--affected`, narrow untrusted tasks too; recorded in the report |
| `--dry`, `--dry-run`, `--dry=json` | Print the plan (waves, shards, the selection with `--affected`, the filter) and run nothing. `--dry --json` is `--dry=json` |
| `--force` | Accepted for Turborepo compatibility. shinsoku caches no task result, so every task runs anyway |
| `--concurrency <n\|N%>`, `--jobs` | The jobs limit; default half the CPUs. `--concurrency 1` runs one task at a time but still splits |
| `--serial` | The reference run: one task at a time, in file order, split tasks unsplit. Refuses `--affected` and `--filter` |
| `--continue[=false]` | Default on: keep going after a failure so one run reports every failing task; tasks that depend on a failed one are skipped. `--continue=false` (also `never`, or `--fail-fast`) stops at the first failure. `dependencies-successful` is today's default; `always` is refused |
| `--output-logs full\|errors-only\|none` | What the live lines print: everything (default), only failures, or only the final line. Logs on disk and the report are the same either way |
| `--summarize` | Print the path of the run's `report.json` at the end |
| `--label <text>`, `--allow-dirty`, `--keep-tmp`, `--json`, `--executor local` | Name the run; run isolated tasks on a dirty tree ([Isolation](#isolation)); keep the `TMPDIR` of failed tasks; print the report as JSON; the executor |

The default gate is the only one in the file, or the one called `check`; `shinsoku.json` holds one gate, always called `check`. A run is named by its folder name or its path.

### Under mise

`shinsoku` runs each command with `sh -c` directly, not through mise. mise runs an inline command with `sh -o errexit -c`, so `shinsoku init --from mise` writes `set -e` in front of every generated command that holds a `;` or a newline: the generated step stops where mise stops, and the choice is visible in `shinsoku.yml`. Commands you write yourself run as written. Run it where the project's tools are on `PATH`: in a shell with mise activated, or as `mise exec -- shinsoku run`. Variables of mise's `[env]` section reach the steps only that way.

## Configuration

shinsoku reads `shinsoku.yml` or `shinsoku.json` at the project root (or `--cwd`). Both hold the same model; when both files are there, every command stops and names them. Changing either file reaches every task in a selection.

### shinsoku.json reference

The shape of `turbo.json`, for one Go project. Each task is one step of the gate `check`.

```json
{
  "$schema": "https://turbo.build/schema.json",
  "globalDependencies": ["go.work", "tools/**"],
  "globalEnv": {"GOWORK": "off"},
  "trust": {"agreements": 30},
  "tasks": {
    "tools": {"command": "go build -o .bin/ ./cmd/..."},
    "lint": {"command": "mise run lint", "dependsOn": ["tools"], "locks": ["gocache"], "timeout": "30m"},
    "test": {
      "command": "go test -race -count=1 ./...",
      "dependsOn": ["tools"],
      "inputs": ["**/*.go", "go.mod", "go.sum"],
      "select": "gotest",
      "split": {"by": "gotest", "target": "2m", "flags": "-race -count=1"}
    }
  }
}
```

| Key | Meaning |
|---|---|
| `tasks` | The tasks, in file order. The serial run follows this order |
| `command` | One shell command, or a list run in order (`run` in `shinsoku.yml`) |
| `dependsOn` | Tasks that must pass first (`needs`). `^task` and `package#task` are refused: shinsoku has one package graph, Go's |
| `inputs` | As in `shinsoku.yml`. `$TURBO_DEFAULT$` and other `$TURBO_` tokens are refused |
| `env` (task) | An object of variables, as `env` in `shinsoku.yml`. Turborepo's list of variable names is refused: it means hashing, not setting |
| `globalEnv` or `env` (top level) | An object of variables given to every task, as the gate's `env`. Write one, not both |
| `globalDependencies` | Files that reach every task (`always`) |
| `trust` | `{"agreements": N}`, as in `shinsoku.yml` |
| `dir`, `locks`, `isolate`, `timeout`, `split`, `select` | As in `shinsoku.yml`. Split and select options take a string, a list, a number or a boolean |
| `outputs`, `cache` | Accepted and ignored: shinsoku keeps no task outputs |
| `$schema` | Accepted and ignored |

Any other key, a key written twice, or content after the object is refused with the file and the fix. `shinsoku init --format json` writes a starter file.

### shinsoku.yml reference

```yaml
version: 1
gates:
  check:
    env: { GOWORK: "off" }
    steps:
      - id: tools
        run: go build -o .bin/ ./cmd/...
      - id: lint
        run: mise run lint
        needs: [tools]
        locks: [gocache]
        env: { FOO: bar }
        dir: sub/dir
        timeout: 30m
      - id: e2e
        run: ["cmd one", "cmd two"]
        isolate: worktree
      - id: docs
        run: mise run docs
        inputs: ["docs/**", "!docs/drafts/**"]
      - id: test
        run: go test -race -count=1 -timeout 75m ./...
        needs: [tools]
        select: gotest
        split:
          by: gotest
          target: 2m
          packages: ["./..."]
          flags: "-race -count=1 -timeout 75m"
          command: "go test {flags} {packages}"
```

| Key | Meaning |
|---|---|
| `version` | Always `1` |
| `gates` | Named gates; each has `steps`, a list run in file order when serial, an optional `env` given to every step under the step's own `env` (the step's value wins), and optionally `always` and `trust` ([Selection](#selection-and-how-it-earns-trust)) |
| `id` | Unique in the gate: letters, digits, `.`, `_`, `:` and `-`. Names the log file |
| `run` | One shell command, or a list run in order that stops at the first failure. Each runs with `sh -c` |
| `needs` | Ids that must pass first. A step whose need failed, timed out or was skipped is recorded as `skipped`, never as passed |
| `locks` | Named exclusive resources: two steps sharing a lock never run at the same time. Use them for a shared cache, a port, a database |
| `env` | Variables added to the inherited environment, over the gate's `env`. They also reach the listing of a split step (`go list`, `go test -list`), so a `GOFLAGS=-tags=…` plans the files the shards compile |
| `dir` | Working directory, relative to the project root |
| `timeout` | A Go duration (`90s`, `30m`). At the timeout the whole process group is killed and the step is `timed-out`. For a split step it is one deadline for all its shards, counted from the start of the first one, as in the serial run |
| `isolate` | `worktree`: run the step in a fresh detached git worktree of `HEAD` ([Isolation](#isolation)) |
| `split` | Shard the step ([Split steps](#split-steps)): `by` names the splitter, then exactly one of `target` (a duration each shard should take) or `shards` (a fixed count), then the splitter's own options. A key written twice is refused |
| `inputs` | Globs of the files that can change the step's result, relative to the project root ([Selection](#selection-and-how-it-earns-trust)) |
| `select` | A selector that maps changed files to the step's units: `select: gotest`, or `select: {by: gotest, packages: [...], flags: "..."}` |

Every step gets its own empty `TMPDIR` outside the project, `<system temp>/shinsoku/tmp/<project>/<run>/<id>`, removed when the step ends unless it failed and `--keep-tmp` is set; a `TMPDIR` in the step's `env` wins. When a step ends, and after each command of a `run` list, shinsoku kills what is left of the step's process group: a server or a watcher started in the background stops with it, so a later command of the same list cannot use it. A process that leaves the group on purpose (`setsid`, a daemon that detaches) is not in the group and is not killed. Ctrl-C kills the process group of every running step. On Linux, when shinsoku itself is killed (`kill -9`), the kernel kills the process each step command runs as (`Pdeathsig`); a process that command started in turn is not reached that way. Unknown keys, duplicate ids, unknown needs and cycles are rejected at load with a message that names the file, the step and the fix; nothing runs. `#` is reserved for shard ids and refused in an id you write.

## Split steps

A long test step finishes when its slowest package finishes. `split` cuts it into shards that each take about `target`, run in parallel like any other step, and finish together.

```sh
shinsoku run --serial --label reference    # the unsplit reference; records the time of every package and test
shinsoku run --dry                         # the shards, their estimates and the balance
shinsoku verify                            # every package and test is in exactly one shard
shinsoku run                               # the shards run in parallel; times are recorded again
shinsoku compare                           # SAME: the same tests ran, with the same results
```

```text
wave 1
  vet
  test#01  est 700ms
  test#02  est 600ms
  test#03  est 310ms
wave 2
  done     needs test#01,test#02,test#03
split test by gotest: 3 shards, est max 700ms min 310ms, balance 0.44
```

- **Shards.** A split step is planned when it becomes ready, after every step it needs has passed, in the directory (or the worktree) where its shards run: a package or a test generated by a need is planned like any other. Its packages are listed once, then, and that list is frozen: every shard names its packages, and the completeness check judges the shards against that list, so a package a test creates while the shards run is never picked up. Its `flags`, `command` and `GOFLAGS` are checked again then, in serial and parallel runs alike, so a `GOFLAGS` a need writes fails the step with the same reason in both modes. It becomes `test#01` … `test#NN` (zero padded, numbered from the slowest estimate). Each shard inherits `dir`, `env`, `needs`, `locks` and `isolate`; the step's `timeout` binds the shards together. A step that `needs: [test]` waits for every shard and for the completeness check. The same recorded times always give the same shards. `shinsoku plan` and `shinsoku verify` plan before anything runs, so for a split step with `needs` their shards are an estimate, and they say so.
- **Whole packages by default.** A package is never cut by test unless the step says `split: {tests: true}`: a package's tests then share one process, its `TestMain`, its process-wide state and its `-timeout`, exactly as in the serial run. A package over the target stays whole, and `shinsoku plan` names it with its time (`example.com/m/p over target, whole (est 20s)`), so you see what to split in the code.
- **Cutting by test.** With `tests: true`, a package over the target is cut by top-level test, and its tests run in separate processes: they must not depend on one another, on shared process state or on one package timeout. `shinsoku plan` and `shinsoku run` say so once, and the proof against the serial run (`shinsoku compare`) stays the judge. A package whose test names do not fit in one 64 KiB `-run` pattern stays whole, with a plan note.
- **Timeouts.** The step's `timeout:` is one budget for the whole group, spent only while at least one of its shards runs: time when none of its shards runs (all wait for a free job slot or a lock) is not counted. When it is spent every running and pending shard is `timed-out`, and so is the step. `-timeout` in `flags` bounds one package binary in both modes, and it is refused with `tests: true`, because a cut package runs in several processes that no `-timeout` bounds together. Time limits are outside the parity claim: see [Proving a split step](#proving-a-split-step).
- **No package.** When the patterns match no package (an empty module, a directory without Go files, every package excluded by build tags), the step runs its unsplit command as its only shard, so it fails with `no packages to test` exactly as the serial run does.
- **Nothing is left out.** For every package cut by test, a bucket runs that package with `-skip` of every listed test, so a test the listing did not see still runs. When all shards have ended, shinsoku fails the step, as `<id>#check` with its own log, when a package of the frozen list ran in no shard, a package outside it ran, a whole package ran in two shards or a test ran in two; every test of a package the plan cut is checked. A shard command longer than 32 KiB is written to `steps/<shard id>.<n>.sh` in the run folder and run as `sh <file>`, so no command line grows past the kernel's limit for one argument.
- **Times.** After every run, the time of each unit is recorded in `.shinsoku/times/<step id>.json` (packages and top-level tests for `gotest`), merged over the earlier record; for a split step only when every shard passed and its completeness check passed. A package whose shard never passes is never measured: `shinsoku plan` names the packages it estimates without a time. A cached result (`(cached)`) never replaces a measured time. A times file that cannot be read is treated as no times, with a warning. With no recorded time for any listed unit, the units are spread evenly by count over `--concurrency` shards and `shinsoku plan` says `UNBALANCED` until one run has completed. Delete the file to start over.
- **Locks.** Shards of a step with `locks` hold the same lock and run one at a time; `shinsoku plan` warns about it. Give the shards their own cache instead when you can.
- **The reference.** `shinsoku run --serial` runs the step unsplit, as one command, so the serial run stays the reference.
- **A plan that cannot be made.** When `shinsoku run` cannot plan a split step (for example `go list` fails on a broken import), it says so in one line and runs the step unsplit as its only shard, so the failure shows up in the step log like on the serial run. `shinsoku plan` and `shinsoku verify` stay strict and stop there. A split option that breaks a rule is a configuration error everywhere.

### The gotest splitter

| Option | Meaning |
|---|---|
| `packages` | Package patterns, default `["./..."]` |
| `flags` | Flags of `go test`, for example `"-race -count=1 -timeout 75m"`. They must hold `-count=1`, so no shard replays a cached result. Only flags shinsoku knows to be safe when the package list is divided pass, written literally (`-name`, `-name=value`, `-name value`, one or two dashes; `test.` only before a flag `go help testflag` documents): `-count`, `-race`, `-msan`, `-asan`, `-short`, `-v`, `-x`, `-work`, `-a`, `-fullpath`, `-parallel`, `-shuffle`, `-cpu`, `-timeout`, `-tags`, `-vet`, `-mod`, `-modfile`, `-modcacherw`, `-overlay`, `-trimpath`, `-buildvcs`, `-cover`, `-covermode`, `-coverpkg`, `-ldflags`, `-gcflags=all=…`, `-asmflags=all=…`, `-benchmem`, `-benchtime` and the profile rates; the reason for each is in `splitter/gotest/flags.go`. Anything else is refused before anything runs, naming the field: an unknown flag, a word that is not a flag (packages go in `packages`), and any shell character (`$`, backticks, quotes, backslashes, `;`, `\|`, `&`, `<`, `>`, parentheses, globs, a leading `~` or `#`), because the shell would change the field after shinsoku checked it. `-run`, `-skip`, `-json` and `-list` are refused: shinsoku sets them per shard. `-p` is refused: shards already run packages side by side, so give tests that must not overlap a `locks:` entry, or leave the step unsplit. `-bench`, `-fuzz`, `-failfast`, `-args`, `-c`, `-n`, `-exec`, `-toolexec` and the flags that write one file (`-coverprofile`, `-cpuprofile`, `-memprofile`, `-blockprofile`, `-mutexprofile`, `-trace`, `-outputdir`, `-o`) are refused with the reason. The same check holds for `GOFLAGS`, split by go's own quoting rules, both in the step's `env` and as `go env GOFLAGS` reports it in the project directory when the run starts, in serial and parallel runs alike. The build flags among them (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`) are also passed to `go list` and `go test -list`, so planning sees the files the shards compile |
| `tests` | `true` lets a package over the target be cut by top-level test (see [Split steps](#split-steps)); default `false`, packages stay whole |
| `allow-cached` | `true` accepts `flags` without `-count=1`: shards may replay cached results, and those record no time |
| `command` | The command template, in one of two shapes. `go test <flags> {flags} {packages}`: the words before `{flags}` are `go test` flags, checked like `flags` and merged in front of them for the listing and every shard, so go's last-wins rule holds (`go` by that name only, no word between `go` and `test`). `<program> <words> {packages} -- {flags}` is a wrapper such as `.bin/vxtest --all {packages} -- {flags}`; a launcher (`env`, `sh`, `bash`, `sudo`, `nice`, `xargs`, …) or a first word with `=` is refused: put environment in `env:` and call the wrapper directly. Listing always uses `go list` and `go test -list` |

A wrapper command always runs unsplit, as one shard, with a notice: shinsoku cannot see which packages and tests the wrapper selects, so it cannot prove a split of it.
Proving that split against the unsplit run (`shinsoku verify --prove <task>`) is not implemented yet and is refused.
To split a wrapper's tests now, call `go test` in `command` and keep the wrapper's setup in a need.

`run` must be exactly the `command` with the flags and the packages filled in; shinsoku refuses the file otherwise and prints the `run` to write, so the unsplit and the split runs test the same packages with the same flags. Packages are packed whole by their recorded time; with `tests: true`, a package slower than `target` is cut by top-level test with an anchored `-run` pattern. Every command, unsplit or shard, is the `command` with `-json` in front of the flags, `> "$SHINSOKU_RESULTS"`: shinsoku keeps the stream next to the step log as `steps/<id>.json`, writes its text into `steps/<id>.log` after the step ends (so the log reads like plain `go test` output, compile errors included), and reads times and test results from it. `shinsoku plan`, `shinsoku run` and `shinsoku verify` run `go list` and `go test -list`, which compile the test binaries and run them to list their tests: package `init` functions and `TestMain` run during planning. With a warm build cache that takes seconds, cheap enough for a pre-push hook. When a listing fails, the error ends with the last lines of its stderr.

## Isolation

A step that writes into the tree (generated code, a formatter that rewrites files, a build that drops artefacts beside the sources) can break another step that reads the tree at the same time. `isolate: worktree` runs such a step in its own `git worktree add --detach` of `HEAD`, outside the project, under `<user cache>/shinsoku/worktrees/<project>/<run>/<id>`, so no other step sees its files. The worktree is removed when the step passes or the run is cancelled and kept, with its path in the log and in `report.json`, when it fails; remove a kept one with `git worktree remove <path>`. A command that exits 127 in a worktree gets a hint: the file it needs is probably made by a need or untracked. When the project is a subdirectory of its repository, the step runs in the same subdirectory of the worktree.

A worktree holds `HEAD`, not your uncommitted changes, so `shinsoku run` refuses an isolated step when the project is not a git repository or the tree is dirty. `--allow-dirty` runs `HEAD` anyway; an isolated split step is then planned in a worktree of `HEAD` too, so it plans what it runs. `.shinsoku` never counts as a change. A fresh worktree also starts without ignored files (`node_modules`, build output): the step must create what it needs.

Use a `lock` instead when two steps share one resource that cannot be copied (a port, a database, a cache directory), or when the step must see your uncommitted changes. Use `isolate` when a step's writes into the tree are the problem.

## From mise

`shinsoku init --from mise:<task>` reads `mise tasks info <task> --json`. Each top-level entry of the task's `run` becomes one step, chained in file order as mise runs them (each needs the one before); `shinsoku init` prints the chain and how to release it, `--independent <entry>|all`. An id is never written with `#`:

- a command becomes a step with that command;
- a `{ task = "x" }` entry becomes the step `x`, whose `run` is the leaf command list of `x`, with nested tasks expanded in place; a nested task with another `dir` or `env` gets a `cd` and `export` prefix;
- a task's `depends` become `needs` on a step created once for each dependency, placed before its first user.

`{ tasks = [...] }` groups, `depends_post`, `wait_for`, a custom `shell` and a `run` that starts with `#!` (a script mise runs as a file with its own interpreter) are refused with a fix, because `shinsoku.yml` has no equivalent. Read the generated file before the first run: two steps that write the same files need a lock or a `needs`.

A nested task with many commands becomes one long serial step. `--expand lint` turns each command of the task `lint` into its own step; `--expand all` does it for every task step. The ids are `lint-<tool>` when the command starts with a tool name (`lint-go-vet`, `lint-golangci-lint`, or `lint-<nested task>` for a command of a nested task) and `lint-01`, `lint-02` … otherwise. By default each command step needs the one before it, in file order, so the behaviour is unchanged, and a step that needed `lint` needs its last command. `--independent lint` (or `all`) also expands the task but drops that chain: declare it only for commands that do not depend on each other; a step that needed `lint` then needs every command step.

```sh
shinsoku init --from mise:check --expand lint --independent test
```

## Selection and how it earns trust

A change to one package does not need the whole check. `shinsoku run --affected` runs only the steps, and the packages of a split step, that the files changed since the merge base of `--base` (default: the default branch) and `HEAD` can reach. A faster path is only valid if it fails and passes exactly where the full path does, so `shinsoku` never takes a selection on its word: each step's selection runs in shadow next to the full run, is counted, and narrows a real run only after it has agreed often enough in a row.

```yaml
version: 1
gates:
  check:
    always: [go.work, "tools/**"]
    trust: {agreements: 30}
    steps:
      - id: docs
        run: mise run docs
        inputs: ["docs/**", "!docs/drafts/**"]
      - id: test
        run: go test -race -count=1 ./...
        inputs: ["**/*.go", "**/testdata/**", "go.mod", "go.sum"]
        select: gotest
        split: {by: gotest, target: 2m, flags: "-race -count=1"}
```

### What a change reaches

The changed files are those between the merge base of `--base` and `HEAD`, plus staged, unstaged and untracked files (a rename counts as its old and its new path; files under `.shinsoku/` never count). Each step is then decided in this order, and the rule that decided is written into the report:

1. **Every step.** A changed file that matches `always` reaches every step. `shinsoku.yml`, `shinsoku.json`, the mise files (`mise.toml`, `.mise.toml`, `mise.*.toml`, `.config/mise/…`), `.tool-versions`, `Makefile`, `justfile` and `Taskfile.yml` are always in the list; yours adds to it. When the changed files cannot be known (no merge base, as in a shallow clone), every step is affected too.
2. **No rule.** A step with no `inputs` and no `select` is always affected.
3. **`inputs`.** Globs relative to the project root: `*` and `?` inside a folder, `**` across folders, a trailing `/` for a whole folder, `!` to exclude. The last pattern that matches a file decides. `*.md` matches only at the root; write `**/*.md` for any folder. A step whose inputs match no changed file is `unaffected`. Inputs must cover what the step reads, including what its `needs` produce.
4. **`select`.** A selector gets the changed files (only those matching `inputs` when the step has them) and answers "all", the units the change reaches, or none. On a split step by the same splitter, the shards are planned again over those units only: the frozen list holds only those units, never the step's whole pattern, and the completeness check judges the shards against them, so a unit the selection left out that runs anyway fails the step as `<id>#check`, as a reached unit that ran in no shard does.

A step that a running step `needs` always runs. Unknown or unmappable changes always widen, never narrow.

#### The gotest selector

`select: gotest` lists the step's packages with `go list -deps -test -json` (with the build flags of `flags`, as the splitter does) and returns every listed package that a changed package reaches, through its imports or its tests' imports. A changed file maps to every package that embeds it (`EmbedFiles`, `TestEmbedFiles`, `XTestEmbedFiles`) and to the package of its nearest folder, so `testdata/` and other non-Go files under a package count for that package. It answers "all" for `go.mod`, `go.sum`, `go.work`, `vendor/`, a file in no package, a file outside the project and any `go list` error. `packages` and `flags` default to those of a `gotest` split on the same step. On a step that is not split, `flags` may hold only the build flags that reach `go list` (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`), written literally; anything else is refused. On a split step the split's flag check runs first, before any listing, for `run`, `--filter`, `plan`, `shadow` and `ls --packages`. A change to a package's test file also reaches the packages that import it: the selector works at package level and errs wide.

### Running only what a change reaches

```sh
shinsoku run --affected --dry    # each step's decision and its rule; what forced every step
shinsoku run --affected          # only trusted selections narrow; every other step runs in full and says why
```

```text
since main: 1 file changed from merge base eb0fa2e91f17
affected   vet  inputs: "**/*.go" matched c/c.go
narrowed   test  gotest: 1 of 3 packages reached
unaffected docs  inputs: no changed file matches
```

A step that does not run is recorded with the status `unaffected` and the rule as its reason. It is never counted as passed: `shinsoku report` lists it apart (`UNAFFECTED docs: inputs: no changed file matches`), the summary counts it apart (`PASSED in 2.1s (3 ran, 1 unaffected)`), and `shinsoku compare` against a full run shows it as a `DIFF`. A run where nothing is affected exits 0 with `NOTHING AFFECTED` and the run status `unaffected`, not `passed`. A step that ran and failed fails the run as always. `--affected` refuses `--serial`, which stays the full reference; named tasks and `--only` are applied first, then `--filter`, then the selection.

### Shadow: earning trust

```sh
shinsoku shadow                   # the selection against the default branch, then the full run, then the comparison
shinsoku shadow status            # streaks, misses, flakes, time saved
```

`shinsoku shadow` runs the selection as it is, trusted or not, then the full gate on the same tree. Both runs record the tree hash of the files they saw (`git` in `report.json`), and shadow hashes the tree again when the full run ends; when a head or a tree differs, because a step wrote a file that is not ignored or the tree was edited meanwhile, shadow stops, exits 1 and writes nothing, since two runs of different files prove nothing about the selection. A full-run step whose command, folder and isolation are identical to one the selection already ran reuses its result and is marked `reused_from` in the full run's `report.json` (`--independent-full` reruns it); a reused shard's results still feed the completeness check. Then, for each step of the file, by status, exit code, package result and test result:

- **AGREE**: every package and test the selection ran ended as in the full run, and every package or test that failed in the full run was among them. Packages the selection left out may only have passed.
- **MISS**: the full run failed on a step or a test the selection skipped; printed with the step, the tests and the changed files.
- **DIFFER**: the selection failed where the full run passed (its completeness check included), or the reverse, or a package or test both ran ended differently or ran on one side only.
- **FLAKY**: a disagreement that did not come back when the differing step ran once more on both sides (`--confirm`, on by default).
- **UNPROVEN**: a side was cancelled, timed out or stopped, or a shard that ran left no results, so the step proves nothing either way.

```text
AGREE  vet  selection affected, passed vs full passed
MISS   test  selection narrowed, passed vs full failed: failed in the full run outside the selection: example.com/m/b, example.com/m/b.TestB; confirmed by a rerun
       changed: a/a.go
MISS: the selection disagreed with the full run on 1 step of 2; their streaks are reset
```

Each shadow run appends one JSON line to `.shinsoku/shadow/ledger.jsonl`: the commit, the tree hash, the merge base, the count and a hash of the changed files, the two run names and, per step, whether it was selected, both statuses, the verdict and the wall saved. A cancelled or refused shadow run writes nothing. `shinsoku shadow status` reads it: an agreement extends a step's streak only when the selection actually narrowed or skipped that step, and only once per tree and set of changed files (per commit for a line without a tree), so a step that ran whole, or the same change shadowed again, earns nothing, while the same commit with other uncommitted content is a new proof; a miss or a differ resets the streak to zero; a flaky or unproven line leaves it as it was, and flaky lines are listed.

### Trust

`trust: {agreements: N}` on a gate lets `shinsoku run --affected` narrow a step only once its streak reaches `N`. Below it, or without `trust`, the step runs in full and the run says why (`selection not trusted yet (12 agreements in a row, trust needs 30)`). So a selection goes from shadow to enforced step by step, and a single miss sends it back to shadow. `--force-selection` narrows every step anyway, for experiments; the report records it (`"forced": true`).

The ledger lives in the checkout, so a fresh clone, a CI runner included, starts with no trust; keep running `shinsoku shadow` where the ledger is kept.

## Run records

Every run writes `.shinsoku/runs/<UTC time>-<short head commit, nocommit or nogit>-<serial|parallel>[-label]/`, with `report.json` and `steps/<id>.log`. A folder is never overwritten: a second run in the same second gets a `-2` suffix.

`report.json`, schema 1:

| Field | Meaning |
|---|---|
| `schema` | Schema version, `1` |
| `tool`, `version` | `shinsoku` and its version |
| `name` | Folder name of the run |
| `shinsoku`, `label` | The shinsoku run and the `--label` |
| `git` | `{ "head": short commit, empty before the first commit, "dirty": true when the tree had changes, "tree": the hash of every tracked and untracked, not ignored file as it was on disk }`, or `null` outside a repository. The tree hash is built from the raw bytes on disk of every path the index lists or `git ls-files --others --exclude-standard` finds, hashed with no filter, so no `.gitattributes` (`eol`, `text`, `ident`, `filter`), `core.autocrlf`, fsmonitor hook, untracked cache or index bit (skip-worktree, assume-unchanged) changes what is hashed; the executable bit and symlink text count. It is written into a temporary index and object directory removed afterwards: the project's index and `.git/objects` are never touched, and `git status` runs with `--no-optional-locks`. A sparse checkout has files missing on disk, so its `tree` is empty. Nested repositories and submodules are hashed the same way and folded in, and so is the content of the target of every symlink that points outside the repository. When the hash cannot be made (an empty nested repository, a symlink to a directory outside the repository), `tree` is empty |
| `inputs` | A hash of `go version`, of every key of `go env -json` (run once with the process environment and once with each distinct step `env`, so a `GOENV` file a step reads counts), of the `go.work` and `go.work.sum` content `GOWORK` names, and of the `env` of every step; `GODEBUG` from the environment counts through `go env`. Four keys are left out, each with its reason in `app/inputs.go`: `GOGCCFLAGS` (it embeds a temporary directory new on every call), `GOCACHE`, `GOMODCACHE` and `GOTMPDIR` (paths whose content never changes a result). `go` missing counts as one value |
| `mode`, `jobs`, `fail_fast` | `serial` or `parallel`, the jobs limit, whether `--continue=false` was set |
| `host_cpus` | CPUs of the machine |
| `start`, `wall_ms` | Start time (UTC) and wall time of the run |
| `status` | `passed`, `failed`, `cancelled` after Ctrl-C, or `unaffected` when `--affected` left nothing to run; absent while the run is still going or after shinsoku was killed: `report.json` is written when the run starts, and `shinsoku report` and `shinsoku compare` then say the run did not finish |
| `selection` | With `--affected`: `since`, the merge `base`, `changed` (count), `changed_hash`, `all` (what made every step affected), `forced`, `trust` and per step `{id, decision, rule, units, streak}`; `decision` is `affected`, `narrowed`, `unaffected` or `full` (narrowed or unaffected by the selection, but not trusted) |
| `steps[]` | One entry per step, in file order |

Each step:

| Field | Meaning |
|---|---|
| `id`, `run`, `dir`, `needs`, `locks` | The step as it ran |
| `status` | `passed`, `failed`, `skipped`, `timed-out`, `cancelled` or `unaffected` (not run because the change does not reach it; never a pass) |
| `reason` | Why it did not pass: the failing command, the failed need |
| `stopped` | `true` when it was skipped because the run stopped (`--continue=false`, Ctrl-C), not because a need failed |
| `whole` | For the shards of a split step: the unsplit command they stand for |
| `exit_code` | Exit code of the last command run; `-1` when the step never started or was killed |
| `start_offset_ms`, `wall_ms` | When it started after the run start, and how long it took |
| `user_cpu_ms`, `system_cpu_ms`, `peak_rss_kib` | CPU time and peak resident memory of its processes, from `wait4` |
| `log` | Log path relative to the run folder, absent when the step never started |
| `isolate`, `worktree` | `worktree` for an isolated step, and the path of its worktree when it failed and was kept |
| `split_of`, `splitter` | For a shard, and for the unsplit form of a split step in a serial run: the split step's id and the splitter |
| `estimate_ms` | The shard's estimated time from the recorded times; absent while none is recorded |
| `results` | The kept machine-readable results of a split step's command, `steps/<id>.json` |
| `reused_from` | In a shadow full run, the run whose identical step result was reused |

A split step also writes `.shinsoku/times/<step id>.json`: `{ "schema": 1, "step", "splitter", "units_ms": { unit: milliseconds } }`, for `gotest` one entry per package (`example.com/m/pkg`) and per top-level test (`example.com/m/pkg TestName`).

The values of a step's `env` are not copied into `report.json`. Commands are recorded as written, including the `export` prefixes `shinsoku init --from mise` generates for nested tasks.

## Proving a parallel gate

A parallel check is only worth having if it fails and passes exactly where the serial one does.

1. On a clean tree, run the reference: `shinsoku run --serial --label reference`.
2. Run the parallel gate on the same tree: `shinsoku run`.
3. `shinsoku compare` (or `shinsoku compare <reference> <parallel>`) must print `SAME` for every step and exit 0. It compares the command list, the status and the exit code of each step. It first checks the runs themselves: a run that did not finish, a cancelled run, another gate, another head commit, another tree hash, another dirty flag, a tree that could not be hashed, runs outside git, or another `inputs` hash (go version, `go env`, `go.work`, the env of a step) is a `DIFF` on a `run` row, because SAME needs proof that both runs saw the same files and toolchain. `--allow-different-tree` accepts another or an unknown tree and prints a `note` that says so. What the proof covers: every tracked file and every untracked file that is not ignored, in the whole repository and its nested repositories, except `.shinsoku`, whatever the index marks unchanged; the content of symlink targets outside the repository; the toolchain and environment in `inputs`. What it does not cover: ignored files (build output, `node_modules`, a `.env`), other variables of the process environment, files outside the repository reached other than through a tracked symlink, the network and the clock. A step that generates files the repository does not ignore changes the tree of the next run, so ignore generated output (or remove it between runs), and keep ignored inputs the same between the two runs yourself. Time limits are outside the claim: a step that timed out is not comparable, so it is a `DIFF`, never `SAME`, and compare prints a note that says so; a parallel run may pass where the serial one timed out only because it is faster. A step that was cancelled or skipped because the run stopped proves nothing and is a `DIFF`; one skipped because a need failed on both sides is `SAME`.
4. Break one step on purpose (an environment variable a step tests, or an edited file), run both again and check that `shinsoku compare` reports the same failure on both sides, and that comparing a passing run with the broken one prints `DIFF` for that step.
5. A `DIFF` on a passing tree means two steps interfere: add a `lock` for the resource they share, or a `needs` for the order they rely on, and repeat.

`shinsoku report` on both runs shows the total wall time against the sum of step walls: the ratio is how much parallelism the gate got.

### Proving a split step

A split step is one row of `shinsoku compare`, whatever the number of shards on each side, and it is `SAME` only when all hold:

- **The command.** The unsplit command the shards stand for is the serial one: a split run with `-race` dropped is a `DIFF`.

- **The outcome.** The unsplit step passed and every shard passed, or the unsplit step failed and at least one shard failed. One skipped on both sides is also `SAME`.
- **The tests.** Read from the `-json` streams kept in both run folders, the same tests and subtests ran, each with the same result (`pass`, `fail`, `skip`). A test that ran on one side only is a `DIFF` that names it (`only in <run>: example.com/m/pkg.TestX`); a test that ran a different number of times on the two sides, as a doubled shard would, is a `DIFF` (`ran a different number of times`); a test that passed on one side and failed on the other is a `DIFF` (`result differs`). A missing stream of a part that ran is a `DIFF`, never a pass.
- **The packages.** Each package has the same result on both sides, aggregated over the shards that ran it: `pass`, `fail` (a failing `TestMain` or `init` included), `build-failed` or `no-tests`; a package reported on one side only is a `DIFF`.

```text
SAME  vet
SAME  test  (passed, 1 part vs 3 parts, 6 tests agree)
SAME  done
SAME: 3 steps agree between 20261207T202901Z-nogit-serial-reference and 20261207T202903Z-nogit-parallel
```

This is the proof that splitting dropped and doubled nothing on the tree it ran on. `shinsoku verify` makes the same promise before anything runs: it lists every package and every top-level test again and checks that each falls in exactly one shard (for example that `-run '^(TestFoo)$'` does not also catch `TestFooBar`). Run `shinsoku verify` in the pre-push hook, and the serial reference with `shinsoku compare` whenever the shards change shape: after a big move of times, a new package, or a change of `target`.

## License

[MIT](LICENSE).
