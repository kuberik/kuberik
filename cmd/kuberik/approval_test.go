package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCluster is a fake API server behind the kubectlRunner seam. It answers
// the kubectl invocations approve and reject make, the way kubectl reports
// them (stderr carries "(NotFound)" / "(AlreadyExists)").
type fakeCluster struct {
	namespace  string
	rollouts   map[string]string // name -> uid
	candidates []string
	approvals  map[string]*rolloutApproval
	username   string
	whoamiErr  bool
	calls      []string
	clock      int
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{
		namespace: "hello-world",
		rollouts:  map[string]string{"hello-world": "uid-123"},
		approvals: map[string]*rolloutApproval{},
		username:  "emma.clarke@acme.com",
	}
}

func notFound(kind, name string) error {
	return &kubectlError{stderr: fmt.Sprintf("Error from server (NotFound): %s %q not found", kind, name), err: errors.New("exit status 1")}
}

func (f *fakeCluster) run(stdin []byte, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if len(args) >= 2 && args[0] == "-n" {
		if args[1] != f.namespace {
			return nil, fmt.Errorf("unexpected namespace %q", args[1])
		}
		args = args[2:]
	}
	switch {
	case len(args) >= 2 && args[0] == "auth" && args[1] == "whoami":
		if f.whoamiErr {
			return nil, &kubectlError{stderr: "error: the server doesn't have a resource type \"selfsubjectreviews\"", err: errors.New("exit status 1")}
		}
		return []byte(f.username), nil
	case len(args) == 5 && args[0] == "get" && args[1] == rolloutResource:
		uid, ok := f.rollouts[args[2]]
		if !ok {
			return nil, notFound(rolloutResource, args[2])
		}
		ro := map[string]any{"metadata": map[string]any{"name": args[2], "uid": uid}}
		var cands []map[string]string
		for _, c := range f.candidates {
			cands = append(cands, map[string]string{"tag": c})
		}
		ro["status"] = map[string]any{"candidates": cands}
		return json.Marshal(ro)
	case len(args) == 5 && args[0] == "get" && args[1] == approvalResource:
		ap, ok := f.approvals[args[2]]
		if !ok {
			return nil, notFound(approvalResource, args[2])
		}
		return json.Marshal(ap)
	case len(args) == 4 && args[0] == "get" && args[1] == approvalResource:
		items := []*rolloutApproval{}
		for _, a := range f.approvals {
			items = append(items, a)
		}
		return json.Marshal(map[string]any{"items": items})
	case len(args) == 3 && args[0] == "create" && args[1] == "-f" && args[2] == "-":
		ap := &rolloutApproval{}
		if err := json.Unmarshal(stdin, ap); err != nil {
			return nil, err
		}
		if _, ok := f.approvals[ap.Metadata.Name]; ok {
			return nil, &kubectlError{stderr: fmt.Sprintf("Error from server (AlreadyExists): error when creating \"STDIN\": rolloutapprovals.kuberik.com %q already exists", ap.Metadata.Name), err: errors.New("exit status 1")}
		}
		f.clock++
		ap.Metadata.CreationTimestamp = fmt.Sprintf("2026-12-11T10:00:%02dZ", f.clock)
		f.approvals[ap.Metadata.Name] = ap
		return []byte(approvalResource + "/" + ap.Metadata.Name + " created\n"), nil
	case len(args) == 3 && args[0] == "delete" && args[1] == approvalResource:
		if _, ok := f.approvals[args[2]]; !ok {
			return nil, notFound(approvalResource, args[2])
		}
		delete(f.approvals, args[2])
		return nil, nil
	}
	return nil, fmt.Errorf("fake kubectl: unexpected call %q", strings.Join(args, " "))
}

func (f *fakeCluster) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// The contract examples shared with rollout-dashboard (ApprovalName) and
// rollout-controller hack/migrate-approval-gates.sh: the CLI, the dashboard
// and the migration script must name the approval of a build identically.
func TestApprovalNameContractExamples(t *testing.T) {
	long := "v" + strings.Repeat("a", 300)
	cases := []struct{ rollout, version, want string }{
		{"hello-world", "1.4.0", "hello-world-1-4-0"},
		{"checkout", "v1.42.0", "checkout-v1-42-0"},
		{"checkout", "V1.42.0+Build_7", "checkout-v1-42-0-build-7"},
		{"checkout", "1.0.0-", "checkout-1-0-0"},
		{"checkout", "v1-\u00e9", "checkout-v1"},
		{"checkout", "v1\u00e9x", "checkout-v1--x"},
		// printf %s "$V" | sha256sum | cut -c1-8 gives 42c4c913.
		{"checkout", long, "checkout-v" + strings.Repeat("a", 44) + "-42c4c913"},
		// n[:54] ends in the "-" that "." sanitises to; it is stripped before the hash.
		{"checkout", strings.Repeat("a", 44) + "." + strings.Repeat("b", 30), "checkout-" + strings.Repeat("a", 44) + "-" + sha8(strings.Repeat("a", 44)+"."+strings.Repeat("b", 30))},
	}
	for _, tc := range cases {
		got := approvalName(tc.rollout, tc.version)
		if got != tc.want {
			t.Errorf("approvalName(%q, %.20q) = %q, want %q", tc.rollout, tc.version, got, tc.want)
		}
		if len(got) > 63 {
			t.Errorf("name %q longer than 63", got)
		}
	}
}

func sha8(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

func TestApproverIdentity(t *testing.T) {
	cases := map[string]string{
		"emma.clarke@acme.com\n":            "emma.clarke@acme.com",
		"system:serviceaccount:ci:deployer": "",
		"":                                  "",
		"kubernetes-admin":                  "kubernetes-admin",
	}
	for in, want := range cases {
		if got := approverIdentity(in); got != want {
			t.Errorf("approverIdentity(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestApproveCreatesRolloutApproval(t *testing.T) {
	f := newFakeCluster()
	f.candidates = []string{"1.4.0"}
	var out, errOut bytes.Buffer
	if err := approveVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	ap, ok := f.approvals["hello-world-1-4-0"]
	if !ok {
		t.Fatalf("no RolloutApproval hello-world-1-4-0; have %v", f.approvals)
	}
	if ap.APIVersion != "kuberik.com/v1alpha1" || ap.Kind != "RolloutApproval" {
		t.Errorf("type = %s %s", ap.APIVersion, ap.Kind)
	}
	if ap.Metadata.Namespace != "hello-world" {
		t.Errorf("namespace = %q", ap.Metadata.Namespace)
	}
	if ap.Spec.RolloutRef.Name != "hello-world" || ap.Spec.Version != "1.4.0" {
		t.Errorf("spec = %+v", ap.Spec)
	}
	if got := ap.Metadata.Annotations[annotationApprovalBy]; got != "emma.clarke@acme.com" {
		t.Errorf("by = %q", got)
	}
	want := ownerReference{APIVersion: "kuberik.com/v1alpha1", Kind: "Rollout", Name: "hello-world", UID: "uid-123"}
	if len(ap.Metadata.OwnerReferences) != 1 || ap.Metadata.OwnerReferences[0] != want {
		t.Errorf("ownerReferences = %+v, want [%+v]", ap.Metadata.OwnerReferences, want)
	}
	if got := out.String(); got != "rolloutapprovals.kuberik.com/hello-world-1-4-0 created\n" {
		t.Errorf("stdout = %q", got)
	}
	if strings.Contains(errOut.String(), "not a current release candidate") {
		t.Errorf("unexpected candidate note: %q", errOut.String())
	}
	// The old behaviour patched the gate; nothing may touch RolloutGates now.
	for _, c := range f.calls {
		if strings.Contains(c, "rolloutgate") || strings.Contains(c, "patch") {
			t.Errorf("unexpected call %q", c)
		}
	}
}

func TestApproveIsIdempotent(t *testing.T) {
	f := newFakeCluster()
	var out, errOut bytes.Buffer
	if err := approveVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("first approve: %v", err)
	}
	f.username = "james.porter@acme.com"
	out.Reset()
	errOut.Reset()
	if err := approveVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("second approve: %v", err)
	}
	if got := out.String(); got != "rolloutapprovals.kuberik.com/hello-world-1-4-0 unchanged\n" {
		t.Errorf("stdout = %q", got)
	}
	if !strings.Contains(errOut.String(), "already approved by emma.clarke@acme.com") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if got := f.approvals["hello-world-1-4-0"].Metadata.Annotations[annotationApprovalBy]; got != "emma.clarke@acme.com" {
		t.Errorf("by changed to %q", got)
	}
}

func TestApproveNameCollision(t *testing.T) {
	f := newFakeCluster()
	// "1.4.0" and "1-4-0" sanitise to the same name.
	other := newRolloutApproval("hello-world", "hello-world", "uid-123", "1-4-0", "")
	f.approvals[other.Metadata.Name] = other
	err := approveVersion(f.run, &bytes.Buffer{}, &bytes.Buffer{}, "hello-world", "hello-world", "1.4.0")
	if !errors.Is(err, errApprovalCollision) {
		t.Fatalf("err = %v, want errApprovalCollision", err)
	}
}

func TestApproveServiceAccountAndUnknownUser(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(*fakeCluster)
		stderr string
	}{
		{"service account", func(f *fakeCluster) { f.username = "system:serviceaccount:ci:deployer" }, ""},
		{"whoami fails", func(f *fakeCluster) { f.whoamiErr = true }, "could not resolve your username"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCluster()
			tc.setup(f)
			var errOut bytes.Buffer
			if err := approveVersion(f.run, &bytes.Buffer{}, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
				t.Fatalf("approve: %v", err)
			}
			ap := f.approvals["hello-world-1-4-0"]
			if ap == nil {
				t.Fatal("approval not created")
			}
			if _, ok := ap.Metadata.Annotations[annotationApprovalBy]; ok {
				t.Errorf("by annotation set: %v", ap.Metadata.Annotations)
			}
			if !strings.Contains(errOut.String(), tc.stderr) {
				t.Errorf("stderr = %q, want %q", errOut.String(), tc.stderr)
			}
		})
	}
}

func TestApproveNotACandidateNotes(t *testing.T) {
	f := newFakeCluster()
	f.candidates = []string{"1.3.0"}
	var errOut bytes.Buffer
	if err := approveVersion(f.run, &bytes.Buffer{}, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !strings.Contains(errOut.String(), "1.4.0 is not a current release candidate of hello-world") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if f.approvals["hello-world-1-4-0"] == nil {
		t.Error("a future version must still be approved")
	}
}

func TestApproveMissingRollout(t *testing.T) {
	f := newFakeCluster()
	err := approveVersion(f.run, &bytes.Buffer{}, &bytes.Buffer{}, "hello-world", "nope", "1.4.0")
	if err == nil || !strings.Contains(err.Error(), `rollout "nope" not found`) {
		t.Fatalf("err = %v", err)
	}
	if f.called("-n hello-world create") {
		t.Error("created an approval for a missing rollout")
	}
}

func TestRejectDeletesOwnApproval(t *testing.T) {
	f := newFakeCluster()
	if err := approveVersion(f.run, &bytes.Buffer{}, &bytes.Buffer{}, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	var out, errOut bytes.Buffer
	if err := revokeVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if _, ok := f.approvals["hello-world-1-4-0"]; ok {
		t.Error("approval still exists")
	}
	if got := out.String(); got != "rolloutapprovals.kuberik.com/hello-world-1-4-0 deleted\n" {
		t.Errorf("stdout = %q", got)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestRejectReportsOtherApprovals(t *testing.T) {
	f := newFakeCluster()
	if err := approveVersion(f.run, &bytes.Buffer{}, &bytes.Buffer{}, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	git := newRolloutApproval("hello-world", "hello-world", "uid-123", "1.4.0", "james.porter@acme.com")
	git.Metadata.Name = "release-1-4-0-from-git"
	f.approvals[git.Metadata.Name] = git
	var out, errOut bytes.Buffer
	if err := revokeVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if _, ok := f.approvals["release-1-4-0-from-git"]; !ok {
		t.Error("reject deleted an approval it did not create")
	}
	if _, ok := f.approvals["hello-world-1-4-0"]; ok {
		t.Error("own approval still exists")
	}
	want := "1.4.0 of hello-world is still approved by:\n  rolloutapprovals.kuberik.com/release-1-4-0-from-git (by james.porter@acme.com)\n"
	if !strings.HasPrefix(errOut.String(), want) {
		t.Errorf("stderr = %q, want prefix %q", errOut.String(), want)
	}
}

func TestRejectLeavesCollidingApproval(t *testing.T) {
	f := newFakeCluster()
	other := newRolloutApproval("hello-world", "hello-world", "uid-123", "1-4-0", "")
	f.approvals[other.Metadata.Name] = other
	var out, errOut bytes.Buffer
	if err := revokeVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if _, ok := f.approvals["hello-world-1-4-0"]; !ok {
		t.Error("reject deleted an approval of a different version")
	}
	if f.called("-n hello-world delete") {
		t.Error("unexpected delete")
	}
	if !strings.Contains(errOut.String(), "nothing to withdraw") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestRejectWithoutApprovalSucceeds(t *testing.T) {
	f := newFakeCluster()
	var out, errOut bytes.Buffer
	if err := revokeVersion(f.run, &out, &errOut, "hello-world", "hello-world", "1.4.0"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "1.4.0 of hello-world has no approval") {
		t.Errorf("stdout = %q stderr = %q", out.String(), errOut.String())
	}
}

// TestApproveCommandWiring runs the cobra command end to end against the fake.
func TestApproveCommandWiring(t *testing.T) {
	// requireKubectl only looks kubectl up; a stub on PATH is enough.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := newFakeCluster()
	prev := approvalRunner
	approvalRunner = f.run
	defer func() { approvalRunner = prev; namespace = "default" }()

	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"approve", "hello-world", "1.4.0", "-n", "hello-world"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if f.approvals["hello-world-1-4-0"] == nil {
		t.Fatal("approve did not create the RolloutApproval")
	}
	rootCmd.SetArgs([]string{"reject", "hello-world", "1.4.0", "-n", "hello-world"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if f.approvals["hello-world-1-4-0"] != nil {
		t.Fatal("reject did not delete the RolloutApproval")
	}
	if got := out.String(); got != "rolloutapprovals.kuberik.com/hello-world-1-4-0 created\nrolloutapprovals.kuberik.com/hello-world-1-4-0 deleted\n" {
		t.Errorf("stdout = %q", got)
	}
}

// TestRunKubectl checks the real runner against a stub kubectl: --kubeconfig
// is passed, stdin reaches kubectl, and a server error keeps its reason.
func TestRunKubectl(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *missing*) echo 'Error from server (NotFound): rolloutapprovals.kuberik.com "missing" not found' >&2; exit 1 ;;
  *create*) echo "args: $*"; cat ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	prev, prevCtx := kubeconfig, kubeContext
	kubeconfig, kubeContext = "/home/me/.kube/other", "prod-eu"
	defer func() { kubeconfig, kubeContext = prev, prevCtx }()

	out, err := runKubectl([]byte("MANIFEST"), "-n", "hello-world", "create", "-f", "-")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got, want := string(out), "args: --kubeconfig /home/me/.kube/other --context prod-eu -n hello-world create -f -\nMANIFEST"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	_, err = runKubectl(nil, "-n", "hello-world", "get", approvalResource, "missing", "-o", "json")
	if !isNotFound(err) || isAlreadyExists(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
	if err == nil || !strings.Contains(err.Error(), `"missing" not found`) {
		t.Errorf("error text lost: %v", err)
	}
}
