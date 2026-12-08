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
    proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    state = {"peak": 0.0, "stop": False}

    def sample():
        while not state["stop"]:
            state["peak"] = max(state["peak"], tree(proc.pid))
            time.sleep(0.01)

    thread = threading.Thread(target=sample, daemon=True)
    thread.start()
    _, status, usage = os.wait4(proc.pid, 0)
    wall = time.perf_counter() - start
    state["stop"] = True
    thread.join()
    return {"wall": wall, "cpu": usage.ru_utime + usage.ru_stime, "ram": state["peak"], "rc": os.waitstatus_to_exitcode(status)}


def run(argv, cwd, env):
    subprocess.run(argv, cwd=cwd, env=env, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def git(cwd, *args):
    subprocess.run(["git", "-c", "user.email=bench@example.invalid", "-c", "user.name=bench", *args], cwd=cwd, check=True, stdout=subprocess.DEVNULL)


def configure(project, k):
    text = (
        "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n"
        f"        split:\n          by: gotest\n          shards: {k}\n          tests: true\n          flags: \"-count=1\"\n"
    )
    with open(os.path.join(project, "shinsoku.yml"), "w") as f:
        f.write(text)
    git(project, "add", "-A")
    git(project, "commit", "-q", "--allow-empty", "-m", f"bench k={k}")


def train(binary, project, env):
    configure(project, 4)
    run([binary, "plan", "test", "--shards", "4"], project, env)
    dirs = []
    for i in range(4):
        out = f".shinsoku/train/{i}"
        subprocess.run([binary, "test", "--shard", str(i), "--out", out], cwd=project, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        dirs.append(out)
    run([binary, "times", "merge", *dirs, "--out", ".shinsoku/times.json"], project, env)


def one(binary, extra, project, k, env):
    configure(project, k)
    planned = measure([binary, "plan", "test", "--shards", str(k)], project, env)
    walls, cpu, ram, rcs = [], planned["cpu"], planned["ram"], [planned["rc"]]
    for i in range(k):
        r = measure([binary, "test", "--shard", str(i), "--out", f".shinsoku/s{i}", *extra], project, env)
        walls.append(r["wall"])
        cpu += r["cpu"]
        ram = max(ram, r["ram"])
        rcs.append(r["rc"])
    return {"wall": planned["wall"] + max(walls), "cpu": cpu, "ram": ram, "rc": max(rcs)}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--main", required=True)
    ap.add_argument("--pr", required=True)
    ap.add_argument("--project", action="append", required=True, help="name=dir")
    ap.add_argument("--k", type=int, action="append", required=True)
    ap.add_argument("--n", type=int, default=5)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    env = dict(os.environ)
    env.pop("GOFLAGS", None)
    columns = [("main", args.main, []), ("PR --workers 1", args.pr, ["--workers", "1"]), ("PR", args.pr, [])]
    lines = []
    raw = []
    for spec in args.project:
        name, project = spec.split("=", 1)
        train(args.main, project, env)
        for k in args.k:
            for _, binary, extra in columns:
                one(binary, extra, project, k, env)
            samples = {c[0]: [] for c in columns}
            for rep in range(args.n):
                for label, binary, extra in columns:
                    r = one(binary, extra, project, k, env)
                    samples[label].append(r)
                    raw.append({"project": name, "k": k, "tool": label, "rep": rep, **r})
            lines.append(f"{name}, k={k}, n={args.n}, medians (wall = plan + slowest shard, CPU = all shards + plan, RAM = peak process-tree RSS)")
            lines.append("")
            lines.append("| | " + " | ".join(c[0] for c in columns) + " |")
            lines.append("|---|" + "---|" * len(columns))
            for row, key, fmt in (("Relógio (s)", "wall", "{:.2f}"), ("CPU (s)", "cpu", "{:.2f}"), ("RAM (MB)", "ram", "{:.0f}")):
                cells = [fmt.format(statistics.median(x[key] for x in samples[c[0]])) for c in columns]
                lines.append(f"| {row} | " + " | ".join(cells) + " |")
            failing = sorted({c[0] for c in columns for x in samples[c[0]] if x["rc"] != 0})
            lines.append("")
            lines.append("exit codes non-zero in: " + (", ".join(failing) if failing else "none"))
            lines.append("")
    text = "\n".join(lines) + "\n"
    with open(os.path.join(args.out, "summary.md"), "w") as f:
        f.write(text)
    with open(os.path.join(args.out, "raw.json"), "w") as f:
        json.dump(raw, f, indent=1)
    sys.stdout.write(text)


if __name__ == "__main__":
    main()
