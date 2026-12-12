package main

import (
	"github.com/spf13/cobra"
)

var installFlags installOpts

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Install Kuberik on the current cluster",
	Long: `Install the Kuberik Helm chart on the cluster the current kubeconfig points at.

Runs helm upgrade --install of oci://ghcr.io/kuberik/charts/kuberik into the
kuberik-system namespace, at the chart version that matches this CLI (CLI
0.10.0 installs chart 0.10.0). Run it again to upgrade. By default this is the
core controllers: the rollout-controller and the release-controller. Pass
--all to also turn on the integration controllers (Datadog, OpenKruise,
environment-controller).

--set and -f are passed to helm, so any chart value can be changed:

  kuberik install --set dashboard.enabled=true -f my-values.yaml

A dev build of the CLI has no release version: pass --version. Requires helm
on PATH.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runInstall(installFlags)
	},
}

func init() {
	addInstallFlags(installCmd, &installFlags)
	rootCmd.AddCommand(installCmd)
}
