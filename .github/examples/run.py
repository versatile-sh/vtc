import argparse
import collections
import json
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "bench"))

from shard import measure

SKIPPED = {"skip", "skipped", "pending", "todo", "disabled"}


def cmd_measure(a):
    os.makedirs(os.path.dirname(os.path.abspath(a.metrics)), exist_ok=True)
    log = a.metrics + ".log"
    if a.stdout:
        os.makedirs(os.path.dirname(os.path.abspath(a.stdout)), exist_ok=True)
        script = 'o=$1; e=$2; shift 2; exec "$@" >"$o" 2>"$e"'
        argv = ["sh", "-c", script, "measure", a.stdout, log] + a.cmd
    else:
        script = 'e=$1; shift; exec "$@" >"$e" 2>&1'
        argv = ["sh", "-c", script, "measure", log] + a.cmd
    r = measure(argv, os.getcwd(), dict(os.environ))
    with open(log, errors="replace") as f:
        sys.stdout.write(f.read())
    r["label"] = a.label
    with open(a.metrics, "a") as f:
        f.write(json.dumps(r) + "\n")
    print(f"{a.label}: wall {r['wall']:.2f} s, cpu {r['cpu']:.2f} s, ram {r['ram']:.0f} MB, exit {r['rc']}")
    sys.exit(r["rc"])


def go_outcomes(path, root):
    out = []
    with open(path, errors="replace") as f:
        for line in f:
            try:
                ev = json.loads(line)
            except ValueError:
                continue
            if ev.get("Test") and ev.get("Action") in ("pass", "fail"):
                out.append((ev.get("Package", ""), ev["Test"], ev["Action"]))
    return out


def jest_outcomes(path, root):
    with open(path) as f:
        data = json.load(f)
    out = []
    for result in data.get("testResults", []):
        name = os.path.relpath(result.get("name", ""), root)
        for t in result.get("assertionResults", []):
            if t.get("status") not in SKIPPED:
                out.append((name, t.get("fullName", ""), t.get("status", "")))
    return out


def playwright_outcomes(path, root):
    with open(path) as f:
        data = json.load(f)
    out = []

    def walk(suite, titles):
        for spec in suite.get("specs", []):
            title = " › ".join(titles + [spec.get("title", "")])
            for t in spec.get("tests", []):
                if t.get("status") not in SKIPPED:
                    out.append((t.get("projectName", ""), spec.get("file", ""), title, t.get("status", "")))
        for child in suite.get("suites", []):
            walk(child, titles + [child.get("title", "")])

    for top in data.get("suites", []):
        walk(top, [])
    return out


READERS = {"go": go_outcomes, "jest": jest_outcomes, "playwright": playwright_outcomes}


def outcomes(kind, paths, root):
    count = collections.Counter()
    for path in paths:
        count.update(READERS[kind](path, root))
    return count


def cmd_same(a):
    root = os.path.abspath(a.root)
    ref = outcomes(a.kind, a.reference, root)
    got = outcomes(a.kind, a.candidate, root)
    if not ref:
        print(f"DIFF: the reference ({', '.join(a.reference)}) holds no test result")
        sys.exit(1)
    if ref == got:
        print(f"SAME: {sum(ref.values())} test results agree between {a.reference_label} and {a.candidate_label}")
        return
    print(f"DIFF: {a.reference_label} and {a.candidate_label} disagree")
    for key in sorted((ref - got).keys())[:20]:
        print("only in " + a.reference_label + ": " + " | ".join(key))
    for key in sorted((got - ref).keys())[:20]:
        print("only in " + a.candidate_label + ": " + " | ".join(key))
    sys.exit(1)


def read_metrics(paths):
    rows = []
    for path in paths:
        with open(path) as f:
            rows += [json.loads(line) for line in f if line.strip()]
    return rows


def cmd_summary(a):
    columns = [(r["label"], r) for r in read_metrics(a.rows)]
    if a.matrix:
        shards = read_metrics(a.matrix)
        columns.append((a.matrix_label, {
            "wall": max(s["wall"] for s in shards),
            "cpu": sum(s["cpu"] for s in shards),
            "ram": max(s["ram"] for s in shards),
            "rc": max(abs(s["rc"]) for s in shards),
        }))
    lines = [f"### {a.title}", "", "| | " + " | ".join(c[0] for c in columns) + " |", "|---|" + "---|" * len(columns)]
    for row, key, fmt in (("Relógio (s)", "wall", "{:.2f}"), ("CPU (s)", "cpu", "{:.2f}"), ("RAM (MB)", "ram", "{:.0f}")):
        lines.append(f"| {row} | " + " | ".join(fmt.format(c[1][key]) for c in columns) + " |")
    lines.append("| exit | " + " | ".join(str(c[1]["rc"]) for c in columns) + " |")
    lines.append("")
    for note in a.note or []:
        lines.append(note)
        lines.append("")
    sys.stdout.write("\n".join(lines) + "\n")


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="command", required=True)
    m = sub.add_parser("measure")
    m.add_argument("--label", required=True)
    m.add_argument("--metrics", required=True)
    m.add_argument("--stdout")
    m.add_argument("cmd", nargs=argparse.REMAINDER)
    s = sub.add_parser("same")
    s.add_argument("--kind", choices=sorted(READERS), required=True)
    s.add_argument("--root", default=".")
    s.add_argument("--reference", nargs="+", required=True)
    s.add_argument("--reference-label", default="the reference")
    s.add_argument("--candidate", nargs="*", default=[])
    s.add_argument("--candidate-label", default="the shards")
    u = sub.add_parser("summary")
    u.add_argument("--title", required=True)
    u.add_argument("--rows", nargs="*", default=[])
    u.add_argument("--matrix", nargs="*", default=[])
    u.add_argument("--matrix-label", default="matrix")
    u.add_argument("--note", action="append")
    a = ap.parse_args()
    if a.command == "measure":
        if a.cmd and a.cmd[0] == "--":
            a.cmd = a.cmd[1:]
        if not a.cmd:
            ap.error("measure needs a command after --")
        cmd_measure(a)
    elif a.command == "same":
        cmd_same(a)
    else:
        cmd_summary(a)


if __name__ == "__main__":
    main()
