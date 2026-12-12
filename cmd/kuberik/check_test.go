package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeKube answers kube.get from canned objects keyed by the joined args.
// A missing key is errNotFound; errs override.
type fakeKube struct {
	objs map[string]any
	errs map[string]error
}

func (f fakeKube) get(_ context.Context, out any, args ...string) error {
	k := strings.Join(args, " ")
	if err, ok := f.errs[k]; ok {
		return err
	}
	v, ok := f.objs[k]
	if !ok {
		return errNotFound
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

type obj = map[string]any

func items(xs ...any) obj { return obj{"items": xs} }

func testMeta(ns, name string, labels, annotations map[string]string) obj {
	return obj{"name": name, "namespace": ns, "labels": labels, "annotations": annotations}
}

func deploy(ns, label, value, image string, ready int) obj {
	return obj{
		"metadata": testMeta(ns, value, map[string]string{label: value}, nil),
		"spec":     obj{"replicas": 1, "template": obj{"spec": obj{"containers": []obj{{"image": image}}}}},
		"status":   obj{"readyReplicas": ready},
	}
}

func crdList(names ...string) obj {
	var xs []any
	for _, n := range names {
		xs = append(xs, obj{"metadata": obj{"name": n}})
	}
	return items(xs...)
}

func namedList(names ...string) obj { return crdList(names...) }

// healthyCluster is one cluster where every per-cluster check passes: Flux
// 2.7, all controllers and policies, one app "web" in namespace "web" with a
// released OCIReleaseSource, an annotated OCIRepository and an Environment whose
// token has already posted a deployment.
func healthyCluster(info map[string]string, env obj) fakeKube {
	k := fakeKube{objs: map[string]any{
		"deployments -A": items(
			deploy("flux-system", "app", "source-controller", "ghcr.io/fluxcd/source-controller:v1.7.0", 1),
			deploy("kuberik-system", "app.kubernetes.io/name", "rollout-controller", "ghcr.io/kuberik/rollout-controller:v0.10.0", 1),
			deploy("kuberik-system", "app.kubernetes.io/name", "release-controller", "ghcr.io/kuberik/release-controller:v0.3.0", 1),
			deploy("kuberik-system", "app.kubernetes.io/name", "environment-controller", "ghcr.io/kuberik/environment-controller:v0.2.0", 1),
			deploy("kuberik-system", "app", "rollout-dashboard", "ghcr.io/kuberik/rollout-dashboard:v0.10.0", 1),
		),
		"customresourcedefinitions":                        crdList(requiredCRDs...),
		"validatingadmissionpolicies":                      namedList(admissionPolicies...),
		"validatingadmissionpolicybindings":                namedList(admissionPolicies...),
		"configmap kuberik-cluster-info -n kuberik-system": obj{"data": info},
		"ocireleasesources.kuberik.com -A": items(obj{
			"metadata": testMeta("web", "web", nil, nil),
			"spec":     obj{"image": "ghcr.io/acme/web", "filterTags": obj{"pattern": "^main-"}},
			"status":   obj{"newest": obj{"tag": "main-1", "revision": "abc123"}},
		}),
		"rollouts.kuberik.com -A": items(obj{
			"metadata": testMeta("web", "web", nil, nil),
			"spec":     obj{"releaseSourceRef": obj{"kind": "OCIReleaseSource", "name": "web"}},
		}),
		"ocirepositories.source.toolkit.fluxcd.io -A": items(obj{
			"metadata": testMeta("web", "web", nil, map[string]string{rolloutAnnotation: "web"}),
		}),
		"secret github-token -n web": obj{"data": obj{"token": []byte("ghp_test")}},
	}}
	if env != nil {
		k.objs["environments.environments.kuberik.com -A"] = items(env)
	}
	return k
}

func env(name, tier, site string, wave int, project string, posted bool) obj {
	spec := obj{
		"rolloutRef":  obj{"name": "web"},
		"name":        name,
		"environment": tier,
		"backend":     obj{"type": "github", "project": project},
		"wave":        wave,
	}
	if site != "" {
		spec["site"] = site
	}
	e := obj{"metadata": testMeta("web", "web", nil, nil), "spec": spec}
	if posted {
		s := site
		if s == "" {
			s = "default"
		}
		e["status"] = obj{"wave": obj{"members": []obj{{"environment": tier, "site": s}}}}
	}
	return e
}

// fakeRemotes answers GitHub with status/scopes, registry tags from tags, and
// every dashboard as healthy unless dash says otherwise.
func fakeRemotes(t *testing.T, status int, scopes *string, tags []string, dash map[string]dashboardProbe) remotes {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if scopes != nil {
			w.Header().Set("X-OAuth-Scopes", *scopes)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(gh.Close)
	return remotes{
		github: githubAPI{base: gh.URL, client: gh.Client()},
		dashboard: func(_ context.Context, url string) dashboardProbe {
			if p, ok := dash[url]; ok {
				return p
			}
			return dashboardProbe{}
		},
		tags: func(context.Context, string) ([]string, error) { return tags, nil },
	}
}

func run(t *testing.T, r remotes, ks ...fakeKube) (string, int) {
	t.Helper()
	cs := make([]*cluster, len(ks))
	for i, k := range ks {
		cs[i] = &cluster{context: "ctx-" + string(rune('a'+i)), k: k}
	}
	var buf bytes.Buffer
	failed := runCheck(context.Background(), &buf, cs, r, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	return buf.String(), failed
}

func assertLines(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q\n--- output ---\n%s", w, out)
		}
	}
}

func TestCheckHealthyHubAndSpoke(t *testing.T) {
	hub := healthyCluster(map[string]string{"name": "prod", "url": "https://prod.example.com"},
		env("web", "prod", "eu", 1, "acme/web", true))
	spoke := healthyCluster(map[string]string{"name": "staging", "url": "https://staging.example.com", "hubUrl": "https://prod.example.com"},
		env("web", "staging", "", 1, "acme/web", true))
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), hub, spoke)
	if failed != 0 {
		t.Fatalf("failed = %d, want 0\n%s", failed, out)
	}
	assertLines(t, out,
		"✓ prod: Flux 2.7 installed",
		"✓ prod: kuberik CRDs installed",
		"✓ prod: running rollout-controller, release-controller, environment-controller, rollout-dashboard",
		"✓ prod: approval admission policies installed",
		"✓ prod: 1 release sources found a release with a revision",
		"✓ prod: 1 Rollouts each drive an annotated Flux object",
		"✓ prod: 1 GitHub tokens can write deployments",
		"✓ fleet: one hub (prod)",
		"✓ fleet: cluster names are set and unique",
		"✓ prod → staging: https://staging.example.com answers over valid TLS (checked from this machine)",
		"✓ fleet: 1 environment names agree across clusters",
		"All checks passed on 2 clusters.",
	)
}

func TestCheckFluxAndInstall(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["deployments -A"] = items(
		deploy("flux-system", "app", "source-controller", "ghcr.io/fluxcd/source-controller:v1.5.1", 1),
		deploy("kuberik-system", "app.kubernetes.io/name", "rollout-controller", "x", 0),
	)
	k.objs["customresourcedefinitions"] = crdList("rollouts.kuberik.com")
	k.objs["validatingadmissionpolicies"] = namedList()
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out,
		"✗ dev: Flux 2.5 is too old for kuberik. Fix: upgrade Flux to 2.6 or later",
		"✗ dev: missing CRDs rolloutgates.kuberik.com,",
		"✗ dev: rollout-controller is not ready. Fix: kubectl --context ctx-a -n kuberik-system describe deployment rollout-controller",
		"✗ dev: release-controller is not installed",
		"✗ dev: admission policy kuberik-approval-gate-guard, kuberik-rolloutapproval-by missing",
	)
	if failed < 5 {
		t.Errorf("failed = %d, want >= 5", failed)
	}
}

func TestCheckHelmReleaseNeedsFlux28(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["helmreleases.helm.toolkit.fluxcd.io -A"] = items(obj{
		"metadata": testMeta("web", "web", nil, map[string]string{"rollout.kuberik.com/chart-version.from": "web"}),
	})
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out, "✗ dev: Flux 2.7 is too old for HelmReleases driven by a Rollout. Fix: upgrade Flux to 2.8 or later")
}

func TestCheckFluxMissing(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["deployments -A"] = items()
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out, "✗ dev: Flux is not installed. Fix: install Flux 2.6 or later")
}

func TestCheckDeprecatedReleaseSource(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["releasesources.kuberik.com -A"] = items(obj{
		"metadata": testMeta("web", "old", nil, nil),
		"spec":     obj{"oci": obj{"image": "ghcr.io/acme/web"}},
		"status":   obj{"newest": obj{"tag": "v1.2.3", "revision": "abc"}},
	})
	k.objs["httpreleasesources.kuberik.com -A"] = items(obj{
		"metadata": testMeta("platform", "eks", nil, nil),
		"spec":     obj{"url": "https://endoflife.date/api/v1/products/amazon-eks"},
		"status":   obj{"newest": obj{"tag": "1.37", "revision": "abc"}},
	})
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	if failed != 0 {
		t.Errorf("a deprecated source is a warning, failed = %d\n%s", failed, out)
	}
	assertLines(t, out,
		"! dev: ReleaseSource web/old is deprecated. Fix: rename it to OCIReleaseSource (fields move out of spec.oci) before upgrading past kuberik 0.10; see docs/upgrade.md",
		"✓ dev: 3 release sources found a release with a revision",
	)
}

func TestCheckReleaseSources(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["ocireleasesources.kuberik.com -A"] = items(
		obj{
			"metadata": testMeta("web", "nomatch", nil, nil),
			"spec":     obj{"image": "ghcr.io/acme/web", "filterTags": obj{"pattern": "^main-"}},
			"status":   obj{"lastSyncTime": "2026-12-12T10:00:00Z"},
		},
		obj{
			"metadata": testMeta("web", "fresh", nil, nil),
			"spec":     obj{"image": "ghcr.io/acme/web", "filterTags": obj{"pattern": "^v"}},
		},
		obj{
			"metadata": testMeta("web", "norev", nil, nil),
			"spec":     obj{"image": "ghcr.io/acme/web"},
			"status":   obj{"newest": obj{"tag": "v1.2.3"}},
		},
		obj{
			"metadata": testMeta("web", "down", nil, nil),
			"spec":     obj{"image": "ghcr.io/acme/private"},
			"status":   obj{"conditions": []obj{{"type": "SourceReachable", "status": "False", "message": "UNAUTHORIZED"}}},
		},
		obj{
			"metadata": testMeta("web", "viapolicy", nil, nil),
			"spec":     obj{"imagePolicyRef": obj{"name": "web"}},
			"status":   obj{"lastSyncTime": "2026-12-12T10:00:00Z"},
		},
	)
	k.objs["imagepolicies.image.toolkit.fluxcd.io web -n web"] = obj{"spec": obj{"imageRepositoryRef": obj{"name": "web"}, "filterTags": obj{"pattern": "^v"}}}
	k.objs["imagerepositories.image.toolkit.fluxcd.io web -n web"] = obj{"spec": obj{"image": "ghcr.io/acme/web"}}
	out, _ := run(t, fakeRemotes(t, 200, nil, []string{"latest", "sha-1a2b3c", "v1.0.0", "v1.1.0"}, nil), k)
	assertLines(t, out,
		`✗ dev: OCIReleaseSource web/nomatch found no release: none of 4 tags match "^main-" (latest: sha-1a2b3c, v1.0.0, v1.1.0). Fix: change filterTags.pattern or push a tag that matches`,
		"! dev: OCIReleaseSource web/fresh not scanned yet. Fix: run kuberik check again in a minute",
		"✗ dev: OCIReleaseSource web/norev: newest release v1.2.3 has no revision, so GitHub deployments and waves skip it. Fix: set org.opencontainers.image.revision",
		"✗ dev: OCIReleaseSource web/down found no release: registry unreachable (UNAUTHORIZED). Fix: check spec.image and spec.secretRef",
		`✗ dev: OCIReleaseSource web/viapolicy found no release: 2 of 4 tags match "^v" but none fit the policy`,
	)
}

func TestCheckRolloutTargets(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, nil)
	k.objs["rollouts.kuberik.com -A"] = items(
		obj{"metadata": testMeta("web", "web", nil, nil)},
		obj{"metadata": testMeta("api", "api", nil, nil)},
	)
	k.objs["kustomizations.kustomize.toolkit.fluxcd.io -A"] = items(obj{
		"metadata": testMeta("other", "apps", nil, map[string]string{"rollout.kuberik.com/substitute.TAG.from": "api"}),
	})
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out,
		"✗ dev: Rollout api/api drives no Flux object in namespace api. Fix: annotate its OCIRepository (rollout.kuberik.com/rollout: api)",
		"✗ dev: Kustomization other/apps names Rollout api, which is not in namespace other",
		"✓ dev: 1 Rollouts each drive an annotated Flux object",
	)
}

func TestCheckEnvironmentTokens(t *testing.T) {
	scopesNone := "read:org"
	scopesOK := "repo, read:org"
	cases := []struct {
		name   string
		status int
		scopes *string
		posted bool
		secret any
		want   string
	}{
		{"missing secret", 200, nil, false, nil, "✗ dev: Secret web/github-token for acme/web does not exist. Fix: kubectl --context ctx-a -n web create secret generic github-token --from-literal=token=<GitHub token>"},
		{"no token key", 200, nil, false, obj{"data": obj{"other": []byte("x")}}, "✗ dev: Secret web/github-token for acme/web has no token key"},
		{"expired", 401, nil, false, "", "✗ dev: Secret web/github-token for acme/web: GitHub rejects the token (expired or revoked)"},
		{"no access", 404, nil, false, "", "✗ dev: Secret web/github-token for acme/web: the token cannot see acme/web"},
		{"classic without scope", 200, &scopesNone, false, "", "✗ dev: Secret web/github-token for acme/web: the classic token lacks the repo or repo_deployment scope"},
		{"classic with repo", 200, &scopesOK, false, "", "✓ dev: 1 GitHub tokens can write deployments"},
		{"fine-grained unproven", 200, nil, false, "", "! dev: Secret web/github-token for acme/web: token reads the repository; deployments write is unconfirmed"},
		{"fine-grained proven", 200, nil, true, "", "✓ dev: 1 GitHub tokens can write deployments"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := healthyCluster(map[string]string{"name": "dev"}, env("web", "dev", "", 1, "acme/web", tc.posted))
			switch s := tc.secret.(type) {
			case nil:
				delete(k.objs, "secret github-token -n web")
			case obj:
				k.objs["secret github-token -n web"] = s
			}
			out, _ := run(t, fakeRemotes(t, tc.status, tc.scopes, nil, nil), k)
			assertLines(t, out, tc.want)
		})
	}
}

func TestCheckFleetProblems(t *testing.T) {
	a := healthyCluster(map[string]string{"name": "prod-eu", "url": "https://eu.example.com"},
		env("web", "prod", "eu", 1, "acme/web", true))
	b := healthyCluster(map[string]string{"name": "staging-eu", "url": "https://staging.example.com", "hubUrl": "https://eu.example.com"},
		env("web", "production", "eu", 3, "acme/web-old", true))
	b.objs["ocireleasesources.kuberik.com -A"] = items(obj{
		"metadata": testMeta("web", "web", nil, nil),
		"spec":     obj{"image": "ghcr.io/acme/web-fork"},
		"status":   obj{"newest": obj{"tag": "main-1", "revision": "abc"}},
	})
	dash := map[string]dashboardProbe{"https://staging.example.com": {err: errors.New("TLS certificate expired")}}
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, dash), a, b)
	assertLines(t, out,
		"✗ prod-eu → staging-eu: dashboard unreachable (https://staging.example.com: TLS certificate expired). Fix: fix the spoke's ingress or certificate",
		"✗ environment web: backend.project differs: acme/web in prod-eu; acme/web-old in staging-eu",
		"✗ environment web: prod release source image differs: ghcr.io/acme/web in prod-eu; ghcr.io/acme/web-fork in staging-eu",
		"✗ environment web: site prod/eu is claimed by prod-eu:web/web, staging-eu:web/web. Fix: give each cluster its own spec.site",
		"✗ environment web: prod has no wave 2 (waves 1, 3)",
		`✗ fleet: tier prod is spelled "prod" in prod-eu and "production" in staging-eu`,
	)
}

func TestCheckPerTierManifestImagesAgree(t *testing.T) {
	hub := healthyCluster(map[string]string{"name": "prod", "url": "https://prod.example.com"},
		env("web", "prod", "", 1, "acme/web", true))
	spoke := healthyCluster(map[string]string{"name": "dev", "url": "https://dev.example.com", "hubUrl": "https://prod.example.com"},
		env("web", "dev", "", 1, "acme/web", true))
	spoke.objs["ocireleasesources.kuberik.com -A"] = items(obj{
		"metadata": testMeta("web", "web", nil, nil),
		"spec":     obj{"image": "ghcr.io/acme/web/dev/manifests"},
		"status":   obj{"newest": obj{"tag": "main-1", "revision": "abc"}},
	})
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), hub, spoke)
	if failed != 0 {
		t.Errorf("one manifests image per tier must pass, failed = %d\n%s", failed, out)
	}
}

func TestCheckHubsAndNames(t *testing.T) {
	hub := healthyCluster(map[string]string{"name": "prod", "url": "https://prod.example.com"}, nil)
	b := healthyCluster(map[string]string{"name": "dev", "url": "https://b.example.com", "hubUrl": "https://prod.example.com"}, nil)
	c := healthyCluster(map[string]string{"name": "dev", "url": "https://c.example.com", "hubUrl": "https://prod.example.com"}, nil)
	d := healthyCluster(map[string]string{"url": "https://d.example.com", "hubUrl": "https://prod.example.com"}, nil)
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), hub, b, c, d)
	assertLines(t, out,
		"Fleet: prod, dev, dev, ctx-d",
		"✓ fleet: one hub (prod)",
		"✗ fleet: no cluster name on ctx-d. Fix: set dashboard.clusterName",
		`✗ fleet: cluster name "dev" used by ctx-b, ctx-c`,
	)
}

// Two unrelated single-cluster installs are not a fleet: no hub, name or
// environment checks across them, even when both are "hubs" or unnamed.
func TestCheckUnrelatedClustersAreNotAFleet(t *testing.T) {
	a := healthyCluster(map[string]string{"url": "https://a.example.com"}, env("web", "prod", "eu", 1, "acme/web", true))
	b := healthyCluster(map[string]string{"url": "https://b.example.com"}, env("web", "dev", "eu", 3, "acme/other", true))
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), a, b)
	if failed != 0 {
		t.Fatalf("failed = %d, want 0\n%s", failed, out)
	}
	assertLines(t, out, "All checks passed on 2 clusters.")
	for _, bad := range []string{"fleet:", "Fleet:", "no cluster name", "hubs"} {
		if strings.Contains(out, bad) {
			t.Errorf("output must not mention %q\n%s", bad, out)
		}
	}
}

func TestCheckFleetAndStandaloneSideBySide(t *testing.T) {
	hub := healthyCluster(map[string]string{"name": "prod", "url": "https://prod.example.com"}, nil)
	spoke := healthyCluster(map[string]string{"name": "dev", "url": "https://dev.example.com", "hubUrl": "https://prod.example.com/"}, nil)
	lone := healthyCluster(map[string]string{"url": "https://lone.example.com"}, nil)
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), hub, lone, spoke)
	if failed != 0 {
		t.Fatalf("failed = %d, want 0\n%s", failed, out)
	}
	assertLines(t, out,
		"Standalone, checked on their own: ctx-b",
		"Fleet: prod, dev (hub and spokes, checked together)",
		"✓ prod → dev: https://dev.example.com answers over valid TLS",
	)
}

func TestCheckSpokeHubURLMismatchAndInsecure(t *testing.T) {
	hub := healthyCluster(map[string]string{"name": "prod", "url": "https://prod.example.com", "insecureSkipTLSVerify": "true"}, nil)
	spoke := healthyCluster(map[string]string{"name": "dev", "url": "http://dev.example.com", "hubUrl": "https://old-prod.example.com"}, nil)
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), hub, spoke)
	assertLines(t, out,
		"✗ dev: dashboard.hubUrl is https://old-prod.example.com but the hub serves https://prod.example.com",
		"✗ prod → dev: dashboard URL http://dev.example.com is not HTTPS",
		"! prod: hub skips TLS verification for spokes",
	)
}

func TestCheckUnreadableCluster(t *testing.T) {
	k := fakeKube{errs: map[string]error{"deployments -A": errors.New("Unable to connect to the server: EOF")}}
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out, "✗ ctx-a: cannot read cluster (Unable to connect to the server: EOF)")
	if failed != 1 {
		t.Errorf("failed = %d, want 1", failed)
	}
}

func TestContextsWithKuberik(t *testing.T) {
	with, without := contextsWithKuberik(context.Background(), []string{"a", "b", "c"}, func(n string) kube {
		if n == "b" {
			return fakeKube{}
		}
		return fakeKube{objs: map[string]any{"customresourcedefinition rollouts.kuberik.com": obj{}}}
	})
	if strings.Join(with, ",") != "a,c" || strings.Join(without, ",") != "b" {
		t.Errorf("with=%v without=%v", with, without)
	}
}

func TestProbeDashboardUntrustedCert(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"dev"}`))
	}))
	defer srv.Close()
	p := probeDashboard(context.Background(), srv.URL)
	if p.err == nil || p.err.Error() != "TLS certificate signed by an unknown authority" {
		t.Errorf("err = %v, want unknown authority", p.err)
	}
}

func TestProbeDashboardPlainHTTPOnTLSPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	p := probeDashboard(context.Background(), strings.Replace(srv.URL, "http://", "https://", 1))
	if p.err == nil || p.err.Error() != "not serving TLS" {
		t.Errorf("err = %v, want not serving TLS", p.err)
	}
}

func TestKubectlError(t *testing.T) {
	cases := map[string]error{
		`Error from server (NotFound): secrets "github-token" not found`:               errNotFound,
		`error: the server doesn't have a resource type "helmreleases"`:                errNoKind,
		"Unable to connect to the server: dial tcp: connection refused\nmore detail\n": errors.New("Unable to connect to the server: dial tcp: connection refused"),
	}
	for stderr, want := range cases {
		got := kubectlCheckError(stderr, errors.New("exit status 1"))
		if got.Error() != want.Error() {
			t.Errorf("kubectlCheckError(%q) = %v, want %v", stderr, got, want)
		}
	}
}

func TestRolloutRefs(t *testing.T) {
	got := rolloutRefs(map[string]string{
		"rollout.kuberik.com/rollout":               "a",
		"rollout.kuberik.com/substitute.TAG.from":   "b",
		"rollout.kuberik.com/values.image.tag.from": "a",
		"rollout.kuberik.com/force-deploy":          "v1",
		"kustomize.toolkit.fluxcd.io/reconcile":     "disabled",
	})
	if strings.Join(got, ",") != "a,b" {
		t.Errorf("rolloutRefs = %v, want [a b]", got)
	}
}

// TestCheckEnvironmentControllerFixPinsChartVersion: the fix keeps the
// installed (prerelease) chart version instead of resolving to stable.
func TestCheckEnvironmentControllerFixPinsChartVersion(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, env("web", "dev", "", 1, "acme/web", true))
	deps := k.objs["deployments -A"].(obj)["items"].([]any)
	var kept []any
	for _, d := range deps {
		if d.(obj)["metadata"].(obj)["name"] != "environment-controller" {
			kept = append(kept, d)
		}
	}
	k.objs["deployments -A"] = items(kept...)

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(`{"chart":{"metadata":{"name":"kuberik","version":"0.10.0-rc.13"}}}`))
	zw.Close()
	rel := base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	k.objs["secrets -A -l owner=helm,status=deployed"] = items(obj{
		"metadata": obj{"name": "sh.helm.release.v1.kuberik.v3", "namespace": "kuberik-system", "labels": obj{"name": "kuberik"}},
		"data":     obj{"release": rel},
	})
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out, "✗ dev: 1 Environments, but environment-controller is not installed, so they gate nothing and post no GitHub deployments. Fix: helm upgrade kuberik oci://ghcr.io/kuberik/charts/kuberik -n kuberik-system --reuse-values --version 0.10.0-rc.13 --kube-context ctx-a --set integrations.environment.enabled=true")
}

// TestCheckEnvironmentsWithoutController: Environments that nothing reconciles fail.
func TestCheckEnvironmentsWithoutController(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "dev"}, env("web", "dev", "", 1, "acme/web", true))
	deps := k.objs["deployments -A"].(obj)["items"].([]any)
	var kept []any
	for _, d := range deps {
		if d.(obj)["metadata"].(obj)["name"] != "environment-controller" {
			kept = append(kept, d)
		}
	}
	k.objs["deployments -A"] = items(kept...)
	out, failed := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out, "✗ dev: 1 Environments, but environment-controller is not installed, so they gate nothing and post no GitHub deployments. Fix: helm upgrade kuberik oci://ghcr.io/kuberik/charts/kuberik -n kuberik-system --reuse-values --kube-context ctx-a --set integrations.environment.enabled=true")
	if failed != 1 {
		t.Errorf("failed = %d, want 1", failed)
	}

	out, _ = run(t, fakeRemotes(t, 200, nil, nil, nil), healthyCluster(map[string]string{"name": "dev"}, env("web", "dev", "", 1, "acme/web", true)))
	if strings.Contains(out, "environment-controller is not installed") {
		t.Errorf("controller installed, still flagged:\n%s", out)
	}
}

// Fix commands must hit the cluster they were found on, not whatever the
// current kube context is.
func TestCheckFixCommandsTargetTheCheckedContext(t *testing.T) {
	k := healthyCluster(map[string]string{"name": "prod"}, env("web", "prod", "", 1, "acme/web", true))
	k.objs["deployments -A"] = items(
		deploy("flux-system", "app", "source-controller", "ghcr.io/fluxcd/source-controller:v1.7.0", 1),
		deploy("kuberik-system", "app.kubernetes.io/name", "rollout-controller", "x", 0),
	)
	out, _ := run(t, fakeRemotes(t, 200, nil, nil, nil), k)
	assertLines(t, out,
		"Fix: kubectl --context ctx-a -n kuberik-system describe deployment rollout-controller",
		"--kube-context ctx-a --set integrations.environment.enabled=true",
	)
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "kubectl ") && !strings.Contains(line, "kubectl --context ctx-a ") {
			t.Errorf("kubectl fix without --context: %s", line)
		}
		if strings.Contains(line, "helm upgrade") && !strings.Contains(line, "--kube-context ctx-a") {
			t.Errorf("helm fix without --kube-context: %s", line)
		}
	}
}
