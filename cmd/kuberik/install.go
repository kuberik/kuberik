package main

import (
	"github.com/spf13/cobra"
)

const (
	allInstallURL = "https://github.com/kuberik/kuberik/config/install"
)

// coreInstallURLs are the controllers every install needs: the
// rollout-controller, and the release-controller that serves the
// ReleaseSource objects Rollouts read their releases from.
var coreInstallURLs = []string{
	"https://github.com/kuberik/rollout-controller/releases/latest/download/install.yaml",
	"https://github.com/kuberik/release-controller/releases/latest/download/install.yaml",
}

var installAll bool

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Install Kuberik on the current cluster",
	Long: `Install Kuberik on the cluster the current kubeconfig points at.

By default installs the core controllers: the rollout-controller and the
release-controller. Pass --all to install the bundle with all integration
controllers (Datadog, OpenKruise, environment-controller).`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		return runInstall(installAll)
	},
}

// installArgs returns one kubectl invocation per manifest to apply.
func installArgs(all bool) [][]string {
	if all {
		return [][]string{applyArgs("-k", allInstallURL)}
	}
	out := make([][]string, 0, len(coreInstallURLs))
	for _, u := range coreInstallURLs {
		out = append(out, applyArgs("-f", u))
	}
	return out
}

// runInstall applies the core controllers, or the full bundle when all is set.
func runInstall(all bool) error {
	for _, args := range installArgs(all) {
		if err := kubectl(args...).Run(); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	installCmd.Flags().BoolVar(&installAll, "all", false, "Install all integration controllers in addition to core")
	rootCmd.AddCommand(installCmd)
}
