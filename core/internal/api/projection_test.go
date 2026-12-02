package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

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
		ID: "p1", Section: "p1", Name: "Airport A", Alias: "Work Account", URL: "https://example.invalid/sub", Enabled: true, NodeCount: 3,
	}); err != nil {
		t.Fatal(err)
	}
	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "u1", ProviderID: "p1", RegionID: "jp"}, State: prober.Available, DelayMS: 45})
	health.RecordLayer1Round([]prober.Node{{UID: "u1", ProviderID: "p1", RegionID: "jp", Role: "primary"}}, map[string]string{}, time.Now())
	health.PutProbeResult("u1", "ai-gemini", prober.QualificationResult{State: prober.Passed, Eligibility: "supported", Country: "JP", DelayMS: 88, StatusCode: 400, Reason: "gemini_supported"})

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
	if len(provs) != 1 || provs[0]["available_node_count"] != 1 || provs[0]["best_delay_ms"] != 45 || provs[0]["display_name"] != "Airport A · Work Account" {
		t.Fatalf("unexpected provider projection: %+v", provs)
	}
	if _, ok := provs[0]["measurement"].(prober.MeasurementSummary); !ok {
		t.Fatalf("expected provider measurement summary, got %+v", provs[0])
	}
	if status["subscription_refresh"] == nil || status["actions"] == nil {
		t.Fatalf("expected subscription_refresh and actions in status: %+v", status)
	}
	selMap, _ := status["selection"].(map[string]any)
	if selMap["automation"] == nil {
		t.Fatalf("expected automation nested under selection: %+v", selMap)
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
	diffs := DiffPolicies(p, next, &base)
	if len(diffs) == 0 || diffs[0]["field"] != "region_switch_margin_ms" {
		t.Fatalf("expected structured DiffPolicies output, got %+v", diffs)
	}
	bgs := cfg["business_groups"].([]map[string]any)
	hasServices := false
	for _, bg := range bgs {
		if ids, _ := bg["service_ids"].([]string); len(ids) > 0 {
			hasServices = true
			break
		}
	}
	if !hasServices {
		t.Fatalf("expected business_groups service_ids populated, got %+v", bgs)
	}
}

func TestExecuteProbesRetriesTransientEOF(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			hj, ok := w.(http.Hijacker)
			if ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	pkg := prober.ProbePackage{
		Schema: "opl-netfleet-probes.v1",
		Probes: []prober.ProbeSpec{{
			ID: "retry-test", Label: "Retry", Service: "web", Mode: "required", Kind: "http", TimeoutMS: 2000,
			HTTPSteps: []prober.HTTPStep{{
				Name: "step", Method: "GET", URL: srv.URL,
				StepRules: []prober.MatchRule{{Verdict: prober.Passed, Reason: "ok", StopOnMatch: true, StatusIn: []int{200}}},
			}},
		}},
	}
	apiSrv, err := NewServer(Options{StateDir: t.TempDir(), Probes: &pkg})
	if err != nil {
		t.Fatal(err)
	}
	out := apiSrv.ExecuteProbes(context.Background(), "", nil)
	if out["required_ok"] != true || hits.Load() < 2 {
		t.Fatalf("expected probe retry to succeed, out=%+v hits=%d", out, hits.Load())
	}
}

func TestDefaultRouteUnitPrefersPrimaryOverAlphabeticallyEarlierFork(t *testing.T) {
	const forkID = "ru-111111111111"
	const primaryID = "ru-999999999999"
	dir := t.TempDir()
	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(dir, "recovery.json"))
	defer rec.Close()
	if err := rec.SetRoutes(context.Background(), []reconciler.RouteState{
		{ID: forkID, EgressID: "overseas", Name: "海外加速 · Gmail", State: "fallback_degraded", DataPath: "fallback"},
		{ID: primaryID, EgressID: "overseas", Name: "海外加速", State: "normal", DataPath: "preferred"},
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Options{
		StateDir:   dir,
		Reconciler: rec,
		Manifest: &compiler.Manifest{RouteUnits: []compiler.RouteUnit{
			{ID: forkID, EgressID: "overseas", Name: "海外加速 · Gmail", Kind: "select",
				RequiredProbeIDs: []string{"gmail-imap", "gmail-smtp"}, FallbackRouteUnitID: primaryID},
			{ID: primaryID, EgressID: "overseas", Name: "海外加速", Kind: "fallback"},
		}},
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
	status := srv.BuildStatusSnapshot(ProjectionOptions{})
	egresses := status["egresses"].([]map[string]any)
	if len(egresses) != 1 {
		t.Fatalf("egress count = %d", len(egresses))
	}
	overseas := egresses[0]
	if overseas["id"] != "overseas" || overseas["default_route_unit_id"] != primaryID ||
		overseas["state"] != "normal" || overseas["data_path"] != "preferred" {
		t.Fatalf("unexpected overseas projection: %+v", overseas)
	}
}
