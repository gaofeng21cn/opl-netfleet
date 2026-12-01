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
