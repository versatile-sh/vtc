# Contributing

## Requirements

[mise](https://mise.jdx.dev) installs the pinned toolchain from `mise.toml`: Go, golangci-lint (which `vxlint` delegates to for the linters it lacks), `vlint` and revive. `vxlint` is built on first use from the vxc commit pinned in `VXLINT_REV` (`mise.toml`) by `tools/vxlint.sh` and cached under `~/.cache/vtc/vxlint`. Semgrep runs from `PATH`.

By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

```sh
mise install
lefthook install
```

## The check

```sh
mise run check
```

It runs gofmt, the typed govet analyzers through `vxlint`, the generated golangci config drift check, `vlint` with every analyzer, `vxlint` with the golangci config (`.config/lint/.golangci.yml`), the race tests and Semgrep on new findings. lefthook runs it before every push. Repository rules for golangci-lint go in `.config/lint/golangci.local.yml`; regenerate the config with `vlint golangci`.

## Layout

Dependencies point inward: adapters import `port`, `schema`, `core` and the standalone libraries (`internal/balance`, `internal/split/...`); `core` imports only `port`, `schema` and other `core` packages; the libraries import nothing of vtc but each other; `app` is the only package that sees everything.

The adapter and helper folders sit under `internal/`; `app/`, `core/`, `port/`, `schema/` and `cmd/` stay at the root, as the go-lint layout asks.

| Folder | Role |
|---|---|
| `schema/` | `report.json`: the run record every layer shares |
| `port/` | What the core needs from outside: `StepSource`, `Executor`, `Splitter`, `Selector`, `ConfigFormat`, `Reporter`, `Store`, `Repo`, `Clock`, and the plain types they speak (`Step`, `Gate`, `Outcome`, `SplitPlan`, `Selection`, `Changes`) |
| `core/plan` | Validation, topological waves, the serial order, the gate `env` merge. Pure |
| `core/shard` | Expands split steps into shards (ids, inheritance, needs fan-in) or into their unsplit form. Pure |
| `core/sched` | The scheduler: jobs, needs, locks, cancellation. Pure: the runner and the clock are injected |
| `core/compare` | The parity verdict of two runs, test by test for a split step. Pure |
| `core/affect` | Globs, the `always` list, the order of the selection rules, trust, needs and the narrowed gate. Pure: selectors are asked through a callback |
| `core/shadow` | The shadow verdict of a selected run against a full run, the rerun confirmation, and the streaks of the ledger. Pure |
| `internal/balance/` | Packs units with estimated costs into shards that finish together, and checks a split is complete. Standalone library |
| `internal/split/gotest` | Lists Go packages and tests, plans balanced `go test` shards, reads test times, and maps changed files to the packages they reach through `go list -deps -test`. Standalone library |
| `internal/config/yamlfile` | `ConfigFormat`: read, write and start `vtc.yml` into one model |
| `internal/source/mise` | `StepSource` over `mise tasks info` |
| `internal/splitter/gotest` | `Splitter` over `internal/split/gotest` and the go tool |
| `internal/selector/gotest` | `Selector` over `internal/split/gotest` and the go tool |
| `internal/exec/local` | `Executor` on this machine: `sh -c`, process groups, rusage |
| `internal/report/text`, `internal/report/json` | `Reporter`s, and the live start and end lines |
| `core/cache` | The ingredients and digest of an inputs hash. Pure |
| `internal/fingerprint/` | Hashes what a step reads from the disk: input globs, the inherited environment, a step definition |
| `internal/store/fs` | `Store` under `.vtc/runs`, unit times under `.vtc/times`, the shadow ledger `.vtc/shadow/ledger.jsonl` |
| `internal/gitrepo/` | `Repo` through the git command line, including the files changed since a merge base and the default branch |
| `app/` | The command table and its help, flag parsing, the registry of adapters, the exit codes |
| `cmd/vtc/` | `main`, the `vtc` command |

## Extending vtc

Every adapter is one entry of the registry in `app/registry.go`; the core never changes for a new one.

### A step source

A source turns a foreign task definition (make, just, npm scripts, a CI file) into a gate.

1. Create a folder named for the runner, for example `internal/source/just/`, with a type that implements `port.StepSource`: `Gate(ctx, root, arg string, opts port.SourceOptions) (port.Gate, error)`. `root` is the project root, `arg` is what follows the colon in `--from just:<arg>`, and `opts` carries `--expand` and `--independent`: honour them if your runner nests tasks, or refuse a non-empty value with a `fix:`.
2. Return steps in file order, `Dir` relative to `root`, ids made of letters, digits, `.`, `_`, `:` and `-`. Return an error wrapping `port.ErrNotFound` for a missing task and `port.ErrInvalid`, with a `fix:`, for a construct you do not translate.
3. Put the external call behind a function field so tests read a recorded fixture from `testdata/`, as `internal/source/mise` does.
4. Register it: `Sources: map[string]port.StepSource{"mise": mise.Source{}, "just": just.Source{}}`. `vtc init --from just:check` now works.

### An executor

An executor runs one step somewhere: this machine, a container, a remote runner.

1. Implement `port.Executor`: `Execute(ctx, port.Invocation) port.Outcome`. Run `inv.Step.Run` in order and stop at the first failure; write all output to `inv.Log`; set `TMPDIR` to `inv.TmpDir`, and `VTC_RESULTS` to `inv.Results` when it is set (a split step's commands write their results there); honour `inv.Step.Timeout` and `ctx` cancellation by stopping everything the step started, then report `timed-out` or `cancelled`. With `inv.Gentle`, interrupt first and kill what is still running a few seconds later, or as soon as `inv.Kill` closes. Run in `inv.Dir`, which is already the worktree for an isolated step.
2. Fill `UserCPU`, `SystemCPU` and `PeakRSSKiB` when the platform can measure them, and `Signal` when a signal ended a failed command; leave them zero otherwise.
3. Register it under a name in `Executors`; `vtc run --executor <name>` selects it.

### A splitter

A runner that can run a chosen part of a suite (files, classes, packages, test binaries) and writes JUnit XML needs no code: `split: {by: spec}` shards it from `vtc.yml` ([README](README.md#spec-files)). To add one to [docs/spec-runners.md](docs/spec-runners.md), run its step in CI and add its real JUnit files to `internal/split/spec/testdata/junit`. Write a splitter when the unit must be smaller than that part, or when the runner's own listing or results say more than JUnit does.

A splitter cuts one step into shards that finish together and reads back what each shard ran: pytest by file, jest by test file, cargo nextest by binary. `internal/splitter/gotest` is the reference.

1. Create `internal/splitter/<name>/` with a type that implements `port.Splitter`, and keep the planning logic in a standalone library beside it (as `internal/split/gotest` is) so it can be tested without vtc. Reuse `balance.Split` to pack units by cost and `balance.Verify` or `balance.Problem` to prove completeness.
2. `Whole(step)`: validate `step.Split.Options` (refuse an unknown option with a `fix:` wrapping `port.ErrInvalid`), check that `step.Run` is what the options describe, and return the unsplit command. `vtc run --serial` runs it, so it is the reference.
3. `Plan(ctx, req)`: list the units under `req.Root`/`req.Step.Dir`, pack them by `req.Times` (keys are yours, written by `Read`), return one `port.Shard` per command with its estimate. With no times, spread by count over `req.Fallback` shards and return `Balanced: false` with a `Note`. The same inputs must give the same plan.
4. Every command you return, unsplit or shard, writes its machine-readable results to `"$VTC_RESULTS"` with a plain redirect or the tool's own report flag, never a pipe (`sh` has no `pipefail`, so a pipe would hide the exit status).
5. `Read(results, log)`: parse that file; write a readable text of it to `log` when `log` is not nil; return the time of each unit (summed by vtc across the shards of a run, then merged into `.vtc/times/<step>.json`) and the result of each test (`pass`, `fail`, `skip`), named the same way on every run so `vtc compare` can match them.
6. `Verify(ctx, req)`: plan, then list the units again and fail, wrapping `balance.ErrIncomplete`, when one is in no shard, in two, or was never listed.
7. Put the external calls behind an injected runner and test with recorded output, as `internal/splitter/gotest` does. Register it: `Splitters: map[string]port.Splitter{"gotest": …, "pytest": …}`. `split: {by: pytest}` now works.

### A selector

A selector maps changed files to the units of a step they reach: pytest by test module, jest by its dependency graph, a monorepo tool by project. `internal/selector/gotest` is the reference.

1. Create `internal/selector/<name>/` with a type that implements `port.Selector`: `Select(ctx, port.SelectRequest) (port.Selection, error)`. `req.Changed` are paths relative to `req.Root` (only those matching the step's `inputs` when it has them); the step runs in `req.Root`/`req.Step.Dir`.
2. Answer `All` with a `Reason` whenever you cannot be sure: a file you cannot map, a manifest or lockfile, a tool error. Never narrow on a failure. Answer no `Units` only when the change provably reaches none.
3. Name units the way the splitter of the same name names its units, so `vtc run --affected` and `--filter` can plan the shards of a split step over them (`port.SplitRequest.Only`). On a step split by another splitter, the step runs whole.
4. Return an error only for a configuration that breaks a rule (an unknown option), wrapping `port.ErrInvalid` with a `fix:`.
5. Keep the mapping in a standalone library and put external calls behind an injected runner, tested with recorded output (`internal/split/gotest/testdata/deps.json` holds a `go list -deps -test -json` stream with `ROOT` for the module folder). Register it: `Selectors: map[string]port.Selector{"gotest": …, "pytest": …}`. `select: pytest` now works.

A selection is never trusted on its word: document that a new selector starts in shadow, and test its widening cases first.

### A reporter

1. Implement `port.Reporter`: `Run`, `Plan` and `Compare`, each writing to the given writer.
2. Register it in `Reporters`. `--json` selects `json`; the default is `text`.

## Code rules

- No inline comments. Every exported symbol has a doc comment of at most two lines; nothing else is a comment. `vlint` enforces it.
- No wall-clock reads and no environment reads outside `app/` and tests: take a `port.Clock` or a value.
- Tests run with `-race`, assert what a user can observe, and never synchronise with sleeps: core tests use a fake runner and a fake clock.
- A test never skips silently.

## Pull requests

One concern per commit, each commit building. Open the pull request against `main` from a feature branch; it is merged with a merge commit after the check is green. Never push to `main`.

## Outside contributors

The maintainers listed in [CODEOWNERS](.github/CODEOWNERS) merge their own pull requests once `mise run check` is green and the change is proven; they do not review each other, and they use the short [template](.github/PULL_REQUEST_TEMPLATE.md). Everyone else follows these rules.

1. **Issue first.** Open an issue ([performance claim](.github/ISSUE_TEMPLATE/perf-claim.yml), bug or feature) and wait until a maintainer labels it `status: ready`. A pull request for an issue that is not `status: ready` is closed with a pointer back to the issue. Typo and docs-only fixes are exempt.
2. **Open the pull request** with the [outside template](.github/PULL_REQUEST_TEMPLATE/outside.md): add `?template=outside.md` to the compare URL. The `contributor-gate` check reads the body and fails when the `Closes #N` line, a section, a filled Performance block on a `perf` title or the AI disclosure is missing, when it has more than two commits, or when the issue is not `status: ready`.
3. **Evidence.** The pull request states:
   - the intention: the problem, for whom, and what the change guarantees;
   - how the change was found: where you looked, why you looked there, the decision and the alternatives you rejected, with the numbers that rejected them;
   - proof: a test that fails before and passes after, and output identical to before except where intended. A change to what a run decides also shows `vtc run --serial --label reference` followed by `vtc compare` agreeing with the parallel run;
   - an independent review done before opening, with its findings.
   A performance claim also carries the exact command and corpus, the machine, at least 10 runs on both sides, and wall time, CPU and peak memory before and after (with benchstat output when the claim is on a Go benchmark), plus the peers compared when the claim is against another tool. A speedup that raises memory is not accepted unless the issue says so.
4. **Review.** A maintainer reviews before merge, and every comment is acted on or answered. A pull request without proof, or without a reply for 14 days after a maintainer asked for one, is closed; it can be reopened when the proof is there.

### What needs an accepted issue first

Anything outside the table below changes through a normal pull request that follows the rules above. These areas change only when an accepted issue (`status: ready`) names them and says why; the `contributor-gate` check warns when a pull request touches one:

| Area | Why it is protected |
| --- | --- |
| `mise.toml` | The pinned toolchain, the vxlint revision and the check command |
| `.config/lint/` | The golangci and revive configs, generated by go-lint; they change through go-lint and its drift check |
| `vtc.yml` | The gate this repository runs on itself |
| `docs/vtc.schema.json` | The published configuration schema |
| `tools/bench/fixtures.sh` | Pinned commits of the benchmark corpora; the shard-bench workflow pins the same commits |
| `LICENSE` | The licence text |
| `.github/` and `tools/` | Workflows, templates and ownership, and the gate scripts |

### AI assistance

Disclose any AI assistance in the pull request: the tool, which parts, and that you verified every line. You are responsible for everything you submit. The Intention and How this was found sections are written by you, not by a model; AI text anywhere else is marked as a quote block. A pull request that reads as autonomous or unreviewed AI output is closed, and repeated cases lose the right to contribute. Maintainer replies follow the shared [saved replies](https://github.com/versatile-sh/.github/blob/main/SAVED_REPLIES.md).

### Checks on the gate

`mise run pr-body:test` runs the tests of `tools/pr-body-check.sh`, the script behind the `contributor-gate` check.

## Licence

vtc is published under the MIT License. By submitting a contribution you agree that it is licensed under the same terms. No contributor licence agreement is required.

## Security

Do not open a public issue for a vulnerability; follow [SECURITY.md](SECURITY.md).

## Releases

Each release has an entry in [CHANGELOG.md](CHANGELOG.md) and an annotated tag `vX.Y.Z` on `main`. The release workflow builds and attests its assets; the steps are in [GOVERNANCE.md](GOVERNANCE.md#releases).
