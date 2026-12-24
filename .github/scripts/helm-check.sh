#!/usr/bin/env bash
# Helm check: helm lint, then helm template and kubeconform validation of the
# rendered chart for every environment's values:
#   base | base+dev | base+staging | base+prod | base+prod+restore-repair
#
# Invoked by validate-quality.yml and by `make helm-check`; both use this
# script, so a local run is what CI runs.
#
# ── Schema coverage ──────────────────────────────────────────────────────
# kubeconform runs with -ignore-missing-schemas:
#   VALIDATED  Deployment, Service, ServiceAccount, CronJob, Job,
#              NetworkPolicy, HorizontalPodAutoscaler, PodDisruptionBudget
#   SKIPPED    ServiceMonitor, PrometheusRule (prometheus-operator),
#              AuthorizationPolicy, VirtualService, DestinationRule (Istio)
# No org-wide CRD schema catalog is adopted for this pipeline yet.
set -euo pipefail

CHART_DIR="deploy/helm/company-records"
BASE_VALUES="${CHART_DIR}/values.yaml"
HELM_VERSION="v3.16.3"
KUBECONFORM_VERSION="v0.6.7"
K8S_VERSION="1.31.0"
RELEASE_NAME="company-records"
NAMESPACE="tender-app"

# The chart requires a digest-pinned image; CI renders with a fixed one.
SHARED_SETS=(
  "--set" "image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

FAILED=0

# ── Tools ─────────────────────────────────────────────────────────────────
echo "::group::Tool setup"
if ! command -v helm >/dev/null 2>&1; then
  echo "helm not found — installing ${HELM_VERSION} via go install..."
  go install "helm.sh/helm/v3/cmd/helm@${HELM_VERSION}"
fi
echo "helm: $(helm version --short 2>/dev/null)"
if ! command -v kubeconform >/dev/null 2>&1; then
  echo "kubeconform not found — installing ${KUBECONFORM_VERSION} via go install..."
  go install "github.com/yannh/kubeconform/cmd/kubeconform@${KUBECONFORM_VERSION}"
fi
KC_VER=$(kubeconform -v 2>/dev/null || echo "installed (version flag unsupported)")
echo "kubeconform: ${KC_VER}"
echo "::endgroup::"

# ── helm lint per environment ─────────────────────────────────────────────
for env in dev staging prod; do
  echo "::group::helm lint [${env}]"
  if ! helm lint "${CHART_DIR}" "${SHARED_SETS[@]}" -f "${BASE_VALUES}" -f "${CHART_DIR}/values-${env}.yaml"; then
    echo "::error file=${CHART_DIR},title=helm lint [${env}]::helm lint failed for [${env}]"
    FAILED=1
  fi
  echo "::endgroup::"
done

# ── helm template + kubeconform ───────────────────────────────────────────
run_combo() {
  local label="$1"; shift
  echo "::group::helm template + kubeconform [${label}]"
  local rendered
  if ! rendered=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" \
      "${SHARED_SETS[@]}" \
      --namespace "${NAMESPACE}" \
      -f "${BASE_VALUES}" \
      "$@" 2>&1); then
    echo "::error file=${CHART_DIR},title=helm template [${label}]::helm template failed for [${label}] — output below"
    printf '%s\n' "${rendered}"
    FAILED=1
    echo "::endgroup::"
    return
  fi
  if ! printf '%s\n' "${rendered}" \
      | kubeconform -strict -summary -ignore-missing-schemas \
          -kubernetes-version "${K8S_VERSION}" -output pretty; then
    echo "::error file=${CHART_DIR},title=kubeconform [${label}]::Manifest validation failed for [${label}] — see output above"
    FAILED=1
  fi
  echo "::endgroup::"
}

run_combo "base"         --set env.APP_ENV=dev
run_combo "base+dev"     -f "${CHART_DIR}/values-dev.yaml"
run_combo "base+staging" -f "${CHART_DIR}/values-staging.yaml"
run_combo "base+prod"    -f "${CHART_DIR}/values-prod.yaml"
# The restore repair Job renders only on demand.
run_combo "base+prod+restore-repair" -f "${CHART_DIR}/values-prod.yaml" \
  --set restoreRepair.enabled=true --set restoreRepair.restorePoint=2030-05-06T07:08:09Z

# ── Job egress, identity and the disabled command ─────────────────────────
# The default deny drops a peer a workload's policy does not name. The re-hash job reads the key service; the restore
# repair Job reads the Tender Service's destruction register, Audit Log and the key service, and stays off by default.
echo "::group::job egress and disabled commands"
rendered=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" \
  --namespace "${NAMESPACE}" -f "${BASE_VALUES}" -f "${CHART_DIR}/values-prod.yaml" \
  --set restoreRepair.enabled=true --set restoreRepair.restorePoint=2030-05-06T07:08:09Z)
# document prints the rendered document of one kind and name.
document() {
  awk -v kind="kind: $1" -v name="  name: $2" '
    function flush() { if (k && n) printf "%s", doc; doc = ""; k = 0; n = 0 }
    /^---/ { flush(); next }
    { doc = doc $0 "\n" } $0 == kind { k = 1 } $0 == name { n = 1 }
    END { flush() }' <<<"${rendered}"
}
require_egress() {
  local policy_name="$1" policy peer; shift
  policy=$(document NetworkPolicy "${policy_name}")
  for peer in "$@"; do
    if ! grep -q "app.kubernetes.io/name: ${peer}$" <<<"${policy}"; then
      echo "::error file=${BASE_VALUES},title=job egress::${policy_name} cannot reach ${peer}"
      FAILED=1
    fi
  done
}
require_egress company-records-api tender-service iam-catalog-admin iam-audit-log openbao
require_egress company-records-job-contact-rehash openbao
require_egress company-records-job-restore-repair tender-service iam-audit-log openbao
restore_job=$(document Job company-records-restore-repair)
for want in "restore-repair" RESTORE_POINT 2030-05-06T07:08:09Z DATABASE_URL_FILE OPENBAO_ADDR OPENBAO_CA_FILE TENDER_BASE_URL AUDIT_LOG_BASE_URL; do
  if ! grep -q -- "${want}" <<<"${restore_job}"; then
    echo "::error file=${BASE_VALUES},title=restore repair::the restore repair Job does not carry ${want}"
    FAILED=1
  fi
done
# On a first install Helm runs the pre-install hooks before it creates anything else, so what the migration Job needs is
# a hook of a lower weight than the Job.
for need in "ServiceAccount company-records-migrator" "NetworkPolicy company-records-migrate"; do
  read -r kind name <<<"${need}"
  object=$(document "${kind}" "${name}")
  for want in '"helm.sh/hook": pre-install,pre-upgrade' '"helm.sh/hook-weight": "-5"'; do
    if ! grep -qF -- "${want}" <<<"${object}"; then
      echo "::error file=${BASE_VALUES},title=first install::the ${kind} ${name} of the migration Job is not a hook before it"
      FAILED=1
    fi
  done
done
rehash_cronjob=$(document CronJob company-records-contact-rehash)
if ! grep -q "suspend: false" <<<"${rehash_cronjob}"; then
  echo "::error file=${BASE_VALUES},title=contact re-hash::the contact re-hash CronJob must render unsuspended"
  FAILED=1
fi
# The re-hash job reaches OpenBao: it needs the key service settings and the CA mount that the other CronJobs do not.
for want in OPENBAO_ADDR OPENBAO_CA_FILE TRANSIT_MOUNT TRANSIT_ERASURE_KEY_TEMPLATE secret-openbao-ca-file; do
  if ! grep -q "${want}" <<<"${rehash_cronjob}"; then
    echo "::error file=${BASE_VALUES},title=contact re-hash::the contact re-hash CronJob does not carry ${want}"
    FAILED=1
  fi
done
if grep -q "OPENBAO_CA_FILE" <<<"$(document CronJob company-records-idempotency-prune)"; then
  echo "::error file=${BASE_VALUES},title=job secrets::a CronJob that does not reach OpenBao mounts its CA"
  FAILED=1
fi
# The restore runbook applies one template during a restore: the Job and its policy, and nothing that would start the API
# or resume a CronJob.
repair=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" --namespace "${NAMESPACE}" \
  -f "${BASE_VALUES}" -f "${CHART_DIR}/values-prod.yaml" \
  --set restoreRepair.enabled=true --set restoreRepair.restorePoint=2030-05-06T07:08:09Z \
  --show-only templates/restore-repair-job.yaml)
kinds=$(grep '^kind: ' <<<"${repair}" | sort | tr '\n' ' ')
if [ "${kinds}" != "kind: Job kind: NetworkPolicy " ]; then
  echo "::error file=${BASE_VALUES},title=restore repair::the runbook's command renders '${kinds}', not the Job and its NetworkPolicy"
  FAILED=1
fi
probed=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" --namespace "${NAMESPACE}" \
  -f "${BASE_VALUES}" -f "${CHART_DIR}/values-prod.yaml" --set encryption.probeTenantId=0197c000-0000-7000-8000-000000000001)
if ! grep -q -A1 "name: ENCRYPTION_PROBE_TENANT_ID" <<<"${probed}"; then
  echo "::error file=${BASE_VALUES},title=key probe::encryption.probeTenantId does not reach the workloads"
  FAILED=1
fi
plain=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" \
  --namespace "${NAMESPACE}" -f "${BASE_VALUES}" -f "${CHART_DIR}/values-prod.yaml")
if grep -q "company-records-restore-repair" <<<"${plain}"; then
  echo "::error file=${BASE_VALUES},title=disabled command::the restore repair Job must not render unless restoreRepair.enabled is set"
  FAILED=1
fi
echo "::endgroup::"

if [ "${FAILED}" -ne 0 ]; then
  echo ""
  echo "::error::Helm check failed — see grouped output above for details."
  exit 1
fi

echo ""
echo "  ✔  helm check passed: lint dev, staging, prod | base | base+dev | base+staging | base+prod | base+prod+restore-repair"
echo "  ⚠  CRD schema coverage: ServiceMonitor, PrometheusRule, AuthorizationPolicy,"
echo "     VirtualService, DestinationRule were SKIPPED (-ignore-missing-schemas)."
