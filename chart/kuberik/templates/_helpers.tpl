{{/*
Common name helpers for the kuberik chart.
*/}}

{{- define "kuberik.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "kuberik.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "kuberik.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "kuberik.labels" -}}
app.kubernetes.io/name: {{ include "kuberik.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- with .Values.commonLabels }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{- define "kuberik.commonAnnotations" -}}
{{- with .Values.commonAnnotations }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{- /* appVersion is the rollout-controller version; see _versions.tpl for the placeholder rules. */ -}}
{{- define "kuberik.version.rolloutController" -}}
{{- if eq .Chart.AppVersion "RELEASE-PLACEHOLDER" -}}
{{- .Chart.AppVersion -}}
{{- else -}}
{{- printf "v%s" .Chart.AppVersion -}}
{{- end -}}
{{- end -}}

{{- /*
Controller image: (list <values image> <pinned version>). image.tag overrides
the pinned version. Used by the generated controller templates.
*/ -}}
{{- define "kuberik.image" -}}
{{- $image := index . 0 -}}
{{- printf "%s:%s" $image.repository (default (index . 1) $image.tag) -}}
{{- end -}}

{{/* ── GitHub cache (Valkey) ─────────────────────────────────────────────── */}}

{{/* "true" when the dashboard and the environment controller should use Valkey. */}}
{{- define "kuberik.githubCache.enabled" -}}
{{- with .Values.githubCache }}{{ if or .valkey.enabled .valkey.address }}true{{ end }}{{ end -}}
{{- end -}}

{{/* Deploy the bundled Valkey: enabled and no address of your own. */}}
{{- define "kuberik.githubCache.bundled" -}}
{{- with .Values.githubCache }}{{ if and .valkey.enabled (not .valkey.address) }}true{{ end }}{{ end -}}
{{- end -}}

{{- define "kuberik.githubCache.addrs" -}}
{{- if .Values.githubCache.valkey.address -}}{{ .Values.githubCache.valkey.address }}{{- else -}}kuberik-github-cache.{{ .Values.namespace }}.svc:6379{{- end -}}
{{- end -}}

{{/* The Secret holding the password, or "" for no auth. */}}
{{- define "kuberik.githubCache.secret" -}}
{{- if .Values.githubCache.valkey.existingSecret -}}{{ .Values.githubCache.valkey.existingSecret }}{{- else if (include "kuberik.githubCache.bundled" .) -}}kuberik-github-cache{{- end -}}
{{- end -}}

{{/* Password env var for a container (list items). */}}
{{- define "kuberik.githubCache.passwordEnv" -}}
{{- with (include "kuberik.githubCache.secret" .) }}
- name: GITHUB_CACHE_VALKEY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: password
{{- end }}
{{- end -}}

{{/*
Args and env the chart adds to a generated controller, by its version define
(hack/sync-controllers.sh puts these includes after each extraArgs/extraEnv).
Only the environment controller has any today.
*/}}
{{- define "kuberik.injectedArgs" -}}
{{- $ctx := index . 0 -}}
{{- if and (eq (index . 1) "environmentController") (include "kuberik.githubCache.enabled" $ctx) }}
- --github-cache=valkey
- --github-cache-valkey-addrs={{ include "kuberik.githubCache.addrs" $ctx }}
- --github-cache-ttl={{ $ctx.Values.githubCache.valkey.ttl }}
{{- with $ctx.Values.githubCache.valkey.username }}
- --github-cache-valkey-username={{ . }}
{{- end }}
{{- if $ctx.Values.githubCache.valkey.tls }}
- --github-cache-valkey-tls
{{- end }}
{{- end }}
{{- end -}}

{{- define "kuberik.injectedEnv" -}}
{{- $ctx := index . 0 -}}
{{- if and (eq (index . 1) "environmentController") (include "kuberik.githubCache.enabled" $ctx) }}
{{- include "kuberik.githubCache.passwordEnv" $ctx }}
{{- end }}
{{- end -}}
