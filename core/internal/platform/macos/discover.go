package macos

import (
	"errors"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

type regionTemplate struct {
	ID          string
	Flag        string
	DisplayName string
	Order       int
	Regex       string
}

var defaultRegionTemplates = []regionTemplate{
	{ID: "hong_kong", Flag: "🇭🇰", DisplayName: "香港", Order: 10, Regex: `(?i)(?:香港|hong\s*kong|\bhk\b|🇭🇰)`},
	{ID: "taiwan", Flag: "🇹🇼", DisplayName: "台湾", Order: 20, Regex: `(?i)(?:台湾|台灣|taiwan|\btw\b|🇹🇼)`},
	{ID: "japan", Flag: "🇯🇵", DisplayName: "日本", Order: 30, Regex: `(?i)(?:日本|japan|tokyo|osaka|\bjp\b|🇯🇵)`},
	{ID: "singapore", Flag: "🇸🇬", DisplayName: "新加坡", Order: 40, Regex: `(?i)(?:新加坡|狮城|singapore|\bsg\b|🇸🇬)`},
	{ID: "usa", Flag: "🇺🇸", DisplayName: "美国", Order: 50, Regex: `(?i)(?:美国|美國|united\s*states|america|\bus\b|\busa\b|los\s*angeles|san\s*jose|seattle|🇺🇸)`},
	{ID: "korea", Flag: "🇰🇷", DisplayName: "韩国", Order: 60, Regex: `(?i)(?:韩国|韓國|korea|seoul|\bkr\b|🇰🇷)`},
	{ID: "uk", Flag: "🇬🇧", DisplayName: "英国", Order: 70, Regex: `(?i)(?:英国|英國|united\s*kingdom|london|\buk\b|\bgb\b|🇬🇧)`},
	{ID: "germany", Flag: "🇩🇪", DisplayName: "德国", Order: 80, Regex: `(?i)(?:德国|德國|germany|frankfurt|\bde\b|🇩🇪)`},
}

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
		rec := meta[pid]
		if rec.Name == "" {
			rec = meta[sec]
		}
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
	enabledIDs := make([]string, 0, len(subs))
	for id, rec := range subs {
		if rec.Enabled {
			enabledIDs = append(enabledIDs, id)
		}
	}
	sort.Strings(enabledIDs)
	if len(enabledIDs) == 0 {
		return policy.PolicyDocumentV3{}, false, errors.New("last_provider_required")
	}

	parsedSubs := map[string]compiler.Subscription{}
	for _, id := range enabledIDs {
		subPath := filepath.Join(stateDir, "backend", "subscriptions", id+".yaml")
		sub, err := compiler.ParseSubscriptionFile(subPath, id, id)
		if err == nil && len(sub.Nodes) > 0 {
			parsedSubs[id] = sub
		}
	}

	regions := map[string]policy.Region{}
	providerRegions := map[string][]policy.ProviderRegion{}
	recognized := false

	for _, id := range enabledIDs {
		sub, ok := parsedSubs[id]
		if !ok {
			continue
		}
		var mappings []policy.ProviderRegion
		for _, tpl := range defaultRegionTemplates {
			re := regexp.MustCompile(tpl.Regex)
			matched := false
			for _, n := range sub.Nodes {
				if re.MatchString(n.Name) {
					matched = true
					break
				}
			}
			if matched {
				recognized = true
				flag := tpl.Flag
				regions[tpl.ID] = policy.Region{
					Flag:         &flag,
					DisplayName:  tpl.DisplayName,
					Mode:         "automatic",
					DisplayOrder: tpl.Order,
				}
				mappings = append(mappings, policy.ProviderRegion{
					Region: tpl.ID,
					Filter: tpl.Regex,
				})
			}
		}
		if len(mappings) == 0 && len(sub.Nodes) > 0 {
			flag := "🌐"
			regions["global"] = policy.Region{Flag: &flag, DisplayName: "通用节点", Mode: "automatic", DisplayOrder: 90}
			mappings = append(mappings, policy.ProviderRegion{Region: "global", Filter: ".*"})
		}
		providerRegions[id] = mappings
	}

	if len(regions) == 0 {
		flag := "🌐"
		regions["global"] = policy.Region{Flag: &flag, DisplayName: "通用节点", Mode: "automatic", DisplayOrder: 90}
		for _, id := range enabledIDs {
			providerRegions[id] = []policy.ProviderRegion{{Region: "global", Filter: ".*"}}
		}
	}

	providers := map[string]policy.Provider{}
	for _, id := range enabledIDs {
		role := "primary"
		billing := "subscription"
		var quota *policy.Quota
		if existing != nil {
			if prev, ok := existing.Providers[id]; ok {
				role = prev.Role
				billing = prev.Billing
				quota = prev.Quota
			}
		}
		providers[id] = policy.Provider{
			Section: id,
			Enabled: true,
			Role:    role,
			Billing: billing,
			Quota:   quota,
		}
	}

	ov := "overseas"
	egresses := map[string]policy.Egress{
		"overseas":  {DisplayName: "海外加速", DisplayOrder: 10, Enabled: true, Mode: "automatic", Scope: &policy.Scope{}},
		"ai":        {DisplayName: "AI 出口", DisplayOrder: 20, Enabled: true, Mode: "automatic", FallbackEgress: &ov},
		"streaming": {DisplayName: "流媒体", DisplayOrder: 30, Enabled: true, Mode: "automatic", FallbackEgress: &ov, Scope: &policy.Scope{}},
	}
	if _, hasHK := regions["hong_kong"]; hasHK && len(regions) > 1 {
		eg := egresses["ai"]
		eg.Scope = &policy.Scope{Regions: &policy.ScopeFilter{Exclude: []string{"hong_kong"}}}
		egresses["ai"] = eg
	} else {
		eg := egresses["ai"]
		eg.Scope = &policy.Scope{}
		egresses["ai"] = eg
	}

	var svcProbes []policy.ServiceProbe
	if existing != nil && len(existing.ServiceProbes) > 0 {
		svcProbes = existing.ServiceProbes
	} else if defaultProbes != nil {
		for _, sp := range defaultProbes.Probes {
			if sp.Service == "gemini" && sp.Mode == "required" {
				svcProbes = append(svcProbes, policy.ServiceProbe{
					ID: sp.ID, Label: sp.Label, Service: sp.Service, Mode: sp.Mode, Kind: sp.Kind, TimeoutMS: sp.TimeoutMS,
				})
			}
		}
	}

	doc := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "macos", Enabled: false},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers:       providers,
		Regions:         regions,
		ProviderRegions: providerRegions,
		Egresses:        egresses,
		ServiceProbes:   svcProbes,
		Selection: policy.Selection{
			RegionSwitchMarginMS: 150,
			LeafSwitchMarginMS:   150,
			MaxProbeConcurrency:  8,
			UnknownGraceRounds:   1,
			ProbeSlotCount:       2,
		},
		Automation: policy.Automation{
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
		doc.RoutingRules = existing.RoutingRules
		if existing.RecoveryProfile.Ref != "" {
			doc.RecoveryProfile = existing.RecoveryProfile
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
	return doc, recognized || len(parsedSubs) > 0, nil
}
