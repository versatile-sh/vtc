<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-hero-dark.svg">
    <img src="docs/assets/banner-hero-light.svg" alt="vtc, the Versatile Test Coordinator: split tests across machines and prove nothing was lost. Time-balanced shards for Go, Jest and Playwright, and a proof against the serial run." width="100%">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/versatile-sh/vtc/actions/workflows/ci.yml"><img src="https://github.com/versatile-sh/vtc/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-informational" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/go-1.27-informational" alt="Go 1.27">
</p>

<p align="center">
  <b><a href="#quick-start">Quick start</a></b> &nbsp;·&nbsp;
  <b><a href="#usage">Usage</a></b> &nbsp;·&nbsp;
  <a href="#status">Status</a> &nbsp;·&nbsp;
  <a href="#how-it-works">How it works</a> &nbsp;·&nbsp;
  <a href="#the-proof-model">The proof model</a> &nbsp;·&nbsp;
  <a href="CHANGELOG.md">Changelog</a>
</p>

vtc, the Versatile Test Coordinator, plans, runs and proves the tests of a project. It cuts a Go test step into shards balanced by recorded time, runs only what a change reaches, shards Playwright suites across the machines of a CI matrix, keeps a run inside a CPU and memory budget, and compares every faster run with the serial run, test by test. It is for teams whose test step is the slowest part of the check. **It is new: read [Status](#status) before you rely on it.** The task-runner features that are still in this repository (the result cache, `graph`, `watch` and `prune`) are not documented here. vtc is a separate program from [versatile-sh/shinsoku](https://github.com/versatile-sh/shinsoku): it is neither linked to it nor integrated with it, and it reads only `vtc.yml`, never a `shinsoku.yml` or a `shinsoku.json`.

<a id="what-it-is"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-what-it-is-dark.svg">
  <img src="docs/assets/section-what-it-is-light.svg" alt="What it is" width="100%">
</picture>

A serial test step finishes when its slowest package does, and a hand-made split across CI machines drifts: nobody notices when a package is dropped from every shard or counted twice. vtc owns that problem. It runs the commands of a gate as steps that run together when they can, cuts a long test step into shards of about the same recorded time, for `go test` and for Playwright, checks after the run that every package and test ran exactly once, and keeps every run on disk with the status, wall time, CPU time, peak memory and log of each step.

A faster path is only worth having if it fails and passes exactly where the full path does. So vtc never asks you to take a faster run on its word: `vtc compare` prints `SAME` or `DIFF` for every step against a serial reference run of the same tree, and a selection by imports narrows a run only after it has agreed with the full run often enough.

| For | You get | Start with |
|---|---|---|
| **A team with a slow Go test step** | Shards balanced by recorded time, on one machine or [across a CI matrix](#ci-sharding), and a check that no package or test was dropped or run twice | [Split steps](#split-steps) |
| **A team with a Playwright suite in CI** | One plan, one shard per machine, merged times and JUnit, and a check that every test ran exactly once | [Split steps](#split-steps) |
| **A team that wants to run only what a change reaches** | Selection by Go imports, earned in shadow runs before it narrows anything | [Selection and trust](#selection-and-how-it-earns-trust) |
| **A team with a Jest suite** | `vtc jest run` shards a Jest suite by recorded time across workers on one machine or as a CI shard, merges JUnit and checks that every test file ran exactly once | [Split steps](#split-steps) |
| **A team with Cypress, or any runner that writes JUnit: pytest, RSpec, Gradle, Maven, .NET, cargo nextest** | `split: {by: cypress}` or `split: {by: spec}`, from configuration alone: shards by recorded time and a check that every spec ran exactly once | [Any runner that writes JUnit](#spec-files) |

It does not build, lint or test anything itself: a step is a shell command run with `sh -c`, and the splitters and selectors understand test runners. Caching results and scheduling a whole repository are the work of a task runner such as the separate [versatile-sh/shinsoku](https://github.com/versatile-sh/shinsoku); vtc does not depend on it or call it.

<a id="status"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-status-dark.svg">
  <img src="docs/assets/section-status-light.svg" alt="Status" width="100%">
</picture>

vtc is new. This is what is proven and what is not.

| Proven | Not proven |
|---|---|
| Three reviews tried to break the parity between the serial and the parallel run. Their findings are fixed. | No large real project has run it in parallel yet. |
| The race-enabled test suite of this repository passes: unit tests of every package, and command tests that run real shell steps. | One benchmark against plain `go test` is published: on the generated realistic corpus (200 packages, tests that wait and tests that compute), one commit changed, a fresh build cache (changed-cold), `vtc run --affected` took 27.9 s against 65.1 s for `go test ./...` (5 repetitions, the same job, a 4 CPU GitHub Actions runner, [run 48407015619](https://github.com/versatile-labs/orchestrator-bench/actions/runs/48407015619)). With the build cache restored from the parent commit (changed-warm) it did not win: 3.74 s against 3.66 s, and 392 MB of peak memory against 364 MB. The benchmark ran no other repository or Go version, so this README states no other speed for Go. |
| End-to-end runs of the quick start, `--filter`, `--affected` and `shadow` against a two-package Go module with real `go test`. | A selection has not earned trust on a real commit history. |
| The Playwright flow passes an end-to-end test with real chromium in CI (the `ci` workflow, in `.github/workflows/ci.yml`). | The Playwright shards have not run in a real project's CI matrix. |
| Jest shards on a real suite (93 files, 775 tests): the plan is 7% faster than Jest's own `--shard` at 2 shards and 4% at 4. At 8 shards it is 18% slower with the same maximum work, which the measurement attributes to noise and process warm-up; no speed claim is made over Jest's split. | `vtc jest run` and `check` run it; no `split` option does yet. |
| | Linux runs the tests a change reaches on every pull request and push to `main`. The whole suite, the race tests and macOS and Windows run on a full run: a manual dispatch, or a pull request labelled `full` (or `race`, `portability` for one of them); a push to `main` also runs the race tests; a `v*` tag runs the race tests and macOS and Windows. A pull request that changes Go code of a package with OS-specific paths, processes or files (`app`, `exec`, `prebuilt`, `resultcache`, `tmpslot`, `gitrepo`, `fingerprint`, the `go test` splitter), an OS-tagged file, `go.mod` or the workflow runs macOS and Windows without a label. On Windows `--ui=tui` is not available and falls back to the stream. |

Each feature has one state:

| State | Features |
|---|---|
| **In `main` today** | Parallel steps with `needs`, `locks` and a per-step `TMPDIR`, stable across runs for `go test`; run records; split `go test` steps with the completeness check and the parity proof (`compare`, `verify`), packed by recorded time or into exactly `shards` shards with a learned per-package overhead; `shadow` and the selectors with their trust ledger; `--affected` and `--filter`; a trusted `go test` step running only what changed since its last pass, with `--all` and `affected: false`; CPU and memory budgets from the machine, `budget:` or `--cpus` and `--mem`; `plan`; `ls`; `init --from mise`; `isolate: worktree`; split Playwright steps and `playwright plan`, `test`, `check` and `times merge` for a CI matrix; steps split by `spec` or `cypress` and `spec plan`, `test`, `check` and `times merge`; [CI sharding](#ci-sharding) of split `go test` steps across machines (`plan --shards`, `test --shard`, `times merge`, `check` with merged JUnit, summary and coverage, `--flaky`); `inputs` for a result-caching task runner, with `--plan` and `--shard` for one CI shard; `jest run`, `check` and `times merge` for a Jest suite on one machine or a CI matrix; the flaky recheck, timing, JUnit, coverage and partition libraries |
| **Not wired** | Jest as a `split` option |

"Not wired" is not available in `main`: [Being wired](#being-wired) describes it, and its names may change.

<a id="how-it-works"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-how-it-works-dark.svg">
  <img src="docs/assets/section-how-it-works-light.svg" alt="How it works" width="100%">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagram-architecture-dark.svg">
  <img src="docs/assets/diagram-architecture-light.svg" alt="vtc architecture. A gate file or a mise task gives the steps; git gives the changed files; the project code gives the import graphs. The plan orders the steps in waves. The selection narrows them to what the change reaches, through the Go reverse import closure and the JavaScript import graph, and only after shadow runs have agreed with the full run. The shard planner cuts each split step into shards balanced by the recorded unit times, using one partitioner for go test, Jest and Playwright. The scheduler runs the steps within jobs, locks and a CPU and memory budget, starting go test, Jest and Playwright shards. Results go to the run record. A completeness check fails the step when a package or test ran in no shard or in two, a compare prints SAME or DIFF per step against the serial run, and reports render text, JSON, JUnit and OTLP." width="100%">
</picture>

1. **Steps.** The configuration is checked when it loads: unknown keys, duplicate ids, unknown `needs` and cycles stop everything with the file and the fix. Steps run in waves by their `needs`, two holders of one `lock` never run together, and each step gets its own empty `TMPDIR`. A step can run in its own git worktree (`isolate: worktree`). With `--cpus` or `--mem`, a step also waits until the cores and memory it used before fit the budget.
2. **Shards.** A split test step is planned when its needs have passed: packages are packed by the times of earlier runs into shards that finish together. With `--affected` or `--filter` the step and its packages are narrowed first. A Playwright step is planned the same way, from the listing of its tests.
3. **Check.** When the shards end, vtc lists the packages and tests again and fails the step, as `<id>#check`, if a unit ran in no shard or in two.
4. **Records.** Every run writes `.vtc/runs/<run>/` with `report.json` and one log per step, and the unit times that the next plan uses.
5. **Compare.** `vtc compare` sets the parallel run against the serial reference: same tree, same commands, same status and exit code per step, and for a split step the same tests with the same results. `SAME` or `DIFF`, exit 1 on any `DIFF`.

<a id="quick-start"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-quick-start-dark.svg">
  <img src="docs/assets/section-quick-start-light.svg" alt="Quick start" width="100%">
</picture>

Needs [mise](https://mise.jdx.dev) for `--from mise`. Linux, macOS and Windows are tested in CI; on Windows `--ui=tui` is not available and falls back to the stream. The command is `vtc`. Pick one way to install it.

**Release archive** (Linux, macOS and Windows, amd64 and arm64), from the first release after v1.0.0: download `vtc_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) from the [releases page](https://github.com/versatile-sh/vtc/releases), check it against `checksums.txt` and put `vtc` on your `PATH`. The release also carries `THIRD_PARTY_NOTICES.txt` and SPDX and CycloneDX SBOMs, and each archive has build provenance and SBOM attestations that `gh attestation verify <archive> --repo versatile-sh/vtc` checks ([verifying a release](SECURITY.md#verifying-a-release)).

```sh
sha256sum --check --ignore-missing checksums.txt
tar -xzf vtc_<version>_linux_amd64.tar.gz && install vtc_<version>_linux_amd64/vtc ~/.local/bin/vtc
```

**`go install`** (needs Go 1.27.3 or later):

```sh
go install github.com/versatile-sh/vtc/cmd/vtc@latest
```

**From a clone:**

```sh
git clone https://github.com/versatile-sh/vtc.git && cd vtc
go build -o ~/.local/bin/vtc ./cmd/vtc
```

In a Go project that has a mise step named `check`:

```sh
vtc init --from mise:check            # writes vtc.yml from the mise step
vtc plan                              # the steps in waves: what can run together
vtc run --serial --label reference    # the reference run: one step at a time, in file order
vtc run                               # the parallel run
vtc compare                           # the reference against the parallel run: SAME or DIFF per step
```

It ends with:

```text
comparing 20261207T233428Z-b547e63-serial-reference (serial) with 20261207T233430Z-b547e63-parallel (parallel)
SAME  go-build
SAME  go-vet
SAME  go-test-race-count-1
SAME: 3 steps agree between 20261207T233428Z-b547e63-serial-reference and 20261207T233430Z-b547e63-parallel
```

`init` chains the commands of a mise step in file order, as mise runs them, so the first parallel run is the same chain. Release the chain for commands that do not depend on each other with `--independent`, and give one step per command with `--expand` ([From mise](#from-mise)). A step that fails prints one line with its log path, and `vtc report` prints the slowest steps and the end of each failing log. Run `vtc` where the project's tools are on `PATH`, or as `mise exec -- vtc run`.

<a id="examples"></a>

**Examples.** [`examples/`](examples/) holds small projects whose tests only wait a known time, each with a table of its durations, the distribution to expect over 3 shards and the commands to copy: [Go](examples/go/) (5 packages, a slow `TestMain`), [Jest](examples/jest/) (test names with special characters), [Playwright](examples/playwright/) (a serial group, no browser), [Cypress](examples/cypress/) (five specs that only wait), a [monorepo](examples/monorepo/) of two apps and a shared package (only the apps a change reaches), and [workflows](examples/workflows/) to copy for a GitHub Actions matrix. The `examples` workflow runs each one serially, on one machine and as a matrix, and fails unless the split run matches the serial one.

<a id="changed-by-default"></a>

**Changed by default, `--all` for everything.** A run executes only the tests a change can reach, and when vtc cannot prove that it runs everything and prints `scope    all: <why>`. Jest is the exception: `vtc jest run` narrows only with `--affected`.

| Stack | Default | Everything | What picks the tests |
|---|---|---|---|
| Go (`vtc run`) | a trusted `go test` step runs what changed since its last pass | `--all` (also `--force`, `--serial`) | the vxc selection, [Since the last pass](#selection-and-how-it-earns-trust) |
| Jest (`vtc jest run`) | every file; `--affected` runs the files the change since the default branch reaches | the default, or `--all` | vtc's import graph |
| Playwright (`vtc playwright plan`) | on a step with `select: playwright`, what the change reaches | `--all` | vtc's import graph and the coverage map |
| Vitest (`vtc vitest run`) | the files `vitest list --changed` names | `--all` | the runner's own listing |

Every one of them but Jest runs everything, and says why, when there is no base revision (no repository, no default branch, a shallow clone that does not reach the merge base), on a push to the default branch or a scheduled run in CI (`GITHUB_EVENT_NAME` `push` on the `GITHUB_REF` of the default branch, or `schedule`; on GitLab `CI_PIPELINE_SOURCE=schedule`, or `CI_COMMIT_BRANCH` equal to `CI_DEFAULT_BRANCH`), and when the change is one the selector cannot map: a lockfile, a package manifest, a runner config or tsconfig, a CI workflow, a setup file, a fixture folder, a deleted or renamed file, or a file that is no script. A checkout without a branch (a detached `HEAD`, as many CI systems make) at a commit the default branch holds, its tip or an older one, with nothing changed, also runs everything, in all of them and under `--affected` of `vtc jest run`, `vtc run` and `vtc plan`, unless you name a base. So does, in CI (`CI` set, or one of the variables above), the default branch itself with nothing changed; on your own machine it runs nothing, except under `vtc jest run --affected`. A new branch without a change runs nothing. The per-stack rules are in the Jest, Playwright, Vitest and Selection sections below. Naming a base yourself behaves differently per command:

| Command | Base flags | With `--all` | When it cannot narrow |
|---|---|---|---|
| `vtc run` | `--affected` (default branch), `--since <rev>`, `--base <rev>` (needs `--affected`) | refused | narrows only the steps whose selection is trusted; every other step runs whole, with the reason; no merge base (a shallow clone or unrelated histories, `gitrepo.Changes`) makes every step affected |
| `vtc jest run` | `--affected`, `--since <rev>`, `--base <rev>` | refused | refused when the run cannot be narrowed at all (`--workers`, `--level test`, a configured `testSequencer`); a change it cannot map, or no merge base, still runs every file, with the reason |
| `vtc playwright plan` | `--since <rev>` | refused | plans every test, with the reason, when it is unsure; it works on a step with no `select` |
| `vtc vitest run` | `--base <rev>`, instead of the default branch | refused | runs everything, with the reason, on every case listed above; the base does not turn the widening off |

**Task graphs.** There is no separate task-graph selector. A gate whose steps list `needs` and `inputs` already skips the steps a change does not reach (`vtc run --affected`, [Selection](#selection-and-how-it-earns-trust)), and the stack selector then narrows inside each test step. `inputs` stays opt-in: the git-base selection narrows only steps whose selection is trusted, and trust lives in a ledger in the checkout, so a fresh CI clone narrows nothing until the shared ledger ([#357](https://github.com/versatile-sh/vtc/issues/357)) lands.

<a id="usage"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-usage-dark.svg">
  <img src="docs/assets/section-usage-light.svg" alt="Usage" width="100%">
</picture>

Three things to do after the first run:

```sh
vtc run --filter ./internal/...       # only the Go packages that match; a split step is still checked for completeness
vtc plan --affected                   # what a change since the default branch reaches, and the rule for each step
vtc verify                            # every package and test of a split step is in exactly one shard
```

`vtc run` without a flag runs a trusted `go test` step only on the packages that changed since that step last passed on this machine; `--all` runs every package. `--affected` narrows a step only when its selection is trusted. Trust is earned by `vtc shadow`, which runs the selection and the full check on one tree and compares them (see [Selection and trust](#selection-and-how-it-earns-trust)). Until then `--affected` says why a step still runs whole.

`vtc` with no arguments, `vtc --help` and `vtc <command> --help` print the help on standard output and exit 0. `run`, `plan` (with `--shards` too), `ls`, `report`, `compare`, `shadow status`, `verify`, `check`, `inputs`, `history`, `times` (the view), `explain`, `flaky`, `doctor`, `cache status`, `version` and `schema` take `--json`; `vtc schema` prints the versioned shape of every JSON document. Colours appear only on a terminal and never when `NO_COLOR` is set. A usage error prints one line and `(see vtc <command> --help)`. With `--json`, an error is instead one JSON line on standard error with a stable code (`VTC-E0xx`), its cause and its fix; `vtc explain <code>` prints them and `vtc explain --codes` lists every code. Agents: [AGENTS.md](AGENTS.md).

**Watching a run.** On a terminal `vtc run` opens an interactive view; `--ui tui|stream|auto` chooses it (default `auto`: the view when stdin and stdout are terminals and `CI` is not set, otherwise the plain start and end lines, which are unchanged). `--ui tui` where the view cannot run falls back to the stream with one warning, and `--json` always streams. The view shows one row per step and per shard (state, time, a bar of the elapsed time against the planned time, packages done of planned, tests passed, failed and skipped), the ETA of the run from the planned times of the shards, and the tests that fail, as they fail; the log of a shard is the output of its `go test -json` stream. It repaints at most 10 times a second from what the run has written, reads each log by offset into a bounded buffer and never blocks the run. Up and down select a shard or a failure, tab moves between the two lists, enter opens the log, `?` lists the keys, `c` then `y` cancels the run and `q` quits (a running run is cancelled first). A passed run closes the view; a failed one stays on its summary until `q`. Either way the summary (wall time, CPU time, the peak memory of the largest step, the slowest shard and the spread between the slowest and the fastest) is printed on the normal screen, and the exit status is the one `--ui stream` gives. The terminal is restored when the run ends, on a panic and on an interrupt, and the view follows a resize.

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

**Exit status.**

| Exit status | Meaning |
|---|---|
| 0 | Every step that ran passed, or nothing was affected; `compare`: every step is the same; `verify`: every split is complete; `shadow`: the selection agreed and the full run passed; `test`: the shard passed; `check`: every planned unit ran exactly once and every shard passed |
| 1 | A step failed, timed out, was cancelled or skipped; `compare`: a step differs; `verify`: a split drops or doubles a unit; `shadow`: a miss, a differ, an unproven step, or the full run failed; also when the runs saw different trees; `test`: the shard failed or was cancelled; `check`: a unit was dropped or doubled, a record is missing, doubled or from another tree or flags, or a shard failed |
| 2 | Usage or configuration error, an unknown `--base` revision; nothing ran. Every error of this status carries a code ([AGENTS.md](AGENTS.md#error-codes)) |

**Commands.**

| Command | Does |
|---|---|
| `vtc init [--from <source>:<arg>] [--expand t,t\|all] [--independent t,t\|all] [--force]` | Writes `vtc.yml`. `--from mise:<step>` expands a mise step; `--expand` and `--independent` give one step per command of a nested step ([From mise](#from-mise)). Without `--from`, a `mise.toml` with a `check` step is used, otherwise a commented starter file is written. Refuses to overwrite without `--force`. Writes `.vtc/.gitignore` (`*`) so run records never show in `git status`; the project's own `.gitignore` is never edited |
| `vtc run [step...] [--gate <name>]` | Runs the gate: every step, split and balanced ([run flags](#usage)), or the steps named and the steps they need |
| `vtc plan [--units] [--gate <name>]` | Prints the plan: the waves, each split step's shards with their estimates and balance, a table of each shard's units, estimate and distance from the mean with the spread between the slowest and fastest (`--units` lists every unit; `--json` carries them all), the selection with `--affected`, the filter. Takes the flags of `run` that shape a plan. With `--shards`, it writes a plan for a CI matrix instead ([CI sharding](#ci-sharding)) |
| `vtc plan <step> --shards <n> [--out <file>] [--times <file>] [--build] [--affected [--base <rev>] [--force-selection] \| --select-from <file\|->]` | Freezes the packages of a split `go test` step and the top-level tests of each, assigns them to `n` shards by recorded time and writes the plan with the tree hash, the flags and the listing digest. Prints the predicted slowest shard and the ideal. `--build` also builds and vets every test binary once into `build/` beside the plan, for the shards to run instead of compiling With `--affected`, plans only the packages the change since `--base` reaches, as `run --affected` selects them; a step the change does not reach plans no unit, and its empty shards start no `go test` ([CI sharding](#ci-sharding)). With `--select-from`, plans only the units of a `vtc.selection/1` document an external selector wrote ([the selection contract](#selection-contract)) |
| `vtc test --shard <i> [--workers <n>] [--plan <file>] [--out <dir>] [--cover] [--results <file>] [--flaky <n> [--flaky-pass]] [--junit <file>] [--summary <file>]` | Runs exactly shard `i` of the plan on this machine and writes its record, and with `--junit` and `--summary` that shard's own JUnit XML and Markdown summary; refuses when the commit, the tree hash, the flags, `GOFLAGS`, the go toolchain, the build environment or the vtc build differ from the plan's. `--workers` fans the shard into lanes that run at once (opt-in, default 1: the shard is one go test, run through the vxtest engine like `vtc run` unless `engine: go`, `VTC_ENGINE=go`, a wrapper `command` or `plan --build` says otherwise; it runs twice GOMAXPROCS packages at once, unless `-p` is in the flags or `GOFLAGS`, because tests that wait would otherwise hold every slot while the rest of the shard waits to compile), cuts a heavy package by test across lanes only when the plan's estimates say the slowest lane shrinks by more than one process overhead, and never cuts a package that has a `TestMain`; the processes of a cut package run at once on this machine, so its tests must not share files, ports or databases outside a `TestMain`; it pays only with a heavy package and costs memory (60 to 80 percent more peak RSS measured on runners); `run` and its `--cpus`/`--mem` are unchanged |
| `vtc times [filter] [--top <n>] [--sort wall\|cpu] [--runs <n>] [--steps] [--packages] [--tests]` | The slowest packages and tests (or, with `--steps`, steps) of the latest run, against the median of the earlier `--runs` runs, with a sparkline of them. `--sort cpu` needs `--steps`: CPU time is recorded per step |
| `vtc times merge <file\|record dir...> [--out <file>] [--keep-plans <n>] [--task <task>]` | Merges the timing files of many shards, and the previous merged file, into one for the next plan; drops the units none of the last `n` plans listed (default 5). Skips, with a warning naming the file, an input it cannot read and the timings of another step |
| `vtc check <plan> <record...> [--junit <file>] [--summary <file>] [--cover <file>] [--results <file>]` | Fails when a planned package or test ran in no shard or in two, a shard has no record or two, or a record ran on another commit, tree, toolchain, build environment or with other flags; writes the merged JUnit XML, a Markdown summary and the merged coverage. Exit 1 when the check fails or any shard failed |
| `vtc deps warm [--race] [--cover] [--covermode <mode>] [--tags <list>] [--flags <go test flags>] [package...]` | Compiles the dependencies of the tests of the packages (default `./...`), the standard library included and the module's own packages left out, into the go build cache with the build flags of the test run, so a test job or a shard that restores that cache compiles only the module; prints the packages compiled and already cached. Idempotent |
| `vtc go-test <go test words>` | Runs `go test -json -count=1` with the test binaries of unchanged packages kept in `.vxc/vtc/testbin` of the project, linked again only when their build changes; any other form runs `go test` itself. The shards of a split step with `binaries: reuse` run through it. With `-engine=vxtest` first, as the shards of a step that runs through vxtest (the default when a binary is found), it runs the words with the `vxtest` binary (`VTC_VXTEST`, else on `PATH`) and falls back to `go test` (or the `binaries: reuse` route after `-binaries=reuse`) |
| `vtc config check [--json]`, `vtc config schema` | `check` loads `vtc.yml` with the rules `run` applies and prints every problem with file, line, key and fix, exit 2 on any; `schema` prints the JSON Schema editors use ([Configuration](#configuration)) |
| `vtc ls [--packages]` | Lists the steps with their dependencies, split, selector, folder and commands; `--packages` adds the Go packages of each `go test` step |
| `vtc shadow [--base <rev>]` | Runs the selection and the full gate on the same tree, compares them step by step, package by package and test by test, and appends one line to `.vtc/shadow/ledger.jsonl`. `--base` defaults to the default branch (`origin/HEAD`, then `main`, then `master`); `--since` is an alias. `--independent-full` reruns every step instead of reusing identical ones; `--confirm=false` skips the rerun of a disagreement |
| `vtc shadow status` | Per step: agreements in a row since the last miss, whether that reaches `trust`, agreements, misses, flaky disagreements and the time the selection saved |
| `vtc verify` | Checks, without running a step, that every split step runs each unit exactly once; exit 1 when a unit is dropped or doubled |
| `vtc report [run]` | Prints the last run, or the named one; `--html [--out <dir>] [--runs <n>]` writes an offline HTML page of the run history and `summary.md` instead (see [Profiling for agents](#profiling-for-agents)) |
| `vtc compare [runA] [runB]` | `SAME` or `DIFF` per step; a split step is one row, compared package by package and test by test. With no run named, it compares the newest serial run with the newest parallel run that selected nothing; with one, that run with the newest other run. `--allow-different-tree` accepts runs of different trees and says so in the output ([Proving a parallel gate](#proving-a-parallel-gate)) |
| `vtc inputs <step> [--format list\|turbo\|vtc] [--hash] [--plan <file> --shard <i>]` | Prints what a step reads, repo-relative and sorted ([Under a task runner](#usage)): for a `go test` step, every file of the project packages its tests build (the Go files of every dependency, embeds, `testdata`, every file in a package folder and in its subfolders that hold no other package, except files git ignores), `go.mod`, `go.sum`, the configuration and the files its `inputs` select, then the variables that change the result as `$NAME`; for another step, the files its `inputs` select. `--format turbo` prints the `inputs` and `env` of a `turbo.json` task, `--format vtc` the `go` and `inputs` keys of a task runner step. `--hash` prints one digest of the files, the values of those variables, the Go version and the vtc version. With `--plan` and `--shard`, it prints what that shard of a [CI sharding](#ci-sharding) plan reads |
| `vtc playwright plan\|test\|check\|times` | The CI flow of a split Playwright step ([Split steps](#split-steps)) |
| `vtc spec plan\|test\|check\|times` | The CI flow of a step split by `spec` or `cypress` ([Split steps](#spec-files)) |
| `vtc jest run\|check\|times` | Shards a Jest suite by recorded time, on one machine (`--workers k`) or as one CI shard (`--shard i/n`), checks and merges ([Split steps](#split-steps)) |
| `vtc explain <task\|package\|package.TestName\|code> [--affected] [--base <rev>] [--codes]` | Why a package or test runs, or is left out, in the next run: the step, the decision and its rule (the same selection `run` takes), the last pass of the step and the last result recorded. A task of the gate prints what it runs, its needs, inputs, split and selector, whether it runs whole, narrowed or not at all and why, and its last pass; `./name` always names a package. An error code such as `VTC-E010` prints its exit status, cause and fix; `--codes` lists them all |
| `vtc flaky [--top <n>]` | Tests that failed and then passed on one tree across runs, and the tests a shard rerun labelled flaky or passes-alone |
| `vtc profile [step...] [--top <n>] [--runs <n>] [--rerun <n>] [--out <dir>] [--last] [--prompt]` | Runs the gate (or, with `--last`, reads the last finished run) and writes `report.json` and `report.md`: where the time goes, what drifted from its history and what to fix first; see [Profiling for agents](#profiling-for-agents) |
| `vtc cache status [--json]` | The kept test binaries of `binaries: reuse` in `.vxc/vtc/testbin`: per store its build flags, binaries, size and last use, and any store earlier versions left in the user cache |
| `vtc clean [--all]` | Deletes this project's `.vxc/vtc` folder and prints the bytes freed; `--all` also deletes the test-binary stores earlier versions kept in the user cache, never the shinsoku runner's `results` |
| `vtc doctor` | Go, `GOFLAGS`, `GOCACHE`, `TMPDIR`, the state folder, cgroup limits, CPUs, the configuration and git, each ok, warn or fail with a fix line; exit 1 when a check fails. It runs `go` in the project with its environment and writes nothing: a folder that does not exist yet is checked through its nearest parent |
| `vtc history [-n <count>]` | The past runs and CI shard records, newest first: when, commit (`+` when the tree was dirty), mode, shards, wall, CPU, largest peak memory of a step, verdict (a CI shard accepted by `--flaky-pass` reads `passed by flaky-pass`, or `flaky-pass unchecked` when its plan is gone), tests run and failed tests; a package that failed with no failing test shows only in the verdict |
| `vtc runs [run \| trends] [-n <count>] [--runs <n>] [--top <n>]` | Reads the [run records](#run-record): with no argument the newest records (when, run, commit, branch, status, wall, CPU, largest peak memory, tests, failed tests, cache hit rate); with a run name that record, its steps, slowest tests and hints; `trends` the slowest tests over the last `--runs` records (default 20) by their median, with their series, and the flaky tests: a test that failed and passed in records of the same tree hash (or the same commit on a clean tree), the same OS and architecture and the same kind and mode of run, or that a shard rerun labelled; a test is its package and name, so tests of one name in two packages stay apart. `-n` and `--runs` read at most 1000 records. A dirty tree with no hash never counts, so a test fixed between two runs of an edited tree is not flaky. Only a run name as `runs` lists it is accepted, never a path; a record that cannot be read is skipped with one warning on stderr `history`, `times` and `flaky` read the run folders and shard records as before |
| `vtc version` | The version (the module version of the build, a tag or a pseudo-version such as `v1.0.1-0.20261214184107-e86161526eb4` for a `go install ...@<rev>`, else `devel+<commit>`, with `+dirty` for a modified tree, else `devel`), commit, build date, Go version and platform; set the commit and date with `-ldflags "-X github.com/versatile-sh/vtc/app.Commit=<sha> -X github.com/versatile-sh/vtc/app.Date=<UTC time>"`, or let a `go build` inside the repository stamp the commit, its dirty mark and its time (`committed`); the build date stays `unknown` without `-ldflags`; the version itself is always read from the build information, and a `-X` on `app.Version` is overwritten |
| `vtc schema [name] [--json]` | The name, version and key paths with their types of every JSON document vtc prints, or of the one named; a shape never changes within a version ([AGENTS.md](AGENTS.md#json-schemas)) |
| `vtc --version` | Prints one line, the version |
| `vtc help <command>` | The flags of a command and an example of it |

**Inspecting.** `history`, `times`, `explain` and `flaky` read the records a run already left; nothing new is stored.

```
$ vtc history -n 3
WHEN    REF       MODE      SHARDS   WALL    CPU  MAX RSS  VERDICT  TESTS  FAILED TESTS
3h ago  c3d4e5f+  parallel       1  26.0s  29.5s   300 MB  failed       3             1
2d ago  b2c3d4e   parallel       1  21.0s  24.5s   300 MB  passed       1             0
3d ago  a1b2c3d   parallel       1  20.0s  23.5s   300 MB  passed       1             0

$ vtc times --top 3
KIND  NAME          WALL  PREV  TREND  LAST RUNS
pkg   p/a           8.0s  4.0s  +100%  ▁▂█
pkg   p/b           6.0s  6.0s      =  ▁▁▁
test  p/a TestFast  3.0s     -      -  ▁

$ vtc plan
test: 3 shards, slowest 1m40s, fastest 1m30s, spread 10.0s (10%)
SHARD    UNITS    EST  VS MEAN  FIRST UNITS
test#01      1  1m40s      +7%  m/a
test#02      2  1m30s      -3%  m/b m/e
test#03      2  1m30s      -3%  m/c m/d

$ vtc explain m/b --since main
m/b
  step      test
  next run  skipped (narrowed)
  why       gotest: 1 of 5 packages reached; not run and not passed
  last pass none recorded on this machine
  last run  never recorded

$ vtc flaky
TEST          FAILED  SOURCE  LABEL  LAST
p/b.TestRace     1/4  rerun   flaky  1h ago
p/a.TestBad      1/2  runs    -      4h ago

$ vtc doctor
CHECK    STATUS  DETAIL
go       ok      go1.27.3 linux/amd64
GOFLAGS  warn    -mod=vendor
cgroup   warn    CPU 2.0 cores, memory 8.0 GB
config   ok      1 gate, 4 steps
fix GOFLAGS: GOFLAGS changes every go command and is part of the plan identity: set it the same on every machine, or unset it
fix cgroup: the quota lets 2.0 of 4 CPUs run: pass --concurrency 2, or --cpus 2.0, so steps do not queue on throttled cores

$ vtc version
vtc v1.0.1-0.20261214184107-e86161526eb4
commit    0123456789ab
built     2026-12-01T10:00:00Z
go        go1.27.3
platform  linux/amd64
```

<a id="profiling-for-agents"></a>

**Profiling for agents.** One command gives an agent, or a person, what it needs to speed up a test suite:

```
$ vtc profile --top 5
...
PASSED in 41.2s, 6 passed: vtc report 20261201T100000Z-c3d4e5f-parallel
profile  .vtc/profile/20261201T100000Z-c3d4e5f-parallel/report.md
finding  slow-tests: 3 slow tests take 55% of the test time
finding  dominant-test: m/a.TestBig takes 67% of m/a
finding  regression: m/a.TestBig took 12s against 4.2s over its last 3 runs
```

`vtc profile` takes the flags and steps of `vtc run`, runs the gate once and writes two files to `--out` (default `.vtc/profile/<run>/`); `--last` writes them for the last finished run without running anything. `report.md` is short and lists the findings first, each with its evidence, its metrics, the time at stake and the class of fix; `report.json` holds the same facts for a program. `VTC_PROFILE=<dir> vtc run` writes the same two files to `<dir>` after any run; it is off by default and costs nothing when off, and steps never see the variable. Neither file holds a step's command or an environment value.

Then it reruns the `--rerun` slowest Go packages (default 3, `0` for none) once each with `go test -count=1 -cpuprofile -memprofile`, and keeps in the same folder `<package>.cpu.pprof`, `<package>.mem.pprof` and `<package>.top.txt` (the `go tool pprof -top` text). Those reruns happen only in profile mode, never in a normal run. Code-level detectors read the profiles and the package's test files and add findings that name a `file:line`, the share of the time and the class of fix.

`vtc profile --prompt` (with `--last` to skip the run) prints, on stdout and nothing else, a brief to paste to an AI agent: the run, the five findings with the most time at stake and their fix class, the slowest tests, and the paths of `report.md`, `report.json` and the profiles; the run lines go to stderr.

```
$ vtc profile --last --prompt
Speed up the tests of this repository without changing what they check.
vtc profiled run 20261201T100000Z-c3d4e5f-parallel of gate check (passed): wall 41.2s, CPU 2m3s, test time 1m20s, compared with 12 earlier runs.
Full report: .vtc/profile/20261201T100000Z-c3d4e5f-parallel/report.md; machine-readable: .../report.json (schema 1).

Findings, largest time at stake first:
1. [slow-tests] m/a.TestBig, m/b.TestS1, m/b.TestS2: 3 slow tests take 55% of the test time (14.8s at stake). Fix: ...
...
```

`vtc report --html [--out <dir>] [--runs <n>]` writes `report.html`, one self-contained page (inline style, script and data; no network, no external asset) built from the recent runs of the gate: wall time per run, the slowest tests and their trend, flaky tests with their flip rate, regressions, shard balance per run, the test cache hit rate and the findings, filtered by tool (Go, Playwright) and by package or name. Its data is the same as `report.json`. It also writes `summary.md`, the top findings as a Markdown table. In GitHub Actions:

```yaml
- name: Test report
  if: always()
  run: |
    vtc report --html --out test-report
    cat test-report/summary.md >> "$GITHUB_STEP_SUMMARY"
- uses: actions/upload-artifact@v4
  if: always()
  with:
    name: test-report
    path: test-report/
```

A run of at least 10s also prints one hint line on stderr when its own results show a bottleneck, for example `vtc hint: 3 slow tests take 55% of the test time; run "vtc profile --last" for details`. It reads no history, never changes stdout or the exit status, and `VTC_HINTS=0` turns it off.

`report.json`, schema 1. Times are milliseconds, shares are fractions of `run.test_ms` (the summed package times) or, for steps, of `run.wall_ms`:

| Key | Holds |
|---|---|
| `schema` | The version of this format; it changes when a key does |
| `run` | `name`, `gate`, `status`, `start`, `wall_ms`, `cpu_ms`, `peak_rss_kib`, `test_ms`, and `steps`: each step or shard with `id`, `split_of`, `status`, `wall_ms`, `cpu_ms`, `peak_rss_kib`, `share`, slowest first |
| `history_runs` | How many earlier finished runs of the gate were compared (`--runs`, default 20) |
| `packages` | The slowest Go packages: `name`, `step`, `ms`, `tests`, `test_ms` (their top-level tests), `setup_ms` (the rest: build of fixtures, `TestMain`, init), `share` |
| `tests` | The slowest top-level tests or specs: `name`, `package`, `step`, `ms`, `share`, `history_ms` (earlier runs, oldest first) |
| `shards` | Per split step run in several shards: `step`, `shards`, `max_ms`, `mean_ms`, `imbalance` (max over mean), `slowest`, `top_unit`, `top_unit_ms` |
| `cache` | `packages`, `cached` (replayed from the go test cache), `hit_rate` |
| `flaky` | Tests that failed and passed on one tree, or that a shard rerun labelled: `name`, `failed`, `runs`, `source` |
| `regressions` | Tests slower than their history: `name`, `ms`, `p75_ms` and `spread` of their earlier passing times, `samples`; a test regresses when it is 200ms and half its p75 (or its spread, if larger) above that p75, with at least 3 samples |
| `profiles` | One entry per rerun package: `package`, `wall_ms`, `cpu_ms`, and the files `cpu`, `mem`, `top`, relative to the report folder; `error` when the rerun failed (its profiles may be partial) |
| `findings` | Ordered by `impact_ms`, the time at stake: `kind`, `subject`, `detail`, `fix`, `evidence` (the metrics, in ms or counts) |

| Finding | Fires when | Fix class |
|---|---|---|
| `slow-tests` | The 3 slowest tests take 30% of a test time of at least 10s | Profile them first and cut their work |
| `dominant-test` | One test takes half of a package of at least 2s | Split it into parallel subtests or cut it by case |
| `setup-heavy` | A package of at least 2s spends 1s and half its time outside its tests | Build the fixture once, or move setup into the tests that need it |
| `serial-package` | 4 or more tests whose times add up to 90% of their package, none dominant | Mark the independent tests `t.Parallel` |
| `wait-bound` | A step of at least 5s used less than 15% of its wall as CPU | Replace sleeps with signals or a fake clock; keep network and disk out of unit tests |
| `shard-imbalance` | The slowest shard of at least 5s took 1.5 times the mean | Split the dominant unit by test, or refresh the recorded times |
| `regression` | A test is slower than its history, as above | Find the change that slowed it |
| `flaky` | As `vtc flaky` | Remove its dependence on order, time or shared state |
| `regexp-compile` | Regexp compilation takes 5% of a rerun's CPU; the subject is the calling line | Compile once into a package-level variable |
| `encode-format-heavy` | `encoding/json` or `fmt` formatting takes 15% of the CPU | Decode once; build strings with `strconv` or a reused buffer |
| `gc-heavy` | Garbage collection and allocation take 25% of the CPU; the subject is the line that allocates most bytes | Cut allocations there, reuse buffers or preallocate |
| `goroutine-spin` | Scheduling, spinning and lock contention take 20% of the CPU | Bound the workers; block on channels instead of polling |
| `sleep-bound` | A package of at least 2s used less than 20% of its wall as CPU; the subject is the first `time.Sleep` of its tests | Wait on a signal, back off briefly, or fake the clock |
| `ignores-short` | A test of at least 5s never calls `testing.Short` | Skip it under `testing.Short()` |

Every command takes `--cwd <dir>` (run as if started there: read its configuration, keep its records under its `.vtc`) and `--gate <name>` where it reads a gate. `--concurrency` takes a count or a percentage of the CPUs (`50%`), with `--jobs` as an alias.

**Flags of `run` and `plan`.**

| Flag | Does |
|---|---|
| `--filter <pattern>` | Run only the Go packages that match: an import path, a `./dir/...` pattern relative to the project root, or any `go list` pattern. Repeatable. Narrows each `go test` step (one with a `gotest` `select` or `split`) to its matching packages, keeps the steps they depend on whole, and drops steps without packages. A split step's completeness check judges the shards against the filtered packages |
| `--affected` | Run only what the change since `--base` reaches, on the steps whose selection is trusted ([Selection](#selection-and-how-it-earns-trust)). With `--filter`, a step runs the packages both keep, or the filtered ones when they share none |
| `--base <rev>` | The revision `--affected` measures from; default the default branch. Needs `--affected` |
| `--since <rev>` | Alias of `--affected --base <rev>` |
| `--force-selection` | With `--affected`, narrow untrusted steps too; recorded in the report |
| `--concurrency <n\|N%>`, `--jobs` | The jobs limit; default half the CPUs. `--concurrency 1` runs one step at a time but still splits |
| `--cpus <n>` | `run` only. CPU budget in cores. Default: the machine's CPUs, or its cgroup CPU quota when lower; `budget: {cpus: …}` in `vtc.yml` overrides the default and the flag overrides both; `0` turns the CPU budget off. A step starts only when the cores it used in its last five passed runs (CPU time over wall time, p75, read from the newest 32 runs of the gate) fit what the running steps leave, so the steps never ask for more cores than the budget. A step with no passed run counts as 1 core and no memory, not as the whole budget: a first run, or a CI machine with no history, then starts steps as the jobs limit allows. A step above the budget starts only when nothing else runs. The jobs limit still applies, a budget that never binds starts steps in the order they start without one, and no ready step is passed over for more than twice the jobs limit starts. `--serial` takes no budget |
| `--mem <size>` | `run` only. Memory budget such as `512M` or `2G`; `0` turns it off. Default: the memory the machine has available when the run starts (`MemAvailable`), or what the cgroup memory limit leaves when lower (the limit less the memory in use, its reclaimable page cache, `inactive_file`, not counted); none where neither can be read (macOS, Windows). `budget: {mem: …}` overrides the default and the flag overrides both. The same rule with the p75 peak memory of the last five passed runs. A step's recorded peak memory is its largest single process, so a step that runs several processes at once (`go test` with `-p` above 1) is counted under what it holds |
| `--all` | Run every package of every `go test` step: without it, a trusted `go test` step runs only what changed since its last pass ([Selection](#selection-and-how-it-earns-trust)). Refuses `--affected`; `affected: false` in the file does the same for every run |
| `--force` | Run every package of every `go test` step, as `--all` does |
| `--serial` | The reference run: one step at a time, in file order, split steps unsplit. Refuses `--affected` and `--filter` |
| `--failure-first[=false]` | Start the ready steps and shards that failed in the recent run records first ([Failure-first order](#failure-first-order)); default on, `=false` or `failure-first: false` in the file keeps plan order, and `--serial` always does. `run` only |
| `--label <text>`, `--allow-dirty`, `--keep-tmp`, `--json`, `--executor local` | `run` takes all of them, `plan` only `--json`. Name the run; run isolated steps on a dirty tree ([Isolation](#isolation)); keep the `TMPDIR` of failed steps (a split `go test` step's until its next run); print the report as JSON; the executor |

A run always keeps going after a failure, so one run reports every failing step; steps that depend on a failed one are skipped. The live lines print the start and end of each step, and the logs on disk and the report hold the rest.

The default gate is the only one in the file, or the one called `check`. A run is named by its folder name or its path.

**Under a task runner.** A runner that caches results can skip a test step, or one CI shard, when nothing it reads changed. `vtc inputs <step> --hash` names everything the step reads in one digest, in about 30 ms once the package listing is remembered: put it in a variable the runner keys on. A step reruns when any file it reads, the Go version, a build variable or the vtc version changes. A file the tests open outside their package folders and the step's `inputs` is not seen: add it to `inputs`. The listing is remembered under the user cache folder, never in the project, and is listed again when any Go file, module file or file name of the project changes.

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

<a id="comparison"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-comparison-dark.svg">
  <img src="docs/assets/section-comparison-light.svg" alt="How it differs" width="100%">
</picture>

Documented features only. No speed is compared, because none is measured ([Status](#status)). The columns state what plain `go test` and a hand-written CI matrix do: check them against the setup you use.

| | vtc | plain `go test` | A hand-written CI matrix |
|---|---|---|---|
| Unit of work | A step of the configuration; for `go test`, a Go package or a shard of packages or tests | A Go package | One job per hand-picked package group |
| Parallelism | Steps and shards, `--concurrency` (default half the CPUs), within a CPU and memory budget taken from the machine by default | Packages, `-p` | One machine per job |
| Balance | Shards cut by the recorded time of every package and test, so they finish together | none | Group sizes picked by hand, stale as the suite grows |
| Nothing dropped or doubled | A completeness check after every split, and `vtc verify` before | none | none |
| Only what a change reaches | `--affected`, by Go package imports, trusted only after shadow runs agree | no such option | Path filters written by hand |
| Record of a run | `.vtc/runs/<run>/report.json`: status, wall time, CPU time, peak memory and log of each step | the `-json` stream of one invocation | The CI log of each job |
| Proof against the serial run | `vtc compare`: `SAME` or `DIFF` per step, test by test | no such command | no such command |

<a id="configuration"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-configuration-dark.svg">
  <img src="docs/assets/section-configuration-light.svg" alt="Configuration" width="100%">
</picture>

vtc reads `vtc.yml` at the project root (or `--cwd`). `vtc init` writes it. The same small check:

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

**Editor support and `config check`.** [`docs/vtc.schema.json`](docs/vtc.schema.json) is the JSON Schema of `vtc.yml`, generated from the Go types the loader decodes into, with a description for every key and the registered splitters and selectors as the values of `by`. `vtc init` writes its address as the first line of the file, `# yaml-language-server: $schema=https://raw.githubusercontent.com/versatile-sh/vtc/main/docs/vtc.schema.json`, which VS Code with the YAML extension, Neovim and JetBrains editors read for completion, hover and inline errors; add the same line to a file you wrote by hand. `vtc config schema` prints the schema of the build you run. The schema helps while you type and the loader stays the authority: `vtc config check [--json]` loads the file with every rule `run` applies and prints each problem with its file, line, key and fix (unknown keys, a bad duration, a need that is no step, a cycle, a splitter or selector this build does not register); exit 2 when there is one, with the document on stdout and the error line on stderr under `--json`.

**Keys.**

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
| `affected` | Optional, at the top: `false` makes every run take every package of its `go test` steps, as `--all` does ([Selection](#selection-and-how-it-earns-trust)) |
| `failure-first` | Optional, at the top: `false` starts ready steps and shards in plan order instead of failure-first ([Failure-first order](#failure-first-order)), and `vtc spec plan` keeps the specs of a shard in path order; `--failure-first` on the command line wins |
| `budget` | Optional, at the top: `{cpus: 8, mem: 4G}` replaces the machine's CPUs and available memory as the run budget; either key alone, `0` turns that limit off, and `--cpus` or `--mem` win over it ([Flags](#usage)). Checked at load |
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
| `select` | A selector that maps changed files to the step's units: `select: gotest`, or `select: {by: gotest, packages: [...], flags: "..."}`; `select: playwright` on a step split by `playwright`, or `select: playwright-coverage` to follow application source too (see [Playwright across CI machines](#playwright-changed)) |

Every step gets its own empty `TMPDIR` outside the project, under `<system temp>/v<uid>`, a folder of mode `0700` that vtc refuses to use when it is a symbolic link, belongs to another user or is open to other users. Most steps get a new folder in every run, `…/t/<4 hex>`, removed when the step ends unless it failed and `--keep-tmp` is set. Only a command that runs nothing but `go test`, itself or through the vxtest engine, gets a folder whose path stays the same from run to run, `…/<4 hex of project and gate>/<slot>`, the same for every such step of the gate, so go test can replay a package whose tests read `$TMPDIR`: a step whose `run` is one plain `go test …` (words and single-quoted words, no other shell syntax, no `-exec` or `-toolexec`), the shards of a split `go test` step (with their quoted `-run` and `-skip` patterns, and those that pack several `go test` commands into one stream), its unsplit run, the unsplit command of `--serial`, and each `go test` of a CI shard (under the `ci` gate). Go keys its cache on the `TMPDIR` value but never on the files under it, so a step whose own command could write there first (any other step) keeps a new folder per run and never replays a result made with other inputs. The slot is `0` for a run alone; while another live run of the same project holds a slot, the next free number is taken. The slot is held by an exclusive lock that every process of the step inherits, so it stays held while any of them lives, even one that outlived a killed vtc; the kernel frees it when the last one exits. A slot is emptied before the step starts (read-only folders a step left, such as go's module cache, are made writable first; a slot that still cannot be emptied is skipped for the next one) and removed when the step ends, unless the step failed and `--keep-tmp` is set: then it stays until the next run of that step empties it. Free, empty slots other than `0` are removed when the run ends. A `TMPDIR` in the step's `env` wins. In CI mode (`vtc test --shard`) a shard that runs as one lane, the default, keeps the `TMPDIR` of the runner: it is its own machine, exactly as in the unsplit run, so nothing is created, set or removed; only `--workers` above 1, where lanes share the machine, uses the short slots. The path is short on purpose, `/tmp/v1000/4b97e2/0`: go's `t.TempDir` appends the test name, and a unix socket path holds about 100 bytes (104 on macOS). On Linux and macOS each command's shell also starts with `PWD` set to the step's directory as vtc names it, and so does every `go list` vtc runs, so a project reached through a symbolic link (macOS's `/var` is one, to `/private/var`) keeps one path in go's cache keys, the trusted skip and the binaries of `plan --build`. When a step ends, and after each command of a `run` list, vtc kills what is left of the step's process group: a server or a watcher started in the background stops with it, so a later command of the same list cannot use it. A process that leaves the group on purpose (`setsid`, a daemon that detaches) is not in the group and is not killed. Ctrl-C kills the process group of every running step. On Linux, when vtc itself is killed (`kill -9`), the kernel kills the process each step command runs as (`Pdeathsig`); a process that command started in turn is not reached that way. Unknown keys, duplicate ids, unknown needs and cycles are rejected at load with a message that names the file, the step and the fix; nothing runs. `#` is reserved for shard ids and refused in an id you write.

<a id="the-proof-model"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-the-proof-model-dark.svg">
  <img src="docs/assets/section-the-proof-model-light.svg" alt="The proof model" width="100%">
</picture>

`vtc compare` prints `SAME` for a step only when all of this holds:

- **The same tree.** Both runs saw the same head commit, the same tree hash (every tracked and untracked file that git does not ignore, `.vtc` excluded) and the same dirty flag. Otherwise the `run` row is a `DIFF`, unless you pass `--allow-different-tree`, which says so in the output.
- **The same command and outcome.** The step ran the same command list with the same status and exit code. A split step counts as passed when the unsplit step passed and every shard passed, or failed when at least one shard failed.
- **The same tests.** For a split step, the `go test -json` streams of both runs hold the same tests and subtests, each with the same result, each run the same number of times; a package has the same result on both sides.

A step that was cancelled, timed out or skipped because the run stopped proves nothing and is a `DIFF`.

What `SAME` does not prove:

- **Ignored files.** The tree hash does not see files git ignores. A step that reads one can differ between two runs of the "same" tree.
- **The network and the clock.** A test that depends on either can pass in one run and fail in the other; `compare` reports the difference and cannot say which run was right. `vtc shadow` reruns a disagreement once on both sides and marks one that does not come back as flaky.
- **Other trees.** `SAME` is evidence for the tree both runs saw. It says nothing about the next commit.

The full procedure is in [Proving a parallel gate](#proving-a-parallel-gate).

<a id="being-wired"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-being-wired-dark.svg">
  <img src="docs/assets/section-being-wired-light.svg" alt="Being wired" width="100%">
</picture>

Not available in `main` yet. The names of commands, options and variables below may change before they land.

| Feature | State | What it does |
|---|---|---|
| **Jest** | Commands merged, step option not wired | `split: {by: jest}` shards a Jest suite like a Go one: files come from `jest --listTests --json`, times from the `--json` report or jest-junit into the same store (p75 of the last five), a file with no time costs its size, and exactly the asked number of shards are packed by `internal/split/partition` with a per-file overhead. A shard runs its files through `--runTestsByPath`; a check proves every listed file ran exactly once and names a file added after planning; JUnit XML and Istanbul `coverage-final.json` merge, and a Markdown summary is written. The `internal/split/jest` package does all of it and `vtc jest` drives it; the step option is not wired. Cutting a slow file by test (`--testNamePattern` groups) is opt in, keeps names that JavaScript folds together in one group, runs a file whole (and says so in the plan notes) when a name pattern would pass 24 KiB, and adds one module load per extra process to the coverage counts of the modules it requires. |

<a id="split-steps"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-split-steps-dark.svg">
  <img src="docs/assets/section-split-steps-light.svg" alt="Split steps" width="100%">
</picture>

A long test step finishes when its slowest package finishes. `split` cuts it into shards that each take about `target`, or into exactly `shards` shards, run in parallel like any other step, and finish together.

```sh
vtc run --serial --label reference    # the unsplit reference; records the time of every package and test
vtc plan                              # the shards, their estimates and the balance
vtc verify                            # every package and test is in exactly one shard
vtc run                               # the shards run in parallel; times are recorded again
vtc compare                           # SAME: the same tests ran, with the same results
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

- **Shards.** A split step is planned when it becomes ready, after every step it needs has passed, in the directory (or the worktree) where its shards run: a package or a test generated by a need is planned like any other. Its packages are listed once, then, and that list is frozen: every shard names its packages, and the completeness check judges the shards against that list, so a package a test creates while the shards run is never picked up. Its `flags`, `command` and `GOFLAGS` are checked again then, in serial and parallel runs alike, so a `GOFLAGS` a need writes fails the step with the same reason in both modes. It becomes `test#01` … `test#NN` (zero padded, numbered from the slowest estimate). Each shard inherits `dir`, `env`, `needs`, `locks` and `isolate`; the step's `timeout` binds the shards together. A step that `needs: [test]` waits for every shard and for the completeness check. The same recorded times always give the same shards. `vtc plan` and `vtc verify` plan before anything runs, so for a split step with `needs` their shards are an estimate, and they say so.
- **Whole packages by default.** A package is never cut by test unless the step says `split: {tests: true}`: a package's tests then share one process, its `TestMain`, its process-wide state and its `-timeout`, exactly as in the serial run. A package over the target stays whole, and `vtc plan` names it with its time (`example.com/m/p over target, whole (est 20s)`), so you see what to split in the code.
- **Cutting by test.** With `tests: true`, a package over the target is cut by top-level test, and its tests run in separate processes: they must not depend on one another, on shared process state or on one package timeout. A non-zero `-timeout` is refused with `tests: true`, because no process bounds the package; `timeout-scope: process` in the split options says it bounds each process, which is what a lane that cuts by test and gives each cut process the same `-timeout` does, so the cut run may pass where an unsplit run of the same flags would time out. The plan identity records it as `timeout: process`. `vtc plan` and `vtc run` say so once, and the proof against the serial run (`vtc compare`) stays the judge. A package whose test names do not fit in one 64 KiB `-run` pattern stays whole, with a plan note.
- **A fixed shard count.** With `shards: N` the packages are packed into N shards so the slowest is as short as it can be: an exact search when the step is small enough, else longest first, and the same times always give the same shards. Every package in a shard costs its recorded time plus an overhead, the load, link and start of one more test binary: `overhead` when set, else the p75 of what passing shards recorded (each shard's wall minus its package times, over its packages, the latest 20 kept in the times file), else 300ms. With `tests: true`, the heaviest package is cut into test buckets, each paying the overhead, only when that shortens the slowest shard; cutting stops at the first package whose cut does not pay, so many small packages stay whole. A shard left empty then gets a bucket when that does not lengthen the slowest shard. A shard may hold several `go test` commands: they run one after another into the one stream, each runs even when an earlier one fails, and the shard exits with the last failure. When no package is left to cut, the step gets fewer shards than N and `vtc plan` says so. `vtc run --dry=json` reports each split's predicted slowest shard (`max_ms`), the ideal (`ideal_ms`, every estimate summed over the shard count) and their ratio (`max_ideal`).
- **Timeouts.** The step's `timeout:` is one budget for the whole group, spent only while at least one of its shards runs: time when none of its shards runs (all wait for a free job slot or a lock) is not counted. When it is spent every running and pending shard is `timed-out`, and so is the step. `-timeout` in `flags` bounds one package binary in both modes. With `tests: true` only `-timeout=0` (no limit in either mode) is accepted, and any other value is refused, because a cut package runs in several processes that no `-timeout` bounds together. Without `-timeout`, go test's default 10 minutes per binary still applies in both modes; that limit is outside the parity claim, and compare catches it as a test `DIFF`. Time limits are outside the parity claim: see [Proving a split step](#proving-a-parallel-gate).
- **Only when it pays.** Each shard is its own `go test`, which pays its startup and builds what it shares with other shards again, while one `go test` already runs up to `-p` packages side by side. So the step runs as one unsplit `go test` of its listed packages, as one shard still judged by the completeness check, when the plan has one shard, when every listed package has a recorded time and their total is under `min` (default twice the `target`), or, by `target` with no package cut by test, when it lists no more packages than `--concurrency` jobs. `vtc plan` says which. `shards: N` is a count you chose, so neither `min` nor the package count rule applies to it, but with no `min` and no `overhead` set, when every listed package has a recorded time and their total is under N seconds the step still runs unsplit, because N shards cannot pay back their startup; an explicit `min` turns the package count rule off; `min: 0s` always splits by `target`.
- **One machine.** On one machine, shards gain nothing over go's own parallelism and each `go test` compiles again what the others share, so `vtc run` runs a plan of several shards as one `go test` of its listed packages, with go's own `-p` (one package per CPU) once a `vtc run` of this module has run `go test` in the Go build cache `go env GOCACHE` names, so the peak memory of the build stays near that of a plain `go test`, and with `-p` set to the shards that would run at once (at most `--concurrency`) times `GOMAXPROCS` before that, so tests that wait leave their CPUs to others. The run leaves its module path in `vtc-built.txt` inside the cache; a cache with only the standard library or another module's entries, or `GOCACHE=off`, counts as cold. With `tests: true` and the vxtest engine it is one command too, and the engine cuts inside it ([The cut on one machine](#split-steps), below). With `go test` a plan that cuts a package by test keeps its shards when they all run at once, so the cut package's tests still run side by side; it runs as one `go test` only when its shards would run in waves. A `-p` in the flags wins, and `local: shards` in the split options keeps the shards. `vtc verify` still proves the split, and CI shards (`vtc plan --shards`) are unchanged.
- **The cut on one machine.** With `tests: true`, the vxtest engine runs one package that holds up the whole run in several processes of its one test binary, so nothing is built twice. Each process takes a `-p` place of its own, except those of a package that waits: when by the record all of them together keep at most one core busy, they share its one place. It chooses from the recorded times, before the first test starts: only when the run should get at least 15% shorter, in the fewest processes that reach that, and not again when the last cut gave less than half of what the records promised. It cuts only a package that passed in one process with the same sources, flags, and files and variables its tests read, so a test that fails only after another one still fails, and never one that writes over a path it reads; the first run after an edit of the package, or of something it imports, is whole. A package with a `TestMain` stays whole. When a process fails, the package runs once more, whole, and that run is the result; when it passes, vtc prints a `flaky` line for each test that had failed, the run record lists them, and the package is never cut again. vtc prints a `way` line with what was cut, why, and the time expected and taken, the run record keeps it as `way` of the step, and the completeness check asks for each test of the package once. Nothing is printed when nothing was cut.
- **Failure-first.** Which ready shard starts first follows what failed in the recent run records ([Failure-first order](#failure-first-order)); the set of shards never changes.
- **Package order.** An unsplit `go test` lists its packages longest recorded time first, a package never measured at the median, because go starts building and running packages in the order it is given them.
- **Reusing test binaries.** With `binaries: reuse` each shard runs `vtc go-test` instead of `go test`: it builds the shard's test binaries with `go test -c` into `.vxc/vtc/testbin` of the project (vtc writes `.vxc/.gitignore` with `*` when it creates `.vxc/`, and never touches your `.gitignore`), where go links a package again only when its build changed, then runs each binary through `test2json` in its package directory with the shard's test flags, `-p` binaries at a time, and writes the same `-json` events go test writes. An unchanged package skips its link, about 150 ms each on a small package. Without `-json -count=1`, with any flag it cannot pass to a test binary (`-cover` among them), or when a package fails to build or vet, it runs `go test` with the same words, so its output is go test's own. The unsplit reference run (`--serial`) stays `go test`. `binaries: link` (the default) keeps plain `go test`. **Limits of the kept binaries.** Each checkout keeps its own store, so deleting a checkout deletes its binaries. A store unused for 7 days is deleted, and when the stores of a project pass 10 GiB (`VTC_TESTBIN_MAX_SIZE`, for example `20G` or `512M`; units are powers of 1024) the least recently used are deleted until they fit; the store of the running command is never deleted and a failed deletion never fails a run. `vtc cache status` lists them and `vtc clean` deletes `.vxc/vtc`. The first run migrates what versions before this one kept under the user cache: the store of the same checkout is moved into `.vxc/vtc/testbin` and reused, every other old store not used in the last hour is deleted, and the `githashes`, `goenv`, `golist` and `jsgraph` folders of the old `shinsoku` cache directory move to `vtc`. This migration exists in this release only and is removed in the next. `vtc clean --all` also deletes the old stores; the `results` folder there belongs to the separate shinsoku runner and is never touched.
- **The vxtest engine.** On by default, from the first run, when a `vxtest` binary is found; `VTC_ENGINE=vxtest` or `engine: vxtest` in the step starts it even when no binary was found at plan time, and `VTC_ENGINE=go` or `VTC_VXTEST=off` keeps `go test`. The shards of a split `go test` step run through it unless the step says `engine: go`, `VTC_ENGINE=go` is set, or `VTC_VXTEST=off` is set at plan time: each shard runs `vtc go-test -engine=vxtest`, which starts `vxtest -all -no-config -remote= -build scheduled -cache <user cache>/vtc/vxtest <packages> -- <flags>` in the step's folder and environment and passes its `-json` events, its standard error and its exit code through unchanged. vxtest keeps the test binaries of unchanged packages, builds the rest itself (`-build scheduled`: every package compiles as soon as its imports exist, and a package it cannot build goes through `go test -c`) and starts each as soon as it is built, and answers a step without `-count=1` from its own result cache, printing `(cached)` as go test does. vtc finds the binary in `VTC_VXTEST` (a path, or `off` to never use one), else as `vxtest` on `PATH`; `VTC_VXTEST_BUILD=go` builds every test binary through `go test -c`, as a vxtest that refuses the scheduled build does; there is no download, and with no binary the shards run `go test` as before; with no binary, an unsplit warm `go test` step runs the same engine inside vtc's own process instead (no child process; not on Windows, not with `VTC_VXTEST=off`), because the pinned vxc recovers the panic of every goroutine it starts. It runs `go test` with the same words instead (the `binaries: reuse` route when the step sets it) with `-v`, `-count` other than 1, any flag outside `-count=1 -run -skip -short -shuffle -timeout -parallel -cpu -p -race -tags -vet`, with `GOFLAGS` set, on Windows, when the binary is gone, or when vxtest exits 2 before writing an event, dropping vxtest's standard error. Every package the shard names must end with a `pass`, `fail` or `skip` event: a vxtest that exits 0 with no events, omits a package or crashes mid-stream fails the shard with exit 1 and names the packages, and never falls back to `go test` (a pattern word such as `./...` turns the check off). A step with `binaries: build` keeps its prebuilt binaries and `go test` unless it sets `engine: vxtest`. The unsplit reference run (`--serial`) stays `go test`, so `vtc compare` proves the engine against it. A step whose shards run through vxtest records no replay of go test's cache, as with `binaries: reuse`. `engine: go` keeps `go test`; `engine: vxtest` asks for the engine even when no binary was found at plan time, and the shard falls back to `go test` when none is found there. A coverage shard (`--cover`, or any `-cover*` flag) stays on `go test`: through the engine it measured slower, 19.8 s against 17.1 s for the slowest of four shards (orchestrator-bench `go-cover`, n=5, tests and profile identical), because the engine builds a coverage binary of its own and falls back for a package without test files. The engine keeps its binaries under the user cache directory (`vtc/vxtest`): on an empty cache a shard takes 0.94 of `go test`'s time (slowest of four shards, median 14.07 s against 14.95 s, n=5 on the orchestrator-bench realistic corpus, same peak memory) and on a kept cache it is faster (9.2 s against 9.5 s, with a quarter of the memory); the engine's own native build (`-build native`) lost the cold run, 21.55 s against 19.63 s for `go test` (median of 5). With the directory kept between runs the warm numbers above hold (runs 2 to 4 of the bench, kept go build cache on both sides). The engine is pinned to the vxc commit in `VXTEST_REV` of `mise.toml` for the parity test.
- **No package.** When the patterns match no package (an empty module, a directory without Go files, every package excluded by build tags), the step runs its unsplit command as its only shard, so it fails with `no packages to test` exactly as the serial run does.
- **Nothing is left out.** For every package cut by test, a bucket runs that package with `-skip` of every listed test, so a test the listing did not see still runs; with `shards: N`, one bucket of each cut package runs with `-skip` of the tests of its other buckets instead, which runs its own tests and any unlisted one without one more command. When all shards have ended, vtc fails the step, as `<id>#check` with its own log, when a package of the frozen list ran in no shard, a package outside it ran, a whole package ran in two shards or a test ran in two; every test of a package the plan cut is checked. A shard command longer than 32 KiB is written to `steps/<shard id>.<n>.sh` in the run folder and run as `sh <file>`, so no command line grows past the kernel's limit for one argument.
- **Times.** After every run, the time of each unit is recorded in `.vtc/times/<step id>.json` (packages and top-level tests for `gotest`), merged over the earlier record; for a split step only when every shard passed and its completeness check passed. A package whose shard never passes is never measured: `vtc plan` names the packages it estimates without a time. A cached result (`(cached)`) never replaces a measured time. A times file that cannot be read is treated as no times, with a warning. With no recorded time for any listed unit, the units are spread evenly by count over `--concurrency` shards and `vtc plan` says `UNBALANCED` until one run has really run them: a package go test replays from its cache records no time, so when everything replays, one run with `-count=1` records the times. With `shards: <n>`, the file also keeps the layout of the plan it measured, and the next plan keeps that layout while the best packing beats it by no more than one invocation overhead or a tenth of the slowest shard: noise in the times does not change the `-run` arguments, so go's test cache keeps replaying an unchanged tree. Delete the file to start over.
- **Locks.** Shards of a step with `locks` hold the same lock and run one at a time; `vtc plan` warns about it. Give the shards their own cache instead when you can.
- **The reference.** `vtc run --serial` runs the step unsplit, as one command, so the serial run stays the reference.
- **A plan that cannot be made.** When `vtc run` cannot plan a split step (for example `go list` fails on a broken import), it says so in one line and runs the step unsplit as its only shard, so the failure shows up in the step log like on the serial run. `vtc plan` and `vtc verify` stay strict and stop there. A split option that breaks a rule is a configuration error everywhere.

**The gotest splitter.**

| Option | Meaning |
|---|---|
| `packages` | Package patterns, default `["./..."]` |
| `flags` | Flags of `go test`, for example `"-race -timeout 75m"`. Without `-count=1`, go test's own cache works as in `go test ./...`: a package whose inputs did not change replays its recorded result and output, `(cached)`, in the serial run and in each shard alike, and records no time; `vtc shadow` still earns it trust, because its full run adds `-count=1`. A wrapper `command` runs as written, so its full run cannot be made fresh: without `-count=1` in its `flags` it stays UNPROVEN in shadow, so add `-count=1` to such a step. Add `-count=1` to run every test every time. A test that reads `$TMPDIR` (through `t.TempDir` or `os.TempDir`) replays too, because the `TMPDIR` of the commands vtc builds keeps its path from run to run ([Configuration](#configuration)); it runs again when its package moves to another shard, when the step runs split in one run and unsplit in the other, and in a run that got another slot because a second run of the project was live. Files under `$TMPDIR` are not part of go's cache key: a test that reads inputs prepared there by something else needs `-count=1`. Only flags vtc knows to be safe when the package list is divided pass, written literally (`-name`, `-name=value`, `-name value`, one or two dashes; `test.` only before a flag `go help testflag` documents): `-count`, `-race`, `-msan`, `-asan`, `-short`, `-v`, `-x`, `-work`, `-a`, `-fullpath`, `-parallel`, `-shuffle`, `-cpu`, `-timeout`, `-tags`, `-vet`, `-mod`, `-modfile`, `-modcacherw`, `-overlay`, `-trimpath`, `-buildvcs`, `-cover`, `-covermode`, `-coverpkg`, `-ldflags`, `-gcflags=all=…`, `-asmflags=all=…`, `-benchmem`, `-benchtime` and the profile rates; the reason for each is in `internal/splitter/gotest/flags.go`. Anything else is refused before anything runs, naming the field: an unknown flag, a word that is not a flag (packages go in `packages`), and any shell character (`$`, backticks, quotes, backslashes, `;`, `\|`, `&`, `<`, `>`, parentheses, globs, a leading `~` or `#`), because the shell would change the field after vtc checked it. `-run`, `-skip`, `-json` and `-list` are refused: vtc sets them per shard. `-p` is refused in `vtc run`: shards already run packages side by side, so give tests that must not overlap a `locks:` entry, or leave the step unsplit. In CI mode (`plan --shards`, `test --shard`, `check`) `-p N` in `flags` is accepted, recorded in the plan identity and passed to each shard's `go test`: a shard is one `go test` on its own machine, so `-p` limits the packages that command runs at once, exactly as in the unsplit run; `test --shard --workers n` with a shard that runs several lanes refuses it, since lanes would overlap on the machine. `-bench`, `-fuzz`, `-failfast`, `-args`, `-c`, `-n`, `-exec`, `-toolexec` and the flags that write one file (`-coverprofile`, `-cpuprofile`, `-memprofile`, `-blockprofile`, `-mutexprofile`, `-trace`, `-outputdir`, `-o`) are refused with the reason. The same check holds for `GOFLAGS`, split by go's own quoting rules, both in the step's `env` and as `go env GOFLAGS` reports it in the project directory when the run starts, in serial and parallel runs alike. The build flags among them (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`) are also passed to `go list`, and the `_test.go` files are read through the `-overlay` file (from `flags` or `GOFLAGS`) when there is one, so planning sees the files the shards compile |
| `tests` | `true` lets a package over the target be cut by top-level test (see [Split steps](#split-steps)); default `false`, packages stay whole. On one machine the engine cuts inside its one process, and a test that fails now and then fails less often, because its package then runs once more; the `flaky` line names it |
| `subtests` | With `tests: true`, `false` keeps a test whole when its subtests are known; default on (see "Subtests" under CI mode below) |
| `nocut` | With `tests: true`, a list of tests that no plan cuts by subtest: each entry is a test name (`TestCompareAll`) or `<import path> <Test>`, with `path.Match` wildcards (`*` and `?` do not match `/`); for a test that asserts over all its subtests after they ran (see "Subtests" under CI mode below); an entry that is an import path (it holds a `/`) keeps that package whole in a CI plan, for tests that need each other in one process |
| `min` | A duration: the recorded total under which the step runs as one unsplit `go test` (see "Only when it pays"); default twice the `target`, and `0s` always splits. Ignored with `shards`; a `min` or an `overhead` also keeps a `shards` count as chosen |
| `overhead` | A positive duration: the cost of one more package in a shard with `shards: N` (see "A fixed shard count"); default learned from passing shards, `300ms` before any. Set it to pin the value |
| `modules` | Directories under the step's directory that one CI plan lists and runs together, each with its own `go list`; see "Several modules, and packages with their own words" below. `plan --shards` and `test --shard` only |
| `package-flags` | `<import path>=<go test words>` entries, added after `flags` for the matching packages, which run in a command of their own; `path/...` matches a subtree |
| `package-env` | `<import path>=NAME=value` entries, set for the matching packages, which run in a command of their own |
| `overlap` | `true`, or `vtc run --overlap`, lets packages whose recorded run kept at most half a core busy run beside the `-p` ones in the vxtest engine: while the recorded cores of all running packages stay within the cores and their peaks within half the free memory (a container's limits count), at most 4 packages per core and 16 beside the `-p` ones. A package with no record never starts that way, and a run with a cold build cache does not overlap. A package that fails beside extra packages runs again without them, and the second run is the result: when it passes, `vtc run` prints `flaky <test>`, the run record lists the test under `flaky`, and the same sources run without extra packages from then on. Off by default: a test that measures time, listens on a fixed port or shares a file can fail because of more neighbours, one that fails now and then gets a second chance, and one that leaves something behind can fail because it ran twice. Refused with a wrapper `command`, `engine: go` and `binaries` |
| `debug` | `true`, `vtc run --debug` or `VTC_DEBUG=1` links the test binaries of the vxtest engine with debug information, which vxtest builds them without by default, so a debugger or a profile can read their symbols. It reaches vxtest as `-debug`; a step the vxtest engine does not run refuses it. |
| `engine` | `go` always runs the shards with `go test`; `vxtest` always runs them through `vtc go-test -engine=vxtest` ("The vxtest engine" above). Without it, `vxtest` runs them when a `vxtest` binary is found (off Windows, in this process when none is) and neither `VTC_ENGINE=go` nor `VTC_VXTEST=off` is set, else `go test`. Refused with a wrapper `command` |
| `allow-cached` | No longer needed: cached results are always accepted unless `flags` holds `-count=1`. Still read, so older files parse, and ignored |
| `command` | The command template, in one of two shapes. `go test <flags> {flags} {packages}`: the words before `{flags}` are `go test` flags, checked like `flags` and merged in front of them for the listing and every shard, so go's last-wins rule holds (`go` by that name only, no word between `go` and `test`). `<program> <words> {packages} -- {flags}` is a wrapper such as `.bin/gotest-wrapper --all {packages} -- {flags}`; a launcher (`env`, `sh`, `bash`, `sudo`, `nice`, `xargs`, …) or a first word with `=` is refused: put environment in `env:` and call the wrapper directly. Listing always uses `go list` and the `_test.go` files (`go test -list` only as the fallback) |

A wrapper command always runs unsplit, as one shard, with a notice: vtc cannot see which packages and tests the wrapper selects, so it cannot prove a split of it. `--filter` and `--affected` still narrow it: the selected packages take the place of `{packages}` in that one run.
Proving that split against the unsplit run (`vtc verify --prove <step>`) is not implemented yet and is refused.
To split a wrapper's tests now, call `go test` in `command` and keep the wrapper's setup in a need.

Across machines (`vtc plan <task> --shards n`, `vtc test --shard i`, `vtc check`) one wrapper runs split: `<path>/vxtest -all {packages} -- {flags}` (also `--all`, and nothing else before `{packages}`). `-all` means vxtest selects nothing and runs exactly the packages the shard names, it prints `go test -json` events for every test, and a result-cache hit replays them, so `vtc check` counts the same units whether the shard ran the tests or replayed them. Each shard runs the wrapper with its packages, `--` and the same `-json`, flags and `-run` words as `go test`, and the plan records the wrapper in its identity, so a shard whose `vtc.yml` spells it differently refuses to run. vxtest without `-all`, with `-base`, `-granularity`, `-outside` or any other word, and every other wrapper, are refused with the fix, because they may select packages that `check` cannot prove ran once. `plan --build` builds nothing for it, since vxtest compiles its own test binaries.

**Several modules, and packages with their own words.** Across machines, `modules`, `package-flags` and `package-env` plan one step over Go modules that `go list ./...` of one directory does not reach (a nested module, or one with its own `go.work`):

```yaml
split:
  by: gotest
  shards: 8
  tests: true
  flags: "-race -count=1 -timeout 75m"
  command: ".bin/vxtest --all {packages} -- {flags}"
  modules: [".", bench]
  package-flags: ["example.com/vxc/bench/...=-timeout=30m"]
  package-env: ["example.com/vxc/test/spawntrace=VXTEST_SPAWNTRACE=off"]
```

`modules` lists directories under the step's directory (default: the step's directory alone). `plan` lists each one with `go list` in its own directory, freezes all the packages in one list and balances them together over the shards, and the plan records which module each package belongs to. A shard runs a package in its module's directory, and a relative wrapper path (`.bin/vxtest`) is resolved against the step's directory, so it works from any module. An import path listed by two modules is refused. `package-flags` entries are `<import path>=<go test words>` and `package-env` entries `<import path>=NAME=value`; an import path ending in `/...` matches its whole subtree, rules apply in the order written, and later words win as with `go test`. A package with a rule runs in a command of its own, so its words never reach another package; packages with the same rules share one command. The step's `flags` still apply to every package, and `package-flags` refuses `-run`, `-skip`, `-json`, `-list` and the flags that change the listing (`-tags`, `-mod`, `-modfile`, `-overlay`), and `package-env` refuses `GOFLAGS`. The `routing` of the plan identity holds the modules and the rules, so `test --shard` refuses a plan made with others. `run` is not compared with the command for such a step, and `vtc run` runs it as written, unsplit. `--affected`, `--select-from`, `--build` and `--flaky` are refused with modules.

`run` must be exactly the `command` with the flags and the packages filled in; vtc refuses the file otherwise and prints the `run` to write, so the unsplit and the split runs test the same packages with the same flags. Packages are packed whole by their recorded time; with `tests: true`, a package slower than `target` is cut by top-level test with an anchored `-run` pattern. Every command, unsplit or shard, is the `command` with `-json` in front of the flags, `> "$VTC_RESULTS"`: vtc keeps the stream next to the step log as `steps/<id>.json`, writes its text into `steps/<id>.log` after the step ends (so the log reads like plain `go test` output, compile errors included), and reads times and test results from it. `vtc plan`, `vtc run` and `vtc verify` run `go list` and build or run no test binary: with packages whole there is no test to list, and with `tests: true` the tests of a package over the target are read from its `_test.go` files (top-level `Test` and `Fuzz` functions, and the `Example` functions with an output comment, the ones `go test` runs) under the step's build flags. Only when those files cannot be parsed does vtc fall back to `go test -list`, which compiles the test binary and runs it, so its `init` functions and `TestMain` run during planning; the plan says so. When a listing fails, the error ends with the last lines of its stderr.

<a id="ci-sharding"></a>

**CI sharding.** `vtc run` splits a step on one machine. To spread it over the jobs of a CI matrix, one job plans, each job runs one shard, and a last job checks that together they ran the plan exactly once:

```sh
vtc plan test --shards 4                    # .vtc/plan.json: the frozen listing, the tree hash, the flags, the shards
vtc test --shard 2 --cover                  # on job 2: exactly shard 2; writes .vtc/shards/2/
vtc check .vtc/plan.json .vtc/shards/* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY" --cover cover.out
vtc times merge .vtc/times.json .vtc/shards/*  # one timing file for the next plan, kept in the CI cache
```

- **The plan.** `plan` lists the step's packages and the top-level tests of each once, with one `go list` and a parse of the `_test.go` files, and packs them into `n` shards that minimize the slowest one: longest-processing-time first, improved by moving and swapping units, then, for up to 64 units, the exact search of `internal/split/partition` bounded by a fixed count of units of search work (never the clock), which keeps the lightest packing it found when that count runs out; the plan keeps whichever of the packings with and without cuts predicts the lighter slowest shard, a packing with more cuts only when its slowest shard is at least 10% lighter. With `tests: true` a package heavier than an even share is cut by test only when that lowers the predicted slowest shard by at least 10%, since every shard that runs part of it pays its compile, link and start again. For the same reason the plan then moves every test of a cut package out of a shard into the other shards that already run that package whenever the slowest shard does not grow, so a cut package runs in as few shards as its tests need and a shard left with nothing runs no `go test` (`check` reports it as empty on purpose); a cut package that ends in one shard is planned whole. A unit's time comes from its last recorded runs in `--times` (default `.vtc/times.json`, else the times of local runs under `.vtc/times`), by the rules in [What happens when tests change](#what-happens-when-tests-change). Each package a shard runs also costs its compile, link and start: the plan adds a per-package overhead: the step's `overhead` option when set, else the one learned from the shard records (the shard's wall time minus the test time of its units, per package, 75th percentile of the last 5 shards), else the one `vtc run` learned on this machine, else 0.3 s, so the predicted slowest shard tracks the real one. With no time at all the units are spread by the size of their test files, and the plan says so. **A machine runs packages side by side.** Once a shard has recorded its machine (`machines` in `times.json`: cores, the packages go test ran at once, the summed package time and the CPU used), the predicted time of a shard is its per-package overhead plus the larger of its longest package and the summed time of its units divided by the places of the machine (`places` in the plan). Places are the packages run at once, twice the cores, or fewer when the recorded CPU would not fit the cores, so tests that wait count in full and tests that compute count by the cores they need. The overhead is learned by the same rule. With `tests: true` a package is then a candidate for a cut when it is longer than an even share of that machine time, and the longest candidates are tried together. The places come from the records and never from the machine that plans, so the plan stays the same everywhere; with no record, or with `-p`, `modules`, `routing` or a wrapper `command`, the units of a shard are summed as before. The plan keeps each unit's estimate (`estimates_ms`) and the units never timed (`unknown`). The same tree and timings always give the same plan on any machine and under any load, except for `run`, a random name of the planning run: a record an earlier plan left in a kept `.vtc/` never stands for a shard of this one, while a repeated job of the same plan file still fits. Jobs that each plan for themselves set `VTC_PLAN_RUN` to one value per workflow run, such as `${{ github.run_id }}`, so their plans stay the same, also when one job is run again; `plan` prints the method it used. A timing file that cannot be read, or that holds the timings of another step, is ignored with a warning, and the plan is made as with no timings. With `--affected`, a step the selection does not narrow plans every package and the `affected since` line gives the rule: no `select` and no `inputs` (always affected), or a selection not trusted yet, which `--force-selection` narrows anyway.
- **One shard.** `test --shard i` runs the whole packages of shard `i` in one `go test -json` and each cut package in its own, with an anchored `-run`, beside it; with the vxtest engine the cut packages go first and each command starts when the one before it is built and testing, so a machine never compiles and links for two commands at once; commands of one package never run at the same time (with `-p`, `modules`, `routing`, a wrapper `command` or `--workers` above 1, the commands of a lane run one after the other). Before it runs anything, it refuses another commit (compared by its full hash), a tree whose content hash differs from the plan's, other `flags`, another `GOFLAGS`, another go toolchain, another build environment (`CGO_ENABLED`, `GOEXPERIMENT` and the level of `GOARCH`, such as `GOAMD64`) or another build of vtc, because each can change which tests compile or how fast they run. It also refuses when a folder git ignores, which the tree hash leaves out, holds other tests than at plan time, because no shard would run them: generate such code in the plan job too. It names those files; generated code without tests is no reason to refuse. Not noticed are tests that appear in a shard for another reason: another `GOWORK`, a member of `go.work` or a replaced module inside an ignored folder, or ignored folders of more than 200,000 entries. The fix is the same for all: pin the same Go, `GOFLAGS`, `CGO_ENABLED` and vtc on every job. Its record directory holds `record.json`, the `go test -json` stream (`test.json`), the shard's timings (`times.json`), the log (`test.log`) and, with `--cover`, `cover.out`. `--junit <file>` writes the JUnit XML of this shard alone and `--summary <file>` its Markdown summary (the verdict, its wall time against the estimate, the failed and the slowest tests), so each job of a matrix shows its own result before `check` runs. Both reports come from the same outcome, are written atomically and are written for a refused or crashed shard too (FAIL); an accepted `--flaky-pass` shard shows its flaky tests as passes with a `flakyFailure`, and a planned test that did not run is an error row. The `--junit`, `--summary` and `--out` paths are left out of the tree hash the shard compares with the plan, so a report at the project root does not make a later shard refuse; the plan records the untracked files it saw (with digests) and the tree hash without them, so a stale report present at plan time never makes a shard refuse, while a new untracked file still does. Its exit status is the shard's verdict, and a report that cannot be written is reported on stderr and fails the exit (code 2, as every infrastructure error) only when the tests passed. The summary line counts the packages go test replayed from its cache (`shard 3 of 4: PASS in 1.4s, 3 packages (2 cached); record ...`); without `-count=1` an unchanged package replays, and a package whose tests start subprocesses may rerun under the vxtest engine when a file its subprocesses can reach changed.
- **Subtests.** With `tests: true`, a top-level test that would not fit an even share is cut below the test. A shard records the first-level subtest times of every test that took 5s or more (and of every test the plan cut), keyed `<package> <Test>/<sub>`; the next plan freezes those that a recent run saw and packs them by their learned times, so the plan lists units `<package> Test/sub` and one remainder `<package> Test/`. A shard with only subtests runs `-run '^Test$/^(a|b)$'` (names escaped, spaces already underscores in the `-json` names); the shard with the remainder runs `-run '^(Test)$'` with `-skip '^Test$/^(subtests of the other shards)$'`, so a subtest the history did not know runs there, once. The parent test runs, with its setup, in every shard that holds a piece; its setup time is the remainder's learned time and is spread over the pieces when packing. A test with no recorded subtests stays whole, and a subtest whose name holds a `/` stays in the remainder. `check` counts every subtest once, fails on a subtest that ran in two shards, in the wrong shard, or on a shard none of whose planned subtests of a test ran, and reports a planned subtest that no longer exists as `gone` without failing. When none of the subtests a shard was given ran although their test passed, the shard runs that test once whole: if it passes and shows none of the names, they were renamed or removed, the record lists them in `gone` and `check` accepts it as long as the shard with the remainder passed; if it shows one, the shard's `-run` missed it and `check` fails. A subtest that calls `t.Parallel()` is timed by its active time: the intervals between its `run` or `cont` and its `pause` or result in the `-json` events, leaving out the time it waited for its parent; when subtests of one test ran in parallel, their active times are scaled down to the span from the first subtest start to the last end, so a piece is costed by the wall it takes and not by the sum of its overlapping subtests, and the setup of that test is the time from its start to its first subtest. The record keeps `elapsed_ms` and `active_ms` of every planned subtest. A shard that holds subtest pieces runs as one lane. A test whose only first-level subtest is a parent of the real forks (a `fixtures` subtest whose children hold the checks) is cut below it: the units descend through the single-child path to the first fork, and below it until a piece is at most 30s of learned time, so a unit is a path such as `Test/fixtures/upstream/QF1001`, whether the names are nested `t.Run` calls or one name with `/` in it. Parallel leaves are costed by the wall of the group: the leaf times scaled to the span from the first leaf start to the last end, so overlapping tests do not count their contention twice. A shard runs one `go test` per parent of its units (`-run '^Test$/^fixtures$/^upstream$/^(a|b)$'`); the shard with the remainder runs one per ancestor of a unit, each with a `-skip` of only that level's children (`-skip '^Test$/^fixtures$/^(upstream)$'`), so a node the history did not know runs there, once, and the test and its parents run again in each of those commands. `subtests: false` keeps whole tests. **Parallel top-level tests of one package.** Top-level tests that call `t.Parallel()` run together, so each one's wall counts the time it waited on the others. A shard that ran two or more of them in a package times each as its wall times the group span divided by the sum of the walls, where the span runs from the first resumption to the last end among them, so the shares add up to the time the group took; a serial test, and parallel tests that did not overlap, keep their wall. The plan can then cut a package whose parallel tests together take as long as the package into units on different shards, instead of reading their overlapping walls as a sum far above the package time. **Overhead of a single-process engine.** A step whose command runs every package of the shard in one process (a wrapper `command` such as `vxtest -all {packages}`, or `engine: vxtest`) has no per-package compile and link cost to charge: its plan has `overhead_ms` 0 and `single_process: true`, and a per-shard `startup_ms`, the nearest-rank p75 of the startup samples in `times.json` (`startup`, one per shard: the lane wall minus the time from its first to its last event in the `go test -json` stream, which is the time before the first and after the last event). Each shard's estimate is its units plus that startup once, and `ideal_ms` includes it. A step that runs `go test` per package keeps the per-package overhead and its samples as before; a pinned `overhead` still wins. A `times.json` without `startup` samples reads as no startup, so the first single-process plan after an upgrade has none until a run records one. **A parent that asserts over all its subtests.** A test that checks, after its `t.Run` calls, something over every subtest (a count, "nothing was compared") fails in each shard that runs only some of them, although every subtest passed. A shard that ends with such a parent failed and no failing subtest or leaf under it (a parent that fails together with a failing subtest is a real failure and is left alone) reruns that test whole, `go test -run '^Test$'` with the shard's other flags and environment, and takes the whole run's verdict: when it passes, the shard passes, the record and the shard's `times.json` carry the test as passed, and `times.json` marks the unit `<package> <Test>` `nocut`, which `times merge` keeps, so every later plan keeps that test whole; when it fails too, the failure stands and nothing is marked. The shard prints a line on stderr naming the test and writes the rerun's stream and log next to its record as `nocut-<n>.json` and `nocut-<n>.log`; the rerun is not part of `test.json`, so each leaf is still counted once by `check`. The JUnit and summary reports of `test --shard` and of `check` show a released parent as passed; the record lists it under `released`, so a parent that failed once and passed whole stays visible. A parent is released only when it is the only failure of the `go test` process that ran it: that process exited 1 and its own stream shows the parent's `fail` as the only failure (no failing subtest, no other failing test, no panic, no build failure, no other package failing). Every other non-zero exit of the shard (another process of the same package exiting 1 with no failing test, a timeout, a kill, an exit other than 1) keeps the whole shard failed and nothing is released. The whole rerun must also pass at package level, so a `TestMain` that exits non-zero keeps the shard failed, and a `--flaky` recheck reads the released stream. Cost: each shard that holds a piece of such a test reruns the whole test after its own run, and every run pays it again until the `times.json` with `nocut` is merged and kept; `nocut` in `split` avoids it. Limits: a parent that fails after a deeper fork (a `fixtures` subtest asserting over its leaves) has a failing nested event and is not detected; a parent that fails only sometimes is released when the rerun passes and then stays whole; `times` pruning keeps a `nocut` unit. List a test in `nocut` to keep it whole from the first plan instead of after one failed shard. **Tests that need each other.** A test may read what an earlier test of its package left behind, so a part of a cut package can fail although the package passes. When the part of a package cut by test fails (exit 1, a panic included), the shard runs that package once whole and that run is the result: when it passes and ran every test the shard planned, its events for those tests stand in `test.json`, the record lists the package under `released`, a line on stderr names it, and `times.json` marks it `nocut`, so no later plan cuts it; when it fails too, the failure stands. A package whose recorded whole runs all failed is not cut. Limits: a part that fails only sometimes counts as passed when the whole run passes; a test that passes apart and fails only after another test of its package is not seen; a package with a test cut by subtest follows the rule for parents above; a selection of tests never reruns whole.
- **The check.** `check` reads the plan and every record. It fails, with exit 1 and a line naming the shard, when a planned package or test ran in no shard or in two, something ran that was not planned, a shard has no record, a record comes from another plan, or a record ran on another commit, tree, toolchain or build environment or with other flags. Tests are checked in whole packages too: a package that reports `no test files`, or runs fewer tests than the plan lists, fails the check. A package whose `TestMain` exits 0 without calling `m.Run` reports no test at all; it is counted as skipped, in every shard that holds its tests, as in the unsplit run. A cut package whose `TestMain` skipped in some shards and ran tests in others fails the check, because no unsplit run can do both. When everything ran but only the coverage profiles cannot be merged, the verdict says so. A shard killed before it wrote `record.json`, a truncated `record.json`, and a `test.json` that does not match the digest its record carries fail the same way. A retried job that uploads the same record again is counted once; two different records for one shard fail. It then writes the merged JUnit XML, a Markdown summary (the verdict, the estimated and real time of each shard, the failed and the slowest tests) and the merged coverage profile. A package cut by test runs its `init` once per shard, so with `-covermode=count` or `atomic` (which `-race` implies) those counts add up across shards; with `set`, or with packages left whole, the merged profile equals the unsplit run's.
- **Flaky tests.** `test --flaky n` reruns each failed top-level test alone up to `n` times and labels it `flaky`, `passes-alone` or `failing`; the record keeps the labels and the shard still fails. `--flaky-pass` counts the shard as passed when every failure was labelled `flaky` or `passes-alone` and every test of each failed package reported a result, and `check` applies the same rule. A binary that died (a panic, even in the last test, a `fatal error`, an `os.Exit` or `log.Fatal` inside a test, a kill, an out-of-memory or a `-timeout`) fails its shard, because its `TestMain` and the tests after it never ran. A package that failed without a failing test (a `TestMain` that exits 1) fails too, and a rerun counts as a pass only when its package passed. A failed package with a `TestMain` is accepted only when the whole package, rerun once as its shard ran it, passes, so a `TestMain` failure is never credited to an unrelated flaky test. That is a risk you take on: a real bug that fails only sometimes, or only next to other tests, then passes the check.
- **Build once.** `plan --shards n --build`, or `binaries: build` in the split options of the step so a plain `plan --shards n` does it (off by default; `reuse` and `link` keep their meaning for local shards), builds and vets the test binaries of every planned package once, one `go test -c` per group of distinct binary names, into `.vtc/build/` with a manifest that names the plan's ID, the flags, the build's `go env` values (`GOFLAGS`, `GOEXPERIMENT`, `CGO_*`, `CC`, target, toolchain) and the digest of each binary. Upload `.vtc/build/` with the plan; `test --shard i` then runs each package's binary in the package's folder with the flags and environment go test gives it, and turns its output into go test -json events through the toolchain's own `test2json` tool (`go tool -n test2json`), instead of compiling it again on every job. A shard ignores, and says so, a build made for another plan or other flags, and runs `go test` for a build made in another checkout path. A package whose binary is missing or changed, a group whose build or vet failed, `--cover`, any step without `-count=1`, a test flag in `GOFLAGS`, a shard whose `go env` values differ from the build's and a toolchain other than go1.27 (`--build` then builds nothing) run through `go test` itself, so a failure prints exactly as go test prints it. A binary whose execute bit the artifact upload dropped gets it back. A shard with a matching build starts one `go env` (the check above) and no go build, where go test would compile every package again into the empty build cache of every job. The build directory also keeps the toolchain's `test2json` program, with its digest in the manifest, so a shard on an empty build cache does not compile `cmd/test2json` and the standard library behind it; a shard whose kept copy is missing or changed asks `go tool -n test2json`. The build directory holds one stripped binary per package with tests; its upload and download are CI time the plan does not show. The build runs once, on the plan's machine, before any shard starts, so on a cold machine it adds the compile of every planned package to the critical path where the shards would compile their own share side by side: it cuts the summed CPU of the run, and the wall time only when the shards would compile more than the plan machine does alone (many packages sharing few dependencies, or a restored dependency cache on the plan machine). Measure it on your runners before turning it on.
- **Keep the files under `.vtc/`.** The tree hash covers every file git does not ignore, except `.vtc/`. A plan, a record or a timing file put anywhere else in the checkout changes the hash, and every shard refuses to run.
- **Skip an unchanged shard.** `vtc inputs <step> --plan .vtc/plan.json --shard <i> --hash` digests only what shard `i` reads, so a CI cache or a task runner can skip a shard whose packages did not change ([Under a task runner](#usage)).
- **Cache the compiled dependencies.** The dependencies of the tests and the standard library change only with `go.mod`, `go.sum`, the go version and the build flags, yet every shard compiles them again. `vtc deps warm` lists the test closure of the packages with `go list -deps -test`, keeps what is outside the main module, the workspace modules and the modules replaced by a directory, and compiles it through `go test -c` of a throwaway package (created under the module root and removed) that imports those packages, so the compile and vet entries it leaves are exactly the ones `go test` with the same flags looks up. Give it the flags of the shards (`--race`, `--cover`, `--tags`, or the step's `flags` as `--flags`): a flag that changes the build and is missing makes every dependency compile again. `-gcflags` without a package pattern applies to the packages under test only, so it does not change the dependencies. The composite action `versatile-sh/vtc/action/deps-cache` keys the cache by the runner OS, arch and image, the go version and build environment (`GOOS`, `GOARCH` and its level, `CGO_ENABLED`, `GOEXPERIMENT`, `GOFLAGS`, `CC`), the flags, the package patterns and the content of `go.mod`, `go.sum`, `vendor/modules.txt` and the workspace files, never the commit, and caches `GOCACHE` and, unless `modules: "false"`, `GOMODCACHE`, which must be at the same path in every job; where `setup-go` keeps its own cache, give `modules: "false"` in every job of that key, since two restores of the read-only module tree collide. With `save: "true"` it restores, warms on a miss and saves at once, before any test runs; on a hit it saves nothing. The plan job and the shards leave `save` false and only restore, before they build vtc, so its build finds the standard library compiled too. Give the warm job `setup-go` with `cache: false`, or its own cache fills `GOCACHE` first and is saved with the dependencies, and build vtc there with another `GOCACHE`. A cache saved on a pull request is seen only by that pull request, so warm on the default branch too. The workflow to copy, [`examples/workflows/go-matrix.yml`](examples/workflows/go-matrix.yml), has the deps job and the restore in every shard by default, and the repository variable `VTC_DEPS_CACHE=off` removes both. With `save`, the action only looks the key up (`lookup-only`) and restores nothing, so a deps job whose key hits costs the checkout, `setup-go` and the lookup; `build` is a bash script that builds vtc and runs only on a miss, so a hit never compiles vtc either. No shard waits for the deps job: a shard restores the key itself, and a miss only means it compiles what `go test` would compile, while the deps job (`continue-on-error`) fills the cache for the next run. Count the deps job in the wall of a run only when a shard `needs` it; with the workflow above the wall is the plan, the restore and the slowest shard, and a miss costs the dependencies once per shard, as it does without the cache. The `restore-keys` fall back to the newest entry of the same operating system, architecture, image and go version, whatever its `go.sum`, flags and patterns, so a dependency bump rebuilds only what changed (go addresses every entry by its inputs, so a near entry can only miss); `salt` keeps a cache of another purpose, or a measurement of the miss path, out of the key. **The key cannot change a verdict.** It only decides whether a cache is reused. The entries of `GOCACHE` are addressed by a hash of everything that built them (the sources, the compiler, the flags, the cgo environment), so an entry the key should have told apart is a miss and compiles again, and `deps warm` stores compiled packages and vet results, never the result of a test. The key does not cover two things: the extracted module trees of `GOMODCACHE` are not checked against `go.sum` again when they are restored, so a cache is trusted as far as its writer is, and GitHub lets a pull request write only its own scope, never the default branch's; and two restores into one path collide, so give `modules` the same value in every job of one key.
- **Replay the results of every shard.** The vxtest engine, which runs the shards by default, keeps the result of each package that passed and replays it while the sources, the files, the variables and the flags of that run are the same. A CI machine starts without them, so give them one file that lives between runs as the timing file does: `vtc test --shard i --results .vtc/results.bin` replays what the file holds and writes the new results of a passed shard beside its record, and `vtc check ... --results .vtc/results.bin` joins them into the file for the next run. Every shard restores the results of all shards, so a package that the next plan gives to another machine replays there too. The joined file keeps the results of the four newest runs of a package, drops those of a package no run used for 30 days and holds at most 512 MiB of entries; a run that replayed everything leaves it as it is. **It can cost a run, never give a pass it did not earn.** Only a shard that passed without `--flaky-pass`, on the plan and the tree being checked, gives results; a failed, killed or doubled shard gives none, and the record carries the digest of its file. The index and each entry carry a SHA-256, and a file cut short or changed is left out, so its tests run. That finds damage, not tampering: whoever can write the cache is trusted like a committer ([docs/threat-model.md](docs/threat-model.md)). `check` writes no results in a `pull_request_target` or `workflow_run` run, which can hold the code of a foreign pull request and saves into the scope of the default branch. A step with `-count=1`, `--cover`, `engine: go` or a wrapper command replays nothing. The file names the version of the engine that stored the results, and another engine uses none of them. Sharing results is off unless you ask for it: [`examples/workflows/go-matrix.yml`](examples/workflows/go-matrix.yml) holds every step and uses them when the repository variable `VTC_SHARED_RESULTS` is `on`.
- **Cache go's own test results.** The `results` input of `deps-cache` (`all`, for a job that runs every package) brings back the Go build cache an earlier run saved with `versatile-sh/vtc/action/deps-cache/save` (key: the `results-key` output). It holds the compiled packages and the results that `go test` keeps, which a step with `engine: go` and without `-count=1` replays. The vxtest engine, the default, keeps its results in another folder and replays nothing from this cache; it only finds the packages compiled.
- **Timings need real runs.** A package `go test` replays from its cache records no time, so give the step `-count=1` once when the timings matter, for example in the run that seeds the cache; a step that replays records no time for the packages it replayed.

<a id="selection-contract"></a>

**The selection contract (`vtc.selection/1`).** Any tool that knows which tests a change reaches can hand that answer to vtc, and vtc plans, runs and checks the shards of exactly that set with the same exactly-once proof a full plan has. The selector decides *what*; vtc decides *how*: balanced shards, `test --shard`, `check`, timings. `vtc plan <task> --shards n --select-from <file|->` reads the document (`-` reads standard input); the units are ids in the namespace of the step's splitter, which for `gotest` are Go import paths and top-level test names.

```json
{
  "schema": "vtc.selection/1",
  "task": "test",
  "splitter": "gotest",
  "head": "<full commit hash the selection was computed on>",
  "base": "<full commit hash it was compared with>",
  "all": false,
  "units": [
    {"id": "example.com/m/a"},
    {"id": "example.com/m/b", "tests": ["TestSave", "TestLoad"]}
  ],
  "selector": {"name": "<tool>", "version": "<version>"},
  "proof": {"ref": "<path or URL>", "digest": "sha256:<hex>"}
}
```

- **Fields.** `schema`, `task`, `splitter`, `head`, `base`, `all` and `units` are required; `selector` and `proof` are optional and opaque. A field not listed here is refused, so a typo never narrows silently.
- **`all`.** `true` plans the full listing and `units` must be empty; the plan still records the selection, so its summary says who decided that everything runs. `false` plans only `units`.
- **`units[].tests`.** Narrows a package to those top-level tests: the package is planned test by test, each shard runs them with an anchored `-run`, and `check` expects exactly them. A unit without `tests` runs whole. An empty `tests` list is refused.
- **What vtc still does.** `plan` lists the task with `go list` and the `_test.go` scan as always, then plans only the selected units. Every unit and test of the selection must be in that listing.
- **Refusals (exit 2, code `VTC-E031`, nothing written).** An unknown `schema` major version (this vtc reads `vtc.selection/1`), an unknown or missing field, a repeated unit or test, `units` together with `all: true`, a `task` or `splitter` other than the task's, a `head` other than the commit the plan is made on (a plan outside a git commit refuses every selection), a unit that is not in the listing, a test the package does not declare, and `--select-from` together with `--affected`.
- **Unselected units.** The plan records `selection.unselected` as a count and a digest of the sorted names (packages left out, and `package Test` for the tests left out of a narrowed package). They never count as passed.
- **Identity.** The digest of the selection file joins the plan identity: `check` refuses a record made under a plan of another selection, as it refuses any record of another plan, and a plan without `--select-from` carries no trace of one.
- **An empty selection.** `all: false` with no units writes a plan with `selection.empty: true` and empty shards. `test --shard i` starts no `go test`, writes an empty record and exits 0, and `check` exits 0 with the verdict `NOTHING SELECTED` (`"verdict": "nothing-selected"` in `check --json`), never `PASS`.
- **The summary.** `plan`, `check` (text and `--summary`) and `test --summary` print `narrowed: 34 of 185 units by <selector> <version>, base <short hash>, proof <ref>`, from the selector and proof the document carried.
- **What vtc does not verify.** `selector` and `proof` are copied into the plan and never interpreted: vtc does not check that the proof exists, that its digest matches, or that the selector is right to leave a unit out. It proves that the shards ran exactly the selection, not that the selection was enough.

<a id="what-happens-when-tests-change"></a>

**No package to test.** A task whose patterns match no package fails as `go test` does there (`no packages to test`, exit 1): `plan`, every `test --shard`, `check` and `run` exit 1 and name the patterns, so a task whose tests moved away does not stay green. When only some of the patterns match nothing, `plan` warns and the rest runs, as with `go test`. A plan that `--affected` narrowed to nothing is another case: its shards run nothing, `check` passes with `NOTHING AFFECTED`, and the plan records the reason in `narrowed`.

**What happens when tests change.** Every plan lists the tree again and is computed from the merged timing file, so a change between two CI runs is picked up by the next plan, and balance follows the new times:

- **A test is added** (to an existing file, in a new file, or in a new package). The next plan lists it, and `check` asks for it whether its package is cut or whole. With `tests: true` a new test of a cut package is its own unit, estimated at the median of its package's timed tests, else at the median of all timed tests; a new package is estimated at the median of the timed packages, else of every timed unit. A new test inside a package kept whole adds that estimate to the package (with `tests: true`) or is part of the package's next real time. It runs in exactly one shard, which `check` proves, its time is recorded, and the following plan uses that real time. A test added after `plan` and before a shard runs changes the tree hash, so the shard refuses to run: it is never skipped in silence.
- **A test is removed** (a test, a file, a package). It is not listed, so no plan holds it and `check` does not ask for it. Its timing stays in the file only while one of the last 5 plans listed it: each plan has a generation (one that `--affected` or `--select-from` narrowed does not count as a new one, so it drops no times of what it left out), every shard marks the units of its plan as seen in it, and `times merge` drops a unit no plan listed in the last `--keep-plans` plans (default 5), so the timing file does not grow forever.
- **A test gets slower or faster.** A unit's estimate is the 75th percentile of its last 4 runs since its last confirmed jump. A run more than 3 times above or below that level, and at least 50 ms away from it, is a jump. A jump up raises the next plan's estimate at once, and a second run on the same side replaces the old history. The estimate never falls below the 75th percentile of the last 5 runs, so a drop is planned once it holds in 4 of the last 5 runs: falling early would under-predict whenever the slow level comes back. A lone spike that the next run does not repeat is dropped, and a unit that jumped twice in its last 5 runs alternates between levels, so it is planned at that 75th percentile alone. A drift under 3× reaches the estimate within 2 runs when it grows and 4 when it shrinks.
- **A test is renamed or moved** to another package. The old name is removed and the new one added, as above, so it is estimated from its new package's tests.
- **Balance.** Each plan is packed again from the merged timings. In a simulation of 80 packages on 4 shards over 5 runs, where 8 packages change 5× and 20 drift 2×, the predicted slowest shard stays within 10% of the ideal on every plan after the first, and the real one is within 10% one run after the 5× change and two runs after the drift.

A GitHub Actions matrix: one plan job, four shard jobs, one check job, and the timing file cached between runs. Every job builds vtc from the same commit and sets up the Go of `go.mod`, so the shards match the plan; the cache key names the step, so two sharded steps never restore each other's timings.

```yaml
env:
  VTC_REF: 0123456789abcdef0123456789abcdef01234567  # replace with a release tag or commit of vtc; every job builds it
  TASK: test
jobs:
  plan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod, cache: false}
      - uses: versatile-sh/vtc/action/deps-cache@0123456789abcdef0123456789abcdef01234567
        with: {cover: "true"}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$VTC_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/vtc" ./cmd/vtc
      - uses: actions/cache/restore@v4
        with:
          path: |
            .vtc/times.json
            !.vtc/times.json.lock
          key: "vtc-times-${{ env.TASK }}-${{ github.run_id }}"
          restore-keys: "vtc-times-${{ env.TASK }}-"
      - run: vtc plan "$TASK" --shards 4
      - uses: actions/upload-artifact@v4
        with: {name: plan, path: .vtc/plan.json, include-hidden-files: true, overwrite: true}
  deps:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod, cache: false}
      - uses: versatile-sh/vtc/action/deps-cache@0123456789abcdef0123456789abcdef01234567
        with:
          cover: "true"
          save: "true"
          vtc: ${{ runner.temp }}/bin/vtc
          build: |
            git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$VTC_REF"
            cd "$RUNNER_TEMP/vtc" && GOCACHE="$RUNNER_TEMP/tool-cache" go build -o "$RUNNER_TEMP/bin/vtc" ./cmd/vtc
  shard:
    needs: [plan, deps]
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix: {shard: [0, 1, 2, 3]}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod, cache: false}
      - uses: versatile-sh/vtc/action/deps-cache@0123456789abcdef0123456789abcdef01234567  # the same vtc commit as VTC_REF
        with: {cover: "true"}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$VTC_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/vtc" ./cmd/vtc
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .vtc}
      - run: vtc test --shard ${{ matrix.shard }} --cover --flaky 2 --junit "$RUNNER_TEMP/shard.xml" --summary "$GITHUB_STEP_SUMMARY"
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v4
        with: {name: "shard-${{ matrix.shard }}", path: ".vtc/shards/${{ matrix.shard }}", include-hidden-files: true, overwrite: true}
  check:
    needs: shard
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: {go-version-file: go.mod}
      - run: |
          git clone -q https://github.com/versatile-sh/vtc.git "$RUNNER_TEMP/vtc" && git -C "$RUNNER_TEMP/vtc" checkout -q "$VTC_REF"
          cd "$RUNNER_TEMP/vtc" && go build -o "$(go env GOPATH)/bin/vtc" ./cmd/vtc
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .vtc}
      - uses: actions/download-artifact@v4
        with: {pattern: shard-*, path: .vtc/shards}
      - run: vtc check .vtc/plan.json .vtc/shards/shard-* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY" --cover cover.out
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v4
        with:
          name: check-reports
          path: |
            junit.xml
            cover.out
      - if: ${{ !cancelled() }}
        uses: actions/cache/restore@v4
        with:
          path: |
            .vtc/times.json
            !.vtc/times.json.lock
          key: "vtc-times-${{ env.TASK }}-${{ github.run_id }}"
          restore-keys: "vtc-times-${{ env.TASK }}-"
      - if: ${{ !cancelled() }}
        run: vtc times merge .vtc/times.json .vtc/shards/shard-* --task "$TASK"
      - if: ${{ !cancelled() }}
        uses: actions/cache/save@v4
        with:
          path: |
            .vtc/times.json
            !.vtc/times.json.lock
          key: "vtc-times-${{ env.TASK }}-${{ github.run_id }}"
```

The check job runs even when a shard failed, so a missing record fails the check instead of skipping it, and it checks before it merges the timings, so a merge problem never hides the verdict. The timings are merged and saved even when the check fails, because a failed run still measured its tests. `times merge` skips, with a warning that names the file, an input it cannot read (a missing first cache, a shard killed before it wrote its timings) and the timings of another step, and writes nothing when no input is left. The vtc repository is public, so the clone needs no credentials. Building it needs the Go version its own `go.mod` names, which can differ from your project's: with the default `GOTOOLCHAIN=auto` go fetches it, and where `GOTOOLCHAIN=local` is set (newer `setup-go` releases do this) install that Go too. A GitLab pipeline with `parallel`, where `CI_NODE_INDEX` counts from 1, set up the same way (an image with the Go of `go.mod`). The check job keeps the exit status of `check`, still merges the timings, and only then exits:

```yaml
stages: [plan, test, check]
variables:
  VTC_REF: 0123456789abcdef0123456789abcdef01234567  # replace with a release tag or commit of vtc
  TASK: test
default:
  image: golang:1.27
  before_script:
    - git clone -q https://github.com/versatile-sh/vtc.git /tmp/vtc && git -C /tmp/vtc checkout -q "$VTC_REF"
    - (cd /tmp/vtc && go build -o "$CI_PROJECT_DIR/.vtc/bin/vtc" ./cmd/vtc)
    - export PATH="$CI_PROJECT_DIR/.vtc/bin:$PATH"
plan:
  stage: plan
  cache: {key: "vtc-times-$TASK", paths: [.vtc/times.json], policy: pull}
  script: [vtc plan "$TASK" --shards 4]
  artifacts: {paths: [.vtc/plan.json]}
shard:
  stage: test
  parallel: 4
  script:
    - vtc test --shard $((CI_NODE_INDEX - 1)) --cover --out .vtc/shards/$CI_NODE_INDEX
  artifacts: {when: always, paths: [.vtc/shards/]}
check:
  stage: check
  when: always
  cache: {key: "vtc-times-$TASK", paths: [.vtc/times.json], policy: pull-push, when: always}
  script:
    - status=0; vtc check .vtc/plan.json .vtc/shards/* --junit junit.xml --cover cover.out || status=$?
    - vtc times merge .vtc/times.json .vtc/shards/* --task "$TASK"
    - exit $status
  artifacts: {when: always, reports: {junit: junit.xml}}
```

**The playwright splitter.** `split: {by: playwright, shards: 4}` shards a Playwright suite by test, with the same completeness check as the `gotest` splitter. vtc lists the suite with `npx playwright test --list --reporter=json` (it starts no browser), packs the tests into shards by recorded time, and runs each shard with `--test-list <file>`, which Playwright has from 1.56. On an older Playwright each shard selects its tests by an anchored, escaped `--grep` instead. `run` must be `npx playwright test` followed by the `args` option, exactly.

```yaml
- id: e2e
  run: npx playwright test --project chromium
  split: {by: playwright, shards: 4, args: ["--project", "chromium"]}
```

| Option | Meaning |
|---|---|
| `args` | The arguments of `npx playwright test`: the config (`-c`), `--project`, `--grep`, `--workers`, file filters. They reach the listing and every shard. `--shard`, `--test-list`, `--reporter`, `--list`, `--repeat-each`, `--last-failed`, `--only-changed` and `-x`/`--max-failures` are refused: a shard cannot honour them |
| `level` | `auto` (default) keeps a file whole and cuts a file only when it is heavier than an even share of the shards and Playwright itself would run its tests apart; `file` never cuts; `test` cuts every file. A cut never separates a serial group. By default Playwright runs the tests of a file in order in one worker, so they may build on each other, and a cut would make them fail; `fullyParallel: true` in the config or the project, or `test.describe.configure({ mode: 'parallel' })` in the file or a group, says they do not, and lets `auto` cut there. `level: test` cuts without that |
| `shared` | Projects whose tests run in every busy shard and are checked once per shard, such as a `setup` project that other projects depend on. Projects that others depend on (`dependencies`, `teardown`) are found and need no name here |
| `server` | `self-contained` promises that the web server of the suite depends on nothing but the files of this checkout. Set it only when that is true: a server that asks a database or another service must not have it. `vtc playwright test --cache` replays no spec that may ask a server without it |
| `overhead-file`, `overhead-worker`, `default` | Durations: what a file costs each shard that runs it (default `500ms`), what a shard costs to start (default `5s`), and the time given to a test that has no timed sibling in its file (default `5s`) |

- **Test ids.** `project › file:line › title path`, the same in the listing, the plan and the reports. A line break in a title is written `\n`. A title that holds `›` or a line break, or whose ends are blank, cannot be named in a test list: a plan that runs every test hands the split to Playwright's own `--shard i/n` and names the test, and a plan narrowed by a selection names a test whose only fault is a blank end by an anchored `--grep`, and a change that reaches any other runs every test.
- **Serial groups.** The JSON list does not say which describe blocks are serial. vtc reads each spec file at the line and column the list gives for the describe and treats `test.describe.serial(...)`, `test.describe.configure({ mode: 'serial' })` inside a describe, and the same call at the top of a file (the whole file) as groups kept on one shard. A file vtc cannot read or scan is kept whole, with a note.
- **Times.** Each test's time is its final attempt's, from the JSON reporter, recorded in `.vtc/times/<step id>.json` after a passing run. A test with no time takes the median of the timed tests in its file, or `default`. With no time recorded at all, the plan hands the split to Playwright's own `--shard i/n` and says so.
- **Partition.** Pieces (files, or serial groups and tests of a cut file) go to `internal/split/partition`: complete Karmarkar-Karp with a work cap up to 6 shards, longest-processing-time beyond. Each piece weighs its tests plus `overhead-file`; the estimate of a shard adds `overhead-worker`. The plan always has exactly the shards asked for, and a shard with no test runs nothing. `vtc playwright plan` reads `workers` and `fullyParallel` from the listing's config: with more than one worker and `level: auto` it cuts every file whose tests Playwright runs apart into its tests and serial groups and places each piece, largest first, on the shard whose lanes then finish soonest, simulating how Playwright hands a shard's files (each test that runs apart) to its free workers in file order; the pieces of one file on one shard run as one job, which costs `overhead-file` once (50 ms while the 500 ms default is in force, since a running worker loads another file in about 10 ms); the plan keeps each shard's lanes (`lanes_ns`) and estimates it by its slowest lane (method `lanes`).
- **Complete.** After the shards, the step fails unless every listed test ran exactly once and nothing unlisted ran. A test retried and passed is one test, flaky, not two. With `repeatEach` a test must have one result per repetition. A test that was selected and never executed counts as missing. A listing that cannot load a spec stops the plan.
- **A server per shard.** Each shard is a Playwright of its own and starts its own `webServer`, so a test that stops or breaks the server fails the tests after it in its own shard only, as under Playwright's own `--shard`.
- **Compared with the serial run.** `vtc run --serial` runs the step whole, and `vtc compare` holds a split run against it test by test, by id and outcome: SAME only when both ran the same tests with the same results. A serial run that lost a test is a `DIFF`.

**Playwright across CI machines.** `vtc playwright` is the CI flow of a split `playwright` step, in three jobs:

```sh
vtc playwright plan e2e --shards 4              # one job: lists, packs, writes .vtc/playwright-plan.json
vtc playwright test --shard 2                   # one job per shard, from 0: refuses a changed tree, runs, writes its record
vtc playwright check .vtc/playwright-plan.json .vtc/playwright/*   # one job: exactly-once proof, JUnit, Markdown summary
vtc playwright times merge .vtc/playwright/* --out .vtc/playwright-times.json   # cache this file for the next plan
```

`test` refuses to run when the tree lists other tests than the plan (a test added or moved since) or the Playwright version differs, because `--test-list` rows would then select nothing. Every shard lists the suite itself, without a browser, and compares it with the plan, because a variable or a system that only the shard has can make tests the plan never saw; give such a variable to the plan job too. **`test.only`.** Without `CI`, `vtc run` does what `npx playwright test` does: only the marked tests run, unsplit, and a line says where the marks are and how many tests they leave out. `plan`, `test` and, with `CI` set, `vtc run` (with `--serial` too) refuse marks that leave a test out and name them by file and line, since a split that leaves tests out is not complete; to run such tests alone on purpose, name them in the step's `args` and `run` (`npx playwright test tests/cart.spec.ts:12`). `--cache` is off while the suite holds a mark. **Output folder.** With two or more shards each writes its traces, videos and downloads to `shard-<n>` in the suite's output folder (`test-results/shard-1`), because Playwright clears the folder it is given when it starts; `vtc run` clears the whole folder once, before the shards. **Reports of the config.** A shard would leave the HTML, JUnit or JSON report the config names with its own tests only, so with two or more shards none writes there and one of an earlier run is removed. After a split `vtc run` writes them whole: every shard also leaves Playwright's blob report, and `npx playwright merge-reports` runs the reporters of the config on all of them (Playwright 1.37 or later, with a config that names more than reporters of the terminal, and no `isolate`). A setup project is listed once for every shard that ran it, as after Playwright's own shards. A reporter of your own then runs once in every shard and once on the whole; what a test attached stays beside the run in `.vtc/runs` when the config writes JUnit or JSON, which name the file there, and the log of the merge is `steps/<step>#reports.log`. When a shard leaves no blob, or the merge fails, a line says why and no report is left; the result of the run does not change. For CI shards run each with `vtc playwright test --blob`, which leaves `blob.zip` in the record that is uploaded anyway, and let the check job write the reports with `vtc playwright check --reports`; that job then needs the checkout and the installed Playwright. Without them `--junit <file>` and `--summary <file>` still write the whole suite. `vtc run --serial` and a plan of one shard write these reports as plain Playwright does (from Playwright 1.63; before, vtc replaces the reporters of the config). Both `plan` and `test` start the project's `node_modules/.bin/playwright` directly, found from the step directory upward, and fall back to `npx playwright` without one, which saves the Node process of `npx` on every call. It writes `report.json` and `junit.xml` (Playwright's JSON and JUnit reporters, written to files), `log.txt`, `record.json` and `times.json` in the shard's record directory. `check` exits 1 when a test is missing or doubled, a shard has no record or another plan's, a test failed, or a shard exited non-zero; a flaky test passes and is listed. `--junit <file>` and `--summary <file>` write the merged JUnit and the Markdown summary, for example to `$GITHUB_STEP_SUMMARY`.

<a id="playwright-changed"></a>**Only what a change reaches.** `vtc playwright plan <task> --since <rev>`, and `select: playwright` on a split `playwright` step under `vtc run --affected`, keep only the tests whose spec files import a file changed since the merge base, through vtc's own import graph (`jsgraph`, built in Go and cached per task under `.vtc/jsgraph/`; Playwright only runs the tests); a plan with no test leaves every shard empty, and an empty shard starts nothing. They run every test whenever they cannot be sure: no base revision, the config or a global setup or teardown changed, a changed file is not a script or lies outside every project's test directory (the application under test included), a reached test belongs to a project that others depend on, or the step has `shared` projects. They run every test too when anything but a spec uses a changed file, directly or through other modules (a server script, the config, which also counts when it only names the file), and a spec that can read files or start programs by other means than imports (`node:fs`, `child_process`, a package vtc does not know, a file given to a page by path) runs with every changed helper. git does not show an edit inside `node_modules`, so a plan by changes does not see it either; a changed lockfile or manifest runs every test. They also run every test when the graph cannot be built or is unsure: a lockfile, manifest or tsconfig changed, or a reached file has a computed or unresolved import. A shard of such a plan refuses a tree changed since the plan: plan again.

**Changed by default.** `vtc playwright plan` on a step with `select: playwright` or `select: playwright-coverage` plans only what the change since the default branch reaches; `--all` plans every test, and `--since <rev>` picks another base (the two exclude each other). Everything is planned, with `scope    all: <why>` printed, when the step has no `select`, there is no base revision, or the run is a push to the default branch or a scheduled run in CI (the variables listed under Jest); the fallbacks above still apply inside the selection and print their reason on the `changed` line. The selection is vtc's own import graph and coverage map, not `playwright test --only-changed`: the runner's flag does not widen on a lockfile, manifest, config or global setup change, on a changed file outside the test directories or on an unresolved import, which this selector does, so its answer is never narrower than what vtc can prove.

**Application source (`select: playwright-coverage`).** A change to the application under test reaches no spec through imports, so the plain selector runs every test for it. `select: playwright-coverage` on a split `playwright` step learns the mapping instead of guessing it. On every full run of the step (`vtc run`, the full side of `vtc shadow`, an untrusted `run --affected`) each shard starts Playwright with a small Node preload (`NODE_OPTIONS` is appended to, never replaced) that starts Chromium JS coverage on every page a test opens and, when its context closes, writes the scripts the page loaded and the source files their source maps name (a script without a source map names the modules of its `//#region` markers that ran, by V8 function coverage, and a path relative to the bundler's directory is placed on the files of the tree that end with it), under the spec file of the running test. A run that passes whole replaces `.vtc/playwright-coverage/<task>.json`: for each spec whose tests all passed and whose pages all closed cleanly, the sources it exercised, with the commit, the files already changed then, and a digest of the Playwright and Node versions, the OS and architecture, the step's arguments and its `env`. A selected run collects too and refreshes the map: the specs it ran in full are re-recorded at the new commit (a spec with a failing test loses its record), and a spec it did not run keeps its record only if no file it exercised, nor the spec itself, changed since that record's commit; otherwise it has no record and always runs until the next run that includes it. A spec that ran only in part (a skipped test selected alone) is never re-recorded. A run that stops, fails, runs a test more than its plan lists, or sees the tree change while it runs records nothing.

A later change is judged against that run, not against `--base`: the files changed since its commit (plus the ones already changed then) must be known, the commit must be an ancestor of `HEAD`, and the digest must match, or the map is not used and the selection is the plain one. With a usable map, a changed application file selects the specs that exercised it, plus every spec the map has no clean record of (it left no record, failed, retried, opened a worker or a service worker, used a page outside a test, or is new). It runs every test when a changed application file is older than the map (changed since `--base` but not since the map's commit, so the map cannot vouch for it), when a changed file is gone (deleted or renamed), when no recorded spec exercised it (the reason then lists why the file was not left out; a new file, a stylesheet, an image, the server, a lockfile, the config), or when the config or a global setup changed since the map; a source inside `node_modules` is never recorded, so a change to a linked workspace package runs every test. Three kinds of unrecorded file are left out instead, each logged with its reason in the selection (`left out, no end-to-end run depends on it`). A document (`.md`, `.mdx`, `.txt` and the like, a README-like file, or a type declaration: `*.flow`, `*.d.ts`) outside the test directories that no script the web server runs, no spec, no module the specs loaded and no command names; the scripts the web server runs are the commands it starts and the `package.json` scripts they call, followed through `run`, `--prefix` or `-C`, lifecycle hooks, `cd` and `sh -c`, and a call that cannot be followed (several scripts at once, a workspace filter, a subshell, a missing script) counts every script of the packages involved. A unit test of another runner (`*.test.*`, `*.spec.*` or a file under `__tests__`) outside the Playwright test directories, which no spec and no module that is not itself a test imports, directly or through other modules, while no module the application ran computes an import by name. A file of a nested package that the web server's application cannot use: the package holds no source the specs loaded, is not the web server's working directory or an ancestor or descendant of one, is no workspace dependency (by `package.json`) of the root, of the web server's package or of a package that held a loaded source, and neither the web server command, those manifests nor a script the web server runs names its folder or its name, nor does any module the specs or the application loaded; a file of a directory that is gone is judged by its path the same way; a lockfile, a root or workspace `package.json`, a `*.config.*` or a `tsconfig` is never left out (a `package.json`, `pnpm-workspace.yaml`, `tsconfig*` or `*.config.*` of such a package is, when the root `pnpm-workspace.yaml` or `workspaces` does not hold the package and cannot be misread), and a web server the listing does not report runs every test. A recorded source that a changed path cannot be placed against exactly is matched by whole-segment suffix, which can only add specs. Files that specs import are still followed by the import graph, and a script inside the test directories is also matched against the sources the specs loaded in the browser. A run teaches nothing when a source map a script names cannot be fetched, when a page outlives the spec that opened it, when a script comes from a `blob:` or `data:` URL, a page that shows a frame on an origin the application is served from (the projects' `use.baseURL`, the `webServer` url or port, and every origin a main frame navigated to) leaves no record for its spec, and so does a frame on a local host (`localhost`, `*.localhost`, `*.test`, `*.local`, `*.internal`, a name with no dot, a loopback, private or link-local address) that the config does not name, and any frame of another origin when the config names no origin; only a frame on a public host outside that set, a third-party embed, runs no workspace code and does not matter. Collecting needs Chromium; any other browser leaves no record and so no narrowing.

Shards of one checkout would start their servers at once, so a Playwright config whose `webServer` pins a port (read from the config text, comments ignored) makes `vtc playwright test` run its shards one at a time, under a lock file in `.vtc/`, and print the config file and line; give each shard its own port to run them together. `reuseExistingServer` does not help: shards that start together all find the port free, and one that reuses another's server loses it when that shard ends. Under `vtc run` the shards share one environment, so any `webServer` makes them run one at a time. A shard that still fails because another holds the port waits up to two minutes, one log line per wait. On Windows there is no lock: only that two-minute wait applies.

The selector earns trust apart from `select: playwright`: the ledger line of a step carries the selector, a step whose last lines were made by another selector starts at no streak, and `trust: {agreements: N}` applies as to every selector. `run --affected` narrows only at that streak; `vtc playwright plan <task> --since <rev>` uses the map only at that streak too, and says why it did not (`coverage not used: selection not trusted yet`). `vtc playwright test` and `check` neither collect nor change a result, and the merged JUnit and the completeness check read the same shards as before.

`test --cache` replays a spec file instead of running it when nothing its result depends on changed since it last passed whole. It replays only what it can check, and says in one line why it replays nothing.

- **A server.** What a web server asks is in no key, so nothing is replayed when the config has a `webServer` or a `baseURL`, and a spec that uses a page, a request or a connection always runs. `server: self-contained` in the split lifts this for a server that depends on the files of the checkout alone. Even then nothing is replayed while a server vtc did not start answers on the port, or when the tests use one on another machine.
- **The key.** The spec and every file it imports; every other file of the checkout but the other spec files, with its executable bit, in dot folders too (the application, helpers, fixtures, snapshots, a stored login, `.env`); the content of every `node_modules` in the checkout; the Playwright version, the browser builds `playwright-core` pins and whether they are installed, the Node version, the architecture, the arguments and every environment variable by a digest of its value. Variables that change with each run (`GITHUB_*`, `CI_*`, `HOSTNAME`, the temp folders: `resultcache.VolatileEnv`) count only when the suite names them. An edit of a helper therefore runs every file, an edit of a spec only that spec and those that import it.
- **Specs that always run.** One that starts a program, takes a package vtc does not know, names another server or a file outside the checkout (the temp folder, the home folder, an absolute path), or has an import vtc cannot resolve.
- **What is stored.** Only passes of a run that passed as a whole: after a failed test, an error outside the tests, such as a fixture or a global teardown that fails, or an exit code other than 0, nothing is stored. Only a file whose every planned test passed on the first attempt is stored, under the user cache directory.
- **Off altogether** outside a git checkout, when a project depends on another, the config sets `maxFailures`, the plan uses Playwright's own shards or shared projects, or a file is cut across shards. Playwright's output folders, `.git`, `.vtc` and the folders tools cache in (`node_modules/.cache`, `.vite`) are not read. A channel browser (system Chrome or Edge) and the bytes of a browser build are not keyed.

Replayed files are merged into `report.json`, so `check` proves completeness as before; JUnit lists only the files that ran.

```yaml
jobs:
  plan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/cache@v4
        with: {path: .vtc/playwright-times.json, key: "pw-times-${{ github.run_id }}", restore-keys: "pw-times-"}
      - run: npm ci
      - run: vtc playwright plan e2e --shards 4
      - uses: actions/upload-artifact@v4
        with: {name: plan, path: .vtc/playwright-plan.json, include-hidden-files: true, overwrite: true}
  shard:
    needs: plan
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix: {shard: [0, 1, 2, 3]}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .vtc}
      - run: npm ci && npx playwright install --with-deps
      - run: vtc playwright test --shard ${{ matrix.shard }}
      - if: always()
        uses: actions/upload-artifact@v4
        with: {name: "playwright-shard-${{ matrix.shard }}", path: ".vtc/playwright/${{ matrix.shard }}", include-hidden-files: true, overwrite: true}
  check:
    needs: shard
    if: always()
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/download-artifact@v4
        with: {name: plan, path: .vtc}
      - uses: actions/download-artifact@v4
        with: {pattern: "playwright-shard-*", path: .vtc/playwright}
      - run: vtc playwright check .vtc/playwright-plan.json .vtc/playwright/playwright-shard-* --junit junit.xml --summary "$GITHUB_STEP_SUMMARY"
      - run: vtc playwright times merge .vtc/playwright/playwright-shard-* --out .vtc/playwright-times.json
```

<a id="spec-files"></a>

**Any runner that writes JUnit.** `split: {by: spec}` shards a suite from configuration alone. The runner needs two things: it can run a chosen part of the suite, and it writes JUnit XML. The part is a spec file, or a name the runner selects by, such as a class, a package or a test binary.

```yaml
- id: api-tests
  run: pytest tests
  split:
    by: spec
    shards: 4
    files: ["tests/**/test_*.py", "!tests/manual/**"]
    command: pytest {specs} --junitxml={results}/junit.xml
- id: unit-tests
  run: gradle test
  split:
    by: spec
    unit: name
    shards: 1
    list: find src/test/java -name '*Test*.java' | sed 's|^src/test/java/||; s|\.java$||; s|/|.|g'
    each: --tests {}
    command: rm -rf build/test-results/test; gradle test --rerun {specs}; s=$?; cp build/test-results/test/*.xml {results}; exit $s
```

| Option | What it does |
|---|---|
| `unit` | `file` (default): each spec is a file. `name`: each spec is a name from `list`, taken as printed |
| `files` | Globs of the spec files, relative to `dir`: `*`, `?`, `**`, `[ab]`, `{a,b}`, `@(a\|b)`. A leading `!` excludes, and the last glob that matches a file wins. `node_modules`, `.git` and `.vtc` are skipped unless a glob names them |
| `list` | Instead of `files`, a command that prints one spec per line; with `unit: file`, each line must be a file |
| `command` | The command of one shard. `{specs}` is replaced by the specs, quoted for the shell whatever they hold, and `{results}` by an empty folder for the JUnit files, which must end in `.xml` and are read recursively. Write both outside quotes |
| `each` | How one spec is written, with `{}` where it goes; default `{}`. `--tests {}` puts the flag before every spec |
| `join` | `space` (default): separate words for each spec. `comma`, or any other text such as `" \| "`: one word with every spec and that text between them |
| `process` | `shard` (default): `command` runs once with every spec of the shard. `spec`: once for each spec, with a `{results}` folder of its own, so vtc sees each one start and end ([progress file](#spec-progress)), keeps those that ended when the shard is [cancelled](#spec-cancel), and a spec weighs what its process took. It costs the start of the runner once per spec, and what a command leaves running in the background ends with its spec |
| `overhead` | What one shard costs to start. Without it, vtc learns it from recorded runs |
| `default` | The time of a spec with no recorded time and no size |
| `max-failed`, `max-flaky` | How many failed and how many flaky tests `vtc spec check` lets pass, over all shards ([Limits](#spec-limits)) |
| `max-failures` | A shard starts no other spec once this many of its specs failed ([Stopping early](#spec-stop)). Needs `process: spec` |

These ran in CI on small projects. [docs/spec-runners.md](docs/spec-runners.md) holds the whole step of each, with its `list` and `command`:

| Stack | `unit` | `each` | `join` | JUnit from |
|---|---|---|---|---|
| pytest | `file` | | | `--junitxml` |
| RSpec | `file` | | | the gem `rspec_junit_formatter` |
| WebdriverIO | `file` | `--spec {}` | | `@wdio/junit-reporter` |
| Gradle | `name` | `--tests {}` | | built in |
| Maven | `name` | | `comma` | Surefire, built in |
| .NET | `name` | `FullyQualifiedName~{}.` | `"\|"` | the package `JunitXml.TestLogger` |
| cargo nextest | `name` | `binary_id(={})` | `" \| "` | a `junit` path in its profile |

`vtc run`, `verify`, `compare` and `--serial` work as for the other splitters, and `--serial` runs every listed spec in one command.

**The limits.**

- A spec is never cut, so the slowest one sets the shortest time a run can take.
- Specs are packed by recorded time, and the first plan has none: it balances files by size, gives every name the same weight (`default`, or one second), and says so.
- A test that needs another spec to have run before it breaks under any split. `vtc compare` between a serial and a split run shows it.
- Shards on one machine share its ports, its databases and the checkout. Gradle, Maven, `dotnet` and cargo build into the checkout, so run one shard per CI machine: `shards: 1` here, and the number in `vtc spec plan --shards`.
- vtc knows only what `files` or `list` names. When the runner can list its own specs, use that in `list`.

**What the proof needs.** Every JUnit case must point at one listed spec; vtc never guesses.

- With `unit: file`, by a `file` attribute or property of the case or its nearest suite, by a class or suite name that is a path, or by a dotted class name that starts with the module path of a spec (pytest). A class that names a deeper file counts for that file, listed or not.
- With `unit: name`, by a class or suite name that is the name of a spec or starts with it, ending at a `.`, `/`, `::`, `#` or `$`: `shop.CartTest$Inner` counts for `shop.CartTest`, and `shop.CartTestExtra` does not. The longest listed name wins, and a plan refuses two names that read the same.

The shard fails, and names the case or the spec, when a case points at no spec or at two, when a spec ran that the shard was not given, or when one it was given left no case. So keep `each` from matching more than its own name, and leave a spec that holds no test out of `files` or `list`. It also fails when a spec ran more than once, that is when two JUnit files, or two suites with the name of the spec, hold the same test. A test name that repeats within one run gets ` #2`. A case that is `<skipped>`, or whose `status` is `notrun` or `disabled`, counts as skipped, never as passed.

A suite that runs once per browser, project or target framework needs a step for each, whose `command` names one. Each step then has its own plan, times and check:

```yaml
- id: ui-chrome
  run: npx wdio run chrome.conf.js
  split: {by: spec, shards: 4, files: ["test/**/*.js"], each: "--spec {}", command: "JUNIT_DIR={results} npx wdio run chrome.conf.js {specs}"}
- id: ui-firefox
  run: npx wdio run firefox.conf.js
  split: {by: spec, shards: 4, files: ["test/**/*.js"], each: "--spec {}", command: "JUNIT_DIR={results} npx wdio run firefox.conf.js {specs}"}
```

<a id="cypress"></a>

**Cypress.** `split: {by: cypress}` is the same splitter with the parts filled in. `run` must be `npx cypress run` followed by the `args` option, exactly.

```yaml
- id: e2e
  run: npx cypress run --browser chrome
  split: {by: cypress, shards: 4, args: ["--browser", "chrome"]}
```

Each shard is one Cypress process, started through Cypress's Module API, so vtc records every attempt of a test, the tests that passed on a retry (reported as flaky), the browser, the error of each failure, and the screenshots and videos in folders of the shard's own. `files` defaults to `cypress/e2e/**/*.cy.{js,jsx,ts,tsx}`; set it when your `specPattern` is another one or for `--component`. After the run each shard compares `files` with the `specPattern` and `excludeSpecPattern` Cypress resolved, and fails when Cypress would have run a spec no shard was given. It reads both patterns as Cypress does: `*.skip.cy.js` names files at the top of the project only, and a folder in `excludeSpecPattern`, such as `**/wip`, leaves out every spec below it, except for a `specPattern` that starts in that folder. A pattern it cannot read the same way, such as one with `..` or `!(…)`, fails the shard with a `fix:` that names the unread part. A component run leaves out what the `specPattern` of `e2e` selects without telling, so when the two patterns overlap, name the end-to-end specs in the `excludeSpecPattern` of `component` too. `args` refuses the flags a shard sets itself or cannot honour (`--spec`, `--parallel`, `--record`, `--project`, `--auto-cancel-after-failures` and others), each with a `fix:`.

`vtc spec test` starts Cypress with a configuration file of its own, which has the name of yours, loads yours, changes no setting and adds handlers of `before:run`, `before:spec` and `after:spec` next to yours: they write the [progress file](#spec-progress) and [stop early](#spec-stop). `configFile` names your file, as without vtc, in `setupNodeEvents`, in your handlers and in a test that reads `Cypress.config('configFile')`. If Cypress does not start with the file of vtc, vtc says so in the log and starts it again with yours alone: that shard does not stop early, and keeps no spec when it is [cancelled](#spec-cancel).

**Across CI machines.** Both splitters share one command family:

```sh
vtc spec plan e2e --shards 4                                              # one job: writes .vtc/spec-plan.json
vtc spec test --shard 0                                                   # one job per shard, from 0: writes .vtc/spec/0
vtc spec test --shard 0,1 --workers 2                                     # Cypress: two shards at once in one job
vtc spec test --shard 0 --earlier .vtc/earlier                            # that job again: only what did not pass before
vtc spec check .vtc/spec-plan.json .vtc/spec --junit junit.xml --summary summary.md   # one job: the proof
vtc spec times merge .vtc/spec --out .vtc/spec-times.json                 # cache this file for the next plan
```

The specs that failed, or passed only on a retry, in their last recorded run go first in their shard, so a suite that is still broken says so early. The merged times carry the fact, and only the order inside a shard changes: which shard runs a spec, and so the balance, stays the same. `failure-first: false` in `vtc.yml`, or `--failure-first=false` on `vtc spec plan`, keeps path order.

A shard refuses a plan of another vtc build, of other options or of a tree with other specs. `check` passes only when every shard left one record of this plan, every planned spec ran exactly once, and nothing failed. A record folder holds `record.json`, `results.json` (`vtc.spec.results/1`: each spec with its tests, attempts, times and, for Cypress, media paths relative to the folder, the specs that were not run, and which ones [passed in an earlier attempt](#spec-rerun)), `junit.xml`, `times.json`, `log.txt` and, for Cypress, `results-files/`. `check` and `times merge` take the folder that holds the record folders, as here, or each of them. In CI, give them the folder that the records were downloaded into and not a pattern such as `.vtc/spec/shard-*`: when only one shard left a record, `actions/download-artifact` puts it into that folder itself, and the pattern finds nothing. Matrix workflows to copy: [`spec-matrix.yml`](examples/workflows/spec-matrix.yml) and [`cypress-matrix.yml`](examples/workflows/cypress-matrix.yml).

<a id="spec-workers"></a>

**Several shards on one machine.** Cypress runs one spec at a time, and keeps about 2 of the 4 processors of a GitHub machine busy. With `--workers`, vtc runs several shards of a plan there at once, each in a Cypress of its own. It is off by default, works on Linux and needs `by: cypress`. For another runner, use its own workers.

```sh
vtc spec plan e2e --shards 2
vtc spec test --workers 2                                                 # every shard of the plan, two at once
vtc spec test --shard 0,1 --workers 2                                     # or only the shards named, two at once
```

The public example suite of Cypress, 20 specs with 122 tests, takes 42 s and 52 s this way on two GitHub machines with 4 processors, and 61 s and 72 s in one shard. With 2 processors it takes 87 s and 98 s in place of 92 s and 103 s. [`spec-bench.yml`](.github/workflows/spec-bench.yml) measures this. Three at once took as long as two.

Do not use it when:

- **The tests share something that they change:** a server that keeps state, an account, a database, a file at a fixed path. Two shards at once are like two people who use it at the same time. A test that fails only with `--workers` is often one of these.
- **The machine has 2 processors.** The gain is small, and every test takes much longer.
- **Tests are close to their time limit.** The shards share the processors, so every test takes longer: 21 to 26 % in the suite above on 4 processors, 70 to 77 % on 2.
- **The configuration of Cypress sets a `port`,** which two of them cannot share. vtc refuses a `--port` in `args`, but does not see the one in the configuration.

It costs memory: about 0.5 to 0.6 GB for each further Cypress.

Each shard has its own record folder with its log, its screenshots, videos and downloads, its own port, its own X display and its own folder for the files that Cypress builds. If you set `DISPLAY` yourself, for example with `xvfb-run`, they share that display. A shard that fails, dies or is cancelled leaves the others theirs. What a shard prints comes in one piece when it ends, while `log.txt` and `progress.ndjson` in its folder go on.

A test takes longer beside another shard, so the times of such a shard carry `at_once`, how many ran at once. The next plan reads every time as if it came from a run like the last one, so the shards stay balanced when you change the number of workers.

In a matrix, `--workers 2` runs the same number of shards in half the jobs. In [`cypress-matrix.yml`](examples/workflows/cypress-matrix.yml), set `--shards 4` in the plan job and change these lines of the shard job:

```yaml
shard:
  strategy:
    matrix:
      shard: ["0,1", "2,3"]
  steps:
    - run: exec "$RUNNER_TEMP/bin/vtc" spec test --shard "$SHARD" --workers 2 --earlier .vtc/earlier
    - if: always()
      uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
      with:
        path: .vtc/spec
```

<a id="spec-limits"></a>

**Limits.** With `max-failed: 2` in the split options, `vtc spec check` passes with up to 2 failed tests over all shards and fails above that; `max-flaky: 5` does the same for tests that passed only on a retry. Either way it names the number and the limit. Without `max-failed` any failed test fails the check, and without `max-flaky` no flaky test does. A limit allows failed tests and nothing else: a spec that failed outside a test, a shard that exited with an error and names no failed test, and a run that is not proven whole always fail. A test that a failed hook kept from running is counted as skipped, not as failed. One shard cannot know the total, so `vtc spec test` still exits 1 on any failed test: make the check the required job, or put `continue-on-error: true` on the step that runs the shard. `vtc run` knows no limit.

<a id="spec-stop"></a>

**Stopping early.** With `max-failures: 2` in the split options, a shard starts no other spec once 2 of its specs failed. `--max-failures 2` on `vtc spec test` does the same and wins over the option, and `--max-failures 0` runs every spec.

- The specs that run finish. A spec that passed on a retry did not fail.
- `results.json` lists the others in `not_run`, with the reason and the recorded time that the shard did not spend on them. `check` fails whatever `max-failed` allows, and says that they were not run, not that they are missing.
- Each shard counts its own specs, also in `vtc run`. With the specs that failed last time first, a suite that is still broken stops after its first specs.
- `by: spec` needs `process: spec`: vtc cannot stop a command that got every spec of the shard at once.
- Cypress ends before the next spec starts, so your handlers of `after:run` do not run in a shard that stopped.

In a CI matrix each shard counts on its own. With `fail-fast: false`, as in the matrix workflows named above, a shard that stops leaves the others running. To end the whole run soon after its first failed spec, let GitHub cancel them. Two lines of the shard job change:

```yaml
shard:
  strategy:
    fail-fast: true
  steps:
    - run: exec "$RUNNER_TEMP/bin/vtc" spec test --shard "$SHARD" --earlier .vtc/earlier --max-failures 1
```

<a id="spec-cancel"></a>

**When a shard is cancelled,** by `fail-fast`, by `timeout-minutes` of its job or step, or by a person, `vtc spec test` ends the test tool and leaves the record of a shard that stopped early:

- The specs that ended keep their results, their media and their times. The others are in `not_run`, also the one that was running, because it neither passed nor failed. The shard fails, and `check` says that it was cancelled and what it did not run.
- A `command` that gets every spec of the shard at once tells nothing before its end, so all its specs are in `not_run`.
- When the job runs again, `--earlier` [goes on](#spec-rerun) with the specs that did not pass.
- The test tool gets an interrupt and 3 seconds to close, then vtc kills it. A second signal kills it at once, and so does the first one on Windows.
- A `timeout` of the step in `vtc.yml` leaves the same record, and `check` names that timeout.

On GitHub two lines bring that record to `check`, and both example files have them:

- `run: exec …`, as the last line of the step that runs the shard. GitHub signals the process of the step, which is a shell, and the shell does not pass the signal on. With `exec` that process is vtc. Without it the shell dies 7.5 seconds after the cancel, and vtc, which looks for that where `CI` is set, has 5 seconds left.
- `if: always()` on the step that uploads the folder: `!cancelled()` is false in a job that was cancelled. The job of `check` keeps `if: ${{ !cancelled() }}`. It is true after `fail-fast` and after the timeout of a job, and false when a person cancels the whole run.

A shard whose job was cancelled before vtc started leaves no record, and `check` says so. In a job with a `container:` the signal does not reach the step, so no shard leaves one there: give the step a `timeout` in `vtc.yml` that is shorter than the one of the job.

<a id="spec-rerun"></a>

**Rerunning failed jobs.** "Re-run failed jobs" on GitHub starts the job of a shard again, with nothing of what it did before. Give `vtc spec test` the record that the shard left in its earlier attempt, with `--earlier <dir>`, and only the specs that did not pass there run. The new record joins both attempts, so `check`, the JUnit file and the times see the whole shard. The matrix workflows named above do this: from the second attempt on, a shard job first downloads what it left before.

- `results.json` marks a spec that did not run again with `from_attempt`, the attempt that it passed in, and `check` says how many there are. Its screenshots and its video are kept under `results-files/attempt-<n>/`.
- A spec that did not pass runs again as a whole. When it passes now, it goes first in the next plan, as one that passed on a retry.
- The earlier record counts only if it is of the same commit, with the same uncommitted changes, of the same plan and of the same shard, and if it proves what it ran. If not, the whole shard runs, and the line that starts with `earlier` says why. A job that writes files into the checkout before the shard starts must write the same ones in each attempt, or write them where git ignores them.
- "Re-run all jobs" plans again, so every spec runs, and GitHub deletes the artifacts of the earlier attempts.
- A shard that was [cancelled](#spec-cancel) left a record as well, and goes on from it. One that left none runs whole.
- Put the attempt in the name of the artifact, as in `cypress-shard-0-attempt-2`. Two artifacts of one run can have one name, and then `actions/download-artifact` takes the one with the higher id, which is not always the newer. The folder of `--earlier` may hold the records of several attempts and of other shards: the last attempt at this shard counts. `check` takes them all too, counts the last attempt at each shard and names the folders that it left out.
- The runner sees only the specs of this attempt. A check of its own over the whole shard, such as a coverage threshold, does not see the others.
- Leave `--earlier` out when the suite tests a deployment that can change between two attempts: the specs that passed are not tried on the new one.
- GitHub reruns the jobs that failed. With `continue-on-error: true` on the step that runs the shard, its job passes, and only the job of `check` runs again, over the same records.

<a id="spec-progress"></a>

**While a shard runs,** `vtc spec test` appends to `progress.ndjson` in the folder of the shard, one JSON object per line, for a tool that follows it:

```json
{"schema":"vtc.spec.progress/1","type":"start","at":"2026-12-21T12:00:00Z","runner":"cypress","shard":1,"shards":3,"specs":14}
{"type":"spec","at":"2026-12-21T12:00:01Z","spec":"cypress/e2e/login.cy.ts","status":"running"}
{"type":"spec","at":"2026-12-21T12:00:31Z","spec":"cypress/e2e/login.cy.ts","status":"failed","duration_ms":30120,"tests":[{"title":["Login","rejects a wrong password"],"status":"failed","duration_ms":812,"retries":2}]}
{"type":"end","at":"2026-12-21T12:09:00Z","status":"failed"}
```

- `shard` counts from 1 here, and `specs` is how many the plan gave the shard. A spec is `running`, `passed`, `failed` or `not_run`; a test is `passed`, `failed`, `flaky`, `skipped` or `not_run`, the last one when a hook that failed kept it from starting.
- Cypress and `process: spec` tell each spec as it starts and as it ends. A `command` that gets every spec of the shard at once tells nothing while it runs, so its specs have no `running` line and their last lines come together at the end.
- In a [rerun](#spec-rerun), each spec that passed in an earlier attempt has one `passed` line with `from_attempt`, right after `start`.
- `end` comes after `record.json` is written, also when the shard was [cancelled](#spec-cancel). A spec that has no result by then is `not_run` when the shard stopped early or was cancelled, even if it was `running`, and when nothing shows that it started. Otherwise it is `failed`. A job that is killed leaves a file with no `end`.
- Ignore a key, a `type` or a `status` you do not know, and a last line with no line break. A line of 1 MiB or more goes without `tests`.

**Jest.** `vtc jest` shards a Jest suite by recorded time, on one machine or across CI jobs:

```sh
vtc jest run --junit junit.xml --summary summary.md -- --ci   # one machine: one Jest process, then the report check, JUnit merge and times
vtc jest run --workers 4                                      # one machine, 4 shards at once (each with cores/4 Jest workers): only when it measures faster
vtc jest run --shard 2/4                                                  # one CI job per shard, from 1: writes .vtc/jest/2
vtc jest check .vtc/jest/* --junit junit.xml --summary summary.md    # one job: exactly-once proof, merged JUnit, Markdown summary
vtc jest times merge .vtc/jest/* --out .vtc/jest-times.json     # cache this file for the next plan
```

**Everything by default.** `vtc jest run` runs every test file. `--affected` (below, as shard 1/1 when you pass no `--shard`) runs only the files the change since the default branch reaches, and every file when the selector cannot map a change (lockfile, manifest, runner or tsconfig change, a file outside the graph). A test file also runs, changed or not, when it or a project file it imports reads files or starts processes (`fs`, `child_process`, `worker_threads` and their like), and every file runs when a `globalSetup`, a setup file or a test environment does, because they may reach the change without an import. A change to a file the Jest config loads runs every file, and a test that imports a file git ignores (generated code, a build) always runs, because git does not list its changes. On the default branch itself `--affected` runs every file when there is no `origin` to compare with or nothing differs from it. A test that imports an installed package whose code, or that of a package it depends on, names `fs`, `child_process` or `worker_threads` always runs too, because the package may read the change (packages of Jest itself and `@testing-library/dom` are left out). When a file in `node_modules` is newer than the record of the install, such as one edited by hand or written by a `postinstall` script of the project, every file runs. When a transformer or a Babel plugin from such a package is in the config, every file runs (the packages of Babel itself are left out). **What this cannot see:** a package that builds the name of the module it loads. That is why narrowing is not the default. When no test file runs, the last line says so: `NO TEST RAN: <why>`. A failed test fails the run also where `testFailureExitCode: 0` lets Jest end with 0. `--affected`, `--since` and `--base` refuse `--all`, and refuse the run when it cannot be narrowed at all (`--workers`, `--level test`, a configured `testSequencer`); a change the selector cannot map still runs every file, with the reason.

Without `--affected` one Jest process runs the whole suite and nothing else starts a node process, so the run costs what Jest alone costs. `check` then proves the report is whole (Jest's own suite count equals the files it reported, and no process exited nonzero); the proof against a separate listing is made by the sharded runs, which need one. Jest is started as `node node_modules/jest/bin/jest.js` when that script exists (no `npx` process), otherwise through `npx jest`. A CI shard (`--shard i/n`) is one Jest process: Jest lists the suite itself and its `testSequencer`, written by vtc, asks vtc for the shard's files from the time-balanced plan, so no separate listing pass runs; it needs Jest 28 or later (`--shard`). A `--testSequencer` flag, or `testSequencer` in `--config`, `package.json` or a `jest.config.*` file, keeps your sequencer: the shard then falls back to `jest --listTests --json` and `--runTestsByPath`, as `--workers` does. A shard the plan leaves empty passes; a selection with no tests fails every shard, as Jest does. A file Jest runs in several projects is planned once, timed over all its runs and expected once per project. Jest flags go after `--`; `--junit` adds the `jest-junit` reporter, which the project must have installed. Every shard writes a record (reports, JUnit, the plan, exit codes, wall, CPU and peak RSS). `check` fails when a planned file never ran or ran twice, when a record is missing or belongs to another plan, or when a Jest process exited nonzero. A CI matrix plans on each job from the same listing and the same `--times` file, so the plans are identical and the check proves it. Each run prints `resources`, the wall time, the CPU time summed over every Jest process and the largest process's peak RSS. Cutting by test is opt in with `--level test`: a shard in one Jest process then records per-test times and cuts a file longer than its share of the shard (the even share divided by an explicit integer `--maxWorkers`; without one, the even share itself, so every machine plans the same whatever its core count) into `--testNamePattern` groups, no more than shards, each run in its own Jest process beside the shard's main process (log `log-<n>.txt`). A file is never cut below its slowest test plus its untimed load, and runs whole, with a plan note, unless the cut saves more than `--cut-start` (default `1s`). Each group's reports keep only the tests it owns, and `check` fails a test that two groups both ran. A shard whose whole files all went elsewhere writes its empty report itself. **Replay, off by default.** With `VTC_RESULT_CACHE=on` a one-process run in CI mode (`CI` set, or `--ci`) replays the files whose last pass it holds in the user cache and Jest runs the rest. The key is the file's content, the content of every project file it imports (the Go import graph), its snapshot, the global and the project config of Jest with every project file they name and its imports, the Babel, SWC and TypeScript configs, the lockfile and what changed in `node_modules` after the install, the Node and Jest versions and the architecture, every environment variable but the volatile ones (as `test --cache` of Playwright) and the Jest flags that change a run. A result is kept only from a run Jest ended with 0 and no failed test: one failed test can hide what else failed the run. When Jest fails and no failed test says why, the results replayed in that run are dropped, so the next run starts every file. A file always runs when it, or a project file it imports, reads files, starts a process or a thread, asks a server, uses the clock or chance, ends the process, names a CI variable such as `GITHUB_SHA`, or has an import vtc cannot resolve. No file is replayed with a `globalSetup` or `globalTeardown`, coverage, snapshot writes, watch, `bail`, `--junit`, reporters other than Jest's own, a `testResultsProcessor`, a custom `runner` or `snapshotResolver`, several projects, or a setup file or test environment that does one of the things above. vtc looks for these in the project's own files and in the text of every installed package a file uses, its dependencies included. **A package that hides what it does, by building a name at run time, is not seen**, which is why replay is off unless you turn it on. The shard's own plan stays the same on every machine, and the replayed files merge into its report, so `check` and the times see every file. `jest run --affected` (with `--base <rev>`, or `--since <rev>`; the default branch otherwise) plans and runs only the test files that the change reaches through their imports, and those that may read the changed file some other way (they read files or start processes), from the same Go import graph, in one Jest process per shard (`--shard i/n`, or the whole suite as shard 1/1); a change to a lockfile, manifest, tsconfig, Jest, Babel or SWC config, setup file, mock or file outside the graph, an import it cannot resolve, or a change it cannot list runs every test file, and a change that reaches none passes.

**What was run.** The Playwright flow was proven against a real `npx playwright test --list` of a fixture project, against a stand-in `npx` that writes reports shaped like Playwright's reporters, and by an end-to-end test with real chromium (`VTC_PLAYWRIGHT_E2E=1`) that passes in the `ci` workflow. The Actions matrix above has not run on GitHub: run it once on a runner that has browsers before relying on it. The JUnit reader and the JSON report fixtures follow the reporters' source, not a recorded run.

**Vitest.** `vtc vitest run [--all] [--base <rev>] [-- <vitest flags>]` runs only the test files that the runner's own `vitest list --changed <merge base> --filesOnly --json=<file>` names for the change since the default branch, then `vitest run <those files>`; an empty listing prints `NOTHING AFFECTED` and exits 0, and a failing selected test exits 1. `--all` runs everything. It runs everything, and prints `scope    all: <why>`, when it cannot prove a narrower set: no base revision, a push to the default branch or a scheduled run in CI (the variables listed under Jest), a changed lockfile, `package.json`, `vitest`/`vite` config, tsconfig, `.env` file or CI workflow, a changed file in a `setupFiles` or `globalSetup` path read from any `vitest.config.*` or `vite.config.*` of the project (or a config that names them by an expression), a changed file under a `__fixtures__`, `fixtures` or `testdata` folder (the module graph does not see files read through fs), a changed file that is not a script or that was deleted or renamed, a listing that exits non-zero or is not JSON, and a listing that names a file outside the project. Vitest's own module graph decides what a test imports; vtc adds the rules above because that graph does not see them. The runner's output is printed when it ends, not live.

<a id="selection-and-how-it-earns-trust"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-selection-and-how-it-earns-trust-dark.svg">
  <img src="docs/assets/section-selection-and-how-it-earns-trust-light.svg" alt="Selection and trust" width="100%">
</picture>

A change to one package does not need the whole check. `vtc run --affected` runs only the steps, and the packages of a split step, that the files changed since the merge base of `--base` (default: the default branch) and `HEAD` can reach. A faster path is only valid if it fails and passes exactly where the full path does, so `vtc` never takes a selection on its word: each step's selection runs in shadow next to the full run, is counted, and narrows a real run only after it has agreed often enough in a row.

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

The changed files are those between the merge base of `--base` and `HEAD`, plus staged, unstaged and untracked files (a rename counts as its old and its new path; files under `.vtc/` never count). Each step is then decided in this order, and the rule that decided is written into the report:

1. **Every step.** A changed file that matches `always` reaches every step. `vtc.yml`, the mise files (`mise.toml`, `.mise.toml`, `mise.*.toml`, `.config/mise/…`), `.tool-versions`, `Makefile`, `justfile` and `Taskfile.yml` are always in the list; yours adds to it. When the changed files cannot be known (no merge base, as in a shallow clone), every step is affected too.
2. **No rule.** A step with no `inputs` and no `select` is always affected.
3. **`inputs`.** Globs relative to the project root: `*` and `?` inside a folder, `**` across folders, a trailing `/` for a whole folder, `!` to exclude. The last pattern that matches a file decides. `*.md` matches only at the root; write `**/*.md` for any folder. A step whose inputs match no changed file is `unaffected`. Inputs must cover what the step reads, including what its `needs` produce.
4. **`select`.** A selector gets the changed files (only those matching `inputs` when the step has them) and answers "all", the units the change reaches, or none. On a split step by the same splitter, the shards are planned again over those units only: the frozen list holds only those units, never the step's whole pattern, and the completeness check judges the shards against them, so a unit the selection left out that runs anyway fails the step as `<id>#check`, as a reached unit that ran in no shard does.

A step that a running step `needs` always runs. Unknown or unmappable changes always widen, never narrow.

**The gotest selector.**

`select: gotest` is answered by the vxc selection (`github.com/versatile-sh/vxc/test`, run in process as `vxtest -dry-run -format json` at the package level) and records the engine and its module version in the reason, for example `vxc/test v0.4.1-...`. vtc stays the source of what changed: the changed files, trust and shadow, plans and shards. vxc decides which packages a change reaches, and covers a `require`-only `go.mod` bump, cgo and assembly files, a test that runs a built binary, a file a test opens by a literal path and a deleted embedded file.

**Why the default selects more.** A test may read a `.go` file by path and assert on its content; `go list` sees only imports, so a change to that file skips the test, a false negative. vxc records those reads and selects the test. On the echo corpus this means 43 packages where `go list` selects 34 (15.6 s against 11.3 s of selected wall), with no false negative from vxc. `tools/selection-fn` (workflow `selection-fn`) proves both by mutation against full runs, including a `readpath` case where `go list` misses the test and vxc selects it. Soundness comes before speed.

vtc answers "all" whenever vxc cannot prove a narrower answer: vxc fails, falls back, warns, selects every package (`go.mod` beyond a `require` bump, `go.work`, an orphan Go file), or did not see a changed file; under strict mode (`run` since the last pass), any changed file that is not a `.go` file. vxc runs under the step's `env` and the process `GOFLAGS`, as the step does. A panic inside vxc runs every package, with the panic in the reason. vxc declines, and `go list` answers with `; go list answered, vxc declined: <why>` added to the reason, only for a step with `isolate`, a run with no git base and no changed file; `go list` can miss a test that reads a changed file by path, so a step that isolates keeps that risk. `packages` and `flags` default to those of a `gotest` split on the same step; `flags` reach vxc after `--`.

`select: {by: gotest, engine: golist}` keeps the previous engine, which lists the step's packages from the main module's own files (file names, `//go:build` and `// +build` lines, package clauses and imports, under the build flags of `flags` and `GOFLAGS`, where the last `-tags` wins as in go) and, for anything it cannot read exactly, with `go list -deps -test -json`. It falls back to `go list` for a workspace, a local replace, vendoring, cgo, assembly or other non-Go sources, embedded files, an experiment or architecture-level build tag, a build flag other than `-tags`, `-race`, `-msan`, `-asan` and `-mod`, cgo on for a cross target, and any import that go would reject. It returns every listed package that a changed package reaches, through its imports or its tests' imports, and answers "all" for `go.mod`, `go.sum`, `go.work`, `vendor/`, a file in no package, a file outside the project and any `go list` error. A change to a package's own test file reaches that package only; a change to its other files, `testdata` included, reaches the packages that import it too. On a step that is not split, `flags` may hold only the build flags that reach `go list` (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`), written literally. On a split step the split's flag check runs first, before any listing, for `run`, `--filter`, `plan`, `shadow` and `ls --packages`.

Trust is per engine: the ledger names a selection `gotest/vxc <version>` only when vxc answered it (the version is that of go.mod, also when the build information lacks it), and no selector when `go list` answered, so the switch to vxc, a switch back to `golist`, or a new vxc version starts a new streak and shadow earns it again.

**Test level.** With `VTC_SELECT_TESTS=vxc` set (off by default; the package level above is on), on a step split by `gotest`, with no `env`, no `isolate` and no `GOFLAGS` in the environment, a narrowed selection against a git base is cut further by the vxc test selection (`github.com/versatile-sh/vxc/test`, run in process as `vxtest -dry-run -format json -granularity test`). Each reached package then runs only the tests whose call graph reaches a changed declaration, through an anchored `-run` per package. A package with no reached test still compiles (`-run '^$'`). A package vxc needs whole runs every test, as does every package when a non-Go file changes. When vxc selects every package (a `go.mod` or orphan file), the step runs in full. When vxc fails, falls back, skips test level (for example, a step flag `-run`), or did not see a changed file, the package-level selection above holds. The engine and its version are written into the rule of the step. `run --since last-pass` keeps its own test-level cut.

**Running only what a change reaches.**

```sh
vtc plan --affected          # each step's decision and its rule; what forced every step
vtc run --affected          # only trusted selections narrow; every other step runs in full and says why
```

```text
since main: 1 file changed from merge base eb0fa2e91f17
affected   vet  inputs: "**/*.go" matched c/c.go
narrowed   test  gotest: 1 of 3 packages reached
unaffected docs  inputs: no changed file matches
```

A step that does not run is recorded with the status `unaffected` and the rule as its reason. It is never counted as passed: `vtc report` lists it apart (`UNAFFECTED docs: inputs: no changed file matches`), the summary counts it apart (`PASSED in 2.1s (3 ran, 1 unaffected)`), and `vtc compare` against a full run shows it as a `DIFF`. A run where nothing is affected exits 0 with `NOTHING AFFECTED` and the run status `unaffected`, not `passed`. A step that ran and failed fails the run as always. `--affected` refuses `--serial`, which stays the full reference; `--filter` is applied first, then the selection.

**Since the last pass (the default).**

```sh
vtc run          # a trusted go test task runs what changed since its last pass; every other task runs whole
vtc run --all    # every package of every task
```

```text
since last pass: 1 file changed
affected   vet  not a go test task split and selected by gotest, so it runs whole
narrowed   test  gotest: 2 of 4 packages reached
unaffected test  example.com/m example.com/m/c
```

Without `--affected`, `--filter`, `--serial`, `--all` or `--force`, each `go test` step that has `select: gotest`, a `gotest` split and no `isolate`, and whose selection is trusted ([Trust](#selection-and-how-it-earns-trust)), is measured from its own last pass instead of a git revision. When such a step passes in full, or narrowed this way, on a run whose tree did not change while it ran, vtc writes `.vtc/passed/<gate>/<task>.json`: a digest of the content of every file the run's tree hash read (tracked, untracked and ignored Go files), the mode, size and modification time of every other file git ignores, ignored folders included, and a key of the step's definition, the variables it inherits, `go version` and the `go env` that changes a build. A failed, cancelled or unaffected step keeps its earlier record, so a failure runs again until it passes. The next run compares the tree with that record, file by file:

- A changed, added or deleted file goes to the `gotest` selector in strict mode: only a `.go` file in a package's own folder reaches that package, the packages that embed it, and the packages that import any of them, or that package alone for its own `_test.go`. A changed symlink, or any compiled, test or embedded file of a package that resolves through a symlink, makes the step run every package. Any other file makes the step run every package, because a test of any package may read it or a C file may include it: `testdata`, an embedded file, a fixture, assembly, a cgo source or header, a file git ignores, `go.mod`, `go.sum`, `go.work`, vendored code, a nested repository or an `always` file.
- A tree with no change since the last pass skips the step only when go test's own cache provably replays the pass of every package, read without starting go. On Linux and macOS a whole pass records, per `go test` call of its shards, the test binary arguments and the action ID of each test binary's link (`go test -debug-actiongraph`), and a stamp (device, inode, mode, size, modification and change time) of every build input outside the files of the pass: the `GOROOT` sources and tools, the module cache, a `replace` or workspace module outside the repository, and the C compiler when cgo builds a package; a stamp is taken only of a file whose change time is more than 2 seconds before the run started. An unchanged run then reads go's cache as `go test` reads it: the list of variables and files the tests read at the last run of that binary and those arguments, their values now (the variables with the `TMPDIR` the shard gets, the files inside the module by mode, size and modification time, a file changed in the last 2 seconds being no hit), the result for them, which must be a pass newer than `go clean -testcache`. Anything it cannot show makes the step run whole and go test's cache decide (`whole    test  nothing changed since the last pass of test, but go test's cache cannot be shown to replay it (...)`): a changed stamp, variable or file a test reads, another go version or `GOCACHE`, `GOCACHEPROG`, a cross build, a `GOFLAGS` other than at the pass or holding a test flag or `-count`, a flag it does not mirror (`-v`, `-count`, `-cover`, `-bench`, `-fuzz`, `-exec`, `-overlay`, `-modfile`, `-args`…), a narrowed pass, `binaries: reuse`, Fortran, SWIG or `pkg-config` in the build, and Windows. A file outside the module that a test reads does not end the skip, as it does not end go's replay. A different key (another `GOFLAGS`, build tag, variable, toolchain or step definition), or no record at all, makes the step run every package, and the run says why (`whole    test  ...`).
- The packages the change does not reach are recorded as `unaffected` in the selection of `report.json` and printed by `vtc report` (`UNAFFECTED test: 2 packages, not run and not passed: ...`); a step that a change reaches nowhere is `unaffected`. Neither ever counts as passed.

**Tests, not only packages.** After a whole pass vtc starts a detached `vtc learn-impact` that builds each package's test binary with coverage, runs every top-level test alone with the step's test binary flags (`-short`, `-cpu`, `-count`, `-parallel`, `-timeout`, also when the effective `GOFLAGS` sets them; the binary is built with its `-tags`, `-race`, `-ldflags`, `-gcflags`, `-asmflags` and `-trimpath`), twice, so a test whose coverage differs between runs, or that skips or has a skipped subtest while learning, always runs, and stores which functions each test executes in `.vtc/impact/<gate>-<step>.json`, under a lock file. The map is used only when it was learned on exactly the tree of the last pass, for the same key and Go version. With it, when every changed file is a `.go` file the pass knew and only function bodies changed, an affected package runs just the tests that execute those functions (`-run '^(TestA|TestB)$'`); when no learned test of a package covers a changed function that its tests link, the package runs whole, and a package that does not link the changed code still builds (`-run '^$'`). Any other change (a signature, import, `var`, `const`, type, `init`, comment or directive, a new or deleted file, a non-Go file) runs the affected packages whole, and so do packages that run commands or parse Go (`os/exec`, `syscall`, `plugin`, `go/*`, `debug/*`), that call `os.StartProcess`, that build with a package depending on `os/exec` or a project package or non-standard dependency that starts a process, use cgo, `//go:linkname` or `//go:embed`, or whose tests failed while learning. The same trust streak gates the test-level cut, and the selection rule says `N of M tests in <package>`.

**Every package on a push to the default branch or a schedule.** The default run reads CI's event: a push to the default branch (`GITHUB_EVENT_NAME=push` on its `GITHUB_REF`, or on GitLab `CI_COMMIT_BRANCH` equal to `CI_DEFAULT_BRANCH`), a push when the default branch cannot be named, and a scheduled run (`GITHUB_EVENT_NAME=schedule`, `CI_PIPELINE_SOURCE=schedule`) all run every package, as `--all` does, and print `scope    all: <why>` before the steps. `--all`, `--force` and `--serial` print `scope    all: --all`, `scope    all: --force` and `scope    all: --serial, the reference run`. A pull request or another branch keeps the since-last-pass selection above.

An untrusted step runs every package, still records its passes, and keeps earning trust through `vtc shadow` as below. A run that narrowed or skipped a step carries its selection with `since: "last pass"`, so `vtc compare` never takes it as the full parallel run, and shows what it left out as `DIFF` when it is named; prove a parallel gate with `vtc run --all`. The completeness check of a narrowed step judges its shards against the packages it ran. A test that reads another package's Go source files as data, or builds it with `go run ../tool`, is not followed: run it with `--all`.

**Shadow: earning trust.**

```sh
vtc shadow                   # the selection against the default branch, then the full run, then the comparison
vtc shadow status            # streaks, misses, flakes, time saved
```

`vtc shadow` runs the selection as it is, trusted or not, then the full gate on the same tree, with every `go test` split step forced fresh (`-count=1`, go test's cache bypassed) except a wrapper `command`, which runs as written, so a selection that replays from the cache is still checked against tests that really ran. Both runs record the tree hash of the files they saw (`git` in `report.json`), and shadow hashes the tree again when the full run ends; when a head or a tree differs, because a step wrote a file that is not ignored (or an ignored Go file) or the tree was edited meanwhile, shadow stops, exits 1 and writes nothing, since two runs of different files prove nothing about the selection. A full-run step whose command, folder and isolation are identical to one the selection already ran reuses its result and is marked `reused_from` in the full run's `report.json` (`--independent-full` reruns it); a reused shard's results still feed the completeness check. Then, for each step of the file, by status, exit code, package result and test result:

- **AGREE**: every package and test the selection ran ended as in the full run, and every package or test that failed in the full run was among them. Packages the selection left out may only have passed.
- **MISS**: the full run failed on a step or a test the selection skipped; printed with the step, the tests and the changed files.
- **DIFFER**: the selection failed where the full run passed (its completeness check included), or the reverse, or a package or test both ran ended differently or ran on one side only.
- **FLAKY**: a disagreement that did not come back when the differing step ran once more on both sides (`--confirm`, on by default).
- **UNPROVEN**: a side was cancelled, timed out or stopped, or a shard that ran left no results, or a split step agreed but its full run could not be made fresh (`-count=1`), so go test may have replayed both sides; the step proves nothing either way.

```text
AGREE  vet  selection affected, passed vs full passed
MISS   test  selection narrowed, passed vs full failed: failed in the full run outside the selection: example.com/m/b, example.com/m/b.TestB; confirmed by a rerun
       changed: a/a.go
MISS: the selection disagreed with the full run on 1 step of 2; their streaks are reset
```

Each shadow run appends one JSON line to `.vtc/shadow/ledger.jsonl`: the commit, the tree hash, the merge base, the count and a hash of the changed files, the two run names and, per step, whether it was selected, both statuses, the verdict and the wall saved. A cancelled or refused shadow run writes nothing. `vtc shadow status` reads it: an agreement extends a step's streak only when the selection actually narrowed or skipped that step, and only once per tree and set of changed files (per commit for a line without a tree), so a step that ran whole, or the same change shadowed again, earns nothing, while the same commit with other uncommitted content is a new proof; a miss or a differ resets the streak to zero; a flaky or unproven line leaves it as it was, and flaky lines are listed.

**Trust.**

`trust: {agreements: N}` on a gate lets `vtc run --affected` narrow a step only once its streak reaches `N`. Below it, or without `trust`, the step runs in full and the run says why (`selection not trusted yet (12 agreements in a row, trust needs 30)`). So a selection goes from shadow to enforced step by step, and a single miss sends it back to shadow. `--force-selection` narrows every step anyway, for experiments; the report records it (`"forced": true`).

The ledger lives in the checkout, so a fresh clone, a CI runner included, starts with no trust; keep running `vtc shadow` where the ledger is kept.

<a id="isolation"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-isolation-dark.svg">
  <img src="docs/assets/section-isolation-light.svg" alt="Isolation" width="100%">
</picture>

A step that writes into the tree (generated code, a formatter that rewrites files, a build that drops artefacts beside the sources) can break another step that reads the tree at the same time. `isolate: worktree` runs such a step in its own `git worktree add --detach` of `HEAD`, outside the project, under `<user cache>/vtc/worktrees/<project>/<run>/<id>`, so no other step sees its files. The worktree is removed when the step passes or the run is cancelled and kept, with its path in the log and in `report.json`, when it fails; remove a kept one with `git worktree remove <path>`. A command that exits 127 in a worktree gets a hint: the file it needs is probably made by a need or untracked. When the project is a subdirectory of its repository, the step runs in the same subdirectory of the worktree.

A worktree holds `HEAD`, not your uncommitted changes, so `vtc run` refuses an isolated step when the project is not a git repository or the tree is dirty. `--allow-dirty` runs `HEAD` anyway; an isolated split step is then planned in a worktree of `HEAD` too, so it plans what it runs. `.vtc` never counts as a change. A fresh worktree also starts without ignored files (`node_modules`, build output): the step must create what it needs.

Use a `lock` instead when two steps share one resource that cannot be copied (a port, a database, a cache directory), or when the step must see your uncommitted changes. Use `isolate` when a step's writes into the tree are the problem.

<a id="from-mise"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-from-mise-dark.svg">
  <img src="docs/assets/section-from-mise-light.svg" alt="From mise" width="100%">
</picture>

`vtc init --from mise:<task>` reads `mise tasks info <task> --json`. Each top-level entry of the task's `run` becomes one step, chained in file order as mise runs them (each needs the one before); `vtc init` prints the chain and how to release it, `--independent <entry>|all`. An id is never written with `#`:

- a command becomes a step with that command;
- a `{ task = "x" }` entry becomes the step `x`, whose `run` is the leaf command list of `x`, with nested tasks expanded in place; a nested task with another `dir` or `env` gets a `cd` and `export` prefix;
- a task's `depends` become `needs` on a step created once for each dependency, placed before its first user.

`{ tasks = [...] }` groups, `depends_post`, `wait_for`, a custom `shell` and a `run` that starts with `#!` (a script mise runs as a file with its own interpreter) are refused with a fix, because `vtc.yml` has no equivalent. Read the generated file before the first run: two steps that write the same files need a lock or a `needs`.

A nested task with many commands becomes one long serial step. `--expand lint` turns each command of the task `lint` into its own step; `--expand all` does it for every task step. The ids are `lint-<tool>` when the command starts with a tool name (`lint-go-vet`, `lint-golangci-lint`, or `lint-<nested task>` for a command of a nested task) and `lint-01`, `lint-02` … otherwise. By default each command step needs the one before it, in file order, so the behaviour is unchanged, and a step that needed `lint` needs its last command. `--independent lint` (or `all`) also expands the task but drops that chain: declare it only for commands that do not depend on each other; a step that needed `lint` then needs every command step.

```sh
vtc init --from mise:check --expand lint --independent test
```

**Under mise.**

vtc runs each command with `sh -c` directly, not through mise. mise runs an inline command with `sh -o errexit -c`, so `vtc init --from mise` writes `set -e` in front of every generated command that holds a `;` or a newline: the generated step stops where mise stops, and the choice is visible in `vtc.yml`. Commands you write yourself run as written. Run it where the project's tools are on `PATH`: in a shell with mise activated, or as `mise exec -- vtc run`. Variables of mise's `[env]` section reach the steps only that way.

<a id="run-records"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-run-records-dark.svg">
  <img src="docs/assets/section-run-records-light.svg" alt="Run records" width="100%">
</picture>

Every run writes `.vtc/runs/<UTC time>-<short head commit, nocommit or nogit>-<serial|parallel>[-label]/`, with `report.json` and `steps/<id>.log`. A folder is never overwritten: a second run in the same second gets a `-2` suffix.

`report.json`, schema 1:

| Field | Meaning |
|---|---|
| `schema` | Schema version, `1` |
| `tool`, `version` | `vtc` and its version (the binary keeps this name until the rename) |
| `name` | Folder name of the run |
| `label` | The `--label` |
| `git` | `{ "head": short commit, empty before the first commit, "dirty": true when the tree had changes, "tree": the hash of every tracked and untracked, not ignored file as it was on disk, "end_tree": the same hash made again when the steps ended }`, or `null` outside a repository. The tree hash is built from the raw bytes on disk of every path the index lists or `git status` reports untracked, each by its exact name (`core.ignorecase` is pinned off), hashed by vtc itself as git hashes a blob (SHA-1 or SHA-256, the repository's object format) with no filter, so no `.gitattributes` (`eol`, `text`, `ident`, `filter`), `core.autocrlf`, fsmonitor hook, untracked cache or index bit (skip-worktree, assume-unchanged) changes what is hashed; the executable bit and symlink text count. The entries form the tree id `git write-tree` would give for them, built in memory: nothing is written to the project's index or `.git/objects`, and `git status` runs with `--no-optional-locks`. A sparse checkout has files missing on disk, so its `tree` is empty. Nested repositories and submodules are hashed the same way and folded in, and so are the content of the target of every symlink that points outside the repository and every ignored `.go`, `go.mod`, `go.sum`, `go.work` and `go.work.sum` file outside an ignored folder (files under an ignored folder are not listed one by one, so they do not count); with any of those, `tree` is a `nested-` digest rather than a git tree id. When the hash cannot be made (an empty nested repository, a symlink to a directory outside the repository), `tree` is empty |
| `inputs` | A hash of every key of `go env -json` (`GOVERSION`, `GOOS` and `GOARCH` included) (run once with the process environment and once with each distinct step `env`, so a `GOENV` file a step reads counts), of the `go.work` and `go.work.sum` content `GOWORK` names, and of the `env` of every step; `GODEBUG` from the environment counts through `go env`. Four keys are left out, each with its reason in `app/inputs.go`: `GOGCCFLAGS` (it embeds a temporary directory new on every call), `GOCACHE`, `GOMODCACHE` and `GOTMPDIR` (paths whose content never changes a result). `go` missing counts as one value |
| `mode`, `jobs` | `serial` or `parallel`, the jobs limit |
| `host_cpus` | CPUs of the machine |
| `start`, `wall_ms` | Start time (UTC) and wall time of the run |
| `status` | `passed`, `failed`, `cancelled` after Ctrl-C, `unaffected` when `--affected` left nothing to run; absent while the run is still going or after vtc was killed: `report.json` is written when the run starts, and `vtc report` and `vtc compare` then say the run did not finish |
| `selection` | With `--affected`: `since`, the merge `base`, `changed` (count), `changed_hash`, `all` (what made every step affected), `forced`, `trust` and per step `{id, decision, rule, units, streak}`; `decision` is `affected`, `narrowed`, `unaffected` or `full` (narrowed or unaffected by the selection, but not trusted) |
| `steps[]` | One entry per step, in file order |

Each step:

| Field | Meaning |
|---|---|
| `id`, `run`, `dir`, `needs`, `locks` | The step as it ran |
| `status` | `passed`, `failed`, `skipped`, `timed-out`, `cancelled`, `unaffected` (not run because the change does not reach it; never a pass) |
| `reason` | Why it did not pass: the failing command, the failed need |
| `stopped` | `true` when it was skipped because the run stopped (Ctrl-C), not because a need failed |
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

A split step also writes `.vtc/times/<step id>.json`: `{ "schema": 1, "step", "splitter", "units_ms": { unit: milliseconds }, "overhead_ms", "layout" }`, for `gotest` one entry per package (`example.com/m/pkg`) and per top-level test (`example.com/m/pkg TestName`); `layout` lists the units of each shard of the last measured plan.

The values of a step's `env` are not copied into `report.json`. Commands are recorded as written, including the `export` prefixes `vtc init --from mise` generates for nested steps.

<a id="run-record"></a>

<a id="failure-first-order"></a>

**Failure-first order.** When a run is red, the first failure should arrive early. With more ready steps and shards than jobs, vtc starts first the ones that failed in the newest run records of the gate (the last 10 runs of the gate, the newest weighing most): a step or a shard of a step that failed, and a shard whose command names a Go package that failed. Everything else keeps its plan order, so with no failure on record, with `--serial`, with `--failure-first=false` or with `failure-first: false` in the file a run starts exactly as before. The order is a function of the records alone: the same history starts the same order. It only orders: needs and locks still hold, every step still runs, the report lists the steps in plan order, and `vtc compare` against the serial reference stays `SAME`. It does not reorder the packages inside one `go test` shard, and it adds nothing to a CI shard (`test --shard`). `vtc spec plan` takes the same switch for the specs inside a shard, from the merged times ([Split steps](#spec-files)).

The time to first failure is reported with every failing run: the end of the first step or shard that failed, in the summary line (`FAILED in 12s, first failure at 3.2s in test#02`), in `vtc report`, in the run record (`first_failure`, `order`) and in `vtc times` (one line per recent failing run, with its order). Compare the lines of two runs of one tree to see what the order bought; the time depends on the machine, so read it as a trend, not a limit.

**The run record, `run.json`.** Every `run` (so `profile` and `shadow` too) writes `run.json` beside its `report.json`, and every `test --shard i` writes one in its own folder, `.vtc/runs/<UTC time>-<short commit>-shard<i>-<task>/`. It is the document a dashboard reads: one per run, versioned `vtc.run/1` (`vtc schema run` prints its shape), with no command, failure reason, log path or environment value, so it can leave the machine. A project keeps the newest 200 records; `VTC_RUN_RECORDS=<n>` changes the cap and `VTC_RUN_RECORDS=0` writes none. Pruning removes only older `run.json` files, and a shard folder it empties; it never removes a `report.json` or a log. A record that cannot be written prints one warning on stderr and changes nothing else.

| Key | Holds |
|---|---|
| `schema`, `id`, `kind` | `vtc.run/1`, the folder name, `run` or `shard` |
| `gate`, `task`, `shard` | The gate; for a CI shard, its task and `{index, of}` |
| `git` | `commit` (short for a local run, full for a shard), `branch` (from `GITHUB_HEAD_REF`, `GITHUB_REF_NAME`, `CI_COMMIT_REF_NAME`, `BUILDKITE_BRANCH`, `CIRCLE_BRANCH` or `BRANCH_NAME`, else the branch `HEAD` names, read without starting git on Linux), `tree`, `dirty` |
| `os`, `arch` | The platform of the vtc that wrote the record |
| `start`, `end`, `wall_ms`, `cpu_ms`, `peak_rss_kib`, `status`, `mode`, `host_cpus` | The run's totals: CPU summed over steps, memory the largest peak of a step |
| `steps` | Each step or shard: `id`, `split_of`, `status`, `exit_code`, `start_offset_ms`, `wall_ms`, `cpu_ms`, `peak_rss_kib`, `estimate_ms`, `reused_from`, and `way` when the engine cut packages by test: `cut` (package to processes), `plain_ms` (expected without the cut), `expected_ms`, `took_ms` |
| `packages`, `tests` | Each Go package and top-level test (or Playwright and Jest unit) the split steps ran, slowest first: `name`, `package`, `step`, `outcome`, `ms`, `cached` (replayed from the go test cache), `saved_ms_est` (an estimate, as below), and for a test a shard reran, `retries` and its `flaky` label. Subtests are left out |
| `cache` | `units`, `hits`, `misses` and `hit_rate` of the go test cache, `saved_ms_est` (an estimate, never a measurement: the recorded times, before this run, of the units it replayed), `unaffected_steps` |
| `flaky` | The tests a shard reran alone with `--flaky`: `name`, `package`, `label`, and the reruns that `passed` and `failed` |
| `hints` | The findings of [Profiling for agents](#profiling-for-agents) on the run's own results, without history: `kind`, `subject`, `impact_ms`, `detail` |
| `order`, `first_failure` | `failure-first` when the run started its ready steps by history (absent for plan order); the first step or shard that failed, `{id, at_ms}` since the run started (absent when nothing failed) |

<a id="opentelemetry"></a>

**OpenTelemetry.** With `OTEL_EXPORTER_OTLP_ENDPOINT` set, every `run` and `test --shard` also sends its run record to an OpenTelemetry collector as OTLP/HTTP JSON (`<endpoint>/v1/traces` and `<endpoint>/v1/metrics`), built with the Go standard library: no SDK, no new dependency. It is off by default and costs one variable lookup when off.

| Variable | Effect |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | The collector's base URL, for example `http://localhost:4318`; turns the export on |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` | One signal's full URL, used as given; setting only one sends only that signal |
| `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_TRACES_HEADERS`, `OTEL_EXPORTER_OTLP_METRICS_HEADERS` | `key=value,key=value`, percent-decoded (a `+` stays a plus), sent on every request (for example `Authorization=Bearer%20<token>`); never printed or forwarded: the exporter does not follow redirects, and a 3xx counts as a failed export |
| `OTEL_EXPORTER_OTLP_TIMEOUT` | Milliseconds per request, default 10000 |
| `OTEL_SERVICE_NAME` | `service.name`, default `vtc` |
| `OTEL_SDK_DISABLED=true` | Turns the export off |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/json` and `http/protobuf` both send JSON, which an OTLP/HTTP receiver accepts by its content type; `grpc` is not supported and turns the export off with one warning |

Spans: one for the run or shard (`vtc run <gate>`, `vtc shard <task>`), one per step or shard under it at its real start and wall time, and one per top-level test under its step. A test has no start time of its own: its span starts with its step's and lasts its recorded time, marked `vtc.test.timing=duration`. Failed spans carry the error status. Metrics, gauges at the end of the run: `vtc.run.duration`, `.cpu`, `.peak_rss`, `.tests`, `.tests.failed`, `.tests.flaky`; `vtc.cache.hits`, `.misses`, `.saved`, `.hit_rate`; `vtc.step.duration`, `.cpu`, `.peak_rss` per step; `vtc.test.duration` per test. Requests carry at most 1000 spans or points each. The attributes are fields of the run record only, so no command or environment value leaves the machine. An export that fails, times out or is refused prints one warning line on stderr naming the signal and the HTTP status or network error, never the endpoint or a header, and changes neither stdout nor the exit status.

<a id="trace"></a>

**Trace.** `vtc --trace <file> <command> ...`, or `VTC_TRACE=<file>` in the environment, records where one command spends its time. It is off by default and costs nothing when off: no file, and no allocation on the path of a step. The flag goes before the command; it wins over the variable. vtc removes `VTC_TRACE` from the environment it passes on, so no step, input hash or last-pass key sees it, and a child `vtc` (`go-test`, `learn-impact`) is recorded as a spawn of its parent, not traced itself. The file is opened for appending, so the commands of one CI job (`plan`, `test`, `inputs`) can share it; every line carries its `pid`. At the end the command prints three lines on standard error: the totals, the five longest spans by wall and by CPU, and the spawns per command (count, wall, CPU).

Each line is one JSON object with `"v": 1` and a `kind`. Times are microseconds from the start of the process (`start_us`, `end_us`, `wall_us`), on a monotonic clock. `parent` is the `id` of the enclosing span, `0` for the command itself.

| `kind` | Fields |
|---|---|
| `span` | `id`, `parent`, `phase`, `name`, times, `cpu_us` and `child_cpu_us` (the change in the process's own CPU and in the CPU of the children it reaped while the span was open), `rss_kib` (the process's peak resident memory so far), `attrs` |
| `spawn` | `id`, `parent`, `cmd` (the program, or `sh -c <program>` and `cmd /c <program>` for a script step: the first word after the `NAME=value` assignments or `set` statements, read with the quoting of that shell, and `sh -c` or `cmd /c` alone when that word is not a plain name), `args` (the arguments with secrets hidden, cut at 160 bytes: a script is written as its size; `NAME=value` and `key.name=value` values, header values after `-H`/`--header`, `user:password` after `-u`/`--user`, request bodies after `-d`/`--data*`/`--json`/`--form`, an attached `-p` password, values of flags named like a token, password, pass, key or secret, URL user info and URL query parameters named like those become `[redacted]`), times, `user_us`, `sys_us`, `cpu_us` and `rss_kib` of that child from `wait4`, `exit` (`-1` when it never started or was killed), `error` when it could not start, `detached` when vtc does not wait for it |
| `file` | `parent`, `op` (`read` or `write`), `path`, `bytes` (its size after the operation, `-1` when missing), `at_us` |
| `run` | The last line of a process: `pid`, `ppid`, `command`, `goos`, `start_unix_ms`, `wall_us`, `cpu_us`, `child_cpu_us`, `rss_kib`, `child_rss_kib` (the largest reaped child), `attrs` with `gomaxprocs`, `numcpu` and, by command, `jobs`, `host_cpus` or `workers` |

The phases: `config` (reading `vtc.yml`, the CI task), `validate` (split steps), `select` (`narrow`, `filter`, `last-pass-snapshot`, `since-last-pass`, `affected`), `git` (`head`, `end-head`, `default-base`), `goenv` (`go env -json`, `attrs.cache` is `hit` or `miss`), `inputs` (`hash`, `collect`, `digest`), `isolation`, `execute`, `schedule`, `split-plan` (planning one split step, which runs `go list`), `step` (one step or shard; `attrs` has `status`, `exit` and its CPU and peak memory), `split-check`, `report` (`times`, `write`, `stream`), `record` (the last-pass record); for `plan --shards`: `times`, `golist`, `scan`, `plan` (`build`, `write`, `read`); for `test --shard`: `shard`, `lane` (one worker; `attrs.lane`) and `step`; for `go-test`: `golist`, `build`, `test2json`, `run`. Span CPU and memory are process-wide: spans that run at the same time (the input hash and the git head, the lanes of a shard) share them, so read a spawn's own numbers for what one child cost. `go test` compiles and runs in one child, so its build time is inside the `step` spawn. New phases and fields may be added within `"v": 1`; a renamed or removed field raises `v`.

<a id="proving-a-parallel-gate"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-proving-a-parallel-gate-dark.svg">
  <img src="docs/assets/section-proving-a-parallel-gate-light.svg" alt="Proving a parallel gate" width="100%">
</picture>

A parallel check is only worth having if it fails and passes exactly where the serial one does.

1. Make every split step run its tests rather than replay them: its `flags` and `run` hold `-count=1` for the proof. Without it, go test may replay a package's result from its cache on either side, and an agreement on a replay proves nothing about the split; `vtc compare` names each package replayed that way. On a clean tree, run the reference: `vtc run --serial --label reference`.
2. Run the parallel gate on the same tree: `vtc run`.
3. `vtc compare` (or `vtc compare <reference> <parallel>`) must print `SAME` for every step and exit 0. It compares the command list, the status and the exit code of each step. It first checks the runs themselves: a run that did not finish, a cancelled run, another gate, another head commit, another tree hash, another dirty flag, a tree that could not be hashed, a tree that changed while a run ran (`the tree changed during run <name>`, for either run), runs outside git, or another `inputs` hash (go version, `go env`, the `go.work` `GOWORK` names in the project root, the env of a step) is a `DIFF` on a `run` row, because SAME needs proof that both runs saw the same files and toolchain. `--allow-different-tree` accepts another or an unknown tree and prints a `note` that says so. What the proof covers: every tracked file and every untracked file that is not ignored, in the whole repository and its nested repositories, except `.vtc`, whatever the index marks unchanged; every ignored `.go`, `go.mod`, `go.sum`, `go.work` and `go.work.sum` file outside an ignored folder, so a step's own `dir:` `go.work` counts through the tree whether or not it is ignored; the content of symlink targets outside the repository; the toolchain and environment in `inputs`. What it does not cover: other ignored files (build output, `node_modules`, a `.env`) and any file under an ignored folder, other variables of the process environment, collision-crafted SHA-1 files (object ids are computed without collision detection), files outside the repository reached other than through a tracked symlink, the network and the clock. A step that generates files the repository does not ignore changes the tree of the next run, so ignore generated output (or remove it between runs), and keep ignored inputs the same between the two runs yourself. Time limits are outside the claim: a step that timed out is not comparable, so it is a `DIFF`, never `SAME`, and compare prints a note that says so; a parallel run may pass where the serial one timed out only because it is faster, or time out where the serial one passed because its shards spend one budget and, with fewer jobs than go test runs packages at once, run one after another. go test's own default limit of 10 minutes per package binary is outside the claim too: a cut package whose tests together take longer fails in the serial run and may pass cut, and compare shows that as a test `DIFF`. Tests that modify the module tree while they run (write, edit or remove a file the tree covers, a generated `_test.go` included) are outside the claim: shards compile packages at different moments, so they can see another version of the tree than the serial run did. Each run hashes the tree again when its steps end (re-reading only the files whose size, times, inode or mode changed, or that were modified within 2 seconds of the first hash) and records it as `end_tree`, or as `unhashable: <reason>` when it cannot be hashed; compare prints `DIFF` on the `run` row with `could not be hashed when its steps ended` for the latter, and when it differs from the start, compare prints `DIFF` on the `run` row with `the tree changed during run <name>`, in both cases whatever `--allow-different-tree` says. A step that generates ignored Go files one by one (`*.pb.go`, `*_mock.go`) therefore marks the first run on a tree without them this way: generate them once before the reference run, or write them into an ignored folder. A step that was cancelled or skipped because the run stopped proves nothing and is a `DIFF`; one skipped because a need failed on both sides is `SAME`.
4. Break one step on purpose (an environment variable a step tests, or an edited file), run both again and check that `vtc compare` reports the same failure on both sides, and that comparing a passing run with the broken one prints `DIFF` for that step.
5. A `DIFF` on a passing tree means two steps interfere: add a `lock` for the resource they share, or a `needs` for the order they rely on, and repeat.

`vtc report` on both runs shows the total wall time against the sum of step walls: the ratio is how much parallelism the gate got.

**Proving a split step.**

A split step is one row of `vtc compare`, whatever the number of shards on each side, and it is `SAME` only when all hold:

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

This is the proof that splitting dropped and doubled nothing on the tree it ran on, for every package that ran on both sides. A package go test replayed from its cache is named on the row (`2 packages replayed from go's test cache in <run> (…): for them this agreement is a replay of an earlier run, not a run, so prove with -count=1`): for it the agreement only repeats an earlier result. `vtc verify` makes the same promise before anything runs: it lists every package and every top-level test again and checks that each falls in exactly one shard (for example that `-run '^(TestFoo)$'` does not also catch `TestFooBar`). Run `vtc verify` in the pre-push hook, and the serial reference with `vtc compare` whenever the shards change shape: after a big move of times, a new package, or a change of `target`.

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

`mise run check` runs gofmt, the typed govet analyzers through `vxlint`, the lint config drift check, `vlint`, `vxlint` with the golangci config, the race tests and Semgrep on new findings; lefthook runs it before every push. The core tests use a fake runner and a fake clock and never wait on a sleep. Requirements and code rules: [CONTRIBUTING.md](CONTRIBUTING.md).

<a id="security"></a>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/section-security-dark.svg">
  <img src="docs/assets/section-security-light.svg" alt="Security" width="100%">
</picture>

vtc runs the commands of `vtc.yml` through `sh -c`, with the environment of the shell that started it. Treat the file like a script and run only files you trust. Planning a split step runs `go list` and parses `_test.go` files; only when a test file cannot be parsed does it fall back to `go test -list`, which compiles that package's test binary and runs it, so its `init` functions and `TestMain` run during planning. Keep secrets out of commands and step definitions: commands are recorded as written, and the values of a step's `env` are not copied into the run record. vtc has no telemetry and connects only where you configure it to: the [OpenTelemetry](#opentelemetry) export when an `OTEL_EXPORTER_OTLP_*` endpoint is set, and the vxtest engine's OTLP export and remote cache (`VXTEST_REMOTE`); `tools/no-network.sh` keeps every other linked package off the network. What vtc reads, writes, runs and sends is in [docs/threat-model.md](docs/threat-model.md), and the evidence a security review can check is in [docs/trust.md](docs/trust.md). To report a vulnerability, see [SECURITY.md](SECURITY.md).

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

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE). The binary links the Go standard library (BSD-3-Clause), the vxtest engine of [vxc](https://github.com/versatile-sh/vxc) (MIT, with code derived from Go's `test2json` and `cmd/link`, BSD-3-Clause), `go.yaml.in/yaml/v3` (MIT and Apache-2.0), `github.com/zeebo/xxh3` (BSD-2-Clause) and `golang.org/x/mod` and `golang.org/x/sys` (BSD-3-Clause). No linked code is copyleft; `tools/licence-check.sh` checks it on every change. Governance, support and the draft trademark policy: [GOVERNANCE.md](GOVERNANCE.md), [SUPPORT.md](SUPPORT.md), [TRADEMARKS.md](TRADEMARKS.md).
