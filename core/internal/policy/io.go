package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func Load(path string) (PolicyDocumentV3, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return PolicyDocumentV3{}, err
	}
	var p PolicyDocumentV3
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("decode policy: %w", err)
	}
	return p, nil
}

func LoadBaseV2(path string) (BaseBundle, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return BaseBundle{}, err
	}
	var bundle BaseBundle
	if err := json.Unmarshal(b, &bundle); err != nil {
		return bundle, fmt.Errorf("decode base-v2: %w", err)
	}
	if bundle.BundleVersion != 2 || bundle.ID == "" {
		return bundle, fmt.Errorf("invalid base bundle")
	}
	return bundle, nil
}

// Store is a content-addressed optimistic-lock file store. Writes are made
// through a 0600 temporary file and an atomic rename in the same directory.
type Store struct {
	mu   sync.Mutex
	Path string
	Dir  string
}

func NewStore(path string) *Store { return &Store{Path: path, Dir: filepath.Dir(path)} }
func (s *Store) Read() (PolicyDocumentV3, string, error) {
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return PolicyDocumentV3{}, "", err
	}
	var p PolicyDocumentV3
	if err = json.Unmarshal(b, &p); err != nil {
		return p, "", err
	}
	return p, RevisionBytes(b), nil
}
func (s *Store) Write(p PolicyDocumentV3, expectedRevision string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := p.Validate(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	_, got, err := s.Read()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if expectedRevision != "" {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("revision conflict: current policy is absent")
		}
		if got != expectedRevision {
			return "", fmt.Errorf("revision conflict: expected %s, got %s", expectedRevision, got)
		}
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(s.Dir, ".policy-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, s.Path); err != nil {
		return "", err
	}
	if dir, err := os.Open(s.Dir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return RevisionBytes(b), nil
}

func RevisionBytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// MigrationInput accepts the v2 shape used by older installations without
// forcing callers to first decode it into a lossy map.
type MigrationInput map[string]any

func mapV2CapabilityID(id string) string {
	switch strings.TrimSpace(id) {
	case "standard":
		return "overseas"
	case "ai-compatible":
		return "ai"
	case "streaming":
		return "streaming"
	case "direct":
		return "direct"
	default:
		return strings.TrimSpace(id)
	}
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		i, _ := x.Int64()
		return int(i)
	}
	return 0
}

func stringSliceFromAny(v any) []string {
	switch x := v.(type) {
	case []string:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func appendUniqueStrings(dst, extra []string) []string {
	seen := make(map[string]bool, len(dst))
	for _, s := range dst {
		seen[s] = true
	}
	for _, s := range extra {
		if s != "" && !seen[s] {
			seen[s] = true
			dst = append(dst, s)
		}
	}
	return dst
}

func decodeSubObject(raw map[string]any, key string, dst any) bool {
	v, ok := raw[key]
	if !ok || v == nil {
		return false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, dst) == nil
}

func resolveV2ProbeService(id, svc, rawCap string, known map[string]bool) string {
	svc = strings.TrimSpace(svc)
	if svc != "" && (len(known) == 0 || known[svc]) {
		return svc
	}
	byID := map[string]string{
		"ai-gemini":      "gemini",
		"ai-openai":      "openai",
		"ai-claude":      "claude",
		"disney-region":  "disney-plus",
		"netflix-region": "netflix",
		"gmail-imap":     "gmail",
		"gmail-smtp":     "gmail",
	}
	if mapped, ok := byID[strings.TrimSpace(id)]; ok && (len(known) == 0 || known[mapped]) {
		return mapped
	}
	capCandidate := rawCap
	if capCandidate == "" {
		capCandidate = svc
	}
	switch strings.TrimSpace(capCandidate) {
	case "ai-compatible", "ai":
		if len(known) == 0 || known["ai-other"] {
			return "ai-other"
		}
	case "streaming":
		if len(known) == 0 || known["netflix"] {
			return "netflix"
		}
	case "standard", "overseas":
		if len(known) == 0 || known["overseas-default"] {
			return "overseas-default"
		}
	}
	if len(known) == 0 || known["overseas-default"] {
		return "overseas-default"
	}
	return ""
}

func parseV2EgressEntry(m map[string]any, defaultName string) Egress {
	e := Egress{DisplayName: defaultName, Enabled: true, Mode: "automatic"}
	if x, ok := m["display_name"].(string); ok && strings.TrimSpace(x) != "" {
		e.DisplayName = x
	}
	if d := asInt(m["display_order"]); d != 0 {
		e.DisplayOrder = d
	}
	if x, ok := m["enabled"].(bool); ok {
		e.Enabled = x
	}
	if x, ok := m["mode"].(string); ok && strings.TrimSpace(x) != "" {
		e.Mode = x
	}
	if x, ok := m["fallback_egress"].(string); ok && strings.TrimSpace(x) != "" {
		mapped := mapV2CapabilityID(x)
		e.FallbackEgress = &mapped
	}
	if d := asInt(m["region_switch_margin_ms"]); d != 0 {
		e.RegionSwitchMarginMS = d
	}
	if d := asInt(m["leaf_switch_margin_ms"]); d != 0 {
		e.LeafSwitchMarginMS = d
	}
	if x, ok := m["strict_isolation"].(bool); ok {
		e.StrictIsolation = x
	}
	if x, ok := m["manual_region"].(string); ok && strings.TrimSpace(x) != "" {
		e.ManualRegion = strings.TrimSpace(x)
	}
	var sc Scope
	if decodeSubObject(m, "scope", &sc) && (sc.Regions != nil || sc.Providers != nil || len(sc.Nodes) > 0) {
		e.Scope = &sc
	}
	excl := stringSliceFromAny(m["excluded_regions"])
	allow := stringSliceFromAny(m["allowed_regions"])
	if len(excl) > 0 || len(allow) > 0 {
		if e.Scope == nil {
			e.Scope = &Scope{}
		}
		if e.Scope.Regions == nil {
			e.Scope.Regions = &ScopeFilter{}
		}
		e.Scope.Regions.Exclude = appendUniqueStrings(e.Scope.Regions.Exclude, excl)
		e.Scope.Regions.Allow = appendUniqueStrings(e.Scope.Regions.Allow, allow)
	}
	return e
}

func MigrateV2ToV3(input []byte, base BaseBundle) (PolicyDocumentV3, error) {
	var raw MigrationInput
	if err := json.Unmarshal(input, &raw); err != nil {
		return PolicyDocumentV3{}, err
	}
	return MigrateMapV2ToV3(raw, base)
}

func MigrateMapV2ToV3(raw map[string]any, base BaseBundle) (PolicyDocumentV3, error) {
	bundleRef := "bundle:base-v2"
	if strings.TrimSpace(base.ID) != "" {
		bundleRef = "bundle:" + base.ID
	}
	p := PolicyDocumentV3{
		SchemaVersion:    3,
		Main:             Main{Enabled: false},
		PolicySource:     PolicySource{Kind: "bundle", Ref: bundleRef},
		RecoveryProfile:  RecoveryProfile{Ref: "profile:recovery"},
		Providers:        map[string]Provider{},
		Regions:          map[string]Region{},
		ProviderRegions:  map[string][]ProviderRegion{},
		Egresses:         map[string]Egress{},
		ServiceOverrides: map[string]ServiceOverride{},
	}
	if target, ok := raw["main"].(map[string]any); ok {
		if x, ok := target["target"].(string); ok {
			p.Main.Target = x
		}
		if x, ok := target["enabled"].(bool); ok {
			p.Main.Enabled = x
		}
	}
	if p.Main.Target == "" {
		if x, ok := raw["target"].(string); ok {
			p.Main.Target = x
		}
	}
	if p.Main.Target == "" {
		p.Main.Target = "migrated-target"
	}
	if src, ok := raw["policy_source"].(map[string]any); ok {
		if x, ok := src["kind"].(string); ok && x != "" {
			p.PolicySource.Kind = x
		}
		if x, ok := src["ref"].(string); ok && x != "" {
			p.PolicySource.Ref = x
		}
		if p.PolicySource.Kind == "bundle" && (p.PolicySource.Ref == "" || p.PolicySource.Ref == "bundle:base-v1") {
			p.PolicySource.Ref = bundleRef
		}
	}
	if x, ok := raw["recovery_profile"].(map[string]any); ok {
		if ref, ok := x["ref"].(string); ok && ref != "" {
			p.RecoveryProfile.Ref = ref
		}
	}
	if providers, ok := raw["providers"].(map[string]any); ok {
		for id, v := range providers {
			m, _ := v.(map[string]any)
			pr := Provider{Section: id, Enabled: true, Role: "primary", Billing: "subscription"}
			if x, ok := m["section"].(string); ok && x != "" {
				pr.Section = x
			}
			if x, ok := m["enabled"].(bool); ok {
				pr.Enabled = x
			}
			if x, ok := m["role"].(string); ok && x != "" {
				pr.Role = x
			}
			if x, ok := m["billing"].(string); ok && x != "" {
				pr.Billing = x
			}
			var q Quota
			if decodeSubObject(m, "quota", &q) {
				pr.Quota = &q
			}
			p.Providers[id] = pr
		}
	}
	if regions, ok := raw["regions"].(map[string]any); ok {
		for id, v := range regions {
			m, _ := v.(map[string]any)
			r := Region{DisplayName: id, Mode: "automatic", DisplayOrder: asInt(m["display_order"])}
			if x, ok := m["display_name"].(string); ok && x != "" {
				r.DisplayName = x
			}
			if x, ok := m["mode"].(string); ok && x != "" {
				r.Mode = x
			}
			if x, ok := m["flag"].(string); ok && x != "" {
				f := x
				r.Flag = &f
			}
			p.Regions[id] = r
		}
	}
	if prs, ok := raw["provider_regions"].(map[string]any); ok {
		for id, v := range prs {
			var entries []ProviderRegion
			if list, ok := v.([]any); ok {
				for _, item := range list {
					m, _ := item.(map[string]any)
					e := ProviderRegion{}
					if x, ok := m["region"].(string); ok {
						e.Region = x
					}
					if x, ok := m["filter"].(string); ok {
						e.Filter = x
					}
					entries = append(entries, e)
				}
			}
			p.ProviderRegions[id] = entries
		}
	}
	if es, ok := raw["egresses"].(map[string]any); ok && len(es) > 0 {
		for id, v := range es {
			m, _ := v.(map[string]any)
			p.Egresses[id] = parseV2EgressEntry(m, id)
		}
	} else if caps, ok := raw["capabilities"].(map[string]any); ok && len(caps) > 0 {
		for rawID, v := range caps {
			eid := mapV2CapabilityID(rawID)
			if eid == "" || eid == "direct" {
				continue
			}
			m, _ := v.(map[string]any)
			p.Egresses[eid] = parseV2EgressEntry(m, eid)
		}
		overseasReady := p.Egresses["overseas"].Enabled
		for eid, e := range p.Egresses {
			if e.FallbackEgress != nil {
				fb, ok := p.Egresses[*e.FallbackEgress]
				if !ok || (e.Enabled && !fb.Enabled) {
					e.FallbackEgress = nil
				}
			}
			if e.FallbackEgress == nil && eid != "overseas" && overseasReady {
				fb := "overseas"
				e.FallbackEgress = &fb
			}
			p.Egresses[eid] = e
		}
	}
	if len(p.Egresses) == 0 {
		hasOverseas := false
		for _, g := range base.BusinessGroups {
			if g.ID == "overseas" {
				hasOverseas = true
			}
		}
		for _, g := range base.BusinessGroups {
			if g.ID == "direct" {
				continue
			}
			e := Egress{DisplayName: g.DisplayName, DisplayOrder: g.DisplayOrder, Enabled: true, Mode: "automatic"}
			if g.ID != "overseas" && hasOverseas {
				fb := "overseas"
				e.FallbackEgress = &fb
			}
			p.Egresses[g.ID] = e
		}
	}
	if len(p.Regions) == 0 {
		p.Regions["auto"] = Region{DisplayName: "自动", Mode: "automatic"}
	}
	if len(p.Providers) == 0 {
		p.Providers["default"] = Provider{Section: "default", Enabled: true, Role: "primary", Billing: "subscription"}
	}
	if choices, ok := raw["choices"].(map[string]any); ok {
		for id, v := range choices {
			mappedID := mapV2CapabilityID(id)
			targetID := id
			if _, ok := p.Egresses[targetID]; !ok {
				targetID = mappedID
			}
			if e, ok := p.Egresses[targetID]; ok {
				if region, ok := v.(string); ok && region != "" {
					e.ManualRegion = region
					e.Mode = "manual"
					p.Egresses[targetID] = e
				} else if m, ok := v.(map[string]any); ok {
					if region, ok := m["region"].(string); ok {
						e.ManualRegion = region
						e.Mode = "manual"
						p.Egresses[targetID] = e
					}
				}
			}
		}
	}
	_ = decodeSubObject(raw, "service_overrides", &p.ServiceOverrides)
	if p.ServiceOverrides == nil {
		p.ServiceOverrides = map[string]ServiceOverride{}
	}
	if rulesRaw, ok := raw["routing_rules"].([]any); ok {
		for _, item := range rulesRaw {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			kind, _ := m["kind"].(string)
			val, _ := m["value"].(string)
			if strings.TrimSpace(kind) == "" || strings.TrimSpace(val) == "" {
				continue
			}
			rawEg, _ := m["egress"].(string)
			if rawEg == "" {
				rawEg, _ = m["capability"].(string)
			}
			target, _ := m["target"].(string)
			mappedEg := mapV2CapabilityID(rawEg)
			if mappedEg == "direct" || target == "direct" {
				p.RoutingRules = append(p.RoutingRules, RoutingRule{Kind: kind, Value: val, Target: "direct"})
				continue
			}
			if _, exists := p.Egresses[mappedEg]; exists {
				p.RoutingRules = append(p.RoutingRules, RoutingRule{Kind: kind, Value: val, Egress: mappedEg})
			}
		}
	}
	knownSvc := make(map[string]bool, len(base.Services))
	for _, svc := range base.Services {
		knownSvc[svc.ID] = true
	}
	if probesRaw, ok := raw["service_probes"].([]any); ok {
		seenProbes := map[string]bool{}
		for _, item := range probesRaw {
			if len(p.ServiceProbes) >= 16 {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			b, err := json.Marshal(m)
			if err != nil {
				continue
			}
			var sp ServiceProbe
			if json.Unmarshal(b, &sp) != nil || strings.TrimSpace(sp.ID) == "" || seenProbes[sp.ID] {
				continue
			}
			if sp.Mode != "required" && sp.Mode != "advisory" {
				continue
			}
			if sp.Kind != "http" && sp.Kind != "tls" && sp.Kind != "ssh" && sp.Kind != "disney_region" && sp.Kind != "netflix_region" {
				continue
			}
			rawCap, _ := m["capability"].(string)
			resolvedSvc := resolveV2ProbeService(sp.ID, sp.Service, rawCap, knownSvc)
			if resolvedSvc == "" {
				continue
			}
			sp.Service = resolvedSvc
			seenProbes[sp.ID] = true
			p.ServiceProbes = append(p.ServiceProbes, sp)
		}
	}
	_ = decodeSubObject(raw, "selection", &p.Selection)
	_ = decodeSubObject(raw, "automation", &p.Automation)
	_ = decodeSubObject(raw, "checks", &p.Checks)
	_ = decodeSubObject(raw, "evidence", &p.Evidence)
	_ = decodeSubObject(raw, "fail_open", &p.FailOpen)
	if err := p.ValidateWithServices(base.Services); err != nil {
		return p, err
	}
	return p, nil
}

func (p PolicyDocumentV3) EffectiveSelection() Selection {
	s := p.Selection
	if s.RegionSwitchMarginMS == 0 {
		s.RegionSwitchMarginMS = 150
	}
	if s.LeafSwitchMarginMS == 0 {
		s.LeafSwitchMarginMS = 150
	}
	if s.MaxProbeCandidatesPerUnit == 0 {
		s.MaxProbeCandidatesPerUnit = 8
	}
	if s.MaxProbeConcurrency == 0 {
		s.MaxProbeConcurrency = 8
	}
	if s.PerProviderProbeConcurrency == 0 {
		s.PerProviderProbeConcurrency = 2
	}
	if s.ProbeSlotCount == 0 {
		s.ProbeSlotCount = 2
	}
	if s.UnknownGraceRounds == 0 {
		s.UnknownGraceRounds = 1
	}
	return s
}
func (p PolicyDocumentV3) DefaultAutomation() Automation {
	a := p.Automation
	if a.SelectionIntervalSeconds == 0 {
		a.SelectionIntervalSeconds = 1800
	}
	if a.SubscriptionRefreshIntervalSeconds == 0 {
		a.SubscriptionRefreshIntervalSeconds = 43200
	}
	if a.PollIntervalSeconds == 0 {
		a.PollIntervalSeconds = 15
	}
	if a.StartupGraceSeconds == 0 {
		a.StartupGraceSeconds = 120
	}
	if a.RuntimeGraceSeconds == 0 {
		a.RuntimeGraceSeconds = 45
	}
	return a
}

func AtomicWriteJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0o700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".json-*.tmp")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(0o600); e != nil {
		f.Close()
		return e
	}
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(name, path); e != nil {
		return e
	}
	if d, e := os.Open(dir); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
func Timestamp() int64            { return time.Now().Unix() }
func EnsureDir(path string) error { return os.MkdirAll(path, 0o700) }
func IsNotExist(err error) bool   { return errors.Is(err, os.ErrNotExist) }
func NormalizeDomainSuffix(v string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(v)), ".")
}
