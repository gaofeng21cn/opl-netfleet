package reconciler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

func TestRunSelectionRoundEvictsZombieFallbackConnectionsOnRecovery(t *testing.T) {
	var mu sync.Mutex
	var deletedIDs []string
	selected := map[string]string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/delay"):
			_ = json.NewEncoder(w).Encode(map[string]any{"delay": 28})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			group := strings.TrimPrefix(r.URL.Path, "/proxies/")
			mu.Lock()
			selected[group] = body["name"]
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/gemini-probe":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"uploadTotal":   100,
				"downloadTotal": 200,
				"connections": []map[string]any{
					{
						"id":          "conn-zombie-hk-fallback",
						"chains":      []string{"[p1] HK-01", "海外加速", "Gemini"},
						"rule":        "Domain",
						"rulePayload": "daily-cloudcode-pa.googleapis.com",
						"metadata":    map[string]any{"host": "daily-cloudcode-pa.googleapis.com"},
					},
					{
						"id":          "conn-already-sg",
						"chains":      []string{"[p1] SG-24", "Gemini"},
						"rule":        "Domain",
						"rulePayload": "gemini.google.com",
						"metadata":    map[string]any{"host": "gemini.google.com"},
					},
					{
						"id":          "conn-unrelated-overseas",
						"chains":      []string{"[p1] HK-01", "海外加速"},
						"rule":        "RuleSet",
						"rulePayload": "youtube-domain",
						"metadata":    map[string]any{"host": "www.youtube.com"},
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			mu.Lock()
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/connections/"))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &MihomoClient{BaseURL: srv.URL, Client: srv.Client()}
	rec := New(NoopPlatform{}, client, "")
	defer rec.Close()

	// Seed Gemini in fallback_degraded state (previously fell back to 海外加速).
	if err := rec.SetRoutes(context.Background(), []RouteState{
		{
			ID:                  "ru-gemini",
			EgressID:            "gemini",
			Name:                "Gemini",
			SelectedGroup:       "海外加速",
			SelectedLeaf:        "",
			DataPath:            "fallback",
			State:               "fallback_degraded",
			FallbackRouteUnitID: "ru-overseas",
		},
	}); err != nil {
		t.Fatalf("SetRoutes: %v", err)
	}

	ov := "overseas"
	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"hong_kong": {DisplayName: "香港", Mode: "automatic"},
			"singapore": {DisplayName: "新加坡", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
			"gemini": {
				DisplayName:    "Gemini",
				Enabled:        true,
				Mode:           "automatic",
				FallbackEgress: &ov,
				Scope:          &policy.Scope{Regions: &policy.ScopeFilter{Exclude: []string{"hong_kong"}}},
			},
		},
	}

	man := compiler.Manifest{
		Providers: []compiler.ManifestProvider{{ID: "p1", Section: "p1", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-hk", ProviderID: "p1", Name: "HK-01", RegionID: "hong_kong", Role: "primary"},
			{UID: "u-sg", ProviderID: "p1", Name: "SG-24", RegionID: "singapore", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID:               "ru-gemini",
				EgressID:         "gemini",
				Name:             "Gemini",
				Group:            "Gemini",
				Kind:             "select",
				RequiredProbeIDs: []string{"ai-gemini"},
				ServiceIDs:       []string{"gemini"},
				Members:          []string{"[p1] SG-24"},
			},
		},
	}

	health := prober.NewHealthTable()
	now := time.Now()
	slotPool := prober.NewSlotPool(1, client)
	err := rec.RunSelectionRound(context.Background(), RoundOptions{
		Policy:   pol,
		Manifest: man,
		Probes: prober.ProbePackage{
			Version: "1.1.0",
			Probes: []prober.ProbeSpec{{
				ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http",
				HTTPSteps: []prober.HTTPStep{{
					Name: "g", Method: "GET", URL: srv.URL + "/gemini-probe",
					StepRules: []prober.MatchRule{{Verdict: prober.Passed, StopOnMatch: true, StatusIn: []int{200}}},
				}},
			}},
		},
		Health:         health,
		SlotPool:       slotPool,
		LatencyURL:     srv.URL + "/204",
		TargetEgressID: "gemini",
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("RunSelectionRound: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if selected["Gemini"] != "[p1] SG-24" {
		t.Fatalf("expected Gemini -> [p1] SG-24, got %q (all=%v)", selected["Gemini"], selected)
	}
	if !slices.Equal(deletedIDs, []string{"conn-zombie-hk-fallback"}) {
		t.Fatalf("expected only zombie fallback connection to be evicted, got %v", deletedIDs)
	}
}

func TestCloseConnectionsMatchingPayloads(t *testing.T) {
	var deletedIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{
						"id":          "c-xbox-rs",
						"chains":      []string{"DIRECT"},
						"rule":        "RuleSet",
						"rulePayload": "xbox-domain",
						"metadata":    map[string]any{"host": "title.mgt.xboxlive.com"},
					},
					{
						"id":          "c-custom-dom",
						"chains":      []string{"[p1] HK-01", "海外加速"},
						"rule":        "Match",
						"rulePayload": "",
						"metadata":    map[string]any{"host": "relay.parsec.app"},
					},
					{
						"id":          "c-cidr",
						"chains":      []string{"[p1] HK-01", "海外加速"},
						"rule":        "Match",
						"rulePayload": "",
						"metadata":    map[string]any{"destinationIP": "198.51.100.42"},
					},
					{
						"id":          "c-keep",
						"chains":      []string{"DIRECT"},
						"rule":        "RuleSet",
						"rulePayload": "apple-domain",
						"metadata":    map[string]any{"host": "swcdn.apple.com"},
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/connections/"))
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	client := &MihomoClient{BaseURL: srv.URL, Client: srv.Client()}
	closed, err := client.CloseConnectionsMatchingPayloads(
		context.Background(),
		[]string{"xbox-domain"},
		[]string{"parsec.app"},
		[]string{"198.51.100.0/24"},
		"",
	)
	if err != nil {
		t.Fatalf("CloseConnectionsMatchingPayloads: %v", err)
	}
	if closed != 3 || !slices.Equal(deletedIDs, []string{"c-xbox-rs", "c-custom-dom", "c-cidr"}) {
		t.Fatalf("unexpected closed=%d ids=%v", closed, deletedIDs)
	}
}
