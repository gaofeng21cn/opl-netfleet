package compiler

import (
	"sort"
	"strings"
)

var goldenOverseasRuleSets = []string{
	"google-domain",
	"gemini-domain",
	"openai-domain",
	"anthropic-domain",
	"youtube-domain",
	"github-domain",
	"telegram-domain",
	"social-domain",
	"netflix-domain",
	"disney-domain",
	"ai-domain",
}

// ApplyMihomoDefaults fills standard performance, sniffer, and encrypted DNS
// defaults into a rendered Mihomo config without overriding explicit settings.
func ApplyMihomoDefaults(cfg map[string]any, injectDNSResolvers bool) {
	if cfg == nil {
		return
	}
	directMeta, _ := cfg["netfleet-direct-dns"].(map[string]any)
	delete(cfg, "netfleet-direct-dns")

	for k, v := range map[string]any{
		"tcp-concurrent":      true,
		"unified-delay":       true,
		"find-process-mode":   "off",
		"keep-alive-idle":     15,
		"keep-alive-interval": 15,
	} {
		if _, exists := cfg[k]; !exists {
			cfg[k] = v
		}
	}

	if snifferMap, ok := cfg["sniffer"].(map[string]any); !ok || len(snifferMap) == 0 {
		sniffer := map[string]any{
			"enable":            true,
			"force-dns-mapping": true,
			"parse-pure-ip":     true,
			"skip-domain":       []any{"+.lan", "+.local", "Mijia Cloud", "+.push.apple.com"},
			"sniff": map[string]any{
				"HTTP": map[string]any{"ports": []any{"80", "8080"}, "override-destination": false},
				"TLS":  map[string]any{"ports": []any{"443", "8443"}, "override-destination": true},
				"QUIC": map[string]any{"ports": []any{"443", "8443"}, "override-destination": false},
			},
		}
		ensureSnifferSkipLoopback(sniffer)
		cfg["sniffer"] = sniffer
	} else {
		normalizeSnifferPorts(snifferMap)
		ensureSnifferSkipLoopback(snifferMap)
	}

	dnsMap, ok := cfg["dns"].(map[string]any)
	if !ok || dnsMap == nil {
		return
	}
	if algo, _ := dnsMap["cache-algorithm"].(string); strings.TrimSpace(algo) == "" {
		dnsMap["cache-algorithm"] = "arc"
	}
	if injectDNSResolvers {
		if sliceEmpty(dnsMap["default-nameserver"]) {
			dnsMap["default-nameserver"] = []any{"223.5.5.5", "119.29.29.29"}
		}
		if sliceEmpty(dnsMap["nameserver"]) {
			dnsMap["nameserver"] = []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}
		}
		if !onlyLoopbackOrSystemResolvers(dnsMap["nameserver"]) {
			if sliceEmpty(dnsMap["direct-nameserver"]) {
				dnsMap["direct-nameserver"] = []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}
			}
			nsPolicy := toAnyMap(dnsMap["nameserver-policy"])
			directRuleSetsInRules := collectDirectRuleSetPolicyNames(cfg)
			if overseasGroup := findOverseasGroup(cfg["proxy-groups"]); overseasGroup != "" {
				overseasResolvers := []any{
					"https://1.1.1.1/dns-query#" + overseasGroup,
					"https://8.8.8.8/dns-query#" + overseasGroup,
				}
				if !hasRuleSetPolicy(nsPolicy) {
					var present []string
					seenRS := make(map[string]bool)
					for _, rs := range presentRuleSets(cfg["rule-providers"], goldenOverseasRuleSets) {
						if rs == "geolocation-non-cn" || directRuleSetsInRules[rs] || seenRS[rs] {
							continue
						}
						seenRS[rs] = true
						present = append(present, rs)
					}
					for _, rs := range collectProxyRuleSetPolicyNames(cfg) {
						if rs == "geolocation-non-cn" || directRuleSetsInRules[rs] || seenRS[rs] {
							continue
						}
						seenRS[rs] = true
						present = append(present, rs)
					}
					if len(present) > 0 {
						if nsPolicy == nil {
							nsPolicy = map[string]any{}
						}
						nsPolicy["rule-set:"+strings.Join(present, ",")] = overseasResolvers
					}
				}
				proxyDomains := collectProxyDNSPolicyDomains(cfg)
				if len(proxyDomains) > 0 {
					if nsPolicy == nil {
						nsPolicy = map[string]any{}
					}
					for _, domain := range proxyDomains {
						if _, exists := nsPolicy[domain]; !exists {
							nsPolicy[domain] = overseasResolvers
						}
					}
				}
			}
			if len(directMeta) > 0 {
				domesticResolvers := []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}
				directDomains := resolverStrings(directMeta["domains"])
				directRuleSets := presentRuleSets(cfg["rule-providers"], resolverStrings(directMeta["rule_sets"]))
				if len(directDomains) > 0 || len(directRuleSets) > 0 {
					if nsPolicy == nil {
						nsPolicy = map[string]any{}
					}
					for _, dom := range directDomains {
						if _, exists := nsPolicy[dom]; !exists {
							nsPolicy[dom] = domesticResolvers
						}
					}
					if len(directRuleSets) > 0 {
						rsKey := "rule-set:" + strings.Join(directRuleSets, ",")
						if _, exists := nsPolicy[rsKey]; !exists {
							nsPolicy[rsKey] = domesticResolvers
						}
					}
				}
			}
			if len(nsPolicy) > 0 {
				dnsMap["nameserver-policy"] = nsPolicy
			}
		}
	}
	if len(directMeta) > 0 {
		extraFilters := resolverStrings(directMeta["fake_ip_filter"])
		if len(extraFilters) > 0 {
			curFilters := resolverStrings(dnsMap["fake-ip-filter"])
			mergedFilters := dedupeStrings(append(curFilters, extraFilters...))
			anyFilters := make([]any, 0, len(mergedFilters))
			for _, f := range mergedFilters {
				anyFilters = append(anyFilters, f)
			}
			dnsMap["fake-ip-filter"] = anyFilters
		}
	}
	if hostsMap, ok := cfg["hosts"].(map[string]any); ok && len(hostsMap) > 0 {
		dnsMap["use-hosts"] = true
	}
	cfg["dns"] = dnsMap
}

func normalizeSnifferPorts(snifferMap map[string]any) {
	sniff, ok := snifferMap["sniff"].(map[string]any)
	if !ok {
		return
	}
	for _, rawProto := range sniff {
		pm, ok := rawProto.(map[string]any)
		if !ok {
			continue
		}
		if _, hasPorts := pm["ports"]; !hasPorts {
			if portVal, hasPort := pm["port"]; hasPort {
				pm["ports"] = portVal
				delete(pm, "port")
			}
		}
	}
}

func ensureSnifferSkipLoopback(snifferMap map[string]any) {
	if snifferMap == nil {
		return
	}
	existing := resolverStrings(snifferMap["skip-src-address"])
	merged := dedupeStrings(append(existing, "127.0.0.1/32", "::1/128"))
	out := make([]any, 0, len(merged))
	for _, item := range merged {
		out = append(out, item)
	}
	snifferMap["skip-src-address"] = out
}

func sliceEmpty(v any) bool {
	if v == nil {
		return true
	}
	switch s := v.(type) {
	case []any:
		return len(s) == 0
	case []string:
		return len(s) == 0
	default:
		return false
	}
}

func onlyLoopbackOrSystemResolvers(v any) bool {
	items := resolverStrings(v)
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "system" {
			continue
		}
		if !strings.HasPrefix(s, "127.0.0.1") && !strings.HasPrefix(s, "udp://127.0.0.1") && !strings.HasPrefix(s, "[::1]") && !strings.HasPrefix(s, "::1") {
			return false
		}
	}
	return true
}

func resolverStrings(v any) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

func toAnyMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[string][]string:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	default:
		return nil
	}
}

func hasRuleSetPolicy(nsPolicy map[string]any) bool {
	for k := range nsPolicy {
		if strings.HasPrefix(k, "rule-set:") {
			return true
		}
	}
	return false
}

func findOverseasGroup(raw any) string {
	groups, ok := raw.([]any)
	if !ok {
		return ""
	}
	for _, item := range groups {
		gm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := gm["name"].(string); name == "海外加速" {
			return name
		}
	}
	return ""
}

func presentRuleSets(raw any, wanted []string) []string {
	rps, ok := raw.(map[string]any)
	if !ok || len(rps) == 0 {
		return nil
	}
	out := make([]string, 0, len(wanted))
	for _, id := range wanted {
		if _, exists := rps[id]; exists {
			out = append(out, id)
		}
	}
	return out
}

// collectProxyDNSPolicyDomains returns explicit domain rules whose compiled
// target is not DIRECT. Rule-set traffic is already covered by the golden
// overseas policy, while explicit entries need their own Mihomo policy keys.
func collectProxyDNSPolicyDomains(cfg map[string]any) []string {
	rawRules, ok := cfg["rules"].([]any)
	if !ok {
		if stringsRules, ok := cfg["rules"].([]string); ok {
			rawRules = make([]any, len(stringsRules))
			for i, rule := range stringsRules {
				rawRules[i] = rule
			}
		} else {
			return nil
		}
	}
	domains := map[string]bool{}
	explicitSeen := map[string]bool{}
	for _, raw := range rawRules {
		rule, ok := raw.(string)
		if !ok {
			continue
		}
		parts := strings.Split(rule, ",")
		if len(parts) < 3 {
			continue
		}
		kind := strings.ToUpper(strings.TrimSpace(parts[0]))
		if kind != "DOMAIN" && kind != "DOMAIN-SUFFIX" && kind != "DOMAIN-KEYWORD" {
			continue
		}
		if kind == "DOMAIN-KEYWORD" {
			continue
		}
		domain := strings.ToLower(strings.TrimSpace(parts[1]))
		domain = strings.TrimPrefix(domain, ".")
		if domain == "" || explicitSeen[domain] {
			continue
		}
		explicitSeen[domain] = true
		target := strings.TrimSpace(parts[len(parts)-1])
		if target == "" || strings.EqualFold(target, "DIRECT") {
			continue
		}
		if kind == "DOMAIN-SUFFIX" {
			domain = "+." + domain
		}
		if domain != "" {
			domains[domain] = true
		}
	}
	out := make([]string, 0, len(domains))
	for domain := range domains {
		out = append(out, domain)
	}
	sort.Strings(out)
	return out
}

func collectDirectRuleSetPolicyNames(cfg map[string]any) map[string]bool {
	rawRules, ok := cfg["rules"].([]any)
	if !ok {
		if stringsRules, ok := cfg["rules"].([]string); ok {
			rawRules = make([]any, len(stringsRules))
			for i, rule := range stringsRules {
				rawRules[i] = rule
			}
		} else {
			return nil
		}
	}
	out := map[string]bool{}
	for _, raw := range rawRules {
		rule, ok := raw.(string)
		if !ok {
			continue
		}
		parts := strings.Split(rule, ",")
		if len(parts) < 3 {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(parts[0])) != "RULE-SET" {
			continue
		}
		rpID := strings.TrimSpace(parts[1])
		target := strings.TrimSpace(parts[len(parts)-1])
		if rpID != "" && strings.EqualFold(target, "DIRECT") {
			out[rpID] = true
		}
	}
	return out
}

func collectProxyRuleSetPolicyNames(cfg map[string]any) []string {
	rawRules, ok := cfg["rules"].([]any)
	if !ok {
		if stringsRules, ok := cfg["rules"].([]string); ok {
			rawRules = make([]any, len(stringsRules))
			for i, rule := range stringsRules {
				rawRules[i] = rule
			}
		} else {
			return nil
		}
	}
	providers, _ := cfg["rule-providers"].(map[string]any)
	var out []string
	seen := map[string]bool{}
	for _, raw := range rawRules {
		rule, ok := raw.(string)
		if !ok {
			continue
		}
		parts := strings.Split(rule, ",")
		if len(parts) < 3 {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(parts[0])) != "RULE-SET" {
			continue
		}
		rpID := strings.TrimSpace(parts[1])
		target := strings.TrimSpace(parts[len(parts)-1])
		if rpID == "" || rpID == "geolocation-non-cn" || !strings.HasSuffix(rpID, "-domain") || seen[rpID] {
			continue
		}
		if target == "" || strings.EqualFold(target, "DIRECT") {
			continue
		}
		if len(providers) > 0 {
			if _, ok := providers[rpID]; !ok {
				continue
			}
		}
		seen[rpID] = true
		out = append(out, rpID)
	}
	sort.Strings(out)
	return out
}
