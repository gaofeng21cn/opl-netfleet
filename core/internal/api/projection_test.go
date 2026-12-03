package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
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
	if cfg["safety"].(map[string]any)["tailscale_bypass"] != true {
		t.Fatalf("unset Tailscale bypass did not project as enabled: %+v", cfg["safety"])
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
	tailscaleNext, _, err := srv.MergeConfigMutation(json.RawMessage(`{"safety":{"tailscale_bypass":false}}`))
	if err != nil || tailscaleNext.Main.TailscaleBypassEnabled() {
		t.Fatalf("Tailscale bypass mutation failed: policy=%+v err=%v", tailscaleNext.Main, err)
	}
	diffs := DiffPolicies(p, tailscaleNext, &base)
	foundTailscaleDiff := false
	for _, change := range diffs {
		if change["scope"] == "safety" && change["field"] == "tailscale_bypass" && change["after"] == false {
			foundTailscaleDiff = true
		}
	}
	if !foundTailscaleDiff {
		t.Fatalf("Tailscale bypass mutation is missing its safety diff: %+v", diffs)
	}
	if next.Selection.RegionSwitchMarginMS != 220 || nextRev == rev {
		t.Fatalf("unexpected merge result: margin=%d rev=%s", next.Selection.RegionSwitchMarginMS, nextRev)
	}
	diffs = DiffPolicies(p, next, &base)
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

func TestConfigProjectionAndMutationForBuiltinProbes(t *testing.T) {
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	probes, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	for i := range probes.Probes {
		switch probes.Probes[i].ID {
		case "ai-openai":
			probes.Probes[i].Enabled = nil
		case "ai-claude":
			probes.Probes[i].Label = ""
			disabled := false
			probes.Probes[i].Enabled = &disabled
		}
	}
	srv, err := NewServer(Options{StateDir: t.TempDir(), BaseBundle: &base})
	if err != nil {
		t.Fatal(err)
	}
	p := samplePolicy()
	rev, err := p.Revision()
	if err != nil {
		t.Fatal(err)
	}
	srv.SetPolicyState(p, rev)
	srv.SetProbes(nil)
	if _, ok := srv.BuildDeviceConfigSnapshot(ProjectionOptions{})["builtin_service_probes"]; ok {
		t.Fatal("expected no builtin_service_probes without a package")
	}
	srv.SetProbes(&probes)

	cfg := srv.BuildDeviceConfigSnapshot(ProjectionOptions{})
	builtin, ok := cfg["builtin_service_probes"].([]map[string]any)
	if !ok || len(builtin) != len(probes.Probes) {
		t.Fatalf("unexpected builtin_service_probes: %+v", cfg["builtin_service_probes"])
	}
	if got := cfg["service_probes"].([]policy.ServiceProbe); len(got) != 0 {
		t.Fatalf("expected empty policy overrides, got %+v", got)
	}
	byID := map[string]map[string]any{}
	for _, sp := range builtin {
		byID[sp["id"].(string)] = sp
	}
	wantOpenAI := map[string]any{
		"id": "ai-openai", "label": "OpenAI API", "service": "openai", "kind": "http",
		"default_enabled": true, "default_mode": "required", "timeout_ms": 5000, "target": "https://api.openai.com/v1/models",
	}
	if !reflect.DeepEqual(byID["ai-openai"], wantOpenAI) {
		t.Fatalf("unexpected HTTP defaults: %+v", byID["ai-openai"])
	}
	for id, target := range map[string]string{
		"gmail-imap": "imap.gmail.com:993", "disney-region": "Disney+ 地区资格", "netflix-region": "Netflix 地区资格",
	} {
		if got := byID[id]["target"]; got != target {
			t.Errorf("target for %s = %v, want %s", id, got, target)
		}
	}
	if claude := byID["ai-claude"]; claude["label"] != "ai-claude" || claude["default_enabled"] != false || claude["default_mode"] != "advisory" {
		t.Fatalf("unexpected Claude defaults: %+v", claude)
	}

	next, nextRev, err := srv.MergeConfigMutation(json.RawMessage(`{"revision":"` + rev + `","service_probes":[{"id":"ai-openai","service":"openai","kind":"builtin","mode":"advisory","enabled":false,"timeout_ms":6400,"label":"OpenAI 探测"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(next.ServiceProbes) != 1 || nextRev == rev {
		t.Fatalf("expected saved override and new revision, got %+v", next.ServiceProbes)
	}
	override := next.ServiceProbes[0]
	if override.Kind != "builtin" || override.Mode != "advisory" || override.Enabled == nil || *override.Enabled ||
		override.TimeoutMS != 6400 || override.Label != "OpenAI 探测" {
		t.Fatalf("unexpected saved override: %+v", override)
	}
	srv.SetPolicyState(next, nextRev)
	updated := srv.BuildDeviceConfigSnapshot(ProjectionOptions{})
	if !reflect.DeepEqual(updated["service_probes"], next.ServiceProbes) || !reflect.DeepEqual(updated["builtin_service_probes"], builtin) {
		t.Fatal("config snapshot did not preserve policy overrides and builtin defaults independently")
	}

	edited, _, err := srv.MergeConfigMutation(json.RawMessage(`{"service_probes":[{"id":"ai-openai","service":"openai","kind":"builtin","mode":"required","enabled":false,"timeout_ms":6400,"label":"OpenAI 探测"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	diffs := DiffPolicies(next, edited, &base)
	if len(diffs) != 1 || diffs[0]["id"] != "ai-openai" || diffs[0]["field"] != "service_probes" ||
		!reflect.DeepEqual(diffs[0]["before"], []string{"advisory", "enabled=false", "6400 ms", "OpenAI 探测"}) ||
		!reflect.DeepEqual(diffs[0]["after"], []string{"required", "enabled=false", "6400 ms", "OpenAI 探测"}) {
		t.Fatalf("expected readable builtin override diff with the same number of probes, got %+v", diffs)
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

func TestProjectionDeterministicDefaultRouteUnitAndFallbackInheritance(t *testing.T) {
	dir := t.TempDir()
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	nowAt := time.Unix(1_700_000_500, 0)
	health := prober.NewHealthTable()
	health.PutProbeResult("u-tw", "ai-openai", prober.QualificationResult{
		State: prober.Passed, Eligibility: "supported", Country: "TW", DelayMS: 64, StatusCode: 401, Reason: "openai_supported", At: nowAt,
	})

	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(dir, "recovery.json"))
	defer rec.Close()
	// Give the probed unit an ID that sorts lexicographically BEFORE the baseline unit ("ru-000..." < "ru-zzz...")
	// to prove default_route_unit_id picks the unprobed baseline rather than sorting by SHA-256 hash.
	_ = rec.SetRoutes(context.Background(), []reconciler.RouteState{
		{
			ID: "ru-000-openai", EgressID: "ai", Name: "AI 出口 · OpenAI", SelectedGroup: "AI 出口 · OpenAI",
			SelectedLeaf: "[p1] Taiwan 01", ProviderID: "p1", RegionID: "tw", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 29, Qualification: prober.Passed,
		},
		{
			ID: "ru-zzz-ai-base", EgressID: "ai", Name: "AI 出口", SelectedGroup: "AI 出口 · 优选",
			SelectedLeaf: "[p1] Taiwan 01", ProviderID: "p1", RegionID: "tw", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 29, Qualification: prober.Passed,
		},
		{
			ID: "ru-111-gemini", EgressID: "ai", Name: "AI 出口 · Gemini", SelectedGroup: "海外加速",
			DataPath: "fallback", State: "fallback_degraded", FallbackRouteUnitID: "ru-overseas", Qualification: prober.Unknown,
		},
		{
			ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速 · 优选",
			SelectedLeaf: "[p1] Japan 01", ProviderID: "p1", RegionID: "jp", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 45, Qualification: prober.Passed,
		},
		{
			ID: "ru-disney", EgressID: "streaming", Name: "流媒体 · Disney+", SelectedGroup: "流媒体 · Disney+",
			SelectedLeaf: "[p1] Japan 01", ProviderID: "p1", RegionID: "jp", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 45, Qualification: prober.Passed,
		},
	})

	p := samplePolicy()
	p.Regions["tw"] = policy.Region{DisplayName: "台湾", Mode: "automatic"}
	p.Egresses["ai"] = policy.Egress{DisplayName: "AI 出口", DisplayOrder: 20, Enabled: true, Mode: "automatic"}
	p.Egresses["streaming"] = policy.Egress{DisplayName: "流媒体", DisplayOrder: 30, Enabled: true, Mode: "automatic"}

	srv, err := NewServer(Options{
		StateDir:   dir,
		Reconciler: rec,
		BaseBundle: &base,
		Probes:     &pkg,
		Health:     health,
		Manifest: &compiler.Manifest{
			Nodes: []compiler.ManifestNode{
				{UID: "u-tw", ProviderID: "p1", Name: "Taiwan 01", RegionID: "tw", Role: "primary"},
				{UID: "u-jp", ProviderID: "p1", Name: "Japan 01", RegionID: "jp", Role: "primary"},
			},
			RouteUnits: []compiler.RouteUnit{
				{ID: "ru-000-openai", EgressID: "ai", Name: "AI 出口 · OpenAI", Group: "AI 出口 · OpenAI", Kind: "select", RequiredProbeIDs: []string{"ai-openai"}, ServiceIDs: []string{"openai"}},
				{ID: "ru-zzz-ai-base", EgressID: "ai", Name: "AI 出口", Group: "AI 出口", Kind: "fallback", ServiceIDs: []string{"claude", "ai-other"}},
				{ID: "ru-111-gemini", EgressID: "ai", Name: "AI 出口 · Gemini", Group: "AI 出口 · Gemini", Kind: "select", RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"}, FallbackRouteUnitID: "ru-overseas"},
				{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "fallback", ServiceIDs: []string{"youtube"}},
				{ID: "ru-streaming-empty", EgressID: "streaming", Name: "流媒体", Group: "流媒体", Kind: "fallback", ServiceIDs: nil},
				{ID: "ru-disney", EgressID: "streaming", Name: "流媒体 · Disney+", Group: "流媒体 · Disney+", Kind: "select", RequiredProbeIDs: []string{"disney-region"}, ServiceIDs: []string{"disney-plus"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := p.Revision()
	srv.SetPolicyState(p, rev)

	status := srv.BuildStatusSnapshot(ProjectionOptions{})
	egresses := map[string]map[string]any{}
	for _, eg := range status["egresses"].([]map[string]any) {
		egresses[eg["id"].(string)] = eg
	}
	if egresses["ai"]["default_route_unit_id"] != "ru-zzz-ai-base" {
		t.Fatalf("expected AI egress to pick unprobed baseline ru-zzz-ai-base, got %v", egresses["ai"]["default_route_unit_id"])
	}
	// When an egress has no services on its empty baseline unit (e.g. streaming), default_route_unit_id selects the active probed unit.
	if egresses["streaming"]["default_route_unit_id"] != "ru-disney" || egresses["streaming"]["selected_leaf"] != "Japan 01" {
		t.Fatalf("expected streaming to select active probed unit ru-disney, got %+v", egresses["streaming"])
	}

	services := map[string]map[string]any{}
	for _, svc := range status["services"].([]map[string]any) {
		services[svc["id"].(string)] = svc
	}
	gemini := services["gemini"]
	if gemini["selected_egress_id"] != "overseas" || gemini["selected_leaf"] != "Japan 01" || gemini["delay_ms"] != 45 {
		t.Fatalf("expected fallback service gemini to inherit overseas live path, got %+v", gemini)
	}
	openai := services["openai"]
	if openai["delay_ms"] != 29 {
		t.Fatalf("expected service delay_ms=29, got %v", openai["delay_ms"])
	}
	qual := openai["qualification"].(map[string]any)
	if qual["sampled_at"] != int64(1_700_000_500) {
		t.Fatalf("expected qualification.sampled_at=1700000500, got %v", qual["sampled_at"])
	}
	results := qual["results"].([]map[string]any)
	if len(results) == 0 || results[0]["kind"] != "http" {
		t.Fatalf("expected ServiceProbeResult to include kind='http', got %+v", results)
	}
}
