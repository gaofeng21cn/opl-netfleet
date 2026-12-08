package api

import (
	"math"
	"sort"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/evidence"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

const maxRegionProjectedNodes = 20

type stabilityNodeView struct {
	UID              string   `json:"uid"`
	Name             string   `json:"name"`
	ProviderID       string   `json:"provider_id"`
	Role             string   `json:"role"`
	ActiveEgresses   []string `json:"active_egresses"`
	Available        bool     `json:"available"`
	Degraded         bool     `json:"degraded"`
	Throttled        bool     `json:"throttled,omitempty"`
	State            string   `json:"state"` // healthy | degraded | down | exhausted | unknown
	RawDelayMS       *int     `json:"raw_delay_ms,omitempty"`
	JitterMS         int      `json:"jitter_ms"`
	NodePenaltyMS    int      `json:"node_penalty_ms"`
	ProvPenaltyMS    int      `json:"provider_penalty_ms"`
	BandwidthDeltaMS int      `json:"bandwidth_delta_ms,omitempty"`
	PeakBps          *int64   `json:"peak_bps,omitempty"`
	EffectiveDelay   *int     `json:"effective_delay_ms,omitempty"`
	FailEff          float64  `json:"fail_eff"`
	BucketLabel      string   `json:"bucket_label"`
}

type stabilityEntityAcc struct {
	totalNodes       int
	exhaustedNodes   int
	availNodes       int
	healthyNodes     int
	degradedNodes    int
	healthyProviders map[string]bool
	bestHealthyEff   int
	bestHealthyRaw   int
	bestAnyEff       int
	bestAnyRaw       int
	maxPeakBps       int64
	nodes            []stabilityNodeView
}

type stabilityContext struct {
	now          time.Time
	active       bool
	health       *prober.HealthTable
	ledger       *evidence.Ledger
	quotaByProv  map[string]string
	byProvider   map[string]*stabilityEntityAcc
	byRegion     map[string]*stabilityEntityAcc
	activeLeaves map[string][]string
}

func newStabilityContext(active bool, manifest *compiler.Manifest, health *prober.HealthTable, ledger *evidence.Ledger, routeByID map[string]reconciler.RouteState, egressDisplayNames map[string]string, quotaByProv map[string]string, now time.Time) *stabilityContext {
	if now.IsZero() {
		now = time.Now()
	}
	sc := &stabilityContext{
		now:          now,
		active:       active,
		health:       health,
		ledger:       ledger,
		quotaByProv:  quotaByProv,
		byProvider:   map[string]*stabilityEntityAcc{},
		byRegion:     map[string]*stabilityEntityAcc{},
		activeLeaves: map[string][]string{},
	}
	for _, rs := range routeByID {
		if rs.DataPath != "preferred" || rs.SelectedLeaf == "" || rs.EgressID == "" {
			continue
		}
		label := egressDisplayNames[rs.EgressID]
		if label == "" {
			label = rs.EgressID
		}
		exists := false
		for _, cur := range sc.activeLeaves[rs.SelectedLeaf] {
			if cur == label {
				exists = true
				break
			}
		}
		if !exists {
			sc.activeLeaves[rs.SelectedLeaf] = append(sc.activeLeaves[rs.SelectedLeaf], label)
		}
	}
	for leaf := range sc.activeLeaves {
		sort.Strings(sc.activeLeaves[leaf])
	}
	if manifest == nil {
		return sc
	}

	ensureAcc := func(m map[string]*stabilityEntityAcc, id string) *stabilityEntityAcc {
		if id == "" {
			return nil
		}
		a := m[id]
		if a == nil {
			a = &stabilityEntityAcc{healthyProviders: map[string]bool{}}
			m[id] = a
		}
		return a
	}

	for _, mn := range manifest.Nodes {
		provExhausted := quotaByProv[mn.ProviderID] == "exhausted"
		pa := ensureAcc(sc.byProvider, mn.ProviderID)
		ra := ensureAcc(sc.byRegion, mn.RegionID)
		if pa != nil {
			if provExhausted {
				pa.exhaustedNodes++
			} else {
				pa.totalNodes++
			}
		}
		if ra != nil {
			if provExhausted {
				ra.exhaustedNodes++
			} else {
				ra.totalNodes++
			}
		}
		full := compiler.NodeName(mn.ProviderID, mn.Name)
		activeOn := sc.activeLeaves[full]
		if activeOn == nil {
			activeOn = []string{}
		}

		var (
			hasSample bool
			avail     bool
			rawDelay  int
			effDelay  int
			degraded  bool
			throttled bool
			jitterMS  int
			nodePenMS int
			provPenMS int
			bwDeltaMS int
			peakBps   int64
			failEff   float64
		)
		if !provExhausted {
			if health != nil {
				if smp, ok := health.Get(mn.UID); ok {
					hasSample = true
					avail = smp.State == prober.Available
					rawDelay = smp.DelayMS
				} else if mn.DelayMS > 0 {
					rawDelay = mn.DelayMS
				}
				failEff = health.EffectiveFail(mn.UID, now)
				effDelay, degraded, _, jitterMS, nodePenMS, provPenMS = health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, rawDelay, now)
				effPeak, histMax, _, bDelta, bThrot := health.BandwidthInfo(mn.UID, now)
				bwDeltaMS = bDelta
				throttled = bThrot
				peakBps = effPeak
				if histMax > peakBps {
					peakBps = histMax
				}
			} else if mn.DelayMS > 0 {
				rawDelay = mn.DelayMS
				effDelay = mn.DelayMS
			}
		}

		nodeState := "unknown"
		bucketLabel := "待采样"
		roleText := "主用"
		if mn.Role == "reserve" {
			roleText = "备用"
		}
		if provExhausted {
			nodeState = "exhausted"
			bucketLabel = "流量耗尽 · " + roleText
		} else if avail {
			if degraded {
				nodeState = "degraded"
				if throttled {
					bucketLabel = "限速降级 · " + roleText
				} else {
					bucketLabel = "降级 · " + roleText
				}
			} else {
				nodeState = "healthy"
				bucketLabel = "健康 · " + roleText
			}
		} else if hasSample {
			nodeState = "down"
			bucketLabel = "不可用 · " + roleText
		}

		var rawPtr, effPtr *int
		if rawDelay > 0 {
			v := rawDelay
			rawPtr = &v
		}
		if avail && effDelay > 0 {
			v := effDelay
			effPtr = &v
		}
		var peakPtr *int64
		if peakBps > 0 {
			v := peakBps
			peakPtr = &v
		}

		view := stabilityNodeView{
			UID:              mn.UID,
			Name:             mn.Name,
			ProviderID:       mn.ProviderID,
			Role:             nonEmptyString(mn.Role, "primary"),
			ActiveEgresses:   activeOn,
			Available:        avail,
			Degraded:         degraded,
			Throttled:        throttled,
			State:            nodeState,
			RawDelayMS:       rawPtr,
			JitterMS:         jitterMS,
			NodePenaltyMS:    nodePenMS,
			ProvPenaltyMS:    provPenMS,
			BandwidthDeltaMS: bwDeltaMS,
			PeakBps:          peakPtr,
			EffectiveDelay:   effPtr,
			FailEff:          math.Round(failEff*1000) / 1000,
			BucketLabel:      bucketLabel,
		}

		if !provExhausted {
			recordEntity := func(a *stabilityEntityAcc, countProvider bool) {
				if a == nil {
					return
				}
				if peakBps > a.maxPeakBps {
					a.maxPeakBps = peakBps
				}
				if avail {
					a.availNodes++
					if degraded {
						a.degradedNodes++
					} else {
						a.healthyNodes++
						if countProvider && mn.ProviderID != "" {
							a.healthyProviders[mn.ProviderID] = true
						}
						if effDelay > 0 && (a.bestHealthyEff == 0 || effDelay < a.bestHealthyEff) {
							a.bestHealthyEff = effDelay
							a.bestHealthyRaw = rawDelay
						}
					}
					if effDelay > 0 && (a.bestAnyEff == 0 || effDelay < a.bestAnyEff) {
						a.bestAnyEff = effDelay
						a.bestAnyRaw = rawDelay
					}
				}
			}
			recordEntity(pa, false)
			recordEntity(ra, true)
		}
		if ra != nil {
			ra.nodes = append(ra.nodes, view)
		}
	}

	for _, ra := range sc.byRegion {
		sort.SliceStable(ra.nodes, func(i, j int) bool {
			ni, nj := ra.nodes[i], ra.nodes[j]
			ai, aj := len(ni.ActiveEgresses) > 0, len(nj.ActiveEgresses) > 0
			if ai != aj {
				return ai
			}
			tier := func(n stabilityNodeView) int {
				if n.Available && !n.Degraded {
					if n.Role == "primary" {
						return 0
					}
					return 1
				}
				if n.Available {
					return 2
				}
				if n.State == "down" {
					return 3
				}
				if n.State == "exhausted" {
					return 4
				}
				return 5
			}
			ti, tj := tier(ni), tier(nj)
			if ti != tj {
				return ti < tj
			}
			di, dj := math.MaxInt, math.MaxInt
			if ni.EffectiveDelay != nil {
				di = *ni.EffectiveDelay
			}
			if nj.EffectiveDelay != nil {
				dj = *nj.EffectiveDelay
			}
			if di != dj {
				return di < dj
			}
			if ni.ProviderID != nj.ProviderID {
				return ni.ProviderID < nj.ProviderID
			}
			return ni.Name < nj.Name
		})
		if len(ra.nodes) > maxRegionProjectedNodes {
			ra.nodes = ra.nodes[:maxRegionProjectedNodes]
		}
	}
	return sc
}

func entityStabilityState(active bool, a *stabilityEntityAcc, provPenMS int, quotaExhausted bool) string {
	if quotaExhausted {
		return "exhausted"
	}
	if !active || a == nil {
		return "unknown"
	}
	if a.totalNodes == 0 {
		if a.exhaustedNodes > 0 {
			return "exhausted"
		}
		return "unknown"
	}
	if a.availNodes == 0 {
		return "down"
	}
	if a.healthyNodes == 0 {
		return "degraded"
	}
	if provPenMS > 0 || a.degradedNodes > 0 || (a.availNodes*2 <= a.totalNodes && a.totalNodes >= 2) {
		return "warning"
	}
	return "healthy"
}

// RecordRoundEvidence aggregates post-selection health & probe verdicts into the
// 2-hour memory timeline rings and 30-day persistent reputation ledger.
func RecordRoundEvidence(health *prober.HealthTable, ledger *evidence.Ledger, man *compiler.Manifest, routes []reconciler.RouteState, now time.Time) {
	RecordRoundEvidenceWithQuota(health, ledger, man, routes, nil, now)
}

// RecordRoundEvidenceWithQuota aggregates post-selection health & probe verdicts while
// exempting quota-exhausted providers from false downtime rounds and region denominators.
func RecordRoundEvidenceWithQuota(health *prober.HealthTable, ledger *evidence.Ledger, man *compiler.Manifest, routes []reconciler.RouteState, quotaByProv map[string]string, now time.Time) {
	if health == nil || man == nil {
		return
	}
	outcomes := make([]evidence.ProbeOutcome, 0, len(routes))
	for _, r := range routes {
		if r.DataPath != "preferred" || (r.ProviderID == "" && r.RegionID == "") {
			continue
		}
		if r.Qualification == "" || r.Qualification == prober.Unknown {
			continue
		}
		passed := 0
		if r.Qualification == prober.Passed {
			passed = 1
		}
		outcomes = append(outcomes, evidence.ProbeOutcome{
			ProviderID: r.ProviderID,
			RegionID:   r.RegionID,
			Total:      1,
			Passed:     passed,
		})
	}
	evidence.RecordSelectionRoundWithQuota(health, ledger, man, outcomes, quotaByProv, now)
}

// RecordTimelineTickWithQuota updates the 2-hour 5-minute timeline rings during routine
// 45-second health checks or targeted failovers so the 2h SLA strip stays continuous.
func RecordTimelineTickWithQuota(health *prober.HealthTable, man *compiler.Manifest, quotaByProv map[string]string, now time.Time) {
	evidence.RecordContinuousTimelineWithQuota(health, man, quotaByProv, now)
}

func (sc *stabilityContext) egressStabilityFieldsForUID(nodeUID, providerID string, rawDelayMS int) map[string]any {
	var (
		effPtr    any
		peakPtr   any
		degraded  bool
		throttled bool
		state     = "unknown"
		jitterMS  int
		nodePenMS int
		provPenMS int
	)
	if sc.health != nil {
		if providerID != "" {
			provPenMS = sc.health.ProviderPenaltyMS(providerID, sc.now)
		}
		if nodeUID != "" {
			eff, deg, _, j, np, pp := sc.health.EffectiveDelayWithProvider(nodeUID, providerID, rawDelayMS, sc.now)
			if eff > 0 {
				effPtr = eff
			}
			degraded = deg
			jitterMS = j
			nodePenMS = np
			provPenMS = pp
			effPeak, histMax, _, _, bThrot := sc.health.BandwidthInfo(nodeUID, sc.now)
			throttled = bThrot
			pk := effPeak
			if histMax > pk {
				pk = histMax
			}
			if pk > 0 {
				peakPtr = pk
			}
			if deg {
				state = "degraded"
			} else if pp > 0 {
				state = "warning"
			} else if eff > 0 {
				state = "healthy"
			}
		}
	} else if rawDelayMS > 0 {
		effPtr = rawDelayMS
		state = "healthy"
	}
	out := map[string]any{
		"effective_delay_ms":  effPtr,
		"degraded":            degraded,
		"throttled":           throttled,
		"stability_state":     state,
		"jitter_ms":           jitterMS,
		"penalty_ms":          nodePenMS + provPenMS,
		"provider_penalty_ms": provPenMS,
	}
	if peakPtr != nil {
		out["peak_bps"] = peakPtr
	}
	return out
}

func (sc *stabilityContext) providerStability(pid, role string) map[string]any {
	pa := sc.byProvider[pid]
	quotaExhausted := sc.quotaByProv[pid] == "exhausted"
	var provPenMS int
	var failEWMA float64
	timeline := []prober.TimelineSlot{}
	if sc.health != nil {
		provPenMS = sc.health.ProviderPenaltyMS(pid, sc.now)
		failEWMA = math.Round(sc.health.ProviderFailEWMA(pid, sc.now)*1000) / 1000
		timeline = sc.health.Timeline2h("provider", pid, sc.now)
		if quotaExhausted {
			cleaned := make([]prober.TimelineSlot, len(timeline))
			copy(cleaned, timeline)
			for i := range cleaned {
				if cleaned[i].State == "down" && cleaned[i].HealthyNodes == 0 && cleaned[i].BestEffectiveMS == 0 && cleaned[i].FailoverCount == 0 {
					cleaned[i].State = "unknown"
				}
			}
			timeline = cleaned
		}
	}
	var bestEffPtr, bestRawPtr, peakPtr any
	var healthyNodes, degradedNodes int
	var maxPeak int64
	if pa != nil {
		healthyNodes = pa.healthyNodes
		degradedNodes = pa.degradedNodes
		maxPeak = pa.maxPeakBps
		eff, raw := pa.bestHealthyEff, pa.bestHealthyRaw
		if eff == 0 {
			eff, raw = pa.bestAnyEff, pa.bestAnyRaw
		}
		if eff > 0 {
			bestEffPtr = eff
		}
		if raw > 0 {
			bestRawPtr = raw
		}
	}
	var ledgerSum *evidence.ReputationSummary
	if sc.ledger != nil {
		sum := sc.ledger.ProviderSummaryWithQuota(pid, role, quotaExhausted, sc.now)
		ledgerSum = &sum
		if sum.PeakBandwidthBps != nil && *sum.PeakBandwidthBps > maxPeak {
			maxPeak = *sum.PeakBandwidthBps
		}
	}
	if maxPeak > 0 {
		peakPtr = maxPeak
	}
	out := map[string]any{
		"state":                   entityStabilityState(sc.active, pa, provPenMS, quotaExhausted),
		"best_effective_delay_ms": bestEffPtr,
		"best_raw_delay_ms":       bestRawPtr,
		"peak_bps":                peakPtr,
		"healthy_node_count":      healthyNodes,
		"degraded_node_count":     degradedNodes,
		"provider_penalty_ms":     provPenMS,
		"failover_ewma":           failEWMA,
		"timeline_2h":             timeline,
	}
	if ledgerSum != nil {
		out["ledger_30d"] = *ledgerSum
	}
	return out
}

func (sc *stabilityContext) regionStability(rid string) map[string]any {
	ra := sc.byRegion[rid]
	timeline := []prober.TimelineSlot{}
	if sc.health != nil {
		timeline = sc.health.Timeline2h("region", rid, sc.now)
	}
	var bestEffPtr, bestRawPtr, peakPtr any
	var healthyNodes, degradedNodes, healthyProviders int
	var maxPeak int64
	nodes := []stabilityNodeView{}
	if ra != nil {
		healthyNodes = ra.healthyNodes
		degradedNodes = ra.degradedNodes
		healthyProviders = len(ra.healthyProviders)
		maxPeak = ra.maxPeakBps
		eff, raw := ra.bestHealthyEff, ra.bestHealthyRaw
		if eff == 0 {
			eff, raw = ra.bestAnyEff, ra.bestAnyRaw
		}
		if eff > 0 {
			bestEffPtr = eff
		}
		if raw > 0 {
			bestRawPtr = raw
		}
		if ra.nodes != nil {
			nodes = ra.nodes
		}
	}
	var ledgerSum *evidence.ReputationSummary
	if sc.ledger != nil {
		sum := sc.ledger.RegionSummary(rid, sc.now)
		ledgerSum = &sum
		if sum.PeakBandwidthBps != nil && *sum.PeakBandwidthBps > maxPeak {
			maxPeak = *sum.PeakBandwidthBps
		}
	}
	if maxPeak > 0 {
		peakPtr = maxPeak
	}
	out := map[string]any{
		"state":                   entityStabilityState(sc.active, ra, 0, false),
		"best_effective_delay_ms": bestEffPtr,
		"best_raw_delay_ms":       bestRawPtr,
		"peak_bps":                peakPtr,
		"healthy_node_count":      healthyNodes,
		"degraded_node_count":     degradedNodes,
		"healthy_provider_count":  healthyProviders,
		"timeline_2h":             timeline,
		"nodes":                   nodes,
	}
	if ledgerSum != nil {
		out["ledger_30d"] = *ledgerSum
	}
	return out
}

func (sc *stabilityContext) buildMonthlyReview(p policy.PolicyDocumentV3, providerDisplays map[string]string) evidence.MonthlyReview {
	provEntities := make([]evidence.ReviewEntity, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		disp := providerDisplays[pid]
		if disp == "" {
			disp = pid
		}
		provEntities = append(provEntities, evidence.ReviewEntity{
			ID:             pid,
			DisplayName:    disp,
			Role:           pr.Role,
			Enabled:        pr.Enabled,
			QuotaExhausted: sc.quotaByProv[pid] == "exhausted",
		})
	}
	regEntities := make([]evidence.ReviewEntity, 0, len(p.Regions))
	for _, rid := range sortedRegionIDs(p) {
		reg := p.Regions[rid]
		regEntities = append(regEntities, evidence.ReviewEntity{
			ID:          rid,
			DisplayName: nonEmptyString(reg.DisplayName, rid),
			Enabled:     true,
		})
	}
	return sc.ledger.BuildMonthlyReview(provEntities, regEntities, sc.now)
}
