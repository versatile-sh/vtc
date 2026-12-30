---
title: "Steps to copy"
seoTitle: "vtc.yml for pytest, RSpec, Gradle, Maven, .NET · vtc"
description: "Copy a vtc.yml for pytest, RSpec, WebdriverIO, Gradle, Maven, .NET or cargo nextest. Each one ran in CI with passing and failing tests."
updated: "2026-12-29"
---

Each `vtc.yml` below ran in CI on a small project of its kind through `vtc spec plan`, two shards and `vtc spec check`: once with every test passing, and once with a failing test, which the check must name. The options and the rules of the proof are in the [README](/docs/spec-runners).

Change the paths, the task name and the number of shards, then prove the split against one serial run:

```sh
vtc run --serial --label reference    # every spec in one run
vtc run                               # the shards
vtc compare                           # SAME: the same tests with the same results
```

| Stack | Ran with |
|---|---|
| [pytest](#pytest) | pytest 9.0.2 |
| [RSpec](#rspec) | rspec 3.13.2, rspec_junit_formatter 0.6.0 |
| [WebdriverIO](#webdriverio) | WebdriverIO 9 with Mocha |
| [Gradle](#gradle) | Gradle 9.9.3, JUnit 6.1.3, JDK 17 |
| [Maven](#maven) | Maven 3.10.2, Surefire 3.7.0, JUnit 6.1.3, JDK 17 |
| [.NET](#net) | .NET SDK 10.0.404, xunit 2.9.3, JunitXml.TestLogger 8.1.0 |
| [cargo nextest](#cargo-nextest) | cargo 1.100.1, cargo-nextest 0.9.154 |

Each step runs its command once for a whole shard. A runner that starts fast can run once for each spec instead, with `process: spec` and the same `command`: vtc then tells each spec as it starts and ends in the [progress file](/docs/spec-runners), and a shard that is [cancelled](/docs/spec-runners) keeps the specs that ended.

## Split by file

### pytest

```yaml
version: 1
gates:
  check:
    steps:
      - id: api-tests
        run: pytest tests
        split:
          by: spec
          shards: 4
          files: ["tests/**/test_*.py"]
          command: pytest {specs} --junitxml={results}/junit.xml
```

Leave `junit_family` at its default. With `xunit1`, a test that a class inherits from another spec file names both files, and vtc refuses it.

### RSpec

```yaml
version: 1
gates:
  check:
    steps:
      - id: specs
        run: rspec
        split:
          by: spec
          shards: 4
          list: git ls-files 'spec/*_spec.rb'
          command: rspec {specs} --format RspecJunitFormatter --out {results}/rspec.xml
```

In `git ls-files`, `*` also matches `/`, so the pattern reaches every folder under `spec`.

### WebdriverIO

```yaml
version: 1
gates:
  check:
    steps:
      - id: ui
        run: npx wdio run wdio.conf.js
        split:
          by: spec
          shards: 4
          files: ["test/**/*.js"]
          each: --spec {}
          command: JUNIT_DIR={results} npx wdio run wdio.conf.js {specs}
```

The JUnit reporter ends its files in `.log` unless told otherwise, so name them in `wdio.conf.js`:

```js
reporters: [['junit', { outputDir: process.env.JUNIT_DIR, outputFileFormat: (o) => `wdio-${o.cid}.xml` }]]
```

## Split by name

Gradle, Maven, `dotnet` and cargo build into folders of the checkout, so two shards on one machine would write over each other. Give each shard a machine: keep `shards: 1` in `vtc.yml` and set the number where CI plans, with `vtc spec plan unit-tests --shards 4`.

Gradle, Maven and nextest also keep the reports of an earlier run there. Their steps remove them first, so a build that fails leaves no report instead of an old one.

A filter must match the one name it is given and no longer one. The recipes below keep `CartTest` from running `CartTestExtra` too; a looser filter, such as `--tests {}*`, ran it, and the shard failed because it ran a class it was not given.

### Gradle

```yaml
version: 1
gates:
  check:
    steps:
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

A class is listed by its file, so nested classes run and count with the class that holds them. `--rerun` makes Gradle run the tests again when nothing changed. This step ran on one module; a build of many needs a `list`, a filter and report paths that cover all of them.

### Maven

```yaml
version: 1
gates:
  check:
    steps:
      - id: unit-tests
        run: mvn -B test
        split:
          by: spec
          unit: name
          shards: 1
          list: find src/test/java -name '*Test*.java' | sed 's|^src/test/java/||; s|\.java$||; s|/|.|g'
          join: comma
          command: mvn -B clean test -Dtest={specs}; s=$?; cp target/surefire-reports/TEST-*.xml {results}; exit $s
```

This step ran on one module, as the Gradle one did.

### .NET

```yaml
version: 1
gates:
  check:
    steps:
      - id: unit-tests
        run: dotnet test
        split:
          by: spec
          unit: name
          shards: 1
          list: out=$(dotnet test --list-tests) && printf '%s\n' "$out" | sed -n 's/(.*//; s/^    \(.*\)\.[^.]*$/\1/p' | sort -u
          each: FullyQualifiedName~{}.
          join: "|"
          command: dotnet test --filter {specs} --logger "junit;LogFileName={assembly}.{framework}.xml" --results-directory {results}
```

Add the package `JunitXml.TestLogger` to each test project. The point at the end of `each` is what keeps `CartTest` from matching `CartTestExtra`; a nested class is listed on its own, as `CartTest+Inner`.

A project with several target frameworks runs each class once per framework, which the shard refuses. Write a step for each framework, with `--framework net10.0` in `list` and in `command`.

### cargo nextest

```yaml
version: 1
gates:
  check:
    steps:
      - id: unit-tests
        run: cargo nextest run
        split:
          by: spec
          unit: name
          shards: 1
          list: out=$(cargo nextest list --message-format json) && printf '%s' "$out" | jq -r '."rust-suites" | to_entries[] | select(.value.testcases != {}) | .key'
          each: binary_id(={})
          join: " | "
          command: rm -f target/nextest/ci/junit.xml; cargo nextest run --profile ci --no-fail-fast -E {specs}; s=$?; cp target/nextest/ci/junit.xml {results}; exit $s
```

The unit is a test binary, and its `=` keeps `shop::cart` from matching `shop::cart_extra`. The report comes from a profile in `.config/nextest.toml`:

```toml
[profile.ci.junit]
path = "junit.xml"
```

## Another runner

It needs two things: an option that runs a chosen part of the suite, and JUnit XML that says in each case which part it belongs to. Write `list` or `files` and `command`, run the three commands at the top, and break one test on purpose: `vtc run` must fail and name it. When the reporter names a case in a way that fits no spec, or two, the shard fails and prints the `file`, the `classname` and the suite it read.
