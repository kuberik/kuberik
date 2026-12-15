package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// mark is the first character of a check line.
type mark rune

const (
	pass mark = '✓'
	fail mark = '✗'
	// warn is a check that could not be confirmed without writing.
	warn mark = '!'
)

// finding is one line of `kuberik check` output.
type finding struct {
	mark  mark
	scope string
	msg   string
	fix   string
}

func (f finding) String() string {
	s := fmt.Sprintf("%c %s: %s", f.mark, f.scope, f.msg)
	if f.fix != "" {
		s += ". Fix: " + f.fix
	}
	return s
}

const (
	rolloutAnnotation = "rollout.kuberik.com/rollout"
	defaultTokenName  = "github-token"
	clusterInfoName   = "kuberik-cluster-info"
)

// requiredCRDs must exist on every cluster running kuberik.
var requiredCRDs = []string{
	"rollouts.kuberik.com",
	"rolloutgates.kuberik.com",
	"healthchecks.kuberik.com",
	"ocireleasesources.kuberik.com",
	"httpreleasesources.kuberik.com",
	"releaseslices.kuberik.com",
}

// sourceKinds lists the release source kinds: the two current ones and the
// deprecated ReleaseSource, which is read only to warn about it.
var sourceKinds = []struct{ kind, resource string }{
	{kindOCI, "ocireleasesources.kuberik.com"},
	{kindHTTP, "httpreleasesources.kuberik.com"},
	{kindLegacy, "releasesources.kuberik.com"},
}

const (
	kindOCI    = "OCIReleaseSource"
	kindHTTP   = "HTTPReleaseSource"
	kindLegacy = "ReleaseSource"
)

// requiredControllers must run; the others are checked when installed.
var requiredControllers = []string{"rollout-controller", "release-controller"}

var optionalControllers = []string{"environment-controller", "datadog-controller", "openkruise-controller", "prometheus-controller"}

// admissionPolicies keep approvals honest (see rollout-controller config/admission).
var admissionPolicies = []string{"kuberik-approval-gate-guard", "kuberik-rolloutapproval-by"}

// fluxTargetKinds are the Flux objects a Rollout writes to.
var fluxTargetKinds = []struct{ resource, kind string }{
	{"ocirepositories.source.toolkit.fluxcd.io", "OCIRepository"},
	{"kustomizations.kustomize.toolkit.fluxcd.io", "Kustomization"},
	{"helmreleases.helm.toolkit.fluxcd.io", "HelmRelease"},
}

// fluxTarget is a Flux object and the Rollouts its annotations name.
type fluxTarget struct {
	kind     string
	meta     objectMeta
	rollouts []string
}

// cluster is everything check read from one kube context.
type cluster struct {
	context string
	k       kube

	err         error // set when the cluster could not be read at all
	deployments []deployment
	crds        map[string]bool
	policies    map[string]bool
	bindings    map[string]bool
	info        map[string]string // kuberik-cluster-info, nil when absent
	sources     []releaseSource
	rollouts    []rollout
	targets     []fluxTarget
	envs        []environment
	release     *helmRelease // the installed kuberik chart, nil when not found
}

// name is the cluster's kuberik name (kuberik-cluster-info name), else the
// context name.
func (c *cluster) name() string {
	if n := c.info["name"]; n != "" {
		return n
	}
	return c.context
}

// kubectl formats a fix command that targets this cluster, so it does the
// right thing whatever the current context is. The flag is explicit even when
// the context is the current one.
func (c *cluster) kubectl(format string, a ...any) string {
	cmd := "kubectl"
	if c.context != "" {
		cmd += " --context " + c.context
	}
	return cmd + " " + fmt.Sprintf(format, a...)
}

func (c *cluster) hasDashboard() bool { return c.dashboard() != nil }

func (c *cluster) dashboard() *deployment {
	for i, d := range c.deployments {
		if d.Metadata.Labels["app"] == "rollout-dashboard" || d.Metadata.Labels["app.kubernetes.io/name"] == "rollout-dashboard" {
			return &c.deployments[i]
		}
	}
	return nil
}

func (c *cluster) controller(name string) *deployment {
	for i, d := range c.deployments {
		if d.Metadata.Labels["app.kubernetes.io/name"] == name {
			return &c.deployments[i]
		}
	}
	return nil
}

// load reads the cluster. Missing optional kinds read as empty.
func (c *cluster) load(ctx context.Context) {
	var deps list[deployment]
	if err := c.k.get(ctx, &deps, "deployments", "-A"); err != nil {
		c.err = err
		return
	}
	c.deployments = deps.Items

	var crds list[named]
	if err := c.k.get(ctx, &crds, "customresourcedefinitions"); err != nil {
		c.err = err
		return
	}
	c.crds = map[string]bool{}
	for _, d := range crds.Items {
		c.crds[d.Metadata.Name] = true
	}

	c.policies = c.names(ctx, "validatingadmissionpolicies")
	c.bindings = c.names(ctx, "validatingadmissionpolicybindings")

	ns := "kuberik-system"
	if rc := c.controller("rollout-controller"); rc != nil {
		ns = rc.Metadata.Namespace
	}
	var cm configMap
	if err := c.k.get(ctx, &cm, "configmap", clusterInfoName, "-n", ns); err == nil {
		c.info = cm.Data
	}

	for _, kc := range sourceKinds {
		var srcs list[releaseSource]
		_ = getOptional(ctx, c.k, &srcs, kc.resource, "-A")
		for _, rs := range srcs.Items {
			rs.Kind = kc.kind
			c.sources = append(c.sources, rs)
		}
	}
	var ros list[rollout]
	_ = getOptional(ctx, c.k, &ros, "rollouts.kuberik.com", "-A")
	c.rollouts = ros.Items
	var envs list[environment]
	_ = getOptional(ctx, c.k, &envs, "environments.environments.kuberik.com", "-A")
	c.envs = envs.Items
	if len(c.envs) > 0 && c.controller("environment-controller") == nil {
		c.release = findKuberikRelease(ctx, c.k)
	}

	for _, fk := range fluxTargetKinds {
		var objs list[named]
		_ = getOptional(ctx, c.k, &objs, fk.resource, "-A")
		for _, o := range objs.Items {
			if refs := rolloutRefs(o.Metadata.Annotations); len(refs) > 0 {
				c.targets = append(c.targets, fluxTarget{kind: fk.kind, meta: o.Metadata, rollouts: refs})
			}
		}
	}
}

func (c *cluster) names(ctx context.Context, resource string) map[string]bool {
	var l list[named]
	_ = getOptional(ctx, c.k, &l, resource)
	out := map[string]bool{}
	for _, o := range l.Items {
		out[o.Metadata.Name] = true
	}
	return out
}

// getOptional is kube.get where an unserved kind is an empty list.
func getOptional(ctx context.Context, k kube, out any, args ...string) error {
	if err := k.get(ctx, out, args...); err != nil && !errors.Is(err, errNoKind) {
		return err
	}
	return nil
}

// rolloutRefs returns the Rollout names a Flux object's annotations name:
// rollout.kuberik.com/rollout and every rollout.kuberik.com/<...>.from.
func rolloutRefs(annotations map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for k, v := range annotations {
		if v == "" || !strings.HasPrefix(k, "rollout.kuberik.com/") {
			continue
		}
		if k == rolloutAnnotation || strings.HasSuffix(k, ".from") {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Strings(out)
	return out
}

// checks runs every per-cluster check.
func (c *cluster) checks(ctx context.Context, r remotes) []finding {
	scope := c.name()
	if c.err != nil {
		return []finding{{fail, scope, fmt.Sprintf("cannot read cluster (%v)", c.err), "check the kube context and your access"}}
	}
	var out []finding
	out = append(out, c.checkFlux()...)
	out = append(out, c.checkInstall()...)
	out = append(out, c.checkSources(ctx, r)...)
	out = append(out, c.checkRollouts()...)
	out = append(out, c.checkEnvironmentController()...)
	out = append(out, c.checkEnvironmentTokens(ctx, r)...)
	return out
}

// checkEnvironmentController fails when Environments exist but nothing
// reconciles them: the chart installs the Environment CRD either way, so
// they apply cleanly and then gate nothing and post no GitHub deployments.
func (c *cluster) checkEnvironmentController() []finding {
	if len(c.envs) == 0 || c.controller("environment-controller") != nil {
		return nil
	}
	return []finding{{fail, c.name(),
		fmt.Sprintf("%d Environments, but environment-controller is not installed, so they gate nothing and post no GitHub deployments", len(c.envs)),
		c.release.upgradeCommand(c.context, "integrations.environment.enabled=true")}}
}

var imageTag = regexp.MustCompile(`:v?(\d+)\.(\d+)\.(\d+)`)

// fluxVersion derives the Flux minor release from source-controller's image:
// Flux 2.N ships source-controller v1.N.
func (c *cluster) fluxVersion() (minor int, image string, found bool) {
	for _, d := range c.deployments {
		img := d.image()
		if !strings.Contains(img, "fluxcd/source-controller") {
			continue
		}
		m := imageTag.FindStringSubmatch(strings.SplitN(img, "@", 2)[0])
		if m == nil || m[1] != "1" {
			return -1, img, true
		}
		n, _ := strconv.Atoi(m[2])
		return n, img, true
	}
	return 0, "", false
}

func (c *cluster) usesHelmRelease() bool {
	for _, t := range c.targets {
		if t.kind == "HelmRelease" {
			return true
		}
	}
	return false
}

func (c *cluster) checkFlux() []finding {
	scope := c.name()
	minor, img, found := c.fluxVersion()
	switch {
	case !found:
		return []finding{{fail, scope, "Flux is not installed", "install Flux 2.6 or later (flux install)"}}
	case minor < 0:
		return []finding{{warn, scope, fmt.Sprintf("Flux installed, version unknown (%s)", img), "make sure it is Flux 2.6 or later"}}
	case minor < 6:
		return []finding{{fail, scope, fmt.Sprintf("Flux 2.%d is too old for kuberik", minor), "upgrade Flux to 2.6 or later"}}
	case minor < 8 && c.usesHelmRelease():
		return []finding{{fail, scope, fmt.Sprintf("Flux 2.%d is too old for HelmReleases driven by a Rollout", minor), "upgrade Flux to 2.8 or later"}}
	}
	return []finding{{pass, scope, fmt.Sprintf("Flux 2.%d installed", minor), ""}}
}

func (c *cluster) checkInstall() []finding {
	scope := c.name()
	var out []finding
	var missing []string
	for _, n := range requiredCRDs {
		if !c.crds[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		out = append(out, finding{fail, scope, "missing CRDs " + strings.Join(missing, ", "), "install or upgrade the kuberik chart"})
	} else {
		out = append(out, finding{pass, scope, "kuberik CRDs installed", ""})
	}

	var running []string
	for _, n := range requiredControllers {
		d := c.controller(n)
		switch {
		case d == nil:
			out = append(out, finding{fail, scope, n + " is not installed", "install or upgrade the kuberik chart"})
		case !d.ready():
			out = append(out, finding{fail, scope, n + " is not ready", c.kubectl("-n %s describe deployment %s", d.Metadata.Namespace, d.Metadata.Name)})
		default:
			running = append(running, n)
		}
	}
	for _, n := range append(append([]string{}, optionalControllers...), "rollout-dashboard") {
		d := c.controller(n)
		if n == "rollout-dashboard" {
			d = c.dashboard()
		}
		switch {
		case d == nil:
		case !d.ready():
			out = append(out, finding{fail, scope, n + " is not ready", c.kubectl("-n %s describe deployment %s", d.Metadata.Namespace, d.Metadata.Name)})
		default:
			running = append(running, n)
		}
	}
	if len(running) > 0 {
		out = append(out, finding{pass, scope, "running " + strings.Join(running, ", "), ""})
	}

	missing = nil
	for _, n := range admissionPolicies {
		if !c.policies[n] || !c.bindings[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		out = append(out, finding{fail, scope, "admission policy " + strings.Join(missing, ", ") + " missing, so approvals can be bypassed", "install the kuberik chart on Kubernetes 1.30 or later"})
	} else {
		out = append(out, finding{pass, scope, "approval admission policies installed", ""})
	}
	return out
}

// sourceImage returns the image and tag filter an OCI source reads,
// following imagePolicyRef. The deprecated ReleaseSource nests these fields
// under spec.oci.
func (c *cluster) sourceImage(ctx context.Context, rs releaseSource) (image string, filter *tagFilter, err error) {
	image, filter, ref := rs.Spec.Image, rs.Spec.FilterTags, rs.Spec.ImagePolicyRef
	if rs.Kind == kindHTTP {
		return "", nil, errors.New("an HTTP source has no image")
	}
	if rs.Kind == kindLegacy {
		if rs.Spec.OCI == nil {
			return "", nil, errors.New("no spec.oci")
		}
		image, filter, ref = rs.Spec.OCI.Image, rs.Spec.OCI.FilterTags, rs.Spec.OCI.ImagePolicyRef
	}
	if ref == nil {
		return image, filter, nil
	}
	ns := rs.Metadata.Namespace
	var pol imagePolicy
	if err := c.k.get(ctx, &pol, "imagepolicies.image.toolkit.fluxcd.io", ref.Name, "-n", ns); err != nil {
		return "", nil, fmt.Errorf("ImagePolicy %s: %w", ref.Name, err)
	}
	var repo imageRepository
	if err := c.k.get(ctx, &repo, "imagerepositories.image.toolkit.fluxcd.io", pol.Spec.ImageRepositoryRef.Name, "-n", ns); err != nil {
		return "", nil, fmt.Errorf("ImageRepository %s: %w", pol.Spec.ImageRepositoryRef.Name, err)
	}
	return repo.Spec.Image, pol.Spec.FilterTags, nil
}

// rolloutImage returns the image of the release source a Rollout reads. A
// Rollout without a kind reads an OCIReleaseSource.
func (c *cluster) rolloutImage(ctx context.Context, ns, name string) string {
	for _, ro := range c.rollouts {
		if ro.Metadata.Namespace != ns || ro.Metadata.Name != name || ro.Spec.ReleaseSourceRef == nil {
			continue
		}
		kind := ro.Spec.ReleaseSourceRef.Kind
		if kind == "" {
			kind = kindOCI
		}
		for _, rs := range c.sources {
			if rs.Kind == kind && rs.Metadata.Namespace == ns && rs.Metadata.Name == ro.Spec.ReleaseSourceRef.Name {
				img, _, _ := c.sourceImage(ctx, rs)
				return img
			}
		}
	}
	return ""
}

func (c *cluster) checkSources(ctx context.Context, r remotes) []finding {
	scope := c.name()
	var out []finding
	good := 0
	for _, rs := range c.sources {
		what := rs.Kind + " " + rs.Metadata.key()
		if rs.Kind == kindLegacy {
			// Still reconciled for one release, then removed with its CRD.
			out = append(out, finding{warn, scope, what + " is deprecated",
				"rename it to OCIReleaseSource (fields move out of spec.oci) before upgrading past kuberik 0.10; see docs/upgrade.md"})
		}
		if rs.Status.Newest == nil {
			out = append(out, c.whyNoRelease(ctx, r, rs, what))
			continue
		}
		if rs.Status.Newest.Revision == "" {
			out = append(out, finding{fail, scope,
				fmt.Sprintf("%s: newest release %s has no revision, so GitHub deployments and waves skip it", what, rs.Status.Newest.Tag),
				"set org.opencontainers.image.revision to the commit SHA on the image, as a label or an index annotation"})
			continue
		}
		good++
	}
	if good > 0 {
		out = append(out, finding{pass, scope, fmt.Sprintf("%d release sources found a release with a revision", good), ""})
	}
	return out
}

func (c *cluster) whyNoRelease(ctx context.Context, r remotes, rs releaseSource, what string) finding {
	scope := c.name()
	if rs.Kind == kindHTTP {
		return finding{fail, scope, what + " found no release", "check its Ready condition and spec.releases (" + c.kubectl("-n %s describe httpreleasesource %s", rs.Metadata.Namespace, rs.Metadata.Name) + ")"}
	}
	if cond := findCondition(rs.Status.Conditions, "SourceReachable"); cond != nil && cond.Status == "False" {
		return finding{fail, scope, fmt.Sprintf("%s found no release: registry unreachable (%s)", what, cond.Message), "check spec.image and spec.secretRef"}
	}
	if rs.Status.LastSyncTime == "" {
		// The controller sets lastSyncTime after its first successful scan, and
		// SourceReachable=False after a failed one: neither means no scan yet.
		return finding{warn, scope, what + " not scanned yet", "run kuberik check again in a minute"}
	}
	image, filter, err := c.sourceImage(ctx, rs)
	if err != nil {
		return finding{fail, scope, fmt.Sprintf("%s found no release (%v)", what, err), "fix the referenced object"}
	}
	tags, err := r.tags(ctx, image)
	if err != nil {
		return finding{fail, scope, fmt.Sprintf("%s found no release; listing %s from here failed too (%v)", what, image, err), "check the image name and registry credentials"}
	}
	if len(tags) == 0 {
		return finding{fail, scope, fmt.Sprintf("%s found no release: %s has no tags", what, image), "push a tagged image"}
	}
	sort.Strings(tags)
	sample := tags
	if len(sample) > 3 {
		sample = sample[len(sample)-3:]
	}
	if filter != nil && filter.Pattern != "" {
		re, err := regexp.Compile(filter.Pattern)
		if err != nil {
			return finding{fail, scope, fmt.Sprintf("%s: filterTags.pattern %q does not compile (%v)", what, filter.Pattern, err), "fix the pattern"}
		}
		matched := 0
		for _, t := range tags {
			if re.MatchString(t) {
				matched++
			}
		}
		if matched == 0 {
			return finding{fail, scope,
				fmt.Sprintf("%s found no release: none of %d tags match %q (latest: %s)", what, len(tags), filter.Pattern, strings.Join(sample, ", ")),
				"change filterTags.pattern or push a tag that matches"}
		}
		return finding{fail, scope,
			fmt.Sprintf("%s found no release: %d of %d tags match %q but none fit the policy", what, matched, len(tags), filter.Pattern),
			"check spec policy and filterTags.extract (" + c.kubectl("-n %s describe %s %s", rs.Metadata.Namespace, strings.ToLower(rs.Kind), rs.Metadata.Name) + ")"}
	}
	return finding{fail, scope,
		fmt.Sprintf("%s found no release: %d tags but none fit the policy (latest: %s)", what, len(tags), strings.Join(sample, ", ")),
		"add filterTags.pattern or change the policy so your tags order"}
}

func (c *cluster) checkRollouts() []finding {
	scope := c.name()
	byRollout := map[string][]fluxTarget{}
	for _, t := range c.targets {
		for _, n := range t.rollouts {
			k := t.meta.Namespace + "/" + n
			byRollout[k] = append(byRollout[k], t)
		}
	}
	exists := map[string]bool{}
	var out []finding
	good := 0
	for _, ro := range c.rollouts {
		k := ro.Metadata.key()
		exists[k] = true
		if len(byRollout[k]) == 0 {
			out = append(out, finding{fail, scope,
				fmt.Sprintf("Rollout %s drives no Flux object in namespace %s", k, ro.Metadata.Namespace),
				fmt.Sprintf("annotate its OCIRepository (%s: %s), Kustomization (rollout.kuberik.com/substitute.<VAR>.from: %s) or HelmRelease (rollout.kuberik.com/chart-version.from: %s) in that namespace", rolloutAnnotation, ro.Metadata.Name, ro.Metadata.Name, ro.Metadata.Name)})
			continue
		}
		good++
	}
	for _, t := range c.targets {
		for _, n := range t.rollouts {
			if !exists[t.meta.Namespace+"/"+n] {
				out = append(out, finding{fail, scope,
					fmt.Sprintf("%s %s names Rollout %s, which is not in namespace %s", t.kind, t.meta.key(), n, t.meta.Namespace),
					"create the Rollout in that namespace or fix the annotation"})
			}
		}
	}
	if good > 0 {
		out = append(out, finding{pass, scope, fmt.Sprintf("%d Rollouts each drive an annotated Flux object", good), ""})
	}
	return out
}

// site returns the site an Environment registers as.
func (c *cluster) site(e environment) string {
	if e.Spec.Site != "" {
		return e.Spec.Site
	}
	if s := c.info["site"]; s != "" {
		return s
	}
	return "default"
}

// posted reports whether the backend already shows a deployment from this
// Environment's site, which proves its token can write deployments.
func (c *cluster) posted(e environment) bool {
	if e.Status.Wave == nil {
		return false
	}
	for _, m := range e.Status.Wave.Members {
		if m.Site == c.site(e) && canonicalTier(m.Environment) == canonicalTier(e.Spec.Environment) {
			return true
		}
	}
	return false
}

func (c *cluster) checkEnvironmentTokens(ctx context.Context, r remotes) []finding {
	scope := c.name()
	type tokenUse struct {
		ns, secret, project string
	}
	uses := map[tokenUse][]environment{}
	var order []tokenUse
	for _, e := range c.envs {
		if e.Spec.Backend.Type != "" && e.Spec.Backend.Type != "github" {
			continue
		}
		s := e.Spec.Backend.Secret
		if s == "" {
			s = defaultTokenName
		}
		u := tokenUse{e.Metadata.Namespace, s, e.Spec.Backend.Project}
		if _, ok := uses[u]; !ok {
			order = append(order, u)
		}
		uses[u] = append(uses[u], e)
	}
	var out []finding
	good := 0
	for _, u := range order {
		what := fmt.Sprintf("Secret %s/%s for %s", u.ns, u.secret, u.project)
		var s secret
		if err := c.k.get(ctx, &s, "secret", u.secret, "-n", u.ns); err != nil {
			if errors.Is(err, errNotFound) {
				out = append(out, finding{fail, scope, what + " does not exist",
					c.kubectl("-n %s create secret generic %s --from-literal=token=<GitHub token>", u.ns, u.secret)})
			} else {
				out = append(out, finding{fail, scope, fmt.Sprintf("%s cannot be read (%v)", what, err), "check your access to Secrets in that namespace"})
			}
			continue
		}
		token := strings.TrimSpace(string(s.Data["token"]))
		if token == "" {
			out = append(out, finding{fail, scope, what + " has no token key", "store the GitHub token under the key token"})
			continue
		}
		a, err := r.github.repo(ctx, token, u.project)
		if err != nil {
			out = append(out, finding{fail, scope, fmt.Sprintf("%s: GitHub unreachable from here (%v)", what, err), "retry with network access to api.github.com"})
			continue
		}
		switch {
		case a.status == 401:
			out = append(out, finding{fail, scope, what + ": GitHub rejects the token (expired or revoked)", "create a new token and update the Secret"})
			continue
		case a.status == 403 || a.status == 404:
			out = append(out, finding{fail, scope, fmt.Sprintf("%s: the token cannot see %s", what, u.project), "grant the token (or GitHub App installation) access to that repository"})
			continue
		case a.status != 200:
			out = append(out, finding{fail, scope, fmt.Sprintf("%s: GitHub answered HTTP %d", what, a.status), "retry later"})
			continue
		}
		proven := false
		for _, e := range uses[u] {
			proven = proven || c.posted(e)
		}
		can, known := a.canWriteDeployments()
		switch {
		case proven || (known && can):
			good++
		case known:
			out = append(out, finding{fail, scope, what + ": the classic token lacks the repo or repo_deployment scope", "regenerate it with repo_deployment"})
		default:
			out = append(out, finding{warn, scope, what + ": token reads the repository; deployments write is unconfirmed until the first deploy posts", "make sure the token or App has Deployments: write"})
		}
	}
	if good > 0 {
		out = append(out, finding{pass, scope, fmt.Sprintf("%d GitHub tokens can write deployments", good), ""})
	}
	return out
}

// tierAliases maps the environment names environment-controller accepts onto
// their tier. Keep in sync with environment-controller internal/wave/tier.go.
var tierAliases = map[string]string{
	"dev": "dev", "development": "dev",
	"test": "test", "qa": "test",
	"staging": "staging", "stage": "staging", "preprod": "staging",
	"prod": "prod", "production": "prod",
}

func canonicalTier(name string) string {
	if t, ok := tierAliases[name]; ok {
		return t
	}
	return name
}
