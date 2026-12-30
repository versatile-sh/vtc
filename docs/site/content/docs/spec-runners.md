---
title: "Any runner that writes JUnit"
seoTitle: "Split pytest, RSpec or any JUnit suite · vtc"
description: "Any runner that can run a chosen part of its suite and writes JUnit XML can be split: by spec file or by name, from configuration alone."
updated: "2026-12-29"
---

## Any runner that writes JUnit

`split: {by: spec}` shards a suite from configuration alone. The runner needs two things: it can run a chosen part of the suite, and it writes JUnit XML. The part is a spec file, or a name the runner selects by, such as a class, a package or a test binary.

```yaml
- id: api-tests
  run: pytest tests
  split:
    by: spec
    shards: 4
    files: ["tests/**/test_*.py", "!tests/manual/**"]
    command: pytest {specs} --junitxml={results}/junit.xml
- id: unit-tests
  run: gradle test
  split:
    by: spec
    unit: name
    shards: 1
    list: find src/test/java -name '*Test*.java' | sed 's|^src/test/java/||; s|\.java$||; s|/|.|g'
    each: --tests {}
    command: rm -rf build/test-results/test; gradle test --rerun {specs}; s=$?; cp build/test-results/test/*.xml {results}; exit $s
```

| Option | What it does |
|---|---|
| `unit` | `file` (default): each spec is a file. `name`: each spec is a name from `list`, taken as printed |
| `files` | Globs of the spec files, relative to `dir`: `*`, `?`, `**`, `[ab]`, `{a,b}`, `@(a\|b)`. A leading `!` excludes, and the last glob that matches a file wins. `node_modules`, `.git` and `.vtc` are skipped unless a glob names them |
| `list` | Instead of `files`, a command that prints one spec per line; with `unit: file`, each line must be a file |
| `command` | The command of one shard. `{specs}` is replaced by the specs, quoted for the shell whatever they hold, and `{results}` by an empty folder for the JUnit files, which must end in `.xml` and are read recursively. Write both outside quotes |
| `each` | How one spec is written, with `{}` where it goes; default `{}`. `--tests {}` puts the flag before every spec |
| `join` | `space` (default): separate words for each spec. `comma`, or any other text such as `" \| "`: one word with every spec and that text between them |
| `process` | `shard` (default): `command` runs once with every spec of the shard. `spec`: once for each spec, with a `{results}` folder of its own, so vtc sees each one start and end ([progress file](/docs/spec-runners)), keeps those that ended when the shard is [cancelled](/docs/spec-runners), and a spec weighs what its process took. It costs the start of the runner once per spec, and what a command leaves running in the background ends with its spec |
| `overhead` | What one shard costs to start. Without it, vtc learns it from recorded runs |
| `default` | The time of a spec with no recorded time and no size |
| `max-failed`, `max-flaky` | How many failed and how many flaky tests `vtc spec check` lets pass, over all shards ([Limits](/docs/spec-runners)) |
| `max-failures` | A shard starts no other spec once this many of its specs failed ([Stopping early](/docs/spec-runners)). Needs `process: spec` |

These ran in CI on small projects. [docs/spec-runners.md](/docs/spec-recipes) holds the whole step of each, with its `list` and `command`:

| Stack | `unit` | `each` | `join` | JUnit from |
|---|---|---|---|---|
| pytest | `file` | | | `--junitxml` |
| RSpec | `file` | | | the gem `rspec_junit_formatter` |
| WebdriverIO | `file` | `--spec {}` | | `@wdio/junit-reporter` |
| Gradle | `name` | `--tests {}` | | built in |
| Maven | `name` | | `comma` | Surefire, built in |
| .NET | `name` | `FullyQualifiedName~{}.` | `"\|"` | the package `JunitXml.TestLogger` |
| cargo nextest | `name` | `binary_id(={})` | `" \| "` | a `junit` path in its profile |

`vtc run`, `verify`, `compare` and `--serial` work as for the other splitters, and `--serial` runs every listed spec in one command.

## The limits

- A spec is never cut, so the slowest one sets the shortest time a run can take.
- Specs are packed by recorded time, and the first plan has none: it balances files by size, gives every name the same weight (`default`, or one second), and says so.
- A test that needs another spec to have run before it breaks under any split. `vtc compare` between a serial and a split run shows it.
- Shards on one machine share its ports, its databases and the checkout. Gradle, Maven, `dotnet` and cargo build into the checkout, so run one shard per CI machine: `shards: 1` here, and the number in `vtc spec plan --shards`.
- vtc knows only what `files` or `list` names. When the runner can list its own specs, use that in `list`.

## What the proof needs

Every JUnit case must point at one listed spec; vtc never guesses.

- With `unit: file`, by a `file` attribute or property of the case or its nearest suite, by a class or suite name that is a path, or by a dotted class name that starts with the module path of a spec (pytest). A class that names a deeper file counts for that file, listed or not.
- With `unit: name`, by a class or suite name that is the name of a spec or starts with it, ending at a `.`, `/`, `::`, `#` or `$`: `shop.CartTest$Inner` counts for `shop.CartTest`, and `shop.CartTestExtra` does not. The longest listed name wins, and a plan refuses two names that read the same.

The shard fails, and names the case or the spec, when a case points at no spec or at two, when a spec ran that the shard was not given, or when one it was given left no case. So keep `each` from matching more than its own name, and leave a spec that holds no test out of `files` or `list`. It also fails when a spec ran more than once, that is when two JUnit files, or two suites with the name of the spec, hold the same test. A test name that repeats within one run gets ` #2`. A case that is `<skipped>`, or whose `status` is `notrun` or `disabled`, counts as skipped, never as passed.

A suite that runs once per browser, project or target framework needs a step for each, whose `command` names one. Each step then has its own plan, times and check:

```yaml
- id: ui-chrome
  run: npx wdio run chrome.conf.js
  split: {by: spec, shards: 4, files: ["test/**/*.js"], each: "--spec {}", command: "JUNIT_DIR={results} npx wdio run chrome.conf.js {specs}"}
- id: ui-firefox
  run: npx wdio run firefox.conf.js
  split: {by: spec, shards: 4, files: ["test/**/*.js"], each: "--spec {}", command: "JUNIT_DIR={results} npx wdio run firefox.conf.js {specs}"}
```

## Limits

With `max-failed: 2` in the split options, `vtc spec check` passes with up to 2 failed tests over all shards and fails above that; `max-flaky: 5` does the same for tests that passed only on a retry. Either way it names the number and the limit. Without `max-failed` any failed test fails the check, and without `max-flaky` no flaky test does. A limit allows failed tests and nothing else: a spec that failed outside a test, a shard that exited with an error and names no failed test, and a run that is not proven whole always fail. A test that a failed hook kept from running is counted as skipped, not as failed. One shard cannot know the total, so `vtc spec test` still exits 1 on any failed test: make the check the required job, or put `continue-on-error: true` on the step that runs the shard. `vtc run` knows no limit.

## Stopping early

With `max-failures: 2` in the split options, a shard starts no other spec once 2 of its specs failed. `--max-failures 2` on `vtc spec test` does the same and wins over the option, and `--max-failures 0` runs every spec.

- The specs that run finish. A spec that passed on a retry did not fail.
- `results.json` lists the others in `not_run`, with the reason and the recorded time that the shard did not spend on them. `check` fails whatever `max-failed` allows, and says that they were not run, not that they are missing.
- Each shard counts its own specs, also in `vtc run`. With the specs that failed last time first, a suite that is still broken stops after its first specs.
- `by: spec` needs `process: spec`: vtc cannot stop a command that got every spec of the shard at once.
- Cypress ends before the next spec starts, so your handlers of `after:run` do not run in a shard that stopped.

In a CI matrix each shard counts on its own. With `fail-fast: false`, as in the matrix workflows named above, a shard that stops leaves the others running. To end the whole run soon after its first failed spec, let GitHub cancel them. Two lines of the shard job change:

```yaml
shard:
  strategy:
    fail-fast: true
  steps:
    - run: exec "$RUNNER_TEMP/bin/vtc" spec test --shard "$SHARD" --earlier .vtc/earlier --max-failures 1
```

## When a shard is cancelled

by `fail-fast`, by `timeout-minutes` of its job or step, or by a person, `vtc spec test` ends the test tool and leaves the record of a shard that stopped early:

- The specs that ended keep their results, their media and their times. The others are in `not_run`, also the one that was running, because it neither passed nor failed. The shard fails, and `check` says that it was cancelled and what it did not run.
- A `command` that gets every spec of the shard at once tells nothing before its end, so all its specs are in `not_run`.
- When the job runs again, `--earlier` [goes on](/docs/spec-runners) with the specs that did not pass.
- The test tool gets an interrupt and 3 seconds to close, then vtc kills it. A second signal kills it at once, and so does the first one on Windows.
- A `timeout` of the step in `vtc.yml` leaves the same record, and `check` names that timeout.

On GitHub two lines bring that record to `check`, and both example files have them:

- `run: exec …`, as the last line of the step that runs the shard. GitHub signals the process of the step, which is a shell, and the shell does not pass the signal on. With `exec` that process is vtc. Without it the shell dies 7.5 seconds after the cancel, and vtc, which looks for that where `CI` is set, has 5 seconds left.
- `if: always()` on the step that uploads the folder: `!cancelled()` is false in a job that was cancelled. The job of `check` keeps `if: ${{ !cancelled() }}`. It is true after `fail-fast` and after the timeout of a job, and false when a person cancels the whole run.

A shard whose job was cancelled before vtc started leaves no record, and `check` says so. In a job with a `container:` the signal does not reach the step, so no shard leaves one there: give the step a `timeout` in `vtc.yml` that is shorter than the one of the job.

## Rerunning failed jobs

"Re-run failed jobs" on GitHub starts the job of a shard again, with nothing of what it did before. Give `vtc spec test` the record that the shard left in its earlier attempt, with `--earlier <dir>`, and only the specs that did not pass there run. The new record joins both attempts, so `check`, the JUnit file and the times see the whole shard. The matrix workflows named above do this: from the second attempt on, a shard job first downloads what it left before.

- `results.json` marks a spec that did not run again with `from_attempt`, the attempt that it passed in, and `check` says how many there are. Its screenshots and its video are kept under `results-files/attempt-<n>/`.
- A spec that did not pass runs again as a whole. When it passes now, it goes first in the next plan, as one that passed on a retry.
- The earlier record counts only if it is of the same commit, with the same uncommitted changes, of the same plan and of the same shard, and if it proves what it ran. If not, the whole shard runs, and the line that starts with `earlier` says why. A job that writes files into the checkout before the shard starts must write the same ones in each attempt, or write them where git ignores them.
- "Re-run all jobs" plans again, so every spec runs, and GitHub deletes the artifacts of the earlier attempts.
- A shard that was [cancelled](/docs/spec-runners) left a record as well, and goes on from it. One that left none runs whole.
- Put the attempt in the name of the artifact, as in `cypress-shard-0-attempt-2`. Two artifacts of one run can have one name, and then `actions/download-artifact` takes the one with the higher id, which is not always the newer. The folder of `--earlier` may hold the records of several attempts and of other shards: the last attempt at this shard counts. `check` takes them all too, counts the last attempt at each shard and names the folders that it left out.
- The runner sees only the specs of this attempt. A check of its own over the whole shard, such as a coverage threshold, does not see the others.
- Leave `--earlier` out when the suite tests a deployment that can change between two attempts: the specs that passed are not tried on the new one.
- GitHub reruns the jobs that failed. With `continue-on-error: true` on the step that runs the shard, its job passes, and only the job of `check` runs again, over the same records.

## While a shard runs

`vtc spec test` appends to `progress.ndjson` in the folder of the shard, one JSON object per line, for a tool that follows it:

```json
{"schema":"vtc.spec.progress/1","type":"start","at":"2026-12-21T12:00:00Z","runner":"cypress","shard":1,"shards":3,"specs":14}
{"type":"spec","at":"2026-12-21T12:00:01Z","spec":"cypress/e2e/login.cy.ts","status":"running"}
{"type":"spec","at":"2026-12-21T12:00:31Z","spec":"cypress/e2e/login.cy.ts","status":"failed","duration_ms":30120,"tests":[{"title":["Login","rejects a wrong password"],"status":"failed","duration_ms":812,"retries":2}]}
{"type":"end","at":"2026-12-21T12:09:00Z","status":"failed"}
```

- `shard` counts from 1 here, and `specs` is how many the plan gave the shard. A spec is `running`, `passed`, `failed` or `not_run`; a test is `passed`, `failed`, `flaky`, `skipped` or `not_run`, the last one when a hook that failed kept it from starting.
- Cypress and `process: spec` tell each spec as it starts and as it ends. A `command` that gets every spec of the shard at once tells nothing while it runs, so its specs have no `running` line and their last lines come together at the end.
- In a [rerun](/docs/spec-runners), each spec that passed in an earlier attempt has one `passed` line with `from_attempt`, right after `start`.
- `end` comes after `record.json` is written, also when the shard was [cancelled](/docs/spec-runners). A spec that has no result by then is `not_run` when the shard stopped early or was cancelled, even if it was `running`, and when nothing shows that it started. Otherwise it is `failed`. A job that is killed leaves a file with no `end`.
- Ignore a key, a `type` or a `status` you do not know, and a last line with no line break. A line of 1 MiB or more goes without `tests`.
