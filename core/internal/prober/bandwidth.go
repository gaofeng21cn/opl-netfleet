package prober

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"time"
)

const (
	BandwidthThrottleThresholdBps int64 = 300 * 1024       // < 300 KB/s => severely throttled / choked
	BandwidthRecoveryThresholdBps int64 = 500 * 1024       // >= 500 KB/s => clears throttle state
	BandwidthSlowThresholdBps     int64 = 2 * 1024 * 1024  // < 2 MB/s on active probe => slow penalty
	BandwidthFastThresholdBps     int64 = 10 * 1024 * 1024 // >= 10 MB/s => proven high-speed bonus
	BandwidthUltraThresholdBps    int64 = 40 * 1024 * 1024 // >= 40 MB/s => max high-speed bonus

	BandwidthThrottlePenaltyMS = 1200
	BandwidthSlowMaxPenaltyMS  = 350
	BandwidthSlowMinPenaltyMS  = 80
	BandwidthFastMinBonusMS    = 8
	BandwidthFastMaxBonusMS    = 25

	BandwidthDecayHalfLifeSec = 24 * 3600.0
	BandwidthThrottleHoldSec  = 20 * 60
	BandwidthProbeTTLSec      = 25 * 60
	BandwidthSlowHoldSec      = 6 * 3600

	DefaultBandwidthProbeBytes = 512 * 1024
	DefaultBandwidthProbeURL   = "https://speed.cloudflare.com/__down?bytes=524288"
)

// NodeBandwidth tracks bounded per-node peak throughput (recent 24h decayed peak
// + persisted historical max) and active micro-burst throttle state.
type NodeBandwidth struct {
	RecentPeakBps    int64
	RecentPeakUnix   int64
	HistoricalMaxBps int64
	LastMeasuredBps  int64
	LastSampleUnix   int64
	LastProbeUnix    int64
	Throttled        bool
	ThrottledUntil   int64
}

func (t *HealthTable) ensureBandwidthLocked() {
	if t.bandwidth == nil {
		t.bandwidth = map[string]NodeBandwidth{}
	}
}

func decayedRecentPeakAt(b NodeBandwidth, ts int64) int64 {
	if b.RecentPeakBps <= 0 {
		return 0
	}
	if b.RecentPeakUnix <= 0 || ts <= b.RecentPeakUnix {
		return b.RecentPeakBps
	}
	dt := float64(ts - b.RecentPeakUnix)
	decayed := float64(b.RecentPeakBps) * math.Pow(0.5, dt/BandwidthDecayHalfLifeSec)
	if decayed < 1024 {
		return 0
	}
	return int64(math.Round(decayed))
}

func effectivePeakBpsAt(b NodeBandwidth, ts int64) int64 {
	rec := decayedRecentPeakAt(b, ts)
	if rec > 0 && b.HistoricalMaxBps > rec {
		return int64(math.Round(0.70*float64(rec) + 0.30*float64(b.HistoricalMaxBps)))
	}
	if rec > 0 {
		return rec
	}
	return b.HistoricalMaxBps
}

func (t *HealthTable) bandwidthScoreLocked(uid string, ts int64) (deltaMS int, throttled bool, effPeakBps int64, histMaxBps int64, lastBps int64) {
	if t.bandwidth == nil || uid == "" {
		return 0, false, 0, 0, 0
	}
	b, ok := t.bandwidth[uid]
	if !ok {
		return 0, false, 0, 0, 0
	}
	effPeakBps = effectivePeakBpsAt(b, ts)
	histMaxBps = b.HistoricalMaxBps
	lastBps = b.LastMeasuredBps
	if b.Throttled && (b.ThrottledUntil == 0 || ts < b.ThrottledUntil) {
		return BandwidthThrottlePenaltyMS, true, effPeakBps, histMaxBps, lastBps
	}
	// Only penalize narrow capacity (< 2 MB/s) when an authoritative active micro-burst
	// probe measured low capacity and no higher recent throughput was observed.
	if b.LastProbeUnix > 0 && (ts-b.LastProbeUnix) < BandwidthSlowHoldSec &&
		b.LastMeasuredBps > 0 && b.LastMeasuredBps < BandwidthSlowThresholdBps &&
		effPeakBps > 0 && effPeakBps < BandwidthSlowThresholdBps {
		span := float64(BandwidthSlowThresholdBps - BandwidthThrottleThresholdBps)
		pos := float64(effPeakBps - BandwidthThrottleThresholdBps)
		if pos < 0 {
			pos = 0
		}
		ratio := 1.0 - (pos / span)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		pen := BandwidthSlowMinPenaltyMS + int(math.Round(ratio*float64(BandwidthSlowMaxPenaltyMS-BandwidthSlowMinPenaltyMS)))
		return pen, false, effPeakBps, histMaxBps, lastBps
	}
	// Reward nodes with proven high-speed capacity (>= 10 MB/s up to >= 40 MB/s).
	if effPeakBps >= BandwidthFastThresholdBps {
		if effPeakBps >= BandwidthUltraThresholdBps {
			return -BandwidthFastMaxBonusMS, false, effPeakBps, histMaxBps, lastBps
		}
		ratio := float64(effPeakBps-BandwidthFastThresholdBps) / float64(BandwidthUltraThresholdBps-BandwidthFastThresholdBps)
		bonus := BandwidthFastMinBonusMS + int(math.Round(ratio*float64(BandwidthFastMaxBonusMS-BandwidthFastMinBonusMS)))
		return -bonus, false, effPeakBps, histMaxBps, lastBps
	}
	return 0, false, effPeakBps, histMaxBps, lastBps
}

// ObserveBandwidthSample records either a passive real-traffic throughput sample
// (isActiveProbe=false) or an active 512 KB micro-burst capacity measurement
// (isActiveProbe=true) for uid.
func (t *HealthTable) ObserveBandwidthSample(uid string, bps int64, isActiveProbe bool, now time.Time) {
	if t == nil || uid == "" || bps < 0 {
		return
	}
	ts := unixAt(now)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureBandwidthLocked()
	b := t.bandwidth[uid]

	if isActiveProbe {
		b.LastProbeUnix = ts
		b.LastMeasuredBps = bps
		b.LastSampleUnix = ts
		if bps < BandwidthThrottleThresholdBps {
			b.Throttled = true
			b.ThrottledUntil = ts + BandwidthThrottleHoldSec
			// Discount stale recent peak when the node is actively choked right now.
			if rec := decayedRecentPeakAt(b, ts); rec > bps && bps > 0 {
				b.RecentPeakBps = bps
				b.RecentPeakUnix = ts
			}
		} else {
			if bps >= BandwidthRecoveryThresholdBps {
				b.Throttled = false
				b.ThrottledUntil = 0
			}
			if rec := decayedRecentPeakAt(b, ts); bps >= rec {
				b.RecentPeakBps = bps
				b.RecentPeakUnix = ts
			}
			if bps > b.HistoricalMaxBps {
				b.HistoricalMaxBps = bps
			}
		}
		t.bandwidth[uid] = b
		return
	}

	if bps == 0 {
		return
	}
	b.LastSampleUnix = ts
	b.LastMeasuredBps = bps
	if bps >= BandwidthRecoveryThresholdBps {
		b.Throttled = false
		b.ThrottledUntil = 0
	}
	if rec := decayedRecentPeakAt(b, ts); bps >= rec {
		b.RecentPeakBps = bps
		b.RecentPeakUnix = ts
	}
	if bps > b.HistoricalMaxBps {
		b.HistoricalMaxBps = bps
	}
	t.bandwidth[uid] = b
}

// HydrateNodeMaxBandwidth seeds historical max throughput per NodeUID from persisted evidence.
func (t *HealthTable) HydrateNodeMaxBandwidth(peaks map[string]int64) {
	if t == nil || len(peaks) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureBandwidthLocked()
	for uid, peak := range peaks {
		if uid == "" || peak <= 0 {
			continue
		}
		b := t.bandwidth[uid]
		if peak > b.HistoricalMaxBps {
			b.HistoricalMaxBps = peak
			t.bandwidth[uid] = b
		}
	}
}

// ExportNodeMaxBandwidth snapshots non-zero historical max throughput per NodeUID for persistence.
func (t *HealthTable) ExportNodeMaxBandwidth() map[string]int64 {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.bandwidth) == 0 {
		return nil
	}
	out := make(map[string]int64, len(t.bandwidth))
	for uid, b := range t.bandwidth {
		if uid != "" && b.HistoricalMaxBps > 0 {
			out[uid] = b.HistoricalMaxBps
		}
	}
	return out
}

// BandwidthInfo returns the current effective peak Bps, historical max Bps, last measured Bps,
// millisecond score adjustment (negative=fast bonus, positive=slow/throttle penalty), and throttle state.
func (t *HealthTable) BandwidthInfo(uid string, now time.Time) (effPeakBps int64, histMaxBps int64, lastBps int64, deltaMS int, throttled bool) {
	if t == nil || uid == "" {
		return 0, 0, 0, 0, false
	}
	ts := unixAt(now)
	t.mu.RLock()
	defer t.mu.RUnlock()
	deltaMS, throttled, effPeakBps, histMaxBps, lastBps = t.bandwidthScoreLocked(uid, ts)
	return effPeakBps, histMaxBps, lastBps, deltaMS, throttled
}

// NeedsBandwidthProbeOnSelect reports whether a candidate winner should run a lightweight
// 512 KB micro-burst verification before taking traffic. Nodes that recently proved >= 2 MB/s
// via real traffic or passed an active probe within BandwidthProbeTTLSec skip redundant probing.
func (t *HealthTable) NeedsBandwidthProbeOnSelect(uid string, now time.Time) bool {
	if t == nil || uid == "" {
		return false
	}
	ts := unixAt(now)
	t.mu.RLock()
	defer t.mu.RUnlock()
	b, ok := t.bandwidth[uid]
	if !ok {
		return true
	}
	if b.Throttled && (b.ThrottledUntil == 0 || ts < b.ThrottledUntil) {
		return false
	}
	// Fresh real traffic already proved healthy capacity recently.
	if b.RecentPeakUnix > 0 && (ts-b.RecentPeakUnix) < BandwidthProbeTTLSec && decayedRecentPeakAt(b, ts) >= BandwidthSlowThresholdBps {
		return false
	}
	if b.LastProbeUnix > 0 && (ts-b.LastProbeUnix) < BandwidthProbeTTLSec {
		return false
	}
	return true
}

// ProbeBandwidth streams a bounded micro-burst payload (default 512 KB) through an isolated
// probe slot to measure real sustained TCP throughput and catch 100 KB/s choked relays.
func (p *SlotPool) ProbeBandwidth(ctx context.Context, node Node, targetURL string, maxBytes int, timeout time.Duration, baseClient *http.Client) (int64, int64, error) {
	if p == nil {
		return 0, 0, errors.New("slot pool unavailable")
	}
	if targetURL == "" {
		targetURL = DefaultBandwidthProbeURL
	}
	if maxBytes <= 0 {
		maxBytes = DefaultBandwidthProbeBytes
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	select {
	case slot := <-p.slots:
		defer func() { p.slots <- slot }()
		if p.controller != nil {
			if err := p.controller.SetSlot(ctx, slot, node.ProviderID, node.Name); err != nil {
				return 0, 0, err
			}
		}
		var client http.Client
		if baseClient != nil {
			client = *baseClient
		}
		if slot < len(p.proxyURLs) && p.proxyURLs[slot] != "" {
			if pu, err := url.Parse(p.proxyURLs[slot]); err == nil {
				var tr *http.Transport
				if existing, ok := client.Transport.(*http.Transport); ok && existing != nil {
					tr = existing.Clone()
				} else {
					tr = http.DefaultTransport.(*http.Transport).Clone()
				}
				tr.Proxy = http.ProxyURL(pu)
				tr.DisableKeepAlives = true
				client.Transport = tr
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
		if err != nil {
			return 0, 0, err
		}
		req.Header.Set("Cache-Control", "no-store")
		reqStart := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			return 0, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return 0, 0, fmt.Errorf("bandwidth probe HTTP %d", resp.StatusCode)
		}

		bodyStart := time.Now()
		buf := make([]byte, 32*1024)
		var total int64
		limited := io.LimitReader(resp.Body, int64(maxBytes))
		for {
			n, rerr := limited.Read(buf)
			if n > 0 {
				total += int64(n)
			}
			if rerr != nil {
				elapsed := time.Since(bodyStart)
				reqElapsed := time.Since(reqStart)
				if errors.Is(rerr, io.EOF) {
					if total == 0 {
						return 0, 0, errors.New("empty bandwidth probe payload")
					}
					sec := elapsed.Seconds()
					if sec < 0.002 {
						sec = 0.002
					}
					return int64(math.Round(float64(total) / sec)), total, nil
				}
				// If HTTP 200 headers arrived and the body transfer hit our timeout after >= 350ms,
				// compute actual achieved throughput (e.g., 250 KB over 2.5s = 100 KB/s choked link!).
				if reqElapsed >= 350*time.Millisecond && (errors.Is(rerr, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded)) {
					sec := math.Max(elapsed.Seconds(), 0.20)
					bps := int64(math.Round(float64(total) / sec))
					if bps < 1 {
						bps = 1
					}
					return bps, total, nil
				}
				return 0, total, rerr
			}
		}
	case <-ctx.Done():
		return 0, 0, ctx.Err()
	}
}
