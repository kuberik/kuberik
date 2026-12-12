package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// errNotFound is returned by kube.get when the named object does not exist.
var errNotFound = errors.New("not found")

// errNoKind is returned by kube.get when the cluster does not serve the
// resource type (its CRD is not installed).
var errNoKind = errors.New("resource type not served")

// kube reads one cluster. get runs `kubectl get <args> -o json` and decodes
// the result into out. check never writes to a cluster.
type kube interface {
	get(ctx context.Context, out any, args ...string) error
}

// kubectlCluster is a kube backed by kubectl for one kubeconfig context.
type kubectlCluster struct {
	kubeconfig string
	context    string
}

func (k kubectlCluster) base() []string {
	var a []string
	if k.kubeconfig != "" {
		a = append(a, "--kubeconfig", k.kubeconfig)
	}
	if k.context != "" {
		a = append(a, "--context", k.context)
	}
	return append(a, "--request-timeout=10s")
}

func (k kubectlCluster) get(ctx context.Context, out any, args ...string) error {
	full := append(append(k.base(), "get"), args...)
	full = append(full, "-o", "json")
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "kubectl", full...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return kubectlCheckError(stderr.String(), err)
	}
	return json.Unmarshal(stdout.Bytes(), out)
}

// kubectlCheckError maps kubectl's stderr to errNotFound / errNoKind, or keeps its
// first line as the message.
func kubectlCheckError(stderr string, err error) error {
	switch {
	case strings.Contains(stderr, "the server doesn't have a resource type"):
		return errNoKind
	case strings.Contains(stderr, "(NotFound)"):
		return errNotFound
	}
	msg := strings.TrimSpace(strings.SplitN(stderr, "\n", 2)[0])
	if msg == "" {
		return err
	}
	return errors.New(msg)
}

// kubeContexts lists the kubeconfig's context names.
func kubeContexts(ctx context.Context, kubeconfig string) ([]string, error) {
	args := []string{"config", "get-contexts", "-o", "name"}
	if kubeconfig != "" {
		args = append([]string{"--kubeconfig", kubeconfig}, args...)
	}
	out, err := exec.CommandContext(ctx, "kubectl", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("listing kube contexts: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// The shapes below are the few fields check reads, not full API types.

type objectMeta struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
}

func (m objectMeta) key() string { return m.Namespace + "/" + m.Name }

type list[T any] struct {
	Items []T `json:"items"`
}

type condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func findCondition(cs []condition, t string) *condition {
	for i := range cs {
		if cs[i].Type == t {
			return &cs[i]
		}
	}
	return nil
}

type deployment struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Replicas *int32 `json:"replicas"`
		Template struct {
			Spec struct {
				Containers []struct {
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ReadyReplicas int32 `json:"readyReplicas"`
	} `json:"status"`
}

func (d deployment) image() string {
	if c := d.Spec.Template.Spec.Containers; len(c) > 0 {
		return c[0].Image
	}
	return ""
}

func (d deployment) ready() bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	return want == 0 || d.Status.ReadyReplicas >= want
}

type named struct {
	Metadata objectMeta `json:"metadata"`
}

type configMap struct {
	Data map[string]string `json:"data"`
}

type secret struct {
	Data map[string][]byte `json:"data"`
}

type tagFilter struct {
	Pattern string `json:"pattern"`
	Extract string `json:"extract"`
}

// releaseSource is one OCIReleaseSource, HTTPReleaseSource or deprecated
// ReleaseSource (Kind tells them apart; the reader sets it, it is not decoded).
// The OCI fields sit at the top of spec, except on the deprecated kind, which
// nests them under spec.oci.
type releaseSource struct {
	Kind     string     `json:"-"`
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Image          string     `json:"image"`
		FilterTags     *tagFilter `json:"filterTags"`
		ImagePolicyRef *struct {
			Name string `json:"name"`
		} `json:"imagePolicyRef"`
		OCI *struct {
			Image          string     `json:"image"`
			FilterTags     *tagFilter `json:"filterTags"`
			ImagePolicyRef *struct {
				Name string `json:"name"`
			} `json:"imagePolicyRef"`
		} `json:"oci"`
	} `json:"spec"`
	Status struct {
		Newest *struct {
			Tag      string `json:"tag"`
			Revision string `json:"revision"`
		} `json:"newest"`
		Count        int32       `json:"count"`
		LastSyncTime string      `json:"lastSyncTime"`
		Conditions   []condition `json:"conditions"`
	} `json:"status"`
}

type imagePolicy struct {
	Spec struct {
		ImageRepositoryRef struct {
			Name string `json:"name"`
		} `json:"imageRepositoryRef"`
		FilterTags *tagFilter `json:"filterTags"`
	} `json:"spec"`
}

type imageRepository struct {
	Spec struct {
		Image string `json:"image"`
	} `json:"spec"`
}

type rollout struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		ReleaseSourceRef *struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"releaseSourceRef"`
	} `json:"spec"`
}

type environment struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		RolloutRef struct {
			Name string `json:"name"`
		} `json:"rolloutRef"`
		Name        string `json:"name"`
		Environment string `json:"environment"`
		Backend     struct {
			Type    string `json:"type"`
			Project string `json:"project"`
			Secret  string `json:"secret"`
		} `json:"backend"`
		Site string `json:"site"`
		Wave *int32 `json:"wave"`
	} `json:"spec"`
	Status struct {
		Wave *struct {
			Members []struct {
				Environment string `json:"environment"`
				Site        string `json:"site"`
			} `json:"members"`
		} `json:"wave"`
		Conditions []condition `json:"conditions"`
	} `json:"status"`
}
