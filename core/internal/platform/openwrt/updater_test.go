package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
)

func TestUpdaterPolicyAndFeedCheck(t *testing.T) {
	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	apkPayload := []byte("fake-apk-archive")
	sum := sha256.Sum256(apkPayload)
	manifest, _ := json.Marshal(map[string]any{
		"schema":          "opl-netfleet-package-manifest.v3",
		"package_version": "0.9.53",
		"package_format":  "apk",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet-0.9.53.apk", "sha256": hex.EncodeToString(sum[:]), "size": len(apkPayload), "version": "0.9.53"},
		},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = w.Write(manifest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_ = os.WriteFile(filepath.Join(stateRoot, "release-feed.json"), []byte(`{"schema":"opl-netfleet-release-feed.v1","url":"`+srv.URL+`","allow_insecure":true}`), 0o600)

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" && len(args) >= 2 && args[0] == "info" && args[1] == "-e" {
			return []byte(args[2] + "-0.9.52\n"), nil
		}
		return nil, nil
	}}
	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.52",
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()
	d.plat.HTTPClient = srv.Client()

	res, err := d.upgradeCheck(context.Background())
	if err != nil {
		t.Fatalf("upgradeCheck failed: %v", err)
	}
	comps := res["components"].([]map[string]any)
	if comps[0]["available_version"] != "0.9.53" || comps[0]["update_available"] != true {
		t.Fatalf("expected 0.9.53 update_available=true, got %+v", comps[0])
	}

	if _, err := d.upgradePolicySet(json.RawMessage(`{"mode":"auto_patch","window_start":"02:00","window_end":"04:30","check_interval_seconds":7200}`)); err != nil {
		t.Fatalf("upgradePolicySet failed: %v", err)
	}
	pol := loadUpdaterPolicy(stateRoot)
	if pol.Mode != "auto_patch" || pol.WindowStart != "02:00" || pol.WindowEnd != "04:30" {
		t.Fatalf("unexpected updater policy: %+v", pol)
	}
	if !isPatchOrMinorUpgrade("0.9.52", "0.9.53") || isPatchOrMinorUpgrade("0.9.52", "1.0.0") {
		t.Fatalf("isPatchOrMinorUpgrade mismatch")
	}
	if !withinWindowHHMM(time.Date(2026, 1, 1, 3, 15, 0, 0, time.Local), "02:00", "04:30") {
		t.Fatalf("withinWindowHHMM failed")
	}
}

func TestUpdaterSelectsArchVariantManifest(t *testing.T) {
	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	primarySum := sha256.Sum256([]byte("primary"))
	variantSum := sha256.Sum256([]byte("variant"))
	manifest, _ := json.Marshal(map[string]any{
		"schema":            "opl-netfleet-package-manifest.v3",
		"package_version":   "0.9.53",
		"package_format":    "apk",
		"package_arch":      "aarch64_generic",
		"build_target_arch": "aarch64_generic",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet-0.9.53.apk", "sha256": hex.EncodeToString(primarySum[:]), "size": 7, "version": "0.9.53"},
		},
		"arch_variants": map[string]any{
			"aarch64_cortex-a53": map[string]any{
				"package_arch": "aarch64_cortex-a53",
				"artifacts": []map[string]any{
					{"package": "opl-netfleet", "name": "opl-netfleet-0.9.53-aarch64_cortex-a53.apk", "canonical_name": "opl-netfleet-0.9.53.apk", "package_arch": "aarch64_cortex-a53", "sha256": hex.EncodeToString(variantSum[:]), "size": 7, "version": "0.9.54"},
				},
			},
		},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest.json" {
			_, _ = w.Write(manifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	_ = os.WriteFile(filepath.Join(stateRoot, "release-feed.json"), []byte(`{"schema":"opl-netfleet-release-feed.v1","url":"`+srv.URL+`","allow_insecure":true}`), 0o600)

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" && len(args) == 1 && args[0] == "--print-arch" {
			return []byte("aarch64_cortex-a53\n"), nil
		}
		if name == "apk" && len(args) >= 2 && args[0] == "info" && args[1] == "-e" {
			return []byte(args[2] + "-0.9.52\n"), nil
		}
		return nil, nil
	}}
	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.52",
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()
	d.plat.HTTPClient = srv.Client()

	res, err := d.upgradeCheck(context.Background())
	if err != nil {
		t.Fatalf("upgradeCheck failed: %v", err)
	}
	comps := res["components"].([]map[string]any)
	if comps[0]["available_version"] != "0.9.54" {
		t.Fatalf("expected arch variant version 0.9.54, got %+v", comps[0])
	}
}

func TestUpdaterDetectArchFromFileAndListVersions(t *testing.T) {
	origArchFile := apkArchFile
	defer func() { apkArchFile = origArchFile }()

	archPath := filepath.Join(t.TempDir(), "arch")
	if err := os.WriteFile(archPath, []byte("aarch64_cortex-a53\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	apkArchFile = archPath

	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" && len(args) == 1 && args[0] == "--print-arch" {
			return []byte("aarch64\n"), nil
		}
		if name == "apk" && len(args) >= 2 && args[0] == "info" && args[1] == "-e" {
			// OpenWrt 25.12 apk info -e prints bare package name without version.
			return []byte(args[2] + "\n"), nil
		}
		if name == "apk" && len(args) >= 2 && args[0] == "list" && args[1] == "-I" {
			switch args[2] {
			case "opl-netfleet":
				return []byte("opl-netfleet-core-0.9.99 aarch64_cortex-a53 {other}\nopl-netfleet-0.9.54 aarch64_cortex-a53 {feeds/base/opl-netfleet} (GPL-3.0-only) [installed]\n"), nil
			case "luci-app-netfleet":
				return []byte("luci-app-netfleet-0.9.54 noarch {feeds/base/luci-app-netfleet} (MIT) [installed]\n"), nil
			case "mihomo-meta":
				return []byte("mihomo-meta-1.19.30-r1 aarch64_cortex-a53 {feeds/base/mihomo-meta} (GPL-3.0-or-later) [installed]\n"), nil
			}
		}
		return nil, nil
	}}
	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.54",
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()

	comps := d.componentsGet(context.Background())
	if comps["architecture"] != "aarch64_cortex-a53" {
		t.Fatalf("expected /etc/apk/arch override aarch64_cortex-a53, got %v", comps["architecture"])
	}
	items := comps["components"].([]map[string]any)
	want := map[string]string{
		"netfleet": "0.9.54",
		"luci":     "0.9.54",
		"mihomo":   "1.19.30",
	}
	for _, it := range items {
		id := it["id"].(string)
		if it["installed_version"] != want[id] {
			t.Fatalf("component %s installed_version = %v, want %s", id, it["installed_version"], want[id])
		}
	}
}

func TestUpdaterFallbackMirrorAndParallelStageVerify(t *testing.T) {
	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	apkA := []byte("apk-payload-opl-netfleet")
	apkB := []byte("apk-payload-luci")
	sumA := sha256.Sum256(apkA)
	sumB := sha256.Sum256(apkB)

	manifestBytes, _ := json.Marshal(map[string]any{
		"schema":          "opl-netfleet-package-manifest.v3",
		"package_version": "0.9.74",
		"package_format":  "apk",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet-0.9.74.apk", "sha256": hex.EncodeToString(sumA[:]), "size": len(apkA), "version": "0.9.74"},
			{"package": "luci-app-netfleet", "name": "luci-app-netfleet-0.9.74.apk", "sha256": hex.EncodeToString(sumB[:]), "size": len(apkB), "version": "0.9.74"},
		},
	})

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream overloaded", http.StatusServiceUnavailable)
	}))
	defer primarySrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = w.Write(manifestBytes)
		case "/opl-netfleet-0.9.74.apk":
			_, _ = w.Write(apkA)
		case "/luci-app-netfleet-0.9.74.apk":
			_, _ = w.Write(apkB)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fallbackSrv.Close()

	feedCfg, _ := json.Marshal(map[string]any{
		"schema":         "opl-netfleet-release-feed.v1",
		"url":            primarySrv.URL,
		"fallback_urls":  []string{fallbackSrv.URL},
		"allow_insecure": true,
	})
	_ = os.WriteFile(filepath.Join(stateRoot, "release-feed.json"), feedCfg, 0o600)

	var verified []string
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" && len(args) >= 2 && args[0] == "verify" {
			verified = append(verified, filepath.Base(args[1]))
		}
		if name == "apk" && len(args) >= 2 && args[0] == "list" {
			return []byte("opl-netfleet-0.9.73 aarch64_generic [installed]\n"), nil
		}
		return nil, nil
	}}
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = runner

	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.73",
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()
	d.plat.HTTPClient = fallbackSrv.Client()

	res, err := d.upgradeCheck(context.Background())
	if err != nil {
		t.Fatalf("upgradeCheck fallback failed: %v", err)
	}
	comps := res["components"].([]map[string]any)
	if comps[0]["available_version"] != "0.9.74" || comps[0]["update_available"] != true {
		t.Fatalf("unexpected component status from fallback: %+v", comps[0])
	}

	stageDir := t.TempDir()
	feed := d.readReleaseFeed()
	targets := []releaseManifestArtifact{
		{Package: "opl-netfleet", Name: "opl-netfleet-0.9.74.apk", SHA256: hex.EncodeToString(sumA[:]), Size: int64(len(apkA)), Version: "0.9.74"},
		{Package: "luci-app-netfleet", Name: "luci-app-netfleet-0.9.74.apk", SHA256: hex.EncodeToString(sumB[:]), Size: int64(len(apkB)), Version: "0.9.74"},
	}
	staged, err := stageAndVerifyArtifactsWith(context.Background(), runner, feed, fallbackSrv.Client(), stageDir, targets)
	if err != nil {
		t.Fatalf("parallel stageAndVerifyArtifactsWith failed: %v", err)
	}
	if len(staged) != 2 || len(verified) != 2 {
		t.Fatalf("expected 2 staged and verified APKs, got staged=%v verified=%v", staged, verified)
	}
	if data, rerr := os.ReadFile(staged[0]); rerr != nil || string(data) != string(apkA) {
		t.Fatalf("staged payload mismatch: %v", rerr)
	}
}

func TestDaemonNeedsPostUpgradeRecompileAndUpdaterSummary(t *testing.T) {
	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")

	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.74",
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()

	d.plat.BuildCommit = "abc123"
	d.plat.RuleBundleVersion = "2026.12.06.2"
	d.manifest = &compiler.Manifest{
		BuiltByVersion:    "0.9.73",
		BuiltByCommit:     "old000",
		RuleBundleVersion: "2026.12.06.1",
	}
	if !d.needsPostUpgradeRecompileLocked() {
		t.Fatal("expected recompile needed on version mismatch")
	}

	d.manifest.BuiltByVersion = "0.9.74"
	if !d.needsPostUpgradeRecompileLocked() {
		t.Fatal("expected recompile needed on commit mismatch")
	}

	d.manifest.BuiltByCommit = "abc123"
	if !d.needsPostUpgradeRecompileLocked() {
		t.Fatal("expected recompile needed on rule bundle mismatch")
	}

	d.manifest.RuleBundleVersion = "2026.12.06.2"
	if d.needsPostUpgradeRecompileLocked() {
		t.Fatal("did not expect recompile when version, commit, and bundle all match")
	}

	_ = saveUpdaterPolicy(stateRoot, UpdaterPolicy{
		Mode:             "auto_patch",
		AvailableVersion: "0.9.75",
		LastOp: &UpgradeOpStatus{
			ID:     "upg-1",
			State:  "succeeded",
			Target: "0.9.74",
		},
	})
	summary := d.updaterStatusSummary()
	if summary["available_version"] != "0.9.75" || !strings.Contains(string(marshalMust(summary)), `"succeeded"`) {
		t.Fatalf("unexpected updater summary: %+v", summary)
	}
}
