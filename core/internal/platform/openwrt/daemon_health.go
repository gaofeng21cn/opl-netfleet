package openwrt

import (
	"context"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const fastHealthRecheckInterval = 15 * time.Second

func healthStreakKey(egressID, leaf string) string {
	return egressID + "\x00" + leaf
}

func (d *Daemon) hasHealthStreakForLeafLocked(leaf string) bool {
	suffix := "\x00" + leaf
	for k, streak := range d.healthStreaks {
		if streak > 0 && strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

func (d *Daemon) hasActiveHealthStreak() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, streak := range d.healthStreaks {
		if streak > 0 {
			return true
		}
	}
	return false
}

func (d *Daemon) automationLoop(ctx context.Context) {
	pollEvery := d.opts.PollInterval
	if pollEvery <= 0 {
		pollEvery = 15 * time.Second
	}
	pollTick := time.NewTicker(pollEvery)
	defer pollTick.Stop()
	lastSelect := time.Time{}
	lastRefresh := time.Time{}
	lastBundleFeedCheck := time.Time{}
	startup := true
	for {
		_ = d.runBackground(ctx, func(cycle context.Context, generation uint64) error {
			return d.automationCycle(cycle, generation, startup, &lastSelect, &lastRefresh)
		})
		if !startup {
			if d.ruleBundle != nil && (d.siteSync == nil || !d.siteSync.Status(ctx).Connected) {
				if lastBundleFeedCheck.IsZero() || time.Since(lastBundleFeedCheck) >= 12*time.Hour {
					lastBundleFeedCheck = time.Now()
					_ = d.runBackground(ctx, func(cycle context.Context, generation uint64) error {
						feed := d.readReleaseFeed()
						bases, berr := allowedFeedURLs(feed)
						if berr != nil {
							return nil
						}
						for _, base := range bases {
							changed, loaded, ferr := d.ruleBundle.SyncFromReleaseFeed(cycle, base, feed.AllowInsecure)
							if ferr != nil {
								continue
							}
							if !changed {
								return nil
							}
							d.mu.Lock()
							prevBundle := d.snapshotBundleLocked()
							d.applyLoadedBundleLocked(loaded)
							curPol, _, rerr := d.store.Read()
							d.mu.Unlock()
							if rerr == nil && d.isRuntimeActive(cycle) {
								if cerr := d.compileAndReloadUnderBG(cycle, generation, curPol, true); cerr != nil {
									d.mu.Lock()
									d.restoreBundleLocked(prevBundle)
									d.mu.Unlock()
									return cerr
								}
							}
							return nil
						}
						return nil
					})
				}
			}
			d.maybeAutoUpgrade(ctx)
		}
		startup = false
		select {
		case <-ctx.Done():
			return
		case <-pollTick.C:
		}
	}
}

func (d *Daemon) automationCycle(ctx context.Context, generation uint64, startup bool, lastSelect, lastRefresh *time.Time) error {
	d.reconcileStartupActive(ctx)
	d.expireTemporaryCardsUnderBG(ctx, generation)

	now := d.now()
	d.mu.Lock()
	p, _, err := d.store.Read()
	manifestReady := d.manifest != nil
	runtimeActive := d.rec.Snapshot().Active
	healthInterval := d.healthInterval()
	qualInterval := d.qualificationInterval()
	d.mu.Unlock()
	if err != nil || !p.Main.Enabled {
		d.resetRuntimeHealth()
		return nil
	}

	if err := d.checkRuntimeHealth(ctx, generation, p); err != nil {
		return err
	}
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	if !manifestReady || !runtimeActive {
		return nil
	}
	if startup {
		d.maybePostUpgradeHotRecompile(ctx, generation, p)
	}
	d.samplePassiveTrafficSpeed(ctx, generation)
	if p.Automation.Enabled {
		selEvery := time.Duration(maxInt(p.Automation.SelectionIntervalSeconds, 300)) * time.Second
		if lastSelect.IsZero() || now.Sub(*lastSelect) >= selEvery {
			if err := d.runSelectionTargetUnderBG(ctx, generation, ""); err != nil {
				return err
			}
			*lastSelect = d.now()
		}
		if !startup && p.Automation.SubscriptionRefreshEnabled {
			refEvery := time.Duration(maxInt(p.Automation.SubscriptionRefreshIntervalSeconds, 1800)) * time.Second
			if lastRefresh.IsZero() || now.Sub(*lastRefresh) >= refEvery {
				if _, err := d.refreshSubscriptionsUnderBG(ctx, generation, ""); err != nil {
					fmt.Fprintf(os.Stderr, "netfleetd: subscription refresh failed: %v\n", err)
				}
				*lastRefresh = d.now()
			}
		}
	}
	effectiveHealthInterval := healthInterval
	if d.hasActiveHealthStreak() && effectiveHealthInterval > fastHealthRecheckInterval {
		effectiveHealthInterval = fastHealthRecheckInterval
	}
	if lastHealth := d.lastHealthCheck; lastHealth.IsZero() || now.Sub(lastHealth) >= effectiveHealthInterval {
		d.lastHealthCheck = now
		if err := d.checkActiveNodeHealth(ctx, generation); err != nil {
			return err
		}
	}
	d.mu.Lock()
	if d.lastQualCheck.IsZero() {
		d.lastQualCheck = now
		d.mu.Unlock()
	} else if now.Sub(d.lastQualCheck) >= qualInterval {
		d.lastQualCheck = now
		d.mu.Unlock()
		if err := d.checkActiveNodeQualification(ctx, generation); err != nil {
			return err
		}
	} else {
		d.mu.Unlock()
	}
	return nil
}

func (d *Daemon) needsPostUpgradeRecompileLocked() bool {
	if d.manifest == nil {
		return false
	}
	if d.plat.BuildVersion != "" && d.plat.BuildVersion != "dev" && d.manifest.BuiltByVersion != d.plat.BuildVersion {
		return true
	}
	if d.plat.BuildCommit != "" && d.manifest.BuiltByCommit != d.plat.BuildCommit {
		return true
	}
	if d.plat.RuleBundleVersion != "" && d.manifest.RuleBundleVersion != d.plat.RuleBundleVersion {
		return true
	}
	return false
}

func (d *Daemon) maybePostUpgradeHotRecompile(ctx context.Context, generation uint64, p policy.PolicyDocumentV3) {
	d.mu.Lock()
	if d.postUpgradeRecompileAttempted || !d.needsPostUpgradeRecompileLocked() {
		d.mu.Unlock()
		return
	}
	d.postUpgradeRecompileAttempted = true
	prevVersion := d.manifest.BuiltByVersion
	prevBundle := d.manifest.RuleBundleVersion
	d.mu.Unlock()

	if err := d.compileAndReloadUnderBG(ctx, generation, p, true); err != nil {
		fmt.Fprintf(os.Stderr, "netfleetd: post-upgrade hot recompile skipped/failed: %v\n", err)
		d.apiSrv.EmitEvent("runtime.post_upgrade_recompile_failed", "版本升级后自动热重编失败，继续沿用现有配置", map[string]any{
			"error": err.Error(),
		})
		return
	}
	d.apiSrv.EmitEvent("runtime.post_upgrade_recompiled", "检测到版本或规则包升级，已完成无感热重编", map[string]any{
		"previous_version":     prevVersion,
		"version":              d.plat.BuildVersion,
		"previous_rule_bundle": prevBundle,
		"rule_bundle_version":  d.plat.RuleBundleVersion,
	})
}

func (d *Daemon) resetRuntimeHealth() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runtimeHealth.Reset()
}

func (d *Daemon) checkRuntimeHealth(ctx context.Context, generation uint64, p policy.PolicyDocumentV3) error {
	readyFn := d.runtimeReady
	if readyFn == nil {
		readyFn = d.plat.Ready
	}
	ready, _ := readyFn(ctx)
	now := d.runtimeNow()
	if now.IsZero() {
		now = time.Now()
	}
	d.mu.Lock()
	if !d.runtimeRecoveryAt.IsZero() && now.Sub(d.runtimeRecoveryAt) < d.runtimeRecoveryCooldown {
		d.mu.Unlock()
		return nil
	}
	trigger := d.runtimeHealth.Observe(ready, d.runtimeGraceLocked(p), now)
	if trigger {
		d.runtimeRecoveryAt = now
	}
	d.mu.Unlock()
	if !trigger {
		return nil
	}
	d.mu.Lock()
	grace := d.runtimeGraceLocked(p)
	d.mu.Unlock()
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.apiSrv.EmitEvent("runtime.recovery_triggered", "运行时连续未就绪，已触发恢复", map[string]any{
		"grace_seconds": int(grace / time.Second),
	})
	ref := p.RecoveryProfile.Ref
	if ref == "" {
		ref = "file:Original.json"
	}
	err := d.rec.Recover(ctx, ref, "runtime_grace_exceeded")
	if err != nil {
		d.apiSrv.EmitEvent("runtime.recovery_failed", "运行时恢复失败", map[string]any{"error": err.Error()})
		return err
	}
	return nil
}

func (d *Daemon) runtimeGraceLocked(p policy.PolicyDocumentV3) time.Duration {
	seconds := p.Automation.RuntimeGraceSeconds
	if seconds <= 0 {
		seconds = 45
	}
	return time.Duration(seconds) * time.Second
}

func (d *Daemon) checkActiveNodeHealth(ctx context.Context, generation uint64) error {
	d.mu.Lock()
	routes := d.rec.Snapshot().Routes
	manifest := d.manifest
	if manifest == nil {
		d.mu.Unlock()
		return nil
	}
	man := *manifest
	probeFn := d.healthProbe
	d.mu.Unlock()

	nodesByFull := map[string]compiler.ManifestNode{}
	for _, n := range man.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	leafEgresses := map[string][]string{}
	activeNodes := map[string]prober.Node{}
	for _, route := range routes {
		if route.DataPath != "preferred" || route.SelectedLeaf == "" {
			continue
		}
		if route.EgressID != "" && !slices.Contains(leafEgresses[route.SelectedLeaf], route.EgressID) {
			leafEgresses[route.SelectedLeaf] = append(leafEgresses[route.SelectedLeaf], route.EgressID)
		}
		if _, exists := activeNodes[route.SelectedLeaf]; exists {
			continue
		}
		mn, ok := nodesByFull[route.SelectedLeaf]
		if !ok {
			continue
		}
		activeNodes[route.SelectedLeaf] = prober.Node{
			ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID,
			Server: mn.Server, RegionID: mn.RegionID, Role: mn.Role,
			InUse: true,
		}
	}
	if len(activeNodes) == 0 {
		return nil
	}
	nodes := make([]prober.Node, 0, len(activeNodes))
	for _, n := range activeNodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].UID < nodes[j].UID })

	now := d.now()
	var results map[string]bool
	var err error
	if probeFn != nil {
		results, err = probeFn(ctx, nodes)
		if err == nil {
			for _, n := range nodes {
				full := compiler.NodeName(n.ProviderID, n.Name)
				if results[full] {
					d.health.ObserveSuccess(n.UID, 0, false, now)
				} else {
					d.health.ObserveFailure(n.UID, now)
				}
			}
		}
	} else {
		results, err = d.probeActiveNodes(ctx, nodes)
	}
	if err != nil {
		return err
	}
	type reselectTarget struct {
		egressID   string
		leaf       string
		uid        string
		providerID string
		regionID   string
		failures   int
		degraded   bool
	}
	activeProviders := make([]string, 0, len(nodes))
	activeRegions := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.ProviderID != "" {
			activeProviders = append(activeProviders, n.ProviderID)
		}
		if n.RegionID != "" {
			activeRegions = append(activeRegions, n.RegionID)
		}
	}
	if d.ledger != nil {
		d.ledger.ObserveActiveTick(activeProviders, activeRegions, 45, now)
		_ = d.ledger.Flush(false)
	}
	quotaByProv := map[string]string{}
	if d.subs != nil {
		for _, s := range d.subs.List() {
			if s.Quota.State != "" {
				quotaByProv[s.ID] = s.Quota.State
				if s.Section != "" {
					quotaByProv[s.Section] = s.Quota.State
				}
			}
		}
	}
	api.RecordTimelineTickWithQuota(d.health, &man, quotaByProv, now)
	var toReselect []reselectTarget
	d.mu.Lock()
	for _, n := range nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		egresses := leafEgresses[full]
		if results[full] {
			for _, egressID := range egresses {
				d.healthStreaks[healthStreakKey(egressID, full)] = 0
			}
			continue
		}
		degraded := n.UID != "" && d.health.IsDegraded(n.UID, now)
		for _, egressID := range egresses {
			skey := healthStreakKey(egressID, full)
			d.healthStreaks[skey]++
			streak := d.healthStreaks[skey]
			if streak < 2 && !degraded {
				continue
			}
			if last := d.healthFailoverAt[egressID]; !last.IsZero() && now.Sub(last) < d.healthCooldown {
				continue
			}
			d.healthFailoverAt[egressID] = now
			d.healthStreaks[skey] = 0
			toReselect = append(toReselect, reselectTarget{
				egressID: egressID, leaf: full, uid: n.UID, providerID: n.ProviderID, regionID: n.RegionID,
				failures: streak, degraded: degraded,
			})
		}
	}
	d.mu.Unlock()

	for _, item := range toReselect {
		if cerr := d.commitGeneration(generation); cerr != nil {
			return cerr
		}
		nodeKey := nonEmptyStr(item.uid, item.leaf)
		if d.ledger.ObserveFailoverForNode(item.providerID, item.regionID, nodeKey, now) {
			d.health.ObserveFailoverWithProvider(item.uid, item.providerID, now)
			d.health.RecordTimelineFailover(item.providerID, item.regionID, now)
		}
		msg := "活动节点连续健康检查失败，已触发定向重选"
		detail := map[string]any{
			"egress_id": item.egressID, "leaf": item.leaf, "failures": item.failures,
		}
		if item.degraded && item.failures < 2 {
			msg = "活动节点间歇异常且稳定性已降级，已触发定向重选"
			detail["trigger"] = "intermittent_degraded"
		}
		d.apiSrv.EmitEvent("egress.failover", msg, detail)
		if d.healthReselect != nil {
			err = errors.Join(err, d.healthReselect(ctx, generation, item.egressID))
		} else {
			err = errors.Join(err, d.runSelectionTargetUnderBG(ctx, generation, item.egressID))
		}
	}
	return err
}

func (d *Daemon) checkActiveNodeQualification(ctx context.Context, generation uint64) error {
	p, _, err := d.store.Read()
	if err != nil || !p.Main.Enabled {
		return nil
	}
	d.mu.Lock()
	manifest := d.manifest
	slotPool := d.slotPool
	probesPkg := d.probes
	qualFn := d.qualCheckFn
	reselectFn := d.healthReselect
	if qualFn == nil && manifest != nil && slotPool == nil && len(manifest.Slots) > 0 {
		d.ensureRuntimeClientsLocked(ctx)
		manifest = d.manifest
		slotPool = d.slotPool
	}
	d.mu.Unlock()
	if manifest == nil {
		return nil
	}
	man := *manifest

	var denials []reconciler.ActiveQualificationDenial
	if qualFn != nil {
		denials, err = qualFn(ctx, generation)
	} else {
		if slotPool == nil {
			return nil
		}
		probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.3.0"}
		if probesPkg != nil {
			probes = *probesPkg
		}
		probes = prober.MergePackage(probes, p.ServiceProbes)
		dp := prober.DefaultDebouncePolicy()
		dp.Now = d.now
		if sel := p.EffectiveSelection(); sel.UnknownGraceRounds > 0 {
			dp.UnknownGraceLimit = sel.UnknownGraceRounds
		}
		denials, err = d.rec.CheckActiveQualifications(ctx, reconciler.ActiveQualificationOptions{
			Policy:   p,
			Manifest: man,
			Probes:   probes,
			Health:   d.health,
			SlotPool: slotPool,
			Debounce: dp,
			Now:      d.now,
			Abort:    func() bool { return d.currentGeneration() != generation },
		})
	}
	if err != nil || len(denials) == 0 {
		return err
	}

	now := d.now()
	var targets []reconciler.ActiveQualificationDenial
	d.mu.Lock()
	for _, item := range denials {
		if item.EgressID == "" {
			continue
		}
		if last := d.healthFailoverAt[item.EgressID]; !last.IsZero() && now.Sub(last) < d.healthCooldown {
			continue
		}
		d.healthFailoverAt[item.EgressID] = now
		targets = append(targets, item)
	}
	d.mu.Unlock()

	for _, item := range targets {
		if cerr := d.commitGeneration(generation); cerr != nil {
			return cerr
		}
		nodeKey := nonEmptyStr(item.NodeUID, item.Leaf)
		if d.ledger != nil && d.ledger.ObserveFailoverForNode(item.ProviderID, item.RegionID, nodeKey, now) {
			// Keep global transport FailEWMA clean for service-specific geo denials; only penalize on UnknownExceeded timeouts.
			if item.UnknownExceeded {
				d.health.ObserveFailoverWithProvider(item.NodeUID, item.ProviderID, now)
			}
			d.health.RecordTimelineFailover(item.ProviderID, item.RegionID, now)
		}
		msg := "活动节点服务资格实测被拒，已触发同区优先重选"
		trigger := "qualification_denied"
		if item.UnknownExceeded {
			msg = "活动节点服务资格连续探测超时，已触发同区优先重选"
			trigger = "qualification_unknown_exceeded"
		}
		d.apiSrv.EmitEvent("egress.failover", msg, map[string]any{
			"egress_id": item.EgressID,
			"leaf":      item.Leaf,
			"probe_id":  item.ProbeID,
			"reason":    item.Reason,
			"trigger":   trigger,
		})
		if reselectFn != nil {
			err = errors.Join(err, reselectFn(ctx, generation, item.EgressID))
		} else {
			err = errors.Join(err, d.runSelectionTargetUnderBG(ctx, generation, item.EgressID))
		}
	}
	return err
}

func (d *Daemon) egressUsesLeaf(egressID, leaf string) bool {
	if egressID == "" || leaf == "" {
		return false
	}
	for _, r := range d.rec.Snapshot().Routes {
		if r.EgressID == egressID && r.DataPath == "preferred" && r.SelectedLeaf == leaf {
			return true
		}
	}
	return false
}

func (d *Daemon) samplePassiveTrafficSpeed(ctx context.Context, generation uint64) {
	if d.speedTracker == nil {
		return
	}
	d.mu.Lock()
	manifest := d.manifest
	slotPool := d.slotPool
	if manifest == nil {
		d.mu.Unlock()
		return
	}
	man := *manifest
	d.mu.Unlock()

	client, err := d.plat.ControllerClient(ctx)
	if err != nil || client == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	conns, cerr := client.GetConnections(cctx)
	cancel()
	if cerr != nil {
		return
	}
	nodesByFull := make(map[string]compiler.ManifestNode, len(man.Nodes))
	for _, n := range man.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	now := d.now()
	choked := d.speedTracker.Sample(conns, nodesByFull, d.health, d.ledger.ObservePeakBandwidth, now)
	if len(choked) == 0 || slotPool == nil {
		return
	}
	leafEgresses := d.activeLeafRoutes()
	mn := choked[0]
	full := compiler.NodeName(mn.ProviderID, mn.Name)
	egresses := leafEgresses[full]
	if len(egresses) == 0 {
		return
	}
	bps, _, perr := slotPool.ProbeBandwidth(ctx, prober.Node{ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID}, prober.DefaultBandwidthProbeURL, prober.DefaultBandwidthProbeBytes, 2500*time.Millisecond, nil)
	if perr != nil || bps <= 0 {
		return
	}
	d.health.ObserveBandwidthSample(mn.UID, bps, true, now)
	if bps >= prober.BandwidthThrottleThresholdBps {
		d.ledger.ObservePeakBandwidth(mn.ProviderID, mn.RegionID, mn.UID, bps, now)
		return
	}
	var targets []string
	d.mu.Lock()
	for _, egID := range egresses {
		if last := d.healthFailoverAt[egID]; !last.IsZero() && now.Sub(last) < d.healthCooldown {
			continue
		}
		d.healthFailoverAt[egID] = now
		targets = append(targets, egID)
	}
	d.mu.Unlock()
	for _, egID := range targets {
		if d.commitGeneration(generation) != nil {
			return
		}
		nodeKey := nonEmptyStr(mn.UID, full)
		if d.ledger.ObserveFailoverForNode(mn.ProviderID, mn.RegionID, nodeKey, now) {
			d.health.ObserveFailoverWithProvider(mn.UID, mn.ProviderID, now)
			d.health.RecordTimelineFailover(mn.ProviderID, mn.RegionID, now)
		}
		d.apiSrv.EmitEvent("egress.failover", "活动节点实测吞吐受限，已触发高速节点重选", map[string]any{
			"egress_id": egID, "leaf": full, "measured_bps": bps, "trigger": "bandwidth_choke",
		})
		_ = d.runSelectionTargetUnderBG(ctx, generation, egID)
	}
}

func (d *Daemon) activeLeafRoutes() map[string][]string {
	routes := d.rec.Snapshot().Routes
	out := map[string][]string{}
	for _, r := range routes {
		if r.DataPath != "preferred" || r.SelectedLeaf == "" || r.EgressID == "" {
			continue
		}
		if !slices.Contains(out[r.SelectedLeaf], r.EgressID) {
			out[r.SelectedLeaf] = append(out[r.SelectedLeaf], r.EgressID)
		}
	}
	return out
}

func (d *Daemon) probeActiveNodes(ctx context.Context, nodes []prober.Node) (map[string]bool, error) {
	client, err := d.plat.ControllerClient(ctx)
	if err != nil || client == nil {
		return nil, err
	}
	timeout := d.opts.Layer1Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	now := d.now()
	suspiciousUIDs := map[string]bool{}
	anySuspicious := false
	d.mu.Lock()
	for _, n := range nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		if d.hasHealthStreakForLeafLocked(full) && n.UID != "" {
			suspiciousUIDs[n.UID] = true
			anySuspicious = true
		}
	}
	d.mu.Unlock()
	if !anySuspicious && d.health != nil {
		for _, n := range nodes {
			if n.UID != "" && d.health.EffectiveFail(n.UID, now) >= 0.15 {
				anySuspicious = true
				break
			}
		}
	}
	budget := timeout
	if anySuspicious {
		budget = timeout * 2
	}
	probeCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var resultsMu sync.Mutex
	results := make(map[string]bool, len(nodes))
	_ = prober.RunActiveLayer1(probeCtx, client.Client, client.BaseURL, nodes, prober.Layer1Config{
		GlobalConcurrency: len(nodes), PerProviderConcurrency: len(nodes), Secret: client.Secret, Timeout: timeout, Now: d.now,
	}, d.health, suspiciousUIDs, func(sample prober.Sample) {
		full := compiler.NodeName(sample.Node.ProviderID, sample.Node.Name)
		avail := sample.State == prober.Available
		resultsMu.Lock()
		results[full] = avail
		resultsMu.Unlock()
	})
	return results, nil
}
