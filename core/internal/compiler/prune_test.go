package compiler

import (
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func TestCompilePrunesUnreferencedRuleProvidersAndClampsProbeSlots(t *testing.T) {
	base := policy.BaseBundle{
		BundleVersion: 2,
		ID:            "base-v2",
		RuleProviders: map[string]map[string]any{
			"gemini-domain":         {"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/gemini-domain.mrs"},
			"direct-dns-only":       {"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/direct-dns-only.mrs"},
			"unreferenced-heavy-rs": {"type": "file", "behavior": "ipcidr", "format": "mrs", "path": "./rulesets/unreferenced-heavy-rs.mrs"},
		},
		Services: []policy.Service{
			{
				ID:            "gemini",
				DisplayName:   "Gemini",
				BusinessGroup: "overseas",
				DefaultEgress: "overseas",
				Rules:         []string{"RULE-SET,gemini-domain"},
			},
			{
				ID:            "cn-portal",
				DisplayName:   "CN Portal",
				BusinessGroup: "direct",
				DefaultEgress: "direct",
				DNSRuleSets:   []string{"direct-dns-only"},
				Rules:         []string{"DOMAIN-SUFFIX,portal.example"},
			},
		},
	}
	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "mobile", Enabled: true, BlockProxyQUIC: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "profile:recovery"},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"sg": {DisplayName: "SG", Mode: "automatic"},
		},
		ProviderRegions: map[string][]policy.ProviderRegion{
			"p1": {{Region: "sg", Filter: "SG"}},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
		Selection: policy.Selection{ProbeSlotCount: 4},
	}

	compiled, err := Compile(CompileOptions{
		Policy:                   p,
		Base:                     base,
		Sources:                  []Source{{ProviderID: "p1", Section: "p1", Nodes: []ProxyNode{{Name: "SG-1", Type: "vless", Server: "sg.example.net", Port: 443}}}},
		MaxProbeSlots:            1,
		OmitProbeListeners:       true,
		PruneUnusedRuleProviders: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.Manifest.Slots) != 1 {
		t.Fatalf("expected probe slots clamped to 1, got %d", len(compiled.Manifest.Slots))
	}
	if _, hasListeners := compiled.Config["listeners"]; hasListeners {
		t.Fatalf("expected OmitProbeListeners to suppress TCP listeners: %+v", compiled.Config["listeners"])
	}
	rps, _ := compiled.Config["rule-providers"].(map[string]any)
	if _, ok := rps["gemini-domain"]; !ok {
		t.Fatalf("referenced rule-set gemini-domain was pruned: %+v", rps)
	}
	if _, ok := rps["direct-dns-only"]; !ok {
		t.Fatalf("direct DNS rule-set direct-dns-only was pruned: %+v", rps)
	}
	if _, leaked := rps["unreferenced-heavy-rs"]; leaked {
		t.Fatalf("unreferenced rule-set remained in rule-providers: %+v", rps)
	}
}
