package reconciler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
)

func int64Ptr(v int64) *int64 { return &v }

func TestSelectBestPrimaryMarginsAndQuotaTieBreak(t *testing.T) {
	cands := []Candidate{
		{ProviderID: "res", RegionID: "jp", NodeUID: "r1", Role: "reserve", DelayMS: 10, Available: true},
		{ProviderID: "p1", RegionID: "jp", NodeUID: "n1", Role: "primary", DelayMS: 120, RemainingBytes: int64Ptr(100), Available: true},
		{ProviderID: "p2", RegionID: "jp", NodeUID: "n2", Role: "primary", DelayMS: 120, RemainingBytes: int64Ptr(500), Available: true},
		{ProviderID: "p1", RegionID: "sg", NodeUID: "n3", Role: "primary", DelayMS: 50, RemainingBytes: int64Ptr(200), Available: true},
	}
	// Primary preferred over reserve even when reserve has lower latency; tie on delay picks higher remaining quota.
	dec := SelectBest(cands, nil, "jp", 150, 150)
	if !dec.Changed || dec.Candidate.NodeUID != "n2" {
		t.Fatalf("expected n2 via quota tie-break, got %+v", dec)
	}
	// Current in jp at 120ms vs sg at 50ms (diff 70 < 150 margin): retain current.
	cur := dec.Candidate
	dec2 := SelectBest(cands, &cur, "", 150, 150)
	if dec2.Changed || dec2.Candidate.NodeUID != "n2" {
		t.Fatalf("expected region switch margin retention, got %+v", dec2)
	}
	// With diff >= 150ms (current 220 vs sg 50), switch to sg.
	cur.DelayMS = 220
	dec3 := SelectBest(cands, &cur, "", 150, 150)
	if !dec3.Changed || dec3.Candidate.NodeUID != "n3" {
		t.Fatalf("expected region switch to n3, got %+v", dec3)
	}
}

func TestDegradedBackoffAndLevel4RecoveryResume(t *testing.T) {
	if got := DegradedBackoff(1); got != 60*time.Second {
		t.Fatalf("step 1 = %v", got)
	}
	if got := DegradedBackoff(2); got != 180*time.Second {
		t.Fatalf("step 2 = %v", got)
	}
	if got := DegradedBackoff(5); got != 300*time.Second {
		t.Fatalf("step 5 = %v", got)
	}

	plat := &stubPlatform{recoverErr: errors.New("profile missing"), safe: true, persistent: true}
	recPath := filepath.Join(t.TempDir(), "recovery.json")
	rec := New(plat, nil, recPath)
	defer rec.Close()

	if err := rec.Monitor(context.Background(), 60*time.Millisecond, "profile:orig"); err != nil {
		t.Fatal(err)
	}
	if rec.Snapshot().Recovery != "passthrough" || rec.RecoveryInfo() == nil {
		t.Fatalf("expected passthrough recovery state, got %+v", rec.Snapshot())
	}
	if _, err := os.Stat(recPath); err != nil {
		t.Fatalf("recovery.json not written: %v", err)
	}

	// Resume clears recovery state once platform is ready again.
	plat.ready = true
	if err := rec.Resume(context.Background(), testCompiledFixture(), ""); err != nil {
		t.Fatal(err)
	}
	if rec.Snapshot().Recovery != "" || rec.RecoveryInfo() != nil {
		t.Fatalf("expected cleared recovery after resume, got %+v", rec.Snapshot())
	}
	if _, err := os.Stat(recPath); !os.IsNotExist(err) {
		t.Fatalf("expected recovery.json removed, err=%v", err)
	}
}

type stubPlatform struct {
	ready      bool
	recoverErr error
	safe       bool
	persistent bool
}

func (s *stubPlatform) Start(context.Context) error           { return nil }
func (s *stubPlatform) Stop(context.Context) error            { return nil }
func (s *stubPlatform) Recover(context.Context, string) error { return s.recoverErr }
func (s *stubPlatform) Passthrough(context.Context) (bool, bool, error) {
	return s.safe, s.persistent, nil
}
func (s *stubPlatform) Ready(context.Context) (bool, error) { return s.ready, nil }

func testCompiledFixture() compiler.Compiled {
	return compiler.Compiled{YAML: []byte("mixed-port: 0\nmode: rule\nrules:\n  - MATCH,DIRECT\n")}
}

func TestOrderCandidatesForProbingCoversRegionsAndProvidersBeforeRepeat(t *testing.T) {
	cands := []Candidate{
		{ProviderID: "p1", RegionID: "jp", NodeUID: "jp1-1", NodeName: "JP1", Role: "primary", DelayMS: 10, Available: true},
		{ProviderID: "p1", RegionID: "jp", NodeUID: "jp1-2", NodeName: "JP2", Role: "primary", DelayMS: 11, Available: true},
		{ProviderID: "p1", RegionID: "jp", NodeUID: "jp1-3", NodeName: "JP3", Role: "primary", DelayMS: 12, Available: true},
		{ProviderID: "p1", RegionID: "jp", NodeUID: "jp1-4", NodeName: "JP4", Role: "primary", DelayMS: 13, Available: true},
		{ProviderID: "p2", RegionID: "jp", NodeUID: "jp2-1", NodeName: "JP2-1", Role: "primary", DelayMS: 40, Available: true},
		{ProviderID: "p2", RegionID: "sg", NodeUID: "sg2-1", NodeName: "SG1", Role: "primary", DelayMS: 80, Available: true},
		{ProviderID: "p1", RegionID: "us", NodeUID: "us1-1", NodeName: "US1", Role: "primary", DelayMS: 150, Available: true},
		{ProviderID: "res", RegionID: "tw", NodeUID: "twr-1", NodeName: "TW1", Role: "reserve", DelayMS: 5, Available: true},
	}
	ordered := orderCandidatesForProbing(cands, "", "", 150, 150)
	if len(ordered) != len(cands) {
		t.Fatalf("expected %d candidates, got %d", len(cands), len(ordered))
	}
	top4Regions := map[string]bool{}
	top4Providers := map[string]bool{}
	for _, c := range ordered[:4] {
		top4Regions[c.RegionID] = true
		top4Providers[c.ProviderID] = true
	}
	if !top4Regions["jp"] || !top4Regions["sg"] || !top4Regions["us"] {
		t.Fatalf("expected top 4 to cover all primary regions jp/sg/us, got %+v", ordered[:4])
	}
	if !top4Providers["p1"] || !top4Providers["p2"] {
		t.Fatalf("expected top 4 to cover both p1 and p2 providers, got %+v", ordered[:4])
	}
	if ordered[len(ordered)-1].Role != "reserve" {
		t.Fatalf("expected reserve candidate after all primary candidates, got %+v", ordered[len(ordered)-1])
	}
}
