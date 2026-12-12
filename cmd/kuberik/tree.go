package main

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
)

var treeCmd = &cobra.Command{
	Use:   "tree ROLLOUT",
	Short: "Print the gate and health-check tree for a Rollout",
	Long: `Print a tree view of a Rollout and every RolloutGate / HealthCheck
that references it (HealthChecks are the ones the Rollout's
healthCheckSelector picks). Useful for diagnosing why a Rollout is blocked.

Example:
  $ kuberik tree my-app -n production
  Rollout/my-app
  ├── Gates
  │   ├── RolloutGate/business-hours (passing=true)
  │   └── RolloutGate/manual-approval (passing=false)  <-- blocking
  └── HealthChecks
      ├── HealthCheck/error-rate (healthy=true)
      └── HealthCheck/latency-p99 (healthy=true)
`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		k := kubectlCluster{kubeconfig: kubeconfig, context: kubeContext}
		return printTree(cmd.Context(), cmd.OutOrStdout(), k, namespace, args[0])
	},
}

// labelSelector is a Kubernetes label selector as it appears in a Rollout's
// healthCheckSelector: matchLabels and matchExpressions, ANDed.
type labelSelector struct {
	MatchLabels      map[string]string `json:"matchLabels"`
	MatchExpressions []struct {
		Key      string   `json:"key"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	} `json:"matchExpressions"`
}

// matches reports whether labels satisfy the selector. An empty selector
// matches everything, as in Kubernetes.
func (s labelSelector) matches(labels map[string]string) bool {
	for k, v := range s.MatchLabels {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	for _, e := range s.MatchExpressions {
		got, has := labels[e.Key]
		in := false
		for _, v := range e.Values {
			if has && got == v {
				in = true
			}
		}
		switch e.Operator {
		case "In":
			if !in {
				return false
			}
		case "NotIn":
			if in {
				return false
			}
		case "Exists":
			if !has {
				return false
			}
		case "DoesNotExist":
			if has {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type treeRollout struct {
	Spec struct {
		HealthCheckSelector *struct {
			Selector          *labelSelector `json:"selector"`
			NamespaceSelector *labelSelector `json:"namespaceSelector"`
		} `json:"healthCheckSelector"`
	} `json:"spec"`
}

type treeGate struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		RolloutRef struct {
			Name string `json:"name"`
		} `json:"rolloutRef"`
		Passing *bool `json:"passing"`
	} `json:"spec"`
}

type treeHealthCheck struct {
	Metadata objectMeta `json:"metadata"`
	Status   struct {
		Healthy *bool `json:"healthy"`
	} `json:"status"`
}

// printTree prints the Rollout, its RolloutGates, and the HealthChecks its
// healthCheckSelector picks. HealthChecks do not name a Rollout: the Rollout
// selects them by label (and optionally by namespace label), as the
// rollout-controller does, so the selector is read from the Rollout.
func printTree(ctx context.Context, out io.Writer, k kube, ns, name string) error {
	var ro treeRollout
	if err := k.get(ctx, &ro, "rollouts.kuberik.com", name, "-n", ns); err != nil {
		return fmt.Errorf("rollout %s/%s: %w", ns, name, err)
	}

	var gates list[treeGate]
	if err := k.get(ctx, &gates, "rolloutgates.kuberik.com", "-n", ns); err != nil {
		return fmt.Errorf("listing RolloutGates in %s: %w", ns, err)
	}
	var gateLines []string
	for _, g := range gates.Items {
		if g.Spec.RolloutRef.Name == name {
			gateLines = append(gateLines, fmt.Sprintf("RolloutGate/%s (passing=%s)", g.Metadata.Name, boolText(g.Spec.Passing)))
		}
	}

	var hcLines []string
	if sel := ro.Spec.HealthCheckSelector; sel != nil && sel.Selector != nil {
		namespaces := []string{ns}
		if sel.NamespaceSelector != nil {
			var nss list[struct {
				Metadata objectMeta `json:"metadata"`
			}]
			if err := k.get(ctx, &nss, "namespaces"); err != nil {
				return fmt.Errorf("listing namespaces for healthCheckSelector.namespaceSelector: %w", err)
			}
			namespaces = nil
			for _, n := range nss.Items {
				if sel.NamespaceSelector.matches(n.Metadata.Labels) {
					namespaces = append(namespaces, n.Metadata.Name)
				}
			}
		}
		for _, hns := range namespaces {
			var hcs list[treeHealthCheck]
			if err := k.get(ctx, &hcs, "healthchecks.kuberik.com", "-n", hns); err != nil {
				return fmt.Errorf("listing HealthChecks in %s: %w", hns, err)
			}
			for _, h := range hcs.Items {
				if !sel.Selector.matches(h.Metadata.Labels) {
					continue
				}
				id := h.Metadata.Name
				if hns != ns {
					id = hns + "/" + id
				}
				hcLines = append(hcLines, fmt.Sprintf("HealthCheck/%s (healthy=%s)", id, boolText(h.Status.Healthy)))
			}
		}
	}

	writeln(out, "Rollout/"+name)
	writeln(out, "├── Gates")
	writeBranch(out, "│   ", gateLines)
	writeln(out, "└── HealthChecks")
	writeBranch(out, "    ", hcLines)
	return nil
}

func writeBranch(out io.Writer, indent string, lines []string) {
	for i, l := range lines {
		c := "├── "
		if i == len(lines)-1 {
			c = "└── "
		}
		writeln(out, indent+c+l)
	}
}

func boolText(b *bool) string {
	if b == nil {
		return ""
	}
	return strconv.FormatBool(*b)
}

func writeln(w interface{ Write([]byte) (int, error) }, s string) {
	_, _ = w.Write([]byte(s + "\n"))
}

func init() {
	rootCmd.AddCommand(treeCmd)
}
