package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

const (
	// chartRef is where chart-release publishes the kuberik chart.
	chartRef = "oci://ghcr.io/kuberik/charts/kuberik"
	// releaseName and releaseNamespace are the Helm release install, bootstrap
	// and uninstall share.
	releaseName      = "kuberik"
	releaseNamespace = "kuberik-system"
)

// allIntegrationValues turn on the integration controllers --all adds to the
// core install.
var allIntegrationValues = []string{
	"integrations.datadog.enabled=true",
	"integrations.openkruise.enabled=true",
	"integrations.environment.enabled=true",
}

// installOpts are the flags install and bootstrap share.
type installOpts struct {
	all     bool
	version string
	sets    []string
	values  []string
}

// addInstallFlags registers the shared install flags on cmd.
func addInstallFlags(cmd *cobra.Command, o *installOpts) {
	cmd.Flags().BoolVar(&o.all, "all", false, "Install all integration controllers in addition to core")
	cmd.Flags().StringVar(&o.version, "version", "", "Chart version to install (default: the version of this CLI; required for dev builds)")
	cmd.Flags().StringArrayVar(&o.sets, "set", nil, "Chart value override, key=value (repeatable; passed to helm --set)")
	cmd.Flags().StringArrayVarP(&o.values, "values", "f", nil, "Chart values file (repeatable; passed to helm -f)")
}

// chartVersion is the chart version to install: the --version flag, else the
// CLI's own version. A dev build has no release to match, so it must be told.
func chartVersion(flag string) (string, error) {
	v := strings.TrimPrefix(strings.TrimSpace(flag), "v")
	if v == "" {
		v = strings.TrimPrefix(Version, "v")
	}
	if v == "" || v == "dev" {
		return "", fmt.Errorf("this is a dev build of the kuberik CLI with no release version; pass --version <chart version> (for example --version 0.10.0)")
	}
	return v, nil
}

// helmGlobalArgs is the cluster selection from the global --kubeconfig and
// --context flags, in helm's spelling.
func helmGlobalArgs() []string {
	var a []string
	if kubeconfig != "" {
		a = append(a, "--kubeconfig", kubeconfig)
	}
	if kubeContext != "" {
		a = append(a, "--kube-context", kubeContext)
	}
	return a
}

// helmInstallArgs is the `helm upgrade --install` of the kuberik chart at
// the CLI's version: an install on a fresh cluster, an upgrade otherwise.
func helmInstallArgs(o installOpts) ([]string, error) {
	v, err := chartVersion(o.version)
	if err != nil {
		return nil, err
	}
	args := append(helmGlobalArgs(),
		"upgrade", "--install", releaseName, chartRef,
		"--version", v,
		"--namespace", releaseNamespace, "--create-namespace",
	)
	if o.all {
		for _, s := range allIntegrationValues {
			args = append(args, "--set", s)
		}
	}
	// User values come last so they win over --all.
	for _, f := range o.values {
		args = append(args, "-f", f)
	}
	for _, s := range o.sets {
		args = append(args, "--set", s)
	}
	return args, nil
}

// helmCommand returns an exec.Cmd for helm with output wired to the terminal.
// It is a variable so tests can stub the runner.
var helmCommand = func(args ...string) *exec.Cmd {
	cmd := exec.Command("helm", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd
}

// requireHelm returns an error if helm is not on PATH. It is a variable so
// tests can stub it.
var requireHelm = func() error {
	if _, err := exec.LookPath("helm"); err != nil {
		return fmt.Errorf("helm not found on PATH (kuberik install uses the kuberik Helm chart; install Helm 3.8 or newer from https://helm.sh/docs/intro/install/): %w", err)
	}
	return nil
}

// runInstall installs or upgrades the kuberik chart.
func runInstall(o installOpts) error {
	args, err := helmInstallArgs(o)
	if err != nil {
		return err
	}
	if err := requireHelm(); err != nil {
		return err
	}
	return helmCommand(args...).Run()
}
