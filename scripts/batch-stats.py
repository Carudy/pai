#!/usr/bin/env python3
"""Measure whether batching tool calls would have saved round trips.

A batch (one reply carrying several independent calls) pays off only when a model
issues several calls that do not depend on each other's output. Exploration and
edits in a real session are usually sequential: each call reads what the last one
printed. This script answers the question with data instead of intuition.

Usage:
    pai session export <name> --format jsonl | python3 scripts/batch-stats.py

The rule is deliberately conservative. A run counts only when the same tool is
called on distinct targets with no intervening model speech, because those are the
calls a model could plausibly have known to issue together. Anything the model had
to read first is a dependency, and a dependency cannot be batched.
"""

import collections
import json
import sys


def load(stream):
    rows = []
    for line in stream:
        line = line.strip()
        if line:
            rows.append(json.loads(line))
    rows.sort(key=lambda r: r.get("seq", 0))
    return rows


def tool_call(row):
    """The envelope of a tool reply, or None for anything else."""
    if row.get("kind") != "output":
        return None
    try:
        value = json.loads(row["content"])
    except (KeyError, ValueError):
        return None
    if value.get("action") != "tool":
        return None
    return value


def target(value):
    payload = value.get("payload")
    if isinstance(payload, str):
        return payload
    if isinstance(payload, dict):
        return payload.get("path") or payload.get("cmd") or json.dumps(payload, sort_keys=True)
    return str(payload)


def runs(rows):
    """Yield runs of consecutive single calls, split by model speech or user turns."""
    run = []

    def flush():
        nonlocal run
        out = run
        run = []
        return out

    for row in rows:
        kind = row.get("kind")
        if kind == "tool_result":
            # A result is what the next call reacts to; the run stays open so the
            # measurement sees the whole sequence the model actually issued.
            continue
        value = tool_call(row)
        if value is not None:
            run.append(value)
            continue
        done = flush()
        if done:
            yield done
    done = flush()
    if done:
        yield done


def main():
    rows = load(sys.stdin)
    total_calls = 0
    useful = 0
    saved = 0
    for run in runs(rows):
        total_calls += len(run)
        if len(run) < 2:
            continue
        names = {c.get("toolname") for c in run}
        targets = [target(c) for c in run]
        if len(names) == 1 and len(set(targets)) == len(targets):
            useful += 1
            saved += len(run) - 1

    print("tool calls in this transcript:", total_calls)
    print("runs batching could have merged:", useful)
    print("round trips it could have saved:", saved)
    if total_calls:
        print("share of calls that could have been batched: %.1f%%" % (100.0 * saved / total_calls))


if __name__ == "__main__":
    main()
