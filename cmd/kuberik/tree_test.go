package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func treeFake() fakeKube {
	hc := func(ns, name string, labels map[string]string, healthy bool) obj {
		return obj{"metadata": testMeta(ns, name, labels, nil), "status": obj{"healthy": healthy}}
	}
	return fakeKube{objs: map[string]any{
		"rolloutgates.kuberik.com -n web": items(
			obj{"metadata": testMeta("web", "approval", nil, nil), "spec": obj{"rolloutRef": obj{"name": "web"}, "passing": false}},
			obj{"metadata": testMeta("web", "other", nil, nil), "spec": obj{"rolloutRef": obj{"name": "elsewhere"}, "passing": true}},
		),
		"healthchecks.kuberik.com -n web": items(
			hc("web", "web", map[string]string{"app": "web"}, true),
			hc("web", "unrelated", map[string]string{"app": "other"}, true),
			hc("web", "unlabelled", nil, true),
		),
		"healthchecks.kuberik.com -n monitoring": items(
			hc("monitoring", "slo", map[string]string{"app": "web"}, false),
		),
		"namespaces": items(
			obj{"metadata": obj{"name": "web", "labels": map[string]string{"team": "a"}}},
			obj{"metadata": obj{"name": "monitoring", "labels": map[string]string{"team": "a", "mon": "yes"}}},
			obj{"metadata": obj{"name": "other", "labels": map[string]string{"team": "b"}}},
		),
	}}
}

func treeOut(t *testing.T, k fakeKube, rolloutSpec obj) string {
	t.Helper()
	k.objs["rollouts.kuberik.com web -n web"] = obj{"metadata": testMeta("web", "web", nil, nil), "spec": rolloutSpec}
	var buf bytes.Buffer
	if err := printTree(context.Background(), &buf, k, "web", "web"); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// The HealthCheck init app writes carries a label; the Rollout selects it
// through healthCheckSelector.selector.matchLabels. HealthChecks have no
// rolloutRef, so tree must follow the selector.
func TestTreeShowsHealthChecksPickedBySelector(t *testing.T) {
	out := treeOut(t, treeFake(), obj{"healthCheckSelector": obj{"selector": obj{"matchLabels": obj{"app": "web"}}}})
	want := "Rollout/web\n├── Gates\n│   └── RolloutGate/approval (passing=false)\n└── HealthChecks\n    └── HealthCheck/web (healthy=true)\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestTreeNamespaceSelectorAndExpressions(t *testing.T) {
	out := treeOut(t, treeFake(), obj{"healthCheckSelector": obj{
		"selector":          obj{"matchExpressions": []obj{{"key": "app", "operator": "In", "values": []string{"web"}}}},
		"namespaceSelector": obj{"matchLabels": obj{"team": "a"}},
	}})
	for _, w := range []string{"HealthCheck/web (healthy=true)", "HealthCheck/monitoring/slo (healthy=false)"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
	if strings.Contains(out, "unrelated") || strings.Contains(out, "unlabelled") {
		t.Errorf("selector leaked other HealthChecks:\n%s", out)
	}
}

func TestTreeNoSelectorNoHealthChecks(t *testing.T) {
	out := treeOut(t, treeFake(), obj{})
	if strings.Contains(out, "HealthCheck/") {
		t.Errorf("no healthCheckSelector means no HealthChecks:\n%s", out)
	}
}

func TestLabelSelector(t *testing.T) {
	var s labelSelector
	if !s.matches(nil) {
		t.Error("empty selector matches everything")
	}
	s.MatchLabels = map[string]string{"a": "1"}
	if s.matches(map[string]string{"a": "2"}) || !s.matches(map[string]string{"a": "1", "b": "x"}) {
		t.Error("matchLabels")
	}
}
