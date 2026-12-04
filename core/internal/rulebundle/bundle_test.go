package rulebundle

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTestUsignKeypair(t *testing.T) (pubUsign string, pubPEM string, signFn func(msg []byte) string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fp := sha256.Sum256(pub)
	keynum := fp[:8]

	pubRaw := append([]byte("Ed"), keynum...)
	pubRaw = append(pubRaw, pub...)
	pubUsign = "untrusted comment: test pubkey\n" + base64.StdEncoding.EncodeToString(pubRaw) + "\n"

	spki := append(append([]byte(nil), ed25519SPKIPrefix...), pub...)
	pubPEM = "-----BEGIN PUBLIC KEY-----\n" + base64.StdEncoding.EncodeToString(spki) + "\n-----END PUBLIC KEY-----\n"

	signFn = func(msg []byte) string {
		sig := ed25519.Sign(priv, msg)
		sigRaw := append([]byte("Ed"), keynum...)
		sigRaw = append(sigRaw, sig...)
		return "untrusted comment: test signature\n" + base64.StdEncoding.EncodeToString(sigRaw) + "\n"
	}
	return pubUsign, pubPEM, signFn
}

func buildSignedBundleFromSeed(t *testing.T, seedDir, version, minVer string, signFn func([]byte) string) ([]byte, string) {
	t.Helper()
	readCanon := func(rel string) (json.RawMessage, ArtifactRef) {
		raw, err := os.ReadFile(filepath.Join(seedDir, rel))
		if err != nil {
			t.Fatal(err)
		}
		canon, err := CanonicalJSONBytes(raw)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(canon)
		return json.RawMessage(canon), ArtifactRef{
			RelPath: rel,
			SHA256:  encodeHex(sum[:]),
		}
	}
	baseBody, baseRef := readCanon(filepath.Join("policy-sources", "base-v2.json"))
	lockBody, lockRef := readCanon("rulesets.lock.json")
	probesBody, probesRef := readCanon("probes.v1.json")
	dcBody, dcRef := readCanon("direct-cdn.v1.json")

	doc := Document{
		Schema:             SchemaV1,
		BundleVersion:      version,
		PublishedAt:        "2026-12-04T00:00:00Z",
		MinNetFleetVersion: minVer,
		Artifacts: ArtifactMap{
			BasePolicySource: baseRef,
			RulesetsLock:     lockRef,
			Probes:           probesRef,
			DirectCDN:        dcRef,
		},
		Payloads: PayloadMap{
			BasePolicySource: baseBody,
			RulesetsLock:     lockBody,
			Probes:           probesBody,
			DirectCDN:        dcBody,
		},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	canon, err := CanonicalJSONBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	return canon, signFn(canon)
}

func encodeHex(b []byte) string {
	const hextable = "0123456789abcdef"
	dst := make([]byte, len(b)*2)
	for i, v := range b {
		dst[i*2] = hextable[v>>4]
		dst[i*2+1] = hextable[v&0x0f]
	}
	return string(dst)
}

func TestPythonBuilderCrossVerificationWithGoUsignAndSPKI(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	repoRoot := filepath.Join("..", "..", "..")
	seedDir := filepath.Join(repoRoot, "openwrt", "files", "etc", "opl-netfleet")
	tmp := t.TempDir()
	secKey := filepath.Join(tmp, "bundle.sec")
	pubKey := filepath.Join(tmp, "bundle.pub")
	pemKey := filepath.Join(tmp, "bundle.pem")
	outBundle := filepath.Join(tmp, "rule-bundle.v1.json")
	outSig := filepath.Join(tmp, "rule-bundle.v1.json.sig")

	runPy := func(args ...string) {
		t.Helper()
		cmd := exec.Command("python3", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("python3 %v failed: %v\n%s", args, err, out)
		}
	}
	runPy(filepath.Join(repoRoot, "scripts", "netfleet_usign.py"), "keygen", "-s", secKey, "-p", pubKey, "--pem-out", pemKey)
	runPy(
		filepath.Join(repoRoot, "scripts", "netfleet_rule_bundle.py"), "build",
		"--bundle-version", "2026.12.04.2",
		"--min-netfleet-version", "0.9.60",
		"--config-root", seedDir,
		"--seckey", secKey,
		"--output", outBundle,
	)

	rawBundle, err := os.ReadFile(outBundle)
	if err != nil {
		t.Fatal(err)
	}
	rawSig, err := os.ReadFile(outSig)
	if err != nil {
		t.Fatal(err)
	}
	usignPub, err := os.ReadFile(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	spkiPEM, err := os.ReadFile(pemKey)
	if err != nil {
		t.Fatal(err)
	}

	if err := VerifyUsign(string(usignPub), rawBundle, string(rawSig)); err != nil {
		t.Fatalf("Go VerifyUsign rejected Python usign signature: %v", err)
	}
	if err := VerifyUsign(string(spkiPEM), rawBundle, string(rawSig)); err != nil {
		t.Fatalf("Go VerifyUsign rejected SPKI PEM key: %v", err)
	}
	doc, loaded, err := ParseAndValidate(rawBundle, "0.9.60")
	if err != nil || doc.BundleVersion != "2026.12.04.2" || len(loaded.Base.Services) == 0 || len(loaded.DirectCDNRaw) == 0 {
		t.Fatalf("ParseAndValidate failed: doc=%+v err=%v", doc, err)
	}
}

func TestManagerLifecycleTamperMinVersionPinFallbackAndReleaseFeed(t *testing.T) {
	ctx := context.Background()
	seedDir := filepath.Join("..", "..", "..", "openwrt", "files", "etc", "opl-netfleet")
	pubUsign, pubPEM, signFn := makeTestUsignKeypair(t)
	_, _, otherSignFn := makeTestUsignKeypair(t)

	stateDir := t.TempDir()
	pubPath := filepath.Join(stateDir, "rule-bundle-pubkey.pub")
	if err := os.WriteFile(pubPath, []byte(pubUsign), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	mgr := NewManager(ManagerOptions{
		StateDir:       stateDir,
		SeedDir:        seedDir,
		SeedVersion:    "2026.12.04.1",
		RunningVersion: "0.9.60",
		PubKeyPaths:    []string{pubPath},
		EmbeddedPubKey: pubPEM,
		Clock:          func() time.Time { return now },
	})

	// 1. Initial effective state comes from Bundled Seed.
	initLoaded, initStatus, err := mgr.LoadEffective()
	if err != nil || initStatus.Source != "bundled_seed" || initLoaded.Version != "2026.12.04.1" {
		t.Fatalf("expected bundled_seed fallback, got loaded=%+v status=%+v err=%v", initLoaded.Version, initStatus, err)
	}

	// 2. F3: Reject wrong signing key, tampered payload bytes, stale artifact digest, and incompatible min_netfleet_version.
	v2Raw, v2Sig := buildSignedBundleFromSeed(t, seedDir, "2026.12.04.2", "0.9.60", signFn)
	if _, err := mgr.ApplySignedBundle(ctx, v2Raw, otherSignFn(v2Raw), "cloud", nil, "", ""); err == nil || !strings.Contains(err.Error(), "keyid_mismatch") {
		t.Fatalf("expected signature_keyid_mismatch, got %v", err)
	}
	tamperedBytes := append([]byte(nil), v2Raw...)
	tamperedBytes[len(tamperedBytes)-3] ^= 0x01
	if _, err := mgr.ApplySignedBundle(ctx, tamperedBytes, v2Sig, "cloud", nil, "", ""); err == nil {
		t.Fatal("expected tampered bundle rejection")
	}

	var badDigestDoc Document
	_ = json.Unmarshal(v2Raw, &badDigestDoc)
	badDigestDoc.Artifacts.DirectCDN.SHA256 = strings.Repeat("0", 64)
	badDigestRaw, _ := json.Marshal(badDigestDoc)
	if _, err := mgr.ApplySignedBundle(ctx, badDigestRaw, signFn(badDigestRaw), "cloud", nil, "", ""); err == nil || !strings.Contains(err.Error(), "artifact_digest_mismatch:direct_cdn") {
		t.Fatalf("expected artifact_digest_mismatch:direct_cdn, got %v", err)
	}

	tooNewRaw, tooNewSig := buildSignedBundleFromSeed(t, seedDir, "2026.12.04.9", "9.9.0", signFn)
	if _, err := mgr.ApplySignedBundle(ctx, tooNewRaw, tooNewSig, "cloud", nil, "", ""); err == nil || !strings.Contains(err.Error(), "incompatible_min_netfleet_version") {
		t.Fatalf("expected incompatible_min_netfleet_version, got %v", err)
	}
	if st := mgr.StatusSnapshot(); st.ActiveVersion != "2026.12.04.1" || st.Source != "bundled_seed" {
		t.Fatalf("failed apply must preserve bundled_seed: %+v", st)
	}

	// 3. Apply v2 (2026.12.04.2) and v3 (2026.12.05.1), then test Previous LKG fallback on Active corruption.
	if _, err := mgr.ApplySignedBundle(ctx, v2Raw, v2Sig, "cloud", nil, "", ""); err != nil {
		t.Fatalf("apply v2 failed: %v", err)
	}
	v3Raw, v3Sig := buildSignedBundleFromSeed(t, seedDir, "2026.12.05.1", "0.9.60", signFn)
	if _, err := mgr.ApplySignedBundle(ctx, v3Raw, v3Sig, "cloud", nil, "", ""); err != nil {
		t.Fatalf("apply v3 failed: %v", err)
	}
	if st := mgr.StatusSnapshot(); st.ActiveVersion != "2026.12.05.1" || st.Source != "cloud" || st.LastError != "" {
		t.Fatalf("unexpected active v3 status: %+v", st)
	}

	// Corrupt active slot -> LoadEffective must seamlessly fall back to previous slot (2026.12.04.2).
	if err := os.WriteFile(filepath.Join(stateDir, "rule-bundle", "active", "rule-bundle.v1.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	lkgLoaded, lkgStatus, err := mgr.LoadEffective()
	if err != nil || lkgLoaded.Version != "2026.12.04.2" || lkgStatus.ActiveVersion != "2026.12.04.2" {
		t.Fatalf("expected fallback to previous LKG 2026.12.04.2, got loaded=%s status=%+v err=%v", lkgLoaded.Version, lkgStatus, err)
	}

	// 4. F2: Pinned version enforcement + Release Feed standalone sync.
	pin := "2026.12.04.2"
	if _, err := mgr.ApplySignedBundle(ctx, v3Raw, v3Sig, "cloud", &pin, "", ""); err == nil || err.Error() != "pinned_version_mismatch" {
		t.Fatalf("expected pinned_version_mismatch, got %v", err)
	}
	if _, err := mgr.ApplySignedBundle(ctx, v2Raw, v2Sig, "cloud", &pin, "", ""); err != nil {
		t.Fatalf("apply pinned v2 failed: %v", err)
	}

	v4Raw, v4Sig := buildSignedBundleFromSeed(t, seedDir, "2026.12.06.1", "0.9.60", signFn)
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rule-bundle.v1.json":
			_, _ = w.Write(v4Raw)
		case "/rule-bundle.v1.json.sig":
			_, _ = w.Write([]byte(v4Sig))
		default:
			http.NotFound(w, r)
		}
	}))
	defer feedSrv.Close()

	mgr.HTTPClientSetForTest(feedSrv.Client())
	if _, _, err := mgr.SyncFromReleaseFeed(ctx, feedSrv.URL, false); err == nil || err.Error() != "feed_https_required" {
		t.Fatalf("expected feed_https_required on plain http without allowInsecure, got %v", err)
	}
	updated, feedLoaded, err := mgr.SyncFromReleaseFeed(ctx, feedSrv.URL, true)
	if err != nil || !updated || feedLoaded.Version != "2026.12.06.1" || feedLoaded.Source != "release_feed" {
		t.Fatalf("SyncFromReleaseFeed failed: updated=%v ver=%s src=%s err=%v", updated, feedLoaded.Version, feedLoaded.Source, err)
	}
	updatedAgain, _, err := mgr.SyncFromReleaseFeed(ctx, feedSrv.URL, true)
	if err != nil || updatedAgain {
		t.Fatalf("expected idempotent no-op when release feed has same version, got updated=%v err=%v", updatedAgain, err)
	}
}

func (m *Manager) HTTPClientSetForTest(cli *http.Client) {
	m.mu.Lock()
	m.opts.HTTPClient = cli
	m.mu.Unlock()
}
