---
title: "Selection contract"
seoTitle: "Hand vtc your own list of tests to run · vtc"
description: "A tool that knows which tests a change reaches can give vtc the list as JSON. vtc then balances, runs and checks exactly that set of tests."
updated: "2026-12-29"
---

## The selection contract (`vtc.selection/1`)

Any tool that knows which tests a change reaches can hand that answer to vtc, and vtc plans, runs and checks the shards of exactly that set with the same exactly-once proof a full plan has. The selector decides *what*; vtc decides *how*: balanced shards, `test --shard`, `check`, timings. `vtc plan <task> --shards n --select-from <file|->` reads the document (`-` reads standard input); the units are ids in the namespace of the step's splitter, which for `gotest` are Go import paths and top-level test names.

```json
{
  "schema": "vtc.selection/1",
  "task": "test",
  "splitter": "gotest",
  "head": "<full commit hash the selection was computed on>",
  "base": "<full commit hash it was compared with>",
  "all": false,
  "units": [
    {"id": "example.com/m/a"},
    {"id": "example.com/m/b", "tests": ["TestSave", "TestLoad"]}
  ],
  "selector": {"name": "<tool>", "version": "<version>"},
  "proof": {"ref": "<path or URL>", "digest": "sha256:<hex>"}
}
```

- **Fields.** `schema`, `task`, `splitter`, `head`, `base`, `all` and `units` are required; `selector` and `proof` are optional and opaque. A field not listed here is refused, so a typo never narrows silently.
- **`all`.** `true` plans the full listing and `units` must be empty; the plan still records the selection, so its summary says who decided that everything runs. `false` plans only `units`.
- **`units[].tests`.** Narrows a package to those top-level tests: the package is planned test by test, each shard runs them with an anchored `-run`, and `check` expects exactly them. A unit without `tests` runs whole. An empty `tests` list is refused.
- **What vtc still does.** `plan` lists the task with `go list` and the `_test.go` scan as always, then plans only the selected units. Every unit and test of the selection must be in that listing.
- **Refusals (exit 2, code `VTC-E031`, nothing written).** An unknown `schema` major version (this vtc reads `vtc.selection/1`), an unknown or missing field, a repeated unit or test, `units` together with `all: true`, a `task` or `splitter` other than the task's, a `head` other than the commit the plan is made on (a plan outside a git commit refuses every selection), a unit that is not in the listing, a test the package does not declare, and `--select-from` together with `--affected`.
- **Unselected units.** The plan records `selection.unselected` as a count and a digest of the sorted names (packages left out, and `package Test` for the tests left out of a narrowed package). They never count as passed.
- **Identity.** The digest of the selection file joins the plan identity: `check` refuses a record made under a plan of another selection, as it refuses any record of another plan, and a plan without `--select-from` carries no trace of one.
- **An empty selection.** `all: false` with no units writes a plan with `selection.empty: true` and empty shards. `test --shard i` starts no `go test`, writes an empty record and exits 0, and `check` exits 0 with the verdict `NOTHING SELECTED` (`"verdict": "nothing-selected"` in `check --json`), never `PASS`.
- **The summary.** `plan`, `check` (text and `--summary`) and `test --summary` print `narrowed: 34 of 185 units by <selector> <version>, base <short hash>, proof <ref>`, from the selector and proof the document carried.
- **What vtc does not verify.** `selector` and `proof` are copied into the plan and never interpreted: vtc does not check that the proof exists, that its digest matches, or that the selector is right to leave a unit out. It proves that the shards ran exactly the selection, not that the selection was enough.
