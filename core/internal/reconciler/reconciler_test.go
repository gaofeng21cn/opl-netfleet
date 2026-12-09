package reconciler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	// Intra-region adaptive low/mid/high hysteresis: 120ms vs 90ms (diff 30 < max(35, 36)=36) retains;
	// 158ms vs 75ms (diff 83 >= max(35, 47)=47) switches leaf within same region;
	// high-latency 600ms caps at configured 150ms (diff 120 retains, diff 180 switches);
	// cross-region healthy candidate never triggers unnecessary region jump while current region stays healthy.
	curLow := Candidate{ProviderID: "p2", RegionID: "tw", NodeUID: "tw1", Role: "primary", DelayMS: 120, Available: true}
	sameNear := Candidate{ProviderID: "p1", RegionID: "tw", NodeUID: "tw2", Role: "primary", DelayMS: 90, Available: true}
	if decRetain := SelectBest([]Candidate{curLow, sameNear}, &curLow, "", 150, 150); decRetain.Changed || decRetain.Candidate.NodeUID != "tw1" {
		t.Fatalf("expected adaptive margin retention (120 vs 90), got %+v", decRetain)
	}
	curMid := Candidate{ProviderID: "p1", RegionID: "au", NodeUID: "au1", Role: "primary", DelayMS: 158, Available: true}
	sameFast := Candidate{ProviderID: "p1", RegionID: "au", NodeUID: "au2", Role: "primary", DelayMS: 75, Available: true}
	decMidSwitch := SelectBest([]Candidate{curMid, sameFast}, &curMid, "", 150, 150)
	if !decMidSwitch.Changed || decMidSwitch.Candidate.NodeUID != "au2" {
		t.Fatalf("expected adaptive intra-region switch from 158ms au1 to 75ms au2, got %+v", decMidSwitch)
	}
	curHigh := Candidate{ProviderID: "p1", RegionID: "us", NodeUID: "us1", Role: "primary", DelayMS: 600, Available: true}
	nearHigh := Candidate{ProviderID: "p1", RegionID: "us", NodeUID: "us2", Role: "primary", DelayMS: 480, Available: true}
	if decCapRetain := SelectBest([]Candidate{curHigh, nearHigh}, &curHigh, "", 150, 150); decCapRetain.Changed {
		t.Fatalf("expected configured 150ms cap retention (600 vs 480), got %+v", decCapRetain)
	}
	farHigh := Candidate{ProviderID: "p1", RegionID: "us", NodeUID: "us3", Role: "primary", DelayMS: 420, Available: true}
	if decCapSwitch := SelectBest([]Candidate{curHigh, farHigh}, &curHigh, "", 150, 150); !decCapSwitch.Changed || decCapSwitch.Candidate.NodeUID != "us3" {
		t.Fatalf("expected configured 150ms cap intra-region switch (600 vs 420), got %+v", decCapSwitch)
	}
	crossFast := Candidate{ProviderID: "p1", RegionID: "sg", NodeUID: "sg1", Role: "primary", DelayMS: 35, Available: true}
	if decSticky := SelectBest([]Candidate{curHigh, crossFast}, &curHigh, "", 150, 150); decSticky.Changed || decSticky.Candidate.NodeUID != "us1" {
		t.Fatalf("expected healthy region stickiness to prevent jumping us -> sg, got %+v", decSticky)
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
	ordered := orderCandidatesForProbing(cands, "", "", "", 150, 150)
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

func TestHotReloadKeepsAppliedConfigWhenSelectorRestoreFails(t *testing.T) {
	for _, failure := range []string{"select", "readback", "mismatch", "config"} {
		t.Run(failure, func(t *testing.T) {
			var loads atomic.Int32
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodPut && req.URL.Path == "/configs":
					if loads.Add(1) == 1 && failure == "config" {
						http.Error(w, "reload failed", http.StatusBadRequest)
					}
				case req.Method == http.MethodPut && req.URL.Path == "/proxies/Overseas":
					if failure == "select" {
						http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
					}
				case req.Method == http.MethodGet && req.URL.Path == "/proxies":
					if failure == "readback" {
						http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
						return
					}
					_, _ = w.Write([]byte(`{"proxies":{"Overseas":{"now":"DIRECT"}}}`))
				default:
					t.Errorf("unexpected controller request: %s %s", req.Method, req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer controller.Close()
			r := New(nil, &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}, "")
			defer r.Close()
			r.state.Routes = []RouteState{{SelectedGroup: "Overseas", SelectedLeaf: "Japan"}}
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			previous := []byte("mode: rule\n")
			if err := os.WriteFile(configPath, previous, 0600); err != nil {
				t.Fatal(err)
			}
			next := compiler.Compiled{
				YAML: []byte("mode: global\n"),
				Manifest: compiler.Manifest{RouteUnits: []compiler.RouteUnit{
					{Group: "Overseas", Members: []string{"DIRECT", "Japan"}},
				}},
			}

			err := r.HotReload(context.Background(), configPath, next, configPath, "", nil)
			want, wantLoads := next.YAML, int32(1)
			if failure == "config" {
				want, wantLoads = previous, 2
			} else if err == nil && !r.Snapshot().RuntimeOK {
				t.Fatal("successful reload did not mark the runtime ready")
			}
			if (err != nil) != (failure == "config") {
				t.Fatalf("reload error = %v", err)
			}
			data, err := os.ReadFile(configPath)
			if err != nil || string(data) != string(want) || loads.Load() != wantLoads {
				t.Fatalf("config = %q, reload attempts = %d, read error = %v", data, loads.Load(), err)
			}
		})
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
			"Streaming":{"now":"DIRECT"},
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
		route.SelectedGroup != "Streaming" || route.SelectedLeaf != "DIRECT" {
		t.Fatalf("unexpected direct route: %+v", route)
	}
	if route := snapshot.Routes[3]; route.SelectedLeaf != "" || route.DataPath != "" {
		t.Fatalf("cycle resolved to a false route: %+v", route)
	}
}

func TestSelectBestManualRegionAndPrimaryRecovery(t *testing.T) {
	cands := []Candidate{
		{ProviderID: "res", RegionID: "tw", NodeUID: "r-tw", Role: "reserve", DelayMS: 15, Available: true},
		{ProviderID: "p1", RegionID: "jp", NodeUID: "p-jp", Role: "primary", DelayMS: 95, Available: true},
		{ProviderID: "p1", RegionID: "tw", NodeUID: "p-tw", Role: "primary", DelayMS: 30, Available: true},
	}
	// Switching manualRegion overrides current region immediately even within margin.
	curInJP := Candidate{ProviderID: "p1", RegionID: "jp", NodeUID: "p-jp", Role: "primary", DelayMS: 40, Available: true}
	decManual := SelectBest(cands, &curInJP, "tw", 150, 150)
	if !decManual.Changed || decManual.Candidate.NodeUID != "p-tw" || decManual.Reason != "manual region changed" {
		t.Fatalf("expected immediate switch on manual region change, got %+v", decManual)
	}

	// Primary tier available reclaims over an active reserve node immediately regardless of delay advantage.
	curReserve := Candidate{ProviderID: "res", RegionID: "tw", NodeUID: "r-tw", Role: "reserve", DelayMS: 15, Available: true}
	decPrimary := SelectBest(cands, &curReserve, "", 150, 150)
	if !decPrimary.Changed || decPrimary.Candidate.NodeUID != "p-tw" || decPrimary.Reason != "primary tier available" {
		t.Fatalf("expected primary tier reclaim over reserve, got %+v", decPrimary)
	}
}

func TestRunSelectionRoundReconcilesEarlyCommitAndAnchorsProbedUnits(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	selected := map[string]string{}
	selectHistory := map[string][]string{}
	delays := map[string]int{
		"[p1] India 01":  98,
		"[p1] Taiwan 01": 29,
		"[p1] Japan 01":  85,
	}

	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/providers/proxies/"):
			http.NotFound(w, req)
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/proxies/") && strings.HasSuffix(req.URL.Path, "/delay"):
			raw := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/proxies/"), "/delay")
			if strings.Contains(raw, "Taiwan") {
				// Delay Taiwan slightly so India finishes first and triggers cold-start Early Commit.
				time.Sleep(40 * time.Millisecond)
			}
			mu.Lock()
			d := delays[raw]
			mu.Unlock()
			if d <= 0 {
				http.Error(w, "timeout", http.StatusGatewayTimeout)
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"delay":%d}`, d)))
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/proxies/"):
			group := strings.TrimPrefix(req.URL.Path, "/proxies/")
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			mu.Lock()
			selected[group] = body.Name
			selectHistory[group] = append(selectHistory[group], body.Name)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, req)
		}
	}))
	defer controller.Close()

	var denyTaiwanGemini atomic.Bool
	denyTaiwanGemini.Store(true)
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		slotLeaf := selected["NETFLEET-PROBE-SLOT-0"]
		mu.Unlock()
		switch req.URL.Path {
		case "/gemini":
			if denyTaiwanGemini.Load() && strings.Contains(slotLeaf, "Taiwan") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("User location is not supported"))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("API_KEY_INVALID"))
		case "/openai":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
		default:
			http.NotFound(w, req)
		}
	}))
	defer probeSrv.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "test", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers:       map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}},
		Regions: map[string]policy.Region{
			"in": {DisplayName: "印度", Mode: "automatic"},
			"jp": {DisplayName: "日本", Mode: "automatic"},
			"tw": {DisplayName: "台湾", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
			"openai":   {DisplayName: "OpenAI", Enabled: true, Mode: "automatic"},
			"gemini":   {DisplayName: "Gemini", Enabled: true, Mode: "automatic"},
		},
		Selection: policy.Selection{
			RegionSwitchMarginMS: 150,
			LeafSwitchMarginMS:   150,
			// Force serialized Layer 1 sampling so India finishes deterministically before Taiwan.
			MaxProbeConcurrency:         1,
			PerProviderProbeConcurrency: 1,
		},
	}
	members := []string{"[p1] India 01", "[p1] Taiwan 01", "[p1] Japan 01"}
	manifest := compiler.Manifest{
		Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "d1", Role: "primary"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-in", ProviderID: "p1", Name: "India 01", RegionID: "in", Role: "primary"},
			{UID: "u-tw", ProviderID: "p1", Name: "Taiwan 01", RegionID: "tw", Role: "primary"},
			{UID: "u-jp", ProviderID: "p1", Name: "Japan 01", RegionID: "jp", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select", AdvisoryProbeIDs: []string{"opl-gateway"}, ServiceIDs: []string{"overseas-default"}, Members: members},
			{ID: "ru-openai", EgressID: "openai", Name: "OpenAI", Group: "OpenAI", Kind: "select", RequiredProbeIDs: []string{"ai-openai"}, ServiceIDs: []string{"openai"}, Members: members},
			{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini", Kind: "select", RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"}, Members: members},
		},
	}
	probes := prober.ProbePackage{
		Schema:  "opl-netfleet-probes.v1",
		Version: "1.0.0",
		Probes: []prober.ProbeSpec{
			{
				ID: "opl-gateway", Service: "overseas-default", Mode: "advisory", Kind: "http", TimeoutMS: 2000,
				HTTPSteps: []prober.HTTPStep{{
					Name: "adv", Method: "GET", URL: probeSrv.URL + "/advisory-fail",
					StepRules: []prober.MatchRule{
						{Verdict: prober.Passed, Reason: "ok", StopOnMatch: true, StatusIn: []int{200}},
						{Verdict: prober.Denied, Reason: "denied", StopOnMatch: true, StatusIn: []int{404}},
					},
				}},
			},
			{
				ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", TimeoutMS: 2000,
				HTTPSteps: []prober.HTTPStep{{
					Name: "g", Method: "GET", URL: probeSrv.URL + "/gemini",
					StepRules: []prober.MatchRule{
						{Verdict: prober.Passed, Reason: "gemini_supported", StopOnMatch: true, StatusIn: []int{400}},
						{Verdict: prober.Denied, Reason: "gemini_location_restricted", StopOnMatch: true, StatusIn: []int{403}},
					},
				}},
			},
			{
				ID: "ai-openai", Service: "openai", Mode: "required", Kind: "http", TimeoutMS: 2000,
				HTTPSteps: []prober.HTTPStep{{
					Name: "o", Method: "GET", URL: probeSrv.URL + "/openai",
					StepRules: []prober.MatchRule{
						{Verdict: prober.Passed, Reason: "openai_supported", StopOnMatch: true, StatusIn: []int{401}},
					},
				}},
			},
		},
	}

	mclient := &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}
	rec := New(NoopPlatform{}, mclient, "")
	defer rec.Close()
	pool := prober.NewSlotPool(1, mclient)
	clockNow := time.Unix(1_700_000_000, 0)
	health := prober.NewHealthTable()

	opts := RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		LatencyURL: controller.URL + "/204",
		Debounce: prober.DebouncePolicy{
			SelectionTTL: 30 * time.Minute, DeniedCooldown: 300 * time.Second,
			UnknownBackoff: 30 * time.Second, UnknownRetryDelay: 10 * time.Millisecond, UnknownGraceLimit: 1,
			Now: func() time.Time { return clockNow },
		},
		Now: func() time.Time { return clockNow },
	}

	// Round 1: Early Commit picks India 01 (98ms) first, then Pass 1 reconciles Overseas flat group
	// to Taiwan 01 (29ms) and runs advisory probe without blocking; OpenAI picks Taiwan 01 (29ms);
	// Gemini is denied in Taiwan and picks Japan 01 (85ms) over slower India (98ms).
	if err := rec.RunSelectionRound(ctx, opts); err != nil {
		t.Fatal(err)
	}
	routes := map[string]RouteState{}
	for _, rs := range rec.Snapshot().Routes {
		routes[rs.ID] = rs
	}
	if routes["ru-overseas"].SelectedLeaf != "[p1] Taiwan 01" || routes["ru-overseas"].SelectedGroup != "海外加速" {
		t.Fatalf("expected overseas flat unit reconciled to Taiwan 01, got %+v", routes["ru-overseas"])
	}
	mu.Lock()
	if got := selected["海外加速"]; got != "[p1] Taiwan 01" {
		mu.Unlock()
		t.Fatalf("expected Mihomo 海外加速 group reconciled from Early Commit to Taiwan 01, got %q (history=%v)", got, selectHistory["海外加速"])
	}
	mu.Unlock()
	if adv, ok := health.GetProbeResult("u-tw", "opl-gateway"); !ok || adv.State != prober.Denied {
		t.Fatalf("expected advisory probe executed on chosen overseas node without blocking, got ok=%v res=%+v", ok, adv)
	}
	if routes["ru-openai"].SelectedLeaf != "[p1] Taiwan 01" || routes["ru-openai"].Qualification != prober.Passed {
		t.Fatalf("expected OpenAI anchored to Taiwan 01 baseline, got %+v", routes["ru-openai"])
	}
	if routes["ru-gemini"].SelectedLeaf != "[p1] Japan 01" || routes["ru-gemini"].Qualification != prober.Passed {
		t.Fatalf("expected Gemini picked Japan 01 (85ms), got %+v", routes["ru-gemini"])
	}

	// Round 2 (immediately): Early Commit must NOT disrupt healthy Taiwan 01 even though India responds first.
	mu.Lock()
	selectHistory["海外加速"] = nil
	mu.Unlock()
	if err := rec.RunSelectionRound(ctx, opts); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(selectHistory["海外加速"]) != 0 {
		mu.Unlock()
		t.Fatalf("Early Commit should not overwrite healthy route, got selections %v", selectHistory["海外加速"])
	}
	mu.Unlock()

	// Round 3: Advance past 300s denied cooldown & allow Taiwan Gemini -> while Japan 01 stays healthy
	// and qualified, region stickiness MUST prevent an unnecessary cross-region jump back to Taiwan.
	denyTaiwanGemini.Store(false)
	clockNow = clockNow.Add(301 * time.Second)
	if err := rec.RunSelectionRound(ctx, opts); err != nil {
		t.Fatal(err)
	}
	routes = map[string]RouteState{}
	for _, rs := range rec.Snapshot().Routes {
		routes[rs.ID] = rs
	}
	if routes["ru-gemini"].SelectedLeaf != "[p1] Japan 01" {
		t.Fatalf("expected Gemini to retain healthy Japan 01 without unnecessary region jump, got %+v", routes["ru-gemini"])
	}

	// Round 4: Once Japan 01 becomes unavailable, Gemini escapes cleanly to newly qualified Taiwan 01.
	mu.Lock()
	delays["[p1] Japan 01"] = 0
	mu.Unlock()
	clockNow = clockNow.Add(1801 * time.Second)
	if err := rec.RunSelectionRound(ctx, opts); err != nil {
		t.Fatal(err)
	}
	routes = map[string]RouteState{}
	for _, rs := range rec.Snapshot().Routes {
		routes[rs.ID] = rs
	}
	if routes["ru-gemini"].SelectedLeaf != "[p1] Taiwan 01" {
		t.Fatalf("expected Gemini to escape to Taiwan 01 after Japan 01 failed, got %+v", routes["ru-gemini"])
	}
}

func TestRunSelectionRoundRetainsHealthyInUseLeafWithinProbeLimit(t *testing.T) {
	ctx := context.Background()
	inUse := compiler.NodeName("p1", "in-use")
	var slotLeaf atomic.Pointer[string]
	var probesRun atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/delay"):
			leaf := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/proxies/"), "/delay")
			delay := 50
			if leaf == inUse {
				delay = 300
			}
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": delay})
		case req.Method == http.MethodPut && req.URL.Path == "/proxies/NETFLEET-PROBE-SLOT-0":
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			slotLeaf.Store(&body.Name)
			w.WriteHeader(http.StatusNoContent)
		case req.URL.Path == "/qualify":
			probesRun.Add(1)
			if leaf := slotLeaf.Load(); leaf != nil && *leaf == inUse {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	const limit = 8
	unit := compiler.RouteUnit{
		ID: "ru-ai-gemini", EgressID: "ai", Name: "AI · Gemini", Group: "AI · Gemini", Kind: "select",
		RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"},
	}
	manifest := compiler.Manifest{Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "d1"}}}
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("better-%02d", i)
		if i == 9 {
			name = "in-use"
		}
		manifest.Nodes = append(manifest.Nodes, compiler.ManifestNode{UID: name, ProviderID: "p1", Name: name, RegionID: "jp", Role: "primary"})
		unit.Members = append(unit.Members, compiler.NodeName("p1", name))
	}
	manifest.RouteUnits = []compiler.RouteUnit{unit}

	client := &MihomoClient{BaseURL: server.URL, Client: server.Client()}
	rec := New(NoopPlatform{}, client, "")
	defer rec.Close()
	if err := rec.SetRoutes(ctx, []RouteState{{
		ID: unit.ID, EgressID: unit.EgressID, State: "normal", DataPath: "preferred", SelectedLeaf: inUse,
	}}); err != nil {
		t.Fatal(err)
	}
	health := prober.NewHealthTable()
	err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: policy.PolicyDocumentV3{
			Selection: policy.Selection{MaxProbeCandidatesPerUnit: limit, LeafSwitchMarginMS: 100},
		},
		Manifest: manifest, Health: health, SlotPool: prober.NewSlotPool(1, client), LatencyURL: server.URL + "/204",
		Probes: prober.ProbePackage{Version: "1.0.0", Probes: []prober.ProbeSpec{{
			ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http",
			HTTPSteps: []prober.HTTPStep{{
				Name: "qualify", Method: "GET", URL: server.URL + "/qualify",
				StepRules: []prober.MatchRule{
					{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}},
					{Verdict: prober.Denied, StopOnMatch: true, StatusIn: []int{403}},
				},
			}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Snapshot().Routes[0]; got.SelectedLeaf != inUse || got.State != "normal" || got.DataPath != "preferred" || got.Qualification != prober.Passed {
		t.Fatalf("expected healthy in-use route without fallback, got %+v", got)
	}
	if got := probesRun.Load(); got != limit {
		t.Fatalf("ran %d probes, want %d", got, limit)
	}
	for i := 0; i < limit-1; i++ {
		uid := fmt.Sprintf("better-%02d", i)
		if result, ok := health.GetProbeResult(uid, "ai-gemini"); !ok || result.State != prober.Denied {
			t.Errorf("expected %s denied before checking in-use leaf, got %+v", uid, result)
		}
	}
}

func TestRunSelectionRoundUsesRemainingQuotaForTiedDelay(t *testing.T) {
	ctx := context.Background()
	rec := New(NoopPlatform{}, nil, "")
	defer rec.Close()
	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "u1"}, State: prober.Available, DelayMS: 50})
	health.Put(prober.Sample{Node: prober.Node{UID: "u2"}, State: prober.Available, DelayMS: 50})

	err := rec.RunSelectionRound(ctx, RoundOptions{
		Health: health,
		Manifest: compiler.Manifest{
			Nodes: []compiler.ManifestNode{
				{UID: "u1", ProviderID: "p1", Name: "JP 01", RegionID: "jp", Role: "primary"},
				{UID: "u2", ProviderID: "p2", Name: "JP 01", RegionID: "jp", Role: "primary"},
			},
			RouteUnits: []compiler.RouteUnit{{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{compiler.NodeName("p1", "JP 01"), compiler.NodeName("p2", "JP 01")},
			}},
		},
		QuotaByProv:          map[string]string{"p1": "available", "p2": "available"},
		RemainingBytesByProv: map[string]int64{"p1": 100, "p2": 900},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Snapshot().Routes[0]; got.SelectedLeaf != compiler.NodeName("p2", "JP 01") || got.DelayMS != 50 {
		t.Fatalf("expected p2 on a delay tie by remaining quota, got %+v", got)
	}
}

func TestRunSelectionRoundHonestUnknownWithoutSlotPoolAndMultiProbeIsolation(t *testing.T) {
	ctx := context.Background()
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/delay"):
			_, _ = w.Write([]byte(`{"delay":35}`))
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, req)
		}
	}))
	defer controller.Close()

	var failSMTP atomic.Bool
	failSMTP.Store(true)
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/imap" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if failSMTP.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer probeSrv.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion: 3,
		Main:          policy.Main{Target: "test", Enabled: true},
		Egresses:      map[string]policy.Egress{"gmail": {DisplayName: "Gmail", Enabled: true, Mode: "automatic"}},
	}
	manifest := compiler.Manifest{
		Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "d1", Role: "primary"}},
		Nodes:     []compiler.ManifestNode{{UID: "u1", ProviderID: "p1", Name: "JP 01", RegionID: "jp", Role: "primary"}},
		RouteUnits: []compiler.RouteUnit{{
			ID: "ru-gmail", EgressID: "gmail", Name: "Gmail", Group: "Gmail", Kind: "select",
			RequiredProbeIDs: []string{"gmail-imap", "gmail-smtp"}, ServiceIDs: []string{"gmail"},
			Members: []string{"[p1] JP 01"},
		}},
	}
	probes := prober.ProbePackage{
		Schema:  "opl-netfleet-probes.v1",
		Version: "1.0.0",
		Probes: []prober.ProbeSpec{
			{
				ID: "gmail-imap", Service: "gmail", Mode: "required", Kind: "http",
				HTTPSteps: []prober.HTTPStep{{Name: "i", Method: "GET", URL: probeSrv.URL + "/imap", StepRules: []prober.MatchRule{{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}}}}},
			},
			{
				ID: "gmail-smtp", Service: "gmail", Mode: "required", Kind: "http",
				HTTPSteps: []prober.HTTPStep{{Name: "s", Method: "GET", URL: probeSrv.URL + "/smtp", StepRules: []prober.MatchRule{
					{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}},
					{Verdict: prober.Denied, StopOnMatch: true, StatusIn: []int{403}},
				}}},
			},
		},
	}

	mclient := &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}
	rec := New(NoopPlatform{}, mclient, "")
	defer rec.Close()
	health := prober.NewHealthTable()

	// 1. Without SlotPool, required-probe unit must remain prober.Unknown (never fake prober.Passed).
	err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: nil, LatencyURL: controller.URL + "/204",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Snapshot().Routes[0]; got.SelectedLeaf != "[p1] JP 01" || got.Qualification != prober.Unknown {
		t.Fatalf("expected prober.Unknown without SlotPool, got %+v", got)
	}

	// 2. Multi-probe key isolation: IMAP passed + SMTP denied on same service "gmail" must evaluate independently
	// (SMTP denied must not be overwritten by IMAP passed, nor fail to downgrade the unit).
	pool := prober.NewSlotPool(1, mclient)
	err = rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool, LatencyURL: controller.URL + "/204",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Snapshot().Routes[0]; got.State != "direct_degraded" {
		t.Fatalf("expected direct_degraded when gmail-smtp is denied, got %+v", got)
	}
	imapRes, okImap := health.GetProbeResult("u1", "gmail-imap")
	smtpRes, okSMTP := health.GetProbeResult("u1", "gmail-smtp")
	if !okImap || imapRes.State != prober.Passed || !okSMTP || smtpRes.State != prober.Denied {
		t.Fatalf("expected isolated multi-probe results (imap=passed, smtp=denied), got imap=%+v smtp=%+v", imapRes, smtpRes)
	}
}

func TestTargetEgressIDScopesProbesToSingleEgressAndManualRegion(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var delayHits []string
	var openaiHits, geminiHits int
	selected := map[string]string{}

	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/delay"):
			raw := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/proxies/"), "/delay")
			mu.Lock()
			delayHits = append(delayHits, raw)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"delay":32}`))
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/proxies/"):
			group := strings.TrimPrefix(req.URL.Path, "/proxies/")
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			mu.Lock()
			selected[group] = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, req)
		}
	}))
	defer controller.Close()

	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		if req.URL.Path == "/openai" {
			openaiHits++
		} else if req.URL.Path == "/gemini" {
			geminiHits++
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer probeSrv.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion: 3,
		Main:          policy.Main{Target: "test", Enabled: true},
		Regions: map[string]policy.Region{
			"tw": {DisplayName: "台湾", Mode: "automatic"},
			"sg": {DisplayName: "新加坡", Mode: "manual_only"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
			"openai":   {DisplayName: "OpenAI", Enabled: true, Mode: "automatic"},
			"gemini":   {DisplayName: "Gemini", Enabled: true, Mode: "manual", ManualRegion: "sg"},
		},
	}
	members := []string{"[p1] TW 01", "[p1] SG 01"}
	manifest := compiler.Manifest{
		Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "d1", Role: "primary"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-tw", ProviderID: "p1", Name: "TW 01", RegionID: "tw", Role: "primary"},
			{UID: "u-sg", ProviderID: "p1", Name: "SG 01", RegionID: "sg", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select", Members: members},
			{ID: "ru-openai", EgressID: "openai", Name: "OpenAI", Group: "OpenAI", Kind: "select", RequiredProbeIDs: []string{"ai-openai"}, ServiceIDs: []string{"openai"}, Members: members},
			{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini", Kind: "select", RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"}, Members: members},
		},
	}
	probes := prober.ProbePackage{
		Schema: "opl-netfleet-probes.v1", Version: "1.1.0",
		Probes: []prober.ProbeSpec{
			{ID: "ai-openai", Service: "openai", Mode: "required", Kind: "http", HTTPSteps: []prober.HTTPStep{{Name: "o", Method: "GET", URL: probeSrv.URL + "/openai", StepRules: []prober.MatchRule{{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}}}}}},
			{ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", HTTPSteps: []prober.HTTPStep{{Name: "g", Method: "GET", URL: probeSrv.URL + "/gemini", StepRules: []prober.MatchRule{{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}}}}}},
		},
	}

	mclient := &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}
	rec := New(NoopPlatform{}, mclient, "")
	defer rec.Close()
	_ = rec.SetRoutes(ctx, []RouteState{
		{ID: "ru-overseas", EgressID: "overseas", SelectedGroup: "海外加速", SelectedLeaf: "[p1] TW 01", RegionID: "tw", DataPath: "preferred", State: "normal"},
		{ID: "ru-openai", EgressID: "openai", SelectedGroup: "OpenAI", SelectedLeaf: "[p1] TW 01", RegionID: "tw", DataPath: "preferred", State: "normal", Qualification: prober.Passed},
		{ID: "ru-gemini", EgressID: "gemini", SelectedGroup: "Gemini", SelectedLeaf: "[p1] TW 01", RegionID: "tw", DataPath: "preferred", State: "normal", Qualification: prober.Passed},
	})
	pool := prober.NewSlotPool(1, mclient)
	health := prober.NewHealthTable()

	// Targeted manual switch on "gemini" -> "sg" must ONLY probe SG 01 and ai-gemini, leaving OpenAI and Overseas untouched.
	if err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		LatencyURL: controller.URL + "/204", TargetEgressID: "gemini",
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if openaiHits != 0 || geminiHits != 1 || len(delayHits) != 1 || !strings.Contains(delayHits[0], "SG") {
		mu.Unlock()
		t.Fatalf("expected scoped probe (1 SG delay, 1 gemini probe, 0 openai probes), got delays=%v gemini=%d openai=%d", delayHits, geminiHits, openaiHits)
	}
	mu.Unlock()

	routes := map[string]RouteState{}
	for _, rs := range rec.Snapshot().Routes {
		routes[rs.ID] = rs
	}
	if routes["ru-gemini"].RegionID != "sg" || routes["ru-gemini"].SelectedLeaf != "[p1] SG 01" {
		t.Fatalf("expected gemini switched to SG 01, got %+v", routes["ru-gemini"])
	}
	if routes["ru-openai"].SelectedLeaf != "[p1] TW 01" || routes["ru-overseas"].SelectedLeaf != "[p1] TW 01" {
		t.Fatalf("other egresses were disturbed: %+v", routes)
	}

	// Switching gemini back to automatic must skip manual_only "sg" and select automatic "tw" without needing recompilation.
	eg := p.Egresses["gemini"]
	eg.Mode = "automatic"
	eg.ManualRegion = ""
	p.Egresses["gemini"] = eg
	if err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		LatencyURL: controller.URL + "/204", TargetEgressID: "gemini",
	}); err != nil {
		t.Fatal(err)
	}
	for _, rs := range rec.Snapshot().Routes {
		routes[rs.ID] = rs
	}
	if routes["ru-gemini"].RegionID != "tw" || routes["ru-gemini"].SelectedLeaf != "[p1] TW 01" {
		t.Fatalf("expected gemini restored to automatic TW 01 (skipping manual_only sg), got %+v", routes["ru-gemini"])
	}
}

func TestRuntimeHealthMonitorEpisodes(t *testing.T) {
	var mon RuntimeHealthMonitor
	base := time.Unix(1700000000, 0)
	if mon.Observe(false, 45*time.Second, base) {
		t.Fatal("first !Ready observation must not trigger before grace")
	}
	if mon.Observe(false, 45*time.Second, base.Add(30*time.Second)) {
		t.Fatal("30s !Ready must not trigger before 45s grace")
	}
	if mon.Observe(true, 45*time.Second, base.Add(35*time.Second)) {
		t.Fatal("Ready observation must not trigger recovery")
	}
	// New unhealthy episode starts cleanly from 40s.
	if mon.Observe(false, 45*time.Second, base.Add(40*time.Second)) {
		t.Fatal("reset episode must wait full grace from new failure")
	}
	if !mon.Observe(false, 45*time.Second, base.Add(85*time.Second)) {
		t.Fatal("expected recovery trigger once continuous !Ready reaches 45s")
	}
	if mon.Observe(false, 45*time.Second, base.Add(100*time.Second)) {
		t.Fatal("expected at most one trigger per continuous unhealthy episode")
	}
	mon.Reset()
	if mon.Observe(false, 45*time.Second, base.Add(110*time.Second)) {
		t.Fatal("expected clean episode after explicit Reset")
	}
}

func TestOrderCandidatesForProbingCoversSlowerProviderInsideBudget(t *testing.T) {
	regions := []string{"hk", "tw", "sg", "jp", "kr", "us", "de", "fr", "nl", "uk", "au"}
	var cands []Candidate
	for i, reg := range regions {
		cands = append(cands, Candidate{
			ProviderID: "kuromis", RegionID: reg, Billing: "subscription",
			NodeUID: "k-" + reg, NodeName: "K-" + reg, Role: "primary",
			DelayMS: 48 + i*3, EffectiveDelayMS: 48 + i*3, Available: true,
		})
	}
	for i, reg := range []string{"sg", "jp", "us"} {
		cands = append(cands, Candidate{
			ProviderID: "mojie", RegionID: reg, Billing: "buyout",
			NodeUID: "m-" + reg, NodeName: "M-" + reg, Role: "primary",
			DelayMS: 193 + i*5, EffectiveDelayMS: 193 + i*5, Available: true,
		})
	}

	ordered := orderCandidatesForProbingWithRegion(cands, "", "", "", "hk", 150, 150, 8)
	budget := truncateProbeCandidates(ordered, "", 8)
	if len(budget) != 8 {
		t.Fatalf("expected 8 candidates in probe budget, got %d", len(budget))
	}
	if budget[0].ProviderID != "kuromis" || budget[0].NodeUID != "k-hk" {
		t.Fatalf("expected fastest kuromis k-hk at index 0, got %+v", budget[0])
	}
	hasMojie := false
	for _, c := range budget {
		if c.ProviderID == "mojie" {
			hasMojie = true
			break
		}
	}
	if !hasMojie {
		t.Fatalf("expected slower mojie provider represented inside 8-slot budget, got %+v", budget)
	}
}

func TestTruncateProbeCandidatesReservesSlotForUnrepresentedProvider(t *testing.T) {
	var cands []Candidate
	for i := 0; i < 9; i++ {
		cands = append(cands, Candidate{
			ProviderID: "p1", RegionID: "tw", NodeUID: fmt.Sprintf("p1-%d", i),
			NodeName: fmt.Sprintf("P1-%d", i), Role: "primary",
			DelayMS: 20 + i, EffectiveDelayMS: 20 + i, Available: true,
		})
	}
	cands = append(cands, Candidate{
		ProviderID: "p1", RegionID: "tw", NodeUID: "p1-9",
		NodeName: "P1-9", Role: "primary",
		DelayMS: 100, EffectiveDelayMS: 100, Available: true,
	})
	for i := 0; i < 2; i++ {
		cands = append(cands, Candidate{
			ProviderID: "p2", RegionID: "sg", NodeUID: fmt.Sprintf("p2-%d", i),
			NodeName: fmt.Sprintf("P2-%d", i), Role: "reserve",
			DelayMS: 120 + i, EffectiveDelayMS: 120 + i, Available: true,
		})
	}
	currentLeaf := "[p1] P1-9"
	ordered := orderCandidatesForProbingWithRegion(cands, currentLeaf, "", "", "tw", 150, 150, 8)
	budget := truncateProbeCandidates(ordered, currentLeaf, 8)
	if len(budget) != 8 {
		t.Fatalf("expected 8 candidates, got %d", len(budget))
	}
	if budget[0].NodeName != "P1-0" {
		t.Fatalf("expected fastest candidate P1-0 preserved at index 0, got %+v", budget[0])
	}
	seenCurrent, seenP2 := false, false
	for _, c := range budget {
		if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf {
			seenCurrent = true
		}
		if c.ProviderID == "p2" {
			seenP2 = true
		}
	}
	if !seenCurrent || !seenP2 {
		t.Fatalf("expected both currentLeaf (%v) and p2 (%v) inside budget: %+v", seenCurrent, seenP2, budget)
	}
}
