package macos

import (
	"path/filepath"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

// LoadSourcesFromDisk reads cached subscriptions under <stateDir>/backend/subscriptions/*.yaml.
func LoadSourcesFromDisk(stateDir string, p policy.PolicyDocumentV3, meta map[string]SubscriptionRecord) ([]compiler.Source, error) {
	out := make([]compiler.Source, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		if !pr.Enabled {
			continue
		}
		sec := pr.Section
		if sec == "" {
			sec = pid
		}
		_ = meta[pid]
		subPath := filepath.Join(stateDir, "backend", "subscriptions", sec+".yaml")
		sub, err := compiler.ParseSubscriptionFile(subPath, pid, sec)
		if err != nil {
			continue
		}
		var quota policy.Quota
		if pr.Quota != nil {
			quota = *pr.Quota
		}
		out = append(out, compiler.SourceFromSubscription(sub, pr.Role, quota, nil))
	}
	return out, nil
}

// DiscoverPolicy inspects enabled subscription caches and builds or reconciles a v3 PolicyDocumentV3.
func DiscoverPolicy(stateDir string, subs map[string]SubscriptionRecord, existing *policy.PolicyDocumentV3, defaultProbes *prober.ProbePackage) (policy.PolicyDocumentV3, bool, error) {
	var inputs []policy.DiscoverInput
	for id, rec := range subs {
		if !rec.Enabled {
			continue
		}
		subPath := filepath.Join(stateDir, "backend", "subscriptions", id+".yaml")
		var names []string
		if sub, err := compiler.ParseSubscriptionFile(subPath, id, id); err == nil {
			for _, n := range sub.Nodes {
				names = append(names, n.Name)
			}
		}
		inputs = append(inputs, policy.DiscoverInput{
			ID: id, Section: id, Quota: rec.Quota, NodeNames: names,
		})
	}
	var probes []policy.ServiceProbe
	if defaultProbes != nil {
		for _, sp := range defaultProbes.Probes {
			if sp.Service == "gemini" && sp.Mode == "required" {
				probes = append(probes, policy.ServiceProbe{
					ID: sp.ID, Label: sp.Label, Service: sp.Service, Mode: sp.Mode, Kind: sp.Kind, TimeoutMS: sp.TimeoutMS,
				})
			}
		}
	}
	return policy.SynthesizePolicy("macos", "file:Original.json", inputs, existing, probes)
}
