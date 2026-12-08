#!/usr/bin/env python3
# usage: treemeasure.py <command> [args...]; prints "wall_ms cpu_ms tree_peak_mb exit" of the child, output discarded.
# tree_peak_mb is the largest sum of the resident memory of the child and all its descendants, sampled every 5 ms.
import os
import sys
import time

PAGE = os.sysconf("SC_PAGE_SIZE")


def tree_rss(root):
    parent, rss = {}, {}
    for name in os.listdir("/proc"):
        if not name.isdigit():
            continue
        try:
            with open(f"/proc/{name}/stat") as f:
                stat = f.read()
            with open(f"/proc/{name}/statm") as f:
                pages = int(f.read().split()[1])
        except (OSError, ValueError, IndexError):
            continue
        pid = int(name)
        parent[pid] = int(stat[stat.rindex(")") + 2:].split()[1])
        rss[pid] = pages * PAGE
    total = 0
    for pid, size in rss.items():
        p = pid
        while p > 1 and p != root:
            p = parent.get(p, 0)
        if p == root:
            total += size
    return total


devnull = os.open(os.devnull, os.O_WRONLY)
actions = [(os.POSIX_SPAWN_DUP2, devnull, 1), (os.POSIX_SPAWN_DUP2, devnull, 2)]
start = time.monotonic_ns()
pid = os.posix_spawnp(sys.argv[1], sys.argv[1:], os.environ, file_actions=actions)
peak = 0
while True:
    done, status, usage = os.wait4(pid, os.WNOHANG)
    if done:
        break
    peak = max(peak, tree_rss(pid))
    time.sleep(0.005)
wall = time.monotonic_ns() - start
print(f"{wall / 1e6:.2f} {(usage.ru_utime + usage.ru_stime) * 1e3:.2f} {peak / 2**20:.2f} {os.waitstatus_to_exitcode(status)}")
