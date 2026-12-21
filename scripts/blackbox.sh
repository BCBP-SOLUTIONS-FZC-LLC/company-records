#!/usr/bin/env bash
# Blackbox stack of the Company Records Service: the compose dependencies (PostgreSQL, PgBouncer, Floci, OpenBao,
# the Pushgateway), WireMock for the peers (test/stubs) and the server binary on the host, configured by environment
# only. `make blackbox`, `make blackbox-down`, `make hurl` and `make schemathesis` call it; every port comes from a
# BLACKBOX_* variable the Makefile sets.
#
# Usage: bash scripts/blackbox.sh up|down|status|env
#        bash scripts/blackbox.sh tenant <id>...   creates each tenant's erasure key in OpenBao
set -euo pipefail

cd "$(dirname "$0")/.."

PROJECT="${BLACKBOX_PROJECT:-company-records-blackbox}"
DIR="${BLACKBOX_DIR:-build/blackbox}"
HTTP_PORT="${BLACKBOX_HTTP_PORT:-38080}"
METRICS_PORT="${BLACKBOX_METRICS_PORT:-39090}"
POSTGRES_PORT="${BLACKBOX_POSTGRES_PORT:-35443}"
PGBOUNCER_PORT="${BLACKBOX_PGBOUNCER_PORT:-36443}"
FLOCI_PORT="${BLACKBOX_FLOCI_PORT:-34569}"
OPENBAO_PORT="${BLACKBOX_OPENBAO_PORT:-38203}"
PUSHGATEWAY_PORT="${BLACKBOX_PUSHGATEWAY_PORT:-39093}"
WIREMOCK_PORT="${BLACKBOX_WIREMOCK_PORT:-38089}"
READY_TRIES="${BLACKBOX_READY_TRIES:-60}"

export BLACKBOX_POSTGRES_PORT="$POSTGRES_PORT" BLACKBOX_PGBOUNCER_PORT="$PGBOUNCER_PORT" BLACKBOX_FLOCI_PORT="$FLOCI_PORT" \
  BLACKBOX_OPENBAO_PORT="$OPENBAO_PORT" BLACKBOX_PUSHGATEWAY_PORT="$PUSHGATEWAY_PORT" BLACKBOX_WIREMOCK_PORT="$WIREMOCK_PORT"

compose() { docker compose -p "$PROJECT" -f docker-compose.yml -f docker-compose.blackbox.yml "$@"; }

url() { printf 'http://localhost:%s' "$HTTP_PORT"; }

ready() { curl -fsS --max-time 2 "$(url)/readyz" >/dev/null 2>&1; }

write_env() {
  local secrets="$DIR/secrets" wm="http://localhost:$WIREMOCK_PORT" floci="http://localhost:$FLOCI_PORT"
  cat > "$DIR/env" <<EOF
APP_ENV=local
SERVICE_NAME=company-records
OBSERVABILITY_DOMAIN=tender_management
LOG_LEVEL=info
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
OTEL_TRACES_SAMPLER_ARG=0
PROMETHEUS_PUSHGATEWAY_URL=http://localhost:$PUSHGATEWAY_PORT
FRESH_AUTH_MAX_AGE_SECONDS=900
DATABASE_URL_FILE=$secrets/database_url
OUTBOX_RELAY_DATABASE_URL_FILE=$secrets/relay_database_url
AUDIT_DATABASE_URL_FILE=$secrets/audit_database_url
JOB_DATABASE_URL_FILE=$secrets/job_database_url
MIGRATION_DATABASE_URL_FILE=$secrets/migration_database_url
PG_BOUNCER_MODE=true
COMPANY_RECORDS_EVENTS_TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:companyrecords-events
SCHEMA_REGISTRY_NAME=companyrecords-events
AWS_REGION=ap-south-1
AWS_ACCESS_KEY_ID=test
AWS_SECRET_ACCESS_KEY=test
AWS_ENDPOINT_URL=$floci
OPENBAO_ADDR=http://localhost:$OPENBAO_PORT
OPENBAO_AUTH_ROLE=company-records
OPENBAO_TOKEN_FILE=$secrets/openbao_token
TRANSIT_MOUNT=transit
TRANSIT_ERASURE_KEY_TEMPLATE=tender-erasure-{tenant_id}
TENDER_BASE_URL=$wm/tender-service
CATALOG_BASE_URL=$wm/catalog
AUDIT_LOG_BASE_URL=$wm
AUDIT_DELIVERY_USE_BATCH=false
CALLER_GATEWAY=cluster.local/ns/gateway/sa/envoy-gateway
CALLER_TENDER_SERVICE=cluster.local/ns/tender-app/sa/tender-service
CALLER_TENDER_DEPARTURE=cluster.local/ns/tender-app/sa/tender-departure
CALLER_METRICS_SCRAPER=cluster.local/ns/monitoring/sa/prometheus
EOF
}

stop_server() {
  local pidfile="$DIR/server.pid" pid
  [ -f "$pidfile" ] || return 0
  pid=$(cat "$pidfile")
  if kill -0 "$pid" 2>/dev/null; then
    kill -TERM "$pid"
    for _ in $(seq 1 30); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
    kill -0 "$pid" 2>/dev/null && kill -KILL "$pid"
  fi
  rm -f "$pidfile"
}

up() {
  mkdir -p "$DIR"
  if ready; then echo "blackbox stack already up at $(url)"; return 0; fi
  [ -x bin/server ] && [ -x bin/migrate ] || { echo "bin/server or bin/migrate is missing: run make build" >&2; exit 1; }
  local services=(postgres pgbouncer floci openbao pushgateway wiremock)
  # Floci has exited during its first start on a fresh volume; one more start settles it.
  compose up -d --wait --wait-timeout 300 "${services[@]}" ||
    { echo "a dependency did not become healthy; starting once more" >&2; compose up -d --wait --wait-timeout 300 "${services[@]}"; }
  compose up --exit-code-from openbao-init openbao-init >/dev/null 2>&1
  PGBOUNCER_ADDR="localhost:$PGBOUNCER_PORT" POSTGRES_ADDR="localhost:$POSTGRES_PORT" bash scripts/dev-secrets.sh "$DIR/secrets" >/dev/null
  write_env
  env -i PATH="$PATH" HOME="$HOME" bash -c "set -a; . '$DIR/env'; set +a; exec bin/migrate" >"$DIR/migrate.log" 2>&1 ||
    { echo "migration failed; see $DIR/migrate.log" >&2; exit 1; }
  env -i PATH="$PATH" HOME="$HOME" HTTP_PORT="$HTTP_PORT" METRICS_PORT="$METRICS_PORT" \
    bash -c "set -a; . '$DIR/env'; set +a; exec bin/server" >"$DIR/server.log" 2>&1 &
  echo $! > "$DIR/server.pid"
  for _ in $(seq 1 "$READY_TRIES"); do
    if ready; then echo "blackbox stack up at $(url) (logs in $DIR)"; return 0; fi
    kill -0 "$(cat "$DIR/server.pid")" 2>/dev/null || break
    sleep 1
  done
  echo "the server did not become ready; see $DIR/server.log" >&2
  tail -n 20 "$DIR/server.log" >&2 || true
  exit 1
}

down() {
  stop_server
  compose down -v --remove-orphans
}

# A tenant is known to the service by its erasure key in the key service (LLD §6.2).
tenant() {
  local id
  for id in "$@"; do
    curl -fsS --max-time 10 -X POST -H "X-Vault-Token: dev-root-token" -d '{"type": "aes256-gcm96", "derived": true}' \
      "http://localhost:$OPENBAO_PORT/v1/transit/keys/tender-erasure-$id" >/dev/null
  done
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  status) if ready; then echo "up at $(url)"; else echo "down"; exit 1; fi ;;
  env) mkdir -p "$DIR" && write_env ;;
  tenant) shift; tenant "$@" ;;
  *) echo "usage: $0 up|down|status|env|tenant <id>..." >&2; exit 2 ;;
esac
