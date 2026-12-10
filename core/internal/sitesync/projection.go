package sitesync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

var (
	validModes      = map[string]bool{"netfleet": true, "mihomo": true, "openwrt": true, "unknown": true}
	validRouteState = map[string]bool{"normal": true, "fallback_degraded": true, "direct_degraded": true, "pending": true, "unavailable": true, "disabled": true, "inactive": true, "unknown_grace": true}
	validDataPath   = map[string]bool{"preferred": true, "fallback": true, "direct": true, "pending": true, "unknown": true, "native": true}
	validUserModes  = map[string]bool{"automatic": true, "manual_region": true, "direct": true}
	validQualStates = map[string]bool{"passed": true, "denied": true, "unknown": true, "not_required": true}
	validEvents     = map[string]bool{"updated": true, "unchanged": true, "failed": true, "recovering": true, "restored": true}
	validCmdKinds   = map[string]bool{
		"adopt_local_subscriptions": true,
		"select_exit":               true,
		"service_card_set":          true,
		"apply_policy":              true,
		"refresh_subscriptions":     true,
		"run_selection":             true,
		"set_mode":                  true,
		"check_software_update":     true,
		"apply_software_update":     true,
	}
)

// ProjectHeartbeat constructs a schema-strict Cloud heartbeat payload from v3 status & config snapshots.
func ProjectHeartbeat(
	siteID string,
	appliedRevision int,
	status map[string]any,
	cfgSnap map[string]any,
	localSubs []subscriptions.Source,
	totals *reconciler.TrafficTotals,
	prevSample *TrafficSample,
	now time.Time,
	token string,
	event string,
	receipts []CommandReceipt,
	managedMode string,
) HeartbeatPayload {
	mode := str(status["operating_mode"])
	if !validModes[mode] {
		mode = "unknown"
	}

	nowEpoch := now.Unix()
	traffic := map[string]int64{}
	if totals != nil {
		var elapsed int64
		if prevSample != nil && prevSample.At > 0 {
			elapsed = nowEpoch - prevSample.At
		}
		if totals.UploadBytes >= 0 {
			traffic["upload_bytes"] = totals.UploadBytes
			if prevSample != nil && prevSample.UploadBytes != nil && totals.UploadBytes >= *prevSample.UploadBytes && elapsed > 0 && elapsed <= 180 {
				traffic["upload_bps"] = ((totals.UploadBytes - *prevSample.UploadBytes) * 8) / elapsed
			}
		}
		if totals.DownloadBytes >= 0 {
			traffic["download_bytes"] = totals.DownloadBytes
			if prevSample != nil && prevSample.DownloadBytes != nil && totals.DownloadBytes >= *prevSample.DownloadBytes && elapsed > 0 && elapsed <= 180 {
				traffic["download_bps"] = ((totals.DownloadBytes - *prevSample.DownloadBytes) * 8) / elapsed
			}
		}
	}

	regionNames := map[string]string{}
	var availRegions []AvailableRegion
	for _, item := range sliceOfMaps(status["regions"]) {
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		rname := SanitizeDisplayText(firstNonEmpty(str(item["display_name"]), id), 80)
		if rname != "" {
			regionNames[id] = rname
			if len(availRegions) < 64 {
				entry := AvailableRegion{ID: id, Name: rname}
				if cnt, ok := nonNegInt(item["available_node_count"]); ok {
					entry.AvailableCount = &cnt
				} else if cnt, ok := nonNegInt(item["available_count"]); ok {
					entry.AvailableCount = &cnt
				}
				availRegions = append(availRegions, entry)
			}
		}
	}

	providerNames := map[string]string{}
	for _, item := range sliceOfMaps(status["providers"]) {
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		if pname := SanitizeDisplayText(firstNonEmpty(str(item["display_name"]), id), 120); pname != "" {
			providerNames[id] = pname
		}
	}

	routeUnitsOut := make([]HeartbeatRouteUnit, 0)
	for _, item := range sliceOfMaps(status["route_units"]) {
		if len(routeUnitsOut) >= 128 {
			break
		}
		id, eid := str(item["id"]), str(item["egress_id"])
		if !ValidRouteUnitID(id) || !ValidIdentifier(eid) {
			continue
		}
		ru := HeartbeatRouteUnit{
			ID:               id,
			EgressID:         eid,
			Name:             SanitizeDisplayText(str(item["name"]), 120),
			RequiredProbeIDs: filterIdentifiers(sliceOfStrings(item["required_probe_ids"]), 16),
			ServiceIDs:       filterIdentifiers(sliceOfStrings(item["service_ids"]), 64),
			SelectedGroup:    SanitizeDisplayText(str(item["selected_group"]), 120),
			SelectedLeaf:     SanitizeDisplayText(str(item["selected_leaf"]), 120),
		}
		if st := str(item["state"]); validRouteState[st] {
			ru.State = st
		}
		if dp := str(item["data_path"]); validDataPath[dp] {
			ru.DataPath = dp
		}
		if pid := str(item["provider_id"]); ValidIdentifier(pid) {
			ru.ProviderID = pid
		}
		if rid := str(item["region_id"]); ValidIdentifier(rid) {
			ru.RegionID = rid
		}
		if role := str(item["role"]); role == "primary" || role == "reserve" {
			ru.Role = role
		}
		if fb := str(item["fallback_route_unit_id"]); ValidRouteUnitID(fb) {
			ru.FallbackRouteUnitID = fb
		}
		if q := sanitizeQualification(item["qualification"]); q != nil {
			ru.Qualification = q
		}
		routeUnitsOut = append(routeUnitsOut, ru)
	}

	servicesOut := make([]HeartbeatService, 0)
	for _, item := range sliceOfMaps(status["services"]) {
		if len(servicesOut) >= 128 {
			break
		}
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		svc := HeartbeatService{
			ID:            id,
			DisplayName:   SanitizeDisplayText(str(item["display_name"]), 120),
			ProbeIDs:      filterIdentifiers(sliceOfStrings(item["probe_ids"]), 16),
			SelectedGroup: SanitizeDisplayText(str(item["selected_group"]), 120),
			SelectedLeaf:  SanitizeDisplayText(str(item["selected_leaf"]), 120),
			Qualification: sanitizeQualification(item["qualification"]),
		}
		if bg := str(item["business_group"]); ValidIdentifier(bg) {
			svc.BusinessGroup = bg
		}
		if eid := str(item["egress_id"]); ValidIdentifier(eid) {
			svc.EgressID = eid
		}
		if ft := str(item["folded_to_egress_id"]); ValidIdentifier(ft) {
			svc.FoldedToEgressID = ft
		}
		if ruid := str(item["route_unit_id"]); ValidRouteUnitID(ruid) {
			svc.RouteUnitID = ruid
		}
		if st := str(item["state"]); validRouteState[st] {
			svc.State = st
		}
		if dp := str(item["data_path"]); validDataPath[dp] {
			svc.DataPath = dp
		}
		if seid := str(item["selected_egress_id"]); ValidIdentifier(seid) {
			svc.SelectedEgressID = seid
		}
		if sruid := str(item["selected_route_unit_id"]); ValidRouteUnitID(sruid) {
			svc.SelectedRouteUnitID = sruid
		}
		if pid := str(item["provider_id"]); ValidIdentifier(pid) {
			svc.ProviderID = pid
			svc.ProviderName = providerNames[pid]
		}
		if rid := str(item["region_id"]); ValidIdentifier(rid) {
			svc.RegionID = rid
			svc.RegionName = regionNames[rid]
		}
		if role := str(item["role"]); role == "primary" || role == "reserve" {
			svc.Role = role
		}
		if leaf := svc.SelectedLeaf; leaf != "" {
			svc.NodeName = leaf
			svc.NodeID = nodeHash(token, leaf)
		}
		if ms, ok := boundedRTT(item["delay_ms"], item["rtt_ms"]); ok {
			svc.RTTMS = &ms
		}
		if alive, ok := item["alive"].(bool); ok {
			svc.Alive = &alive
		}
		servicesOut = append(servicesOut, svc)
	}

	egressesOut := make([]HeartbeatEgress, 0)
	var autoEgresses, pausedEgresses []string
	egressSelectable := map[string][]string{}
	for _, item := range sliceOfMaps(status["egresses"]) {
		if len(egressesOut) >= 64 {
			break
		}
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		selectable := filterIdentifiers(sliceOfStrings(item["selectable_regions"]), 64)
		egressSelectable[id] = selectable
		eg := HeartbeatEgress{
			ID:                id,
			DisplayName:       SanitizeDisplayText(str(item["display_name"]), 120),
			RouteUnitIDs:      filterRouteUnitIDs(sliceOfStrings(item["route_unit_ids"]), 64),
			SelectedGroup:     SanitizeDisplayText(str(item["selected_group"]), 120),
			SelectedLeaf:      SanitizeDisplayText(str(item["selected_leaf"]), 120),
			SelectableRegions: selectable,
			Qualification:     sanitizeQualification(item["qualification"]),
		}
		if order, ok := nonNegInt(item["display_order"]); ok {
			eg.DisplayOrder = &order
		}
		if m := str(item["mode"]); m == "automatic" || m == "manual" {
			eg.Mode = m
			if m == "automatic" && len(autoEgresses) < 64 {
				autoEgresses = append(autoEgresses, id)
			}
		}
		if en, ok := item["enabled"].(bool); ok {
			eg.Enabled = &en
		}
		if tmp, ok := item["temporary"].(bool); ok && tmp {
			eg.Temporary = &tmp
		}
		if exp, ok := nonNegInt64Val(item["expires_at"]); ok && exp > 0 {
			eg.ExpiresAt = &exp
		}
		if fb := str(item["fallback_egress"]); ValidIdentifier(fb) {
			eg.FallbackEgress = fb
		}
		if duid := str(item["default_route_unit_id"]); ValidRouteUnitID(duid) {
			eg.DefaultRouteUnitID = duid
		}
		if st := str(item["state"]); validRouteState[st] {
			eg.State = st
		}
		if dp := str(item["data_path"]); validDataPath[dp] {
			eg.DataPath = dp
		}
		if seid := str(item["selected_egress_id"]); ValidIdentifier(seid) {
			eg.SelectedEgressID = seid
		}
		if sruid := str(item["selected_route_unit_id"]); ValidRouteUnitID(sruid) {
			eg.SelectedRouteUnitID = sruid
		}
		if pid := str(item["provider_id"]); ValidIdentifier(pid) {
			eg.ProviderID = pid
			eg.ProviderName = providerNames[pid]
		}
		if rid := str(item["region_id"]); ValidIdentifier(rid) {
			eg.RegionID = rid
			eg.RegionName = regionNames[rid]
		}
		if role := str(item["role"]); role == "primary" || role == "reserve" {
			eg.Role = role
		}
		if um := str(item["user_mode"]); validUserModes[um] {
			eg.UserMode = um
		}
		if mrid := str(item["manual_region_id"]); ValidIdentifier(mrid) {
			eg.ManualRegionID = mrid
		}
		if paused, ok := item["automation_paused"].(bool); ok {
			eg.AutomationPaused = &paused
			if paused && len(pausedEgresses) < 64 {
				pausedEgresses = append(pausedEgresses, id)
			}
		}
		if leaf := eg.SelectedLeaf; leaf != "" {
			eg.NodeName = leaf
			eg.NodeID = nodeHash(token, leaf)
		}
		if ms, ok := boundedRTT(item["delay_ms"], item["rtt_ms"]); ok {
			eg.RTTMS = &ms
		}
		if alive, ok := item["alive"].(bool); ok {
			eg.Alive = &alive
		}
		egressesOut = append(egressesOut, eg)
	}

	bgOut := make([]HeartbeatBusinessGroup, 0)
	for _, item := range sliceOfMaps(status["business_groups"]) {
		if len(bgOut) >= 64 {
			break
		}
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		bg := HeartbeatBusinessGroup{
			ID:          id,
			DisplayName: SanitizeDisplayText(str(item["display_name"]), 120),
			ServiceIDs:  filterIdentifiers(sliceOfStrings(item["service_ids"]), 64),
		}
		if order, ok := nonNegInt(item["display_order"]); ok {
			bg.DisplayOrder = &order
		}
		bgOut = append(bgOut, bg)
	}

	var quotas []HeartbeatQuota
	for _, item := range sliceOfMaps(status["providers"]) {
		if len(quotas) >= 32 {
			break
		}
		pid := str(item["id"])
		if !ValidIdentifier(pid) {
			continue
		}
		remPtr, totPtr := extractQuotaBytes(item["quota"])
		if remPtr == nil && totPtr == nil {
			continue
		}
		hq := HeartbeatQuota{
			Provider:       pid,
			ProviderName:   providerNames[pid],
			RemainingBytes: remPtr,
			TotalBytes:     totPtr,
		}
		quotas = append(quotas, hq)
	}

	var localMeta []LocalSubscriptionMeta
	for _, src := range localSubs {
		if len(localMeta) >= 32 {
			break
		}
		if !ValidLocalSourceID(src.ID) {
			continue
		}
		name := SanitizeDisplayText(firstNonEmpty(src.Name, firstNonEmpty(src.Alias, src.ID)), 120)
		if name == "" {
			continue
		}
		m := LocalSubscriptionMeta{
			ID:     src.ID,
			Name:   name,
			HasURL: strings.TrimSpace(src.URL) != "",
		}
		if alias := SanitizeDisplayText(src.Alias, 120); alias != "" {
			m.Alias = alias
			m.DisplayName = SanitizeDisplayText(src.Alias, 160)
		} else {
			m.DisplayName = SanitizeDisplayText(name, 160)
		}
		if ua := SanitizeDisplayText(src.UserAgent, 64); ua != "" {
			m.UserAgent = ua
		}
		if src.Quota.ResetDay != nil && *src.Quota.ResetDay >= 1 && *src.Quota.ResetDay <= 31 {
			rd := *src.Quota.ResetDay
			m.QuotaResetDay = &rd
		}
		if src.NodeCount >= 0 {
			nc := src.NodeCount
			m.NodeCount = &nc
		}
		localMeta = append(localMeta, m)
	}

	sel := HeartbeatSelection{
		AutomaticEgressIDs: autoEgresses,
		PausedEgressIDs:    pausedEgresses,
	}
	if ap, ok := status["automation_paused"].(bool); ok {
		sel.AutomationPaused = &ap
	}

	recBool := status["recovery"] != nil
	payload := HeartbeatPayload{
		SiteID:             siteID,
		AppliedRevision:    appliedRevision,
		Mode:               mode,
		RouteUnits:         routeUnitsOut,
		Services:           servicesOut,
		ServiceCards:       projectServiceCards(status["service_cards"], providerNames, regionNames, token),
		Egresses:           egressesOut,
		BusinessGroups:     bgOut,
		Selection:          sel,
		Traffic:            traffic,
		Quotas:             quotas,
		Recovery:           &recBool,
		AvailableRegions:   availRegions,
		LocalSubscriptions: localMeta,
		PolicySummary:      buildPolicySummary(cfgSnap, status, egressSelectable),
		CommandReceipts:    sanitizeReceipts(receipts),
	}
	if validEvents[event] {
		payload.Event = event
	}
	if managedMode == "cloud" || managedMode == "local" {
		payload.ManagedSubscriptionsMode = managedMode
	}
	if rbMap, ok := status["rule_bundle"].(map[string]any); ok {
		if ver := str(rbMap["active_version"]); ValidBundleVersion(ver) {
			payload.AppliedRuleBundleVersion = ver
		}
		if src := str(rbMap["source"]); src == "cloud" || src == "release_feed" || src == "bundled_seed" {
			payload.RuleBundleSource = src
		}
	}
	if dcMap, ok := status["direct_cdn"].(map[string]any); ok {
		var degraded []string
		for _, p := range sliceOfMaps(dcMap["pools"]) {
			id := str(p["id"])
			if str(p["state"]) == "degraded_fallback_dns" && ValidIdentifier(id) && len(degraded) < 32 {
				degraded = append(degraded, id)
			}
		}
		if len(degraded) > 0 {
			payload.DirectCDNDegradedPools = degraded
		}
	}
	if buildMap, ok := status["build"].(map[string]any); ok {
		if ver := str(buildMap["version"]); ver != "" && len(ver) <= 32 {
			payload.SoftwareVersion = ver
		}
	}
	if updMap, ok := status["updater"].(map[string]any); ok {
		if avail := str(updMap["available_version"]); avail != "" && len(avail) <= 32 {
			payload.AvailableSoftwareVersion = avail
		}
		state := "idle"
		if lastOp, ok := updMap["last_op"].(map[string]any); ok {
			if st := str(lastOp["state"]); st != "" {
				state = st
			}
		}
		payload.UpgradeState = state
	}
	return payload
}

func buildPolicySummary(cfgSnap, status map[string]any, egressSelectable map[string][]string) *PolicySummary {
	if len(cfgSnap) == 0 {
		return nil
	}
	rev := str(cfgSnap["revision"])
	if !ValidHex64(rev) {
		return nil
	}
	autoMap, _ := cfgSnap["automation"].(map[string]any)
	if autoMap == nil {
		return nil
	}
	autoEnabled, _ := autoMap["enabled"].(bool)
	subRefreshEnabled, _ := autoMap["subscription_refresh_enabled"].(bool)
	selInterval := clampInt(intVal(autoMap["selection_interval_seconds"], 1800), 300, 86400)
	subInterval := clampInt(intVal(autoMap["subscription_refresh_interval_seconds"], 43200), 3600, 604800)
	auto := PolicySummaryAutomation{
		Enabled:                            autoEnabled,
		SelectionIntervalSeconds:           selInterval,
		SubscriptionRefreshEnabled:         subRefreshEnabled,
		SubscriptionRefreshIntervalSeconds: subInterval,
	}
	if ap, ok := status["automation_paused"].(bool); ok {
		auto.AutomationPaused = &ap
	}

	providers := make([]PolicySummaryProvider, 0)
	for _, p := range sliceOfMaps(cfgSnap["providers"]) {
		if len(providers) >= 32 {
			break
		}
		id := str(p["id"])
		sec := firstNonEmpty(str(p["section"]), id)
		if !ValidIdentifier(id) || !ValidLocalSourceID(sec) {
			continue
		}
		role := "primary"
		if str(p["role"]) == "reserve" {
			role = "reserve"
		}
		billing := "subscription"
		if str(p["billing"]) == "buyout" {
			billing = "buyout"
		}
		en, _ := p["enabled"].(bool)
		providers = append(providers, PolicySummaryProvider{
			ID:          id,
			Section:     sec,
			DisplayName: SanitizeDisplayText(str(p["display_name"]), 120),
			Enabled:     en,
			Role:        role,
			Billing:     billing,
		})
	}

	egresses := make([]PolicySummaryEgress, 0)
	for _, e := range sliceOfMaps(cfgSnap["egresses"]) {
		if len(egresses) >= 64 {
			break
		}
		id := str(e["id"])
		if !ValidIdentifier(id) {
			continue
		}
		dname := SanitizeDisplayText(firstNonEmpty(str(e["display_name"]), id), 80)
		if dname == "" {
			continue
		}
		mode := "automatic"
		if str(e["mode"]) == "manual" {
			mode = "manual"
		}
		en, _ := e["enabled"].(bool)
		regIDs := egressSelectable[id]
		if regIDs == nil {
			regIDs = []string{}
		}
		row := PolicySummaryEgress{
			ID:          id,
			DisplayName: dname,
			Enabled:     en,
			Mode:        mode,
			RegionIDs:   regIDs,
			AllowRegions: filterIdentifiers(
				sliceOfStrings(e["allow_regions"]), 64,
			),
			ExcludeRegions: filterIdentifiers(
				sliceOfStrings(e["exclude_regions"]), 64,
			),
		}
		fallback := str(e["fallback_egress"])
		if ref, ok := e["fallback_egress"].(*string); ok && ref != nil {
			fallback = *ref
		}
		if ValidIdentifier(fallback) {
			row.FallbackEgress = fallback
		}
		egresses = append(egresses, row)
	}

	services := make([]PolicySummaryService, 0)
	for _, s := range sliceOfMaps(status["services"]) {
		if len(services) >= 64 {
			break
		}
		id := str(s["id"])
		if !ValidIdentifier(id) {
			continue
		}
		row := PolicySummaryService{
			ID:          id,
			DisplayName: SanitizeDisplayText(str(s["display_name"]), 120),
			ProbeIDs:    filterIdentifiers(sliceOfStrings(s["probe_ids"]), 16),
		}
		if bg := str(s["business_group"]); ValidIdentifier(bg) {
			row.BusinessGroup = bg
		}
		if eid := str(s["egress_id"]); ValidIdentifier(eid) {
			row.EgressID = eid
		}
		if ruid := str(s["route_unit_id"]); ValidRouteUnitID(ruid) {
			row.RouteUnitID = ruid
		}
		services = append(services, row)
	}

	bgs := make([]PolicySummaryBusinessGroup, 0)
	for _, bg := range sliceOfMaps(status["business_groups"]) {
		if len(bgs) >= 32 {
			break
		}
		id := str(bg["id"])
		if !ValidIdentifier(id) {
			continue
		}
		dname := SanitizeDisplayText(firstNonEmpty(str(bg["display_name"]), id), 120)
		if dname == "" {
			continue
		}
		sids := filterIdentifiers(sliceOfStrings(bg["service_ids"]), 64)
		if sids == nil {
			sids = []string{}
		}
		row := PolicySummaryBusinessGroup{
			ID:          id,
			DisplayName: dname,
			ServiceIDs:  sids,
		}
		if order, ok := nonNegInt(bg["display_order"]); ok {
			row.DisplayOrder = &order
		}
		bgs = append(bgs, row)
	}

	rules := make([]PolicySummaryRoutingRule, 0)
	routingRules := sliceOfMaps(cfgSnap["routing_rules"])
	if typed, ok := cfgSnap["routing_rules"].([]policy.RoutingRule); ok {
		for _, rule := range typed {
			routingRules = append(routingRules, map[string]any{
				"kind": rule.Kind, "value": rule.Value, "target": rule.Target, "egress": rule.Egress,
			})
		}
	}
	for _, r := range routingRules {
		if len(rules) >= 256 {
			break
		}
		kind := str(r["kind"])
		if kind != "domain_suffix" && kind != "ip_cidr" {
			continue
		}
		val := SanitizeDisplayText(str(r["value"]), 253)
		if val == "" || hasControlOrSpace(val) {
			continue
		}
		if str(r["target"]) == "direct" {
			rules = append(rules, PolicySummaryRoutingRule{Kind: kind, Value: val, Target: "direct"})
			continue
		}
		if eg := str(r["egress"]); ValidIdentifier(eg) {
			rules = append(rules, PolicySummaryRoutingRule{Kind: kind, Value: val, Egress: eg})
		}
	}

	summary := &PolicySummary{
		Revision:         rev,
		Providers:        providers,
		Egresses:         egresses,
		Services:         services,
		BusinessGroups:   bgs,
		ServiceOverrides: projectServiceOverrides(cfgSnap["service_overrides"]),
		CustomServices:   projectCustomServices(cfgSnap["custom_services"]),
		RoutingRules:     rules,
		Automation:       auto,
	}
	if safety, ok := cfgSnap["safety"].(map[string]any); ok {
		blockQUIC, _ := safety["block_proxy_quic"].(bool)
		tailscaleBypass, explicit := safety["tailscale_bypass"].(bool)
		directCDNVal := true
		if dc, dcExplicit := safety["direct_cdn_opt"].(bool); dcExplicit {
			directCDNVal = dc
		}
		fps := &FleetPolicySafety{
			BlockProxyQUIC:  blockQUIC,
			TailscaleBypass: !explicit || tailscaleBypass,
			DirectCDNOpt:    &directCDNVal,
		}
		if pin := str(safety["rule_bundle_pin"]); ValidBundleVersion(pin) {
			fps.RuleBundlePin = &pin
		}
		summary.Safety = fps
	}
	summary.ServiceProbes = projectFleetProbes(cfgSnap["service_probes"])
	return summary
}

var fleetProbeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func projectFleetProbes(raw any) []FleetPolicyProbe {
	probes, ok := raw.([]policy.ServiceProbe)
	if !ok {
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &probes) != nil {
			return nil
		}
	}
	var result []FleetPolicyProbe
	for _, probe := range probes {
		if !fleetProbeID.MatchString(probe.ID) || !ValidIdentifier(probe.Service) ||
			(probe.URL != "" && !ValidHTTPSURL(probe.URL, false)) {
			continue
		}
		result = append(result, FleetPolicyProbe{
			ID: probe.ID, Label: SanitizeDisplayText(probe.Label, 120), Service: probe.Service,
			Enabled: probe.Enabled == nil || *probe.Enabled, Mode: probe.Mode, Kind: probe.Kind,
			TimeoutMS: probe.TimeoutMS, URL: probe.URL, Method: probe.Method,
			ExpectedStatus: probe.ExpectedStatus, ExpectedBodyContains: probe.ExpectedBodyContains,
			RejectBodyContains: probe.RejectBodyContains, Host: probe.Host, Port: probe.Port,
			SNI: probe.SNI, VerifyCert: probe.VerifyCert,
		})
	}
	return result
}

func sanitizeQualification(raw any) *HeartbeatQualification {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	st := str(m["state"])
	if !validQualStates[st] {
		return nil
	}
	q := &HeartbeatQualification{
		State:    st,
		ProbeIDs: filterIdentifiers(sliceOfStrings(m["probe_ids"]), 16),
	}
	if sa, ok := nonNegInt64Val(m["sampled_at"]); ok {
		q.SampledAt = sa
	} else if s := SanitizeDisplayText(str(m["sampled_at"]), 64); s != "" {
		q.SampledAt = s
	}
	return q
}

func sanitizeReceipts(items []CommandReceipt) []CommandReceipt {
	var out []CommandReceipt
	for _, r := range items {
		if len(out) >= 32 {
			break
		}
		if !ValidCommandID(r.ID) || !validCmdKinds[r.Kind] {
			continue
		}
		fin := SanitizeDisplayText(r.FinishedAt, 64)
		if fin == "" {
			continue
		}
		entry := CommandReceipt{
			ID:         r.ID,
			Kind:       r.Kind,
			OK:         r.OK,
			Error:      SanitizeDisplayText(r.Error, 120),
			Detail:     r.Detail,
			FinishedAt: fin,
		}
		out = append(out, entry)
	}
	return out
}

func nodeHash(token, leaf string) string {
	sum := sha256.Sum256([]byte(token + ":" + leaf))
	return "node-" + hex.EncodeToString(sum[:])[:12]
}

func boundedRTT(primary, fallback any) (int, bool) {
	if v, ok := nonNegInt(primary); ok && v <= 600000 {
		return v, true
	}
	if v, ok := nonNegInt(fallback); ok && v <= 600000 {
		return v, true
	}
	return 0, false
}

func filterIdentifiers(xs []string, limit int) []string {
	var out []string
	for _, x := range xs {
		if len(out) >= limit {
			break
		}
		if ValidIdentifier(x) {
			out = append(out, x)
		}
	}
	return out
}

func filterRouteUnitIDs(xs []string, limit int) []string {
	var out []string
	for _, x := range xs {
		if len(out) >= limit {
			break
		}
		if ValidRouteUnitID(x) {
			out = append(out, x)
		}
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func intVal(v any, fallback int) int {
	if n, ok := nonNegInt(v); ok && n > 0 {
		return n
	}
	return fallback
}

func clampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func nonNegInt(v any) (int, bool) {
	if n, ok := nonNegInt64Val(v); ok {
		return int(n), true
	}
	return 0, false
}

func nonNegInt64Val(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), x >= 0
	case int64:
		return x, x >= 0
	case float64:
		return int64(x), x >= 0
	default:
		return 0, false
	}
}

func extractQuotaBytes(raw any) (*int64, *int64) {
	if raw == nil {
		return nil, nil
	}
	var remOut, totOut *int64
	copyNonNeg := func(remPtr, totPtr *int64) {
		if remPtr != nil && *remPtr >= 0 {
			v := *remPtr
			remOut = &v
		}
		if totPtr != nil && *totPtr >= 0 {
			v := *totPtr
			totOut = &v
		}
	}
	switch q := raw.(type) {
	case map[string]any:
		if rem, ok := nonNegInt64Val(q["remaining_bytes"]); ok {
			remOut = &rem
		}
		if tot, ok := nonNegInt64Val(q["total_bytes"]); ok {
			totOut = &tot
		}
	case subscriptions.Quota:
		copyNonNeg(q.RemainingBytes, q.TotalBytes)
	case *subscriptions.Quota:
		if q != nil {
			copyNonNeg(q.RemainingBytes, q.TotalBytes)
		}
	case policy.Quota:
		copyNonNeg(q.RemainingBytes, q.TotalBytes)
	case *policy.Quota:
		if q != nil {
			copyNonNeg(q.RemainingBytes, q.TotalBytes)
		}
	}
	return remOut, totOut
}

func sliceOfStrings(v any) []string {
	switch xs := v.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func sliceOfMaps(v any) []map[string]any {
	switch xs := v.(type) {
	case []map[string]any:
		return xs
	case []any:
		out := make([]map[string]any, 0, len(xs))
		for _, item := range xs {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func projectServiceOverrides(raw any) map[string]policy.ServiceOverride {
	if raw == nil {
		return nil
	}
	src, ok := raw.(map[string]policy.ServiceOverride)
	if !ok {
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &src) != nil {
			return nil
		}
	}
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]policy.ServiceOverride, len(src))
	for _, sid := range policy.SortedIDs(src) {
		if !ValidIdentifier(sid) {
			continue
		}
		ov := src[sid]
		clean := policy.ServiceOverride{}
		if ov.BaseTrunk == "direct" || ov.BaseTrunk == "overseas" {
			clean.BaseTrunk = ov.BaseTrunk
		}
		if ov.Target == "direct" {
			clean.Target = "direct"
			if ov.DirectMode == "plain" || ov.DirectMode == "smart" {
				clean.DirectMode = ov.DirectMode
			}
		} else if ValidIdentifier(ov.Egress) {
			clean.Egress = ov.Egress
		}
		if ov.Temporary && ov.ExpiresAt != nil {
			clean.Temporary = true
			clean.ExpiresAt = ov.ExpiresAt
		}
		if len(ov.ExtraRules) > 0 {
			clean.ExtraRules = append([]policy.RoutingRule(nil), ov.ExtraRules...)
		}
		if clean.Target != "" || clean.Egress != "" || clean.DirectMode != "" || clean.BaseTrunk != "" || len(clean.ExtraRules) > 0 {
			out[sid] = clean
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func projectCustomServices(raw any) []policy.CustomService {
	if raw == nil {
		return nil
	}
	src, ok := raw.([]policy.CustomService)
	if !ok {
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &src) != nil {
			return nil
		}
	}
	if len(src) == 0 {
		return nil
	}
	out := make([]policy.CustomService, 0, len(src))
	for _, cs := range src {
		if len(out) >= 64 || !ValidIdentifier(cs.ID) {
			continue
		}
		if cs.BaseTrunk != "direct" && cs.BaseTrunk != "overseas" {
			continue
		}
		dname := SanitizeDisplayText(cs.DisplayName, 80)
		if dname == "" || len(cs.Rules) == 0 {
			continue
		}
		out = append(out, policy.CustomService{
			ID:          cs.ID,
			DisplayName: dname,
			BaseTrunk:   cs.BaseTrunk,
			Rules:       append([]policy.RoutingRule(nil), cs.Rules...),
		})
	}
	return out
}

func projectServiceCards(raw any, providerNames, regionNames map[string]string, token string) []HeartbeatServiceCard {
	items := sliceOfMaps(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]HeartbeatServiceCard, 0, len(items))
	for _, item := range items {
		if len(out) >= 128 {
			break
		}
		id := str(item["id"])
		if !ValidIdentifier(id) {
			continue
		}
		preset := str(item["preset_trunk"])
		if preset != "direct" && preset != "overseas" {
			preset = "overseas"
		}
		base := str(item["base_trunk"])
		if base != "direct" && base != "overseas" {
			base = preset
		}
		act := str(item["activation"])
		if act != "follow_trunk" && act != "temporary" && act != "permanent" {
			act = "follow_trunk"
		}
		tm := str(item["target_mode"])
		if tm != "follow_trunk" && tm != "auto" && tm != "region" && tm != "direct" {
			tm = "follow_trunk"
		}
		isCustom, _ := item["is_custom"].(bool)
		trunkCustom, _ := item["trunk_customized"].(bool)
		temp, _ := item["temporary"].(bool)
		card := HeartbeatServiceCard{
			ID:                id,
			DisplayName:       SanitizeDisplayText(firstNonEmpty(str(item["display_name"]), id), 120),
			IsCustom:          isCustom,
			PresetTrunk:       preset,
			BaseTrunk:         base,
			TrunkCustomized:   trunkCustom,
			Activation:        act,
			Temporary:         temp,
			TargetMode:        tm,
			SelectableRegions: filterIdentifiers(sliceOfStrings(item["selectable_regions"]), 64),
			Qualification:     sanitizeQualification(item["qualification"]),
		}
		if exp, ok := nonNegInt64Val(item["expires_at"]); ok && exp > 0 {
			card.ExpiresAt = &exp
		}
		if rem, ok := nonNegInt64Val(item["remaining_seconds"]); ok {
			card.RemainingSeconds = &rem
		}
		if eid := str(item["egress_id"]); ValidIdentifier(eid) {
			card.EgressID = eid
		}
		if ceid := str(item["card_egress_id"]); ValidIdentifier(ceid) {
			card.CardEgressID = ceid
		}
		if seid := str(item["shared_egress_id"]); ValidIdentifier(seid) {
			card.SharedEgressID = seid
		}
		if mrid := str(item["manual_region_id"]); ValidIdentifier(mrid) {
			card.ManualRegionID = mrid
		}
		if st := str(item["state"]); validRouteState[st] {
			card.State = st
		}
		if dp := str(item["data_path"]); validDataPath[dp] {
			card.DataPath = dp
		}
		if selEg := str(item["selected_egress_id"]); ValidIdentifier(selEg) {
			card.SelectedEgressID = selEg
		}
		if pid := str(item["provider_id"]); ValidIdentifier(pid) {
			card.ProviderID = pid
			card.ProviderName = providerNames[pid]
		}
		if rid := str(item["region_id"]); ValidIdentifier(rid) {
			card.RegionID = rid
			card.RegionName = regionNames[rid]
		}
		if leaf := SanitizeDisplayText(str(item["selected_leaf"]), 120); leaf != "" {
			card.NodeName = leaf
			card.NodeID = nodeHash(token, leaf)
		}
		if ms, ok := boundedRTT(item["delay_ms"], item["rtt_ms"]); ok {
			card.RTTMS = &ms
		}
		out = append(out, card)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
