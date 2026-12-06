package rulebundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

const (
	SchemaV1           = "opl-netfleet-rule-bundle.v1"
	DefaultSeedVersion = "2026.12.06.1"
	maxBundleBytes     = 8 << 20
)

var (
	ed25519SPKIPrefix = []byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}
	bundleVerPat      = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}\.\d+$`)
)

type ArtifactRef struct {
	RelPath string `json:"rel_path"`
	SHA256  string `json:"sha256"`
}

type ArtifactMap struct {
	BasePolicySource ArtifactRef `json:"base_policy_source"`
	RulesetsLock     ArtifactRef `json:"rulesets_lock"`
	Probes           ArtifactRef `json:"probes"`
	DirectCDN        ArtifactRef `json:"direct_cdn"`
}

type PayloadMap struct {
	BasePolicySource json.RawMessage `json:"base_policy_source"`
	RulesetsLock     json.RawMessage `json:"rulesets_lock"`
	Probes           json.RawMessage `json:"probes"`
	DirectCDN        json.RawMessage `json:"direct_cdn"`
}

type Document struct {
	Schema             string      `json:"schema"`
	BundleVersion      string      `json:"bundle_version"`
	PublishedAt        string      `json:"published_at"`
	MinNetFleetVersion string      `json:"min_netfleet_version"`
	Artifacts          ArtifactMap `json:"artifacts"`
	Payloads           PayloadMap  `json:"payloads"`
}

type Loaded struct {
	Version         string
	Source          string // "cloud" | "release_feed" | "bundled_seed"
	Base            policy.BaseBundle
	Probes          prober.ProbePackage
	DirectCDNRaw    []byte
	RulesetsLockRaw []byte
}

type Status struct {
	ActiveVersion string  `json:"active_version"`
	SeedVersion   string  `json:"seed_version"`
	Source        string  `json:"source"`
	PinnedVersion *string `json:"pinned_version"`
	LastCheckedAt string  `json:"last_checked_at,omitempty"`
	LastError     string  `json:"last_error"`
}

type persistedMeta struct {
	Version       string  `json:"version"`
	Source        string  `json:"source"`
	PinnedVersion *string `json:"pinned_version,omitempty"`
	LocalPin      bool    `json:"local_pin,omitempty"`
	LastCheckedAt string  `json:"last_checked_at,omitempty"`
	LastError     string  `json:"last_error,omitempty"`
}

// ParsePublicKey parses either an OpenWrt 2-line usign Ed25519 public key or an RFC 8410 Ed25519 SPKI PEM key.
func ParsePublicKey(text string) (keynum []byte, pub ed25519.PublicKey, err error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, nil, errors.New("empty_public_key")
	}
	if strings.Contains(trimmed, "-----BEGIN PUBLIC KEY-----") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil || block.Type != "PUBLIC KEY" {
			return nil, nil, errors.New("invalid_pem_public_key")
		}
		if len(block.Bytes) != len(ed25519SPKIPrefix)+ed25519.PublicKeySize || !bytes.HasPrefix(block.Bytes, ed25519SPKIPrefix) {
			return nil, nil, errors.New("unsupported_spki_public_key")
		}
		rawPub := append([]byte(nil), block.Bytes[len(ed25519SPKIPrefix):]...)
		fp := sha256.Sum256(rawPub)
		return append([]byte(nil), fp[:8]...), ed25519.PublicKey(rawPub), nil
	}
	kn, raw, err := parseUsignBlob(trimmed, 42)
	if err != nil {
		return nil, nil, err
	}
	return kn, ed25519.PublicKey(raw), nil
}

func parseUsignBlob(text string, expectedLen int) ([]byte, []byte, error) {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "untrusted comment:") {
		return nil, nil, errors.New("invalid_usign_format")
	}
	raw, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil || len(raw) != expectedLen || string(raw[:2]) != "Ed" {
		return nil, nil, errors.New("invalid_usign_payload")
	}
	return append([]byte(nil), raw[2:10]...), append([]byte(nil), raw[10:]...), nil
}

// VerifyUsign verifies an OpenWrt usign .sig Ed25519 signature against message.
func VerifyUsign(pubKeyText string, message []byte, sigText string) error {
	pubKeynum, pubKey, err := ParsePublicKey(pubKeyText)
	if err != nil {
		return err
	}
	sigKeynum, sigBytes, err := parseUsignBlob(sigText, 74)
	if err != nil {
		return err
	}
	if !bytes.Equal(pubKeynum, sigKeynum) {
		return errors.New("signature_keyid_mismatch")
	}
	if !ed25519.Verify(pubKey, message, sigBytes) {
		return errors.New("signature_verification_failed")
	}
	return nil
}

// CanonicalJSONBytes produces deterministic compact UTF-8 JSON without HTML escaping.
func CanonicalJSONBytes(raw []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return out, nil
}

func matchesJSONDigest(raw []byte, wantHex string) bool {
	want := strings.ToLower(strings.TrimSpace(wantHex))
	if len(want) != 64 {
		return false
	}
	sumRaw := sha256.Sum256(raw)
	if hex.EncodeToString(sumRaw[:]) == want {
		return true
	}
	if canon, err := CanonicalJSONBytes(raw); err == nil {
		sumCanon := sha256.Sum256(canon)
		if hex.EncodeToString(sumCanon[:]) == want {
			return true
		}
	}
	return false
}

// ParseAndValidate validates a rule-bundle.v1 JSON document and its inner artifacts.
func ParseAndValidate(raw []byte, runningVersion string) (Document, Loaded, error) {
	if len(raw) == 0 || len(raw) > maxBundleBytes {
		return Document{}, Loaded{}, errors.New("invalid_bundle_size")
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, Loaded{}, fmt.Errorf("invalid_bundle_json: %w", err)
	}
	if doc.Schema != SchemaV1 {
		return Document{}, Loaded{}, errors.New("unsupported_bundle_schema")
	}
	if !bundleVerPat.MatchString(doc.BundleVersion) {
		return Document{}, Loaded{}, errors.New("invalid_bundle_version")
	}
	if runningVersion != "" && doc.MinNetFleetVersion != "" && !CompatibleMinVersion(doc.MinNetFleetVersion, runningVersion) {
		return Document{}, Loaded{}, errors.New("incompatible_min_netfleet_version")
	}

	checks := []struct {
		name string
		ref  ArtifactRef
		body json.RawMessage
	}{
		{"base_policy_source", doc.Artifacts.BasePolicySource, doc.Payloads.BasePolicySource},
		{"rulesets_lock", doc.Artifacts.RulesetsLock, doc.Payloads.RulesetsLock},
		{"probes", doc.Artifacts.Probes, doc.Payloads.Probes},
		{"direct_cdn", doc.Artifacts.DirectCDN, doc.Payloads.DirectCDN},
	}
	for _, c := range checks {
		if len(c.body) == 0 || !matchesJSONDigest(c.body, c.ref.SHA256) {
			return Document{}, Loaded{}, fmt.Errorf("artifact_digest_mismatch:%s", c.name)
		}
	}

	var base policy.BaseBundle
	if err := json.Unmarshal(doc.Payloads.BasePolicySource, &base); err != nil || base.BundleVersion != 2 || base.ID == "" || len(base.Services) == 0 {
		return Document{}, Loaded{}, errors.New("invalid_base_policy_source")
	}
	for _, svc := range base.Services {
		if svc.ID == "download" {
			return Document{}, Loaded{}, errors.New("forbidden_download_service_id")
		}
	}

	var lockHdr struct {
		Schema   string `json:"schema"`
		Rulesets []struct {
			ID string `json:"id"`
		} `json:"rulesets"`
	}
	if err := json.Unmarshal(doc.Payloads.RulesetsLock, &lockHdr); err != nil || lockHdr.Schema != "opl-netfleet-ruleset-lock.v1" {
		return Document{}, Loaded{}, errors.New("invalid_rulesets_lock")
	}
	lockIDs := map[string]bool{}
	for _, rs := range lockHdr.Rulesets {
		lockIDs[rs.ID] = true
	}
	for rpID := range base.RuleProviders {
		if !lockIDs[rpID] {
			return Document{}, Loaded{}, fmt.Errorf("unlocked_rule_provider:%s", rpID)
		}
	}

	probesPkg, err := prober.LoadPackage(doc.Payloads.Probes)
	if err != nil {
		return Document{}, Loaded{}, fmt.Errorf("invalid_probes_package: %w", err)
	}

	var directHdr struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(doc.Payloads.DirectCDN, &directHdr); err != nil || directHdr.Schema != "opl-netfleet-direct-cdn.v1" {
		return Document{}, Loaded{}, errors.New("invalid_direct_cdn_payload")
	}

	return doc, Loaded{
		Version:         doc.BundleVersion,
		Base:            base,
		Probes:          probesPkg,
		DirectCDNRaw:    append([]byte(nil), doc.Payloads.DirectCDN...),
		RulesetsLockRaw: append([]byte(nil), doc.Payloads.RulesetsLock...),
	}, nil
}

// CompareBundleVersion compares YYYY.MM.DD.N version strings numerically.
func CompareBundleVersion(a, b string) int {
	pa := strings.Split(strings.TrimSpace(a), ".")
	pb := strings.Split(strings.TrimSpace(b), ".")
	if len(pa) == 4 && len(pb) == 4 {
		for i := 0; i < 4; i++ {
			na, ea := strconv.Atoi(pa[i])
			nb, eb := strconv.Atoi(pb[i])
			if ea == nil && eb == nil {
				if na != nb {
					if na > nb {
						return 1
					}
					return -1
				}
			}
		}
		return 0
	}
	return strings.Compare(a, b)
}

// CompatibleMinVersion returns true when running >= minRequired using semver major.minor.patch prefix.
func CompatibleMinVersion(minRequired, running string) bool {
	parse := func(v string) ([3]int, bool) {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx > 0 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		if len(parts) < 3 {
			return [3]int{}, false
		}
		var out [3]int
		for i := 0; i < 3; i++ {
			n, err := strconv.Atoi(parts[i])
			if err != nil {
				return [3]int{}, false
			}
			out[i] = n
		}
		return out, true
	}
	req, okReq := parse(minRequired)
	run, okRun := parse(running)
	if !okReq || !okRun {
		return true
	}
	for i := 0; i < 3; i++ {
		if run[i] != req[i] {
			return run[i] > req[i]
		}
	}
	return true
}

type ManagerOptions struct {
	StateDir         string
	SeedDir          string
	SeedVersion      string
	RunningVersion   string
	PubKeyPaths      []string
	EmbeddedPubKey   string
	HTTPClient       *http.Client
	Clock            func() time.Time
	EnsureRulesetsFn func(ctx context.Context, lockRaw []byte, mirrorOrigin, bearer string) error
}

// Manager coordinates Bundled Seed, verified Active/Previous rule-bundle.v1 slots, and signature verification.
type Manager struct {
	mu          sync.Mutex
	opts        ManagerOptions
	bundleRoot  string
	activeDir   string
	previousDir string
	metaPath    string
}

func NewManager(opts ManagerOptions) *Manager {
	if opts.SeedVersion == "" {
		opts.SeedVersion = DefaultSeedVersion
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	if len(opts.PubKeyPaths) == 0 && opts.StateDir != "" {
		opts.PubKeyPaths = []string{
			filepath.Join(opts.StateDir, "rule-bundle-pubkey.pub"),
			"/etc/apk/keys/opl-netfleet-apk.pem",
		}
	}
	root := filepath.Join(opts.StateDir, "rule-bundle")
	return &Manager{
		opts:        opts,
		bundleRoot:  root,
		activeDir:   filepath.Join(root, "active"),
		previousDir: filepath.Join(root, "previous"),
		metaPath:    filepath.Join(root, "status.json"),
	}
}

func (m *Manager) loadTrustedPubKeys() []string {
	var keys []string
	for _, p := range m.opts.PubKeyPaths {
		if p == "" {
			continue
		}
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) != "" {
			keys = append(keys, string(b))
		}
	}
	if strings.TrimSpace(m.opts.EmbeddedPubKey) != "" {
		keys = append(keys, m.opts.EmbeddedPubKey)
	}
	return keys
}

func (m *Manager) verifyWithAnyTrustedKey(rawBundle []byte, sigText string) error {
	keys := m.loadTrustedPubKeys()
	if len(keys) == 0 {
		return errors.New("rule_bundle_pubkey_missing")
	}
	var lastErr error
	for _, k := range keys {
		if err := VerifyUsign(k, rawBundle, sigText); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("signature_verification_failed")
}

func (m *Manager) readMetaLocked() persistedMeta {
	var meta persistedMeta
	if b, err := os.ReadFile(m.metaPath); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	return meta
}

func (m *Manager) writeMetaLocked(meta persistedMeta) {
	if m.opts.StateDir == "" {
		return
	}
	_ = os.MkdirAll(m.bundleRoot, 0o700)
	_ = policy.AtomicWriteJSON(m.metaPath, meta)
}

func (m *Manager) RecordError(errCode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	meta := m.readMetaLocked()
	meta.LastCheckedAt = m.opts.Clock().UTC().Format(time.RFC3339)
	meta.LastError = errCode
	m.writeMetaLocked(meta)
}

func (m *Manager) SetPinnedVersion(pin *string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	meta := m.readMetaLocked()
	if pin != nil && strings.TrimSpace(*pin) != "" {
		v := strings.TrimSpace(*pin)
		meta.PinnedVersion = &v
		meta.LocalPin = true
	} else {
		meta.PinnedVersion = nil
		meta.LocalPin = false
	}
	m.writeMetaLocked(meta)
}

func (m *Manager) loadSlotLocked(slotDir string) (Loaded, bool) {
	bundleBytes, err := os.ReadFile(filepath.Join(slotDir, "rule-bundle.v1.json"))
	if err != nil {
		return Loaded{}, false
	}
	sigBytes, err := os.ReadFile(filepath.Join(slotDir, "rule-bundle.v1.json.sig"))
	if err != nil {
		return Loaded{}, false
	}
	if len(m.loadTrustedPubKeys()) > 0 {
		if verr := m.verifyWithAnyTrustedKey(bundleBytes, string(sigBytes)); verr != nil {
			return Loaded{}, false
		}
	}
	_, loaded, perr := ParseAndValidate(bundleBytes, m.opts.RunningVersion)
	if perr != nil {
		return Loaded{}, false
	}
	return loaded, true
}

func (m *Manager) loadSeedLocked() (Loaded, error) {
	seedDir := m.opts.SeedDir
	if seedDir == "" {
		seedDir = m.opts.StateDir
	}
	base, err := policy.LoadBaseV2(filepath.Join(seedDir, "policy-sources", "base-v2.json"))
	if err != nil {
		return Loaded{}, err
	}
	var probesPkg prober.ProbePackage
	if rawProbes, err := os.ReadFile(filepath.Join(seedDir, "probes.v1.json")); err == nil {
		if p, perr := prober.LoadPackage(rawProbes); perr == nil {
			probesPkg = p
		}
	}
	if len(probesPkg.Probes) == 0 {
		if p, derr := prober.LoadDefaultPackage(); derr == nil {
			probesPkg = p
		}
	}
	directRaw, _ := os.ReadFile(filepath.Join(seedDir, "direct-cdn.v1.json"))
	lockRaw, _ := os.ReadFile(filepath.Join(seedDir, "rulesets.lock.json"))
	return Loaded{
		Version:         m.opts.SeedVersion,
		Source:          "bundled_seed",
		Base:            base,
		Probes:          probesPkg,
		DirectCDNRaw:    directRaw,
		RulesetsLockRaw: lockRaw,
	}, nil
}

// LoadEffective returns the active verified rule bundle if newer/pinned, else falls back to Previous or Bundled Seed.
func (m *Manager) LoadEffective() (Loaded, Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	meta := m.readMetaLocked()
	seed, seedErr := m.loadSeedLocked()

	if active, ok := m.loadSlotLocked(m.activeDir); ok {
		pinned := meta.PinnedVersion != nil && *meta.PinnedVersion == active.Version
		if pinned || seedErr != nil || CompareBundleVersion(active.Version, m.opts.SeedVersion) >= 0 {
			src := meta.Source
			if src != "cloud" && src != "release_feed" {
				src = "cloud"
			}
			active.Source = src
			return active, Status{
				ActiveVersion: active.Version,
				SeedVersion:   m.opts.SeedVersion,
				Source:        src,
				PinnedVersion: meta.PinnedVersion,
				LastCheckedAt: meta.LastCheckedAt,
				LastError:     meta.LastError,
			}, nil
		}
	}

	if prev, ok := m.loadSlotLocked(m.previousDir); ok {
		if seedErr != nil || CompareBundleVersion(prev.Version, m.opts.SeedVersion) >= 0 {
			prev.Source = "cloud"
			return prev, Status{
				ActiveVersion: prev.Version,
				SeedVersion:   m.opts.SeedVersion,
				Source:        prev.Source,
				PinnedVersion: meta.PinnedVersion,
				LastCheckedAt: meta.LastCheckedAt,
				LastError:     meta.LastError,
			}, nil
		}
	}

	if seedErr != nil {
		return Loaded{}, Status{
			SeedVersion:   m.opts.SeedVersion,
			Source:        "bundled_seed",
			PinnedVersion: meta.PinnedVersion,
			LastCheckedAt: meta.LastCheckedAt,
			LastError:     meta.LastError,
		}, seedErr
	}
	return seed, Status{
		ActiveVersion: seed.Version,
		SeedVersion:   m.opts.SeedVersion,
		Source:        "bundled_seed",
		PinnedVersion: meta.PinnedVersion,
		LastCheckedAt: meta.LastCheckedAt,
		LastError:     meta.LastError,
	}, nil
}

func (m *Manager) StatusSnapshot() Status {
	_, st, _ := m.LoadEffective()
	return st
}

// ApplySignedBundle verifies usign signature + SHA-256 digests + rulesets, then atomically activates the bundle.
func (m *Manager) ApplySignedBundle(
	ctx context.Context,
	rawBundle []byte,
	sigText string,
	source string,
	pinnedVersion *string,
	mirrorOrigin string,
	bearerToken string,
) (Loaded, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	nowISO := m.opts.Clock().UTC().Format(time.RFC3339)
	meta := m.readMetaLocked()
	meta.LastCheckedAt = nowISO

	if err := m.verifyWithAnyTrustedKey(rawBundle, sigText); err != nil {
		meta.LastError = err.Error()
		m.writeMetaLocked(meta)
		return Loaded{}, err
	}
	doc, loaded, err := ParseAndValidate(rawBundle, m.opts.RunningVersion)
	if err != nil {
		meta.LastError = err.Error()
		m.writeMetaLocked(meta)
		return Loaded{}, err
	}
	effectivePin := pinnedVersion
	if effectivePin == nil && meta.LocalPin {
		effectivePin = meta.PinnedVersion
	}
	hasPin := effectivePin != nil && strings.TrimSpace(*effectivePin) != ""
	if hasPin && doc.BundleVersion != strings.TrimSpace(*effectivePin) {
		meta.LastError = "pinned_version_mismatch"
		m.writeMetaLocked(meta)
		return Loaded{}, errors.New("pinned_version_mismatch")
	}
	if !hasPin && meta.Version != "" && CompareBundleVersion(doc.BundleVersion, meta.Version) < 0 {
		meta.LastError = "bundle_version_rollback"
		m.writeMetaLocked(meta)
		return Loaded{}, errors.New("bundle_version_rollback")
	}

	if m.opts.EnsureRulesetsFn != nil {
		if rerr := m.opts.EnsureRulesetsFn(ctx, loaded.RulesetsLockRaw, mirrorOrigin, bearerToken); rerr != nil {
			meta.LastError = "ruleset_prefetch_failed"
			m.writeMetaLocked(meta)
			return Loaded{}, rerr
		}
	}

	if err := os.MkdirAll(m.bundleRoot, 0o700); err != nil {
		return Loaded{}, err
	}
	stageDir, err := os.MkdirTemp(m.bundleRoot, ".staging-*")
	if err != nil {
		return Loaded{}, err
	}
	defer os.RemoveAll(stageDir)

	files := map[string][]byte{
		"rule-bundle.v1.json":                           rawBundle,
		"rule-bundle.v1.json.sig":                       []byte(sigText),
		filepath.Join("policy-sources", "base-v2.json"): doc.Payloads.BasePolicySource,
		"rulesets.lock.json":                            doc.Payloads.RulesetsLock,
		"probes.v1.json":                                doc.Payloads.Probes,
		"direct-cdn.v1.json":                            doc.Payloads.DirectCDN,
	}
	for rel, content := range files {
		dst := filepath.Join(stageDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return Loaded{}, err
		}
		if err := os.WriteFile(dst, content, 0o600); err != nil {
			return Loaded{}, err
		}
	}

	if _, statErr := os.Stat(m.activeDir); statErr == nil {
		_ = os.RemoveAll(m.previousDir)
		_ = os.Rename(m.activeDir, m.previousDir)
	}
	if err := os.Rename(stageDir, m.activeDir); err != nil {
		return Loaded{}, err
	}

	if source != "cloud" && source != "release_feed" {
		source = "cloud"
	}
	loaded.Source = source
	meta.Version = doc.BundleVersion
	meta.Source = source
	if pinnedVersion != nil {
		if trimmed := strings.TrimSpace(*pinnedVersion); trimmed != "" {
			meta.PinnedVersion = &trimmed
		} else {
			meta.PinnedVersion = nil
		}
		meta.LocalPin = false
	} else if !meta.LocalPin {
		meta.PinnedVersion = nil
	}
	meta.LastError = ""
	m.writeMetaLocked(meta)
	return loaded, nil
}

// SyncFromReleaseFeed fetches <feedURL>/rule-bundle.v1.json (+ .sig) for standalone devices not bound to Cloud.
func (m *Manager) SyncFromReleaseFeed(ctx context.Context, feedURL string, allowInsecure bool) (bool, Loaded, error) {
	base := strings.TrimRight(strings.TrimSpace(feedURL), "/")
	if base == "" {
		return false, Loaded{}, nil
	}
	if !strings.HasPrefix(base, "https://") && !allowInsecure {
		return false, Loaded{}, errors.New("feed_https_required")
	}
	cli := m.opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: nil}}
	}
	fetch := func(u string, limit int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := cli.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("http_%d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, limit))
	}

	rawBundle, err := fetch(base+"/rule-bundle.v1.json", maxBundleBytes)
	if err != nil {
		m.RecordError("release_feed_unreachable")
		return false, Loaded{}, err
	}
	rawSig, err := fetch(base+"/rule-bundle.v1.json.sig", 4096)
	if err != nil {
		m.RecordError("release_feed_sig_missing")
		return false, Loaded{}, err
	}
	var hdr struct {
		BundleVersion string `json:"bundle_version"`
	}
	if json.Unmarshal(rawBundle, &hdr) == nil && hdr.BundleVersion != "" {
		m.mu.Lock()
		localPin := ""
		if pm := m.readMetaLocked(); pm.LocalPin && pm.PinnedVersion != nil {
			localPin = strings.TrimSpace(*pm.PinnedVersion)
		}
		m.mu.Unlock()
		cur := m.StatusSnapshot()
		if localPin != "" && hdr.BundleVersion != localPin {
			m.mu.Lock()
			meta := m.readMetaLocked()
			meta.LastCheckedAt = m.opts.Clock().UTC().Format(time.RFC3339)
			m.writeMetaLocked(meta)
			m.mu.Unlock()
			return false, Loaded{}, nil
		}
		if CompareBundleVersion(hdr.BundleVersion, cur.ActiveVersion) <= 0 {
			m.mu.Lock()
			meta := m.readMetaLocked()
			meta.LastCheckedAt = m.opts.Clock().UTC().Format(time.RFC3339)
			meta.LastError = ""
			m.writeMetaLocked(meta)
			m.mu.Unlock()
			return false, Loaded{}, nil
		}
	}
	loaded, err := m.ApplySignedBundle(ctx, rawBundle, string(rawSig), "release_feed", nil, "", "")
	if err != nil {
		return false, Loaded{}, err
	}
	return true, loaded, nil
}
