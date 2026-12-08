# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org).

## [Unreleased]

### Added

- `shinsoku run --cpus <n>` and `--mem <size>`, opt in (default: no budget, tasks start as before): a task starts only when the cores and peak memory it used in the last five passed runs (p75) fit the budget the running tasks leave; a task with no record counts as 1 core and no memory; one above the budget runs alone; the jobs limit still applies and no ready task waits behind more than twice the jobs limit starts.
- `shinsoku.yml` (version 1): gates of steps with `run` (one command or a list), `needs`, `locks`, `env`, `dir` and `timeout`; unknown keys, duplicate ids, unknown needs and cycles are rejected at load with the file, the step and the fix.
- `shinsoku init`: writes `shinsoku.yml` from a mise task (`--from mise:<task>`, each top-level `run` entry becomes a step chained in file order, task entries are expanded to their leaf commands, `depends` become `needs`, `set -e` keeps mise's errexit for commands with `;` or a newline), or a commented starter file; writes `.shinsoku/.gitignore` and never edits the project's `.gitignore`.
- `shinsoku plan`: the plan of a run: the steps in waves with needs and locks, the shards of every split step and the selection.
- `shinsoku run`: parallel by default (`--jobs`), `--serial` for the reference run, `--label`; keeps going after a failure, skips the dependents of a failed step, never runs two holders of a lock together; a `TMPDIR` per step outside the project; the process group of a step is killed when it ends, times out or is cancelled.
- A run record per run under `.shinsoku/runs/`: `report.json` (schema 1, with wall time, CPU time and peak memory from `wait4`) and one log per step; a run folder is never overwritten.
- `shinsoku report`: steps by wall time, failures with the end of their logs, total wall against the sum of step walls.
- `shinsoku compare`: `SAME` or `DIFF` per step and an exit code, the parity proof between a serial and a parallel run.
- `--json` on `plan`, `run`, `report` and `compare`.
- Split steps: `split: {by, target | shards, options}` shards a step at plan time into `<id>#01` … `<id>#NN`, which inherit the step and fan in for every step that needs it; the `Splitter` port with the `gotest` splitter (packages packed whole by recorded time, slow packages cut by top-level test); `shinsoku plan` shows each shard's estimate and the balance, and says `UNBALANCED` while no time is recorded.
- Unit times recorded after every passing split step in `.shinsoku/times/<step id>.json` from the `go test -json` stream each command writes to `$SHINSOKU_RESULTS`; the stream is kept beside the step log, and its text written into the log.
- `shinsoku run --serial` runs a split step unsplit; `shinsoku compare` compares a split step as one row, by outcome and by the set and result of every test, naming each test dropped, doubled or changed.
- `shinsoku verify`: checks without running anything that every split step runs each package and test exactly once; exit 1 when one is dropped or doubled.
- `shinsoku init --expand <task>,…|all` gives one step per command of a nested task, chained in file order; `--independent` drops the chain.
- `isolate: worktree` runs a step in a fresh detached git worktree of `HEAD`, outside the project, removed when it passes or the run is cancelled and kept when it fails; refused outside git or on a dirty tree unless `--allow-dirty`.
- `balance` and `split/gotest`: standalone libraries that pack units into shards that finish together and plan `go test` shards with a completeness check.
- A split step is planned when it becomes ready, in the directory or worktree its shards run in, with its merged `env`; a `-skip` bucket per package cut by test and a last shard that lists the packages again at run time run what the plan did not see; a check after the shards fails the step as `<id>#check` on a missing or doubled package or test.
- The gotest splitter: `-count=1` required unless `allow-cached: true`; `-bench`, `-fuzz`, `-failfast` and `-skip` refused; a `command` template with `{flags}` and `{packages}` for wrappers; listing errors end with the last lines of stderr.
- A gate-level `env`, under each step's `env`.
- `shinsoku compare` checks the run first (cancelled or incomplete, gate, head, tree hash; `--allow-different-tree` accepts another tree with a note), refuses cancelled, timed-out and stopped steps, and compares split steps by unsplit command and package result.
- `report.json` records the tree hash, the steps skipped by a stop and the unsplit command of each shard.
- `shinsoku run --keep-tmp`.
- The gotest splitter keeps packages whole unless `tests: true`; `shinsoku plan` names packages over the target and packages never measured, and says when tests run in separate processes and when timeouts apply per shard.
- Refused flags are refused in every spelling (`-test.x`, in `command`, in `GOFLAGS` of the step env and of `go env`), with the flags that write one output file; long shard commands run from script files and patterns have a byte budget.
- `shinsoku compare` needs proof of the same files: a dirty mismatch, a tree that could not be hashed and runs outside git are a `DIFF` unless `--allow-different-tree`; repositories without a commit, nested repositories and submodules are hashed.
- `shinsoku init --from mise` refuses a `run` that starts with `#!`; an isolated step of a project in a subdirectory runs in that subdirectory of its worktree; times are recorded after the completeness check.
- `shinsoku run --affected --base <rev>` (alias `--since <rev>`): runs only the steps, and the packages of a split step, that the files changed since the merge base of `<rev>` and `HEAD` reach (committed, staged, unstaged and untracked; a rename counts both paths). The others are recorded with the new status `unaffected` and the rule as the reason, listed apart and never counted as passed; a run where nothing is affected exits 0, says `NOTHING AFFECTED` and has the run status `unaffected`. `--force-selection` narrows untrusted steps too and is recorded.
- How a step knows what reaches it, in order: a gate-level `always` list (with `shinsoku.yml`, the mise files, `.tool-versions`, make, just and Task files always in it), then `inputs` globs on the step (`**`, `!`, last match wins; no `inputs` and no `select` means always affected), then a `select` selector. Unknown changes, such as a missing merge base, affect every step. A step that a running step needs runs.
- The `Selector` port and the `gotest` selector: the reverse closure of `go list -deps -test -json`, with embedded files and `testdata` mapped to their package; `go.mod`, `go.sum`, `go.work`, `vendor/`, an unmappable file or a listing error answer "all". On a step split by `gotest`, the shards are planned again over the reached packages.
- `shinsoku plan --since <rev>`: each step's decision and the rule that took it, and what made every step affected; `report.json` gets a `selection` block with the changed files count and hash.
- `shinsoku shadow --since <rev>`: runs the selection and the full gate on the same tree (refused, with nothing written, when the runs saw different heads or trees; identical steps reused, or all run again with `--independent-full`), compares them step by step, package by package and test by test (`agree`, `miss`, `differ`; `unproven` when a side was cancelled, timed out, stopped or left no results), reruns a disagreement once on both sides (`--confirm`, default on; one that does not come back is `flaky`), and appends one line with the tree hash to `.shinsoku/shadow/ledger.jsonl`. `shinsoku shadow status`: per step, the agreements in a row since the last miss (counted only when the selection narrowed or skipped the step, once per tree and change), the totals, the misses, the flaky lines and the time saved.
- A narrowed split stays complete over the selected packages: its last shard lists only them, and its completeness check judges against them and fails on a package outside them that ran.
- `trust: {agreements: N}` on a gate: `shinsoku run --since` narrows a step only once its shadow streak reaches `N`, and otherwise runs it in full and says why. Without `trust`, a selection is never trusted.
- Split steps are validated (flags, `GOFLAGS`, the `run` they must match) on the whole gate before a selection is made, so a refused flag on a step the change does not reach still fails `run`, `plan` and `shadow --since`.
- `select: gotest` on a step split by `gotest` refuses `packages` or `flags` that differ from the split's, so the selection lists the same packages, built the same way, as the shards it narrows.
- `shinsoku shadow` proves the same files with the same rule as `shinsoku compare` (head, tree hash and dirty flag), and an agreement of a split that accepts cached results (`allow-cached` without `-count=1`) is `unproven`.
- `shinsoku compare` with no run compares the newest serial run with the newest parallel run that selected nothing; with one run, that run with the newest other run.


### Removed

- The task runner, now in versatile-sh/shinsoku: the result cache and its trust ledger, `shinsoku cache status` and `clear`, `outputs`, the remote cache, `shinsoku graph` and `run --graph`, `shinsoku watch`, `shinsoku prune`, the terminal view and `--ui`, positional step names on `run` and `--only`, `--continue`, `--fail-fast`, `--output-logs`, `--summarize`, `--force`, `--no-cache`, `run --dry`, `shinsoku init --format`, and `shinsoku.json`.
- The configuration keys `ui`, `cache`, `tools`, `outputs` and a step's `cache`: they are refused with a message that says they belong to the task runner. A run record that holds the status `cached` is refused by `shinsoku compare` with a request to rerun it.

### Changed

- vtc is the test orchestrator; the task runner moved to versatile-sh/shinsoku. `shinsoku run` takes no step name and always keeps going after a failure; `shinsoku plan` is its own command, no longer an alias of `run --dry`.
- The project is named `shinsoku`: module `github.com/versatile-sh/shinsoku`, command `cmd/shinsoku`, configuration `shinsoku.yml`, records under `.shinsoku/`, scratch folders under `shinsoku/`, results variable `SHINSOKU_RESULTS`.
- `--help` exits 0 and prints to standard output; a usage error prints one line and the command's help hint.
- `plan` and `run` print `<gate>: N steps` without the word `gate`.

### Fixed

- Selecting steps dropped the gate's `always` list and `trust`, so `shinsoku run --since` after `--only` lost them.
- The gotest splitter accepts only flags it knows to be safe when the package list is divided, in `flags`, in `command` and in every `GOFLAGS` (split by go's quoting rules); unknown flags, words that are not flags, shell characters, `-args` and `-c` are refused before anything runs, and a test fails when `go help` documents a flag the table has not decided. The same check guards the selector's listing, `ls --packages` and `--filter`.
- A split step whose patterns match no package runs its unsplit command, so it fails as the serial run does; its `timeout:` is one deadline for all its shards, also when a selection or `--filter` narrows it; `go env GOFLAGS` is read in the project directory; times are recorded only when every shard and the completeness check passed; the remainder shard's here-document marker never equals a package.
- The tree hash sees files marked skip-worktree or assume-unchanged and the targets of symlinks outside the repository, and writes no object into `.git/objects`; `report.json` records an `inputs` hash of the go toolchain, the go env keys that change results and the env of every step of the gate (the whole gate, so a selection and the full run hash the same), and `shinsoku compare` and `shinsoku shadow` refuse runs whose hashes differ.
- `report.json` is written when a run starts; `shinsoku report` and `shinsoku compare` say a run did not finish; on Linux a step's process dies with a killed shinsoku.
