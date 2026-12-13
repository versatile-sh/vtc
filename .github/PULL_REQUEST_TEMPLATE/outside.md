Closes #

<!-- Exactly one issue, opened by you and marked `status: ready` by a maintainer. Write nothing else on the Closes line. -->

## Intention

What problem, for whom, and what the change guarantees. In your own words.

## How this was found

- Where you looked (file, profile, command):
- Why you looked there:
- Decision taken and why:
- Alternatives tried or rejected, with the numbers that rejected them:

## Proof

- Test that fails before and passes after (name, command):
- Output identical to before except where intended (command, result):
- Review done before opening (who or what, findings, what changed):

## Performance

no perf claim

<!-- For a perf claim, replace the line above with the lines below, each filled.
- Command:
- Machine:
- Count: at least 10 runs, the same count on both sides
- Before: wall, CPU and peak memory
- After: wall, CPU and peak memory
- Identity: how you proved the output is identical
- Peers: tools compared, versions and numbers (if the claim is against another tool)
-->

## AI use

- [ ] No AI used
- [ ] AI used: tool, which parts, and I verified every line

Intention and How this was found are written by me. AI text elsewhere is in a quote block.

## Checks

- [ ] `mise run check` passes locally
- [ ] A fix ships the test that fails without it
- [ ] User-visible changes add an entry under `[Unreleased]` of CHANGELOG.md
- [ ] Docs are updated where behaviour changed
- [ ] No secrets, personal paths or host names in the diff
- [ ] No protected area changed, or the linked issue names it (see CONTRIBUTING)
