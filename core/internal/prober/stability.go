package prober

import (
	"math"
	"sort"
	"time"
)

const (
	stabilityRTTAlpha         = 0.30
	stabilityJitterAlpha      = 0.30
	stabilityFailAlpha        = 0.20
	stabilityRecoverRetention = 0.85 // alpha_recover = 0.15 (fast demote, slow recover)
	stabilityHalfLifeSec      = 900.0
	stabilityFailFloor        = 0.10
	stabilityDegradedThresh   = 0.35
	stabilityFailoverFloor    = 0.50
	stabilityMaxPenaltyMS     = 2000.0
	stabilityJitterWeight     = 2.0
	stabilityLogBucketSec     = 10
	providerFailoverAlpha     = 0.35
	providerPassiveAlpha      = 0.20
	providerRecoverRetention  = 0.85
	providerPenaltyTrigger    = 0.45
	providerMaxPenaltyMS      = 350.0
	providerFailoverCapMS     = 300.0
	providerRatioCapMS        = 175.0
)

// ProviderStability tracks bounded runtime stability per provider ID for 2h/30d telemetry.
type ProviderStability struct {
	FailoverEWMA float32
	LastFailUnix int64
}

// NodeStability stores bounded, fixed-size in-memory runtime stability telemetry per NodeUID.
type NodeStability struct {
	RTTEWMA        float32
	JitterEWMA     float32
	FailEWMA       float32
	LastSampleUnix int64
	LastFailUnix   int64
	LastLogBucket  int64
}

func unixAt(now time.Time) int64 {
	if now.IsZero() {
		return time.Now().Unix()
	}
	return now.Unix()
}

func effectiveFailAt(s NodeStability, ts int64) float64 {
	if s.FailEWMA <= 0.001 {
		return 0
	}
	dt := ts - s.LastFailUnix
	if dt < 0 {
		dt = 0
	}
	decayed := float64(s.FailEWMA) * math.Pow(0.5, float64(dt)/stabilityHalfLifeSec)
	if decayed < 0.001 {
		return 0
	}
	if decayed > 1.0 {
		return 1.0
	}
	return decayed
}

func (t *HealthTable) ensureStabilityLocked() {
	if t.stability == nil {
		t.stability = map[string]NodeStability{}
	}
}

func (t *HealthTable) observeSuccessLocked(uid string, delayMS int, recordRTT bool, now time.Time) {
	if uid == "" {
		return
	}
	t.ensureStabilityLocked()
	ts := unixAt(now)
	s := t.stability[uid]
	if recordRTT && delayMS > 0 {
		obs := float32(delayMS)
		if s.RTTEWMA <= 0 {
			s.RTTEWMA = obs
			s.JitterEWMA = 0
		} else {
			delta := float32(math.Abs(float64(obs - s.RTTEWMA)))
			s.JitterEWMA = float32(stabilityJitterAlpha)*delta + float32(1.0-stabilityJitterAlpha)*s.JitterEWMA
			s.RTTEWMA = float32(stabilityRTTAlpha)*obs + float32(1.0-stabilityRTTAlpha)*s.RTTEWMA
		}
	}
	if s.FailEWMA > 0 {
		decayed := effectiveFailAt(s, ts) * stabilityRecoverRetention
		if decayed < 0.001 {
			s.FailEWMA = 0
			s.LastFailUnix = 0
		} else {
			s.FailEWMA = float32(decayed)
			s.LastFailUnix = ts
		}
	}
	s.LastSampleUnix = ts
	t.stability[uid] = s
}

func (t *HealthTable) observeFailureLocked(uid string, minFloor float64, now time.Time) float64 {
	if uid == "" {
		return 0
	}
	t.ensureStabilityLocked()
	ts := unixAt(now)
	s := t.stability[uid]
	decayed := effectiveFailAt(s, ts)
	next := stabilityFailAlpha + (1.0-stabilityFailAlpha)*decayed
	if minFloor > next {
		next = minFloor
	}
	if next > 1.0 {
		next = 1.0
	}
	s.FailEWMA = float32(next)
	s.LastFailUnix = ts
	s.LastSampleUnix = ts
	t.stability[uid] = s
	return next
}

// Stability returns a copy of the in-memory NodeStability record for uid.
func (t *HealthTable) Stability(uid string) (NodeStability, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.stability == nil {
		return NodeStability{}, false
	}
	s, ok := t.stability[uid]
	return s, ok
}

// ObserveSuccess records a successful probe sample. Only channel /delay checks
// pass recordRTT=true; multi-step service qualification probes pass recordRTT=false
// so service probe latency never pollutes transport RTT ordering.
func (t *HealthTable) ObserveSuccess(uid string, delayMS int, recordRTT bool, now time.Time) {
	if uid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observeSuccessLocked(uid, delayMS, recordRTT, now)
}

// ObserveFailure records a single transport failure sample for uid and returns the updated fail_eff.
func (t *HealthTable) ObserveFailure(uid string, now time.Time) float64 {
	if uid == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observeFailureLocked(uid, 0, now)
}

// ObserveFailover explicitly demotes an evicted active node (floor >= 0.50) so
// an immediate reselection round will not bounce straight back to it.
func (t *HealthTable) ObserveFailover(uid string, now time.Time) float64 {
	if uid == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.observeFailureLocked(uid, stabilityFailoverFloor, now)
	if smp, ok := t.entries[uid]; ok && smp.Node.ProviderID != "" {
		t.observeProviderFailLocked(smp.Node.ProviderID, providerFailoverAlpha, now)
	}
	return next
}

// ObserveFailoverWithProvider records node-level failover demotion and observational provider telemetry.
func (t *HealthTable) ObserveFailoverWithProvider(uid, providerID string, now time.Time) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var next float64
	if uid != "" {
		next = t.observeFailureLocked(uid, stabilityFailoverFloor, now)
	}
	if providerID == "" && uid != "" {
		if smp, ok := t.entries[uid]; ok {
			providerID = smp.Node.ProviderID
		}
	}
	if providerID != "" {
		t.observeProviderFailLocked(providerID, providerFailoverAlpha, now)
	}
	return next
}

func (t *HealthTable) ensureProviderStabilityLocked() {
	if t.providerStability == nil {
		t.providerStability = map[string]ProviderStability{}
	}
}

func effectiveProviderFailAt(s ProviderStability, ts int64) float64 {
	if s.FailoverEWMA <= 0.001 {
		return 0
	}
	dt := ts - s.LastFailUnix
	if dt < 0 {
		dt = 0
	}
	decayed := float64(s.FailoverEWMA) * math.Pow(0.5, float64(dt)/stabilityHalfLifeSec)
	if decayed < 0.001 {
		return 0
	}
	if decayed > 1.0 {
		return 1.0
	}
	return decayed
}

func (t *HealthTable) observeProviderFailLocked(providerID string, alpha float64, now time.Time) float64 {
	if providerID == "" {
		return 0
	}
	t.ensureProviderStabilityLocked()
	ts := unixAt(now)
	s := t.providerStability[providerID]
	decayed := effectiveProviderFailAt(s, ts)
	next := alpha + (1.0-alpha)*decayed
	if next > 1.0 {
		next = 1.0
	}
	s.FailoverEWMA = float32(next)
	s.LastFailUnix = ts
	t.providerStability[providerID] = s
	return next
}

// ObserveProviderFailover records an active failover against providerID.
func (t *HealthTable) ObserveProviderFailover(providerID string, now time.Time) float64 {
	if providerID == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observeProviderFailLocked(providerID, providerFailoverAlpha, now)
}

// ObserveProviderPassiveDegraded records a lighter provider bump when passive warning logs
// cross the degraded threshold on an active leaf.
func (t *HealthTable) ObserveProviderPassiveDegraded(providerID string, now time.Time) float64 {
	if providerID == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observeProviderFailLocked(providerID, providerPassiveAlpha, now)
}

// ObserveProviderHealthyRound gently decays a provider's failover EWMA after a healthy probe round.
func (t *HealthTable) ObserveProviderHealthyRound(providerID string, now time.Time) {
	if providerID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observeProviderHealthyRoundLocked(providerID, now)
}

func (t *HealthTable) observeProviderHealthyRoundLocked(providerID string, now time.Time) {
	if t.providerStability == nil || providerID == "" {
		return
	}
	s, ok := t.providerStability[providerID]
	if !ok || s.FailoverEWMA <= 0 {
		return
	}
	ts := unixAt(now)
	decayed := effectiveProviderFailAt(s, ts) * providerRecoverRetention
	if decayed < 0.001 {
		delete(t.providerStability, providerID)
		return
	}
	s.FailoverEWMA = float32(decayed)
	s.LastFailUnix = ts
	t.providerStability[providerID] = s
}

// ProviderFailEWMA returns the time-decayed provider failover rate [0, 1] at now.
func (t *HealthTable) ProviderFailEWMA(providerID string, now time.Time) float64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.providerStability == nil || providerID == "" {
		return 0
	}
	s, ok := t.providerStability[providerID]
	if !ok {
		return 0
	}
	return effectiveProviderFailAt(s, unixAt(now))
}

func (t *HealthTable) providerPenaltyLocked(_ string, _ int64) int {
	// Penalties are strictly scoped to individual nodes (NodeStability / NodeBandwidth)
	// rather than penalizing all healthy sibling nodes across an entire provider.
	return 0
}

// ProviderPenaltyMS returns 0 because routing penalties are strictly scoped to
// individual degraded/failed/throttled nodes rather than penalizing an entire provider.
func (t *HealthTable) ProviderPenaltyMS(providerID string, now time.Time) int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.providerPenaltyLocked(providerID, unixAt(now))
}

// ObservePassiveLogFailure deduplicates Mihomo warning log bursts into 10-second
// tumbling buckets per node so concurrent stream failures in one outage count once.
func (t *HealthTable) ObservePassiveLogFailure(uid string, now time.Time) (recorded bool, failEff float64, degraded bool) {
	if uid == "" {
		return false, 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureStabilityLocked()
	ts := unixAt(now)
	bucket := ts / stabilityLogBucketSec
	if bucket <= 0 {
		bucket = 1
	}
	s := t.stability[uid]
	if s.LastLogBucket == bucket {
		eff := effectiveFailAt(s, ts)
		return false, eff, eff >= stabilityDegradedThresh
	}
	s.LastLogBucket = bucket
	t.stability[uid] = s
	eff := t.observeFailureLocked(uid, 0, now)
	return true, eff, eff >= stabilityDegradedThresh
}

// EffectiveFail returns the time-decayed failure rate [0, 1] at now.
func (t *HealthTable) EffectiveFail(uid string, now time.Time) float64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.stability == nil {
		return 0
	}
	s, ok := t.stability[uid]
	if !ok {
		return 0
	}
	return effectiveFailAt(s, unixAt(now))
}

// IsDegraded reports whether uid's decayed failure rate has crossed the 0.35 demotion line
// or an active throughput probe flagged the node as severely throttled (< 300 KB/s).
func (t *HealthTable) IsDegraded(uid string, now time.Time) bool {
	if t.EffectiveFail(uid, now) >= stabilityDegradedThresh {
		return true
	}
	_, _, _, _, throttled := t.BandwidthInfo(uid, now)
	return throttled
}

// EffectiveDelayWithProvider computes the full effective delay breakdown including
// node RTT baseline, 2*JitterEWMA, node failure penalty, bandwidth throttle/speed adjustment,
// and provider penalty (0 for single-node scoping).
func (t *HealthTable) EffectiveDelayWithProvider(uid, providerID string, fallbackDelayMS int, now time.Time) (effMS int, degraded bool, rawBaseMS int, jitterMS int, nodePenMS int, provPenMS int) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	ts := unixAt(now)
	if providerID == "" && uid != "" {
		if smp, ok := t.entries[uid]; ok {
			providerID = smp.Node.ProviderID
		}
	}
	provPenMS = t.providerPenaltyLocked(providerID, ts)
	bwDeltaMS, bwThrottled, _, _, _ := t.bandwidthScoreLocked(uid, ts)

	rawBaseMS = fallbackDelayMS
	var failEff float64
	if t.stability != nil {
		if s, ok := t.stability[uid]; ok {
			failEff = effectiveFailAt(s, ts)
			base := float64(s.RTTEWMA)
			if base <= 0 {
				base = float64(fallbackDelayMS)
			}
			rawBaseMS = int(math.Round(base))
			jitterMS = int(math.Round(stabilityJitterWeight * float64(s.JitterEWMA)))
			if failEff >= stabilityFailFloor {
				nodePenMS = int(math.Round(stabilityMaxPenaltyMS * failEff))
			}
		}
	}
	if bwDeltaMS > 0 {
		nodePenMS += bwDeltaMS
	}
	effMS = rawBaseMS + jitterMS + nodePenMS + provPenMS
	if bwDeltaMS < 0 && effMS > 0 {
		effMS += bwDeltaMS
		if effMS < 1 {
			effMS = 1
		}
	}
	degraded = failEff >= stabilityDegradedThresh || bwThrottled
	return effMS, degraded, rawBaseMS, jitterMS, nodePenMS, provPenMS
}

// EffectiveDelay computes the millisecond-domain effective delay including RTT, jitter,
// failure penalty, and bandwidth speed/throttle adjustment.
func (t *HealthTable) EffectiveDelay(uid string, fallbackDelayMS int, now time.Time) (int, bool) {
	eff, deg, _, _, _, _ := t.EffectiveDelayWithProvider(uid, "", fallbackDelayMS, now)
	return eff, deg
}

// CompactionStats reports how many stale or overflow entries were reclaimed.
type CompactionStats struct {
	EvictedNodes          int `json:"evicted_nodes"`
	EvictedQualifications int `json:"evicted_qualifications"`
	EvictedProbeResults   int `json:"evicted_probe_results"`
	RemainingNodes        int `json:"remaining_nodes"`
	RemainingQuals        int `json:"remaining_qualifications"`
}

// PruneNodes bounds control-plane memory by removing stale node UIDs no longer
// present in the active compiled manifest.
func (t *HealthTable) PruneNodes(validUIDs map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneNodesLocked(validUIDs)
}

func (t *HealthTable) pruneNodesLocked(validUIDs map[string]bool) (evictedNodes, evictedQuals, evictedResults int) {
	if len(validUIDs) == 0 {
		return 0, 0, 0
	}
	for uid := range t.entries {
		if !validUIDs[uid] {
			delete(t.entries, uid)
			evictedNodes++
		}
	}
	for uid := range t.stability {
		if !validUIDs[uid] {
			delete(t.stability, uid)
		}
	}
	for uid := range t.bandwidth {
		if !validUIDs[uid] {
			delete(t.bandwidth, uid)
		}
	}
	for k := range t.qualification {
		if !validUIDs[k.NodeUID] {
			delete(t.qualification, k)
			evictedQuals++
		}
	}
	for k := range t.probeResults {
		if !validUIDs[k.NodeUID] {
			delete(t.probeResults, k)
			evictedResults++
		}
	}
	if len(t.providerStability) > 0 {
		activeProviders := map[string]bool{}
		for _, smp := range t.entries {
			if smp.Node.ProviderID != "" {
				activeProviders[smp.Node.ProviderID] = true
			}
		}
		for pid := range t.providerStability {
			if !activeProviders[pid] {
				delete(t.providerStability, pid)
			}
		}
	}
	return evictedNodes, evictedQuals, evictedResults
}

// CompactMemory enforces strict in-memory cache bounds across iOS, macOS, and
// OpenWrt by removing retired node UIDs, dropping superseded PolicySHA entries,
// and capping qualification/probe-result caches to maxEntries (evicting oldest first).
func (t *HealthTable) CompactMemory(validUIDs map[string]bool, activePolicySHA string, maxEntries int) CompactionStats {
	t.mu.Lock()
	defer t.mu.Unlock()

	var stats CompactionStats
	if len(validUIDs) > 0 {
		n, q, r := t.pruneNodesLocked(validUIDs)
		stats.EvictedNodes += n
		stats.EvictedQualifications += q
		stats.EvictedProbeResults += r
	}
	if activePolicySHA != "" {
		for k := range t.qualification {
			if k.PolicySHA != "" && k.PolicySHA != activePolicySHA {
				delete(t.qualification, k)
				stats.EvictedQualifications++
			}
		}
	}
	if maxEntries > 0 && len(t.qualification) > maxEntries {
		type timedQual struct {
			key QualificationKey
			at  int64
		}
		items := make([]timedQual, 0, len(t.qualification))
		for k, v := range t.qualification {
			items = append(items, timedQual{key: k, at: v.At.UnixNano()})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].at != items[j].at {
				return items[i].at < items[j].at
			}
			return items[i].key.NodeUID < items[j].key.NodeUID
		})
		overflow := len(items) - maxEntries
		for i := 0; i < overflow; i++ {
			delete(t.qualification, items[i].key)
			stats.EvictedQualifications++
		}
	}
	if maxEntries > 0 && len(t.probeResults) > maxEntries {
		type timedRes struct {
			key ProbeResultKey
			at  int64
		}
		items := make([]timedRes, 0, len(t.probeResults))
		for k, v := range t.probeResults {
			items = append(items, timedRes{key: k, at: v.At.UnixNano()})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].at != items[j].at {
				return items[i].at < items[j].at
			}
			return items[i].key.NodeUID < items[j].key.NodeUID
		})
		overflow := len(items) - maxEntries
		for i := 0; i < overflow; i++ {
			delete(t.probeResults, items[i].key)
			stats.EvictedProbeResults++
		}
	}
	stats.RemainingNodes = len(t.entries)
	stats.RemainingQuals = len(t.qualification)
	return stats
}
