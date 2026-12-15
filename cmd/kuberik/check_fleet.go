package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// fleetChecks are the checks across clusters: hub and names, hub-to-spoke
// reachability, and Environments that must agree between clusters.
func fleetChecks(ctx context.Context, cs []*cluster, r remotes, now time.Time) []finding {
	var live []*cluster
	for _, c := range cs {
		if c.err == nil {
			live = append(live, c)
		}
	}
	var out []finding
	out = append(out, checkHubAndNames(live)...)
	out = append(out, checkSpokes(ctx, live, r, now)...)
	out = append(out, checkEnvironmentsAgree(ctx, live)...)
	return out
}

const fleet = "fleet"

func clusterNames(cs []*cluster) string {
	n := make([]string, len(cs))
	for i, c := range cs {
		n[i] = c.name()
	}
	return strings.Join(n, ", ")
}

// groupFleets splits the clusters into fleets and standalone clusters. A
// spoke (dashboard hubUrl set) belongs to the hub whose dashboard url equals
// its hubUrl; when no checked hub matches and exactly one hub is checked, it
// joins that one so a mistyped hubUrl is reported. A hub without spokes is
// standalone. A spoke whose hub is not among the checked clusters is a fleet
// of its own, so its hub link is still checked.
func groupFleets(cs []*cluster) (fleets [][]*cluster, alone []*cluster) {
	trim := func(u string) string { return strings.TrimSuffix(u, "/") }
	var hubs []*cluster
	for _, c := range cs {
		if c.err == nil && c.hasDashboard() && c.info["hubUrl"] == "" {
			hubs = append(hubs, c)
		}
	}
	members := map[*cluster][]*cluster{} // hub -> spokes
	placed := map[*cluster]bool{}
	for _, c := range cs {
		if c.err != nil || !c.hasDashboard() || c.info["hubUrl"] == "" {
			continue
		}
		var hub *cluster
		for _, h := range hubs {
			if h.info["url"] != "" && trim(h.info["url"]) == trim(c.info["hubUrl"]) {
				hub = h
			}
		}
		if hub == nil && len(hubs) == 1 {
			hub = hubs[0]
		}
		if hub == nil {
			continue
		}
		members[hub] = append(members[hub], c)
		placed[c] = true
	}
	for _, c := range cs {
		switch spokes := members[c]; {
		case len(spokes) > 0:
			fleets = append(fleets, append([]*cluster{c}, spokes...))
		case placed[c]:
		case c.err == nil && c.hasDashboard() && c.info["hubUrl"] != "":
			fleets = append(fleets, []*cluster{c}) // orphan spoke
		default:
			alone = append(alone, c)
		}
	}
	return fleets, alone
}

func checkHubAndNames(cs []*cluster) []finding {
	var hubs, dash []*cluster
	for _, c := range cs {
		if !c.hasDashboard() {
			continue
		}
		dash = append(dash, c)
		if c.info["hubUrl"] == "" {
			hubs = append(hubs, c)
		}
	}
	var out []finding
	if len(dash) > 1 || (len(dash) == 1 && dash[0].info["hubUrl"] != "") {
		switch len(hubs) {
		case 0:
			out = append(out, finding{fail, fleet, "no hub: every dashboard has dashboard.hubUrl set", "unset dashboard.hubUrl on the cluster that should be the hub"})
		case 1:
			out = append(out, finding{pass, fleet, fmt.Sprintf("one hub (%s)", hubs[0].name()), ""})
		default:
			names := make([]string, len(hubs))
			for i, h := range hubs {
				names[i] = h.name()
			}
			out = append(out, finding{fail, fleet, fmt.Sprintf("%d hubs (%s)", len(hubs), strings.Join(names, ", ")), "set dashboard.hubUrl on every cluster except the hub"})
		}
	}

	if len(cs) > 1 {
		seen := map[string][]string{}
		var unnamed []string
		for _, c := range cs {
			if c.info["name"] == "" {
				unnamed = append(unnamed, c.context)
				continue
			}
			seen[c.info["name"]] = append(seen[c.info["name"]], c.context)
		}
		ok := len(unnamed) == 0
		if len(unnamed) > 0 {
			out = append(out, finding{fail, fleet, "no cluster name on " + strings.Join(unnamed, ", "), "set dashboard.clusterName in the chart values"})
		}
		for _, n := range sortedKeys(seen) {
			if ctxs := seen[n]; len(ctxs) > 1 {
				ok = false
				out = append(out, finding{fail, fleet, fmt.Sprintf("cluster name %q used by %s", n, strings.Join(ctxs, ", ")), "give each cluster its own dashboard.clusterName"})
			}
		}
		if ok {
			out = append(out, finding{pass, fleet, "cluster names are set and unique", ""})
		}
	}
	return out
}

func checkSpokes(ctx context.Context, cs []*cluster, r remotes, now time.Time) []finding {
	var hub *cluster
	for _, c := range cs {
		if c.hasDashboard() && c.info["hubUrl"] == "" {
			if hub != nil {
				return nil // reported by checkHubAndNames
			}
			hub = c
		}
	}
	var out []finding
	for _, s := range cs {
		hubURL := s.info["hubUrl"]
		if hubURL == "" || !s.hasDashboard() {
			continue
		}
		from := "hub"
		if hub != nil {
			from = hub.name()
			if u := hub.info["url"]; u != "" && strings.TrimSuffix(u, "/") != strings.TrimSuffix(hubURL, "/") {
				out = append(out, finding{fail, s.name(), fmt.Sprintf("dashboard.hubUrl is %s but the hub serves %s", hubURL, u), "set dashboard.hubUrl to the hub's dashboard.url"})
			}
		}
		pair := from + " → " + s.name()
		url := s.info["url"]
		switch {
		case url == "":
			out = append(out, finding{fail, pair, "spoke has no dashboard.url, so the hub cannot tell it apart", "set dashboard.url on " + s.name()})
			continue
		case !strings.HasPrefix(url, "https://"):
			out = append(out, finding{fail, pair, fmt.Sprintf("dashboard URL %s is not HTTPS", url), "serve the spoke dashboard over HTTPS"})
			continue
		}
		p := r.dashboard(ctx, url)
		switch {
		case p.err != nil:
			out = append(out, finding{fail, pair, fmt.Sprintf("dashboard unreachable (%s: %v)", url, p.err), "fix the spoke's ingress or certificate"})
		case p.name != "" && p.name != s.name():
			out = append(out, finding{fail, pair, fmt.Sprintf("%s answers as cluster %q, not %q", url, p.name, s.name()), "point dashboard.url at this cluster's own dashboard"})
		case !p.expires.IsZero() && p.expires.Sub(now) < 14*24*time.Hour:
			out = append(out, finding{warn, pair, fmt.Sprintf("TLS certificate of %s expires %s", url, p.expires.Format("2006-01-02")), "renew it"})
		default:
			out = append(out, finding{pass, pair, url + " answers over valid TLS (checked from this machine)", ""})
		}
	}
	if hub != nil && hub.info["insecureSkipTLSVerify"] == "true" {
		out = append(out, finding{warn, hub.name(), "hub skips TLS verification for spokes", "remove dashboard.insecureSkipTLSVerify outside development"})
	}
	return out
}

// member is one Environment with the cluster it lives in.
type member struct {
	c *cluster
	e environment
}

func (m member) where() string { return m.c.name() + ":" + m.e.Metadata.key() }

func checkEnvironmentsAgree(ctx context.Context, cs []*cluster) []finding {
	byName := map[string][]member{}
	spellings := map[string]map[string][]string{} // tier -> spelling -> where
	for _, c := range cs {
		for _, e := range c.envs {
			byName[e.Spec.Name] = append(byName[e.Spec.Name], member{c, e})
			t := canonicalTier(e.Spec.Environment)
			if spellings[t] == nil {
				spellings[t] = map[string][]string{}
			}
			spellings[t][e.Spec.Environment] = append(spellings[t][e.Spec.Environment], c.name())
		}
	}
	if len(byName) == 0 {
		return nil
	}
	var out []finding
	problems := 0
	add := func(f finding) { problems++; out = append(out, f) }

	for _, name := range sortedKeys(byName) {
		ms := byName[name]
		scope := "environment " + name
		if v := disagree(ms, func(m member) string { return m.e.Spec.Backend.Project }); v != "" {
			add(finding{fail, scope, "backend.project differs: " + v, "use one GitHub repository per environment name"})
		}
		// Images are compared within a tier only: rendered manifests are
		// published as one artifact per environment (publishing-releases docs).
		byTier := map[string][]member{}
		for _, m := range ms {
			t := canonicalTier(m.e.Spec.Environment)
			byTier[t] = append(byTier[t], m)
		}
		for _, t := range sortedKeys(byTier) {
			if v := disagree(byTier[t], func(m member) string {
				return m.c.rolloutImage(ctx, m.e.Metadata.Namespace, m.e.Spec.RolloutRef.Name)
			}); v != "" {
				add(finding{fail, scope, t + " release source image differs: " + v, "point the " + t + " release sources of every cluster at the same image"})
			}
		}

		sites := map[string][]string{}
		waves := map[string]map[int32]bool{}
		for _, m := range ms {
			t := canonicalTier(m.e.Spec.Environment)
			k := t + "/" + m.c.site(m.e)
			sites[k] = append(sites[k], m.where())
			w := int32(1)
			if m.e.Spec.Wave != nil {
				w = *m.e.Spec.Wave
			}
			if waves[t] == nil {
				waves[t] = map[int32]bool{}
			}
			waves[t][w] = true
		}
		for _, k := range sortedKeys(sites) {
			if len(sites[k]) > 1 {
				add(finding{fail, scope, fmt.Sprintf("site %s is claimed by %s", k, strings.Join(sites[k], ", ")), "give each cluster its own spec.site"})
			}
		}
		for _, t := range sortedKeys(waves) {
			if gap := firstGap(waves[t]); gap > 0 {
				add(finding{fail, scope, fmt.Sprintf("%s has no wave %d (waves %s)", t, gap, waveList(waves[t])), "number waves 1, 2, 3 without gaps"})
			}
		}
	}

	for _, t := range sortedKeys(spellings) {
		if sp := spellings[t]; len(sp) > 1 {
			var parts []string
			for _, s := range sortedKeys(sp) {
				parts = append(parts, fmt.Sprintf("%q in %s", s, strings.Join(uniq(sp[s]), ", ")))
			}
			add(finding{fail, fleet, fmt.Sprintf("tier %s is spelled %s; GitHub shows them as separate environments", t, strings.Join(parts, " and ")), "use one spelling in spec.environment"})
		}
	}
	if problems == 0 {
		out = append(out, finding{pass, fleet, fmt.Sprintf("%d environment names agree across clusters (project, image, sites, waves, tiers)", len(byName)), ""})
	}
	return out
}

// disagree returns "a in x, y; b in z" when members do not share one value,
// else "".
func disagree(ms []member, val func(member) string) string {
	by := map[string][]string{}
	for _, m := range ms {
		by[val(m)] = append(by[val(m)], m.c.name())
	}
	if len(by) < 2 {
		return ""
	}
	var parts []string
	for _, v := range sortedKeys(by) {
		shown := v
		if shown == "" {
			shown = "(none)"
		}
		parts = append(parts, fmt.Sprintf("%s in %s", shown, strings.Join(uniq(by[v]), ", ")))
	}
	return strings.Join(parts, "; ")
}

func firstGap(waves map[int32]bool) int32 {
	var max int32
	for w := range waves {
		if w > max {
			max = w
		}
	}
	for w := int32(1); w < max; w++ {
		if !waves[w] {
			return w
		}
	}
	return 0
}

func waveList(waves map[int32]bool) string {
	var ws []int
	for w := range waves {
		ws = append(ws, int(w))
	}
	sort.Ints(ws)
	s := make([]string, len(ws))
	for i, w := range ws {
		s[i] = fmt.Sprint(w)
	}
	return strings.Join(s, ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func uniq(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
