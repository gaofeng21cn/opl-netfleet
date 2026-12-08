package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/evidence"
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
		ID: "overseas", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速",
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
				ID: "overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select",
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
	if gotProto, ok := cfg["safety"].(map[string]any)["exclude_protocols"].([]string); !ok || len(gotProto) != 0 {
		t.Fatalf("unset exclude_protocols did not project as empty slice: %+v", cfg["safety"])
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
	tailscaleNext, _, err := srv.MergeConfigMutation(json.RawMessage(`{"safety":{"tailscale_bypass":false,"exclude_protocols":["Hysteria2"," vmess ","hysteria2"]}}`))
	if err != nil || tailscaleNext.Main.TailscaleBypassEnabled() {
		t.Fatalf("Tailscale bypass mutation failed: policy=%+v err=%v", tailscaleNext.Main, err)
	}
	if strings.Join(tailscaleNext.Main.ExcludeProtocols, ",") != "hysteria2,vmess" {
		t.Fatalf("exclude_protocols mutation failed: got %v", tailscaleNext.Main.ExcludeProtocols)
	}
	diffs := DiffPolicies(p, tailscaleNext, &base)
	foundTailscaleDiff := false
	foundExcludeProtoDiff := false
	for _, change := range diffs {
		if change["scope"] == "safety" && change["field"] == "tailscale_bypass" && change["after"] == false {
			foundTailscaleDiff = true
		}
		if change["scope"] == "safety" && change["field"] == "exclude_protocols" {
			foundExcludeProtoDiff = true
		}
	}
	if !foundTailscaleDiff {
		t.Fatalf("Tailscale bypass mutation is missing its safety diff: %+v", diffs)
	}
	if !foundExcludeProtoDiff {
		t.Fatalf("exclude_protocols mutation is missing its safety diff: %+v", diffs)
	}
	clearedProtoNext, _, err := srv.MergeConfigMutation(json.RawMessage(`{"safety":{"exclude_protocols":[]}}`))
	if err != nil || len(clearedProtoNext.Main.ExcludeProtocols) != 0 {
		t.Fatalf("clearing exclude_protocols failed: got %v err=%v", clearedProtoNext.Main.ExcludeProtocols, err)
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
	if claude := byID["ai-claude"]; claude["label"] != "ai-claude" || claude["default_enabled"] != false || claude["default_mode"] != "required" {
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
			ID: "ru-openai", EgressID: "openai", Name: "OpenAI", SelectedGroup: "OpenAI",
			SelectedLeaf: "[p1] Taiwan 01", ProviderID: "p1", RegionID: "tw", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 29, Qualification: prober.Passed,
		},
		{
			ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", SelectedGroup: "海外加速",
			DataPath: "fallback", State: "fallback_degraded", FallbackRouteUnitID: "ru-overseas", Qualification: prober.Unknown,
		},
		{
			ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速",
			SelectedLeaf: "[p1] Japan 01", ProviderID: "p1", RegionID: "jp", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 45, Qualification: prober.Passed,
		},
		{
			ID: "ru-disney", EgressID: "disney", Name: "Disney+", SelectedGroup: "Disney+",
			SelectedLeaf: "[p1] Japan 01", ProviderID: "p1", RegionID: "jp", Role: "primary",
			DataPath: "preferred", State: "normal", DelayMS: 45, Qualification: prober.Passed,
		},
	})

	p := samplePolicy()
	ov := "overseas"
	p.Regions["tw"] = policy.Region{DisplayName: "台湾", Mode: "automatic"}
	p.Egresses["gemini"] = policy.Egress{DisplayName: "Gemini", DisplayOrder: 20, Enabled: true, Mode: "automatic", FallbackEgress: &ov}
	p.Egresses["openai"] = policy.Egress{DisplayName: "OpenAI", DisplayOrder: 25, Enabled: true, Mode: "automatic", FallbackEgress: &ov}
	p.Egresses["claude"] = policy.Egress{DisplayName: "Claude", DisplayOrder: 30, Enabled: false, Mode: "automatic", FallbackEgress: &ov}
	p.Egresses["disney"] = policy.Egress{DisplayName: "Disney+", DisplayOrder: 50, Enabled: true, Mode: "automatic", FallbackEgress: &ov}
	base.Services = append(base.Services, policy.Service{ID: "claude", DisplayName: "Claude", BusinessGroup: "special", DefaultEgress: "claude"})
	base.Services = append(base.Services, policy.Service{ID: "gemini", DisplayName: "Gemini", BusinessGroup: "special", DefaultEgress: "gemini"})
	base.Services = append(base.Services, policy.Service{ID: "openai", DisplayName: "OpenAI", BusinessGroup: "special", DefaultEgress: "openai"})
	base.Services = append(base.Services, policy.Service{ID: "disney-plus", DisplayName: "Disney+", BusinessGroup: "special", DefaultEgress: "disney"})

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
				{ID: "ru-overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select", ServiceIDs: []string{"web"}},
				{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini", Kind: "select", RequiredProbeIDs: []string{"ai-gemini"}, ServiceIDs: []string{"gemini"}, FallbackRouteUnitID: "ru-overseas"},
				{ID: "ru-openai", EgressID: "openai", Name: "OpenAI", Group: "OpenAI", Kind: "select", RequiredProbeIDs: []string{"ai-openai"}, ServiceIDs: []string{"openai"}, FallbackRouteUnitID: "ru-overseas"},
				{ID: "ru-disney", EgressID: "disney", Name: "Disney+", Group: "Disney+", Kind: "select", RequiredProbeIDs: []string{"disney-region"}, ServiceIDs: []string{"disney-plus"}, FallbackRouteUnitID: "ru-overseas"},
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
	if egresses["openai"]["default_route_unit_id"] != "ru-openai" {
		t.Fatalf("expected OpenAI egress 1:1 unit ru-openai, got %v", egresses["openai"]["default_route_unit_id"])
	}
	if opQual, ok := egresses["openai"]["qualification"].(map[string]any); !ok || opQual["state"] != "passed" {
		t.Fatalf("expected egress qualification on openai, got %+v", egresses["openai"]["qualification"])
	}
	if clQual, ok := egresses["claude"]["qualification"].(map[string]any); !ok || clQual["state"] != "not_required" {
		t.Fatalf("expected dormant qualification on disabled claude egress, got %+v", egresses["claude"]["qualification"])
	}
	if egresses["disney"]["default_route_unit_id"] != "ru-disney" || egresses["disney"]["selected_leaf"] != "Japan 01" {
		t.Fatalf("expected disney to select 1:1 unit ru-disney, got %+v", egresses["disney"])
	}

	services := map[string]map[string]any{}
	for _, svc := range status["services"].([]map[string]any) {
		services[svc["id"].(string)] = svc
	}
	gemini := services["gemini"]
	if gemini["selected_egress_id"] != "overseas" || gemini["selected_leaf"] != "Japan 01" || gemini["delay_ms"] != 45 {
		t.Fatalf("expected fallback service gemini to inherit overseas live path, got %+v", gemini)
	}
	claude := services["claude"]
	if claude["folded_to_egress_id"] != "overseas" || claude["selected_leaf"] != "Japan 01" || claude["qualification"].(map[string]any)["state"] != "not_required" {
		t.Fatalf("expected disabled claude service folded to overseas with dormant probe, got %+v", claude)
	}
	openai := services["openai"]
	if openai["delay_ms"] != 29 || openai["folded_to_egress_id"] != nil {
		t.Fatalf("expected service delay_ms=29 and folded_to_egress_id=nil, got %+v", openai)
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

func TestStabilityAndMonthlyReviewProjection(t *testing.T) {
	dir := t.TempDir()
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	subs := subscriptions.NewManager(filepath.Join(dir, "subs"))
	_ = subs.Upsert(subscriptions.Source{ID: "p1", Section: "p1", Name: "Airport A", URL: "https://secret.example/token", Enabled: true, NodeCount: 2})

	now := time.Now()
	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "u1", ProviderID: "p1", RegionID: "jp", Role: "primary"}, State: prober.Available, DelayMS: 45, At: now})
	health.Put(prober.Sample{Node: prober.Node{UID: "u2", ProviderID: "p1", RegionID: "jp", Role: "primary"}, State: prober.Available, DelayMS: 30, At: now})
	health.ObservePassiveLogFailure("u2", now.Add(-15*time.Second))
	health.ObservePassiveLogFailure("u2", now)

	ledger := evidence.NewLedger("")
	man := &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "u1", ProviderID: "p1", Name: "jp-01", RegionID: "jp", Role: "primary"},
			{UID: "u2", ProviderID: "p1", Name: "jp-02", RegionID: "jp", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{{ID: "overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select"}},
	}
	RecordRoundEvidence(health, ledger, man, []reconciler.RouteState{{
		ID: "overseas", EgressID: "overseas", SelectedLeaf: "[p1] jp-01",
		ProviderID: "p1", RegionID: "jp", Role: "primary", DataPath: "preferred", State: "normal", DelayMS: 45,
	}}, now)
	ledger.ObserveActiveTick([]string{"p1"}, []string{"jp"}, 3600, now)

	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(dir, "recovery.json"))
	defer rec.Close()
	_ = rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "overseas", EgressID: "overseas", SelectedGroup: "海外加速", SelectedLeaf: "[p1] jp-01",
		ProviderID: "p1", RegionID: "jp", Role: "primary", DataPath: "preferred", State: "normal", DelayMS: 45,
	}})

	srv, err := NewServer(Options{
		StateDir: dir, Reconciler: rec, Subscriptions: subs, BaseBundle: &base, Health: health, Ledger: ledger, Manifest: man,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := samplePolicy()
	rev, _ := p.Revision()
	srv.SetPolicyState(p, rev)

	status := srv.BuildStatusSnapshot(ProjectionOptions{})
	rawJSON, _ := json.Marshal(status)
	if strings.Contains(string(rawJSON), "secret.example") {
		t.Fatal("status projection must never leak subscription URLs or tokens")
	}
	regs := status["regions"].([]map[string]any)
	regStab := regs[0]["stability"].(map[string]any)
	if regStab["best_effective_delay_ms"] != 45 || regStab["healthy_node_count"] != 1 || regStab["degraded_node_count"] != 1 {
		t.Fatalf("unexpected region stability projection (must pick healthy 45ms over degraded 30ms): %+v", regStab)
	}
	nodes := regStab["nodes"].([]stabilityNodeView)
	if len(nodes) != 2 || nodes[0].UID != "u1" || !nodes[1].Degraded {
		t.Fatalf("expected active healthy node first and degraded u2 second, got %+v", nodes)
	}
	provs := status["providers"].([]map[string]any)
	provStab := provs[0]["stability"].(map[string]any)
	if provStab["ledger_30d"] == nil || len(provStab["timeline_2h"].([]prober.TimelineSlot)) != 24 {
		t.Fatalf("expected provider ledger_30d and 24-slot timeline_2h, got %+v", provStab)
	}
	review, ok := status["monthly_review"].(evidence.MonthlyReview)
	if !ok || review.ObservedDays != 1 || len(review.Providers) == 0 {
		t.Fatalf("expected monthly_review projection populated, got %+v", status["monthly_review"])
	}
}

func TestExhaustedProviderProjectsNeutralStateWithoutPollutingRegions(t *testing.T) {
	dir := t.TempDir()
	base, err := policy.LoadBaseV2(filepath.Join("..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	total := int64(100 * 1024 * 1024)
	subs := subscriptions.NewManager(filepath.Join(dir, "subs"))
	_ = subs.Upsert(subscriptions.Source{
		ID: "p1", Section: "p1", Name: "Healthy Airport", Enabled: true, NodeCount: 1,
		Quota: subscriptions.Quota{State: "available"},
	})
	_ = subs.Upsert(subscriptions.Source{
		ID: "doggo", Section: "doggo", Name: "狗狗加速", Enabled: true, NodeCount: 4,
		Quota: subscriptions.Quota{State: "exhausted", RemainingBytes: &zero, TotalBytes: &total},
	})

	now := time.Now()
	health := prober.NewHealthTable()
	health.Put(prober.Sample{Node: prober.Node{UID: "u1", ProviderID: "p1", RegionID: "jp", Role: "primary"}, State: prober.Available, DelayMS: 38, At: now})
	health.RecordTimelineSample("provider", "doggo", prober.TimelineSlot{BucketUnix: (now.Unix() / 300) * 300, State: "down", TotalNodes: 4})
	ledger := evidence.NewLedger("")
	ledger.ObserveRound(map[string]evidence.RoundEntitySnap{
		"doggo": {AvailableNodes: 0, TotalNodes: 4},
	}, nil, now)

	man := &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "u1", ProviderID: "p1", Name: "jp-01", RegionID: "jp", Role: "primary"},
			{UID: "d1", ProviderID: "doggo", Name: "jp-dog1", RegionID: "jp", Role: "reserve"},
			{UID: "d2", ProviderID: "doggo", Name: "jp-dog2", RegionID: "jp", Role: "reserve"},
			{UID: "d3", ProviderID: "doggo", Name: "jp-dog3", RegionID: "jp", Role: "reserve"},
			{UID: "d4", ProviderID: "doggo", Name: "de-dog1", RegionID: "de", Role: "reserve"},
		},
		RouteUnits: []compiler.RouteUnit{{ID: "overseas", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "select"}},
	}

	p := samplePolicy()
	p.Providers["doggo"] = policy.Provider{Section: "doggo", Enabled: true, Role: "reserve", Billing: "subscription"}
	p.Regions["de"] = policy.Region{DisplayName: "德国", Mode: "automatic"}

	srv, err := NewServer(Options{
		StateDir: dir, Subscriptions: subs, BaseBundle: &base, Health: health, Ledger: ledger, Manifest: man,
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := p.Revision()
	srv.SetPolicyState(p, rev)

	active := true
	status := srv.BuildStatusSnapshot(ProjectionOptions{Active: &active})
	provs := map[string]map[string]any{}
	for _, pr := range status["providers"].([]map[string]any) {
		provs[pr["id"].(string)] = pr
	}
	doggoStab := provs["doggo"]["stability"].(map[string]any)
	if doggoStab["state"] != "exhausted" {
		t.Fatalf("expected doggo stability.state == 'exhausted', got %v", doggoStab["state"])
	}
	doggoLedger := doggoStab["ledger_30d"].(evidence.ReputationSummary)
	if doggoLedger.Grade == "poor" || doggoLedger.GradeLabel != "流量已耗尽" {
		t.Fatalf("expected doggo ledger_30d self-healed to 流量已耗尽, got %+v", doggoLedger)
	}

	regs := map[string]map[string]any{}
	for _, rg := range status["regions"].([]map[string]any) {
		regs[rg["id"].(string)] = rg
	}
	jpStab := regs["jp"]["stability"].(map[string]any)
	if jpStab["state"] != "healthy" {
		t.Fatalf("expected shared region jp to stay healthy despite 3 exhausted doggo nodes, got %v", jpStab["state"])
	}
	deStab := regs["de"]["stability"].(map[string]any)
	if deStab["state"] != "exhausted" {
		t.Fatalf("expected exhausted-only region de to project 'exhausted' instead of 'down', got %v", deStab["state"])
	}
}

func TestNormalizeDecisionEventAndActionCapabilities(t *testing.T) {
	dir := t.TempDir()
	subs := subscriptions.NewManager(filepath.Join(dir, "subs"))
	_ = subs.Upsert(subscriptions.Source{ID: "kuromis", Section: "kuromis", Name: "Kuromis", Enabled: true})
	srv, err := NewServer(Options{StateDir: dir, Subscriptions: subs})
	if err != nil {
		t.Fatal(err)
	}
	p := samplePolicy()
	p.Automation.Enabled = true
	eg := p.Egresses["overseas"]
	eg.ManualRegion = "jp"
	eg.Mode = "manual"
	p.Egresses["overseas"] = eg
	rev, _ := p.Revision()
	srv.SetPolicyState(p, rev)

	srv.EmitEvent("egress.failover", "活动节点实测吞吐受限，已触发高速节点重选", map[string]any{
		"egress_id": "overseas",
		"leaf":      "[kuromis] 新加坡 01",
		"trigger":   "bandwidth_choke",
	})
	srv.EmitEvent("egress.selected", "overseas", map[string]any{"region": "jp"})

	evSnap := srv.EventsPayload(nil)
	if len(evSnap.Events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(evSnap.Events))
	}
	ev0 := evSnap.Events[0]
	if ev0.EgressID != "overseas" || ev0.ProviderID != "kuromis" || ev0.Leaf != "新加坡 01" || ev0.Initiator != "supervisor" || ev0.OK == nil || !*ev0.OK {
		t.Fatalf("unexpected normalized failover event: %+v", ev0)
	}
	ev1 := evSnap.Events[1]
	if ev1.EgressID != "overseas" || ev1.RegionID != "jp" || ev1.Reason != "手动指定出口地区" || ev1.Initiator != "manual" {
		t.Fatalf("unexpected normalized selected event: %+v", ev1)
	}

	active := true
	st := srv.BuildStatusSnapshot(ProjectionOptions{Active: &active})
	actions := st["actions"].(map[string]any)
	if actions["can_select_auto"] != true || actions["can_refresh"] != true || actions["can_disable"] != true || actions["can_enable"] != false {
		t.Fatalf("unexpected action capability flags: %+v", actions)
	}
	sel := st["selection"].(map[string]any)
	if sel["automation_paused"] != true || !reflect.DeepEqual(sel["paused_egress_ids"], []string{"overseas"}) {
		t.Fatalf("unexpected selection pause projection: %+v", sel)
	}
	sup := st["runtime"].(map[string]any)["supervisor"].(map[string]any)
	if sup["running"] != true {
		t.Fatalf("expected default runtime.supervisor.running == true, got %+v", sup)
	}
}
