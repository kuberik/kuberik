package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var (
	initName     string
	initSource   string
	initImage    string
	initBakeTime string
	initRollout  string
)

var initCmd = &cobra.Command{
	Use:   "init KIND",
	Short: "Scaffold a starter manifest for a Kuberik resource",
	Long: `Print a starter manifest to stdout for one of the Kuberik kinds.

Examples:
  kuberik init source --name my-app --image ghcr.io/acme/my-app > source.yaml
  kuberik init rollout --name my-app > rollout.yaml
  kuberik init gate --name my-app-approval > gate.yaml
  kuberik init schedule --name business-hours > schedule.yaml

The KIND must be one of: source, rollout, gate, schedule, healthcheck.
"source" writes an OCIReleaseSource; a Rollout names it with spec.releaseSourceRef.

To write every file that deploys an app (OCIReleaseSource, Rollout, Flux
objects and Environments), use "kuberik init app".`,
	Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
	ValidArgs: []string{"source", "rollout", "gate", "schedule", "healthcheck"},
	RunE: func(cmd *cobra.Command, args []string) error {
		var tmpl string
		switch args[0] {
		case "source":
			tmpl = fmt.Sprintf(sourceTemplate, initName, namespace, initImage)
		case "rollout":
			src := initSource
			if src == "" {
				src = initName
			}
			tmpl = fmt.Sprintf(rolloutTemplate, initName, namespace, src, initBakeTime)
		case "gate":
			rollout := initRollout
			if rollout == "" {
				rollout = initName
			}
			tmpl = fmt.Sprintf(gateTemplate, initName, namespace, rollout)
		case "schedule":
			// The label value defaults to the schedule's name; Rollouts opt
			// in by carrying that label.
			tmpl = fmt.Sprintf(scheduleTemplate, initName, namespace, initName)
		case "healthcheck":
			label := initRollout
			if label == "" {
				label = initName
			}
			tmpl = fmt.Sprintf(healthcheckTemplate, initName, namespace, label)
		default:
			return fmt.Errorf("unknown kind: %s", args[0])
		}
		_, err := os.Stdout.WriteString(tmpl)
		return err
	},
}

const sourceTemplate = `# Lists the image's tags; the policy picks which one is newest.
apiVersion: kuberik.com/v1alpha1
kind: OCIReleaseSource
metadata:
  name: %s
  namespace: %s
spec:
  image: %s
  policy:
    semver:
      range: ">=0.0.0"
`

const rolloutTemplate = `apiVersion: kuberik.com/v1alpha1
kind: Rollout
metadata:
  name: %s
  namespace: %s
spec:
  releaseSourceRef:
    kind: OCIReleaseSource
    name: %s
  versionHistoryLimit: 10
  bakeTime: %s
`

const gateTemplate = `apiVersion: kuberik.com/v1alpha1
kind: RolloutGate
metadata:
  name: %s
  namespace: %s
spec:
  rolloutRef:
    name: %s
  # Flip to true (e.g. via kuberik approve) when ready to promote.
  passing: false
`

const healthcheckTemplate = `apiVersion: kuberik.com/v1alpha1
kind: HealthCheck
metadata:
  name: %s
  namespace: %s
  labels:
    # The Rollout's spec.healthCheckSelector matches HealthChecks on labels.
    # Set this to whatever your Rollout's selector picks up.
    app: %s
spec:
  # Optional. Names the producer (e.g. datadog, prometheus, custom).
  class: custom
`

const scheduleTemplate = `apiVersion: kuberik.com/v1alpha1
kind: RolloutSchedule
metadata:
  name: %s
  namespace: %s
spec:
  # Rollouts opt in by carrying a matching label. Change the selector
  # below to whatever fits your Rollout labels.
  rolloutSelector:
    matchLabels:
      kuberik.com/schedule: %s
  # Allow: open during the window, closed outside.
  # Deny:  closed during the window, open outside.
  action: Allow
  timezone: "America/New_York"
  rules:
    - daysOfWeek: [Monday, Tuesday, Wednesday, Thursday, Friday]
      timeRange:
        start: "09:00"
        end: "17:00"
`

func init() {
	initCmd.Flags().StringVar(&initName, "name", "my-app", "Name to set in metadata.name")
	initCmd.Flags().StringVar(&initSource, "source", "", "OCIReleaseSource name (Rollout only). Defaults to --name.")
	initCmd.Flags().StringVar(&initImage, "image", "ghcr.io/example/my-app", "OCI image to list (source only)")
	initCmd.Flags().StringVar(&initBakeTime, "bake-time", "10m", "Bake duration (Rollout only)")
	initCmd.Flags().StringVar(&initRollout, "rollout", "", "Rollout name to reference (gate/schedule only). Defaults to --name.")
	rootCmd.AddCommand(initCmd)
}
