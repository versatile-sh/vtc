# Threat model and data handling

What `vtc` reads, writes, runs and sends, so a security review can place it. Each statement names the code that
implements it. The `vtc` binary links the vxtest engine (`github.com/versatile-sh/vxc/test`, with `kit` and `parser`)
at the commit `go.mod` pins; the engine's own threat model is
[vxc's docs/threat-model.md](https://github.com/versatile-sh/vxc/blob/main/docs/threat-model.md).

## Trust assumptions

- **`vtc.yml` is trusted code.** Every step's `command` runs through `sh -c` (`cmd /c` on Windows) with the environment
  of the shell that started vtc (`internal/exec/local`). A configuration file from an untrusted pull request can run
  anything the CI job can run.
- **The project under test is trusted code.** vtc runs its tests: `go test`, the test binaries it builds, Jest and
  Playwright from the project's `node_modules`. Planning a split `go test` step runs `go list`, and when a test file
  cannot be parsed, `go test -list`, which runs that package's `init` functions and `TestMain`. Run vtc on untrusted
  code only inside a sandbox, as you would `go test` or `npm test`.
- **Anyone who can write the project folder or the user cache folder is trusted like a committer.** Kept test
  binaries, timing files and result caches decide what runs and what is reported as passed.
- **The vxtest remote cache is trusted like a committer.** See "Network access".
- **The joined results file of CI is trusted like a committer.** `vtc test --results` replays what the file holds. Its
  checksums find damage, not tampering: whoever can write the CI cache it is kept in can make a test report as passed.
  `vtc check --results` takes results only from passed shards of the plan it checks, and writes none in a
  `pull_request_target` or `workflow_run` run, because such a run can hold the code of a foreign pull request and saves
  into the cache scope of the default branch. Never save the file from another job that runs untrusted code in that scope.

## What runs

| Program | When | Code |
| --- | --- | --- |
| The `command` of each step | `vtc run` and every command that runs steps | `internal/exec/local` |
| `go list`, `go env`, `go test`, `go test -c`, the test binaries and `go tool test2json` | split `go test` steps, `vtc go-test`, CI shards | `internal/split/gotest`, `internal/gobin`, `internal/prebuilt`, `internal/golist` |
| The vxtest engine, in process and as a child `vtc` | `engine: vxtest` and the `vxtest` wrapper commands | `internal/vxengine`, `cmd/vtc/main.go` |
| `git` | changed files, the default branch, worktrees for `isolate: worktree` | `internal/gitrepo` |
| `mise tasks info` | `vtc init --from mise:<task>` | `internal/source/mise` |
| `node node_modules/jest/bin/jest.js` or `npx jest` | Jest steps | `internal/split/jest` |
| `node_modules/.bin/playwright` or `npx playwright` | Playwright steps | `internal/split/playwright` |

## Files written

| Path | Contents |
| --- | --- |
| `.vtc/` in the project (`.vtc/.gitignore` holds `*`) | run records (`runs/`), timings (`times`), CI plans and shard records, last-pass records |
| `.vxc/vtc/testbin` in the project (`.vxc/.gitignore` holds `*`) | test binaries kept by `binaries: reuse`; a store unused for 7 days is deleted, and the stores are capped at 10 GiB (`VTC_TESTBIN_MAX_SIZE`) |
| `vtc/` under the user cache directory (`$XDG_CACHE_HOME` or `~/.cache` on Linux, `~/Library/Caches` on macOS, `%LocalAppData%` on Windows) | the `go list` and `go env` caches, git hashes, the Jest import graph, the Jest and Playwright result caches, kept worktrees |
| The vxtest engine's cache under the user cache directory, or `VXTEST_CACHE` | test results and build outputs keyed by content |
| The file `--results` names (`.vtc/results.bin` in the example workflow) | the passing results of all shards, for the next CI run |
| The files and folders `--trace`, `--junit`, `--summary` and `--out` name | the trace, the reports and a shard's record |
| Each step's `TMPDIR` | an empty folder per step; `--keep-tmp` keeps the folders of failed steps |

`vtc cache status` lists the kept test binaries, and `vtc clean [--all]` deletes them. A split step's kept results hold
the full test output, so a test that prints a secret leaves it in `.vtc/`.

## Network access

vtc sends nothing to Versatile and has no telemetry: it contacts no host you did not name. `tools/no-network.sh` checks
on every change that only the packages listed in `tools/network-allow.txt`, each with its reason, import a network
package, among vtc's own packages and the linked vxtest engine's.

The connections:

- **OTLP export of the run record, off by default.** When `OTEL_EXPORTER_OTLP_ENDPOINT`, or a signal's
  `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, is set, every `run` and
  `test --shard` sends its run record as OTLP/HTTP JSON to that collector, with `OTEL_EXPORTER_OTLP_HEADERS` as headers
  (`internal/otlp`, `app/runrecord.go`). The export holds the gate, step and test names, outcomes, timings, CPU, memory and
  cache counts, and the branch and revision (`vcs.ref.head.name`, `vcs.ref.head.revision`); it holds no step `env`
  value and no test output. An environment that sets these variables
  for other tools therefore also receives vtc runs. `OTEL_SDK_DISABLED=true` turns the export off.
- **The vxtest engine's OTLP export.** The linked engine exports its own traces and metrics under the same variables,
  or with `-otlp` (`vxc/test/app/export.go`).
- **The vxtest engine's remote cache, opt-in.** `VXTEST_REMOTE` (or `-remote`) names an `http(s)://` or `s3://` store
  for test results and Go build outputs (`vxc/kit/cache`). Its entries carry a checksum that detects corruption, not
  tampering: a client that can write the store can make a test report as passed or place compiled code into the test
  binaries that run. Give write access only to trusted CI jobs and read access elsewhere.
- **A local probe before replaying Playwright results.** vtc connects to `127.0.0.1` and `::1` on the port of each origin the tests use, to refuse a replay when a server it did not start already answers (`internal/split/playwright`). It contacts no other host.
- **The local web app, on request.** `vtc ui` listens on a loopback address (`127.0.0.1:7357` by default; it refuses
  any other) and serves pages and JSON built from `.vtc/runs` (`internal/ui`, `app/ui.go`). It answers only requests
  whose `Host` is a loopback name or address, so a web page cannot reach it through DNS rebinding, sends a
  `Content-Security-Policy` that loads nothing from another origin, and changes state only on a `POST` that carries the
  `X-VTC-UI` header, which a page of another origin cannot send without a CORS preflight vtc ui never grants. Those
  writes stay under `.vtc/ui/`. Anyone with a shell on the same machine can read the pages, as they can read `.vtc/runs`.
- **The vxtest engine local build socket.** The engine shares a build between its processes on this machine over a local socket (`vxc/test/build`); it leaves the machine through no connection.
- **The programs vtc runs.** `go`, `git`, `mise`, `node` and the project's tests use the network under their own
  settings (`GOPROXY`, `GOTOOLCHAIN`, npm configuration).

## Secrets

- vtc reads `OTEL_EXPORTER_OTLP_HEADERS` to authenticate to the collector, and never prints it. The vxtest engine reads
  `VXC_CACHE_TOKEN` and the AWS variables for its remote cache.
- The values of a step's `env` are not copied into the run record. Commands are recorded as written, so a secret on a
  command line is recorded. `--trace` hides `NAME=value` values, header values, passwords and request bodies in the
  arguments it records.
- `vtc init --from mise` writes the `env` values of the mise tasks it expands into `vtc.yml`, which is usually
  committed.

## Inputs vtc treats as data

`vtc.yml`, timing files, run records, CI plans and shard records are parsed as data, never executed; their shapes are
published by `vtc schema`. `check` refuses a shard record that belongs to another plan. Because these files decide which
tests run where, keep them under the same write control as the code.
