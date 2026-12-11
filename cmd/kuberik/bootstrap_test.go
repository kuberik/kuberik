package main

import (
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

// TestInstallArgsCore checks the default install applies the
// rollout-controller and the release-controller.
func TestInstallArgsCore(t *testing.T) {
	calls := installArgs(false)
	if len(calls) != 2 {
		t.Fatalf("installArgs(false) = %d calls, want 2", len(calls))
	}
	joined := strings.Join(calls[0], " ") + "\n" + strings.Join(calls[1], " ")
	for _, repo := range []string{"rollout-controller", "release-controller"} {
		if !strings.Contains(joined, "kuberik/"+repo+"/releases/latest/download/install.yaml") {
			t.Errorf("core install does not apply %s:\n%s", repo, joined)
		}
	}
	if all := installArgs(true); len(all) != 1 || !strings.Contains(strings.Join(all[0], " "), "-k "+allInstallURL) {
		t.Errorf("installArgs(true) = %v, want one -k %s", all, allInstallURL)
	}
}
