package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (d *Daemon) enableAction(ctx context.Context) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, errors.New("policy_unreadable")
	}
	p.Main.Enabled = true
	if nextRev, werr := d.store.Write(p, rev); werr == nil {
		d.apiSrv.SetPolicyState(p, nextRev)
	}
	d.mu.Unlock()
	generation := d.currentGeneration()
	if err := d.compileAndReloadUnderBG(ctx, generation, p, false); err != nil {
		return nil, err
	}
	if d.plat.BackendKind() == "native-mihomo" {
		if _, err := d.syncKernelBypassUCI(ctx, p); err != nil {
			return nil, err
		}
	}
	if err := d.plat.Start(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.ensureRuntimeClientsLocked(ctx)
	d.mu.Unlock()
	if err := d.rec.SetRuntimeState(ctx, true, true, false); err != nil {
		return nil, err
	}
	_ = d.runSelectionTargetUnderBG(ctx, generation, "")
	if d.directCDN != nil {
		d.directCDN.TriggerProbe()
	}
	d.apiSrv.EmitEvent("runtime.enabled", "NetFleet 已启用", nil)
	return map[string]any{"enabled": true, "status": d.statusPayload(ctx)}, nil
}

func (d *Daemon) disableAction(ctx context.Context) (map[string]any, error) {
	d.generation.Add(1)
	d.cancelActiveCycles()
	d.mu.Lock()
	d.runtimeHealth.Reset()
	d.runtimeRecoveryAt = time.Time{}
	d.mu.Unlock()
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	if d.directCDN != nil {
		d.directCDN.StopAndCleanup()
	}
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err == nil {
		p.Main.Enabled = false
		if nextRev, werr := d.store.Write(p, rev); werr == nil {
			d.apiSrv.SetPolicyState(p, nextRev)
		}
	}
	d.mu.Unlock()
	if err == nil && d.plat.BackendKind() == "native-mihomo" {
		_, _ = d.syncKernelBypassUCI(ctx, p)
	}
	if err := d.plat.Stop(ctx); err != nil {
		return nil, err
	}
	if err := d.rec.SetRuntimeState(ctx, false, false, true); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.runtimeHealth.Reset()
	d.runtimeRecoveryAt = time.Time{}
	d.mu.Unlock()
	d.apiSrv.EmitEvent("runtime.disabled", "已停用 NetFleet 接管并恢复直连/原生状态", nil)
	return map[string]any{"disabled": true, "clean": boolVal(d.plat.Gateway.Status(ctx)["clean"])}, nil
}

func (d *Daemon) serviceCardSetAction(ctx context.Context, paramID string, reqRaw json.RawMessage) (map[string]any, error) {
	var body struct {
		ID string `json:"id,omitempty"`
		policy.ServiceCardMutation
	}
	if len(reqRaw) > 0 {
		if err := json.Unmarshal(reqRaw, &body); err != nil {
			return nil, fmt.Errorf("service_card_request_unreadable: %w", err)
		}
	}
	id := strings.TrimSpace(paramID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	d.bgMu.Lock()
	defer d.bgMu.Unlock()

	d.mu.Lock()
	cur, curRev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, errors.New("policy_unreadable")
	}
	if body.Revision != "" && curRev != "" && body.Revision != curRev {
		d.mu.Unlock()
		return nil, errors.New("config_revision_conflict")
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, targetEg, err := policy.ApplyServiceCardMutation(cur, baseServices, id, body.ServiceCardMutation, time.Now().Unix())
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.mu.Unlock()

	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), next, active); err != nil {
		d.mu.Lock()
		_, _ = d.store.Write(cur, "")
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(next, rev)
	d.pending.Store(false)
	reconnect := body.Reconnect == nil || *body.Reconnect
	if active && reconnect {
		if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
			api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, id)
		}
	}
	d.apiSrv.EmitEvent("service_card.updated", id, map[string]any{
		"service_id": id,
		"activation": body.Activation,
		"base_trunk": body.BaseTrunk,
		"egress_id":  targetEg,
	})
	return map[string]any{
		"applied":    true,
		"revision":   rev,
		"service_id": id,
		"egress_id":  targetEg,
		"status":     d.statusPayload(ctx),
		"config":     d.configPayload(ctx),
	}, nil
}

func (d *Daemon) expireTemporaryCardsUnderBG(ctx context.Context, generation uint64) {
	d.mu.Lock()
	cur, _, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, expiredIDs, changed := policy.ExpireTemporaryOverrides(cur, baseServices, time.Now().Unix())
	if !changed {
		d.mu.Unlock()
		return
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadUnderBG(ctx, generation, next, active); err != nil {
		d.mu.Lock()
		_, _ = d.store.Write(cur, "")
		d.mu.Unlock()
		return
	}
	d.apiSrv.SetPolicyState(next, rev)
	if active {
		if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
			for _, sid := range expiredIDs {
				api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, sid)
			}
		}
	}
	for _, sid := range expiredIDs {
		d.apiSrv.EmitEvent("service_card.expired", sid+" 临时规则到期已自动归位", map[string]any{"service_id": sid})
	}
}

func (d *Daemon) selectAutoAction(ctx context.Context, egressID string) (map[string]any, error) {
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown egress")
	}
	eg.Mode = "automatic"
	eg.ManualRegion = ""
	p.Egresses[egressID] = eg
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(p, nextRev)
	d.mu.Unlock()
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		_ = d.runSelectionTargetBackground(ctx, d.currentGeneration(), egressID)
	}
	d.apiSrv.EmitEvent("egress.auto", egressID, nil)
	return map[string]any{"egress": egressID, "mode": "automatic"}, nil
}

func (d *Daemon) selectRegionAction(ctx context.Context, egressID, region string, reconnect bool) (map[string]any, error) {
	if region == "" {
		return nil, errors.New("region_required")
	}
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown egress")
	}
	if _, ok := p.Regions[region]; !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown region")
	}
	if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(region, true) {
		d.mu.Unlock()
		return nil, errors.New("region not permitted by egress scope")
	}
	eg.Mode = "manual"
	eg.ManualRegion = region
	p.Egresses[egressID] = eg
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(p, nextRev)
	d.mu.Unlock()
	err = d.selectBackground(ctx, egressID, reconnect)
	if err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("egress.selected", egressID, map[string]any{"region": region})
	return map[string]any{"egress": egressID, "region": region, "reconnect": reconnect}, nil
}

func (d *Daemon) onSelectLocked(ctx context.Context, egressID string, reconnect bool) error {
	return d.selectBackground(ctx, egressID, reconnect)
}

func (d *Daemon) selectBackground(ctx context.Context, egressID string, reconnect bool) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.selectUnderBG(ctx, d.currentGeneration(), egressID, reconnect)
}

func (d *Daemon) selectUnderBG(ctx context.Context, generation uint64, egressID string, reconnect bool) error {
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.mu.Lock()
	manifest := d.manifest
	d.mu.Unlock()
	if manifest != nil && d.isRuntimeActive(ctx) {
		if err := d.runSelectionTargetUnderBG(ctx, generation, egressID); err != nil {
			return err
		}
		if reconnect {
			if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
				d.mu.Lock()
				curMan := d.manifest
				d.mu.Unlock()
				if curMan != nil {
					for _, ru := range curMan.RouteUnits {
						if ru.EgressID == egressID {
							_, _ = mclient.CloseGroupConnections(ctx, []string{ru.Group})
						}
					}
				}
			}
		}
	}
	return nil
}

func (d *Daemon) runSelectionLocked(ctx context.Context) error {
	return d.runSelectionTargetBackground(ctx, d.currentGeneration(), "")
}

func (d *Daemon) runSelectionTargetLocked(ctx context.Context, targetEgressID string) error {
	return d.runSelectionTargetBackground(ctx, d.currentGeneration(), targetEgressID)
}

func (d *Daemon) runSelectionBackground(ctx context.Context, generation uint64, targetEgressID string) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.runSelectionTargetUnderBG(ctx, generation, targetEgressID)
}

func (d *Daemon) runSelectionTargetBackground(ctx context.Context, generation uint64, targetEgressID string) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.runSelectionTargetUnderBG(ctx, generation, targetEgressID)
}

func (d *Daemon) runSelectionTargetUnderBG(ctx context.Context, generation uint64, targetEgressID string) error {
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	p, _, err := d.store.Read()
	if err != nil {
		return err
	}
	d.mu.Lock()
	if d.manifest == nil {
		d.mu.Unlock()
		return nil
	}
	manifest := *d.manifest
	slotPool := d.slotPool
	probesPkg := d.probes
	if slotPool == nil && len(manifest.Slots) > 0 {
		d.ensureRuntimeClientsLocked(ctx)
		manifest = *d.manifest
		slotPool = d.slotPool
	}
	d.mu.Unlock()
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.2.0"}
	if probesPkg != nil {
		probes = *probesPkg
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	quota := map[string]string{}
	remainingBytes := map[string]int64{}
	subBySection := map[string]subscriptions.Source{}
	if d.subs != nil {
		for _, s := range d.subs.List() {
			if s.Section != "" {
				subBySection[s.Section] = s
			}
			if s.Quota.State != "" {
				quota[s.ID] = s.Quota.State
			}
			if s.Quota.State == "available" && s.Quota.RemainingBytes != nil && *s.Quota.RemainingBytes > 0 {
				remainingBytes[s.ID] = *s.Quota.RemainingBytes
			}
		}
	}
	for pid, pr := range p.Providers {
		if quota[pid] == "" && pr.Section != "" {
			if src, ok := subBySection[pr.Section]; ok && src.Quota.State != "" {
				quota[pid] = src.Quota.State
				if src.Quota.State == "available" && src.Quota.RemainingBytes != nil && *src.Quota.RemainingBytes > 0 {
					remainingBytes[pid] = *src.Quota.RemainingBytes
				}
			}
		}
		if quota[pid] == "" && pr.Quota != nil && pr.Quota.State != "" {
			quota[pid] = pr.Quota.State
		}
	}
	latURL := "https://www.gstatic.com/generate_204"
	if l, ok := p.Checks["latency"].(map[string]any); ok {
		if u, ok := l["url"].(string); ok && u != "" {
			latURL = u
		}
	}
	dp := prober.DefaultDebouncePolicy()
	dp.Now = d.now
	selErr := d.rec.RunSelectionRound(ctx, reconciler.RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: d.health, SlotPool: slotPool,
		LatencyURL: latURL, TargetEgressID: targetEgressID, QuotaByProv: quota, RemainingBytesByProv: remainingBytes, Debounce: dp,
		MaxQualificationCacheEntries: runtimeprofile.Gateway().QualificationCacheMaxEntries,
		BandwidthProbeURL:            prober.DefaultBandwidthProbeURL,
		BandwidthObserver:            d.ledger.ObservePeakBandwidth,
		Now:                          d.now,
		Abort:                        func() bool { return d.currentGeneration() != generation },
	})
	if selErr == nil {
		if targetEgressID == "" {
			d.mu.Lock()
			d.lastQualCheck = d.now()
			d.mu.Unlock()
			api.RecordRoundEvidenceWithQuota(d.health, d.ledger, &manifest, d.rec.Snapshot().Routes, quota, d.now())
			_ = d.ledger.Flush(false)
		} else {
			api.RecordTimelineTickWithQuota(d.health, &manifest, quota, d.now())
		}
	}
	return selErr
}

func (d *Daemon) refreshSubscriptionsLocked(ctx context.Context, targetID string) (map[string]any, error) {
	return d.refreshSubscriptionsBackground(ctx, d.currentGeneration(), targetID)
}

func (d *Daemon) refreshSubscriptionsBackground(ctx context.Context, generation uint64, targetID string) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.refreshSubscriptionsUnderBG(ctx, generation, targetID)
}

func (d *Daemon) refreshSubscriptionsUnderBG(ctx context.Context, generation uint64, targetID string) (map[string]any, error) {
	if err := d.commitGeneration(generation); err != nil {
		return nil, err
	}
	var ids []string
	if targetID != "" {
		ids = []string{targetID}
	}
	res, err := d.subs.Refresh(ctx, ids, targetID != "")
	if err != nil {
		return map[string]any{"ok": false, "reason": err.Error()}, err
	}
	reloaded := false
	for _, item := range res {
		if item.Changed {
			src := d.subs.List()
			for _, s := range src {
				if s.ID == item.ID && s.CachePath != "" {
					if raw, rerr := os.ReadFile(s.CachePath); rerr == nil {
						dst := filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
						_ = atomicWriteFile(dst, raw, 0o600)
						reloaded = true
					}
				}
			}
		}
	}
	if reloaded {
		if p, _, rerr := d.store.Read(); rerr == nil && d.isRuntimeActive(ctx) {
			if err := d.compileAndReloadUnderBG(ctx, generation, p, true); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"ok": true, "reloaded": reloaded, "results": res}, nil
}

func (d *Daemon) subscriptionsGet(ctx context.Context) map[string]any {
	list := d.subs.List()
	rawList, _ := json.Marshal(list)
	sources := make([]map[string]any, 0, len(list))
	for _, s := range list {
		sec := nonEmptyStr(s.Section, s.ID)
		cachePresent := s.CachePath != "" || s.Digest != ""
		normResult := subscriptions.NormalizeLastResult(s.LastResult, s.HasCache() || cachePresent)
		sources = append(sources, map[string]any{
			"id":                   s.ID,
			"section":              sec,
			"name":                 nonEmptyStr(s.Name, s.ID),
			"alias":                s.Alias,
			"display_name":         api.FormatSubscriptionDisplayName(s.Name, s.Alias, sec),
			"url":                  s.URL,
			"user_agent":           nonEmptyStr(s.UserAgent, "clash.meta"),
			"info_url":             s.InfoURL,
			"quota_reset_day":      s.Quota.ResetDay,
			"node_count":           s.NodeCount,
			"has_url":              s.URL != "",
			"has_info_url":         s.InfoURL != "",
			"cache_present":        cachePresent,
			"cache_current":        s.Digest != "",
			"pending_update":       (s.URL != "" && s.Digest == "") || normResult == "pending",
			"using_previous_cache": s.CachePath != "" && normResult != "" && normResult != "updated" && normResult != "unchanged",
			"quota":                s.Quota,
			"last_attempt":         s.LastAttempt,
			"last_success":         s.LastSuccess,
			"last_result":          normResult,
		})
	}
	return map[string]any{
		"managed_by":    "netfleet",
		"revision":      sha256HexBytes(rawList),
		"sources":       sources,
		"subscriptions": list,
		"dir":           d.plat.SubscriptionsDir(),
		"site_sync":     d.siteSync.Status(ctx),
	}
}

func (d *Daemon) subscriptionsSet(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var single struct {
		Revision string `json:"revision"`
		Delete   bool   `json:"delete"`
		Source   *struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Alias         string `json:"alias"`
			URL           string `json:"url"`
			UserAgent     string `json:"user_agent"`
			InfoURL       string `json:"info_url"`
			QuotaResetDay *int   `json:"quota_reset_day"`
		} `json:"source"`
	}
	if json.Unmarshal(raw, &single) == nil && single.Source != nil {
		id := strings.TrimSpace(single.Source.ID)
		if !validSubSectionID.MatchString(id) {
			return nil, errors.New("invalid_subscription_id")
		}
		if single.Delete {
			_ = d.subs.Delete(id)
			_, _ = d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "delete", "netfleet."+id)
			_, _ = d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "commit", "netfleet")
			return d.subscriptionsGet(ctx), nil
		}
		var existing subscriptions.Source
		for _, cur := range d.subs.List() {
			if cur.ID == id {
				existing = cur
				break
			}
		}
		existing.ID = id
		existing.Section = nonEmptyStr(existing.Section, id)
		existing.Name = single.Source.Name
		existing.Alias = single.Source.Alias
		if single.Source.URL != "" {
			existing.URL = single.Source.URL
		}
		existing.UserAgent = nonEmptyStr(single.Source.UserAgent, "clash.meta")
		existing.InfoURL = single.Source.InfoURL
		existing.Enabled = true
		existing.CachePath = filepath.Join(d.plat.SubscriptionsDir(), existing.Section+".yaml")
		if single.Source.QuotaResetDay != nil && *single.Source.QuotaResetDay >= 1 && *single.Source.QuotaResetDay <= 31 {
			v := *single.Source.QuotaResetDay
			existing.Quota.ResetDay = &v
			existing.Quota.ResetDaySource = "manual"
		} else {
			existing.Quota.ResetDay = nil
			existing.Quota.ResetDaySource = ""
		}
		populateSubscriptionStats(&existing, existing.CachePath)
		if err := d.subs.Upsert(existing); err != nil {
			return nil, err
		}
		pkg := nonEmptyStr(d.plat.Gateway.cfg.UCIPackage, "netfleet")
		uciBin := d.plat.Gateway.cfg.UCIBin
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+"=subscription")
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".name="+existing.Name)
		if existing.Alias != "" {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".alias="+existing.Alias)
		} else {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "delete", pkg+"."+id+".alias")
		}
		if existing.URL != "" {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".url="+existing.URL)
		}
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".user_agent="+existing.UserAgent)
		_, _ = d.plat.Runner.Run(ctx, uciBin, "commit", pkg)
		return d.subscriptionsGet(ctx), nil
	}

	var items []subscriptions.Source
	if json.Unmarshal(raw, &items) != nil {
		var obj struct {
			Subscriptions []subscriptions.Source `json:"subscriptions"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, errors.New("invalid_subscriptions")
		}
		items = obj.Subscriptions
	}
	for _, s := range items {
		if !regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`).MatchString(s.ID) {
			return nil, errors.New("invalid_subscription_id")
		}
		s.CachePath = filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		populateSubscriptionStats(&s, s.CachePath)
		if err := d.subs.Upsert(s); err != nil {
			return nil, err
		}
	}
	return map[string]any{"saved": true, "subscriptions": d.subs.List()}, nil
}

func (d *Daemon) onboardingGet(ctx context.Context) map[string]any {
	_, _, err := d.store.Read()
	return map[string]any{
		"configured":    err == nil,
		"backend":       d.plat.BackendKind(),
		"subscriptions": d.subs.List(),
	}
}

func (d *Daemon) onboardingApply(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	var req struct {
		Target        string                 `json:"target"`
		Subscriptions []subscriptions.Source `json:"subscriptions"`
	}
	_ = json.Unmarshal(raw, &req)
	for _, s := range req.Subscriptions {
		s.Enabled = true
		s.CachePath = filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		populateSubscriptionStats(&s, s.CachePath)
		if err := d.subs.Upsert(s); err != nil {
			d.mu.Unlock()
			return nil, err
		}
	}
	var inputs []policy.DiscoverInput
	for _, s := range d.subs.List() {
		if !s.Enabled {
			continue
		}
		var names []string
		subPath := filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		if sub, err := compiler.ParseSubscriptionFile(subPath, s.ID, nonEmptyStr(s.Section, s.ID)); err == nil {
			for _, n := range sub.Nodes {
				names = append(names, n.Name)
			}
		}
		var qPtr *policy.Quota
		if s.Quota.State != "" || s.Quota.TotalBytes != nil || s.Quota.RemainingBytes != nil {
			var expPtr, rdsPtr *string
			if s.Quota.ExpiresAt != "" {
				exp := s.Quota.ExpiresAt
				expPtr = &exp
			}
			if s.Quota.ResetDaySource != "" {
				rds := s.Quota.ResetDaySource
				rdsPtr = &rds
			}
			qPtr = &policy.Quota{
				State:          s.Quota.State,
				RemainingBytes: s.Quota.RemainingBytes,
				TotalBytes:     s.Quota.TotalBytes,
				ExpiresAt:      expPtr,
				ResetDay:       s.Quota.ResetDay,
				ResetDaySource: rdsPtr,
			}
		}
		inputs = append(inputs, policy.DiscoverInput{ID: s.ID, Section: nonEmptyStr(s.Section, s.ID), Quota: qPtr, NodeNames: names})
	}
	target := nonEmptyStr(req.Target, "openwrt")
	doc, recognized, err := policy.SynthesizePolicy(target, "file:Original.json", inputs, nil, nil)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	rev, err := d.store.Write(doc, "")
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(doc, rev)
	hasBase := d.base != nil
	d.mu.Unlock()
	if hasBase {
		_ = d.compileAndReloadUnderBG(ctx, d.currentGeneration(), doc, false)
	}
	return map[string]any{"configured": true, "recognized": recognized, "revision": rev}, nil
}
