#!/usr/bin/env python3
"""usage: trusted.py <project-dir>; exits 0 when the newest run's report.json has a selection whose trust streak was reached."""
import glob, json, os, sys

runs = glob.glob(os.path.join(sys.argv[1], ".shinsoku", "runs", "*", "report.json"))
if not runs:
    sys.exit(1)
try:
    with open(max(runs, key=os.path.getmtime)) as f:
        selection = json.load(f).get("selection")
except (OSError, ValueError):
    sys.exit(1)
if not selection or selection.get("trust", 0) <= 0:
    sys.exit(1)
sys.exit(0 if any(s.get("streak", 0) >= selection["trust"] for s in selection.get("steps") or []) else 1)
