package policy

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
)

const DefaultTemporaryTTLSeconds int64 = 7200

var customServiceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

var guardrailServices = map[string]bool{
	"tailscale-direct": true,
	"private-direct":   true,
	"cn-direct":        true,
	"overseas-default": true,
}

var builtinDefaultEgressState = map[string]struct {
	displayName  string
	displayOrder int
	enabled      bool
	aiScope      bool
}{
	"gemini":  {displayName: "Gemini", displayOrder: 20, enabled: true, aiScope: true},
	"openai":  {displayName: "OpenAI", displayOrder: 25, enabled: true, aiScope: true},
	"claude":  {displayName: "Claude", displayOrder: 30, enabled: false, aiScope: true},
	"gmail":   {displayName: "Gmail", displayOrder: 40, enabled: true, aiScope: false},
	"disney":  {displayName: "Disney+", displayOrder: 50, enabled: true, aiScope: false},
	"netflix": {displayName: "Netflix", displayOrder: 60, enabled: false, aiScope: false},
}

// IsGuardrailService reports whether id is a locked system guardrail/catch-all service.
func IsGuardrailService(id string) bool {
	return guardrailServices[strings.TrimSpace(id)]
}

// CardEgressID returns the dedicated Mihomo egress ID when service card svcID is independently activated.
func CardEgressID(svcID string) string {
	if svcID == "disney-plus" {
		return "disney"
	}
	return svcID
}

// PresetBaseTrunk returns the factory-preset trunk ("direct" or "overseas") for svc.
func PresetBaseTrunk(svc Service) string {
	if svc.DefaultEgress == "direct" || svc.BusinessGroup == "direct" {
		return "direct"
	}
	return "overseas"
}

// EffectiveBaseTrunk resolves the user-configured or preset base trunk ("direct" or "overseas") for svc.
func EffectiveBaseTrunk(p PolicyDocumentV3, svc Service) string {
	if ov, ok := p.ServiceOverrides[svc.ID]; ok {
		if ov.BaseTrunk == "direct" || ov.BaseTrunk == "overseas" {
			return ov.BaseTrunk
		}
	}
	return PresetBaseTrunk(svc)
}

// RoutingRuleToSpec converts a RoutingRule (domain_suffix or ip_cidr) into a targetless base-bundle rule string.
func RoutingRuleToSpec(r RoutingRule) (string, bool) {
	switch r.Kind {
	case "domain_suffix":
		dom := NormalizeDomainSuffix(r.Value)
		if dom == "" {
			return "", false
		}
		return "DOMAIN-SUFFIX," + dom, true
	case "ip_cidr":
		cidr, err := NormalizeCIDR(r.Value)
		if err != nil || cidr == "" {
			return "", false
		}
		if strings.Contains(cidr, ":") {
			return "IP-CIDR6," + cidr + ",no-resolve", true
		}
		return "IP-CIDR," + cidr + ",no-resolve", true
	default:
		return "", false
	}
}

// EffectiveServices merges built-in base services (including any ExtraRules from ServiceOverrides)
// with user-defined CustomServices positioned right after private-direct so custom cards take priority
// over broad built-in sets and catch-all guardrails without overriding tailscale/private LAN bypass.
func EffectiveServices(p PolicyDocumentV3, base []Service) []Service {
	customConverted := make([]Service, 0, len(p.CustomServices))
	for _, cs := range p.CustomServices {
		trunk := cs.BaseTrunk
		if trunk != "direct" && trunk != "overseas" {
			trunk = "overseas"
		}
		rules := make([]string, 0, len(cs.Rules))
		for _, r := range cs.Rules {
			if spec, ok := RoutingRuleToSpec(r); ok {
				rules = append(rules, spec)
			}
		}
		customConverted = append(customConverted, Service{
			ID:            cs.ID,
			DisplayName:   cs.DisplayName,
			BusinessGroup: trunk,
			DefaultEgress: trunk,
			Rules:         rules,
		})
	}

	if len(base) == 0 {
		return customConverted
	}

	out := make([]Service, 0, len(base)+len(customConverted))
	insertedCustom := false
	for _, svc := range base {
		cp := svc
		cp.Rules = append([]string(nil), svc.Rules...)
		if ov, ok := p.ServiceOverrides[svc.ID]; ok && len(ov.ExtraRules) > 0 {
			extra := make([]string, 0, len(ov.ExtraRules))
			for _, r := range ov.ExtraRules {
				if spec, ok := RoutingRuleToSpec(r); ok {
					extra = append(extra, spec)
				}
			}
			cp.Rules = append(extra, cp.Rules...)
		}
		out = append(out, cp)
		if !insertedCustom && svc.ID == "private-direct" {
			out = append(out, customConverted...)
			insertedCustom = true
		}
	}
	if !insertedCustom {
		// Fallback if base bundle omitted private-direct: insert before cn-direct / overseas-default.
		merged := make([]Service, 0, len(out)+len(customConverted))
		for _, svc := range out {
			if !insertedCustom && (svc.ID == "cn-direct" || svc.ID == "overseas-default") {
				merged = append(merged, customConverted...)
				insertedCustom = true
			}
			merged = append(merged, svc)
		}
		if !insertedCustom {
			merged = append(merged, customConverted...)
		}
		return merged
	}
	return out
}

// ResolveServiceTarget determines the configured target egress ID (or "direct") for svc under policy p,
// preserving existing base-v2 semantics (e.g. apple-intelligence -> openai) while supporting universal
// Service Cards (customizable base_trunk + independent card egress activation).
func ResolveServiceTarget(p PolicyDocumentV3, svc Service, enabledEgresses map[string]bool) string {
	ov, hasOv := p.ServiceOverrides[svc.ID]
	if hasOv {
		if ov.Target == "direct" || ov.Egress == "direct" {
			return "direct"
		}
		if ov.Egress != "" && enabledEgresses[ov.Egress] {
			return ov.Egress
		}
	}
	cardEgressID := CardEgressID(svc.ID)
	if enabledEgresses[cardEgressID] {
		// Only bind automatically to cardEgressID when no explicit BaseTrunk override is holding a follow_trunk state,
		// OR when cardEgressID is enabled (since enabling a card's dedicated egress activates it).
		return cardEgressID
	}
	if hasOv && (ov.BaseTrunk == "direct" || ov.BaseTrunk == "overseas") {
		return ov.BaseTrunk
	}
	if ov.Egress != "" {
		return ov.Egress
	}
	if svc.Ecosystem != "" && svc.Ecosystem != svc.ID {
		if ecoOv, ok := p.ServiceOverrides[svc.Ecosystem]; ok {
			if ecoOv.Target == "direct" || ecoOv.Egress == "direct" {
				return "direct"
			}
			if ecoOv.Egress != "" && enabledEgresses[ecoOv.Egress] {
				return ecoOv.Egress
			}
		}
		ecoCardEgressID := CardEgressID(svc.Ecosystem)
		if enabledEgresses[ecoCardEgressID] {
			return ecoCardEgressID
		}
		if ecoOv, ok := p.ServiceOverrides[svc.Ecosystem]; ok {
			if ecoOv.BaseTrunk == "direct" || ecoOv.BaseTrunk == "overseas" {
				return ecoOv.BaseTrunk
			}
			if ecoOv.Egress != "" {
				return ecoOv.Egress
			}
		}
	}
	return svc.DefaultEgress
}

// ExtractServiceMatchPayloads extracts rule-set IDs, domain suffixes/exact domains, and CIDRs for connection eviction.
func ExtractServiceMatchPayloads(svc Service) (ruleSets, domains, cidrs []string) {
	seenRS, seenDom, seenCIDR := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, raw := range svc.Rules {
		parts := strings.Split(raw, ",")
		if len(parts) < 2 {
			continue
		}
		kind := strings.ToUpper(strings.TrimSpace(parts[0]))
		val := strings.TrimSpace(parts[1])
		switch kind {
		case "RULE-SET":
			key := strings.ToLower(val)
			if key != "" && !seenRS[key] {
				seenRS[key] = true
				ruleSets = append(ruleSets, val)
			}
		case "DOMAIN", "DOMAIN-SUFFIX":
			dom := NormalizeDomainSuffix(val)
			if dom != "" && !seenDom[dom] {
				seenDom[dom] = true
				domains = append(domains, dom)
			}
		case "IP-CIDR", "IP-CIDR6":
			if c, err := NormalizeCIDR(val); err == nil && !seenCIDR[c] {
				seenCIDR[c] = true
				cidrs = append(cidrs, c)
			}
		}
	}
	return ruleSets, domains, cidrs
}

// DirectServiceCIDRs collects all IPv4 and IPv6 CIDRs from CustomServices and ServiceOverrides.ExtraRules
// that currently resolve to DIRECT so OpenWrt nftables direct_bypass_ip stays aligned.
func DirectServiceCIDRs(p PolicyDocumentV3, base []Service) []RoutingRule {
	enabled := make(map[string]bool, len(p.Egresses))
	for id, eg := range p.Egresses {
		if eg.Enabled {
			enabled[id] = true
		}
	}
	var out []RoutingRule
	eff := EffectiveServices(p, base)
	customMap := make(map[string]CustomService, len(p.CustomServices))
	for _, cs := range p.CustomServices {
		customMap[cs.ID] = cs
	}
	for _, svc := range eff {
		if IsGuardrailService(svc.ID) {
			continue
		}
		target := ResolveServiceTarget(p, svc, enabled)
		if target != "direct" {
			continue
		}
		if cs, ok := customMap[svc.ID]; ok {
			for _, r := range cs.Rules {
				if r.Kind == "ip_cidr" {
					out = append(out, RoutingRule{Kind: "ip_cidr", Value: r.Value, Target: "direct"})
				}
			}
		}
		if ov, ok := p.ServiceOverrides[svc.ID]; ok {
			for _, r := range ov.ExtraRules {
				if r.Kind == "ip_cidr" {
					out = append(out, RoutingRule{Kind: "ip_cidr", Value: r.Value, Target: "direct"})
				}
			}
		}
	}
	return out
}

// ServiceCardMutation describes an atomic update to a built-in or custom Service Card.
type ServiceCardMutation struct {
	Revision       string        `json:"revision,omitempty"`
	DisplayName    *string       `json:"display_name,omitempty"`
	Rules          []RoutingRule `json:"rules,omitempty"`
	ExtraRules     []RoutingRule `json:"extra_rules,omitempty"`
	HasExtraRules  bool          `json:"has_extra_rules,omitempty"`
	Delete         bool          `json:"delete,omitempty"`
	ResetPreset    bool          `json:"reset_preset,omitempty"`
	BaseTrunk      string        `json:"base_trunk,omitempty"`  // "direct" | "overseas" | "preset"
	Activation     string        `json:"activation,omitempty"`  // "follow_trunk" | "temporary" | "permanent"
	TargetMode     string        `json:"target_mode,omitempty"` // "auto" | "region" | "direct"
	Region         string        `json:"region,omitempty"`
	TTLSeconds     int64         `json:"ttl_seconds,omitempty"`
	AllowRegions   *[]string     `json:"allow_regions,omitempty"`
	ExcludeRegions *[]string     `json:"exclude_regions,omitempty"`
	Reconnect      *bool         `json:"reconnect,omitempty"`
}

func clonePolicyForCardEdit(cur PolicyDocumentV3) PolicyDocumentV3 {
	next := cur
	next.SchemaVersion = 3
	next.Egresses = make(map[string]Egress, len(cur.Egresses)+1)
	for k, v := range cur.Egresses {
		next.Egresses[k] = v
	}
	next.ServiceOverrides = make(map[string]ServiceOverride, len(cur.ServiceOverrides)+1)
	for k, v := range cur.ServiceOverrides {
		if len(v.ExtraRules) > 0 {
			v.ExtraRules = append([]RoutingRule(nil), v.ExtraRules...)
		}
		next.ServiceOverrides[k] = v
	}
	if len(cur.CustomServices) > 0 {
		next.CustomServices = make([]CustomService, len(cur.CustomServices))
		for i, cs := range cur.CustomServices {
			cs.Rules = append([]RoutingRule(nil), cs.Rules...)
			next.CustomServices[i] = cs
		}
	}
	return next
}

func isServiceOverrideZero(ov ServiceOverride) bool {
	return ov.Egress == "" && ov.Target == "" && ov.BaseTrunk == "" && !ov.Temporary && ov.ExpiresAt == nil && len(ov.ExtraRules) == 0 && len(ov.Extra) == 0
}

func egressReferencedElsewhere(p PolicyDocumentV3, egressID, ignoreSvcID string) bool {
	if egressID == "overseas" || egressID == "direct" {
		return true
	}
	for sid, ov := range p.ServiceOverrides {
		if sid != ignoreSvcID && ov.Egress == egressID {
			return true
		}
	}
	for _, r := range p.RoutingRules {
		if r.Egress == egressID {
			return true
		}
	}
	for eid, eg := range p.Egresses {
		if eid != egressID && eg.FallbackEgress != nil && *eg.FallbackEgress == egressID {
			return true
		}
	}
	return false
}

func deactivateCardEgress(next *PolicyDocumentV3, svcID string) {
	cardEgressID := CardEgressID(svcID)
	if def, isBuiltinEg := builtinDefaultEgressState[cardEgressID]; isBuiltinEg {
		if eg, exists := next.Egresses[cardEgressID]; exists {
			eg.Enabled = false
			eg.Mode = "automatic"
			eg.ManualRegion = ""
			eg.Temporary = false
			eg.ExpiresAt = nil
			if eg.DisplayName == "" {
				eg.DisplayName = def.displayName
			}
			next.Egresses[cardEgressID] = eg
		}
		return
	}
	if _, exists := next.Egresses[cardEgressID]; exists {
		if egressReferencedElsewhere(*next, cardEgressID, svcID) {
			eg := next.Egresses[cardEgressID]
			eg.Enabled = false
			eg.Mode = "automatic"
			eg.ManualRegion = ""
			eg.Temporary = false
			eg.ExpiresAt = nil
			next.Egresses[cardEgressID] = eg
		} else {
			delete(next.Egresses, cardEgressID)
		}
	}
}

func defaultAIScopeExclude(regions map[string]Region) []string {
	var excl []string
	for _, rid := range []string{"hong_kong", "macau", "russia"} {
		if _, ok := regions[rid]; ok && len(regions)-len(excl) > 1 {
			excl = append(excl, rid)
		}
	}
	return excl
}

// ApplyServiceCardMutation applies mut to service card rawID and validates the resulting policy.
func ApplyServiceCardMutation(cur PolicyDocumentV3, baseServices []Service, rawID string, mut ServiceCardMutation, nowUnix int64) (PolicyDocumentV3, string, error) {
	id := strings.TrimSpace(rawID)
	if id == "" || !customServiceIDPattern.MatchString(id) {
		return PolicyDocumentV3{}, "", fmt.Errorf("invalid_service_id: %q", rawID)
	}
	if IsGuardrailService(id) {
		return PolicyDocumentV3{}, "", fmt.Errorf("guardrail_service_locked: %q", id)
	}
	if id == "overseas" || id == "direct" || id == "disney" {
		return PolicyDocumentV3{}, "", fmt.Errorf("reserved_service_id: %q", id)
	}

	next := clonePolicyForCardEdit(cur)
	var builtinSvc *Service
	for i := range baseServices {
		if baseServices[i].ID == id {
			builtinSvc = &baseServices[i]
			break
		}
	}
	customIdx := -1
	for i := range next.CustomServices {
		if next.CustomServices[i].ID == id {
			customIdx = i
			break
		}
	}

	if mut.Delete {
		if builtinSvc != nil {
			return PolicyDocumentV3{}, "", fmt.Errorf("cannot_delete_builtin_service: %q", id)
		}
		if customIdx < 0 {
			return PolicyDocumentV3{}, "", fmt.Errorf("unknown_service_card: %q", id)
		}
		next.CustomServices = append(next.CustomServices[:customIdx], next.CustomServices[customIdx+1:]...)
		delete(next.ServiceOverrides, id)
		deactivateCardEgress(&next, id)
		if len(next.ServiceProbes) > 0 {
			filtered := make([]ServiceProbe, 0, len(next.ServiceProbes))
			for _, sp := range next.ServiceProbes {
				if sp.Service != id {
					filtered = append(filtered, sp)
				}
			}
			next.ServiceProbes = filtered
		}
		if err := next.ValidateWithServices(baseServices); err != nil {
			return PolicyDocumentV3{}, "", err
		}
		return next, "", nil
	}

	if mut.ResetPreset && builtinSvc != nil {
		delete(next.ServiceOverrides, id)
		cardEgID := CardEgressID(id)
		if def, ok := builtinDefaultEgressState[cardEgID]; ok {
			eg := next.Egresses[cardEgID]
			eg.DisplayName = def.displayName
			if eg.DisplayOrder == 0 {
				eg.DisplayOrder = def.displayOrder
			}
			eg.Enabled = def.enabled
			eg.Mode = "automatic"
			eg.ManualRegion = ""
			eg.Temporary = false
			eg.ExpiresAt = nil
			if _, hasOv := next.Egresses["overseas"]; hasOv && next.Egresses["overseas"].Enabled {
				ov := "overseas"
				eg.FallbackEgress = &ov
			} else {
				eg.FallbackEgress = nil
			}
			if def.aiScope {
				excl := defaultAIScopeExclude(next.Regions)
				if len(excl) > 0 {
					eg.Scope = &Scope{Regions: &ScopeFilter{Exclude: excl}}
				} else {
					eg.Scope = &Scope{}
				}
			} else {
				eg.Scope = &Scope{}
			}
			next.Egresses[cardEgID] = eg
		} else {
			deactivateCardEgress(&next, id)
		}
		if err := next.ValidateWithServices(baseServices); err != nil {
			return PolicyDocumentV3{}, "", err
		}
		targetEg := ""
		if eg, ok := next.Egresses[cardEgID]; ok && eg.Enabled {
			targetEg = cardEgID
		}
		return next, targetEg, nil
	}

	// Create or update CustomService if not a built-in service.
	var targetSvc Service
	if builtinSvc != nil {
		targetSvc = *builtinSvc
		if mut.HasExtraRules || mut.ExtraRules != nil {
			ov := next.ServiceOverrides[id]
			cleaned := make([]RoutingRule, 0, len(mut.ExtraRules))
			for _, r := range mut.ExtraRules {
				if norm, err := normalizeCardRule(r); err == nil {
					cleaned = append(cleaned, norm)
				} else {
					return PolicyDocumentV3{}, "", err
				}
			}
			ov.ExtraRules = cleaned
			if isServiceOverrideZero(ov) {
				delete(next.ServiceOverrides, id)
			} else {
				next.ServiceOverrides[id] = ov
			}
		}
	} else {
		var cs CustomService
		if customIdx >= 0 {
			cs = next.CustomServices[customIdx]
		} else {
			cs = CustomService{
				ID:          id,
				DisplayName: id,
				BaseTrunk:   "overseas",
			}
		}
		if mut.DisplayName != nil && strings.TrimSpace(*mut.DisplayName) != "" {
			cs.DisplayName = strings.TrimSpace(*mut.DisplayName)
		}
		if mut.BaseTrunk == "direct" || mut.BaseTrunk == "overseas" {
			cs.BaseTrunk = mut.BaseTrunk
		}
		if mut.Rules != nil || customIdx < 0 {
			cleaned := make([]RoutingRule, 0, len(mut.Rules))
			for _, r := range mut.Rules {
				norm, err := normalizeCardRule(r)
				if err != nil {
					return PolicyDocumentV3{}, "", err
				}
				cleaned = append(cleaned, norm)
			}
			if len(cleaned) == 0 {
				return PolicyDocumentV3{}, "", fmt.Errorf("custom_service_rules_required")
			}
			cs.Rules = cleaned
		}
		if customIdx >= 0 {
			next.CustomServices[customIdx] = cs
		} else {
			next.CustomServices = append(next.CustomServices, cs)
			customIdx = len(next.CustomServices) - 1
		}
		targetSvc = Service{
			ID:            cs.ID,
			DisplayName:   cs.DisplayName,
			BusinessGroup: cs.BaseTrunk,
			DefaultEgress: cs.BaseTrunk,
		}
	}

	// Update BaseTrunk on built-in service if specified.
	if builtinSvc != nil && mut.BaseTrunk != "" {
		ov := next.ServiceOverrides[id]
		switch mut.BaseTrunk {
		case "preset":
			ov.BaseTrunk = ""
		case "direct", "overseas":
			if mut.BaseTrunk == PresetBaseTrunk(*builtinSvc) && builtinSvc.DefaultEgress == mut.BaseTrunk {
				ov.BaseTrunk = ""
			} else {
				ov.BaseTrunk = mut.BaseTrunk
			}
		default:
			return PolicyDocumentV3{}, "", fmt.Errorf("invalid_base_trunk: %q", mut.BaseTrunk)
		}
		if isServiceOverrideZero(ov) {
			delete(next.ServiceOverrides, id)
		} else {
			next.ServiceOverrides[id] = ov
		}
	}

	effTrunk := EffectiveBaseTrunk(next, targetSvc)
	cardEgressID := CardEgressID(id)
	syncEgressFallback := func(eg *Egress) {
		if effTrunk == "overseas" {
			if ovEg, ok := next.Egresses["overseas"]; ok && ovEg.Enabled {
				ov := "overseas"
				eg.FallbackEgress = &ov
				return
			}
		}
		eg.FallbackEgress = nil
	}

	// Keep existing active card egress fallback aligned if only BaseTrunk / Scope changed.
	if existingEg, hasEg := next.Egresses[cardEgressID]; hasEg && mut.Activation == "" {
		syncEgressFallback(&existingEg)
		if mut.AllowRegions != nil || mut.ExcludeRegions != nil {
			applyScopeEdit(&existingEg, mut.AllowRegions, mut.ExcludeRegions)
		}
		next.Egresses[cardEgressID] = existingEg
	}

	selectedTargetEgress := ""
	switch mut.Activation {
	case "":
		if eg, ok := next.Egresses[cardEgressID]; ok && eg.Enabled {
			selectedTargetEgress = cardEgressID
		}
	case "follow_trunk":
		ov := next.ServiceOverrides[id]
		ov.Target = ""
		ov.Egress = ""
		ov.Temporary = false
		ov.ExpiresAt = nil
		// Ensure services like apple-intelligence (DefaultEgress="openai") explicitly follow their trunk when deactivated.
		if builtinSvc != nil && builtinSvc.DefaultEgress != effTrunk {
			ov.BaseTrunk = effTrunk
		}
		if isServiceOverrideZero(ov) {
			delete(next.ServiceOverrides, id)
		} else {
			next.ServiceOverrides[id] = ov
		}
		deactivateCardEgress(&next, id)

	case "temporary":
		ttl := mut.TTLSeconds
		if ttl <= 0 {
			ttl = DefaultTemporaryTTLSeconds
		}
		if ttl > 7*86400 {
			ttl = 7 * 86400
		}
		exp := nowUnix + ttl
		ov := next.ServiceOverrides[id]
		ov.Temporary = true
		ov.ExpiresAt = &exp

		tmode := mut.TargetMode
		if tmode == "" {
			if mut.Region != "" {
				tmode = "region"
			} else {
				tmode = "auto"
			}
		}
		switch tmode {
		case "direct":
			ov.Target = "direct"
			ov.Egress = ""
			next.ServiceOverrides[id] = ov
			deactivateCardEgress(&next, id)
		case "auto", "automatic", "region":
			eg := ensureCardEgress(&next, cardEgressID, targetSvc.DisplayName, mut.DisplayName)
			eg.Enabled = true
			eg.Temporary = true
			eg.ExpiresAt = &exp
			syncEgressFallback(&eg)
			if mut.AllowRegions != nil || mut.ExcludeRegions != nil {
				applyScopeEdit(&eg, mut.AllowRegions, mut.ExcludeRegions)
			}
			if tmode == "region" || mut.Region != "" {
				reg := strings.TrimSpace(mut.Region)
				if reg == "" {
					return PolicyDocumentV3{}, "", fmt.Errorf("region_required")
				}
				if _, ok := next.Regions[reg]; !ok {
					return PolicyDocumentV3{}, "", fmt.Errorf("unknown_region: %q", reg)
				}
				ensureRegionPermittedInScope(&eg, reg)
				eg.Mode = "manual"
				eg.ManualRegion = reg
			} else {
				eg.Mode = "automatic"
				eg.ManualRegion = ""
			}
			next.Egresses[cardEgressID] = eg
			ov.Target = ""
			ov.Egress = cardEgressID
			next.ServiceOverrides[id] = ov
			selectedTargetEgress = cardEgressID
		default:
			return PolicyDocumentV3{}, "", fmt.Errorf("invalid_target_mode: %q", tmode)
		}

	case "permanent":
		tmode := mut.TargetMode
		if tmode == "" {
			if mut.Region != "" {
				tmode = "region"
			} else {
				tmode = "auto"
			}
		}
		if tmode == "direct" {
			// Permanent direct is cleanly represented as base_trunk="direct" + follow_trunk.
			if builtinSvc != nil {
				ov := next.ServiceOverrides[id]
				ov.BaseTrunk = "direct"
				ov.Target = ""
				ov.Egress = ""
				ov.Temporary = false
				ov.ExpiresAt = nil
				if builtinSvc.DefaultEgress == "direct" {
					ov.BaseTrunk = ""
				}
				if isServiceOverrideZero(ov) {
					delete(next.ServiceOverrides, id)
				} else {
					next.ServiceOverrides[id] = ov
				}
			} else if customIdx >= 0 {
				next.CustomServices[customIdx].BaseTrunk = "direct"
				delete(next.ServiceOverrides, id)
			}
			deactivateCardEgress(&next, id)
			break
		}
		if tmode != "auto" && tmode != "automatic" && tmode != "region" {
			return PolicyDocumentV3{}, "", fmt.Errorf("invalid_target_mode: %q", tmode)
		}
		eg := ensureCardEgress(&next, cardEgressID, targetSvc.DisplayName, mut.DisplayName)
		eg.Enabled = true
		eg.Temporary = false
		eg.ExpiresAt = nil
		syncEgressFallback(&eg)
		if mut.AllowRegions != nil || mut.ExcludeRegions != nil {
			applyScopeEdit(&eg, mut.AllowRegions, mut.ExcludeRegions)
		}
		if tmode == "region" || mut.Region != "" {
			reg := strings.TrimSpace(mut.Region)
			if reg == "" {
				return PolicyDocumentV3{}, "", fmt.Errorf("region_required")
			}
			if _, ok := next.Regions[reg]; !ok {
				return PolicyDocumentV3{}, "", fmt.Errorf("unknown_region: %q", reg)
			}
			if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(reg, true) {
				return PolicyDocumentV3{}, "", fmt.Errorf("region not permitted by egress scope")
			}
			eg.Mode = "manual"
			eg.ManualRegion = reg
		} else {
			eg.Mode = "automatic"
			eg.ManualRegion = ""
		}
		next.Egresses[cardEgressID] = eg
		ov := next.ServiceOverrides[id]
		ov.Target = ""
		ov.Egress = ""
		if cardEgressID != targetSvc.DefaultEgress {
			ov.Egress = cardEgressID
		}
		ov.Temporary = false
		ov.ExpiresAt = nil
		if isServiceOverrideZero(ov) {
			delete(next.ServiceOverrides, id)
		} else {
			next.ServiceOverrides[id] = ov
		}
		selectedTargetEgress = cardEgressID

	default:
		return PolicyDocumentV3{}, "", fmt.Errorf("invalid_activation: %q", mut.Activation)
	}

	if err := next.ValidateWithServices(baseServices); err != nil {
		return PolicyDocumentV3{}, "", err
	}
	return next, selectedTargetEgress, nil
}

// ExpireTemporaryOverrides reverts any temporary Service Card overrides whose TTL has elapsed as of nowUnix.
func ExpireTemporaryOverrides(cur PolicyDocumentV3, baseServices []Service, nowUnix int64) (PolicyDocumentV3, []string, bool) {
	var expiredIDs []string
	seen := map[string]bool{}
	for sid, ov := range cur.ServiceOverrides {
		if ov.Temporary && ov.ExpiresAt != nil && *ov.ExpiresAt <= nowUnix {
			expiredIDs = append(expiredIDs, sid)
			seen[sid] = true
		}
	}
	for eid, eg := range cur.Egresses {
		if eg.Temporary && eg.ExpiresAt != nil && *eg.ExpiresAt <= nowUnix {
			sid := eid
			if eid == "disney" {
				sid = "disney-plus"
			}
			if !seen[sid] {
				expiredIDs = append(expiredIDs, sid)
				seen[sid] = true
			}
		}
	}
	if len(expiredIDs) == 0 {
		return cur, nil, false
	}
	slices.Sort(expiredIDs)
	next := cur
	applied := make([]string, 0, len(expiredIDs))
	for _, sid := range expiredIDs {
		updated, _, err := ApplyServiceCardMutation(next, baseServices, sid, ServiceCardMutation{
			Activation: "follow_trunk",
		}, nowUnix)
		if err == nil {
			next = updated
			applied = append(applied, sid)
		}
	}
	return next, applied, len(applied) > 0
}

func normalizeCardRule(r RoutingRule) (RoutingRule, error) {
	switch r.Kind {
	case "domain_suffix":
		dom := NormalizeDomainSuffix(r.Value)
		if dom == "" || strings.ContainsAny(dom, " \t\r\n,") {
			return RoutingRule{}, fmt.Errorf("invalid_domain_suffix: %q", r.Value)
		}
		return RoutingRule{Kind: "domain_suffix", Value: dom}, nil
	case "ip_cidr":
		ip, n, err := net.ParseCIDR(strings.TrimSpace(r.Value))
		if err != nil || !ip.Equal(n.IP) {
			return RoutingRule{}, fmt.Errorf("invalid_ip_cidr: %q", r.Value)
		}
		return RoutingRule{Kind: "ip_cidr", Value: n.String()}, nil
	default:
		return RoutingRule{}, fmt.Errorf("invalid_rule_kind: %q", r.Kind)
	}
}

func ensureCardEgress(next *PolicyDocumentV3, cardEgressID, defaultDisplay string, customDisplay *string) Egress {
	eg, exists := next.Egresses[cardEgressID]
	if !exists {
		order := 70
		if def, ok := builtinDefaultEgressState[cardEgressID]; ok {
			order = def.displayOrder
			if defaultDisplay == "" {
				defaultDisplay = def.displayName
			}
		} else {
			maxOrder := 60
			for _, existing := range next.Egresses {
				if existing.DisplayOrder > maxOrder {
					maxOrder = existing.DisplayOrder
				}
			}
			order = maxOrder + 5
		}
		eg = Egress{
			DisplayName:  defaultDisplay,
			DisplayOrder: order,
			Enabled:      true,
			Mode:         "automatic",
			Scope:        &Scope{},
		}
		if def, ok := builtinDefaultEgressState[cardEgressID]; ok && def.aiScope {
			if excl := defaultAIScopeExclude(next.Regions); len(excl) > 0 {
				eg.Scope = &Scope{Regions: &ScopeFilter{Exclude: excl}}
			}
		}
	}
	if customDisplay != nil && strings.TrimSpace(*customDisplay) != "" {
		eg.DisplayName = strings.TrimSpace(*customDisplay)
	} else if eg.DisplayName == "" {
		eg.DisplayName = nonEmptyCardStr(defaultDisplay, cardEgressID)
	}
	if eg.Mode == "" {
		eg.Mode = "automatic"
	}
	if eg.Scope == nil {
		eg.Scope = &Scope{}
	}
	return eg
}

func applyScopeEdit(eg *Egress, allowPtr, excludePtr *[]string) {
	if eg.Scope == nil {
		eg.Scope = &Scope{}
	}
	if eg.Scope.Regions == nil {
		eg.Scope.Regions = &ScopeFilter{}
	}
	if allowPtr != nil {
		eg.Scope.Regions.Allow = dedupeCardStrings(*allowPtr)
	}
	if excludePtr != nil {
		eg.Scope.Regions.Exclude = dedupeCardStrings(*excludePtr)
	}
}

func ensureRegionPermittedInScope(eg *Egress, region string) {
	if eg.Scope == nil || eg.Scope.Regions == nil {
		return
	}
	if len(eg.Scope.Regions.Exclude) > 0 {
		filtered := make([]string, 0, len(eg.Scope.Regions.Exclude))
		for _, r := range eg.Scope.Regions.Exclude {
			if r != region {
				filtered = append(filtered, r)
			}
		}
		eg.Scope.Regions.Exclude = filtered
	}
	if len(eg.Scope.Regions.Allow) > 0 && !slices.Contains(eg.Scope.Regions.Allow, region) {
		eg.Scope.Regions.Allow = append(eg.Scope.Regions.Allow, region)
	}
}

func dedupeCardStrings(xs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range xs {
		s := strings.TrimSpace(raw)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func nonEmptyCardStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
