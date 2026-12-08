package reconciler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

func TestSelectBestSixBucketRegionStickinessAndFailOpen(t *testing.T) {
	twPrimaryFastBroken := Candidate{
		ProviderID: "p1", RegionID: "tw", NodeUID: "tw-p-04", NodeName: "Taiwan 04",
		Role: "primary", DelayMS: 35, EffectiveDelayMS: 965, Degraded: true, Available: true,
	}
	twPrimarySibling := Candidate{
		ProviderID: "p1", RegionID: "tw", NodeUID: "tw-p-01", NodeName: "Taiwan 01",
		Role: "primary", DelayMS: 58, EffectiveDelayMS: 58, Degraded: false, Available: true,
	}
	twReserve := Candidate{
		ProviderID: "res", RegionID: "tw", NodeUID: "tw-r-01", NodeName: "TW Reserve",
		Role: "reserve", DelayMS: 65, EffectiveDelayMS: 65, Degraded: false, Available: true,
	}
	sgPrimaryUltraFast := Candidate{
		ProviderID: "p1", RegionID: "sg", NodeUID: "sg-p-01", NodeName: "SG 01",
		Role: "primary", DelayMS: 28, EffectiveDelayMS: 28, Degraded: false, Available: true,
	}

	// 1. Degraded primary node escapes to same-region healthy primary first (Bucket 0), NOT faster SG (Bucket 2).
	dec1 := SelectBest([]Candidate{twPrimaryFastBroken, twPrimarySibling, twReserve, sgPrimaryUltraFast}, &twPrimaryFastBroken, "", 150, 150)
	if !dec1.Changed || dec1.Candidate.NodeUID != "tw-p-01" || dec1.Reason != "degraded candidate escaped" {
		t.Fatalf("expected intra-region primary takeover (tw-p-01), got %+v", dec1)
	}

	// 2. When all same-region primary nodes are degraded/down, prefer same-region healthy RESERVE (Bucket 1)
	// over cross-region healthy primary (Bucket 2) to preserve geo-IP consistency.
	dec2 := SelectBest([]Candidate{twPrimaryFastBroken, twReserve, sgPrimaryUltraFast}, &twPrimaryFastBroken, "", 150, 150)
	if !dec2.Changed || dec2.Candidate.NodeUID != "tw-r-01" || dec2.Candidate.RegionID != "tw" {
		t.Fatalf("expected same-region reserve takeover (tw-r-01) before cross-region jump, got %+v", dec2)
	}

	// 3. While riding same-region reserve (Bucket 1), cross-region faster primary (Bucket 2) still cannot force a jump;
	// once same-region primary heals back into Bucket 0, it reclaims smoothly within the same region.
	decHoldReserve := SelectBest([]Candidate{twPrimaryFastBroken, twReserve, sgPrimaryUltraFast}, &twReserve, "", 150, 150)
	if decHoldReserve.Changed || decHoldReserve.Candidate.NodeUID != "tw-r-01" {
		t.Fatalf("expected same-region reserve retained over cross-region primary, got %+v", decHoldReserve)
	}
	decReclaim := SelectBest([]Candidate{twPrimarySibling, twReserve, sgPrimaryUltraFast}, &twReserve, "", 150, 150)
	if !decReclaim.Changed || decReclaim.Candidate.NodeUID != "tw-p-01" || decReclaim.Reason != "primary tier available" {
		t.Fatalf("expected smooth reclaim to healed same-region primary, got %+v", decReclaim)
	}

	// 4. Only when BOTH primary and reserve in Taiwan have zero healthy nodes does it escape to SG (Bucket 2).
	twReserveDegraded := twReserve
	twReserveDegraded.Degraded = true
	twReserveDegraded.EffectiveDelayMS = 820
	decEscape := SelectBest([]Candidate{twPrimaryFastBroken, twReserveDegraded, sgPrimaryUltraFast}, &twPrimaryFastBroken, "", 150, 150)
	if !decEscape.Changed || decEscape.Candidate.NodeUID != "sg-p-01" {
		t.Fatalf("expected cross-region escape to sg-p-01 once entire tw region degraded, got %+v", decEscape)
	}

	// 5. Common-mode ISP hiccup (ALL nodes across all regions degraded): Bucket 4 (same-region degraded)
	// strictly beats Bucket 5 (cross-region degraded) and never drops to empty/DIRECT (strict Fail-Open).
	sgDegraded := sgPrimaryUltraFast
	sgDegraded.Degraded = true
	sgDegraded.EffectiveDelayMS = 740
	twBetterDegraded := twPrimarySibling
	twBetterDegraded.Degraded = true
	twBetterDegraded.EffectiveDelayMS = 810
	decFailOpen := SelectBest([]Candidate{twPrimaryFastBroken, twBetterDegraded, twReserveDegraded, sgDegraded}, &twPrimaryFastBroken, "", 150, 150)
	if !decFailOpen.Changed || decFailOpen.Candidate.NodeUID != "tw-p-01" || decFailOpen.Candidate.RegionID != "tw" {
		t.Fatalf("expected common-mode degraded state to stay in tw (Bucket 4) and pick least-penalized tw-p-01, got %+v", decFailOpen)
	}
}

func TestOrderCandidatesForProbingPrevents1msCrossRegionRaceAndSupportsSingleRoundEscape(t *testing.T) {
	var cands []Candidate
	for i := 1; i <= 6; i++ {
		cands = append(cands, Candidate{
			ProviderID: "p1", RegionID: "tw",
			NodeUID: "tw-" + string(rune('0'+i)), NodeName: "TW-" + string(rune('0'+i)),
			Role: "primary", DelayMS: 50 + i, EffectiveDelayMS: 50 + i, Available: true,
		})
	}
	cands = append(cands,
		Candidate{ProviderID: "res", RegionID: "tw", NodeUID: "tw-res", NodeName: "TW-RES", Role: "reserve", DelayMS: 62, EffectiveDelayMS: 62, Available: true},
		Candidate{ProviderID: "p1", RegionID: "sg", NodeUID: "sg-1", NodeName: "SG-1", Role: "primary", DelayMS: 49, EffectiveDelayMS: 49, Available: true},
		Candidate{ProviderID: "p1", RegionID: "jp", NodeUID: "jp-1", NodeName: "JP-1", Role: "primary", DelayMS: 50, EffectiveDelayMS: 50, Available: true},
	)

	ordered := orderCandidatesForProbingWithRegion(cands, "[p1] TW-2", "[p1] SG-1", "", "tw", 150, 150, 8)
	truncated := truncateProbeCandidates(ordered, "[p1] TW-2", 8)
	if len(truncated) != 8 {
		t.Fatalf("expected 8 truncated probe candidates, got %d", len(truncated))
	}
	if got0 := compiler.NodeName(truncated[0].ProviderID, truncated[0].NodeName); got0 != "[p1] TW-2" {
		t.Fatalf("expected healthy in-use [p1] TW-2 at index 0 despite faster cross-region baseline, got %q (queue=%+v)", got0, truncated)
	}

	hasCrossInBudget := false
	for _, c := range truncated {
		if c.RegionID == "sg" || c.RegionID == "jp" {
			hasCrossInBudget = true
			break
		}
	}
	if !hasCrossInBudget {
		t.Fatalf("expected cross-region escape candidates inside 8-slot probe budget, got %+v", truncated)
	}
}

func TestLogWatcherZeroRegexFilteringGroupMatchingAndOversizedLineSafety(t *testing.T) {
	man := &compiler.Manifest{
		PolicySHA: "sha-1",
		Nodes: []compiler.ManifestNode{
			{ProviderID: "alpha", Name: "Taiwan 04", UID: "u-tw04", RegionID: "tw", Role: "primary"},
			{ProviderID: "alpha", Name: "TW Taiwan 04 [VIP]", UID: "u-tw04-vip", RegionID: "tw", Role: "primary"},
			{ProviderID: "beta", Name: "SG HY2", UID: "u-sg", RegionID: "sg", Role: "reserve"},
		},
		RouteUnits: []compiler.RouteUnit{
			{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速"},
			{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini"},
			{ID: "ru-apple", EgressID: "apple", Name: "Apple 服务", Group: "Apple 服务"},
		},
	}
	idx := BuildLeafIndex(man)

	// 1. Explicit "[provider] node" longest-prefix match distinguishes VIP leaf.
	full, uid, ok := ClassifyProxyWarningLine([]byte(`{"type":"warning","payload":"[TCP] dial Gemini[[alpha] TW Taiwan 04 [VIP]] --> stream.example.invalid:443 error: failed to create session: context deadline exceeded"}`), idx)
	if !ok || uid != "u-tw04-vip" || full != "[alpha] TW Taiwan 04 [VIP]" {
		t.Fatalf("expected VIP leaf match, got full=%q uid=%q ok=%v", full, uid, ok)
	}

	// 2. Real Mihomo v1.19.30 group-only tunnel warnings ("dial Gemini", "dial 海外加速", "dial Apple 服务")
	// and "connection timed out" / "operation timed out" match the compiled select group cleanly.
	for _, tc := range []struct {
		raw       string
		wantGroup string
	}{
		{`{"type":"warning","payload":"[TCP] dial Gemini (match Domain/stream.example.invalid) 198.51.100.2:54321 --> stream.example.invalid:443 error: failed to create session: context deadline exceeded"}`, "Gemini"},
		{`[TCP] dial 海外加速 mihomo --> 203.0.113.1:443 error: dial tcp 203.0.113.1:443: connect: connection timed out`, "海外加速"},
		{`{"type":"warning","payload":"[TCP] dial Apple 服务 (match Domain/media.example.invalid) --> media.example.invalid:443 error: dial tcp: operation timed out"}`, "Apple 服务"},
	} {
		gotLeaf, gotUID, gotGroup, hit := ClassifyProxyWarning([]byte(tc.raw), idx)
		if !hit || gotLeaf != "" || gotUID != "" || gotGroup != tc.wantGroup {
			t.Fatalf("expected group match %q for %s, got leaf=%q uid=%q group=%q hit=%v", tc.wantGroup, tc.raw, gotLeaf, gotUID, gotGroup, hit)
		}
	}

	// 3. Probe-slot warnings, DIRECT dials, DNS warnings, info logs, and client cancellations MUST be ignored.
	for _, ignored := range []string{
		`{"type":"warning","payload":"[TCP] dial NETFLEET-PROBE-SLOT-0[[alpha] Taiwan 04] error: i/o timeout"}`,
		`{"type":"warning","payload":"[TCP] dial DIRECT 198.51.100.2:51000 --> 203.0.113.9:443 error: dial tcp 203.0.113.9:443: connect: connection timed out"}`,
		`{"type":"warning","payload":"[DNS] dns resolve failed for example.invalid: i/o timeout [alpha] Taiwan 04"}`,
		`{"type":"warning","payload":"[TCP] dial Gemini error: context canceled"}`,
		`{"type":"info","payload":"[TCP] dial Gemini error: unexpected EOF"}`,
	} {
		if _, _, _, hit := ClassifyProxyWarning([]byte(ignored), idx); hit {
			t.Fatalf("expected line to be ignored: %s", ignored)
		}
	}

	health := prober.NewHealthTable()
	now := time.Unix(1_700_005_000, 0)
	var mu sync.Mutex
	var triggers []string
	var triggerUIDs []string
	doneCh := make(chan struct{}, 4)

	watcher := NewLogWatcher(LogWatcherOptions{
		Health:   health,
		Manifest: func() *compiler.Manifest { return man },
		Routes: func() []RouteState {
			return []RouteState{
				{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", SelectedGroup: "Gemini", SelectedLeaf: "[alpha] Taiwan 04", DataPath: "preferred", State: "normal"},
				{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速", SelectedLeaf: "[alpha] Taiwan 04", DataPath: "preferred", State: "normal"},
			}
		},
		OnDegradedEgress: func(_ context.Context, egressID, _, nodeUID string, _ float64) {
			mu.Lock()
			triggers = append(triggers, egressID)
			triggerUIDs = append(triggerUIDs, nodeUID)
			mu.Unlock()
			select {
			case doneCh <- struct{}{}:
			default:
			}
		},
		Cooldown: 30 * time.Second,
		Now:      func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watcher.workerLoop(ctx)

	// Burst of 30 real group-only warnings in first 10s bucket -> records once (failEff=0.20 < 0.35), zero reselection triggers.
	groupEOF := []byte(`{"type":"warning","payload":"[TCP] dial Gemini (match Domain/stream.example.invalid) --> stream.example.invalid:443 error: failed to create session: EOF"}`)
	for i := 0; i < 30; i++ {
		watcher.IngestLine(groupEOF)
	}
	if len(triggers) != 0 {
		t.Fatalf("first 10s bucket should not trigger degraded reselection yet, got %v", triggers)
	}

	// Second 10s bucket with an oversized (> 8 KiB) real group-only timeout warning -> triggers coalesced reselection for both active egresses sharing [alpha] Taiwan 04.
	now = now.Add(11 * time.Second)
	var bigLine bytes.Buffer
	bigLine.WriteString(`[TCP] dial 海外加速 mihomo --> 203.0.113.1:443 error: dial tcp 203.0.113.1:443: connect: connection timed out `)
	bigLine.WriteString(strings.Repeat("x", 9000))
	watcher.IngestLine(bigLine.Bytes())

	for i := 0; i < 2; i++ {
		select {
		case <-doneCh:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for coalesced degraded egress triggers")
		}
	}
	mu.Lock()
	got := append([]string(nil), triggers...)
	gotUIDs := append([]string(nil), triggerUIDs...)
	mu.Unlock()
	if len(got) != 2 || gotUIDs[0] != "u-tw04" || gotUIDs[1] != "u-tw04" {
		t.Fatalf("expected 2 affected egress triggers with nodeUID=u-tw04, got triggers=%v uids=%v", got, gotUIDs)
	}

	// Third 10s bucket within 30s cooldown must NOT spam duplicate reselection triggers.
	now = now.Add(11 * time.Second)
	watcher.IngestLine(groupEOF)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	gotAfterCooldown := len(triggers)
	mu.Unlock()
	if gotAfterCooldown != 2 {
		t.Fatalf("expected 30s per-egress cooldown to suppress duplicate reselection, got %d", gotAfterCooldown)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonHTTPResp(status int, body any) *http.Response {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func TestLogWatcherPostSwitchGraceAndAntiWashoutEndToEnd(t *testing.T) {
	now := time.Unix(1_700_010_000, 0)
	var mu sync.Mutex
	selected := map[string]string{}
	var deletedConns []string

	mockTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && (strings.Contains(r.URL.Path, "/delay") || strings.Contains(r.URL.Path, "/healthcheck")):
			// Half-broken node [alpha] Taiwan 04 STILL returns a fast 30ms 204 ping!
			// Healthy sibling [alpha] Taiwan 01 returns 55ms.
			delay := 55
			if strings.Contains(r.URL.EscapedPath(), "Taiwan%2004") || strings.Contains(r.URL.Path, "Taiwan 04") {
				delay = 30
			}
			return jsonHTTPResp(http.StatusOK, map[string]any{"delay": delay}), nil
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			group := strings.TrimPrefix(r.URL.Path, "/proxies/")
			mu.Lock()
			selected[group] = body["name"]
			mu.Unlock()
			return jsonHTTPResp(http.StatusNoContent, nil), nil
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			return jsonHTTPResp(http.StatusOK, map[string]any{
				"connections": []map[string]any{
					{"id": "c-stale-tw04", "chains": []string{"[alpha] Taiwan 04", "海外加速"}},
					{"id": "c-fresh-tw01", "chains": []string{"[alpha] Taiwan 01", "海外加速"}},
				},
			}), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			mu.Lock()
			deletedConns = append(deletedConns, strings.TrimPrefix(r.URL.Path, "/connections/"))
			mu.Unlock()
			return jsonHTTPResp(http.StatusNoContent, nil), nil
		default:
			return jsonHTTPResp(http.StatusNotFound, nil), nil
		}
	})

	httpCli := &http.Client{Transport: mockTransport}
	client := &MihomoClient{BaseURL: "http://mihomo.local", Client: httpCli}
	rec := New(NoopPlatform{}, client, "")
	defer rec.Close()

	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"alpha": {Section: "alpha", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"tw": {DisplayName: "台湾", Mode: "automatic"},
			"sg": {DisplayName: "新加坡", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
	}
	man := compiler.Manifest{
		PolicySHA: "sha-e2e",
		Providers: []compiler.ManifestProvider{{ID: "alpha", Section: "alpha", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-tw04", ProviderID: "alpha", Name: "Taiwan 04", RegionID: "tw", Role: "primary"},
			{UID: "u-tw01", ProviderID: "alpha", Name: "Taiwan 01", RegionID: "tw", Role: "primary"},
			{UID: "u-sg01", ProviderID: "alpha", Name: "SG 01", RegionID: "sg", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{"[alpha] Taiwan 04", "[alpha] Taiwan 01", "[alpha] SG 01"},
			},
		},
	}
	health := prober.NewHealthTable()

	// Seed active route on [alpha] Taiwan 04 (initial selection -> SwitchedAt is zero).
	if err := rec.SetRoutes(context.Background(), []RouteState{{
		ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
		SelectedGroup: "海外加速", SelectedLeaf: "[alpha] Taiwan 04",
		ProviderID: "alpha", RegionID: "tw", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 30,
	}}); err != nil {
		t.Fatal(err)
	}

	reselectedCh := make(chan error, 1)
	watcher := NewLogWatcher(LogWatcherOptions{
		Health:   health,
		Manifest: func() *compiler.Manifest { return &man },
		Routes:   func() []RouteState { return rec.Snapshot().Routes },
		OnDegradedEgress: func(ctx context.Context, egressID, leaf, nodeUID string, _ float64) {
			// Match daemon.go / desktop.go: anchor ObserveFailover(0.50) BEFORE Layer 1 runs!
			health.ObserveFailover(nodeUID, now)
			reselectedCh <- rec.RunSelectionRound(ctx, RoundOptions{
				Policy: pol, Manifest: man, Health: health, Layer1Client: httpCli,
				TargetEgressID: egressID, Now: func() time.Time { return now },
			})
		},
		Now: func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watcher.workerLoop(ctx)

	// Two 10s passive warning buckets on "dial 海外加速" push [alpha] Taiwan 04 over 0.35.
	warnLine := []byte(`[TCP] dial 海外加速 mihomo --> 203.0.113.1:443 error: failed to create session: context deadline exceeded`)
	if !watcher.IngestLine(warnLine) {
		t.Fatal("expected first warning bucket to record")
	}
	now = now.Add(11 * time.Second)
	if !watcher.IngestLine(warnLine) {
		t.Fatal("expected second warning bucket to record and trigger degraded failover")
	}

	select {
	case err := <-reselectedCh:
		if err != nil {
			t.Fatalf("RunSelectionRound failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for passive failover reselection")
	}

	// Even though [alpha] Taiwan 04 returned a 30ms 204 success during RunLayer1,
	// ObserveFailover(0.50) kept FailEWMA at 0.425 >= 0.35 (no washout!) so it switched
	// within Taiwan to [alpha] Taiwan 01 (not cross-region SG 01, and not stuck on Taiwan 04).
	routes := rec.Snapshot().Routes
	if len(routes) != 1 || routes[0].SelectedLeaf != "[alpha] Taiwan 01" {
		t.Fatalf("expected anti-washout switch to same-region [alpha] Taiwan 01, got %+v", routes)
	}
	if routes[0].SwitchedAt.IsZero() {
		t.Fatalf("expected SwitchedAt to be recorded on leaf switch")
	}

	// Within 5s after switching to [alpha] Taiwan 01, late in-flight group warnings ("dial 海外加速")
	// from dying old connections MUST be ignored so the new leaf stays at 0.0 failure rate!
	now = now.Add(2 * time.Second)
	if watcher.IngestLine(warnLine) {
		t.Fatal("expected group warning within 5s post-switch grace window to be ignored")
	}
	if gotFail := health.EffectiveFail("u-tw01", now); gotFail != 0 {
		t.Fatalf("expected newly switched [alpha] Taiwan 01 FailEWMA=0 during 5s grace window, got %.3f", gotFail)
	}

	// After 5s post-switch grace expires (e.g., +4s -> 6s total since switch), real failures on the new leaf ARE recorded.
	now = now.Add(4 * time.Second)
	if !watcher.IngestLine(warnLine) {
		t.Fatal("expected group warning after 5s post-switch grace window to be recorded")
	}
	if gotFail := health.EffectiveFail("u-tw01", now); gotFail < 0.19 {
		t.Fatalf("expected [alpha] Taiwan 01 FailEWMA >= 0.20 after grace window, got %.3f", gotFail)
	}
}

func TestBaselineUnitPeriodicSwitchEvictsStaleConnections(t *testing.T) {
	now := time.Unix(1_700_020_000, 0)
	var mu sync.Mutex
	var deletedIDs []string

	mockTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && (strings.Contains(r.URL.Path, "/delay") || strings.Contains(r.URL.Path, "/healthcheck")):
			delay := 25
			if strings.Contains(r.URL.EscapedPath(), "Taiwan%2004") || strings.Contains(r.URL.Path, "Taiwan 04") {
				delay = 240
			}
			return jsonHTTPResp(http.StatusOK, map[string]any{"delay": delay}), nil
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			return jsonHTTPResp(http.StatusNoContent, nil), nil
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			return jsonHTTPResp(http.StatusOK, map[string]any{
				"connections": []map[string]any{
					{"id": "conn-old-tw04", "chains": []string{"[alpha] Taiwan 04", "海外加速"}},
					{"id": "conn-new-tw01", "chains": []string{"[alpha] Taiwan 01", "海外加速"}},
				},
			}), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			mu.Lock()
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/connections/"))
			mu.Unlock()
			return jsonHTTPResp(http.StatusNoContent, nil), nil
		default:
			return jsonHTTPResp(http.StatusNotFound, nil), nil
		}
	})

	httpCli := &http.Client{Transport: mockTransport}
	client := &MihomoClient{BaseURL: "http://mihomo.local", Client: httpCli}
	rec := New(NoopPlatform{}, client, "")
	defer rec.Close()

	if err := rec.SetRoutes(context.Background(), []RouteState{{
		ID: "ru-overseas", EgressID: "overseas", Name: "海外加速",
		SelectedGroup: "海外加速", SelectedLeaf: "[alpha] Taiwan 04",
		ProviderID: "alpha", RegionID: "tw", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 240,
	}}); err != nil {
		t.Fatal(err)
	}

	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"alpha": {Section: "alpha", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"tw": {DisplayName: "台湾", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
	}
	man := compiler.Manifest{
		PolicySHA: "sha-periodic",
		Providers: []compiler.ManifestProvider{{ID: "alpha", Section: "alpha", Role: "primary", Digest: "d1"}},
		Nodes: []compiler.ManifestNode{
			{UID: "u-tw04", ProviderID: "alpha", Name: "Taiwan 04", RegionID: "tw", Role: "primary"},
			{UID: "u-tw01", ProviderID: "alpha", Name: "Taiwan 01", RegionID: "tw", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{"[alpha] Taiwan 04", "[alpha] Taiwan 01"},
			},
		},
	}

	// Periodic full round (TargetEgressID == "") switches 海外加速 from Taiwan 04 -> Taiwan 01
	// and MUST evict stale connections pinned to Taiwan 04.
	if err := rec.RunSelectionRound(context.Background(), RoundOptions{
		Policy: pol, Manifest: man, Health: prober.NewHealthTable(), Layer1Client: httpCli,
		TargetEgressID: "", Now: func() time.Time { return now },
	}); err != nil {
		t.Fatalf("RunSelectionRound: %v", err)
	}

	mu.Lock()
	gotDeleted := append([]string(nil), deletedIDs...)
	mu.Unlock()
	if !slices.Equal(gotDeleted, []string{"conn-old-tw04"}) {
		t.Fatalf("expected stale connection conn-old-tw04 evicted on periodic baseline switch, got %v", gotDeleted)
	}
}

func TestRunSelectionRoundSingleNodeDemotionAndBuyoutSoftWeight(t *testing.T) {
	now := time.Unix(1_700_010_000, 0)
	// Subscription airport "sub" has two degraded nodes (sub-1, sub-2) and one healthy 35ms sibling (sub-3);
	// Buyout traffic-pack airport "pack" (also Role=primary, Billing=buyout) has a faster 20ms raw node (pack-1).
	// Single-node penalty must NOT drag down healthy sibling sub-3, and +60ms buyout soft weight (20+60=80ms > 35ms)
	// must pick subscription sibling sub-3 first while keeping pack-1 ready as dual-primary failover.
	httpCli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay") {
				body := `{"delay":35}`
				if strings.Contains(r.URL.Path, "pack") {
					body = `{"delay":20}`
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}
			if strings.HasPrefix(r.URL.Path, "/providers/proxies/") {
				return &http.Response{
					StatusCode: 404,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"message":"not found"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: 204,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}),
	}
	rec := New(NoopPlatform{}, nil, filepath.Join(t.TempDir(), "recovery.json"))
	defer rec.Close()
	rec.SetClient(&MihomoClient{BaseURL: "http://mihomo.local", Client: httpCli})

	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "sub-1", ProviderID: "sub", RegionID: "sg", Role: "primary", Billing: "subscription"}, State: prober.Available, DelayMS: 18, At: now})
	health.Put(prober.Sample{Node: prober.Node{UID: "sub-2", ProviderID: "sub", RegionID: "sg", Role: "primary", Billing: "subscription"}, State: prober.Available, DelayMS: 19, At: now})
	health.Put(prober.Sample{Node: prober.Node{UID: "sub-3", ProviderID: "sub", RegionID: "sg", Role: "primary", Billing: "subscription"}, State: prober.Available, DelayMS: 35, At: now})
	health.Put(prober.Sample{Node: prober.Node{UID: "pack-1", ProviderID: "pack", RegionID: "sg", Role: "primary", Billing: "buyout"}, State: prober.Available, DelayMS: 20, At: now})

	// Two failovers on sub-1 and sub-2 demote ONLY those two nodes (zero airport-wide co-penalty on sub-3).
	health.ObserveFailoverWithProvider("sub-1", "sub", now)
	health.ObserveFailoverWithProvider("sub-2", "sub", now.Add(45*time.Second))

	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"sub":  {Section: "sub", Enabled: true, Role: "primary", Billing: "subscription"},
			"pack": {Section: "pack", Enabled: true, Role: "primary", Billing: "buyout"},
		},
		Regions: map[string]policy.Region{
			"sg": {DisplayName: "新加坡", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
	}
	man := compiler.Manifest{
		PolicySHA: "sha-dual-primary",
		Providers: []compiler.ManifestProvider{
			{ID: "sub", Section: "sub", Role: "primary", Billing: "subscription", Digest: "d1"},
			{ID: "pack", Section: "pack", Role: "primary", Billing: "buyout", Digest: "d2"},
		},
		Nodes: []compiler.ManifestNode{
			{UID: "sub-1", ProviderID: "sub", Name: "SG-01", RegionID: "sg", Role: "primary", Billing: "subscription"},
			{UID: "sub-2", ProviderID: "sub", Name: "SG-02", RegionID: "sg", Role: "primary", Billing: "subscription"},
			{UID: "sub-3", ProviderID: "sub", Name: "SG-03", RegionID: "sg", Role: "primary", Billing: "subscription"},
			{UID: "pack-1", ProviderID: "pack", Name: "SG-Pack", RegionID: "sg", Role: "primary", Billing: "buyout"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{"[sub] SG-01", "[sub] SG-02", "[sub] SG-03", "[pack] SG-Pack"},
			},
		},
	}

	if err := rec.RunSelectionRound(context.Background(), RoundOptions{
		Policy: pol, Manifest: man, Health: health, Layer1Client: httpCli, TargetEgressID: "overseas", Now: func() time.Time { return now.Add(time.Minute) },
	}); err != nil {
		t.Fatalf("RunSelectionRound: %v", err)
	}
	routes := rec.Snapshot().Routes
	if len(routes) == 0 || routes[0].ProviderID != "sub" || routes[0].SelectedLeaf != "[sub] SG-03" {
		t.Fatalf("expected healthy subscription sibling [sub] SG-03 (35ms) to beat buyout [pack] SG-Pack (20ms+60ms) without airport co-penalty, got routes=%+v", routes)
	}

	// Once sub-3 also degrades, dual-primary buyout node [pack] SG-Pack seamlessly takes over within the same region!
	health.ObserveFailoverWithProvider("sub-3", "sub", now.Add(90*time.Second))
	if err := rec.RunSelectionRound(context.Background(), RoundOptions{
		Policy: pol, Manifest: man, Health: health, Layer1Client: httpCli, TargetEgressID: "overseas", Now: func() time.Time { return now.Add(2 * time.Minute) },
	}); err != nil {
		t.Fatalf("RunSelectionRound failover to buyout: %v", err)
	}
	routesAfter := rec.Snapshot().Routes
	if len(routesAfter) == 0 || routesAfter[0].ProviderID != "pack" || routesAfter[0].SelectedLeaf != "[pack] SG-Pack" {
		t.Fatalf("expected dual-primary buyout [pack] SG-Pack to take over when all subscription nodes degrade, got routes=%+v", routesAfter)
	}
}

type slotTrackingCtrl struct {
	mu       sync.Mutex
	slotLeaf map[int]string
}

func (s *slotTrackingCtrl) SetSlot(_ context.Context, slot int, providerID, nodeName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slotLeaf == nil {
		s.slotLeaf = map[int]string{}
	}
	s.slotLeaf[slot] = compiler.NodeName(providerID, nodeName)
	return nil
}

func (s *slotTrackingCtrl) currentLeaf() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slotLeaf[0]
}

func TestRunSelectionRoundEscapes100KBpsThrottledNodeAndPrefersHighPeakBandwidth(t *testing.T) {
	now := time.Unix(1_700_050_000, 0)
	ctrl := &slotTrackingCtrl{}
	slotPool := prober.NewSlotPool(1, ctrl)

	fastPayload := bytes.Repeat([]byte("A"), 256*1024)
	httpCli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "bw.probe.local" {
				leaf := ctrl.currentLeaf()
				if strings.Contains(leaf, "SG-Choked") {
					// Simulate 100 KB/s choked node: returns only 45 KB over 450ms before deadline!
					time.Sleep(460 * time.Millisecond)
					return &http.Response{
						StatusCode: 200,
						Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
						Body: io.NopCloser(io.Reader(readFunc(func(p []byte) (int, error) {
							n := copy(p, bytes.Repeat([]byte("x"), 20*1024))
							time.Sleep(220 * time.Millisecond)
							return n, context.DeadlineExceeded
						}))),
					}, nil
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
					Body:       io.NopCloser(bytes.NewReader(fastPayload)),
				}, nil
			}
			if strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay") {
				body := `{"delay":34}`
				if strings.Contains(r.URL.Path, "SG-Choked") {
					body = `{"delay":17}`
				}
				return jsonHTTPResp(200, json.RawMessage(body)), nil
			}
			if strings.HasPrefix(r.URL.Path, "/providers/proxies/") {
				return jsonHTTPResp(404, map[string]any{"message": "not found"}), nil
			}
			return jsonHTTPResp(204, map[string]any{}), nil
		}),
	}

	rec := New(NoopPlatform{}, &MihomoClient{BaseURL: "http://mihomo.local", Client: httpCli}, "")
	defer rec.Close()

	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"kuromis": {Section: "kuromis", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"sg": {DisplayName: "新加坡", Mode: "automatic"},
			"tw": {DisplayName: "台湾", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
	}
	man := compiler.Manifest{
		PolicySHA: "sha-bw-escape",
		Providers: []compiler.ManifestProvider{
			{ID: "kuromis", Section: "kuromis", Role: "primary", Billing: "subscription", Digest: "d1"},
		},
		Nodes: []compiler.ManifestNode{
			{UID: "u-sg-choked", ProviderID: "kuromis", Name: "SG-Choked", RegionID: "sg", Role: "primary", Billing: "subscription"},
			{UID: "u-tw-fast", ProviderID: "kuromis", Name: "TW-Fast", RegionID: "tw", Role: "primary", Billing: "subscription"},
		},
		RouteUnits: []compiler.RouteUnit{
			{
				ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
				Members: []string{"[kuromis] SG-Choked", "[kuromis] TW-Fast"},
			},
		},
	}

	health := prober.NewHealthTable()
	var observedPeak int64
	if err := rec.RunSelectionRound(context.Background(), RoundOptions{
		Policy:                pol,
		Manifest:              man,
		Health:                health,
		SlotPool:              slotPool,
		Executor:              prober.ProbeExecutor{Client: httpCli},
		Layer1Client:          httpCli,
		BandwidthProbeURL:     "http://bw.probe.local/512k",
		BandwidthProbeBytes:   256 * 1024,
		BandwidthProbeTimeout: 500 * time.Millisecond,
		BandwidthObserver: func(_, _, uid string, bps int64, _ time.Time) {
			if uid == "u-tw-fast" && bps > observedPeak {
				observedPeak = bps
			}
		},
		Now: func() time.Time { return now },
	}); err != nil {
		t.Fatalf("RunSelectionRound bandwidth escape: %v", err)
	}

	routes := rec.Snapshot().Routes
	if len(routes) != 1 || routes[0].SelectedLeaf != "[kuromis] TW-Fast" || routes[0].RegionID != "tw" {
		t.Fatalf("expected automatic escape from 17ms/100KBps SG-Choked to 34ms/fast TW-Fast, got routes=%+v", routes)
	}
	if !health.IsDegraded("u-sg-choked", now) {
		t.Fatalf("expected u-sg-choked to be marked degraded due to severe bandwidth throttle")
	}
	if observedPeak <= 0 {
		t.Fatalf("expected BandwidthObserver to record fast peak bandwidth on u-tw-fast")
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }
