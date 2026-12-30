---
title: "Getting started"
seoTitle: "Install vtc and run your first test plan · vtc"
description: "Install vtc with one Go command, write vtc.yml from the check you already have, and compare the parallel run with the serial one."
updated: "2026-12-29"
---

vtc is a test coordinator. It splits a test suite into parts that end together and proves that no test was lost. It cuts a Go test step into shards balanced by recorded time, runs only what a change reaches, shards Playwright suites across the machines of a CI matrix, keeps a run inside a CPU and memory budget, and compares every faster run with the serial run, test by test. It is for teams whose test step is the slowest part of the check. **It is new: read [Status](/docs/limits) before you rely on it.** The task-runner features that are still in this repository (the result cache, `graph`, `watch` and `prune`) are not documented here. vtc is a separate program from the task runner [shinsoku](https://shinsoku.versatile.sh): it is neither linked to it nor integrated with it, and it reads only `vtc.yml`, never a `shinsoku.yml` or a `shinsoku.json`.

## Install and run

Needs [mise](https://mise.jdx.dev) for `--from mise`. Linux, macOS and Windows are tested in CI; on Windows `--ui=tui` is not available and falls back to the stream. The command is `vtc`. Pick one way to install it.

**Release archive** (Linux, macOS and Windows, amd64 and arm64), from the first release after v1.0.0: download `vtc_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) from the [releases page](https://github.com/versatile-sh/vtc/releases), check it against `checksums.txt` and put `vtc` on your `PATH`. The release also carries `THIRD_PARTY_NOTICES.txt` and SPDX and CycloneDX SBOMs, and each archive has build provenance and SBOM attestations that `gh attestation verify <archive> --repo versatile-sh/vtc` checks ([verifying a release](https://github.com/versatile-sh/vtc/blob/main/SECURITY.md#verifying-a-release)).

```sh
sha256sum --check --ignore-missing checksums.txt
tar -xzf vtc_<version>_linux_amd64.tar.gz && install vtc_<version>_linux_amd64/vtc ~/.local/bin/vtc
```

**`go install`** (needs Go 1.27.3 or later):

```sh
go install github.com/versatile-sh/vtc/cmd/vtc@main
```

The command installs the newest version from the main branch. The release v1.0.0 still has the tool’s earlier name and lacks what these pages show.

## From a clone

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

`init` chains the commands of a mise step in file order, as mise runs them, so the first parallel run is the same chain. Release the chain for commands that do not depend on each other with `--independent`, and give one step per command with `--expand` ([From mise](/docs/configuration)). A step that fails prints one line with its log path, and `vtc report` prints the slowest steps and the end of each failing log. Run `vtc` where the project's tools are on `PATH`, or as `mise exec -- vtc run`.

## Examples

 [`examples/`](https://github.com/versatile-sh/vtc/tree/main/examples) holds small projects whose tests only wait a known time, each with a table of its durations, the distribution to expect over 3 shards and the commands to copy: [Go example](https://github.com/versatile-sh/vtc/tree/main/examples/go) (5 packages, a slow `TestMain`), [Jest](https://github.com/versatile-sh/vtc/tree/main/examples/jest) (test names with special characters), [Playwright](https://github.com/versatile-sh/vtc/tree/main/examples/playwright) (a serial group, no browser), [Cypress](https://github.com/versatile-sh/vtc/tree/main/examples/cypress) (five specs that only wait), a [monorepo](https://github.com/versatile-sh/vtc/tree/main/examples/monorepo) of two apps and a shared package (only the apps a change reaches), and [workflows](https://github.com/versatile-sh/vtc/tree/main/examples/workflows) to copy for a GitHub Actions matrix. The `examples` workflow runs each one serially, on one machine and as a matrix, and fails unless the split run matches the serial one.

## Works well with

- [shinsoku](https://shinsoku.versatile.sh) runs the other tasks of a repository, such as the build and the lint, and skips what did not change. `vtc run` can be one of its tasks: shinsoku orders the check, and vtc splits the tests inside it.
- [Mitoshi](https://mitoshi.versatile.sh) reads the `run.json` that every vtc run leaves in GitHub Actions and shows the slow and the flaky tests over many runs. It can also hand the recorded times back to `vtc plan`.
- [vxc](https://vxc.versatile.sh) lints and formats the same Go code. vtc asks its test selection which Go packages a change reaches, and the tests of vxc itself run in CI as 16 shards that vtc plans.
