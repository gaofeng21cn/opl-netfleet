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
	"testing"
	"time"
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
