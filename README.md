# gate-engine

`gate` runs your project's full check as parallel steps, in any language, and records the status, wall time, CPU time, peak memory and log of every step. It proves that the parallel run agrees with a serial run, so a faster check is never a different check.

## Install

Requires Go 1.27 or later, on Linux or macOS.

```sh
go install github.com/versatile-sh/gate-engine/cmd/gate@latest
```

## Quick start

A long serial check fails late, one step at a time, and leaves no record of which step failed or how long each took. `gate` runs what can run together, keeps going after a failure so one run reports every failing step, and keeps every run on disk.

```sh
gate init                              # writes gate.yml (from mise.toml's check task when there is one)
gate plan                              # the steps in waves: what can run together
gate run --serial --label reference    # the reference run, one step at a time, in file order
gate run                               # the parallel run
gate report                            # the last run: slowest steps, failures with the end of their logs
gate compare <reference run> <parallel run>
```

A run prints one line when a step starts and one when it ends:

```text
gate check: 4 steps, parallel, 8 jobs, run .gate/runs/20261207T200626Z-nogit-parallel
start    build
ok       build  300ms
start    lint
start    unit
ok       lint  500ms
ok       unit  600ms
start    integration
FAIL     integration  400ms  "sleep 0.4 && test -z \"$BREAK\"" exited 1  log .gate/runs/20261207T200626Z-nogit-parallel/steps/integration.log
FAILED in 1.31s: gate report 20261207T200626Z-nogit-parallel
```

`gate compare` prints one line per step and a verdict:

```text
SAME  build
SAME  lint
SAME  unit
DIFF  integration: status passed vs failed
DIFF: 1 of 4 steps differ between 20261207T200623Z-nogit-serial-reference and 20261207T200626Z-nogit-parallel
```

`gate` with no arguments prints the help. `plan`, `run`, `report` and `compare` take `--json`.

| Exit status | Meaning |
|---|---|
| 0 | Every step passed; `compare`: every step is the same |
| 1 | A step failed, timed out, was cancelled or skipped; `compare`: a step differs |
| 2 | Usage or configuration error; nothing ran |

### Commands

| Command | Does |
|---|---|
| `gate init [--from <source>:<arg>] [--force]` | Writes `gate.yml`. `--from mise:<task>` expands a mise task. Without `--from`, a `mise.toml` with a `check` task is used, otherwise a commented starter file is written. Refuses to overwrite without `--force`. Adds `.gate/` to `.gitignore` in a git repository |
| `gate plan [gate]` | Prints the steps in waves, with their needs and locks |
| `gate run [gate]` | Runs the gate. `--jobs N` (default half the CPUs), `--serial`, `--fail-fast`, `--only id,id` (with the steps they need), `--label text`, `--executor local` |
| `gate report [run]` | Prints the last run, or the named one |
| `gate compare <runA> <runB>` | `SAME` or `DIFF` per step |

The default gate is the only one in the file, or the one called `check`. A run is named by its folder name or its path.

### Under mise

`gate` runs each command with `sh -c` directly, not through mise. Run it where the project's tools are on `PATH`: in a shell with mise activated, or as `mise exec -- gate run`. Variables of mise's `[env]` section reach the steps only that way.

## gate.yml reference

```yaml
version: 1
gates:
  check:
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
      - id: test
        run: ["cmd one", "cmd two"]
```

| Key | Meaning |
|---|---|
| `version` | Always `1` |
| `gates` | Named gates; each has `steps`, a list run in file order when serial |
| `id` | Unique in the gate: letters, digits, `.`, `_`, `:` and `-`. Names the log file |
| `run` | One shell command, or a list run in order that stops at the first failure. Each runs with `sh -c` |
| `needs` | Ids that must pass first. A step whose need failed, timed out or was skipped is recorded as `skipped`, never as passed |
| `locks` | Named exclusive resources: two steps sharing a lock never run at the same time. Use them for a shared cache, a port, a database |
| `env` | Variables added to the inherited environment |
| `dir` | Working directory, relative to the project root |
| `timeout` | A Go duration (`90s`, `30m`). At the timeout the whole process group is killed and the step is `timed-out` |

Every step gets its own `TMPDIR` under its run folder, removed when the step passes. Ctrl-C kills the process group of every running step. Unknown keys, duplicate ids, unknown needs and cycles are rejected at load with a message that names the file, the step and the fix; nothing runs.

### From mise

`gate init --from mise:<task>` reads `mise tasks info <task> --json`. Each top-level entry of the task's `run` becomes one step, in file order:

- a command becomes a step with that command;
- a `{ task = "x" }` entry becomes the step `x`, whose `run` is the leaf command list of `x`, with nested tasks expanded in place; a nested task with another `dir` or `env` gets a `cd` and `export` prefix;
- a task's `depends` become `needs` on a step created once for each dependency, placed before its first user.

`{ tasks = [...] }` groups, `depends_post`, `wait_for` and a custom `shell` are refused with a fix, because `gate.yml` has no equivalent. Read the generated file before the first run: two steps that write the same files need a lock or a `needs`.

## Run records

Every run writes `.gate/runs/<UTC time>-<short head commit or nogit>-<serial|parallel>[-label]/`, with `report.json` and `steps/<id>.log`. A folder is never overwritten: a second run in the same second gets a `-2` suffix.

`report.json`, schema 1:

| Field | Meaning |
|---|---|
| `schema` | Schema version, `1` |
| `tool`, `version` | `gate` and its version |
| `name` | Folder name of the run |
| `gate`, `label` | The gate run and the `--label` |
| `git` | `{ "head": short commit, "dirty": true when the tree had changes }`, or `null` outside a repository |
| `mode`, `jobs`, `fail_fast` | `serial` or `parallel`, the jobs limit, whether `--fail-fast` was set |
| `host_cpus` | CPUs of the machine |
| `start`, `wall_ms` | Start time (UTC) and wall time of the run |
| `status` | `passed`, `failed`, or `cancelled` after Ctrl-C |
| `steps[]` | One entry per step, in file order |

Each step:

| Field | Meaning |
|---|---|
| `id`, `run`, `dir`, `needs`, `locks` | The step as it ran |
| `status` | `passed`, `failed`, `skipped`, `timed-out` or `cancelled` |
| `reason` | Why it did not pass: the failing command, the failed need |
| `exit_code` | Exit code of the last command run; `-1` when the step never started or was killed |
| `start_offset_ms`, `wall_ms` | When it started after the run start, and how long it took |
| `user_cpu_ms`, `system_cpu_ms`, `peak_rss_kib` | CPU time and peak resident memory of its processes, from `wait4` |
| `log` | Log path relative to the run folder, absent when the step never started |

The values of a step's `env` are not copied into `report.json`. Commands are recorded as written, including the `export` prefixes `gate init --from mise` generates for nested tasks.

## Proving a parallel gate

A parallel check is only worth having if it fails and passes exactly where the serial one does.

1. On a clean tree, run the reference: `gate run --serial --label reference`.
2. Run the parallel gate on the same tree: `gate run`.
3. `gate compare <reference> <parallel>` must print `SAME` for every step and exit 0. It compares the command list, the status and the exit code of each step.
4. Break one step on purpose (an environment variable a step tests, or an edited file), run both again and check that `gate compare` reports the same failure on both sides, and that comparing a passing run with the broken one prints `DIFF` for that step.
5. A `DIFF` on a passing tree means two steps interfere: add a `lock` for the resource they share, or a `needs` for the order they rely on, and repeat.

`gate report` on both runs shows the total wall time against the sum of step walls: the ratio is how much parallelism the gate got.

## License

[MIT](LICENSE).
