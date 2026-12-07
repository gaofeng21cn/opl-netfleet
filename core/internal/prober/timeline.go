package prober

import "time"

const (
	timelineBucketSec = int64(300) // 5 minutes per bucket
	timelineMaxSlots  = 24         // 2 hours total
)

// TimelineSlot captures one 5-minute in-memory health snapshot for a region or provider.
type TimelineSlot struct {
	BucketUnix      int64  `json:"bucket_unix"`
	State           string `json:"state"` // ok | degraded | down | unknown
	BestEffectiveMS int    `json:"best_effective_delay_ms,omitempty"`
	BestRawMS       int    `json:"best_raw_delay_ms,omitempty"`
	HealthyNodes    int    `json:"healthy_nodes"`
	TotalNodes      int    `json:"total_nodes"`
	FailoverCount   int    `json:"failover_count"`
}

func alignTimelineBucket(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	return (ts / timelineBucketSec) * timelineBucketSec
}

func stateSeverity(s string) int {
	switch s {
	case "down":
		return 3
	case "degraded":
		return 2
	case "ok":
		return 1
	default:
		return 0
	}
}

func worseTimelineState(a, b string) string {
	if stateSeverity(b) > stateSeverity(a) {
		return b
	}
	if a == "" {
		return "unknown"
	}
	return a
}

func (t *HealthTable) timelineMapLocked(kind string) map[string][]TimelineSlot {
	if kind == "provider" {
		if t.providerTimeline == nil {
			t.providerTimeline = map[string][]TimelineSlot{}
		}
		return t.providerTimeline
	}
	if t.regionTimeline == nil {
		t.regionTimeline = map[string][]TimelineSlot{}
	}
	return t.regionTimeline
}

// RecordTimelineSample merges a 5-minute observation into the bounded 2-hour ring for kind ("region"|"provider") and id.
func (t *HealthTable) RecordTimelineSample(kind, id string, slot TimelineSlot) {
	if id == "" {
		return
	}
	bucket := alignTimelineBucket(slot.BucketUnix)
	if bucket <= 0 {
		bucket = alignTimelineBucket(time.Now().Unix())
	}
	slot.BucketUnix = bucket
	if slot.State == "" {
		slot.State = "unknown"
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.timelineMapLocked(kind)
	slots := m[id]
	cutoff := bucket - int64(timelineMaxSlots-1)*timelineBucketSec

	merged := false
	for i := range slots {
		if slots[i].BucketUnix == bucket {
			slots[i].State = worseTimelineState(slots[i].State, slot.State)
			slots[i].FailoverCount += slot.FailoverCount
			if slot.BestEffectiveMS > 0 {
				slots[i].BestEffectiveMS = slot.BestEffectiveMS
			}
			if slot.BestRawMS > 0 {
				slots[i].BestRawMS = slot.BestRawMS
			}
			if slot.TotalNodes > 0 {
				slots[i].HealthyNodes = slot.HealthyNodes
				slots[i].TotalNodes = slot.TotalNodes
			}
			merged = true
			break
		}
	}
	if !merged {
		slots = append(slots, slot)
	}
	kept := slots[:0]
	for _, s := range slots {
		if s.BucketUnix >= cutoff {
			kept = append(kept, s)
		}
	}
	m[id] = kept
}

// RecordTimelineFailover marks a failover bump in the current 5-minute bucket for providerID and regionID.
func (t *HealthTable) RecordTimelineFailover(providerID, regionID string, now time.Time) {
	ts := unixAt(now)
	bucket := alignTimelineBucket(ts)
	if providerID != "" {
		t.RecordTimelineSample("provider", providerID, TimelineSlot{
			BucketUnix:    bucket,
			State:         "degraded",
			FailoverCount: 1,
		})
	}
	if regionID != "" {
		t.RecordTimelineSample("region", regionID, TimelineSlot{
			BucketUnix:    bucket,
			State:         "degraded",
			FailoverCount: 1,
		})
	}
}

// Timeline2h returns a chronological 24-slot slice covering the trailing 2 hours at 5-minute granularity.
func (t *HealthTable) Timeline2h(kind, id string, now time.Time) []TimelineSlot {
	ts := unixAt(now)
	curBucket := alignTimelineBucket(ts)
	startBucket := curBucket - int64(timelineMaxSlots-1)*timelineBucketSec

	t.mu.RLock()
	var raw []TimelineSlot
	if kind == "provider" && t.providerTimeline != nil {
		raw = t.providerTimeline[id]
	} else if kind != "provider" && t.regionTimeline != nil {
		raw = t.regionTimeline[id]
	}
	byBucket := make(map[int64]TimelineSlot, len(raw))
	for _, s := range raw {
		byBucket[s.BucketUnix] = s
	}
	t.mu.RUnlock()

	out := make([]TimelineSlot, timelineMaxSlots)
	for i := 0; i < timelineMaxSlots; i++ {
		b := startBucket + int64(i)*timelineBucketSec
		if existing, ok := byBucket[b]; ok {
			out[i] = existing
		} else {
			out[i] = TimelineSlot{
				BucketUnix: b,
				State:      "unknown",
			}
		}
	}
	return out
}
