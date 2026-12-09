package macos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

type desktopCloudAdapter struct {
	app *DesktopApp
}

var (
	_ sitesync.DeviceAdapter      = (*desktopCloudAdapter)(nil)
	_ sitesync.ServiceCardAdapter = (*desktopCloudAdapter)(nil)
	_ sitesync.RuleBundleAdapter  = (*desktopCloudAdapter)(nil)
)

func (a *DesktopApp) cloudProjectionOptions(ctx context.Context) api.ProjectionOptions {
	rt := a.core.Status(ctx)
	ns := a.network.Status(ctx)
	st := a.snapshotState()
	actualMode := "unconfirmed"
	if boolVal(rt["running"]) {
		if st.Profile == "file:OPL-NetFleet.json" {
			actualMode = "netfleet"
		} else {
			actualMode = "mihomo"
		}
	} else if ns["clean"] != false && !boolVal(ns["recoveryRequired"]) {
		actualMode = "direct"
	}
	active := actualMode == "netfleet"
	return api.ProjectionOptions{
		BackendID:       "native-mihomo",
		BackendName:     "Mihomo 核心",
		OperatingMode:   actualMode,
		Active:          &active,
		RuleRefresh:     false,
		RecoveryDisplay: "当前原生配置",
	}
}

func (a *DesktopApp) dispatchCloudAction(ctx context.Context, act string, input map[string]any) (any, error) {
	if a.siteSync == nil {
		return nil, errors.New("cloud_sync_unavailable")
	}
	switch act {
	case "cloud-enroll":
		reqObj := input
		if nested, ok := input["enroll"].(map[string]any); ok {
			reqObj = nested
		}
		raw, err := json.Marshal(reqObj)
		if err != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		var req sitesync.EnrollRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		if strings.TrimSpace(req.DeviceClass) == "" {
			req.DeviceClass = "desktop"
		}
		res, err := a.siteSync.Enroll(ctx, req)
		if err != nil {
			return nil, err
		}
		syncRes, syncErr := a.siteSync.SyncOnce(ctx)
		st := a.siteSync.Status(ctx)
		if syncErr != nil {
			return map[string]any{
				"ok":       true,
				"ready":    false,
				"enrolled": res,
				"sync":     syncRes,
				"status":   st,
				"message":  "已登录 OPL Cloud，但首次同步尚未完成，请点击“立即同步”重试。",
			}, nil
		}
		return map[string]any{
			"ok":       true,
			"ready":    true,
			"enrolled": res,
			"sync":     syncRes,
			"status":   st,
			"message":  "已登录 OPL Cloud 并完成订阅与策略同步。",
		}, nil
	case "cloud-bind":
		reqObj := input
		if nested, ok := input["bind"].(map[string]any); ok {
			reqObj = nested
		}
		raw, err := json.Marshal(reqObj)
		if err != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		var req sitesync.BindRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		res, err := a.siteSync.Bind(ctx, req)
		if err != nil {
			return nil, err
		}
		syncRes, syncErr := a.siteSync.SyncOnce(ctx)
		return map[string]any{
			"ok":      true,
			"ready":   syncErr == nil,
			"bound":   res,
			"sync":    syncRes,
			"status":  a.siteSync.Status(ctx),
			"message": "已绑定 OPL Cloud 设备令牌。",
		}, nil
	case "cloud-sync":
		syncRes, err := a.siteSync.SyncOnce(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":      true,
			"sync":    syncRes,
			"status":  a.siteSync.Status(ctx),
			"message": "已完成 OPL Cloud 心跳与策略同步。",
		}, nil
	case "cloud-adopt":
		res, err := a.siteSync.Adopt(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":          true,
			"adopted_ids": res.AdoptedIDs,
			"revision":    res.Revision,
			"status":      res.Status,
			"message":     fmt.Sprintf("已将 %d 条本地订阅加密纳管至 OPL Cloud 资源池。", len(res.AdoptedIDs)),
		}, nil
	case "cloud-disconnect":
		if err := a.siteSync.Disconnect(ctx); err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":      true,
			"status":  a.siteSync.Status(ctx),
			"message": "已断开 OPL Cloud 同步；本地订阅缓存与配置已保留。",
		}, nil
	default:
		return nil, errors.New("unknown_action")
	}
}

func (c *desktopCloudAdapter) StatusSnapshot(ctx context.Context) map[string]any {
	return c.app.apiSrv.BuildStatusSnapshot(c.app.cloudProjectionOptions(ctx))
}

func (c *desktopCloudAdapter) ConfigSnapshot(ctx context.Context) map[string]any {
	return c.app.apiSrv.BuildDeviceConfigSnapshot(c.app.cloudProjectionOptions(ctx))
}

func (c *desktopCloudAdapter) ListSubscriptions() []subscriptions.Source {
	return c.app.subs.List()
}

func (c *desktopCloudAdapter) TrafficTotals(ctx context.Context) (*reconciler.TrafficTotals, error) {
	mclient := c.app.activeControllerClient()
	if mclient == nil {
		return nil, nil
	}
	tot, err := mclient.GetTrafficTotals(ctx)
	if err != nil {
		return nil, err
	}
	return &tot, nil
}

func (c *desktopCloudAdapter) RecentEvents() []sitesync.EventRecord {
	snap := c.app.apiSrv.EventsSnapshotData()
	out := make([]sitesync.EventRecord, 0, len(snap.Events))
	for _, ev := range snap.Events {
		ok := !strings.Contains(ev.Kind, "fail") && !strings.Contains(ev.Kind, "error")
		out = append(out, sitesync.EventRecord{Action: ev.Kind, OK: &ok, Detail: ev.Detail})
	}
	return out
}

func (c *desktopCloudAdapter) SyncSubscriptions(ctx context.Context, sources []sitesync.CloudSubscription, authoritative bool) error {
	a := c.app
	a.actionMu.Lock()
	defer a.actionMu.Unlock()

	prevSt := a.snapshotState()
	prevSubs := make(map[string]SubscriptionRecord, len(prevSt.Subscriptions))
	for k, v := range prevSt.Subscriptions {
		prevSubs[k] = v
	}
	prevConfigured := prevSt.Configured
	prevPol, _, prevPolErr := policy.NewStore(a.policyPath).Read()

	rollback := func() {
		a.stateMu.Lock()
		a.state.Subscriptions = prevSubs
		a.state.Configured = prevConfigured
		_ = a.saveStateLocked()
		a.stateMu.Unlock()
		a.syncSubsManagerLocked()
		if prevPolErr == nil {
			if _, werr := policy.NewStore(a.policyPath).Write(prevPol, ""); werr == nil {
				a.apiSrv.SetPolicyState(prevPol, revisionOf(prevPol))
			}
		}
	}

	granted := make(map[string]sitesync.CloudSubscription, len(sources))
	for _, cs := range sources {
		sec := nonEmptyStr(cs.Section, cs.ID)
		if sec == "" {
			continue
		}
		granted[sec] = cs
		cur, hadCur := prevSubs[sec]
		rec := cur
		rec.Name = nonEmptyStr(cs.Name, sec)
		if strings.TrimSpace(cs.Alias) != "" {
			al := strings.TrimSpace(cs.Alias)
			rec.Alias = &al
		} else {
			rec.Alias = nil
		}
		rec.URL = cs.URL
		rec.UserAgent = nonEmptyStr(cs.UserAgent, "clash.meta")
		rec.InfoURL = cs.InfoURL
		rec.QuotaResetDay = cs.QuotaResetDay
		rec.Enabled = true
		rec.Imported = true

		cachePath := filepath.Join(a.opts.StateDir, "backend", "subscriptions", sec+".yaml")
		if _, serr := os.Stat(cachePath); !hadCur || cur.URL != cs.URL || cur.UserAgent != rec.UserAgent || serr != nil {
			if _, err := a.downloadAndCacheSubscription(ctx, sec, rec); err != nil {
				rollback()
				return err
			}
			curSaved := a.snapshotState().Subscriptions[sec]
			if curSaved.Quota == nil && curSaved.Userinfo != "" {
				parsed := subscriptions.ParseSubscriptionUserinfo(curSaved.Userinfo)
				q := policy.Quota{
					State:          parsed.State,
					RemainingBytes: parsed.RemainingBytes,
					TotalBytes:     parsed.TotalBytes,
					ResetDay:       parsed.ResetDay,
				}
				if parsed.ExpiresAt != "" {
					exp := parsed.ExpiresAt
					q.ExpiresAt = &exp
				}
				curSaved.Quota = &q
				a.stateMu.Lock()
				a.state.Subscriptions[sec] = curSaved
				_ = a.saveStateLocked()
				a.stateMu.Unlock()
			}
		} else {
			a.stateMu.Lock()
			a.state.Subscriptions[sec] = rec
			a.state.Configured = true
			_ = a.saveStateLocked()
			a.stateMu.Unlock()
		}
	}

	if authoritative {
		a.stateMu.Lock()
		for sec, rec := range a.state.Subscriptions {
			if _, ok := granted[sec]; !ok && rec.Enabled {
				rec.Enabled = false
				a.state.Subscriptions[sec] = rec
			}
		}
		_ = a.saveStateLocked()
		a.stateMu.Unlock()
	}
	a.syncSubsManagerLocked()

	// Ensure fallback Original.json exists once subscriptions arrive.
	origPath := filepath.Join(a.opts.StateDir, "backend", "profiles", "Original.json")
	if _, err := os.Stat(origPath); os.IsNotExist(err) {
		for sec := range granted {
			cachePath := filepath.Join(a.opts.StateDir, "backend", "subscriptions", sec+".yaml")
			if parsed, perr := compiler.ParseSubscriptionFile(cachePath, sec, sec); perr == nil && len(parsed.Nodes) > 0 {
				proxies := make([]any, 0, len(parsed.Nodes))
				names := make([]string, 0, len(parsed.Nodes))
				for _, n := range parsed.Nodes {
					proxies = append(proxies, n.Raw)
					names = append(names, n.Name)
				}
				orig := map[string]any{
					"proxies":      proxies,
					"proxy-groups": []any{map[string]any{"name": "Proxy", "type": "select", "proxies": names}},
					"rules":        []any{"MATCH,Proxy"},
				}
				if b, merr := marshalNoEscapeJSON(orig); merr == nil {
					_ = atomicWriteBytes(origPath, b, 0o600)
				}
				break
			}
		}
	}

	var nextPol policy.PolicyDocumentV3
	if prevPolErr != nil || !authoritative {
		p, _, derr := a.discoverAndSavePolicy(ctx)
		if derr != nil {
			rollback()
			return derr
		}
		nextPol = p
		changedRole := false
		for sec, cs := range granted {
			if pr, ok := nextPol.Providers[sec]; ok && (cs.Role == "primary" || cs.Role == "reserve") && pr.Role != cs.Role {
				pr.Role = cs.Role
				nextPol.Providers[sec] = pr
				changedRole = true
			}
		}
		if changedRole {
			if err := policy.AtomicWriteJSON(a.policyPath, nextPol); err != nil {
				rollback()
				return err
			}
		}
	} else {
		nextPol = prevPol
		if nextPol.Providers == nil {
			nextPol.Providers = map[string]policy.Provider{}
		}
		if nextPol.Regions == nil {
			nextPol.Regions = map[string]policy.Region{}
		}
		if nextPol.ProviderRegions == nil {
			nextPol.ProviderRegions = map[string][]policy.ProviderRegion{}
		}
		subByID := map[string]subscriptions.Source{}
		for _, s := range a.subs.List() {
			subByID[s.ID] = s
			if s.Section != "" {
				subByID[s.Section] = s
			}
		}
		for sec, cs := range granted {
			_, existed := prevPol.Providers[sec]
			pr := nextPol.Providers[sec]
			pr.Section = sec
			pr.Enabled = true
			sub, hasSub := subByID[sec]
			hasQuotaBytes := hasSub && ((sub.Quota.TotalBytes != nil && *sub.Quota.TotalBytes > 0) || (sub.Quota.RemainingBytes != nil && *sub.Quota.RemainingBytes > 0))
			isBuyoutPack := hasSub && policy.IsNonExpiringTrafficPack(hasQuotaBytes, sub.Quota.ExpiresAt, sub.Quota.ResetDay != nil)
			if isBuyoutPack && (!existed || pr.Billing == "" || pr.Billing == "subscription") {
				pr.Billing = "buyout"
			} else if pr.Billing == "" {
				pr.Billing = "subscription"
			}
			if cs.Role == "primary" || cs.Role == "reserve" {
				pr.Role = cs.Role
			} else if pr.Role == "" {
				pr.Role = "primary"
			}
			nextPol.Providers[sec] = pr
			if len(nextPol.ProviderRegions[sec]) == 0 {
				a.discoverProviderRegions(&nextPol, sec)
			}
		}
		for pid, pr := range nextPol.Providers {
			sec := nonEmptyStr(pr.Section, pid)
			if _, ok := granted[sec]; !ok {
				pr.Enabled = false
				nextPol.Providers[pid] = pr
			}
		}
		var services []policy.Service
		if a.base != nil {
			services = a.base.Services
		}
		if err := nextPol.ValidateWithServices(services); err != nil {
			rollback()
			return err
		}
		if err := policy.AtomicWriteJSON(a.policyPath, nextPol); err != nil {
			rollback()
			return err
		}
	}

	a.apiSrv.SetPolicyState(nextPol, revisionOf(nextPol))
	if a.base != nil {
		running := boolVal(a.core.Status(ctx)["running"]) && a.snapshotState().Mode == "netfleet"
		if cerr := a.applyCompiledPolicy(ctx, nextPol, running); cerr != nil {
			rollback()
			return cerr
		}
	}
	a.apiSrv.EmitEvent("cloud.subscriptions_synced", "已从 OPL Cloud 同步授权订阅", nil)
	return nil
}

func (a *DesktopApp) discoverProviderRegions(p *policy.PolicyDocumentV3, sec string) {
	subPath := filepath.Join(a.opts.StateDir, "backend", "subscriptions", sec+".yaml")
	var names []string
	if sub, err := compiler.ParseSubscriptionFile(subPath, sec, sec); err == nil {
		for _, n := range sub.Nodes {
			names = append(names, n.Name)
		}
	}
	var mappings []policy.ProviderRegion
	for _, tpl := range policy.DefaultRegionTemplates {
		re := regexp.MustCompile(tpl.Regex)
		for _, name := range names {
			if re.MatchString(name) {
				if _, ok := p.Regions[tpl.ID]; !ok {
					flag := tpl.Flag
					p.Regions[tpl.ID] = policy.Region{
						Flag: &flag, DisplayName: tpl.DisplayName, Mode: "automatic", DisplayOrder: tpl.Order,
					}
				}
				mappings = append(mappings, policy.ProviderRegion{Region: tpl.ID, Filter: tpl.Regex})
				break
			}
		}
	}
	if len(mappings) == 0 {
		for rid := range p.Regions {
			mappings = append(mappings, policy.ProviderRegion{Region: rid, Filter: ".*"})
			break
		}
		if len(mappings) == 0 {
			flag := "🌐"
			p.Regions["global"] = policy.Region{Flag: &flag, DisplayName: "通用节点", Mode: "automatic", DisplayOrder: 90}
			mappings = append(mappings, policy.ProviderRegion{Region: "global", Filter: ".*"})
		}
	}
	p.ProviderRegions[sec] = mappings
}

func (c *desktopCloudAdapter) SelectExit(ctx context.Context, egressID, mode, regionID string) error {
	c.app.actionMu.Lock()
	defer c.app.actionMu.Unlock()
	switch mode {
	case "automatic":
		_, err := c.app.selectAutoAction(ctx, egressID)
		return err
	case "region":
		_, err := c.app.selectRegionAction(ctx, egressID, regionID, true)
		return err
	default:
		return errors.New("invalid_exit_selection")
	}
}

func (c *desktopCloudAdapter) SetServiceCard(ctx context.Context, id string, mut policy.ServiceCardMutation) error {
	c.app.actionMu.Lock()
	defer c.app.actionMu.Unlock()
	_, err := c.app.serviceCardSetAction(ctx, id, mut)
	return err
}

func (c *desktopCloudAdapter) ApplyCloudPolicy(ctx context.Context, patch sitesync.CloudPolicyPatch) error {
	a := c.app
	a.actionMu.Lock()
	defer a.actionMu.Unlock()

	store := policy.NewStore(a.policyPath)
	cur, curRev, err := store.Read()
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

	var services []policy.Service
	if a.base != nil {
		services = a.base.Services
	}
	if err := next.ValidateWithServices(services); err != nil {
		return err
	}
	rev, err := store.Write(next, curRev)
	if err != nil {
		return err
	}
	a.apiSrv.SetPolicyState(next, rev)
	if a.base != nil && boolVal(a.core.Status(ctx)["running"]) && a.snapshotState().Mode == "netfleet" {
		if err := a.applyCompiledPolicy(ctx, next, true); err != nil {
			_, _ = store.Write(cur, "")
			a.apiSrv.SetPolicyState(cur, curRev)
			return err
		}
	}
	a.apiSrv.EmitEvent("cloud.policy_applied", "已应用来自 OPL Cloud 的策略变更", nil)
	return nil
}

func (c *desktopCloudAdapter) ApplyFleetPolicy(ctx context.Context, fp sitesync.FleetPolicy) error {
	a := c.app
	a.actionMu.Lock()
	defer a.actionMu.Unlock()

	store := policy.NewStore(a.policyPath)
	cur, curRev, err := store.Read()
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
		eg.Enabled, eg.Mode, eg.FallbackEgress = incoming.Enabled, incoming.Mode, incoming.FallbackEgress
		var scope policy.Scope
		var regions policy.ScopeFilter
		if eg.Scope != nil {
			scope = *eg.Scope
			if scope.Regions != nil {
				regions = *scope.Regions
			}
		}
		regions.Allow, regions.Exclude = incoming.AllowRegions, incoming.ExcludeRegions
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
			ID: sp.ID, Label: sp.Label, Service: sp.Service, Enabled: &enabled,
			Mode: sp.Mode, Kind: sp.Kind, TimeoutMS: sp.TimeoutMS,
			URL: sp.URL, Method: sp.Method, ExpectedStatus: sp.ExpectedStatus,
			ExpectedBodyContains: sp.ExpectedBodyContains, RejectBodyContains: sp.RejectBodyContains,
			Host: sp.Host, Port: sp.Port, SNI: sp.SNI, VerifyCert: sp.VerifyCert,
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
	if a.ruleBundle != nil {
		a.ruleBundle.SetPinnedVersion(fp.Safety.RuleBundlePin)
	}
	next.Automation.Enabled = fp.Automation.Enabled
	next.Automation.SelectionIntervalSeconds = fp.Automation.SelectionIntervalSeconds
	next.Automation.SubscriptionRefreshEnabled = fp.Automation.SubscriptionRefreshEnabled
	next.Automation.SubscriptionRefreshIntervalSeconds = fp.Automation.SubscriptionRefreshIntervalSeconds

	var services []policy.Service
	if a.base != nil {
		services = a.base.Services
	}
	if err := next.ValidateWithServices(services); err != nil {
		return err
	}
	rev, err := store.Write(next, curRev)
	if err != nil {
		return err
	}
	a.apiSrv.SetPolicyState(next, rev)
	if a.base != nil && boolVal(a.core.Status(ctx)["running"]) && a.snapshotState().Mode == "netfleet" {
		if err := a.applyCompiledPolicy(ctx, next, true); err != nil {
			_, _ = store.Write(cur, "")
			a.apiSrv.SetPolicyState(cur, curRev)
			return err
		}
	}
	a.apiSrv.EmitEvent("cloud.fleet_policy_applied", "已应用 OPL Cloud 统一舰队策略", map[string]any{"revision": fp.Revision})
	return nil
}

func (c *desktopCloudAdapter) ApplySignedRuleBundle(ctx context.Context, rawBundle []byte, sigUsign string, pinnedVersion *string, origin, bearerToken string) error {
	a := c.app
	if a.ruleBundle == nil {
		return errors.New("rule_bundle_unavailable")
	}
	loaded, err := a.ruleBundle.ApplySignedBundle(ctx, rawBundle, sigUsign, "cloud", pinnedVersion, origin, bearerToken)
	if err != nil {
		return err
	}
	a.actionMu.Lock()
	defer a.actionMu.Unlock()
	baseCopy := loaded.Base
	probesCopy := loaded.Probes
	a.base = &baseCopy
	a.probes = &probesCopy
	a.apiSrv.SetBaseBundle(&baseCopy)
	a.apiSrv.SetProbes(&probesCopy)
	if len(loaded.DirectCDNRaw) > 0 && a.directCDN != nil {
		_ = a.directCDN.UpdateConfig(loaded.DirectCDNRaw)
	}
	if cur, _, rerr := policy.NewStore(a.policyPath).Read(); rerr == nil {
		running := boolVal(a.core.Status(ctx)["running"]) && a.snapshotState().Mode == "netfleet"
		if cerr := a.applyCompiledPolicy(ctx, cur, running); cerr != nil {
			return cerr
		}
	}
	a.apiSrv.EmitEvent("cloud.rule_bundle_applied", "已热加载签名规则包 "+loaded.Version, map[string]any{"version": loaded.Version})
	return nil
}

func (c *desktopCloudAdapter) RefreshSubscriptions(ctx context.Context) error {
	c.app.actionMu.Lock()
	defer c.app.actionMu.Unlock()
	_, err := c.app.refreshAction(ctx)
	return err
}

func (c *desktopCloudAdapter) RunSelection(ctx context.Context) error {
	c.app.actionMu.Lock()
	defer c.app.actionMu.Unlock()
	return c.app.runSelectionLocked(ctx)
}

func (c *desktopCloudAdapter) SetMode(ctx context.Context, targetMode string) error {
	c.app.actionMu.Lock()
	defer c.app.actionMu.Unlock()
	switch targetMode {
	case "netfleet":
		_, err := c.app.enableNetFleet(ctx, false)
		return err
	case "mihomo":
		_, err := c.app.disableNetFleet(ctx)
		return err
	case "openwrt", "direct":
		_, err := c.app.setMode(ctx, "direct", false)
		return err
	default:
		return errors.New("invalid_operating_mode")
	}
}

func nonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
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
