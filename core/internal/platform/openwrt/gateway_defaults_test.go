package openwrt

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRPCClientTimeoutBounds(t *testing.T) {
	if d := rpcClientTimeout("status"); d != 15*time.Second {
		t.Fatalf("expected 15s for status, got %v", d)
	}
	if d := rpcClientTimeout("cloud_status"); d != 15*time.Second {
		t.Fatalf("expected 15s for cloud_status, got %v", d)
	}
	if d := rpcClientTimeout("enable"); d != 240*time.Second {
		t.Fatalf("expected 240s for enable, got %v", d)
	}
}

func TestRenderProfileGoldenDefaultsAndPreservation(t *testing.T) {
	baseRunner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "uci -q get netfleet.config.profile"):
			return []byte("file:OPL-NetFleet.json\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.tcp_mode"),
			strings.Contains(cmd, "uci -q get netfleet.proxy.udp_mode"):
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "ucode -S"):
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		}
		return nil, nil
	}}

	t.Run("empty mixin populates golden defaults and rule-set dns policy", func(t *testing.T) {
		root := t.TempDir()
		cfg := DefaultGatewayConfig()
		cfg.StateRoot = root
		cfg.NativeRoot = filepath.Join(root, "native")
		cfg.RunDir = filepath.Join(root, "native", "run")
		cfg.StateDir = filepath.Join(root, "native", "state")
		cfg.BackendFile = filepath.Join(root, "backend.json")
		cfg.Runner = baseRunner
		_ = os.MkdirAll(filepath.Join(cfg.NativeRoot, "profiles"), 0o700)
		_ = os.WriteFile(filepath.Join(cfg.NativeRoot, "mixin.json"), []byte(`{"dns":{"proxy-server-nameserver":["system"]}}`), 0o600)
		_ = os.WriteFile(filepath.Join(cfg.NativeRoot, "profiles", "OPL-NetFleet.json"), []byte(`{
			"mixed-port": 7890,
			"proxy-groups": [{"name":"海外加速","type":"select","proxies":["DIRECT"]}],
			"rule-providers": {
				"geolocation-non-cn":{"type":"file"},
				"gemini-domain":{"type":"file"},
				"openai-domain":{"type":"file"}
			},
			"rules":["MATCH,海外加速"]
		}`), 0o600)

		rendered, err := NewGateway(cfg).RenderProfile(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if rendered["tcp-concurrent"] != true || rendered["unified-delay"] != true || rendered["find-process-mode"] != "off" {
			t.Fatalf("missing top-level golden defaults: %+v", rendered)
		}
		if rendered["keep-alive-idle"] != 15 || rendered["keep-alive-interval"] != 15 {
			t.Fatalf("unexpected keep-alive defaults: idle=%v interval=%v", rendered["keep-alive-idle"], rendered["keep-alive-interval"])
		}
		sniffer := rendered["sniffer"].(map[string]any)
		tlsSniff := sniffer["sniff"].(map[string]any)["TLS"].(map[string]any)
		if sniffer["enable"] != true || tlsSniff["override-destination"] != true || tlsSniff["ports"] == nil {
			t.Fatalf("unexpected default sniffer: %+v", sniffer)
		}
		dnsMap := rendered["dns"].(map[string]any)
		if dnsMap["cache-algorithm"] != "arc" || len(dnsMap["nameserver"].([]any)) != 2 || len(dnsMap["default-nameserver"].([]any)) != 2 {
			t.Fatalf("unexpected golden dns fields: %+v", dnsMap)
		}
		nsPol := dnsMap["nameserver-policy"].(map[string]any)
		gotRulePol, ok := nsPol["rule-set:gemini-domain,openai-domain"].([]any)
		if !ok || !reflect.DeepEqual(gotRulePol, []any{"https://1.1.1.1/dns-query#海外加速", "https://8.8.8.8/dns-query#海外加速"}) {
			t.Fatalf("unexpected rule-set nameserver-policy: %+v", nsPol)
		}
		if _, hasGeoNonCN := nsPol["rule-set:geolocation-non-cn,gemini-domain,openai-domain"]; hasGeoNonCN {
			t.Fatalf("geolocation-non-cn must not enter nameserver-policy: %+v", nsPol)
		}
		if len(dnsMap["direct-nameserver"].([]any)) != 2 {
			t.Fatalf("expected direct-nameserver populated, got %+v", dnsMap["direct-nameserver"])
		}
	})

	t.Run("explicit mixin preserved and singular port normalized", func(t *testing.T) {
		root := t.TempDir()
		cfg := DefaultGatewayConfig()
		cfg.StateRoot = root
		cfg.NativeRoot = filepath.Join(root, "native")
		cfg.RunDir = filepath.Join(root, "native", "run")
		cfg.StateDir = filepath.Join(root, "native", "state")
		cfg.BackendFile = filepath.Join(root, "backend.json")
		cfg.Runner = baseRunner
		_ = os.MkdirAll(filepath.Join(cfg.NativeRoot, "profiles"), 0o700)
		_ = os.WriteFile(filepath.Join(cfg.NativeRoot, "mixin.json"), []byte(`{
			"find-process-mode": "strict",
			"keep-alive-idle": 30,
			"sniffer": {"enable": true, "sniff": {"TLS": {"port": ["443"], "override-destination": false}}},
			"dns": {"default-nameserver": ["198.51.100.1"], "nameserver": ["https://dns.custom.test/dns-query"]}
		}`), 0o600)
		_ = os.WriteFile(filepath.Join(cfg.NativeRoot, "profiles", "OPL-NetFleet.json"), []byte(`{"mixed-port":7890,"rules":["MATCH,DIRECT"]}`), 0o600)

		rendered, err := NewGateway(cfg).RenderProfile(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if rendered["find-process-mode"] != "strict" || rendered["keep-alive-idle"] != float64(30) {
			t.Fatalf("explicit settings overwritten: %+v", rendered)
		}
		tlsMap := rendered["sniffer"].(map[string]any)["sniff"].(map[string]any)["TLS"].(map[string]any)
		if _, hasSingular := tlsMap["port"]; hasSingular || tlsMap["ports"] == nil {
			t.Fatalf("singular sniffer port not normalized: %+v", tlsMap)
		}
		dnsMap := rendered["dns"].(map[string]any)
		if got := dnsMap["nameserver"].([]any); len(got) != 1 || got[0] != "https://dns.custom.test/dns-query" {
			t.Fatalf("explicit nameserver overwritten: %+v", got)
		}
		// Minimal profile without overseas group / rule-providers must not fabricate rule-set policy.
		nsPol := dnsMap["nameserver-policy"].(map[string]any)
		for k := range nsPol {
			if strings.HasPrefix(k, "rule-set:") {
				t.Fatalf("unexpected rule-set policy on minimal profile: %+v", nsPol)
			}
		}
	})
}
