{{/*
Expand the name of the chart.
*/}}
{{- define "go-avatar.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "go-avatar.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "go-avatar.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels applied to every resource.
*/}}
{{- define "go-avatar.labels" -}}
helm.sh/chart: {{ include "go-avatar.chart" . }}
app.kubernetes.io/name: {{ include "go-avatar.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels for one component. Usage:
  include "go-avatar.selectorLabels" (dict "root" . "component" "api")
*/}}
{{- define "go-avatar.selectorLabels" -}}
app.kubernetes.io/name: {{ include "go-avatar.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/*
Resource labels including the component label.
*/}}
{{- define "go-avatar.componentLabels" -}}
{{ include "go-avatar.labels" .root }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "go-avatar.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "go-avatar.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "go-avatar.configMapName" -}}
{{- printf "%s-config" (include "go-avatar.fullname" .) }}
{{- end }}

{{- define "go-avatar.secretName" -}}
{{- if .Values.existingSecret }}
{{- .Values.existingSecret }}
{{- else }}
{{- printf "%s-secret" (include "go-avatar.fullname" .) }}
{{- end }}
{{- end }}

{{- define "go-avatar.postgresHost" -}}
{{- if .Values.postgres.enabled }}
{{- printf "%s-postgres" (include "go-avatar.fullname" .) }}
{{- else }}
{{- required "postgres.host is required when postgres.enabled=false" .Values.postgres.host }}
{{- end }}
{{- end }}

{{- define "go-avatar.valkeyHost" -}}
{{- if .Values.valkey.enabled }}
{{- printf "%s-valkey" (include "go-avatar.fullname" .) }}
{{- else }}
{{- required "valkey.host is required when valkey.enabled=false" .Values.valkey.host }}
{{- end }}
{{- end }}

{{- define "go-avatar.rustfsHost" -}}
{{- if .Values.rustfs.enabled }}
{{- printf "%s-rustfs" (include "go-avatar.fullname" .) }}
{{- else }}
{{- required "rustfs.host is required when rustfs.enabled=false" .Values.rustfs.host }}
{{- end }}
{{- end }}

{{- define "go-avatar.rabbitmqHost" -}}
{{- if .Values.rabbitmq.enabled }}
{{- printf "%s-rabbitmq" (include "go-avatar.fullname" .) }}
{{- else }}
{{- required "rabbitmq.host is required when rabbitmq.enabled=false" .Values.rabbitmq.host }}
{{- end }}
{{- end }}

{{- define "go-avatar.s3Endpoint" -}}
{{- $host := include "go-avatar.rustfsHost" . -}}
{{- if contains "://" $host -}}
{{- $host -}}
{{- else -}}
{{- $scheme := "http" -}}
{{- if .Values.app.s3UseSSL -}}
{{- $scheme = "https" -}}
{{- end -}}
{{- printf "%s://%s:%v" $scheme $host .Values.rustfs.port -}}
{{- end -}}
{{- end }}

{{- define "go-avatar.s3PublicEndpoint" -}}
{{- if .Values.app.s3PublicEndpoint }}
{{- .Values.app.s3PublicEndpoint }}
{{- else }}
{{- include "go-avatar.s3Endpoint" . }}
{{- end }}
{{- end }}

{{- define "go-avatar.otlpEndpoint" -}}
{{- if .Values.app.otlpEndpoint }}
{{- .Values.app.otlpEndpoint }}
{{- else if .Values.observability.enabled }}
{{- printf "http://%s-otel-collector:4318" (include "go-avatar.fullname" .) }}
{{- end }}
{{- end }}

{{- define "go-avatar.databaseURI" -}}
{{- $user := replace "+" "%20" (urlquery .Values.postgres.auth.username) -}}
{{- $password := replace "+" "%20" (urlquery .Values.postgres.auth.password) -}}
{{- $database := replace "+" "%20" (urlquery .Values.postgres.auth.database) -}}
{{- $sslMode := .Values.postgres.sslMode | default "disable" -}}
{{- printf "postgres://%s:%s@%s:%v/%s?sslmode=%s" $user $password (include "go-avatar.postgresHost" .) .Values.postgres.port $database $sslMode }}
{{- end }}

{{- define "go-avatar.rabbitURL" -}}
{{- $user := replace "+" "%20" (urlquery .Values.rabbitmq.auth.username) -}}
{{- $password := replace "+" "%20" (urlquery .Values.rabbitmq.auth.password) -}}
{{- printf "amqp://%s:%s@%s:%v/" $user $password (include "go-avatar.rabbitmqHost" .) .Values.rabbitmq.port }}
{{- end }}

{{- define "go-avatar.configChecksum" -}}
{{- include (printf "%s/configmap.yaml" .Template.BasePath) . | sha256sum }}
{{- end }}

{{- define "go-avatar.secretChecksum" -}}
{{- if .Values.existingSecret -}}
existing
{{- else -}}
{{- include (printf "%s/secret.yaml" .Template.BasePath) . | sha256sum -}}
{{- end -}}
{{- end }}

{{- define "go-avatar.imagePullSecrets" -}}
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- define "go-avatar.podSecurityContext" -}}
runAsNonRoot: true
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "go-avatar.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
runAsNonRoot: true
capabilities:
  drop:
    - ALL
{{- end }}

{{- define "go-avatar.storageClassName" -}}
{{- with .storageClassName }}
storageClassName: {{ . }}
{{- end }}
{{- end }}

{{- define "go-avatar.serviceName" -}}
{{- $root := .root -}}
{{- $svc := .service -}}
{{- if has $svc (list "api" "web" "worker" "grafana" "jaeger" "prometheus" "alertmanager" "opensearch" "opensearch-dashboards" "otel-collector" "alert-webhook") -}}
{{- printf "%s-%s" (include "go-avatar.fullname" $root) $svc -}}
{{- else -}}
{{- $svc -}}
{{- end -}}
{{- end -}}

{{- define "go-avatar.valkeyPassword" -}}
{{- .Values.app.valkeyPassword | default .Values.valkey.password -}}
{{- end -}}
