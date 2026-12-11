package main

import (
	"github.com/spf13/cobra"
)

var approveCmd = &cobra.Command{
	Use:   "approve ROLLOUT VERSION",
	Short: "Approve a build of a Rollout",
	Long: `Create a RolloutApproval that approves VERSION of ROLLOUT, so the build
passes every approval gate of the Rollout (the gates an ApprovalPolicy or
ClusterApprovalPolicy owns).

The approval is named <rollout>-<version>, the name the dashboard uses for
the same build, and records you in the approval.kuberik.com/by annotation.
Approving a build that is already approved changes nothing. VERSION may name
a build that does not exist yet.

You need create rights on rolloutapprovals.kuberik.com in the namespace, for
example through the kuberik-rollout-approver ClusterRole.`,
	Example: `  kuberik approve hello-world 1.4.0 -n hello-world`,
	Args:    cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		return approveVersion(approvalRunner, cmd.OutOrStdout(), cmd.ErrOrStderr(), namespace, args[0], args[1])
	},
}

var rejectCmd = &cobra.Command{
	Use:   "reject ROLLOUT VERSION",
	Short: "Withdraw the approval of a build of a Rollout",
	Long: `Delete the RolloutApproval that "kuberik approve" or the dashboard created
for VERSION of ROLLOUT, so its approval gates hold the build again. Use it
before the build deploys; it does not roll back a deployed build.

Approvals under other names, such as ones committed to Git, are left in
place and listed, since they keep the build approved.`,
	Example: `  kuberik reject hello-world 1.4.0 -n hello-world`,
	Args:    cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		return revokeVersion(approvalRunner, cmd.OutOrStdout(), cmd.ErrOrStderr(), namespace, args[0], args[1])
	},
}

func init() {
	rootCmd.AddCommand(approveCmd, rejectCmd)
}
