// Package main is the entry point for the kuberik CLI.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/spf13/cobra"
)

var (
	// Version is set at build time via -ldflags.
	Version = "dev"

	// kubeconfig is the global flag for the path to a kubeconfig file.
	kubeconfig string
	// kubeContext is the global --context flag: the kubeconfig context every
	// kubectl call uses. check reads it as a comma-separated list.
	kubeContext string
	// namespace is the global flag for the Kubernetes namespace.
	namespace string
)

var rootCmd = &cobra.Command{
	Use:           "kuberik",
	Short:         "Kuberik - Kubernetes-native continuous delivery",
	Long:          "Kuberik is a Kubernetes-native progressive delivery system. The CLI helps install, inspect, and operate Kuberik on a cluster.",
	SilenceUsage:  true,
	SilenceErrors: true,
	Version:       Version,
}

func init() {
	rootCmd.PersistentFlags().StringVar(&kubeconfig, "kubeconfig", "", "Path to the kubeconfig file (defaults to $KUBECONFIG or ~/.kube/config)")
	rootCmd.PersistentFlags().StringVar(&kubeContext, "context", "", "Kubeconfig context to use (defaults to the current context; check accepts a comma-separated list)")
	rootCmd.PersistentFlags().StringVarP(&namespace, "namespace", "n", "default", "Kubernetes namespace")
}

// errReported is returned by a command that has already printed why it
// failed, such as check after its summary line.
var errReported = errors.New("failure already reported")

func main() {
	if err := rootCmd.Execute(); err != nil {
		reportError(os.Stderr, err)
		os.Exit(1)
	}
}

// reportError prints err for the user. Cobra's own printing is off
// (SilenceErrors), so without this a bad flag or a failed command exits 1
// with no output. It stays quiet when the command already explained the
// failure, or when kubectl did on its own stderr.
func reportError(w io.Writer, err error) {
	var exit *exec.ExitError
	if errors.Is(err, errReported) || errors.As(err, &exit) {
		return
	}
	fmt.Fprintln(w, "Error:", err)
}
