package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var (
	bootstrapFlags installOpts
	bootstrapFlux  bool
)

// fluxVersion is the Flux release bootstrap installs.
const fluxVersion = "v2.10.2"

const fluxInstallURL = "https://github.com/fluxcd/flux2/releases/download/" + fluxVersion + "/install.yaml"

// fluxSkippedComponents are the Flux components bootstrap leaves out of
// Flux's install.yaml. Kuberik reads releases from a release source (OCIReleaseSource), so the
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
helm and notification controllers) followed by the Kuberik Helm chart
at the version of this CLI (rollout-controller and release-controller, plus the
integration controllers with --all).

Flux applies the release a Rollout picks; the release-controller serves the
release source objects (OCIReleaseSource) Rollouts read their releases from. Flux's image
automation controllers are not installed: Kuberik does not need them.

Equivalent to:
  flux install --version=` + fluxVersion + ` --components=source-controller,kustomize-controller,helm-controller,notification-controller
  kuberik install [--all] [--version V] [--set k=v] [-f values.yaml]

Skip the Flux install with --flux=false if your cluster already has it. The
Kuberik part takes the same --version, --set and -f flags as kuberik install,
and needs helm on PATH.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Check everything the Kuberik install needs before touching the
		// cluster, so a dev build or a missing helm cannot leave Flux half
		// of a bootstrap.
		if _, err := helmInstallArgs(bootstrapFlags); err != nil {
			return err
		}
		if err := requireHelm(); err != nil {
			return err
		}
		if bootstrapFlux {
			if err := requireKubectl(); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Installing Flux %s (source, kustomize, helm, notification)...\n", fluxVersion)
			if err := kubectl(fluxApplyArgs()...).Run(); err != nil {
				return fmt.Errorf("flux install: %w", err)
			}
		}
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Installing Kuberik...")
		return runInstall(bootstrapFlags)
	},
}

func init() {
	addInstallFlags(bootstrapCmd, &bootstrapFlags)
	bootstrapCmd.Flags().BoolVar(&bootstrapFlux, "flux", true, "Install Flux first; set to false to skip the Flux install")
	bootstrapCmd.Flags().StringVar(&bootstrapFlags.version, "kuberik-version", "", "Alias of --version")
	_ = bootstrapCmd.Flags().MarkDeprecated("kuberik-version", "use --version")
	rootCmd.AddCommand(bootstrapCmd)
}
