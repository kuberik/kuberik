# HTTPReleaseSource

An `HTTPReleaseSource` turns one JSON document into a release catalogue, for things that are not container images: Kubernetes minors on EKS, a vendor's release feed. A Rollout reads it like any other source with `spec.releaseSourceRef: {kind: HTTPReleaseSource, name: ...}`. Same-named `OCIReleaseSource` and `HTTPReleaseSource` objects can coexist; a Rollout names exactly one.

## Example: EKS minors, one at a time

```yaml
apiVersion: kuberik.com/v1alpha1
kind: HTTPReleaseSource
metadata:
  name: eks
  namespace: platform
spec:
  url: https://endoflife.date/api/v1/products/amazon-eks
  interval: 6h
  releases: |
    body.result.releases
      .filter(r, r.name.matches('^1\\.[0-9]+$'))
      .map(r, {
        "tag": r.name,
        "version": r.name + ".0",
        "created": r.releaseDate,
        "url": r.?latest.link.orValue(""),
        "requires": {"upgrade-from": ">=1." + string(int(r.name.split(".")[1]) - 1) + ".0-0"},
        "metadata": {"endOfSupport": r.?eolFrom.orValue("")}
      })
  policy:
    semver:
      range: ">=1.30.0"
---
apiVersion: kuberik.com/v1alpha1
kind: Rollout
metadata:
  name: eks-prod
  namespace: platform
spec:
  releaseSourceRef:
    kind: HTTPReleaseSource
    name: eks
  bakeTime: 2h
---
apiVersion: kuberik.com/v1alpha1
kind: RolloutDependency
metadata:
  name: eks-prod-one-minor
  namespace: platform
spec:
  rolloutRef: {name: eks-prod}
  providerRef: {name: eks-prod}
  contract: upgrade-from
```

Each release says which version it can be reached from (`requires`, contract `upgrade-from`). The self-dependency admits one minor at a time, each baked for `bakeTime`. The expression does not set `rollbackBarrier`: EKS can roll a control plane back one minor within 7 days, so automatic rollback stays possible. A feed for software that cannot go back sets `"rollbackBarrier": true`.

Check it with `kubectl get httpreleasesource -n platform eks` (short name `httprelsrc`): `Ready`, the newest release and the count. The catalogue lives in ReleaseSlices named `eks-h00000`, labelled `kuberik.com/release-source-kind: HTTPReleaseSource`.

## What the expression returns

`releases` is a CEL expression over the parsed response as `body`. It returns a list of objects with these keys: `tag` (required), `version`, `created` (RFC 3339 or `YYYY-MM-DD`), `url`, `revision`, `requires`, `rollbackBarrier` and `metadata`. Unknown keys, wrong types, duplicate tags and values over the ReleaseSlice bounds fail the whole sync, so a typo is loud and nothing is half-stored. `policy` is required and orders the tags (`semver`, `numerical`, ...). `interval` defaults to 1h and cannot be below 5m.

When the feed is down, too large or no longer fits the expression, the last catalogue is kept (`Ready=True`, reason `Stale`, the real reason in the message) for three intervals. An expression that does not compile is `Ready=False`, reason `ConfigInvalid`. `status` reports a `RevisionFound=False` condition when the newest release has no `revision`; it is about GitHub deployments and does not stop the source.

## Who may create one

A source makes the release-controller fetch a URL of the author's choosing, so `HTTPReleaseSource` is not in the built-in `edit` role (viewing is in `view`). Bind the ClusterRole `release-controller-http-source-editor` where it is wanted:

```bash
kubectl -n platform create rolebinding eks-feeds \
  --clusterrole=release-controller-http-source-editor --user=alice
```

## Limits and network rules

- Authentication: `secretRef` (`username` and `password`, or `bearerToken`) and `certSecretRef` (`ca.crt`, `tls.crt`, `tls.key`) in the source's namespace. `http://` needs `insecure: true`; no `user:pass@` in the URL. `timeout` defaults to 60s (maximum 5m).
- Response size and cost are capped by release-controller flags: `--http-max-response-bytes` (4 MiB, after decompression), `--http-cel-cost-limit`, and `--http-max-concurrent-fetches` (2). A 1 s deadline also applies to one expression.
- **SSRF.** Addresses are checked when the connection is made and on every redirect. Loopback, link-local, cloud metadata, RFC 1918, CGNAT, ULA, NAT64, multicast and broadcast ranges are refused. An operator opens internal ranges with `--http-allowed-cidrs`, never loopback, link-local or the metadata addresses. `Authorization` is dropped on a redirect to another host, and a redirect from https to http is refused.
- **Proxies.** With `HTTPS_PROXY`, `HTTP_PROXY` or `NO_PROXY` set on the controller, requests go through the proxy; the target host is resolved and checked before each request and redirect. Through a proxy the address rules are best-effort: the proxy does its own DNS, so a host whose answer changes between the controller's lookup and the proxy's is not covered. The proxy must enforce its own egress policy.
