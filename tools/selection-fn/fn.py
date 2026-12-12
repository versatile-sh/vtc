#!/usr/bin/env python3
"""Mutation proof of the gotest selector: usage fn.py <fixtures-dir> <vtc-bin> <out.json> [<per-corpus-library> <per-corpus-test>].

Each mutation is committed on top of a pinned corpus; the packages whose tests fail on a full run are the truth, and the
packages the selector reaches must include every one of them. A missing package is a false negative."""
import json
import os
import re
import subprocess
import sys
import time

FIXTURES, VTC, OUT = sys.argv[1:4]
N_LIB = int(sys.argv[4]) if len(sys.argv) > 4 else 12
N_TEST = int(sys.argv[5]) if len(sys.argv) > 5 else 6
CORPORA = ["echo", "cobra", "readpath", "readpath-env", "readpath-goflags"]
STEP_ENV = {"readpath-env": "        env:\n          VTC_PROOF: \"1\"\n"}
PROCESS_ENV = {"readpath-goflags": {"GOFLAGS": "-vet=off"}}
ENGINES = {"vxc": "gotest", "golist": "{by: gotest, engine: golist}"}
ENV = dict(os.environ, GOFLAGS="", GIT_AUTHOR_NAME="m", GIT_AUTHOR_EMAIL="m@example.invalid", GIT_COMMITTER_NAME="m", GIT_COMMITTER_EMAIL="m@example.invalid")
LIB = '\nfunc init() { panic("vtc-mutation") }\n'
TEST = '\nfunc TestVtcMutation(t *testing.T) { t.Fatal("vtc-mutation") }\n'


def run(args, cwd, env=None):
    start = time.monotonic()
    p = subprocess.run(args, cwd=cwd, env=dict(ENV, **(env or {})), capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr, time.monotonic() - start


def git(cwd, *args):
    code, out, _ = run(["git", *args], cwd)
    if code != 0:
        sys.exit("git %s: %s" % (" ".join(args), out))
    return out


def fails(text):
    return set(re.findall(r"^FAIL[ \t]+(\S+)", text, re.M))


def spread(items, n):
    items = sorted(items)
    if len(items) <= n:
        return items
    return [items[i * len(items) // n] for i in range(n)]


def decision(text):
    def walk(node):
        if isinstance(node, dict):
            if node.get("id") == "test" and "decision" in node:
                yield node
            for v in node.values():
                yield from walk(v)
        elif isinstance(node, list):
            for v in node:
                yield from walk(v)

    start = text.index("{")
    found = list(walk(json.loads(text[start:])))
    return found[0] if found else None


READPATH = {
    "go.mod": "module readpath\n\ngo 1.22\n",
    "a/a.go": 'package a\n\nconst Marker = "v1"\n',
    "b/b.go": "package b\n",
    "b/b_test.go": 'package b\n\nimport (\n\t"os"\n\t"strings"\n\t"testing"\n)\n\nfunc TestSiblingSource(t *testing.T) {\n\tdata, err := os.ReadFile("../a/a.go")\n\tif err != nil || !strings.Contains(string(data), `"v1"`) {\n\t\tt.Fatal("a/a.go no longer holds v1")\n\t}\n}\n',
}


def readpath(cwd):
    os.makedirs(cwd, exist_ok=True)
    git(cwd, "init", "-q")
    for rel, text in READPATH.items():
        os.makedirs(os.path.dirname(os.path.join(cwd, rel)) or cwd, exist_ok=True)
        with open(os.path.join(cwd, rel), "w") as f:
            f.write(text)
    with open(os.path.join(cwd, ".git", "info", "exclude"), "a") as f:
        f.write(".shinsoku\n")
    git(cwd, "add", "-A")
    git(cwd, "commit", "-qm", "readpath")


def candidates(cwd):
    if os.path.basename(cwd).startswith("readpath"):
        return ["a/a.go"], []
    files = git(cwd, "ls-files", "*.go").split()
    files = [f for f in files if "testdata/" not in f and not f.startswith("vendor/") and f != "shinsoku.yml"]
    lib = [f for f in files if not f.endswith("_test.go")]
    tests = [f for f in files if f.endswith("_test.go") and '"testing"' in open(os.path.join(cwd, f), errors="replace").read()]
    return spread(lib, N_LIB), spread(tests, N_TEST)


def mutate(cwd, rel):
    path = os.path.join(cwd, rel)
    if os.path.basename(cwd).startswith("readpath"):
        text = open(path).read().replace("v1", "v2")
        open(path, "w").write(text)
    else:
        with open(path, "a") as f:
            f.write(TEST if rel.endswith("_test.go") else LIB)
    git(cwd, "commit", "-qam", "mutation " + rel)


def undo(cwd):
    git(cwd, "reset", "-q", "--hard", "HEAD~1")


def main():
    rows = []
    errors = []
    for corpus in CORPORA:
        cwd = os.path.join(FIXTURES, corpus)
        if corpus.startswith("readpath"):
            readpath(cwd)
        penv = PROCESS_ENV.get(corpus)
        _, listing, _ = run(["go", "list", "./..."], cwd, penv)
        packages = set(listing.split())
        code, text, base_wall = run(["go", "test", "-count=1", "./..."], cwd, penv)
        baseline = fails(text)
        lib, tests = candidates(cwd)
        truth = {}
        for engine, select in ENGINES.items():
            with open(os.path.join(cwd, "shinsoku.yml"), "w") as f:
                f.write(
                    "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n"
                    "%s        select: %s\n        split:\n          by: gotest\n          shards: 2\n          tests: true\n          flags: \"-count=1\"\n" % (STEP_ENV.get(corpus, ""), select)
                )
            git(cwd, "add", "shinsoku.yml")
            git(cwd, "commit", "-qm", "config " + engine)
            for rel in lib + tests:
                mutate(cwd, rel)
                if rel not in truth:
                    _, text, full_wall = run(["go", "test", "-count=1", "./..."], cwd, penv)
                    truth[rel] = (fails(text) - baseline, full_wall)
                want, full_wall = truth[rel]
                code, text, sel_wall = run([VTC, "plan", "--affected", "--since", "HEAD~1", "--force-selection", "--json", "--cwd", cwd], cwd, penv)
                row = {"corpus": corpus, "engine": engine, "file": rel, "kind": "test" if rel.endswith("_test.go") else "library", "truth": sorted(want), "full_wall": full_wall, "select_wall": sel_wall}
                try:
                    d = decision(text)
                except (ValueError, json.JSONDecodeError):
                    d = None
                if code != 0 or d is None:
                    row.update(decision="error", selected=sorted(packages), error=text[-300:])
                    errors.append(corpus + " " + engine + " " + rel + ": " + text[-200:])
                else:
                    kind = d["decision"]
                    chosen = packages if kind == "affected" else set(d.get("units") or []) if kind == "narrowed" else set()
                    row.update(decision=kind, selected=sorted(chosen), rule=d.get("rule", ""))
                chosen = set(row["selected"])
                row["false_negatives"] = sorted(want - chosen)
                if chosen:
                    _, text, row["run_wall"] = run(["go", "test", "-count=1", *sorted(chosen)], cwd, penv)
                    row["run_failures"] = sorted(fails(text) - baseline)
                else:
                    row["run_wall"], row["run_failures"] = 0.0, []
                row["verdict_equal"] = set(row["run_failures"]) == want
                rows.append(row)
                undo(cwd)
            git(cwd, "reset", "-q", "--hard", "HEAD~1")
        rows.append({"corpus": corpus, "engine": "baseline", "full_wall": base_wall, "packages": len(packages), "baseline_failures": sorted(baseline)})
    with open(OUT, "w") as f:
        json.dump(rows, f, indent=1)
    summarize(rows)
    failures = list(errors)
    for r in rows:
        if r.get("engine") == "vxc" and r.get("false_negatives"):
            failures.append("false negative: %s %s %s" % (r["corpus"], r["file"], r["false_negatives"]))
    totals = {r["corpus"]: r["packages"] for r in rows if r.get("engine") == "baseline"}
    for corpus in ("echo", "cobra"):
        if not any(len(r["selected"]) < totals[corpus] for r in rows if r.get("corpus") == corpus and r.get("engine") == "vxc"):
            failures.append("vxc narrowed nothing on " + corpus)
    for corpus in CORPORA:
        if corpus.startswith("readpath") and not any(r["false_negatives"] for r in rows if r.get("corpus") == corpus and r.get("engine") == "golist"):
            failures.append("go list was expected to miss the test that reads a sibling .go file in " + corpus)
    for f in failures:
        print("FAIL " + f)
    sys.exit(1 if failures else 0)


def summarize(rows):
    print("| corpus | engine | mutations | all | narrowed | false negatives | verdicts equal | full wall s | selected wall s | select s |")
    print("|---|---|---|---|---|---|---|---|---|---|")
    for corpus in CORPORA:
        for engine in ENGINES:
            rs = [r for r in rows if r.get("corpus") == corpus and r.get("engine") == engine]
            if not rs:
                continue
            fn = sum(len(r["false_negatives"]) for r in rs)
            eq = sum(1 for r in rs if r["verdict_equal"])
            print("| %s | %s | %d | %d | %d | %d | %d/%d | %.1f | %.1f | %.2f |" % (
                corpus, engine, len(rs), sum(1 for r in rs if r["decision"] == "affected"), sum(1 for r in rs if r["decision"] == "narrowed"),
                fn, eq, len(rs), sum(r["full_wall"] for r in rs), sum(r["run_wall"] for r in rs), sum(r["select_wall"] for r in rs)))


main()
