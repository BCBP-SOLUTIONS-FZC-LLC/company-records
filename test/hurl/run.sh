#!/usr/bin/env bash
# Runs the Hurl suite against the blackbox stack (make blackbox).
#
# 1. Writes build/hurl/vars.env: the stack's URLs, a fresh tenant and user per run (the tenant's erasure key is created in
#    OpenBao, so no run reads another run's rows), the fixed ids the WireMock stubs of test/stubs answer for, and the
#    mesh identities of the callers. records_tenant and departure_tenant belong to records.hurl and deletion.hurl, which
#    read and delete every record of their tenant. A request signs in at the moment it is sent (x-auth-time: {{newDate}}), so a run
#    longer than the fresh-authentication limit stays fresh; only the stale and future sign-in times are fixed per run.
#    no_identity_status is what a request with no identity gets today: 401 once GET /api/v1/clients is built, 404 until
#    then. The list of operations still to build is NotBuilt in internal/adapter/inbound/http/routes.go.
# 2. Runs setup/*.hurl one by one, if the folder exists, and appends every capture to vars.env, as Hurl shares
#    captures only within one file.
# 3. Runs every other file under test/hurl in test mode, in parallel; each file owns its records. One JUnit report
#    covers both steps.
set -euo pipefail

cd "$(dirname "$0")/../.."

OUT="${HURL_REPORT_DIR:-build/hurl}"
JOBS="${HURL_JOBS:-4}"
VARS="$OUT/vars.env"
JUNIT="$OUT/junit.xml"
ROUTES=internal/adapter/inbound/http/routes.go

uuid() { uuidgen | tr '[:upper:]' '[:lower:]'; }

mkdir -p "$OUT"
rm -f "$JUNIT" "$VARS"

now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
stale=$(date -u -v-1d +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 day ago' +%Y-%m-%dT%H:%M:%SZ)
future=$(date -u -v+1H +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 hour' +%Y-%m-%dT%H:%M:%SZ)

if sed -n '/^var NotBuilt/,/^}/p' "$ROUTES" | grep -q '"GET /api/v1/clients"'; then no_identity_status=404; else no_identity_status=401; fi

cat > "$VARS" <<EOF
base_url=${BLACKBOX_URL:-http://localhost:38080}
metrics_url=http://localhost:${BLACKBOX_METRICS_PORT:-39090}
openbao_url=http://localhost:${BLACKBOX_OPENBAO_PORT:-38203}
openbao_token=dev-root-token
floci_url=http://localhost:${BLACKBOX_FLOCI_PORT:-34569}
wiremock_url=http://localhost:${BLACKBOX_WIREMOCK_PORT:-38089}
tenant=$(uuid)
other_tenant=$(uuid)
records_tenant=$(uuid)
departure_tenant=$(uuid)
admin_user=$(uuid)
plain_user=$(uuid)
event_time=$now
stale_auth_time=$stale
future_auth_time=$future
no_identity_status=$no_identity_status
dept_bd=0198c0a2-0000-7000-8000-0000000000b1
dept_procurement=0198c0a2-0000-7000-8000-0000000000b2
dept_contracts=0198c0a2-0000-7000-8000-0000000000b3
dept_access=0198c0a2-0000-7000-8000-0000000000c1
dept_create=0198c0a2-0000-7000-8000-0000000000c2
dept_expiry=0198c0a2-0000-7000-8000-0000000000c3
dept_expiry_two=0198c0a2-0000-7000-8000-0000000000c4
dept_list=0198c0a2-0000-7000-8000-0000000000c5
dept_read=0198c0a2-0000-7000-8000-0000000000c6
dept_retire=0198c0a2-0000-7000-8000-0000000000c7
dept_versions=0198c0a2-0000-7000-8000-0000000000c8
dept_promotion=0198c0a2-0000-7000-8000-0000000000c9
xfcc_gateway=By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/gateway/sa/envoy-gateway
xfcc_tender_service=By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/tender-app/sa/tender-service
xfcc_tender_departure=By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/tender-app/sa/tender-departure
xfcc_metrics_scraper=By=spiffe://cluster.local/ns/tender-app/sa/company-records;URI=spiffe://cluster.local/ns/monitoring/sa/prometheus
EOF

# shellcheck disable=SC2046
bash scripts/blackbox.sh tenant $(sed -nE 's/^([a-z]+_)?tenant=//p' "$VARS")

status=0
if [ -d test/hurl/setup ]; then
  for f in test/hurl/setup/*.hurl; do
    if ! hurl --json --variables-file "$VARS" --report-junit "$JUNIT" "$f" > "$OUT/setup.json"; then
      echo "setup failed in $f" >&2
      jq -r '.entries[] | select(any(.asserts[]; .success == false)) | .calls[-1].request.url' "$OUT/setup.json" >&2 || true
      exit 1
    fi
    jq -r '.entries[].captures[]? | "\(.name)=\(.value)"' "$OUT/setup.json" >> "$VARS"
  done
fi

files=()
while IFS= read -r f; do files+=("$f"); done < <(find test/hurl -name '*.hurl' -not -path 'test/hurl/setup/*' | sort)
[ "${#files[@]}" -gt 0 ] || { echo "no Hurl file under test/hurl" >&2; exit 1; }

hurl --test --jobs "$JOBS" --variables-file "$VARS" --report-junit "$JUNIT" "${files[@]}" || status=$?

echo "JUnit report: $JUNIT"
exit "$status"
