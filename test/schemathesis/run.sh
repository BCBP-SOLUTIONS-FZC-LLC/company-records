#!/usr/bin/env bash
# Runs Schemathesis (schemathesis.toml) against the blackbox stack (make blackbox).
#
# 1. A fresh tenant per run, with its erasure key in OpenBao, so the run reads and writes only its own rows.
# 2. The operations of api/openapi.yaml are those of the spec less NotBuilt in internal/adapter/inbound/http/routes.go,
#    so building a route brings it under test without another edit. While every operation is in NotBuilt, that run is
#    skipped.
# 3. test/schemathesis/probes.yaml covers /healthz and /readyz, which the spec leaves out.
# 4. One worker and a fixed seed (schemathesis.toml); the JUnit reports go to build/schemathesis. Arguments, such as
#    --baseline-update, go to the run over the spec.
set -euo pipefail

cd "$(dirname "$0")/../.."

VERSION="${SCHEMATHESIS_VERSION:-4.33.2}"
OUT="${SCHEMATHESIS_REPORT_DIR:-build/schemathesis}"
SPEC=api/openapi.yaml
ROUTES=internal/adapter/inbound/http/routes.go
BD_DEPARTMENT=0198c0a2-0000-7000-8000-0000000000b1

uuid() { uuidgen | tr '[:upper:]' '[:lower:]'; }

mkdir -p "$OUT"

export BLACKBOX_URL="${BLACKBOX_URL:-http://localhost:38080}"
ST_TENANT=$(uuid)
ST_USER=$(uuid)
ST_DEPARTMENTS="$BD_DEPARTMENT:approver"
# The mesh operations (schemathesis.toml): the identity of a system caller of the run's tenant, and a tenant of their
# own for the deletion, which closes the tenant it deletes.
ST_DEPARTURE_TENANT=$(uuid)
ST_XFCC_TENDER_SERVICE="By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/tender-app/sa/tender-service"
ST_XFCC_TENDER_DEPARTURE="By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/tender-app/sa/tender-departure"
export ST_TENANT ST_USER ST_DEPARTMENTS ST_DEPARTURE_TENANT ST_XFCC_TENDER_SERVICE ST_XFCC_TENDER_DEPARTURE
bash scripts/blackbox.sh tenant "$ST_TENANT"

# Operations of the spec, "GET /api/v1/clients", in the order of the file.
spec_ops() {
  awk '
    /^  \/[^ ]*:[ ]*$/ { path = $1; sub(/:$/, "", path); next }
    /^    (get|post|put|patch|delete):[ ]*$/ { m = $1; sub(/:$/, "", m); print toupper(m) " " path }
  ' "$SPEC"
}
not_built() { sed -n '/^var NotBuilt/,/^}/p' "$ROUTES" | sed -nE 's/^[[:space:]]*"((GET|POST|PUT|PATCH|DELETE) [^"]+)",$/\1/p'; }

includes=()
while IFS= read -r op; do
  includes+=(--include-name "$op")
done < <(comm -23 <(spec_ops | sort -u) <(not_built | sort -u))

status=0
if [ "${#includes[@]}" -gt 0 ]; then
  echo "tenant $ST_TENANT, $(( ${#includes[@]} / 2 )) built operations of $SPEC"
  uvx "schemathesis==$VERSION" --config-file schemathesis.toml run "$SPEC" "${includes[@]}" \
    --report junit --report-junit-path "$OUT/junit.xml" "$@" || status=$?
else
  echo "no operation of $SPEC is built yet (NotBuilt in $ROUTES): the run over the spec is skipped"
fi

echo "probes"
uvx "schemathesis==$VERSION" --config-file schemathesis.toml run test/schemathesis/probes.yaml \
  --report junit --report-junit-path "$OUT/junit-probes.xml" || status=$?
exit "$status"
