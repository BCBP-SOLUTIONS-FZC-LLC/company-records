#!/usr/bin/env bash
# Floci ready-hook: provisions the Company Records Service's local messaging topology (LLD §5) and its Glue schema
# registry. Runs on container start through the volume mount to /etc/floci/init/ready.d/. In real environments
# infrastructure code provisions all of this; the service never creates any of it.
#
# Creates:
#   SNS topic        companyrecords-events (companyrecords.events in the LLD; SNS names allow no dots)
#   Observer queue   companyrecords-observer-q on that topic, so a local run can see what the service published
#   Glue registry    companyrecords-events, with every schema file found under
#                    internal/adapter/outbound/eventbus/schemas (the repository is mounted read-only at /workspace)
#   Sentinel queue   floci-init-done, created last; the compose healthcheck waits for it
set -euo pipefail

AWS_REGION=ap-south-1
AWS_ACCOUNT=000000000000
MAX_RECEIVES=5
DLQ_RETENTION_SECONDS=345600   # 4 days
REGISTRY=companyrecords-events
SCHEMAS_DIR=/workspace/internal/adapter/outbound/eventbus/schemas

# The compat image's AWS CLI defaults to us-east-1; Floci isolates regions.
export AWS_DEFAULT_REGION="$AWS_REGION"
export AWS_REGION="$AWS_REGION"

topic_arn() { printf 'arn:aws:sns:%s:%s:%s' "$AWS_REGION" "$AWS_ACCOUNT" "$1"; }
queue_arn() { printf 'arn:aws:sqs:%s:%s:%s' "$AWS_REGION" "$AWS_ACCOUNT" "$1"; }

# create_queue_with_dlq <queue>: <queue>-dlq (4-day retention), then <queue> with a redrive policy to it after five
# receives.
create_queue_with_dlq() {
  local queue="$1" dlq="${1}-dlq" attrs
  aws sqs create-queue --queue-name "$dlq" \
    --attributes "MessageRetentionPeriod=${DLQ_RETENTION_SECONDS}" >/dev/null
  attrs=$(mktemp)
  cat > "$attrs" <<EOF
{
  "RedrivePolicy": "{\"deadLetterTargetArn\":\"$(queue_arn "$dlq")\",\"maxReceiveCount\":\"${MAX_RECEIVES}\"}"
}
EOF
  aws sqs create-queue --queue-name "$queue" --attributes "file://$attrs" >/dev/null
  rm -f "$attrs"
}

# snake_case file stem -> PascalCase Glue schema name.
pascal() { printf '%s' "$1" | awk -F_ '{ for (i = 1; i <= NF; i++) printf "%s%s", toupper(substr($i,1,1)), substr($i,2) }'; }

# ── Published topic and its observer queue ──────────────────────────────
aws sns create-topic --name companyrecords-events >/dev/null
create_queue_with_dlq companyrecords-observer-q
aws sns subscribe \
  --topic-arn "$(topic_arn companyrecords-events)" \
  --protocol sqs \
  --notification-endpoint "$(queue_arn companyrecords-observer-q)" \
  --attributes RawMessageDelivery=true >/dev/null

# ── Glue schema registry ────────────────────────────────────────────────
aws glue create-registry --registry-name "$REGISTRY" >/dev/null
schema_count=0
if [ -d "$SCHEMAS_DIR" ]; then
  for file in "$SCHEMAS_DIR"/*.json; do
    [ -f "$file" ] || continue
    name=$(pascal "$(basename "$file" .json)")
    aws glue create-schema \
      --registry-id "RegistryName=${REGISTRY}" \
      --schema-name "$name" \
      --data-format JSON \
      --compatibility BACKWARD \
      --schema-definition "file://${file}" >/dev/null
    schema_count=$((schema_count + 1))
  done
else
  echo "no schema directory at $SCHEMAS_DIR: registry $REGISTRY left empty"
fi

# ── Sentinel ────────────────────────────────────────────────────────────
aws sqs create-queue --queue-name floci-init-done >/dev/null

echo "Floci init complete: topic companyrecords-events, ${schema_count} schemas in ${REGISTRY}."
