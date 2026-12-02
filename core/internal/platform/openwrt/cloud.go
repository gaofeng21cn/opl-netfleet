package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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
	a.d.mu.Lock()
	defer a.d.mu.Unlock()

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
		// Ensure providers granted by Cloud are enabled and retain/apply role.
		for sec, cs := range granted {
			pr := nextPol.Providers[sec]
			pr.Section = sec
			pr.Enabled = true
			if cs.Role == "primary" || cs.Role == "reserve" {
				pr.Role = cs.Role
			} else if pr.Role == "" {
				pr.Role = "primary"
			}
			if pr.Billing == "" {
				pr.Billing = "subscription"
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
		if a.d.base != nil {
			if cerr := a.d.compileAndReloadLocked(ctx, nextPol, a.d.isRuntimeActive(ctx)); cerr != nil {
				rollbackSubs()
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

func (a *daemonCloudAdapter) ApplyCloudPolicy(ctx context.Context, patch sitesync.CloudPolicyPatch) error {
	a.d.mu.Lock()
	defer a.d.mu.Unlock()

	cur, curRev, err := a.d.store.Read()
	if err != nil {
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
			return err
		}
	} else if err := next.Validate(); err != nil {
		return err
	}

	rev, err := a.d.store.Write(next, curRev)
	if err != nil {
		return err
	}
	a.d.apiSrv.SetPolicyState(next, rev)
	if a.d.base != nil && a.d.isRuntimeActive(ctx) {
		if err := a.d.compileAndReloadLocked(ctx, next, true); err != nil {
			_, _ = a.d.store.Write(backup, "")
			a.d.apiSrv.SetPolicyState(backup, curRev)
			return err
		}
	}
	a.d.apiSrv.EmitEvent("cloud.policy_applied", "已应用来自 NetFleet Cloud 的策略变更", nil)
	return nil
}

func (a *daemonCloudAdapter) RefreshSubscriptions(ctx context.Context) error {
	a.d.mu.Lock()
	defer a.d.mu.Unlock()
	_, err := a.d.refreshSubscriptionsLocked(ctx, "")
	return err
}

func (a *daemonCloudAdapter) RunSelection(ctx context.Context) error {
	a.d.mu.Lock()
	defer a.d.mu.Unlock()
	return a.d.runSelectionLocked(ctx)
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
		a.d.mu.Lock()
		defer a.d.mu.Unlock()
		ref := "file:Original.json"
		if p, rev, err := a.d.store.Read(); err == nil {
			if p.RecoveryProfile.Ref != "" {
				ref = p.RecoveryProfile.Ref
			}
			p.Main.Enabled = false
			if nextRev, werr := a.d.store.Write(p, rev); werr == nil {
				a.d.apiSrv.SetPolicyState(p, nextRev)
			}
		}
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
