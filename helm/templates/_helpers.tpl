{{/*
By default the Service name is the bare chart name ("inventory"), not a
release-prefixed one, so other services can reach it at a stable DNS name.
Set fullnameOverride to change it.
*/}}

{{- define "inventory.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "inventory.fullname" -}}
{{- default (include "inventory.name" .) .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "inventory.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Labels on every resource. */}}
{{- define "inventory.labels" -}}
helm.sh/chart: {{ include "inventory.chart" . }}
{{ include "inventory.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | trunc 63 | quote }}
app.kubernetes.io/part-of: sank
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Labels the Service uses to find the pods. Never change them on a live release. */}}
{{- define "inventory.selectorLabels" -}}
app.kubernetes.io/name: {{ include "inventory.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}


{{/*
The database pod gets its own name label ("inventory-db"), so the inventory
Service and Deployment selectors never match it.
*/}}
{{- define "inventory.dbFullname" -}}
{{- printf "%s-db" (include "inventory.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "inventory.dbLabels" -}}
helm.sh/chart: {{ include "inventory.chart" . }}
{{ include "inventory.dbSelectorLabels" . }}
app.kubernetes.io/component: database
app.kubernetes.io/part-of: sank
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "inventory.dbSelectorLabels" -}}
app.kubernetes.io/name: {{ include "inventory.dbFullname" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* The Secret with DATABASE_URL: the chart's own, or one made by hand for an outside database. */}}
{{- define "inventory.dbSecretName" -}}
{{- if .Values.postgresql.enabled -}}
{{ include "inventory.dbFullname" . }}
{{- else -}}
{{ required "set database.existingSecret when postgresql.enabled is false" .Values.database.existingSecret }}
{{- end -}}
{{- end -}}

{{/* Env vars for the API container and the migrate initContainer. */}}
{{- define "inventory.env" -}}
- name: PORT
  value: {{ .Values.port | quote }}
{{- range $name, $value := merge (dict) .Values.config .Values.peers }}
- name: {{ $name }}
  value: {{ $value | quote }}
{{- end }}
- name: DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ include "inventory.dbSecretName" . }}
      key: DATABASE_URL
{{- end -}}
