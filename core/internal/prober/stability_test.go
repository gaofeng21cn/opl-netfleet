package prober

import (
	"testing"
	"time"
	"unsafe"
)

func TestNodeStabilitySizeAndBoundedPruning(t *testing.T) {
	if sz := unsafe.Sizeof(NodeStability{}); sz != 40 {
		t.Fatalf("expected fixed 40-byte NodeStability struct, got %d bytes", sz)
	}

	tbl := NewHealthTable()
	now := time.Unix(1_700_000_000, 0)
	tbl.Put(Sample{Node: Node{UID: "keep"}, State: Available, DelayMS: 42, At: now})
	tbl.Put(Sample{Node: Node{UID: "stale"}, State: Failed, At: now})
	tbl.PutProbeResult("stale", "ai-gemini", QualificationResult{State: Passed, At: now})
	tbl.PutQualification(QualificationKey{NodeUID: "stale", ServiceID: "gemini"}, QualificationResult{State: Passed, At: now})

	tbl.PruneNodes(map[string]bool{"keep": true})

	if _, ok := tbl.Get("keep"); !ok {
		t.Fatal("expected keep sample retained")
	}
	if _, ok := tbl.Stability("keep"); !ok {
		t.Fatal("expected keep stability retained")
	}
	if _, ok := tbl.Get("stale"); ok {
		t.Fatal("expected stale sample pruned")
	}
	if _, ok := tbl.Stability("stale"); ok {
		t.Fatal("expected stale stability pruned")
	}
	if _, ok := tbl.GetProbeResult("stale", "ai-gemini"); ok {
		t.Fatal("expected stale probe result pruned")
	}
	if _, ok := tbl.GetQualification(QualificationKey{NodeUID: "stale", ServiceID: "gemini"}); ok {
		t.Fatal("expected stale qualification pruned")
	}
}

func TestNodeStabilityEWMAHalfLifeDeadzoneAndPassiveBucketDedupe(t *testing.T) {
	tbl := NewHealthTable()
	now := time.Unix(1_700_000_000, 0)

	// Cold start: single healthy sample sets RTTEWMA=40, JitterEWMA=0, EffectiveDelay=40, Degraded=false.
	tbl.Put(Sample{Node: Node{UID: "n1"}, State: Available, DelayMS: 40, At: now})
	eff, deg := tbl.EffectiveDelay("n1", 40, now)
	if eff != 40 || deg {
		t.Fatalf("expected cold-start effective delay 40ms healthy, got eff=%d degraded=%v", eff, deg)
	}

	// Jitter spike: 40ms -> 140ms => delta=100, Jitter=30, RTT=70 => EffectiveDelay = 70 + 60 = 130ms.
	now = now.Add(45 * time.Second)
	tbl.Put(Sample{Node: Node{UID: "n1"}, State: Available, DelayMS: 140, At: now})
	eff, deg = tbl.EffectiveDelay("n1", 140, now)
	if eff != 130 || deg {
		t.Fatalf("expected jitter-adjusted effective delay 130ms, got eff=%d degraded=%v", eff, deg)
	}

	// Passive warning burst: 20 log failures within the same 10-second bucket count ONCE (fail_eff=0.20 < 0.35).
	bucketTime := time.Unix(1_700_000_100, 0)
	for i := 0; i < 20; i++ {
		rec, failEff, isDeg := tbl.ObservePassiveLogFailure("n2", bucketTime.Add(time.Duration(i%9)*time.Second))
		if i == 0 && !rec {
			t.Fatal("first passive failure in bucket must record")
		}
		if i > 0 && rec {
			t.Fatalf("duplicate failure %d in same 10s bucket must be deduplicated", i)
		}
		if isDeg || failEff < 0.19 || failEff > 0.21 {
			t.Fatalf("single bucket must stay below 0.35 degraded threshold, got failEff=%.3f degraded=%v", failEff, isDeg)
		}
	}

	// Second distinct 10s bucket crosses 0.35 threshold (0.20 + 0.80*0.20 = 0.36 >= 0.35 -> Degraded).
	nextBucket := bucketTime.Add(10 * time.Second)
	rec, failEff, isDeg := tbl.ObservePassiveLogFailure("n2", nextBucket)
	if !rec || !isDeg || failEff < 0.35 {
		t.Fatalf("second distinct 10s failure bucket must mark degraded, got rec=%v failEff=%.3f degraded=%v", rec, failEff, isDeg)
	}
	effN2, degN2 := tbl.EffectiveDelay("n2", 35, nextBucket)
	// 35ms + round(2000 * 0.36) = 35 + 720 = 755ms
	if !degN2 || effN2 < 750 || effN2 > 760 {
		t.Fatalf("expected ~755ms effective delay with penalty, got eff=%d degraded=%v", effN2, degN2)
	}

	// 15-minute half-life self-healing without any traffic: 0.36 * 0.5 = 0.18 (< 0.35, leaves degraded!).
	after15m := nextBucket.Add(15 * time.Minute)
	if tbl.IsDegraded("n2", after15m) {
		t.Fatalf("expected 15-minute half-life to heal node out of degraded tier, failEff=%.3f", tbl.EffectiveFail("n2", after15m))
	}

	// After 45 minutes (0.36 * 0.125 = 0.045 < 0.10 deadzone): penalty drops to 0ms cleanly.
	after45m := nextBucket.Add(45 * time.Minute)
	effHealed, degHealed := tbl.EffectiveDelay("n2", 35, after45m)
	if degHealed || effHealed != 35 {
		t.Fatalf("expected deadzone (<0.10) to clear residual penalty back to 35ms, got eff=%d degraded=%v", effHealed, degHealed)
	}

	// Explicit failover demotion sets floor >= 0.50 immediately.
	failoverEff := tbl.ObserveFailover("n3", after45m)
	if failoverEff < 0.50 || !tbl.IsDegraded("n3", after45m) {
		t.Fatalf("expected ObserveFailover floor >= 0.50 and degraded=true, got %.3f", failoverEff)
	}

	// Service qualification Passed decays FailEWMA without altering RTTEWMA.
	tbl.ObserveSuccess("n3", 950, false, after45m)
	stN3, _ := tbl.Stability("n3")
	if stN3.RTTEWMA != 0 {
		t.Fatalf("qualification probe must not pollute RTTEWMA, got %v", stN3.RTTEWMA)
	}
}

func TestNodeOnlyPenaltySparesHealthySiblingsAndPreserves2hTimeline(t *testing.T) {
	tbl := NewHealthTable()
	now := time.Unix(1_700_003_600, 0)
	tbl.Put(Sample{Node: Node{UID: "a1", ProviderID: "flaky", RegionID: "sg"}, State: Available, DelayMS: 35, At: now})
	tbl.Put(Sample{Node: Node{UID: "a2", ProviderID: "flaky", RegionID: "sg"}, State: Available, DelayMS: 35, At: now})
	tbl.Put(Sample{Node: Node{UID: "b1", ProviderID: "steady", RegionID: "sg"}, State: Available, DelayMS: 65, At: now})

	// Repeated failovers on a1 demote ONLY a1 while sparing healthy sibling a2 (0ms provider co-penalty).
	tbl.ObserveFailoverWithProvider("a1", "flaky", now)
	tbl.ObserveFailoverWithProvider("a1", "flaky", now.Add(20*time.Second))

	effA1, degA1, _, _, nodePenA1, provPenA1 := tbl.EffectiveDelayWithProvider("a1", "flaky", 35, now.Add(20*time.Second))
	if !degA1 || nodePenA1 < 900 || provPenA1 != 0 || effA1 < 935 {
		t.Fatalf("expected failed node a1 demoted at node level with 0ms provider penalty, got deg=%v nodePen=%d provPen=%d eff=%d", degA1, nodePenA1, provPenA1, effA1)
	}

	effA2, degA2, _, _, nodePenA2, provPenA2 := tbl.EffectiveDelayWithProvider("a2", "flaky", 35, now.Add(20*time.Second))
	if degA2 || nodePenA2 != 0 || provPenA2 != 0 || effA2 != 35 {
		t.Fatalf("expected healthy sibling a2 spared from provider-wide penalty (35ms), got deg=%v nodePen=%d provPen=%d eff=%d", degA2, nodePenA2, provPenA2, effA2)
	}

	// Observational provider failover EWMA is still tracked and decays over healthy rounds.
	if tbl.ProviderFailEWMA("flaky", now.Add(20*time.Second)) <= 0 {
		t.Fatal("expected observational ProviderFailEWMA > 0 after failovers")
	}
	for i := 0; i < 6; i++ {
		tbl.ObserveProviderHealthyRound("flaky", now.Add(time.Duration(i+1)*time.Minute))
	}
	if pen := tbl.ProviderPenaltyMS("flaky", now.Add(30*time.Minute)); pen != 0 {
		t.Fatalf("expected 0ms provider penalty, got %d", pen)
	}

	// 2h timeline ring preserves chronological 24 slots and coalesces failovers in the same 5m bucket.
	tbl.RecordTimelineSample("region", "sg", TimelineSlot{BucketUnix: now.Unix(), State: "ok", BestEffectiveMS: 65, BestRawMS: 65, HealthyNodes: 2, TotalNodes: 3})
	tbl.RecordTimelineFailover("flaky", "sg", now.Add(30*time.Second))
	slots := tbl.Timeline2h("region", "sg", now.Add(30*time.Second))
	if len(slots) != 24 || slots[23].State != "degraded" || slots[23].FailoverCount != 1 || slots[0].State != "unknown" {
		t.Fatalf("unexpected 2h timeline slots: first=%+v last=%+v", slots[0], slots[23])
	}
}
