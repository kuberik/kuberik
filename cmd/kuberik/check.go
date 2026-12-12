package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

var checkCmd = &cobra.Command{
	Use:   "check",
	Short: "Check that kuberik is installed and the clusters are connected",
	Long: `Check one or more clusters and how they connect. Every check is read-only.

Per cluster: Flux version, kuberik CRDs and controllers, approval admission
policies, that each release source (OCIReleaseSource, HTTPReleaseSource) found a release with a revision, that each
Rollout drives an annotated Flux object, and that each Environment's GitHub
token works.

Across clusters, within one fleet (a hub and the spokes whose dashboard.hubUrl
is its dashboard.url; clusters with no such link are checked on their own):
exactly one hub, unique cluster names, the hub reaches each
spoke dashboard over valid HTTPS (checked from this machine), and
Environments with the same name agree on project, image, sites, waves and
tier names.

Without --context, every kube context with kuberik installed is checked.
--context takes a comma-separated list here.`,
	Example: `  kuberik check
  kuberik check --context prod-eu,staging-eu`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireKubectl(); err != nil {
			return err
		}
		ctx := cmd.Context()
		var contexts []string
		if kubeContext != "" {
			for _, c := range strings.Split(kubeContext, ",") {
				if c = strings.TrimSpace(c); c != "" {
					contexts = append(contexts, c)
				}
			}
		} else {
			all, err := kubeContexts(ctx, kubeconfig)
			if err != nil {
				return err
			}
			var skipped []string
			contexts, skipped = contextsWithKuberik(ctx, all, func(name string) kube {
				return kubectlCluster{kubeconfig: kubeconfig, context: name}
			})
			if len(contexts) == 0 {
				return errors.New("no kube context with kuberik installed (or reachable); pass --context")
			}
			if len(skipped) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Skipping %d contexts without kuberik or unreachable: %s\n\n", len(skipped), strings.Join(skipped, ", "))
			}
		}
		clusters := make([]*cluster, len(contexts))
		for i, name := range contexts {
			clusters[i] = &cluster{context: name, k: kubectlCluster{kubeconfig: kubeconfig, context: name}}
		}
		if failed := runCheck(ctx, cmd.OutOrStdout(), clusters, defaultRemotes(), time.Now()); failed > 0 {
			return errReported // the summary line names the failures
		}
		return nil
	},
}

// contextsWithKuberik keeps the contexts that serve the Rollout CRD.
func contextsWithKuberik(ctx context.Context, names []string, open func(string) kube) (with, without []string) {
	ok := make([]bool, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			var crd named
			ok[i] = open(n).get(pctx, &crd, "customresourcedefinition", "rollouts.kuberik.com") == nil
		}()
	}
	wg.Wait()
	for i, n := range names {
		if ok[i] {
			with = append(with, n)
		} else {
			without = append(without, n)
		}
	}
	return with, without
}

// runCheck loads every cluster, prints one line per check grouped by
// cluster, then the cross-cluster checks and a summary. It returns the
// number of failed checks.
func runCheck(ctx context.Context, w io.Writer, cs []*cluster, r remotes, now time.Time) int {
	var wg sync.WaitGroup
	for _, c := range cs {
		wg.Add(1)
		go func() { defer wg.Done(); c.load(ctx) }()
	}
	wg.Wait()

	var groups [][]finding
	var heads []string // heading line printed above groups[i], "" for none
	for _, c := range cs {
		groups = append(groups, c.checks(ctx, r))
		heads = append(heads, "")
	}
	fleets, alone := groupFleets(cs)
	for _, f := range fleets {
		groups = append(groups, fleetChecks(ctx, f, r, now))
		head := "Fleet: " + clusterNames(f) + " (hub and spokes, checked together)"
		if len(f) == 1 {
			head = "Fleet: " + clusterNames(f) + " (a spoke; its hub is not among the checked clusters)"
		}
		heads = append(heads, head)
	}
	if len(fleets) > 0 && len(alone) > 0 {
		fmt.Fprintf(w, "Standalone, checked on their own: %s\n\n", clusterNames(alone))
	}

	failed, warned := 0, 0
	for i, g := range groups {
		if len(g) == 0 {
			continue
		}
		if i > 0 {
			fmt.Fprintln(w)
		}
		if heads[i] != "" {
			fmt.Fprintln(w, heads[i])
		}
		for _, f := range g {
			fmt.Fprintln(w, f)
			switch f.mark {
			case fail:
				failed++
			case warn:
				warned++
			}
		}
	}
	fmt.Fprintln(w)
	switch {
	case failed == 0 && warned == 0:
		fmt.Fprintf(w, "All checks passed on %s.\n", clusterCount(len(cs)))
	default:
		fmt.Fprintf(w, "%d failed, %d to confirm, on %s.\n", failed, warned, clusterCount(len(cs)))
	}
	return failed
}

func clusterCount(n int) string {
	if n == 1 {
		return "1 cluster"
	}
	return fmt.Sprintf("%d clusters", n)
}

func init() {
	rootCmd.AddCommand(checkCmd)
}
