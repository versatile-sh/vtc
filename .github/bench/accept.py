import argparse
import json
import os
import statistics
import subprocess
import sys
import tempfile
import threading
import time


def pss(pid):
    try:
        with open(f"/proc/{pid}/smaps_rollup") as f:
            for line in f:
                if line.startswith("Pss:"):
                    return int(line.split()[1]) / 1024
    except OSError:
        pass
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
        total += pss(cur)
        stack += children(cur)
    return total


def measure(argv, cwd, env):
    err = tempfile.TemporaryFile()
    start = time.perf_counter()
    proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=err, start_new_session=True)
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
    err.seek(0)
    tail = err.read()[-4000:].decode(errors="replace")
    err.close()
    return {"wall": wall, "cpu": usage.ru_utime + usage.ru_stime, "ram": state["peak"], "rc": os.waitstatus_to_exitcode(status), "out": out.decode(errors="replace"), "err": tail}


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


def report(r, what):
    if r["rc"] != 0:
        raise Failure(f"{what} exited {r['rc']}:\n{tail(r)}")
    try:
        return json.loads(r["out"])
    except ValueError as e:
        raise Failure(f"{what} printed no JSON report ({e}):\n{tail(r)}") from e


class Failure(Exception):
    pass


def tail(r):
    return (r["out"][-4000:] + "\n" + r["err"]).strip()


def plain(project, env):
    r = measure(["go", "test", "-count=1", "./..."], project, env)
    if r["rc"] != 0:
        raise Failure(f"go test ./... exited {r['rc']}:\n{tail(r)}")
    return r


def serial(binary, project, env):
    r = measure([binary, "run", "--serial", "--all", "--json", "--ui", "stream"], project, env)
    r["run"] = report(r, "run --serial")["name"]
    return r


def local(binary, project, k, env):
    r = measure([binary, "run", "--all", "--jobs", str(k), "--json", "--ui", "stream"], project, env)
    rep = report(r, "run")
    walls = [s["wall_ms"] / 1000 for s in rep["steps"] if s.get("split_of") == "test"]
    r["run"] = rep["name"]
    r["shards"] = len(walls)
    r["spread"] = spread(walls) if len(walls) > 1 else None
    return r


def matrix(binary, project, env, rep):
    planned = measure([binary, "plan", "test", "--shards", str(K)], project, env)
    if planned["rc"] != 0:
        raise Failure(f"plan --shards {K} exited {planned['rc']}:\n{tail(planned)}")
    with open(os.path.join(project, ".shinsoku", "plan.json")) as f:
        shards = json.load(f)["shards"]
    walls, busy, cpu, ram, dirs = [], [], planned["cpu"], planned["ram"], []
    for s in shards:
        i = s["index"]
        out = f".shinsoku/accept/{rep}/{i}"
        r = measure([binary, "test", "--shard", str(i), "--out", out], project, env)
        if r["rc"] != 0:
            raise Failure(f"test --shard {i} exited {r['rc']}:\n{tail(r)}")
        walls.append(r["wall"])
        if s["units"]:
            busy.append(r["wall"])
        cpu += r["cpu"]
        ram = max(ram, r["ram"])
        dirs.append(out)
    check = measure([binary, "check", ".shinsoku/plan.json", *dirs], project, env)
    if check["rc"] != 0:
        raise Failure(f"check exited {check['rc']}:\n{tail(check)}")
    prior = [".shinsoku/times.json"] if os.path.exists(os.path.join(project, ".shinsoku", "times.json")) else []
    merged = measure([binary, "times", "merge", *prior, *dirs, "--out", ".shinsoku/times.json"], project, env)
    if merged["rc"] != 0:
        raise Failure(f"times merge exited {merged['rc']}:\n{tail(merged)}")
    return {"wall": planned["wall"] + max(walls), "cpu": cpu, "ram": ram, "rc": 0, "jobs": len(shards), "shards": len(busy), "spread": spread(busy) if len(busy) > 1 else None}


def train(binary, project, env):
    configure(project, K)
    for _ in range(2):
        local(binary, project, K, env)
        matrix(binary, project, env, "train")


def count_label(samples, what):
    counts = sorted({x["shards"] for x in samples})
    if counts[0] < 2:
        raise Failure(f"{what} ran {counts[0]} shard with tests in a repetition, so it proves nothing about sharding")
    if len(counts) == 1:
        return str(counts[0])
    return f"{counts[0]} to {counts[-1]}"


def spreads(samples):
    values = [x["spread"] for x in samples if x["spread"] is not None]
    return f"{statistics.median(values):.1%} (worst {max(values):.1%})"


def project_lines(name, project, args, env, raw):
    train(args.bin, project, env)
    samples = {"plain": [], "serial": [], "run": [], "matrix": []}
    for rep in range(args.n):
        p = plain(project, env)
        s = serial(args.bin, project, env)
        r = local(args.bin, project, K, env)
        m = matrix(args.bin, project, env, rep)
        cmp = measure([args.bin, "compare", s["run"], r["run"]], project, env)
        if cmp["rc"] != 0 or "SAME" not in cmp["out"]:
            raise Failure(f"rep {rep}: compare of the serial and the sharded run\n{tail(cmp)}")
        for key, x in (("plain", p), ("serial", s), ("run", r), ("matrix", m)):
            samples[key].append(x)
            raw.append({"project": name, "rep": rep, "tool": key, **{k: v for k, v in x.items() if k not in ("out", "err")}})
    run_n = count_label(samples["run"], "run")
    matrix_n = count_label(samples["matrix"], "the matrix")
    jobs = count_label([{"shards": x["jobs"]} for x in samples["matrix"]], "the matrix plan")
    columns = [("plain", "go test ./..."), ("serial", "run --serial"), ("run", f"run, {run_n} shards"), ("matrix", f"matrix, {matrix_n} shards")]
    lines = [f"{name}: n={args.n}, medians; shards: {K} asked, run made {run_n}, the matrix plan {jobs} jobs of which {matrix_n} hold tests", ""]
    lines.append("| | " + " | ".join(c[1] for c in columns) + " |")
    lines.append("|---|" + "---|" * len(columns))
    for row, key, fmt in (("Wall (s)", "wall", "{:.2f}"), ("CPU (s)", "cpu", "{:.2f}"), ("RAM (MB)", "ram", "{:.0f}")):
        cells = [fmt.format(statistics.median(x[key] for x in samples[c[0]])) for c in columns]
        lines.append(f"| {row} | " + " | ".join(cells) + " |")
    lines.append("")
    lines.append(f"compare serial vs sharded: {args.n}/{args.n} SAME; every matrix check passed")
    lines.append(f"slowest shard above the mean, median: run {spreads(samples['run'])}, matrix {spreads(samples['matrix'])}")
    lines.append("")
    return lines


K = 4


def main():
    global K
    ap = argparse.ArgumentParser()
    ap.add_argument("--bin", required=True)
    ap.add_argument("--project", action="append", required=True, help="name=dir")
    ap.add_argument("--k", type=int, default=4)
    ap.add_argument("--n", type=int, default=5)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    K = args.k
    env = dict(os.environ)
    env.pop("GOFLAGS", None)
    env["CI"] = "true"
    lines, raw, failed = ["Wall of the matrix = plan + slowest job; its CPU = plan + every job, empty ones included. RAM = peak of the summed PSS of the process tree.", ""], [], []
    for spec in args.project:
        name, project = spec.split("=", 1)
        try:
            lines += project_lines(name, project, args, env, raw)
        except Failure as e:
            failed.append(f"{name}: {e}")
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
