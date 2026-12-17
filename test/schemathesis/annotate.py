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

REASONS = {
    ("GET /api/v1/clients", "positive_data_acceptance", "400"): (
        "The cursor query parameter is an opaque string in the spec with no pattern; the code answers 400 "
        "INVALID_CURSOR for a string it did not issue (LLD §4.4), which no schema can state."
    ),
    ("PATCH /api/v1/clients/{client_id}", "positive_data_acceptance", "400"): (
        "Two contacts of one client cannot share an email address ignoring case (LLD §4.6 item 3); the Contact "
        "schema has no uniqueness across list items, so the code answers 400 VALIDATION_FAILED for a schema-valid body. "
        "A name of spaces only is refused with the same code (LLD §3.2)."
    ),
    ("PATCH /api/v1/clients/{client_id}", "positive_data_acceptance", "422"): (
        "The PackagingRules schema bounds lengths and patterns, but not the characters a file system refuses in a "
        "folder or file name template (LLD §2.1 item 3); the code answers 422 PACKAGING_RULES_INVALID for such a body."
    ),
    ("POST /api/v1/clients", "positive_data_acceptance", "422"): (
        "The PackagingRules schema leaves out limits the Tender Service's schema holds, such as the 1 to 200 "
        "characters of a required form title and the characters a file system refuses in a folder name "
        "(LLD §2.1 item 3); the code answers 422 PACKAGING_RULES_INVALID for a create body that breaks them."
    ),
    ("POST /api/v1/clients", "positive_data_acceptance", "400"): (
        "Two contacts of one client cannot share an email address ignoring case (LLD §4.6 item 3); the Contact "
        "schema has no uniqueness across list items, so the code answers 400 VALIDATION_FAILED for a schema-valid "
        "create body, as it does for a name of spaces only (LLD §3.2)."
    ),
    ("GET /api/v1/trades", "positive_data_acceptance", "400"): (
        "The cursor query parameter of the trade list is an opaque string in the spec with no pattern; the code "
        "answers 400 INVALID_CURSOR for a string it did not issue (LLD §4.4), which no schema can state."
    ),
    ("GET /api/v1/vendors", "positive_data_acceptance", "400"): (
        "The cursor query parameter of the vendor list is an opaque string in the spec with no pattern; the code "
        "answers 400 INVALID_CURSOR for a string it did not issue (LLD §4.4), which no schema can state."
    ),
    ("POST /api/v1/trades", "positive_data_acceptance", "400"): (
        "A trade name of control characters or of spaces only is refused with 400 VALIDATION_FAILED (LLD §4.7, "
        "§2.8 item 2: a name is trimmed and 1 to 100 characters); the TradeCreate schema has no pattern that "
        "excludes control characters, which neither the spec nor the LLD mentions."
    ),
    ("PATCH /api/v1/trades/{trade_id}", "positive_data_acceptance", "400"): (
        "A trade name of control characters or of spaces only is refused with 400 VALIDATION_FAILED (LLD §4.7, "
        "§2.8 item 2: a name is trimmed and 1 to 100 characters); the TradeUpdate schema has no pattern that "
        "excludes control characters, which neither the spec nor the LLD mentions."
    ),
    ("POST /api/v1/vendors", "positive_data_acceptance", "400"): (
        "Two contacts of one vendor cannot share an email address ignoring case (LLD §4.7, as for a client); the "
        "Contact schema has no uniqueness across list items, so the code answers 400 VALIDATION_FAILED for a "
        "schema-valid create body, as it does for a name of spaces only or of control characters (LLD §3.4)."
    ),
    ("PATCH /api/v1/vendors/{vendor_id}", "positive_data_acceptance", "400"): (
        "Two contacts of one vendor cannot share an email address ignoring case (LLD §4.7, as for a client); the "
        "Contact schema has no uniqueness across list items, so the code answers 400 VALIDATION_FAILED for a "
        "schema-valid body, as it does for a name of spaces only or of control characters (LLD §3.4)."
    ),
}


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
