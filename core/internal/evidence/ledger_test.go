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
	if len(review.Providers) != 2 || review.Providers[0].ID != "prov-a" {
		t.Fatalf("expected prov-a ranked ahead of prov-b in monthly review, got %+v", review.Providers)
	}
	if len(review.Recommendations) == 0 || !strings.Contains(strings.Join(review.Recommendations, "\n"), "虚快机场") {
		t.Fatalf("expected monthly review recommendation calling out flaky provider, got %v", review.Recommendations)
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
}
