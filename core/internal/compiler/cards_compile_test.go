package compiler

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func TestUniversalServiceCardsCompileAndTTLAutoExpire(t *testing.T) {
	basePath := filepath.Join("..", "..", "..", "openwrt", "files", "etc", "opl-netfleet", "policy-sources", "base-v2.json")
	base, err := policy.LoadBaseV2(basePath)
	if err != nil {
		t.Fatalf("LoadBaseV2: %v", err)
	}

	ov := "overseas"
	cur := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"hong_kong": {DisplayName: "香港", Mode: "automatic", DisplayOrder: 10},
			"japan":     {DisplayName: "日本", Mode: "automatic", DisplayOrder: 30},
			"singapore": {DisplayName: "新加坡", Mode: "automatic", DisplayOrder: 40},
		},
		ProviderRegions: map[string][]policy.ProviderRegion{
			"p1": {
				{Region: "hong_kong", Filter: "HK"},
				{Region: "japan", Filter: "JP"},
				{Region: "singapore", Filter: "SG"},
			},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", DisplayOrder: 10, Enabled: true, Mode: "automatic"},
			"gemini":   {DisplayName: "Gemini", DisplayOrder: 20, Enabled: true, Mode: "automatic", FallbackEgress: &ov},
			"openai":   {DisplayName: "OpenAI", DisplayOrder: 25, Enabled: true, Mode: "automatic", FallbackEgress: &ov},
		},
	}

	sources := []Source{
		{
			ProviderID: "p1",
			Section:    "p1",
			Digest:     "d1",
			Nodes: []ProxyNode{
				{Name: "HK-01", Type: "ss", Server: "1.1.1.1", Port: 443, Raw: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
				{Name: "JP-01", Type: "ss", Server: "2.2.2.2", Port: 443, Raw: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
				{Name: "SG-01", Type: "ss", Server: "3.3.3.3", Port: 443, Raw: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
			},
		},
	}

	now := int64(1700000000)

	// 1. Temporarily override Xbox (preset direct) to Japan for 2 hours.
	withXboxTemp, targetEg, err := policy.ApplyServiceCardMutation(cur, base.Services, "xbox", policy.ServiceCardMutation{
		Activation: "temporary",
		TargetMode: "region",
		Region:     "japan",
		TTLSeconds: 7200,
	}, now)
	if err != nil {
		t.Fatalf("ApplyServiceCardMutation(xbox temp): %v", err)
	}
	if targetEg != "xbox" {
		t.Fatalf("expected targetEg=xbox, got %q", targetEg)
	}
	xboxEg := withXboxTemp.Egresses["xbox"]
	if !xboxEg.Enabled || !xboxEg.Temporary || xboxEg.ManualRegion != "japan" || xboxEg.FallbackEgress != nil {
		t.Fatalf("unexpected xbox egress: %+v", xboxEg)
	}

	// 2. Switch GitHub's base_trunk to "direct" and Steam's base_trunk to "overseas".
	withTrunks, _, err := policy.ApplyServiceCardMutation(withXboxTemp, base.Services, "github", policy.ServiceCardMutation{
		BaseTrunk: "direct",
	}, now)
	if err != nil {
		t.Fatalf("ApplyServiceCardMutation(github direct): %v", err)
	}
	withTrunks, _, err = policy.ApplyServiceCardMutation(withTrunks, base.Services, "steam", policy.ServiceCardMutation{
		BaseTrunk: "overseas",
	}, now)
	if err != nil {
		t.Fatalf("ApplyServiceCardMutation(steam overseas): %v", err)
	}

	// 3. Create a custom Service Card ("parsec-lab") on direct trunk with domain_suffix + ip_cidr.
	customName := "Parsec 远程"
	withCustom, _, err := policy.ApplyServiceCardMutation(withTrunks, base.Services, "parsec-lab", policy.ServiceCardMutation{
		DisplayName: &customName,
		BaseTrunk:   "direct",
		Rules: []policy.RoutingRule{
			{Kind: "domain_suffix", Value: "parsec.app"},
			{Kind: "ip_cidr", Value: "198.51.100.0/24"},
		},
	}, now)
	if err != nil {
		t.Fatalf("ApplyServiceCardMutation(custom): %v", err)
	}

	compiled, err := Compile(CompileOptions{
		Policy:  withCustom,
		Base:    base,
		Sources: sources,
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !slices.Contains(compiled.Manifest.Rules, "RULE-SET,xbox-domain,Xbox") {
		t.Fatalf("expected RULE-SET,xbox-domain,Xbox in compiled rules")
	}
	if !slices.Contains(compiled.Manifest.Rules, "RULE-SET,github-domain,DIRECT") {
		t.Fatalf("expected RULE-SET,github-domain,DIRECT in compiled rules")
	}
	if !slices.Contains(compiled.Manifest.Rules, "RULE-SET,steam-domain,海外加速") {
		t.Fatalf("expected RULE-SET,steam-domain,海外加速 in compiled rules")
	}
	if !slices.Contains(compiled.Manifest.Rules, "DOMAIN-SUFFIX,parsec.app,DIRECT") {
		t.Fatalf("expected DOMAIN-SUFFIX,parsec.app,DIRECT in compiled rules")
	}
	if !slices.Contains(compiled.Manifest.Rules, "IP-CIDR,198.51.100.0/24,DIRECT,no-resolve") {
		t.Fatalf("expected IP-CIDR,198.51.100.0/24,DIRECT,no-resolve in compiled rules")
	}
	// Custom card rules must appear after private-direct and before cn-direct.
	idxPrivate, idxCustom, idxCN := -1, -1, -1
	for i, r := range compiled.Manifest.Rules {
		if strings.HasPrefix(r, "RULE-SET,private-ip,") {
			idxPrivate = i
		}
		if r == "DOMAIN-SUFFIX,parsec.app,DIRECT" {
			idxCustom = i
		}
		if strings.HasPrefix(r, "RULE-SET,cn-domain,") {
			idxCN = i
		}
	}
	if !(idxPrivate >= 0 && idxCustom > idxPrivate && idxCN > idxCustom) {
		t.Fatalf("expected custom service between private-direct (%d) and cn-direct (%d), got %d", idxPrivate, idxCN, idxCustom)
	}

	// DirectServiceCIDRs must surface 198.51.100.0/24 for OpenWrt kernel bypass.
	directCIDRs := policy.DirectServiceCIDRs(withCustom, base.Services)
	if len(directCIDRs) != 1 || directCIDRs[0].Value != "198.51.100.0/24" {
		t.Fatalf("expected DirectServiceCIDRs=[198.51.100.0/24], got %+v", directCIDRs)
	}

	// 4. Advance clock past 2-hour TTL -> Xbox auto-expires back to DIRECT trunk!
	afterExpiry, expiredIDs, changed := policy.ExpireTemporaryOverrides(withCustom, base.Services, now+7201)
	if !changed || !slices.Equal(expiredIDs, []string{"xbox"}) {
		t.Fatalf("expected xbox to expire, changed=%v expired=%v", changed, expiredIDs)
	}
	if _, exists := afterExpiry.Egresses["xbox"]; exists {
		t.Fatalf("expected temporary xbox egress to be cleaned up on expiry")
	}
	recompiled, err := Compile(CompileOptions{
		Policy:  afterExpiry,
		Base:    base,
		Sources: sources,
	})
	if err != nil {
		t.Fatalf("Compile after expiry: %v", err)
	}
	if !slices.Contains(recompiled.Manifest.Rules, "RULE-SET,xbox-domain,DIRECT") {
		t.Fatalf("expected RULE-SET,xbox-domain,DIRECT after TTL expiry")
	}
}
