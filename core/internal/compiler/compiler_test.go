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
	p.Main.BlockProxyQUIC = true
	p.RoutingRules = []policy.RoutingRule{
		{Kind: "domain_suffix", Value: "custom.example", Egress: "netflix"},
		{Kind: "ip_cidr", Value: "192.0.2.0/24", Target: "direct"},
		{Kind: "ip_cidr", Value: "198.19.0.1/32", Egress: "overseas"},
	}
	p.ServiceOverrides = map[string]policy.ServiceOverride{"youtube": {Egress: "claude"}}
	builtin, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}

	compiled, err := Compile(CompileOptions{Policy: p, Base: base, BuiltinProbes: &builtin})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"Claude", "Netflix", "NETFLEET-DIRECT-GUARD"} {
		if _, ok := compiled.Manifest.Groups[forbidden]; ok {
			t.Fatalf("forbidden or disabled group generated a selector: %s", forbidden)
		}
	}
	for _, raw := range compiled.Config["proxy-groups"].([]any) {
		name := raw.(map[string]any)["name"].(string)
		if name == "NETFLEET-DIRECT-GUARD" || strings.Contains(name, "· 优选") {
			t.Fatalf("legacy wrapper/guard group leaked into compiled config: %s", name)
		}
	}
	for _, unit := range compiled.Manifest.RouteUnits {
		if unit.Kind != "select" {
			t.Fatalf("expected flat select unit, got %+v", unit)
		}
		if unit.EgressID == "claude" || unit.EgressID == "netflix" {
			t.Fatalf("disabled special egress spawned a route unit: %+v", unit)
		}
		if unit.EgressID == "overseas" {
			if len(unit.RequiredProbeIDs) != 0 || slices.Contains(unit.ServiceIDs, "claude") || slices.Contains(unit.ServiceIDs, "netflix") {
				t.Fatalf("disabled group probes/services leaked into overseas unit: %+v", unit)
			}
		}
	}
	for _, rule := range []string{
		"DOMAIN-SUFFIX,custom.example,海外加速",
		"DOMAIN,notebooklm.google.com,Gemini",
		"DOMAIN-SUFFIX,antigravity.google,Gemini",
		"DOMAIN,antigravity-pa.googleapis.com,Gemini",
		"DOMAIN,cloudcode-pa.googleapis.com,Gemini",
		"DOMAIN,daily-cloudcode-pa.googleapis.com,Gemini",
		"DOMAIN,aicode.googleapis.com,Gemini",
		"DOMAIN,oauth2.googleapis.com,Gemini",
		"DOMAIN,jetski-webchannel.googleapis.com,Gemini",
		"DOMAIN,signaler-pa.googleapis.com,Gemini",
		"DOMAIN,play.googleapis.com,Gemini",
		"DOMAIN,waa-pa.clients6.google.com,Gemini",
		"DOMAIN,ogads-pa.clients6.google.com,Gemini",
		"DOMAIN,content-push.googleapis.com,Gemini",
		"DOMAIN,assistant-s3-pa.googleapis.com,Gemini",
		"DOMAIN-SUFFIX,copilot-proxy.githubusercontent.com,OpenAI",
		"RULE-SET,anthropic-domain,海外加速",
		"RULE-SET,disney-domain,Disney+",
		"RULE-SET,netflix-domain,海外加速",
		"RULE-SET,github-domain,海外加速",
		"RULE-SET,youtube-domain,海外加速",
		"RULE-SET,apple-domain,DIRECT",
		"RULE-SET,microsoft-domain,DIRECT",
		"RULE-SET,steam-domain,海外加速",
		"RULE-SET,steam-cn-domain,DIRECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,disney-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,netflix-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,gemini-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,openai-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,anthropic-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,ai-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,steam-domain)),REJECT",
		"DOMAIN-SUFFIX,ts.net,DIRECT",
		"AND,((NETWORK,udp),(SRC-PORT,40000)),DIRECT",
		"AND,((NETWORK,udp),(DST-PORT,40000)),DIRECT",
		"IP-CIDR,192.0.2.0/24,DIRECT,no-resolve",
	} {
		if !slices.Contains(compiled.Manifest.Rules, rule) {
			t.Errorf("missing compiled rule %q", rule)
		}
	}
	// Verify ordering: direct custom rules precede QUIC REJECT, which precedes proxy custom rules,
	// and all custom rules precede private-ip DIRECT so explicit CIDR proxy overrides still match;
	// github precedes microsoft.
	idxDirect := slices.Index(compiled.Manifest.Rules, "IP-CIDR,192.0.2.0/24,DIRECT,no-resolve")
	idxQUIC := slices.Index(compiled.Manifest.Rules, "AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,gemini-domain)),REJECT")
	idxCustomProxy := slices.Index(compiled.Manifest.Rules, "DOMAIN-SUFFIX,custom.example,海外加速")
	idxCustomCIDRProxy := slices.Index(compiled.Manifest.Rules, "IP-CIDR,198.19.0.1/32,海外加速,no-resolve")
	idxPrivateIP := slices.Index(compiled.Manifest.Rules, "RULE-SET,private-ip,DIRECT,no-resolve")
	if idxDirect < 0 || idxQUIC < 0 || idxCustomProxy < 0 || idxCustomCIDRProxy < 0 || idxPrivateIP < 0 ||
		!(idxDirect < idxQUIC && idxQUIC < idxCustomProxy && idxCustomProxy < idxCustomCIDRProxy && idxCustomCIDRProxy < idxPrivateIP) {
		t.Fatalf("expected direct (%d) < QUIC REJECT (%d) < custom proxy (%d) < custom cidr proxy (%d) < private-ip (%d)",
			idxDirect, idxQUIC, idxCustomProxy, idxCustomCIDRProxy, idxPrivateIP)
	}
	idxGH := slices.Index(compiled.Manifest.Rules, "RULE-SET,github-domain,海外加速")
	idxMS := slices.Index(compiled.Manifest.Rules, "RULE-SET,microsoft-domain,DIRECT")
	if idxGH < 0 || idxMS < 0 || idxGH >= idxMS {
		t.Fatalf("expected github rule (%d) before microsoft rule (%d)", idxGH, idxMS)
	}

	// Verify Stage 1 CDN rules precede Storefront rules and inherit parent ecosystem overrides (F9).
	idxCDN := slices.Index(compiled.Manifest.Rules, "RULE-SET,game-platforms-download,DIRECT")
	idxStore := slices.Index(compiled.Manifest.Rules, "RULE-SET,steam-domain,海外加速")
	if idxCDN < 0 || idxStore < 0 || idxCDN >= idxStore {
		t.Fatalf("expected CDN download ruleset (%d) to precede storefront ruleset (%d)", idxCDN, idxStore)
	}
	if compiled.Config["dns"] == nil {
		compiled.Config["dns"] = map[string]any{"enable": true}
	}
	ApplyMihomoDefaults(compiled.Config, true)
	if _, leftover := compiled.Config["netfleet-direct-dns"]; leftover {
		t.Fatalf("expected netfleet-direct-dns metadata to be consumed by ApplyMihomoDefaults")
	}
	dnsMap, _ := compiled.Config["dns"].(map[string]any)
	nsPol, _ := dnsMap["nameserver-policy"].(map[string]any)
	if _, ok := nsPol["rule-set:steam-cn-domain,game-platforms-download"]; !ok {
		t.Fatalf("expected domestic DoH nameserver-policy for Steam CN CDN ruleset, got %v", nsPol)
	}
	for _, domain := range []string{
		"+.deepmind.google",
		"+.deepmind.com",
		"jules.google.com",
		"+.labs.google",
		"aisandbox-pa.googleapis.com",
		"geller-pa.googleapis.com",
		"+.githubcopilot.com",
		"+.sora.com",
		"+.chat.com",
		"chatgpt.livekit.cloud",
		"+.claude.com",
		"+.claudeusercontent.com",
	} {
		got, ok := nsPol[domain].([]any)
		if !ok || !slices.Equal(got, []any{"https://1.1.1.1/dns-query#海外加速", "https://8.8.8.8/dns-query#海外加速"}) {
			t.Fatalf("expected proxy DoH policy for %s, got %v", domain, nsPol[domain])
		}
	}

	ecoPol := p
	ecoPol.ServiceOverrides = map[string]policy.ServiceOverride{"steam": {Egress: "overseas"}}
	ecoCompiled, err := Compile(CompileOptions{Policy: ecoPol, Base: base, BuiltinProbes: &builtin})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ecoCompiled.Manifest.Rules, "DOMAIN-SUFFIX,steamcontent.com,海外加速") {
		t.Fatalf("expected parent ecosystem override to cascade to steam-cdn service, got rules=%v", ecoCompiled.Manifest.Rules)
	}

	disabled := false
	p.Main.TailscaleBypass = &disabled
	compiled, err = Compile(CompileOptions{Policy: p, Base: base, OutputDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range compiled.Manifest.Rules {
		if strings.Contains(rule, "tailscale.com") || strings.Contains(rule, "ts.net") || strings.Contains(rule, "40000") {
			t.Fatalf("tailscale-direct rules remained with bypass disabled: %s", rule)
		}
	}
}

func TestCompileSteamAndAIOtherRoutingAndQUICBoundary(t *testing.T) {
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Main.BlockProxyQUIC = true
	compiled, err := Compile(CompileOptions{Policy: p, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{
		"RULE-SET,steam-domain,海外加速",
		"RULE-SET,steam-cn-domain,DIRECT",
		"RULE-SET,nintendo-domain,海外加速",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,nintendo-domain)),REJECT",
		"RULE-SET,ai-domain,OpenAI",
		"RULE-SET,apple-domain,DIRECT",
	} {
		if !slices.Contains(compiled.Manifest.Rules, rule) {
			t.Fatalf("missing rule %q", rule)
		}
	}
	idxNintendo := slices.Index(compiled.Manifest.Rules, "RULE-SET,nintendo-domain,海外加速")
	idxGameCDN := slices.Index(compiled.Manifest.Rules, "RULE-SET,game-platforms-download,DIRECT")
	if idxNintendo < 0 || idxGameCDN < 0 || idxNintendo >= idxGameCDN {
		t.Fatalf("expected nintendo-domain (%d) before game-platforms-download (%d)", idxNintendo, idxGameCDN)
	}
	for _, unexpectedDirect := range []string{
		"DOMAIN-SUFFIX,cdn.nintendo.net,DIRECT",
		"DOMAIN-SUFFIX,d4c.nintendo.net,DIRECT",
	} {
		if slices.Contains(compiled.Manifest.Rules, unexpectedDirect) {
			t.Fatalf("unexpected nintendo direct CDN rule %q", unexpectedDirect)
		}
	}
	if slices.Contains(compiled.Manifest.Rules, "AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,geolocation-non-cn)),REJECT") {
		t.Fatalf("early geolocation-non-cn QUIC reject must not precede DIRECT services")
	}
	if slices.Contains(compiled.Manifest.Rules, "AND,((NETWORK,udp),(DST-PORT,443)),REJECT") {
		t.Fatalf("bare catch-all UDP/443 QUIC reject must not be emitted")
	}
	for _, unexpected := range []string{
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,apple-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,microsoft-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,xbox-domain)),REJECT",
		"AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,playstation-domain)),REJECT",
	} {
		if slices.Contains(compiled.Manifest.Rules, unexpected) {
			t.Fatalf("unexpected direct-ecosystem QUIC reject %q", unexpected)
		}
	}
	idxLastDirect := -1
	for i, rule := range compiled.Manifest.Rules {
		if strings.HasSuffix(rule, ",DIRECT") || strings.HasSuffix(rule, ",DIRECT,no-resolve") {
			idxLastDirect = i
		}
	}
	idxOverseasNonCN := slices.Index(compiled.Manifest.Rules, "RULE-SET,geolocation-non-cn,海外加速")
	idxMatch := slices.Index(compiled.Manifest.Rules, "MATCH,海外加速")
	if idxLastDirect < 0 || idxOverseasNonCN < 0 || idxMatch < 0 ||
		!(idxLastDirect < idxOverseasNonCN && idxOverseasNonCN < idxMatch) {
		t.Fatalf("expected DIRECT (%d) < geolocation-non-cn (%d) < MATCH (%d)",
			idxLastDirect, idxOverseasNonCN, idxMatch)
	}

	openai := p.Egresses["openai"]
	openai.Enabled = false
	p.Egresses["openai"] = openai
	compiled, err = Compile(CompileOptions{Policy: p, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compiled.Manifest.Rules, "RULE-SET,ai-domain,海外加速") {
		t.Fatalf("expected ai-other to fold into overseas when OpenAI is disabled")
	}
}

func TestApplyMihomoDefaultsPreservesExplicitDNSAndSkipsDirectRules(t *testing.T) {
	cfg := map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "海外加速", "type": "select", "proxies": []any{"DIRECT"}},
		},
		"rule-providers": map[string]any{
			"geolocation-non-cn": map[string]any{"type": "file"},
			"openai-domain":      map[string]any{"type": "file"},
			"steam-domain":       map[string]any{"type": "file"},
		},
		"rules": []any{
			"DOMAIN,new-ai.example,OpenAI",
			"DOMAIN-SUFFIX,direct.example,DIRECT",
			"DOMAIN-SUFFIX,explicit.example,海外加速",
			"RULE-SET,steam-domain,海外加速",
			"RULE-SET,geolocation-non-cn,海外加速",
			"MATCH,海外加速",
		},
		"dns": map[string]any{
			"nameserver": []any{"https://223.5.5.5/dns-query"},
			"nameserver-policy": map[string]any{
				"explicit.example": "rcode://success",
			},
		},
	}
	ApplyMihomoDefaults(cfg, true)
	dnsMap := cfg["dns"].(map[string]any)
	nsPol := dnsMap["nameserver-policy"].(map[string]any)
	overseasResolvers := []any{"https://1.1.1.1/dns-query#海外加速", "https://8.8.8.8/dns-query#海外加速"}
	for _, domain := range []string{"new-ai.example", "+.explicit.example"} {
		if got, ok := nsPol[domain].([]any); !ok || !slices.Equal(got, overseasResolvers) {
			t.Fatalf("expected proxy DNS for %s, got %v", domain, nsPol[domain])
		}
	}
	if nsPol["explicit.example"] != "rcode://success" {
		t.Fatalf("explicit rcode policy was overwritten: %v", nsPol["explicit.example"])
	}
	if _, ok := nsPol["+.direct.example"]; ok {
		t.Fatalf("direct domain received proxy DNS policy")
	}
	rsKey := "rule-set:openai-domain,steam-domain"
	if got, ok := nsPol[rsKey].([]any); !ok || !slices.Equal(got, overseasResolvers) {
		t.Fatalf("expected overseas DNS for OpenAI and Steam storefront without geolocation-non-cn, got %v", nsPol)
	}
	for k := range nsPol {
		if strings.Contains(k, "geolocation-non-cn") {
			t.Fatalf("geolocation-non-cn must not appear in nameserver-policy: %v", nsPol)
		}
	}
}

func TestApplyMihomoDefaultsInjectsLoopbackSkipSrcAddress(t *testing.T) {
	cfgDefault := map[string]any{}
	ApplyMihomoDefaults(cfgDefault, false)
	snifferDefault, ok := cfgDefault["sniffer"].(map[string]any)
	if !ok {
		t.Fatalf("expected default sniffer map, got %T", cfgDefault["sniffer"])
	}
	gotDefault := resolverStrings(snifferDefault["skip-src-address"])
	if !slices.Equal(gotDefault, []string{"127.0.0.1/32", "::1/128"}) {
		t.Fatalf("expected default loopback skip-src-address, got %v", gotDefault)
	}

	cfgExisting := map[string]any{
		"sniffer": map[string]any{
			"enable":           true,
			"skip-src-address": []any{"10.0.0.5/32", "127.0.0.1/32"},
			"sniff": map[string]any{
				"TLS": map[string]any{"ports": []any{"443"}},
			},
		},
	}
	ApplyMihomoDefaults(cfgExisting, false)
	snifferExisting := cfgExisting["sniffer"].(map[string]any)
	gotExisting := resolverStrings(snifferExisting["skip-src-address"])
	wantExisting := []string{"10.0.0.5/32", "127.0.0.1/32", "::1/128"}
	if !slices.Equal(gotExisting, wantExisting) {
		t.Fatalf("expected merged deduplicated skip-src-address %v, got %v", wantExisting, gotExisting)
	}
}

func TestFailOpenDirectDNSAndScopedQUICInvariants(t *testing.T) {
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Main.BlockProxyQUIC = true
	compiled, err := Compile(CompileOptions{Policy: p, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	if compiled.Config["dns"] == nil {
		compiled.Config["dns"] = map[string]any{"enable": true}
	}
	ApplyMihomoDefaults(compiled.Config, true)
	dnsMap := compiled.Config["dns"].(map[string]any)
	domesticResolvers := []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}
	overseasResolvers := []any{"https://1.1.1.1/dns-query#海外加速", "https://8.8.8.8/dns-query#海外加速"}
	if got, _ := dnsMap["direct-nameserver"].([]any); !slices.Equal(got, domesticResolvers) {
		t.Fatalf("expected domestic DoH in dns.direct-nameserver, got %v", dnsMap["direct-nameserver"])
	}
	nsPol, _ := dnsMap["nameserver-policy"].(map[string]any)
	forbiddenOverseas := []string{
		"geolocation-non-cn",
		"apple-domain",
		"apple-cn-domain",
		"microsoft-domain",
		"microsoft-cn-domain",
		"xbox-domain",
		"playstation-domain",
		"apple-intelligence-domain",
	}
	hasNintendoOverseas := false
	for k, v := range nsPol {
		if strings.Contains(k, "nintendo-domain") {
			if vals, ok := v.([]any); ok && slices.Equal(vals, overseasResolvers) {
				hasNintendoOverseas = true
			}
		}
		for _, bad := range forbiddenOverseas {
			if strings.Contains(k, bad) {
				if vals, ok := v.([]any); ok && slices.Equal(vals, overseasResolvers) {
					t.Fatalf("direct/catch-all ruleset %q leaked into overseas nameserver-policy key %q", bad, k)
				}
			}
		}
	}
	if !hasNintendoOverseas {
		t.Fatalf("expected nintendo-domain in overseas nameserver-policy: %v", nsPol)
	}
	if slices.Contains(compiled.Manifest.Rules, "AND,((NETWORK,udp),(DST-PORT,443)),REJECT") {
		t.Fatalf("bare catch-all UDP/443 REJECT must not be emitted")
	}
	for _, badRS := range []string{"apple-domain", "microsoft-domain", "playstation-domain", "xbox-domain"} {
		rule := "AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET," + badRS + ")),REJECT"
		if slices.Contains(compiled.Manifest.Rules, rule) {
			t.Fatalf("unexpected direct ecosystem QUIC reject: %s", rule)
		}
	}

	// Dynamic service card parity: switch github to direct, switch xbox to overseas,
	// add custom DIRECT and custom overseas cards, and verify route-derived DNS matches.
	dynPol := p
	dynPol.ServiceOverrides = map[string]policy.ServiceOverride{
		"github": {BaseTrunk: "direct"},
		"xbox":   {BaseTrunk: "overseas", Egress: "overseas"},
	}
	dynPol.CustomServices = []policy.CustomService{
		{
			ID:          "direct-card",
			DisplayName: "Direct Card",
			BaseTrunk:   "direct",
			Rules:       []policy.RoutingRule{{Kind: "domain_suffix", Value: "direct-card.example"}},
		},
		{
			ID:          "proxy-card",
			DisplayName: "Proxy Card",
			BaseTrunk:   "overseas",
			Rules:       []policy.RoutingRule{{Kind: "domain_suffix", Value: "proxy-card.example"}},
		},
	}
	dynCompiled, err := Compile(CompileOptions{Policy: dynPol, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	if dynCompiled.Config["dns"] == nil {
		dynCompiled.Config["dns"] = map[string]any{"enable": true}
	}
	ApplyMihomoDefaults(dynCompiled.Config, true)
	dynNS := dynCompiled.Config["dns"].(map[string]any)["nameserver-policy"].(map[string]any)
	hasXbox := false
	for k, v := range dynNS {
		if strings.HasPrefix(k, "rule-set:") {
			if strings.Contains(k, "github-domain") {
				t.Fatalf("expected direct-overridden github-domain removed from overseas rule-set DNS: %s", k)
			}
			if strings.Contains(k, "xbox-domain") {
				if vals, ok := v.([]any); ok && slices.Equal(vals, overseasResolvers) {
					hasXbox = true
				}
			}
		}
	}
	if !hasXbox {
		t.Fatalf("expected overseas-overridden xbox-domain added to overseas rule-set DNS: %v", dynNS)
	}
	if got, _ := dynNS["+.direct-card.example"].([]any); !slices.Equal(got, domesticResolvers) {
		t.Fatalf("expected custom DIRECT card domain on domestic DoH, got %v", dynNS["+.direct-card.example"])
	}
	if got, _ := dynNS["+.proxy-card.example"].([]any); !slices.Equal(got, overseasResolvers) {
		t.Fatalf("expected custom overseas card domain on overseas DoH, got %v", dynNS["+.proxy-card.example"])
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
	builtin, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	for _, tc := range []struct {
		name         string
		enableClaude bool
		overrides    []policy.ServiceProbe
		wantReq      map[string][]string
		wantAdv      map[string][]string
	}{
		{
			name: "defaults",
			wantReq: map[string][]string{
				"gemini": {"ai-gemini"},
				"openai": {"ai-openai"},
				"gmail":  {"gmail-imap", "gmail-smtp"},
				"disney": {"disney-region"},
			},
			wantAdv: map[string][]string{
				"openai": {"ai-openai-web"},
			},
		},
		{
			name:      "disabled gemini probe preserves flat unit",
			overrides: []policy.ServiceProbe{{ID: "ai-gemini", Service: "gemini", Kind: "builtin", Mode: "required", Enabled: &disabled}},
			wantReq: map[string][]string{
				"openai": {"ai-openai"},
				"gmail":  {"gmail-imap", "gmail-smtp"},
				"disney": {"disney-region"},
			},
			wantAdv: map[string][]string{
				"openai": {"ai-openai-web"},
			},
		},
		{
			name:      "demoted openai api probe moves to advisory",
			overrides: []policy.ServiceProbe{{ID: "ai-openai", Service: "openai", Kind: "builtin", Mode: "advisory"}},
			wantReq: map[string][]string{
				"gemini": {"ai-gemini"},
				"gmail":  {"gmail-imap", "gmail-smtp"},
				"disney": {"disney-region"},
			},
			wantAdv: map[string][]string{
				"openai": {"ai-openai", "ai-openai-web"},
			},
		},
		{
			name:         "enabled claude uses required ai-claude",
			enableClaude: true,
			wantReq: map[string][]string{
				"gemini": {"ai-gemini"},
				"openai": {"ai-openai"},
				"claude": {"ai-claude"},
				"gmail":  {"gmail-imap", "gmail-smtp"},
				"disney": {"disney-region"},
			},
			wantAdv: map[string][]string{
				"openai": {"ai-openai-web"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := p
			if tc.enableClaude {
				eg := cur.Egresses["claude"]
				eg.Enabled = true
				cur.Egresses["claude"] = eg
			}
			cur.ServiceProbes = tc.overrides
			got, err := Compile(CompileOptions{Policy: cur, Base: base, BuiltinProbes: &builtin})
			if err != nil {
				t.Fatal(err)
			}
			gotReq := map[string][]string{}
			gotAdv := map[string][]string{}
			for _, unit := range got.Manifest.RouteUnits {
				if unit.Kind != "select" || unit.Group != unit.Name {
					t.Fatalf("expected 1:1 flat select unit, got %+v", unit)
				}
				if unit.EgressID == "netflix" || (!tc.enableClaude && unit.EgressID == "claude") {
					t.Fatalf("disabled special egress produced a route unit: %+v", unit)
				}
				if len(unit.RequiredProbeIDs) > 0 {
					gotReq[unit.EgressID] = unit.RequiredProbeIDs
				}
				if len(unit.AdvisoryProbeIDs) > 0 {
					gotAdv[unit.EgressID] = unit.AdvisoryProbeIDs
				}
			}
			if !reflect.DeepEqual(gotReq, tc.wantReq) {
				t.Fatalf("required probes = %v, want %v", gotReq, tc.wantReq)
			}
			if !reflect.DeepEqual(gotAdv, tc.wantAdv) {
				t.Fatalf("advisory probes = %v, want %v", gotAdv, tc.wantAdv)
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

func TestCompileStripsHysteria2BrutalRates(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	base, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Regions["japan"] = policy.Region{DisplayName: "Japan", Mode: "automatic"}
	p.Providers = map[string]policy.Provider{
		"prov": {Section: "prov", Enabled: true, Role: "primary", Billing: "subscription"},
	}
	p.ProviderRegions = map[string][]policy.ProviderRegion{
		"prov": {{Region: "japan", Filter: "JP"}},
	}
	sources := []Source{{
		ProviderID: "prov",
		Section:    "prov",
		Nodes: []ProxyNode{
			{
				Name:   "JP-HY2-Num",
				Type:   "hysteria2",
				Server: "hy2-num.example.net",
				Port:   1443,
				Raw: map[string]any{
					"name":             "JP-HY2-Num",
					"type":             "hysteria2",
					"server":           "hy2-num.example.net",
					"port":             1443,
					"password":         "pw-1",
					"sni":              "hy2.example.net",
					"ports":            "40000-50000",
					"obfs":             "salamander",
					"obfs-password":    "obfs-pw",
					"skip-cert-verify": true,
					"up":               3000,
					"down":             3000,
				},
			},
			{
				Name:   "JP-HY2-MixedCase",
				Type:   "Hysteria2",
				Server: "hy2-str.example.net",
				Port:   443,
				Raw: map[string]any{
					"name":     "JP-HY2-MixedCase",
					"type":     "Hysteria2",
					"server":   "hy2-str.example.net",
					"port":     443,
					"password": "pw-2",
					"Up":       "3000 Mbps",
					"DOWN":     "3000 Mbps",
				},
			},
			{
				Name:   "JP-HY1-Legacy",
				Type:   "hysteria",
				Server: "hy1.example.net",
				Port:   443,
				Raw: map[string]any{
					"name":     "JP-HY1-Legacy",
					"type":     "hysteria",
					"server":   "hy1.example.net",
					"port":     443,
					"auth-str": "legacy-auth",
					"up":       100,
					"down":     200,
				},
			},
		},
	}}

	assertProxies := func(t *testing.T, proxies []map[string]any) {
		t.Helper()
		if len(proxies) != 3 {
			t.Fatalf("proxy count = %d, want 3", len(proxies))
		}
		byName := map[string]map[string]any{}
		for _, pm := range proxies {
			byName[pm["name"].(string)] = pm
		}
		for _, key := range []string{"[prov] JP-HY2-Num", "JP-HY2-Num"} {
			if pm, ok := byName[key]; ok {
				if _, has := pm["up"]; has {
					t.Fatalf("hysteria2 up should be stripped: %+v", pm)
				}
				if _, has := pm["down"]; has {
					t.Fatalf("hysteria2 down should be stripped: %+v", pm)
				}
				if pm["password"] != "pw-1" || pm["sni"] != "hy2.example.net" || pm["ports"] != "40000-50000" || pm["obfs"] != "salamander" || pm["obfs-password"] != "obfs-pw" || pm["skip-cert-verify"] != true {
					t.Fatalf("hysteria2 non-rate fields modified: %+v", pm)
				}
			}
		}
		for _, key := range []string{"[prov] JP-HY2-MixedCase", "JP-HY2-MixedCase"} {
			if pm, ok := byName[key]; ok {
				for k := range pm {
					if strings.EqualFold(k, "up") || strings.EqualFold(k, "down") {
						t.Fatalf("mixed-case hysteria2 %q should be stripped: %+v", k, pm)
					}
				}
			}
		}
		for _, key := range []string{"[prov] JP-HY1-Legacy", "JP-HY1-Legacy"} {
			if pm, ok := byName[key]; ok {
				if pm["up"] != 100 || pm["down"] != 200 {
					t.Fatalf("legacy hysteria v1 rates were stripped: %+v", pm)
				}
			}
		}
	}

	outDir := t.TempDir()
	compiled, err := Compile(CompileOptions{Policy: p, Base: base, Sources: sources, OutputDir: outDir})
	if err != nil {
		t.Fatal(err)
	}
	provBytes, err := os.ReadFile(filepath.Join(outDir, "provider-prov.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(provBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	assertProxies(t, parsed.Proxies)

	inlineCompiled, err := Compile(CompileOptions{Policy: p, Base: base, Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	rawInline := inlineCompiled.Config["proxies"].([]any)
	inlineProxies := make([]map[string]any, 0, len(rawInline))
	for _, item := range rawInline {
		inlineProxies = append(inlineProxies, item.(map[string]any))
	}
	assertProxies(t, inlineProxies)

	if _, err := exec.LookPath("/opt/homebrew/bin/mihomo"); err == nil {
		cfgPath := filepath.Join(outDir, "config.yaml")
		if err := os.WriteFile(cfgPath, compiled.YAML, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/opt/homebrew/bin/mihomo", "-d", outDir, "-t", "-f", cfgPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mihomo -t: %v\n%s", err, out)
		}
	}
}

func TestCompileExcludeProtocolsFiltersNodesAndEmptyProviders(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	base, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Main.ExcludeProtocols = []string{" Hysteria2 "}
	p.Regions["japan"] = policy.Region{DisplayName: "Japan", Mode: "automatic"}
	p.Providers = map[string]policy.Provider{
		"hy2only": {Section: "hy2only", Enabled: true, Role: "reserve", Billing: "subscription"},
		"mix":     {Section: "mix", Enabled: true, Role: "primary", Billing: "subscription"},
	}
	p.ProviderRegions = map[string][]policy.ProviderRegion{
		"hy2only": {{Region: "japan", Filter: "JP"}},
		"mix":     {{Region: "japan", Filter: "JP"}},
	}
	sources := []Source{
		{
			ProviderID: "hy2only",
			Section:    "hy2only",
			Path:       "/nonexistent/raw-hy2only.yaml",
			ProxyDNS:   []string{"https://dns.example.net/hy2only"},
			Nodes: []ProxyNode{{
				Name:   "JP-Only-HY2",
				Type:   "hysteria2",
				Server: "hy2only.example.net",
				Port:   1443,
				Raw: map[string]any{
					"name":     "JP-Only-HY2",
					"type":     "hysteria2",
					"server":   "hy2only.example.net",
					"port":     1443,
					"password": "secret",
					"up":       3000,
				},
			}},
		},
		{
			ProviderID: "mix",
			Section:    "mix",
			Path:       "/nonexistent/raw-mix.yaml",
			ProxyDNS:   []string{"https://dns.example.net/mix"},
			Nodes: []ProxyNode{
				{
					Name:   "JP-HY2-Drop",
					Type:   "hysteria2",
					Server: "hy2-drop.example.net",
					Port:   443,
					Raw:    map[string]any{"name": "JP-HY2-Drop", "type": "hysteria2", "server": "hy2-drop.example.net", "port": 443, "password": "pw"},
				},
				{
					Name:   "JP-AnyTLS-Keep",
					Type:   "anytls",
					Server: "anytls-keep.example.net",
					Port:   8443,
					Raw:    map[string]any{"name": "JP-AnyTLS-Keep", "type": "anytls", "server": "anytls-keep.example.net", "port": 8443, "password": "pw"},
				},
			},
		},
	}

	outDir := t.TempDir()
	compiled, err := Compile(CompileOptions{Policy: p, Base: base, Sources: sources, OutputDir: outDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.Manifest.Nodes) != 1 || compiled.Manifest.Nodes[0].Name != "JP-AnyTLS-Keep" {
		t.Fatalf("unexpected manifest nodes: %+v", compiled.Manifest.Nodes)
	}
	if _, ok := compiled.Manifest.DNS["hy2-drop.example.net"]; ok {
		t.Fatalf("excluded node DNS leaked into manifest: %+v", compiled.Manifest.DNS)
	}
	if _, ok := compiled.Manifest.DNS["hy2only.example.net"]; ok {
		t.Fatalf("empty filtered provider DNS leaked into manifest: %+v", compiled.Manifest.DNS)
	}
	if _, ok := compiled.Manifest.DNS["anytls-keep.example.net"]; !ok {
		t.Fatalf("expected kept node DNS in manifest: %+v", compiled.Manifest.DNS)
	}
	provCfg := compiled.Config["proxy-providers"].(map[string]any)
	if _, exists := provCfg["hy2only"]; exists {
		t.Fatalf("provider with all nodes excluded should not remain in proxy-providers: %+v", provCfg["hy2only"])
	}
	for _, mp := range compiled.Manifest.Providers {
		if mp.ID == "hy2only" && mp.Path != "" {
			t.Fatalf("expected empty ManifestProvider.Path for fully filtered provider, got %q", mp.Path)
		}
	}
	for _, g := range compiled.Config["proxy-groups"].([]any) {
		gm := g.(map[string]any)
		if filter, _ := gm["filter"].(string); strings.Contains(filter, "HY2") {
			t.Fatalf("excluded HY2 node leaked into group %v filter %q", gm["name"], filter)
		}
	}
	provBytes, err := os.ReadFile(filepath.Join(outDir, "provider-mix.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(provBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Proxies) != 1 || parsed.Proxies[0]["name"] != "JP-AnyTLS-Keep" {
		t.Fatalf("provider-mix.yaml unexpected proxies: %+v", parsed.Proxies)
	}

	if _, err := exec.LookPath("/opt/homebrew/bin/mihomo"); err == nil {
		cfgPath := filepath.Join(outDir, "config.yaml")
		if err := os.WriteFile(cfgPath, compiled.YAML, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/opt/homebrew/bin/mihomo", "-d", outDir, "-t", "-f", cfgPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mihomo -t: %v\n%s", err, out)
		}
	}
}

func TestParseSubscriptionFiltersInfoAntiLostAndExpiredNodes(t *testing.T) {
	yamlData := []byte(`proxies:
  - { name: "防失联专用(仅能访问官网)(hy2)", type: hysteria2, server: dg6.invalid, port: 42532, password: p }
  - { name: "防失联专用(仅能访问官网)(AnyTLS)", type: anytls, server: dg6.invalid, port: 4430, password: p }
  - { name: "❗您已到期或流量用完❗", type: ss, server: 127.0.0.1, port: 1080, cipher: aes-128-gcm, password: p }
  - { name: "❗请续费使用❗", type: ss, server: 127.0.0.1, port: 1080, cipher: aes-128-gcm, password: p }
  - { name: "❗续费后更新订阅❗", type: ss, server: 127.0.0.1, port: 1080, cipher: aes-128-gcm, password: p }
  - { name: "❗官网 https://go.dg6.me❗", type: ss, server: 127.0.0.1, port: 1080, cipher: aes-128-gcm, password: p }
  - { name: "Traffic Reset：3 Days Left", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "Expire Date：2027/03/13", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "533.28 GB | 1000 GB", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "剩余流量：7985.85 GB", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "套餐到期：长期有效", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "过滤掉10条线路", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "InvalidPortOne", type: ss, server: 1.1.1.1, port: 1, cipher: aes-128-gcm, password: p }
  - { name: "InvalidPortHigh", type: ss, server: 1.1.1.1, port: 70000, cipher: aes-128-gcm, password: p }
  - { name: "TestLocalProxy", type: http, server: 127.0.0.1, port: 41080 }
  - { name: "🇯🇵 JP-HY2-Range", type: hysteria2, server: jp-hy2.example.net, port: 0, ports: "443-8443", password: p }
  - { name: "🇭🇰 HK 01", type: ss, server: hk1.example.net, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "🇯🇵 JP 01", type: ss, server: jp1.example.net, port: 8443, cipher: aes-128-gcm, password: p }
`)
	sub, err := ParseSubscription(yamlData, "mixed", "mixed")
	if err != nil {
		t.Fatalf("ParseSubscription: %v", err)
	}
	got := make([]string, 0, len(sub.Nodes))
	for _, n := range sub.Nodes {
		got = append(got, n.Name)
	}
	want := []string{"TestLocalProxy", "🇯🇵 JP-HY2-Range", "🇭🇰 HK 01", "🇯🇵 JP 01"}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected node[%d]=%q, got %q (all=%v)", i, want[i], got[i], got)
		}
	}
}

func TestCompileAnyTLSIdleSessionDefaultsAndOverrides(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	base, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.Regions["japan"] = policy.Region{DisplayName: "Japan", Mode: "automatic"}
	p.Providers = map[string]policy.Provider{
		"prov": {Section: "prov", Enabled: true, Role: "primary", Billing: "subscription"},
	}
	p.ProviderRegions = map[string][]policy.ProviderRegion{
		"prov": {{Region: "japan", Filter: "JP"}},
	}
	sources := []Source{{
		ProviderID: "prov",
		Section:    "prov",
		Nodes: []ProxyNode{
			{
				Name:   "JP-AnyTLS-Default",
				Type:   "anytls",
				Server: "anytls1.example.net",
				Port:   443,
				Raw: map[string]any{
					"name":     "JP-AnyTLS-Default",
					"type":     "anytls",
					"server":   "anytls1.example.net",
					"port":     443,
					"password": "pw-1",
				},
			},
			{
				Name:   "JP-AnyTLS-Override",
				Type:   "AnyTLS",
				Server: "anytls2.example.net",
				Port:   443,
				Raw: map[string]any{
					"name":                        "JP-AnyTLS-Override",
					"type":                        "AnyTLS",
					"server":                      "anytls2.example.net",
					"port":                        443,
					"password":                    "pw-2",
					"idle-session-check-interval": 30,
					"Idle-Session-Timeout":        45,
					"min-idle-session":            2,
				},
			},
			{
				Name:   "JP-VMess",
				Type:   "vmess",
				Server: "vmess.example.net",
				Port:   443,
				Raw: map[string]any{
					"name":   "JP-VMess",
					"type":   "vmess",
					"server": "vmess.example.net",
					"port":   443,
					"uuid":   "00000000-0000-0000-0000-000000000000",
				},
			},
		},
	}}

	assertAnyTLS := func(t *testing.T, proxies []map[string]any) {
		t.Helper()
		if len(proxies) != 3 {
			t.Fatalf("proxy count = %d, want 3", len(proxies))
		}
		byName := map[string]map[string]any{}
		for _, pm := range proxies {
			byName[pm["name"].(string)] = pm
		}
		for _, key := range []string{"[prov] JP-AnyTLS-Default", "JP-AnyTLS-Default"} {
			if pm, ok := byName[key]; ok {
				if pm["idle-session-check-interval"] != 15 || pm["idle-session-timeout"] != 20 || pm["min-idle-session"] != 0 {
					t.Fatalf("expected anytls defaults 15/20/0, got %+v", pm)
				}
			}
		}
		for _, key := range []string{"[prov] JP-AnyTLS-Override", "JP-AnyTLS-Override"} {
			if pm, ok := byName[key]; ok {
				if pm["idle-session-check-interval"] != 30 || pm["Idle-Session-Timeout"] != 45 || pm["min-idle-session"] != 2 {
					t.Fatalf("expected explicit anytls values preserved, got %+v", pm)
				}
				if _, dup := pm["idle-session-timeout"]; dup {
					t.Fatalf("unexpected duplicate lowercase idle-session-timeout key: %+v", pm)
				}
			}
		}
		for _, key := range []string{"[prov] JP-VMess", "JP-VMess"} {
			if pm, ok := byName[key]; ok {
				for _, k := range []string{"idle-session-check-interval", "idle-session-timeout", "min-idle-session"} {
					if _, has := pm[k]; has {
						t.Fatalf("non-anytls node should not receive %s: %+v", k, pm)
					}
				}
			}
		}
	}

	outDir := t.TempDir()
	if _, err := Compile(CompileOptions{Policy: p, Base: base, Sources: sources, OutputDir: outDir}); err != nil {
		t.Fatal(err)
	}
	provBytes, err := os.ReadFile(filepath.Join(outDir, "provider-prov.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(provBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	assertAnyTLS(t, parsed.Proxies)

	inlineCompiled, err := Compile(CompileOptions{Policy: p, Base: base, Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	rawInline := inlineCompiled.Config["proxies"].([]any)
	inlineProxies := make([]map[string]any, 0, len(rawInline))
	for _, item := range rawInline {
		inlineProxies = append(inlineProxies, item.(map[string]any))
	}
	assertAnyTLS(t, inlineProxies)
}
