package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
)

// Manual approvals in the 0.10 model: approving a build of a Rollout means
// creating a RolloutApproval for (rollout, version). The rollout-controller
// turns approvals into the allowedVersions of the gates its ApprovalPolicies
// own, and an admission policy refuses hand edits to those gates. This file
// mirrors what the rollout-dashboard does for its Approve button
// (rollout-dashboard pkg/kubernetes/approvals.go), so the CLI and the
// dashboard land on the same object for the same build.

const (
	// annotationApprovalBy records who approved. The admission policy
	// kuberik-rolloutapproval-by makes it equal to the requesting user.
	annotationApprovalBy = "approval.kuberik.com/by"

	kuberikAPIVersion     = "kuberik.com/v1alpha1"
	rolloutResource       = "rollouts.kuberik.com"
	approvalResource      = "rolloutapprovals.kuberik.com"
	serviceAccountPrefix  = "system:serviceaccount:"
	maxApprovalNameLength = 63
)

// errApprovalCollision is returned when the deterministic RolloutApproval
// name is already taken by an approval of a different rollout or version.
var errApprovalCollision = errors.New("a RolloutApproval with this name already exists for a different rollout or version")

// approvalName returns the deterministic RolloutApproval name for a rollout
// and a version tag. It MUST stay byte for byte identical with
// ApprovalName in rollout-dashboard and hack/migrate-approval-gates.sh in
// rollout-controller:
//
//  1. s = version sanitised byte by byte, ASCII only: A-Z lowercased,
//     [a-z0-9-] kept, every other byte becomes "-".
//  2. n = rollout + "-" + s, trailing "-" stripped.
//  3. len(n) <= 63: n.
//  4. otherwise: first 54 chars of n with trailing "-" and "." stripped,
//     then "-" + first 8 hex chars of sha256(version).
func approvalName(rollout, version string) string {
	var b strings.Builder
	for i := 0; i < len(version); i++ {
		ch := version[i]
		switch {
		case ch >= 'A' && ch <= 'Z':
			b.WriteByte(ch + ('a' - 'A'))
		case (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-':
			b.WriteByte(ch)
		default:
			b.WriteByte('-')
		}
	}
	n := strings.TrimRight(rollout+"-"+b.String(), "-")
	if len(n) <= maxApprovalNameLength {
		return n
	}
	sum := sha256.Sum256([]byte(version))
	return strings.TrimRight(n[:54], "-.") + "-" + hex.EncodeToString(sum[:])[:8]
}

// approverIdentity is the approval.kuberik.com/by value for a username: the
// username itself unless it is empty or a service account (the dashboard's
// rule, shared with rollout.kuberik.com/deploy-user).
func approverIdentity(username string) string {
	username = strings.TrimSpace(username)
	if username == "" || strings.HasPrefix(username, serviceAccountPrefix) {
		return ""
	}
	return username
}

// kubectlRunner runs kubectl with args, feeding stdin when non-nil, and
// returns its stdout. A failed run returns a *kubectlError. Tests replace it
// with a fake API server.
type kubectlRunner func(stdin []byte, args ...string) ([]byte, error)

// kubectlError is a failed kubectl run with its stderr kept for inspection.
type kubectlError struct {
	args   []string
	stderr string
	err    error
}

func (e *kubectlError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = e.err.Error()
	}
	return fmt.Sprintf("kubectl %s: %s", strings.Join(e.args, " "), msg)
}

func (e *kubectlError) Unwrap() error { return e.err }

func isKubectlReason(err error, reason string) bool {
	var ke *kubectlError
	return errors.As(err, &ke) && strings.Contains(ke.stderr, "("+reason+")")
}

func isNotFound(err error) bool      { return isKubectlReason(err, "NotFound") }
func isAlreadyExists(err error) bool { return isKubectlReason(err, "AlreadyExists") }

// runKubectl is the real kubectlRunner. It honors --kubeconfig.
func runKubectl(stdin []byte, args ...string) ([]byte, error) {
	full := []string{}
	if kubeconfig != "" {
		full = append(full, "--kubeconfig", kubeconfig)
	}
	full = append(full, args...)
	cmd := exec.Command("kubectl", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		return nil, &kubectlError{args: args, stderr: stderr.String(), err: err}
	}
	return stdout.Bytes(), nil
}

// rolloutApproval is the subset of a RolloutApproval the CLI writes and reads.
type rolloutApproval struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Metadata   approvalMeta   `json:"metadata"`
	Spec       approvalSpecV1 `json:"spec"`
}

type approvalMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	OwnerReferences   []ownerReference  `json:"ownerReferences,omitempty"`
	CreationTimestamp string            `json:"creationTimestamp,omitempty"`
}

type ownerReference struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	UID        string `json:"uid"`
}

type approvalSpecV1 struct {
	RolloutRef struct {
		Name string `json:"name"`
	} `json:"rolloutRef"`
	Version string `json:"version"`
}

// rolloutView is the subset of a Rollout approve reads.
type rolloutView struct {
	Metadata struct {
		UID string `json:"uid"`
	} `json:"metadata"`
	Status struct {
		Candidates []struct {
			Tag string `json:"tag"`
		} `json:"candidates"`
		ReleaseCandidates []struct {
			Tag string `json:"tag"`
		} `json:"releaseCandidates"`
	} `json:"status"`
}

func (r *rolloutView) isCandidate(version string) bool {
	for _, c := range r.Status.Candidates {
		if c.Tag == version {
			return true
		}
	}
	for _, c := range r.Status.ReleaseCandidates {
		if c.Tag == version {
			return true
		}
	}
	return false
}

// newRolloutApproval builds the RolloutApproval the dashboard would create
// for the same build: deterministic name, an ownerReference to the Rollout
// (so it is garbage collected with it) and the approver in
// approval.kuberik.com/by when known.
func newRolloutApproval(namespace, rollout, uid, version, by string) *rolloutApproval {
	ap := &rolloutApproval{
		APIVersion: kuberikAPIVersion,
		Kind:       "RolloutApproval",
		Metadata: approvalMeta{
			Name:      approvalName(rollout, version),
			Namespace: namespace,
			OwnerReferences: []ownerReference{{
				APIVersion: kuberikAPIVersion,
				Kind:       "Rollout",
				Name:       rollout,
				UID:        uid,
			}},
		},
	}
	ap.Spec.RolloutRef.Name = rollout
	ap.Spec.Version = version
	if by != "" {
		ap.Metadata.Annotations = map[string]string{annotationApprovalBy: by}
	}
	return ap
}

// approveVersion creates the RolloutApproval for (rollout, version) in
// namespace. An existing approval of the same build is success; one of a
// different build under the same name is errApprovalCollision. Results go to
// stdout in kubectl's "kind/name verb" form; notes go to stderr.
func approveVersion(run kubectlRunner, stdout, stderr io.Writer, namespace, rollout, version string) error {
	if strings.TrimSpace(version) == "" {
		return errors.New("version must not be empty")
	}
	raw, err := run(nil, "-n", namespace, "get", rolloutResource, rollout, "-o", "json")
	if err != nil {
		if isNotFound(err) {
			return fmt.Errorf("rollout %q not found in namespace %q", rollout, namespace)
		}
		return fmt.Errorf("reading rollout %s/%s: %w", namespace, rollout, err)
	}
	var ro rolloutView
	if err := json.Unmarshal(raw, &ro); err != nil {
		return fmt.Errorf("decoding rollout %s/%s: %w", namespace, rollout, err)
	}
	if ro.Metadata.UID == "" {
		return fmt.Errorf("rollout %s/%s has no uid", namespace, rollout)
	}
	if !ro.isCandidate(version) {
		fmt.Fprintf(stderr, "note: %s is not a current release candidate of %s; the approval takes effect once it is\n", version, rollout)
	}

	by := ""
	if out, err := run(nil, "auth", "whoami", "-o", "jsonpath={.status.userInfo.username}"); err != nil {
		fmt.Fprintf(stderr, "note: could not resolve your username (%v); creating the approval without %s\n", err, annotationApprovalBy)
	} else {
		by = approverIdentity(string(out))
	}

	ap := newRolloutApproval(namespace, rollout, ro.Metadata.UID, version, by)
	manifest, err := json.Marshal(ap)
	if err != nil {
		return fmt.Errorf("encoding RolloutApproval: %w", err)
	}
	ref := approvalResource + "/" + ap.Metadata.Name
	if _, err := run(manifest, "-n", namespace, "create", "-f", "-"); err != nil {
		if !isAlreadyExists(err) {
			return fmt.Errorf("creating RolloutApproval %s/%s: %w", namespace, ap.Metadata.Name, err)
		}
		existing, gerr := getApproval(run, namespace, ap.Metadata.Name)
		if gerr != nil {
			return fmt.Errorf("reading existing RolloutApproval %s/%s: %w", namespace, ap.Metadata.Name, gerr)
		}
		if existing.Spec.RolloutRef.Name != rollout || existing.Spec.Version != version {
			return fmt.Errorf("%w: %s/%s approves %q for %q", errApprovalCollision, namespace, ap.Metadata.Name, existing.Spec.Version, existing.Spec.RolloutRef.Name)
		}
		fmt.Fprintf(stdout, "%s unchanged\n", ref)
		if b := existing.Metadata.Annotations[annotationApprovalBy]; b != "" {
			fmt.Fprintf(stderr, "%s of %s was already approved by %s\n", version, rollout, b)
		}
		return nil
	}
	fmt.Fprintf(stdout, "%s created\n", ref)
	if by != "" {
		fmt.Fprintf(stderr, "approved %s of %s as %s\n", version, rollout, by)
	}
	return nil
}

// revokeVersion withdraws the approval of (rollout, version) that approve
// (or the dashboard) created: it deletes the deterministic-name
// RolloutApproval when it is for that build, and never touches approvals
// under other names. Other approvals that keep the version approved, such as
// ones committed to Git, are reported on stderr.
func revokeVersion(run kubectlRunner, stdout, stderr io.Writer, namespace, rollout, version string) error {
	if strings.TrimSpace(version) == "" {
		return errors.New("version must not be empty")
	}
	name := approvalName(rollout, version)
	deleted := false
	existing, err := getApproval(run, namespace, name)
	switch {
	case err == nil:
		if existing.Spec.RolloutRef.Name == rollout && existing.Spec.Version == version {
			if _, derr := run(nil, "-n", namespace, "delete", approvalResource, name); derr != nil && !isNotFound(derr) {
				return fmt.Errorf("deleting RolloutApproval %s/%s: %w", namespace, name, derr)
			}
			deleted = true
			fmt.Fprintf(stdout, "%s/%s deleted\n", approvalResource, name)
		}
	case isNotFound(err):
	default:
		return fmt.Errorf("reading RolloutApproval %s/%s: %w", namespace, name, err)
	}

	remaining, err := listApprovals(run, namespace, rollout, version)
	if err != nil {
		return err
	}
	var others []rolloutApproval
	for _, a := range remaining {
		if !(deleted && a.Metadata.Name == name) {
			others = append(others, a)
		}
	}
	if len(others) > 0 {
		fmt.Fprintf(stderr, "%s of %s is still approved by:\n", version, rollout)
		for _, a := range others {
			if b := a.Metadata.Annotations[annotationApprovalBy]; b != "" {
				fmt.Fprintf(stderr, "  %s/%s (by %s)\n", approvalResource, a.Metadata.Name, b)
			} else {
				fmt.Fprintf(stderr, "  %s/%s\n", approvalResource, a.Metadata.Name)
			}
		}
		fmt.Fprintln(stderr, "delete those to withdraw the approval")
		return nil
	}
	if !deleted {
		fmt.Fprintf(stderr, "%s of %s has no approval; nothing to withdraw\n", version, rollout)
	}
	return nil
}

func getApproval(run kubectlRunner, namespace, name string) (*rolloutApproval, error) {
	raw, err := run(nil, "-n", namespace, "get", approvalResource, name, "-o", "json")
	if err != nil {
		return nil, err
	}
	ap := &rolloutApproval{}
	if err := json.Unmarshal(raw, ap); err != nil {
		return nil, fmt.Errorf("decoding RolloutApproval %s/%s: %w", namespace, name, err)
	}
	return ap, nil
}

// listApprovals returns the approvals of one build, oldest first.
func listApprovals(run kubectlRunner, namespace, rollout, version string) ([]rolloutApproval, error) {
	raw, err := run(nil, "-n", namespace, "get", approvalResource, "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("listing RolloutApprovals in %s: %w", namespace, err)
	}
	var list struct {
		Items []rolloutApproval `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decoding RolloutApproval list: %w", err)
	}
	var out []rolloutApproval
	for _, a := range list.Items {
		if a.Spec.RolloutRef.Name == rollout && a.Spec.Version == version {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Metadata.CreationTimestamp != out[j].Metadata.CreationTimestamp {
			return out[i].Metadata.CreationTimestamp < out[j].Metadata.CreationTimestamp
		}
		return out[i].Metadata.Name < out[j].Metadata.Name
	})
	return out, nil
}

// approvalRunner is the kubectlRunner the approve and reject commands use.
// Tests replace it.
var approvalRunner kubectlRunner = runKubectl
