import argparse
import json
import os
import statistics
import subprocess
import sys
import threading
import time

STEP = "version: 1\ngates:\n  check:\n    steps:\n      - {id: e2e, run: npx cypress run, split: {by: cypress, shards: 1}}\n"
TIMES, PLAN, RECORDS = ".vtc/spec-times.json", ".vtc/spec-plan.json", ".vtc/spec"
KEYS = {"wall_s": "Wall time, s", "tests_s": "Sum of the times of the tests, s", "busy_cpus": "Processors in use", "peak_mb": "Peak memory, MB"}


def by_core():
    def core(cpu):
        with open(f"/sys/devices/system/cpu/cpu{cpu}/topology/core_id") as f:
            return int(f.read()), cpu

    return sorted(os.sched_getaffinity(0), key=core)


def cpu_model():
    with open("/proc/cpuinfo") as f:
        return next(line.split(":", 1)[1].strip() for line in f if line.startswith("model name"))


def busy():
    with open("/proc/stat") as f:
        user, nice, system, _, _, irq, soft, steal, *_ = (int(v) for v in f.readline().split()[1:])
    return (user + nice + system + irq + soft + steal) / os.sysconf("SC_CLK_TCK")


def available():
    with open("/proc/meminfo") as f:
        return next(int(line.split()[1]) for line in f if line.startswith("MemAvailable")) / 1024


def measure(argv, cwd):
    over, least = threading.Event(), [available()]

    def watch():
        while not over.wait(0.1):
            least.append(min(least[-1], available()))

    watcher = threading.Thread(target=watch, daemon=True)
    used, begin = busy(), time.monotonic()
    watcher.start()
    ran = subprocess.run(argv, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    wall = time.monotonic() - begin
    over.set()
    watcher.join()
    if ran.returncode:
        sys.exit(f"{argv} exited {ran.returncode}\n{ran.stdout[-6000:]}")
    return {"wall_s": wall, "busy_cpus": (busy() - used) / wall, "peak_mb": least[0] - least[-1]}


def site(cwd):
    server = subprocess.Popen(["node", "scripts/start.js"], cwd=cwd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for _ in range(300):
        if subprocess.run(["curl", "-sf", "-o", "/dev/null", "http://localhost:8080/"]).returncode == 0:
            return server
        time.sleep(0.2)
    server.kill()
    sys.exit("the site that the suite tests does not answer on port 8080")


def workers(vtc, cwd, n):
    def spec(*args):
        measure([vtc, "spec", *args], cwd)

    spec("plan", "e2e", "--shards", str(n))
    row = measure([vtc, "spec", "test", "--workers", str(n)], cwd)
    folders = [f"{RECORDS}/{shard}" for shard in range(n)]
    spec("check", PLAN, *folders)
    spec("times", "merge", *([TIMES] if os.path.exists(os.path.join(cwd, TIMES)) else []), *folders, "--out", TIMES)
    tests = []
    for folder in folders:
        with open(os.path.join(cwd, folder, "results.json")) as f:
            tests += [t.get("ms", 0) for s in json.load(f)["specs"] for t in s["tests"]]
    return {**row, "tests": len(tests), "tests_s": sum(tests) / 1000}


def table(rows, about):
    names = list(dict.fromkeys(r["way"] for r in rows))
    lines = [about, "", "| | " + " | ".join(names) + " |", "|---|" + "---:|" * len(names)]
    for key, title in KEYS.items():
        cells = []
        for name in names:
            got = [r[key] for r in rows if r["way"] == name and key in r]
            cells.append(f"{statistics.median(got):.1f} ({min(got):.1f} to {max(got):.1f})" if got else "")
        lines.append(f"| {title} | " + " | ".join(cells) + " |")
    return "\n".join(lines) + "\n\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--vtc", required=True)
    ap.add_argument("--dir", required=True)
    ap.add_argument("--cpus", type=int, required=True)
    ap.add_argument("--reps", type=int, required=True)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    os.sched_setaffinity(0, by_core()[:args.cpus])
    os.makedirs(os.path.join(args.dir, ".vtc"), exist_ok=True)
    with open(os.path.join(args.dir, "vtc.yml"), "w") as f:
        f.write(STEP)
    ways = {
        "npx cypress run": lambda: measure(["npx", "cypress", "run"], args.dir),
        "vtc, 1 shard": lambda: workers(args.vtc, args.dir, 1),
        "vtc, 2 shards, --workers 2": lambda: workers(args.vtc, args.dir, 2),
    }
    server = site(args.dir)
    try:
        for run in ways.values():
            run()
        rows = [{"way": way, **run()} for _ in range(args.reps) for way, run in ways.items()]
    finally:
        server.kill()
    tests = next(r["tests"] for r in rows if "tests" in r)
    text = table(rows, f"{tests} tests, {args.cpus} processors of {cpu_model()}, median of {args.reps} runs (lowest to highest)")
    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, f"spec-workers-{args.cpus}.json"), "w") as f:
        json.dump(rows, f, indent=1)
    sys.stdout.write(text)


if __name__ == "__main__":
    main()
