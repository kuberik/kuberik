#!/usr/bin/env bash
# Render-level checks for the chart. Needs only the helm binary.
#
# `helm template --kube-version` sets only .Capabilities.KubeVersion; it does
# not add API groups to .Capabilities.APIVersions. The admission template
# gates on APIVersions.Has, so the tests pass --api-versions explicitly to
# simulate a 1.30+ cluster, and omit it to simulate an older one.
set -euo pipefail
CHART="$(cd "$(dirname "$0")/.." && pwd)"
VAP=admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy
fail=0
t() { helm template kuberik "$CHART" "$@"; }
check() { # name, condition-exit-code
  if [ "$2" -eq 0 ]; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi
}
has() { grep -q -- "$2" <<<"$1"; }
count() { grep -cE "$1" || true; }

out=$(t --kube-version 1.29.0)
check "1.29 renders no admission objects" "$([ "$(echo "$out" | count '^kind: ValidatingAdmissionPolic')" = 0 ] && echo 0 || echo 1)"

out=$(t --kube-version 1.30.0 --api-versions "$VAP")
check "1.30 renders 2 policies" "$([ "$(echo "$out" | count '^kind: ValidatingAdmissionPolicy$')" = 2 ] && echo 0 || echo 1)"
check "1.30 renders 2 bindings" "$([ "$(echo "$out" | count '^kind: ValidatingAdmissionPolicyBinding$')" = 2 ] && echo 0 || echo 1)"
for n in kuberik-rolloutapproval-by kuberik-approval-gate-guard; do
  check "policy $n present" "$(has "$out" "^  name: $n$"; echo $?)"
done
check "guard allows controller SA in kuberik-system" "$(has "$out" "system:serviceaccount:kuberik-system:rollout-controller-controller-manager"; echo $?)"

out=$(t --kube-version 1.30.0 --api-versions "$VAP" --set namespace=custom-ns)
check "guard namespace is templated" "$(has "$out" "system:serviceaccount:custom-ns:rollout-controller-controller-manager"; echo $?)"
check "no stale kuberik-system in guard" "$([ "$(echo "$out" | count 'serviceaccount:kuberik-system:')" = 0 ] && echo 0 || echo 1)"

out=$(t --kube-version 1.30.0 --api-versions "$VAP" --set admissionPolicies.enabled=false)
check "enabled=false renders none" "$([ "$(echo "$out" | count '^kind: ValidatingAdmissionPolic')" = 0 ] && echo 0 || echo 1)"

out=$(t --api-versions "$VAP" --set dashboard.enabled=true)
check "dashboard may get the by binding" "$(has "$out" "kuberik-rolloutapproval-by$"; echo $?)"
check "approver role rendered, not aggregated" "$(echo "$out" | awk '/name: kuberik-rollout-approver/{f=1} f&&/aggregate/{bad=1} /^---/{f=0} END{exit bad}' ; echo $?)"
check "approver role rendered" "$(has "$out" "name: kuberik-rollout-approver"; echo $?)"

out=$(t)
for k in ApprovalPolicy ClusterApprovalPolicy RolloutApproval; do
  check "CRD $k rendered" "$(has "$out" "^    kind: $k$"; echo $?)"
done
out=$(t --set crds.install=false)
check "crds.install=false renders no CRDs" "$([ "$(echo "$out" | count '^kind: CustomResourceDefinition')" = 0 ] && echo 0 || echo 1)"

out=$(t --set integrations.environment.enabled=true --set 'integrations.environment.extraEnv[0].name=X' --set 'integrations.environment.extraEnv[0].value=y')
check "environment-controller keeps its SITE env" "$(has "$out" "name: kuberik-cluster-info"; echo $?)"
check "extraEnv appended" "$(has "$out" "name: X$"; echo $?)"
out=$(t)
check "release-controller serves metrics" "$([ "$(echo "$out" | count '^ *- --metrics-bind-address=:8443$')" = 2 ] && echo 0 || echo 1)"

out=$(t)
check "default renders no Namespace (helm --create-namespace owns it)" "$([ "$(echo "$out" | count '^kind: Namespace$')" = 0 ] && echo 0 || echo 1)"
out=$(t --set createNamespace=true)
check "createNamespace=true renders the Namespace" "$(has "$out" '^kind: Namespace$'; echo $?)"

helm lint "$CHART" >/dev/null
check "helm lint" $?
# Sign-in: impersonation RBAC and env only when an issuer is set.
out=$(t --set dashboard.enabled=true)
check "no issuer: no impersonate role" "$([ "$(echo "$out" | count 'rollout-dashboard-impersonate')" = 0 ] && echo 0 || echo 1)"
check "no issuer: no AUTH_OIDC env" "$([ "$(echo "$out" | count 'AUTH_OIDC_')" = 0 ] && echo 0 || echo 1)"
out=$(t --set dashboard.enabled=true --set auth.oidc.issuerUrl=https://idp.example.com --set auth.oidc.groupsPrefix=oidc:)
check "issuer: impersonate role, binding, roleRef" "$([ "$(echo "$out" | count '^  name: rollout-dashboard-impersonate$')" = 3 ] && echo 0 || echo 1)"
check "issuer: impersonate only users and groups" "$(echo "$out" | awk '/name: rollout-dashboard-impersonate$/{f=1} f&&/serviceaccounts/{bad=1} /^---/{f=0} END{exit bad}'; echo $?)"
check "issuer: env wired" "$(has "$out" 'value: "https://idp.example.com"'; echo $?)"
check "issuer: client id is the audience" "$(has "$out" 'value: "kuberik-cluster"'; echo $?)"
check "issuer: groups prefix" "$(has "$out" 'value: "oidc:"'; echo $?)"

# Sign-in through ingress-nginx.
ING="--set dashboard.enabled=true --set dashboard.ingress.enabled=true --set dashboard.ingress.host=d.example.com --set auth.enabled=true --set auth.oidc.issuerUrl=https://idp.example.com --set auth.oidc.clientSecret=x --set auth.canonicalHost=d.example.com"
out=$(t $ING --set dashboard.ingress.auth=true)
check "ingress auth: 4 Ingresses" "$([ "$(echo "$out" | count '^kind: Ingress$')" = 4 ] && echo 0 || echo 1)"
check "ingress auth: no Gateway objects" "$([ "$(echo "$out" | count '^kind: (HTTPRoute|SecurityPolicy|ReferenceGrant)$')" = 0 ] && echo 0 || echo 1)"
check "ingress auth: signin only on /" "$([ "$(echo "$out" | count 'auth-signin:')" = 1 ] && echo 0 || echo 1)"
check "ingress auth: auth-url on / and /api/" "$([ "$(echo "$out" | count 'auth-url: http://oauth2-proxy.auth-system.svc.cluster.local:4180/oauth2/auth')" = 2 ] && echo 0 || echo 1)"
check "ingress auth: token passed on" "$([ "$(echo "$out" | count 'auth-response-headers: Authorization')" = 2 ] && echo 0 || echo 1)"
check "ingress auth: /oauth2 routed in auth ns" "$(echo "$out" | awk '/^kind: Ingress/{i=1} i&&/name: oauth2-proxy$/{n=1} n&&/namespace: auth-system/{ok=1} /^---/{i=0;n=0} END{exit !ok}'; echo $?)"
out=$(t --set dashboard.enabled=true --set dashboard.ingress.enabled=true --set dashboard.ingress.host=d.example.com)
check "ingress without auth: 1 Ingress, no auth annotations" "$([ "$(echo "$out" | count '^kind: Ingress$')" = 1 ] && [ "$(echo "$out" | count 'auth-url')" = 0 ] && echo 0 || echo 1)"
check "auth without gateway or ingress auth fails" "$(t $ING >/dev/null 2>&1; [ $? -ne 0 ] && echo 0 || echo 1)"

# Sign-in through Envoy Gateway.
GW="--set dashboard.enabled=true --set dashboard.gateway.enabled=true --set dashboard.gateway.parentRef.name=eg --set dashboard.gateway.hostname=d.example.com --set dashboard.gateway.auth=true --set auth.enabled=true --set auth.oidc.issuerUrl=https://idp.example.com --set auth.oidc.clientSecret=x --set auth.gateway.name=eg"
out=$(t $GW --set auth.canonicalHost=d.example.com)
check "gateway auth: extAuth gets the session cookie" "$(echo "$out" | awk '/^kind: SecurityPolicy/{f=1} f&&/headersToExtAuth:/{h=1} h&&/- Cookie$/{ok=1} /^---/{f=0;h=0} END{exit !ok}'; echo $?)"
check "gateway auth: /oauth2 route names the sign-in host" "$(echo "$out" | awk '/^kind: HTTPRoute/{r=1} r&&/name: oauth2-proxy$/{n=1} n&&/hostnames:/{h=1} h&&/- "d.example.com"$/{ok=1} /^---/{r=0;n=0;h=0} END{exit !ok}'; echo $?)"
check "gateway auth: one hostname when hosts match" "$([ "$(echo "$out" | count '^    - "d.example.com"$')" = 2 ] && echo 0 || echo 1)"
out=$(t $GW --set auth.canonicalHost=login.example.com)
check "gateway auth: /oauth2 on sign-in host and dashboard host" "$(has "$out" '^    - "login.example.com"$' && [ "$(echo "$out" | count '^    - "d.example.com"$')" = 2 ]; echo $?)"

# Private CA for the dashboard.
dash=$(t --set dashboard.enabled=true --show-only templates/dashboard.yaml)
check "no caConfigMap: no SSL_CERT_DIR, no volumes" "$([ "$(echo "$dash" | count 'SSL_CERT_DIR|volumes:')" = 0 ] && echo 0 || echo 1)"
dash=$(t --set dashboard.enabled=true --set dashboard.caConfigMap=idp-ca --show-only templates/dashboard.yaml)
check "caConfigMap: mounted and trusted with the system CAs" "$(has "$dash" 'value: /etc/ssl/kuberik:/etc/ssl/certs' && has "$dash" 'mountPath: /etc/ssl/kuberik' && has "$dash" 'name: "idp-ca"'; echo $?)"

# Kuberik kinds in the built-in view role, not edit.
out=$(t --show-only templates/aggregated-roles.yaml)
check "view aggregates kuberik reads" "$(echo "$out" | awk '/name: kuberik-aggregate-to-view$/{f=1} f&&/aggregate-to-view: "true"/{ok=1} /^---/{f=0} END{exit !ok}'; echo $?)"
check "nothing aggregated into edit or admin" "$([ "$(echo "$out" | count 'aggregate-to-(edit|admin)')" = 0 ] && echo 0 || echo 1)"
check "view grants reads only" "$([ "$(echo "$out" | count 'create|update|patch|delete')" = 0 ] && echo 0 || echo 1)"
check "aggregateToView=false renders none" "$([ "$(t --set aggregateToView=false | count 'kuberik-aggregate-to-')" = 0 ] && echo 0 || echo 1)"

# notes ARGS...: NOTES.txt as rendered with ARGS. helm template skips
# NOTES.txt, so a scratch copy of the chart renders it into a ConfigMap.
notes() {
  local d; d=$(mktemp -d)
  cp -r "$CHART" "$d/kuberik"
  { echo '{{- define "test.notes" }}'; cat "$CHART/templates/NOTES.txt"; echo '{{- end }}'; } >| "$d/kuberik/templates/_test_notes.tpl"
  rm "$d/kuberik/templates/NOTES.txt"
  printf '%s\n' 'apiVersion: v1' 'kind: ConfigMap' 'metadata: {name: test-notes}' 'data:' '  notes: {{ include "test.notes" . | toJson }}' >| "$d/kuberik/templates/test-notes.yaml"
  helm template kuberik "$d/kuberik" --show-only templates/test-notes.yaml "$@"
  rm -rf "$d"
}
# Dashboard RBAC: no controller role, no */*, Secrets only in the get-only registry role.
dash=$(t --set dashboard.enabled=true --show-only templates/dashboard.yaml)
check "dashboard SA not bound to the controller role" "$(! has "$dash" 'rollout-controller-manager-role'; echo $?)"
check "dashboard RBAC grants no '*' resources outside kuberik/Flux groups" "$([ "$(echo "$dash" | count "^      - '\\*'$")" = 1 ] && echo 0 || echo 1)"
check "dashboard RBAC names secrets only in the registry role" "$([ "$(echo "$dash" | count '^      - secrets$')" = 1 ] && echo 0 || echo 1)"
check "dashboard RBAC has no write verbs" "$([ "$(echo "$dash" | count '^      - (create|update|patch|delete|impersonate)$')" = 0 ] && echo 0 || echo 1)"
check "dashboard reads pods/log and nodes" "$(has "$dash" '^      - pods/log$' && has "$dash" '^      - nodes$'; echo $?)"
check "no anonymous: no write role, no env" "$([ "$(echo "$dash" | count 'rollout-dashboard-anonymous-write|ALLOW_ANONYMOUS_WRITES')" = 0 ] && echo 0 || echo 1)"
check "no kruise patch role by default" "$(! has "$dash" 'rollout-dashboard-rollouts-patch'; echo $?)"

dash=$(t --set dashboard.enabled=true --set dashboard.allowAnonymous=true --show-only templates/dashboard.yaml)
check "allowAnonymous: write role, binding, roleRef" "$([ "$(echo "$dash" | count '^  name: rollout-dashboard-anonymous-write$')" = 3 ] && echo 0 || echo 1)"
check "allowAnonymous: env set" "$(has "$dash" 'name: ALLOW_ANONYMOUS_WRITES'; echo $?)"
check "allowAnonymous: writes never touch secrets or impersonate" "$([ "$(echo "$dash" | count '^      - secrets$')" = 1 ] && ! has "$dash" '^      - impersonate$'; echo $?)"
check "allowAnonymous: rollouts patch, approvals create/delete" "$(echo "$dash" | awk '/name: rollout-dashboard-anonymous-write$/{f=1} f' | tr -d '\n' | grep -q -- '- rollouts    verbs:      - patch.*- rolloutapprovals    verbs:      - create      - delete'; echo $?)"
dash=$(t --set dashboard.enabled=true --set dashboard.allowAnonymous=true --set auth.oidc.issuerUrl=https://idp.example.com --show-only templates/dashboard.yaml)
check "allowAnonymous + sign-in: no write role, no env" "$([ "$(echo "$dash" | count 'rollout-dashboard-anonymous-write|ALLOW_ANONYMOUS_WRITES')" = 0 ] && echo 0 || echo 1)"

dash=$(t --set dashboard.enabled=true --set 'dashboard.extraReadRules[0].apiGroups[0]=cert-manager.io' --set 'dashboard.extraReadRules[0].resources[0]=certificates' --set 'dashboard.extraReadRules[0].verbs[0]=get' --show-only templates/dashboard.yaml)
check "registry secrets: get only, any name" "$(echo "$dash" | awk '/name: rollout-dashboard-registry-secrets$/{f=1} f' | tr -d '\n ' | grep -q -- '-secretsverbs:-get---'; echo $?)"
check "extraReadRules appended" "$(has "$dash" '^    - cert-manager.io$'; echo $?)"

# NOTES: exposed without sign-in warns.
n=$(notes --set dashboard.enabled=true --set dashboard.ingress.enabled=true --set dashboard.ingress.host=d.example.com)
check "notes: ingress without sign-in warns" "$(has "$n" 'WARNING: the dashboard is exposed through an Ingress without sign-in'; echo $?)"
check "notes: read-only said" "$(has "$n" 'the dashboard is read-only'; echo $?)"
n=$(notes --set dashboard.enabled=true --set dashboard.gateway.enabled=true --set dashboard.gateway.parentRef.name=eg --set dashboard.gateway.hostname=d.example.com --set dashboard.allowAnonymous=true)
check "notes: gateway + allowAnonymous warns about acting" "$(has "$n" 'an HTTPRoute without sign-in' && has "$n" 'and act on them'; echo $?)"
n=$(notes --set dashboard.enabled=true --set dashboard.ingress.enabled=true --set dashboard.ingress.host=d.example.com --set auth.oidc.issuerUrl=https://idp.example.com)
check "notes: sign-in, no warning" "$(! has "$n" 'WARNING: the dashboard is exposed'; echo $?)"
n=$(notes --set dashboard.enabled=true)
check "notes: port-forward only, no exposure warning" "$(! has "$n" 'WARNING: the dashboard is exposed'; echo $?)"
check "notes: port-forward when not exposed" "$(has "$n" 'kubectl port-forward'; echo $?)"
chartver=$(awk '/^version:/{print $2}' "$CHART/Chart.yaml"); appver=$(awk '/^appVersion:/{gsub(/"/,"",$2); print $2}' "$CHART/Chart.yaml")
check "notes: Kuberik version is the chart version, not appVersion" "$(has "$n" "Kuberik $chartver installed" && ! has "$n" "Kuberik $appver installed"; echo $?)"
n=$(notes --set dashboard.enabled=true --set dashboard.ingress.enabled=true --set dashboard.ingress.host=d.example.com)
check "notes: ingress prints host, no port-forward" "$(has "$n" 'Ingress at host d.example.com' && ! has "$n" 'kubectl port-forward'; echo $?)"
n=$(notes --set dashboard.enabled=true --set dashboard.gateway.enabled=true --set dashboard.gateway.parentRef.name=eg --set dashboard.gateway.hostname=g.example.com)
check "notes: gateway prints host, no port-forward" "$(has "$n" 'Gateway at host g.example.com' && ! has "$n" 'kubectl port-forward'; echo $?)"

exit $fail
