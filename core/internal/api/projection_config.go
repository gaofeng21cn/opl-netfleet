package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"reflect"
	"strings"
	"time"
)

// BuildDeviceConfigSnapshot builds a DeviceConfigSnapshot matching ui/src/types.ts.
func (s *Server) BuildDeviceConfigSnapshot(opts ProjectionOptions) map[string]any {
	s.mu.RLock()
	p, rev, base, subMgr, probePkg, rbMgr := s.current, s.revision, s.base, s.subs, s.probes, s.ruleBundle
	s.mu.RUnlock()

	if rev == "" {
		rev, _ = p.Revision()
	}
	backendID := nonEmptyString(opts.BackendID, "native-mihomo")
	backendName := nonEmptyString(opts.BackendName, "Mihomo 核心")
	active := p.Main.Enabled
	if opts.Active != nil {
		active = *opts.Active
	}

	subByID := map[string]subscriptions.Source{}
	providerOpts := []map[string]any{}
	allRegionIDs := sortedRegionIDs(p)
	if subMgr != nil {
		for _, src := range subMgr.List() {
			subByID[src.ID] = src
			sec := nonEmptyString(src.Section, src.ID)
			display := FormatSubscriptionDisplayName(src.Name, src.Alias, sec)
			regIDs := providerRegionIDs(p, src.ID)
			if len(regIDs) == 0 {
				regIDs = allRegionIDs
			}
			providerOpts = append(providerOpts, map[string]any{
				"id":           src.ID,
				"section":      sec,
				"display_name": display,
				"region_ids":   nonNilStringsCopy(regIDs),
			})
		}
	}

	providersOut := make([]map[string]any, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		src := subByID[pid]
		sec := nonEmptyString(pr.Section, pid)
		display := FormatSubscriptionDisplayName(src.Name, src.Alias, sec)
		regIDs := providerRegionIDs(p, pid)
		if len(regIDs) == 0 {
			regIDs = allRegionIDs
		}
		providersOut = append(providersOut, map[string]any{
			"id":           pid,
			"section":      sec,
			"display_name": display,
			"enabled":      pr.Enabled,
			"role":         nonEmptyString(pr.Role, "primary"),
			"billing":      nonEmptyString(pr.Billing, "subscription"),
			"region_ids":   nonNilStringsCopy(regIDs),
		})
	}

	regionsOut := make([]map[string]any, 0, len(p.Regions))
	regionOpts := make([]map[string]any, 0, len(p.Regions))
	for idx, rid := range allRegionIDs {
		reg := p.Regions[rid]
		order := reg.DisplayOrder
		if order == 0 {
			order = (idx + 1) * 10
		}
		regionsOut = append(regionsOut, map[string]any{
			"id":            rid,
			"flag":          reg.Flag,
			"display_name":  reg.DisplayName,
			"display_order": order,
			"mode":          nonEmptyString(reg.Mode, "automatic"),
		})
		regionOpts = append(regionOpts, map[string]any{
			"id":            rid,
			"code":          strings.ToUpper(rid),
			"display_name":  reg.DisplayName,
			"display_order": order,
		})
	}

	servicesOut := []map[string]any{}
	bgsOut := []map[string]any{}
	if base != nil {
		groupServices := map[string][]string{}
		for _, svc := range base.Services {
			if svc.BusinessGroup != "" {
				groupServices[svc.BusinessGroup] = append(groupServices[svc.BusinessGroup], svc.ID)
			}
			row := map[string]any{
				"id":             svc.ID,
				"display_name":   nonEmptyString(svc.DisplayName, svc.ID),
				"business_group": svc.BusinessGroup,
				"default_egress": nonEmptyString(svc.DefaultEgress, "direct"),
				"rules":          nonNilStringsCopy(svc.Rules),
			}
			if svc.Ecosystem != "" {
				row["ecosystem"] = svc.Ecosystem
			}
			servicesOut = append(servicesOut, row)
		}
		for _, bg := range base.BusinessGroups {
			bgsOut = append(bgsOut, map[string]any{
				"id":            bg.ID,
				"display_name":  bg.DisplayName,
				"display_order": bg.DisplayOrder,
				"service_ids":   nonNilStrings(groupServices[bg.ID]),
			})
		}
	}

	egressesOut := make([]map[string]any, 0, len(p.Egresses))
	for _, eid := range sortedEgressIDs(p) {
		eg := p.Egresses[eid]
		row := map[string]any{
			"id":              eid,
			"display_name":    eg.DisplayName,
			"display_order":   eg.DisplayOrder,
			"enabled":         eg.Enabled,
			"mode":            nonEmptyString(eg.Mode, "automatic"),
			"fallback_egress": eg.FallbackEgress,
		}
		if eg.Scope != nil {
			row["scope"] = eg.Scope
			if regions := eg.Scope.Regions; regions != nil {
				row["allow_regions"] = nonNilStrings(regions.Allow)
				row["exclude_regions"] = nonNilStrings(regions.Exclude)
			}
		}
		if eg.RegionSwitchMarginMS > 0 {
			row["region_switch_margin_ms"] = eg.RegionSwitchMarginMS
		}
		if eg.LeafSwitchMarginMS > 0 {
			row["leaf_switch_margin_ms"] = eg.LeafSwitchMarginMS
		}
		if eg.Temporary {
			row["temporary"] = true
			row["expires_at"] = eg.ExpiresAt
		}
		if eg.ManualRegion != "" {
			row["manual_region"] = eg.ManualRegion
		}
		egressesOut = append(egressesOut, row)
	}

	customServicesOut := p.CustomServices
	if customServicesOut == nil {
		customServicesOut = []policy.CustomService{}
	}
	overrides := p.ServiceOverrides
	if overrides == nil {
		overrides = map[string]policy.ServiceOverride{}
	}
	rules := p.RoutingRules
	if rules == nil {
		rules = []policy.RoutingRule{}
	}
	probes := p.ServiceProbes
	if probes == nil {
		probes = []policy.ServiceProbe{}
	}

	policySources := opts.PolicySources
	if len(policySources) == 0 {
		label := "NetFleet 内置基础策略"
		if p.PolicySource.Kind == "profile" {
			label = "沿用当前配置"
		}
		policySources = []map[string]any{
			{"kind": nonEmptyString(p.PolicySource.Kind, "bundle"), "ref": nonEmptyString(p.PolicySource.Ref, "bundle:base-v2"), "display_name": label},
		}
	}
	recoveryOpts := opts.RecoveryOptions
	if len(recoveryOpts) == 0 {
		recoveryOpts = []map[string]any{
			{"ref": nonEmptyString(p.RecoveryProfile.Ref, "file:Original.json"), "display_name": nonEmptyString(opts.RecoveryDisplay, "当前原生配置")},
		}
	}

	sel := p.EffectiveSelection()
	latencyURL := extractString(p.Checks, "latency", "url", "https://www.gstatic.com/generate_204")
	pathProbeURL := extractProbeURL(p.FailOpen, "path", "https://www.cloudflare.com/robots.txt")
	guardProbeURL := extractProbeURL(p.FailOpen, "guard", pathProbeURL)
	hcInterval := extractInt(p.FailOpen, "healthcheck", "interval_seconds", 300)
	graceSec := p.Automation.RuntimeGraceSeconds
	if graceSec <= 0 {
		graceSec = 120
	}
	selInterval := p.Automation.SelectionIntervalSeconds
	if selInterval <= 0 {
		selInterval = 1800
	}
	subInterval := p.Automation.SubscriptionRefreshIntervalSeconds
	if subInterval <= 0 {
		subInterval = 43200
	}
	ruleInterval := p.Automation.RuleRefreshIntervalSeconds
	if ruleInterval <= 0 {
		ruleInterval = 604800
	}

	excludedProtocols := policy.NormalizeProtocolList(p.Main.ExcludeProtocols)
	if excludedProtocols == nil {
		excludedProtocols = []string{}
	}
	safetyMap := map[string]any{
		"region_switch_margin_ms":      sel.RegionSwitchMarginMS,
		"leaf_switch_margin_ms":        sel.LeafSwitchMarginMS,
		"runtime_grace_seconds":        graceSec,
		"healthcheck_interval_seconds": hcInterval,
		"latency_url":                  latencyURL,
		"path_probe_url":               pathProbeURL,
		"guard_probe_url":              guardProbeURL,
		"block_proxy_quic":             p.Main.BlockProxyQUIC,
		"tailscale_bypass":             p.Main.TailscaleBypassEnabled(),
		"direct_cdn_opt":               p.Main.DirectCDNOptEnabled(),
		"exclude_protocols":            excludedProtocols,
	}
	if rbMgr != nil {
		if pin := rbMgr.StatusSnapshot().PinnedVersion; pin != nil && *pin != "" {
			safetyMap["rule_bundle_pin"] = *pin
		} else {
			safetyMap["rule_bundle_pin"] = nil
		}
	}
	payload := map[string]any{
		"revision":      rev,
		"active":        active,
		"pending_apply": opts.PendingApply,
		"backend": map[string]any{
			"id":           backendID,
			"display_name": backendName,
			"features": map[string]any{
				"config_apply": true,
				"rule_refresh": opts.RuleRefresh,
			},
		},
		"policy_source":            policySources[0],
		"policy_source_options":    policySources,
		"recovery_profile":         recoveryOpts[0],
		"recovery_profile_options": recoveryOpts,
		"providers":                providersOut,
		"provider_options":         providerOpts,
		"regions":                  regionsOut,
		"region_options":           regionOpts,
		"services":                 servicesOut,
		"service_cards":            buildServiceCardsProjection(p, base, nil, time.Now().Unix()),
		"custom_services":          customServicesOut,
		"business_groups":          bgsOut,
		"egresses":                 egressesOut,
		"service_overrides":        overrides,
		"routing_rules":            rules,
		"service_probes":           probes,
		"automation": map[string]any{
			"enabled":                               p.Automation.Enabled,
			"selection_interval_seconds":            selInterval,
			"subscription_refresh_enabled":          p.Automation.SubscriptionRefreshEnabled,
			"subscription_refresh_interval_seconds": subInterval,
			"rule_refresh_enabled":                  p.Automation.RuleRefreshEnabled,
			"rule_refresh_interval_seconds":         ruleInterval,
		},
		"health_probes_shared": pathProbeURL == guardProbeURL,
		"safety":               safetyMap,
	}
	if probePkg != nil && len(probePkg.Probes) > 0 {
		builtin := make([]map[string]any, 0, len(probePkg.Probes))
		for _, sp := range probePkg.Probes {
			target := ""
			switch {
			case sp.Kind == "tls" && sp.TLSStep != nil:
				target = fmt.Sprintf("%s:%d", sp.TLSStep.Host, sp.TLSStep.Port)
			case sp.Kind == "ssh" && sp.SSHStep != nil:
				target = fmt.Sprintf("%s:%d", sp.SSHStep.Host, sp.SSHStep.Port)
			case sp.ID == "disney-region":
				target = "Disney+ 地区资格"
			case sp.ID == "netflix-region":
				target = "Netflix 地区资格"
			case sp.Kind == "http" && len(sp.HTTPSteps) > 0:
				target = sp.HTTPSteps[0].URL
			}
			builtin = append(builtin, map[string]any{
				"id":              sp.ID,
				"label":           nonEmptyString(sp.Label, sp.ID),
				"service":         sp.Service,
				"kind":            sp.Kind,
				"default_enabled": sp.Enabled == nil || *sp.Enabled,
				"default_mode":    sp.Mode,
				"timeout_ms":      sp.TimeoutMS,
				"target":          target,
			})
		}
		payload["builtin_service_probes"] = builtin
	}
	return payload
}

// MergeConfigMutation merges a validated UI ConfigMutationRequest into a copy of current PolicyDocumentV3.
func (s *Server) MergeConfigMutation(raw json.RawMessage) (policy.PolicyDocumentV3, string, error) {
	var req ConfigMutationRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return policy.PolicyDocumentV3{}, "", fmt.Errorf("config_request_unreadable: %w", err)
	}
	s.mu.RLock()
	cur := s.current
	curRev := s.revision
	base := s.base
	s.mu.RUnlock()

	if curRev != "" && req.Revision != "" && req.Revision != curRev {
		return policy.PolicyDocumentV3{}, curRev, errors.New("config_revision_conflict")
	}

	next := cur
	next.SchemaVersion = 3
	if req.PolicySource != nil && req.PolicySource.Kind != "" && req.PolicySource.Ref != "" {
		next.PolicySource = *req.PolicySource
	}
	if req.RecoveryProfile != "" {
		next.RecoveryProfile.Ref = req.RecoveryProfile
	}
	if req.Providers != nil {
		nextProviders := make(map[string]policy.Provider, len(req.Providers))
		for id, edit := range req.Providers {
			prev := cur.Providers[id]
			prev.Section = nonEmptyString(edit.Section, prev.Section)
			if prev.Section == "" {
				prev.Section = id
			}
			prev.Enabled = edit.Enabled
			prev.Role = nonEmptyString(edit.Role, nonEmptyString(prev.Role, "primary"))
			prev.Billing = nonEmptyString(edit.Billing, nonEmptyString(prev.Billing, "subscription"))
			nextProviders[id] = prev
		}
		next.Providers = nextProviders
	}
	if req.Regions != nil {
		nextRegions := make(map[string]policy.Region, len(req.Regions))
		for id, edit := range req.Regions {
			prev := cur.Regions[id]
			prev.DisplayName = nonEmptyString(edit.DisplayName, prev.DisplayName)
			prev.Mode = nonEmptyString(edit.Mode, nonEmptyString(prev.Mode, "automatic"))
			if edit.Flag != nil {
				prev.Flag = edit.Flag
			}
			nextRegions[id] = prev
		}
		next.Regions = nextRegions
	}
	if req.ProviderRegions != nil {
		next.ProviderRegions = req.ProviderRegions
	}
	if req.Egresses != nil {
		nextEgresses := make(map[string]policy.Egress, len(req.Egresses))
		for id, edit := range req.Egresses {
			prev := cur.Egresses[id]
			prev.DisplayName = nonEmptyString(edit.DisplayName, prev.DisplayName)
			if edit.DisplayOrder != nil {
				prev.DisplayOrder = *edit.DisplayOrder
			}
			prev.Enabled = edit.Enabled
			prev.Mode = nonEmptyString(edit.Mode, nonEmptyString(prev.Mode, "automatic"))
			if edit.ManualRegion != nil {
				prev.ManualRegion = strings.TrimSpace(*edit.ManualRegion)
			} else if prev.Mode == "automatic" {
				prev.ManualRegion = ""
			}
			if edit.Temporary != nil {
				prev.Temporary = *edit.Temporary
			}
			if edit.ExpiresAt != nil {
				exp := *edit.ExpiresAt
				prev.ExpiresAt = &exp
			} else if edit.Temporary != nil && !*edit.Temporary {
				prev.ExpiresAt = nil
			}
			if edit.Scope != nil {
				prev.Scope = edit.Scope
			}
			prev.FallbackEgress = edit.FallbackEgress
			if edit.RegionSwitchMarginMS != nil {
				prev.RegionSwitchMarginMS = *edit.RegionSwitchMarginMS
			}
			if edit.LeafSwitchMarginMS != nil {
				prev.LeafSwitchMarginMS = *edit.LeafSwitchMarginMS
			}
			nextEgresses[id] = prev
		}
		next.Egresses = nextEgresses
	}
	if req.ServiceOverrides != nil {
		next.ServiceOverrides = req.ServiceOverrides
	}
	if req.CustomServices != nil {
		next.CustomServices = req.CustomServices
	}
	if req.RoutingRules != nil {
		next.RoutingRules = req.RoutingRules
	}
	if req.ServiceProbes != nil {
		next.ServiceProbes = req.ServiceProbes
	}
	if req.Automation != nil {
		auto := cur.Automation
		auto.Enabled = req.Automation.Enabled
		if req.Automation.SelectionIntervalSeconds > 0 {
			auto.SelectionIntervalSeconds = req.Automation.SelectionIntervalSeconds
		}
		auto.SubscriptionRefreshEnabled = req.Automation.SubscriptionRefreshEnabled
		if req.Automation.SubscriptionRefreshIntervalSeconds > 0 {
			auto.SubscriptionRefreshIntervalSeconds = req.Automation.SubscriptionRefreshIntervalSeconds
		}
		auto.RuleRefreshEnabled = req.Automation.RuleRefreshEnabled
		if req.Automation.RuleRefreshIntervalSeconds > 0 {
			auto.RuleRefreshIntervalSeconds = req.Automation.RuleRefreshIntervalSeconds
		}
		next.Automation = auto
	}
	if req.Safety != nil {
		if req.Safety.RegionSwitchMarginMS != nil {
			next.Selection.RegionSwitchMarginMS = *req.Safety.RegionSwitchMarginMS
		}
		if req.Safety.LeafSwitchMarginMS != nil {
			next.Selection.LeafSwitchMarginMS = *req.Safety.LeafSwitchMarginMS
		}
		if req.Safety.RuntimeGraceSeconds != nil {
			next.Automation.RuntimeGraceSeconds = *req.Safety.RuntimeGraceSeconds
		}
		if req.Safety.LatencyURL != nil && *req.Safety.LatencyURL != "" {
			if next.Checks == nil {
				next.Checks = map[string]any{}
			}
			lat, _ := next.Checks["latency"].(map[string]any)
			if lat == nil {
				lat = map[string]any{"method": "mihomo_delay", "timeout_ms": 5000}
			}
			lat["url"] = *req.Safety.LatencyURL
			next.Checks["latency"] = lat
		}
		if req.Safety.BlockProxyQUIC != nil {
			next.Main.BlockProxyQUIC = *req.Safety.BlockProxyQUIC
		}
		if req.Safety.TailscaleBypass != nil {
			next.Main.TailscaleBypass = req.Safety.TailscaleBypass
		}
		if req.Safety.ExcludeProtocols != nil {
			next.Main.ExcludeProtocols = policy.NormalizeProtocolList(*req.Safety.ExcludeProtocols)
		}
		if req.Safety.DirectCDNOpt != nil {
			next.Main.DirectCDNOpt = req.Safety.DirectCDNOpt
		}
		if req.Safety.RuleBundlePin != nil && s.ruleBundle != nil {
			s.ruleBundle.SetPinnedVersion(req.Safety.RuleBundlePin)
		}
	}

	var services []policy.Service
	if base != nil {
		services = base.Services
	}
	if err := next.ValidateWithServices(services); err != nil {
		return policy.PolicyDocumentV3{}, curRev, fmt.Errorf("config_invalid: %w", err)
	}
	rev, err := next.Revision()
	return next, rev, err
}

// DiffPolicies returns structured changes between two PolicyDocumentV3 versions for config_validate.
func DiffPolicies(cur, next policy.PolicyDocumentV3, _ *policy.BaseBundle) []map[string]any {
	changes := []map[string]any{}
	add := func(scope, id, field string, before, after any) {
		changes = append(changes, map[string]any{
			"scope":  scope,
			"id":     id,
			"field":  field,
			"before": before,
			"after":  after,
		})
	}
	if cur.PolicySource.Ref != next.PolicySource.Ref {
		add("foundation", "", "policy_source", cur.PolicySource, next.PolicySource)
	}
	if cur.RecoveryProfile.Ref != next.RecoveryProfile.Ref {
		add("foundation", "", "recovery_profile", cur.RecoveryProfile.Ref, next.RecoveryProfile.Ref)
	}
	if cur.Main.BlockProxyQUIC != next.Main.BlockProxyQUIC {
		add("safety", "", "block_proxy_quic", cur.Main.BlockProxyQUIC, next.Main.BlockProxyQUIC)
	}
	if before, after := cur.Main.TailscaleBypassEnabled(), next.Main.TailscaleBypassEnabled(); before != after {
		add("safety", "", "tailscale_bypass", before, after)
	}
	if before, after := policy.NormalizeProtocolList(cur.Main.ExcludeProtocols), policy.NormalizeProtocolList(next.Main.ExcludeProtocols); !reflect.DeepEqual(before, after) {
		add("safety", "", "exclude_protocols", before, after)
	}
	if before, after := cur.Main.DirectCDNOptEnabled(), next.Main.DirectCDNOptEnabled(); before != after {
		add("safety", "", "direct_cdn_opt", before, after)
	}
	provKeys := map[string]bool{}
	for k := range cur.Providers {
		provKeys[k] = true
	}
	for k := range next.Providers {
		provKeys[k] = true
	}
	for _, pid := range policy.SortedIDs(provKeys) {
		a, okA := cur.Providers[pid]
		b, okB := next.Providers[pid]
		if !okA || !okB {
			add("provider", pid, "item", okA, okB)
			continue
		}
		if a.Enabled != b.Enabled {
			add("provider", pid, "enabled", a.Enabled, b.Enabled)
		}
		if a.Role != b.Role {
			add("provider", pid, "role", a.Role, b.Role)
		}
		if a.Billing != b.Billing {
			add("provider", pid, "billing", a.Billing, b.Billing)
		}
		if !reflect.DeepEqual(providerRegionIDs(cur, pid), providerRegionIDs(next, pid)) {
			add("provider", pid, "region_ids", providerRegionIDs(cur, pid), providerRegionIDs(next, pid))
		}
	}
	regKeys := map[string]bool{}
	for k := range cur.Regions {
		regKeys[k] = true
	}
	for k := range next.Regions {
		regKeys[k] = true
	}
	for _, rid := range policy.SortedIDs(regKeys) {
		a, okA := cur.Regions[rid]
		b, okB := next.Regions[rid]
		if !okA || !okB {
			add("region", rid, "item", okA, okB)
			continue
		}
		if a.DisplayName != b.DisplayName {
			add("region", rid, "display_name", a.DisplayName, b.DisplayName)
		}
		if a.Mode != b.Mode {
			add("region", rid, "mode", a.Mode, b.Mode)
		}
	}
	egKeys := map[string]bool{}
	for k := range cur.Egresses {
		egKeys[k] = true
	}
	for k := range next.Egresses {
		egKeys[k] = true
	}
	for _, eid := range policy.SortedIDs(egKeys) {
		a, okA := cur.Egresses[eid]
		b, okB := next.Egresses[eid]
		if !okA || !okB {
			add("egress", eid, "item", okA, okB)
			continue
		}
		if a.Enabled != b.Enabled {
			add("egress", eid, "enabled", a.Enabled, b.Enabled)
		}
		if a.Mode != b.Mode {
			add("egress", eid, "mode", a.Mode, b.Mode)
		}
		if !reflect.DeepEqual(a.Scope, b.Scope) {
			add("egress", eid, "scope", a.Scope, b.Scope)
		}
		if !reflect.DeepEqual(a.FallbackEgress, b.FallbackEgress) {
			add("egress", eid, "fallback_egress", a.FallbackEgress, b.FallbackEgress)
		}
	}
	if !reflect.DeepEqual(cur.ServiceOverrides, next.ServiceOverrides) {
		add("routing", "", "service_overrides", len(cur.ServiceOverrides), len(next.ServiceOverrides))
	}
	if !reflect.DeepEqual(cur.CustomServices, next.CustomServices) {
		add("routing", "", "custom_services", len(cur.CustomServices), len(next.CustomServices))
	}
	if !reflect.DeepEqual(cur.RoutingRules, next.RoutingRules) {
		add("routing", "", "routing_rules", len(cur.RoutingRules), len(next.RoutingRules))
	}
	builtinIDs := map[string]bool{}
	splitProbes := func(probes []policy.ServiceProbe) (map[string][]string, []policy.ServiceProbe) {
		builtin := map[string][]string{}
		var custom []policy.ServiceProbe
		for _, sp := range probes {
			if sp.Kind != "builtin" {
				custom = append(custom, sp)
				continue
			}
			builtinIDs[sp.ID] = true
			values := []string{sp.Mode}
			if sp.Enabled != nil {
				values = append(values, fmt.Sprintf("enabled=%t", *sp.Enabled))
			}
			if sp.TimeoutMS > 0 {
				values = append(values, fmt.Sprintf("%d ms", sp.TimeoutMS))
			}
			if sp.Label != "" {
				values = append(values, sp.Label)
			}
			builtin[sp.ID] = values
		}
		return builtin, custom
	}
	curBuiltin, curCustom := splitProbes(cur.ServiceProbes)
	nextBuiltin, nextCustom := splitProbes(next.ServiceProbes)
	for _, id := range policy.SortedIDs(builtinIDs) {
		if before, after := curBuiltin[id], nextBuiltin[id]; !reflect.DeepEqual(before, after) {
			add("safety", id, "service_probes", before, after)
		}
	}
	if !reflect.DeepEqual(curCustom, nextCustom) {
		add("safety", "", "service_probes", len(curCustom), len(nextCustom))
	}
	if cur.Automation.Enabled != next.Automation.Enabled {
		add("automation", "", "enabled", cur.Automation.Enabled, next.Automation.Enabled)
	}
	if cur.Automation.SelectionIntervalSeconds != next.Automation.SelectionIntervalSeconds {
		add("automation", "", "selection_interval_seconds", cur.Automation.SelectionIntervalSeconds, next.Automation.SelectionIntervalSeconds)
	}
	if cur.Automation.SubscriptionRefreshEnabled != next.Automation.SubscriptionRefreshEnabled {
		add("automation", "", "subscription_refresh_enabled", cur.Automation.SubscriptionRefreshEnabled, next.Automation.SubscriptionRefreshEnabled)
	}
	if cur.Automation.SubscriptionRefreshIntervalSeconds != next.Automation.SubscriptionRefreshIntervalSeconds {
		add("automation", "", "subscription_refresh_interval_seconds", cur.Automation.SubscriptionRefreshIntervalSeconds, next.Automation.SubscriptionRefreshIntervalSeconds)
	}
	curSel, nextSel := cur.EffectiveSelection(), next.EffectiveSelection()
	if curSel.RegionSwitchMarginMS != nextSel.RegionSwitchMarginMS {
		add("safety", "", "region_switch_margin_ms", curSel.RegionSwitchMarginMS, nextSel.RegionSwitchMarginMS)
	}
	if curSel.LeafSwitchMarginMS != nextSel.LeafSwitchMarginMS {
		add("safety", "", "leaf_switch_margin_ms", curSel.LeafSwitchMarginMS, nextSel.LeafSwitchMarginMS)
	}
	if cur.Automation.RuntimeGraceSeconds != next.Automation.RuntimeGraceSeconds {
		add("safety", "", "runtime_grace_seconds", cur.Automation.RuntimeGraceSeconds, next.Automation.RuntimeGraceSeconds)
	}
	return changes
}
