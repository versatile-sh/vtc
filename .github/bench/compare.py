import argparse
import json
import os
import re
import shutil
import statistics
import subprocess
import sys
import time
import xml.etree.ElementTree as ET

SHARDS = 4
TIMEOUT = 2700


def run(argv, cwd, env, out=None):
    start = time.perf_counter()
    try:
        with open(out or os.devnull, "wb") as f:
            p = subprocess.run(argv, cwd=cwd, env=env, stdout=f, stderr=subprocess.STDOUT, timeout=TIMEOUT)
        rc = p.returncode
    except subprocess.TimeoutExpired:
        rc = 124
    return time.perf_counter() - start, rc


def must(argv, cwd, env=None):
    subprocess.run(argv, cwd=cwd, env=env, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def git(cwd, *args):
    must(["git", "-c", "user.email=bench@example.invalid", "-c", "user.name=bench", *args], cwd)


def parse_json_lines(lines):
    verdict, tests, cached = {}, {}, set()
    text = False
    for raw in lines:
        raw = raw.strip()
        if raw.startswith("{"):
            try:
                ev = json.loads(raw)
            except ValueError:
                continue
            pkg, act, test = ev.get("Package"), ev.get("Action"), ev.get("Test")
            if not pkg:
                continue
            if test is None:
                if act in ("pass", "fail"):
                    verdict[pkg] = act
                if act == "output" and "(cached)" in ev.get("Output", ""):
                    cached.add(pkg)
            elif "/" not in test and act in ("pass", "fail", "skip"):
                tests[(pkg, test)] = act
            continue
        m = re.match(r"^(ok|FAIL)\s+(\S+)\s", raw)
        if m and "[no test files]" not in raw:
            text = True
            verdict[m.group(2)] = "pass" if m.group(1) == "ok" else "fail"
            if "(cached)" in raw:
                cached.add(m.group(2))
    return verdict, tests, cached, text


def parse_junit(path):
    verdict, tests = {}, {}
    try:
        root = ET.parse(path).getroot()
    except (OSError, ET.ParseError):
        return verdict, tests
    for suite in root.iter("testsuite"):
        name = suite.get("name")
        cases = list(suite.iter("testcase"))
        if not cases:
            continue
        bad = any(c.find("failure") is not None or c.find("error") is not None for c in cases)
        verdict[name] = "fail" if bad else "pass"
        for c in cases:
            n = c.get("name", "")
            if "/" in n:
                continue
            st = "fail" if (c.find("failure") is not None or c.find("error") is not None) else ("skip" if c.find("skipped") is not None else "pass")
            tests[(name, n)] = st
    return verdict, tests


def load(files, kind):
    verdict, tests, cached = {}, {}, set()
    for f in files:
        if kind == "junit":
            v, t = parse_junit(f)
            c = set()
        else:
            try:
                with open(f, errors="replace") as fh:
                    v, t, c, _ = parse_json_lines(fh)
            except OSError:
                continue
        verdict.update(v)
        tests.update(t)
        cached |= c
    return verdict, tests, cached


class Bench:
    def __init__(self, a):
        self.a = a
        self.root = os.path.abspath(a.work)
        self.src = os.path.join(self.root, "src")
        self.cache = os.path.join(self.root, "cache")
        self.logs = os.path.join(self.root, "logs")
        os.makedirs(self.logs, exist_ok=True)
        self.base = {}
        self.proj = None
        self.sj = a.shard_job
        self.nx_projects = []
        self.picked = {}

    def env(self, tool, sub=None, extra=None):
        d = os.path.join(self.cache, tool, str(sub) if sub is not None else "x")
        e = dict(os.environ)
        for k in ("GOFLAGS", "GOCACHE", "VTC_VXTEST", "VTC_ENGINE"):
            e.pop(k, None)
        e.update(GOCACHE=d + "/go", XDG_CACHE_HOME=d + "/xdg", VXTEST_CACHE=d + "/vx", GOTOOLCHAIN="local",
                 NX_DAEMON="false", NX_NO_CLOUD="true", NX_TUI="false", CI="true", NO_COLOR="1")
        e.update(extra or {})
        return e

    def tree(self, tool):
        return os.path.join(self.root, "trees", tool)

    def setup(self):
        a = self.a
        os.makedirs(self.src)
        git(self.src, "init", "-q")
        git(self.src, "fetch", "-q", "--depth", "1", f"https://github.com/{a.repo}.git", a.sha)
        git(self.src, "checkout", "-q", "FETCH_HEAD")
        for t in TREES:
            shutil.copytree(self.src, self.tree(t), symlinks=True)
            with open(os.path.join(self.tree(t), ".git/info/exclude"), "a") as f:
                f.write(".vtc/\n.nx/\nnode_modules/\n")
        must(["go", "mod", "download"], self.src)
        self.setup_vtc()
        if a.train_only:
            shutil.copy(os.path.join(self.tree("vtc"), ".vtc/times.json"), os.path.join(a.out, f"times-{a.name}.json"))
            return
        self.pick_edits()
        self.setup_nx()
        for t in TREES:
            self.base[t] = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=self.tree(t), text=True).strip()

    def pick_edits(self):
        out = subprocess.check_output(["go", "list", "-json", "./..."], cwd=self.src, text=True, env=self.env("probe"))
        dec, i, pk = json.JSONDecoder(), 0, []
        while True:
            while i < len(out) and out[i].isspace():
                i += 1
            if i >= len(out):
                break
            o, i = dec.raw_decode(out, i)
            pk.append(o)
        paths = {p["ImportPath"] for p in pk}
        rev = {p: 0 for p in paths}
        for p in pk:
            for d in set(p.get("Deps") or []):
                if d in rev and d != p["ImportPath"]:
                    rev[d] += 1
        elig = [p for p in pk if p.get("GoFiles") and p["Name"] != "main" and "/internal" not in p["ImportPath"]]
        has_test = lambda p: bool(p.get("TestGoFiles") or p.get("XTestGoFiles"))
        core = max(elig, key=lambda p: (rev[p["ImportPath"]], p["ImportPath"]))
        leaves = [p for p in pk if p.get("GoFiles") and has_test(p) and rev[p["ImportPath"]] == 0]
        leaf = min(leaves, key=lambda p: (len(p["GoFiles"]), p["ImportPath"]))
        self.edits = {
            "leaf": os.path.join(leaf["Dir"], leaf["GoFiles"][0]),
            "core": os.path.join(core["Dir"], core["GoFiles"][0]),
        }
        self.picked = {"leaf": leaf["ImportPath"], "core": core["ImportPath"], "core_dependents": rev[core["ImportPath"]], "packages": len(pk)}

    def rel(self, tool, path):
        return os.path.join(self.tree(tool), os.path.relpath(path, self.src))

    def setup_vtc(self):
        tr = self.tree("vtc")
        with open(os.path.join(tr, "vtc.yml"), "w") as f:
            f.write(f"version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        select: gotest\n        split:\n          by: gotest\n          shards: {SHARDS}\n          tests: true\n")
        git(tr, "add", "-A")
        git(tr, "commit", "-q", "-m", "bench vtc config")
        if self.a.times:
            os.makedirs(os.path.join(tr, ".vtc"), exist_ok=True)
            shutil.copy(self.a.times, os.path.join(tr, ".vtc/times.json"))
            return
        e = self.env("vtc", "train")
        must([self.a.vtc, "plan", "test", "--shards", str(SHARDS)], tr, e)
        dirs = []
        for i in range(SHARDS):
            d = f".vtc/train/{i}"
            run([self.a.vtc, "test", "--shard", str(i), "--out", d], tr, self.env("vtc", i))
            dirs.append(d)
        must([self.a.vtc, "times", "merge", *dirs, "--out", ".vtc/times.json"], tr, e)

    def setup_nx(self):
        tr = self.tree("nx")
        for name in ("package.json", "nx.json", "project.json"):
            if os.path.exists(os.path.join(tr, name)):
                raise SystemExit(f"{name} already exists in the repository")
        with open(os.path.join(tr, "package.json"), "w") as f:
            json.dump({"name": "bench-nx", "private": True, "devDependencies": {"nx": self.a.nx, "@nx-go/nx-go": self.a.nxgo}}, f)
        with open(os.path.join(tr, "nx.json"), "w") as f:
            json.dump({"plugins": ["@nx-go/nx-go"]}, f)
        with open(os.path.join(tr, "project.json"), "w") as f:
            json.dump({"name": self.a.name}, f)
        must(["npm", "install", "--no-audit", "--no-fund", "--loglevel=error"], tr)
        git(tr, "add", "package.json", "nx.json", "project.json", "package-lock.json")
        git(tr, "commit", "-q", "-m", "bench nx config")
        nx = os.path.join(tr, "node_modules/.bin/nx")
        e = self.env("nx", "probe")
        shown = subprocess.run([nx, "show", "projects", "--json"], cwd=tr, env=e, text=True, capture_output=True)
        try:
            names = json.loads(shown.stdout)
        except ValueError:
            names = []
        if not names:
            sys.stderr.write(f"nx show projects: rc={shown.returncode}\nstdout={shown.stdout}\nstderr={shown.stderr}\n")
            rep = subprocess.run([nx, "report"], cwd=tr, env=e, text=True, capture_output=True)
            sys.stderr.write(rep.stdout + rep.stderr)
            raise SystemExit("nx inferred no project")
        self.proj = names[0]
        for n in names:
            info = json.loads(subprocess.check_output([nx, "show", "project", n, "--json"], cwd=tr, env=e, text=True))
            if info.get("root") == ".":
                self.proj = n
        self.nx_projects = names

    def apply(self, tool, case, rep):
        tr = self.tree(tool)
        base = self.base[tool]
        git(tr, "reset", "-q", "--hard", base)
        if case in ("leaf", "core"):
            with open(self.rel(tool, self.edits[case]), "a") as f:
                f.write(f"\nvar benchEdit{rep} = {rep}\n")
        elif case == "gomod":
            with open(os.path.join(tr, "go.mod"), "a") as f:
                f.write(f"\n// bench-edit {rep}\n")
            sumf = os.path.join(tr, "go.sum")
            if os.path.exists(sumf):
                lines = open(sumf).read().splitlines()
                with open(sumf, "a") as f:
                    f.write(lines[-1] + "\n")
        else:
            return
        git(tr, "add", "-A")
        git(tr, "commit", "-q", "-m", f"bench edit {case} {rep}")

    def wipe(self, tool):
        shutil.rmtree(os.path.join(self.cache, tool), ignore_errors=True)
        shutil.rmtree(os.path.join(self.tree(TREE_OF.get(tool, tool)), ".nx"), ignore_errors=True)

    def exec(self, tool, case, tag, prime=False):
        tr = self.tree(TREE_OF.get(tool, tool))
        a = self.a
        log = os.path.join(self.logs, f"{tool}-{tag}")
        os.makedirs(log, exist_ok=True)
        if tool == "gotest":
            w, rc = run(["go", "test", "-json", "./..."], tr, self.env("gotest"), log + "/o.json")
            return dict(wall=w, runner=w, rc=rc, files=[log + "/o.json"], kind="json")
        if tool == "gonaive":
            lw, _ = run(["go", "list", "./..."], tr, self.env("gonaive", "plan"), log + "/list.txt")
            pk = open(log + "/list.txt").read().split()
            ws, rcs, files = [], [], []
            for i in self.shard_ids():
                part = pk[i::SHARDS]
                if not part:
                    continue
                w, rc = run(["go", "test", "-json", *part], tr, self.env("gonaive", i), f"{log}/s{i}.json")
                ws.append(w), rcs.append(rc), files.append(f"{log}/s{i}.json")
            return dict(wall=lw + max(ws), runner=lw + sum(ws), shards=ws, rc=max(rcs), files=files, kind="json")
        if tool == "vxtest":
            w, rc = run([a.vxtest, "--all", "--no-config", "--", "-json"], tr, self.env("vxtest"), log + "/o.json")
            return dict(wall=w, runner=w, rc=rc, files=[log + "/o.json"], kind="json")
        if tool in ("vtc", "vtc-aff"):
            plan = [a.vtc, "plan", "test", "--shards", str(SHARDS)]
            if tool == "vtc-aff" and not prime:
                plan += ["--affected", "--base", "HEAD~1", "--force-selection"]
            pw, prc = run(plan, tr, self.env(tool, "plan"), log + "/plan.txt")
            ws, rcs, files = [], [prc], []
            for i in self.shard_ids():
                x = f"{log}/j{i}.xml"
                w, rc = run([a.vtc, "test", "--shard", str(i), "--out", f".vtc/{tag}-{i}", "--junit", x], tr, self.env(tool, i), f"{log}/s{i}.txt")
                ws.append(w), rcs.append(rc)
                if os.path.exists(x):
                    files.append(x)
            shard_cached = 0
            for i in self.shard_ids():
                try:
                    text = open(f"{log}/s{i}.txt", errors="replace").read()
                except OSError:
                    continue
                for m in re.finditer(r"(\d+) packages? \((\d+) cached\)", text):
                    shard_cached += int(m.group(2))
            return dict(wall=pw + max(ws), runner=pw + sum(ws), plan=pw, shards=ws, rc=max(rcs), files=files, kind="junit", shard_cached=shard_cached)
        nx = os.path.join(tr, "node_modules/.bin/nx")
        if tool == "nx-aff" and not prime:
            others = [n for n in self.nx_projects if n != self.proj]
            cmd = [nx, "affected", "-t", "test", "--base=HEAD~1", "--head=HEAD", "--outputStyle=stream-without-prefixes"]
            if others:
                cmd.append("--exclude=" + ",".join(others))
        else:
            cmd = [nx, "run-many", "-t", "test", "-p", self.proj, "--outputStyle=stream-without-prefixes"]
        w, rc = run(cmd, tr, self.env(tool), log + "/o.txt")
        return dict(wall=w, runner=w, rc=rc, files=[log + "/o.txt"], kind="json")

    def tools_for(self, case):
        edit = case in ("leaf", "core", "gomod")
        t = ["gotest", "gonaive", "vxtest", "vtc"]
        if edit:
            t.append("vtc-aff")
        t.append("nx-aff" if edit else "nx")
        if self.sj > 0:
            t = [x for x in t if x in SHARDED]
        return t

    def shard_ids(self):
        return [self.sj] if self.sj >= 0 else list(range(SHARDS))

    def cell(self, tool, case, tag, rep):
        r = self.exec(tool, case, tag)
        v, t, c = load(r["files"], r["kind"])
        if rep > 0:
            shutil.rmtree(os.path.join(self.logs, f"{tool}-{tag}"), ignore_errors=True)
        r.update(tool=tool, rep=rep, verdict=v, tests=-1 if tool.startswith("nx") else len(t), pkgs=len(v), cached=r.pop("shard_cached", len(c)),
                 tests_map={f"{k[0]} {k[1]}": s for k, s in t.items()})
        del r["files"]
        return r

    def judge(self, rows):
        g = next((r for r in rows if r["tool"] == "gotest"), None)
        if g is None:
            return
        gv = g["verdict"]
        for r in rows:
            rv = r["verdict"]
            if self.sj >= 0 and (r["tool"] in SHARDED or r["tool"] == "gotest"):
                r["parity"] = "pending"
                continue
            if r["tool"] == "gotest":
                r["parity"] = "ref"
            elif rv == gv and (g["rc"] == 0) == (r["rc"] == 0):
                r["parity"] = "same" if (r["tool"].startswith("nx") or r["tests_map"] == g["tests_map"]) else "same-pkgs-tests-differ"
            elif r["tool"].endswith("-aff") and rv and all(gv.get(p) == s for p, s in rv.items()):
                r["parity"] = "subset"
            else:
                r["parity"] = "DIFF"
                r["diff"] = sorted(p for p in set(gv) | set(rv) if gv.get(p) != rv.get(p))[:12]
        for r in rows:
            if r["parity"] != "pending":
                r.pop("verdict")
                r.pop("tests_map")

    def checkpoint(self, rows):
        os.makedirs(self.a.out, exist_ok=True)
        with open(os.path.join(self.a.out, f"{self.a.name}-{self.a.case}" + (f"-s{self.sj}" if self.sj >= 0 else "") + ".json"), "w") as f:
            json.dump({"shard_job": self.sj, "repo": self.a.name, "case": self.a.case, "sha": self.a.sha, "n": self.a.n, "reps_done": max(r["rep"] for r in rows) + 1,
                       "shards": SHARDS, "picked": self.picked, "nx_projects": self.nx_projects, "nx_project_used": self.proj, "rows": rows}, f, indent=1)

    def case(self, case):
        tools = self.tools_for(case)
        edit = case in ("leaf", "core", "gomod")
        rows = []
        if case != "cold":
            for t in tools:
                self.wipe(t)
                self.exec(t, case, f"prime-{t}", prime=True)
                shutil.rmtree(os.path.join(self.logs, f"{t}-prime-{t}"), ignore_errors=True)
        for rep in range(self.a.n):
            order = tools[rep % len(tools):] + tools[: rep % len(tools)]
            for t in order:
                if case == "cold":
                    self.wipe(t)
                if edit:
                    self.apply(TREE_OF.get(t, t), case, rep + 1)
                r = self.cell(t, case, f"{case}-{rep}", rep)
                rows.append(r)
                print(f"{self.a.name} {case} rep{rep} {t} wall={r['wall']:.2f} rc={r['rc']} pkgs={r['pkgs']} tests={r['tests']} cached={r['cached']}", flush=True)
            self.judge([r for r in rows if r["rep"] == rep])
            self.checkpoint(rows)
        return rows


SHARDED = ("gonaive", "vtc", "vtc-aff")
TOOLS = ["gotest", "gonaive", "vxtest", "vtc", "vtc-aff", "nx", "nx-aff"]
TREES = ["gotest", "gonaive", "vxtest", "vtc", "nx"]
TREE_OF = {"vtc-aff": "vtc", "nx-aff": "nx"}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--name", required=True)
    ap.add_argument("--repo", required=True)
    ap.add_argument("--sha", required=True)
    ap.add_argument("--case", required=True)
    ap.add_argument("--n", type=int, default=5)
    ap.add_argument("--work", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--vtc", required=True)
    ap.add_argument("--vxtest", required=True)
    ap.add_argument("--nx", required=True)
    ap.add_argument("--nxgo", required=True)
    ap.add_argument("--shard-job", type=int, default=-1)
    ap.add_argument("--times", default="")
    ap.add_argument("--train-only", action="store_true")
    a = ap.parse_args()
    b = Bench(a)
    os.makedirs(a.out, exist_ok=True)
    b.setup()
    if a.train_only:
        return
    rows = b.case(a.case)
    bad = [r for r in rows if r.get("parity") == "DIFF"]
    sys.stdout.write(f"parity DIFF cells: {len(bad)} of {len(rows)}\n")


if __name__ == "__main__":
    main()
