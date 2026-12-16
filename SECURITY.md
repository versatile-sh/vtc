# Security policy

## Reporting a vulnerability

Report a vulnerability privately through GitHub: open the repository's **Security** tab and choose **Report a
vulnerability** ([private vulnerability reporting](https://github.com/versatile-sh/vtc/security/advisories/new)). Do not
open a public issue, discussion or pull request for it. If the form is unavailable, open a public issue that asks a
maintainer to contact you, with no detail of the problem.

Include the affected version or commit, the command and `vtc.yml` you ran, the steps to reproduce and the impact you
observed.

## What happens next

| Step | Target |
| --- | --- |
| Acknowledgement of the report | 3 business days |
| Triage: confirmed or not, severity (CVSS) and affected versions | 7 days |
| Fix released for a critical or high severity issue | 30 days |
| Fix released for a medium or low severity issue | 90 days |

The fix is prepared in a private fork of the advisory. The reporter is kept informed, can review the fix and is credited
in the advisory unless they ask not to be. Disclosure is coordinated: the advisory is published when the fixed release
is out, and no later than 90 days after the report unless the reporter and the maintainers agree otherwise.

## Advisories and CVE identifiers

Every confirmed vulnerability gets a GitHub security advisory on this repository, and a CVE identifier requested from
GitHub, which is a CVE Numbering Authority. The advisory names the affected and fixed versions. A vulnerability in an
importable package is also reported to the Go vulnerability database (https://go.dev/s/vulndb-report-new), so that
`govulncheck` reports it to users. A vulnerability in the linked vxtest engine is fixed in
[versatile-sh/vxc](https://github.com/versatile-sh/vxc) and shipped in a vtc release that pins the fixed engine.

## Supported versions

Only the latest release receives security fixes. See [SUPPORT.md](SUPPORT.md).

## Verifying a release

Releases from the first one after v1.0.0 are built by [release.yml](.github/workflows/release.yml) on a GitHub-hosted
runner. Each carries `checksums.txt`, an SPDX 2.3 SBOM (`vtc_<version>_sbom.spdx.json`), a CycloneDX 1.6 SBOM
(`vtc_<version>_sbom.cdx.json`), `THIRD_PARTY_NOTICES.txt` and GitHub artifact attestations of build provenance and of
both SBOMs. The provenance bundle is also a release asset (`vtc_<version>_provenance.sigstore.json`), so it can be
checked without GitHub's attestation API. Each archive carries `LICENSE`, `NOTICE` and its own
`THIRD_PARTY_NOTICES.txt`. v1.0.0 is a tag with no release assets; `go install` builds it from source.

```sh
sha256sum --check --ignore-missing checksums.txt
gh attestation verify vtc_<version>_linux_amd64.tar.gz -R versatile-sh/vtc
gh attestation verify vtc_<version>_linux_amd64.tar.gz -R versatile-sh/vtc --predicate-type https://spdx.dev/Document/v2.3
gh attestation verify vtc_<version>_linux_amd64.tar.gz -R versatile-sh/vtc --bundle vtc_<version>_provenance.sigstore.json \
  --signer-workflow versatile-sh/vtc/.github/workflows/release.yml --deny-self-hosted-runners
```

## Scope

vtc runs the commands written in `vtc.yml` through `sh -c`, with the environment of the shell that started it. Treat
`vtc.yml` like a script: run only files you trust. `vtc init --from mise:<task>` runs `mise tasks info` and writes what
it reads; review the generated file before the first run. For a split step, `vtc plan`, `vtc run` and `vtc verify` run
`go list` in the project and parse its `_test.go` files; only when a test file cannot be parsed do they fall back to
`go test -list`, which compiles that package's test binary and runs it, so its `init` functions and `TestMain` run
during planning. Jest and Playwright steps run the project's `node_modules` binaries. With `binaries: reuse`,
`vtc go-test` keeps the test binaries of a split step under `.vxc/vtc/testbin` in the project and runs them from there;
anyone who can write that folder can change what a later run executes, as with the go build cache. `isolate: worktree`
runs `git worktree add` and `git worktree remove` on the project's repository.

vtc sends nothing to Versatile and has no telemetry. It connects only where you configure it to: the OTLP export of
the run record when an `OTEL_EXPORTER_OTLP_*` endpoint is set, and the linked vxtest engine's OTLP export and remote
cache (`VXTEST_REMOTE`). The programs it runs (`go`, `git`, `mise`, `node`) use the network under their own settings.
[docs/threat-model.md](docs/threat-model.md) lists what vtc reads, writes, runs and sends, and `tools/no-network.sh`
checks on every change that no other linked package imports a network package.

The values of a step's `env` in `vtc.yml` are not copied into the run record; commands are recorded as written,
including the `export` prefixes `vtc init --from mise` generates for nested tasks, so keep secrets out of commands and
task definitions. `vtc init --from mise` writes the `env` values of the mise tasks it expands into `vtc.yml`, which is
usually committed: keep secrets out of task `env` too, and pass them through the environment that starts vtc.
