package evidence

import (
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

// ProbeOutcome summarises one route unit's service probe result for round evidence aggregation.
type ProbeOutcome struct {
	ProviderID string
	RegionID   string
	Total      int
	Passed     int
}

// RecordSelectionRound aggregates node telemetry from health + manifest into both the
// 2-hour in-memory stability timeline rings and the 30-day persistent reputation ledger.
func RecordSelectionRound(health *prober.HealthTable, ledger *Ledger, man *compiler.Manifest, probes []ProbeOutcome, now time.Time) {
	RecordSelectionRoundWithQuota(health, ledger, man, probes, nil, now)
}

// RecordSelectionRoundWithQuota aggregates node telemetry while exempting quota-exhausted
// providers from false downtime rounds and excluding their dormant nodes from region denominators.
func RecordSelectionRoundWithQuota(health *prober.HealthTable, ledger *Ledger, man *compiler.Manifest, probes []ProbeOutcome, quotaByProv map[string]string, now time.Time) {
	if health == nil || man == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	bucketUnix := (now.Unix() / 300) * 300

	type agg struct {
		totalNodes     int
		availNodes     int
		healthyNodes   int
		degradedNodes  int
		bestHealthyEff int
		bestHealthyRaw int
		bestAnyEff     int
		bestAnyRaw     int
		probeTotal     int
		probePassed    int
	}
	provAgg := map[string]*agg{}
	regAgg := map[string]*agg{}

	ensure := func(m map[string]*agg, id string) *agg {
		if id == "" {
			return nil
		}
		a := m[id]
		if a == nil {
			a = &agg{}
			m[id] = a
		}
		return a
	}

	isQuotaFrozen := func(pid string) bool {
		if len(quotaByProv) == 0 || pid == "" {
			return false
		}
		st := quotaByProv[pid]
		return st == "exhausted" || st == "disabled"
	}

	for _, mn := range man.Nodes {
		if isQuotaFrozen(mn.ProviderID) {
			continue
		}
		pa := ensure(provAgg, mn.ProviderID)
		ra := ensure(regAgg, mn.RegionID)
		if pa != nil {
			pa.totalNodes++
		}
		if ra != nil {
			ra.totalNodes++
		}
		smp, hasSmp := health.Get(mn.UID)
		if !hasSmp || smp.State != prober.Available {
			continue
		}
		effDelay, degraded, _, _, _, _ := health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, smp.DelayMS, now)
		rawDelay := smp.DelayMS
		update := func(a *agg) {
			if a == nil {
				return
			}
			a.availNodes++
			if degraded {
				a.degradedNodes++
			} else {
				a.healthyNodes++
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
		update(pa)
		update(ra)
	}

	for _, pr := range probes {
		if isQuotaFrozen(pr.ProviderID) {
			continue
		}
		if pa := provAgg[pr.ProviderID]; pa != nil {
			pa.probeTotal += pr.Total
			pa.probePassed += pr.Passed
		}
		if ra := regAgg[pr.RegionID]; ra != nil {
			ra.probeTotal += pr.Total
			ra.probePassed += pr.Passed
		}
	}

	buildSnap := func(kind, id string, a *agg) RoundEntitySnap {
		eff := a.bestHealthyEff
		raw := a.bestHealthyRaw
		if eff == 0 {
			eff = a.bestAnyEff
			raw = a.bestAnyRaw
		}
		state := "down"
		if a.healthyNodes > 0 {
			if a.degradedNodes > 0 || (a.availNodes*2 <= a.totalNodes && a.totalNodes >= 2) {
				state = "degraded"
			} else {
				state = "ok"
			}
		} else if a.availNodes > 0 {
			state = "degraded"
		}
		health.RecordTimelineSample(kind, id, prober.TimelineSlot{
			BucketUnix:      bucketUnix,
			State:           state,
			BestEffectiveMS: eff,
			BestRawMS:       raw,
			HealthyNodes:    a.healthyNodes,
			TotalNodes:      a.totalNodes,
		})
		return RoundEntitySnap{
			AvailableNodes:     a.availNodes,
			TotalNodes:         a.totalNodes,
			BestEffectiveDelay: eff,
			BestRawDelay:       raw,
			ProbeTotal:         a.probeTotal,
			ProbePassed:        a.probePassed,
		}
	}

	if ledger == nil {
		for pid, a := range provAgg {
			if a.totalNodes > 0 {
				_ = buildSnap("provider", pid, a)
			}
		}
		for rid, a := range regAgg {
			if a.totalNodes > 0 {
				_ = buildSnap("region", rid, a)
			}
		}
		return
	}

	provSnaps := make(map[string]RoundEntitySnap, len(provAgg))
	for pid, a := range provAgg {
		if a.totalNodes > 0 {
			provSnaps[pid] = buildSnap("provider", pid, a)
		}
	}
	regSnaps := make(map[string]RoundEntitySnap, len(regAgg))
	for rid, a := range regAgg {
		if a.totalNodes > 0 {
			regSnaps[rid] = buildSnap("region", rid, a)
		}
	}
	if len(provSnaps) > 0 || len(regSnaps) > 0 {
		ledger.ObserveRound(provSnaps, regSnaps, now)
	}
}
