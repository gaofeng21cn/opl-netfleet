package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

func TestProjectionMatchesUIStatusAndConfigContracts(t *testing.T) {
	dir := t.TempDir()
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	subs := subscriptions.NewManager(filepath.Join(dir, "subs"))
	if err := subs.Upsert(subscriptions.Source{
		ID: "p1", Section: "p1", Name: "Airport A", URL: "https://example.invalid/sub", Enabled: true, NodeCount: 3,
	}); err != nil {
		t.Fatal(err)
	}
	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "u1", ProviderID: "p1", RegionID: "jp"}, State: prober.Available, DelayMS: 45})

	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(dir, "recovery.json"))
	defer rec.Close()
	_ = rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "overseas", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速 · 优选",
		SelectedLeaf: "[p1] jp-01", ProviderID: "p1", RegionID: "jp", Role: "primary",
		DataPath: "preferred", State: "normal", DelayMS: 45,
	}})

	srv, err := NewServer(Options{
		StateDir:      dir,
		Reconciler:    rec,
		Subscriptions: subs,
		BaseBundle:    &base,
		Health:        health,
		Manifest: &compiler.Manifest{
			Nodes: []compiler.ManifestNode{{UID: "u1", ProviderID: "p1", Name: "jp-01", RegionID: "jp", Role: "primary"}},
			RouteUnits: []compiler.RouteUnit{{
				ID: "overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "fallback",
				ServiceIDs: []string{"web"},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := samplePolicy()
	rev, err := p.Revision()
	if err != nil {
		t.Fatal(err)
	}
	srv.SetPolicyState(p, rev)

	status := srv.BuildStatusSnapshot(ProjectionOptions{BackendID: "native-mihomo", BackendName: "Mihomo 核心"})
	for _, key := range []string{"egresses", "route_units", "services", "business_groups", "providers", "regions", "subscriptions"} {
		if _, ok := status[key].([]map[string]any); !ok {
			t.Fatalf("status[%s] expected array, got %T", key, status[key])
		}
	}
	provs := status["providers"].([]map[string]any)
	if len(provs) != 1 || provs[0]["available_node_count"] != 1 || provs[0]["best_delay_ms"] != 45 {
		t.Fatalf("unexpected provider projection: %+v", provs)
	}
	regs := status["regions"].([]map[string]any)
	if len(regs) != 1 || regs[0]["available_count"] != 1 {
		t.Fatalf("unexpected region projection: %+v", regs)
	}

	cfg := srv.BuildDeviceConfigSnapshot(ProjectionOptions{BackendID: "native-mihomo", BackendName: "Mihomo 核心"})
	if cfg["revision"] != rev {
		t.Fatalf("config revision=%v want %s", cfg["revision"], rev)
	}
	for _, key := range []string{"providers", "regions", "egresses", "services"} {
		if _, ok := cfg[key].([]map[string]any); !ok {
			t.Fatalf("config[%s] expected array, got %T", key, cfg[key])
		}
	}

	// Verify optimistic revision conflict and valid config merge.
	if _, _, err := srv.MergeConfigMutation(json.RawMessage(`{"revision":"wrong"}`)); err == nil {
		t.Fatal("expected config_revision_conflict")
	}
	next, nextRev, err := srv.MergeConfigMutation(json.RawMessage(`{"revision":"` + rev + `","safety":{"region_switch_margin_ms":220}}`))
	if err != nil {
		t.Fatal(err)
	}
	if next.Selection.RegionSwitchMarginMS != 220 || nextRev == rev {
		t.Fatalf("unexpected merge result: margin=%d rev=%s", next.Selection.RegionSwitchMarginMS, nextRev)
	}
}
