# Monorepo example

A small JavaScript repository with a shared package and two apps, tested by Jest and Playwright. It shows one `shinsoku.yml` running every app at once, a Playwright step split into shards, and a run that takes only the apps a change reaches.

The command is still installed as `shinsoku` (the rename to `vtc` is a later change).

## The layout

| Folder | Step | Runner | Tests | Test time | Reached by a change to |
|---|---|---|---|---|---|
| `packages/shared` | `shared` | Jest | 3 tests of 200 ms | 0.6 s | `packages/shared` |
| `apps/web` | `web` | Jest | 4 tests of 500 ms | 2 s | `apps/web`, `packages/shared` |
| `apps/admin` | `admin` | Playwright, 2 shards | 4 tests of 1 s in 2 files | 4 s | `apps/admin`, `packages/shared` |

Both apps load the shared package by a relative path. Each folder has its own `package.json` and lockfile, so install each one (`npm ci` in the three folders). A workspace layout works the same way: a step is a command run in its `dir`.

What a step reads is written in its `inputs`, as globs from this folder. A change that matches none of them leaves the step out; a change to `packages/shared` matches every step.

## What to expect

- **One after another** (Jest, Jest, then Playwright): about 0.6 + 2 + 4 = **6.6 s** of tests, plus three process starts.
- **Every app at once** (`shinsoku run`): the steps run side by side and the `admin` step runs as 2 shards of 2 s, so the run takes about the slowest step, **2 s**, plus starts.
- **Only what a change to `apps/web` reaches**: the `web` step, **2 s**; `shared` and `admin` are recorded as unaffected, never as passed.

## Commands

From this folder, inside a git repository:

```sh
shinsoku run --serial --label reference     # every step in file order, admin unsplit
shinsoku run --concurrency 3                # every step at once, admin as 2 shards
shinsoku compare                            # SAME for every step
shinsoku plan --affected --force-selection  # which steps the change since the default branch reaches, and why
shinsoku run --affected --force-selection   # run only those
```

`--affected` narrows a run only for a selection it trusts, and trust is earned by `shinsoku shadow`, which runs the selection next to the full run and counts how often they agree (see [Selection and trust](../../README.md#selection-and-how-it-earns-trust)). A fresh checkout has no trust yet, so this example passes `--force-selection` to show the narrowing at once; the run records that it was forced.

## In CI

The [`examples` workflow](../../.github/workflows/examples.yml) copies this folder into a repository of its own, so its only change is the one it makes. It runs the apps one after another, then every app at once with `compare`, then changes `apps/web/src/greet.js` and checks that the plan reaches `web` only and that the run takes only `web`, then changes `packages/shared/src/price.js` and checks that every step is reached. Its job summary is a table of wall time (Relógio), CPU time and peak memory for the three runs.
