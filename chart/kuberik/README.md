# Kuberik Helm Chart

[![helm](https://img.shields.io/badge/helm-kuberik.github.io%2Fkuberik-blue.svg)](https://kuberik.github.io/kuberik)
[![oci](https://img.shields.io/badge/oci-ghcr.io%2Fkuberik%2Fcharts%2Fkuberik-blueviolet.svg)](https://github.com/kuberik/kuberik/pkgs/container/charts%2Fkuberik)

A Helm chart that installs the Kuberik rollout-controller and optionally the integration controllers. Alternative to the [kustomize bundle](../../config/install/kustomization.yaml).

The chart installs:

- 16 CRDs, rendered as chart resources (`templates/crds.yaml` reads `files/crds/`) so `helm upgrade` installs new ones and updates existing ones: Kuberik core (incl. `RolloutDependency` and the manual-approval kinds `ApprovalPolicy`, `ClusterApprovalPolicy`, `RolloutApproval`) + release-controller (`OCIReleaseSource`, `HTTPReleaseSource`, `ReleaseSlice`, plus the deprecated `ReleaseSource`) + openkruise + environment. They carry `helm.sh/resource-policy: keep`.
- rollout-controller, and release-controller (`releaseController.enabled`, on by default; Rollouts need it for releases), with the release-controller reader bound to the rollout-controller, rollout-dashboard and environment-controller service accounts.
- On Kubernetes 1.30+, two ValidatingAdmissionPolicies with bindings (see [Manual approvals](#manual-approvals)).
- Optional integration controllers: datadog-controller, prometheus-controller, openkruise-controller, environment-controller (`integrations.<name>.enabled`).
- Optional rollout-dashboard and cluster auth gate.

## How the controller templates are made

Each controller's manifests live in its own repo's `config/` (kubebuilder + kustomize). Its release publishes `install.yaml`, which is `kustomize build config/default` at that tag. `hack/sync-controllers.sh` turns those files into `templates/generated/<controller>.yaml` and `files/crds/`, replacing only the namespace, image, replicas, resources, args, env and pod scheduling fields with values. So `helm install` and `kubectl apply -f install.yaml` give the same controllers.

- Never edit `templates/generated/` or `files/crds/`. Change the controller's `config/`, release it, then pin it with `hack/set-chart-versions.sh`, which reruns the sync.
- CI runs `hack/sync-controllers.sh --check` and fails when the generated files do not match the pinned releases.
- Every controller takes the same values: `enabled`, `image`, `replicas`, `resources` (`{}` keeps the controller's own), `extraArgs`, `extraEnv`, `priorityClassName`, `topologySpreadConstraints`. `imagePullSecrets`, `podSecurityContext`, `nodeSelector`, `tolerations` and `affinity` apply to all of them.

## Install

### gh-pages helm repo

```bash
helm repo add kuberik https://kuberik.github.io/kuberik
helm repo update
helm install kuberik kuberik/kuberik \
  --namespace kuberik-system --create-namespace
```

### OCI registry (Helm 3.8+)

```bash
helm install kuberik oci://ghcr.io/kuberik/charts/kuberik \
  --namespace kuberik-system --create-namespace
```

### From this directory directly

```bash
helm install kuberik ./chart/kuberik \
  --namespace kuberik-system --create-namespace
```

## Values

| Key | Default | Description |
| --- | --- | --- |
| `namespace` | `kuberik-system` | Namespace the controllers run in |
| `crds.install` | `true` | Render the CRDs. Set false if you manage them outside the chart |
| `crds.keep` | `true` | Annotate the CRDs `helm.sh/resource-policy: keep` so `helm uninstall` leaves them (and every CR) in place |
| `admissionPolicies.enabled` | `true` | Render the approval ValidatingAdmissionPolicies (only on clusters serving `ValidatingAdmissionPolicy`, Kubernetes 1.30+) |
| `rolloutController.enabled` | `true` | Install the core controller |
| `rolloutController.image.repository` | `ghcr.io/kuberik/rollout-controller` | Controller image |
| `rolloutController.image.tag` | _appVersion_ | Image tag override |
| `rolloutController.replicas` | `1` | Number of controller replicas |
| `releaseController.enabled` | `true` | Install release-controller (reconciles `OCIReleaseSource` and `HTTPReleaseSource` objects that Rollouts reference via `spec.releaseSourceRef`) |
| `releaseController.image.repository` | `ghcr.io/kuberik/release-controller` | Controller image |
| `releaseController.image.tag` | _pinned by template_ | Image tag override |
| `<controller>.extraArgs` / `.extraEnv` | `[]` | Appended to the manager's args / env, e.g. `rolloutController.extraArgs: [--zap-log-level=debug]` |
| `<controller>.resources` | `{}` | Requests/limits; empty keeps the controller's own |
| `integrations.datadog.enabled` | `false` | Install datadog-controller; it reads `DD_API_KEY`/`DD_APP_KEY`/`DD_SITE` from the optional Secret `datadog-credentials` (keys `api-key`, `app-key`, `site`) |
| `integrations.prometheus.enabled` | `false` | Install prometheus-controller (`prometheus-alert` HealthChecks) |
| `integrations.openkruise.enabled` | `false` | Install openkruise-controller |
| `integrations.environment.enabled` | `false` | Install environment-controller |
| `dashboard.enabled` | `false` | Install rollout-dashboard |
| `dashboard.allowAnonymous` | `false` | Without sign-in the dashboard is read-only; `true` lets anyone who reaches it act as its service account (adds the narrow ClusterRole `rollout-dashboard-anonymous-write`). Ignored with sign-in |
| `dashboard.extraReadRules` | `[]` | Extra rules for `rollout-dashboard-view`, for inventory kinds outside the built-in list |
| `dashboard.caConfigMap` | `""` | ConfigMap in the chart namespace with a `ca.crt` key the dashboard trusts on top of the system CAs, for an OIDC issuer or spoke dashboard with a private CA |
| `dashboard.ingress.enabled` | `false` | Expose the dashboard via a `networking.k8s.io` Ingress |
| `dashboard.ingress.host` | `""` | Required when ingress is enabled |
| `dashboard.gateway.enabled` | `false` | Expose the dashboard via a Gateway API HTTPRoute (alternative to `ingress`) |
| `dashboard.gateway.parentRef.name` | `""` | Gateway the HTTPRoute attaches to |
| `dashboard.gateway.hostname` | `""` | Hostname the dashboard serves at |
| `dashboard.gateway.auth` | `false` | Gate the HTTPRoute with the shared `auth` block via a SecurityPolicy |
| `auth.enabled` | `false` | Install the cluster-level oauth2-proxy auth gate in its own namespace |
| `auth.oidc.issuerUrl` | `""` | OIDC discovery URL of your IdP. When set, the dashboard requires sign-in and calls Kubernetes as the user via impersonation |
| `auth.oidc.clientId` | `kuberik-cluster` | OAuth2 client id; the dashboard accepts only ID tokens with this audience |
| `auth.oidc.usernameClaim` | `email` | Claim impersonated as the Kubernetes username |
| `auth.oidc.groupsClaim` | `groups` | Claim impersonated as the Kubernetes groups |
| `auth.oidc.usernamePrefix` / `groupsPrefix` | `""` | Prepended to the username / each group (`system:` names are always refused) |
| `auth.canonicalHost` | `""` | Host that owns the OAuth2 callback (`/oauth2/callback`) |
| `auth.cookieDomain` | _canonicalHost_ | Cookie scope; set a parent domain to share session across subdomains |
| `auth.gateway.name` | `""` | Gateway the `/oauth2/*` HTTPRoute attaches to |
| `auth.apiRoutes` | `["^/api/"]` | Paths answered `401` instead of redirected to the IdP, so the dashboard's polling/SSE requests don't start background OIDC flows |
| `metrics.serviceMonitor.enabled` | `false` | Prometheus Operator ServiceMonitor for each installed controller; only rendered when the cluster serves `monitoring.coreos.com/v1` |
| `dashboard.githubApp.existingSecret` | `github-app-credentials` | Secret with `clientId`/`clientSecret` keys, wired to `GITHUB_APP_CLIENT_ID`/`GITHUB_APP_CLIENT_SECRET` on the dashboard; `""` disables |
| `networkPolicy.enabled` | `false` | Restrict ingress/egress for the controller pods |
| `rolloutController.podDisruptionBudget.enabled` | `false` | Emit a PDB (requires replicas > 1) |
| `createNamespace` | `false` | Have the chart create and own the Namespace (with the Pod Security labels). Leave false with `helm install --create-namespace`; `values-production.yaml` sets it true |

See [values.yaml](values.yaml) for the full schema.

## Read access through view

The chart adds read access to Kuberik's kinds to the built-in `view` ClusterRole (`aggregateToView`, on by default), and so to `edit` and `admin`. A RoleBinding to `view` lets a user see that namespace's Rollouts, gates, health checks and Environments in the dashboard and with kubectl. Acting on them (pin, deploy, bypass gates, approve) is not added to `edit`; grant it with a role of your own.

```bash
kubectl -n shop create rolebinding shop-viewers --clusterrole=view --group=shop-readers
```

## Manual approvals

The chart ships the `ApprovalPolicy`, `ClusterApprovalPolicy` and `RolloutApproval` CRDs and the controller RBAC for them. It also creates the ClusterRole `kuberik-rollout-approver` (`get/list/watch/create/delete` on `rolloutapprovals`). The role is not aggregated into `edit` or `admin`; bind it per namespace, for example:

```bash
kubectl -n shop create rolebinding shop-approvers \
  --clusterrole=kuberik-rollout-approver --group=shop-oncall
```

On Kubernetes 1.30+ (where `ValidatingAdmissionPolicy` is GA) the chart also renders two policies, each with a `Deny` binding:

- `kuberik-rolloutapproval-by` - `approval.kuberik.com/by` on a RolloutApproval must equal the requesting user and is immutable.
- `kuberik-approval-gate-guard` - only the rollout-controller service account (`system:serviceaccount:<namespace>:rollout-controller-controller-manager`, namespace from `namespace`), the garbage collector and the namespace controller may create, change or delete a RolloutGate owned by an approval policy.

On older clusters, or with `admissionPolicies.enabled=false`, approvals still work but `by` is unverified, policy-owned gates can be edited by anyone who may update RolloutGates, and the dashboard does not show `by` (it checks for the `kuberik-rolloutapproval-by` binding at startup).

## Common scenarios

### Production (HA, hardened, metrics, ingress)

A complete opinionated overrides file ships with the chart at [values-production.yaml](values-production.yaml). Use as-is or as a starting point:

```bash
# No --create-namespace: the chart creates kuberik-system itself so the
# restricted Pod Security labels in values-production.yaml are applied. The
# release record lives in --namespace, which must already exist (`default`).
helm install kuberik oci://ghcr.io/kuberik/charts/kuberik \
  --namespace default \
  -f values-production.yaml
```

The file enables: 3-replica rollout-controller with PDB and topology spread, `system-cluster-critical` priority, restricted PSA on the namespace, ServiceMonitor + NetworkPolicy, dashboard with TLS Ingress, Datadog and environment-controller integrations.

## Upgrade

```bash
helm repo update kuberik
helm upgrade kuberik kuberik/kuberik -n kuberik-system
```

Since chart 0.7.0 the CRDs are ordinary chart resources, so `helm upgrade` installs new CRDs and updates existing ones. Charts up to 0.6.1 shipped them in `crds/`, which Helm creates on install and never touches again. Upgrading from a chart ≤ 0.6.1 therefore needs a one-time hand-over of the existing CRDs to the release, otherwise Helm refuses with `invalid ownership metadata`:

```bash
kubectl get crd -o name | grep -E 'kuberik\.com$' | xargs -I{} kubectl label --overwrite {} app.kubernetes.io/managed-by=Helm
kubectl get crd -o name | grep -E 'kuberik\.com$' | xargs -I{} kubectl annotate --overwrite {} meta.helm.sh/release-name=kuberik meta.helm.sh/release-namespace=kuberik-system
```

Use your own release name and namespace. Helm 3.17+ can do the same with `helm upgrade --take-ownership`. See [docs/upgrade.md](../../docs/upgrade.md) for the chart → controller version matrix.

## Uninstall

```bash
helm uninstall kuberik -n kuberik-system
```

CRDs are not removed by `helm uninstall` (they carry `helm.sh/resource-policy: keep`). To delete them:

```bash
kubectl delete crd \
  rollouts.kuberik.com \
  rolloutgates.kuberik.com \
  healthchecks.kuberik.com \
  rolloutschedules.kuberik.com \
  clusterrolloutschedules.kuberik.com \
  rolloutdependencies.kuberik.com \
  releasesources.kuberik.com \
  ocireleasesources.kuberik.com \
  httpreleasesources.kuberik.com \
  releaseslices.kuberik.com \
  rollouttests.rollout.kuberik.com \
  environments.environments.kuberik.com
```

This also deletes every `Rollout`, `RolloutGate`, `HealthCheck`, `RolloutTest`, `Environment`, `OCIReleaseSource`, `HTTPReleaseSource`, `ReleaseSource`, and `ReleaseSlice` in the cluster.

### OIDC-gated dashboard (Gateway API)

Put the dashboard behind your OIDC provider via a shared oauth2-proxy in `auth-system`. The dashboard verifies the user's ID token itself and calls Kubernetes as that user through impersonation, so every dashboard action runs under the user's RBAC. kube-apiserver needs no OIDC flags.

```yaml {filename="auth-values.yaml"}
dashboard:
  enabled: true
  gateway:
    enabled: true
    parentRef:
      name: eg
      namespace: envoy-gateway-system
    hostname: dashboard.kuberik.example.com
    auth: true

auth:
  enabled: true
  oidc:
    issuerUrl: https://idp.example.com
    clientId: kuberik-cluster
    clientSecret: <your-oidc-client-secret>  # or set existingSecret
  canonicalHost: dashboard.kuberik.example.com
  cookieDomain: .example.com
  gateway:
    name: eg
    namespace: envoy-gateway-system
```

Bind RBAC to the token's `email` (kind `User`) and `groups` (kind `Group`). The chart grants the dashboard service account `impersonate` on users and groups (ClusterRole `rollout-dashboard-impersonate`): that account can act as any user, so treat it like an admin credential.

### Keep the GitHub cache across restarts (Valkey)

The dashboard and the environment controller cache GitHub answers in memory and revalidate each one (a `304` costs no rate limit), but a restart or upgrade empties that cache. With Valkey it survives, and both components share it.

The bundled Valkey is the official chart ([valkey-io/valkey-helm](https://github.com/valkey-io/valkey-helm)), vendored as a dependency and configured under `valkey:`. Our defaults: one pod, no persistence, no PVC, LRU eviction at 256 MB, ACL auth with a generated password (Secret `kuberik-github-cache-auth`, kept across upgrades).

```yaml
githubCache:
  valkey:
    enabled: true
```

High availability: 3 Valkey pods, 3 Sentinels for failover, and HAProxy in front, which always routes to the current primary; the components connect through it automatically. The official chart requires persistent volumes for replication, so this needs a storage class:

```yaml
githubCache:
  valkey:
    enabled: true
valkey:
  replica: {enabled: true, replicas: 3}
  sentinel: {enabled: true}
  haproxy: {enabled: true}
  persistence: {enabled: true, size: 1Gi}
```

Your own Valkey or Redis instead: `githubCache.valkey.address: host:port` (plus `existingSecret` with key `password`, `username`, `tls`).

Valkey is only an optimisation: if it is unreachable both components keep working on memory. Tokens are never written to it (entries are keyed by a hash of the token). Needs environment-controller and rollout-dashboard releases that know `--github-cache` / `GITHUB_CACHE`.

### Dashboard access without sign-in

Without `auth.oidc.issuerUrl` every request runs as the dashboard's service account, so the dashboard is read-only: it shows every rollout to anyone who reaches it and refuses every action with `403`. Set `dashboard.allowAnonymous: true` to allow actions anyway, on a private network only. The install notes warn when an Ingress or HTTPRoute exposes the dashboard without sign-in.

The service account holds no write rights of its own, and of Secrets it may only `get` one by name (never list or watch), to read the registry pull Secret a release source names. `rollout-dashboard-view` names what it reads: the kuberik and Flux API groups, pods, logs, events, nodes and the workload kinds Flux inventories usually list. With sign-in, other kinds in an inventory are read as the signed-in user; without it, add them with `dashboard.extraReadRules`.

To gate another service later, add its namespace to `auth.allowedConsumerNamespaces` and apply a `SecurityPolicy` in that namespace pointing at `oauth2-proxy.auth-system:4180`.

## Enabling everything

```bash
helm install kuberik ./chart/kuberik \
  --namespace kuberik-system --create-namespace \
  --set integrations.datadog.enabled=true \
  --set integrations.openkruise.enabled=true \
  --set integrations.environment.enabled=true
```

## Troubleshooting

### `namespaces "kuberik-system" already exists` during install

You set `createNamespace=true` and also passed `helm install --create-namespace`. Pick one:

```bash
# A) Let helm own the namespace (the default)
helm install kuberik ./chart/kuberik \
  --namespace kuberik-system --create-namespace

# B) Let the chart own the namespace; the release record lives in default
helm install kuberik ./chart/kuberik \
  --namespace default --set createNamespace=true
```

### `createNamespace is false, but the chart owns namespace ...` during upgrade

The release was installed with the chart owning the namespace, which was the default before chart 0.10.0. Upgrading with `createNamespace=false` would make Helm delete the namespace and everything in it, so the chart refuses. Keep the chart's ownership: add `createNamespace: true` to your values.

### `helm test` pod can't list deployments

The default ServiceAccount in the namespace usually cannot list deployments. The chart's test pod uses `rollout-controller-controller-manager` by default, which has the necessary permissions. If you override `tests.serviceAccountName`, make sure it can `get`/`list`/`watch` Deployments.

### Component versions (maintainers)

Each controller image defaults to a version pinned in `templates/_versions.tpl`, and `Chart.yaml` `appVersion` is the rollout-controller version. Between releases these are the literal `RELEASE-PLACEHOLDER`, which is not a pullable tag; the release process fills them with `hack/set-chart-versions.sh` and the chart-release workflow refuses to publish while any remain. To test an unreleased chart, pass explicit `image.tag` values.

### RBAC for Flux HelmReleases

The rollout-controller may `get`, `list`, `watch` and `patch` `helmreleases.helm.toolkit.fluxcd.io` (it writes Rollout values into annotated HelmReleases). The dashboard reads them through its cluster-wide view role. Without helm-controller installed the controller runs with HelmRelease support off.

### Image pull failures for `rollout-controller`

The chart defaults `rolloutController.image.tag` to `v` + `Chart.AppVersion`. If you are testing a fork with a non-`v`-prefixed tag, set the tag explicitly:

```bash
--set rolloutController.image.tag=0.10.0
```

### ServiceMonitor not picked up by Prometheus

The ServiceMonitor lives in `.Values.namespace` by default. If your Prometheus Operator scrapes a different namespace, set:

```bash
--set metrics.serviceMonitor.namespace=monitoring
```
