package prober

import (
	"math"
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
)

// NodeStability stores bounded, fixed-size (40-byte value type) in-memory
// runtime stability telemetry per NodeUID. It is never persisted to disk.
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
	return t.observeFailureLocked(uid, stabilityFailoverFloor, now)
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

// IsDegraded reports whether uid's decayed failure rate has crossed the 0.35 demotion line.
func (t *HealthTable) IsDegraded(uid string, now time.Time) bool {
	return t.EffectiveFail(uid, now) >= stabilityDegradedThresh
}

// EffectiveDelay computes the millisecond-domain effective delay:
//
//	EffectiveDelayMS = round(baseRTT + 2*JitterEWMA) + PenaltyMS(fail_eff)
//
// along with whether the node is currently in the degraded health tier.
func (t *HealthTable) EffectiveDelay(uid string, fallbackDelayMS int, now time.Time) (int, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.stability == nil {
		return fallbackDelayMS, false
	}
	s, ok := t.stability[uid]
	if !ok {
		return fallbackDelayMS, false
	}
	ts := unixAt(now)
	failEff := effectiveFailAt(s, ts)
	base := float64(s.RTTEWMA)
	if base <= 0 {
		base = float64(fallbackDelayMS)
	}
	penalty := 0
	if failEff >= stabilityFailFloor {
		penalty = int(math.Round(stabilityMaxPenaltyMS * failEff))
	}
	eff := int(math.Round(base+stabilityJitterWeight*float64(s.JitterEWMA))) + penalty
	return eff, failEff >= stabilityDegradedThresh
}

// PruneNodes bounds control-plane memory by removing stale node UIDs no longer
// present in the active compiled manifest.
func (t *HealthTable) PruneNodes(validUIDs map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for uid := range t.entries {
		if !validUIDs[uid] {
			delete(t.entries, uid)
		}
	}
	for uid := range t.stability {
		if !validUIDs[uid] {
			delete(t.stability, uid)
		}
	}
	for k := range t.qualification {
		if !validUIDs[k.NodeUID] {
			delete(t.qualification, k)
		}
	}
	for k := range t.probeResults {
		if !validUIDs[k.NodeUID] {
			delete(t.probeResults, k)
		}
	}
}
