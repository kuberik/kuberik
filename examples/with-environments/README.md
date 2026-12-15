# Multi-Environment Promotion

Use `Environment` resources to order promotion across environments. Production deploys only releases that staging deployed and baked successfully.

## Prerequisites

- environment-controller is installed (`integrations.environment.enabled=true` in the Helm chart, or `kuberik install --all`).
- You have a Rollout named `my-app` in both the `staging` and `production` namespaces, each reading its releases from an OCIReleaseSource.
- A `github-token` Secret in each Environment's namespace with a GitHub token that can write Deployments to `myorg/my-app`.

## Apply

```bash
kubectl apply -f environments.yaml
```

`spec.environment` is the tier. Tiers have a fixed order, earliest first: `dev`, `test`, `staging`, `prod` (aliases such as `production` or `qa` count as the same tier). Each Environment waits for the nearest earlier tier that has registered a site in GitHub for the same `spec.name`, so give every Environment of one app the same `name`.

The environment-controller:

1. Reports each Rollout's deployments and bake results to the GitHub Deployments API of `myorg/my-app`.
2. Creates a `RolloutGate` named `ghd-<random>` on the `production` Rollout whose `allowedVersions` lists only the releases the `staging` tier baked.
3. Leaves the `staging` Rollout unrestricted: no earlier tier is registered for `my-app`.

## Inspect

```bash
kuberik get gates -A
kubectl describe environment my-app-production -n production
```

The `WaveReady` condition says whether the Environment may deploy and, if not, which site it waits for.

## Add a tier

Add an Environment with another tier, for example `environment: dev` in a `dev` namespace. Staging then waits for dev without any other change.

## Split production across clusters

Run one Environment per cluster with the same `environment` and a different `site`, and use `wave` to order them. Wave N starts a release only after every site of wave N-1 baked it:

```yaml
# production in eu-west-1, first wave
spec:
  name: my-app
  environment: production
  site: eu-west-1
  wave: 1
---
# production in us-east-1, after eu-west-1
spec:
  name: my-app
  environment: production
  site: us-east-1
  wave: 2
```

`spec.relationship` from earlier releases is ignored; the Environment reports `Deprecated=True` while it is set. Remove it.
