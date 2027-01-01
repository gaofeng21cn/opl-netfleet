package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
)

func testBaseWithRuleSet(id, bundleID string) policy.BaseBundle {
	return policy.BaseBundle{
		BundleVersion: 2,
		ID:            bundleID,
		RuleProviders: map[string]map[string]any{
			id: {"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/" + id + ".mrs"},
		},
		Services: []policy.Service{
			{
				ID:            "svc-" + id,
				DisplayName:   "Svc " + id,
				BusinessGroup: "overseas",
				DefaultEgress: "overseas",
				Rules:         []string{"RULE-SET," + id},
			},
		},
	}
}

func testRulesetLock(id string, data []byte) []byte {
	sum := sha256.Sum256(data)
	doc := map[string]any{
		"rulesets": []map[string]any{
			{
				"id":         id,
				"size_bytes": len(data),
				"sha256":     hex.EncodeToString(sum[:]),
			},
		},
	}
	b, _ := json.Marshal(doc)
	return b
}

func TestConfigApplyRollbackOnReloadFailure(t *testing.T) {
	var rejectReload atomic.Bool
	rejectReload.Store(true)
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
		case "/configs":
			if rejectReload.Load() {
				http.Error(w, "candidate rejected", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer ctrl.Close()

	d := newTestDaemonForHA(t, ctrl)
	validator := filepath.Join(t.TempDir(), "validate-mihomo")
	if err := os.WriteFile(validator, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.plat.Gateway.cfg.MihomoBin = validator
	d.plat.Gateway.cfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "ucode":
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		case len(args) >= 3 && args[0] == "-q" && args[1] == "get" && args[2] == "netfleet.config.profile":
			return []byte("file:OPL-NetFleet.json\n"), nil
		default:
			return nil, nil
		}
	}}
	d.plat.Runner = d.plat.Gateway.cfg.Runner
	d.plat.MihomoClient = &reconciler.MihomoClient{BaseURL: ctrl.URL, Client: ctrl.Client()}
	subPath := filepath.Join(d.plat.SubscriptionsDir(), "p1.yaml")
	_ = os.WriteFile(subPath, []byte("proxies:\n  - {name: TW 01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: secret}\n"), 0o600)

	// Mark runtime active and seed valid base + initial policy P0.
	base := testBaseWithRuleSet("old-set", "base-v2")
	d.base = &base
	d.apiSrv.SetBaseBundle(d.base)
	oldData := []byte("OLD-MRS")
	lockV1 := testRulesetLock("old-set", oldData)
	d.plat.RulesetsLockBytes = lockV1
	_ = os.MkdirAll(d.plat.RulesetDir(), 0o700)
	_ = os.WriteFile(filepath.Join(d.plat.RulesetDir(), "old-set.mrs"), oldData, 0o600)
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	p0, _, err := d.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	p0.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "tw", Filter: "TW"}}}
	p0.Selection.RegionSwitchMarginMS = 120
	rev0, err := d.store.Write(p0, "")
	if err != nil {
		t.Fatal(err)
	}
	d.apiSrv.SetPolicyState(p0, rev0)
	d.pending.Store(true)

	// Remove old-set.mrs so compileAndReloadUnderBG fails deterministically after config_apply persists next.
	if err := os.Remove(filepath.Join(d.plat.RulesetDir(), "old-set.mrs")); err != nil {
		t.Fatal(err)
	}

	// Attempt config_apply with margin=260 while compile fails -> full rollback required.
	params, _ := json.Marshal(map[string]any{
		"revision": rev0,
		"selection": map[string]any{
			"region_switch_margin_ms": 260,
		},
	})
	if _, err := d.DispatchRPC(context.Background(), "config_apply", params); err == nil {
		t.Fatal("expected config_apply to fail when compileAndReloadUnderBG fails")
	}

	gotDisk, gotDiskRev, err := d.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if gotDiskRev != rev0 || gotDisk.Selection.RegionSwitchMarginMS != 120 {
		t.Fatalf("disk policy drifted after failed config_apply: rev=%s margin=%d want rev=%s margin=120", gotDiskRev, gotDisk.Selection.RegionSwitchMarginMS, rev0)
	}
	if d.apiSrv.Revision() != rev0 || d.apiSrv.CurrentPolicy().Selection.RegionSwitchMarginMS != 120 {
		t.Fatalf("in-memory policy drifted after failed config_apply: rev=%s margin=%d", d.apiSrv.Revision(), d.apiSrv.CurrentPolicy().Selection.RegionSwitchMarginMS)
	}
	if !d.pending.Load() {
		t.Fatal("pending dirty flag was cleared and not restored after failed config_apply")
	}
}

func TestEnsureRulesetsDefersMrsCleanupUntilCommitAndRestoresBundle(t *testing.T) {
	var rejectReload atomic.Bool
	rejectReload.Store(true)
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
		case "/configs":
			if rejectReload.Load() {
				http.Error(w, "hot reload rejected", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer ctrl.Close()

	d := newTestDaemonForHA(t, ctrl)
	validator := filepath.Join(t.TempDir(), "validate-mihomo")
	if err := os.WriteFile(validator, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.plat.Gateway.cfg.MihomoBin = validator
	d.plat.Gateway.cfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "ucode":
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		case len(args) >= 3 && args[0] == "-q" && args[1] == "get" && args[2] == "netfleet.config.profile":
			return []byte("file:OPL-NetFleet.json\n"), nil
		default:
			return nil, nil
		}
	}}
	d.plat.Runner = d.plat.Gateway.cfg.Runner
	d.plat.MihomoClient = &reconciler.MihomoClient{BaseURL: ctrl.URL, Client: ctrl.Client()}
	subPath := filepath.Join(d.plat.SubscriptionsDir(), "p1.yaml")
	_ = os.WriteFile(subPath, []byte("proxies:\n  - {name: TW 01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: secret}\n"), 0o600)

	oldData := []byte("MRS-OLD-SET")
	newData := []byte("MRS-NEW-SET")
	lockV1 := testRulesetLock("old-set", oldData)
	lockV2 := testRulesetLock("new-set", newData)

	rsDir := d.plat.RulesetDir()
	cacheDir := filepath.Join(d.plat.StateRoot, "rulesets")
	_ = os.MkdirAll(rsDir, 0o700)
	_ = os.MkdirAll(cacheDir, 0o755)
	for _, dir := range []string{rsDir, cacheDir} {
		_ = os.WriteFile(filepath.Join(dir, "old-set.mrs"), oldData, 0o600)
		_ = os.WriteFile(filepath.Join(dir, "new-set.mrs"), newData, 0o600)
	}

	// 1. EnsureRulesetsFromLock must NOT delete retired old-set.mrs during staging.
	if err := d.plat.EnsureRulesetsFromLock(context.Background(), lockV2, "", "", map[string]bool{"new-set": true}); err != nil {
		t.Fatalf("EnsureRulesetsFromLock failed: %v", err)
	}
	for _, dir := range []string{rsDir, cacheDir} {
		if _, err := os.Stat(filepath.Join(dir, "old-set.mrs")); err != nil {
			t.Fatalf("old-set.mrs was prematurely deleted from %s before reload commit: %v", dir, err)
		}
	}

	// 2. Compile + failing HotReload with retired bundle keeps old-set.mrs and restores previous bundle lock.
	baseV1 := testBaseWithRuleSet("old-set", "base-v2")
	baseV2 := testBaseWithRuleSet("new-set", "base-v2")
	d.base = &baseV1
	d.plat.RulesetsLockBytes = lockV1
	d.plat.RuleBundleVersion = "1.0.0"

	p, _, err := d.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "tw", Filter: "TW"}}}
	if _, err := d.store.Write(p, ""); err != nil {
		t.Fatal(err)
	}
	// Seed an initial valid compiled profile referencing old-set.mrs.
	if _, err := d.plat.Compile(context.Background(), p, baseV1); err != nil {
		t.Fatalf("initial compile failed: %v", err)
	}
	origProfile, err := os.ReadFile(d.plat.CompiledProfilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(origProfile, []byte("old-set.mrs")) {
		t.Fatalf("expected initial profile to reference old-set.mrs")
	}

	prevBundle := d.snapshotBundleLocked()
	d.applyLoadedBundleLocked(rulebundle.Loaded{
		Base:            baseV2,
		RulesetsLockRaw: lockV2,
		Version:         "2.0.0",
	})
	if err := d.compileAndReloadUnderBG(context.Background(), d.currentGeneration(), p, true); err == nil {
		t.Fatal("expected hot reload failure for candidate v2")
	}
	d.restoreBundleLocked(prevBundle)

	for _, dir := range []string{rsDir, cacheDir} {
		if _, err := os.Stat(filepath.Join(dir, "old-set.mrs")); err != nil {
			t.Fatalf("old-set.mrs missing from %s after failed hot reload rollback: %v", dir, err)
		}
	}
	gotProfile, err := os.ReadFile(d.plat.CompiledProfilePath())
	if err != nil || !bytes.Equal(gotProfile, origProfile) {
		t.Fatalf("compiled profile was not restored after hot reload rollback")
	}
	if d.plat.RuleBundleVersion != "1.0.0" || !bytes.Equal(d.plat.RulesetsLockBytes, lockV1) {
		t.Fatalf("bundle lock/version not restored: ver=%q", d.plat.RuleBundleVersion)
	}

	// 3. Once HotReload succeeds and commits, retired old-set.mrs is pruned while new-set.mrs remains.
	rejectReload.Store(false)
	d.applyLoadedBundleLocked(rulebundle.Loaded{
		Base:            baseV2,
		RulesetsLockRaw: lockV2,
		Version:         "2.0.0",
	})
	if err := d.compileAndReloadUnderBG(context.Background(), d.currentGeneration(), p, true); err != nil {
		t.Fatalf("expected hot reload to succeed: %v", err)
	}
	for _, dir := range []string{rsDir, cacheDir} {
		if _, err := os.Stat(filepath.Join(dir, "old-set.mrs")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected retired old-set.mrs pruned from %s after commit, err=%v", dir, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "new-set.mrs")); err != nil {
			t.Fatalf("expected active new-set.mrs preserved in %s after commit, err=%v", dir, err)
		}
	}
}
