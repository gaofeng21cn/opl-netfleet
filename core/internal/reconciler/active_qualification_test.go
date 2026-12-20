package reconciler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

func TestCheckActiveQualificationsEvictsRotatingDeniedNodeAndPreservesTransientUnknown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mu sync.Mutex
	selected := map[string]string{
		"NETFLEET-PROBE-SLOT-0": "REJECT",
		"Gemini":                "[p1] JP8",
	}
	closedConnIDs := []string{}
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/NETFLEET-PROBE-SLOT-0":
			mu.Lock()
			now := selected["NETFLEET-PROBE-SLOT-0"]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "NETFLEET-PROBE-SLOT-0", "now": now})
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/NETFLEET-PROBE-SLOT-0":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			selected["NETFLEET-PROBE-SLOT-0"] = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Gemini":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			selected["Gemini"] = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/[p1] JP8/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 35})
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/[p1] SG24/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 48})
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{
						"id":     "stale-jp8-h2",
						"chains": []string{"[p1] JP8", "Gemini"},
					},
					{
						"id":     "healthy-sg24-h2",
						"chains": []string{"[p1] SG24", "Gemini"},
					},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/connections/stale-jp8-h2":
			mu.Lock()
			closedConnIDs = append(closedConnIDs, "stale-jp8-h2")
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer controller.Close()

	var jp8Mode atomic.Int32
	var jp8ReqCount atomic.Int32
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaf := selected["NETFLEET-PROBE-SLOT-0"]
		mu.Unlock()
		if leaf == "[p1] JP8" {
			n := jp8ReqCount.Add(1)
			switch jp8Mode.Load() {
			case 0: // Transient unknown on all 3 samples -> fail-open (no denial).
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case 1: // Split/rotating NAT exit: 2 pass, 1 returns location=unsupported -> must DENY!
				if n%3 == 0 {
					w.Header().Set("Location", "https://notebooklm.google?location=unsupported")
					w.WriteHeader(http.StatusFound)
					return
				}
			}
		}
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer probeSrv.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion: 3,
		Main:          policy.Main{Target: "home", Enabled: true},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary"},
		},
		Regions: map[string]policy.Region{
			"jp": {DisplayName: "日本", Mode: "automatic", DisplayOrder: 10},
			"sg": {DisplayName: "新加坡", Mode: "automatic", DisplayOrder: 20},
		},
		Egresses: map[string]policy.Egress{
			"gemini": {DisplayName: "Gemini", DisplayOrder: 20, Enabled: true, Mode: "automatic"},
		},
	}
	members := []string{"[p1] JP8", "[p1] SG24"}
	manifest := compiler.Manifest{
		Schema: "opl-netfleet-manifest.v1", Version: 1, PolicySHA: "pol-1",
		Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "dig-1"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-jp8", ProviderID: "p1", Name: "JP8", RegionID: "jp", Role: "primary"},
			{UID: "u-sg24", ProviderID: "p1", Name: "SG24", RegionID: "sg", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini", Kind: "select", RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"}, Members: members},
		},
	}
	probes := prober.ProbePackage{
		Schema:  "opl-netfleet-probes.v1",
		Version: "1.2.0",
		Probes: []prober.ProbeSpec{{
			ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", TimeoutMS: 2000,
			HTTPSteps: []prober.HTTPStep{{
				Name: "gemini-region", Method: "GET", URL: probeSrv.URL + "/", Samples: 3,
				StepRules: []prober.MatchRule{
					{Verdict: prober.Denied, Reason: "gemini_location_restricted", StopOnMatch: true, StatusIn: []int{301, 302}, RedirectURLRegex: `location=unsupported`},
					{Verdict: prober.Passed, Reason: "gemini_supported", StopOnMatch: true, StatusIn: []int{301, 302}, RedirectURLRegex: `notebook\.google\.com`},
				},
			}},
		}},
	}

	mclient := &MihomoClient{BaseURL: controller.URL, Client: controller.Client()}
	rec := New(NoopPlatform{}, mclient, "")
	defer rec.Close()
	pool := prober.NewSlotPool(1, mclient)
	clockNow := time.Unix(1_700_000_000, 0)
	health := prober.NewHealthTable()

	if err := rec.SetRoutes(ctx, []RouteState{{
		ID:            "ru-gemini",
		EgressID:      "gemini",
		Name:          "Gemini",
		SelectedGroup: "Gemini",
		SelectedLeaf:  "[p1] JP8",
		ProviderID:    "p1",
		RegionID:      "jp",
		Role:          "primary",
		DataPath:      "preferred",
		State:         "normal",
		Qualification: prober.Passed,
	}}); err != nil {
		t.Fatal(err)
	}

	// 1. Transient Unknown -> fail-open (no denial returned).
	jp8Mode.Store(0)
	denials, err := rec.CheckActiveQualifications(ctx, ActiveQualificationOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		Now: func() time.Time { return clockNow },
	})
	if err != nil || len(denials) != 0 {
		t.Fatalf("expected transient unknown not to emit denial, got denials=%+v err=%v", denials, err)
	}

	// 2. Rotating dirty exit (2 pass + 1 denied) -> immediately denies JP8 & feeds HealthTable for targeted reselection.
	jp8Mode.Store(1)
	jp8ReqCount.Store(0)
	clockNow = clockNow.Add(3 * time.Minute)
	denials, err = rec.CheckActiveQualifications(ctx, ActiveQualificationOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		Now: func() time.Time { return clockNow },
	})
	if err != nil || len(denials) != 1 {
		t.Fatalf("expected 1 denial for split/rotating JP8, got denials=%+v err=%v", denials, err)
	}
	if denials[0].EgressID != "gemini" || denials[0].Leaf != "[p1] JP8" || denials[0].ProbeID != "ai-gemini" {
		t.Fatalf("unexpected denial payload: %+v", denials[0])
	}
	if res, ok := health.GetProbeResult("u-jp8", "ai-gemini"); !ok || res.State != prober.Denied {
		t.Fatalf("expected HealthTable probe result for JP8 to be Denied, got ok=%v res=%+v", ok, res)
	}

	// 3. Targeted RunSelectionRound immediately evicts JP8 onto SG24 and closes stale H2 connections on JP8.
	if err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		LatencyURL: controller.URL + "/204", TargetEgressID: "gemini",
		Debounce: prober.DefaultDebouncePolicy(),
		Now:      func() time.Time { return clockNow },
	}); err != nil {
		t.Fatal(err)
	}
	routes := rec.Snapshot().Routes
	if len(routes) != 1 || routes[0].SelectedLeaf != "[p1] SG24" || routes[0].RegionID != "sg" {
		t.Fatalf("expected Gemini reselected to [p1] SG24, got %+v", routes)
	}
	mu.Lock()
	gotSelected := selected["Gemini"]
	gotClosed := append([]string(nil), closedConnIDs...)
	mu.Unlock()
	if gotSelected != "[p1] SG24" {
		t.Fatalf("expected Mihomo Gemini selector switched to [p1] SG24, got %q", gotSelected)
	}
	if len(gotClosed) != 1 || gotClosed[0] != "stale-jp8-h2" {
		t.Fatalf("expected stale H2 connection on old leaf closed, got %v", gotClosed)
	}
}

func TestCheckActiveQualificationsEvictsConsecutiveUnknownAndResetsOnPass(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mu sync.Mutex
	selected := map[string]string{
		"NETFLEET-PROBE-SLOT-0": "REJECT",
		"Gmail":                 "[p1] HK2",
	}
	var closedConnIDs []string
	var hkMode atomic.Int32 // 0 = unknown (502), 1 = passed (200)

	var srvURL string
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		activeSlotLeaf := selected["NETFLEET-PROBE-SLOT-0"]
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/probe":
			if activeSlotLeaf == "[p1] HK2" && hkMode.Load() == 0 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/204":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/NETFLEET-PROBE-SLOT-0":
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			selected["NETFLEET-PROBE-SLOT-0"] = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Gmail":
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			selected["Gmail"] = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/HK2/delay":
			_ = json.NewEncoder(w).Encode(map[string]any{"delay": 20})
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/JP1/delay":
			_ = json.NewEncoder(w).Encode(map[string]any{"delay": 60})
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{"id": "stale-hk2-smtp", "chains": []string{"[p1] HK2", "Gmail"}},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/connections/stale-hk2-smtp":
			mu.Lock()
			closedConnIDs = append(closedConnIDs, "stale-hk2-smtp")
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			if len(r.URL.Path) > 9 && r.URL.Path[:9] == "/proxies/" {
				_ = json.NewEncoder(w).Encode(map[string]any{"delay": 50})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer controller.Close()
	srvURL = controller.URL

	p := policy.PolicyDocumentV3{
		SchemaVersion: 3,
		Main:          policy.Main{Target: "home", Enabled: true},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary"},
		},
		Regions: map[string]policy.Region{
			"hk": {DisplayName: "香港", Mode: "automatic", DisplayOrder: 10},
			"jp": {DisplayName: "日本", Mode: "automatic", DisplayOrder: 20},
		},
		Egresses: map[string]policy.Egress{
			"gmail": {DisplayName: "Gmail", DisplayOrder: 40, Enabled: true, Mode: "automatic"},
		},
		Selection: policy.Selection{
			UnknownGraceRounds: 1,
		},
	}

	manifest := compiler.Manifest{
		Schema: "opl-netfleet-manifest.v1", Version: 1, PolicySHA: "pol-gmail",
		Providers: []compiler.ManifestProvider{{ID: "p1", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-hk2", ProviderID: "p1", Name: "HK2", RegionID: "hk", Role: "primary"},
			{UID: "u-jp1", ProviderID: "p1", Name: "JP1", RegionID: "jp", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{{
			ID: "ru-gmail", EgressID: "gmail", Name: "Gmail", Group: "Gmail", Kind: "select",
			RequiredProbeIDs: []string{"gmail-smtp"}, ServiceIDs: []string{"gmail"},
			Members: []string{"[p1] HK2", "[p1] JP1"},
		}},
	}
	probes := prober.ProbePackage{
		Schema: "opl-netfleet-probes.v1", Version: "1.0.0",
		Probes: []prober.ProbeSpec{{
			ID: "gmail-smtp", Service: "gmail", Mode: "required", Kind: "http", TimeoutMS: 2000,
			HTTPSteps: []prober.HTTPStep{{
				Name: "probe", Method: "GET", URL: srvURL + "/probe",
				StepRules: []prober.MatchRule{
					{Verdict: prober.Unknown, Reason: "smtp_timeout", StopOnMatch: true, StatusIn: []int{502}},
					{Verdict: prober.Passed, Reason: "smtp_ok", StopOnMatch: true, StatusIn: []int{200}},
				},
			}},
		}},
	}

	mclient := &MihomoClient{BaseURL: srvURL, Client: controller.Client()}
	rec := New(NoopPlatform{}, mclient, "")
	defer rec.Close()
	pool := prober.NewSlotPool(1, mclient)
	clockNow := time.Unix(1_700_000_000, 0)
	health := prober.NewHealthTable()

	if err := rec.SetRoutes(ctx, []RouteState{{
		ID: "ru-gmail", EgressID: "gmail", Name: "Gmail", SelectedGroup: "Gmail",
		SelectedLeaf: "[p1] HK2", ProviderID: "p1", RegionID: "hk", Role: "primary",
		DataPath: "preferred", State: "normal", Qualification: prober.Passed,
	}}); err != nil {
		t.Fatal(err)
	}

	runCheck := func() []ActiveQualificationDenial {
		t.Helper()
		dp := prober.DefaultDebouncePolicy()
		dp.Now = func() time.Time { return clockNow }
		dp.UnknownGraceLimit = 1
		denials, err := rec.CheckActiveQualifications(ctx, ActiveQualificationOptions{
			Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
			Debounce: dp, Now: func() time.Time { return clockNow },
		})
		if err != nil {
			t.Fatalf("CheckActiveQualifications error: %v", err)
		}
		return denials
	}

	// Round 1: single Unknown -> fail-open (UnknownRounds == 1 <= grace 1).
	hkMode.Store(0)
	if ds := runCheck(); len(ds) != 0 {
		t.Fatalf("round 1 unknown should fail-open, got %+v", ds)
	}
	if res, ok := health.GetProbeResult("u-hk2", "gmail-smtp"); !ok || res.UnknownRounds != 1 {
		t.Fatalf("expected UnknownRounds=1 after round 1, got ok=%v res=%+v", ok, res)
	}

	// Round 2: Passed resets UnknownRounds back to 0.
	hkMode.Store(1)
	clockNow = clockNow.Add(3 * time.Minute)
	if ds := runCheck(); len(ds) != 0 {
		t.Fatalf("round 2 passed should not evict, got %+v", ds)
	}
	if res, ok := health.GetProbeResult("u-hk2", "gmail-smtp"); !ok || res.UnknownRounds != 0 {
		t.Fatalf("expected UnknownRounds=0 after pass, got ok=%v res=%+v", ok, res)
	}

	// Round 3: fresh Unknown starts at 1 again -> fail-open.
	hkMode.Store(0)
	clockNow = clockNow.Add(3 * time.Minute)
	if ds := runCheck(); len(ds) != 0 {
		t.Fatalf("round 3 unknown should fail-open after reset, got %+v", ds)
	}

	// Round 4: consecutive Unknown reaches 2 > grace 1 -> evicts with UnknownExceeded=true.
	clockNow = clockNow.Add(3 * time.Minute)
	ds := runCheck()
	if len(ds) != 1 || !ds[0].UnknownExceeded || ds[0].EgressID != "gmail" || ds[0].ProbeID != "gmail-smtp" {
		t.Fatalf("expected 1 UnknownExceeded denial on round 4, got %+v", ds)
	}

	// Targeted reselection evicts HK2 onto healthy JP1 and closes stale SMTP connection.
	dp := prober.DefaultDebouncePolicy()
	dp.Now = func() time.Time { return clockNow }
	dp.UnknownGraceLimit = 1
	if err := rec.RunSelectionRound(ctx, RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: health, SlotPool: pool,
		LatencyURL: srvURL + "/204", TargetEgressID: "gmail", Debounce: dp,
		Now: func() time.Time { return clockNow },
	}); err != nil {
		t.Fatal(err)
	}
	routes := rec.Snapshot().Routes
	if len(routes) != 1 || routes[0].SelectedLeaf != "[p1] JP1" || routes[0].RegionID != "jp" {
		t.Fatalf("expected Gmail reselected to [p1] JP1, got %+v", routes)
	}
	mu.Lock()
	gotSelected := selected["Gmail"]
	gotClosed := append([]string(nil), closedConnIDs...)
	mu.Unlock()
	if gotSelected != "[p1] JP1" || len(gotClosed) != 1 || gotClosed[0] != "stale-hk2-smtp" {
		t.Fatalf("expected Gmail switched to JP1 and stale conn closed, selected=%q closed=%v", gotSelected, gotClosed)
	}
}
