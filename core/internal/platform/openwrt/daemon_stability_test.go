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
