{{/*
Chart label and the labels every resource carries.
*/}}
{{- define "cr.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "cr.commonLabels" -}}
helm.sh/chart: {{ include "cr.chart" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: company-records
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
{{- end }}

{{/*
Selector labels of the API (LLD §7.1). The API and the CronJobs share app.kubernetes.io/name company-records, so a
peer that admits the service admits both; app.kubernetes.io/component tells them apart.
*/}}
{{- define "cr.apiSelector" -}}
app.kubernetes.io/name: company-records
app.kubernetes.io/component: api
{{- end }}

{{/*
Image reference, pinned by digest.
*/}}
{{- define "cr.image" -}}
{{- $digest := required "image.digest is required: the chart deploys the signed image by digest" .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository $digest -}}
{{- end }}

{{/*
terminationGracePeriodSeconds = shutdownGraceSeconds + 5 s: the pod fails readiness, waits 5 s, then drains (LLD §8.1 item 3).
*/}}
{{- define "cr.terminationGrace" -}}
{{- add (int .Values.shutdownGraceSeconds) 5 -}}
{{- end }}

{{/*
Kebab form of a job name: contact_rehash -> contact-rehash.
*/}}
{{- define "cr.jobKebab" -}}
{{- . | replace "_" "-" -}}
{{- end }}

{{/*
Mesh principal "<namespace>/<service account>" -> "<trust domain>/ns/<namespace>/sa/<service account>", the form the
AuthorizationPolicy admits and the handler compares. Takes (dict "trustDomain" td "principal" p).
*/}}
{{- define "cr.principal" -}}
{{- $parts := splitList "/" .principal -}}
{{- if ne (len $parts) 2 -}}
{{- fail (printf "mesh caller %q must be <namespace>/<service account>" .principal) -}}
{{- end -}}
{{- printf "%s/ns/%s/sa/%s" .trustDomain (index $parts 0) (index $parts 1) -}}
{{- end }}

{{/*
Whether a mesh peer serves a workload: its workloads list names "api" or a job name.
Takes (dict "peer" $peer "workload" "api").
*/}}
{{- define "cr.peerServes" -}}
{{- if has .workload (.peer.workloads | default list) -}}true{{- end -}}
{{- end }}

{{/*
The variables every workload reads from the values of LLD §8.1 and from env.*. An empty value is left unset.
*/}}
{{- define "cr.env" -}}
{{- range $key, $val := .Values.env }}
{{- if ne (toString $val) "" }}
- name: {{ $key }}
  value: {{ $val | toString | quote }}
{{- end }}
{{- end }}
{{- $named := dict "HTTP_PORT" .Values.port "METRICS_PORT" .Values.metricsPort "OPENBAO_ADDR" .Values.openbao.addr "OPENBAO_AUTH_ROLE" .Values.openbao.authRole "TRANSIT_MOUNT" .Values.transit.mount "TRANSIT_ERASURE_KEY_TEMPLATE" .Values.transit.erasureKeyTemplate "ENCRYPTION_TRANSIT_TIMEOUT" .Values.transit.timeout "ENCRYPTION_TRANSIT_RETRIES" .Values.transit.retries "OPENBAO_EPOCH_KV_PATH" .Values.epoch.kvPath "ENCRYPTION_PROBE_TENANT_ID" .Values.encryption.probeTenantId "TENDER_BASE_URL" .Values.tender.baseUrl "CATALOG_BASE_URL" .Values.catalog.baseUrl "AUDIT_LOG_BASE_URL" .Values.auditLog.baseUrl "PROMETHEUS_PUSHGATEWAY_URL" .Values.pushgateway.url "OTEL_EXPORTER_OTLP_ENDPOINT" .Values.otel.endpoint "COMPANY_RECORDS_EVENTS_TOPIC_ARN" .Values.events.topicArn "FRESH_AUTH_MAX_AGE_SECONDS" .Values.freshAuthMaxAgeSeconds "SHUTDOWN_GRACE" .Values.shutdownGraceSeconds }}
{{- range $key := keys $named | sortAlpha }}
{{- $val := get $named $key }}
{{- if ne (toString $val) "" }}
- name: {{ $key }}
  value: {{ $val | toString | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Mesh caller principals (LLD §6.3) as CALLER_* variables, the principals the AuthorizationPolicy admits.
*/}}
{{- define "cr.callerEnv" -}}
{{- $c := .Values.mesh.callers }}
{{- $td := .Values.mesh.trustDomain }}
{{- $callers := dict "CALLER_GATEWAY" $c.gateway "CALLER_TENDER_SERVICE" $c.tenderService "CALLER_TENDER_DEPARTURE" $c.tenderDeparture "CALLER_METRICS_SCRAPER" $c.metricsScraper }}
{{- range $key := keys $callers | sortAlpha }}
{{- $val := get $callers $key }}
{{- if $val }}
- name: {{ $key }}
  value: {{ include "cr.principal" (dict "trustDomain" $td "principal" $val) | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Secret files. A credential is one Kubernetes Secret, mounted read-only at the directory of its file variable; the
file name is the Secret's key. Takes (dict "root" $ "files" (list (dict "env" "DATABASE_URL_FILE" "path" <path> "secret" <name>) ...)).
*/}}
{{- define "cr.secretEnv" -}}
{{- range .files }}
- name: {{ .env }}
  value: {{ .path | quote }}
{{- end }}
{{- end }}

{{- define "cr.secretVolumeMounts" -}}
{{- range .files }}
- name: secret-{{ .env | lower | replace "_" "-" }}
  mountPath: {{ dir .path }}
  readOnly: true
{{- end }}
{{- end }}

{{- define "cr.secretVolumes" -}}
{{- range .files }}
- name: secret-{{ .env | lower | replace "_" "-" }}
  secret:
    secretName: {{ required (printf "the Secret name behind %s is required" .env) .secret }}
    defaultMode: 0440
    items:
      - key: {{ base .path }}
        path: {{ base .path }}
{{- end }}
{{- end }}

{{/*
The secret files of each credential. Takes the credential name and the root context; returns a list as YAML.
*/}}
{{- define "cr.file" -}}
{{- $v := .root.Values -}}
{{- $name := .name -}}
{{- if eq $name "database" -}}
env: DATABASE_URL_FILE
path: {{ $v.database.urlFile }}
secret: {{ $v.secrets.database.secretName }}
{{- else if eq $name "relayDatabase" -}}
env: OUTBOX_RELAY_DATABASE_URL_FILE
path: {{ $v.database.relayUrlFile }}
secret: {{ $v.secrets.relayDatabase.secretName }}
{{- else if eq $name "auditDatabase" -}}
env: AUDIT_DATABASE_URL_FILE
path: {{ $v.database.auditUrlFile }}
secret: {{ $v.secrets.auditDatabase.secretName }}
{{- else if eq $name "jobDatabase" -}}
env: JOB_DATABASE_URL_FILE
path: {{ $v.database.jobUrlFile }}
secret: {{ $v.secrets.jobDatabase.secretName }}
{{- else if eq $name "migrationDatabase" -}}
env: MIGRATION_DATABASE_URL_FILE
path: {{ $v.database.migrationUrlFile }}
secret: {{ $v.secrets.migrationDatabase.secretName }}
{{- else if eq $name "openbaoCa" -}}
env: OPENBAO_CA_FILE
path: {{ $v.openbao.caFile }}
secret: {{ $v.secrets.openbaoCa.secretName }}
{{- else -}}
{{- fail (printf "unknown credential %q" $name) -}}
{{- end -}}
{{- end }}

{{/*
Pod and container security contexts shared by every workload.
*/}}
{{- define "cr.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "cr.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop:
    - ALL
{{- end }}

{{/*
Zone topology spread. Takes (dict "root" $ "selector" "<yaml>").
*/}}
{{- define "cr.topologySpread" -}}
{{- if .root.Values.topologySpread.topologyKey }}
topologySpreadConstraints:
  - maxSkew: {{ .root.Values.topologySpread.maxSkew }}
    topologyKey: {{ .root.Values.topologySpread.topologyKey }}
    whenUnsatisfiable: DoNotSchedule
    labelSelector:
      matchLabels:
        {{- .selector | nindent 8 }}
{{- end }}
{{- end }}
