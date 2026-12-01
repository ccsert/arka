{{- define "arka.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end }}

{{- define "arka.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else if contains (include "arka.name" .) .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "arka.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{- define "arka.selectorLabels" -}}
app.kubernetes.io/name: {{ include "arka.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: server
{{- end }}

{{- define "arka.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{ include "arka.selectorLabels" . }}
{{- end }}

{{- define "arka.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "arka.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end }}

{{- define "arka.image" -}}
{{- include "arka.imageRef" (dict "image" .Values.image "appVersion" .Chart.AppVersion) -}}
{{- end }}

{{- define "arka.imageRef" -}}
{{- if .image.digest -}}
{{- printf "%s@%s" .image.repository .image.digest -}}
{{- else -}}
{{- printf "%s:%s" .image.repository (default .appVersion .image.tag) -}}
{{- end -}}
{{- end }}

{{- define "arka.secretName" -}}
{{- default (printf "%s-runtime" (include "arka.fullname" . | trunc 55 | trimSuffix "-")) .Values.existingSecret -}}
{{- end }}

{{- define "arka.migrationName" -}}
{{- printf "%s-migrate" (include "arka.fullname" . | trunc 55 | trimSuffix "-") -}}
{{- end }}

{{- define "arka.migrationSecretName" -}}
{{- default (printf "%s-db" (include "arka.migrationName" . | trunc 60 | trimSuffix "-")) .Values.existingSecret -}}
{{- end }}

{{- define "arka.devPostgresName" -}}
{{- printf "%s-dev-postgres" (include "arka.fullname" . | trunc 50 | trimSuffix "-") -}}
{{- end }}

{{- define "arka.devRustfsName" -}}
{{- printf "%s-dev-rustfs" (include "arka.fullname" . | trunc 52 | trimSuffix "-") -}}
{{- end }}

{{- define "arka.baseURL" -}}
{{- if .Values.baseURL -}}
{{- .Values.baseURL -}}
{{- else if .Values.ingress.enabled -}}
{{- printf "%s://%s" (ternary "https" "http" (not (empty .Values.ingress.tlsSecretName))) (required "ingress.host is required" .Values.ingress.host) -}}
{{- else -}}
{{- printf "http://%s.%s.svc" (include "arka.fullname" .) .Release.Namespace -}}
{{- end -}}
{{- end }}

{{- define "arka.s3Endpoint" -}}
{{- if .Values.devDependencies.enabled -}}
{{- printf "http://%s:9000" (include "arka.devRustfsName" .) -}}
{{- else -}}
{{- .Values.storage.s3.endpoint -}}
{{- end -}}
{{- end }}

{{- define "arka.databaseURL" -}}
{{- if .Values.devDependencies.enabled -}}
{{- $password := required "devDependencies.postgres.password is required" .Values.devDependencies.postgres.password | urlquery | replace "+" "%20" -}}
{{- printf "postgres://arka:%s@%s:5432/arka?sslmode=disable" $password (include "arka.devPostgresName" .) -}}
{{- else -}}
{{- required "secret.databaseURL is required when existingSecret is empty" (trim .Values.secret.databaseURL) -}}
{{- end -}}
{{- end }}

{{- define "arka.secretData" -}}
ARKA_DATABASE_URL: {{ include "arka.databaseURL" . | quote }}
ARKA_AUTH_SIGNING_KEY: {{ required "secret.authSigningKey is required when existingSecret is empty" (trim .Values.secret.authSigningKey) | quote }}
ARKA_BOOTSTRAP_ADMIN_PASSWORD: {{ required "secret.bootstrapAdminPassword is required when existingSecret is empty" (trim .Values.secret.bootstrapAdminPassword) | quote }}
{{- if eq .Values.storage.driver "s3" }}
ARKA_S3_ACCESS_KEY: {{ required "secret.s3AccessKey is required for managed S3 credentials" (trim .Values.secret.s3AccessKey) | quote }}
ARKA_S3_SECRET_KEY: {{ required "secret.s3SecretKey is required for managed S3 credentials" (trim .Values.secret.s3SecretKey) | quote }}
{{- end }}
{{- with trim .Values.secret.metricsAuthToken }}
ARKA_METRICS_AUTH_TOKEN: {{ . | quote }}
{{- end }}
{{- end }}

{{- define "arka.metricsPortName" -}}
{{- ternary "metrics" "http" .Values.metrics.dedicatedPort -}}
{{- end }}

{{- define "arka.validate" -}}
{{- if not (has .Values.migration.mode (list "hook" "initContainer")) -}}
{{- fail "migration.mode must be hook or initContainer" -}}
{{- end -}}
{{- if not (has .Values.storage.driver (list "fs" "s3")) -}}
{{- fail "storage.driver must be s3 or fs" -}}
{{- end -}}
{{- if eq .Values.storage.driver "fs" -}}
{{- if or .Values.autoscaling.enabled (ne (int .Values.replicaCount) 1) .Values.presign.enabled -}}
{{- fail "filesystem storage requires replicaCount=1, autoscaling disabled and presign disabled" -}}
{{- end -}}
{{- end -}}
{{- if and (eq .Values.storage.driver "s3") (empty (trim (include "arka.s3Endpoint" .))) -}}
{{- fail "storage.s3.endpoint is required for S3 storage" -}}
{{- end -}}
{{- if and .Values.devDependencies.enabled (or .Values.existingSecret (ne .Values.migration.mode "initContainer") (ne .Values.storage.driver "s3") .Values.autoscaling.enabled (ne (int .Values.replicaCount) 1)) -}}
{{- fail "bundled dev dependencies require an inline Secret, initContainer migration, S3, one replica, and no HPA" -}}
{{- end -}}
{{- if and .Values.metrics.serviceMonitor.enabled (not .Values.metrics.enabled) -}}
{{- fail "metrics.serviceMonitor.enabled requires metrics.enabled" -}}
{{- end -}}
{{- if and .Values.metrics.serviceMonitor.useAuthToken (not .Values.existingSecret) (empty (trim .Values.secret.metricsAuthToken)) -}}
{{- fail "metrics.serviceMonitor.useAuthToken requires secret.metricsAuthToken or an existing Secret with ARKA_METRICS_AUTH_TOKEN" -}}
{{- end -}}
{{- end }}

{{- define "arka.configData" -}}
ARKA_LISTEN_ADDR: ":8080"
ARKA_BASE_URL: {{ include "arka.baseURL" . | quote }}
ARKA_CONSOLE_DIST_DIR: "/app/console/dist"
ARKA_STORAGE_DRIVER: {{ .Values.storage.driver | quote }}
ARKA_STORAGE_FS_ROOT: {{ .Values.storage.fs.root | quote }}
ARKA_S3_ENDPOINT: {{ include "arka.s3Endpoint" . | quote }}
ARKA_S3_PUBLIC_ENDPOINT: {{ .Values.storage.s3.publicEndpoint | quote }}
ARKA_S3_REGION: {{ .Values.storage.s3.region | quote }}
ARKA_S3_BUCKET: {{ .Values.storage.s3.bucket | quote }}
ARKA_S3_PATH_STYLE: {{ .Values.storage.s3.pathStyle | quote }}
ARKA_S3_AUTO_CREATE_BUCKET: {{ .Values.storage.s3.autoCreateBucket | quote }}
ARKA_STORAGE_PRESIGN_REDIRECT: {{ .Values.presign.enabled | quote }}
ARKA_STORAGE_PRESIGN_TTL: {{ .Values.presign.ttl | quote }}
ARKA_STORAGE_PRESIGN_MIN_BYTES: {{ .Values.presign.minBytes | int64 | quote }}
ARKA_METRICS_ENABLED: {{ .Values.metrics.enabled | quote }}
ARKA_METRICS_LISTEN_ADDR: {{ ternary ":9090" "" (and .Values.metrics.enabled .Values.metrics.dedicatedPort) | quote }}
ARKA_METRICS_REQUIRE_AUTH: {{ .Values.metrics.serviceMonitor.useAuthToken | quote }}
OTEL_EXPORTER_OTLP_ENDPOINT: {{ .Values.observability.otlpEndpoint | quote }}
OTEL_SERVICE_NAME: {{ .Values.observability.serviceName | quote }}
ARKA_BOOTSTRAP_ADMIN_USER: {{ .Values.auth.bootstrapAdminUser | quote }}
ARKA_JOB_WORKER_ENABLED: {{ .Values.jobs.workerEnabled | quote }}
ARKA_JOB_CONCURRENCY: {{ .Values.jobs.concurrency | quote }}
ARKA_JOB_POLL_INTERVAL: {{ .Values.jobs.pollInterval | quote }}
ARKA_JOB_LEASE_TTL: {{ .Values.jobs.leaseTTL | quote }}
ARKA_RETENTION_SCHEDULE_INTERVAL: {{ .Values.jobs.retentionScheduleInterval | quote }}
ARKA_GC_SCHEDULE_INTERVAL: {{ .Values.jobs.gcScheduleInterval | quote }}
{{- end }}

{{- define "arka.serverSecretEnv" -}}
{{- $keys := list "ARKA_DATABASE_URL" "ARKA_AUTH_SIGNING_KEY" "ARKA_BOOTSTRAP_ADMIN_PASSWORD" -}}
{{- if eq .Values.storage.driver "s3" -}}
{{- $keys = concat $keys (list "ARKA_S3_ACCESS_KEY" "ARKA_S3_SECRET_KEY") -}}
{{- end -}}
{{- range append $keys "ARKA_METRICS_AUTH_TOKEN" }}
- name: {{ . }}
  valueFrom:
    secretKeyRef:
      name: {{ include "arka.secretName" $ }}
      key: {{ . }}
      {{- if and (eq . "ARKA_METRICS_AUTH_TOKEN") (not $.Values.metrics.serviceMonitor.useAuthToken) }}
      optional: true
      {{- end }}
{{- end -}}
{{- end }}

{{- define "arka.migrationContainer" -}}
name: migrate
image: {{ include "arka.image" .root | quote }}
imagePullPolicy: {{ .root.Values.image.pullPolicy }}
args: ["migrate"]
securityContext:
  {{- toYaml .root.Values.securityContext | nindent 2 }}
resources:
  {{- toYaml .root.Values.resources | nindent 2 }}
env:
  # migrate opens only PostgreSQL. Keep S3 checks and credentials out of the Job.
  - name: ARKA_STORAGE_DRIVER
    value: fs
  - name: ARKA_DATABASE_URL
    valueFrom:
      secretKeyRef:
        name: {{ .secretName }}
        key: ARKA_DATABASE_URL
volumeMounts:
  - name: tmp
    mountPath: /tmp
{{- end }}
