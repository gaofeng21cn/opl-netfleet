package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

func TestLedger30DayEvictionPersistenceAndFailOpenLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "evidence.json")

	// Corrupt or legacy JSON must load Fail-Open without error.
	if err := os.WriteFile(path, []byte(`{"schema":"legacy-v1","corrupt":`), 0o600); err != nil {
		t.Fatal(err)
	}
	l := NewLedger(path)
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.Local)

	// Record 32 consecutive calendar days -> only trailing 30 days retained.
	for i := 0; i < 32; i++ {
		day := now.AddDate(0, 0, -(31 - i))
		l.ObserveRound(map[string]RoundEntitySnap{
			"p1": {AvailableNodes: 9, TotalNodes: 10, BestEffectiveDelay: 40, BestRawDelay: 38, ProbeTotal: 2, ProbePassed: 2},
		}, map[string]RoundEntitySnap{
			"tw": {AvailableNodes: 9, TotalNodes: 10, BestEffectiveDelay: 40, BestRawDelay: 38},
		}, day)
	}
	if err := l.Flush(true); err != nil {
		t.Fatalf("Flush(true): %v", err)
	}

	reloaded := NewLedger(path)
	sum := reloaded.ProviderSummary("p1", "primary", now)
	if sum.ObservedDays != MaxDays || len(sum.Days) != MaxDays {
		t.Fatalf("expected %d retained days after 32-day ingest, got observed=%d len=%d", MaxDays, sum.ObservedDays, len(sum.Days))
	}
	if sum.Grade != "excellent" {
		t.Fatalf("expected steady p1 graded excellent, got %s (%s)", sum.Grade, sum.Advice)
	}
}

func TestLedgerFlushThrottlingAndNormalizedFailoverRate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "evidence.json")
	cur := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)

	l := NewLedger(path)
	l.nowFn = func() time.Time { return cur }

	// Provider A (heavy primary): 20h active duty, only 1 failover => 0.05/hr (excellent!).
	// Provider B (fast but flaky reserve): 1h active duty, 3 failovers => 3.00/hr (poor!).
	l.ObserveRound(map[string]RoundEntitySnap{
		"prov-a": {AvailableNodes: 10, TotalNodes: 10, BestEffectiveDelay: 45, BestRawDelay: 42, ProbeTotal: 5, ProbePassed: 5},
		"prov-b": {AvailableNodes: 8, TotalNodes: 10, BestEffectiveDelay: 25, BestRawDelay: 25, ProbeTotal: 5, ProbePassed: 2},
	}, map[string]RoundEntitySnap{
		"tw": {AvailableNodes: 10, TotalNodes: 10, BestEffectiveDelay: 45, BestRawDelay: 42},
	}, cur)
	l.ObserveActiveTick([]string{"prov-a"}, []string{"tw"}, 20*3600, cur)
	l.ObserveFailover("prov-a", "tw", cur)
	l.ObserveActiveTick([]string{"prov-b"}, []string{"tw"}, 3600, cur)
	for i := 0; i < 3; i++ {
		l.ObserveFailover("prov-b", "tw", cur)
	}

	if err := l.Flush(false); err != nil {
		t.Fatalf("first Flush(false): %v", err)
	}
	st1, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected persisted file: %v", err)
	}
	if st1.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode on evidence.json, got %o", st1.Mode().Perm())
	}

	// Dirty mutation 5m later must be throttled by Flush(false) to protect OpenWrt flash.
	cur = cur.Add(5 * time.Minute)
	l.ObserveFailover("prov-b", "", cur)
	if err := l.Flush(false); err != nil {
		t.Fatal(err)
	}
	reloadedThrottled := NewLedger(path)
	if got := reloadedThrottled.ProviderSummary("prov-b", "reserve", cur).FailoverCount; got != 3 {
		t.Fatalf("expected second flush within 30m throttled (count=3 on disk), got %d", got)
	}

	// After 31 minutes Flush(false) succeeds.
	cur = cur.Add(31 * time.Minute)
	if err := l.Flush(false); err != nil {
		t.Fatal(err)
	}
	reloadedAfter := NewLedger(path)
	sumA := reloadedAfter.ProviderSummary("prov-a", "primary", cur)
	sumB := reloadedAfter.ProviderSummary("prov-b", "reserve", cur)
	if sumA.Grade != "excellent" || sumA.FailoversPerActiveHour == nil || *sumA.FailoversPerActiveHour > 0.06 {
		t.Fatalf("expected high-duty prov-a graded excellent (~0.05/h), got %+v", sumA)
	}
	if sumB.Grade != "poor" || sumB.FailoversPerActiveHour == nil || *sumB.FailoversPerActiveHour < 3.5 {
		t.Fatalf("expected flaky prov-b graded poor (~4.0/h), got %+v", sumB)
	}

	review := reloadedAfter.BuildMonthlyReview([]ReviewEntity{
		{ID: "prov-a", DisplayName: "稳健主力", Role: "primary", Enabled: true},
		{ID: "prov-b", DisplayName: "虚快机场", Role: "reserve", Enabled: true},
	}, []ReviewEntity{
		{ID: "tw", DisplayName: "台湾", Enabled: true},
	}, cur)
	if len(review.Providers) != 2 || review.Providers[0].ID != "prov-a" || review.Providers[0].GradeLabel != "平稳" {
		t.Fatalf("expected objective steady label on prov-a ranked ahead of prov-b, got %+v", review.Providers)
	}
	if len(review.Recommendations) != 0 {
		t.Fatalf("expected zero subjective recommendation prose in objective review, got %v", review.Recommendations)
	}
}

func TestObserveFailoverForNodeCoalescesMultiEgressAndGuardsDay1HighUptime(t *testing.T) {
	l := NewLedger("")
	cur := time.Date(2026, 12, 7, 16, 0, 0, 0, time.Local)

	// Simulate Kuromis on Day 1: 16/16 available rounds (100.0% uptime), 17ms avg delay, 42/42 probes, 3.81h active.
	for i := 0; i < 16; i++ {
		l.ObserveRound(map[string]RoundEntitySnap{
			"kuromis": {AvailableNodes: 34, TotalNodes: 37, BestEffectiveDelay: 17, BestRawDelay: 16, ProbeTotal: 3, ProbePassed: 3},
		}, map[string]RoundEntitySnap{
			"hong_kong": {AvailableNodes: 8, TotalNodes: 8, BestEffectiveDelay: 17, BestRawDelay: 16},
		}, cur)
	}
	l.ObserveActiveTick([]string{"kuromis"}, []string{"hong_kong"}, 13725, cur)

	// One shared HK leaf node failing across 3 egresses within 5 seconds must count as ONE failover, not 3.
	if !l.ObserveFailoverForNode("kuromis", "hong_kong", "kuromis:hk-01", cur) {
		t.Fatalf("expected first failover for node kuromis:hk-01 to record")
	}
	if l.ObserveFailoverForNode("kuromis", "hong_kong", "kuromis:hk-01", cur.Add(2*time.Second)) {
		t.Fatalf("expected duplicate multi-egress failover for kuromis:hk-01 within 30s to be coalesced")
	}
	if l.ObserveFailoverForNode("kuromis", "hong_kong", "kuromis:hk-01", cur.Add(10*time.Second)) {
		t.Fatalf("expected third multi-egress failover for kuromis:hk-01 within 30s to be coalesced")
	}
	// A distinct SG node failing later records normally.
	if !l.ObserveFailoverForNode("kuromis", "singapore", "kuromis:sg-01", cur.Add(20*time.Minute)) {
		t.Fatalf("expected distinct node kuromis:sg-01 failover to record")
	}

	sum := l.ProviderSummary("kuromis", "primary", cur.Add(25*time.Minute))
	if sum.FailoverCount != 2 {
		t.Fatalf("expected deduplicated FailoverCount=2, got %d", sum.FailoverCount)
	}
	if sum.Grade != "watch" || sum.GradeLabel != "有波动" {
		t.Fatalf("expected 100%% uptime / 17ms Day-1 provider with 2 leaf switches graded watch/有波动, got %s/%s (%s)", sum.Grade, sum.GradeLabel, sum.Advice)
	}

	// Even with legacy 4 failovers on Day 1 (1.05/h) at 100% pool uptime & 100% probe pass, it stays watch/有波动.
	l.ObserveFailover("kuromis", "hong_kong", cur.Add(40*time.Minute))
	l.ObserveFailover("kuromis", "hong_kong", cur.Add(45*time.Minute))
	legacySum := l.ProviderSummary("kuromis", "primary", cur.Add(50*time.Minute))
	if legacySum.Grade == "poor" || strings.Contains(legacySum.GradeLabel, "推荐") {
		t.Fatalf("Day-1 sample must stay objective and non-poor, got %+v", legacySum)
	}
}

func TestRecordSelectionRoundPopulatesTimelineAndLedger(t *testing.T) {
	health := prober.NewHealthTable()
	ledger := NewLedger("")
	now := time.Unix(1_700_000_200, 0)
	health.Put(prober.Sample{Node: prober.Node{UID: "u1", ProviderID: "p1", RegionID: "hk"}, State: prober.Available, DelayMS: 18, At: now})
	health.Put(prober.Sample{Node: prober.Node{UID: "u2", ProviderID: "p2", RegionID: "hk"}, State: prober.Failed, At: now})

	man := &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "u1", ProviderID: "p1", Name: "HK 01", RegionID: "hk", Role: "primary"},
			{UID: "u2", ProviderID: "p2", Name: "HK 02", RegionID: "hk", Role: "reserve"},
		},
	}
	RecordSelectionRound(health, ledger, man, []ProbeOutcome{{ProviderID: "p1", RegionID: "hk", Total: 1, Passed: 1}}, now)

	tl := health.Timeline2h("region", "hk", now)
	if len(tl) != 24 || tl[23].State != "degraded" || tl[23].BestEffectiveMS != 18 || tl[23].HealthyNodes != 1 || tl[23].TotalNodes != 2 {
		t.Fatalf("unexpected 2h timeline last slot: %+v", tl[23])
	}
	sum := ledger.ProviderSummary("p1", "primary", now)
	if sum.ObservedDays != 1 || sum.ProbePassed != 1 || sum.ProbeTotal != 1 {
		t.Fatalf("unexpected provider ledger summary: %+v", sum)
	}

	// Continuous 45s health ticks across the next 5-minute buckets must fill every
	// intermediate 2h timeline slot ("ok" without gray gaps) without inflating ObservedRounds.
	health.Put(prober.Sample{Node: prober.Node{UID: "u2", ProviderID: "p2", RegionID: "hk"}, State: prober.Available, DelayMS: 24, At: now.Add(5 * time.Minute)})
	for step := 1; step <= 5; step++ {
		RecordContinuousTimelineWithQuota(health, man, nil, now.Add(time.Duration(step*5)*time.Minute))
	}
	tlAfter := health.Timeline2h("region", "hk", now.Add(25*time.Minute))
	for idx := 19; idx <= 23; idx++ {
		if tlAfter[idx].State != "ok" {
			t.Fatalf("expected continuous 5m bucket %d to be ok (no gray gaps), got %+v", idx, tlAfter[idx])
		}
	}
}

func TestQuotaExhaustedIsolationAndDirtyLedgerSelfHealing(t *testing.T) {
	health := prober.NewHealthTable()
	ledger := NewLedger("")
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	health.Put(prober.Sample{Node: prober.Node{UID: "u-ok", ProviderID: "p-ok", RegionID: "hk"}, State: prober.Available, DelayMS: 22, At: now})

	man := &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "u-ok", ProviderID: "p-ok", Name: "HK 01", RegionID: "hk", Role: "primary"},
			{UID: "u-ex-1", ProviderID: "doggo", Name: "HK Doggo 01", RegionID: "hk", Role: "primary"},
			{UID: "u-ex-2", ProviderID: "doggo", Name: "HK Doggo 02", RegionID: "hk", Role: "primary"},
			{UID: "u-ex-3", ProviderID: "doggo", Name: "JP Doggo 01", RegionID: "jp", Role: "primary"},
		},
	}
	quota := map[string]string{
		"p-ok":  "available",
		"doggo": "exhausted",
	}
	RecordSelectionRoundWithQuota(health, ledger, man, nil, quota, now)

	// Shared region HK must NOT have its denominator diluted by doggo's dormant nodes.
	hkTL := health.Timeline2h("region", "hk", now)
	if hkTL[23].State != "ok" || hkTL[23].HealthyNodes != 1 || hkTL[23].TotalNodes != 1 {
		t.Fatalf("expected shared region hk 1/1 ok without exhausted dilution, got %+v", hkTL[23])
	}
	// Exhausted provider must NOT receive a false down slot or observed failed round.
	doggoTL := health.Timeline2h("provider", "doggo", now)
	if doggoTL[23].State != "unknown" {
		t.Fatalf("expected exhausted provider timeline slot to stay unknown, got %+v", doggoTL[23])
	}
	doggoSum := ledger.ProviderSummaryWithQuota("doggo", "primary", true, now)
	if doggoSum.ObservedDays != 0 || doggoSum.Grade != "insufficient" || doggoSum.GradeLabel != "流量已耗尽" {
		t.Fatalf("expected fresh exhausted provider graded insufficient/流量已耗尽, got %+v", doggoSum)
	}

	// Simulate pre-existing polluted evidence.json:
	// 1) doggo_a had 5 steady days, ran out mid-day on day -2 (10/30 rounds, 0 failovers), then 2 pure-zero days.
	// 2) doggo_b only had 3 pure-zero polluted days.
	for d := -7; d <= -3; d++ {
		dt := now.AddDate(0, 0, d)
		ledger.ObserveRound(map[string]RoundEntitySnap{
			"doggo_a": {AvailableNodes: 8, TotalNodes: 8, BestEffectiveDelay: 35, BestRawDelay: 35, ProbeTotal: 2, ProbePassed: 2},
		}, nil, dt)
	}
	midDay := now.AddDate(0, 0, -2)
	for r := 0; r < 10; r++ {
		ledger.ObserveRound(map[string]RoundEntitySnap{
			"doggo_a": {AvailableNodes: 8, TotalNodes: 8, BestEffectiveDelay: 36, BestRawDelay: 36},
		}, nil, midDay)
	}
	for r := 0; r < 20; r++ {
		ledger.ObserveRound(map[string]RoundEntitySnap{
			"doggo_a": {AvailableNodes: 0, TotalNodes: 8},
		}, nil, midDay)
	}
	for d := -1; d <= 0; d++ {
		dt := now.AddDate(0, 0, d)
		for r := 0; r < 24; r++ {
			ledger.ObserveRound(map[string]RoundEntitySnap{
				"doggo_a": {AvailableNodes: 0, TotalNodes: 8},
				"doggo_b": {AvailableNodes: 0, TotalNodes: 6},
			}, nil, dt)
		}
	}

	healedA := ledger.ProviderSummaryWithQuota("doggo_a", "primary", true, now)
	if healedA.Grade != "excellent" || healedA.UptimePct == nil || *healedA.UptimePct < 99.9 {
		t.Fatalf("expected polluted doggo_a to self-heal back to excellent (~100%% uptime), got %+v", healedA)
	}
	healedB := ledger.ProviderSummaryWithQuota("doggo_b", "reserve", true, now)
	if healedB.Grade != "insufficient" || healedB.GradeLabel != "流量已耗尽" || healedB.ObservedDays != 0 {
		t.Fatalf("expected pure-zero polluted doggo_b to self-heal to insufficient/流量已耗尽, got %+v", healedB)
	}

	review := ledger.BuildMonthlyReview([]ReviewEntity{
		{ID: "doggo_a", DisplayName: "狗狗加速 · 主号", Role: "primary", Enabled: true, QuotaExhausted: true},
		{ID: "doggo_b", DisplayName: "狗狗加速 · 副号", Role: "reserve", Enabled: true, QuotaExhausted: true},
		{ID: "doggo_c", DisplayName: "狗狗加速 · 三号", Role: "reserve", Enabled: true, QuotaExhausted: true},
	}, nil, now)
	if len(review.Recommendations) != 0 || review.Providers[0].GradeLabel != "平稳" || !review.Providers[0].QuotaExhausted {
		t.Fatalf("expected objective exhausted provider metrics with zero subjective recommendations, got %+v", review)
	}
}
