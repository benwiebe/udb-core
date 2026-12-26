#!/usr/bin/env python3
"""Collect Linux process memory samples and timestamp operator observations."""
import argparse
import json
import os
import signal
import time


def record(path, item):
    item.update(wall_time=time.time(), monotonic=time.monotonic())
    with open(path, "a", encoding="utf-8") as out:
        out.write(json.dumps(item, sort_keys=True) + "\n")


def sample(pid):
    try:
        with open(f"/proc/{pid}/stat", encoding="utf-8") as f:
            # comm can contain spaces and parentheses; fields after the last ')' start at 3.
            tail = f.read().rsplit(")", 1)[1].split()
        with open(f"/proc/{pid}/status", encoding="utf-8") as f:
            fields = dict(line.split(":", 1) for line in f if ":" in line)
        def kb(name):
            return int(fields[name].split()[0]) if name in fields else None
        return {"pid": pid, "start_ticks": int(tail[19]),
                "rss_kb": kb("VmRSS"), "peak_rss_kb": kb("VmHWM")}
    except (OSError, ValueError, IndexError):
        return {"pid": pid, "unavailable": True}


def main():
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="action", required=True)
    collect = sub.add_parser("collect")
    collect.add_argument("--core", type=int, required=True)
    collect.add_argument("--display", type=int, required=True)
    collect.add_argument("--output", required=True)
    collect.add_argument("--interval", type=float, default=1.0)
    mark = sub.add_parser("mark")
    mark.add_argument("--output", required=True)
    mark.add_argument("label", help="e.g. startup-request, first-frame, goal-trigger, goal-visible, shutdown-request, shutdown-complete")
    args = parser.parse_args()
    if args.action == "mark":
        record(args.output, {"type": "mark", "label": args.label})
        return
    if args.interval <= 0:
        parser.error("interval must be positive")
    stop = False
    def finish(_sig, _frame):
        nonlocal stop
        stop = True
    signal.signal(signal.SIGTERM, finish)
    signal.signal(signal.SIGINT, finish)
    record(args.output, {"type": "collector-start", "interval_seconds": args.interval,
                         "host": os.uname().nodename})
    while not stop:
        record(args.output, {"type": "sample", "core": sample(args.core), "display": sample(args.display)})
        time.sleep(args.interval)
    record(args.output, {"type": "collector-stop"})


if __name__ == "__main__":
    main()
