# Contributing

## Requirements

[mise](https://mise.jdx.dev) installs the pinned toolchain from `mise.toml`: Go, golangci-lint, `vlint` and revive. Semgrep runs from `PATH`.

```sh
mise install
lefthook install
```

## The check

```sh
mise run check
```

It runs gofmt, `go vet`, the generated golangci config drift check, `vlint` with every analyzer, golangci-lint, the race tests and Semgrep on new findings. lefthook runs it before every push. Repository rules for golangci-lint go in `lint/golangci.local.yml`; regenerate the config with `vlint golangci`.

## Layout

Dependencies point inward: adapters import `port`, `schema` and `core`; `core` imports only `port` and `schema`; `app` is the only package that sees everything.

| Folder | Role |
|---|---|
| `schema/` | `report.json`: the run record every layer shares |
| `port/` | What the core needs from outside: `StepSource`, `Executor`, `Reporter`, `Store`, `Repo`, `Clock`, and the plain types they speak (`Step`, `Gate`, `Outcome`) |
| `core/plan` | Validation, topological waves, the serial order, `--only` selection. Pure |
| `core/sched` | The scheduler: jobs, needs, locks, fail-fast, cancellation. Pure: the runner and the clock are injected |
| `core/compare` | The parity verdict of two runs. Pure |
| `gatefile/` | Reads and writes `gate.yml` |
| `source/mise` | `StepSource` over `mise tasks info` |
| `exec/local` | `Executor` on this machine: `sh -c`, process groups, rusage |
| `report/text`, `report/json` | `Reporter`s, and the live start and end lines |
| `store/fs` | `Store` under `.gate/runs` |
| `gitrepo/` | `Repo` through the git command line |
| `app/` | Flags, the registry of adapters, the exit codes |
| `cmd/gate/` | `main` |

## Extending gate

Every adapter is one entry of the registry in `app/registry.go`; the core never changes for a new one.

### A step source

A source turns a foreign task runner (make, just, npm scripts, a CI file) into a gate.

1. Create a folder named for the runner, for example `source/just/`, with a type that implements `port.StepSource`: `Gate(ctx, root, arg string) (port.Gate, error)`. `root` is the project root, `arg` is what follows the colon in `--from just:<arg>`.
2. Return steps in file order, `Dir` relative to `root`, ids made of letters, digits, `.`, `_`, `:` and `-`. Return an error wrapping `port.ErrNotFound` for a missing task and `port.ErrInvalid`, with a `fix:`, for a construct you do not translate.
3. Put the external call behind a function field so tests read a recorded fixture from `testdata/`, as `source/mise` does.
4. Register it: `Sources: map[string]port.StepSource{"mise": mise.Source{}, "just": just.Source{}}`. `gate init --from just:check` now works.

### An executor

An executor runs one step somewhere: this machine, a container, a remote runner.

1. Implement `port.Executor`: `Execute(ctx, port.Invocation) port.Outcome`. Run `inv.Step.Run` in order and stop at the first failure; write all output to `inv.Log`; set `TMPDIR` to `inv.TmpDir`; honour `inv.Step.Timeout` and `ctx` cancellation by stopping everything the step started, then report `timed-out` or `cancelled`.
2. Fill `UserCPU`, `SystemCPU` and `PeakRSSKiB` when the platform can measure them; leave them zero otherwise.
3. Register it under a name in `Executors`; `gate run --executor <name>` selects it.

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

## Releases

Each release has an entry in [CHANGELOG.md](CHANGELOG.md) and an annotated tag `vX.Y.Z` on `main`.
