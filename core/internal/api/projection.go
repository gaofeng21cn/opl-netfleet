package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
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
	Enabled              bool          `json:"enabled"`
	Mode                 string        `json:"mode"`
	Scope                *policy.Scope `json:"scope,omitempty"`
	FallbackEgress       *string       `json:"fallback_egress,omitempty"`
	RegionSwitchMarginMS *int          `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS   *int          `json:"leaf_switch_margin_ms,omitempty"`
}

type ConfigSafetyEdit struct {
	RegionSwitchMarginMS       *int    `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS         *int    `json:"leaf_switch_margin_ms,omitempty"`
	RuntimeGraceSeconds        *int    `json:"runtime_grace_seconds,omitempty"`
	HealthcheckIntervalSeconds *int    `json:"healthcheck_interval_seconds,omitempty"`
	LatencyURL                 *string `json:"latency_url,omitempty"`
	PathProbeURL               *string `json:"path_probe_url,omitempty"`
	GuardProbeURL              *string `json:"guard_probe_url,omitempty"`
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
	defer s.mu.RUnlock()
	out := append([]Event(nil), s.events...)
	if out == nil {
		out = []Event{}
	}
	return EventsSnapshot{Events: out, NextID: s.nextEvent}
}

// BuildStatusSnapshot builds a schema-v3 StatusSnapshot matching ui/src/types.ts and Cloud contracts.
func (s *Server) BuildStatusSnapshot(opts ProjectionOptions) map[string]any {
	s.mu.RLock()
	p, rev, mode, manifest, base, health, subMgr, rec, mihomo := s.current, s.revision, s.mode, s.manifest, s.base, s.health, s.subs, s.rec, s.mihomo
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

	egressUnits := map[string][]string{}
	routeUnitsOut := make([]map[string]any, 0)
	unitByID := map[string]compiler.RouteUnit{}
	serviceToUnit := map[string]reconciler.RouteState{}
	selectedNodes := map[string]bool{}
	selectedProviders := map[string]bool{}
	selectedRegions := map[string]bool{}

	if manifest != nil {
		for _, ru := range manifest.RouteUnits {
			unitByID[ru.ID] = ru
			egressUnits[ru.EgressID] = append(egressUnits[ru.EgressID], ru.ID)
			rs := routeByID[ru.ID]
			if rs.ID == "" {
				rs = reconciler.RouteState{ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name, DataPath: "unknown", State: "pending"}
			}
			displayLeaf := rs.SelectedLeaf
			if rs.ProviderID != "" {
				displayLeaf = compiler.StripNodePrefix(rs.ProviderID, displayLeaf)
			}
			if rs.SelectedLeaf != "" {
				selectedNodes[rs.SelectedLeaf] = true
			}
			if rs.ProviderID != "" {
				selectedProviders[rs.ProviderID] = true
			}
			if rs.RegionID != "" {
				selectedRegions[rs.RegionID] = true
			}
			var delayPtr any
			if rs.DelayMS > 0 {
				delayPtr = rs.DelayMS
			}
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
				"provider_id":            nullableString(rs.ProviderID),
				"region_id":              nullableString(rs.RegionID),
				"role":                   nullableString(rs.Role),
				"fallback_route_unit_id": nullableString(ru.FallbackRouteUnitID),
				"delay_ms":               delayPtr,
				"qualification": map[string]any{
					"state":     qualState(ru.RequiredProbeIDs, rs.Qualification),
					"probe_ids": nonNilStringsCopy(ru.RequiredProbeIDs),
					"results":   []any{},
				},
			})
			for _, sid := range ru.ServiceIDs {
				serviceToUnit[sid] = rs
			}
		}
	}

	egressOrder := sortedEgressIDs(p)
	egressesOut := make([]map[string]any, 0, len(egressOrder))
	for _, eid := range egressOrder {
		eg := p.Egresses[eid]
		userMode := "automatic"
		if eg.ManualRegion != "" || eg.Mode == "manual" {
			userMode = "manual_region"
		}
		selectable := []string{}
		for _, rid := range sortedRegionIDs(p) {
			if eg.Scope == nil || eg.Scope.Regions == nil || eg.Scope.Regions.Allows(rid, true) {
				selectable = append(selectable, rid)
			}
		}
		unitIDs := nonNilStrings(egressUnits[eid])
		defaultUID := eid
		if len(unitIDs) > 0 {
			foundExact := false
			for _, id := range unitIDs {
				if id == eid {
					foundExact = true
					break
				}
			}
			if !foundExact {
				defaultUID = unitIDs[0]
			}
		} else {
			defaultUID = ""
		}
		rep := routeByID[defaultUID]
		repLeaf := rep.SelectedLeaf
		if rep.ProviderID != "" {
			repLeaf = compiler.StripNodePrefix(rep.ProviderID, repLeaf)
		}
		var repDelay any
		if rep.DelayMS > 0 {
			repDelay = rep.DelayMS
		}
		egressesOut = append(egressesOut, map[string]any{
			"id":                      eid,
			"display_name":            eg.DisplayName,
			"display_order":           eg.DisplayOrder,
			"enabled":                 eg.Enabled,
			"mode":                    nonEmptyString(eg.Mode, "automatic"),
			"scope":                   eg.Scope,
			"user_mode":               userMode,
			"manual_region_id":        nullableString(eg.ManualRegion),
			"fallback_egress":         eg.FallbackEgress,
			"route_unit_ids":          unitIDs,
			"default_route_unit_id":   nullableString(defaultUID),
			"state":                   nonEmptyString(rep.State, "pending"),
			"data_path":               nonEmptyString(rep.DataPath, "unknown"),
			"selected_egress_id":      nullableString(eid),
			"selected_route_unit_id":  nullableString(rep.ID),
			"selected_group":          nullableString(rep.SelectedGroup),
			"selected_leaf":           nullableString(repLeaf),
			"provider_id":             nullableString(rep.ProviderID),
			"region_id":               nullableString(rep.RegionID),
			"role":                    nullableString(rep.Role),
			"delay_ms":                repDelay,
			"selectable_regions":      selectable,
			"region_switch_margin_ms": eg.RegionSwitchMarginMS,
			"leaf_switch_margin_ms":   eg.LeafSwitchMarginMS,
		})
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

	subByID := map[string]subscriptions.Source{}
	subsOut := []map[string]any{}
	if subMgr != nil {
		for _, src := range subMgr.List() {
			subByID[src.ID] = src
			display := nonEmptyString(src.Alias, nonEmptyString(src.Name, src.Section))
			subsOut = append(subsOut, map[string]any{
				"id":            src.ID,
				"section":       nonEmptyString(src.Section, src.ID),
				"ref":           "subscription:" + nonEmptyString(src.Section, src.ID),
				"name":          nonEmptyString(src.Name, src.ID),
				"alias":         nullableString(src.Alias),
				"display_name":  display,
				"cache_present": src.CachePath != "" || src.Digest != "",
				"cache_current": src.Digest != "",
				"cache_sha256":  nullableString(src.Digest),
				"node_count":    src.NodeCount,
				"quota":         src.Quota,
				"last_attempt":  src.LastAttempt,
				"last_success":  src.LastSuccess,
				"last_result":   nullableString(src.LastResult),
			})
		}
	}

	providersOut := make([]map[string]any, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		src := subByID[pid]
		display := nonEmptyString(src.Alias, nonEmptyString(src.Name, pid))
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
		providersOut = append(providersOut, map[string]any{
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
		})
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
		regionsOut = append(regionsOut, map[string]any{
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
		})
	}

	servicesOut := []map[string]any{}
	businessGroupsOut := []map[string]any{}
	if base != nil {
		groupServices := map[string][]string{}
		for _, svc := range base.Services {
			rs := serviceToUnit[svc.ID]
			ru := unitByID[rs.ID]
			groupServices[svc.BusinessGroup] = append(groupServices[svc.BusinessGroup], svc.ID)
			displayLeaf := rs.SelectedLeaf
			if rs.ProviderID != "" {
				displayLeaf = compiler.StripNodePrefix(rs.ProviderID, displayLeaf)
			}
			targetEgress := svc.DefaultEgress
			if ov, ok := p.ServiceOverrides[svc.ID]; ok && ov.Egress != "" {
				targetEgress = ov.Egress
			}
			servicesOut = append(servicesOut, map[string]any{
				"id":                     svc.ID,
				"display_name":           svc.DisplayName,
				"business_group":         svc.BusinessGroup,
				"egress_id":              targetEgress,
				"route_unit_id":          nullableString(rs.ID),
				"probe_ids":              nonNilStringsCopy(ru.RequiredProbeIDs),
				"state":                  nonEmptyString(rs.State, "pending"),
				"data_path":              nonEmptyString(rs.DataPath, "unknown"),
				"selected_egress_id":     nullableString(rs.EgressID),
				"selected_route_unit_id": nullableString(rs.ID),
				"selected_group":         nullableString(rs.SelectedGroup),
				"selected_leaf":          nullableString(displayLeaf),
				"provider_id":            nullableString(rs.ProviderID),
				"region_id":              nullableString(rs.RegionID),
				"role":                   nullableString(rs.Role),
				"qualification": map[string]any{
					"state":     qualState(ru.RequiredProbeIDs, rs.Qualification),
					"probe_ids": nonNilStringsCopy(ru.RequiredProbeIDs),
					"results":   []any{},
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

	return map[string]any{
		"schema_version":                3,
		"read_at":                       time.Now().Unix(),
		"revision":                      rev,
		"operating_mode":                mode,
		"build":                         buildMeta,
		"active":                        active,
		"recovery":                      recovery,
		"policy_enabled":                p.Main.Enabled,
		"profile":                       p.PolicySource.Ref,
		"policy_source":                 p.PolicySource,
		"recovery_profile":              p.RecoveryProfile.Ref,
		"recovery_profile_display_name": nonEmptyString(opts.RecoveryDisplay, "当前原生配置"),
		"runtime":                       runtime,
		"selection":                     p.EffectiveSelection(),
		"automation":                    p.Automation,
		"subscription_refresh":          nil,
		"subscriptions":                 subsOut,
		"egresses":                      egressesOut,
		"route_units":                   routeUnitsOut,
		"services":                      servicesOut,
		"business_groups":               businessGroupsOut,
		"providers":                     providersOut,
		"regions":                       regionsOut,
	}
}

// BuildDeviceConfigSnapshot builds a DeviceConfigSnapshot matching ui/src/types.ts.
func (s *Server) BuildDeviceConfigSnapshot(opts ProjectionOptions) map[string]any {
	s.mu.RLock()
	p, rev, base, subMgr := s.current, s.revision, s.base, s.subs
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
			display := nonEmptyString(src.Alias, nonEmptyString(src.Name, sec))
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
		display := nonEmptyString(src.Alias, nonEmptyString(src.Name, sec))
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
		for _, svc := range base.Services {
			servicesOut = append(servicesOut, map[string]any{
				"id":             svc.ID,
				"display_name":   svc.DisplayName,
				"business_group": svc.BusinessGroup,
				"default_egress": svc.DefaultEgress,
				"rules":          nonNilStringsCopy(svc.Rules),
			})
		}
		for _, bg := range base.BusinessGroups {
			bgsOut = append(bgsOut, map[string]any{
				"id":            bg.ID,
				"display_name":  bg.DisplayName,
				"display_order": bg.DisplayOrder,
				"service_ids":   []string{},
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
		}
		if eg.RegionSwitchMarginMS > 0 {
			row["region_switch_margin_ms"] = eg.RegionSwitchMarginMS
		}
		if eg.LeafSwitchMarginMS > 0 {
			row["leaf_switch_margin_ms"] = eg.LeafSwitchMarginMS
		}
		egressesOut = append(egressesOut, row)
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

	return map[string]any{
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
		"safety": map[string]any{
			"region_switch_margin_ms":      sel.RegionSwitchMarginMS,
			"leaf_switch_margin_ms":        sel.LeafSwitchMarginMS,
			"runtime_grace_seconds":        graceSec,
			"healthcheck_interval_seconds": hcInterval,
			"latency_url":                  latencyURL,
			"path_probe_url":               pathProbeURL,
			"guard_probe_url":              guardProbeURL,
		},
	}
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
			prev.Enabled = edit.Enabled
			prev.Mode = nonEmptyString(edit.Mode, nonEmptyString(prev.Mode, "automatic"))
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
	results := make([]map[string]any, 0, len(selected))
	reqCount, passedCount := 0, 0
	failedRequired := []string{}
	for _, sp := range selected {
		res, _ := exec.Run(ctx, sp)
		ok := res.State == prober.Passed
		if sp.Mode == "required" {
			reqCount++
			if ok {
				passedCount++
			} else {
				failedRequired = append(failedRequired, sp.ID)
			}
		}
		var delayPtr any
		if res.DelayMS > 0 {
			delayPtr = res.DelayMS
		}
		results = append(results, map[string]any{
			"id":          sp.ID,
			"label":       sp.Label,
			"service":     sp.Service,
			"mode":        sp.Mode,
			"kind":        sp.Kind,
			"ok":          ok,
			"delay_ms":    delayPtr,
			"status_code": res.StatusCode,
			"eligibility": res.Eligibility,
			"country":     res.Country,
			"reason":      res.Reason,
		})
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
