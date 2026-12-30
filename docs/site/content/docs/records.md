---
title: "Run records and profiling"
seoTitle: "Find your slowest and flaky tests · vtc"
description: "Every run leaves a record on disk. history, times, explain and flaky read it to show which tests are slow, which fail at random and why."
updated: "2026-12-29"
---

## Inspecting

`history`, `times`, `explain` and `flaky` read the records a run already left; nothing new is stored.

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

## Profiling for agents

One command gives an agent, or a person, what it needs to speed up a test suite:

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

## Failure-first order

When a run is red, the first failure should arrive early. With more ready steps and shards than jobs, vtc starts first the ones that failed in the newest run records of the gate (the last 10 runs of the gate, the newest weighing most): a step or a shard of a step that failed, and a shard whose command names a Go package that failed. Everything else keeps its plan order, so with no failure on record, with `--serial`, with `--failure-first=false` or with `failure-first: false` in the file a run starts exactly as before. The order is a function of the records alone: the same history starts the same order. It only orders: needs and locks still hold, every step still runs, the report lists the steps in plan order, and `vtc compare` against the serial reference stays `SAME`. It does not reorder the packages inside one `go test` shard, and it adds nothing to a CI shard (`test --shard`). `vtc spec plan` takes the same switch for the specs inside a shard, from the merged times ([Split steps](/docs/spec-runners)).

The time to first failure is reported with every failing run: the end of the first step or shard that failed, in the summary line (`FAILED in 12s, first failure at 3.2s in test#02`), in `vtc report`, in the run record (`first_failure`, `order`) and in `vtc times` (one line per recent failing run, with its order). Compare the lines of two runs of one tree to see what the order bought; the time depends on the machine, so read it as a trend, not a limit.

## The run record, `run.json`

Every `run` (so `profile` and `shadow` too) writes `run.json` beside its `report.json`, and every `test --shard i` writes one in its own folder, `.vtc/runs/<UTC time>-<short commit>-shard<i>-<task>/`. It is the document a dashboard such as [Mitoshi](https://mitoshi.versatile.sh/docs/guides/vtc) reads: one per run, versioned `vtc.run/1` (`vtc schema run` prints its shape), with no command, failure reason, log path or environment value, so it can leave the machine. A project keeps the newest 200 records; `VTC_RUN_RECORDS=<n>` changes the cap and `VTC_RUN_RECORDS=0` writes none. Pruning removes only older `run.json` files, and a shard folder it empties; it never removes a `report.json` or a log. A record that cannot be written prints one warning on stderr and changes nothing else.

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
| `hints` | The findings of [Profiling for agents](/docs/records) on the run's own results, without history: `kind`, `subject`, `impact_ms`, `detail` |
| `order`, `first_failure` | `failure-first` when the run started its ready steps by history (absent for plan order); the first step or shard that failed, `{id, at_ms}` since the run started (absent when nothing failed) |

## OpenTelemetry

With `OTEL_EXPORTER_OTLP_ENDPOINT` set, every `run` and `test --shard` also sends its run record to an OpenTelemetry collector as OTLP/HTTP JSON (`<endpoint>/v1/traces` and `<endpoint>/v1/metrics`), built with the Go standard library: no SDK, no new dependency. It is off by default and costs one variable lookup when off.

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

## Trace

`vtc --trace <file> <command> ...`, or `VTC_TRACE=<file>` in the environment, records where one command spends its time. It is off by default and costs nothing when off: no file, and no allocation on the path of a step. The flag goes before the command; it wins over the variable. vtc removes `VTC_TRACE` from the environment it passes on, so no step, input hash or last-pass key sees it, and a child `vtc` (`go-test`, `learn-impact`) is recorded as a spawn of its parent, not traced itself. The file is opened for appending, so the commands of one CI job (`plan`, `test`, `inputs`) can share it; every line carries its `pid`. At the end the command prints three lines on standard error: the totals, the five longest spans by wall and by CPU, and the spawns per command (count, wall, CPU).

Each line is one JSON object with `"v": 1` and a `kind`. Times are microseconds from the start of the process (`start_us`, `end_us`, `wall_us`), on a monotonic clock. `parent` is the `id` of the enclosing span, `0` for the command itself.

| `kind` | Fields |
|---|---|
| `span` | `id`, `parent`, `phase`, `name`, times, `cpu_us` and `child_cpu_us` (the change in the process's own CPU and in the CPU of the children it reaped while the span was open), `rss_kib` (the process's peak resident memory so far), `attrs` |
| `spawn` | `id`, `parent`, `cmd` (the program, or `sh -c <program>` and `cmd /c <program>` for a script step: the first word after the `NAME=value` assignments or `set` statements, read with the quoting of that shell, and `sh -c` or `cmd /c` alone when that word is not a plain name), `args` (the arguments with secrets hidden, cut at 160 bytes: a script is written as its size; `NAME=value` and `key.name=value` values, header values after `-H`/`--header`, `user:password` after `-u`/`--user`, request bodies after `-d`/`--data*`/`--json`/`--form`, an attached `-p` password, values of flags named like a token, password, pass, key or secret, URL user info and URL query parameters named like those become `[redacted]`), times, `user_us`, `sys_us`, `cpu_us` and `rss_kib` of that child from `wait4`, `exit` (`-1` when it never started or was killed), `error` when it could not start, `detached` when vtc does not wait for it |
| `file` | `parent`, `op` (`read` or `write`), `path`, `bytes` (its size after the operation, `-1` when missing), `at_us` |
| `run` | The last line of a process: `pid`, `ppid`, `command`, `goos`, `start_unix_ms`, `wall_us`, `cpu_us`, `child_cpu_us`, `rss_kib`, `child_rss_kib` (the largest reaped child), `attrs` with `gomaxprocs`, `numcpu` and, by command, `jobs`, `host_cpus` or `workers` |

The phases: `config` (reading `vtc.yml`, the CI task), `validate` (split steps), `select` (`narrow`, `filter`, `last-pass-snapshot`, `since-last-pass`, `affected`), `git` (`head`, `end-head`, `default-base`), `goenv` (`go env -json`, `attrs.cache` is `hit` or `miss`), `inputs` (`hash`, `collect`, `digest`), `isolation`, `execute`, `schedule`, `split-plan` (planning one split step, which runs `go list`), `step` (one step or shard; `attrs` has `status`, `exit` and its CPU and peak memory), `split-check`, `report` (`times`, `write`, `stream`), `record` (the last-pass record); for `plan --shards`: `times`, `golist`, `scan`, `plan` (`build`, `write`, `read`); for `test --shard`: `shard`, `lane` (one worker; `attrs.lane`) and `step`; for `go-test`: `golist`, `build`, `test2json`, `run`. Span CPU and memory are process-wide: spans that run at the same time (the input hash and the git head, the lanes of a shard) share them, so read a spawn's own numbers for what one child cost. `go test` compiles and runs in one child, so its build time is inside the `step` spawn. New phases and fields may be added within `"v": 1`; a renamed or removed field raises `v`.
