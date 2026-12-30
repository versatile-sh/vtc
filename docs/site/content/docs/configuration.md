---
title: "Configuration"
seoTitle: "vtc.yml reference: every key · vtc"
description: "Every key of vtc.yml, the file where vtc reads its steps, splits and budgets, with examples and the way to write it from a mise task."
updated: "2026-12-29"
---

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

## Editor support and `config check`

[`docs/vtc.schema.json`](https://github.com/versatile-sh/vtc/blob/main/docs/vtc.schema.json) is the JSON Schema of `vtc.yml`, generated from the Go types the loader decodes into, with a description for every key and the registered splitters and selectors as the values of `by`. `vtc init` writes its address as the first line of the file, `# yaml-language-server: $schema=https://raw.githubusercontent.com/versatile-sh/vtc/main/docs/vtc.schema.json`, which VS Code with the YAML extension, Neovim and JetBrains editors read for completion, hover and inline errors; add the same line to a file you wrote by hand. `vtc config schema` prints the schema of the build you run. The schema helps while you type and the loader stays the authority: `vtc config check [--json]` loads the file with every rule `run` applies and prints each problem with its file, line, key and fix (unknown keys, a bad duration, a need that is no step, a cycle, a splitter or selector this build does not register); exit 2 when there is one, with the document on stdout and the error line on stderr under `--json`.

## Keys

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
| `gates` | Named gates; each has `steps`, a list run in file order when serial, an optional `env` given to every step under the step's own `env` (the step's value wins), and optionally `always` and `trust` ([Selection](/docs/select-and-trust)) |
| `affected` | Optional, at the top: `false` makes every run take every package of its `go test` steps, as `--all` does ([Selection](/docs/select-and-trust)) |
| `failure-first` | Optional, at the top: `false` starts ready steps and shards in plan order instead of failure-first ([Failure-first order](/docs/records)), and `vtc spec plan` keeps the specs of a shard in path order; `--failure-first` on the command line wins |
| `budget` | Optional, at the top: `{cpus: 8, mem: 4G}` replaces the machine's CPUs and available memory as the run budget; either key alone, `0` turns that limit off, and `--cpus` or `--mem` win over it ([Flags](/docs/commands)). Checked at load |
| `id` | Unique in the gate: letters, digits, `.`, `_`, `:` and `-`. Names the log file |
| `run` | One shell command, or a list run in order that stops at the first failure. Each runs with `sh -c` |
| `needs` | Ids that must pass first. A step whose need failed, timed out or was skipped is recorded as `skipped`, never as passed |
| `locks` | Named exclusive resources: two steps sharing a lock never run at the same time. Use them for a shared cache, a port, a database |
| `env` | Variables added to the inherited environment, over the gate's `env`. They also reach the listing of a split step (`go list`, and `go test -list` when it is the fallback), so a `GOFLAGS=-tags=…` plans the files the shards compile |
| `dir` | Working directory, relative to the project root |
| `timeout` | A Go duration (`90s`, `30m`). At the timeout the whole process group is killed and the step is `timed-out`. For a split step it is one deadline for all its shards, counted from the start of the first one, as in the serial run |
| `isolate` | `worktree`: run the step in a fresh detached git worktree of `HEAD` ([Isolation](/docs/configuration)) |
| `split` | Shard the step ([Split steps](/docs/split-go)): `by` names the splitter, then exactly one of `target` (a duration each shard should take) or `shards` (a fixed count), then the splitter's own options. A key written twice is refused |
| `inputs` | Globs of the files that can change the step's result, relative to the project root ([Selection](/docs/select-and-trust)) |
| `select` | A selector that maps changed files to the step's units: `select: gotest`, or `select: {by: gotest, packages: [...], flags: "..."}`; `select: playwright` on a step split by `playwright`, or `select: playwright-coverage` to follow application source too (see [Playwright across CI machines](/docs/split-playwright)) |

Every step gets its own empty `TMPDIR` outside the project, under `<system temp>/v<uid>`, a folder of mode `0700` that vtc refuses to use when it is a symbolic link, belongs to another user or is open to other users. Most steps get a new folder in every run, `…/t/<4 hex>`, removed when the step ends unless it failed and `--keep-tmp` is set. Only a command that runs nothing but `go test`, itself or through the vxtest engine, gets a folder whose path stays the same from run to run, `…/<4 hex of project and gate>/<slot>`, the same for every such step of the gate, so go test can replay a package whose tests read `$TMPDIR`: a step whose `run` is one plain `go test …` (words and single-quoted words, no other shell syntax, no `-exec` or `-toolexec`), the shards of a split `go test` step (with their quoted `-run` and `-skip` patterns, and those that pack several `go test` commands into one stream), its unsplit run, the unsplit command of `--serial`, and each `go test` of a CI shard (under the `ci` gate). Go keys its cache on the `TMPDIR` value but never on the files under it, so a step whose own command could write there first (any other step) keeps a new folder per run and never replays a result made with other inputs. The slot is `0` for a run alone; while another live run of the same project holds a slot, the next free number is taken. The slot is held by an exclusive lock that every process of the step inherits, so it stays held while any of them lives, even one that outlived a killed vtc; the kernel frees it when the last one exits. A slot is emptied before the step starts (read-only folders a step left, such as go's module cache, are made writable first; a slot that still cannot be emptied is skipped for the next one) and removed when the step ends, unless the step failed and `--keep-tmp` is set: then it stays until the next run of that step empties it. Free, empty slots other than `0` are removed when the run ends. A `TMPDIR` in the step's `env` wins. In CI mode (`vtc test --shard`) a shard that runs as one lane, the default, keeps the `TMPDIR` of the runner: it is its own machine, exactly as in the unsplit run, so nothing is created, set or removed; only `--workers` above 1, where lanes share the machine, uses the short slots. The path is short on purpose, `/tmp/v1000/4b97e2/0`: go's `t.TempDir` appends the test name, and a unix socket path holds about 100 bytes (104 on macOS). On Linux and macOS each command's shell also starts with `PWD` set to the step's directory as vtc names it, and so does every `go list` vtc runs, so a project reached through a symbolic link (macOS's `/var` is one, to `/private/var`) keeps one path in go's cache keys, the trusted skip and the binaries of `plan --build`. When a step ends, and after each command of a `run` list, vtc kills what is left of the step's process group: a server or a watcher started in the background stops with it, so a later command of the same list cannot use it. A process that leaves the group on purpose (`setsid`, a daemon that detaches) is not in the group and is not killed. Ctrl-C kills the process group of every running step. On Linux, when vtc itself is killed (`kill -9`), the kernel kills the process each step command runs as (`Pdeathsig`); a process that command started in turn is not reached that way. Unknown keys, duplicate ids, unknown needs and cycles are rejected at load with a message that names the file, the step and the fix; nothing runs. `#` is reserved for shard ids and refused in an id you write.

A step that writes into the tree (generated code, a formatter that rewrites files, a build that drops artefacts beside the sources) can break another step that reads the tree at the same time. `isolate: worktree` runs such a step in its own `git worktree add --detach` of `HEAD`, outside the project, under `<user cache>/vtc/worktrees/<project>/<run>/<id>`, so no other step sees its files. The worktree is removed when the step passes or the run is cancelled and kept, with its path in the log and in `report.json`, when it fails; remove a kept one with `git worktree remove <path>`. A command that exits 127 in a worktree gets a hint: the file it needs is probably made by a need or untracked. When the project is a subdirectory of its repository, the step runs in the same subdirectory of the worktree.

A worktree holds `HEAD`, not your uncommitted changes, so `vtc run` refuses an isolated step when the project is not a git repository or the tree is dirty. `--allow-dirty` runs `HEAD` anyway; an isolated split step is then planned in a worktree of `HEAD` too, so it plans what it runs. `.vtc` never counts as a change. A fresh worktree also starts without ignored files (`node_modules`, build output): the step must create what it needs.

Use a `lock` instead when two steps share one resource that cannot be copied (a port, a database, a cache directory), or when the step must see your uncommitted changes. Use `isolate` when a step's writes into the tree are the problem.

`vtc init --from mise:<task>` reads `mise tasks info <task> --json`. Each top-level entry of the task's `run` becomes one step, chained in file order as mise runs them (each needs the one before); `vtc init` prints the chain and how to release it, `--independent <entry>|all`. An id is never written with `#`:

- a command becomes a step with that command;
- a `{ task = "x" }` entry becomes the step `x`, whose `run` is the leaf command list of `x`, with nested tasks expanded in place; a nested task with another `dir` or `env` gets a `cd` and `export` prefix;
- a task's `depends` become `needs` on a step created once for each dependency, placed before its first user.

`{ tasks = [...] }` groups, `depends_post`, `wait_for`, a custom `shell` and a `run` that starts with `#!` (a script mise runs as a file with its own interpreter) are refused with a fix, because `vtc.yml` has no equivalent. Read the generated file before the first run: two steps that write the same files need a lock or a `needs`.

A nested task with many commands becomes one long serial step. `--expand lint` turns each command of the task `lint` into its own step; `--expand all` does it for every task step. The ids are `lint-<tool>` when the command starts with a tool name (`lint-go-vet`, `lint-golangci-lint`, or `lint-<nested task>` for a command of a nested task) and `lint-01`, `lint-02` … otherwise. By default each command step needs the one before it, in file order, so the behaviour is unchanged, and a step that needed `lint` needs its last command. `--independent lint` (or `all`) also expands the task but drops that chain: declare it only for commands that do not depend on each other; a step that needed `lint` then needs every command step.

```sh
vtc init --from mise:check --expand lint --independent test
```

## Under mise

vtc runs each command with `sh -c` directly, not through mise. mise runs an inline command with `sh -o errexit -c`, so `vtc init --from mise` writes `set -e` in front of every generated command that holds a `;` or a newline: the generated step stops where mise stops, and the choice is visible in `vtc.yml`. Commands you write yourself run as written. Run it where the project's tools are on `PATH`: in a shell with mise activated, or as `mise exec -- vtc run`. Variables of mise's `[env]` section reach the steps only that way.
