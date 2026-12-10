package policy

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

// IsNonExpiringTrafficPack reports whether a subscription quota represents a pay-as-you-go
// non-expiring traffic pack (positive total/remaining byte quota with no expiry timestamp
// and no periodic reset day, such as buyout traffic packs).
func IsNonExpiringTrafficPack(hasQuotaBytes bool, expiresAt string, hasResetDay bool) bool {
	return hasQuotaBytes && strings.TrimSpace(expiresAt) == "" && !hasResetDay
}

func quotaIsNonExpiringPack(q *Quota) bool {
	if q == nil {
		return false
	}
	hasBytes := (q.TotalBytes != nil && *q.TotalBytes > 0) || (q.RemainingBytes != nil && *q.RemainingBytes > 0)
	exp := ""
	if q.ExpiresAt != nil {
		exp = *q.ExpiresAt
	}
	return IsNonExpiringTrafficPack(hasBytes, exp, q.ResetDay != nil)
}

type RegionTemplate struct {
	ID          string
	Flag        string
	DisplayName string
	Order       int
	Regex       string
}

var DefaultRegionTemplates = []RegionTemplate{
	{ID: "hong_kong", Flag: "🇭🇰", DisplayName: "香港", Order: 10, Regex: `(?i)(?:香港|hong\s*kong|\bhk\b|🇭🇰)`},
	{ID: "macau", Flag: "🇲🇴", DisplayName: "澳门", Order: 15, Regex: `(?i)(?:澳门|澳門|macau|macao|\bmo\b|🇲🇴)`},
	{ID: "taiwan", Flag: "🇨🇳", DisplayName: "台湾", Order: 20, Regex: `(?i)(?:台湾|台灣|taiwan|\btw\b|🇹🇼)`},
	{ID: "japan", Flag: "🇯🇵", DisplayName: "日本", Order: 30, Regex: `(?i)(?:日本|japan|tokyo|osaka|\bjp\b|🇯🇵)`},
	{ID: "singapore", Flag: "🇸🇬", DisplayName: "新加坡", Order: 40, Regex: `(?i)(?:新加坡|狮城|singapore|\bsg\b|🇸🇬)`},
	{ID: "usa", Flag: "🇺🇸", DisplayName: "美国", Order: 50, Regex: `(?i)(?:美国|美國|united\s*states|america|\bus\b|\busa\b|los\s*angeles|san\s*jose|seattle|🇺🇸)`},
	{ID: "korea", Flag: "🇰🇷", DisplayName: "韩国", Order: 60, Regex: `(?i)(?:韩国|韓國|korea|seoul|\bkr\b|🇰🇷)`},
	{ID: "uk", Flag: "🇬🇧", DisplayName: "英国", Order: 70, Regex: `(?i)(?:英国|英國|united\s*kingdom|london|\buk\b|\bgb\b|🇬🇧)`},
	{ID: "germany", Flag: "🇩🇪", DisplayName: "德国", Order: 80, Regex: `(?i)(?:德国|德國|germany|frankfurt|\bde\b|🇩🇪)`},
	{ID: "russia", Flag: "🇷🇺", DisplayName: "俄罗斯", Order: 85, Regex: `(?i)(?:俄罗斯|俄羅斯|russia|moscow|\bru\b|🇷🇺)`},
}

// DiscoverInput summarizes parsed subscription node names for automatic region/policy synthesis.
type DiscoverInput struct {
	ID        string
	Section   string
	Role      string
	Billing   string
	Quota     *Quota
	NodeNames []string
}

// SynthesizePolicy constructs or reconciles a schema v3 PolicyDocumentV3 from discovered node names.
func SynthesizePolicy(target, recoveryRef string, inputs []DiscoverInput, existing *PolicyDocumentV3, defaultProbes []ServiceProbe) (PolicyDocumentV3, bool, error) {
	if len(inputs) == 0 {
		return PolicyDocumentV3{}, false, errors.New("last_provider_required")
	}
	sorted := append([]DiscoverInput(nil), inputs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	regions := map[string]Region{}
	providerRegions := map[string][]ProviderRegion{}
	providers := map[string]Provider{}
	recognized := false

	for _, in := range sorted {
		role := in.Role
		billing := in.Billing
		isBuyoutPack := quotaIsNonExpiringPack(in.Quota)
		if billing == "" {
			if isBuyoutPack {
				billing = "buyout"
			} else {
				billing = "subscription"
			}
		}
		if role == "" {
			role = "primary"
		}
		sec := in.Section
		if sec == "" {
			sec = in.ID
		}
		providers[in.ID] = Provider{
			Section: sec,
			Enabled: true,
			Role:    role,
			Billing: billing,
			Quota:   in.Quota,
		}
		if existing != nil {
			if prev, ok := existing.Providers[in.ID]; ok {
				if prev.Role != "" {
					p := providers[in.ID]
					p.Role = prev.Role
					if isBuyoutPack && (prev.Billing == "" || prev.Billing == "subscription") {
						p.Billing = "buyout"
					} else if prev.Billing != "" {
						p.Billing = prev.Billing
					}
					if p.Quota == nil {
						p.Quota = prev.Quota
					}
					providers[in.ID] = p
				}
			}
		}

		var mappings []ProviderRegion
		for _, tpl := range DefaultRegionTemplates {
			re := regexp.MustCompile(tpl.Regex)
			matched := false
			for _, name := range in.NodeNames {
				if re.MatchString(name) {
					matched = true
					break
				}
			}
			if matched {
				recognized = true
				flag := tpl.Flag
				regions[tpl.ID] = Region{
					Flag:         &flag,
					DisplayName:  tpl.DisplayName,
					Mode:         "automatic",
					DisplayOrder: tpl.Order,
				}
				mappings = append(mappings, ProviderRegion{Region: tpl.ID, Filter: tpl.Regex})
			}
		}
		if len(mappings) == 0 && len(in.NodeNames) > 0 {
			flag := "🌐"
			regions["global"] = Region{Flag: &flag, DisplayName: "通用节点", Mode: "automatic", DisplayOrder: 90}
			mappings = append(mappings, ProviderRegion{Region: "global", Filter: ".*"})
		}
		providerRegions[in.ID] = mappings
	}

	if len(regions) == 0 {
		flag := "🌐"
		regions["global"] = Region{Flag: &flag, DisplayName: "通用节点", Mode: "automatic", DisplayOrder: 90}
		for _, in := range sorted {
			if len(in.NodeNames) > 0 {
				providerRegions[in.ID] = []ProviderRegion{{Region: "global", Filter: ".*"}}
			}
		}
	}

	hasPrimary := false
	for _, pr := range providers {
		if pr.Enabled && pr.Role == "primary" {
			hasPrimary = true
			break
		}
	}
	if !hasPrimary {
		promoted := ""
		for _, in := range sorted {
			if pr, ok := providers[in.ID]; ok && pr.Enabled && len(in.NodeNames) > 0 {
				pr.Role = "primary"
				providers[in.ID] = pr
				promoted = in.ID
				break
			}
		}
		if promoted == "" {
			for _, in := range sorted {
				if pr, ok := providers[in.ID]; ok && pr.Enabled {
					pr.Role = "primary"
					providers[in.ID] = pr
					break
				}
			}
		}
	}

	ov := "overseas"
	egresses := map[string]Egress{
		"overseas": {DisplayName: "海外加速", DisplayOrder: 10, Enabled: true, Mode: "automatic", Scope: &Scope{}},
		"gemini":   {DisplayName: "Gemini", DisplayOrder: 20, Enabled: true, Mode: "automatic", FallbackEgress: &ov},
		"openai":   {DisplayName: "OpenAI", DisplayOrder: 25, Enabled: true, Mode: "automatic", FallbackEgress: &ov},
		"claude":   {DisplayName: "Claude", DisplayOrder: 30, Enabled: false, Mode: "automatic", FallbackEgress: &ov},
		"gmail":    {DisplayName: "Gmail", DisplayOrder: 40, Enabled: true, Mode: "automatic", FallbackEgress: &ov, Scope: &Scope{}},
		"disney":   {DisplayName: "Disney+", DisplayOrder: 50, Enabled: true, Mode: "automatic", FallbackEgress: &ov, Scope: &Scope{}},
		"netflix":  {DisplayName: "Netflix", DisplayOrder: 60, Enabled: false, Mode: "automatic", FallbackEgress: &ov, Scope: &Scope{}},
	}
	var aiExclude []string
	for _, rid := range []string{"hong_kong", "macau", "russia"} {
		if _, exists := regions[rid]; exists && len(regions)-len(aiExclude) > 1 {
			aiExclude = append(aiExclude, rid)
		}
	}
	for _, eid := range []string{"gemini", "openai", "claude"} {
		eg := egresses[eid]
		if len(aiExclude) > 0 {
			eg.Scope = &Scope{Regions: &ScopeFilter{Exclude: append([]string(nil), aiExclude...)}}
		} else {
			eg.Scope = &Scope{}
		}
		egresses[eid] = eg
	}

	if recoveryRef == "" {
		recoveryRef = "file:Original.json"
	}
	doc := PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            Main{Target: target, Enabled: false},
		PolicySource:    PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: RecoveryProfile{Ref: recoveryRef},
		Providers:       providers,
		Regions:         regions,
		ProviderRegions: providerRegions,
		Egresses:        egresses,
		ServiceProbes:   defaultProbes,
		Selection: Selection{
			RegionSwitchMarginMS: 150,
			LeafSwitchMarginMS:   150,
			MaxProbeConcurrency:  8,
			UnknownGraceRounds:   1,
			ProbeSlotCount:       2,
		},
		Automation: Automation{
			Enabled:                            true,
			SelectionIntervalSeconds:           1800,
			SubscriptionRefreshEnabled:         true,
			SubscriptionRefreshIntervalSeconds: 43200,
			PollIntervalSeconds:                15,
			StartupGraceSeconds:                120,
			RuntimeGraceSeconds:                45,
		},
		Checks: map[string]any{
			"latency": map[string]any{
				"method":          "mihomo_delay",
				"url":             "https://www.gstatic.com/generate_204",
				"timeout_ms":      5000,
				"expected_status": 204,
			},
		},
		FailOpen: map[string]any{
			"healthcheck": map[string]any{
				"interval_seconds": 300,
				"timeout_ms":       5000,
				"max_failed_times": 2,
				"path_probe_id":    "path",
				"guard_probe_id":   "guard",
			},
			"probes": []any{
				map[string]any{"id": "path", "url": "https://www.cloudflare.com/robots.txt", "expected_status": 200},
				map[string]any{"id": "guard", "url": "https://www.cloudflare.com/robots.txt", "expected_status": 200},
			},
		},
	}
	if existing != nil {
		doc.ServiceOverrides = existing.ServiceOverrides
		doc.CustomServices = existing.CustomServices
		doc.RoutingRules = existing.RoutingRules
		if existing.RecoveryProfile.Ref != "" {
			doc.RecoveryProfile = existing.RecoveryProfile
		}
		if len(existing.ServiceProbes) > 0 {
			doc.ServiceProbes = existing.ServiceProbes
		}
		if len(existing.Egresses) > 0 {
			for eid, eg := range existing.Egresses {
				egresses[eid] = eg
			}
			doc.Egresses = egresses
		}
		if existing.Selection.RegionSwitchMarginMS > 0 {
			doc.Selection = existing.Selection
		}
		if existing.Automation.SelectionIntervalSeconds > 0 {
			doc.Automation = existing.Automation
		}
	}
	return doc, recognized || len(sorted) > 0, nil
}
