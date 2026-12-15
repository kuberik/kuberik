package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// appOptions are the inputs of `kuberik init app`.
type appOptions struct {
	Name       string
	Namespace  string
	Image      string // repository, without tag or digest
	Tags       string // "main" or "semver"
	Envs       []appEnv
	Helm       string // chart path in the Git repository
	Kustomize  string // manifests path in the Git repository
	GitURL     string
	Branch     string
	Project    string // owner/repo for GitHub deployments
	Var        string // substitute variable (kustomize)
	ValuesPath string // dotted values path (helm)
	OneCluster bool
}

// appEnv is one --env entry: a tier, optionally a site and a wave.
type appEnv struct {
	Tier string
	Site string
	Wave int
}

// dir is the overlay directory of the environment.
func (e appEnv) dir() string {
	if e.Site == "" {
		return e.Tier
	}
	return e.Tier + "-" + e.Site
}

// tiers are the environment names the 0.10 environment-controller accepts.
var tiers = []string{"dev", "development", "test", "qa", "staging", "stage", "preprod", "prod", "production"}

var (
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	sitePattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$`)
	semverTag   = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+`)
	githubURL   = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+?)(\.git)?/?$`)
)

const envPlaceholder = "{env}"

var appFlags struct {
	image, tags, helm, kustomize, gitURL, branch, project, variable, valuesPath, dir string
	envs                                                                             []string
	oneCluster, force                                                                bool
}

var initAppCmd = &cobra.Command{
	Use:   "app NAME --image REF",
	Short: "Write the Kuberik and Flux files that deploy one app",
	Long: `Write the files that deploy one app with Kuberik, ready to commit. Nothing
is applied to a cluster.

It writes a Namespace, an OCIReleaseSource that lists the image's tags, a
Rollout with a HealthCheck, and a GitRepository with the Flux object the
Rollout drives: a Kustomization whose ${APP_VERSION} substitute it sets
(--kustomize, the default), or a HelmRelease whose image.tag value it
sets (--helm).

With --env, the shared objects go into a kustomize component (pipeline/)
and each environment gets an overlay with its Environment. An --env entry
is a tier (dev, test, staging, prod or an alias), optionally with a site
and a wave: production:us-east-1:2. A path may contain {env}, replaced by
each overlay's tier.

CI must tag each build main-<short sha>-<commit unix time>, or a semantic
version with --tags semver (picked automatically when --image carries a
version tag).`,
	Example: `  kuberik init app hello-world --image ghcr.io/acme/hello-world
  kuberik init app hello-world --image ghcr.io/acme/hello-world --env staging,production
  kuberik init app hello-world --image ghcr.io/acme/hello-world:1.4.0 --helm ./charts/hello-world`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ns := ""
		if f := cmd.Flags().Lookup("namespace"); f != nil && f.Changed {
			ns = namespace
		}
		opts, err := newAppOptions(args[0], ns)
		if err != nil {
			return err
		}
		files, err := renderApp(opts)
		if err != nil {
			return err
		}
		written, err := writeFiles(appFlags.dir, files, appFlags.force)
		if err != nil {
			return err
		}
		return printNextSteps(cmd.OutOrStdout(), opts, appFlags.dir, written)
	},
}

func init() {
	f := initAppCmd.Flags()
	f.StringVar(&appFlags.image, "image", "", "Image CI pushes, e.g. ghcr.io/acme/hello-world (required)")
	f.StringVar(&appFlags.tags, "tags", "", `Tag scheme CI publishes: "main" (main-<sha>-<timestamp>) or "semver" (default: from the --image tag, else main)`)
	f.StringSliceVar(&appFlags.envs, "env", nil, "Environments, earliest first: tier[:site[:wave]], e.g. staging,production")
	f.StringVar(&appFlags.helm, "helm", "", "Deploy the Helm chart at this path in the Git repository")
	f.StringVar(&appFlags.kustomize, "kustomize", "", `Deploy the kustomize directory at this path in the Git repository (default "./deploy", or "./deploy/{env}" with --env)`)
	f.StringVar(&appFlags.gitURL, "git-url", "", "Git repository Flux reads the manifests from (default: derived from a ghcr.io image)")
	f.StringVar(&appFlags.branch, "branch", "", `Branch Flux reads (default: the default branch of the Git repository in the current directory, else "main")`)
	f.StringVar(&appFlags.project, "repo", "", "GitHub owner/repo the Environments report deployments to (default: from --git-url)")
	f.StringVar(&appFlags.variable, "var", "APP_VERSION", "Kustomization substitute variable the Rollout sets")
	f.StringVar(&appFlags.valuesPath, "values-path", "image.tag", "HelmRelease value the Rollout sets")
	f.BoolVar(&appFlags.oneCluster, "one-cluster", false, "Run every environment on one cluster, each in its own namespace")
	f.StringVar(&appFlags.dir, "dir", "kuberik", "Directory to write the files to")
	f.BoolVar(&appFlags.force, "force", false, "Overwrite files that already exist")
	_ = initAppCmd.MarkFlagRequired("image")
	initAppCmd.MarkFlagsMutuallyExclusive("helm", "kustomize")
	initCmd.AddCommand(initAppCmd)
}

// newAppOptions validates the flags and fills in derived defaults.
func newAppOptions(name, ns string) (appOptions, error) {
	o := appOptions{
		Name:       name,
		Namespace:  ns,
		Helm:       appFlags.helm,
		Kustomize:  appFlags.kustomize,
		GitURL:     appFlags.gitURL,
		Branch:     appFlags.branch,
		Project:    appFlags.project,
		Var:        appFlags.variable,
		ValuesPath: appFlags.valuesPath,
		OneCluster: appFlags.oneCluster,
	}
	if !dnsLabel.MatchString(name) || len(name) > 63 {
		return o, fmt.Errorf("app name %q must be a DNS label: lowercase letters, digits and '-'", name)
	}
	if o.Namespace == "" {
		o.Namespace = name
	}
	image, tag := splitImage(appFlags.image)
	if image == "" || strings.Contains(image, "://") {
		return o, fmt.Errorf("--image %q must be an image repository such as ghcr.io/acme/hello-world", appFlags.image)
	}
	o.Image = image
	switch appFlags.tags {
	case "main", "semver":
		o.Tags = appFlags.tags
	case "":
		o.Tags = "main"
		if semverTag.MatchString(tag) {
			o.Tags = "semver"
		}
	case "sha":
		return o, errors.New(`--tags sha: plain sha-<short> tags carry no order, so no OCIReleaseSource policy can tell which build is newest; tag main-{{sha}}-{{commit_date 'X'}} instead (--tags main)`)
	default:
		return o, fmt.Errorf(`--tags must be "main" or "semver", not %q`, appFlags.tags)
	}
	for _, raw := range appFlags.envs {
		e, err := parseEnv(raw)
		if err != nil {
			return o, err
		}
		for _, prev := range o.Envs {
			if prev.dir() == e.dir() {
				return o, fmt.Errorf("--env %q is listed twice", raw)
			}
		}
		o.Envs = append(o.Envs, e)
	}
	if o.Branch == "" {
		o.Branch = detectBranch()
	}
	if o.Helm == "" && o.Kustomize == "" {
		o.Kustomize = "./deploy"
		if len(o.Envs) > 0 {
			o.Kustomize = "./deploy/" + envPlaceholder
		}
	}
	if o.GitURL == "" {
		if !strings.HasPrefix(image, "ghcr.io/") || strings.Count(image, "/") < 2 {
			return o, errors.New("--git-url is required when --image is not a ghcr.io/<owner>/<repo> image")
		}
		parts := strings.SplitN(strings.TrimPrefix(image, "ghcr.io/"), "/", 3)
		o.GitURL = "https://github.com/" + parts[0] + "/" + parts[1]
	}
	if o.Project == "" && len(o.Envs) > 0 {
		m := githubURL.FindStringSubmatch(o.GitURL)
		if m == nil {
			return o, errors.New("--repo owner/repo is required with --env when --git-url is not a https://github.com repository")
		}
		o.Project = m[1]
	}
	if o.OneCluster && len(o.Envs) == 0 {
		return o, errors.New("--one-cluster needs --env")
	}
	return o, nil
}

// detectBranch returns the default branch of the Git repository in the
// current directory: origin's HEAD (read locally, else asked from the remote),
// else the checked-out branch, else "main".
func detectBranch() string {
	if out, err := gitOutput("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b := strings.TrimPrefix(out, "origin/"); b != "" {
			return b
		}
	}
	if out, err := gitOutput("ls-remote", "--symref", "origin", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if b, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
				if b, _, _ = strings.Cut(b, "\t"); b != "" {
					return b
				}
			}
		}
	}
	if out, err := gitOutput("symbolic-ref", "--short", "HEAD"); err == nil && out != "" {
		return out
	}
	return "main"
}

// gitOutput runs git in the current directory without prompting or waiting
// long, and returns its trimmed stdout.
func gitOutput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// splitImage drops a tag or digest from an image reference and returns the tag.
func splitImage(ref string) (image, tag string) {
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

func parseEnv(raw string) (appEnv, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) > 3 {
		return appEnv{}, fmt.Errorf("--env %q must be tier[:site[:wave]]", raw)
	}
	e := appEnv{Tier: parts[0]}
	known := false
	for _, t := range tiers {
		known = known || t == e.Tier
	}
	if !known {
		return e, fmt.Errorf("--env %q: tier must be one of %s", raw, strings.Join(tiers, ", "))
	}
	if len(parts) > 1 {
		e.Site = parts[1]
		if !sitePattern.MatchString(e.Site) || len(e.Site) > 63 {
			return e, fmt.Errorf("--env %q: site must be letters, digits, '.', '_' or '-'", raw)
		}
	}
	if len(parts) > 2 {
		w, err := strconv.Atoi(parts[2])
		if err != nil || w < 1 {
			return e, fmt.Errorf("--env %q: wave must be a number from 1", raw)
		}
		e.Wave = w
	}
	return e, nil
}

// renderApp returns the files to write, keyed by path relative to --dir.
func renderApp(o appOptions) (map[string]string, error) {
	files := map[string]string{}
	base := ""
	if len(o.Envs) > 0 {
		base = "pipeline/"
	}
	files[base+"namespace.yaml"] = renderNamespace(o)
	files[base+"ocireleasesource.yaml"] = renderOCIReleaseSource(o)
	files[base+"rollout.yaml"] = renderRollout(o)
	firstTier := ""
	if len(o.Envs) > 0 {
		firstTier = o.Envs[0].Tier
	}
	files[base+"flux.yaml"] = renderFlux(o, firstTier)
	resources := "resources:\n  - namespace.yaml\n  - ocireleasesource.yaml\n  - rollout.yaml\n  - flux.yaml\n"
	if len(o.Envs) == 0 {
		files["kustomization.yaml"] = "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n" + resources
		return files, nil
	}
	files["pipeline/kustomization.yaml"] = "# Objects every environment shares; each overlay sets what differs.\napiVersion: kustomize.config.k8s.io/v1alpha1\nkind: Component\n" + resources
	for _, e := range o.Envs {
		files[e.dir()+"/kustomization.yaml"] = renderOverlay(o, e)
		files[e.dir()+"/environment.yaml"] = renderEnvironment(o, e)
	}
	return files, nil
}

func renderNamespace(o appOptions) string {
	return fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n", o.Namespace)
}

func meta(kind, apiVersion, name, ns string) string {
	return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata:\n  name: %s\n  namespace: %s\n", apiVersion, kind, name, ns)
}

func renderOCIReleaseSource(o appOptions) string {
	var b strings.Builder
	if o.Tags == "semver" {
		b.WriteString("# Lists the image's tags; CI tags each release with its version (1.4.0).\n")
	} else {
		b.WriteString("# Lists the image's tags; CI tags each build main-<short sha>-<commit unix time>.\n")
	}
	b.WriteString(meta("OCIReleaseSource", "kuberik.com/v1alpha1", o.Name, o.Namespace))
	fmt.Fprintf(&b, "spec:\n  image: %s\n", o.Image)
	if o.Tags == "semver" {
		b.WriteString("  policy:\n    semver:\n      range: \">=0.0.0\"  # stable versions only\n")
	} else {
		b.WriteString("  filterTags:\n    pattern: '^main-[a-f0-9]+-(?P<ts>[0-9]+)$'\n    extract: '$ts'\n")
		b.WriteString("  policy:\n    numerical:\n      order: asc  # highest timestamp wins\n")
	}
	return b.String()
}

func renderRollout(o appOptions) string {
	class, annotation := "kustomization", "healthcheck.kuberik.com/kustomization"
	if o.Helm != "" {
		class, annotation = "helmrelease", "healthcheck.kuberik.com/helmrelease"
	}
	var b strings.Builder
	b.WriteString("# A deploy succeeds once Flux applied it and it stayed healthy for bakeTime.\n")
	b.WriteString(meta("HealthCheck", "kuberik.com/v1alpha1", o.Name, o.Namespace))
	fmt.Fprintf(&b, "  labels:\n    app: %s\n  annotations:\n    %s: %q\nspec:\n  class: %s\n---\n", o.Name, annotation, o.Name, class)
	b.WriteString(meta("Rollout", "kuberik.com/v1alpha1", o.Name, o.Namespace))
	fmt.Fprintf(&b, "spec:\n  releaseSourceRef:\n    kind: OCIReleaseSource\n    name: %s\n  bakeTime: 5m\n  deployTimeout: 10m\n", o.Name)
	fmt.Fprintf(&b, "  healthCheckSelector:\n    selector:\n      matchLabels:\n        app: %s\n", o.Name)
	return b.String()
}

// renderFlux renders the GitRepository and the Flux object the Rollout
// drives. tier replaces {env} in the path.
func renderFlux(o appOptions, tier string) string {
	var b strings.Builder
	perEnv := ""
	if strings.Contains(fluxPath(o, ""), envPlaceholder) {
		perEnv = "  # each overlay sets this"
	}
	b.WriteString(meta("GitRepository", "source.toolkit.fluxcd.io/v1", o.Name, o.Namespace))
	fmt.Fprintf(&b, "spec:\n  interval: 1m\n  url: %s\n  ref:\n    branch: %s\n---\n", o.GitURL, o.Branch)
	path := fluxPath(o, tier)
	if o.Helm != "" {
		b.WriteString("# The Rollout writes each release's tag to spec.values." + o.ValuesPath + ".\n")
		b.WriteString(meta("HelmRelease", "helm.toolkit.fluxcd.io/v2", o.Name, o.Namespace))
		fmt.Fprintf(&b, "  annotations:\n    rollout.kuberik.com/values.%s.from: %q\n", o.ValuesPath, o.Name)
		fmt.Fprintf(&b, "spec:\n  interval: 10m\n  chart:\n    spec:\n      chart: %s%s\n      sourceRef:\n        kind: GitRepository\n        name: %s\n", path, perEnv, o.Name)
		if o.ValuesPath == "image.tag" {
			fmt.Fprintf(&b, "  values:\n    image:\n      repository: %s  # no tag: the Rollout owns it\n", o.Image)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "# The Rollout writes each release's tag to ${%s}; use it in the image\n# under %s: %s:${%s}\n", o.Var, fluxPath(o, ""), o.Image, o.Var)
	b.WriteString(meta("Kustomization", "kustomize.toolkit.fluxcd.io/v1", o.Name, o.Namespace))
	fmt.Fprintf(&b, "  annotations:\n    rollout.kuberik.com/substitute.%s.from: %q\n", o.Var, o.Name)
	fmt.Fprintf(&b, "spec:\n  interval: 10m\n  path: %s%s\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: %s\n  targetNamespace: %s\n", path, perEnv, o.Name, o.Namespace)
	return b.String()
}

func fluxPath(o appOptions, tier string) string {
	p := o.Kustomize
	if o.Helm != "" {
		p = o.Helm
	}
	if tier != "" {
		p = strings.ReplaceAll(p, envPlaceholder, tier)
	}
	return p
}

func renderOverlay(o appOptions, e appEnv) string {
	var b strings.Builder
	b.WriteString("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n")
	ns := o.Namespace
	if o.OneCluster {
		ns = o.Namespace + "-" + e.dir()
		fmt.Fprintf(&b, "namespace: %s\n", ns)
	}
	b.WriteString("components:\n  - ../pipeline\nresources:\n  - environment.yaml\n")
	kind := "Kustomization"
	if o.Helm != "" {
		kind = "HelmRelease"
	}
	var ops []string
	if strings.Contains(fluxPath(o, ""), envPlaceholder) {
		field := "/spec/path"
		if o.Helm != "" {
			field = "/spec/chart/spec/chart"
		}
		ops = append(ops, replaceOp(field, fluxPath(o, e.Tier)))
	}
	if o.OneCluster && o.Helm == "" {
		ops = append(ops, replaceOp("/spec/targetNamespace", ns))
	}
	if len(ops) > 0 {
		fmt.Fprintf(&b, "patches:\n  - target:\n      kind: %s\n    patch: |-\n%s", kind, strings.Join(ops, ""))
	}
	return b.String()
}

func replaceOp(path, value string) string {
	return fmt.Sprintf("      - op: replace\n        path: %s\n        value: %s\n", path, value)
}

func renderEnvironment(o appOptions, e appEnv) string {
	var b strings.Builder
	b.WriteString("# Gates the Rollout on earlier tiers and records each deploy as a GitHub\n# deployment; reads the token from the github-token Secret.\n")
	b.WriteString(meta("Environment", "environments.kuberik.com/v1alpha1", o.Name+"-"+e.Tier, o.Namespace))
	fmt.Fprintf(&b, "spec:\n  rolloutRef:\n    name: %s\n  name: %s  # same in every environment\n  environment: %s\n", o.Name, o.Name, e.Tier)
	if e.Site != "" {
		fmt.Fprintf(&b, "  site: %s\n", e.Site)
	}
	if e.Wave > 0 {
		fmt.Fprintf(&b, "  wave: %d\n", e.Wave)
	}
	fmt.Fprintf(&b, "  backend:\n    type: github\n    project: %s\n", o.Project)
	return b.String()
}

// writeFiles writes files under dir and returns their paths, sorted. It
// refuses to overwrite an existing file unless force is set, and then
// writes nothing.
func writeFiles(dir string, files map[string]string, force bool) ([]string, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if !force {
		for _, p := range paths {
			full := filepath.Join(dir, p)
			if _, err := os.Stat(full); err == nil {
				return nil, fmt.Errorf("%s already exists; pass --force to overwrite", full)
			}
		}
	}
	written := make([]string, 0, len(paths))
	for _, p := range paths {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(full, []byte(files[p]), 0o644); err != nil {
			return written, err
		}
		written = append(written, full)
	}
	return written, nil
}

func printNextSteps(w io.Writer, o appOptions, dir string, written []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Wrote %d files:\n", len(written))
	for _, p := range written {
		fmt.Fprintf(&b, "  %s\n", p)
	}
	fmt.Fprintln(&b, "\nNext steps:")
	fmt.Fprintf(&b, "  1. Commit and push them: git add %s && git commit -m \"deploy %s with kuberik\" && git push\n", dir, o.Name)
	if len(o.Envs) == 0 {
		fmt.Fprintf(&b, "  2. Apply them, or point a Flux Kustomization at %s: kubectl apply -k %s\n", dir, dir)
	} else {
		where := "in that environment's cluster"
		if o.OneCluster {
			where = "on the cluster"
		}
		fmt.Fprintf(&b, "  2. Apply each overlay %s, earliest tier first: kubectl apply -k %s\n", where, filepath.Join(dir, o.Envs[0].dir()))
		fmt.Fprintf(&b, "     Each namespace needs a github-token Secret (key token) that can write deployments to %s.\n", o.Project)
		fmt.Fprintln(&b, "     Environments need the environment-controller: install the chart with integrations.environment.enabled=true.")
	}
	if o.Tags == "semver" {
		fmt.Fprintf(&b, "  3. CI pushes %s tagged with a version, e.g. 1.4.0\n", o.Image)
		fmt.Fprintln(&b, "     (docker/metadata-action: type=semver,pattern={{version}}).")
	} else {
		fmt.Fprintf(&b, "  3. CI pushes %s tagged main-<short sha>-<commit unix time>\n", o.Image)
		fmt.Fprintln(&b, "     (docker/metadata-action: type=raw,value=main-{{sha}}-{{commit_date 'X'}}).")
	}
	fmt.Fprintln(&b, "     The image needs org.opencontainers.image.revision (the commit SHA) and .source. The labels")
	fmt.Fprintln(&b, "     docker/metadata-action sets are enough; index annotations work too.")
	fmt.Fprintln(&b, "     see https://kuberik.com/docs/releases/publish/")
	if o.Helm != "" {
		fmt.Fprintf(&b, "  4. Leave %s out of the HelmRelease and keep its first-install default in the chart's values.yaml.\n", o.ValuesPath)
	} else {
		fmt.Fprintf(&b, "  4. Reference the tag in %s: image: %s:${%s}\n", fluxPath(o, ""), o.Image, o.Var)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
