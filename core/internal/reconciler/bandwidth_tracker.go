package reconciler

import (
	"math"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

type connByteSample struct {
	upload   int64
	download int64
}

// BandwidthPeakObserver receives newly observed real-traffic or probe throughput peaks.
type BandwidthPeakObserver func(providerID, regionID, nodeUID string, bps int64, now time.Time)

// TrafficSpeedTracker computes zero-overhead real-traffic throughput per active leaf node
// from Mihomo /connections byte deltas and identifies suspected multi-connection choke episodes.
type TrafficSpeedTracker struct {
	mu          sync.Mutex
	prevAt      time.Time
	prevConns   map[string]connByteSample
	chokeStreak map[string]int
}

// NewTrafficSpeedTracker initializes an empty passive connection throughput tracker.
func NewTrafficSpeedTracker() *TrafficSpeedTracker {
	return &TrafficSpeedTracker{
		prevConns:   map[string]connByteSample{},
		chokeStreak: map[string]int{},
	}
}

// Sample inspects a fresh Mihomo /connections snapshot, updates passive peak bandwidth
// on health & observer, and returns any leaf nodes exhibiting sustained multi-stream choke
// (>= 3 concurrently transferring connections whose aggregate rate stays < 180 KB/s for 2+ ticks).
func (tr *TrafficSpeedTracker) Sample(
	conns []ConnectionInfo,
	nodesByFull map[string]compiler.ManifestNode,
	health *prober.HealthTable,
	observe BandwidthPeakObserver,
	now time.Time,
) []compiler.ManifestNode {
	if tr == nil || len(nodesByFull) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()

	nextConns := make(map[string]connByteSample, len(conns))
	for _, c := range conns {
		if c.ID == "" {
			continue
		}
		nextConns[c.ID] = connByteSample{upload: c.Upload, download: c.Download}
	}

	if tr.prevAt.IsZero() || now.Before(tr.prevAt) {
		tr.prevAt = now
		tr.prevConns = nextConns
		return nil
	}
	dt := now.Sub(tr.prevAt).Seconds()
	if dt < 2.0 {
		return nil
	}

	type leafAgg struct {
		node        compiler.ManifestNode
		deltaBytes  int64
		flowingConn int
	}
	byUID := map[string]*leafAgg{}

	for _, c := range conns {
		if c.ID == "" || len(c.Chains) == 0 {
			continue
		}
		prev, existed := tr.prevConns[c.ID]
		if !existed {
			continue
		}
		dDown := c.Download - prev.download
		dUp := c.Upload - prev.upload
		if dDown < 0 {
			dDown = 0
		}
		if dUp < 0 {
			dUp = 0
		}
		delta := dDown + dUp
		if delta <= 0 {
			continue
		}
		var matched *compiler.ManifestNode
		for _, chain := range c.Chains {
			if mn, ok := nodesByFull[chain]; ok {
				cp := mn
				matched = &cp
				break
			}
		}
		if matched == nil || matched.UID == "" {
			continue
		}
		agg := byUID[matched.UID]
		if agg == nil {
			agg = &leafAgg{node: *matched}
			byUID[matched.UID] = agg
		}
		agg.deltaBytes += delta
		if delta >= 1024 {
			agg.flowingConn++
		}
	}

	tr.prevAt = now
	tr.prevConns = nextConns

	var suspected []compiler.ManifestNode
	seenFlowing := map[string]bool{}
	for uid, agg := range byUID {
		seenFlowing[uid] = true
		bps := int64(math.Round(float64(agg.deltaBytes) / dt))
		if bps <= 0 {
			continue
		}
		if health != nil {
			health.ObserveBandwidthSample(uid, bps, false, now)
		}
		if observe != nil {
			observe(agg.node.ProviderID, agg.node.RegionID, uid, bps, now)
		}
		// Multi-stream low-throughput choke heuristic: >= 3 concurrent active streams
		// moving data, yet total aggregate pipe throughput is stuck below 180 KB/s.
		if agg.flowingConn >= 3 && agg.deltaBytes >= 8*1024 && bps < 180*1024 {
			tr.chokeStreak[uid]++
			if tr.chokeStreak[uid] >= 2 {
				tr.chokeStreak[uid] = 0
				suspected = append(suspected, agg.node)
			}
		} else if bps >= 400*1024 {
			delete(tr.chokeStreak, uid)
		}
	}
	for uid := range tr.chokeStreak {
		if !seenFlowing[uid] {
			delete(tr.chokeStreak, uid)
		}
	}
	return suspected
}
