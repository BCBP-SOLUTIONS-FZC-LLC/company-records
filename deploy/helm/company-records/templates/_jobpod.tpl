{{/*
Pod template of one CronJob (LLD §7.1): `jobs <name>` with the credential of its pool only. cmd/jobs requires both
URL variables of the job and relay pools to be set, so each is set and only the credential the job uses is mounted; the
other path is never read. A job with openbao true also mounts the CA of OpenBao. A job whose credential is "database"
also gets DATABASE_URL_FILE. The restore repair passes its restorePoint, which becomes RESTORE_POINT. Takes (dict "root"
$ "name" <job> "cj" <values> "restorePoint" <time, optional>).
*/}}
{{- define "cr.jobPodTemplate" -}}
{{- $root := .root -}}
{{- $name := .name -}}
{{- $cj := .cj -}}
{{- $mounted := list (include "cr.file" (dict "root" $root "name" $cj.credential) | fromYaml) -}}
{{- $set := list (include "cr.file" (dict "root" $root "name" "jobDatabase") | fromYaml) (include "cr.file" (dict "root" $root "name" "relayDatabase") | fromYaml) -}}
{{- if eq $cj.credential "database" -}}
{{- $set = concat $set $mounted -}}
{{- end -}}
{{- if $cj.openbao -}}
{{- $ca := include "cr.file" (dict "root" $root "name" "openbaoCa") | fromYaml -}}
{{- $mounted = append $mounted $ca -}}
{{- $set = append $set $ca -}}
{{- end -}}
metadata:
  labels:
    {{- include "cr.commonLabels" $root | nindent 4 }}
    app.kubernetes.io/name: company-records
    app.kubernetes.io/component: job
    company-records.bcbp-solutions.com/job: {{ include "cr.jobKebab" $name }}
spec:
  restartPolicy: Never
  serviceAccountName: {{ $root.Values.serviceAccounts.api.name }}
  {{- with $root.Values.imagePullSecrets }}
  imagePullSecrets:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  securityContext:
    {{- include "cr.podSecurityContext" $root | nindent 4 }}
  containers:
    - name: jobs
      image: {{ include "cr.image" $root | quote }}
      imagePullPolicy: {{ $root.Values.image.pullPolicy }}
      command: ["/jobs"]
      args: [{{ include "cr.jobKebab" $name | quote }}]
      securityContext:
        {{- include "cr.containerSecurityContext" $root | nindent 8 }}
      env:
        {{- include "cr.env" $root | nindent 8 }}
        {{- include "cr.secretEnv" (dict "files" $set) | nindent 8 }}
        {{- with .restorePoint }}
        - name: RESTORE_POINT
          value: {{ . | quote }}
        {{- end }}
        {{- if gt (int $cj.intervalSeconds) 0 }}
        - name: JOB_INTERVAL_SECONDS
          value: {{ $cj.intervalSeconds | toString | quote }}
        {{- end }}
        {{- if gt (int $cj.staleAfterSeconds) 0 }}
        - name: JOB_STALE_AFTER_SECONDS
          value: {{ $cj.staleAfterSeconds | toString | quote }}
        {{- end }}
      resources:
        {{- toYaml $root.Values.jobResources | nindent 8 }}
      volumeMounts:
        - name: tmp
          mountPath: /tmp
        {{- include "cr.secretVolumeMounts" (dict "files" $mounted) | nindent 8 }}
  volumes:
    - name: tmp
      emptyDir: {}
    {{- include "cr.secretVolumes" (dict "files" $mounted) | nindent 4 }}
  {{- with $root.Values.nodeSelector }}
  nodeSelector:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  {{- with $root.Values.tolerations }}
  tolerations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end }}
