<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-hero-dark.svg">
    <img src="docs/assets/banner-hero-light.svg" alt="shinsoku: Run a Go check in parallel and prove it is the same check. A Go-only task runner, in the role Turborepo plays for JavaScript." width="100%">
  </picture>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-informational" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/go-1.27-informational" alt="Go 1.27">
</p>

<p align="center">
  <b><a href="#quick-start">Quick start</a></b> &nbsp;·&nbsp;
  <b><a href="#usage">Usage</a></b> &nbsp;·&nbsp;
  <a href="#status">Status</a> &nbsp;·&nbsp;
  <a href="#how-it-works">How it works</a> &nbsp;·&nbsp;
  <a href="#coming-from-turborepo">Coming from Turborepo</a> &nbsp;·&nbsp;
  <a href="CHANGELOG.md">Changelog</a>
</p>

shinsoku runs the check of a Go project (build, lint, tests) as parallel tasks, cuts a long `go test` task into shards balanced by recorded time, runs only what a change reaches, and compares every faster run with the full serial run, task by task, test by test. It is for Go teams whose check is a serial list of commands. **It is new: read [Status](#status) before you rely on it.**

<a id="what-it-is"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-what-it-is-dark.svg">
  <img src="docs/assets/section-what-it-is-light.svg" alt="What it is" width="100%">
</picture>

A serial check fails late and tells you little: one command after another, no record of which took how long, and a long `go test` step that finishes when its slowest package does. shinsoku runs the same commands as tasks that run together when they can, keeps going after a failure so one run reports every failing task, and keeps every run on disk with the status, wall time, CPU time, peak memory and log of each task. A task is a shell command run with `sh -c`; the splitter and the selector understand Go only.

A faster path is only worth having if it fails and passes exactly where the full path does. So shinsoku never asks you to take a faster run on its word: `shinsoku compare` prints `SAME` or `DIFF` for every task against a serial reference run of the same tree, and a selection narrows a run only after it has agreed with the full run often enough.

The name is Japanese, 神速 (*shinsoku*), "godlike speed". It names the goal, not a measurement: see [Status](#status).

| For | You get | Start with |
|---|---|---|
| **A Go team with a serial check** (a mise task, a Makefile, a script) | The same commands as parallel tasks, a record of every run, and a verdict on whether the parallel run is the same check | [Quick start](#quick-start) |
| **A team that knows Turborepo** | Its command names (`run`, `--filter`, `--affected`, `--dry`) and a `turbo.json`-shaped `shinsoku.json`, for Go packages | [Coming from Turborepo](#coming-from-turborepo) |
| **Anyone with a slow `go test` step** | Shards balanced by recorded time, and a check that no package or test was dropped or run twice | [Split steps](#split-steps) |

It does not build, lint or test anything itself, it has no workspace packages, and it runs on your machine only: [Being wired](#being-wired) lists what is coming.

<a id="status"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-status-dark.svg">
  <img src="docs/assets/section-status-light.svg" alt="Status" width="100%">
</picture>

shinsoku is new. This is what is proven and what is not.

| Proven | Not proven |
|---|---|
| Three reviews tried to break the parity between the serial and the parallel run. Their findings are fixed. A fourth review is in progress. | No large real project has run it in parallel yet. |
| The race-enabled test suite of this repository passes: unit tests of every package, and command tests that run real shell steps. | No benchmark against Turborepo or plain `go test` is published yet, so this README states no speed, no percentage and no comparison of results. |
| End-to-end runs of the quick start, `--filter`, `--affected` and `shadow` against a two-package Go module with real `go test`. | Only Linux has run it. macOS is untried and Windows is not supported. |
| | A selection has not earned trust on a real commit history. |

Each feature has one state:

| State | Features |
|---|---|
| **In `main` today** | Parallel tasks with `needs`, `locks` and per-task `TMPDIR`; run records; split `go test` steps and split `playwright` steps with the completeness check; `shinsoku playwright`; [CI sharding](#ci-sharding) of split `go test` steps across machines (`plan --shards`, `test --shard`, `times merge`, `check` with merged JUnit, summary and coverage, `--flaky`); `compare`; `verify`; `init --from mise`; `isolate: worktree`; the result cache and its trust (`cache`, `--force`, `--no-cache`, `shinsoku cache status` and `clear`); the interactive terminal view (`--ui=tui`); `graph` and `run --graph`; `watch`; `prune` |
| **Merged next** | `--affected`, the selectors and `shadow` with its trust ledger; the Turborepo-style command surface (`run [task...]`, `--filter`, `--dry`, `--continue`, `ls`, `plan`); `shinsoku.json` next to `shinsoku.yml` |
| **Being wired** | Restore of a task's outputs, remote cache and its server |

"Merged next" is implemented and tested on the branch that lands next in `main`; its commands and flags are in `shinsoku --help` there. "Being wired" is not available yet: [Being wired](#being-wired) describes it, and its names may change.

<a id="how-it-works"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-how-it-works-dark.svg">
  <img src="docs/assets/section-how-it-works-light.svg" alt="How it works" width="100%">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagram-flow-dark.svg">
  <img src="docs/assets/diagram-flow-light.svg" alt="How a check flows. The steps of the configuration run in waves by their needs. A change selection that narrows tasks to what a change reaches is merged next, and a result cache is being wired. A split go test step is cut into shards balanced by recorded time. A completeness check fails the step when a package or test ran in no shard or in two. Every run is recorded with status, wall time, CPU time, peak memory, log and tree hash. The compare command then prints SAME or DIFF for each step against the serial reference run." width="100%">
</picture>

1. **Steps.** The configuration is checked when it loads: unknown keys, duplicate ids, unknown `needs` and cycles stop everything with the file and the fix. Steps run in waves by their `needs`, two holders of one `lock` never run together, and each step gets its own empty `TMPDIR`. A step can run in its own git worktree (`isolate: worktree`).
2. **Shards.** A split `go test` step is planned when its needs have passed: packages are packed by the times of earlier runs into shards that finish together. With `--affected` or `--filter` (merged next) the task and its packages are narrowed first; with a `cache` section, a trusted result answers before a task runs ([Result cache](#the-result-cache-and-how-it-earns-trust)).
3. **Check.** When the shards end, shinsoku lists the packages and tests again and fails the step, as `<id>#check`, if a unit ran in no shard or in two.
4. **Records.** Every run writes `.shinsoku/runs/<run>/` with `report.json` and one log per step, and the unit times that the next plan uses.
5. **Compare.** `shinsoku compare` sets the parallel run against the serial reference: same tree, same commands, same status and exit code per task, and for a split task the same tests with the same results. `SAME` or `DIFF`, exit 1 on any `DIFF`.

<a id="quick-start"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-quick-start-dark.svg">
  <img src="docs/assets/section-quick-start-light.svg" alt="Quick start" width="100%">
</picture>

Needs Go 1.27 or later and [mise](https://mise.jdx.dev) for `--from mise`. Built for Linux and macOS; only Linux has run it. Install from source:

```sh
git clone https://github.com/versatile-sh/vtc.git && cd vtc
go build -o ~/.local/bin/shinsoku ./cmd/shinsoku
```

In a Go project that has a mise task named `check`:

```sh
shinsoku init --from mise:check            # writes shinsoku.yml from the mise task
shinsoku run --dry                         # the tasks in waves: what can run together
shinsoku run --serial --label reference    # the reference run: one task at a time, in file order
shinsoku run                               # the parallel run
shinsoku compare                           # the reference against the parallel run: SAME or DIFF per task
```

It ends with:

```text
comparing 20261207T233428Z-b547e63-serial-reference (serial) with 20261207T233430Z-b547e63-parallel (parallel)
SAME  go-build
SAME  go-vet
SAME  go-test-race-count-1
SAME: 3 steps agree between 20261207T233428Z-b547e63-serial-reference and 20261207T233430Z-b547e63-parallel
```

`init` chains the commands of a mise task in file order, as mise runs them, so the first parallel run is the same chain. Release the chain for commands that do not depend on each other with `--independent`, and give one task per command with `--expand` ([From mise](#from-mise)). A task that fails prints one line with its log path, and `shinsoku report` prints the slowest tasks and the end of each failing log. Run `shinsoku` where the project's tools are on `PATH`, or as `mise exec -- shinsoku run`.

<a id="usage"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-usage-dark.svg">
  <img src="docs/assets/section-usage-light.svg" alt="Usage" width="100%">
</picture>

Three things to do after the first run:

```sh
shinsoku run --filter ./internal/...       # only the Go packages that match; a split task is still checked for completeness
shinsoku run --affected --dry              # what a change since the default branch reaches, and the rule for each task
shinsoku verify                            # every package and test of a split task is in exactly one shard
```

`--affected` narrows a task only when its selection is trusted. Trust is earned by `shinsoku shadow`, which runs the selection and the full check on one tree and compares them (see [Selection and trust](#selection-and-how-it-earns-trust)). Until then `--affected` says why a task still runs whole.

`shinsoku` with no arguments, `shinsoku --help` and `shinsoku <command> --help` print the help on standard output and exit 0. `run`, `ls`, `report`, `compare`, `shadow status` and `cache status` take `--json`. A usage error prints one line and `(see shinsoku <command> --help)`.

**Exit status.**

| Exit status | Meaning |
|---|---|
| 0 | Every step that ran passed, or nothing was affected, or every result was served from the cache; `compare`: every step is the same; `verify`: every split is complete; `shadow`: the selection agreed and the full run passed; `test`: the shard passed; `check`: every planned unit ran exactly once and every shard passed |
| 1 | A step failed, timed out, was cancelled or skipped; `compare`: a step differs; `verify`: a split drops or doubles a unit; `shadow`: a miss, a differ, an unproven step, or the full run failed; also when the runs saw different trees; `test`: the shard failed; `check`: a unit was dropped or doubled, a record is missing, doubled or from another tree or flags, or a shard failed |
| 2 | Usage or configuration error, an unknown `--base` revision; nothing ran |

**Commands.**

| Command | Does |
|---|---|
| `shinsoku init [--from <source>:<arg>] [--format yml\|json] [--expand t,t\|all] [--independent t,t\|all] [--force]` | Writes `shinsoku.yml`, or `shinsoku.json` with `--format json` (the default when a `shinsoku.json` or a `turbo.json` is there). `--from mise:<task>` expands a mise task; `--expand` and `--independent` give one task per command of a nested task ([From mise](#from-mise)). Without `--from`, a `mise.toml` with a `check` task is used, otherwise a commented starter file is written. Refuses to overwrite without `--force`, and never writes one format while the other's file exists. Writes `.shinsoku/.gitignore` (`*`) so run records never show in `git status`; the project's own `.gitignore` is never edited |
| `shinsoku run [task...]` | Runs the named tasks with the tasks they depend on, or every task ([run flags](#usage)) |
| `shinsoku plan` | The same as `shinsoku run --dry`; takes every flag of `run`. With `--shards`, it writes a plan for a CI matrix instead ([CI sharding](#ci-sharding)) |
| `shinsoku plan <task> --shards <n> [--out <file>] [--times <file>]` | Freezes the packages of a split `go test` task and the top-level tests of each, assigns them to `n` shards by recorded time and writes the plan with the tree hash, the flags and the listing digest. Prints the predicted slowest shard and the ideal ([CI sharding](#ci-sharding)) |
| `shinsoku test --shard <i> [--plan <file>] [--out <dir>] [--cover] [--flaky <n> [--flaky-pass]]` | Runs exactly shard `i` of the plan on this machine and writes its record; refuses when the commit, the tree hash, the flags, `GOFLAGS`, the go toolchain, the build environment or the shinsoku build differ from the plan's |
| `shinsoku times merge <file\|record dir...> [--out <file>] [--keep-plans <n>] [--task <task>]` | Merges the timing files of many shards, and the previous merged file, into one for the next plan; drops the units none of the last `n` plans listed (default 5). Skips, with a warning naming the file, an input it cannot read and the timings of another task |
| `shinsoku check <plan> <record...> [--junit <file>] [--summary <file>] [--cover <file>]` | Fails when a planned package or test ran in no shard or in two, a shard has no record or two, or a record ran on another commit, tree, toolchain, build environment or with other flags; writes the merged JUnit XML, a Markdown summary and the merged coverage. Exit 1 when the check fails or any shard failed |
| `shinsoku ls [--packages]` | Lists the tasks with their dependencies, split, selector, folder and commands; `--packages` adds the Go packages of each `go test` task |
| `shinsoku shadow [--base <rev>]` | Runs the selection and the full gate on the same tree, compares them task by task, package by package and test by test, and appends one line to `.shinsoku/shadow/ledger.jsonl`. `--base` defaults to the default branch (`origin/HEAD`, then `main`, then `master`); `--since` is an alias. `--independent-full` reruns every task instead of reusing identical ones; `--confirm=false` skips the rerun of a disagreement |
| `shinsoku shadow status` | Per task: agreements in a row since the last miss, whether that reaches `trust`, agreements, misses, flaky disagreements and the time the selection saved |
| `shinsoku graph [task...] [--packages] [--format dot\|mermaid\|json]` | Prints the task graph: tasks, what each needs, the locks they share; `--packages` adds the Go packages each `go test` task covers and the imports between them |
| `shinsoku watch [task...] [--interval <d>] [--debounce <d>]` | Runs the tasks, then reruns each one a file change reaches, until Ctrl-C (exit 0) |
| `shinsoku prune <package pattern...> [--docker] [--out-dir <dir>]` | Writes a copy of the repository with only what those Go packages need to build and test |
| `shinsoku verify` | Checks, without running a task, that every split task runs each unit exactly once; exit 1 when a unit is dropped or doubled |
| `shinsoku report [run]` | Prints the last run, or the named one |
| `shinsoku cache status` | Per task: cached entries and their size, the cache streak and whether it reaches `agreements`, hits used, keys not found, agreements, misses, flaky and unproven checks, the last miss ([Result cache](#the-result-cache-and-how-it-earns-trust)) |
| `shinsoku cache clear [--task <id>]` | Deletes the cached results of every task or of one; the ledger, and so the streaks, stay |
| `shinsoku compare [runA] [runB]` | `SAME` or `DIFF` per task; a split task is one row, compared package by package and test by test. With no run named, it compares the newest serial run with the newest parallel run that selected nothing; with one, that run with the newest other run. `--allow-different-tree` accepts runs of different trees and says so in the output ([Proving a parallel gate](#proving-a-parallel-gate)) |
| `shinsoku --version` | Prints the version |

Every command takes `--cwd <dir>` (run as if started there: read its configuration, keep its records under its `.shinsoku`) and `--gate <name>` where it reads a gate. `--concurrency` takes a count or a percentage of the CPUs (`50%`), with `--jobs` as an alias.

**Flags of `run`.**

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
| `--graph[=file]` | Print the task graph of the selected tasks instead of running: DOT on standard output, or written to a file ending in `.dot`, `.mmd` or `.json`. HTML is refused. Takes no `--dry` |
| `--force` | Read no cached result: every task runs, and passing results are still stored ([Result cache](#the-result-cache-and-how-it-earns-trust)) |
| `--no-cache` | Neither read nor store cached results |
| `--concurrency <n\|N%>`, `--jobs` | The jobs limit; default half the CPUs. `--concurrency 1` runs one task at a time but still splits |
| `--cpus <n>` | CPU budget in cores, default `0`: none, so without `--cpus` and `--mem` tasks start as before. With a budget, a task starts only when the cores it used in the last five passed runs (CPU time over wall time, p75) fit what the running tasks leave. A task with no passed run counts as 1 core and no memory; a task above the budget starts only when nothing else runs. The jobs limit still applies, and no ready task is passed over for more than twice the jobs limit starts. Flag only: `shinsoku.yml` and `shinsoku.json` take no `cpus` key yet |
| `--mem <size>` | Memory budget such as `512M` or `2G`, default none: the same rule with the p75 peak memory of the last five passed runs; a task with no record counts as no memory |
| `--serial` | The reference run: one task at a time, in file order, split tasks unsplit. Refuses `--affected` and `--filter` |
| `--continue[=false]` | Default on: keep going after a failure so one run reports every failing task; tasks that depend on a failed one are skipped. `--continue=false` (also `never`, or `--fail-fast`) stops at the first failure. `dependencies-successful` is today's default; `always` is refused |
| `--output-logs full\|errors-only\|none` | What the live lines print: everything (default), only failures, or only the final line. Logs on disk and the report are the same either way |
| `--ui tui\|stream` | What the run shows. `tui` is the interactive view of the tasks and their logs (keys below this table); `stream` prints the start and end line of each task. The default is `tui` on a terminal, and `stream` when stdout or stdin is not a terminal or `CI` is set. `--ui=tui` where no terminal is available prints one warning line on stderr and runs as `stream`; so does `--json`. The exit code and the run record are the same in both. `shinsoku.yml` and `shinsoku.json` may set `ui` at the top level; the flag wins |
| `--summarize` | Print the path of the run's `report.json` at the end |
| `--label <text>`, `--allow-dirty`, `--keep-tmp`, `--json`, `--executor local` | Name the run; run isolated tasks on a dirty tree ([Isolation](#isolation)); keep the `TMPDIR` of failed tasks (a split `go test` task's until its next run); print the report as JSON; the executor |

**Terminal view.** With `--ui=tui` the run opens a full-screen view: the tasks with their state and time on the left, the log of the selected task beside it, and the shards of a split task under it. A run that passes closes the view and prints the summary; any other run keeps it open until `q`. Colour follows `NO_COLOR`. Keys:

| Key | Does |
|---|---|
| up and down, `k` and `j` | Select a task; scroll the log when it has focus |
| right, left, `l`, `h`, space | Expand or collapse a split task |
| `enter`, `esc` | Move focus to the log, and back to the list |
| `pgup`, `pgdn`, `home`, `end` | Scroll the log |
| `f` | Follow the end of the log |
| `/` | Filter the tasks by text; `enter` keeps the filter, `esc` clears it |
| `e` | Show only failed tasks |
| `o` | Show the path of the full log |
| `c` | Cancel the run, after `y` |
| `q`, `ctrl-c` | Quit; a running run is cancelled first |
| `?` | Show the keys |

**Graph, watch and prune.**

- `shinsoku graph` and `shinsoku run --graph` print the same graph as Graphviz DOT, Mermaid or JSON; an edge points from a task to what it needs, and from a package to what it imports. With `--packages`, each `go test` task lists the packages it covers. Naming tasks prints them and the tasks they need.
- `shinsoku watch` runs the tasks once, then polls the tree (`--interval`, default 500 ms) and reruns each task a change reaches, after the tree has been quiet for `--debounce` (default 200 ms). A task is rerun with the tasks it needs, and a task with no `inputs` and no `select` is reached by any change. A change while a task runs cancels that run and starts it again. A change to `go.mod`, `go.sum`, `go.work` or `go.work.sum` reaches every task. A change to the configuration reloads it, and a configuration that fails to load keeps the previous one. Files git ignores and `.shinsoku/` never count. With no task, it watches every task no other task needs.
- `shinsoku prune ./cmd/server` writes the packages, what they import from the repository, their tests and `testdata`, embedded files, the module files, the configuration and the files the `inputs` of the gate select, minus what git ignores, to `--out-dir` (default `out`, which must be empty or absent). With `--docker`, the out directory holds `deps/` with the module files alone, for a cached download layer, and `full/` with the pruned tree.

The default gate is the only one in the file, or the one called `check`; `shinsoku.json` holds one gate, always called `check`. A run is named by its folder name or its path.

<a id="comparison"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-comparison-dark.svg">
  <img src="docs/assets/section-comparison-light.svg" alt="How it differs" width="100%">
</picture>

Documented features only. No speed is compared, because none is measured ([Status](#status)). The Turborepo and `go test` columns state what those tools document: check them against the version you use.

| | shinsoku | Turborepo | plain `go test` |
|---|---|---|---|
| Unit of work | A task of the configuration; for `go test`, a Go package or a shard of packages or tests | A task of a workspace package | A Go package |
| Understands | Go packages (`go list`, `go test -json`); a task is any shell command | JavaScript workspaces (`package.json`) | Go packages |
| Task dependencies | `needs` (`dependsOn` in `shinsoku.json`) inside one gate | `dependsOn`, including `^task` across workspace packages | none between tasks |
| Configuration | `shinsoku.yml` or `shinsoku.json` | `turbo.json` | none |
| Parallelism | Tasks and shards, `--concurrency` (default half the CPUs) | Tasks, `--concurrency` | Packages, `-p` |
| Only what a change reaches | `--affected`, by Go package imports (merged next) | `--affected`, by workspace package | no such option |
| Result cache | Local, per task; a hit is served only after it agreed with real runs `agreements` times in a row ([Result cache](#the-result-cache-and-how-it-earns-trust)) | Local and remote | Per package, in the Go build cache; a replay prints `(cached)` |
| Remote cache | Being wired; speaks the Turborepo Remote Cache API | Yes | none built in |
| Shards of one test task, balanced by recorded time | `split` | no such option | no such option |
| Record of a run | `.shinsoku/runs/<run>/report.json`: status, wall time, CPU time, peak memory and log of each task | `--summarize` | the `-json` stream of one invocation |
| Proof against the serial run | `shinsoku compare`: `SAME` or `DIFF` per task | no such command | no such command |
| Graph, watch, prune | `graph`, `run --graph`, `watch`, `prune` (merged next) | `--graph`, `turbo watch`, `turbo prune` | no such command |

<a id="configuration"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-configuration-dark.svg">
  <img src="docs/assets/section-configuration-light.svg" alt="Configuration" width="100%">
</picture>

shinsoku reads `shinsoku.yml` or `shinsoku.json` at the project root (or `--cwd`). Both files hold the same model; when both are there, every command stops and names them. `shinsoku init --format yml|json` writes either. `shinsoku.json` is the shape of `turbo.json`. The same small check in both:

<table>
<tr><th>shinsoku.yml</th><th>shinsoku.json</th></tr>
<tr>
<td>

```yaml
version: 1
gates:
  check:
    steps:
      - id: build
        run: go build ./...
      - id: vet
        run: go vet ./...
      - id: test
        run: go test -race -count=1 ./...
        needs: [build]
        inputs: ["**/*.go", "go.mod", "go.sum"]
        select: gotest
        split:
          by: gotest
          target: 2m
          flags: "-race -count=1"
```

</td>
<td>

```json
{
  "tasks": {
    "build": {"command": "go build ./..."},
    "vet": {"command": "go vet ./..."},
    "test": {
      "command": "go test -race -count=1 ./...",
      "dependsOn": ["build"],
      "inputs": ["**/*.go", "go.mod", "go.sum"],
      "select": "gotest",
      "split": {"by": "gotest", "target": "2m", "flags": "-race -count=1"}
    }
  }
}
```

</td>
</tr>
</table>

Both give the same plan: `shinsoku run --dry=json` prints identical output for the two files. `shinsoku.json` holds one gate, always called `check`. Changing either file reaches every task in a selection.

**shinsoku.json keys.**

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
| `cache` (top level), `tools` | `{"agreements": N, "store": "fs", "ignore-env": [...]}` and a list of commands, as `cache` and `tools` in `shinsoku.yml` |
| `ui` | `"stream"` or `"tui"`, as `ui` in `shinsoku.yml` |
| `dir`, `locks`, `isolate`, `timeout`, `split`, `select` | As in `shinsoku.yml`. Split and select options take a string, a list, a number or a boolean |
| `outputs` | As in `shinsoku.yml`: the globs of the files the task makes for the tasks that depend on it |
| `cache` (task) | `false` keeps the task out of the result cache, as `cache: false` in `shinsoku.yml`; `true` is the default |
| `$schema` | Accepted and ignored |

Any other key, a key written twice, or content after the object is refused with the file and the fix. `shinsoku init --format json` writes a starter file.

**shinsoku.yml keys.**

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
| `ui` | Optional, at the top: `stream` or `tui`, the default of `--ui` ([Usage](#usage)) |
| `gates` | Named gates; each has `steps`, a list run in file order when serial, an optional `env` given to every step under the step's own `env` (the step's value wins), optionally `always` and `trust` ([Selection](#selection-and-how-it-earns-trust)), and `cache` and `tools` ([Result cache](#the-result-cache-and-how-it-earns-trust)) |
| `id` | Unique in the gate: letters, digits, `.`, `_`, `:` and `-`. Names the log file |
| `run` | One shell command, or a list run in order that stops at the first failure. Each runs with `sh -c` |
| `needs` | Ids that must pass first. A step whose need failed, timed out or was skipped is recorded as `skipped`, never as passed |
| `locks` | Named exclusive resources: two steps sharing a lock never run at the same time. Use them for a shared cache, a port, a database |
| `env` | Variables added to the inherited environment, over the gate's `env`. They also reach the listing of a split step (`go list`, and `go test -list` when it is the fallback), so a `GOFLAGS=-tags=…` plans the files the shards compile |
| `dir` | Working directory, relative to the project root |
| `timeout` | A Go duration (`90s`, `30m`). At the timeout the whole process group is killed and the step is `timed-out`. For a split step it is one deadline for all its shards, counted from the start of the first one, as in the serial run |
| `isolate` | `worktree`: run the step in a fresh detached git worktree of `HEAD` ([Isolation](#isolation)) |
| `split` | Shard the step ([Split steps](#split-steps)): `by` names the splitter, then exactly one of `target` (a duration each shard should take) or `shards` (a fixed count), then the splitter's own options. A key written twice is refused |
| `inputs` | Globs of the files that can change the step's result, relative to the project root ([Selection](#selection-and-how-it-earns-trust)) |
| `select` | A selector that maps changed files to the step's units: `select: gotest`, or `select: {by: gotest, packages: [...], flags: "..."}` |
| `outputs` | Globs of the files the step makes for the steps that need it; `outputs: []` says it makes none. Without the key its outputs are unknown, and a step that another step needs is then never cached ([Result cache](#the-result-cache-and-how-it-earns-trust)) |
| `cache` | `false` keeps the step out of the result cache; the steps that need it then have no key either |

Every step gets its own empty `TMPDIR` outside the project, under `<system temp>/shinsoku-<uid>`, a folder of mode `0700` that shinsoku refuses to use when it is a symbolic link, belongs to another user or is open to other users. Most steps get a new folder in every run, `…/tmp/<project>/<run>/<id>`, removed when the step ends unless it failed and `--keep-tmp` is set. Only the commands shinsoku builds itself as a plain `go test` (the shards of a split `go test` step, its unsplit run, and the unsplit command of `--serial`) get a folder whose path stays the same from run to run, `…/slots/<project>/<gate>/<id>/<slot>`, so go test can replay a package whose tests read `$TMPDIR`: go keys its cache on the `TMPDIR` value but never on the files under it, so a step whose own command could write there first (any other step) keeps a new folder per run and never replays a result made with other inputs. The slot is `0` for a run alone; while another live run of the same project holds a slot, the next free number is taken. The slot is held by an exclusive lock that every process of the step inherits, so it stays held while any of them lives, even one that outlived a killed shinsoku; the kernel frees it when the last one exits. A slot is emptied before the step starts (read-only folders a step left, such as go's module cache, are made writable first; a slot that still cannot be emptied is skipped for the next one) and removed when the step ends, unless the step failed and `--keep-tmp` is set: then it stays until the next run of that step empties it. Free, empty slots other than `0` are removed when the run ends. A `TMPDIR` in the step's `env` wins. When a step ends, and after each command of a `run` list, shinsoku kills what is left of the step's process group: a server or a watcher started in the background stops with it, so a later command of the same list cannot use it. A process that leaves the group on purpose (`setsid`, a daemon that detaches) is not in the group and is not killed. Ctrl-C kills the process group of every running step. On Linux, when shinsoku itself is killed (`kill -9`), the kernel kills the process each step command runs as (`Pdeathsig`); a process that command started in turn is not reached that way. Unknown keys, duplicate ids, unknown needs and cycles are rejected at load with a message that names the file, the step and the fix; nothing runs. `#` is reserved for shard ids and refused in an id you write.

<a id="coming-from-turborepo"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-coming-from-turborepo-dark.svg">
  <img src="docs/assets/section-coming-from-turborepo-light.svg" alt="Coming from Turborepo" width="100%">
</picture>

`shinsoku.json` and the command names follow Turborepo. This table lists what carries over and what does not, from shinsoku's side only.

| Turborepo | shinsoku |
|---|---|
| `turbo run build` | `shinsoku run build`: the named tasks and the tasks they depend on; `--only` drops the dependencies |
| `tasks`, `dependsOn`, `inputs` | The same keys in `shinsoku.json`. `inputs` globs are relative to the project root, `!` excludes |
| `globalDependencies` | The same key; the files reach every task (`always` in `shinsoku.yml`) |
| `globalEnv`, `env` | An object of variables, as `env` in `shinsoku.yml`. A list of variable names is refused: it means hashing there, setting here |
| `outputs`, `cache` | `outputs` names the files a task makes for its dependents and `cache: false` keeps a task out of the cache; outputs are not restored on a hit yet ([Being wired](#being-wired)). The result cache itself is the top-level `cache` ([Result cache](#the-result-cache-and-how-it-earns-trust)) |
| `$schema` | Accepted and ignored |
| `--filter <pattern>` | Go packages: an import path, a `./dir/...` pattern or any `go list` pattern. It narrows `go test` tasks; it does not select workspace packages |
| `--affected` | `--affected`, with `--base <rev>` for the revision; `--since <rev>` is an alias of both. Narrows a task only once its selection is trusted |
| `--dry`, `--dry=json` | `--dry`, `--dry-run` and `--dry=json` print the plan and run nothing; `shinsoku plan` is `run --dry` |
| `--force` | Reads no cached result; passing results are still stored. `--no-cache` neither reads nor stores |
| `--concurrency <n\|N%>` | A count or a percentage of the CPUs, default half of them; `--jobs` is an alias |
| `--cpus <n>`, `--mem <size>` | CPU and memory budgets, as in `run`; they read the cores and peak memory of earlier runs under `.shinsoku/runs` |
| `--continue` | On by default: a failure skips only the tasks that need it. `--continue=false` or `--fail-fast` stops at the first failure |
| `--output-logs` | `full`, `errors-only`, `none` |
| `--ui tui\|stream` | `--ui stream` and `--ui tui`, as Turborepo; `tui` is the default on a terminal |
| `--summarize`, `--cwd` | `--summarize` prints the path of the run's `report.json`; `--cwd <dir>` runs as if started in `<dir>` |
| `turbo run --graph` | `shinsoku run --graph[=file]`, as DOT, Mermaid or JSON; `shinsoku graph --packages` adds the Go package level. No HTML |
| `turbo watch <task>` | `shinsoku watch [task...]`: polling, a debounce, git-ignored files and `.shinsoku/` skipped |
| `turbo prune <scope>` | `shinsoku prune <package pattern...> [--docker] [--out-dir <dir>]`: Go packages, not workspaces; `go.mod` and `go.sum` are copied |
| `turbo ls` | `shinsoku ls`; `--packages` adds the Go packages of each `go test` task |

What does not exist, because shinsoku has no workspace packages and one Go package graph: `^task` and `package#task` in `dependsOn` (refused with the fix), the `$TURBO_DEFAULT$` and other `$TURBO_` tokens in `inputs` (refused), and `--filter` by workspace name. Any other key of `turbo.json`, a key written twice, or content after the object is refused with the file and the fix.

<a id="the-proof-model"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-the-proof-model-dark.svg">
  <img src="docs/assets/section-the-proof-model-light.svg" alt="The proof model" width="100%">
</picture>

`shinsoku compare` prints `SAME` for a task only when all of this holds:

- **The same tree.** Both runs saw the same head commit, the same tree hash (every tracked and untracked file that git does not ignore, `.shinsoku` excluded) and the same dirty flag. Otherwise the `run` row is a `DIFF`, unless you pass `--allow-different-tree`, which says so in the output.
- **The same command and outcome.** The task ran the same command list with the same status and exit code. A split task counts as passed when the unsplit step passed and every shard passed, or failed when at least one shard failed.
- **The same tests.** For a split task, the `go test -json` streams of both runs hold the same tests and subtests, each with the same result, each run the same number of times; a package has the same result on both sides.

A task that was cancelled, timed out or skipped because the run stopped proves nothing and is a `DIFF`.

What `SAME` does not prove:

- **Ignored files.** The tree hash does not see files git ignores. A task that reads one can differ between two runs of the "same" tree.
- **The network and the clock.** A test that depends on either can pass in one run and fail in the other; `compare` reports the difference and cannot say which run was right. `shinsoku shadow` reruns a disagreement once on both sides and marks one that does not come back as flaky.
- **Other trees.** `SAME` is evidence for the tree both runs saw. It says nothing about the next commit.

The full procedure is in [Proving a parallel gate](#proving-a-parallel-gate).

<a id="being-wired"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-being-wired-dark.svg">
  <img src="docs/assets/section-being-wired-light.svg" alt="Being wired" width="100%">
</picture>

Not available yet. The names of commands, options and variables below may change before they land.

| Feature | What it will do |
|---|---|
| **Outputs** | A task declares the files it makes (`outputs`); on a hit they are put back from a deterministic archive, and `shadow` proves a real run's outputs against the stored ones. |
| **Remote cache and server** | A store that shares results between machines and CI jobs through the Turborepo Remote Cache HTTP API, read after the local one, and a small server (`shinsoku cache serve`) with separate read and write tokens. Entries can be signed (HMAC-SHA256), the token is read from the environment only, and a failing server is a miss, never a failed task. Write access to a shared cache is like push access to the default branch: it can make every reader believe a task passed. |

Once the remote cache is in, shinsoku can make network calls when you configure it. Today it makes none.

<a id="split-steps"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-split-steps-dark.svg">
  <img src="docs/assets/section-split-steps-light.svg" alt="Split steps" width="100%">
</picture>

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
- **Timeouts.** The step's `timeout:` is one budget for the whole group, spent only while at least one of its shards runs: time when none of its shards runs (all wait for a free job slot or a lock) is not counted. When it is spent every running and pending shard is `timed-out`, and so is the step. `-timeout` in `flags` bounds one package binary in both modes. With `tests: true` only `-timeout=0` (no limit in either mode) is accepted, and any other value is refused, because a cut package runs in several processes that no `-timeout` bounds together. Without `-timeout`, go test's default 10 minutes per binary still applies in both modes; that limit is outside the parity claim, and compare catches it as a test `DIFF`. Time limits are outside the parity claim: see [Proving a split step](#proving-a-split-step).
- **Only when it pays.** Each shard is its own `go test`, which pays its startup and builds what it shares with other shards again, while one `go test` already runs up to `-p` packages side by side. So the step runs as one unsplit `go test` of its listed packages, as one shard still judged by the completeness check, when the plan has one shard, when every listed package has a recorded time and their total is under `min` (default twice the `target`), or, by `target` with no package cut by test, when it lists no more packages than `--concurrency` jobs. `shinsoku plan` says which. `shards: N` and an explicit `min` turn the package count rule off; `min: 0s` always splits by `target`.
- **No package.** When the patterns match no package (an empty module, a directory without Go files, every package excluded by build tags), the step runs its unsplit command as its only shard, so it fails with `no packages to test` exactly as the serial run does.
- **Nothing is left out.** For every package cut by test, a bucket runs that package with `-skip` of every listed test, so a test the listing did not see still runs. When all shards have ended, shinsoku fails the step, as `<id>#check` with its own log, when a package of the frozen list ran in no shard, a package outside it ran, a whole package ran in two shards or a test ran in two; every test of a package the plan cut is checked. A shard command longer than 32 KiB is written to `steps/<shard id>.<n>.sh` in the run folder and run as `sh <file>`, so no command line grows past the kernel's limit for one argument.
- **Times.** After every run, the time of each unit is recorded in `.shinsoku/times/<step id>.json` (packages and top-level tests for `gotest`), merged over the earlier record; for a split step only when every shard passed and its completeness check passed. A package whose shard never passes is never measured: `shinsoku plan` names the packages it estimates without a time. A cached result (`(cached)`) never replaces a measured time. A times file that cannot be read is treated as no times, with a warning. With no recorded time for any listed unit, the units are spread evenly by count over `--concurrency` shards and `shinsoku plan` says `UNBALANCED` until one run has really run them: a package go test replays from its cache records no time, so when everything replays, one run with `-count=1` records the times. Delete the file to start over.
- **Locks.** Shards of a step with `locks` hold the same lock and run one at a time; `shinsoku plan` warns about it. Give the shards their own cache instead when you can.
- **The reference.** `shinsoku run --serial` runs the step unsplit, as one command, so the serial run stays the reference.
- **A plan that cannot be made.** When `shinsoku run` cannot plan a split step (for example `go list` fails on a broken import), it says so in one line and runs the step unsplit as its only shard, so the failure shows up in the step log like on the serial run. `shinsoku plan` and `shinsoku verify` stay strict and stop there. A split option that breaks a rule is a configuration error everywhere.

**The gotest splitter.**

| Option | Meaning |
|---|---|
| `packages` | Package patterns, default `["./..."]` |
| `flags` | Flags of `go test`, for example `"-race -timeout 75m"`. Without `-count=1`, go test's own cache works as in `go test ./...`: a package whose inputs did not change replays its recorded result and output, `(cached)`, in the serial run and in each shard alike, and records no time; `shinsoku shadow` counts an agreement of such a step as unproven. Add `-count=1` to run every test every time. A test that reads `$TMPDIR` (through `t.TempDir` or `os.TempDir`) replays too, because the `TMPDIR` of the commands shinsoku builds keeps its path from run to run ([Configuration](#configuration)); it runs again when its package moves to another shard, when the step runs split in one run and unsplit in the other, and in a run that got another slot because a second run of the project was live. Files under `$TMPDIR` are not part of go's cache key: a test that reads inputs prepared there by something else needs `-count=1`. Only flags shinsoku knows to be safe when the package list is divided pass, written literally (`-name`, `-name=value`, `-name value`, one or two dashes; `test.` only before a flag `go help testflag` documents): `-count`, `-race`, `-msan`, `-asan`, `-short`, `-v`, `-x`, `-work`, `-a`, `-fullpath`, `-parallel`, `-shuffle`, `-cpu`, `-timeout`, `-tags`, `-vet`, `-mod`, `-modfile`, `-modcacherw`, `-overlay`, `-trimpath`, `-buildvcs`, `-cover`, `-covermode`, `-coverpkg`, `-ldflags`, `-gcflags=all=…`, `-asmflags=all=…`, `-benchmem`, `-benchtime` and the profile rates; the reason for each is in `splitter/gotest/flags.go`. Anything else is refused before anything runs, naming the field: an unknown flag, a word that is not a flag (packages go in `packages`), and any shell character (`$`, backticks, quotes, backslashes, `;`, `\|`, `&`, `<`, `>`, parentheses, globs, a leading `~` or `#`), because the shell would change the field after shinsoku checked it. `-run`, `-skip`, `-json` and `-list` are refused: shinsoku sets them per shard. `-p` is refused: shards already run packages side by side, so give tests that must not overlap a `locks:` entry, or leave the step unsplit. `-bench`, `-fuzz`, `-failfast`, `-args`, `-c`, `-n`, `-exec`, `-toolexec` and the flags that write one file (`-coverprofile`, `-cpuprofile`, `-memprofile`, `-blockprofile`, `-mutexprofile`, `-trace`, `-outputdir`, `-o`) are refused with the reason. The same check holds for `GOFLAGS`, split by go's own quoting rules, both in the step's `env` and as `go env GOFLAGS` reports it in the project directory when the run starts, in serial and parallel runs alike. The build flags among them (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`) are also passed to `go list`, and the `_test.go` files are read through the `-overlay` file (from `flags` or `GOFLAGS`) when there is one, so planning sees the files the shards compile |
| `tests` | `true` lets a package over the target be cut by top-level test (see [Split steps](#split-steps)); default `false`, packages stay whole |
| `min` | A duration: the recorded total under which the step runs as one unsplit `go test` (see "Only when it pays"); default twice the `target`, and `0s` always splits |
| `allow-cached` | No longer needed: cached results are always accepted unless `flags` holds `-count=1`. Still read, so older files parse, and ignored |
| `command` | The command template, in one of two shapes. `go test <flags> {flags} {packages}`: the words before `{flags}` are `go test` flags, checked like `flags` and merged in front of them for the listing and every shard, so go's last-wins rule holds (`go` by that name only, no word between `go` and `test`). `<program> <words> {packages} -- {flags}` is a wrapper such as `.bin/gotest-wrapper --all {packages} -- {flags}`; a launcher (`env`, `sh`, `bash`, `sudo`, `nice`, `xargs`, …) or a first word with `=` is refused: put environment in `env:` and call the wrapper directly. Listing always uses `go list` and the `_test.go` files (`go test -list` only as the fallback) |

A wrapper command always runs unsplit, as one shard, with a notice: shinsoku cannot see which packages and tests the wrapper selects, so it cannot prove a split of it. `--filter` and `--affected` still narrow it: the selected packages take the place of `{packages}` in that one run.
Proving that split against the unsplit run (`shinsoku verify --prove <task>`) is not implemented yet and is refused.
To split a wrapper's tests now, call `go test` in `command` and keep the wrapper's setup in a need.

`run` must be exactly the `command` with the flags and the packages filled in; shinsoku refuses the file otherwise and prints the `run` to write, so the unsplit and the split runs test the same packages with the same flags. Packages are packed whole by their recorded time; with `tests: true`, a package slower than `target` is cut by top-level test with an anchored `-run` pattern. Every command, unsplit or shard, is the `command` with `-json` in front of the flags, `> "$SHINSOKU_RESULTS"`: shinsoku keeps the stream next to the step log as `steps/<id>.json`, writes its text into `steps/<id>.log` after the step ends (so the log reads like plain `go test` output, compile errors included), and reads times and test results from it. `shinsoku plan`, `shinsoku run` and `shinsoku verify` run `go list` and build or run no test binary: with packages whole there is no test to list, and with `tests: true` the tests of a package over the target are read from its `_test.go` files (top-level `Test` and `Fuzz` functions, and the `Example` functions with an output comment, the ones `go test` runs) under the step's build flags. Only when those files cannot be parsed does shinsoku fall back to `go test -list`, which compiles the test binary and runs it, so its `init` functions and `TestMain` run during planning; the plan says so. When a listing fails, the error ends with the last lines of its stderr.

<a id="ci-sharding"></a>

**CI sharding.** `shinsoku run` splits a task on one machine. To spread it over the jobs of a CI matrix, one job plans, each job runs one shard, and a last job checks that together they ran the plan exactly once:

```sh
shinsoku plan test --shards 4                    # .shinsoku/plan.json: the frozen listing, the tree hash, the flags, the shards
shinsoku test --shard 2 --cover                  # on job 2: exactly shard 2; writes .shinsoku/shards/2/
shinsoku check .shinsoku/plan.json .shinsoku/shards/* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY" --cover cover.out
shinsoku times merge .shinsoku/times.json .shinsoku/shards/*  # one timing file for the next plan, kept in the CI cache
```

- **The plan.** `plan` lists the task's packages and the top-level tests of each once, with one `go list` and a parse of the `_test.go` files, and packs them into `n` shards that minimize the slowest one: longest-processing-time first, improved by moving and swapping units, then, for up to 64 units, an exact search bounded by a fixed amount of work (a count of search steps scaled by the number of shards, never the clock), and the plan keeps whichever of the packings with and without cuts predicts the lighter slowest shard. With `tests: true` a package heavier than an even share is cut by test only when that lowers the predicted slowest shard, since every shard that runs part of it pays its compile, link and start again. A unit's time comes from its last recorded runs in `--times` (default `.shinsoku/times.json`, else the times of local runs under `.shinsoku/times`), by the rules in [What happens when tests change](#what-happens-when-tests-change). Each package a shard runs also costs its compile, link and start: the plan adds a per-package overhead, learned from the records (the shard's wall time minus the test time of its units, per package, 75th percentile of the last 5 shards) and 0.3 s before any shard has recorded one, so the predicted slowest shard tracks the real one. With no time at all the units are spread by the size of their test files, and the plan says so. The plan keeps each unit's estimate (`estimates_ms`) and the units never timed (`unknown`). The same tree and timings always give the same plan, byte for byte, on any machine and under any load; `plan` prints the method it used. A timing file that cannot be read, or that holds the timings of another task, is ignored with a warning, and the plan is made as with no timings.
- **One shard.** `test --shard i` runs the whole packages of shard `i` in one `go test -json` and each cut package in its own, with an anchored `-run`. Before it runs anything, it refuses another commit (compared by its full hash), a tree whose content hash differs from the plan's, other `flags`, another `GOFLAGS`, another go toolchain, another build environment (`CGO_ENABLED`, `GOEXPERIMENT` and the level of `GOARCH`, such as `GOAMD64`) or another build of shinsoku, because each can change which tests compile or how fast they run. The fix is the same for all: pin the same Go, `GOFLAGS`, `CGO_ENABLED` and shinsoku on every job. Its record directory holds `record.json`, the `go test -json` stream (`test.json`), the shard's timings (`times.json`), the log (`test.log`) and, with `--cover`, `cover.out`. Its exit status is the shard's verdict.
- **The check.** `check` reads the plan and every record. It fails, with exit 1 and a line naming the shard, when a planned package or test ran in no shard or in two, something ran that was not planned, a shard has no record, a record comes from another plan, or a record ran on another commit, tree, toolchain or build environment or with other flags. Tests are checked in whole packages too: a package that reports `no test files`, or runs fewer tests than the plan lists, fails the check. A package whose `TestMain` exits 0 without calling `m.Run` reports no test at all; it is counted as skipped, in every shard that holds its tests, as in the unsplit run. A cut package whose `TestMain` skipped in some shards and ran tests in others fails the check, because no unsplit run can do both. When everything ran but only the coverage profiles cannot be merged, the verdict says so. A shard killed before it wrote `record.json`, a truncated `record.json`, and a `test.json` that does not match the digest its record carries fail the same way. A retried job that uploads the same record again is counted once; two different records for one shard fail. It then writes the merged JUnit XML, a Markdown summary (the verdict, the estimated and real time of each shard, the failed and the slowest tests) and the merged coverage profile. A package cut by test runs its `init` once per shard, so with `-covermode=count` or `atomic` (which `-race` implies) those counts add up across shards; with `set`, or with packages left whole, the merged profile equals the unsplit run's.
- **Flaky tests.** `test --flaky n` reruns each failed top-level test alone up to `n` times and labels it `flaky`, `passes-alone` or `failing`; the record keeps the labels and the shard still fails. `--flaky-pass` counts the shard as passed when every failure was labelled `flaky` or `passes-alone` and every test of each failed package reported a result, and `check` applies the same rule. A binary that died (a panic, even in the last test, a `fatal error`, an `os.Exit` or `log.Fatal` inside a test, a kill, an out-of-memory or a `-timeout`) fails its shard, because its `TestMain` and the tests after it never ran. A package that failed without a failing test (a `TestMain` that exits 1) fails too, and a rerun counts as a pass only when its package passed. A failed package with a `TestMain` is accepted only when the whole package, rerun once as its shard ran it, passes, so a `TestMain` failure is never credited to an unrelated flaky test. That is a risk you take on: a real bug that fails only sometimes, or only next to other tests, then passes the check.
- **Keep the files under `.shinsoku/`.** The tree hash covers every file git does not ignore, except `.shinsoku/`. A plan, a record or a timing file put anywhere else in the checkout changes the hash, and every shard refuses to run.
- **Timings need real runs.** A package `go test` replays from its cache records no time, so give the task `-count=1` when the CI restores the Go build cache.

<a id="what-happens-when-tests-change"></a>

**What happens when tests change.** Every plan lists the tree again and is computed from the merged timing file, so a change between two CI runs is picked up by the next plan, and balance follows the new times:

- **A test is added** (to an existing file, in a new file, or in a new package). The next plan lists it, and `check` asks for it whether its package is cut or whole. With `tests: true` a new test of a cut package is its own unit, estimated at the median of its package's timed tests, else at the median of all timed tests; a new package is estimated at the median of the timed packages, else of every timed unit. A new test inside a package kept whole adds that estimate to the package (with `tests: true`) or is part of the package's next real time. It runs in exactly one shard, which `check` proves, its time is recorded, and the following plan uses that real time. A test added after `plan` and before a shard runs changes the tree hash, so the shard refuses to run: it is never skipped in silence.
- **A test is removed** (a test, a file, a package). It is not listed, so no plan holds it and `check` does not ask for it. Its timing stays in the file only while one of the last 5 plans listed it: each plan has a generation, every shard marks the units of its plan as seen in it, and `times merge` drops a unit no plan listed in the last `--keep-plans` plans (default 5), so the timing file does not grow forever.
- **A test gets slower or faster.** A unit's estimate is the 75th percentile of its last 4 runs since its last confirmed jump. A run more than 3 times above or below that level, and at least 50 ms away from it, is a jump. A jump up raises the next plan's estimate at once, and a second run on the same side replaces the old history. The estimate never falls below the 75th percentile of the last 5 runs, so a drop is planned once it holds in 4 of the last 5 runs: falling early would under-predict whenever the slow level comes back. A lone spike that the next run does not repeat is dropped, and a unit that jumped twice in its last 5 runs alternates between levels, so it is planned at that 75th percentile alone. A drift under 3× reaches the estimate within 2 runs when it grows and 4 when it shrinks.
- **A test is renamed or moved** to another package. The old name is removed and the new one added, as above, so it is estimated from its new package's tests.
- **Balance.** Each plan is packed again from the merged timings. In a simulation of 80 packages on 4 shards over 5 runs, where 8 packages change 5× and 20 drift 2×, the predicted slowest shard stays within 10% of the ideal on every plan after the first, and the real one is within 10% one run after the 5× change and two runs after the drift.

A GitHub Actions matrix: one plan job, four shard jobs, one check job, and the timing file cached between runs. Every job builds shinsoku from the same commit and sets up the Go of `go.mod`, so the shards match the plan; the cache key names the task, so two sharded tasks never restore each other's timings.

```yaml
env:
  SHINSOKU_REF: 0123456789abcdef0123456789abcdef01234567  # replace with a release tag or commit of vtc; every job builds it
  TASK: test
jobs:
  plan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$SHINSOKU_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/shinsoku" ./cmd/shinsoku
      - uses: actions/cache/restore@v4
        with: {path: .shinsoku/times.json, key: "shinsoku-times-${{ env.TASK }}-${{ github.run_id }}", restore-keys: "shinsoku-times-${{ env.TASK }}-"}
      - run: shinsoku plan "$TASK" --shards 4
      - uses: actions/upload-artifact@v4
        with: {name: plan, path: .shinsoku/plan.json, include-hidden-files: true}
  shard:
    needs: plan
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix: {shard: [0, 1, 2, 3]}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$SHINSOKU_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/shinsoku" ./cmd/shinsoku
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .shinsoku}
      - run: shinsoku test --shard ${{ matrix.shard }} --cover --flaky 2
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v4
        with: {name: "shard-${{ matrix.shard }}", path: ".shinsoku/shards/${{ matrix.shard }}", include-hidden-files: true}
  check:
    needs: shard
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$SHINSOKU_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/shinsoku" ./cmd/shinsoku
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .shinsoku}
      - uses: actions/download-artifact@v4
        with: {pattern: shard-*, path: .shinsoku/shards}
      - run: shinsoku check .shinsoku/plan.json .shinsoku/shards/shard-* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY" --cover cover.out
      - if: ${{ !cancelled() }}
        uses: actions/cache/restore@v4
        with: {path: .shinsoku/times.json, key: "shinsoku-times-${{ env.TASK }}-${{ github.run_id }}", restore-keys: "shinsoku-times-${{ env.TASK }}-"}
      - if: ${{ !cancelled() }}
        run: shinsoku times merge .shinsoku/times.json .shinsoku/shards/shard-* --task "$TASK"
      - if: ${{ !cancelled() }}
        uses: actions/cache/save@v4
        with: {path: .shinsoku/times.json, key: "shinsoku-times-${{ env.TASK }}-${{ github.run_id }}"}
```

The check job runs even when a shard failed, so a missing record fails the check instead of skipping it, and it checks before it merges the timings, so a merge problem never hides the verdict. The timings are merged and saved even when the check fails, because a failed run still measured its tests. `times merge` skips, with a warning that names the file, an input it cannot read (a missing first cache, a shard killed before it wrote its timings) and the timings of another task, and writes nothing when no input is left. The vtc repository is public, so the clone needs no credentials. Building it needs the Go version its own `go.mod` names, which can differ from your project's: with the default `GOTOOLCHAIN=auto` go fetches it, and where `GOTOOLCHAIN=local` is set (newer `setup-go` releases do this) install that Go too. A GitLab pipeline with `parallel`, where `CI_NODE_INDEX` counts from 1, set up the same way (an image with the Go of `go.mod`). The check job keeps the exit status of `check`, still merges the timings, and only then exits:

```yaml
stages: [plan, test, check]
variables:
  SHINSOKU_REF: 0123456789abcdef0123456789abcdef01234567  # replace with a release tag or commit of vtc
  TASK: test
default:
  image: golang:1.27
  before_script:
    - git clone -q https://github.com/versatile-sh/vtc.git /tmp/vtc && git -C /tmp/vtc checkout -q "$SHINSOKU_REF"
    - (cd /tmp/vtc && go build -o "$CI_PROJECT_DIR/.shinsoku/bin/shinsoku" ./cmd/shinsoku)
    - export PATH="$CI_PROJECT_DIR/.shinsoku/bin:$PATH"
plan:
  stage: plan
  cache: {key: "shinsoku-times-$TASK", paths: [.shinsoku/times.json], policy: pull}
  script: [shinsoku plan "$TASK" --shards 4]
  artifacts: {paths: [.shinsoku/plan.json]}
shard:
  stage: test
  parallel: 4
  script:
    - shinsoku test --shard $((CI_NODE_INDEX - 1)) --cover --out .shinsoku/shards/$CI_NODE_INDEX
  artifacts: {when: always, paths: [.shinsoku/shards/]}
check:
  stage: check
  when: always
  cache: {key: "shinsoku-times-$TASK", paths: [.shinsoku/times.json], policy: pull-push, when: always}
  script:
    - status=0; shinsoku check .shinsoku/plan.json .shinsoku/shards/* --junit junit.xml --cover cover.out || status=$?
    - shinsoku times merge .shinsoku/times.json .shinsoku/shards/* --task "$TASK"
    - exit $status
  artifacts: {when: always, reports: {junit: junit.xml}}
```

**The playwright splitter.** `split: {by: playwright, shards: 4}` shards a Playwright suite by test, with the same completeness check as the `gotest` splitter. shinsoku lists the suite with `npx playwright test --list --reporter=json` (it starts no browser), packs the tests into shards by recorded time, and runs each shard with `--test-list <file>`, which Playwright has from 1.56. On an older Playwright each shard selects its tests by an anchored, escaped `--grep` instead. `run` must be `npx playwright test` followed by the `args` option, exactly.

```yaml
- id: e2e
  run: npx playwright test --project chromium
  split: {by: playwright, shards: 4, args: ["--project", "chromium"]}
```

| Option | Meaning |
|---|---|
| `args` | The arguments of `npx playwright test`: the config (`-c`), `--project`, `--grep`, `--workers`, file filters. They reach the listing and every shard. `--shard`, `--test-list`, `--reporter`, `--list`, `--repeat-each`, `--last-failed`, `--only-changed` and `-x`/`--max-failures` are refused: a shard cannot honour them |
| `level` | `auto` (default) keeps a file whole and cuts a file only when it is heavier than an even share of the shards; `file` never cuts; `test` cuts every file. A cut never separates a serial group |
| `shared` | Projects whose tests run in every busy shard and are checked once per shard, such as a `setup` project that other projects depend on. The list does not show project dependencies, so name them here |
| `overhead-file`, `overhead-worker`, `default` | Durations: what a file costs each shard that runs it (default `500ms`), what a shard costs to start (default `5s`), and the time given to a test that has no timed sibling in its file (default `5s`) |

- **Test ids.** `project › file:line › title path`, the same in the listing, the plan and the reports. A title that holds `›`, or whose ends are blank, cannot be named in a test list and the plan stops with the id.
- **Serial groups.** The JSON list does not say which describe blocks are serial. shinsoku reads each spec file at the line and column the list gives for the describe and treats `test.describe.serial(...)`, `test.describe.configure({ mode: 'serial' })` inside a describe, and the same call at the top of a file (the whole file) as groups kept on one shard. A file shinsoku cannot read or scan is kept whole, with a note.
- **Times.** Each test's time is its final attempt's, from the JSON reporter, recorded in `.shinsoku/times/<step id>.json` after a passing run. A test with no time takes the median of the timed tests in its file, or `default`. With no time recorded at all, the plan hands the split to Playwright's own `--shard i/n` and says so.
- **Partition.** Pieces (files, or serial groups and tests of a cut file) go to `split/partition`: complete Karmarkar-Karp with a node cap up to 6 shards, longest-processing-time beyond, because the exact search costs k! per node. Each piece weighs its tests plus `overhead-file`; the estimate of a shard adds `overhead-worker`. The plan always has exactly the shards asked for, and a shard with no test runs nothing.
- **Complete.** After the shards, the step fails unless every listed test ran exactly once and nothing unlisted ran. A test retried and passed is one test, flaky, not two. A test that was selected and never executed counts as missing. A listing that cannot load a spec stops the plan.

**Playwright across CI machines.** `shinsoku playwright` is the CI flow of a split `playwright` task, in three jobs:

```sh
shinsoku playwright plan e2e --shards 4              # one job: lists, packs, writes .shinsoku/playwright-plan.json
shinsoku playwright test --shard 2                   # one job per shard, from 0: re-lists, refuses a changed suite, runs, writes its record
shinsoku playwright check .shinsoku/playwright-plan.json .shinsoku/playwright/*   # one job: exactly-once proof, JUnit, Markdown summary
shinsoku playwright times merge .shinsoku/playwright/* --out .shinsoku/playwright-times.json   # cache this file for the next plan
```

`test` refuses to run when the tree lists other tests than the plan (a test added or moved since) or the Playwright version differs, because `--test-list` rows would then select nothing. It writes `report.json` and `junit.xml` (Playwright's JSON and JUnit reporters, written to files), `log.txt`, `record.json` and `times.json` in the shard's record directory. `check` exits 1 when a test is missing or doubled, a shard has no record or another plan's, a test failed, or a shard exited non-zero; a flaky test passes and is listed. `--junit <file>` and `--summary <file>` write the merged JUnit and the Markdown summary, for example to `$GITHUB_STEP_SUMMARY`.

```yaml
jobs:
  plan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/cache@v4
        with: {path: .shinsoku/playwright-times.json, key: "pw-times-${{ github.run_id }}", restore-keys: "pw-times-"}
      - run: npm ci
      - run: shinsoku playwright plan e2e --shards 4
      - uses: actions/upload-artifact@v4
        with: {name: plan, path: .shinsoku/playwright-plan.json}
  shard:
    needs: plan
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix: {shard: [0, 1, 2, 3]}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .shinsoku}
      - run: npm ci && npx playwright install --with-deps
      - run: shinsoku playwright test --shard ${{ matrix.shard }}
      - if: always()
        uses: actions/upload-artifact@v4
        with: {name: "shard-${{ matrix.shard }}", path: ".shinsoku/playwright/${{ matrix.shard }}"}
  check:
    needs: shard
    if: always()
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .shinsoku}
      - uses: actions/download-artifact@v4
        with: {pattern: "shard-*", path: .shinsoku/playwright}
      - run: shinsoku playwright check .shinsoku/playwright-plan.json .shinsoku/playwright/shard-* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY"
      - run: shinsoku playwright times merge .shinsoku/playwright/shard-* --out .shinsoku/playwright-times.json
```

**What was not run.** The Playwright flow was proven here against a real `npx playwright test --list` of a fixture project and against a stand-in `npx` that writes reports shaped like Playwright's reporters. No browser was started and no real shard was run, and the Actions matrix above has not run on GitHub: run it once on a runner that has browsers before relying on it. The JUnit reader and the JSON report fixtures follow the reporters' source, not a recorded run.

<a id="selection-and-how-it-earns-trust"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-selection-and-how-it-earns-trust-dark.svg">
  <img src="docs/assets/section-selection-and-how-it-earns-trust-light.svg" alt="Selection and trust" width="100%">
</picture>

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

**What a change reaches.**

The changed files are those between the merge base of `--base` and `HEAD`, plus staged, unstaged and untracked files (a rename counts as its old and its new path; files under `.shinsoku/` never count). Each step is then decided in this order, and the rule that decided is written into the report:

1. **Every step.** A changed file that matches `always` reaches every step. `shinsoku.yml`, `shinsoku.json`, the mise files (`mise.toml`, `.mise.toml`, `mise.*.toml`, `.config/mise/…`), `.tool-versions`, `Makefile`, `justfile` and `Taskfile.yml` are always in the list; yours adds to it. When the changed files cannot be known (no merge base, as in a shallow clone), every step is affected too.
2. **No rule.** A step with no `inputs` and no `select` is always affected.
3. **`inputs`.** Globs relative to the project root: `*` and `?` inside a folder, `**` across folders, a trailing `/` for a whole folder, `!` to exclude. The last pattern that matches a file decides. `*.md` matches only at the root; write `**/*.md` for any folder. A step whose inputs match no changed file is `unaffected`. Inputs must cover what the step reads, including what its `needs` produce.
4. **`select`.** A selector gets the changed files (only those matching `inputs` when the step has them) and answers "all", the units the change reaches, or none. On a split step by the same splitter, the shards are planned again over those units only: the frozen list holds only those units, never the step's whole pattern, and the completeness check judges the shards against them, so a unit the selection left out that runs anyway fails the step as `<id>#check`, as a reached unit that ran in no shard does.

A step that a running step `needs` always runs. Unknown or unmappable changes always widen, never narrow.

**The gotest selector.**

`select: gotest` lists the step's packages with `go list -deps -test -json` (with the build flags of `flags`, as the splitter does) and returns every listed package that a changed package reaches, through its imports or its tests' imports. A changed file maps to every package that embeds it (`EmbedFiles`, `TestEmbedFiles`, `XTestEmbedFiles`) and to the package of its nearest folder, so `testdata/` and other non-Go files under a package count for that package. It answers "all" for `go.mod`, `go.sum`, `go.work`, `vendor/`, a file in no package, a file outside the project and any `go list` error. `packages` and `flags` default to those of a `gotest` split on the same step. On a step that is not split, `flags` may hold only the build flags that reach `go list` (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`), written literally; anything else is refused. On a split step the split's flag check runs first, before any listing, for `run`, `--filter`, `plan`, `shadow` and `ls --packages`. A change to a package's test file also reaches the packages that import it: the selector works at package level and errs wide.

**Running only what a change reaches.**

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

**Shadow: earning trust.**

```sh
shinsoku shadow                   # the selection against the default branch, then the full run, then the comparison
shinsoku shadow status            # streaks, misses, flakes, time saved
```

`shinsoku shadow` runs the selection as it is, trusted or not, then the full gate on the same tree. Both runs record the tree hash of the files they saw (`git` in `report.json`), and shadow hashes the tree again when the full run ends; when a head or a tree differs, because a step wrote a file that is not ignored (or an ignored Go file) or the tree was edited meanwhile, shadow stops, exits 1 and writes nothing, since two runs of different files prove nothing about the selection. A full-run step whose command, folder and isolation are identical to one the selection already ran reuses its result and is marked `reused_from` in the full run's `report.json` (`--independent-full` reruns it); a reused shard's results still feed the completeness check. Then, for each step of the file, by status, exit code, package result and test result:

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

**Trust.**

`trust: {agreements: N}` on a gate lets `shinsoku run --affected` narrow a step only once its streak reaches `N`. Below it, or without `trust`, the step runs in full and the run says why (`selection not trusted yet (12 agreements in a row, trust needs 30)`). So a selection goes from shadow to enforced step by step, and a single miss sends it back to shadow. `--force-selection` narrows every step anyway, for experiments; the report records it (`"forced": true`).

The ledger lives in the checkout, so a fresh clone, a CI runner included, starts with no trust; keep running `shinsoku shadow` where the ledger is kept.

<a id="the-result-cache-and-how-it-earns-trust"></a>

**Result cache.**

With a `cache` section in the configuration, `shinsoku run` serves the result of a task whose inputs did not change instead of running it, but only once that task's cache has agreed with real runs `agreements` times in a row. A wrong hit, `passed` served for a tree on which the task would fail, is the worst thing this tool could do, so every doubt means "run".

```yaml
version: 1
gates:
  check:
    cache: {agreements: 20}
    tools: ["node --version"]
    steps:
      - id: generate
        run: go generate ./...
        inputs: ["**/*.go", "**/*.proto"]
        outputs: []
      - id: test
        run: go test -race -count=1 ./...
        needs: [generate]
        split: {by: gotest, target: 2m, flags: "-race -count=1"}
      - id: e2e
        run: ./e2e.sh
        inputs: ["e2e/**"]
        cache: false
```

In `shinsoku.json` the same is the top-level `"cache": {"agreements": 20}` and `"tools"`, with `outputs` and `"cache": false` on a task.

- **The key** of a task hashes its command (a shard's own command), `dir`, `env` merged over the gate's, `isolate` mode and whole definition; the variables it inherits, except terminal and session ones and those `cache: {ignore-env: ["CI_*"]}` lists (values only reach the hash); the files its `inputs` match, and for a `gotest` task the files of the `go list -deps -test` closure of its packages with `testdata` and the module files; the `always` files and the default ones, but not `shinsoku.yml` or `shinsoku.json` (the task's definition stands for them); the output of `tools`, plus `go version` and the build-relevant `go env` for a `gotest` task; the keys of its needs; and, for a shard, the packages it runs. A task with `needs` is hashed again when it starts; when a need wrote one of its inputs, its result is neither served nor stored in that run. An isolated task keys on `HEAD` and is never cached on a dirty tree.
- **Never cached**, and `shinsoku run --dry` says why: a task with `cache: false`; one without `inputs` and without a `gotest` selector or split; one that another task needs and that declares no `outputs`; one whose need has no key; anything that cannot be hashed; the last shard of a split, which lists its packages only when it starts.
- **Trust.** A hit below the streak runs anyway and is compared with the stored result: status, exit code, package by package and test by test. An agreement extends the streak once per tree and task definition, and only on a tree other than the one the entry came from. A disagreement reruns the task once: one that does not come back is `flaky` and leaves the streak; one that does is a **MISS**, printed with the differing tests and what the key covered, which resets the streak and deletes the entry. At `agreements` in a row a hit is used, and for a task without `inputs` only on the git tree hash its entry was stored from, since such a task may read any file of the tree (on any other tree it runs and is checked): the task does not run, its status is `cached` (never counted as passed), and its log tail and test results are restored, so `shinsoku compare` and the completeness check of a split still see every test. A run where every result was served exits 0 and says `ALL CACHED`.
- **Flags.** With a `cache` section a run reads and writes. `--force` reads nothing and still stores passing results; `--no-cache` neither reads nor stores; `--serial` and `shinsoku shadow` never read, since they are the reference runs. Nothing uses a hit below its streak.
- **Stored** is only a task that passed, on a run whose git tree hash did not change while it ran; a task that fails or times out deletes the entry of its key. The ledger `.shinsoku/cache/ledger.jsonl` lives in the checkout, so a fresh clone starts with no trust; entries live in `<user cache>/shinsoku/results/<project>/`, written through a temporary file and a rename.
- **Limits.** Outputs are not restored yet: a task that another task needs is cached only with `outputs` declared, and with output globs a trusted hit is used only when every task that needs it is served too; otherwise the producer runs. A shard's key holds its command, so a shard misses once when recorded times move a package. A `gotest` task without `inputs` is served only on an unchanged tree, so a fixture it opens by a relative path is covered; any edit runs it again. A task that declares `inputs` keeps its globs and, for a `gotest` task, the Go closure: a file it reads but no glob names is outside its key and is the user's risk, which the checks against real runs can still catch.

<a id="isolation"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-isolation-dark.svg">
  <img src="docs/assets/section-isolation-light.svg" alt="Isolation" width="100%">
</picture>

A step that writes into the tree (generated code, a formatter that rewrites files, a build that drops artefacts beside the sources) can break another step that reads the tree at the same time. `isolate: worktree` runs such a step in its own `git worktree add --detach` of `HEAD`, outside the project, under `<user cache>/shinsoku/worktrees/<project>/<run>/<id>`, so no other step sees its files. The worktree is removed when the step passes or the run is cancelled and kept, with its path in the log and in `report.json`, when it fails; remove a kept one with `git worktree remove <path>`. A command that exits 127 in a worktree gets a hint: the file it needs is probably made by a need or untracked. When the project is a subdirectory of its repository, the step runs in the same subdirectory of the worktree.

A worktree holds `HEAD`, not your uncommitted changes, so `shinsoku run` refuses an isolated step when the project is not a git repository or the tree is dirty. `--allow-dirty` runs `HEAD` anyway; an isolated split step is then planned in a worktree of `HEAD` too, so it plans what it runs. `.shinsoku` never counts as a change. A fresh worktree also starts without ignored files (`node_modules`, build output): the step must create what it needs.

Use a `lock` instead when two steps share one resource that cannot be copied (a port, a database, a cache directory), or when the step must see your uncommitted changes. Use `isolate` when a step's writes into the tree are the problem.

<a id="from-mise"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-from-mise-dark.svg">
  <img src="docs/assets/section-from-mise-light.svg" alt="From mise" width="100%">
</picture>

`shinsoku init --from mise:<task>` reads `mise tasks info <task> --json`. Each top-level entry of the task's `run` becomes one step, chained in file order as mise runs them (each needs the one before); `shinsoku init` prints the chain and how to release it, `--independent <entry>|all`. An id is never written with `#`:

- a command becomes a step with that command;
- a `{ task = "x" }` entry becomes the step `x`, whose `run` is the leaf command list of `x`, with nested tasks expanded in place; a nested task with another `dir` or `env` gets a `cd` and `export` prefix;
- a task's `depends` become `needs` on a step created once for each dependency, placed before its first user.

`{ tasks = [...] }` groups, `depends_post`, `wait_for`, a custom `shell` and a `run` that starts with `#!` (a script mise runs as a file with its own interpreter) are refused with a fix, because `shinsoku.yml` has no equivalent. Read the generated file before the first run: two steps that write the same files need a lock or a `needs`.

A nested task with many commands becomes one long serial step. `--expand lint` turns each command of the task `lint` into its own step; `--expand all` does it for every task step. The ids are `lint-<tool>` when the command starts with a tool name (`lint-go-vet`, `lint-golangci-lint`, or `lint-<nested task>` for a command of a nested task) and `lint-01`, `lint-02` … otherwise. By default each command step needs the one before it, in file order, so the behaviour is unchanged, and a step that needed `lint` needs its last command. `--independent lint` (or `all`) also expands the task but drops that chain: declare it only for commands that do not depend on each other; a step that needed `lint` then needs every command step.

```sh
shinsoku init --from mise:check --expand lint --independent test
```

**Under mise.**

`shinsoku` runs each command with `sh -c` directly, not through mise. mise runs an inline command with `sh -o errexit -c`, so `shinsoku init --from mise` writes `set -e` in front of every generated command that holds a `;` or a newline: the generated step stops where mise stops, and the choice is visible in `shinsoku.yml`. Commands you write yourself run as written. Run it where the project's tools are on `PATH`: in a shell with mise activated, or as `mise exec -- shinsoku run`. Variables of mise's `[env]` section reach the steps only that way.

<a id="run-records"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-run-records-dark.svg">
  <img src="docs/assets/section-run-records-light.svg" alt="Run records" width="100%">
</picture>

Every run writes `.shinsoku/runs/<UTC time>-<short head commit, nocommit or nogit>-<serial|parallel>[-label]/`, with `report.json` and `steps/<id>.log`. A folder is never overwritten: a second run in the same second gets a `-2` suffix.

`report.json`, schema 1:

| Field | Meaning |
|---|---|
| `schema` | Schema version, `1` |
| `tool`, `version` | `shinsoku` and its version |
| `name` | Folder name of the run |
| `shinsoku`, `label` | The shinsoku run and the `--label` |
| `git` | `{ "head": short commit, empty before the first commit, "dirty": true when the tree had changes, "tree": the hash of every tracked and untracked, not ignored file as it was on disk, "end_tree": the same hash made again when the steps ended }`, or `null` outside a repository. The tree hash is built from the raw bytes on disk of every path the index lists or `git status` reports untracked, each by its exact name (`core.ignorecase` is pinned off), hashed by shinsoku itself as git hashes a blob (SHA-1 or SHA-256, the repository's object format) with no filter, so no `.gitattributes` (`eol`, `text`, `ident`, `filter`), `core.autocrlf`, fsmonitor hook, untracked cache or index bit (skip-worktree, assume-unchanged) changes what is hashed; the executable bit and symlink text count. The entries form the tree id `git write-tree` would give for them, built in memory: nothing is written to the project's index or `.git/objects`, and `git status` runs with `--no-optional-locks`. A sparse checkout has files missing on disk, so its `tree` is empty. Nested repositories and submodules are hashed the same way and folded in, and so are the content of the target of every symlink that points outside the repository and every ignored `.go`, `go.mod`, `go.sum`, `go.work` and `go.work.sum` file outside an ignored folder (files under an ignored folder are not listed one by one, so they do not count); with any of those, `tree` is a `nested-` digest rather than a git tree id. When the hash cannot be made (an empty nested repository, a symlink to a directory outside the repository), `tree` is empty |
| `inputs` | A hash of `go version`, of every key of `go env -json` (run once with the process environment and once with each distinct step `env`, so a `GOENV` file a step reads counts), of the `go.work` and `go.work.sum` content `GOWORK` names, and of the `env` of every step; `GODEBUG` from the environment counts through `go env`. Four keys are left out, each with its reason in `app/inputs.go`: `GOGCCFLAGS` (it embeds a temporary directory new on every call), `GOCACHE`, `GOMODCACHE` and `GOTMPDIR` (paths whose content never changes a result). `go` missing counts as one value |
| `mode`, `jobs`, `fail_fast` | `serial` or `parallel`, the jobs limit, whether `--continue=false` was set |
| `host_cpus` | CPUs of the machine |
| `start`, `wall_ms` | Start time (UTC) and wall time of the run |
| `status` | `passed`, `failed`, `cancelled` after Ctrl-C, `unaffected` when `--affected` left nothing to run, or `cached` when every step that was not unaffected was served from the cache; absent while the run is still going or after shinsoku was killed: `report.json` is written when the run starts, and `shinsoku report` and `shinsoku compare` then say the run did not finish |
| `selection` | With `--affected`: `since`, the merge `base`, `changed` (count), `changed_hash`, `all` (what made every step affected), `forced`, `trust` and per step `{id, decision, rule, units, streak}`; `decision` is `affected`, `narrowed`, `unaffected` or `full` (narrowed or unaffected by the selection, but not trusted) |
| `cache` | With a `cache` section: `mode` (`read-write`, or `write-only` with `--force` and `--serial`), `agreements`, `stored` (results written by this run) and `not_stored` (why none was written) |
| `steps[]` | One entry per step, in file order |

Each step:

| Field | Meaning |
|---|---|
| `id`, `run`, `dir`, `needs`, `locks` | The step as it ran |
| `status` | `passed`, `failed`, `skipped`, `timed-out`, `cancelled`, `unaffected` (not run because the change does not reach it; never a pass) or `cached` (not run: the result of an earlier run was served; never a pass) |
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
| `cache` | With a `cache` section: the step's `key`, the `decision` (`uncacheable`, `absent`, `shadow`, `producer`, `served`, `write-only`, or `per-shard` for a split step) and its `reason`, the run and commit a hit came `from`, the cache `streak`, the `verdict` of a check against the real run, and whether its result was `stored` |

A split step also writes `.shinsoku/times/<step id>.json`: `{ "schema": 1, "step", "splitter", "units_ms": { unit: milliseconds } }`, for `gotest` one entry per package (`example.com/m/pkg`) and per top-level test (`example.com/m/pkg TestName`).

The values of a step's `env` are not copied into `report.json`. Commands are recorded as written, including the `export` prefixes `shinsoku init --from mise` generates for nested tasks.

<a id="proving-a-parallel-gate"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-proving-a-parallel-gate-dark.svg">
  <img src="docs/assets/section-proving-a-parallel-gate-light.svg" alt="Proving a parallel gate" width="100%">
</picture>

A parallel check is only worth having if it fails and passes exactly where the serial one does.

1. Make every split step run its tests rather than replay them: its `flags` and `run` hold `-count=1` for the proof. Without it, go test may replay a package's result from its cache on either side, and an agreement on a replay proves nothing about the split; `shinsoku compare` names each package replayed that way. On a clean tree, run the reference: `shinsoku run --serial --label reference`.
2. Run the parallel gate on the same tree: `shinsoku run`.
3. `shinsoku compare` (or `shinsoku compare <reference> <parallel>`) must print `SAME` for every step and exit 0. It compares the command list, the status and the exit code of each step. It first checks the runs themselves: a run that did not finish, a cancelled run, another gate, another head commit, another tree hash, another dirty flag, a tree that could not be hashed, a tree that changed while a run ran (`the tree changed during run <name>`, for either run), runs outside git, or another `inputs` hash (go version, `go env`, the `go.work` `GOWORK` names in the project root, the env of a step) is a `DIFF` on a `run` row, because SAME needs proof that both runs saw the same files and toolchain. `--allow-different-tree` accepts another or an unknown tree and prints a `note` that says so. What the proof covers: every tracked file and every untracked file that is not ignored, in the whole repository and its nested repositories, except `.shinsoku`, whatever the index marks unchanged; every ignored `.go`, `go.mod`, `go.sum`, `go.work` and `go.work.sum` file outside an ignored folder, so a step's own `dir:` `go.work` counts through the tree whether or not it is ignored; the content of symlink targets outside the repository; the toolchain and environment in `inputs`. What it does not cover: other ignored files (build output, `node_modules`, a `.env`) and any file under an ignored folder, other variables of the process environment, collision-crafted SHA-1 files (object ids are computed without collision detection), files outside the repository reached other than through a tracked symlink, the network and the clock. A step that generates files the repository does not ignore changes the tree of the next run, so ignore generated output (or remove it between runs), and keep ignored inputs the same between the two runs yourself. Time limits are outside the claim: a step that timed out is not comparable, so it is a `DIFF`, never `SAME`, and compare prints a note that says so; a parallel run may pass where the serial one timed out only because it is faster, or time out where the serial one passed because its shards spend one budget and, with fewer jobs than go test runs packages at once, run one after another. go test's own default limit of 10 minutes per package binary is outside the claim too: a cut package whose tests together take longer fails in the serial run and may pass cut, and compare shows that as a test `DIFF`. Tests that modify the module tree while they run (write, edit or remove a file the tree covers, a generated `_test.go` included) are outside the claim: shards compile packages at different moments, so they can see another version of the tree than the serial run did. Each run hashes the tree again when its steps end (re-reading only the files whose size, times, inode or mode changed, or that were modified within 2 seconds of the first hash) and records it as `end_tree`, or as `unhashable: <reason>` when it cannot be hashed; compare prints `DIFF` on the `run` row with `could not be hashed when its steps ended` for the latter, and when it differs from the start, compare prints `DIFF` on the `run` row with `the tree changed during run <name>`, in both cases whatever `--allow-different-tree` says. A step that generates ignored Go files one by one (`*.pb.go`, `*_mock.go`) therefore marks the first run on a tree without them this way: generate them once before the reference run, or write them into an ignored folder. A step that was cancelled or skipped because the run stopped proves nothing and is a `DIFF`; one skipped because a need failed on both sides is `SAME`.
4. Break one step on purpose (an environment variable a step tests, or an edited file), run both again and check that `shinsoku compare` reports the same failure on both sides, and that comparing a passing run with the broken one prints `DIFF` for that step.
5. A `DIFF` on a passing tree means two steps interfere: add a `lock` for the resource they share, or a `needs` for the order they rely on, and repeat.

`shinsoku report` on both runs shows the total wall time against the sum of step walls: the ratio is how much parallelism the gate got.

**Proving a split step.**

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

This is the proof that splitting dropped and doubled nothing on the tree it ran on, for every package that ran on both sides. A package go test replayed from its cache is named on the row (`2 packages replayed from go's test cache in <run> (…): for them this agreement is a replay of an earlier run, not a run, so prove with -count=1`): for it the agreement only repeats an earlier result. `shinsoku verify` makes the same promise before anything runs: it lists every package and every top-level test again and checks that each falls in exactly one shard (for example that `-run '^(TestFoo)$'` does not also catch `TestFooBar`). Run `shinsoku verify` in the pre-push hook, and the serial reference with `shinsoku compare` whenever the shards change shape: after a big move of times, a new package, or a change of `target`.

<a id="development-and-tests"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-development-and-tests-dark.svg">
  <img src="docs/assets/section-development-and-tests-light.svg" alt="Development and tests" width="100%">
</picture>

[mise](https://mise.jdx.dev) installs the pinned toolchain from `mise.toml`.

```sh
mise install && lefthook install
mise run check
go test -race -count=1 ./...
```

`mise run check` runs gofmt, `go vet`, the lint config drift check, `vlint`, golangci-lint, the race tests and Semgrep on new findings; lefthook runs it before every push. The core tests use a fake runner and a fake clock and never wait on a sleep. Requirements and code rules: [CONTRIBUTING.md](CONTRIBUTING.md).

<a id="security"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-security-dark.svg">
  <img src="docs/assets/section-security-light.svg" alt="Security" width="100%">
</picture>

shinsoku runs the commands of `shinsoku.yml` and `shinsoku.json` through `sh -c`, with the environment of the shell that started it. Treat the file like a script and run only files you trust. Planning a split step runs `go list` and parses `_test.go` files; only when a test file cannot be parsed does it fall back to `go test -list`, which compiles that package's test binary and runs it, so its `init` functions and `TestMain` run during planning. Keep secrets out of commands and task definitions: commands are recorded as written, and the values of a step's `env` are not copied into the run record. Today shinsoku makes no network call. To report a vulnerability, see [SECURITY.md](SECURITY.md).

<a id="contributing"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-contributing-dark.svg">
  <img src="docs/assets/section-contributing-light.svg" alt="Contributing" width="100%">
</picture>

See [CONTRIBUTING.md](CONTRIBUTING.md): the layout, the check, and how to add a step source, an executor, a splitter, a selector or a reporter. Each release has an entry in [CHANGELOG.md](CHANGELOG.md).

<a id="license"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-license-dark.svg">
  <img src="docs/assets/section-license-light.svg" alt="License" width="100%">
</picture>

MIT. See [LICENSE](LICENSE). The binary depends on the Go standard library (BSD-3-Clause) and one YAML library, `go.yaml.in/yaml/v3` (MIT and Apache-2.0). No dependency is copyleft.
