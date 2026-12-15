# Upgrading

How to upgrade Kuberik components safely. Each Kuberik controller is versioned independently; this page covers the recommended upgrade order and known compatibility constraints.

## Upgrade order

1. **CRDs** (always first). Apply the latest CRD manifests before bumping controller images; a controller does not start while a CRD it watches is missing. The Helm chart (0.7.0+) does this as part of `helm upgrade`. CRD changes are additive across minor versions of `0.x` - new optional fields, new printer columns, no required field renames - so applying a newer CRD against an older controller is safe.
2. **rollout-controller** (the core). Bump this before integration controllers; they declare API compatibility against the version pinned in the rollout-controller release.
3. **Integration controllers** (datadog, prometheus, openkruise, environment). Bump these any time after the core. Multiple at once is fine.
4. **rollout-dashboard**. Always last - it consumes the controller APIs and benefits from updated CRDs and controllers.

When upgrading with `kuberik install`, the CLI applies the bundled install manifest which already pins compatible versions of each component.

## Helm chart upgrades

For Helm-managed installs:

```bash
helm repo update kuberik
helm upgrade kuberik kuberik/kuberik -n kuberik-system
```

Since chart 0.7.0 the CRDs are rendered as chart resources, so `helm upgrade` installs new CRDs and updates existing ones. They carry `helm.sh/resource-policy: keep`, so `helm uninstall` and a chart that stops shipping a CRD leave it in place. Charts up to 0.6.1 shipped CRDs in `crds/`, which Helm creates on install and never touches on upgrade. Two consequences:

**Upgrading from ≤ 0.6.1 to ≥ 0.7.0.** Hand the existing CRDs over to the release once, otherwise Helm refuses with `invalid ownership metadata`:

```bash
kubectl get crd -o name | grep -E 'kuberik\.com$' | xargs -I{} kubectl label --overwrite {} app.kubernetes.io/managed-by=Helm
kubectl get crd -o name | grep -E 'kuberik\.com$' | xargs -I{} kubectl annotate --overwrite {} meta.helm.sh/release-name=kuberik meta.helm.sh/release-namespace=kuberik-system
```

Use your own release name and namespace. Helm 3.17+ can do the same with `helm upgrade --take-ownership`.

**Staying on ≤ 0.6.1.** New CRDs must be applied by hand. Chart 0.6.x runs rollout-controller v0.9, which needs `RolloutDependency`; without it the controller does not start.

```bash
helm pull kuberik/kuberik --version <version> --untar
kubectl apply --server-side -f kuberik/crds/
```

`--server-side` is required: the `RolloutTest` CRD is larger than the 256 KiB annotation limit of client-side `kubectl apply`.

## Moving Rollouts to release sources (chart 0.10.0)

Chart 0.10.0 installs the release-controller by default. A Rollout gets its releases from a release source named in `spec.releaseSourceRef: {kind, name}`; `spec.releasesImagePolicy` is ignored, and a Rollout without `releaseSourceRef` reports the condition `ReleaseSourceRequired` and receives no releases. This applies once the chart runs a rollout-controller release that has `releaseSourceRef`.

There is one kind per source type: `OCIReleaseSource` (tags of an OCI image) and `HTTPReleaseSource` (a JSON feed, see [HTTPReleaseSource](http-release-source.md)). `kind` defaults to `OCIReleaseSource`. Migrate before or together with that upgrade:

1. Create one `OCIReleaseSource` per app, in the Rollout's namespace. To keep reading an existing Flux `ImagePolicy`, reference it:

   ```yaml
   apiVersion: kuberik.com/v1alpha1
   kind: OCIReleaseSource
   metadata:
     name: my-app
   spec:
     imagePolicyRef:
       name: my-app
   ```

   Or describe the image directly with `image` and `policy` (see `examples/basic-rollout/ocireleasesource.yaml`). `imagePolicyRef` cannot be combined with `policy` or `filterTags`.
2. Wait until the `OCIReleaseSource` is Ready.
3. Point each Rollout at it with `spec.releaseSourceRef: {kind: OCIReleaseSource, name: my-app}`.
4. Keep the Flux `ImagePolicy` and `ImageRepository` objects until releases flow through the source; only then remove them, unless a source still references them through `imagePolicyRef`.

The rollout-controller no longer reads Flux `ImagePolicy` and `ImageRepository` objects, and its chart role no longer grants access to them.

## Renaming ReleaseSource to OCIReleaseSource

Early 0.10 release candidates had one kind, `ReleaseSource`, with the OCI fields under `spec.oci`. It is deprecated: the release after 0.10 stops reconciling it and its CRD leaves the chart. Until then it is still served and reconciled, carries a `Deprecated` condition, and a Rollout whose `kind` is `OCIReleaseSource` (the default) falls back to a `ReleaseSource` of the same name while no ready `OCIReleaseSource` exists. The Rollout's `status.releaseSource.kind` shows which one it reads, and its `ReleaseSourceReady` condition says "using deprecated ReleaseSource". `kuberik check` warns about every `ReleaseSource` still on a cluster.

**Order.** Upgrade the chart first (new CRDs, then controllers), rename in Git afterwards. A rollout-controller from before the rename cannot read an `OCIReleaseSource`, so renaming first leaves Rollouts without releases. With Flux, make the app Kustomization `dependsOn` the one that installs Kuberik, so the rename never lands before the chart.

Rename by moving the fields out of `spec.oci` and changing the kind. Before:

```yaml
kind: ReleaseSource
metadata: {name: my-app, namespace: shop}
spec:
  oci:
    image: ghcr.io/acme/my-app
    policy: {semver: {range: ">=1.0.0"}}
```

After:

```yaml
kind: OCIReleaseSource
metadata: {name: my-app, namespace: shop}
spec:
  image: ghcr.io/acme/my-app
  policy: {semver: {range: ">=1.0.0"}}
```

Rollouts need no edit when they name the source without a `kind`; adding `kind: OCIReleaseSource` is fine too.

**Two-step rename (recommended).** The renamed source is a new source: it lists the registry again and builds a new catalogue (slices `<name>-o00000`; the old ones are `<name>-00000`). The two-step order keeps each release's `firstSeen` (what cooldown ages count from) from the old catalogue.

1. Commit 1: add the `OCIReleaseSource` with the same name next to the `ReleaseSource`.
2. Wait for `kubectl get ocireleasesource -A` to show it Ready and `status.backfillComplete: true` (about 30 seconds in a rehearsal with 30 tags). The Rollout switches to it by itself.
3. Commit 2: remove the `ReleaseSource`. Its slices are garbage collected a few seconds later. The Rollout stays Ready the whole time.

**One-commit rename.** Replacing the object in a single commit also works. Flux creates the new source and prunes the old one in the same apply, and until the new source reports `backfillComplete` the Rollout holds with `ReleaseSourceReady=False`, reason `ReleaseSourceNotReady`. In a rehearsal this was a pause of about 20 to 30 seconds in picking new releases; nothing already deployed changed. In the rehearsal the `firstSeen` times carried over as well, but that is only guaranteed with the two-step rename. If Flux's prune and garbage collection beat the new reconciler, cooldown ages start again.

**Metrics.** The `kind` label of `release_controller_releases`, `release_controller_slices`, `release_controller_resolve_errors_total` and `release_controller_sync_duration_seconds` used to be `oci`; it now holds the Kubernetes kind (`OCIReleaseSource`, `HTTPReleaseSource`, `ReleaseSource`). Update dashboards and alerts that select `kind="oci"`.

**Names.** `OCIReleaseSource` and `HTTPReleaseSource` names are limited to 63 characters (the name is a label value on their slices).

**RBAC for HTTP sources.** `OCIReleaseSource` is aggregated into the built-in `edit` role together with `ReleaseSource`. `HTTPReleaseSource` is deliberately not: it makes the release-controller fetch a URL the author chooses. Viewing is in `view`; to let someone write HTTP sources, bind the non-aggregated ClusterRole `release-controller-http-source-editor` where it is wanted:

```bash
kubectl -n platform create rolebinding eks-feeds \
  --clusterrole=release-controller-http-source-editor --user=alice
```

## Chart -> controller version matrix

| Chart version | rollout-controller | release | datadog | openkruise | environment | dashboard |
| --- | --- | --- | --- | --- | --- | --- |
| 0.2.x | v0.7.0 | - | v0.1.0 | v0.3.3 | v0.1.5 | v0.7.7 |
| 0.3.x | v0.7.0 | - | v0.1.0 | v0.3.3 | v0.1.5 | v0.7.7 |
| 0.4.x | v0.7.0 | - | v0.1.0 | v0.3.3 | v0.1.5 | v0.7.7 |
| 0.5.0 | v0.8.0 | - | v0.1.0 | v0.4.0 | v0.1.5 | v0.8.0 |
| 0.5.1 | v0.8.0 | - | v0.1.0 | v0.4.0 | v0.1.5 | v0.8.2 |
| 0.6.0 | v0.9.0 | - | v0.1.0 | v0.4.0 | v0.1.5 | v0.9.1 |
| 0.6.1 | v0.9.0 | - | v0.1.0 | v0.4.0 | v0.1.5 | v0.9.1 |
| 0.7.0 | v0.9.2 | - | v0.1.0 | v0.4.0 | v0.1.5 | v0.9.1 |
| 0.10.0 | RELEASE-PLACEHOLDER | RELEASE-PLACEHOLDER | RELEASE-PLACEHOLDER | RELEASE-PLACEHOLDER | RELEASE-PLACEHOLDER | RELEASE-PLACEHOLDER |

0.6.0 shipped rollout-controller v0.9.0 without the `RolloutDependency` CRD and RBAC; use 0.6.1 or newer. 0.7.0 turns the CRDs into chart resources; coming from 0.6.1 or older needs the one-time hand-over above. 0.10.0 is the next release after 0.7.0 (0.8.x and 0.9.x were never published); the versions in its row are filled in when it is released.

## Upgrading to chart 0.10.0

**BREAKING: Flux Kustomization variables written by Kuberik.** For a Rollout that delivers through a Flux Kustomization, rollout-controller now writes the deployed version into `spec.postBuild.substitute` under its own per-Rollout field manager and no longer forces ownership of the field. If the Kustomization you apply from Git also sets that variable (for example `IMAGE_TAG: "1.0.0"` under `postBuild.substitute`), the next deploy is refused and the Rollout reports `KustomizationFieldConflict`. Remove the variable from the Kustomization in Git and give the manifests a default instead, `${IMAGE_TAG:=1.0.0}`. Kuberik fills the variable in on the first deploy and Flux keeps your default until then.

**BREAKING: OCIRepository tags written by Kuberik.** For a Rollout whose source is a Flux OCIRepository, rollout-controller writes only `spec.ref.tag`, under the same per-Rollout field manager, and no longer forces ownership of it. If the OCIRepository you apply from Git also sets `spec.ref.tag`, the next deploy is refused and the Rollout reports `OCIRepositoryFieldConflict`. Remove `spec.ref.tag` from the OCIRepository in Git.

**BREAKING: Environment order comes from the tier name.** The environment-controller orders Environments by `spec.environment`, which must be one of `dev`, `development`, `test`, `qa`, `staging`, `stage`, `preprod`, `prod` or `production`. `spec.environment` is an enum in the CRD, so a new Environment, or one re-applied from Git (Flux or `kubectl apply`), with any other name is rejected at admission. Rename such Environments in Git before you upgrade. An Environment stored before the upgrade under another name is not rejected until it is applied again; it stays in the cluster and its gate closes (`WaveReady=False`, reason `UnknownTier`). Two names of one tier used as a chain (for example `staging` then `preprod`) block with `InvalidTopology`. Use `spec.site` and `spec.wave` to split a tier. `spec.relationship` is accepted and ignored (`Deprecated=True`, reason `RelationshipIgnored`); remove it when convenient. Upgrade every cluster that reports to the same GitHub repository, and leave `spec.site` unset on existing Environments until each has reconciled once after the upgrade, so their deployment history carries over as site `default`.

**BREAKING: `createNamespace` defaults to false.** `helm install --create-namespace` now works without `--set createNamespace=false`. If the chart owns your namespace (you installed without setting `createNamespace=false`), set `createNamespace: true` in your values before you upgrade. Otherwise the chart stops the upgrade with `createNamespace is false, but the chart owns namespace ...`, because Helm would delete the namespace and everything in it. Releases installed with `createNamespace=false` need no change, and so do installs from the current `values-production.yaml`, which sets it true.

**oauth2-proxy v7.15.6.** With `auth.enabled`, the chart runs oauth2-proxy v7.15.6 (was v7.7.1), which supports `--cookie-csrf-per-request-limit`. Since v7.11.0, `--skip-auth-route` patterns match the request path only, not the query string; the chart's default `auth.staticRoutes` match paths and are unaffected.

**New RBAC.** The rollout-controller may `get`, `list`, `watch` and `patch` `helmreleases.helm.toolkit.fluxcd.io`, so Rollouts can deliver through a Flux HelmRelease. The chart grants it. If you install the controller from its install manifest instead of the chart, apply the manifest of the matching release. The chart also adds the `kuberik-rollout-approver` ClusterRole, the release catalogue read role for the release-controller, and the approval ValidatingAdmissionPolicies (Kubernetes 1.30+, `admissionPolicies.enabled`).

**New CRDs.** `ApprovalPolicy`, `ClusterApprovalPolicy` and `RolloutApproval` (manual approvals), and `OCIReleaseSource`, `HTTPReleaseSource`, `ReleaseSlice` and the deprecated `ReleaseSource` (release-controller). Helm installs them during `helm upgrade`; they carry `helm.sh/resource-policy: keep`. New fields on `Rollout` and `HealthCheck` (automatic rollback, HelmRelease delivery, health observations) arrive with the same upgrade.

**openkruise-controller.** The chart now defaults to an openkruise-controller release (see the matrix row) that clears stale conditions when a `RolloutTest` moves to `WaitingForStep`. Upgrade it together with the rest of the chart.

Always check the release notes of the chart version you are upgrading to for any deviations from this baseline.

## Breaking-change discipline

Pre-1.0, breaking changes are possible between minor versions but they will:

- Be called out in the relevant component's release notes with `BREAKING:` prefix.
- Land with a migration script or a `kuberik` CLI subcommand to perform the migration.
- Be supported in parallel for at least one minor version (the old API will still reconcile while you migrate).

If your environment cannot tolerate breaking changes, pin to patch versions explicitly in your install manifest / Helm values.

## Rolling back

To roll back to a prior chart release:

```bash
helm history kuberik -n kuberik-system
helm rollback kuberik <revision> -n kuberik-system
```

Helm rollback restores the previous chart artifact, including controller images. Since chart 0.7.0 that includes the CRD schemas: fields the newer release added disappear from the schema and are pruned from objects on their next write, which is safe under the additive-only rule above; a CRD the newer release added stays because of `helm.sh/resource-policy: keep`. Charts up to 0.6.1 never touch CRDs on rollback.

To roll back via the install manifest, re-apply an older release:

```bash
kubectl apply -f https://github.com/kuberik/rollout-controller/releases/download/<old-version>/install.yaml
```

Existing `Rollout`, `RolloutGate`, and `HealthCheck` resources are preserved across rollbacks because they live in CRDs the controller does not own.
