package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

type daemonCloudAdapter struct {
	d *Daemon
}

func (a *daemonCloudAdapter) StatusSnapshot(ctx context.Context) map[string]any {
	return a.d.statusPayload(ctx)
}

func (a *daemonCloudAdapter) ConfigSnapshot(ctx context.Context) map[string]any {
	return a.d.configPayload(ctx)
}

func (a *daemonCloudAdapter) ListSubscriptions() []subscriptions.Source {
	return a.d.subs.List()
}

func (a *daemonCloudAdapter) TrafficTotals(ctx context.Context) (*reconciler.TrafficTotals, error) {
	mclient, err := a.d.plat.ControllerClient(ctx)
	if err != nil || mclient == nil {
		return nil, err
	}
	tot, err := mclient.GetTrafficTotals(ctx)
	if err != nil {
		return nil, err
	}
	return &tot, nil
}

func (a *daemonCloudAdapter) RecentEvents() []sitesync.EventRecord {
	snap := a.d.apiSrv.EventsSnapshotData()
	out := make([]sitesync.EventRecord, 0, len(snap.Events))
	for _, ev := range snap.Events {
		ok := !strings.Contains(ev.Kind, "fail") && !strings.Contains(ev.Kind, "error")
		out = append(out, sitesync.EventRecord{Action: ev.Kind, OK: &ok, Detail: ev.Detail})
	}
	return out
}

func (a *daemonCloudAdapter) SyncSubscriptions(ctx context.Context, sources []sitesync.CloudSubscription, authoritative bool) error {
	a.d.bgMu.Lock()
	defer a.d.bgMu.Unlock()
	a.d.mu.Lock()
	muLocked := true
	defer func() {
		if muLocked {
			a.d.mu.Unlock()
		}
	}()

	pkg := a.d.plat.Gateway.cfg.UCIPackage
	if pkg == "" {
		pkg = "netfleet"
	}
	uciBin := a.d.plat.Gateway.cfg.UCIBin
	if uciBin == "" {
		uciBin = "uci"
	}

	// Capture rollback snapshots for subscriptions store, cache files, UCI, and policy.
	prevSubs := append([]subscriptions.Source(nil), a.d.subs.List()...)
	prevByID := map[string]subscriptions.Source{}
	for _, s := range prevSubs {
		prevByID[s.ID] = s
	}
	prevPolicy, _, policyErr := a.d.store.Read()

	rollbackSubs := func() {
		for _, s := range a.d.subs.List() {
			if _, ok := prevByID[s.ID]; !ok {
				_ = a.d.subs.Delete(s.ID)
				_, _ = a.d.plat.Runner.Run(ctx, uciBin, "-q", "delete", pkg+"."+s.ID)
			}
		}
		for _, s := range prevSubs {
			_ = a.d.subs.Upsert(s)
			a.writeSubscriptionUCI(ctx, uciBin, pkg, s)
		}
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "commit", pkg)
		if policyErr == nil {
			_, _ = a.d.store.Write(prevPolicy, "")
			if r, _ := prevPolicy.Revision(); r != "" {
				a.d.apiSrv.SetPolicyState(prevPolicy, r)
			}
		}
	}

	granted := map[string]sitesync.CloudSubscription{}
	refreshIDs := make([]string, 0, len(sources))
	for _, cs := range sources {
		sec := nonEmptyStr(cs.Section, cs.ID)
		granted[sec] = cs
		cur, hadCur := prevByID[sec]
		ua := nonEmptyStr(cs.UserAgent, "clash.meta")
		cachePath := filepath.Join(a.d.plat.SubscriptionsDir(), sec+".yaml")
		nextSrc := subscriptions.Source{
			ID:        sec,
			Section:   sec,
			Name:      cs.Name,
			Alias:     cs.Alias,
			URL:       cs.URL,
			UserAgent: ua,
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
		if cur.URL != cs.URL || cur.CachePath == "" {
			nextSrc.Digest = ""
		} else {
			nextSrc.Digest = cur.Digest
		}
		if _, serr := os.Stat(cachePath); !hadCur || cur.URL != cs.URL || serr != nil {
			refreshIDs = append(refreshIDs, sec)
		}
		a.writeSubscriptionUCI(ctx, uciBin, pkg, nextSrc)
		if err := a.d.subs.Upsert(nextSrc); err != nil {
			rollbackSubs()
			return err
		}
	}
	if _, err := a.d.plat.Runner.Run(ctx, uciBin, "commit", pkg); err != nil {
		rollbackSubs()
		return err
	}

	if len(refreshIDs) > 0 {
		results, rerr := a.d.subs.Refresh(ctx, refreshIDs, true)
		if rerr != nil {
			rollbackSubs()
			return rerr
		}
		for _, res := range results {
			if res.Error != "" {
				cachePath := filepath.Join(a.d.plat.SubscriptionsDir(), res.ID+".yaml")
				if _, statErr := os.Stat(cachePath); statErr != nil {
					rollbackSubs()
					return errors.New("subscription_refresh_failed: " + res.Error)
				}
			}
		}
	}

	// Re-read node stats for all granted sources.
	for sec := range granted {
		cachePath := filepath.Join(a.d.plat.SubscriptionsDir(), sec+".yaml")
		for _, s := range a.d.subs.List() {
			if s.ID == sec {
				populateSubscriptionStats(&s, cachePath)
				_ = a.d.subs.Upsert(s)
				break
			}
		}
	}

	if authoritative && policyErr == nil {
		nextPol := prevPolicy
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
		for _, s := range a.d.subs.List() {
			subByID[s.ID] = s
			if s.Section != "" {
				subByID[s.Section] = s
			}
		}
		// Ensure providers granted by Cloud are enabled, retain explicit role, and infer buyout billing for non-expiring packs.
		for sec, cs := range granted {
			_, existed := prevPolicy.Providers[sec]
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
				a.discoverProviderRegionsLocked(&nextPol, sec)
			}
		}
		// Disable existing providers that were ungranted in Cloud authoritative mode.
		for pid, pr := range nextPol.Providers {
			sec := nonEmptyStr(pr.Section, pid)
			if _, ok := granted[sec]; !ok {
				pr.Enabled = false
				nextPol.Providers[pid] = pr
			}
		}
		if a.d.base != nil {
			if verr := nextPol.ValidateWithServices(a.d.base.Services); verr != nil {
				rollbackSubs()
				return verr
			}
		} else if verr := nextPol.Validate(); verr != nil {
			rollbackSubs()
			return verr
		}
		nextRev, werr := a.d.store.Write(nextPol, "")
		if werr != nil {
			rollbackSubs()
			return werr
		}
		a.d.apiSrv.SetPolicyState(nextPol, nextRev)
		hasBase := a.d.base != nil
		a.d.mu.Unlock()
		muLocked = false
		if hasBase {
			if cerr := a.d.compileAndReloadUnderBG(ctx, a.d.currentGeneration(), nextPol, a.d.isRuntimeActive(ctx)); cerr != nil {
				a.d.mu.Lock()
				rollbackSubs()
				a.d.mu.Unlock()
				return cerr
			}
		}
	}
	a.d.apiSrv.EmitEvent("cloud.subscriptions_synced", "已从 NetFleet Cloud 同步授权订阅", nil)
	return nil
}

func (a *daemonCloudAdapter) writeSubscriptionUCI(ctx context.Context, uciBin, pkg string, s subscriptions.Source) {
	sec := nonEmptyStr(s.Section, s.ID)
	baseKey := pkg + "." + sec
	_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+"=subscription")
	_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".name="+nonEmptyStr(s.Name, sec))
	if s.URL != "" {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".url="+s.URL)
	}
	if s.UserAgent != "" {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".user_agent="+s.UserAgent)
	} else {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "-q", "delete", baseKey+".user_agent")
	}
	if s.Alias != "" {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".alias="+s.Alias)
	} else {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "-q", "delete", baseKey+".alias")
	}
	if s.InfoURL != "" {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".info_url="+s.InfoURL)
	} else {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "-q", "delete", baseKey+".info_url")
	}
	if s.Quota.ResetDay != nil && *s.Quota.ResetDay >= 1 && *s.Quota.ResetDay <= 31 {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "set", baseKey+".quota_reset_day="+strconv.Itoa(*s.Quota.ResetDay))
	} else {
		_, _ = a.d.plat.Runner.Run(ctx, uciBin, "-q", "delete", baseKey+".quota_reset_day")
	}
}

func (a *daemonCloudAdapter) discoverProviderRegionsLocked(p *policy.PolicyDocumentV3, sec string) {
	subPath := filepath.Join(a.d.plat.SubscriptionsDir(), sec+".yaml")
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

func (a *daemonCloudAdapter) SelectExit(ctx context.Context, egressID, mode, regionID string) error {
	switch mode {
	case "automatic":
		_, err := a.d.selectAutoAction(ctx, egressID)
		return err
	case "region":
		_, err := a.d.selectRegionAction(ctx, egressID, regionID, true)
		return err
	default:
		return errors.New("invalid_exit_selection")
	}
}

func (a *daemonCloudAdapter) SetServiceCard(ctx context.Context, id string, mut policy.ServiceCardMutation) error {
	raw, err := json.Marshal(mut)
	if err != nil {
		return err
	}
	_, err = a.d.serviceCardSetAction(ctx, id, raw)
	return err
}

func (a *daemonCloudAdapter) ApplyCloudPolicy(ctx context.Context, patch sitesync.CloudPolicyPatch) error {
	a.d.bgMu.Lock()
	defer a.d.bgMu.Unlock()
	a.d.mu.Lock()

	cur, curRev, err := a.d.store.Read()
	if err != nil {
		a.d.mu.Unlock()
		return errors.New("config_read_failed")
	}
	backup := cur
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
		if v, ok := jsonInt(patch.Automation["selection_interval_seconds"]); ok {
			auto.SelectionIntervalSeconds = v
		}
		if v, ok := patch.Automation["subscription_refresh_enabled"].(bool); ok {
			auto.SubscriptionRefreshEnabled = v
		}
		if v, ok := jsonInt(patch.Automation["subscription_refresh_interval_seconds"]); ok {
			auto.SubscriptionRefreshIntervalSeconds = v
		}
		next.Automation = auto
	}

	if a.d.base != nil {
		if err := next.ValidateWithServices(a.d.base.Services); err != nil {
			a.d.mu.Unlock()
			return err
		}
	} else if err := next.Validate(); err != nil {
		a.d.mu.Unlock()
		return err
	}

	rev, err := a.d.store.Write(next, curRev)
	if err != nil {
		a.d.mu.Unlock()
		return err
	}
	a.d.apiSrv.SetPolicyState(next, rev)
	hasBase := a.d.base != nil
	a.d.mu.Unlock()
	if hasBase && a.d.isRuntimeActive(ctx) {
		if err := a.d.compileAndReloadUnderBG(ctx, a.d.currentGeneration(), next, true); err != nil {
			a.d.mu.Lock()
			_, _ = a.d.store.Write(backup, "")
			a.d.apiSrv.SetPolicyState(backup, curRev)
			a.d.mu.Unlock()
			return err
		}
	}
	a.d.apiSrv.EmitEvent("cloud.policy_applied", "已应用来自 NetFleet Cloud 的策略变更", nil)
	return nil
}

func (a *daemonCloudAdapter) ApplyFleetPolicy(ctx context.Context, fp sitesync.FleetPolicy) error {
	d := a.d
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()

	cur, curRev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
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
		next.ServiceProbes = append(next.ServiceProbes, policy.ServiceProbe{
			ID: sp.ID, Label: sp.Label, Service: sp.Service, Enabled: &sp.Enabled,
			Mode: sp.Mode, Kind: sp.Kind, TimeoutMS: sp.TimeoutMS,
			URL: sp.URL, Method: sp.Method, ExpectedStatus: sp.ExpectedStatus,
			ExpectedBodyContains: sp.ExpectedBodyContains, RejectBodyContains: sp.RejectBodyContains,
			Host: sp.Host, Port: sp.Port, SNI: sp.SNI, VerifyCert: sp.VerifyCert,
		})
	}
	next.RoutingRules = append([]policy.RoutingRule{}, fp.RoutingRules...)
	nowUnix := time.Now().Unix()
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
	} else if len(next.ServiceOverrides) > 0 {
		pruned := make(map[string]policy.ServiceOverride, len(next.ServiceOverrides))
		for sid, ov := range next.ServiceOverrides {
			if ov.Target == "direct" || ov.Egress == "" {
				pruned[sid] = ov
				continue
			}
			if _, ok := next.Egresses[ov.Egress]; ok {
				pruned[sid] = ov
			}
		}
		next.ServiceOverrides = pruned
	}
	// Preserve unexpired local temporary Service Card overrides across routine FleetPolicy syncs.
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
	next.Main.TailscaleBypass = &fp.Safety.TailscaleBypass
	if fp.Safety.DirectCDNOpt != nil {
		dcVal := *fp.Safety.DirectCDNOpt
		next.Main.DirectCDNOpt = &dcVal
	}
	if d.ruleBundle != nil {
		d.ruleBundle.SetPinnedVersion(fp.Safety.RuleBundlePin)
	}
	next.Automation.Enabled = fp.Automation.Enabled
	next.Automation.SelectionIntervalSeconds = fp.Automation.SelectionIntervalSeconds
	next.Automation.SubscriptionRefreshEnabled = fp.Automation.SubscriptionRefreshEnabled
	next.Automation.SubscriptionRefreshIntervalSeconds = fp.Automation.SubscriptionRefreshIntervalSeconds

	var services []policy.Service
	if d.base != nil {
		services = d.base.Services
	}
	if err := next.ValidateWithServices(services); err != nil {
		d.mu.Unlock()
		return err
	}
	rev, err := d.store.Write(next, curRev)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	d.apiSrv.SetPolicyState(next, rev)
	hasBase := d.base != nil
	d.mu.Unlock()
	if hasBase && d.isRuntimeActive(ctx) {
		if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), next, true); err != nil {
			d.mu.Lock()
			restored, restoreErr := d.store.Write(cur, rev)
			if restoreErr == nil {
				d.apiSrv.SetPolicyState(cur, restored)
			}
			d.mu.Unlock()
			if restoreErr != nil {
				return errors.Join(err, fmt.Errorf("restore fleet policy: %w", restoreErr))
			}
			return err
		}
	}
	d.apiSrv.EmitEvent("cloud.fleet_policy_applied", "已应用 NetFleet Cloud 统一策略", map[string]any{"revision": fp.Revision})
	return nil
}

func (a *daemonCloudAdapter) ApplySignedRuleBundle(ctx context.Context, rawBundle []byte, sigUsign string, pinnedVersion *string, origin, bearerToken string) error {
	d := a.d
	if d.ruleBundle == nil {
		return errors.New("rule_bundle_unavailable")
	}
	loaded, err := d.ruleBundle.ApplySignedBundle(ctx, rawBundle, sigUsign, "cloud", pinnedVersion, origin, bearerToken)
	if err != nil {
		return err
	}
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	prevBundle := d.snapshotBundleLocked()
	d.applyLoadedBundleLocked(loaded)
	p, _, rerr := d.store.Read()
	d.mu.Unlock()
	if rerr == nil && d.isRuntimeActive(ctx) {
		if cerr := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), p, true); cerr != nil {
			d.mu.Lock()
			d.restoreBundleLocked(prevBundle)
			d.mu.Unlock()
			return cerr
		}
	}
	d.apiSrv.EmitEvent("cloud.rule_bundle_applied", "已从 NetFleet Cloud 热加载签名规则包 "+loaded.Version, map[string]any{"version": loaded.Version})
	return nil
}

func (a *daemonCloudAdapter) RefreshSubscriptions(ctx context.Context) error {
	_, err := a.d.refreshSubscriptionsBackground(ctx, a.d.currentGeneration(), "")
	return err
}

func (a *daemonCloudAdapter) RunSelection(ctx context.Context) error {
	return a.d.runSelectionBackground(ctx, a.d.currentGeneration(), "")
}

func (a *daemonCloudAdapter) CheckSoftwareUpdate(ctx context.Context) (map[string]any, error) {
	res, err := a.d.upgradeCheck(ctx)
	if err != nil {
		return nil, err
	}
	pol := loadUpdaterPolicy(a.d.opts.StateDir)
	return map[string]any{
		"available_version": pol.AvailableVersion,
		"running_version":   a.d.opts.Version,
		"components":        res,
	}, nil
}

func (a *daemonCloudAdapter) ApplySoftwareUpdate(ctx context.Context, component, version string) (map[string]any, error) {
	return a.d.upgradeApply(ctx, component, version)
}

func (a *daemonCloudAdapter) SetMode(ctx context.Context, targetMode string) error {
	switch targetMode {
	case "netfleet":
		_, err := a.d.enableAction(ctx)
		return err
	case "openwrt":
		_, err := a.d.disableAction(ctx)
		return err
	case "mihomo":
		a.d.generation.Add(1)
		a.d.cancelActiveCycles()
		a.d.bgMu.Lock()
		defer a.d.bgMu.Unlock()
		if a.d.directCDN != nil {
			a.d.directCDN.StopAndCleanup()
		}
		ref := "file:Original.json"
		a.d.mu.Lock()
		if p, rev, err := a.d.store.Read(); err == nil {
			if p.RecoveryProfile.Ref != "" {
				ref = p.RecoveryProfile.Ref
			}
			p.Main.Enabled = false
			if nextRev, werr := a.d.store.Write(p, rev); werr == nil {
				a.d.apiSrv.SetPolicyState(p, nextRev)
			}
		}
		a.d.mu.Unlock()
		if a.d.plat.BackendKind() == "native-mihomo" {
			_, _ = a.d.plat.Runner.Run(ctx, a.d.plat.Gateway.cfg.UCIBin, "set", a.d.plat.Gateway.cfg.UCIPackage+".config.enabled=1")
		}
		if err := a.d.plat.Recover(ctx, ref); err != nil {
			return err
		}
		if a.d.plat.BackendKind() == "native-mihomo" {
			if _, err := a.d.plat.Gateway.Attach(ctx); err != nil {
				return err
			}
		}
		a.d.apiSrv.EmitEvent("runtime.mode", "已切换至 Mihomo 原生运行模式", nil)
		return nil
	default:
		return errors.New("invalid_operating_mode")
	}
}

func jsonInt(v any) (int, bool) {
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
