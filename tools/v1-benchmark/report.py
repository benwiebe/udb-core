#!/usr/bin/env python3
"""Summarize a single manual benchmark JSONL measurement run."""
import json
import sys

if len(sys.argv) != 2:
    raise SystemExit("usage: report.py MEASUREMENTS.jsonl")
with open(sys.argv[1], encoding="utf-8") as source:
    rows = [json.loads(line) for line in source if line.strip()]
marks = {}
for row in rows:
    if row["type"] == "mark":
        marks.setdefault(row["label"], []).append(row["monotonic"])
for start, end in (("startup-request", "first-frame"), ("goal-trigger", "goal-visible"),
                   ("penalty-trigger", "penalty-visible"), ("shutdown-request", "shutdown-complete")):
    starts, ends = marks.get(start, []), marks.get(end, [])
    for index, (a, b) in enumerate(zip(starts, ends), 1):
        print(f"{start} -> {end} #{index}: {b-a:.3f} s" if b >= a else
              f"{start} -> {end} #{index}: INVALID (end precedes start)")
    if len(starts) != len(ends):
        print(f"{start} -> {end}: unmatched markers ({len(starts)} starts, {len(ends)} ends)")
for name in ("core", "display"):
    samples = [r[name] for r in rows if r["type"] == "sample" and not r[name].get("unavailable")]
    if not samples:
        print(f"{name}: no process samples")
        continue
    identities = {(s["pid"], s["start_ticks"]) for s in samples}
    peaks = [s["peak_rss_kb"] for s in samples if s["peak_rss_kb"] is not None]
    latest = samples[-1]["rss_kb"]
    print(f"{name}: peak VmHWM={max(peaks) if peaks else 'unknown'} KiB; last sampled RSS={latest} KiB; process identities={len(identities)}")
    if len(identities) != 1:
        print(f"{name}: WARNING process changed; split the run before comparing results")
    if any(r[name].get("unavailable") for r in rows if r["type"] == "sample"):
        print(f"{name}: WARNING at least one sample was unavailable")
print("Last RSS is not necessarily settled memory; identify a steady interval in the raw samples.")
