package main

import (
	"github.com/spf13/cobra"
)

var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Remove Kuberik from the current cluster",
	Long: `Remove the Kuberik Helm release (kuberik in kuberik-system) from the cluster.

This is helm uninstall of what kuberik install created. The chart keeps its
CRDs by default (crds.keep), so Rollouts and the other Kuberik resources
survive an uninstall; delete the CRDs yourself to remove them. Requires helm
on PATH.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireHelm(); err != nil {
			return err
		}
		return helmCommand(append(helmGlobalArgs(), helmUninstallArgs()...)...).Run()
	},
}

// helmUninstallArgs removes the release kuberik install created.
func helmUninstallArgs() []string {
	return []string{"uninstall", releaseName, "--namespace", releaseNamespace}
}

func init() {
	rootCmd.AddCommand(uninstallCmd)
}
