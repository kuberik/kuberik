# Kuberik CLI

The `kuberik` CLI is a small wrapper around `kubectl` that streamlines installing Kuberik, inspecting Kuberik resources, and operating common day-2 actions like approving gates.

## Install

### Homebrew

```bash
brew install kuberik/tap/kuberik
```

### Binary release

Download an archive for your OS/arch from [Releases](https://github.com/kuberik/kuberik/releases/latest):

```bash
curl -L -o kuberik.tar.gz \
  https://github.com/kuberik/kuberik/releases/latest/download/kuberik_$(uname -s | tr A-Z a-z)_amd64.tar.gz
tar xzf kuberik.tar.gz
sudo install kuberik /usr/local/bin/
```

### Container image

```bash
docker run --rm ghcr.io/kuberik/kuberik-cli:latest version
```

The container includes both `kuberik` and `kubectl`, so it works in CI without extra setup.

### From source

```bash
git clone https://github.com/kuberik/kuberik.git
cd kuberik
make build
sudo install bin/kuberik /usr/local/bin/
```

## Global flags

| Flag | Description |
| --- | --- |
| `--kubeconfig` | Path to a kubeconfig file. Defaults to `$KUBECONFIG` or `~/.kube/config`. |
| `-n, --namespace` | Kubernetes namespace. Defaults to `default`. |
| `-v, --version` | Print version and exit. |

## Commands

### `kuberik bootstrap`

One-shot first-time install: Flux (source, kustomize, helm and notification controllers) followed by Kuberik's rollout-controller and release-controller. Flux's image automation controllers are left out: Kuberik reads releases from a ReleaseSource.

```bash
kuberik bootstrap            # Flux + Kuberik core
kuberik bootstrap --all      # + all integration controllers
kuberik bootstrap --flux=false   # Kuberik only (Flux already installed)
```

### `kuberik install`

Install Kuberik on the cluster the current kubeconfig points at.

```bash
# Core controllers only (rollout-controller, release-controller)
kuberik install

# Core + all integration controllers
kuberik install --all
```

### `kuberik uninstall`

Remove the bundled Kuberik components from the cluster.

```bash
kuberik uninstall
```

### `kuberik check`

Verify Kuberik CRDs and the rollout-controller pod are present.

```bash
kuberik check
```

### `kuberik get`

Inspect Kuberik resources. Wraps `kubectl get` with the right resource kinds.

```bash
kuberik get rollouts            # in default namespace
kuberik get gates -A            # across all namespaces
kuberik get healthchecks -n production
```

### `kuberik approve` / `kuberik reject`

Approve a build of a Rollout held by an approval gate (an `ApprovalPolicy` or `ClusterApprovalPolicy`), or withdraw that approval before the build deploys.

```bash
kuberik approve my-app 1.4.0 -n production
kuberik reject  my-app 1.4.0 -n production
```

`approve` creates a `RolloutApproval` named `<rollout>-<version>` (`my-app-1-4-0`), the same object the dashboard creates for that build, and records you in the `approval.kuberik.com/by` annotation. `reject` deletes it and lists any other approval that still covers the build. Both need rights on `rolloutapprovals.kuberik.com`, which the `kuberik-rollout-approver` ClusterRole grants.

### `kuberik suspend` / `kuberik resume`

Pause and resume a Rollout. While suspended, no new release is patched onto the target resource even if all gates pass.

```bash
kuberik suspend my-app -n production
kuberik resume  my-app -n production
```

Suspension is recorded as the `rollout.kuberik.com/suspended` annotation, so you can also flip it with `kubectl annotate`.

### `kuberik describe`

Describe a Kuberik resource by short kind name.

```bash
kuberik describe rollout my-app -n production
kuberik describe gate my-app-approval -n production
kuberik describe healthcheck my-app-error-rate -n production
```

Equivalent to `kubectl describe <kind>.kuberik.com <name>` but lets you use the short kind names (`rollout`, `gate`, `healthcheck`, `schedule`).

### `kuberik logs`

Stream logs from the rollout-controller pod(s).

```bash
kuberik logs            # last 100 lines
kuberik logs --tail 500
kuberik logs -f         # follow
```

### `kuberik init`

Scaffold a starter YAML manifest for a Kuberik resource. Writes to stdout so you can pipe it to a file or to `kubectl apply`.

```bash
kuberik init rollout --name webapp > rollout.yaml
kuberik init gate --name webapp-approval --rollout webapp -n production > gate.yaml
kuberik init schedule --name business-hours > schedule.yaml
kuberik init healthcheck --name webapp-error-rate -n production > hc.yaml
```

Available kinds: `rollout`, `gate`, `schedule`, `healthcheck`.

### `kuberik init app`

Write every file that deploys one app, ready to commit: a Namespace, a ReleaseSource, a Rollout with a HealthCheck, and a GitRepository with the Flux object the Rollout drives. Nothing is applied to a cluster.

```bash
kuberik init app hello-world --image ghcr.io/acme/hello-world
kuberik init app hello-world --image ghcr.io/acme/hello-world --env staging,production
kuberik init app hello-world --image ghcr.io/acme/hello-world:1.4.0 --helm ./charts/hello-world
```

- `--kustomize PATH` (default `./deploy`) writes a Kustomization whose `${APP_VERSION}` substitute the Rollout sets; `--helm PATH` writes a HelmRelease whose `image.tag` value it sets.
- `--tags main` (default) expects CI tags `main-<short sha>-<commit unix time>`; `--tags semver` expects versions such as `1.4.0`, and is picked when `--image` carries a version tag.
- `--env` takes tiers, earliest first, each optionally with a site and a wave (`production:us-east-1:2`). The shared objects go into a kustomize component and each environment gets an overlay with its Environment; `{env}` in a path is replaced by the tier. `--one-cluster` gives each environment its own namespace.
- The Git URL is derived from a `ghcr.io/<owner>/<repo>` image; set `--git-url` and `--repo` otherwise. `--branch` defaults to the default branch of the Git repository in the current directory (origin's HEAD, else the checked-out branch, else `main`). `--dir` (default `kuberik`) is where the files go; existing files are kept unless `--force`.

### `kuberik tree`

Print a tree of every RolloutGate and HealthCheck that references a Rollout. Useful for spotting which gate is blocking promotion at a glance.

```bash
kuberik tree my-app -n production
```

### `kuberik events`

Show Kubernetes events whose involved object is a Kuberik resource (Rollout, RolloutGate, HealthCheck, RolloutSchedule). Useful for diagnosing stuck rollouts.

```bash
kuberik events -n production
kuberik events -A
kuberik events -w        # stream
```

### `kuberik completion`

Print a shell completion script.

```bash
# Bash
source <(kuberik completion bash)

# Zsh
kuberik completion zsh > "${fpath[1]}/_kuberik"

# Fish
kuberik completion fish | source

# PowerShell
kuberik completion powershell | Out-String | Invoke-Expression
```

## Use in CI

The [Kuberik GitHub Action](../action/README.md) installs the CLI on a runner:

```yaml
- uses: kuberik/kuberik/action@main
- run: kuberik approve my-app 1.4.0 -n production
```
