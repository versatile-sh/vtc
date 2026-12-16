# Support

## Getting help

- Questions and bugs: open an issue with the matching template.
- Security problems: follow [SECURITY.md](SECURITY.md), never a public issue.

## Supported versions

Only the latest release is supported: it receives bug fixes and security fixes, and a release reaches its end of
support on the day the next release is published. Fixes land on `main` and ship in the next release; there are no
backport branches. A fix in the linked vxtest engine ships in the next vtc release, which pins the fixed engine.

| Version | Status |
| --- | --- |
| Latest release | Supported |
| Any earlier release | End of support |

The public interfaces covered by semantic versioning are the command line, `vtc.yml` (its schema is
[docs/vtc.schema.json](docs/vtc.schema.json)) and the JSON documents `vtc schema` lists. A breaking change to one of
them needs a new major version.

## Platforms and toolchain

- Release archives: Linux, macOS and Windows, amd64 and arm64. Elsewhere, `go install` builds from source.
- Building from source needs the Go version of the `go` line in `go.mod` or later. The `toolchain` line names the patch
  release the project is built and tested with. Releases are built with that release, which is kept at the newest Go
  patch release so that it carries the latest Go security fixes.
