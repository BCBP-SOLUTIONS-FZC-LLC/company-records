#!/usr/bin/env python3
"""Counts the built operations the Hurl suite calls.

The operations are those of api/openapi.yaml less the NotBuilt list of
internal/adapter/inbound/http/routes.go, so building a route brings it into the
count without another edit. An operation is called when a request of a file
under test/hurl matches it; it is on its main path when one such request
expects a 2xx answer.

Usage: python3 test/hurl/coverage.py
"""
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SPEC = ROOT / "api/openapi.yaml"
ROUTES = ROOT / "internal/adapter/inbound/http/routes.go"
PATH = re.compile(r"^  (/\S+):\s*$")
METHOD = re.compile(r"^    (get|post|put|patch|delete):\s*$")
NOT_BUILT = re.compile(r'^\t"((?:GET|POST|PUT|PATCH|DELETE) /\S+)",$')
REQUEST = re.compile(r"^(GET|POST|PUT|PATCH|DELETE) \{\{base_url\}\}(\S+)")
STATUS = re.compile(r"^HTTP (\d{3})")


def spec_operations():
    ops, path = [], None
    for line in SPEC.read_text().splitlines():
        m = PATH.match(line)
        if m:
            path = m.group(1)
            continue
        m = METHOD.match(line)
        if m and path:
            ops.append(f"{m.group(1).upper()} {path}")
    return ops


def not_built():
    out, inside = set(), False
    for line in ROUTES.read_text().splitlines():
        if line.startswith("var NotBuilt"):
            inside = True
            continue
        if inside and line.startswith("}"):
            break
        m = NOT_BUILT.match(line) if inside else None
        if m:
            out.add(m.group(1))
    return out


def matcher(op):
    method, path = op.split(" ", 1)
    pattern = re.escape(path).replace(r"\{", "{")
    pattern = re.sub(r"\{[a-z_]+\}", "[^/]+", pattern)
    return re.compile(f"^{method} {pattern}$")


def calls():
    for f in sorted((ROOT / "test/hurl").rglob("*.hurl")):
        lines = f.read_text().splitlines()
        for i, line in enumerate(lines):
            m = REQUEST.match(line)
            if not m:
                continue
            path = re.sub(r"\{\{[^}]+\}\}", "x", m.group(2).split("?")[0])
            status = next((int(s.group(1)) for s in map(STATUS.match, lines[i + 1:]) if s), 0)
            yield f"{m.group(1)} {path}", status


def main():
    skipped = not_built()
    ops = {op: matcher(op) for op in spec_operations() if op not in skipped}
    called, main_path = set(), set()
    for call, status in calls():
        for op, pattern in ops.items():
            if pattern.match(call):
                called.add(op)
                if 200 <= status < 300:
                    main_path.add(op)
                break
    print(f"operations of the spec: {len(ops) + len(skipped)}, not built yet: {len(skipped)}")
    print(f"built operations: {len(ops)}")
    print(f"called by the Hurl suite: {len(called)}")
    print(f"with a 2xx expectation: {len(main_path)}")
    for op in sorted(set(ops) - called):
        print(f"  not called: {op}")
    for op in sorted(called - main_path):
        print(f"  refusals only: {op}")


if __name__ == "__main__":
    main()
