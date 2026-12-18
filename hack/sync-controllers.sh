#!/usr/bin/env bash
# Generate the chart's controller templates and CRDs from each controller's
# release install.yaml, which is `kustomize build config/default` of that repo
# at the pinned tag. Each controller repo's config/ stays the only source:
# fix a manifest there, release it, pin it here, rerun this script.
#
#   hack/sync-controllers.sh           # regenerate from the pinned tags
#   hack/sync-controllers.sh --check   # fail if the committed output is stale
#
# Pins: Chart.yaml appVersion (rollout-controller) and templates/_versions.tpl
# (the others). Output: templates/generated/<controller>.yaml and files/crds/.
# Nothing under those paths is edited by hand. The Helm knobs every controller
# gets are the same: <values>.enabled, image, replicas, resources, extraArgs,
# extraEnv, priorityClassName, topologySpreadConstraints, plus the chart-wide
# imagePullSecrets, podSecurityContext, nodeSelector, tolerations and affinity.
# Chart-level settings that a controller needs as args or env (today only the
# GitHub cache for the environment controller) come in through the
# kuberik.injectedArgs / kuberik.injectedEnv helpers placed after extraArgs and
# extraEnv.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
chart="$root/chart/kuberik"

# repo  values-path  version-define
CONTROLLERS=(
  "rollout-controller     rolloutController        rolloutController"
  "release-controller     releaseController        releaseController"
  "datadog-controller     integrations.datadog     datadogController"
  "openkruise-controller  integrations.openkruise  openkruiseController"
  "environment-controller integrations.environment environmentController"
  "prometheus-controller  integrations.prometheus  prometheusController"
)

check=false
[ "${1:-}" = "--check" ] && check=true

pinned() { # version-define -> tag
  if [ "$1" = rolloutController ]; then
    echo "v$(yq '.appVersion' "$chart/Chart.yaml")"
  else
    sed -nE "s/.*define \"kuberik\.version\.$1\" -\}\}([^{]*)\{\{- end.*/\1/p" "$chart/templates/_versions.tpl"
  fi
}

out="$(mktemp -d)"; trap 'rm -rf "$out"' EXIT
mkdir -p "$out/generated" "$out/crds"

for line in "${CONTROLLERS[@]}"; do
  read -r repo vpath vdef <<<"$line"
  tag="$(pinned "$vdef")"
  if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]]; then
    echo "$repo: no release pinned ('$tag'); run hack/set-chart-versions.sh first" >&2
    exit 1
  fi
  src="$out/$repo.install.yaml"
  curl -fsSL "https://github.com/kuberik/$repo/releases/download/$tag/install.yaml" -o "$src"
  if grep -q '{{' "$src"; then
    echo "$repo $tag: install.yaml contains '{{', which Helm would read as a template" >&2
    exit 1
  fi

  # CRDs: one file each, verbatim, consumed by templates/crds.yaml.
  python3 - "$src" "$out/crds" <<'PY'
import re, sys
src, out = sys.argv[1:]
for doc in re.split(r"^---\s*$", open(src).read(), flags=re.M):
    if re.search(r"^kind: CustomResourceDefinition\s*$", doc, re.M):
        name = re.search(r"^  name: (\S+)", doc, re.M).group(1)
        open(f"{out}/{name}.yaml", "w").write(doc.lstrip("\n"))
PY

  # Everything else, with placeholders where Helm values go. The Namespace is
  # the chart's own (templates/namespace.yaml); kuberik-system, also inside
  # service account usernames, becomes .Values.namespace.
  yq '
    select(.kind != null and .kind != "CustomResourceDefinition" and .kind != "Namespace")
    | (.. | select(tag == "!!str" and . == "kuberik-system")) = "__NS__"
    | (.. | select(tag == "!!str" and test(":kuberik-system:"))) |= sub(":kuberik-system:", ":__NS__:")
    | with(.metadata.labels | select(."app.kubernetes.io/managed-by" == "kustomize"); ."app.kubernetes.io/managed-by" = "__MANAGED_BY__")
    | (select(.kind == "Deployment") | .spec) |= (
        .replicas = "__REPLICAS__"
        | .template.spec.__POD_EXTRAS__ = "x"
        | .template.spec.securityContext = "__POD_SECURITY_CONTEXT__"
        | .template.spec.containers[0] |= (
            .image = "__IMAGE__"
            | .imagePullPolicy = "__PULL_POLICY__"
            | .args += ["__EXTRA_ARGS__"]
            | with(select(has("env")); .env += ["__EXTRA_ENV__"])
            | with(select(has("env") | not); .__ENV_BLOCK__ = "x")
          )
      )
  ' "$src" > "$out/$repo.body.yaml"

  # Config resources and pod securityContext become the defaults, so an empty
  # value keeps what the controller's config/ ships.
  deploy="$(yq -o json -I0 'select(.kind == "Deployment")' "$src")"
  resources="$(jq -c '.spec.template.spec.containers[0].resources // {}' <<<"$deploy")"
  podsc="$(jq -c '.spec.template.spec.securityContext // {}' <<<"$deploy")"
  # Place resources after the container image fields: swap the original block
  # for a placeholder (yq keeps key order).
  yq -i '(select(.kind == "Deployment") | .spec.template.spec.containers[0].resources) = "__RESOURCES__"' "$out/$repo.body.yaml"

  v=".Values.$vpath"
  awk -v v="$v" -v vdef="$vdef" -v res="$resources" -v podsc="$podsc" '
    function ind(s) { match(s, /^ */); return RLENGTH }
    function sp(n,  r) { r = ""; while (n-- > 0) r = r " "; return r }
    /__NS__/          { gsub(/__NS__/, "{{ .Values.namespace }}") }
    /__MANAGED_BY__/  { sub(/__MANAGED_BY__/, "{{ .Release.Service }}") }
    /: __REPLICAS__$/ { sub(/__REPLICAS__/, "{{ " v ".replicas }}") }
    /: __IMAGE__$/    { sub(/__IMAGE__/, "{{ include \"kuberik.image\" (list " v ".image (include \"kuberik.version." vdef "\" .)) }}") }
    /: __PULL_POLICY__$/ { sub(/__PULL_POLICY__/, "{{ " v ".image.pullPolicy | default \"IfNotPresent\" }}") }
    /- __EXTRA_ARGS__$/ { n = ind($0); print sp(n) "{{- with " v ".extraArgs }}"; print sp(n) "{{- toYaml . | nindent " n " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- include \"kuberik.injectedArgs\" (list . \"" vdef "\") | indent " n " }}"; next }
    /- __EXTRA_ENV__$/  { n = ind($0); print sp(n) "{{- with " v ".extraEnv }}"; print sp(n) "{{- toYaml . | nindent " n " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- include \"kuberik.injectedEnv\" (list . \"" vdef "\") | indent " n " }}"; next }
    /__ENV_BLOCK__: x$/ {
      n = ind($0); print sp(n) "{{- with " v ".extraEnv }}"; print sp(n) "env:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"; next }
    /: __RESOURCES__$/ {
      n = ind($0); print sp(n) "resources:"
      print sp(n + 2) "{{- toYaml (" v ".resources | default (fromJson `" res "`)) | nindent " n + 2 " }}"; next }
    /: __POD_SECURITY_CONTEXT__$/ {
      n = ind($0); print sp(n) "securityContext:"
      print sp(n + 2) "{{- toYaml (.Values.podSecurityContext | default (fromJson `" podsc "`)) | nindent " n + 2 " }}"; next }
    /__POD_EXTRAS__: x$/ {
      n = ind($0)
      print sp(n) "{{- with .Values.imagePullSecrets }}"; print sp(n) "imagePullSecrets:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- with " v ".priorityClassName }}"; print sp(n) "priorityClassName: {{ . }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- with " v ".topologySpreadConstraints }}"; print sp(n) "topologySpreadConstraints:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- with .Values.nodeSelector }}"; print sp(n) "nodeSelector:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- with .Values.tolerations }}"; print sp(n) "tolerations:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"
      print sp(n) "{{- with .Values.affinity }}"; print sp(n) "affinity:"; print sp(n) "  {{- toYaml . | nindent " n + 2 " }}"; print sp(n) "{{- end }}"
      next }
    { print }
  ' "$out/$repo.body.yaml" > "$out/$repo.tmpl.yaml"
  if grep -q '__[A-Z_]*__' "$out/$repo.tmpl.yaml"; then
    echo "$repo: unreplaced placeholder" >&2; grep -n '__[A-Z_]*__' "$out/$repo.tmpl.yaml" >&2; exit 1
  fi

  # ValidatingAdmissionPolicies need Kubernetes 1.30+, so they get their own
  # gate. Split documents by kind into the main file and an admission file.
  header="# Generated by hack/sync-controllers.sh from kuberik/$repo $tag install.yaml
# (config/default of that tag). Do not edit: change the controller's config/,
# release it, pin it, and rerun the script."
  awk -v main="$out/generated/$repo.yaml.body" -v adm="$out/generated/$repo-admission.yaml.body" '
    BEGIN { doc = "" }
    function flush() { if (doc != "") { printf "---\n%s", doc > (isadm ? adm : main) } doc = ""; isadm = 0 }
    /^---$/ { flush(); next }
    /^kind: ValidatingAdmissionPolicy(Binding)?$/ { isadm = 1 }
    { doc = doc $0 "\n" }
    END { flush() }
  ' "$out/$repo.tmpl.yaml"
  { echo "$header"; echo "{{- if $v.enabled }}"; cat "$out/generated/$repo.yaml.body"; echo "{{- end }}"; } > "$out/generated/$repo.yaml"
  if [ -s "$out/generated/$repo-admission.yaml.body" ]; then
    { echo "$header"
      echo "{{- if and $v.enabled .Values.admissionPolicies.enabled (.Capabilities.APIVersions.Has \"admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy\") }}"
      cat "$out/generated/$repo-admission.yaml.body"; echo "{{- end }}"; } > "$out/generated/$repo-admission.yaml"
  fi
  rm -f "$out"/generated/*.body
  echo "$repo $tag"
done

if $check; then
  diff -r "$out/generated" "$chart/templates/generated" && diff -r "$out/crds" "$chart/files/crds" || {
    echo "Generated chart files are stale: run hack/sync-controllers.sh and commit the result." >&2; exit 1; }
  echo "ok: generated templates and CRDs match the pinned releases"
else
  rm -rf "$chart/templates/generated" "$chart/files/crds"
  mkdir -p "$chart/templates/generated" "$chart/files"
  cp "$out"/generated/*.yaml "$chart/templates/generated/"
  cp -r "$out/crds" "$chart/files/crds"
fi
