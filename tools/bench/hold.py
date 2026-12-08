#!/usr/bin/env python3
# usage: hold.py <MiB> <seconds>; fills MiB of memory, holds it for seconds, then exits.
import sys
import time

block = b"x" * (int(sys.argv[1]) << 20)
time.sleep(float(sys.argv[2]))
sys.exit(0 if block else 1)
