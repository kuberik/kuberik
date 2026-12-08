#!/usr/bin/env bash
# Cut a kuberik release (chart + CLI) from a release-X.Y branch.
#
#   hack/release.sh branch [X.Y]            on main: create release-X.Y from HEAD
#   hack/release.sh rc    <component tags>  on release-X.Y: chart X.Y.Z-rc.N, tag vX.Y.Z-rc.N
#   hack/release.sh final <component tags>  on release-X.Y: chart X.Y.Z, tag vX.Y.Z
#
# <component tags> are hack/set-chart-versions.sh's arguments, e.g.
#   --rollout-controller v0.12.0-rc.0 --release-controller v0.2.0-rc.0 \
#   --dashboard v0.10.0-rc.0 --environment-controller v0.2.0-rc.1 \
#   --datadog-controller v0.2.0-rc.3 --openkruise-controller v0.5.0-rc.0
# Every component tag must already be published: the rollout-controller CRDs are
# read from its release's install.yaml.
#
# Release candidates and patch releases are cut on the release branch, never on
# main. Pushing the branch publishes the chart (chart-release.yaml); pushing the
# tag publishes the CLI (release.yaml). Both mark a release candidate as a
# pre-release, never as the latest release.

set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cmd="${1:-}"; shift || true
branch="$(git rev-parse --abbrev-ref HEAD)"

usage() { sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

case "$cmd" in
branch)
  [[ "$branch" == "main" ]] || { echo "Error: run 'branch' on main (on $branch)" >&2; exit 1; }
  line="${1:-}"
  if [[ -z "$line" ]]; then
    v="$(grep '^version:' "$root/chart/kuberik/Chart.yaml" | awk '{print $2}')"
    line="$(cut -d. -f1-2 <<<"${v%%-*}")"
  fi
  [[ "$line" =~ ^[0-9]+\.[0-9]+$ ]] || { echo "Error: release line must look like 1.2 (got '$line')" >&2; exit 1; }
  if git rev-parse -q --verify "refs/heads/release-${line}" >/dev/null ||
     git rev-parse -q --verify "refs/remotes/origin/release-${line}" >/dev/null; then
    echo "Error: release-${line} already exists" >&2; exit 1
  fi
  git checkout -b "release-${line}"
  echo "Created release-${line}. Next: hack/release.sh rc <component tags>"
  echo "To push: git push origin release-${line}"
  exit 0
  ;;
rc|final) [[ $# -gt 0 ]] || usage ;;
*) usage ;;
esac

[[ "$branch" =~ ^release-([0-9]+)\.([0-9]+)$ ]] ||
  { echo "Error: run '$cmd' on a release-X.Y branch (on $branch)" >&2; exit 1; }
line="${BASH_REMATCH[1]}.${BASH_REMATCH[2]}"

last_patch="$(git tag --list "v${line}.*" | grep -E "^v${line//./\\.}\.[0-9]+$" | sed -E 's/.*\.//' | sort -n | tail -1 || true)"
if [[ -z "$last_patch" ]]; then next="v${line}.0"; else next="v${line}.$((last_patch + 1))"; fi

if [[ "$cmd" == "rc" ]]; then
  last_rc="$(git tag --list "${next}-rc.*" | sed -E 's/.*-rc\.//' | grep -E '^[0-9]+$' | sort -n | tail -1 || true)"
  if [[ -z "$last_rc" ]]; then version="${next}-rc.0"; else version="${next}-rc.$((last_rc + 1))"; fi
else
  version="$next"
  if grep -qE -- '-rc\.[0-9]+' <<<"$*"; then
    echo "Error: a final release pins final component tags (got: $*)" >&2; exit 1
  fi
fi

if git rev-parse -q --verify "refs/tags/${version}" >/dev/null; then
  echo "Error: tag ${version} already exists" >&2; exit 1
fi

echo "Release line: ${line}"
echo "New version:  ${version}"

sed -i -E "s/^version: .*/version: ${version#v}/" "$root/chart/kuberik/Chart.yaml"
"$root/hack/set-chart-versions.sh" "$@"

git add -A chart config .github/workflows/ci.yaml
git commit -m "chore: release version ${version}"
git tag -a "${version}" -m "Release ${version}"

echo "Created ${version} on ${branch}."
echo "To push (the branch publishes the chart, the tag publishes the CLI):"
echo "  git push origin ${branch}"
echo "  git push origin ${version}"
