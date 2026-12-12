package main

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// TestRootCommand verifies the root command exposes its subcommands.
func TestRootCommand(t *testing.T) {
	want := []string{
		"version", "install", "uninstall", "check", "get",
		"approve", "reject", "completion",
		"suspend", "resume", "describe", "logs", "events", "tree", "init",
		"bootstrap",
	}
	// Init subkinds the user can pass.
	for _, sub := range []string{"rollout", "gate", "schedule", "healthcheck", "app"} {
		if _, _, err := rootCmd.Find([]string{"init", sub}); err != nil {
			t.Errorf("init %q not registered: %v", sub, err)
		}
	}
	for _, name := range want {
		if _, _, err := rootCmd.Find([]string{name}); err != nil {
			t.Errorf("subcommand %q not registered: %v", name, err)
		}
	}
}

// TestVersionCommand verifies the version command prints the build version.
func TestVersionCommand(t *testing.T) {
	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(out)
	rootCmd.SetArgs([]string{"version"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("version command failed: %v", err)
	}
	// version subcommand currently writes to os.Stdout directly, so we just
	// confirm the command resolved and executed without error.
}

// TestApproveRequiresArg ensures `approve` rejects missing arguments.
func TestApproveRequiresArg(t *testing.T) {
	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(out)
	rootCmd.SetArgs([]string{"approve"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for missing arguments")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Errorf("unexpected error: %v", err)
	}
}

// TestCompletionInvalidShell rejects unknown shells.
func TestCompletionInvalidShell(t *testing.T) {
	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(out)
	rootCmd.SetArgs([]string{"completion", "tcsh"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected error for unsupported shell")
	}
}

// TestScopeFlags verifies the get-command scope helper honors --all-namespaces.
func TestScopeFlags(t *testing.T) {
	namespace = "demo"
	allNamespaces = false
	args := scope()
	if got, want := strings.Join(args, " "), "-n demo"; got != want {
		t.Errorf("scope() = %q, want %q", got, want)
	}

	allNamespaces = true
	args = scope()
	if got, want := strings.Join(args, " "), "--all-namespaces"; got != want {
		t.Errorf("scope(all) = %q, want %q", got, want)
	}
	// reset so other tests are not affected
	allNamespaces = false
}

// TestReportError: errors are printed unless already reported.
func TestReportError(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"plain", errors.New(`--git-url is required`), "Error: --git-url is required\n"},
		{"already reported", errReported, ""},
		{"kubectl printed its own", fmt.Errorf("get: %w", exitErr), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			reportError(&out, tc.err)
			if out.String() != tc.want {
				t.Errorf("got %q, want %q", out.String(), tc.want)
			}
		})
	}
}

// TestInitAppErrorIsReturned: a missing argument comes back as an error main
// prints, not a silent exit 1.
func TestInitAppErrorIsReturned(t *testing.T) {
	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(out)
	rootCmd.SetArgs([]string{"init", "app"})
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("init app without NAME succeeded")
	}
	var buf bytes.Buffer
	reportError(&buf, err)
	if !strings.HasPrefix(buf.String(), "Error: ") || !strings.Contains(buf.String(), "arg") {
		t.Errorf("printed %q, want the missing argument", buf.String())
	}
}

// TestKubectlGlobalArgs: --kubeconfig and --context reach every kubectl call.
func TestKubectlGlobalArgs(t *testing.T) {
	prev, prevCtx := kubeconfig, kubeContext
	defer func() { kubeconfig, kubeContext = prev, prevCtx }()
	kubeconfig, kubeContext = "", ""
	if got := kubectl("get", "pods").Args; strings.Join(got[1:], " ") != "get pods" {
		t.Errorf("no flags: args = %v", got)
	}
	kubeconfig, kubeContext = "/k/cfg", "staging"
	if got := strings.Join(kubectl("get", "pods").Args[1:], " "); got != "--kubeconfig /k/cfg --context staging get pods" {
		t.Errorf("args = %q", got)
	}
	if f := rootCmd.PersistentFlags().Lookup("context"); f == nil {
		t.Error("--context is not a global flag")
	}
}
