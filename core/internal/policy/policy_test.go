package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validPolicy() PolicyDocumentV3 {
	return PolicyDocumentV3{SchemaVersion: 3, Main: Main{Target: "test", Enabled: true}, PolicySource: PolicySource{Kind: "bundle", Ref: "bundle:base-v2"}, RecoveryProfile: RecoveryProfile{Ref: "profile:recovery"}, Providers: map[string]Provider{"p": {Section: "p", Enabled: true, Role: "primary", Billing: "subscription"}}, Regions: map[string]Region{"jp": {DisplayName: "日本", Mode: "automatic"}}, ProviderRegions: map[string][]ProviderRegion{"p": {{Region: "jp", Filter: "JP"}}}, Egresses: map[string]Egress{"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"}}}
}

func TestValidationAndRevisionStore(t *testing.T) {
	p := validPolicy()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	store := NewStore(path)
	rev, err := store.Write(p, "")
	if err != nil {
		t.Fatal(err)
	}
	if mode := func() os.FileMode { st, _ := os.Stat(path); return st.Mode().Perm() }(); mode != 0o600 {
		t.Fatalf("mode=%o", mode)
	}
	p.Extra = map[string]json.RawMessage{"future": json.RawMessage(`{"enabled":true}`)}
	if _, err := store.Write(p, rev); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Write(p, rev); err == nil || !strings.Contains(err.Error(), "revision conflict") {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestCIDRAndFallbackValidation(t *testing.T) {
	p := validPolicy()
	p.RoutingRules = []RoutingRule{{Kind: "ip_cidr", Value: "10.0.0.1/24"}}
	if err := p.Validate(); err == nil {
		t.Fatal("host bits accepted")
	}
	p.RoutingRules = []RoutingRule{{Kind: "ip_cidr", Value: "10.0.0.0/24"}, {Kind: "ip_cidr", Value: "10.0.0.0/24"}}
	if err := p.Validate(); err == nil {
		t.Fatal("duplicate cidr accepted")
	}
	x := "other"
	p.Egresses["overseas"] = Egress{DisplayName: "海外", Enabled: true, Mode: "automatic", FallbackEgress: &x}
	p.Egresses["other"] = Egress{DisplayName: "其他", Enabled: true, Mode: "automatic", FallbackEgress: func() *string { v := "overseas"; return &v }()}
	if err := p.Validate(); err == nil {
		t.Fatal("cycle accepted")
	}
}

func TestDisabledEgressReferencesRemainValidButUnknownIDsDoNot(t *testing.T) {
	p := validPolicy()
	fallback := "overseas"
	p.Egresses["netflix"] = Egress{DisplayName: "Netflix", Enabled: false, Mode: "automatic", FallbackEgress: &fallback}
	p.ServiceOverrides = map[string]ServiceOverride{"netflix": {Egress: "netflix"}}
	p.RoutingRules = []RoutingRule{{Kind: "domain_suffix", Value: "example.com", Egress: "netflix"}}
	if err := p.Validate(); err != nil {
		t.Fatalf("disabled egress references should remain valid: %v", err)
	}
	p.ServiceOverrides["netflix"] = ServiceOverride{Egress: "missing"}
	if err := p.Validate(); err == nil {
		t.Fatal("unknown service override egress was accepted")
	}
	p.ServiceOverrides = nil
	p.RoutingRules[0].Egress = "missing"
	if err := p.Validate(); err == nil {
		t.Fatal("unknown routing rule egress was accepted")
	}
}

func TestMainTailscaleBypassDefaultsEnabledAndRoundTrips(t *testing.T) {
	p := validPolicy()
	if !p.Main.TailscaleBypassEnabled() {
		t.Fatal("unset Tailscale bypass must default to enabled")
	}
	disabled := false
	p.Main.TailscaleBypass = &disabled
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored PolicyDocumentV3
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Main.TailscaleBypassEnabled() {
		t.Fatal("explicit disabled Tailscale bypass was lost on round trip")
	}
}

func TestMigrateV2ToV3PreservesHomeCapabilitiesRulesAndProbes(t *testing.T) {
	base, err := LoadBaseV2(filepath.Join("..", "..", "..", "openwrt", "files", "etc", "opl-netfleet", "policy-sources", "base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	v2Raw := []byte(`{
		"schema_version": 2,
		"main": {"target": "edge", "enabled": true},
		"policy_source": {"kind": "bundle", "ref": "bundle:base-v1"},
		"recovery_profile": {"ref": "subscription:alpha"},
		"providers": {
			"alpha": {"section": "alpha", "enabled": true, "role": "primary", "billing": "buyout"},
			"beta": {"section": "beta", "enabled": true, "role": "primary", "billing": "subscription", "quota": {"available_field": "avaliable", "total_field": "total", "used_field": "used"}}
		},
		"regions": {
			"hong_kong": {"display_name": "香港", "display_order": 10, "flag": "🇭🇰", "mode": "automatic"},
			"singapore": {"display_name": "新加坡", "display_order": 30, "flag": "🇸🇬", "mode": "automatic"}
		},
		"provider_regions": {
			"alpha": [{"region": "hong_kong", "filter": "香港"}, {"region": "singapore", "filter": "新加坡"}],
			"beta": [{"region": "hong_kong", "filter": "香港"}, {"region": "singapore", "filter": "新加坡"}]
		},
		"capabilities": {
			"standard": {"display_name": "海外加速", "display_order": 10, "enabled": true, "mode": "automatic", "allowed_regions": null, "excluded_regions": null, "scope": {}},
			"ai-compatible": {"display_name": "AI 出口", "display_order": 20, "enabled": true, "mode": "automatic", "excluded_regions": ["hong_kong"], "scope": {}},
			"streaming": {"display_name": "流媒体", "display_order": 30, "enabled": true, "mode": "automatic", "scope": {}}
		},
		"routing_rules": [
			{"kind": "domain_suffix", "value": "example.com", "capability": "standard"},
			{"kind": "domain_suffix", "value": "minimax.io", "capability": "ai-compatible"}
		],
		"service_probes": [
			{"id": "custom-probe", "label": "Custom Gateway", "capability": "standard", "mode": "advisory", "enabled": true, "kind": "http", "method": "GET", "url": "https://probe.example/health", "expected_status": 200, "timeout_ms": 5000},
			{"id": "gmail-imap", "label": "Gmail IMAP", "capability": "standard", "mode": "required", "enabled": true, "kind": "tls", "host": "imap.gmail.com", "port": 993, "verify_cert": true, "timeout_ms": 5000},
			{"id": "ai-gemini", "label": "Gemini API", "capability": "ai-compatible", "mode": "required", "enabled": true, "kind": "http", "url": "https://generativelanguage.googleapis.com/v1beta/models?key=test", "method": "GET", "expected_status": 400, "expected_body_contains": "API_KEY_INVALID", "timeout_ms": 5000},
			{"id": "disney-region", "label": "Disney+", "capability": "streaming", "kind": "disney_region", "mode": "required", "enabled": true, "timeout_ms": 6500}
		],
		"automation": {"enabled": true, "poll_interval_seconds": 15, "selection_interval_seconds": 1800, "subscription_refresh_enabled": true, "subscription_refresh_interval_seconds": 86400},
		"selection": {"leaf_switch_margin_ms": 0, "region_switch_margin_ms": 150}
	}`)
	migrated, err := MigrateV2ToV3(v2Raw, base)
	if err != nil {
		t.Fatalf("MigrateV2ToV3 failed: %v", err)
	}
	if migrated.SchemaVersion != 3 || migrated.PolicySource.Ref != "bundle:base-v2" {
		t.Fatalf("unexpected header: %+v", migrated.PolicySource)
	}
	ai, ok := migrated.Egresses["ai"]
	if !ok || ai.FallbackEgress == nil || *ai.FallbackEgress != "overseas" {
		t.Fatalf("expected ai fallback to overseas, got %+v", ai)
	}
	if ai.Scope == nil || ai.Scope.Regions == nil || len(ai.Scope.Regions.Exclude) != 1 || ai.Scope.Regions.Exclude[0] != "hong_kong" {
		t.Fatalf("expected hong_kong exclusion on ai, got %+v", ai.Scope)
	}
	if len(migrated.RoutingRules) != 2 || migrated.RoutingRules[0].Egress != "overseas" || migrated.RoutingRules[1].Egress != "ai" {
		t.Fatalf("unexpected migrated routing rules: %+v", migrated.RoutingRules)
	}
	if len(migrated.ServiceProbes) != 4 || migrated.ServiceProbes[0].Service != "overseas-default" || migrated.ServiceProbes[1].Service != "gmail" || migrated.ServiceProbes[2].Service != "gemini" || migrated.ServiceProbes[3].Service != "disney-plus" {
		t.Fatalf("unexpected migrated service probes: %+v", migrated.ServiceProbes)
	}
	if migrated.Providers["beta"].Quota == nil || len(migrated.Providers["beta"].Quota.Extra) == 0 {
		t.Fatalf("expected provider quota extra fields preserved, got %+v", migrated.Providers["beta"].Quota)
	}
}

func TestSynthesizePolicyExcludesRestrictedAIRegionsSafely(t *testing.T) {
	doc, recognized, err := SynthesizePolicy("edge", "", []DiscoverInput{{
		ID:        "p1",
		Section:   "p1",
		Role:      "primary",
		NodeNames: []string{"HK-01", "MO-01", "RU-01", "JP-01"},
	}}, nil, nil)
	if err != nil || !recognized {
		t.Fatalf("SynthesizePolicy failed: recognized=%v err=%v", recognized, err)
	}
	for _, eid := range []string{"gemini", "openai", "claude"} {
		eg := doc.Egresses[eid]
		if eg.Scope == nil || eg.Scope.Regions == nil {
			t.Fatalf("expected %s region exclusions, got %+v", eid, eg)
		}
		want := strings.Join(eg.Scope.Regions.Exclude, ",")
		if want != "hong_kong,macau,russia" {
			t.Fatalf("expected hong_kong,macau,russia excluded on %s egress, got %q", eid, want)
		}
	}
	if !doc.Egresses["overseas"].Enabled || !doc.Egresses["gemini"].Enabled || !doc.Egresses["openai"].Enabled || !doc.Egresses["gmail"].Enabled || !doc.Egresses["disney"].Enabled {
		t.Fatalf("expected default active egresses enabled, got %+v", doc.Egresses)
	}
	if doc.Egresses["claude"].Enabled || doc.Egresses["netflix"].Enabled {
		t.Fatalf("expected claude and netflix disabled by default, got %+v", doc.Egresses)
	}
}

func TestSSHServiceProbeValidation(t *testing.T) {
	p := validPolicy()
	p.ServiceProbes = []ServiceProbe{{
		ID: "ssh-gateway", Label: "SSH Gateway", Service: "overseas-default", Mode: "required", Kind: "ssh", Host: "ssh.example.invalid", Port: 22, TimeoutMS: 5000,
	}}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid ssh probe rejected: %v", err)
	}

	pMissingHost := validPolicy()
	pMissingHost.ServiceProbes = []ServiceProbe{{
		ID: "ssh-bad-host", Service: "overseas-default", Mode: "required", Kind: "ssh", Port: 22,
	}}
	if err := pMissingHost.Validate(); err == nil {
		t.Fatal("ssh probe without host should be rejected")
	}

	pBadPort := validPolicy()
	pBadPort.ServiceProbes = []ServiceProbe{{
		ID: "ssh-bad-port", Service: "overseas-default", Mode: "required", Kind: "ssh", Host: "ssh.example.invalid", Port: 70000,
	}}
	if err := pBadPort.Validate(); err == nil {
		t.Fatal("ssh probe with invalid port should be rejected")
	}
}

func TestMainExcludeProtocolsValidationAndNormalization(t *testing.T) {
	if got := NormalizeProtocolList([]string{" Hysteria2 ", "vmess", "hysteria2", "", "AnyTLS"}); strings.Join(got, ",") != "anytls,hysteria2,vmess" {
		t.Fatalf("NormalizeProtocolList = %v", got)
	}
	if got := NormalizeProtocolList([]string{"", "   "}); got != nil {
		t.Fatalf("NormalizeProtocolList blank = %v, want nil", got)
	}

	p := validPolicy()
	p.Main.ExcludeProtocols = []string{"Hysteria2", "vmess"}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid exclude_protocols rejected: %v", err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored PolicyDocumentV3
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if got := NormalizeProtocolList(restored.Main.ExcludeProtocols); strings.Join(got, ",") != "hysteria2,vmess" {
		t.Fatalf("restored exclude_protocols = %v", got)
	}

	for _, bad := range [][]string{{""}, {"bad proto!"}} {
		invalid := validPolicy()
		invalid.Main.ExcludeProtocols = bad
		if err := invalid.Validate(); err == nil {
			t.Fatalf("expected invalid exclude_protocols %v to be rejected", bad)
		}
	}
}

func TestSynthesizePolicyInfersBuyoutBillingWithoutForcingReserveRole(t *testing.T) {
	totalSub := int64(1000 << 30)
	remSub := int64(503 << 30)
	expSub := "2027-03-12T16:00:00Z"
	resetDay := 13

	totalPack := int64(10 << 40)
	remPack := int64(8 << 40)

	doc, recognized, err := SynthesizePolicy("openwrt", "", []DiscoverInput{
		{
			ID: "kuromis", Section: "kuromis",
			Quota:     &Quota{TotalBytes: &totalSub, RemainingBytes: &remSub, ExpiresAt: &expSub, ResetDay: &resetDay},
			NodeNames: []string{"🇸🇬 Singapore 01", "🇹🇼 Taiwan 01"},
		},
		{
			ID: "mojie", Section: "mojie",
			Quota:     &Quota{TotalBytes: &totalPack, RemainingBytes: &remPack},
			NodeNames: []string{"🇸🇬新加坡①", "🇯🇵日本①"},
		},
	}, nil, nil)
	if err != nil || !recognized {
		t.Fatalf("SynthesizePolicy mixed failed: recognized=%v err=%v", recognized, err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("synthesized policy failed Validate: %v", err)
	}
	if got := doc.Providers["kuromis"]; got.Role != "primary" || got.Billing != "subscription" {
		t.Fatalf("expected kuromis primary+subscription, got %+v", got)
	}
	if got := doc.Providers["mojie"]; got.Role != "primary" || got.Billing != "buyout" {
		t.Fatalf("expected non-expiring pack mojie to keep primary role with buyout billing, got %+v", got)
	}
}
