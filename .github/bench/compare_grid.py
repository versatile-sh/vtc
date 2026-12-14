import glob
import json
import os
import statistics
import sys

ORDER = ["gotest", "gonaive", "vxtest", "vtc", "vtc-aff", "nx", "nx-aff"]
HEAD = {
    "gotest": "go test",
    "gonaive": "go test x4 naive",
    "vxtest": "vxtest",
    "vtc": "vtc x4",
    "vtc-aff": "vtc x4 --affected",
    "nx": "nx run-many",
    "nx-aff": "nx affected",
}
CASES = [("cold", "Cold"), ("warm", "Warm, no change"), ("leaf", "Edit of a leaf package file"), ("core", "Edit of a core package"), ("gomod", "go.mod and go.sum edit")]


def cell(rows, tool):
    rs = [r for r in rows if r["tool"] == tool]
    if not rs:
        return "-"
    w = [r["wall"] for r in rs]
    out = f"{statistics.median(w):.1f}s [{min(w):.1f}-{max(w):.1f}]"
    if tool in ("gonaive", "vtc", "vtc-aff"):
        out += f"<br>runner {statistics.median(r['runner'] for r in rs):.0f}s"
    pk = statistics.median(r["pkgs"] for r in rs)
    ca = statistics.median(r["cached"] for r in rs)
    ts = statistics.median(r["tests"] for r in rs)
    out += f"<br>{pk:.0f}p/{'n/a' if ts < 0 else f'{ts:.0f}t'}"
    if ca:
        out += f" ({ca:.0f}p cached)"
    par = [r["parity"] for r in rs]
    bad = par.count("DIFF")
    odd = par.count("same-pkgs-tests-differ")
    rc = sum(1 for r in rs if r["rc"] != 0)
    tags = []
    if bad:
        tags.append(f"VERDICT DIFF {bad}/{len(rs)}")
    if odd:
        tags.append(f"tests differ {odd}/{len(rs)}")
    if "subset" in par:
        tags.append("subset")
    if rc:
        tags.append(f"rc!=0 {rc}/{len(rs)}")
    if tags:
        out += "<br>" + ", ".join(tags)
    return out


def main(src):
    data = {}
    for f in glob.glob(os.path.join(src, "**", "*.json"), recursive=True):
        d = json.load(open(f))
        if "rows" in d:
            data[(d["case"], d["repo"])] = d
    lines = []
    for case, title in CASES:
        repos = sorted(r for c, r in data if c == case)
        if not repos:
            continue
        tools = [t for t in ORDER if any(r["tool"] == t for rp in repos for r in data[(case, rp)]["rows"])]
        lines.append(f"### {title}")
        lines.append("")
        lines.append("| repo | " + " | ".join(HEAD[t] for t in tools) + " |")
        lines.append("|---|" + "---|" * len(tools))
        for rp in repos:
            d = data[(case, rp)]
            lines.append(f"| {rp} | " + " | ".join(cell(d["rows"], t) for t in tools) + " |")
        lines.append("")
    lines.append("Cell: median wall [min-max]; sharded columns: wall = plan + slowest shard, runner = plan + all shards; p = packages with a verdict, t = top-level tests, cached = packages go test reported as cached.")
    lines.append("")
    for (case, rp), d in sorted(data.items()):
        diffs = sorted({(r["tool"], tuple(r.get("diff", []))) for r in d["rows"] if r["parity"] == "DIFF"})
        lines.append(f"- {rp}/{case}: sha {d['sha'][:12]}, n={d['n']}, picked {json.dumps(d['picked'])}, nx project {d['nx_project_used']} of {len(d['nx_projects'])}" + (f", DIFF {diffs}" if diffs else ""))
    sys.stdout.write("\n".join(lines) + "\n")


if __name__ == "__main__":
    main(sys.argv[1])
