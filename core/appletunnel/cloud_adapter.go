package appletunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

// SynthesizeRequest configures automatic schema-v3 policy synthesis from cached
// provider YAML files inside AppGroupDir/subscriptions.
type SynthesizeRequest struct {
	ProviderRoles   map[string]string `json:"provider_roles,omitempty"`
	ProviderBilling map[string]string `json:"provider_billing,omitempty"`
	AllowedIDs      []string          `json:"allowed_ids,omitempty"`
	Authoritative   bool              `json:"authoritative,omitempty"`
}

type appleCloudAdapter struct {
	e *Engine
}

var (
	_ sitesync.DeviceAdapter       = (*appleCloudAdapter)(nil)
	_ sitesync.ServiceCardAdapter  = (*appleCloudAdapter)(nil)
	_ sitesync.RuleBundleAdapter   = (*appleCloudAdapter)(nil)
	_ sitesync.TrustedSSIDsAdapter = (*appleCloudAdapter)(nil)
)

func (e *Engine) projectionOptions() api.ProjectionOptions {
	metrics := e.RuntimeMetrics()
	e.mu.Lock()
	hasManifest := e.manifest != nil
	e.mu.Unlock()
	active := !metrics.Bypassed
	running := !metrics.Bypassed && hasManifest
	return api.ProjectionOptions{
		BackendID:     "apple-packet-tunnel",
		BackendName:   "Apple PacketTunnel Embedded Mihomo",
		OperatingMode: "netfleet",
		Active:        &active,
		RuleRefresh:   true,
		RuntimeExtras: map[string]any{
			"controller_available":  true,
			"netfleet_present":      true,
			"mihomo_running":        running,
			"runtime_ok":            running,
			"tun_active":            metrics.TUN.Active,
			"tun_mode":              metrics.TUN.Mode,
			"tun_device":            metrics.TUN.Device,
			"tun_error":             metrics.TUN.Error,
			"profile_kind":          metrics.ProfileKind,
			"soft_heap_limit_bytes": metrics.SoftHeapLimitBytes,
			"bypassed":              metrics.Bypassed,
			"network_type":          metrics.NetworkType,
			"ssid":                  metrics.SSID,
		},
	}
}

func (e *Engine) handleSynthesizeHTTP(body []byte) (int, []byte) {
	var req SynthesizeRequest
	if len(bytesTrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			raw, _ := json.Marshal(api.Envelope{OK: false, Error: "invalid_synthesize_request: " + err.Error()})
			return http.StatusBadRequest, raw
		}
	}
	_, rev, err := e.SynthesizeFromSubscriptions(context.Background(), req)
	if err != nil {
		raw, _ := json.Marshal(api.Envelope{OK: false, Error: err.Error()})
		return http.StatusBadRequest, raw
	}
	snap := e.apiSrv.BuildStatusSnapshot(e.projectionOptions())
	raw, _ := json.Marshal(api.Envelope{
		OK:       true,
		Revision: &rev,
		Result:   snap,
	})
	return http.StatusOK, raw
}

// SynthesizeFromSubscriptions scans tracked subscriptions and cached App Group
// provider YAML files, discovers regions via policy.DefaultRegionTemplates,
// preserves existing ServiceOverrides and CustomServices, persists policy.json,
// and hot-applies the compiled config to the embedded Dataplane.
func (e *Engine) SynthesizeFromSubscriptions(ctx context.Context, req SynthesizeRequest) (policy.PolicyDocumentV3, string, error) {
	_ = e.subs.Load()

	var existingPtr *policy.PolicyDocumentV3
	if cur, _, err := e.store.Read(); err == nil && cur.SchemaVersion == 3 {
		cp := cur
		existingPtr = &cp
	}

	allowedSet := make(map[string]bool, len(req.AllowedIDs))
	for _, id := range req.AllowedIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			allowedSet[clean] = true
		}
	}

	subsDir := filepath.Join(e.cfg.AppGroupDir, "subscriptions")
	tracked := e.subs.List()
	subByID := make(map[string]subscriptions.Source, len(tracked))
	candidateIDs := make([]string, 0, len(tracked)+4)
	seenID := map[string]bool{}

	for _, src := range tracked {
		id := firstNonEmpty(src.Section, src.ID)
		if id == "" || !src.Enabled {
			continue
		}
		if len(allowedSet) > 0 && !allowedSet[id] && !allowedSet[src.ID] {
			continue
		}
		subByID[id] = src
		if !seenID[id] {
			seenID[id] = true
			candidateIDs = append(candidateIDs, id)
		}
	}

	if entries, err := os.ReadDir(subsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".yaml") {
				continue
			}
			sec := strings.TrimSuffix(ent.Name(), filepath.Ext(ent.Name()))
			if sec == "" || seenID[sec] {
				continue
			}
			if len(allowedSet) > 0 && !allowedSet[sec] {
				continue
			}
			seenID[sec] = true
			candidateIDs = append(candidateIDs, sec)
		}
	}

	// Exclude synthetic bootstrap.yaml placeholder once real provider YAMLs exist.
	if len(candidateIDs) > 1 {
		filtered := make([]string, 0, len(candidateIDs))
		for _, id := range candidateIDs {
			if id == "bootstrap" {
				if _, explicitlyAllowed := allowedSet["bootstrap"]; !explicitlyAllowed {
					continue
				}
			}
			filtered = append(filtered, id)
		}
		if len(filtered) > 0 {
			candidateIDs = filtered
		}
	}
	sort.Strings(candidateIDs)

	inputs := make([]policy.DiscoverInput, 0, len(candidateIDs))
	totalValidNodes := 0
	for _, id := range candidateIDs {
		src, hasSrc := subByID[id]
		subPath := filepath.Join(subsDir, id+".yaml")
		if hasSrc && strings.TrimSpace(src.CachePath) != "" {
			if _, err := os.Stat(src.CachePath); err == nil {
				subPath = src.CachePath
			}
		}
		parsed, err := compiler.ParseSubscriptionFile(subPath, id, id)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(parsed.Nodes))
		for _, n := range parsed.Nodes {
			names = append(names, n.Name)
		}
		totalValidNodes += len(names)
		if hasSrc && src.NodeCount != len(parsed.Nodes) {
			src.NodeCount = len(parsed.Nodes)
			if src.CachePath == "" {
				src.CachePath = subPath
			}
			_ = e.subs.Upsert(src)
		}

		var quotaPtr *policy.Quota
		if hasSrc && (src.Quota.State != "" || src.Quota.TotalBytes != nil || src.Quota.RemainingBytes != nil) {
			q := convertSubscriptionQuota(src.Quota)
			quotaPtr = &q
		}

		role := strings.TrimSpace(req.ProviderRoles[id])
		if role != "primary" && role != "reserve" {
			role = ""
		}
		billing := strings.TrimSpace(req.ProviderBilling[id])
		if billing != "subscription" && billing != "buyout" {
			billing = ""
		}

		inputs = append(inputs, policy.DiscoverInput{
			ID:        id,
			Section:   id,
			Role:      role,
			Billing:   billing,
			Quota:     quotaPtr,
			NodeNames: names,
		})
	}

	if len(inputs) == 0 || totalValidNodes == 0 {
		return policy.PolicyDocumentV3{}, "", errors.New("no_valid_subscription_nodes")
	}

	var defaultProbes []policy.ServiceProbe
	doc, _, err := policy.SynthesizePolicy("apple", "file:Original.json", inputs, existingPtr, defaultProbes)
	if err != nil {
		return policy.PolicyDocumentV3{}, "", err
	}
	doc.Main.Target = "apple"
	doc.Main.Enabled = true

	// Apply explicit role/billing overrides even when existing policy had prior roles.
	for id, role := range req.ProviderRoles {
		if pr, ok := doc.Providers[id]; ok && (role == "primary" || role == "reserve") {
			pr.Role = role
			doc.Providers[id] = pr
		}
	}
	for id, billing := range req.ProviderBilling {
		if pr, ok := doc.Providers[id]; ok && (billing == "subscription" || billing == "buyout") {
			pr.Billing = billing
			doc.Providers[id] = pr
		}
	}

	hasPrimary := false
	for _, pr := range doc.Providers {
		if pr.Enabled && pr.Role == "primary" {
			hasPrimary = true
			break
		}
	}
	if !hasPrimary {
		inputNodes := make(map[string]int, len(inputs))
		for _, in := range inputs {
			inputNodes[in.ID] = len(in.NodeNames)
		}
		promoted := ""
		for _, pid := range policy.SortedIDs(doc.Providers) {
			pr := doc.Providers[pid]
			if pr.Enabled && inputNodes[pid] > 0 {
				pr.Role = "primary"
				doc.Providers[pid] = pr
				promoted = pid
				break
			}
		}
		if promoted == "" {
			for _, pid := range policy.SortedIDs(doc.Providers) {
				pr := doc.Providers[pid]
				if pr.Enabled {
					pr.Role = "primary"
					doc.Providers[pid] = pr
					break
				}
			}
		}
	}

	// Sanitize any stale manual_region on egresses if the region is no longer present.
	for eid, eg := range doc.Egresses {
		if eg.ManualRegion != "" {
			if _, ok := doc.Regions[eg.ManualRegion]; !ok {
				eg.ManualRegion = ""
				if eg.Mode == "manual" {
					eg.Mode = "automatic"
				}
				doc.Egresses[eid] = eg
			}
		}
	}

	var baseServices []policy.Service
	if e.base != nil {
		baseServices = e.base.Services
	}
	if len(baseServices) > 0 {
		if verr := doc.ValidateWithServices(baseServices); verr != nil {
			return policy.PolicyDocumentV3{}, "", verr
		}
	} else if verr := doc.Validate(); verr != nil {
		return policy.PolicyDocumentV3{}, "", verr
	}

	rev, err := e.store.Write(doc, "")
	if err != nil {
		return policy.PolicyDocumentV3{}, "", err
	}
	e.apiSrv.SetPolicyState(doc, rev)
	if e.base != nil {
		if _, cerr := e.compileAndApply(ctx, doc); cerr != nil {
			return policy.PolicyDocumentV3{}, "", cerr
		}
		if !e.isBypassed() {
			_, _ = e.ProbeAndSelect(ctx, "")
		}
		e.persistStatusSnapshot()
	}
	e.apiSrv.EmitEvent("policy.synthesized", "已根据订阅节点自动合成策略与地区分流拓扑", map[string]any{
		"providers": len(doc.Providers),
		"regions":   len(doc.Regions),
	})
	return doc, rev, nil
}

func (a *appleCloudAdapter) StatusSnapshot(_ context.Context) map[string]any {
	return a.e.apiSrv.BuildStatusSnapshot(a.e.projectionOptions())
}

func (a *appleCloudAdapter) ConfigSnapshot(_ context.Context) map[string]any {
	return a.e.apiSrv.BuildDeviceConfigSnapshot(a.e.projectionOptions())
}

func (a *appleCloudAdapter) ListSubscriptions() []subscriptions.Source {
	_ = a.e.subs.Load()
	return a.e.subs.List()
}

func (a *appleCloudAdapter) TrafficTotals(_ context.Context) (*reconciler.TrafficTotals, error) {
	tr := a.e.RuntimeMetrics().Traffic
	return &reconciler.TrafficTotals{
		UploadBytes:   tr.UploadTotalBytes,
		DownloadBytes: tr.DownloadTotalBytes,
	}, nil
}

func (a *appleCloudAdapter) RecentEvents() []sitesync.EventRecord {
	snap := a.e.apiSrv.EventsSnapshotData()
	out := make([]sitesync.EventRecord, 0, len(snap.Events))
	for _, ev := range snap.Events {
		ok := !strings.Contains(ev.Kind, "fail") && !strings.Contains(ev.Kind, "error")
		out = append(out, sitesync.EventRecord{Action: ev.Kind, OK: &ok, Detail: ev.Detail})
	}
	return out
}

func (a *appleCloudAdapter) SyncSubscriptions(ctx context.Context, sources []sitesync.CloudSubscription, authoritative bool) error {
	_ = a.e.subs.Load()
	prevSubs := append([]subscriptions.Source(nil), a.e.subs.List()...)
	prevByID := make(map[string]subscriptions.Source, len(prevSubs))
	for _, s := range prevSubs {
		prevByID[s.ID] = s
	}
	prevPol, prevRev, prevPolErr := a.e.store.Read()

	rollback := func() {
		for _, cur := range a.e.subs.List() {
			if _, existed := prevByID[cur.ID]; !existed {
				_ = a.e.subs.Delete(cur.ID)
			}
		}
		for _, s := range prevSubs {
			_ = a.e.subs.Upsert(s)
		}
		if prevPolErr == nil {
			if rev, werr := a.e.store.Write(prevPol, ""); werr == nil {
				a.e.apiSrv.SetPolicyState(prevPol, rev)
			} else if prevRev != "" {
				a.e.apiSrv.SetPolicyState(prevPol, prevRev)
			}
		}
	}

	subsDir := filepath.Join(a.e.cfg.AppGroupDir, "subscriptions")
	refreshIDs := make([]string, 0, len(sources))
	allowedIDs := make([]string, 0, len(sources))
	roleMap := make(map[string]string, len(sources))

	for _, cs := range sources {
		sec := firstNonEmpty(cs.Section, cs.ID)
		if sec == "" {
			continue
		}
		allowedIDs = append(allowedIDs, sec)
		if cs.Role == "primary" || cs.Role == "reserve" {
			roleMap[sec] = cs.Role
		}
		cur, hadCur := prevByID[sec]
		cachePath := filepath.Join(subsDir, sec+".yaml")
		nextSrc := subscriptions.Source{
			ID:        sec,
			Section:   sec,
			Name:      firstNonEmpty(cs.Name, sec),
			Alias:     cs.Alias,
			URL:       cs.URL,
			UserAgent: firstNonEmpty(cs.UserAgent, "clash.meta"),
			InfoURL:   cs.InfoURL,
			Enabled:   true,
			Imported:  true,
			CachePath: cachePath,
			Quota:     cur.Quota,
		}
		if cs.QuotaResetDay != nil {
			rd := *cs.QuotaResetDay
			nextSrc.Quota.ResetDay = &rd
			nextSrc.Quota.ResetDaySource = "manual"
		}
		if cur.URL == cs.URL && cur.CachePath != "" {
			nextSrc.Digest = cur.Digest
		}
		if _, serr := os.Stat(cachePath); !hadCur || cur.URL != cs.URL || serr != nil {
			refreshIDs = append(refreshIDs, sec)
		}
		if err := a.e.subs.Upsert(nextSrc); err != nil {
			rollback()
			return err
		}
	}

	synthAllowedIDs := append([]string(nil), allowedIDs...)
	if len(refreshIDs) > 0 {
		results, rerr := a.e.subs.Refresh(ctx, refreshIDs, true)
		if rerr != nil {
			rollback()
			return rerr
		}
		var firstErr string
		for _, res := range results {
			if res.Error != "" && firstErr == "" {
				firstErr = res.Error
			}
		}
		usable := 0
		usableIDs := make([]string, 0, len(allowedIDs))
		for _, sec := range allowedIDs {
			cachePath := filepath.Join(subsDir, sec+".yaml")
			if _, statErr := os.Stat(cachePath); statErr == nil {
				usable++
				usableIDs = append(usableIDs, sec)
			}
		}
		if usable == 0 && len(allowedIDs) > 0 {
			rollback()
			return errors.New("subscription_refresh_failed: " + firstNonEmpty(firstErr, "no_usable_subscription_cache"))
		}
		if usable < len(allowedIDs) && firstErr != "" {
			a.e.apiSrv.EmitEvent("cloud.subscription_partial_refresh_failed", "部分订阅刷新失败，已继续使用可用订阅", map[string]any{"error": firstErr})
		}
		synthAllowedIDs = usableIDs
	}

	if authoritative {
		allowedSet := make(map[string]bool, len(allowedIDs))
		for _, id := range allowedIDs {
			allowedSet[id] = true
		}
		for _, existing := range a.e.subs.List() {
			sec := firstNonEmpty(existing.Section, existing.ID)
			if !allowedSet[sec] && existing.Enabled {
				existing.Enabled = false
				_ = a.e.subs.Upsert(existing)
			}
		}
	}

	if len(synthAllowedIDs) > 0 {
		synthReq := SynthesizeRequest{
			ProviderRoles: roleMap,
			Authoritative: authoritative,
		}
		if authoritative {
			synthReq.AllowedIDs = synthAllowedIDs
		}
		if _, _, serr := a.e.SynthesizeFromSubscriptions(ctx, synthReq); serr != nil {
			rollback()
			return serr
		}
	}

	a.e.apiSrv.EmitEvent("cloud.subscriptions_synced", "已从 OPL Cloud 同步授权订阅", nil)
	return nil
}

func (a *appleCloudAdapter) SelectExit(_ context.Context, egressID, mode, regionID string) error {
	switch mode {
	case "automatic":
		return a.dispatchInternal(http.MethodPost, "/v1/egresses/"+egressID+"/auto", map[string]any{"reconnect": true})
	case "region":
		return a.dispatchInternal(http.MethodPost, "/v1/egresses/"+egressID+"/select", map[string]any{
			"region":    regionID,
			"reconnect": true,
		})
	default:
		return errors.New("invalid_exit_selection")
	}
}

func (a *appleCloudAdapter) SetServiceCard(_ context.Context, id string, mut policy.ServiceCardMutation) error {
	return a.dispatchInternal(http.MethodPost, "/v1/service-cards/"+id, mut)
}

func (a *appleCloudAdapter) ApplyCloudPolicy(ctx context.Context, patch sitesync.CloudPolicyPatch) error {
	cur, curRev, err := a.e.store.Read()
	if err != nil {
		return errors.New("config_read_failed")
	}
	next := cur

	if len(patch.ProviderRoles) > 0 {
		nextProviders := make(map[string]policy.Provider, len(cur.Providers))
		for pid, pr := range cur.Providers {
			role := patch.ProviderRoles[pid]
			if role == "" {
				role = patch.ProviderRoles[pr.Section]
			}
			if role == "primary" || role == "reserve" {
				pr.Role = role
			}
			nextProviders[pid] = pr
		}
		next.Providers = nextProviders
	}
	if patch.RoutingRules != nil {
		next.RoutingRules = patch.RoutingRules
	}
	if patch.Automation != nil {
		auto := cur.Automation
		if v, ok := patch.Automation["enabled"].(bool); ok {
			auto.Enabled = v
		}
		if v, ok := parseJSONInt(patch.Automation["selection_interval_seconds"]); ok {
			auto.SelectionIntervalSeconds = v
		}
		if v, ok := patch.Automation["subscription_refresh_enabled"].(bool); ok {
			auto.SubscriptionRefreshEnabled = v
		}
		if v, ok := parseJSONInt(patch.Automation["subscription_refresh_interval_seconds"]); ok {
			auto.SubscriptionRefreshIntervalSeconds = v
		}
		next.Automation = auto
	}

	if err := a.validateAndApplyPolicy(ctx, cur, curRev, next); err != nil {
		return err
	}
	a.e.apiSrv.EmitEvent("cloud.policy_applied", "已应用来自 OPL Cloud 的策略变更", nil)
	return nil
}

func (a *appleCloudAdapter) ApplyFleetPolicy(ctx context.Context, fp sitesync.FleetPolicy) error {
	cur, curRev, err := a.e.store.Read()
	if err != nil {
		return fmt.Errorf("read current policy: %w", err)
	}
	next := cur
	next.Egresses = make(map[string]policy.Egress, len(fp.Egresses))
	for id, incoming := range fp.Egresses {
		eg := cur.Egresses[id]
		eg.DisplayName = incoming.DisplayName
		eg.DisplayOrder = 0
		if incoming.DisplayOrder != nil {
			eg.DisplayOrder = *incoming.DisplayOrder
		}
		eg.Enabled = incoming.Enabled
		eg.Mode = incoming.Mode
		eg.FallbackEgress = incoming.FallbackEgress
		var scope policy.Scope
		var regions policy.ScopeFilter
		if eg.Scope != nil {
			scope = *eg.Scope
			if scope.Regions != nil {
				regions = *scope.Regions
			}
		}
		regions.Allow = incoming.AllowRegions
		regions.Exclude = incoming.ExcludeRegions
		scope.Regions = &regions
		eg.Scope = &scope
		if !eg.Enabled || !regions.Allows(eg.ManualRegion, true) {
			eg.ManualRegion = ""
		}
		next.Egresses[id] = eg
	}

	next.ServiceProbes = make([]policy.ServiceProbe, 0, len(fp.ServiceProbes))
	for _, sp := range fp.ServiceProbes {
		enabled := sp.Enabled
		next.ServiceProbes = append(next.ServiceProbes, policy.ServiceProbe{
			ID:                   sp.ID,
			Label:                sp.Label,
			Service:              sp.Service,
			Enabled:              &enabled,
			Mode:                 sp.Mode,
			Kind:                 sp.Kind,
			TimeoutMS:            sp.TimeoutMS,
			URL:                  sp.URL,
			Method:               sp.Method,
			ExpectedStatus:       sp.ExpectedStatus,
			ExpectedBodyContains: sp.ExpectedBodyContains,
			RejectBodyContains:   sp.RejectBodyContains,
			Host:                 sp.Host,
			Port:                 sp.Port,
			SNI:                  sp.SNI,
			VerifyCert:           sp.VerifyCert,
		})
	}
	next.RoutingRules = append([]policy.RoutingRule{}, fp.RoutingRules...)
	if fp.CustomServices != nil {
		next.CustomServices = append([]policy.CustomService(nil), fp.CustomServices...)
	}
	if fp.ServiceOverrides != nil {
		filtered := make(map[string]policy.ServiceOverride, len(fp.ServiceOverrides))
		for _, sid := range policy.SortedIDs(fp.ServiceOverrides) {
			ov := fp.ServiceOverrides[sid]
			if !sitesync.ValidIdentifier(sid) || policy.IsGuardrailService(sid) {
				continue
			}
			clean := policy.ServiceOverride{}
			if ov.BaseTrunk == "direct" || ov.BaseTrunk == "overseas" {
				clean.BaseTrunk = ov.BaseTrunk
			}
			if len(ov.ExtraRules) > 0 {
				clean.ExtraRules = append([]policy.RoutingRule(nil), ov.ExtraRules...)
			}
			if ov.Target == "direct" || ov.Egress == "direct" {
				clean.Target = "direct"
				if ov.DirectMode == "plain" || ov.DirectMode == "smart" {
					clean.DirectMode = ov.DirectMode
				}
			} else if _, ok := next.Egresses[ov.Egress]; ok {
				clean.Egress = ov.Egress
			}
			if clean.Target != "" || clean.Egress != "" || clean.DirectMode != "" || clean.BaseTrunk != "" || len(clean.ExtraRules) > 0 {
				filtered[sid] = clean
			}
		}
		next.ServiceOverrides = filtered
	}

	// Preserve unexpired local temporary Service Card overrides across FleetPolicy syncs.
	nowUnix := time.Now().Unix()
	for sid, curOv := range cur.ServiceOverrides {
		if !curOv.Temporary || curOv.ExpiresAt == nil || *curOv.ExpiresAt <= nowUnix {
			continue
		}
		mergedOv := next.ServiceOverrides[sid]
		mergedOv.Temporary = true
		mergedOv.ExpiresAt = curOv.ExpiresAt
		mergedOv.Target = curOv.Target
		mergedOv.Egress = curOv.Egress
		if curOv.Egress != "" {
			if curEg, ok := cur.Egresses[curOv.Egress]; ok {
				if curEg.FallbackEgress != nil {
					if _, hasFB := next.Egresses[*curEg.FallbackEgress]; !hasFB || !next.Egresses[*curEg.FallbackEgress].Enabled {
						curEg.FallbackEgress = nil
					}
				}
				next.Egresses[curOv.Egress] = curEg
			}
		}
		if next.ServiceOverrides == nil {
			next.ServiceOverrides = map[string]policy.ServiceOverride{}
		}
		next.ServiceOverrides[sid] = mergedOv
	}

	next.Main.BlockProxyQUIC = fp.Safety.BlockProxyQUIC
	tb := fp.Safety.TailscaleBypass
	next.Main.TailscaleBypass = &tb
	if fp.Safety.DirectCDNOpt != nil {
		dc := *fp.Safety.DirectCDNOpt
		next.Main.DirectCDNOpt = &dc
	}
	if a.e.ruleBundle != nil {
		a.e.ruleBundle.SetPinnedVersion(fp.Safety.RuleBundlePin)
	}
	next.Automation.Enabled = fp.Automation.Enabled
	next.Automation.SelectionIntervalSeconds = fp.Automation.SelectionIntervalSeconds
	next.Automation.SubscriptionRefreshEnabled = fp.Automation.SubscriptionRefreshEnabled
	next.Automation.SubscriptionRefreshIntervalSeconds = fp.Automation.SubscriptionRefreshIntervalSeconds

	if err := a.validateAndApplyPolicy(ctx, cur, curRev, next); err != nil {
		return err
	}
	a.e.apiSrv.EmitEvent("cloud.fleet_policy_applied", "已应用 OPL Cloud 统一舰队策略", map[string]any{"revision": fp.Revision})
	return nil
}

func (a *appleCloudAdapter) ApplySignedRuleBundle(ctx context.Context, rawBundle []byte, sigUsign string, pinnedVersion *string, origin, bearerToken string) error {
	if a.e.ruleBundle == nil {
		return errors.New("rule_bundle_unavailable")
	}
	loaded, err := a.e.ruleBundle.ApplySignedBundle(ctx, rawBundle, sigUsign, "cloud", pinnedVersion, origin, bearerToken)
	if err != nil {
		return err
	}
	baseCopy := loaded.Base
	probesCopy := loaded.Probes

	a.e.mu.Lock()
	a.e.base = &baseCopy
	a.e.probes = &probesCopy
	a.e.mu.Unlock()

	a.e.apiSrv.SetBaseBundle(&baseCopy)
	a.e.apiSrv.SetProbes(&probesCopy)

	if cur, _, rerr := a.e.store.Read(); rerr == nil {
		if _, cerr := a.e.compileAndApply(ctx, cur); cerr != nil {
			return cerr
		}
	}
	a.e.apiSrv.EmitEvent("cloud.rule_bundle_applied", "已热加载签名规则包 "+loaded.Version, map[string]any{"version": loaded.Version})
	return nil
}

func (a *appleCloudAdapter) ApplyTrustedSSIDs(_ context.Context, incoming []string) error {
	type onDemandDisk struct {
		Enabled                        bool     `json:"enabled"`
		TrustedWiFiSSIDs               []string `json:"trustedWiFiSSIDs"`
		ConnectOnUntrustedWiFi         bool     `json:"connectOnUntrustedWiFi"`
		ConnectOnCellular              bool     `json:"connectOnCellular"`
		FallbackConnectOtherInterfaces bool     `json:"fallbackConnectOtherInterfaces"`
	}
	onDemandPath := filepath.Join(a.e.cfg.AppGroupDir, "on-demand.json")
	spec := onDemandDisk{
		Enabled:                        true,
		ConnectOnUntrustedWiFi:         true,
		ConnectOnCellular:              true,
		FallbackConnectOtherInterfaces: true,
	}
	if raw, err := os.ReadFile(onDemandPath); err == nil {
		_ = json.Unmarshal(raw, &spec)
	}
	seen := make(map[string]bool, len(spec.TrustedWiFiSSIDs)+len(incoming))
	merged := make([]string, 0, len(spec.TrustedWiFiSSIDs)+len(incoming))
	for _, raw := range spec.TrustedWiFiSSIDs {
		clean := strings.TrimSpace(raw)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		merged = append(merged, clean)
	}
	prevCount := len(merged)
	for _, raw := range incoming {
		clean := strings.TrimSpace(raw)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		merged = append(merged, clean)
	}
	if len(merged) == prevCount {
		a.e.SetTrustedSSIDs(merged)
		return nil
	}
	spec.TrustedWiFiSSIDs = merged
	if err := policy.AtomicWriteJSON(onDemandPath, spec); err != nil {
		return err
	}
	a.e.SetTrustedSSIDs(merged)
	a.e.apiSrv.EmitEvent("cloud.trusted_ssids_synced", "已从 OPL Cloud 同步可信 Wi-Fi 旁路列表", map[string]any{"count": len(merged)})
	return nil
}

func (a *appleCloudAdapter) RefreshSubscriptions(ctx context.Context) error {
	_ = a.e.subs.Load()
	if _, err := a.e.subs.Refresh(ctx, nil, true); err != nil {
		return err
	}
	_, _, err := a.e.SynthesizeFromSubscriptions(ctx, SynthesizeRequest{})
	return err
}

func (a *appleCloudAdapter) RunSelection(ctx context.Context) error {
	_, err := a.e.ProbeAndSelect(ctx, "")
	return err
}

func (a *appleCloudAdapter) SetMode(_ context.Context, targetMode string) error {
	return a.dispatchInternal(http.MethodPost, "/v1/mode", map[string]any{"mode": targetMode})
}

func (a *appleCloudAdapter) validateAndApplyPolicy(ctx context.Context, backup policy.PolicyDocumentV3, curRev string, next policy.PolicyDocumentV3) error {
	var baseServices []policy.Service
	a.e.mu.Lock()
	if a.e.base != nil {
		baseServices = a.e.base.Services
	}
	hasBase := a.e.base != nil
	a.e.mu.Unlock()

	if len(baseServices) > 0 {
		if err := next.ValidateWithServices(baseServices); err != nil {
			return err
		}
	} else if err := next.Validate(); err != nil {
		return err
	}

	rev, err := a.e.store.Write(next, curRev)
	if err != nil {
		return err
	}
	a.e.apiSrv.SetPolicyState(next, rev)
	if hasBase {
		if _, cerr := a.e.compileAndApply(ctx, next); cerr != nil {
			if restoredRev, rerr := a.e.store.Write(backup, ""); rerr == nil {
				a.e.apiSrv.SetPolicyState(backup, restoredRev)
			}
			return cerr
		}
		if !a.e.isBypassed() {
			_, _ = a.e.ProbeAndSelect(ctx, "")
		}
		a.e.persistStatusSnapshot()
	}
	return nil
}

func (a *appleCloudAdapter) dispatchInternal(method, path string, payload any) error {
	var raw []byte
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	code, resp := a.e.DispatchAPI(method, path, raw)
	if code < 400 {
		return nil
	}
	var env api.Envelope
	if json.Unmarshal(resp, &env) == nil && env.Error != "" {
		return errors.New(env.Error)
	}
	return fmt.Errorf("dispatch %s %s failed (%d)", method, path, code)
}

func convertSubscriptionQuota(sq subscriptions.Quota) policy.Quota {
	var out policy.Quota
	out.State = sq.State
	if sq.RemainingBytes != nil {
		v := *sq.RemainingBytes
		out.RemainingBytes = &v
	}
	if sq.TotalBytes != nil {
		v := *sq.TotalBytes
		out.TotalBytes = &v
	}
	if sq.ExpiresAt != "" {
		exp := sq.ExpiresAt
		out.ExpiresAt = &exp
	}
	if sq.ResetDay != nil {
		rd := *sq.ResetDay
		out.ResetDay = &rd
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func parseJSONInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}
