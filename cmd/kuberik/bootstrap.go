package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var (
	bootstrapAll     bool
	bootstrapFlux    bool
	bootstrapVersion string
)

// fluxVersion is the Flux release bootstrap installs.
const fluxVersion = "v2.10.2"

const fluxInstallURL = "https://github.com/fluxcd/flux2/releases/download/" + fluxVersion + "/install.yaml"

// fluxSkippedComponents are the Flux components bootstrap leaves out of
// Flux's install.yaml. Kuberik reads releases from a ReleaseSource, so the
// image automation controllers are not needed; source-watcher is an opt-in
// extra in Flux itself. What remains is Flux's default set: source,
// kustomize, helm and notification controllers.
var fluxSkippedComponents = []string{
	"image-reflector-controller",
	"image-automation-controller",
	"source-watcher",
}

// fluxSelector selects every object in Flux's install.yaml except those of
// fluxSkippedComponents. Objects without the component label (the
// namespace, cluster roles, network policies) match a notin selector.
func fluxSelector() string {
	return "app.kubernetes.io/component notin (" + strings.Join(fluxSkippedComponents, ",") + ")"
}

// fluxApplyArgs applies Flux's install.yaml without the skipped components.
func fluxApplyArgs() []string {
	return append(applyArgs("-f", fluxInstallURL), "--selector", fluxSelector())
}

var bootstrapCmd = &cobra.Command{
	Use:   "bootstrap",
	Short: "Install Flux and Kuberik in one step",
	Long: `Run the full first-time install: Flux ` + fluxVersion + ` (source, kustomize,
helm and notification controllers) followed by Kuberik's rollout-controller
and release-controller (or the full bundle with --all).

Flux applies the release a Rollout picks; the release-controller serves the
ReleaseSource objects Rollouts read their releases from. Flux's image
automation controllers are not installed: Kuberik does not need them.

Equivalent to:
  flux install --version=` + fluxVersion + ` --components=source-controller,kustomize-controller,helm-controller,notification-controller
  kuberik install [--all]

Skip the Flux install with --flux=false if your cluster already has it.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		if bootstrapFlux {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Installing Flux %s (source, kustomize, helm, notification)...\n", fluxVersion)
			if err := kubectl(fluxApplyArgs()...).Run(); err != nil {
				return fmt.Errorf("flux install: %w", err)
			}
		}
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Installing Kuberik...")
		return runInstall(bootstrapAll)
	},
}

func init() {
	bootstrapCmd.Flags().BoolVar(&bootstrapAll, "all", false, "Install all Kuberik integration controllers")
	bootstrapCmd.Flags().BoolVar(&bootstrapFlux, "flux", true, "Install Flux first; set to false to skip the Flux install")
	bootstrapCmd.Flags().StringVar(&bootstrapVersion, "kuberik-version", "", "Ignored")
	_ = bootstrapCmd.Flags().MarkDeprecated("kuberik-version", "it never pinned anything; bootstrap installs the latest release")
	rootCmd.AddCommand(bootstrapCmd)
}
