{{/* Chart name. */}}
{{- define "agentd-servers.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Fully qualified app name (release + chart, capped for the -relay-join suffix). */}}
{{- define "agentd-servers.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 45 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 45 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 45 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "agentd-servers.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Common labels; call with (dict "ctx" $ "component" "relay"). */}}
{{- define "agentd-servers.labels" -}}
helm.sh/chart: {{ include "agentd-servers.chart" .ctx }}
{{ include "agentd-servers.selectorLabels" . }}
app.kubernetes.io/version: {{ .ctx.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .ctx.Release.Service }}
app.kubernetes.io/part-of: agentd
{{- end }}

{{- define "agentd-servers.selectorLabels" -}}
app.kubernetes.io/name: {{ include "agentd-servers.name" .ctx }}
app.kubernetes.io/instance: {{ .ctx.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/* Image reference; call with (dict "ctx" $ "image" .Values.relay.image). */}}
{{- define "agentd-servers.image" -}}
{{- printf "%s:%s" .image.repository (default .ctx.Chart.AppVersion .image.tag) }}
{{- end }}

{{- define "agentd-servers.relay.fullname" -}}
{{- printf "%s-relay" (include "agentd-servers.fullname" .) }}
{{- end }}

{{- define "agentd-servers.hub.fullname" -}}
{{- printf "%s-hub" (include "agentd-servers.fullname" .) }}
{{- end }}

{{/* Name and key of the Secret holding the relay join token(s). */}}
{{- define "agentd-servers.relay.joinSecretName" -}}
{{- if .Values.relay.joinToken.existingSecret }}
{{- .Values.relay.joinToken.existingSecret }}
{{- else }}
{{- printf "%s-join" (include "agentd-servers.relay.fullname" .) }}
{{- end }}
{{- end }}

{{- define "agentd-servers.relay.joinSecretKey" -}}
{{- if .Values.relay.joinToken.existingSecret }}
{{- .Values.relay.joinToken.existingSecretKey | default "join-token" }}
{{- else }}
{{- "join-token" }}
{{- end }}
{{- end }}

{{/* Relay URL the hub records at init: hub.relayURL, else https://<relay ingress host>. */}}
{{- define "agentd-servers.hub.relayURL" -}}
{{- if .Values.hub.relayURL }}
{{- .Values.hub.relayURL }}
{{- else if and .Values.relay.enabled .Values.relay.ingress.enabled .Values.relay.ingress.host }}
{{- printf "https://%s" .Values.relay.ingress.host }}
{{- else }}
{{- fail "hub.relayURL is required (the relay's public https:// URL) unless relay.ingress is enabled with a host" }}
{{- end }}
{{- end }}
