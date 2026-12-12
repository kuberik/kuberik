package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
)

// helmRelease is the installed kuberik chart, read from its Helm release
// Secret. Fix hints pin its version: an unpinned `helm upgrade` resolves to
// the newest stable chart, which can be older than a prerelease install.
type helmRelease struct {
	name, namespace, version string
}

// upgradeCommand is the `helm upgrade` that keeps the installed chart version
// and sets one value. It names the chart by its OCI reference, which works
// whether the release came from a Helm repo or from `kuberik install` (which
// adds no repo), and targets kubeContext explicitly. Without a known release it falls back to the defaults.
func (r *helmRelease) upgradeCommand(kubeContext, set string) string {
	name, ns, version := "kuberik", "kuberik-system", ""
	if r != nil {
		name, ns, version = r.name, r.namespace, r.version
	}
	cmd := fmt.Sprintf("helm upgrade %s %s -n %s --reuse-values", name, chartRef, ns)
	if version != "" {
		cmd += " --version " + version
	}
	if kubeContext != "" {
		cmd += " --kube-context " + kubeContext
	}
	return cmd + " --set " + set
}

// findKuberikRelease looks for a deployed Helm release of the kuberik chart.
// It returns nil when none can be read (no access, other installer).
func findKuberikRelease(ctx context.Context, k kube) *helmRelease {
	var secrets list[struct {
		Metadata objectMeta        `json:"metadata"`
		Data     map[string]string `json:"data"`
	}]
	if err := k.get(ctx, &secrets, "secrets", "-A", "-l", "owner=helm,status=deployed"); err != nil {
		return nil
	}
	for _, s := range secrets.Items {
		name, version, ok := decodeHelmRelease(s.Data["release"])
		if ok && name == "kuberik" {
			return &helmRelease{name: s.Metadata.Labels["name"], namespace: s.Metadata.Namespace, version: version}
		}
	}
	return nil
}

// decodeHelmRelease reads the chart name and version out of a release Secret's
// data: base64 (the Secret encoding), then Helm's base64 of gzipped JSON.
func decodeHelmRelease(data string) (chart, version string, ok bool) {
	outer, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(string(outer))
	if err != nil {
		return "", "", false
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", "", false
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return "", "", false
	}
	var rel struct {
		Chart struct {
			Metadata struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"metadata"`
		} `json:"chart"`
	}
	if json.Unmarshal(b, &rel) != nil || rel.Chart.Metadata.Name == "" {
		return "", "", false
	}
	return rel.Chart.Metadata.Name, rel.Chart.Metadata.Version, true
}
