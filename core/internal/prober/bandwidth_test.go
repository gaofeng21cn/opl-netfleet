package prober

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBandwidthThrottleDemotionAndHighSpeedBonus(t *testing.T) {
	now := time.Unix(1700000000, 0)
	tbl := NewHealthTable()

	// Node A: low ping (17ms) but choked to 100 KB/s on active micro-burst probe.
	tbl.ObserveSuccess("sg-choked", 17, true, now)
	tbl.ObserveBandwidthSample("sg-choked", 100*1024, true, now)

	effA, degA, rawA, _, penA, _ := tbl.EffectiveDelayWithProvider("sg-choked", "kuromis", 17, now)
	if !degA {
		t.Fatalf("expected 100 KB/s choked node to be marked degraded")
	}
	if rawA != 17 || penA < 1000 || effA < 1200 {
		t.Fatalf("expected choked node penalty >= 1000ms, got raw=%d pen=%d eff=%d", rawA, penA, effA)
	}

	// Node B: 34ms ping in Taiwan, proven 35 MB/s peak throughput.
	tbl.ObserveSuccess("tw-fast", 34, true, now)
	tbl.ObserveBandwidthSample("tw-fast", 35*1024*1024, false, now)

	effB, degB, rawB, _, penB, _ := tbl.EffectiveDelayWithProvider("tw-fast", "kuromis", 34, now)
	if degB || penB != 0 {
		t.Fatalf("expected fast node healthy without penalty, got deg=%v pen=%d", degB, penB)
	}
	if effB >= rawB {
		t.Fatalf("expected high-speed node to receive throughput bonus (< %dms), got eff=%d", rawB, effB)
	}

	// Passive light browsing (20 KB/s) on Node B must NOT overwrite peak capacity or trigger false throttle!
	tbl.ObserveBandwidthSample("tw-fast", 20*1024, false, now.Add(30*time.Second))
	effB2, degB2, _, _, _, _ := tbl.EffectiveDelayWithProvider("tw-fast", "kuromis", 34, now.Add(30*time.Second))
	if degB2 || effB2 >= rawB {
		t.Fatalf("passive light browsing should never penalize proven high-speed node: deg=%v eff=%d", degB2, effB2)
	}

	// Real fast traffic (>= 500 KB/s) on previously choked Node A clears its throttle state immediately.
	tbl.ObserveBandwidthSample("sg-choked", 8*1024*1024, false, now.Add(2*time.Minute))
	_, degRecovered, _, _, _, _ := tbl.EffectiveDelayWithProvider("sg-choked", "kuromis", 17, now.Add(2*time.Minute))
	if degRecovered {
		t.Fatalf("expected throttle to clear once real traffic >= 500 KB/s is observed")
	}
}

func TestSlotPoolProbeBandwidthDetectsFastAndSlowStreams(t *testing.T) {
	fastPayload := make([]byte, 256*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") == "choked" {
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			chunk := make([]byte, 10*1024) // 10 KB every 120ms => ~83 KB/s (< 300 KB/s)
			for i := 0; i < 8; i++ {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(120 * time.Millisecond):
				}
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fastPayload)
	}))
	defer srv.Close()

	pool := NewSlotPool(1, nil)
	node := Node{ProviderID: "kuromis", Name: "SG-01", UID: "u-sg-01"}

	fastBps, fastRead, err := pool.ProbeBandwidth(context.Background(), node, srv.URL+"?mode=fast", 256*1024, time.Second, srv.Client())
	if err != nil {
		t.Fatalf("fast ProbeBandwidth error: %v", err)
	}
	if fastRead != 256*1024 || fastBps < 2*1024*1024 {
		t.Fatalf("expected fast throughput >= 2MB/s, got bps=%d read=%d", fastBps, fastRead)
	}

	slowBps, slowRead, err := pool.ProbeBandwidth(context.Background(), node, srv.URL+"?mode=choked", 256*1024, 550*time.Millisecond, srv.Client())
	if err != nil {
		t.Fatalf("choked ProbeBandwidth should compute partial timeout throughput rather than error: %v", err)
	}
	if slowRead == 0 || slowBps >= BandwidthThrottleThresholdBps {
		t.Fatalf("expected choked stream < %d B/s, got bps=%d read=%d", BandwidthThrottleThresholdBps, slowBps, slowRead)
	}
}
