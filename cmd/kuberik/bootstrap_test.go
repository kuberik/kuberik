package main

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// TestFluxApplyArgs checks bootstrap applies Flux's install.yaml with a
// selector that drops the image automation controllers and source-watcher.
func TestFluxApplyArgs(t *testing.T) {
	got := strings.Join(fluxApplyArgs(), " ")
	if !strings.Contains(got, "-f "+fluxInstallURL) {
		t.Errorf("flux args %q do not apply %s", got, fluxInstallURL)
	}
	for _, c := range []string{"image-reflector-controller", "image-automation-controller", "source-watcher"} {
		if !strings.Contains(got, c) {
			t.Errorf("flux selector %q does not exclude %s", got, c)
		}
	}
	if !strings.Contains(got, "--selector app.kubernetes.io/component notin (") {
		t.Errorf("flux args %q have no notin selector", got)
	}
}

// TestBootstrapFluxDefault checks Flux is installed unless --flux=false.
func TestBootstrapFluxDefault(t *testing.T) {
	f := bootstrapCmd.Flags().Lookup("flux")
	if f == nil || f.DefValue != "true" {
		t.Fatalf("--flux default = %v, want true", f)
	}
}

// stubHelm records helm invocations instead of running them.
func stubHelm(t *testing.T, present bool) *[][]string {
	t.Helper()
	var calls [][]string
	oldCmd, oldReq, oldVer := helmCommand, requireHelm, helmVersionOutput
	helmVersionOutput = func() (string, error) { return "v3.14.0+gabc", nil }
	helmCommand = func(args ...string) *exec.Cmd {
		calls = append(calls, args)
		return exec.Command("true")
	}
	requireHelm = func() error {
		if !present {
			return errors.New("helm not found on PATH")
		}
		return nil
	}
	t.Cleanup(func() { helmCommand, requireHelm, helmVersionOutput = oldCmd, oldReq, oldVer })
	return &calls
}

func withGlobals(t *testing.T, version, kc, ctx string) {
	t.Helper()
	ov, ok, oc := Version, kubeconfig, kubeContext
	Version, kubeconfig, kubeContext = version, kc, ctx
	t.Cleanup(func() { Version, kubeconfig, kubeContext = ov, ok, oc })
}

// TestHelmInstallArgs checks install is an upgrade --install of the chart
// from the OCI registry at the CLI's version, never a releases/latest URL.
func TestHelmInstallArgs(t *testing.T) {
	withGlobals(t, "0.10.0-rc.14", "/k/config", "spoke")
	got, err := helmInstallArgs(installOpts{})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(got, " ")
	want := "--kubeconfig /k/config --kube-context spoke upgrade --install kuberik oci://ghcr.io/kuberik/charts/kuberik --version 0.10.0-rc.14 --namespace kuberik-system --create-namespace"
	if line != want {
		t.Errorf("args = %q\nwant   %q", line, want)
	}
	if strings.Contains(line, "latest") {
		t.Errorf("args %q mention latest", line)
	}
}

// TestHelmInstallArgsAllAndValues checks --all, --set and -f, with user
// values after --all so they win.
func TestHelmInstallArgsAllAndValues(t *testing.T) {
	withGlobals(t, "v0.10.0", "", "")
	got, err := helmInstallArgs(installOpts{all: true, sets: []string{"dashboard.enabled=true"}, values: []string{"v.yaml"}})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(got, " ")
	for _, w := range []string{"--version 0.10.0 ", "--set integrations.datadog.enabled=true", "--set integrations.openkruise.enabled=true", "--set integrations.environment.enabled=true", "-f v.yaml", "--set dashboard.enabled=true"} {
		if !strings.Contains(line, w) {
			t.Errorf("args %q missing %q", line, w)
		}
	}
	if strings.Index(line, "integrations.datadog") > strings.Index(line, "dashboard.enabled") {
		t.Errorf("user --set must come after --all: %q", line)
	}
}

// TestChartVersion checks the flag wins, v is trimmed, and a dev build fails.
func TestChartVersion(t *testing.T) {
	withGlobals(t, "dev", "", "")
	if _, err := chartVersion(""); err == nil || !strings.Contains(err.Error(), "--version") {
		t.Errorf("dev build without --version: err = %v, want one naming --version", err)
	}
	if v, err := chartVersion("v0.10.1"); err != nil || v != "0.10.1" {
		t.Errorf("chartVersion(v0.10.1) = %q, %v", v, err)
	}
	Version = "0.10.0-rc.14"
	if v, _ := chartVersion(""); v != "0.10.0-rc.14" {
		t.Errorf("chartVersion() = %q, want the CLI version", v)
	}
	if v, _ := chartVersion("0.9.0"); v != "0.9.0" {
		t.Errorf("--version must win, got %q", v)
	}
}

// TestRunInstall checks one helm call, and clear errors for a dev build or
// missing helm.
func TestRunInstall(t *testing.T) {
	withGlobals(t, "0.10.0", "", "")
	calls := stubHelm(t, true)
	if err := runInstall(installOpts{}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0][0] != "upgrade" {
		t.Errorf("helm calls = %v, want one upgrade", *calls)
	}

	Version = "dev"
	*calls = nil
	if err := runInstall(installOpts{}); err == nil || len(*calls) != 0 {
		t.Errorf("dev build: err = %v, calls = %v; want an error and no helm call", err, *calls)
	}

	Version = "0.10.0"
	stubHelm(t, false)
	if err := runInstall(installOpts{}); err == nil || !strings.Contains(err.Error(), "helm not found") {
		t.Errorf("missing helm: err = %v", err)
	}
}

// TestBootstrapChecksBeforeFlux checks a dev build fails before anything runs.
func TestBootstrapChecksBeforeFlux(t *testing.T) {
	withGlobals(t, "dev", "", "")
	calls := stubHelm(t, true)
	if err := bootstrapCmd.RunE(bootstrapCmd, nil); err == nil || len(*calls) != 0 {
		t.Errorf("err = %v, helm calls = %v; want an error and no calls", err, *calls)
	}
}

// TestUninstallArgs checks uninstall removes the release install created.
func TestUninstallArgs(t *testing.T) {
	withGlobals(t, "0.10.0", "", "ctx")
	calls := stubHelm(t, true)
	if err := uninstallCmd.RunE(uninstallCmd, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join((*calls)[0], " "); got != "--kube-context ctx uninstall kuberik --namespace kuberik-system" {
		t.Errorf("uninstall args = %q", got)
	}
}

// TestHelmReuseFlag checks the flag choice per Helm version.
func TestHelmReuseFlag(t *testing.T) {
	for in, want := range map[string]string{
		"v3.14.0+g3a31588": "--reset-then-reuse-values",
		"v3.17.1":          "--reset-then-reuse-values",
		"v4.0.0":           "--reset-then-reuse-values",
		"v3.13.3+gc8b9488": "--reuse-values",
		"v3.12.3+g3a31588": "--reuse-values",
		"v3.8.0":           "--reuse-values",
		"":                 "--reuse-values",
		"garbage":          "--reuse-values",
	} {
		if got := helmReuseFlag(in); got != want {
			t.Errorf("helmReuseFlag(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRunInstallKeepsValues checks an upgrade carries the reuse flag before
// the new --set/--all values, on new and old Helm.
func TestRunInstallKeepsValues(t *testing.T) {
	withGlobals(t, "0.10.0", "", "")
	for ver, want := range map[string]string{"v3.14.2": "--reset-then-reuse-values", "v3.12.3": "--reuse-values"} {
		calls := stubHelm(t, true)
		helmVersionOutput = func() (string, error) { return ver, nil }
		if err := runInstall(installOpts{all: true}); err != nil {
			t.Fatal(err)
		}
		args := (*calls)[0]
		ri, si := -1, -1
		for i, a := range args {
			if a == want {
				ri = i
			}
			if a == "--set" && si < 0 {
				si = i
			}
		}
		if ri < 0 || si < ri {
			t.Errorf("helm %s: args = %v, want %s before the first --set", ver, args, want)
		}
	}
}
