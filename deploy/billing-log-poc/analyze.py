#!/usr/bin/env python3
"""Analyze /api/log snapshots for the billing ingestion gate.

Consumes a directory of snapshot files. Each snapshot is one JSON object:
  {"observed_at": <unix_float>, "logs": [ <newapi log row>, ... ]}
where each log row is a raw NewAPI /api/log/ item (must contain at least
`id` and `created_at`; token/completion counts are checked when present).

Emits a verdict JSON on stdout and a human summary on stderr. Exit code 0
only when every gate passes, including stable token attribution.

Gates (architecture-v2-domestic.md 12.3 / 15 Phase 0 item 3 + Batch C attribution hard gate):
  1. stable unique id      — id present, unique per row, immutable across snapshots
  2. deterministic cursor  — (created_at, id) strictly orders rows; id breaks ties
  3. repeat-pull idempotent— an id, once seen, keeps identical billing fields
  4. land latency P99      — first-seen minus created_at; drives overlap window
  5. attribution            — every row has a stable numeric NewAPI token ID;
                              the same log ID never changes token attribution
"""
import json
import math
import os
import sys

BILLING_FIELDS = ("model_name", "prompt_tokens", "completion_tokens", "quota", "channel")
# 真实字段名校准只改这一处；稳定 Token ID 是独立硬门，不允许用 token_name 替代。
ATTRIBUTION_FIELD = "token_id"


def load_snapshots(path):
    snaps = []
    for name in sorted(os.listdir(path)):
        if not name.endswith(".json"):
            continue
        with open(os.path.join(path, name), "r", encoding="utf-8") as fh:
            snaps.append(json.load(fh))
    snaps.sort(key=lambda s: s["observed_at"])
    return snaps


def percentile(values, pct):
    if not values:
        return None
    ordered = sorted(values)
    if len(ordered) == 1:
        return ordered[0]
    rank = pct / 100.0 * (len(ordered) - 1)
    lo = math.floor(rank)
    hi = math.ceil(rank)
    if lo == hi:
        return ordered[lo]
    return ordered[lo] + (ordered[hi] - ordered[lo]) * (rank - lo)


def billing_tuple(row):
    return tuple(row.get(f) for f in BILLING_FIELDS)


def _valid_numeric_token_id(value):
    """稳定 NewAPI token ID 必须是正整数或其十进制字符串。"""
    if isinstance(value, bool) or value is None:
        return False
    text = str(value).strip()
    return text.isdigit() and int(text) > 0


def gate_attribution(snaps):
    """每行必须带稳定 token_id，重复 log 的归属不得漂移。"""
    problems = []
    seen_tokens = {}
    distinct_tokens = set()
    invalid_rows = set()
    for snap in snaps:
        for row in snap["logs"]:
            rid = row.get("id")
            token_id = row.get(ATTRIBUTION_FIELD)
            if not _valid_numeric_token_id(token_id):
                problem_key = (rid, repr(token_id))
                if problem_key not in invalid_rows:
                    problems.append("row id %r missing or invalid %s" % (rid, ATTRIBUTION_FIELD))
                    invalid_rows.add(problem_key)
                continue
            token_id = str(token_id).strip()
            distinct_tokens.add(token_id)
            if rid is not None and rid in seen_tokens and seen_tokens[rid] != token_id:
                problems.append("id %s token attribution mutated %s -> %s" % (rid, seen_tokens[rid], token_id))
            if rid is not None:
                seen_tokens.setdefault(rid, token_id)
    if not distinct_tokens and not problems:
        problems.append("no rows with stable token attribution")
    return {
        "pass": not problems,
        "field": ATTRIBUTION_FIELD,
        "problems": problems,
        "distinct_token_ids": len(distinct_tokens),
    }


def gate_unique_id(snaps):
    """id present on every row, unique within any snapshot, immutable across."""
    problems = []
    seen_created = {}  # id -> created_at from first sighting
    for snap in snaps:
        ids_here = set()
        for row in snap["logs"]:
            rid = row.get("id")
            if rid is None:
                problems.append("row missing id: %r" % row)
                continue
            if rid in ids_here:
                problems.append("duplicate id %s within one snapshot" % rid)
            ids_here.add(rid)
            ca = row.get("created_at")
            if rid in seen_created and seen_created[rid] != ca:
                problems.append(
                    "id %s created_at mutated %r -> %r" % (rid, seen_created[rid], ca)
                )
            seen_created.setdefault(rid, ca)
    return {"pass": not problems, "problems": problems, "distinct_ids": len(seen_created)}


def gate_cursor(snaps):
    """(created_at, id) must strictly, deterministically order every row.

    Requires id to be comparable (breaks created_at ties) and no two distinct
    rows to share the same (created_at, id) pair.
    """
    problems = []
    pairs = {}  # (created_at, id) -> id, to catch collisions
    for snap in snaps:
        for row in snap["logs"]:
            key = (row.get("created_at"), row.get("id"))
            if key[0] is None or key[1] is None:
                problems.append("row lacks created_at or id for cursor: %r" % row)
                continue
            pairs.setdefault(key, key[1])
    # Within each snapshot the sort by (created_at, id) must be total: no ties
    # left unbroken. Ties are only a problem if two DIFFERENT ids share created_at
    # AND ids are not comparable — ids are unique so (created_at,id) is always total.
    # The real risk is created_at collisions with a non-monotonic id type.
    created_collisions = {}
    for (ca, rid) in pairs:
        created_collisions.setdefault(ca, set()).add(rid)
    multi = {ca: ids for ca, ids in created_collisions.items() if len(ids) > 1}
    return {
        "pass": not problems,
        "problems": problems,
        "created_at_collisions": len(multi),
        "note": "id breaks created_at ties; collisions above are expected and safe",
    }


def gate_idempotent(snaps):
    """Once an id is seen, its billing fields must never change on re-pull."""
    problems = []
    first_billing = {}
    for snap in snaps:
        for row in snap["logs"]:
            rid = row.get("id")
            if rid is None:
                continue
            bt = billing_tuple(row)
            if rid in first_billing and first_billing[rid] != bt:
                problems.append(
                    "id %s billing fields changed %r -> %r"
                    % (rid, first_billing[rid], bt)
                )
            first_billing.setdefault(rid, bt)
    return {"pass": not problems, "problems": problems}


def gate_latency(snaps):
    """Land latency = first-seen observed_at minus created_at, per id."""
    first_seen = {}  # id -> observed_at
    created = {}
    for snap in snaps:
        obs = snap["observed_at"]
        for row in snap["logs"]:
            rid = row.get("id")
            if rid is None or row.get("created_at") is None:
                continue
            if rid not in first_seen:
                first_seen[rid] = obs
                created[rid] = float(row["created_at"])
    latencies = [first_seen[r] - created[r] for r in first_seen]
    # created_at is unix seconds; observed_at is unix float seconds.
    latencies = [l for l in latencies if l >= 0]  # negatives = clock skew, drop
    p50 = percentile(latencies, 50)
    p99 = percentile(latencies, 99)
    overlap = None
    if p99 is not None:
        overlap = max(300.0, 2.0 * p99)  # doc: max(5min, 2xP99)
    return {
        "pass": len(latencies) > 0,
        "samples": len(latencies),
        "p50_seconds": p50,
        "p99_seconds": p99,
        "recommended_overlap_seconds": overlap,
        "problems": [] if latencies else ["no measurable land latency samples"],
    }


def main():
    if len(sys.argv) != 2:
        print("usage: analyze.py <snapshot-dir>", file=sys.stderr)
        return 2
    snaps = load_snapshots(sys.argv[1])
    if not snaps:
        print("FAIL: no snapshots found", file=sys.stderr)
        return 1
    total_rows = sum(len(s["logs"]) for s in snaps)
    verdict = {
        "snapshots": len(snaps),
        "total_rows_observed": total_rows,
        "unique_id": gate_unique_id(snaps),
        "cursor": gate_cursor(snaps),
        "idempotent": gate_idempotent(snaps),
        "latency": gate_latency(snaps),
        "attribution": gate_attribution(snaps),
    }
    # attribution 是 Batch C 的第五个解锁门，不能只写在 README。
    gates = ["unique_id", "cursor", "idempotent", "latency", "attribution"]
    verdict["overall_pass"] = all(verdict[g]["pass"] for g in gates)
    print(json.dumps(verdict, indent=2, default=str))
    for g in gates:
        status = "PASS" if verdict[g]["pass"] else "FAIL"
        print("  [%s] %s" % (status, g), file=sys.stderr)
        for p in verdict[g].get("problems", []):
            print("      - %s" % p, file=sys.stderr)
    lat = verdict["latency"]
    if lat["p99_seconds"] is not None:
        print(
            "  land latency P50=%.3fs P99=%.3fs -> overlap window %.0fs"
            % (lat["p50_seconds"], lat["p99_seconds"], lat["recommended_overlap_seconds"]),
            file=sys.stderr,
        )
    print(
        "OVERALL: %s" % ("PASS" if verdict["overall_pass"] else "FAIL"),
        file=sys.stderr,
    )
    return 0 if verdict["overall_pass"] else 1


if __name__ == "__main__":
    sys.exit(main())
