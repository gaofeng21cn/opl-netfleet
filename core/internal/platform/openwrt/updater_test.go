package openwrt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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

func makeTestIPK(t *testing.T, pkg, ver string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	members := map[string][]byte{
		"./debian-binary":  []byte("2.0\n"),
		"./control.tar.gz": []byte("control-bytes-" + pkg + "-" + ver),
		"./data.tar.gz":    []byte("data-bytes-" + pkg + "-" + ver),
	}
	for _, name := range []string{"./debian-binary", "./control.tar.gz", "./data.tar.gz"} {
		body := members[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func withOnlyOPKGDetection(t *testing.T) {
	t.Helper()
	origLook := pkgMgrLookPath
	origStat := pkgMgrStat
	origAPKArch := apkArchFile
	origRel := openwrtReleaseFile
	t.Cleanup(func() {
		pkgMgrLookPath = origLook
		pkgMgrStat = origStat
		apkArchFile = origAPKArch
		openwrtReleaseFile = origRel
	})
	pkgMgrLookPath = func(file string) (string, error) {
		if file == "opkg" {
			return "/bin/opkg", nil
		}
		return "", errors.New("not found")
	}
	pkgMgrStat = func(name string) (os.FileInfo, error) {
		return nil, os.ErrNotExist
	}
	apkArchFile = filepath.Join(t.TempDir(), "missing-apk-arch")
	openwrtReleaseFile = filepath.Join(t.TempDir(), "missing-openwrt-release")
}

func TestUpdaterOPKGDetectArchAndInstalledVersions(t *testing.T) {
	withOnlyOPKGDetection(t)

	relPath := filepath.Join(t.TempDir(), "openwrt_release")
	if err := os.WriteFile(relPath, []byte("DISTRIB_ID='iStoreOS'\nDISTRIB_ARCH='aarch64_generic'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "opkg" && len(args) == 1 && args[0] == "print-architecture" {
			return []byte("arch all 1\narch noarch 1\narch aarch64_generic 10\narch aarch64_cortex-a53 15\n"), nil
		}
		if name == "opkg" && len(args) >= 2 && args[0] == "list-installed" {
			switch args[1] {
			case "opl-netfleet":
				return []byte("opl-netfleet-old - 0.1.0\nopl-netfleet - 0.9.75\n"), nil
			case "luci-app-netfleet":
				return []byte("luci-app-netfleet - 0.9.75\n"), nil
			case "mihomo-meta":
				return []byte("mihomo-meta - 1.19.30-r1\n"), nil
			}
		}
		return nil, errors.New("unexpected command")
	}}

	mgr, ok := detectPackageManagerWithRunner(context.Background(), runner)
	if !ok || mgr != "opkg" {
		t.Fatalf("detectPackageManagerWithRunner = (%q, %v), want (opkg, true)", mgr, ok)
	}
	if got := detectArchWithRunner(context.Background(), runner, nil); got != "aarch64_cortex-a53" {
		t.Fatalf("fallback opkg print-architecture = %q, want aarch64_cortex-a53", got)
	}
	openwrtReleaseFile = relPath
	if got := detectArchWithRunner(context.Background(), runner, nil); got != "aarch64_generic" {
		t.Fatalf("openwrt_release arch = %q, want aarch64_generic", got)
	}

	if v := installedPackageVersionWithRunner(context.Background(), runner, "opkg", "opl-netfleet"); v != "0.9.75" {
		t.Fatalf("opkg opl-netfleet version = %q, want 0.9.75", v)
	}
	if v := installedPackageVersionWithRunner(context.Background(), runner, "opkg", "mihomo-meta"); v != "1.19.30" {
		t.Fatalf("opkg mihomo-meta version = %q, want 1.19.30", v)
	}
}

func TestUpdaterOPKGUpgradeCheckStageAndRollback(t *testing.T) {
	withOnlyOPKGDetection(t)

	relPath := filepath.Join(t.TempDir(), "openwrt_release")
	if err := os.WriteFile(relPath, []byte("DISTRIB_ARCH='aarch64_generic'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openwrtReleaseFile = relPath

	oplIPK := makeTestIPK(t, "opl-netfleet", "0.9.76")
	luciIPK := makeTestIPK(t, "luci-app-netfleet", "0.9.76")
	oplSum := sha256.Sum256(oplIPK)
	luciSum := sha256.Sum256(luciIPK)
	badIPK := []byte("not-a-valid-ipk")
	badSum := sha256.Sum256(badIPK)

	manifestDoc := map[string]any{
		"schema":            "opl-netfleet-package-manifest.v3",
		"delivery_model":    "direct-binary",
		"package_version":   "0.9.76",
		"package_format":    "apk",
		"package_arch":      "aarch64_generic",
		"build_target_arch": "aarch64_generic",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet-0.9.76.apk", "sha256": strings.Repeat("a", 64), "size": 10, "version": "0.9.76"},
			{"package": "luci-app-netfleet", "name": "luci-app-netfleet-0.9.76.apk", "sha256": strings.Repeat("b", 64), "size": 10, "version": "0.9.76"},
		},
		"ipk_artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet_0.9.76_aarch64_generic.ipk", "package_arch": "aarch64_generic", "sha256": hex.EncodeToString(oplSum[:]), "size": len(oplIPK), "version": "0.9.76"},
			{"package": "luci-app-netfleet", "name": "luci-app-netfleet_0.9.76_all.ipk", "package_arch": "all", "sha256": hex.EncodeToString(luciSum[:]), "size": len(luciIPK), "version": "0.9.76"},
		},
		"ipk_artifact_files": map[string]string{
			"opl-netfleet":      "opl-netfleet_0.9.76_aarch64_generic.ipk",
			"luci-app-netfleet": "luci-app-netfleet_0.9.76_all.ipk",
		},
	}
	apkOnlyManifest := map[string]any{
		"schema":          "opl-netfleet-package-manifest.v3",
		"package_version": "0.9.76",
		"package_format":  "apk",
		"artifacts":       manifestDoc["artifacts"],
	}

	serveAPKOnly := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			doc := manifestDoc
			if serveAPKOnly {
				doc = apkOnlyManifest
			}
			b, _ := json.Marshal(doc)
			_, _ = w.Write(b)
		case "/opl-netfleet_0.9.76_aarch64_generic.ipk":
			_, _ = w.Write(oplIPK)
		case "/luci-app-netfleet_0.9.76_all.ipk":
			_, _ = w.Write(luciIPK)
		case "/corrupt_0.9.76_aarch64_generic.ipk":
			_, _ = w.Write(badIPK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)
	_ = os.WriteFile(filepath.Join(stateRoot, "release-feed.json"), []byte(`{"schema":"opl-netfleet-release-feed.v1","url":"`+srv.URL+`","allow_insecure":true}`), 0o600)

	var opkgCalls [][]string
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name != "opkg" {
			return nil, errors.New("unexpected binary " + name)
		}
		if len(args) >= 2 && args[0] == "list-installed" {
			switch args[1] {
			case "opl-netfleet":
				return []byte("opl-netfleet - 0.9.75\n"), nil
			case "luci-app-netfleet":
				return []byte("luci-app-netfleet - 0.9.75\n"), nil
			}
			return nil, nil
		}
		opkgCalls = append(opkgCalls, append([]string{name}, args...))
		return []byte("Upgrading\n"), nil
	}}

	d, err := NewDaemon(DaemonOptions{
		Version:    "0.9.75",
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
		t.Fatalf("opkg upgradeCheck failed: %v", err)
	}
	if res["supported"] != true || res["package_manager"] != "opkg" || res["architecture"] != "aarch64_generic" {
		t.Fatalf("unexpected components_get header: supported=%v mgr=%v arch=%v", res["supported"], res["package_manager"], res["architecture"])
	}
	comps := res["components"].([]map[string]any)
	if comps[0]["available_version"] != "0.9.76" || comps[0]["update_available"] != true {
		t.Fatalf("expected 0.9.76 update available for opkg, got %+v", comps[0])
	}

	var parsedMan releaseManifestDoc
	rawMan, _ := json.Marshal(manifestDoc)
	_ = json.Unmarshal(rawMan, &parsedMan)
	targets := selectUpgradeTargetsForPkgMgr(parsedMan, "opkg", "aarch64_generic", "netfleet")
	if len(targets) != 2 || targets[0].Package != "opl-netfleet" {
		t.Fatalf("expected opl-netfleet ordered first, got %+v", targets)
	}

	stageDir := t.TempDir()
	staged, err := stageAndVerifyArtifactsForPkgMgrWith(context.Background(), gwCfg.Runner, "opkg", d.readReleaseFeed(), srv.Client(), stageDir, targets)
	if err != nil {
		t.Fatalf("stageAndVerifyArtifactsForPkgMgrWith failed: %v", err)
	}
	if len(staged) != 2 || filepath.Base(staged[0]) != "opl-netfleet_0.9.76_aarch64_generic.ipk" {
		t.Fatalf("unexpected staged IPKs: %v", staged)
	}

	_, corruptErr := stageAndVerifyArtifactsForPkgMgrWith(context.Background(), gwCfg.Runner, "opkg", d.readReleaseFeed(), srv.Client(), t.TempDir(), []releaseManifestArtifact{
		{Package: "opl-netfleet", Name: "corrupt_0.9.76_aarch64_generic.ipk", SHA256: hex.EncodeToString(badSum[:]), Size: int64(len(badIPK)), Version: "0.9.76"},
	})
	if corruptErr == nil || !strings.Contains(corruptErr.Error(), "ipk verify failed") {
		t.Fatalf("expected ipk verify failure on corrupt ipk, got %v", corruptErr)
	}

	prevLockPath := operatorLockPath
	operatorLockPath = filepath.Join(t.TempDir(), "operator.lock")
	t.Cleanup(func() { operatorLockPath = prevLockPath })

	prevDir := filepath.Join(stateRoot, "upgrade-cache", "previous")
	_ = os.MkdirAll(prevDir, 0o700)
	_ = os.WriteFile(filepath.Join(prevDir, "luci-app-netfleet_0.9.75_all.ipk"), luciIPK, 0o600)
	_ = os.WriteFile(filepath.Join(prevDir, "opl-netfleet_0.9.75_aarch64_generic.ipk"), oplIPK, 0o600)
	rbRes, err := d.upgradeRollback(context.Background())
	if err != nil || rbRes["rolled_back"] != true {
		t.Fatalf("opkg upgradeRollback failed: res=%v err=%v", rbRes, err)
	}
	if len(opkgCalls) != 1 {
		t.Fatalf("expected 1 opkg rollback call, got %v", opkgCalls)
	}
	wantPrefix := []string{"opkg", "install", "--force-downgrade", "--force-reinstall",
		filepath.Join(prevDir, "opl-netfleet_0.9.75_aarch64_generic.ipk"),
		filepath.Join(prevDir, "luci-app-netfleet_0.9.75_all.ipk"),
	}
	if !reflect.DeepEqual(opkgCalls[0], wantPrefix) {
		t.Fatalf("unexpected opkg rollback invocation: got %v want %v", opkgCalls[0], wantPrefix)
	}

	serveAPKOnly = true
	if _, err := d.upgradeCheck(context.Background()); err == nil || !strings.Contains(err.Error(), "opkg_artifacts_unavailable") {
		t.Fatalf("expected opkg_artifacts_unavailable on APK-only manifest, got %v", err)
	}
}

func TestRunUpgradeCommitPreservesPreviousAndRollbackMutex(t *testing.T) {
	prevLockPath := operatorLockPath
	prevWorkRoot := upgradeWorkRoot
	prevRunner := upgradeCommitRunner
	prevSock := upgradeHealthSocket
	prevTimeout := upgradeHealthTimeout
	prevPoll := upgradeHealthPoll
	prevLookPath := pkgMgrLookPath
	prevStat := pkgMgrStat
	t.Cleanup(func() {
		operatorLockPath = prevLockPath
		upgradeWorkRoot = prevWorkRoot
		upgradeCommitRunner = prevRunner
		upgradeHealthSocket = prevSock
		upgradeHealthTimeout = prevTimeout
		upgradeHealthPoll = prevPoll
		pkgMgrLookPath = prevLookPath
		pkgMgrStat = prevStat
	})

	operatorLockPath = filepath.Join(t.TempDir(), "operator.lock")
	upgradeWorkRoot = filepath.Join(t.TempDir(), "upgrade-work")
	upgradeHealthTimeout = 120 * time.Millisecond
	upgradeHealthPoll = 20 * time.Millisecond
	pkgMgrLookPath = func(file string) (string, error) {
		if file == "opkg" {
			return "/bin/opkg", nil
		}
		return "", errors.New("not found")
	}
	pkgMgrStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	sockDir, err := os.MkdirTemp("", "nf-upg-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "d.sock")
	upgradeHealthSocket = sockPath

	healthStatus := http.StatusOK
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(healthStatus)
	})
	dSrv := &http.Server{Handler: healthMux}
	ln, err := listenPrivateUnixSocket(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = dSrv.Serve(ln) }()
	t.Cleanup(func() { _ = dSrv.Close(); _ = ln.Close() })

	var calls [][]string
	upgradeCommitRunner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" {
			return nil, errors.New("apk not available")
		}
		calls = append(calls, append([]string{name}, args...))
		return []byte("ok\n"), nil
	}}

	stateDir := t.TempDir()
	_ = saveUpdaterPolicy(stateDir, UpdaterPolicy{Mode: "manual", PreviousVersion: "1.4.2"})
	curDir := filepath.Join(stateDir, "upgrade-cache", "current")
	prevDir := filepath.Join(stateDir, "upgrade-cache", "previous")
	_ = os.MkdirAll(curDir, 0o700)
	vOldData := []byte("pkg-1.4.2")
	vNewData := []byte("pkg-1.4.3")
	vOldPath := filepath.Join(curDir, "opl-netfleet_1.4.2_aarch64_generic.ipk")
	if err := os.WriteFile(vOldPath, vOldData, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Healthy upgrade 1.4.2 -> 1.4.3 keeps 1.4.2 in previous/ and records 1.4.3 in current/.
	stageDir := t.TempDir()
	vNewPath := filepath.Join(stageDir, "opl-netfleet_1.4.3_aarch64_generic.ipk")
	if err := os.WriteFile(vNewPath, vNewData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunUpgradeCommit(context.Background(), "op-1", stageDir, stateDir, "netfleet", "1.4.3"); err != nil {
		t.Fatalf("RunUpgradeCommit healthy failed: %v", err)
	}
	gotPrev, err := os.ReadFile(filepath.Join(prevDir, "opl-netfleet_1.4.2_aarch64_generic.ipk"))
	if err != nil || string(gotPrev) != string(vOldData) {
		t.Fatalf("previous/ must retain V_old 1.4.2, got %q err=%v", gotPrev, err)
	}
	if _, err := os.Stat(filepath.Join(prevDir, "opl-netfleet_1.4.3_aarch64_generic.ipk")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous/ must NOT contain newly installed V_new 1.4.3, err=%v", err)
	}
	gotCur, err := os.ReadFile(filepath.Join(curDir, "opl-netfleet_1.4.3_aarch64_generic.ipk"))
	if err != nil || string(gotCur) != string(vNewData) {
		t.Fatalf("current/ must record V_new 1.4.3, got %q err=%v", gotCur, err)
	}

	// 2. Reinstalling the same 1.4.3 package must not overwrite previous/ (still 1.4.2).
	if err := RunUpgradeCommit(context.Background(), "op-reinstall", stageDir, stateDir, "netfleet", "1.4.3"); err != nil {
		t.Fatalf("RunUpgradeCommit reinstall failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(prevDir, "opl-netfleet_1.4.2_aarch64_generic.ipk")); err != nil {
		t.Fatalf("reinstall overwrote previous/ 1.4.2: %v", err)
	}

	// 3. Unhealthy upgrade 1.4.3 -> 1.4.4 rolls back to 1.4.3 (the prior running package in previous/).
	healthStatus = http.StatusServiceUnavailable
	stageV4 := t.TempDir()
	if err := os.WriteFile(filepath.Join(stageV4, "opl-netfleet_1.4.4_aarch64_generic.ipk"), []byte("pkg-1.4.4"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls = nil
	if err := RunUpgradeCommit(context.Background(), "op-fail", stageV4, stateDir, "netfleet", "1.4.4"); err == nil || err.Error() != "post_upgrade_health_timeout_restored" {
		t.Fatalf("expected post_upgrade_health_timeout_restored, got %v", err)
	}
	if len(calls) != 2 || !strings.Contains(strings.Join(calls[1], " "), "opl-netfleet_1.4.3_aarch64_generic.ipk") {
		t.Fatalf("expected rollback to install V_old 1.4.3, got calls=%v", calls)
	}

	// 4. upgradeRollback and components_rollback RPC must hold operatorLockPath and return mutation_busy when contended.
	_ = os.WriteFile(filepath.Join(stateDir, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateDir
	gwCfg.BackendFile = filepath.Join(stateDir, "backend.json")
	gwCfg.Runner = upgradeCommitRunner
	d, err := NewDaemon(DaemonOptions{Version: "1.4.4", StateDir: stateDir, SocketPath: filepath.Join(t.TempDir(), "nf.sock"), GatewayCfg: &gwCfg})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	lockFd, err := acquireOperatorLock()
	if err != nil {
		t.Fatalf("acquireOperatorLock: %v", err)
	}
	if _, err := d.upgradeRollback(context.Background()); err == nil || err.Error() != "mutation_busy" {
		releaseOperatorLock(lockFd)
		t.Fatalf("expected upgradeRollback mutation_busy while operator lock held, got %v", err)
	}
	if _, err := d.DispatchRPC(context.Background(), "components_rollback", nil); err == nil || err.Error() != "mutation_busy" {
		releaseOperatorLock(lockFd)
		t.Fatalf("expected components_rollback RPC mutation_busy while operator lock held, got %v", err)
	}
	releaseOperatorLock(lockFd)
	calls = nil
	if res, err := d.upgradeRollback(context.Background()); err != nil || res["rolled_back"] != true {
		t.Fatalf("expected upgradeRollback success after lock release, res=%v err=%v", res, err)
	}
	if len(calls) != 1 || !strings.Contains(strings.Join(calls[0], " "), "opl-netfleet_1.4.3_aarch64_generic.ipk") {
		t.Fatalf("expected rollback to install 1.4.3 after lock release, calls=%v", calls)
	}
}

func TestDeriveMirrorFeedURLAndDisableFlag(t *testing.T) {
	t.Setenv("OPL_DISABLE_MIRROR", "")
	t.Setenv("OPL_MIRROR_BASE_URL", "")
	t.Setenv("OPL_DL_MIRROR_BASE_URL", "")

	canonical := "https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download"
	got := deriveMirrorFeedURL(canonical)
	want := "https://dl.medopl.com/netfleet-releases/latest/download"
	if got != want {
		t.Fatalf("deriveMirrorFeedURL=%q want=%q", got, want)
	}

	bases, err := allowedFeedURLs(releaseFeedConfig{URL: canonical})
	if err != nil {
		t.Fatalf("allowedFeedURLs failed: %v", err)
	}
	if !reflect.DeepEqual(bases, []string{want, canonical}) {
		t.Fatalf("expected mirror before canonical fallback, got %v", bases)
	}

	customFB := "https://backup.example.test/netfleet"
	basesWithFB, err := allowedFeedURLs(releaseFeedConfig{URL: canonical, FallbackURLs: []string{customFB}})
	if err != nil {
		t.Fatalf("allowedFeedURLs with explicit fallbacks failed: %v", err)
	}
	if !reflect.DeepEqual(basesWithFB, []string{canonical, customFB, want}) {
		t.Fatalf("expected explicit priority with mirror appended, got %v", basesWithFB)
	}

	t.Setenv("OPL_MIRROR_BASE_URL", "https://mirror.example.test/")
	if gotCustom := deriveMirrorFeedURL(canonical); gotCustom != "https://mirror.example.test/netfleet-releases/latest/download" {
		t.Fatalf("expected OPL_MIRROR_BASE_URL override, got %q", gotCustom)
	}

	t.Setenv("OPL_MIRROR_BASE_URL", "http://insecure.example.test")
	if gotBad := deriveMirrorFeedURL(canonical); gotBad != "" {
		t.Fatalf("expected non-HTTPS OPL_MIRROR_BASE_URL rejected, got %q", gotBad)
	}

	t.Setenv("OPL_MIRROR_BASE_URL", "https://mirror.example.test")
	t.Setenv("OPL_DISABLE_MIRROR", "1")
	if gotDisabled := deriveMirrorFeedURL(canonical); gotDisabled != "" {
		t.Fatalf("expected OPL_DISABLE_MIRROR=1 to disable mirror, got %q", gotDisabled)
	}
	basesDisabled, err := allowedFeedURLs(releaseFeedConfig{URL: canonical})
	if err != nil || !reflect.DeepEqual(basesDisabled, []string{canonical}) {
		t.Fatalf("expected only canonical when mirror disabled, got %v err=%v", basesDisabled, err)
	}
}

func TestFetchFeedManifestFastestPicksFastestSource(t *testing.T) {
	manifest, _ := json.Marshal(map[string]any{
		"schema":          "opl-netfleet-package-manifest.v3",
		"package_version": "1.3.4",
		"package_format":  "apk",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": "opl-netfleet-1.3.4.apk", "sha256": strings.Repeat("a", 64), "size": 4, "version": "1.3.4"},
		},
	})
	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest.json" {
			_, _ = w.Write(manifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer fastSrv.Close()

	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(450 * time.Millisecond):
			if r.URL.Path == "/manifest.json" {
				_, _ = w.Write(manifest)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer slowSrv.Close()

	for _, tc := range []struct {
		name      string
		primary   string
		fallbacks []string
	}{
		{name: "slow-first", primary: slowSrv.URL, fallbacks: []string{fastSrv.URL}},
		{name: "fast-first", primary: fastSrv.URL, fallbacks: []string{slowSrv.URL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feed := releaseFeedConfig{
				URL:           tc.primary,
				FallbackURLs:  tc.fallbacks,
				AllowInsecure: true,
			}
			start := time.Now()
			_, man, winner, code, err := fetchFeedManifestFastest(context.Background(), fastSrv.Client(), feed, 1<<20)
			elapsed := time.Since(start)
			if err != nil || code != http.StatusOK {
				t.Fatalf("fetchFeedManifestFastest failed: code=%d err=%v", code, err)
			}
			if man.PackageVersion != "1.3.4" || winner != fastSrv.URL {
				t.Fatalf("unexpected winner=%q version=%q", winner, man.PackageVersion)
			}
			if elapsed >= 300*time.Millisecond {
				t.Fatalf("expected race to pick fast server before slow server (elapsed=%v)", elapsed)
			}
			ordered := prioritizeFeedBase(feed, winner)
			if ordered.URL != fastSrv.URL || !reflect.DeepEqual(ordered.FallbackURLs, []string{slowSrv.URL}) {
				t.Fatalf("prioritizeFeedBase mismatch: url=%q fallbacks=%v", ordered.URL, ordered.FallbackURLs)
			}
		})
	}
}

func TestStageArtifactsFallsBackWhenWinnerFails(t *testing.T) {
	apkBytes := []byte("verified-apk-payload-1.3.4")
	sum := sha256.Sum256(apkBytes)
	pkgName := "opl-netfleet-1.3.4.apk"

	manifest, _ := json.Marshal(map[string]any{
		"schema":          "opl-netfleet-package-manifest.v3",
		"package_version": "1.3.4",
		"package_format":  "apk",
		"artifacts": []map[string]any{
			{"package": "opl-netfleet", "name": pkgName, "sha256": hex.EncodeToString(sum[:]), "size": len(apkBytes), "version": "1.3.4"},
		},
	})

	fastManifestFailingArtifactSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = w.Write(manifest)
		case "/" + pkgName:
			http.Error(w, "mirror upstream transient error", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fastManifestFailingArtifactSrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(150 * time.Millisecond):
				_, _ = w.Write(manifest)
			}
		case "/" + pkgName:
			_, _ = w.Write(apkBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fallbackSrv.Close()

	feed := releaseFeedConfig{
		URL:           fallbackSrv.URL,
		FallbackURLs:  []string{fastManifestFailingArtifactSrv.URL},
		AllowInsecure: true,
	}
	_, _, winner, _, err := fetchFeedManifestFastest(context.Background(), fastManifestFailingArtifactSrv.Client(), feed, 1<<20)
	if err != nil {
		t.Fatalf("fetchFeedManifestFastest failed: %v", err)
	}
	if winner != fastManifestFailingArtifactSrv.URL {
		t.Fatalf("expected fast manifest server to win race, got %q", winner)
	}
	orderedFeed := prioritizeFeedBase(feed, winner)

	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "apk" && len(args) == 2 && args[0] == "verify" {
			return []byte("OK\n"), nil
		}
		return nil, errors.New("unexpected command")
	}}
	stageDir := t.TempDir()
	staged, err := stageAndVerifyArtifactsForPkgMgrWith(context.Background(), runner, "apk", orderedFeed, fastManifestFailingArtifactSrv.Client(), stageDir, []releaseManifestArtifact{
		{Package: "opl-netfleet", Name: pkgName, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(apkBytes)), Version: "1.3.4"},
	})
	if err != nil {
		t.Fatalf("expected stage fallback to succeed, got %v", err)
	}
	if len(staged) != 1 {
		t.Fatalf("expected 1 staged file, got %v", staged)
	}
	gotBytes, rerr := os.ReadFile(staged[0])
	if rerr != nil || !bytes.Equal(gotBytes, apkBytes) {
		t.Fatalf("staged payload mismatch: err=%v len=%d", rerr, len(gotBytes))
	}
}

func TestFetchFeedBytesIdleWatchdogAndSlowSteadyStream(t *testing.T) {
	prevIdle := feedReadIdleTimeout
	feedReadIdleTimeout = 150 * time.Millisecond
	t.Cleanup(func() { feedReadIdleTimeout = prevIdle })

	t.Run("stalled stream fails over promptly", func(t *testing.T) {
		stalledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-header-"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		}))
		defer stalledSrv.Close()

		healthyPayload := []byte("healthy-fallback-apk-payload")
		healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(healthyPayload)
		}))
		defer healthySrv.Close()

		feed := releaseFeedConfig{
			URL:           stalledSrv.URL,
			FallbackURLs:  []string{healthySrv.URL},
			AllowInsecure: true,
		}
		start := time.Now()
		got, code, err := fetchFeedBytes(context.Background(), stalledSrv.Client(), feed, "pkg.apk", 1<<20)
		elapsed := time.Since(start)
		if err != nil || code != http.StatusOK {
			t.Fatalf("expected fallback after stalled stream, code=%d err=%v", code, err)
		}
		if !bytes.Equal(got, healthyPayload) {
			t.Fatalf("unexpected payload %q want %q", got, healthyPayload)
		}
		if elapsed >= 1*time.Second {
			t.Fatalf("expected stalled stream cutover under 1s, took %v", elapsed)
		}
	})

	t.Run("slow steady stream resets idle watchdog", func(t *testing.T) {
		chunk := bytes.Repeat([]byte("z"), 32)
		const numChunks = 8
		steadySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			for i := 0; i < numChunks; i++ {
				if _, werr := w.Write(chunk); werr != nil {
					return
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}))
		defer steadySrv.Close()

		feed := releaseFeedConfig{
			URL:           steadySrv.URL,
			AllowInsecure: true,
		}
		got, code, err := fetchFeedBytes(context.Background(), steadySrv.Client(), feed, "slow.apk", 1<<20)
		if err != nil || code != http.StatusOK {
			t.Fatalf("expected slow steady stream to succeed across idle window, code=%d err=%v", code, err)
		}
		want := bytes.Repeat(chunk, numChunks)
		if !bytes.Equal(got, want) {
			t.Fatalf("payload len=%d want=%d", len(got), len(want))
		}
	})
}
