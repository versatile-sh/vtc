# Governance

vtc is developed by Versatile (versatile.sh) in the open, under the MIT licence.

## Maintainers

The maintainers are the code owners in [.github/CODEOWNERS](.github/CODEOWNERS): @javabetatester and @gtkatakura.
They review and merge pull requests, triage issues, handle security reports ([SECURITY.md](SECURITY.md)) and cut
releases. A contributor becomes a maintainer by the decision of the existing maintainers, recorded as a change to
CODEOWNERS.

## Decisions

Day-to-day decisions are made in issues and pull requests. A change starts from an issue that a maintainer marks
`status: ready` ([CONTRIBUTING.md](CONTRIBUTING.md)); `status: needs-decision` marks one that needs a decision first.
When maintainers disagree, the code owners decide together.

## How changes reach `main`

- Every change reaches `main` through a pull request with a merge commit. The maintainers merge only after the `ci`
  workflow is green and after a review verdict is posted on the pull request.
- **Exception: a maintainer merges their own pull requests.** With two maintainers, requiring a second person's
  approval on every change would stall the project, so a maintainer merges a pull request, including their own, with
  administrator rights (`gh pr merge --admin`) and without a second approval. Its cost is that most changes are not
  reviewed by a second person, which OpenSSF Scorecard reports under Code-Review. The merge commit records who merged.
- `main` has no branch ruleset today, so the rules above are kept by practice, not enforced by GitHub. A ruleset that
  refuses force pushes and deletion of `main`, keeping the administrator bypass above, is under consideration.
- Commits do not have to be signed.

## Releases

A maintainer prepares a release in a pull request (the `CHANGELOG.md` entry), pushes the tag `vX.Y.Z` and creates a
draft release for it, then runs [release.yml](.github/workflows/release.yml) on the tag
(`gh workflow run release.yml --ref vX.Y.Z -f version=X.Y.Z`). The workflow builds the archives, SBOMs, notices and
checksums on a GitHub-hosted runner, checks the binary with `govulncheck`, attests them and uploads them to the draft.
The maintainer publishes the release after `gh attestation verify` passes on the assets. The workflow never creates a
tag and never publishes a release.

Version tags (`v*`) are protected by two rulesets: only maintainers and administrators can create one, and nobody can
move or delete one. A Go module version is permanent once the Go module proxy has seen it, so a wrong release is fixed
by a new version, never by moving a tag.

## Access and continuity

- The `versatile-sh` organisation requires two-factor authentication for every member.
- The repository has more than one administrator, so releases, settings and security advisories do not depend on one
  person.
- Contributions are accepted under the MIT licence of the project (inbound = outbound). No CLA or DCO sign-off is
  required today; see the draft below.

## Contribution terms (draft)

**Draft, pending review by a lawyer. Nothing in this section is in force.**

The proposal is that every commit of an outside contribution carries a `Signed-off-by:` trailer (the `-s` flag of
`git commit`), certifying the [Developer Certificate of Origin 1.1](https://developercertificate.org/). The DCO adds no
licence grant, so contributions stay under MIT, and it needs no separate agreement. The `contributor-gate` check, which
already runs only on pull requests from outside contributors, would check the trailer, so the maintainers' own merges
are not blocked.

Before it takes effect, a lawyer confirms that a DCO is enough. Relicensing contributions or offering vtc under other
terms would need each contributor's consent or a contributor licence agreement, which a DCO does not give.

## Conduct

Everyone follows the [code of conduct](CODE_OF_CONDUCT.md).
