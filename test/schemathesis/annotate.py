#!/usr/bin/env python3
"""Writes the reason of every entry of test/schemathesis/baseline.json.

Each entry is a failure recorded as a finding: the code and api/openapi.yaml (or the LLD) disagree, and the behaviour
stays until the design owners decide. A server error is never recorded here; it is fixed in the code. Every entry needs
its own reason in REASONS, naming the field, rule or status involved; the script fails on an entry without one, on a
reason given twice and on a reason no entry uses. Run after
`bash test/schemathesis/run.sh --baseline-update`.

REASONS is empty while the baseline is. An entry is added as
    ("POST /api/v1/clients", "positive_data_acceptance", "422"): "Why the code and the spec differ.",
keyed by the operation, the check and the signature the baseline entry carries.

Usage: python3 test/schemathesis/annotate.py [baseline]
"""
import json
import sys
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
BASELINE = Path(sys.argv[1]) if len(sys.argv) > 1 else ROOT / "test/schemathesis/baseline.json"

REASONS = {}


def main():
    data = json.loads(BASELINE.read_text())
    keys = [(e["operation"], e["check"], e["signature"]) for e in data["entries"]]
    missing = [k for k in keys if k not in REASONS]
    unused = [k for k in REASONS if k not in keys]
    dupes = [r for r, n in Counter(REASONS.values()).items() if n > 1]
    dupkeys = [k for k, n in Counter(keys).items() if n > 1]
    if missing or unused or dupes or dupkeys:
        for k in missing:
            print(f"no reason: {k}", file=sys.stderr)
        for k in unused:
            print(f"reason for no entry: {k}", file=sys.stderr)
        for r in dupes:
            print(f"reason given twice: {r}", file=sys.stderr)
        for k in dupkeys:
            print(f"entry recorded twice: {k}", file=sys.stderr)
        sys.exit(1)
    for e in data["entries"]:
        e["reason"] = REASONS[(e["operation"], e["check"], e["signature"])]
    BASELINE.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n")
    print(f"{len(data['entries'])} entries annotated in {BASELINE}")


if __name__ == "__main__":
    main()
