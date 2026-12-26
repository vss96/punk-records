{{- define "punk-records.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Cut to 41 characters. Kubernetes labels the pods of a StatefulSet with its name plus
"-" and a hash of up to 10 characters, which has to fit in 63 with "-postgresql".
*/}}
{{- define "punk-records.fullname" -}}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 41 | trimSuffix "-" }}
{{- else if contains $name .Release.Name }}
{{- .Release.Name | trunc 41 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 41 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{- define "punk-records.selectorLabels" -}}
app.kubernetes.io/name: {{ include "punk-records.name" . | quote }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{- define "punk-records.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "punk-records.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | regexFind "^[^@]*" | trunc 63 | trimAll "-_." | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "punk-records.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{/*
A secretKeyRef to the user's own Secret if they named one, else to the chart's.
Takes a dict of root, existingSecret, and key (the key in the chart's Secret).
*/}}
{{- define "punk-records.secretKeyRef" -}}
secretKeyRef:
  {{- if .existingSecret.name }}
  name: {{ .existingSecret.name | quote }}
  key: {{ .existingSecret.key | quote }}
  {{- else }}
  name: {{ include "punk-records.fullname" .root | quote }}
  key: {{ .key }}
  {{- end }}
{{- end }}

{{/* Stops an install that punkd would refuse to start with, or that would lose data. */}}
{{- define "punk-records.validate" -}}
{{- if not (or (trim .Values.auth.apiKey) .Values.auth.existingSecret.name) }}
{{- fail "Set auth.apiKey (for example, to the output of \"openssl rand -hex 32\") or auth.existingSecret.name" }}
{{- end }}
{{- $external := or .Values.database.url .Values.database.existingSecret.name }}
{{- if .Values.postgresql.enabled }}
{{- if $external }}
{{- fail "Set either postgresql.enabled or database, not both" }}
{{- end }}
{{- if not (or .Values.postgresql.password .Values.postgresql.existingSecret.name) }}
{{- fail "Set postgresql.password or postgresql.existingSecret.name" }}
{{- end }}
{{- else if not $external }}
{{- fail "Set database.url or database.existingSecret.name to use your own PostgreSQL with pgvector, or postgresql.enabled=true to run one here" }}
{{- end }}
{{- $provider := .Values.embedding.provider }}
{{- if not $provider }}
{{- fail "Set embedding.provider to openai, gemini, ollama, or localhash (for trials). Changing it later hides the facts already stored" }}
{{- end }}
{{- if and (has $provider (list "openai" "gemini")) (not (or .Values.embedding.apiKey .Values.embedding.existingSecret.name)) }}
{{- fail (printf "Set embedding.apiKey or embedding.existingSecret.name for %s" $provider) }}
{{- end }}
{{- if and (eq $provider "ollama") (not .Values.embedding.baseURL) }}
{{- fail "Set embedding.baseURL to the address of your Ollama server" }}
{{- end }}
{{- if and .Values.httpRoute.enabled (not .Values.httpRoute.parentRefs) }}
{{- fail "Set httpRoute.parentRefs to the Gateway to attach to" }}
{{- end }}
{{- /* Helm 4 rejects a variable that is listed twice, and Helm 3 can drop both on an upgrade. */}}
{{- $managed := list "PUNK_ADDR" "PUNK_STORAGE" "PUNK_API_KEY" "DATABASE_URL" "EMBEDDING_PROVIDER" "EMBEDDING_MODEL" "EMBEDDING_DIMENSIONS" "OPENAI_API_KEY" "OPENAI_BASE_URL" "GEMINI_API_KEY" "GEMINI_BASE_URL" "OLLAMA_URL" }}
{{- if .Values.postgresql.enabled }}
{{- $managed = append $managed "PGPASSWORD" }}
{{- end }}
{{- $labels := set (include "punk-records.labels" . | fromYaml) "app.kubernetes.io/component" "punkd" }}
{{- range $name, $_ := .Values.podLabels }}
{{- if hasKey $labels $name }}
{{- fail (printf "podLabels can't set %s: the chart does" $name) }}
{{- end }}
{{- end }}
{{- range .Values.extraEnv }}
{{- if has .name $managed }}
{{- fail (printf "extraEnv can't set %s: the chart does, from its other values" .name) }}
{{- end }}
{{- end }}
{{- end }}
