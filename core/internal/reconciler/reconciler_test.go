package reconciler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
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

func TestHydrateFromLiveRestoresActiveRoutes(t *testing.T) {
	ctx := context.Background()
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/proxies" {
			t.Errorf("unexpected controller request: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(`{"proxies":{
			"Overseas":{"now":"Overseas preferred"},
			"Overseas preferred":{"now":"[alpha] Japan"},
			"[alpha] Japan":{"type":"Socks5"},
			"AI":{"now":"Overseas"},
			"Streaming":{"now":"NETFLEET-DIRECT-GUARD"},
			"Loop":{"now":"Loop child"},
			"Loop child":{"now":"Loop"}
		}}`))
	}))
	defer controller.Close()

	r := New(nil, &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}, "")
	defer r.Close()
	manifest := compiler.Manifest{
		Nodes: []compiler.ManifestNode{{Name: "Japan", ProviderID: "alpha", RegionID: "jp", Role: "primary"}},
		RouteUnits: []compiler.RouteUnit{
			{ID: "overseas", EgressID: "overseas", Group: "Overseas"},
			{ID: "ai", EgressID: "ai", Group: "AI", FallbackRouteUnitID: "overseas"},
			{ID: "streaming", EgressID: "streaming", Group: "Streaming"},
			{ID: "loop", EgressID: "loop", Group: "Loop"},
		},
	}
	if err := r.applyRouteResult(ctx, RouteState{
		ID: "overseas", SelectedLeaf: "[alpha] Japan", DataPath: "preferred", DelayMS: 42, Qualification: prober.Passed,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.HydrateFromLive(ctx, policy.PolicyDocumentV3{}, manifest); err != nil {
		t.Fatal(err)
	}
	snapshot := r.Snapshot()
	if !snapshot.Active || !snapshot.RuntimeOK || len(snapshot.Routes) != 4 {
		t.Fatalf("unexpected runtime state: %+v", snapshot)
	}
	preferred := snapshot.Routes[0]
	if preferred.State != "normal" || preferred.DataPath != "preferred" ||
		preferred.SelectedGroup != "Overseas preferred" || preferred.SelectedLeaf != "[alpha] Japan" ||
		preferred.ProviderID != "alpha" || preferred.RegionID != "jp" || preferred.Role != "primary" ||
		preferred.DelayMS != 42 || preferred.Qualification != prober.Passed {
		t.Fatalf("unexpected preferred route: %+v", preferred)
	}
	if route := snapshot.Routes[1]; route.State != "fallback_degraded" ||
		route.DataPath != "fallback" || route.FallbackRouteUnitID != "overseas" || route.SelectedLeaf != preferred.SelectedLeaf {
		t.Fatalf("unexpected fallback route: %+v", route)
	}
	if route := snapshot.Routes[2]; route.State != "direct_degraded" || route.DataPath != "direct" ||
		route.SelectedGroup != "Streaming" || route.SelectedLeaf != "NETFLEET-DIRECT-GUARD" {
		t.Fatalf("unexpected direct route: %+v", route)
	}
	if route := snapshot.Routes[3]; route.SelectedLeaf != "" || route.DataPath != "" {
		t.Fatalf("cycle resolved to a false route: %+v", route)
	}
}
