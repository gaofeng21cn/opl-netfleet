package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

// ProjectionOptions customizes platform metadata injected into v3 UI/Cloud projections.
type ProjectionOptions struct {
	BackendID       string
	BackendName     string
	OperatingMode   string
	Active          *bool
	PendingApply    bool
	RuleRefresh     bool
	RecoveryDisplay string
	RuntimeExtras   map[string]any
	BuildMeta       map[string]any
	PolicySources   []map[string]any
	RecoveryOptions []map[string]any
}

// ConfigMutationRequest captures the editor request submitted by React Desktop or LuCI UI.
type ConfigMutationRequest struct {
	Revision         string                             `json:"revision,omitempty"`
	PolicySource     *policy.PolicySource               `json:"policy_source,omitempty"`
	RecoveryProfile  string                             `json:"recovery_profile_ref,omitempty"`
	Providers        map[string]ConfigProviderEdit      `json:"providers,omitempty"`
	Regions          map[string]ConfigRegionEdit        `json:"regions,omitempty"`
	ProviderRegions  map[string][]policy.ProviderRegion `json:"provider_regions,omitempty"`
	Egresses         map[string]ConfigEgressEdit        `json:"egresses,omitempty"`
	ServiceOverrides map[string]policy.ServiceOverride  `json:"service_overrides,omitempty"`
	CustomServices   []policy.CustomService             `json:"custom_services,omitempty"`
	RoutingRules     []policy.RoutingRule               `json:"routing_rules,omitempty"`
	ServiceProbes    []policy.ServiceProbe              `json:"service_probes,omitempty"`
	Automation       *policy.Automation                 `json:"automation,omitempty"`
	Safety           *ConfigSafetyEdit                  `json:"safety,omitempty"`
}

type ConfigProviderEdit struct {
	Section   string   `json:"section"`
	Enabled   bool     `json:"enabled"`
	Role      string   `json:"role"`
	Billing   string   `json:"billing"`
	RegionIDs []string `json:"region_ids,omitempty"`
}

type ConfigRegionEdit struct {
	DisplayName string  `json:"display_name"`
	Mode        string  `json:"mode"`
	Flag        *string `json:"flag,omitempty"`
}

type ConfigEgressEdit struct {
	DisplayName          string        `json:"display_name"`
	DisplayOrder         *int          `json:"display_order,omitempty"`
	Enabled              bool          `json:"enabled"`
	Mode                 string        `json:"mode"`
	ManualRegion         *string       `json:"manual_region,omitempty"`
	Temporary            *bool         `json:"temporary,omitempty"`
	ExpiresAt            *int64        `json:"expires_at,omitempty"`
	Scope                *policy.Scope `json:"scope,omitempty"`
	FallbackEgress       *string       `json:"fallback_egress,omitempty"`
	RegionSwitchMarginMS *int          `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS   *int          `json:"leaf_switch_margin_ms,omitempty"`
}

type ConfigSafetyEdit struct {
	RegionSwitchMarginMS       *int      `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS         *int      `json:"leaf_switch_margin_ms,omitempty"`
	RuntimeGraceSeconds        *int      `json:"runtime_grace_seconds,omitempty"`
	HealthcheckIntervalSeconds *int      `json:"healthcheck_interval_seconds,omitempty"`
	LatencyURL                 *string   `json:"latency_url,omitempty"`
	PathProbeURL               *string   `json:"path_probe_url,omitempty"`
	GuardProbeURL              *string   `json:"guard_probe_url,omitempty"`
	BlockProxyQUIC             *bool     `json:"block_proxy_quic,omitempty"`
	TailscaleBypass            *bool     `json:"tailscale_bypass,omitempty"`
	DirectCDNOpt               *bool     `json:"direct_cdn_opt,omitempty"`
	RuleBundlePin              *string   `json:"rule_bundle_pin,omitempty"`
	ExcludeProtocols           *[]string `json:"exclude_protocols,omitempty"`
}

func (s *Server) SetBaseBundle(b *policy.BaseBundle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base = b
}

func (s *Server) SetProbes(pkg *prober.ProbePackage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probes = pkg
}

func (s *Server) SetRuleBundle(rb *rulebundle.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ruleBundle = rb
}

func (s *Server) SetDirectCDN(dc *directcdn.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.directCDN = dc
}

func (s *Server) SetPolicyState(p policy.PolicyDocumentV3, rev string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = p
	s.revision = rev
}

func (s *Server) SetMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode != "" {
		s.mode = mode
	}
}

func (s *Server) SetReconciler(r *reconciler.Reconciler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec = r
}

func (s *Server) SetMihomoClient(m *reconciler.MihomoClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mihomo = m
}

func (s *Server) EmitEvent(kind, msg string, detail any) {
	s.emit(kind, msg, detail)
}

func (s *Server) EventsSnapshotData() EventsSnapshot {
	return s.EventsPayload(nil)
}

func (s *Server) EventsPayload(coreLines []string) EventsSnapshot {
	s.mu.RLock()
	events := append([]Event(nil), s.events...)
	nextID := s.nextEvent
	cur := s.current
	subMgr := s.subs
	base := s.base
	s.mu.RUnlock()

	if events == nil {
		events = []Event{}
	} else {
		for i := range events {
			events[i] = normalizeDecisionEvent(events[i])
		}
	}
	if coreLines == nil {
		coreLines = []string{}
	}
	egressNames := map[string]string{}
	for eid, eg := range cur.Egresses {
		egressNames[eid] = nonEmptyString(eg.DisplayName, eid)
	}
	regionNames := map[string]string{}
	for rid, reg := range cur.Regions {
		regionNames[rid] = nonEmptyString(reg.DisplayName, rid)
	}
	serviceNames := map[string]string{}
	if base != nil {
		for _, svc := range base.Services {
			serviceNames[svc.ID] = nonEmptyString(svc.DisplayName, svc.ID)
		}
	}
	for _, cs := range cur.CustomServices {
		serviceNames[cs.ID] = nonEmptyString(cs.DisplayName, cs.ID)
	}
	subByID := map[string]subscriptions.Source{}
	if subMgr != nil {
		for _, src := range subMgr.List() {
			subByID[src.ID] = src
		}
	}
	providerNames := map[string]string{}
	for pid := range cur.Providers {
		src := subByID[pid]
		providerNames[pid] = FormatSubscriptionDisplayName(src.Name, src.Alias, pid)
	}
	for pid, src := range subByID {
		if _, ok := providerNames[pid]; !ok {
			providerNames[pid] = FormatSubscriptionDisplayName(src.Name, src.Alias, nonEmptyString(src.Section, pid))
		}
	}

	return EventsSnapshot{
		Events:     events,
		NextID:     nextID,
		StoreValid: true,
		DisplayNames: map[string]map[string]string{
			"egresses":  egressNames,
			"providers": providerNames,
			"regions":   regionNames,
			"services":  serviceNames,
		},
		CoreLines:           coreLines,
		CoreLinesPersistent: false,
	}
}

func FormatSubscriptionDisplayName(name, alias, fallback string) string {
	n := strings.TrimSpace(name)
	a := strings.TrimSpace(alias)
	if n != "" && a != "" && n != a {
		return n + " · " + a
	}
	return nonEmptyString(n, nonEmptyString(a, fallback))
}

// BuildStatusSnapshot builds a schema-v3 StatusSnapshot matching ui/src/types.ts and Cloud contracts.
func selectDefaultRouteUnitID(eid string, unitIDs []string, unitByID map[string]compiler.RouteUnit, routeByID map[string]reconciler.RouteState) string {
	if len(unitIDs) == 0 {
		return ""
	}
	for _, id := range unitIDs {
		if id == eid {
			return id
		}
	}
	baselineUID := ""
	for _, id := range unitIDs {
		ru := unitByID[id]
		if ru.Kind == "fallback" || (len(ru.RequiredProbeIDs) == 0 && ru.FallbackRouteUnitID == "") {
			baselineUID = id
			break
		}
	}
	if baselineUID == "" {
		for _, id := range unitIDs {
			if len(unitByID[id].RequiredProbeIDs) == 0 {
				baselineUID = id
				break
			}
		}
	}
	hasServiceBearingProbed := false
	for _, id := range unitIDs {
		ru := unitByID[id]
		if len(ru.RequiredProbeIDs) > 0 && len(ru.ServiceIDs) > 0 {
			hasServiceBearingProbed = true
			break
		}
	}
	if baselineUID != "" && (len(unitByID[baselineUID].ServiceIDs) > 0 || len(unitIDs) == 1 || !hasServiceBearingProbed) {
		return baselineUID
	}
	for _, id := range unitIDs {
		if len(unitByID[id].RequiredProbeIDs) > 0 && routeByID[id].State == "normal" {
			return id
		}
	}
	for _, id := range unitIDs {
		if len(unitByID[id].RequiredProbeIDs) > 0 {
			return id
		}
	}
	return unitIDs[0]
}

func (s *Server) BuildStatusSnapshot(opts ProjectionOptions) map[string]any {
	s.mu.RLock()
	p, rev, mode, manifest, base, health, ledger, subMgr, rec, mihomo, probePkg, rbMgr, dcMgr := s.current, s.revision, s.mode, s.manifest, s.base, s.health, s.ledger, s.subs, s.rec, s.mihomo, s.probes, s.ruleBundle, s.directCDN
	s.mu.RUnlock()

	if opts.OperatingMode != "" {
		mode = opts.OperatingMode
	}
	backendID := nonEmptyString(opts.BackendID, "native-mihomo")
	backendName := nonEmptyString(opts.BackendName, "Mihomo 核心")

	runtime := map[string]any{
		"backend": map[string]any{
			"id":           backendID,
			"display_name": backendName,
			"features": map[string]any{
				"config_apply": true,
				"rule_refresh": opts.RuleRefresh,
			},
		},
		"runtime_ok":           false,
		"mihomo_running":       false,
		"controller_available": mihomo != nil,
		"started_at":           s.started.Unix(),
	}
	for k, v := range opts.RuntimeExtras {
		runtime[k] = v
	}

	active := p.Main.Enabled
	var recovery any
	routeByID := map[string]reconciler.RouteState{}
	if rec != nil {
		snap := rec.Snapshot()
		runtime["runtime_ok"] = snap.RuntimeOK
		if _, ok := runtime["mihomo_running"]; !ok || !snap.RuntimeOK {
			// Keep platform-supplied running flag when already true, else mirror reconciler state.
			if snap.RuntimeOK {
				runtime["mihomo_running"] = true
			}
		} else if snap.RuntimeOK {
			runtime["mihomo_running"] = true
		}
		runtime["recovery"] = snap.Recovery
		if snap.Active {
			active = true
		}
		if recInfo := rec.RecoveryInfo(); recInfo != nil {
			recovery = recInfo
		}
		for _, rs := range snap.Routes {
			routeByID[rs.ID] = rs
		}
	}
	if opts.Active != nil {
		active = *opts.Active
	}
	if _, hasSup := runtime["supervisor"]; !hasSup {
		supInterval := p.Automation.SelectionIntervalSeconds
		if supInterval <= 0 {
			supInterval = 1800
		}
		runtime["supervisor"] = map[string]any{
			"installed":        true,
			"enabled":          p.Automation.Enabled,
			"running":          active && p.Automation.Enabled,
			"interval_seconds": supInterval,
		}
	}

	egressUnits := map[string][]string{}
	routeUnitsOut := make([]map[string]any, 0)
	unitByID := map[string]compiler.RouteUnit{}
	unitQualMap := map[string]map[string]any{}
	serviceToUnit := map[string]reconciler.RouteState{}
	selectedNodes := map[string]bool{}
	selectedProviders := map[string]bool{}
	selectedRegions := map[string]bool{}
	nodeUIDByFull := map[string]string{}
	if manifest != nil {
		for _, n := range manifest.Nodes {
			nodeUIDByFull[compiler.NodeName(n.ProviderID, n.Name)] = n.UID
		}
	}
	var mergedProbes prober.ProbePackage
	probesByService := map[string][]prober.ProbeSpec{}
	if probePkg != nil {
		mergedProbes = prober.MergePackage(*probePkg, p.ServiceProbes)
		for _, sp := range mergedProbes.Probes {
			if sp.Enabled != nil && !*sp.Enabled {
				continue
			}
			probesByService[sp.Service] = append(probesByService[sp.Service], sp)
		}
	}
	buildQualResults := func(nodeUID string, specs []prober.ProbeSpec) ([]map[string]any, any) {
		out := []map[string]any{}
		if health == nil || nodeUID == "" || len(specs) == 0 {
			return out, nil
		}
		var latestAt int64
		for _, sp := range specs {
			res, ok := health.GetProbeResult(nodeUID, sp.ID)
			if !ok {
				continue
			}
			if ts := res.At.Unix(); ts > latestAt {
				latestAt = ts
			}
			var delayVal any
			if res.DelayMS > 0 {
				delayVal = res.DelayMS
			}
			out = append(out, map[string]any{
				"id":          sp.ID,
				"label":       nonEmptyString(sp.Label, sp.ID),
				"service":     sp.Service,
				"mode":        sp.Mode,
				"kind":        sp.Kind,
				"ok":          res.State == prober.Passed,
				"delay_ms":    delayVal,
				"status_code": res.StatusCode,
				"eligibility": res.Eligibility,
				"country":     res.Country,
				"reason":      res.Reason,
			})
		}
		var sampledAt any
		if latestAt > 0 {
			sampledAt = latestAt
		}
		return out, sampledAt
	}

	effectiveRouteView := func(rs reconciler.RouteState, ru compiler.RouteUnit) (selectedEgressID, selectedLeaf, providerID, regionID, role string, delayMS int) {
		selectedEgressID = nonEmptyString(rs.EgressID, ru.EgressID)
		selectedLeaf = rs.SelectedLeaf
		providerID = rs.ProviderID
		regionID = rs.RegionID
		role = rs.Role
		delayMS = rs.DelayMS
		if rs.DataPath == "fallback" {
			fbID := nonEmptyString(rs.FallbackRouteUnitID, ru.FallbackRouteUnitID)
			if fbUnit, ok := unitByID[fbID]; ok {
				selectedEgressID = fbUnit.EgressID
				if fbState, hasFB := routeByID[fbUnit.ID]; hasFB && selectedLeaf == "" {
					selectedLeaf = fbState.SelectedLeaf
					providerID = fbState.ProviderID
					regionID = fbState.RegionID
					role = fbState.Role
					delayMS = fbState.DelayMS
				}
			}
		}
		return selectedEgressID, selectedLeaf, providerID, regionID, role, delayMS
	}

	if manifest != nil {
		for _, ru := range manifest.RouteUnits {
			unitByID[ru.ID] = ru
			egressUnits[ru.EgressID] = append(egressUnits[ru.EgressID], ru.ID)
		}
		for _, ru := range manifest.RouteUnits {
			rs := routeByID[ru.ID]
			if rs.ID == "" {
				rs = reconciler.RouteState{ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name, DataPath: "unknown", State: "pending"}
			}
			_, fullLeaf, provID, regID, role, effDelay := effectiveRouteView(rs, ru)
			displayLeaf := fullLeaf
			if provID != "" {
				displayLeaf = compiler.StripNodePrefix(provID, displayLeaf)
			}
			if fullLeaf != "" {
				selectedNodes[fullLeaf] = true
			}
			if provID != "" {
				selectedProviders[provID] = true
			}
			if regID != "" {
				selectedRegions[regID] = true
			}
			var delayPtr any
			if effDelay > 0 {
				delayPtr = effDelay
			}
			var ruQualResults []map[string]any
			var ruQualSampledAt any
			if nodeUID := nodeUIDByFull[fullLeaf]; nodeUID != "" {
				seenSpecs := map[string]bool{}
				ruSpecs := []prober.ProbeSpec{}
				for _, sid := range ru.ServiceIDs {
					for _, sp := range probesByService[sid] {
						if !seenSpecs[sp.ID] {
							seenSpecs[sp.ID] = true
							ruSpecs = append(ruSpecs, sp)
						}
					}
				}
				ruQualResults, ruQualSampledAt = buildQualResults(nodeUID, ruSpecs)
			}
			if ruQualResults == nil {
				ruQualResults = []map[string]any{}
			}
			qualObj := map[string]any{
				"state":      qualState(ru.RequiredProbeIDs, rs.Qualification),
				"probe_ids":  nonNilStringsCopy(ru.RequiredProbeIDs),
				"results":    ruQualResults,
				"sampled_at": ruQualSampledAt,
			}
			unitQualMap[ru.ID] = qualObj
			routeUnitsOut = append(routeUnitsOut, map[string]any{
				"id":                     ru.ID,
				"egress_id":              ru.EgressID,
				"name":                   ru.Group,
				"required_probe_ids":     nonNilStringsCopy(ru.RequiredProbeIDs),
				"service_ids":            nonNilStringsCopy(ru.ServiceIDs),
				"state":                  nonEmptyString(rs.State, "pending"),
				"data_path":              nonEmptyString(rs.DataPath, "unknown"),
				"selected_group":         nullableString(rs.SelectedGroup),
				"selected_leaf":          nullableString(displayLeaf),
				"provider_id":            nullableString(provID),
				"region_id":              nullableString(regID),
				"role":                   nullableString(role),
				"fallback_route_unit_id": nullableString(ru.FallbackRouteUnitID),
				"delay_ms":               delayPtr,
				"qualification":          qualObj,
			})
			for _, sid := range ru.ServiceIDs {
				serviceToUnit[sid] = rs
			}
		}
	}

	subByID := map[string]subscriptions.Source{}
	subBySection := map[string]subscriptions.Source{}
	subsOut := []map[string]any{}
	if subMgr != nil {
		for _, src := range subMgr.List() {
			subByID[src.ID] = src
			if src.Section != "" {
				subBySection[src.Section] = src
			}
			display := FormatSubscriptionDisplayName(src.Name, src.Alias, nonEmptyString(src.Section, src.ID))
			cachePresent := src.CachePath != "" || src.Digest != ""
			normResult := subscriptions.NormalizeLastResult(src.LastResult, src.HasCache() || cachePresent)
			subsOut = append(subsOut, map[string]any{
				"id":            src.ID,
				"section":       nonEmptyString(src.Section, src.ID),
				"ref":           "subscription:" + nonEmptyString(src.Section, src.ID),
				"name":          nonEmptyString(src.Name, src.ID),
				"alias":         nullableString(src.Alias),
				"display_name":  display,
				"cache_present": cachePresent,
				"cache_current": src.Digest != "",
				"cache_sha256":  nullableString(src.Digest),
				"node_count":    src.NodeCount,
				"quota":         src.Quota,
				"last_attempt":  src.LastAttempt,
				"last_success":  src.LastSuccess,
				"last_result":   nullableString(normResult),
			})
		}
	}
	quotaByProv := map[string]string{}
	for pid, pr := range p.Providers {
		src, ok := subByID[pid]
		if !ok && pr.Section != "" {
			src = subBySection[pr.Section]
		}
		if src.Quota.State != "" {
			quotaByProv[pid] = src.Quota.State
		} else if pr.Quota != nil && pr.Quota.State != "" {
			quotaByProv[pid] = pr.Quota.State
		}
	}

	selCfg := p.EffectiveSelection()
	egressDisplayNames := map[string]string{}
	for eid, eg := range p.Egresses {
		egressDisplayNames[eid] = nonEmptyString(eg.DisplayName, eid)
	}
	stabCtx := newStabilityContext(active, manifest, health, ledger, routeByID, egressDisplayNames, quotaByProv, time.Now())

	egressOrder := sortedEgressIDs(p)
	egressesOut := make([]map[string]any, 0, len(egressOrder))
	enabledEgCount := 0
	automaticEgressIDs := []string{}
	pausedEgressIDs := []string{}
	for _, eid := range egressOrder {
		eg := p.Egresses[eid]
		userMode := "automatic"
		if eg.ManualRegion != "" || eg.Mode == "manual" {
			userMode = "manual_region"
		}
		if eg.Enabled {
			enabledEgCount++
			if userMode == "manual_region" {
				pausedEgressIDs = append(pausedEgressIDs, eid)
			} else {
				automaticEgressIDs = append(automaticEgressIDs, eid)
			}
		}
		selectable := []string{}
		for _, rid := range sortedRegionIDs(p) {
			if eg.Scope == nil || eg.Scope.Regions == nil || eg.Scope.Regions.Allows(rid, true) {
				selectable = append(selectable, rid)
			}
		}
		unitIDs := append([]string(nil), egressUnits[eid]...)
		sort.SliceStable(unitIDs, func(i, j int) bool {
			ui, uj := unitByID[unitIDs[i]], unitByID[unitIDs[j]]
			baseI, baseJ := len(ui.RequiredProbeIDs) == 0, len(uj.RequiredProbeIDs) == 0
			if baseI != baseJ {
				return baseI
			}
			if ui.Name != uj.Name {
				return ui.Name < uj.Name
			}
			return ui.ID < uj.ID
		})
		if unitIDs == nil {
			unitIDs = []string{}
		}
		defaultUID := selectDefaultRouteUnitID(eid, unitIDs, unitByID, routeByID)
		rep := routeByID[defaultUID]
		repUnit := unitByID[defaultUID]
		repSelectedEgress, repFullLeaf, repProvID, repRegID, repRole, repDelayMS := effectiveRouteView(rep, repUnit)
		if repSelectedEgress == "" {
			repSelectedEgress = eid
		}
		repLeaf := repFullLeaf
		if repProvID != "" {
			repLeaf = compiler.StripNodePrefix(repProvID, repLeaf)
		}
		var repDelay any
		if repDelayMS > 0 {
			repDelay = repDelayMS
		}
		regMargin := eg.RegionSwitchMarginMS
		if regMargin <= 0 {
			regMargin = selCfg.RegionSwitchMarginMS
		}
		leafMargin := eg.LeafSwitchMarginMS
		if leafMargin <= 0 {
			leafMargin = selCfg.LeafSwitchMarginMS
		}
		egQual := unitQualMap[defaultUID]
		if egQual == nil || !eg.Enabled {
			egQual = map[string]any{
				"state":      "not_required",
				"probe_ids":  []string{},
				"results":    []map[string]any{},
				"sampled_at": nil,
			}
		}
		egStab := stabCtx.egressStabilityFieldsForUID(nodeUIDByFull[repFullLeaf], repProvID, repDelayMS)
		egRow := map[string]any{
			"id":                      eid,
			"display_name":            eg.DisplayName,
			"display_order":           eg.DisplayOrder,
			"enabled":                 eg.Enabled,
			"mode":                    nonEmptyString(eg.Mode, "automatic"),
			"scope":                   eg.Scope,
			"user_mode":               userMode,
			"manual_region_id":        nullableString(eg.ManualRegion),
			"automation_paused":       eg.Enabled && userMode == "manual_region",
			"fallback_egress":         eg.FallbackEgress,
			"route_unit_ids":          unitIDs,
			"default_route_unit_id":   nullableString(defaultUID),
			"state":                   nonEmptyString(rep.State, "pending"),
			"data_path":               nonEmptyString(rep.DataPath, "unknown"),
			"selected_egress_id":      nullableString(repSelectedEgress),
			"selected_route_unit_id":  nullableString(rep.ID),
			"selected_group":          nullableString(rep.SelectedGroup),
			"selected_leaf":           nullableString(repLeaf),
			"provider_id":             nullableString(repProvID),
			"region_id":               nullableString(repRegID),
			"role":                    nullableString(repRole),
			"delay_ms":                repDelay,
			"selectable_regions":      selectable,
			"region_switch_margin_ms": regMargin,
			"leaf_switch_margin_ms":   leafMargin,
			"temporary":               eg.Temporary,
			"expires_at":              eg.ExpiresAt,
			"qualification":           egQual,
		}
		maps.Copy(egRow, egStab)
		egressesOut = append(egressesOut, egRow)
	}

	// Build provider and region availability counters from manifest nodes + health table.
	type provAgg struct {
		nodes        int
		availNodes   int
		regions      map[string]bool
		availRegions map[string]bool
		bestDelay    int
	}
	type regAgg struct {
		nodes          int
		availNodes     int
		providers      map[string]bool
		availProviders map[string]bool
		bestDelay      int
	}
	provStats := map[string]*provAgg{}
	regStats := map[string]*regAgg{}
	if manifest != nil {
		for _, n := range manifest.Nodes {
			pa := provStats[n.ProviderID]
			if pa == nil {
				pa = &provAgg{regions: map[string]bool{}, availRegions: map[string]bool{}}
				provStats[n.ProviderID] = pa
			}
			pa.nodes++
			if n.RegionID != "" {
				pa.regions[n.RegionID] = true
			}
			ra := regStats[n.RegionID]
			if ra == nil && n.RegionID != "" {
				ra = &regAgg{providers: map[string]bool{}, availProviders: map[string]bool{}}
				regStats[n.RegionID] = ra
			}
			if ra != nil {
				ra.nodes++
				ra.providers[n.ProviderID] = true
			}
			sampleOK := false
			delayMS := n.DelayMS
			if health != nil {
				if smp, ok := health.Get(n.UID); ok {
					sampleOK = smp.State == prober.Available
					if smp.DelayMS > 0 {
						delayMS = smp.DelayMS
					}
				}
			}
			if sampleOK {
				pa.availNodes++
				if n.RegionID != "" {
					pa.availRegions[n.RegionID] = true
				}
				if delayMS > 0 && (pa.bestDelay == 0 || delayMS < pa.bestDelay) {
					pa.bestDelay = delayMS
				}
				if ra != nil {
					ra.availNodes++
					ra.availProviders[n.ProviderID] = true
					if delayMS > 0 && (ra.bestDelay == 0 || delayMS < ra.bestDelay) {
						ra.bestDelay = delayMS
					}
				}
			}
		}
	}

	providersOut := make([]map[string]any, 0, len(p.Providers))
	providerDisplays := map[string]string{}
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		src, hasSrc := subByID[pid]
		if !hasSrc && pr.Section != "" {
			src = subBySection[pr.Section]
		}
		display := FormatSubscriptionDisplayName(src.Name, src.Alias, nonEmptyString(src.Section, pid))
		providerDisplays[pid] = display
		pa := provStats[pid]
		var regCount, availReg, nodeCount, availNode int
		var bestDelay any
		known := manifest != nil
		if pa != nil {
			regCount = len(pa.regions)
			availReg = len(pa.availRegions)
			nodeCount = pa.nodes
			availNode = pa.availNodes
			if pa.bestDelay > 0 {
				bestDelay = pa.bestDelay
			}
		} else {
			regCount = len(p.ProviderRegions[pid])
		}
		var quotaVal any = pr.Quota
		if src.Quota.State != "" {
			quotaVal = src.Quota
		}
		row := map[string]any{
			"id":                     pid,
			"display_name":           display,
			"subscription_section":   nonEmptyString(pr.Section, pid),
			"role":                   pr.Role,
			"billing":                pr.Billing,
			"enabled":                pr.Enabled,
			"quota":                  quotaVal,
			"selected":               selectedProviders[pid],
			"region_count":           regCount,
			"available_region_count": availReg,
			"node_count":             nodeCount,
			"available_node_count":   availNode,
			"candidate_count":        nodeCount,
			"available_count":        availNode,
			"node_count_known":       known,
			"best_delay_ms":          bestDelay,
			"last_best_delay_ms":     bestDelay,
			"delay_sample_count":     0,
		}
		if health != nil {
			if pm, ok := health.ProviderMeasurement(pid); ok {
				row["measurement"] = pm
				if pm.BestDelayMS != nil && bestDelay == nil {
					row["best_delay_ms"] = *pm.BestDelayMS
					row["last_best_delay_ms"] = *pm.BestDelayMS
				}
			}
			ds := health.ProviderDelayStats(pid)
			if ds.DelaySampleCount > 0 {
				row["delay_sample_count"] = ds.DelaySampleCount
				if ds.LastBestDelayMS != nil {
					row["last_best_delay_ms"] = *ds.LastBestDelayMS
				}
				if ds.AverageBestDelayMS != nil {
					row["average_best_delay_ms"] = *ds.AverageBestDelayMS
				}
				if ds.DelaySampledAt != nil {
					row["delay_sampled_at"] = *ds.DelaySampledAt
				}
			}
		}
		row["stability"] = stabCtx.providerStability(pid, pr.Role)
		providersOut = append(providersOut, row)
	}

	regionsOut := make([]map[string]any, 0, len(p.Regions))
	for _, rid := range sortedRegionIDs(p) {
		reg := p.Regions[rid]
		ra := regStats[rid]
		var provCount, availProv, nodeCount, availNode int
		var bestDelay any
		known := manifest != nil
		if ra != nil {
			provCount = len(ra.providers)
			availProv = len(ra.availProviders)
			nodeCount = ra.nodes
			availNode = ra.availNodes
			if ra.bestDelay > 0 {
				bestDelay = ra.bestDelay
			}
		} else {
			for pid, prs := range p.ProviderRegions {
				if pr, ok := p.Providers[pid]; ok && pr.Enabled {
					for _, mapping := range prs {
						if mapping.Region == rid {
							provCount++
							break
						}
					}
				}
			}
		}
		row := map[string]any{
			"id":                       rid,
			"display_name":             reg.DisplayName,
			"flag":                     reg.Flag,
			"display_order":            reg.DisplayOrder,
			"mode":                     reg.Mode,
			"selected":                 selectedRegions[rid],
			"provider_count":           provCount,
			"available_provider_count": availProv,
			"node_count":               nodeCount,
			"available_node_count":     availNode,
			"candidate_count":          nodeCount,
			"available_count":          availNode,
			"node_count_known":         known,
			"last_best_delay_ms":       bestDelay,
			"delay_sample_count":       0,
		}
		if health != nil {
			if rm, ok := health.RegionMeasurement(rid); ok {
				row["measurement"] = rm
				if rm.BestDelayMS != nil && bestDelay == nil {
					row["last_best_delay_ms"] = *rm.BestDelayMS
				}
			}
			ds := health.RegionDelayStats(rid)
			if ds.DelaySampleCount > 0 {
				row["delay_sample_count"] = ds.DelaySampleCount
				if ds.LastBestDelayMS != nil {
					row["last_best_delay_ms"] = *ds.LastBestDelayMS
				}
				if ds.AverageBestDelayMS != nil {
					row["average_best_delay_ms"] = *ds.AverageBestDelayMS
				}
				if ds.DelaySampledAt != nil {
					row["delay_sampled_at"] = *ds.DelaySampledAt
				}
			}
		}
		row["stability"] = stabCtx.regionStability(rid)
		regionsOut = append(regionsOut, row)
	}

	nowUnix := time.Now().Unix()
	customServicesStatus := p.CustomServices
	if customServicesStatus == nil {
		customServicesStatus = []policy.CustomService{}
	}
	servicesOut := []map[string]any{}
	businessGroupsOut := []map[string]any{}
	if base != nil || len(p.CustomServices) > 0 {
		var baseServices []policy.Service
		if base != nil {
			baseServices = base.Services
		}
		enabledEgressSet := make(map[string]bool, len(p.Egresses))
		for eid, eg := range p.Egresses {
			if eg.Enabled {
				enabledEgressSet[eid] = true
			}
		}
		groupServices := map[string][]string{}
		for _, svc := range policy.EffectiveServices(p, baseServices) {
			if svc.BusinessGroup != "" {
				groupServices[svc.BusinessGroup] = append(groupServices[svc.BusinessGroup], svc.ID)
			}
			targetEgress := policy.ResolveServiceTarget(p, svc, enabledEgressSet)
			targetDirect := targetEgress == "direct"

			rs := serviceToUnit[svc.ID]
			ru := unitByID[rs.ID]
			foldedTo := ""
			if !targetDirect && !enabledEgressSet[targetEgress] {
				foldedTo = compiler.ResolveEffectiveEgressID(p, targetEgress, enabledEgressSet)
				if foldedTo != "" {
					effUID := selectDefaultRouteUnitID(foldedTo, egressUnits[foldedTo], unitByID, routeByID)
					if effUnit, ok := unitByID[effUID]; ok {
						ru = effUnit
						rs = routeByID[effUID]
						if rs.ID == "" {
							rs = reconciler.RouteState{ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name, DataPath: "unknown", State: "pending"}
						}
					} else {
						rs = reconciler.RouteState{EgressID: foldedTo, DataPath: "unknown", State: "pending"}
						ru = compiler.RouteUnit{EgressID: foldedTo}
					}
				}
			} else if !targetDirect && rs.ID == "" {
				effUID := selectDefaultRouteUnitID(targetEgress, egressUnits[targetEgress], unitByID, routeByID)
				if effUnit, ok := unitByID[effUID]; ok {
					ru = effUnit
					rs = routeByID[effUID]
				}
			}

			svcSelectedEgress, fullLeaf, svcProvID, svcRegID, svcRole, svcDelayMS := effectiveRouteView(rs, ru)
			displayLeaf := fullLeaf
			if svcProvID != "" {
				displayLeaf = compiler.StripNodePrefix(svcProvID, displayLeaf)
			}
			svcState := nonEmptyString(rs.State, "pending")
			svcPath := nonEmptyString(rs.DataPath, "unknown")
			svcQualState := qualState(ru.RequiredProbeIDs, rs.Qualification)
			svcQualIDs := nonNilStringsCopy(ru.RequiredProbeIDs)
			var svcDelayPtr any
			if !targetDirect && svcDelayMS > 0 {
				svcDelayPtr = svcDelayMS
			}
			var svcQualResults []map[string]any
			var svcQualSampledAt any
			if targetDirect || (!enabledEgressSet[targetEgress] && foldedTo == "") {
				if targetDirect {
					svcState = "normal"
				} else {
					svcState = "direct_degraded"
				}
				svcPath = "direct"
				svcDelayPtr = nil
				svcQualState = "not_required"
				svcQualIDs = []string{}
				svcQualResults = []map[string]any{}
			} else if foldedTo != "" {
				// Disabled group folded into an active egress: route follows target egress while probes stay dormant.
				svcQualState = "not_required"
				svcQualIDs = []string{}
				svcQualResults = []map[string]any{}
			} else {
				if len(probesByService[svc.ID]) > 0 {
					allIDs := make([]string, 0, len(probesByService[svc.ID]))
					for _, sp := range probesByService[svc.ID] {
						allIDs = append(allIDs, sp.ID)
					}
					if len(svcQualIDs) == 0 {
						svcQualIDs = allIDs
					}
					if nodeUID := nodeUIDByFull[fullLeaf]; nodeUID != "" {
						svcQualResults, svcQualSampledAt = buildQualResults(nodeUID, probesByService[svc.ID])
					}
				}
				if svcQualResults == nil {
					svcQualResults = []map[string]any{}
				}
			}
			servicesOut = append(servicesOut, map[string]any{
				"id":                     svc.ID,
				"display_name":           svc.DisplayName,
				"business_group":         svc.BusinessGroup,
				"egress_id":              targetEgress,
				"folded_to_egress_id":    nullableString(foldedTo),
				"route_unit_id":          nullableString(rs.ID),
				"probe_ids":              svcQualIDs,
				"state":                  svcState,
				"data_path":              svcPath,
				"selected_egress_id":     nullableString(svcSelectedEgress),
				"selected_route_unit_id": nullableString(rs.ID),
				"selected_group":         nullableString(rs.SelectedGroup),
				"selected_leaf":          nullableString(displayLeaf),
				"provider_id":            nullableString(svcProvID),
				"region_id":              nullableString(svcRegID),
				"role":                   nullableString(svcRole),
				"delay_ms":               svcDelayPtr,
				"qualification": map[string]any{
					"state":      svcQualState,
					"probe_ids":  svcQualIDs,
					"results":    svcQualResults,
					"sampled_at": svcQualSampledAt,
				},
			})
		}
		bgs := append([]policy.BusinessGroup(nil), base.BusinessGroups...)
		sort.SliceStable(bgs, func(i, j int) bool {
			if bgs[i].DisplayOrder != bgs[j].DisplayOrder {
				return bgs[i].DisplayOrder < bgs[j].DisplayOrder
			}
			return bgs[i].ID < bgs[j].ID
		})
		for _, bg := range bgs {
			businessGroupsOut = append(businessGroupsOut, map[string]any{
				"id":            bg.ID,
				"display_name":  bg.DisplayName,
				"display_order": bg.DisplayOrder,
				"service_ids":   nonNilStrings(groupServices[bg.ID]),
			})
		}
	}

	buildMeta := map[string]any{"version": s.version}
	maps.Copy(buildMeta, opts.BuildMeta)

	selInterval := p.Automation.SelectionIntervalSeconds
	if selInterval <= 0 {
		selInterval = 1800
	}
	startupGrace := p.Automation.StartupGraceSeconds
	if startupGrace <= 0 {
		startupGrace = 120
	}
	runtimeGrace := p.Automation.RuntimeGraceSeconds
	if runtimeGrace <= 0 {
		runtimeGrace = 45
	}
	subRefreshInterval := p.Automation.SubscriptionRefreshIntervalSeconds
	if subRefreshInterval <= 0 {
		subRefreshInterval = 43200
	}
	autoMap := map[string]any{
		"enabled":                               p.Automation.Enabled,
		"selection_interval_seconds":            selInterval,
		"startup_grace_seconds":                 startupGrace,
		"runtime_grace_seconds":                 runtimeGrace,
		"subscription_refresh_enabled":          p.Automation.SubscriptionRefreshEnabled,
		"subscription_refresh_interval_seconds": subRefreshInterval,
		"rule_refresh_enabled":                  p.Automation.RuleRefreshEnabled,
		"rule_refresh_interval_seconds":         p.Automation.RuleRefreshIntervalSeconds,
		"poll_interval_seconds":                 p.Automation.PollIntervalSeconds,
	}
	selMap := map[string]any{
		"automatic_egress_ids":           nonNilStringsCopy(automaticEgressIDs),
		"paused_egress_ids":              nonNilStringsCopy(pausedEgressIDs),
		"automation_paused":              len(pausedEgressIDs) > 0,
		"region_switch_margin_ms":        selCfg.RegionSwitchMarginMS,
		"leaf_switch_margin_ms":          selCfg.LeafSwitchMarginMS,
		"max_probe_concurrency":          selCfg.MaxProbeConcurrency,
		"per_provider_probe_concurrency": selCfg.PerProviderProbeConcurrency,
		"max_probe_candidates_per_unit":  selCfg.MaxProbeCandidatesPerUnit,
		"unknown_grace_rounds":           selCfg.UnknownGraceRounds,
		"probe_slot_count":               selCfg.ProbeSlotCount,
		"automation":                     autoMap,
	}

	var maxAttempt, maxSuccess int64
	updatedCnt, failedCnt := 0, 0
	for _, entry := range subsOut {
		if a, _ := entry["last_attempt"].(int64); a > maxAttempt {
			maxAttempt = a
		}
		if su, _ := entry["last_success"].(int64); su > maxSuccess {
			maxSuccess = su
		}
		lr, _ := entry["last_result"].(string)
		switch lr {
		case "updated":
			updatedCnt++
		case "failed", "update_failed", "upstream_unavailable":
			failedCnt++
		}
	}
	lastRefreshResult := ""
	if updatedCnt > 0 && failedCnt > 0 {
		lastRefreshResult = "partially_updated"
	} else if failedCnt > 0 && updatedCnt == 0 {
		lastRefreshResult = "failed"
	} else if updatedCnt > 0 {
		lastRefreshResult = "updated"
	} else if len(subsOut) > 0 && maxSuccess > 0 {
		lastRefreshResult = "unchanged"
	}
	var lastRunPtr, lastSuccPtr, nextRunPtr any
	if maxAttempt > 0 {
		lastRunPtr = maxAttempt
	}
	if maxSuccess > 0 {
		lastSuccPtr = maxSuccess
	}
	if p.Automation.SubscriptionRefreshEnabled && maxAttempt > 0 {
		nextRunPtr = maxAttempt + int64(subRefreshInterval)
	}
	subRefreshSummary := map[string]any{
		"enabled":          p.Automation.SubscriptionRefreshEnabled,
		"interval_seconds": subRefreshInterval,
		"provider_count":   len(subsOut),
		"last_run_at":      lastRunPtr,
		"last_success_at":  lastSuccPtr,
		"next_run_at":      nextRunPtr,
		"last_result":      nullableString(lastRefreshResult),
	}

	out := map[string]any{
		"schema_version": 3,
		"read_at":        time.Now().Unix(),
		"revision":       rev,
		"operating_mode": mode,
		"build":          buildMeta,
		"active":         active,
		"actions": map[string]any{
			"enable":          !active,
			"disable":         active,
			"refresh":         true,
			"select":          true,
			"can_enable":      !active,
			"can_disable":     active,
			"can_select_auto": active && enabledEgCount > 0,
			"can_refresh":     len(subsOut) > 0,
		},
		"recovery":                      recovery,
		"policy_enabled":                p.Main.Enabled,
		"profile":                       p.PolicySource.Ref,
		"policy_source":                 p.PolicySource,
		"recovery_profile":              p.RecoveryProfile.Ref,
		"recovery_profile_display_name": nonEmptyString(opts.RecoveryDisplay, "当前原生配置"),
		"runtime":                       runtime,
		"selection":                     selMap,
		"automation":                    autoMap,
		"subscription_refresh":          subRefreshSummary,
		"subscriptions":                 subsOut,
		"egresses":                      egressesOut,
		"route_units":                   routeUnitsOut,
		"services":                      servicesOut,
		"service_cards":                 buildServiceCardsProjection(p, base, servicesOut, nowUnix),
		"custom_services":               customServicesStatus,
		"business_groups":               businessGroupsOut,
		"providers":                     providersOut,
		"regions":                       regionsOut,
		"monthly_review":                stabCtx.buildMonthlyReview(p, providerDisplays),
	}
	if rbMgr != nil {
		rb := rbMgr.StatusSnapshot()
		var pinVal any
		if rb.PinnedVersion != nil && *rb.PinnedVersion != "" {
			pinVal = *rb.PinnedVersion
		}
		out["rule_bundle"] = map[string]any{
			"active_version":  rb.ActiveVersion,
			"seed_version":    rb.SeedVersion,
			"source":          rb.Source,
			"pinned_version":  pinVal,
			"last_checked_at": rb.LastCheckedAt,
			"last_error":      rb.LastError,
		}
	}
	if dcMgr != nil {
		out["direct_cdn"] = dcMgr.StatusMap()
	}
	return out
}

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

// ExecuteProbes runs live probes against the merged default + policy service probes.
func (s *Server) ExecuteProbes(ctx context.Context, service string, probeIDs []string) map[string]any {
	s.mu.RLock()
	pkg := s.probes
	p := s.current
	s.mu.RUnlock()
	if pkg == nil {
		return map[string]any{
			"sampled_at": time.Now().Unix(), "required_ok": true, "degraded": false,
			"count": 0, "required_count": 0, "passed_count": 0,
			"failed_required_ids": []string{}, "results": []any{},
		}
	}
	merged := prober.MergePackage(*pkg, p.ServiceProbes)
	wantID := map[string]bool{}
	for _, id := range probeIDs {
		wantID[id] = true
	}
	selected := make([]prober.ProbeSpec, 0, len(merged.Probes))
	for _, sp := range merged.Probes {
		if sp.Enabled != nil && !*sp.Enabled {
			continue
		}
		if len(wantID) > 0 && !wantID[sp.ID] {
			continue
		}
		if service != "" && sp.Service != service {
			continue
		}
		selected = append(selected, sp)
	}
	exec := prober.ProbeExecutor{}
	results := make([]map[string]any, len(selected))
	reqCount, passedCount := 0, 0
	failedRequired := []string{}

	const workers = 4
	jobs := make(chan int, len(selected))
	for idx := range selected {
		jobs <- idx
	}
	close(jobs)

	var wg sync.WaitGroup
	nWorkers := workers
	if len(selected) < nWorkers {
		nWorkers = len(selected)
	}
	if nWorkers < 1 {
		nWorkers = 1
	}
	for w := 0; w < nWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				sp := selected[idx]
				res, _ := exec.Run(ctx, sp)
				if res.State == prober.Unknown && isTransientProbeFailure(res.Reason) {
					timer := time.NewTimer(300 * time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
					case <-timer.C:
						if retryRes, _ := exec.Run(ctx, sp); retryRes.State != "" {
							res = retryRes
						}
					}
				}
				var delayPtr any
				if res.DelayMS > 0 {
					delayPtr = res.DelayMS
				}
				results[idx] = map[string]any{
					"id":          sp.ID,
					"label":       sp.Label,
					"service":     sp.Service,
					"mode":        sp.Mode,
					"kind":        sp.Kind,
					"ok":          res.State == prober.Passed,
					"delay_ms":    delayPtr,
					"status_code": res.StatusCode,
					"eligibility": res.Eligibility,
					"country":     res.Country,
					"reason":      res.Reason,
				}
			}
		}()
	}
	wg.Wait()

	for idx, sp := range selected {
		if sp.Mode == "required" {
			reqCount++
			if results[idx]["ok"] == true {
				passedCount++
			} else {
				failedRequired = append(failedRequired, sp.ID)
			}
		}
	}
	return map[string]any{
		"sampled_at":          time.Now().Unix(),
		"required_ok":         len(failedRequired) == 0,
		"degraded":            len(failedRequired) > 0,
		"count":               len(results),
		"required_count":      reqCount,
		"passed_count":        passedCount,
		"failed_required_ids": failedRequired,
		"results":             results,
	}
}

func (s *Server) ConnectionsSnapshotData(ctx context.Context, filter map[string]string) (ConnectionsSnapshot, error) {
	conns := []reconciler.ConnectionInfo{}
	if s.mihomo != nil {
		live, err := s.mihomo.GetConnections(ctx)
		if err != nil {
			return ConnectionsSnapshot{}, err
		}
		for _, c := range live {
			if matchConnectionFilter(c, filter) {
				conns = append(conns, c)
				if len(conns) >= 50 {
					break
				}
			}
		}
	}
	return ConnectionsSnapshot{
		Connections: conns,
		Count:       len(conns),
		Truncated:   len(conns) >= 50,
		ReadAt:      time.Now().Unix(),
		Filter:      filter,
	}, nil
}

func nonNilStringsCopy(xs []string) []string {
	if len(xs) == 0 {
		return []string{}
	}
	return append([]string(nil), xs...)
}

func isTransientProbeFailure(reason string) bool {
	lower := strings.ToLower(reason)
	return strings.Contains(lower, "eof") ||
		strings.Contains(lower, "reset") ||
		strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "refused") ||
		strings.Contains(lower, "tls")
}

func sortedEgressIDs(p policy.PolicyDocumentV3) []string {
	ids := policy.SortedIDs(p.Egresses)
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := p.Egresses[ids[i]], p.Egresses[ids[j]]
		if a.DisplayOrder != b.DisplayOrder {
			return a.DisplayOrder < b.DisplayOrder
		}
		return ids[i] < ids[j]
	})
	return ids
}

func sortedRegionIDs(p policy.PolicyDocumentV3) []string {
	ids := policy.SortedIDs(p.Regions)
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := p.Regions[ids[i]], p.Regions[ids[j]]
		if a.DisplayOrder != b.DisplayOrder {
			return a.DisplayOrder < b.DisplayOrder
		}
		return ids[i] < ids[j]
	})
	return ids
}

func providerRegionIDs(p policy.PolicyDocumentV3, pid string) []string {
	mappings := p.ProviderRegions[pid]
	out := make([]string, 0, len(mappings))
	seen := map[string]bool{}
	for _, m := range mappings {
		if m.Region != "" && !seen[m.Region] {
			seen[m.Region] = true
			out = append(out, m.Region)
		}
	}
	return out
}

func extractString(root map[string]any, section, key, fallback string) string {
	if m, ok := root[section].(map[string]any); ok {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return fallback
}

func extractInt(root map[string]any, section, key string, fallback int) int {
	if m, ok := root[section].(map[string]any); ok {
		switch v := m[key].(type) {
		case float64:
			if int(v) > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		}
	}
	return fallback
}

func extractProbeURL(failOpen map[string]any, role string, fallback string) string {
	hc, _ := failOpen["healthcheck"].(map[string]any)
	targetID := ""
	if role == "path" {
		targetID, _ = hc["path_probe_id"].(string)
	} else {
		targetID, _ = hc["guard_probe_id"].(string)
	}
	if probes, ok := failOpen["probes"].([]any); ok {
		for _, raw := range probes {
			if m, ok := raw.(map[string]any); ok && m["id"] == targetID {
				if u, ok := m["url"].(string); ok && u != "" {
					return u
				}
			}
		}
	}
	return fallback
}
