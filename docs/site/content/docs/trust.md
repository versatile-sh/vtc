---
title: "Trust"
seoTitle: "Verify a vtc release: builds, checks, licence · vtc"
description: "For teams that review vtc before they approve it: how releases are built and verified, which checks run, its dependencies and its licence."
updated: "2026-12-29"
---

This page is for teams that review vtc before they approve it. Each statement links to the file, check or workflow
that proves it, so you can verify it instead of taking our word. The same facts are in machine-readable form in
[security-insights.yml](https://github.com/versatile-sh/vtc/blob/main/security-insights.yml) (OpenSSF Security Insights 2.2.0).

## Releases you can verify

- **Where releases are built.** Release archives are built by [release.yml](https://github.com/versatile-sh/vtc/blob/main/.github/workflows/release.yml) on a
  GitHub-hosted runner, from a pushed tag, with `go install github.com/versatile-sh/vtc/cmd/vtc@<tag>` and the Go
  release on the `toolchain` line of `go.mod`. The workflow never creates a tag or publishes a release; a maintainer
  publishes the draft after the assets verify ([GOVERNANCE.md](https://github.com/versatile-sh/vtc/blob/main/GOVERNANCE.md#releases)).
- **What each release carries:** archives for Linux, macOS and Windows on amd64 and arm64; `checksums.txt`; an SPDX 2.3
  and a CycloneDX 1.6 SBOM built from the binaries themselves ([tools/release/sbom](https://github.com/versatile-sh/vtc/blob/main/tools/release/sbom/main.go));
  `THIRD_PARTY_NOTICES.txt`; SLSA build provenance and SBOM attestations; the provenance bundle as a release asset.
- **How to verify:** the commands are in [SECURITY.md](https://github.com/versatile-sh/vtc/blob/main/SECURITY.md#verifying-a-release). The strictest form pins the
  signing workflow:

  ```sh
  gh attestation verify vtc_<version>_linux_amd64.tar.gz -R versatile-sh/vtc \
    --signer-workflow versatile-sh/vtc/.github/workflows/release.yml --deny-self-hosted-runners
  ```

- **First release.** These assets start with the first release after v1.0.0. v1.0.0 is a tag without release assets, and
  it still has the tool's earlier name, so `go install` finds no `cmd/vtc` in it. Until the next release,
  `go install github.com/versatile-sh/vtc/cmd/vtc@main` builds the newest commit of the main branch from source, through
  the Go module proxy and checksum database.
- **Repository posture:** [OpenSSF Scorecard](https://scorecard.dev/viewer/?uri=github.com/versatile-sh/vtc), from
  [scorecard.yml](https://github.com/versatile-sh/vtc/blob/main/.github/workflows/scorecard.yml).

## What vtc does with your code and your network

- **vtc runs your commands and your tests.** That is its purpose: the commands of `vtc.yml`, `go test`, Jest and
  Playwright. Run it only on code and configuration you trust ([threat-model.md](/docs/security)).
- **No telemetry.** vtc contacts no Versatile service and no host you did not name.
- **The guard behind that statement.** [tools/no-network.sh](https://github.com/versatile-sh/vtc/blob/main/tools/no-network.sh) runs in the `ci` workflow on every
  change. It lists every package linked into `vtc`, its own and the vxtest engine's, that imports a network package
  (`net`, `net/http`, `crypto/tls` and others), and fails when one is not in
  [tools/network-allow.txt](https://github.com/versatile-sh/vtc/blob/main/tools/network-allow.txt) with its reason.
- **The opt-in connections.** The allow-list names the only code that can connect:
  - the OTLP export of the run record, when an `OTEL_EXPORTER_OTLP_*` endpoint is set (`OTEL_SDK_DISABLED=true` turns
    it off);
  - the vxtest engine's OTLP export, under the same variables;
  - the vxtest engine's remote cache, when `VXTEST_REMOTE` names one.

  The programs vtc starts (`go`, `git`, `mise`, `node`) use the network under their own settings.

## Vulnerabilities

- **Reporting:** privately, through GitHub. [SECURITY.md](https://github.com/versatile-sh/vtc/blob/main/SECURITY.md) gives the response targets and the CVE route.
- **Checks:**
  - [govulncheck](https://github.com/versatile-sh/vtc/blob/main/.github/workflows/govulncheck.yml) runs on dependency changes, on `main` and weekly;
  - the release workflow runs `govulncheck -mode=binary` on the released binary;
  - [CodeQL](https://github.com/versatile-sh/vtc/blob/main/.github/workflows/codeql.yml) analyses the Go code and the workflows;
  - GitHub secret scanning with push protection, Dependabot alerts and Dependabot security updates are on.
- **Supported versions:** the latest release ([SUPPORT.md](https://github.com/versatile-sh/vtc/blob/main/SUPPORT.md)). Releases are built with the newest Go patch
  release.

## Dependencies

- **What the binary links.** The Go standard library; the vxtest engine (`github.com/versatile-sh/vxc/test`, `kit` and
  `parser`, MIT, by Versatile); `go.yaml.in/yaml/v3` (Apache-2.0 and MIT); `github.com/zeebo/xxh3` (BSD-2-Clause);
  `golang.org/x/mod` and `golang.org/x/sys` (BSD-3-Clause). The SBOM of each release lists them with their versions and
  checksums.
- **Licences.** The binary links only permissively licensed code: MIT, BSD-2-Clause, BSD-3-Clause, Apache-2.0, ISC,
  Unlicense or 0BSD. [tools/licence-check.sh](https://github.com/versatile-sh/vtc/blob/main/tools/licence-check.sh) enforces it in the `ci` workflow for every
  release platform, and the release tool refuses any other licence.
- **Copied upstream code.** Three packages of the vxtest engine hold code derived from Go's own tools (BSD-3-Clause).
  [tools/release/copied-code.json](https://github.com/versatile-sh/vtc/blob/main/tools/release/copied-code.json) lists them; the same check fails when a linked
  package holds a third-party copyright line or licence file that the list does not name. [NOTICE](https://github.com/versatile-sh/vtc/blob/main/NOTICE)
  describes it.
- **Updates.** [Dependabot](https://github.com/versatile-sh/vtc/blob/main/.github/dependabot.yml) proposes updates weekly for the Go module, the npm examples and
  tooling, and GitHub Actions, the composite actions under `action/` included. Minor and patch updates are grouped,
  and an update waits seven days after it is published.
- **Actions pinning.** Every GitHub Action is pinned to a full commit SHA, and the repository refuses a workflow that is
  not.

## Licence and contributions

- **Licence.** vtc is MIT licensed ([LICENSE](https://github.com/versatile-sh/vtc/blob/main/LICENSE)). What the licence grants and excludes, including warranty and
  patents, is for your counsel to read in its text; this page gives no legal advice.
- **Contributions** are accepted under the same licence (inbound = outbound). There is no CLA. A Developer Certificate
  of Origin sign-off is proposed in [GOVERNANCE.md](https://github.com/versatile-sh/vtc/blob/main/GOVERNANCE.md#contribution-terms-draft) and is not required yet.
- **The name.** A trademark policy for the name vtc is in [TRADEMARKS.md](https://github.com/versatile-sh/vtc/blob/main/TRADEMARKS.md). It is a draft, pending
  review by a lawyer.
