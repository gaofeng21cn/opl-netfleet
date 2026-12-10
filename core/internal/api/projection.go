package api

import (
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"maps"
	"sort"
	"strings"
	"time"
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
	s.mu.RLock()
	logFn := s.coreLogsProvider
	s.mu.RUnlock()
	var coreLines []string
	if logFn != nil {
		coreLines = logFn(80)
	}
	return s.EventsPayload(coreLines)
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
