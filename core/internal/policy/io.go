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

func MigrateV2ToV3(input []byte, base BaseBundle) (PolicyDocumentV3, error) {
	var raw MigrationInput
	if err := json.Unmarshal(input, &raw); err != nil {
		return PolicyDocumentV3{}, err
	}
	return MigrateMapV2ToV3(raw, base)
}
func MigrateMapV2ToV3(raw map[string]any, base BaseBundle) (PolicyDocumentV3, error) {
	p := PolicyDocumentV3{SchemaVersion: 3, Main: Main{Enabled: false}, PolicySource: PolicySource{Kind: "bundle", Ref: "bundle:" + base.ID}, RecoveryProfile: RecoveryProfile{Ref: "profile:recovery"}, Providers: map[string]Provider{}, Regions: map[string]Region{}, ProviderRegions: map[string][]ProviderRegion{}, Egresses: map[string]Egress{}, ServiceOverrides: map[string]ServiceOverride{}}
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
		if x, ok := src["kind"].(string); ok {
			p.PolicySource.Kind = x
		}
		if x, ok := src["ref"].(string); ok {
			p.PolicySource.Ref = x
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
			if x, ok := m["section"].(string); ok {
				pr.Section = x
			}
			if x, ok := m["enabled"].(bool); ok {
				pr.Enabled = x
			}
			if x, ok := m["role"].(string); ok {
				pr.Role = x
			}
			if x, ok := m["billing"].(string); ok {
				pr.Billing = x
			}
			p.Providers[id] = pr
		}
	}
	if regions, ok := raw["regions"].(map[string]any); ok {
		for id, v := range regions {
			m, _ := v.(map[string]any)
			r := Region{DisplayName: id, Mode: "automatic"}
			if x, ok := m["display_name"].(string); ok {
				r.DisplayName = x
			}
			if x, ok := m["mode"].(string); ok {
				r.Mode = x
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
	if es, ok := raw["egresses"].(map[string]any); ok {
		for id, v := range es {
			m, _ := v.(map[string]any)
			e := Egress{DisplayName: id, Enabled: true, Mode: "automatic"}
			if x, ok := m["display_name"].(string); ok {
				e.DisplayName = x
			}
			if x, ok := m["enabled"].(bool); ok {
				e.Enabled = x
			}
			if x, ok := m["mode"].(string); ok {
				e.Mode = x
			}
			if x, ok := m["fallback_egress"].(string); ok {
				e.FallbackEgress = &x
			}
			p.Egresses[id] = e
		}
	}
	if len(p.Egresses) == 0 {
		for _, g := range base.BusinessGroups {
			if g.ID == "direct" {
				continue
			}
			p.Egresses[g.ID] = Egress{DisplayName: g.DisplayName, Enabled: true, Mode: "automatic"}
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
			if e, ok := p.Egresses[id]; ok {
				if region, ok := v.(string); ok && region != "" {
					e.ManualRegion = region
					e.Mode = "manual"
					p.Egresses[id] = e
				} else if m, ok := v.(map[string]any); ok {
					if region, ok := m["region"].(string); ok {
						e.ManualRegion = region
						e.Mode = "manual"
						p.Egresses[id] = e
					}
				}
			}
		}
	}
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
