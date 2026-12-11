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

exit $fail
