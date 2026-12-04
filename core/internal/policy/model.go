package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"

	"github.com/dlclark/regexp2"
)

var validProtocolRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// PolicyDocumentV3 is the persisted schema_version 3 policy. Extra keeps
// fields introduced by newer writers round-trippable for older netfleetd.
type PolicyDocumentV3 struct {
	SchemaVersion    int                         `json:"schema_version"`
	Main             Main                        `json:"main"`
	PolicySource     PolicySource                `json:"policy_source"`
	RecoveryProfile  RecoveryProfile             `json:"recovery_profile"`
	Providers        map[string]Provider         `json:"providers"`
	Regions          map[string]Region           `json:"regions"`
	ProviderRegions  map[string][]ProviderRegion `json:"provider_regions"`
	Egresses         map[string]Egress           `json:"egresses"`
	ServiceOverrides map[string]ServiceOverride  `json:"service_overrides,omitempty"`
	CustomServices   []CustomService             `json:"custom_services,omitempty"`
	LegacyBindings   map[string]LegacyBinding    `json:"legacy_bindings,omitempty"`
	RoutingRules     []RoutingRule               `json:"routing_rules,omitempty"`
	Selection        Selection                   `json:"selection,omitempty"`
	Automation       Automation                  `json:"automation,omitempty"`
	Checks           map[string]any              `json:"checks,omitempty"`
	Evidence         map[string]any              `json:"evidence,omitempty"`
	FailOpen         map[string]any              `json:"fail_open,omitempty"`
	ServiceProbes    []ServiceProbe              `json:"service_probes,omitempty"`
	Extra            map[string]json.RawMessage  `json:"-"`
}

// Policy is kept as a short, convenient alias for callers.
type Policy = PolicyDocumentV3

type Main struct {
	Target           string   `json:"target"`
	Enabled          bool     `json:"enabled"`
	BlockProxyQUIC   bool     `json:"block_proxy_quic,omitempty"`
	TailscaleBypass  *bool    `json:"tailscale_bypass,omitempty"`
	DirectCDNOpt     *bool    `json:"direct_cdn_opt,omitempty"`
	ExcludeProtocols []string `json:"exclude_protocols,omitempty"`
}

func (m Main) TailscaleBypassEnabled() bool { return m.TailscaleBypass == nil || *m.TailscaleBypass }
func (m Main) DirectCDNOptEnabled() bool    { return m.DirectCDNOpt == nil || *m.DirectCDNOpt }

// NormalizeProtocolList lowercases, trims, deduplicates, and sorts protocol names for canonical comparison.
func NormalizeProtocolList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

type PolicySource struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}
type RecoveryProfile struct {
	Ref string `json:"ref"`
}
type Provider struct {
	Section string                     `json:"section"`
	Enabled bool                       `json:"enabled"`
	Role    string                     `json:"role"`
	Billing string                     `json:"billing"`
	Quota   *Quota                     `json:"quota,omitempty"`
	Extra   map[string]json.RawMessage `json:"-"`
}
type Quota struct {
	State          string                     `json:"state,omitempty"`
	RemainingBytes *int64                     `json:"remaining_bytes,omitempty"`
	TotalBytes     *int64                     `json:"total_bytes,omitempty"`
	ExpiresAt      *string                    `json:"expires_at,omitempty"`
	ResetDay       *int                       `json:"reset_day,omitempty"`
	ResetDaySource *string                    `json:"reset_day_source,omitempty"`
	Extra          map[string]json.RawMessage `json:"-"`
}
type Region struct {
	Flag         *string                    `json:"flag,omitempty"`
	DisplayName  string                     `json:"display_name"`
	Mode         string                     `json:"mode"`
	DisplayOrder int                        `json:"display_order,omitempty"`
	Extra        map[string]json.RawMessage `json:"-"`
}
type ProviderRegion struct {
	Region string                     `json:"region"`
	Filter string                     `json:"filter"`
	Extra  map[string]json.RawMessage `json:"-"`
}
type ScopeFilter struct {
	Allow      []string                   `json:"allow,omitempty"`
	Exclude    []string                   `json:"exclude,omitempty"`
	ManualOnly []string                   `json:"manual_only,omitempty"`
	Extra      map[string]json.RawMessage `json:"-"`
}
type Scope struct {
	Regions   *ScopeFilter               `json:"regions,omitempty"`
	Providers *ScopeFilter               `json:"providers,omitempty"`
	Nodes     map[string]ScopeFilter     `json:"nodes,omitempty"`
	Extra     map[string]json.RawMessage `json:"-"`
}
type Egress struct {
	DisplayName          string  `json:"display_name"`
	DisplayOrder         int     `json:"display_order,omitempty"`
	Enabled              bool    `json:"enabled"`
	Mode                 string  `json:"mode"`
	FallbackEgress       *string `json:"fallback_egress,omitempty"`
	RegionSwitchMarginMS int     `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS   int     `json:"leaf_switch_margin_ms,omitempty"`
	StrictIsolation      bool    `json:"strict_isolation,omitempty"`
	Scope                *Scope  `json:"scope,omitempty"`
	// ManualRegion is accepted by the v3 runtime contract although older JSON
	// schemas omitted it. It is intentionally preserved as an optional field.
	ManualRegion string                     `json:"manual_region,omitempty"`
	Temporary    bool                       `json:"temporary,omitempty"`
	ExpiresAt    *int64                     `json:"expires_at,omitempty"`
	Extra        map[string]json.RawMessage `json:"-"`
}
type ServiceOverride struct {
	Egress     string                     `json:"egress,omitempty"`
	Target     string                     `json:"target,omitempty"`
	DirectMode string                     `json:"direct_mode,omitempty"`
	BaseTrunk  string                     `json:"base_trunk,omitempty"`
	Temporary  bool                       `json:"temporary,omitempty"`
	ExpiresAt  *int64                     `json:"expires_at,omitempty"`
	ExtraRules []RoutingRule              `json:"extra_rules,omitempty"`
	Extra      map[string]json.RawMessage `json:"-"`
}
type CustomService struct {
	ID          string                     `json:"id"`
	DisplayName string                     `json:"display_name"`
	BaseTrunk   string                     `json:"base_trunk"`
	Rules       []RoutingRule              `json:"rules"`
	Extra       map[string]json.RawMessage `json:"-"`
}
type LegacyBinding struct {
	Egress string                     `json:"egress"`
	Extra  map[string]json.RawMessage `json:"-"`
}
type RoutingRule struct {
	Kind   string                     `json:"kind"`
	Value  string                     `json:"value"`
	Egress string                     `json:"egress,omitempty"`
	Target string                     `json:"target,omitempty"`
	Extra  map[string]json.RawMessage `json:"-"`
}
type Selection struct {
	RegionSwitchMarginMS        int `json:"region_switch_margin_ms,omitempty"`
	LeafSwitchMarginMS          int `json:"leaf_switch_margin_ms,omitempty"`
	MaxProbeCandidatesPerUnit   int `json:"max_probe_candidates_per_unit,omitempty"`
	MaxProbeConcurrency         int `json:"max_probe_concurrency,omitempty"`
	PerProviderProbeConcurrency int `json:"per_provider_probe_concurrency,omitempty"`
	ProbeSlotCount              int `json:"probe_slot_count,omitempty"`
	UnknownGraceRounds          int `json:"unknown_grace_rounds,omitempty"`
}
type Automation struct {
	Enabled                            bool `json:"enabled,omitempty"`
	SelectionIntervalSeconds           int  `json:"selection_interval_seconds,omitempty"`
	SubscriptionRefreshEnabled         bool `json:"subscription_refresh_enabled,omitempty"`
	SubscriptionRefreshIntervalSeconds int  `json:"subscription_refresh_interval_seconds,omitempty"`
	RuleRefreshEnabled                 bool `json:"rule_refresh_enabled,omitempty"`
	RuleRefreshIntervalSeconds         int  `json:"rule_refresh_interval_seconds,omitempty"`
	PollIntervalSeconds                int  `json:"poll_interval_seconds,omitempty"`
	StartupGraceSeconds                int  `json:"startup_grace_seconds,omitempty"`
	RuntimeGraceSeconds                int  `json:"runtime_grace_seconds,omitempty"`
}
type ServiceProbe struct {
	ID                   string                     `json:"id"`
	Label                string                     `json:"label,omitempty"`
	Service              string                     `json:"service"`
	Enabled              *bool                      `json:"enabled,omitempty"`
	Mode                 string                     `json:"mode"`
	Kind                 string                     `json:"kind"`
	TimeoutMS            int                        `json:"timeout_ms,omitempty"`
	URL                  string                     `json:"url,omitempty"`
	Method               string                     `json:"method,omitempty"`
	ExpectedStatus       any                        `json:"expected_status,omitempty"`
	ExpectedBodyContains string                     `json:"expected_body_contains,omitempty"`
	RejectBodyContains   string                     `json:"reject_body_contains,omitempty"`
	Host                 string                     `json:"host,omitempty"`
	Port                 int                        `json:"port,omitempty"`
	SNI                  string                     `json:"sni,omitempty"`
	VerifyCert           *bool                      `json:"verify_cert,omitempty"`
	Extra                map[string]json.RawMessage `json:"-"`
}

type BaseBundle struct {
	BundleVersion  int                       `json:"bundle_version"`
	ID             string                    `json:"id"`
	RuleProviders  map[string]map[string]any `json:"rule-providers"`
	BusinessGroups []BusinessGroup           `json:"business_groups"`
	Services       []Service                 `json:"services"`
}
type BusinessGroup struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	DisplayOrder int    `json:"display_order,omitempty"`
}
type Service struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"display_name"`
	Ecosystem     string   `json:"ecosystem,omitempty"`
	BusinessGroup string   `json:"business_group"`
	DefaultEgress string   `json:"default_egress"`
	DNSDomains    []string `json:"dns_domains,omitempty"`
	DNSRuleSets   []string `json:"dns_rule_sets,omitempty"`
	FakeIPFilter  []string `json:"fake_ip_filter,omitempty"`
	Rules         []string `json:"rules"`
}

// EffectiveServiceTarget resolves the target egress or "direct" for a service,
// cascading parent ecosystem overrides when no explicit per-service override exists.
func (p PolicyDocumentV3) EffectiveServiceTarget(svc Service) string {
	if ov, ok := p.ServiceOverrides[svc.ID]; ok {
		if ov.Target == "direct" {
			return "direct"
		}
		if ov.Egress != "" {
			return ov.Egress
		}
	}
	if svc.Ecosystem != "" && svc.Ecosystem != svc.ID {
		if ecoOv, ok := p.ServiceOverrides[svc.Ecosystem]; ok {
			if ecoOv.Target == "direct" {
				return "direct"
			}
			if ecoOv.Egress != "" {
				return ecoOv.Egress
			}
		}
	}
	return svc.DefaultEgress
}

// EffectiveDirectMode returns "smart", "plain", or "overseas" for a direct ecosystem.
// Turning off Main.DirectCDNOpt forces "plain" across all ecosystems.
func (p PolicyDocumentV3) EffectiveDirectMode(ecosystem string) string {
	if ecosystem != "" {
		if ov, ok := p.ServiceOverrides[ecosystem]; ok {
			if ov.Egress != "" && ov.Egress != "direct" {
				return "overseas"
			}
			if ov.DirectMode == "plain" {
				return "plain"
			}
		}
	}
	if !p.Main.DirectCDNOptEnabled() {
		return "plain"
	}
	return "smart"
}

func (p PolicyDocumentV3) MarshalJSON() ([]byte, error) {
	type alias PolicyDocumentV3
	return marshalWithExtra(alias(p), p.Extra)
}
func (p *PolicyDocumentV3) UnmarshalJSON(b []byte) error {
	type alias PolicyDocumentV3
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	known := map[string]bool{"schema_version": true, "main": true, "policy_source": true, "recovery_profile": true, "providers": true, "regions": true, "provider_regions": true, "egresses": true, "service_overrides": true, "custom_services": true, "legacy_bindings": true, "routing_rules": true, "selection": true, "automation": true, "checks": true, "evidence": true, "fail_open": true, "service_probes": true}
	a.Extra = make(map[string]json.RawMessage)
	for k, v := range raw {
		if !known[k] {
			a.Extra[k] = v
		}
	}
	*p = PolicyDocumentV3(a)
	return nil
}

func marshalWithExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err = json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, v := range extra {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

func (p Provider) MarshalJSON() ([]byte, error) {
	type alias Provider
	return marshalWithExtra(alias(p), p.Extra)
}
func (p *Provider) UnmarshalJSON(b []byte) error {
	type alias Provider
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	a.Extra = unknown(m, "section", "enabled", "role", "billing", "quota")
	*p = Provider(a)
	return nil
}
func (q Quota) MarshalJSON() ([]byte, error) {
	type alias Quota
	return marshalWithExtra(alias(q), q.Extra)
}
func (q *Quota) UnmarshalJSON(b []byte) error {
	type alias Quota
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	a.Extra = unknown(m, "state", "remaining_bytes", "total_bytes", "expires_at", "reset_day", "reset_day_source")
	*q = Quota(a)
	return nil
}
func unknown(m map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	s := map[string]bool{}
	for _, k := range keys {
		s[k] = true
	}
	o := map[string]json.RawMessage{}
	for k, v := range m {
		if !s[k] {
			o[k] = v
		}
	}
	return o
}

func (p PolicyDocumentV3) Revision() (string, error) {
	b, e := json.Marshal(p)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func (p PolicyDocumentV3) CanonicalJSON() ([]byte, error) { return json.Marshal(p) }

func (s ScopeFilter) contains(xs []string, value string) bool {
	for _, x := range xs {
		if x == value {
			return true
		}
	}
	return false
}
func (s ScopeFilter) Allows(value string, manual bool) bool {
	if s.contains(s.Exclude, value) {
		return false
	}
	if len(s.Allow) > 0 && !s.contains(s.Allow, value) {
		return false
	}
	if !manual && s.contains(s.ManualOnly, value) {
		return false
	}
	return true
}

func (p PolicyDocumentV3) Validate() error { return p.ValidateWithServices(nil) }
func (p PolicyDocumentV3) ValidateWithServices(services []Service) error {
	if p.SchemaVersion != 3 {
		return fmt.Errorf("schema_version must be 3")
	}
	if strings.TrimSpace(p.Main.Target) == "" {
		return fmt.Errorf("main.target is required")
	}
	for i, rawProto := range p.Main.ExcludeProtocols {
		proto := strings.ToLower(strings.TrimSpace(rawProto))
		if !validProtocolRe.MatchString(proto) {
			return fmt.Errorf("main.exclude_protocols[%d] %q is invalid", i, rawProto)
		}
	}
	if p.PolicySource.Kind != "bundle" && p.PolicySource.Kind != "profile" {
		return fmt.Errorf("policy_source.kind must be bundle or profile")
	}
	if strings.TrimSpace(p.PolicySource.Ref) == "" || strings.TrimSpace(p.RecoveryProfile.Ref) == "" {
		return fmt.Errorf("policy_source.ref and recovery_profile.ref are required")
	}
	primary, egress := false, false
	for id, v := range p.Providers {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(v.Section) == "" {
			return fmt.Errorf("provider %q section is required", id)
		}
		if v.Role != "primary" && v.Role != "reserve" {
			return fmt.Errorf("provider %q role invalid", id)
		}
		if v.Billing != "subscription" && v.Billing != "buyout" {
			return fmt.Errorf("provider %q billing invalid", id)
		}
		if v.Enabled && v.Role == "primary" {
			primary = true
		}
	}
	if !primary {
		return fmt.Errorf("at least one enabled primary provider is required")
	}
	for id, v := range p.Egresses {
		if strings.TrimSpace(v.DisplayName) == "" {
			return fmt.Errorf("egress %q display_name is required", id)
		}
		if v.Mode != "automatic" && v.Mode != "manual" {
			return fmt.Errorf("egress %q mode invalid", id)
		}
		if v.Enabled {
			egress = true
		}
		if v.FallbackEgress != nil {
			if *v.FallbackEgress == id {
				return fmt.Errorf("egress %q cannot fallback to itself", id)
			}
			if fallback, ok := p.Egresses[*v.FallbackEgress]; !ok || (v.Enabled && !fallback.Enabled) {
				return fmt.Errorf("egress %q fallback_egress %q is unknown", id, *v.FallbackEgress)
			}
		}
		if v.ManualRegion != "" {
			if _, ok := p.Regions[v.ManualRegion]; !ok {
				return fmt.Errorf("egress %q manual_region %q is unknown", id, v.ManualRegion)
			}
			if v.Scope != nil && v.Scope.Regions != nil && !v.Scope.Regions.Allows(v.ManualRegion, true) {
				return fmt.Errorf("egress %q manual_region conflicts with scope", id)
			}
		}
	}
	for id, override := range p.ServiceOverrides {
		if IsGuardrailService(id) {
			return fmt.Errorf("service_overrides.%s cannot override system guardrail", id)
		}
		if override.DirectMode != "" && override.DirectMode != "smart" && override.DirectMode != "plain" {
			return fmt.Errorf("service_overrides.%s invalid direct_mode %q", id, override.DirectMode)
		}
		if override.Egress != "" {
			if override.Target == "direct" || override.DirectMode != "" {
				return fmt.Errorf("service_overrides.%s cannot combine egress with direct target/mode", id)
			}
			if _, ok := p.Egresses[override.Egress]; !ok {
				return fmt.Errorf("service_overrides.%s unknown egress %q", id, override.Egress)
			}
		}
		if override.Target != "" && override.Target != "direct" {
			return fmt.Errorf("service_overrides.%s target must be direct", id)
		}
		if override.BaseTrunk != "" && override.BaseTrunk != "direct" && override.BaseTrunk != "overseas" {
			return fmt.Errorf("service_overrides.%s invalid base_trunk %q", id, override.BaseTrunk)
		}
		for ri, r := range override.ExtraRules {
			if _, err := normalizeCardRule(r); err != nil {
				return fmt.Errorf("service_overrides.%s.extra_rules[%d]: %w", id, ri, err)
			}
		}
	}
	if !egress {
		return fmt.Errorf("at least one enabled egress is required")
	}
	if err := validateDAG(p.Egresses); err != nil {
		return err
	}
	for provider, entries := range p.ProviderRegions {
		if _, ok := p.Providers[provider]; !ok {
			return fmt.Errorf("provider_regions references unknown provider %q", provider)
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			if _, ok := p.Regions[entry.Region]; !ok {
				return fmt.Errorf("provider_regions.%s references unknown region %q", provider, entry.Region)
			}
			if strings.TrimSpace(entry.Filter) == "" {
				return fmt.Errorf("provider_regions.%s has empty filter", provider)
			}
			if seen[entry.Region] {
				return fmt.Errorf("provider_regions.%s duplicates region %q", provider, entry.Region)
			}
			seen[entry.Region] = true
			if _, err := regexp2.Compile(entry.Filter, regexp2.None); err != nil {
				return fmt.Errorf("provider_regions.%s filter %q: %w", provider, entry.Filter, err)
			}
		}
	}
	if len(p.CustomServices) > 64 {
		return fmt.Errorf("custom_services cannot exceed 64")
	}
	if len(p.ServiceProbes) > 16 {
		return fmt.Errorf("service_probes cannot exceed 16")
	}
	known := map[string]bool{}
	for _, s := range services {
		known[s.ID] = true
	}
	seenCustom := map[string]bool{}
	for i, cs := range p.CustomServices {
		if !customServiceIDPattern.MatchString(cs.ID) {
			return fmt.Errorf("custom_services[%d] invalid id %q", i, cs.ID)
		}
		if cs.ID == "overseas" || cs.ID == "direct" || cs.ID == "disney" || IsGuardrailService(cs.ID) {
			return fmt.Errorf("custom_services[%d] id %q is reserved", i, cs.ID)
		}
		if seenCustom[cs.ID] || known[cs.ID] {
			return fmt.Errorf("custom_services[%d] duplicate id %q", i, cs.ID)
		}
		if strings.TrimSpace(cs.DisplayName) == "" {
			return fmt.Errorf("custom_services[%d] display_name is required", i)
		}
		if cs.BaseTrunk != "direct" && cs.BaseTrunk != "overseas" {
			return fmt.Errorf("custom_services[%d] base_trunk must be direct or overseas", i)
		}
		if len(cs.Rules) == 0 {
			return fmt.Errorf("custom_services[%d] requires at least one rule", i)
		}
		for ri, r := range cs.Rules {
			if _, err := normalizeCardRule(r); err != nil {
				return fmt.Errorf("custom_services[%d].rules[%d]: %w", i, ri, err)
			}
		}
		seenCustom[cs.ID] = true
		known[cs.ID] = true
	}
	probeIDs := map[string]bool{}
	for _, s := range p.ServiceProbes {
		if s.ID == "" || s.Service == "" {
			return fmt.Errorf("service probe id and service are required")
		}
		if probeIDs[s.ID] {
			return fmt.Errorf("duplicate service probe %q", s.ID)
		}
		probeIDs[s.ID] = true
		if s.Mode != "required" && s.Mode != "advisory" {
			return fmt.Errorf("service probe %q mode invalid", s.ID)
		}
		if s.Kind != "http" && s.Kind != "tls" && s.Kind != "ssh" && s.Kind != "disney_region" && s.Kind != "netflix_region" && s.Kind != "builtin" {
			return fmt.Errorf("service probe %q kind invalid", s.ID)
		}
		if s.Kind == "ssh" {
			if strings.TrimSpace(s.Host) == "" || s.Port < 1 || s.Port > 65535 {
				return fmt.Errorf("service probe %q ssh requires valid host and port", s.ID)
			}
		}
		if len(known) > 0 && !known[s.Service] {
			return fmt.Errorf("service probe %q references unknown service %q", s.ID, s.Service)
		}
	}
	seenCIDR := map[string]bool{}
	for i, r := range p.RoutingRules {
		if r.Kind != "domain_suffix" && r.Kind != "ip_cidr" {
			return fmt.Errorf("routing_rules[%d] kind invalid", i)
		}
		if strings.TrimSpace(r.Value) == "" {
			return fmt.Errorf("routing_rules[%d] value is required", i)
		}
		if r.Kind == "ip_cidr" {
			ip, n, err := net.ParseCIDR(r.Value)
			if err != nil {
				return fmt.Errorf("routing_rules[%d] invalid CIDR: %w", i, err)
			}
			if !ip.Equal(n.IP) {
				return fmt.Errorf("routing_rules[%d] CIDR contains host bits", i)
			}
			canonical := n.String()
			if seenCIDR[canonical] {
				return fmt.Errorf("routing_rules duplicate CIDR %q", canonical)
			}
			seenCIDR[canonical] = true
		}
		if r.Egress != "" {
			if _, ok := p.Egresses[r.Egress]; !ok {
				return fmt.Errorf("routing_rules[%d] unknown egress %q", i, r.Egress)
			}
		}
		if r.Target != "" && r.Target != "direct" {
			return fmt.Errorf("routing_rules[%d] target must be direct", i)
		}
	}
	return nil
}

func validateDAG(es map[string]Egress) error {
	state := map[string]uint8{}
	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("egress fallback cycle at %q", id)
		case 2:
			return nil
		}
		state[id] = 1
		if e := es[id]; e.FallbackEgress != nil {
			if err := visit(*e.FallbackEgress); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for id := range es {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func SortedIDs[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func NormalizeCIDR(value string) (string, error) {
	ip, n, err := net.ParseCIDR(strings.TrimSpace(value))
	if err != nil {
		return "", err
	}
	if !ip.Equal(n.IP) {
		return "", fmt.Errorf("CIDR contains host bits")
	}
	return n.String(), nil
}
func EqualJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && bytes.Equal(mustJSON(x), mustJSON(y))
}
func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
