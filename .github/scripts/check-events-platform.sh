#!/usr/bin/env bash
# Enforces the platform events rule (LLD §5): every event publication, outbox write and events-metric
# initialisation passes through platform-events/v2, and each seam sits in one place.
#
# It complements check-forbidden-events-bypass.sh (WHAT may be used: no AWS SNS or SQS client, no
# hand-built envelope) with the rule of WHERE the platform-events seams live, so a second outbox writer or
# a second relay cannot appear.
#
# Rules:
#   1. platform-events is imported only under internal/adapter/ and cmd/. internal/core and
#      internal/config never import it.
#   2. The outbox package is imported only by the shared PostgreSQL package
#      (internal/adapter/outbound/postgres/*.go), cmd/server and cmd/jobs. The shared package applies its
#      schema (migrate.go) and holds the one outbox writer. The server runs the relay (§8.1). The outbox
#      prune CronJob deletes published rows through the library (§7.1).
#   3. events.NewSNSPublisher is constructed only in cmd/server/: one publisher. outbox.NewRunner is called
#      only in cmd/server/ (the relay) and cmd/jobs/ (Runner.PrunePublished for the prune CronJob).
#   4. events.InitMetrics (the platform-events metrics identity) is called only in cmd/internal/boot/.
#
# Scope: cmd/ and internal/, production Go files (the sqlcgen packages and the port mocks excluded).
set -euo pipefail

python3 - <<'PYEOF'
import re
import sys
from pathlib import Path

ROOTS = ["cmd", "internal"]
PG_DIR = "internal/adapter/outbound/postgres/"
errors = []


def production_files():
    for root in ROOTS:
        for path in sorted(Path(root).rglob("*.go")):
            posix = path.as_posix()
            if posix.endswith("_test.go") or "/sqlcgen/" in posix or "/mocks/" in posix:
                continue
            yield posix, path.read_text(encoding="utf-8")


def shared_pg(posix):
    return posix.startswith(PG_DIR) and "/" not in posix[len(PG_DIR):]


def server(posix):
    return posix.startswith("cmd/server/")


def jobs(posix):
    return posix.startswith("cmd/jobs/")


def scan(pattern, message, allowed):
    regex = re.compile(pattern)
    for posix, text in production_files():
        if allowed(posix):
            continue
        for number, line in enumerate(text.splitlines(), 1):
            if line.strip().startswith("//"):
                continue
            if regex.search(line):
                errors.append(f"{posix}:{number}: {message}")


scan(r'"github\.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2',
     "imports platform-events outside internal/adapter/ and cmd/",
     lambda p: p.startswith("internal/adapter/") or p.startswith("cmd/"))
scan(r'"github\.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/(outbox|inbox)"',
     "imports platform-events' outbox or inbox package outside the shared PostgreSQL package, cmd/server "
     "and cmd/jobs",
     lambda p: shared_pg(p) or server(p) or jobs(p))
scan(r'\bevents\.(NewSNSPublisher|NewSQSConsumer\w*|NewSQSBatchConsumer\w*)\s*\(',
     "publisher or consumer constructed outside cmd/server",
     server)
scan(r'\boutbox\.NewRunner\s*\(',
     "outbox runner constructed outside cmd/server and cmd/jobs",
     lambda p: server(p) or jobs(p))
scan(r'\bevents\.InitMetrics\s*\(',
     "events metrics identity initialised outside cmd/internal/boot",
     lambda p: p.startswith("cmd/internal/boot/"))

if errors:
    for e in errors:
        print(f"::error::{e}")
    print(f"\n{len(errors)} violation(s). See .github/scripts/check-events-platform.sh for the rules.")
    sys.exit(1)

print("  ok  events: platform-events only in adapters and cmd/, one outbox writer, "
      "publisher and relay only in the server")
PYEOF
