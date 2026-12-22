# vtc for agents

How a coding agent drives `vtc`: the commands to call, the JSON they print, the exit statuses and the error codes. The [README](README.md) is the full reference; this file is the contract an agent can rely on.

## Install and run

```sh
git clone https://github.com/versatile-sh/vtc.git && cd vtc
go build -o ~/.local/bin/vtc ./cmd/vtc
vtc ls --json          # the tasks of the gate in vtc.yml
vtc plan --json        # what a run would do, without running it
vtc run --json         # run the gate; the report on stdout, live lines on stderr
```

Every command reads `vtc.yml` from the current folder, or from `--cwd <dir>`. `vtc help <command>` prints the flags of a command. To work on vtc itself: `go build ./...`, then `mise run check` (lint, race tests, Semgrep).

## Rules for a reliable caller

- Pass `--json` to every command that prints a result. Human output is for people: its wording may change, JSON keys do not.
- Read stdout only on exit status 0 or 1. On status 2 stdout is empty and stderr holds the error (the one exception is `config check --json`, below).
- With `--json`, an error is one compact JSON line on stderr (below), and always its last line; earlier stderr lines, such as the live lines of `run --json`, are for people.
- Never parse colours: they appear only on a terminal and never when `NO_COLOR` is set.

## Commands that print JSON

| Command | Prints |
|---|---|
| `run --json` | The run report at the end: status, wall and CPU time, one entry per step with its status, exit code and log; `order` is `failure-first` when the run started its ready steps by history, `first_failure` is `{id, at_ms}` of the first step or shard that failed |
| `plan --json` | The waves, the shards with their units and estimates, and the selection with `--affected` |
| `config check --json` | `vtc.config.check`: `ok`, the gate and step counts and every problem with `file`, `line`, `key`, `message` and `fix`. Unlike other commands, on a problem it prints the document on stdout and exits 2 with the error line on stderr, so read both |
| `ls --json` | `{"gate", "tasks"}`: each task's commands, folder, needs, split and selector; `--packages` adds its Go packages |
| `report [run] --json` | A recorded run, the same document as `run --json` |
| `compare [a [b]] --json` | `SAME` or `DIFF` per step, with the reason |
| `shadow status --json` | Per step: agreements in a row, whether it is trusted, misses, flakes, time saved |
| `explain <name> --json` | Why a task, package or test runs or is left out; or one error code |
| `explain --codes --json` | `{"codes"}`: every error code |
| `verify --json` | Each split step: whether its shards cover every unit exactly once |
| `inputs <task> --json [--hash]` | The files and variables a task reads, and with `--hash` their digest |
| `plan <task> --shards n --json` | The CI plan written: its file, the shards with their unit counts and estimates; `--select-from <file\|->` plans only the units of a `vtc.selection/1` document (README, "The selection contract"), refusing a mismatch with exit 2 and `VTC-E031` |
| `check <plan> <record...> --json` | The CI verdict: complete, passed, each shard's state, missing units, problems |
| `spec plan <task> --shards n --json` | `vtc.spec.plan`: the specs with their estimates and the shards of a step split by `spec` or `cypress` |
| `runs --json`, `runs <run> --json`, `runs trends --json` | The run records, newest first (`vtc.runs`); one record (`vtc.run`); the slowest tests over the last records and the tests flaky on one tree or commit (`vtc.runs.trends`) |
| `history --json`, `times --json`, `flaky --json`, `doctor --json`, `version --json` | Past runs, slowest units, flaky tests, environment checks, the build |
| `schema [name] --json` | The shape of every document above |

## JSON schemas

`vtc schema` prints every JSON document by name and version (`vtc.check/1`), with each key path and its type; `vtc schema <name>` prints one, and `--json` prints them as data. Within a version a key is never renamed, removed or retyped; new keys may be added, so ignore keys you do not know. A key marked `?` may be absent; an array may be `null` when it is empty. The documents added for agents (`vtc.error`, `check`, `verify`, `inputs`, `shardplan`) carry `"schema": "<name>/<version>"`; the run report carries its own integer `schema`. A test holds every shape against a golden copy: a change of shape fails it, shows as a diff of the golden in review, and its message asks for a new version.

## Files an agent can read

| File | Document |
|---|---|
| `.vtc/runs/<run>/report.json` | `vtc.report`, the same as `run --json` without `dir` |
| `.vtc/plan.json` | `vtc.ci.plan`, written by `plan <task> --shards n`; with `--select-from` it carries a `selection` block (selector, proof, counts, digest of the unselected units) |
| `<record dir>/record.json` | `vtc.ci.record`, written by `test --shard i` |
| `.vtc/spec-plan.json` | `vtc.spec.plan`, written by `spec plan <task> --shards n` |
| `.vtc/spec/<i>/record.json`, `results.json` | `vtc.spec.record` and `vtc.spec.results`, written by `spec test --shard i`: each spec with its tests, attempts and, for Cypress, media paths relative to the folder, in `not_run` the specs that a shard did not run to their end, because of `max-failures`, a cancel or the `timeout` of the step, with the reason, and `from_attempt` on a spec that passed in an earlier attempt and did not run again (`--earlier`) |
| `.vtc/spec/<i>/progress.ndjson` | `vtc.spec.progress`, one per line, appended by `spec test --shard i` while it runs: `start`, then each spec as it is `running` and as it ended, then `end` |
| `.vtc/runs/<run>/run.json` | `vtc.run`, one per `run` and per `test --shard i`: outcomes, times, CPU, memory, cache, flaky labels and hints, with no command or environment value; `VTC_RUN_RECORDS=<n>` caps how many are kept (default 200, `0` writes none). With `OTEL_EXPORTER_OTLP_ENDPOINT` set, the same record is also sent to an OpenTelemetry collector (README, "OpenTelemetry") |

`test --shard`, `times merge`, `init`, `jest`, `playwright` and `spec test`, `spec check` and `spec times merge` print progress, not a document: read the files they write.

## Asking why

`vtc explain` answers with the same selection `run` takes:

```sh
vtc explain unit --json                     # a task: what it runs, whether it runs next and why, its last pass
vtc explain ./internal/store --affected     # a package: which step covers it and whether the change reaches it
vtc explain store.TestSaveOrder             # a test: selected with its package
vtc explain VTC-E010                        # an error code: cause and fix
```

A name that is a task of the gate explains the task; `./name` always names a package. The `outcome` of a task is `runs`, `narrowed` (only `units` run) or `skipped`, and `reason` is the rule that decided it.

## Changed by default

`jest run` runs everything, and with `--affected` what a change reaches. `run`, `playwright plan` and `vitest run` run only what a change reaches and run everything, printing `scope    all: <why>` on stdout (stderr with `run --json`), when they cannot prove less. `--all` forces the full run. Naming a base (`--affected`, `--since`, `--base`) behaves differently per command: `run`, `jest run`, `playwright plan` and `vitest run` refuse `--all` with it, and none of them stops widening on an unmappable change or a missing merge base. The table is in the README, "Changed by default".

## Making the tests faster

```sh
vtc profile --top 5     # run the gate once, then write .vtc/profile/<run>/report.json and report.md
vtc profile --last      # the same for the last finished run, without running anything
```

Read `report.md` first: its findings are ordered by the time at stake, each with its evidence, its metrics and the class of fix. `report.json` holds the same facts (schema in the README, "Profiling for agents"). Work one finding at a time and prove each change with `vtc run` before and after and `vtc compare`. A run of at least 10s prints one `vtc hint:` line on stderr when it sees a bottleneck; `VTC_HINTS=0` turns it off. Neither file holds a step command or an environment value.

## Exit status

| Status | Meaning |
|---|---|
| 0 | Passed, nothing affected, `SAME`, verified, or the selection agreed |
| 1 | A verdict, not an error: a step failed, `DIFF`, a split drops or doubles work, a shard failed, or the selection missed. The JSON document on stdout says which |
| 2 | An error: nothing ran. It has a code below |

`go-test` returns the status of `go test` itself.

## Go test engine

The shards of a split `go test` step, and an unsplit step that is one plain `go test`, run through `vxtest` by default when a binary is found (`VTC_VXTEST`, else `PATH`); with no binary it runs in process (not on Windows), because the pinned vxc recovers the panic of every goroutine it starts. On Linux `internal/exec/local` hands such a shard command to the `app` inliner (`app/inline.go`), which runs it in the `run` process when it is the only step running; its usage comes from `getrusage` deltas and a `/proc` sampler (`internal/exec/local/meter_linux.go`). To run `go test` instead, set `engine: go` on the step, `VTC_ENGINE=go` or `VTC_VXTEST=off`. `VTC_VXTEST_BUILD=go` keeps the engine but builds through `go test -c` instead of its own scheduler. The unsplit reference run (`--serial`) is always `go test`.

### Bumping vxc

The in-process engine is the `vxc/test` module that `go.mod` pins, so a bench run measures that pin, not vxc main. In CI, on a branch, a test fails when a pinned commit is over 10 days old; a release of vxc/test can be pinned too (`VXTEST_REV = "test/vX.Y.Z"`). To bump: `go get github.com/versatile-sh/vxc/test@main github.com/versatile-sh/vxc/kit@main github.com/versatile-sh/vxc/parser@main`, then set `VXTEST_REV` in `mise.toml` to the full commit and `port.GoModVersions` to the new pseudo-version; `go build ./...` and the pin tests must pass.

## Errors

With `--json` anywhere on the command line, an error is printed as one line on stderr:

```json
{"schema":"vtc.error/1","code":"VTC-E010","exit":2,"message":"no vtc.yml in /work/app (fix: vtc init)","cause":"the project has no vtc.yml in the folder vtc runs in","fix":"run vtc init, or pass --cwd <dir> of the project"}
```

`code`, `exit`, `cause` and `fix` are stable per code; `message` names the case. Without `--json` the error is the human line, unchanged.

### Error codes

| Code | Cause | Fix |
|---|---|---|
| `VTC-E001` | The first word is not a vtc command | `vtc --help` lists the commands |
| `VTC-E002` | A flag is unknown, misspelled or missing its value | `vtc help <command>` |
| `VTC-E003` | The arguments or flag values do not fit the command | Read the message, then `vtc help <command>` |
| `VTC-E010` | No `vtc.yml` in the folder | `vtc init`, or `--cwd <dir>` |
| `VTC-E011` | `vtc.yml` breaks a rule, or a revision (`--base`, `--since`) does not exist | Fix the place the message names, then `vtc ls` |
| `VTC-E012` | The gate is unknown, or several gates exist and none is called `check` | `--gate <name>` |
| `VTC-E013` | The folder holds the task runner's configuration, which vtc does not read | Write the gate in `vtc.yml` |
| `VTC-E014` | No task, step, package, error code or JSON document has the name given | `vtc ls`, `vtc ls --packages`, `vtc schema` |
| `VTC-E020` | No run, or no run of that name, is recorded | `vtc run` first |
| `VTC-E021` | The run is still running, or stopped before it wrote its result | Wait, or start a new run |
| `VTC-E030` | A CI shard refused: this machine does not match the plan | Check out the planned commit; pin the same Go, `GOFLAGS` and vtc on every job |
| `VTC-E031` | A selection file for `plan --select-from` is refused: another schema major, task, splitter or commit, or a unit or test the listing does not hold | Make the selector write a `vtc.selection/1` document for this task, splitter and commit, naming only listed units and tests |
| `VTC-E040` | Interrupted before it finished | Run the command again |
| `VTC-E099` | An error with no code of its own: a file, git or tool failure | Fix the cause the message names |

`vtc explain --codes` prints this table from the binary itself. A released code never changes meaning; a new class of error gets a new code.
