package openwrt

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDaemonProbeActiveNodesConcurrentMapSafety(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	d.plat.MihomoClient = &reconciler.MihomoClient{
		BaseURL: "http://mihomo.local",
		Client: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"delay":42}`))),
				}, nil
			}),
		},
	}
	nodes := []prober.Node{
		{ProviderID: "p1", Name: "TW 01", UID: "u-1", RegionID: "tw", Role: "primary", InUse: true},
		{ProviderID: "p1", Name: "TW 02", UID: "u-2", RegionID: "tw", Role: "primary", InUse: true},
		{ProviderID: "p2", Name: "SG 01", UID: "u-3", RegionID: "sg", Role: "reserve", InUse: true},
		{ProviderID: "p2", Name: "JP 01", UID: "u-4", RegionID: "jp", Role: "reserve", InUse: true},
		{ProviderID: "p3", Name: "US 01", UID: "u-5", RegionID: "us", Role: "primary", InUse: true},
		{ProviderID: "p3", Name: "KR 01", UID: "u-6", RegionID: "kr", Role: "primary", InUse: true},
	}
	for i := 0; i < 25; i++ {
		got, err := d.probeActiveNodes(context.Background(), nodes)
		if err != nil {
			t.Fatalf("probeActiveNodes iteration %d failed: %v", i, err)
		}
		if len(got) != len(nodes) {
			t.Fatalf("expected %d results, got %d (%v)", len(nodes), len(got), got)
		}
	}
}

func TestDaemonLogWatcherDemotesBeforeReselectionAndSkipsAlreadySwitchedLeaf(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Unix(1_700_050_000, 0)
	d.healthNow = func() time.Time { return now }

	d.manifest = &compiler.Manifest{
		Schema:    "opl-netfleet-manifest.v1",
		Version:   1,
		PolicySHA: "sha-daemon-lw",
		Providers: []compiler.ManifestProvider{{ID: "p1", Section: "p1", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "TW 04", UID: "u-tw04", RegionID: "tw", Role: "primary"},
			{ProviderID: "p1", Name: "TW 01", UID: "u-tw01", RegionID: "tw", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{"[p1] TW 04", "[p1] TW 01"},
			},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
		SelectedGroup: "海外加速", SelectedLeaf: "[p1] TW 04",
		ProviderID: "p1", RegionID: "tw", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 32,
	}}); err != nil {
		t.Fatal(err)
	}

	// Mock Mihomo where half-broken [p1] TW 04 still returns 30ms 204 ping, while [p1] TW 01 returns 50ms.
	var mu sync.Mutex
	selected := map[string]string{}
	mclient := &reconciler.MihomoClient{
		BaseURL: "http://mihomo.local",
		Client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch {
				case r.Method == http.MethodGet && (bytes.Contains([]byte(r.URL.Path), []byte("/delay")) || bytes.Contains([]byte(r.URL.Path), []byte("/healthcheck"))):
					body := `{"delay":50}`
					if bytes.Contains([]byte(r.URL.EscapedPath()), []byte("TW%2004")) || bytes.Contains([]byte(r.URL.Path), []byte("TW 04")) {
						body = `{"delay":30}`
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(body))),
					}, nil
				case r.Method == http.MethodPut:
					raw, _ := io.ReadAll(r.Body)
					mu.Lock()
					selected[r.URL.Path] = string(raw)
					mu.Unlock()
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				case r.Method == http.MethodGet && r.URL.Path == "/connections":
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"connections":[]}`))),
					}, nil
				default:
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
			}),
		},
	}
	d.plat.MihomoClient = mclient
	d.rec.SetClient(mclient)
	d.apiSrv.SetMihomoClient(mclient)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.logWatcher.Run(ctx)

	line := []byte(`[TCP] dial 海外加速 mihomo --> 203.0.113.1:443 error: dial tcp 203.0.113.1:443: connect: connection timed out`)
	d.logWatcher.IngestLine(line)
	now = now.Add(11 * time.Second)
	d.logWatcher.IngestLine(line)

	deadline := time.Now().Add(2 * time.Second)
	switched := false
	for time.Now().Before(deadline) {
		routes := d.rec.Snapshot().Routes
		if len(routes) == 1 && routes[0].SelectedLeaf == "[p1] TW 01" {
			switched = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !switched {
		t.Fatalf("expected daemon LogWatcher + ObserveFailover to switch overseas to [p1] TW 01 despite 30ms 204 success, routes=%+v", d.rec.Snapshot().Routes)
	}
}

func TestCheckActiveNodeHealthDeduplicatesSharedLeafFailoverAcrossMultipleEgresses(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	d.healthNow = func() time.Time { return now }

	d.manifest = &compiler.Manifest{
		Schema:    "opl-netfleet-manifest.v1",
		Version:   1,
		PolicySHA: "sha-multi-egress-dedup",
		Providers: []compiler.ManifestProvider{{ID: "p1", Section: "p1", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "HK 01", UID: "u-hk01", RegionID: "hong_kong", Role: "primary"},
			{ProviderID: "p1", Name: "HK 02", UID: "u-hk02", RegionID: "hong_kong", Role: "primary"},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{
		{
			ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
			SelectedGroup: "海外加速", SelectedLeaf: "[p1] HK 01",
			ProviderID: "p1", RegionID: "hong_kong", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 18,
		},
		{
			ID: "ru-openai", EgressID: "openai", Name: "OpenAI",
			SelectedGroup: "OpenAI", SelectedLeaf: "[p1] HK 01",
			ProviderID: "p1", RegionID: "hong_kong", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 18,
		},
		{
			ID: "ru-claude", EgressID: "claude", Name: "Claude",
			SelectedGroup: "Claude", SelectedLeaf: "[p1] HK 01",
			ProviderID: "p1", RegionID: "hong_kong", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 18,
		},
	}); err != nil {
		t.Fatal(err)
	}

	d.healthProbe = func(_ context.Context, nodes []prober.Node) (map[string]bool, error) {
		out := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			out[compiler.NodeName(n.ProviderID, n.Name)] = false
		}
		return out, nil
	}
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselected = append(reselected, egressID)
		return nil
	}

	if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(45 * time.Second)
	if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
		t.Fatal(err)
	}

	if len(reselected) != 3 {
		t.Fatalf("expected all 3 egresses sharing [p1] HK 01 to reselect, got %v", reselected)
	}
	sum := d.ledger.ProviderSummary("p1", "primary", now)
	if sum.FailoverCount != 1 {
		t.Fatalf("expected shared single-leaf failover across 3 egresses to record 1 failover, got %d", sum.FailoverCount)
	}
}

func TestCheckActiveNodeHealthIntermittentFlappingTriggersFailover(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	d.healthNow = func() time.Time { return now }

	leaf := "[p1] HK 01"
	d.manifest = &compiler.Manifest{
		Schema:    "opl-netfleet-manifest.v1",
		Version:   1,
		PolicySHA: "sha-intermittent",
		Providers: []compiler.ManifestProvider{{ID: "p1", Section: "p1", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "HK 01", UID: "u-hk01", RegionID: "hong_kong", Role: "primary"},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
		SelectedGroup: "海外加速", SelectedLeaf: leaf,
		ProviderID: "p1", RegionID: "hong_kong", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 9,
	}}); err != nil {
		t.Fatal(err)
	}

	alive := false
	d.healthProbe = func(_ context.Context, nodes []prober.Node) (map[string]bool, error) {
		out := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			out[compiler.NodeName(n.ProviderID, n.Name)] = alive
		}
		return out, nil
	}
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselected = append(reselected, egressID)
		return nil
	}

	// Fail -> Pass -> Fail -> Pass -> Fail: streak never reaches 2, yet EWMA crosses 0.35 on tick 5.
	sequence := []bool{false, true, false, true, false}
	for i, ok := range sequence {
		alive = ok
		if i > 0 {
			now = now.Add(45 * time.Second)
		}
		if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
			t.Fatalf("tick %d: %v", i+1, err)
		}
		if i < len(sequence)-1 && len(reselected) != 0 {
			t.Fatalf("tick %d should not trigger failover yet: reselected=%v failEff=%.3f", i+1, reselected, d.health.EffectiveFail("u-hk01", now))
		}
	}
	if len(reselected) != 1 || reselected[0] != "overseas" {
		t.Fatalf("expected intermittent degraded failover for overseas, got %v (failEff=%.3f)", reselected, d.health.EffectiveFail("u-hk01", now))
	}
	found := false
	for _, ev := range d.apiSrv.EventsPayload(nil).Events {
		if ev.Kind == "egress.failover" || ev.Action == "egress.failover" {
			if det, ok := ev.Detail.(map[string]any); ok && det["trigger"] == "intermittent_degraded" {
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("expected egress.failover event with trigger=intermittent_degraded, got %+v", d.apiSrv.EventsPayload(nil).Events)
	}
}

func TestAutomationCycleFastRecheckAfterSingleFailure(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Date(2026, 12, 21, 5, 10, 0, 0, time.UTC)
	d.healthNow = func() time.Time { return now }
	d.runtimeReady = func(context.Context) (bool, error) { return true, nil }

	p, _, err := d.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	p.Automation.Enabled = false
	if _, err := d.store.Write(p, ""); err != nil {
		t.Fatal(err)
	}

	leaf := "[p1] HK 01"
	d.manifest = &compiler.Manifest{
		Schema:    "opl-netfleet-manifest.v1",
		Version:   1,
		PolicySHA: "sha-fast-recheck",
		Providers: []compiler.ManifestProvider{{ID: "p1", Section: "p1", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "HK 01", UID: "u-hk01", RegionID: "hong_kong", Role: "primary"},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
		SelectedGroup: "海外加速", SelectedLeaf: leaf,
		ProviderID: "p1", RegionID: "hong_kong", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 20,
	}}); err != nil {
		t.Fatal(err)
	}

	probeCalls := 0
	d.healthProbe = func(_ context.Context, nodes []prober.Node) (map[string]bool, error) {
		probeCalls++
		return map[string]bool{leaf: false}, nil
	}
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselected = append(reselected, egressID)
		return nil
	}

	var lastSelect, lastRefresh time.Time
	if err := d.automationCycle(context.Background(), d.currentGeneration(), false, &lastSelect, &lastRefresh); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 1 || d.healthStreaks[healthStreakKey("overseas", leaf)] != 1 || len(reselected) != 0 {
		t.Fatalf("expected 1 probe and streak=1 after first failure, calls=%d streak=%d reselected=%v", probeCalls, d.healthStreaks[healthStreakKey("overseas", leaf)], reselected)
	}

	// +15s should trigger fast recheck immediately instead of waiting 45s.
	now = now.Add(15 * time.Second)
	if err := d.automationCycle(context.Background(), d.currentGeneration(), false, &lastSelect, &lastRefresh); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 2 || len(reselected) != 1 || reselected[0] != "overseas" {
		t.Fatalf("expected fast 15s recheck failover, calls=%d reselected=%v", probeCalls, reselected)
	}
}

func TestDaemonProbeActiveNodesConfirmsSuspiciousLeaf(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Date(2026, 12, 21, 5, 20, 0, 0, time.UTC)
	d.healthNow = func() time.Time { return now }

	var calls int
	d.plat.MihomoClient = &reconciler.MihomoClient{
		BaseURL: "http://mihomo.local",
		Client: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"delay":9}`))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"message":"error"}`))),
				}, nil
			}),
		},
	}

	nodes := []prober.Node{
		{ProviderID: "p1", Name: "HK 01", UID: "u-hk01", RegionID: "hong_kong", Role: "primary", InUse: true},
	}
	d.healthStreaks[healthStreakKey("overseas", "[p1] HK 01")] = 1
	got, err := d.probeActiveNodes(context.Background(), nodes)
	if err != nil {
		t.Fatalf("probeActiveNodes failed: %v", err)
	}
	if calls != 2 || got["[p1] HK 01"] {
		t.Fatalf("expected suspicious leaf to run confirmation probe and fail, calls=%d got=%v", calls, got)
	}
}

func TestCheckActiveNodeHealthSharedLeafCooldownIsolatesStreaks(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	now := time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC)
	d.healthNow = func() time.Time { return now }
	leaf := "[p1] HK 01"
	d.manifest = &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "HK 01", UID: "u-hk01", RegionID: "hong_kong", Role: "primary"},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{
		{ID: "ru-a", EgressID: "egress-a", SelectedLeaf: leaf, ProviderID: "p1", RegionID: "hong_kong", DataPath: "preferred"},
		{ID: "ru-b", EgressID: "egress-b", SelectedLeaf: leaf, ProviderID: "p1", RegionID: "hong_kong", DataPath: "preferred"},
	}); err != nil {
		t.Fatal(err)
	}
	d.healthProbe = func(_ context.Context, nodes []prober.Node) (map[string]bool, error) {
		return map[string]bool{leaf: false}, nil
	}
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselected = append(reselected, egressID)
		return nil
	}

	// Tick 1: both egresses record streak=1.
	if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
		t.Fatal(err)
	}
	// Put egress-a in cooldown while egress-b is eligible to fail over.
	d.healthFailoverAt["egress-a"] = now
	now = now.Add(45 * time.Second)
	if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
		t.Fatal(err)
	}
	if len(reselected) != 1 || reselected[0] != "egress-b" {
		t.Fatalf("expected only egress-b to fail over while egress-a is in cooldown, got %v", reselected)
	}
	if gotA := d.healthStreaks[healthStreakKey("egress-a", leaf)]; gotA != 2 {
		t.Fatalf("egress-b failover must not reset cooling egress-a streak, got %d want 2", gotA)
	}
	if gotB := d.healthStreaks[healthStreakKey("egress-b", leaf)]; gotB != 0 {
		t.Fatalf("expected egress-b streak reset after failover, got %d", gotB)
	}
	// Tick 3: once egress-a cooldown expires, its preserved streak triggers immediate failover.
	reselected = nil
	now = now.Add(20 * time.Second)
	if err := d.checkActiveNodeHealth(context.Background(), d.currentGeneration()); err != nil {
		t.Fatal(err)
	}
	if len(reselected) != 1 || reselected[0] != "egress-a" {
		t.Fatalf("expected egress-a to fail over immediately after cooldown with preserved streak, got %v", reselected)
	}
}
