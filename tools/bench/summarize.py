#!/usr/bin/env python3
# usage: summarize.py <results.tsv> <summary.json>; prints markdown tables of medians, best in bold.
import collections, json, statistics, sys

ROWS = [("Relógio", "wall", "ms"), ("CPU", "cpu", "ms"), ("RAM", "rss", "MB")]

samples = collections.OrderedDict()
for line in open(sys.argv[1]):
    fixture, scenario, tool, rep, wall, cpu, rss, rc = line.rstrip("\n").split("\t")
    samples.setdefault((fixture, scenario), collections.OrderedDict()).setdefault(tool, []).append(
        {"wall": float(wall), "cpu": float(cpu), "rss": float(rss), "rc": int(rc)})

out = {}
for fixture in sorted({f for f, _ in samples}):
    out[fixture] = {}
    for (f, scenario), tools in samples.items():
        if f != fixture:
            continue
        print(f"### {fixture}: {scenario}\n")
        names = list(tools)
        print("| | " + " | ".join(names) + " |")
        print("|---|" + "---:|" * len(names))
        med = {t: {k: statistics.median(s[k] for s in tools[t]) for _, k, _ in ROWS} for t in names}
        out[fixture][scenario] = {t: {**med[t], "n": len(tools[t]), "exit": sorted({s["rc"] for s in tools[t]}), "samples": tools[t]} for t in names}
        for label, key, unit in ROWS:
            best = min(med[t][key] for t in names)
            cells = [f"**{med[t][key]:.0f} {unit}**" if med[t][key] == best else f"{med[t][key]:.0f} {unit}" for t in names]
            print(f"| {label} | " + " | ".join(cells) + " |")
        bad = {t: out[fixture][scenario][t]["exit"] for t in names if out[fixture][scenario][t]["exit"] != [0]}
        print(f"\nn={len(tools[names[0]])}, medians, interleaved." + (f" Non-zero exits: {bad}" if bad else "") + "\n")
json.dump(out, open(sys.argv[2], "w"), indent=1)
