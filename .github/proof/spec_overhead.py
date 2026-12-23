import argparse
import hashlib
import json
import os
import platform
import shutil
import statistics
import subprocess
import sys
import time
from datetime import datetime

WORDS = ["checkout", "cart", "login", "search", "profile", "orders", "billing", "admin"]
SHARDS = {50: 2, 500: 10, 5000: 50}
SECOND = 10**9


def instant(text):
    head, _, tail = text.rstrip("Z").partition(".")
    return int(datetime.fromisoformat(head + "+00:00").timestamp()) * SECOND + int((tail or "0").ljust(9, "0")[:9])


def run(argv, cwd, env, expect=(0,)):
    with open(os.path.join(cwd, ".vtc", "output.txt"), "w+") as out:
        begin = time.time_ns()
        proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=out, stderr=subprocess.STDOUT)
        _, status, used = os.wait4(proc.pid, 0)
        end = time.time_ns()
        proc.returncode = os.waitstatus_to_exitcode(status)
        if proc.returncode not in expect:
            out.seek(0)
            sys.exit(f"{argv} exited {proc.returncode}\n{out.read()[-4000:]}")
    return {"begin": begin, "end": end, "ms": (end - begin) / 1e6, "cpu_ms": (used.ru_utime + used.ru_stime) * 1000, "rss_mb": used.ru_maxrss / 1024}


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)


def corpus(root, n):
    shutil.rmtree(root, ignore_errors=True)
    specs = []
    for i in range(n):
        area, name = f"area-{i // 25:03d}", f"{WORDS[i % len(WORDS)]}-{i:05d}"
        specs.append(f"e2e/{area}/{name}.spec.ts")
        for f in [specs[-1]] + [f"src/{area}/{name}/{part}" for part in ("index.ts", "model.ts", "view.tsx", "view.css")]:
            path = os.path.join(root, f)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "wb") as out:
                out.truncate(1500 + (i * 7919) % 4500)
    split = 'by: spec, shards: 1, files: ["e2e/**/*.spec.ts"], command: "standin {results} {specs}"'
    write(os.path.join(root, "vtc.yml"), "version: 1\ngates:\n  check:\n    steps:\n"
          f"      - {{id: each, run: standin . e2e, split: {{{split}, process: spec}}}}\n"
          f"      - {{id: whole, run: standin . e2e, split: {{{split}}}}}\n")
    write(os.path.join(root, ".gitignore"), ".vtc/\n")
    for task in ("each", "whole"):
        units = {s: {"samples": [{"ms": 5000 + (i * 104729 + k * 311) % 55000, "at": f"2026-12-0{k + 1}T00:00:00Z", "pass": True} for k in range(5)]} for i, s in enumerate(specs)}
        write(os.path.join(root, ".vtc", f"times-{task}.json"), json.dumps({"schema": 2, "keep": 5, "step": task, "splitter": "spec", "units": units}))
    for args in (["init", "-q"], ["add", "-A"], ["-c", "user.email=bench@example.invalid", "-c", "user.name=bench", "commit", "-q", "-m", "corpus"]):
        subprocess.run(["git", *args], cwd=root, check=True)
    return specs


def read_progress(folder):
    with open(os.path.join(folder, "progress.ndjson")) as f:
        lines = [json.loads(line) for line in f]
    running = {l["spec"]: instant(l["at"]) for l in lines if l.get("status") == "running"}
    done = {l["spec"]: instant(l["at"]) for l in lines if l["type"] == "spec" and l["status"] != "running"}
    return instant(lines[0]["at"]), instant(lines[-1]["at"]), running, done


def read_tools(log):
    tools = []
    with open(log) as f:
        for line in f:
            start, end, _, spec = line.split()
            tools.append((spec, int(start), int(end)))
    return tools


def spread(values):
    ms = sorted(v / 1e6 for v in values)
    tenth = max(1, len(values) // 10)
    return {"sum": sum(ms), "median": statistics.median(ms), "p90": ms[int(len(ms) * 0.9)], "first": statistics.mean(values[:tenth]) / 1e6, "last": statistics.mean(values[-tenth:]) / 1e6}


def phases(got, folder, log):
    told, ended, running, done = read_progress(folder)
    tools = read_tools(log)
    if not running:
        (_, start, end), = tools
        return {"before": (told - got["begin"]) / 1e6, "spawn": (start - told) / 1e6, "tool": (end - start) / 1e6, "after": (got["end"] - end) / 1e6}
    order = [spec for spec, _, _ in tools]
    out = {
        "before": (told - got["begin"]) / 1e6,
        "spawn": spread([start - running[spec] for spec, start, _ in tools]),
        "tool": spread([end - start for _, start, end in tools]),
        "read": spread([done[spec] - end for spec, _, end in tools]),
        "after": (got["end"] - done[order[-1]]) / 1e6,
        "record": (ended - done[order[-1]]) / 1e6,
    }
    if len(order) > 1:
        out["next"] = spread([running[b] - done[a] for a, b in zip(order, order[1:])])
        out["gap"] = spread([b[1] - a[2] for a, b in zip(tools, tools[1:])])
    return out


class Bench:
    def __init__(self, vtc, root, n):
        self.vtc, self.root, self.n, self.log = vtc, root, n, os.path.join(root, ".vtc", "tools.log")
        self.env = {**os.environ, "STANDIN_LOG": self.log, "STANDIN_TESTS": "8"}
        self.rows = []

    def path(self, name):
        return os.path.join(self.root, ".vtc", name)

    def keep(self, cell, got, **more):
        self.rows.append({"specs": self.n, "cell": cell, **{k: v for k, v in got.items() if k not in ("begin", "end")}, **more})

    def command(self, cell, *args, expect=(0,)):
        self.keep(cell, run([self.vtc, *args], self.root, self.env, expect))

    def plan(self, cell, task, shards, out):
        self.command(cell, "spec", "plan", task, "--shards", str(shards), "--times", self.path(f"times-{task}.json"), "--out", self.path(out))

    def shard(self, cell, plan, index, folder, *more):
        if os.path.exists(self.log):
            os.remove(self.log)
        got = run([self.vtc, "spec", "test", "--plan", self.path(plan), "--shard", str(index), "--out", self.path(folder), *more], self.root, self.env)
        self.keep(cell, got, phases=phases(got, self.path(folder), self.log))

    def loop(self, cell, specs, body):
        listing, results = self.path("loop.txt"), self.path("loop")
        os.makedirs(results, exist_ok=True)
        write(listing, "\n".join(specs) + "\n")
        if os.path.exists(self.log):
            os.remove(self.log)
        got = run(["sh", "-c", f'while read -r s; do {body}; done < "$L"'], self.root, {**self.env, "L": listing, "R": results})
        tools = read_tools(self.log)
        self.keep(cell, got, phases={"gap": spread([b[1] - a[2] for a, b in zip(tools, tools[1:])]), "tool": spread([end - start for _, start, end in tools])})


def measure(vtc, root, n, reps, alone):
    specs, bench, shards = corpus(root, n), Bench(vtc, root, n), SHARDS[n]
    size = n // shards
    for rep in range(reps + 1):
        if rep == 1:
            bench.rows.clear()
        bench.keep("harness", run(["/bin/true"], root, bench.env))
        bench.command("start", "spec", "-h", expect=(0, 2))
        bench.plan("plan", "each", shards, "plan-each.json")
        bench.plan("plan whole", "whole", shards, "plan-whole.json")
        bench.shard("shard each", "plan-each.json", 0, "shard-each")
        bench.shard("shard each, --earlier", "plan-each.json", 0, "shard-earlier", "--earlier", ".vtc/nothing")
        bench.shard("shard whole", "plan-whole.json", 0, "shard-whole")
        bench.loop("loop sh", specs[:size], 'sh -c "standin $R $s"')
        bench.loop("loop", specs[:size], 'standin "$R" "$s"')
    for i in range(shards):
        bench.shard("all shards", "plan-each.json", i, f"records/{i}")
    for _ in range(reps):
        bench.command("merge", "spec", "times", "merge", self_path(root, "records"), self_path(root, "times-each.json"), "--out", self_path(root, "merged.json"))
        bench.command("check", "spec", "check", self_path(root, "plan-each.json"), self_path(root, "records"), "--junit", self_path(root, "junit.xml"), "--summary", self_path(root, "summary.md"))
    bench.plan("plan one", "each", 1, "one-each.json")
    bench.plan("plan one whole", "whole", 1, "one-whole.json")
    for _ in range(alone):
        bench.shard("one machine each", "one-each.json", 0, "one-each")
        bench.shard("one machine whole", "one-whole.json", 0, "one-whole")
        bench.loop("one machine loop sh", specs, 'sh -c "standin $R $s"')
    return bench.rows


def self_path(root, name):
    return os.path.join(root, ".vtc", name)


def middle(rows, cell, n, pick):
    values = [pick(r) for r in rows if r["cell"] == cell and r["specs"] == n]
    return f"{statistics.median(values):.2f} ({min(values):.2f} to {max(values):.2f})"


def table(rows, sizes):
    lines = ["| ms: median (lowest to highest) | " + " | ".join(f"{n} specs, {SHARDS[n]} shards" for n in sizes) + " |", "|---|" + "---|" * len(sizes)]

    def row(name, cell, pick):
        lines.append(f"| {name} | " + " | ".join(middle(rows, cell, n, pick) for n in sizes) + " |")

    def part(name, key=None):
        return lambda r: r["phases"][name] if key is None else r["phases"][name][key]

    row("harness, /bin/true", "harness", lambda r: r["ms"])
    row("start of vtc", "start", lambda r: r["ms"])
    row("plan", "plan", lambda r: r["ms"])
    row("plan, CPU", "plan", lambda r: r["cpu_ms"])
    row("plan, peak MB", "plan", lambda r: r["rss_mb"])
    for cell in ("shard each", "shard each, --earlier", "one machine each"):
        row(f"{cell}: wall", cell, lambda r: r["ms"])
        row(f"{cell}: before the first spec", cell, part("before"))
        row(f"{cell}: start a process, each spec", cell, part("spawn", "median"))
        row(f"{cell}: the stand-in, each spec", cell, part("tool", "median"))
        row(f"{cell}: read its results, each spec", cell, part("read", "median"))
        row(f"{cell}: to the next spec, each spec", cell, part("next", "median"))
        row(f"{cell}: between two tools, each spec", cell, part("gap", "median"))
        row(f"{cell}: after the last spec", cell, part("after"))
        row(f"{cell}: CPU", cell, lambda r: r["cpu_ms"])
        row(f"{cell}: peak MB", cell, lambda r: r["rss_mb"])
    for cell in ("shard whole", "one machine whole"):
        row(f"{cell}: wall", cell, lambda r: r["ms"])
        row(f"{cell}: before the command", cell, lambda r: r["phases"]["before"] + r["phases"]["spawn"])
        row(f"{cell}: the stand-in", cell, part("tool"))
        row(f"{cell}: after the command", cell, part("after"))
        row(f"{cell}: peak MB", cell, lambda r: r["rss_mb"])
    for cell in ("loop sh", "loop", "one machine loop sh"):
        row(f"{cell}: between two tools, each spec", cell, part("gap", "median"))
    for cell in ("merge", "check"):
        row(cell, cell, lambda r: r["ms"])
        row(f"{cell}, CPU", cell, lambda r: r["cpu_ms"])
        row(f"{cell}, peak MB", cell, lambda r: r["rss_mb"])
    return "\n".join(lines) + "\n"


def cpu_model():
    with open("/proc/cpuinfo") as f:
        return next((l.split(":", 1)[1].strip() for l in f if l.startswith("model name")), platform.machine())


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--vtc", required=True)
    ap.add_argument("--dir", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--specs", type=int, action="append", required=True)
    ap.add_argument("--reps", type=int, default=7)
    ap.add_argument("--alone", type=int, default=3)
    args = ap.parse_args()
    with open(args.vtc, "rb") as f:
        digest = hashlib.sha256(f.read()).hexdigest()
    head = {"cpu": cpu_model(), "cpus": os.cpu_count(), "kernel": platform.release(), "vtc_sha256": digest, "load_before": os.getloadavg()[0], "reps": args.reps, "alone": args.alone}
    rows = []
    for n in args.specs:
        rows += measure(args.vtc, os.path.join(args.dir, str(n)), n, args.reps, args.alone)
    head["load_after"] = os.getloadavg()[0]
    text = f"{head['cpu']}, {head['cpus']} CPUs, {args.reps} runs of each cell, {args.alone} on one machine\n\n" + table(rows, args.specs)
    os.makedirs(args.out, exist_ok=True)
    write(os.path.join(args.out, "raw.json"), json.dumps({"env": head, "rows": rows}))
    write(os.path.join(args.out, "summary.md"), text)
    sys.stdout.write(text)


if __name__ == "__main__":
    main()
