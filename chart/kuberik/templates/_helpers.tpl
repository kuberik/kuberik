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

{{/* host:port the components connect to: your own, else the bundled chart's HAProxy (HA) or its Service. */}}
{{- define "kuberik.githubCache.addrs" -}}
{{- $v := .Values.valkey | default dict -}}
{{- $name := $v.fullnameOverride | default "kuberik-github-cache" -}}
{{- if .Values.githubCache.valkey.address -}}{{ .Values.githubCache.valkey.address }}
{{- else if (dig "haproxy" "enabled" false $v) -}}{{ $name }}-haproxy.{{ .Release.Namespace }}.svc:6379
{{- else -}}{{ $name }}.{{ .Release.Namespace }}.svc:6379
{{- end -}}
{{- end -}}

{{/* Password env var for a container (list items); none without auth. */}}
{{- define "kuberik.githubCache.passwordEnv" -}}
{{- if .Values.githubCache.valkey.address }}
{{- with .Values.githubCache.valkey.existingSecret }}
- name: GITHUB_CACHE_VALKEY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: password
{{- end }}
{{- else if (dig "auth" "enabled" false (.Values.valkey | default dict)) }}
- name: GITHUB_CACHE_VALKEY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ dig "auth" "usersExistingSecret" "kuberik-github-cache-auth" .Values.valkey }}
      key: default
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
