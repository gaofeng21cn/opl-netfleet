package reconciler

import (
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"sort"
	"time"
)

// buyoutSelectionWeightMS applies a soft +60ms preference weight to non-expiring
// buyout traffic packs so periodic subscriptions (whose quota expires/resets) are
// consumed first when both providers are healthy in primary role, while still
// allowing buyout nodes to win seamlessly if subscription nodes degrade or lag.
const buyoutSelectionWeightMS = 60

type Candidate struct {
	ProviderID, RegionID, NodeUID, NodeName, Role, Billing string
	DelayMS                                                int
	EffectiveDelayMS                                       int
	Degraded                                               bool
	RemainingBytes                                         *int64
	Available                                              bool
	Qualification                                          prober.Verdict
}

func (c Candidate) effectiveDelay() int {
	if c.EffectiveDelayMS > 0 {
		return c.EffectiveDelayMS
	}
	return c.DelayMS
}

func (c Candidate) selectionDelay() int {
	d := c.effectiveDelay()
	if c.Billing == "buyout" {
		d += buyoutSelectionWeightMS
	}
	return d
}

type SelectionDecision struct {
	Candidate Candidate
	Changed   bool
	Reason    string
}

// candidateBucket implements the 6-bucket region-sticky total order in warm
// automatic mode (anchorRegion != "") and the 4-bucket health-role order on
// cold start or manual-region switches:
//
//	Warm (anchorRegion != ""): 0=same+healthy+primary, 1=same+healthy+reserve,
//	  2=cross+healthy+primary, 3=cross+healthy+reserve, 4=same+degraded, 5=cross+degraded.
//	Cold (anchorRegion == ""): 0=healthy+primary, 1=healthy+reserve,
//	  2=degraded+primary, 3=degraded+reserve.
func candidateBucket(c Candidate, anchorRegion string) int {
	if anchorRegion == "" {
		if !c.Degraded {
			if c.Role == "primary" {
				return 0
			}
			return 1
		}
		if c.Role == "primary" {
			return 2
		}
		return 3
	}
	sameReg := c.RegionID == anchorRegion
	if !c.Degraded {
		if sameReg {
			if c.Role == "primary" {
				return 0
			}
			return 1
		}
		if c.Role == "primary" {
			return 2
		}
		return 3
	}
	if sameReg {
		return 4
	}
	return 5
}

func compareCandidates(a, b Candidate, anchorRegion string) bool {
	ba, bb := candidateBucket(a, anchorRegion), candidateBucket(b, anchorRegion)
	if ba != bb {
		return ba < bb
	}
	if roleRank(a.Role) != roleRank(b.Role) {
		return roleRank(a.Role) < roleRank(b.Role)
	}
	da, db := a.selectionDelay(), b.selectionDelay()
	if da != db {
		return da < db
	}
	if billingRank(a.Billing) != billingRank(b.Billing) {
		return billingRank(a.Billing) < billingRank(b.Billing)
	}
	if a.RemainingBytes != nil && b.RemainingBytes != nil && *a.RemainingBytes != *b.RemainingBytes {
		return *a.RemainingBytes > *b.RemainingBytes
	}
	if a.ProviderID != b.ProviderID {
		return a.ProviderID < b.ProviderID
	}
	return a.NodeUID < b.NodeUID
}

func SelectBest(candidates []Candidate, current *Candidate, manualRegion string, regionMargin, leafMargin int) SelectionDecision {
	if regionMargin < 0 {
		regionMargin = 0
	}
	if leafMargin < 0 {
		leafMargin = 0
	}
	anchorRegion := ""
	if manualRegion == "" && current != nil && current.RegionID != "" {
		anchorRegion = current.RegionID
	}
	eligible := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if !c.Available || c.Qualification == prober.Denied {
			continue
		}
		if manualRegion != "" && c.RegionID != manualRegion {
			continue
		}
		eligible = append(eligible, c)
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		return compareCandidates(eligible[i], eligible[j], anchorRegion)
	})
	if len(eligible) == 0 {
		return SelectionDecision{Reason: "no eligible candidate"}
	}
	best := eligible[0]
	if current == nil {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "first eligible candidate"}
	}
	if manualRegion != "" && current.RegionID != manualRegion {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "manual region changed"}
	}
	if !current.Available || current.Qualification == prober.Denied {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "current candidate unavailable"}
	}
	if same(current, best) {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "current candidate retained"}
	}
	bestBucket := candidateBucket(best, anchorRegion)
	curBucket := candidateBucket(*current, anchorRegion)
	if bestBucket < curBucket {
		reason := "higher stability tier available"
		if current.Degraded && !best.Degraded {
			reason = "degraded candidate escaped"
		} else if roleRank(best.Role) < roleRank(current.Role) {
			reason = "primary tier available"
		}
		return SelectionDecision{Candidate: best, Changed: true, Reason: reason}
	}
	if bestBucket > curBucket {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "region stickiness retained"}
	}
	curEff := current.selectionDelay()
	bestEff := best.selectionDelay()
	if current.Degraded {
		if curEff-bestEff < 35 {
			return SelectionDecision{Candidate: *current, Changed: false, Reason: "leaf switch margin not met"}
		}
		return SelectionDecision{Candidate: best, Changed: true, Reason: "candidate exceeds switch margin"}
	}
	if manualRegion != "" || current.RegionID == "" || best.RegionID == current.RegionID {
		if curEff-bestEff < effectiveSwitchMargin(curEff, leafMargin) {
			return SelectionDecision{Candidate: *current, Changed: false, Reason: "leaf switch margin not met"}
		}
	} else if curEff-bestEff < effectiveSwitchMargin(curEff, regionMargin) {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "region switch margin not met"}
	}
	return SelectionDecision{Candidate: best, Changed: true, Reason: "candidate exceeds switch margin"}
}

func effectiveSwitchMargin(currentDelayMS, configuredMargin int) int {
	if configuredMargin <= 0 {
		return 0
	}
	if currentDelayMS <= 0 {
		return configuredMargin
	}
	adaptive := currentDelayMS * 30 / 100
	if adaptive < 35 {
		adaptive = 35
	}
	if adaptive < configuredMargin {
		return adaptive
	}
	return configuredMargin
}

func roleRank(v string) int {
	if v == "primary" {
		return 0
	}
	return 1
}

func billingRank(v string) int {
	if v == "buyout" {
		return 1
	}
	return 0
}

func same(a *Candidate, b Candidate) bool {
	return a.ProviderID == b.ProviderID && a.NodeUID == b.NodeUID
}

func DegradedBackoff(failures int) time.Duration {
	steps := []time.Duration{60 * time.Second, 180 * time.Second, 300 * time.Second}
	if failures <= 1 {
		return steps[0]
	}
	if failures >= len(steps) {
		return steps[len(steps)-1]
	}
	return steps[failures-1]
}

type RouteState struct {
	ID, EgressID, Name, SelectedGroup, SelectedLeaf, ProviderID, RegionID, Role, DataPath, State string
	DelayMS                                                                                      int
	Qualification                                                                                prober.Verdict
	FallbackRouteUnitID                                                                          string
	UnknownRounds                                                                                int
	DegradedFailures                                                                             int
	NextRetryAt                                                                                  int64
	SwitchedAt                                                                                   time.Time
}

type RuntimeState struct {
	Active    bool
	RuntimeOK bool
	Recovery  string
	Routes    []RouteState
	LastError string
	UpdatedAt time.Time
}

// RuntimeHealthMonitor turns repeated !Ready observations into one recovery
// trigger per continuous unhealthy episode. A Ready observation resets the
// episode immediately.
type RuntimeHealthMonitor struct {
	UnhealthySince time.Time
	Triggered      bool
}

func (m *RuntimeHealthMonitor) Reset() {
	m.UnhealthySince = time.Time{}
	m.Triggered = false
}

func (m *RuntimeHealthMonitor) Observe(ready bool, grace time.Duration, now time.Time) bool {
	if grace <= 0 {
		grace = 45 * time.Second
	}
	if now.IsZero() {
		now = time.Now()
	}
	if ready {
		m.Reset()
		return false
	}
	if m.UnhealthySince.IsZero() {
		m.UnhealthySince = now
	}
	if m.Triggered || now.Sub(m.UnhealthySince) < grace {
		return false
	}
	m.Triggered = true
	return true
}
