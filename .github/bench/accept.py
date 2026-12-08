import argparse
import json
import os
import statistics
import subprocess
import sys
import threading
import time

PAGE = os.sysconf("SC_PAGE_SIZE")


def rss(pid):
    try:
        with open(f"/proc/{pid}/statm") as f:
            return int(f.read().split()[1]) * PAGE / 1048576
    except OSError:
        return 0.0


def children(pid):
    out = []
    try:
        for task in os.listdir(f"/proc/{pid}/task"):
            try:
                with open(f"/proc/{pid}/task/{task}/children") as f:
                    out += [int(x) for x in f.read().split()]
            except OSError:
                pass
    except OSError:
        pass
    return out


def tree(pid):
    stack, total = [pid], 0.0
    while stack:
        cur = stack.pop()
        total += rss(cur)
        stack += children(cur)
    return total


def measure(argv, cwd, env):
    start = time.perf_counter()
    proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, start_new_session=True)
    state = {"peak": 0.0, "stop": False}

    def sample():
        while not state["stop"]:
            state["peak"] = max(state["peak"], tree(proc.pid))
            time.sleep(0.01)

    thread = threading.Thread(target=sample, daemon=True)
    thread.start()
    out = proc.stdout.read()
    _, status, usage = os.wait4(proc.pid, 0)
    wall = time.perf_counter() - start
    state["stop"] = True
    thread.join()
    return {"wall": wall, "cpu": usage.ru_utime + usage.ru_stime, "ram": state["peak"], "rc": os.waitstatus_to_exitcode(status), "out": out.decode(errors="replace")}


def git(cwd, *args):
    subprocess.run(["git", "-c", "user.email=bench@example.invalid", "-c", "user.name=bench", *args], cwd=cwd, check=True, stdout=subprocess.DEVNULL)


def configure(project, k):
    text = (
        "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n"
        f"        split:\n          by: gotest\n          shards: {k}\n          min: 0s\n          tests: true\n          flags: \"-count=1\"\n"
    )
    with open(os.path.join(project, "shinsoku.yml"), "w") as f:
        f.write(text)
    git(project, "add", "-A")
    git(project, "commit", "-q", "--allow-empty", "-m", f"acceptance k={k}")


def spread(walls):
    mean = statistics.mean(walls)
    return (max(walls) - mean) / mean if mean else 0.0


def spreads(samples):
    values = [x["spread"] for x in samples if x["spread"] is not None]
    if not values:
        return "n/a (the step ran unsplit)"
    return f"{statistics.median(values):.1%} ({max(values):.1%})"


def plain(project, env):
    return measure(["go", "test", "-count=1", "./..."], project, env)


def serial(binary, project, env):
    r = measure([binary, "run", "--serial", "--all", "--json", "--ui", "stream"], project, env)
    r["run"] = json.loads(r["out"])["name"] if r["rc"] == 0 else ""
    return r


def local(binary, project, k, env):
    r = measure([binary, "run", "--all", "--jobs", str(k), "--json", "--ui", "stream"], project, env)
    rep = json.loads(r["out"])
    r["run"] = rep["name"]
    walls = [s["wall_ms"] / 1000 for s in rep["steps"] if s.get("split_of") == "test"]
    r["shards"] = len(walls)
    r["spread"] = spread(walls) if len(walls) > 1 else None
    return r


def matrix(binary, project, k, env, rep):
    planned = measure([binary, "plan", "test", "--shards", str(k)], project, env)
    walls, cpu, ram, rcs, dirs = [], planned["cpu"], planned["ram"], [planned["rc"]], []
    for i in range(k):
        out = f".shinsoku/accept/{rep}/{i}"
        r = measure([binary, "test", "--shard", str(i), "--out", out], project, env)
        walls.append(r["wall"])
        cpu += r["cpu"]
        ram = max(ram, r["ram"])
        rcs.append(r["rc"])
        dirs.append(out)
    check = measure([binary, "check", ".shinsoku/plan.json", *dirs], project, env)
    rcs.append(check["rc"])
    prior = [".shinsoku/times.json"] if os.path.exists(os.path.join(project, ".shinsoku", "times.json")) else []
    merged = measure([binary, "times", "merge", *prior, *dirs, "--out", ".shinsoku/times.json"], project, env)
    rcs.append(merged["rc"])
    return {"wall": planned["wall"] + max(walls), "cpu": cpu, "ram": ram, "rc": max(rcs), "spread": spread(walls), "check": check["out"]}


def train(binary, project, k, env):
    configure(project, k)
    for _ in range(2):
        local(binary, project, k, env)
        matrix(binary, project, k, env, "train")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--bin", required=True)
    ap.add_argument("--project", action="append", required=True, help="name=dir")
    ap.add_argument("--k", type=int, default=4)
    ap.add_argument("--n", type=int, default=5)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    env = dict(os.environ)
    env.pop("GOFLAGS", None)
    env["CI"] = "true"
    columns = ["go test ./...", "run --serial", f"run, {args.k} shards", f"matrix, {args.k} jobs"]
    lines, raw, failed = [], [], []
    for spec in args.project:
        name, project = spec.split("=", 1)
        train(args.bin, project, args.k, env)
        samples = {c: [] for c in columns}
        verdicts = []
        for rep in range(args.n):
            results = [plain(project, env), serial(args.bin, project, env), local(args.bin, project, args.k, env), matrix(args.bin, project, args.k, env, rep)]
            cmp = measure([args.bin, "compare", results[1]["run"], results[2]["run"]], project, env)
            same = cmp["rc"] == 0 and "SAME" in cmp["out"]
            verdicts.append(same)
            if not same:
                failed.append(f"{name} rep {rep}: compare\n{cmp['out']}")
            if results[2]["shards"] < 2:
                failed.append(f"{name} rep {rep}: the sharded run ran {results[2]['shards']} shard, so compare proved nothing about sharding")
            if results[3]["rc"] != 0:
                failed.append(f"{name} rep {rep}: matrix check\n{results[3]['check']}")
            for c, r in zip(columns, results):
                samples[c].append(r)
                raw.append({"project": name, "rep": rep, "tool": c, **{k: v for k, v in r.items() if k not in ("out", "check")}, "compare_same": same})
        lines.append(f"{name}: k={args.k}, n={args.n}, medians. Relógio of the matrix = plan + slowest shard; its CPU = plan + every shard; RAM = peak process-tree RSS.")
        lines.append("")
        lines.append("| | " + " | ".join(columns) + " |")
        lines.append("|---|" + "---|" * len(columns))
        for row, key, fmt in (("Relógio (s)", "wall", "{:.2f}"), ("CPU (s)", "cpu", "{:.2f}"), ("RAM (MB)", "ram", "{:.0f}")):
            cells = [fmt.format(statistics.median(x[key] for x in samples[c])) for c in columns]
            lines.append(f"| {row} | " + " | ".join(cells) + " |")
        loc = samples[columns[2]]
        mat = samples[columns[3]]
        lines.append("")
        lines.append(f"compare serial vs sharded: {sum(verdicts)}/{len(verdicts)} SAME; shards per run: {sorted({x['shards'] for x in loc})}")
        lines.append(f"slowest shard above the mean, median (max): run {spreads(loc)}, matrix {spreads(mat)}")
        rcs = sorted({c for c in columns for x in samples[c] if x["rc"] != 0})
        lines.append("exit codes non-zero in: " + (", ".join(rcs) if rcs else "none"))
        lines.append("")
    text = "\n".join(lines) + "\n"
    if failed:
        text += "\nFailures:\n\n```\n" + "\n".join(failed) + "\n```\n"
    with open(os.path.join(args.out, "summary.md"), "w") as f:
        f.write(text)
    with open(os.path.join(args.out, "raw.json"), "w") as f:
        json.dump(raw, f, indent=1)
    sys.stdout.write(text)
    if failed:
        sys.exit(1)


main()
