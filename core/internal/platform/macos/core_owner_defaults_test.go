package macos

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProjectProfileAppliesGoldenDefaultsAndTailscaleExclusion(t *testing.T) {
	profile := map[string]any{
		"mixed-port": 7890,
		"proxy-groups": []any{
			map[string]any{"name": "海外加速", "type": "select", "proxies": []any{"DIRECT"}},
		},
		"rule-providers": map[string]any{
			"geolocation-non-cn": map[string]any{"type": "file", "behavior": "domain", "format": "yaml", "path": "./geoloc.yaml"},
			"openai-domain":      map[string]any{"type": "file", "behavior": "domain", "format": "yaml", "path": "./openai.yaml"},
		},
		"rules": []any{"MATCH,海外加速"},
	}
	st := DesktopState{
		Profile:          "file:OPL-NetFleet.json",
		ControllerSecret: "secret",
		Ports:            Ports{Mixed: 17890, Controller: 19090, DNS: 11053},
	}
	proj, err := ProjectProfile(profile, st, t.TempDir(), "tun", "")
	if err != nil {
		t.Fatal(err)
	}
	if proj["tcp-concurrent"] != true || proj["unified-delay"] != true || proj["keep-alive-idle"] != 15 || proj["keep-alive-interval"] != 15 {
		t.Fatalf("missing macOS performance defaults: %+v", proj)
	}
	tunMap := proj["tun"].(map[string]any)
	if !reflect.DeepEqual(tunMap["route-exclude-address"], []string{"100.64.0.0/10"}) {
		t.Fatalf("unexpected route-exclude-address: %+v", tunMap)
	}
	if sniffer, ok := proj["sniffer"].(map[string]any); !ok || sniffer["enable"] != true {
		t.Fatalf("missing default sniffer: %+v", proj["sniffer"])
	}
	dnsMap := proj["dns"].(map[string]any)
	if dnsMap["cache-algorithm"] != "arc" || !reflect.DeepEqual(dnsMap["nameserver"], []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}) {
		t.Fatalf("unexpected golden macOS dns: %+v", dnsMap)
	}
	nsPol := dnsMap["nameserver-policy"].(map[string]any)
	if _, ok := nsPol["rule-set:openai-domain"]; !ok {
		t.Fatalf("expected overseas rule-set policy without geolocation-non-cn, got %+v", nsPol)
	}
	if _, hasGeoNonCN := nsPol["rule-set:geolocation-non-cn,openai-domain"]; hasGeoNonCN {
		t.Fatalf("geolocation-non-cn must never be placed in overseas nameserver-policy: %+v", nsPol)
	}
	if !reflect.DeepEqual(dnsMap["direct-nameserver"], []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"}) {
		t.Fatalf("unexpected direct-nameserver: %+v", dnsMap["direct-nameserver"])
	}
}

func TestProjectProfileOfflineSystemDNSAndMihomoValidation(t *testing.T) {
	runtimeDir := t.TempDir()
	profile := map[string]any{
		"mixed-port": 7890,
		"proxy-groups": []any{
			map[string]any{"name": "海外加速", "type": "select", "proxies": []any{"DIRECT"}},
		},
		"rules": []any{"MATCH,海外加速"},
	}
	st := DesktopState{
		Profile:          "subscription:custom",
		ControllerSecret: "secret",
		Ports:            Ports{Mixed: 17890, Controller: 19090, DNS: 11053},
	}
	proj, err := ProjectProfile(profile, st, runtimeDir, "tun", "")
	if err != nil {
		t.Fatal(err)
	}
	dnsMap := proj["dns"].(map[string]any)
	if !reflect.DeepEqual(dnsMap["nameserver"], []string{"system"}) {
		t.Fatalf("expected system fallback DNS for non-managed profile, got %+v", dnsMap["nameserver"])
	}

	if mihomoPath, lookErr := exec.LookPath("/opt/homebrew/bin/mihomo"); lookErr == nil {
		raw, err := marshalNoEscapeJSON(proj)
		if err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(runtimeDir, "test-config.json")
		if err := atomicWriteBytes(cfgPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(mihomoPath, "-d", runtimeDir, "-f", cfgPath, "-t").CombinedOutput()
		if err != nil {
			t.Fatalf("mihomo -t failed: %v\n%s", err, strings.TrimSpace(string(out)))
		}
	}
}
