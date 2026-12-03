package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"gopkg.in/yaml.v3"
)

func TestCompileProducesCompactTopologyAndPreservesFields(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	b, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Simulate 4 providers x 10 regions with colliding names and rich node credentials.
	regions := []string{"hong_kong", "japan", "singapore", "taiwan", "us", "uk", "de", "kr", "ca", "au"}
	for _, r := range regions {
		p.Regions[r] = policy.Region{DisplayName: strings.ToUpper(r), Mode: "automatic"}
	}
	p.Providers = map[string]policy.Provider{}
	p.ProviderRegions = map[string][]policy.ProviderRegion{}
	sources := make([]Source, 0, 4)
	outDir := t.TempDir()

	for i := 0; i < 4; i++ {
		pid := string(rune('a'+i)) + "_prov"
		role := "primary"
		if i == 3 {
			role = "reserve"
		}
		p.Providers[pid] = policy.Provider{Section: pid, Enabled: true, Role: role, Billing: "subscription"}
		var nodes []ProxyNode
		var regs []policy.ProviderRegion
		for _, r := range regions {
			regs = append(regs, policy.ProviderRegion{Region: r, Filter: "(?i)" + r})
			nodes = append(nodes, ProxyNode{
				Name:   r + "-01",
				Type:   "vless",
				Server: "edge-" + pid + ".example.net",
				Port:   443,
				Raw: map[string]any{
					"name":       r + "-01",
					"type":       "vless",
					"server":     "edge-" + pid + ".example.net",
					"port":       443,
					"uuid":       "11111111-1111-1111-1111-111111111111",
					"servername": "cdn.example.net",
				},
			})
		}
		p.ProviderRegions[pid] = regs
		sources = append(sources, Source{
			ProviderID: pid, Section: pid, Nodes: nodes,
			ProxyDNS: []string{"https://dns.example.net/dns-query", "127.0.0.1:53"},
		})
	}

	c, err := Compile(CompileOptions{Policy: p, Base: b, Sources: sources, OutputDir: outDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Manifest.RouteUnits) == 0 || len(c.Manifest.Slots) != 2 {
		t.Fatalf("unexpected manifest: %+v", c.Manifest)
	}
	groups := c.Config["proxy-groups"].([]any)
	if len(groups) > 25 {
		t.Fatalf("expected <= 25 proxy-groups for 4x10 topology, got %d", len(groups))
	}
	for _, g := range groups {
		name := g.(map[string]any)["name"].(string)
		if strings.HasPrefix(name, "NETFLEET-REGION-") || strings.Contains(name, "×") {
			t.Fatalf("forbidden group leaked: %s", name)
		}
	}

	// Verify sanitized provider file preserved full node protocol fields and excluded loopback DNS.
	provBytes, err := os.ReadFile(filepath.Join(outDir, "provider-a_prov.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(provBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Proxies) != len(regions) || parsed.Proxies[0]["uuid"] != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("provider node fields lost: %+v", parsed.Proxies)
	}
	if dnsMap, ok := c.Config["dns"].(map[string]any); !ok {
		t.Fatalf("expected dns section")
	} else if pol, ok := dnsMap["proxy-server-nameserver-policy"].(map[string]any); !ok || pol["edge-a_prov.example.net"] != "https://dns.example.net/dns-query" {
		t.Fatalf("unexpected DNS policy projection: %+v", dnsMap)
	}

	if _, err := exec.LookPath("/opt/homebrew/bin/mihomo"); err == nil {
		path := filepath.Join(outDir, "config.yaml")
		if err := os.WriteFile(path, c.YAML, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/opt/homebrew/bin/mihomo", "-d", outDir, "-t", "-f", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mihomo -t: %v\n%s", err, out)
		}
	}
}

func TestSubscriptionDNSPrecedenceAndConflictRejection(t *testing.T) {
	subYAML := `
dns:
  proxy-server-nameserver:
    - 127.0.0.1
    - https://default.dns/dns-query
  nameserver-policy:
    "+.fallback.example": "1.1.1.1"
  proxy-server-nameserver-policy:
    "node-a.example.com": "https://exact.dns/dns-query"
proxies:
  - {name: JP-1, type: http, server: node-a.example.com, port: 443}
  - {name: JP-2, type: http, server: sub.fallback.example, port: 443}
  - {name: JP-3, type: http, server: plain.other.example, port: 443}
`
	sub, err := ParseSubscription([]byte(subYAML), "p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	out, err := resolveSourceNodeDNS(SourceFromSubscription(sub, "primary", policy.Quota{}, nil), sub.Nodes, map[string][]string{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out["node-a.example.com"], ","); got != "https://exact.dns/dns-query" {
		t.Fatalf("exact proxy-server-nameserver-policy precedence failed: %q", got)
	}
	if got := strings.Join(out["sub.fallback.example"], ","); got != "1.1.1.1" {
		t.Fatalf("nameserver-policy wildcard fallback failed: %q", got)
	}
	if got := strings.Join(out["plain.other.example"], ","); got != "https://default.dns/dns-query" {
		t.Fatalf("proxy-server-nameserver fallback & loopback filter failed: %q", got)
	}

	// Conflicting resolver for the same server domain across accounts must reject compilation.
	_, err = resolveSourceNodeDNS(
		Source{ProviderID: "p2", ProxyDNS: []string{"https://other.dns/dns-query"}},
		[]ProxyNode{{Name: "JP-1", Server: "node-a.example.com"}},
		out,
	)
	if err == nil {
		t.Fatalf("expected conflict error when two providers specify different resolvers for same server domain")
	}
}

func TestCompileDropsRolePoolsAndSupportsBlockProxyQUIC(t *testing.T) {
	b := policy.BaseBundle{
		RuleProviders: map[string]map[string]any{
			"youtube-domain": {"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/youtube-domain.mrs"},
			"google-domain":  {"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/google-domain.mrs"},
		},
		Services: []policy.Service{
			{ID: "youtube", DisplayName: "YouTube", BusinessGroup: "overseas", DefaultEgress: "overseas", Rules: []string{"RULE-SET,youtube-domain"}},
			{ID: "google-general", DisplayName: "Google", BusinessGroup: "overseas", DefaultEgress: "overseas", Rules: []string{"RULE-SET,google-domain"}},
		},
	}
	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "edge", Enabled: true, BlockProxyQUIC: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"},
			"p2": {Section: "p2", Enabled: true, Role: "reserve", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"jp": {DisplayName: "日本", Mode: "automatic"},
		},
		ProviderRegions: map[string][]policy.ProviderRegion{
			"p1": {{Region: "jp", Filter: "JP"}},
			"p2": {{Region: "jp", Filter: "JP"}},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic", Scope: &policy.Scope{}},
		},
	}
	sources := []Source{
		{ProviderID: "p1", Section: "p1", Nodes: []ProxyNode{{Name: "JP-1", Type: "http", Server: "127.0.0.1", Port: 18081}}},
		{ProviderID: "p2", Section: "p2", Nodes: []ProxyNode{{Name: "JP-2", Type: "http", Server: "127.0.0.1", Port: 18082}}},
	}
	c, err := Compile(CompileOptions{Policy: p, Base: b, Sources: sources, OutputDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range c.Config["proxy-groups"].([]any) {
		name := raw.(map[string]any)["name"].(string)
		if strings.Contains(name, "主用池") || strings.Contains(name, "备用池") {
			t.Fatalf("legacy role pool group leaked into compiled config: %s", name)
		}
	}
	hasQUICReject := false
	for _, r := range c.Manifest.Rules {
		if strings.Contains(r, "DST-PORT,443") && strings.HasSuffix(r, ",REJECT") {
			hasQUICReject = true
			break
		}
	}
	if !hasQUICReject {
		t.Fatalf("expected QUIC REJECT rule when BlockProxyQUIC=true, got rules=%v", c.Manifest.Rules)
	}
}

func TestCompileFoldsDisabledEgressesAndHonorsTailscaleBypass(t *testing.T) {
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	streaming := p.Egresses["streaming"]
	streaming.Enabled = false
	p.Egresses["streaming"] = streaming
	p.Main.BlockProxyQUIC = true
	p.RoutingRules = []policy.RoutingRule{
		{Kind: "domain_suffix", Value: "custom.example", Egress: "streaming"},
		{Kind: "ip_cidr", Value: "192.0.2.0/24", Target: "direct"},
	}
	p.ServiceOverrides = map[string]policy.ServiceOverride{"netflix": {Egress: "streaming"}}
	builtin, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}

	compiled, err := Compile(CompileOptions{Policy: p, Base: base, BuiltinProbes: &builtin})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := compiled.Manifest.Groups["流媒体"]; ok {
		t.Fatal("disabled streaming egress generated a selector")
	}
	for _, unit := range compiled.Manifest.RouteUnits {
		if unit.EgressID == "streaming" || slices.Contains(unit.ServiceIDs, "disney-plus") || slices.Contains(unit.ServiceIDs, "netflix") {
			t.Fatalf("disabled streaming spawned a route unit: %+v", unit)
		}
	}
	for _, rule := range []string{
		"DOMAIN-SUFFIX,custom.example,海外加速",
		"RULE-SET,disney-domain,海外加速",
		"RULE-SET,netflix-domain,海外加速",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,disney-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,netflix-domain)),REJECT",
		"DOMAIN-SUFFIX,ts.net,DIRECT",
		"IP-CIDR,192.0.2.0/24,DIRECT,no-resolve",
	} {
		if !slices.Contains(compiled.Manifest.Rules, rule) {
			t.Errorf("missing compiled rule %q", rule)
		}
	}

	disabled := false
	p.Main.TailscaleBypass = &disabled
	compiled, err = Compile(CompileOptions{Policy: p, Base: base, OutputDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range compiled.Manifest.Rules {
		if strings.Contains(rule, "tailscale.com") || strings.Contains(rule, "ts.net") {
			t.Fatalf("tailscale-direct rules remained with bypass disabled: %s", rule)
		}
	}
}

func TestResolveEffectiveEgressGroup(t *testing.T) {
	next, final := "next", "final"
	p := policy.PolicyDocumentV3{Egresses: map[string]policy.Egress{
		"first": {FallbackEgress: &next}, "next": {FallbackEgress: &final},
	}}
	groups := map[string]string{"final": "Final", "overseas": "Overseas", "alpha": "Alpha"}
	if got := resolveEffectiveEgressGroup(p, "first", groups); got != "Final" {
		t.Errorf("fallback chain resolved to %q", got)
	}
	first := "first"
	p.Egresses["next"] = policy.Egress{FallbackEgress: &first}
	if got := resolveEffectiveEgressGroup(p, "first", groups); got != "Overseas" {
		t.Errorf("cyclic fallback resolved to %q", got)
	}
	delete(groups, "overseas")
	if got := resolveEffectiveEgressGroup(p, "first", groups); got != "Alpha" {
		t.Errorf("sorted fallback resolved to %q", got)
	}
	if got := resolveEffectiveEgressGroup(p, "first", nil); got != "DIRECT" {
		t.Errorf("empty group fallback resolved to %q", got)
	}
	if got := resolveEffectiveEgressGroup(p, "direct", groups); got != "DIRECT" {
		t.Errorf("explicit direct resolved to %q", got)
	}
}

func TestCompileUsesEffectiveBuiltinRequiredProbes(t *testing.T) {
	root := filepath.Join("..", "..", "..", "openwrt", "files", "etc", "opl-netfleet")
	base, err := policy.LoadBaseV2(filepath.Join(root, "policy-sources", "base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Egresses["streaming"] = policy.Egress{DisplayName: "流媒体", Mode: "automatic"}
	builtin, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	for _, tc := range []struct {
		name      string
		overrides []policy.ServiceProbe
		want      map[string][]string
	}{
		{
			name: "defaults",
			want: map[string][]string{"gemini": {"ai-gemini"}, "openai": {"ai-openai"}, "gmail": {"gmail-imap", "gmail-smtp"}},
		},
		{
			name:      "disabled",
			overrides: []policy.ServiceProbe{{ID: "ai-gemini", Service: "gemini", Kind: "builtin", Mode: "required", Enabled: &disabled}},
			want:      map[string][]string{"openai": {"ai-openai"}, "gmail": {"gmail-imap", "gmail-smtp"}},
		},
		{
			name:      "demoted to advisory",
			overrides: []policy.ServiceProbe{{ID: "ai-openai", Service: "openai", Kind: "builtin", Mode: "advisory"}},
			want:      map[string][]string{"gemini": {"ai-gemini"}, "gmail": {"gmail-imap", "gmail-smtp"}},
		},
		{
			name:      "promoted to required",
			overrides: []policy.ServiceProbe{{ID: "ai-claude", Service: "claude", Kind: "builtin", Mode: "required"}},
			want:      map[string][]string{"gemini": {"ai-gemini"}, "openai": {"ai-openai"}, "claude": {"ai-claude"}, "gmail": {"gmail-imap", "gmail-smtp"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := p
			p.ServiceProbes = tc.overrides
			got, err := Compile(CompileOptions{Policy: p, Base: base, BuiltinProbes: &builtin})
			if err != nil {
				t.Fatal(err)
			}
			forks := map[string][]string{}
			for _, unit := range got.Manifest.RouteUnits {
				if unit.EgressID == "streaming" {
					t.Fatalf("disabled streaming egress produced a route unit: %+v", unit)
				}
				for _, id := range unit.ServiceIDs {
					if id == "disney-plus" || id == "netflix" {
						t.Fatalf("unexpected route unit for %s: %+v", id, unit)
					}
					if len(unit.RequiredProbeIDs) > 0 {
						if unit.Kind != "select" || len(unit.ServiceIDs) != 1 {
							t.Fatalf("expected an independent select route unit: %+v", unit)
						}
						forks[id] = unit.RequiredProbeIDs
					}
				}
			}
			if !reflect.DeepEqual(forks, tc.want) {
				t.Fatalf("forks = %v, want %v", forks, tc.want)
			}
		})
	}
}

func TestCompileReusesExistingProbeSlots(t *testing.T) {
	p, err := policy.Load(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Selection.ProbeSlotCount = 4
	for _, tc := range []struct {
		name     string
		existing []ProbeSlot
		reused   map[int]ProbeSlot
	}{
		{
			name: "out of order names, duplicate port, invalid port, and missing slot",
			existing: []ProbeSlot{
				{Name: "NETFLEET-PROBE-SLOT-2", Port: 65536, Password: "fixture"},
				{Name: "NETFLEET-PROBE-SLOT-1", Port: 1024, Password: "duplicate"},
				{Name: "NETFLEET-PROBE-SLOT-0", Port: 1024, Password: "named-fixture"},
			},
			reused: map[int]ProbeSlot{0: {Port: 1024, Password: "named-fixture"}},
		},
		{
			name: "unnamed index, whitespace password, and both port bounds",
			existing: []ProbeSlot{
				{Port: 65535, Password: "unnamed-fixture"},
				{Port: 1030, Password: "   "},
				{Port: 1023, Password: "fixture"},
				{Name: "NETFLEET-PROBE-SLOT-3", Port: 1024, Password: "last-fixture"},
			},
			reused: map[int]ProbeSlot{
				0: {Port: 65535, Password: "unnamed-fixture"},
				3: {Port: 1024, Password: "last-fixture"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := Compile(CompileOptions{Policy: p, ExistingSlots: tc.existing})
			if err != nil {
				t.Fatal(err)
			}
			if len(compiled.Manifest.Slots) != 4 {
				t.Fatalf("slot count = %d", len(compiled.Manifest.Slots))
			}
			usedPorts := map[int]bool{}
			for i, slot := range compiled.Manifest.Slots {
				if slot.Port < 1024 || slot.Port > 65535 || usedPorts[slot.Port] {
					t.Errorf("slot %d has invalid or duplicate port %d", i, slot.Port)
				}
				usedPorts[slot.Port] = true
				if existing, ok := tc.reused[i]; ok {
					if slot.Port != existing.Port || slot.Password != existing.Password {
						t.Errorf("slot %d did not retain its existing listener", i)
					}
				} else if len(slot.Password) != 48 {
					t.Errorf("slot %d did not receive a fresh password", i)
				}
			}
		})
	}
}
