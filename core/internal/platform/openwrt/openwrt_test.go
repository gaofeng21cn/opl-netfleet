package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []string
	fn    func(name string, args ...string) ([]byte, error)
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(name, args...)
	}
	return nil, nil
}

func TestSyncKernelBypassUCI(t *testing.T) {
	var bypass, dscp string
	var directV4, directV6 []string
	cgroups := "'services/dnsmasq' 'services/netbird'"
	removeFirst := func(list []string, val string) []string {
		idx := slices.Index(list, val)
		if idx < 0 {
			return list
		}
		return append(list[:idx], list[idx+1:]...)
	}
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case cmd == "uci -q get netfleet.proxy.tailscale_bypass":
			return []byte(bypass), nil
		case cmd == "uci show netfleet":
			return []byte("netfleet.@router_access_control[0]=router_access_control\n" +
				"netfleet.@router_access_control[0].proxy='0'\n" +
				"netfleet.@router_access_control[0].cgroup=" + cgroups + "\n"), nil
		case cmd == "uci -q get netfleet.proxy.bypass_dscp":
			return []byte(dscp), nil
		case cmd == "uci -q get netfleet.proxy.direct_bypass_ip":
			return []byte(strings.Join(directV4, " ")), nil
		case cmd == "uci -q get netfleet.proxy.direct_bypass_ip6":
			return []byte(strings.Join(directV6, " ")), nil
		case cmd == "uci set netfleet.proxy.tailscale_bypass=1":
			bypass = "1"
		case cmd == "uci set netfleet.proxy.tailscale_bypass=0":
			bypass = "0"
		case cmd == "uci add_list netfleet.proxy.bypass_dscp=4":
			dscp += " 4"
		case cmd == "uci add_list netfleet.@router_access_control[0].cgroup=services/tailscale":
			cgroups += " 'services/tailscale'"
		case cmd == "uci delete netfleet.proxy.direct_bypass_ip":
			directV4 = nil
		case cmd == "uci delete netfleet.proxy.direct_bypass_ip6":
			directV6 = nil
		case strings.HasPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip="):
			directV4 = append(directV4, strings.TrimPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip="))
		case strings.HasPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip="):
			directV4 = removeFirst(directV4, strings.TrimPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip="))
		case strings.HasPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip6="):
			directV6 = append(directV6, strings.TrimPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip6="))
		case strings.HasPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip6="):
			directV6 = removeFirst(directV6, strings.TrimPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip6="))
		case cmd == "uci commit netfleet":
		default:
			t.Errorf("unexpected UCI call %q", cmd)
		}
		return nil, nil
	}}
	root := t.TempDir()
	d := &Daemon{plat: NewPlatform(root, NewGateway(GatewayConfig{StateRoot: root, Runner: runner}))}
	boolPtr := func(v bool) *bool { return &v }

	for _, step := range []struct {
		enabled, changed bool
	}{{true, true}, {true, false}, {false, true}, {false, false}} {
		p := policy.PolicyDocumentV3{Main: policy.Main{TailscaleBypass: boolPtr(step.enabled)}}
		changed, err := d.syncKernelBypassUCI(context.Background(), p)
		if err != nil || changed != step.changed {
			t.Fatalf("sync enabled=%v: changed=%v err=%v", step.enabled, changed, err)
		}
	}
	if bypass != "0" || !slices.Equal(strings.Fields(dscp), []string{"4"}) ||
		strings.Count(cgroups, "'services/tailscale'") != 1 {
		t.Fatalf("unexpected UCI state: bypass=%q DSCP=%q cgroups=%q", bypass, dscp, cgroups)
	}

	rulesPolicy := policy.PolicyDocumentV3{
		Main: policy.Main{TailscaleBypass: boolPtr(false)},
		RoutingRules: []policy.RoutingRule{
			{Kind: "ip_cidr", Value: "198.51.100.12/24", Target: "direct"},
			{Kind: "ip_cidr", Value: "43.161.216.116/32", Target: "direct"},
			{Kind: "ip_cidr", Value: "2001:db8:1::1/64", Target: "direct"},
			{Kind: "ip_cidr", Value: "203.0.113.0/24", Egress: "overseas"},
			{Kind: "domain_suffix", Value: "link.medopl.com", Target: "direct"},
			{Kind: "ip_cidr", Value: "0.0.0.0/0", Target: "direct"},
		},
	}
	changed, err := d.syncKernelBypassUCI(context.Background(), rulesPolicy)
	if err != nil || !changed {
		t.Fatalf("sync routing rules: changed=%v err=%v", changed, err)
	}
	if !slices.Equal(directV4, []string{"198.51.100.0/24", "43.161.216.116/32"}) ||
		!slices.Equal(directV6, []string{"2001:db8:1::/64"}) {
		t.Fatalf("unexpected direct bypass CIDRs: v4=%v v6=%v", directV4, directV6)
	}

	// Reordered equivalent rules must be idempotent with zero additional commits.
	reordered := rulesPolicy
	reordered.RoutingRules = []policy.RoutingRule{
		{Kind: "ip_cidr", Value: "43.161.216.116/32", Target: "direct"},
		{Kind: "ip_cidr", Value: "43.161.216.116/32", Target: "direct"},
		{Kind: "ip_cidr", Value: "198.51.100.0/24", Target: "direct"},
		{Kind: "ip_cidr", Value: "2001:db8:1::/64", Target: "direct"},
	}
	changed, err = d.syncKernelBypassUCI(context.Background(), reordered)
	if err != nil || changed {
		t.Fatalf("expected idempotent sync for reordered CIDRs: changed=%v err=%v", changed, err)
	}

	// Verify apply + restore rolls back CIDR mutations cleanly.
	updated := rulesPolicy
	updated.RoutingRules = []policy.RoutingRule{{Kind: "ip_cidr", Value: "43.161.216.116/32", Target: "direct"}}
	changed, restore, err := d.applyKernelBypassUCI(context.Background(), updated)
	if err != nil || !changed || restore == nil {
		t.Fatalf("apply updated CIDRs: changed=%v err=%v", changed, err)
	}
	if !slices.Equal(directV4, []string{"43.161.216.116/32"}) || len(directV6) != 0 {
		t.Fatalf("expected updated CIDRs before restore, got v4=%v v6=%v", directV4, directV6)
	}
	if err := restore(context.Background()); err != nil {
		t.Fatalf("restore(): %v", err)
	}
	if !slices.Equal(directV4, []string{"198.51.100.0/24", "43.161.216.116/32"}) ||
		!slices.Equal(directV6, []string{"2001:db8:1::/64"}) {
		t.Fatalf("restore did not revert CIDRs: v4=%v v6=%v", directV4, directV6)
	}

	// Removing all direct CIDR rules deletes the UCI lists.
	cleared := policy.PolicyDocumentV3{Main: policy.Main{TailscaleBypass: boolPtr(false)}}
	changed, err = d.syncKernelBypassUCI(context.Background(), cleared)
	if err != nil || !changed || len(directV4) != 0 || len(directV6) != 0 {
		t.Fatalf("expected cleared UCI lists: changed=%v v4=%v v6=%v err=%v", changed, directV4, directV6, err)
	}

	commits := 0
	for _, call := range runner.calls {
		if call == "uci commit netfleet" {
			commits++
		}
	}
	// 2 (tailscale toggle) + 1 (rules set) + 1 (updated apply) + 1 (restore) + 1 (cleared) = 6 commits.
	if commits != 6 {
		t.Fatalf("expected 6 commits across mutations and restore, got %d", commits)
	}
}

func TestOpenWrtRPCDOnboardingConfigApplyAndGatewayLifecycle(t *testing.T) {
	sockDir, err := os.MkdirTemp("", "nf-wrt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "netfleetd.sock")

	root := t.TempDir()
	stateRoot := filepath.Join(root, "etc", "opl-netfleet")
	nikkiAssets := filepath.Join(root, "usr", "share", "opl-netfleet", "nikki")
	_ = os.MkdirAll(filepath.Join(stateRoot, "policy-sources"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "profiles"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "subscriptions"), 0o700)
	runDir := filepath.Join(sockDir, "run")
	_ = os.MkdirAll(filepath.Join(runDir, "rulesets"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "state"), 0o700)
	_ = os.MkdirAll(nikkiAssets, 0o755)
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	// Load real base-v2 without external .mrs files for offline compilation check.
	repoBase, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	var baseObj map[string]any
	_ = json.Unmarshal(repoBase, &baseObj)
	baseObj["rule-providers"] = map[string]any{}
	if svcs, ok := baseObj["services"].([]any); ok {
		kept := []any{}
		for _, item := range svcs {
			sm := item.(map[string]any)
			rules := []any{}
			for _, r := range sm["rules"].([]any) {
				if !strings.HasPrefix(r.(string), "RULE-SET,") {
					rules = append(rules, r)
				}
			}
			if len(rules) > 0 {
				sm["rules"] = rules
				kept = append(kept, sm)
			}
		}
		baseObj["services"] = kept
	}
	stripped, _ := json.Marshal(baseObj)
	_ = os.WriteFile(filepath.Join(stateRoot, "policy-sources", "base-v2.json"), stripped, 0o600)

	// Seed a real subscription YAML file under native/subscriptions.
	_ = os.WriteFile(filepath.Join(stateRoot, "native", "subscriptions", "alpha.yaml"), []byte("proxies:\n  - {name: '日本 01', type: http, server: 127.0.0.1, port: 18080}\n"), 0o600)

	// Create hermetic proc/cgroup tree and Unix controller socket in TempDir.
	cgroupRoot := filepath.Join(root, "sys", "fs", "cgroup")
	procRoot := filepath.Join(root, "proc")
	const fakePID = 4242
	_ = os.MkdirAll(cgroupRoot, 0o755)
	_ = os.WriteFile(filepath.Join(cgroupRoot, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(procRoot, strconv.Itoa(fakePID)), 0o755)

	fakeMihomoBin := filepath.Join(root, "mihomo")
	_ = os.WriteFile(fakeMihomoBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	configPath := filepath.Join(runDir, "config.yaml")
	_ = os.WriteFile(filepath.Join(procRoot, strconv.Itoa(fakePID), "cmdline"),
		[]byte(strings.Join([]string{fakeMihomoBin, "-d", runDir, "-f", configPath}, "\x00")+"\x00"), 0o644)
	_ = os.WriteFile(filepath.Join(procRoot, strconv.Itoa(fakePID), "cgroup"),
		[]byte("0::/services/opl-netfleet-core\n"), 0o644)

	_ = os.WriteFile(filepath.Join(stateRoot, "native", "profiles", "Original.json"),
		[]byte(`{"proxy-groups":[{"name":"Outbound","type":"select","proxies":["DIRECT"]}],"rules":["MATCH,Outbound"],"dns":{"enable":true,"nameserver":["223.5.5.5"]}}`), 0o600)

	coreRunning := false
	nftActive := false
	routesActive := false
	controllerSock := filepath.Join(runDir, "controller.sock")

	mihomoHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
		case r.URL.Path == "/proxies" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"proxies":{"海外加速":{"type":"Selector","now":"[alpha] 日本 01"},"[alpha] 日本 01":{"type":"Http"}}}`))
		case strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay"):
			_, _ = w.Write([]byte(`{"delay":45}`))
		case r.URL.Path == "/configs" && r.Method == http.MethodPut:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/connections":
			_, _ = w.Write([]byte(`{"connections":[],"downloadTotal":1024,"uploadTotal":512}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	unixLn, err := net.Listen("unix", controllerSock)
	if err != nil {
		t.Fatal(err)
	}
	defer unixLn.Close()
	unixSrv := &http.Server{Handler: mihomoHandler}
	go func() { _ = unixSrv.Serve(unixLn) }()
	defer unixSrv.Close()

	fakeMihomo := httptest.NewServer(mihomoHandler)
	defer fakeMihomo.Close()

	tailscaleBypass := "1"
	var directBypassV4 []string
	var directBypassV6 []string
	var rejectNftReload bool
	var nftReloads int
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "uci -q get netfleet.config.enabled"):
			return []byte("1\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.config.profile"):
			return []byte("file:OPL-NetFleet.json\n"), nil
		case cmd == "uci -q get netfleet.proxy.tailscale_bypass":
			return []byte(tailscaleBypass), nil
		case strings.HasPrefix(cmd, "uci set netfleet.proxy.tailscale_bypass="):
			tailscaleBypass = strings.TrimPrefix(cmd, "uci set netfleet.proxy.tailscale_bypass=")
			return nil, nil
		case cmd == "uci -q get netfleet.proxy.direct_bypass_ip":
			return []byte(strings.Join(directBypassV4, " ")), nil
		case cmd == "uci -q get netfleet.proxy.direct_bypass_ip6":
			return []byte(strings.Join(directBypassV6, " ")), nil
		case cmd == "uci delete netfleet.proxy.direct_bypass_ip":
			directBypassV4 = nil
			return nil, nil
		case cmd == "uci delete netfleet.proxy.direct_bypass_ip6":
			directBypassV6 = nil
			return nil, nil
		case strings.HasPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip="):
			directBypassV4 = append(directBypassV4, strings.TrimPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip="))
			return nil, nil
		case strings.HasPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip="):
			v := strings.TrimPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip=")
			if idx := slices.Index(directBypassV4, v); idx >= 0 {
				directBypassV4 = append(directBypassV4[:idx], directBypassV4[idx+1:]...)
			}
			return nil, nil
		case strings.HasPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip6="):
			directBypassV6 = append(directBypassV6, strings.TrimPrefix(cmd, "uci add_list netfleet.proxy.direct_bypass_ip6="))
			return nil, nil
		case strings.HasPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip6="):
			v := strings.TrimPrefix(cmd, "uci del_list netfleet.proxy.direct_bypass_ip6=")
			if idx := slices.Index(directBypassV6, v); idx >= 0 {
				directBypassV6 = append(directBypassV6[:idx], directBypassV6[idx+1:]...)
			}
			return nil, nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.tcp_mode"):
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.udp_mode"):
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.ipv4_proxy"):
			return []byte("1\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.mixin.api_listen"):
			return []byte(strings.TrimPrefix(fakeMihomo.URL, "http://")), nil
		case strings.Contains(cmd, "/etc/init.d/opl-netfleet-core restart"):
			coreRunning = true
			return nil, nil
		case strings.Contains(cmd, "/etc/init.d/opl-netfleet-core stop"):
			coreRunning = false
			return nil, nil
		case strings.Contains(cmd, "ucode -S"):
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		case strings.Contains(cmd, "utpl -S"):
			return []byte("table inet netfleet { }\n"), nil
		case strings.HasPrefix(cmd, "nft -c -f ") && rejectNftReload:
			return nil, errors.New("fixture rejected rules")
		case strings.Contains(cmd, "nft -f"):
			rules, err := os.ReadFile(args[1])
			if err != nil {
				return nil, err
			}
			if bytes.HasPrefix(rules, []byte("delete table inet netfleet\n")) {
				nftReloads++
			}
			nftActive = true
			return nil, nil
		case strings.Contains(cmd, "nft delete table inet netfleet"):
			nftActive = false
			return nil, nil
		case strings.Contains(cmd, "nft -j list tables"):
			if nftActive {
				return []byte(`{"nftables":[{"table":{"family":"inet","name":"netfleet"}}]}`), nil
			}
			return []byte(`{"nftables":[]}`), nil
		case strings.Contains(cmd, "ip -4 route add"):
			routesActive = true
			return nil, nil
		case strings.Contains(cmd, "ip -4 route del"):
			routesActive = false
			return nil, nil
		case strings.Contains(cmd, "ip -4 route show"):
			if routesActive {
				return []byte("local default dev lo scope host\n"), nil
			}
			return []byte("Error: ipv4: FIB table does not exist.\n"), errors.New("exit status 2")
		case strings.Contains(cmd, "ip -4 rule show"):
			if routesActive {
				return []byte("11900:\tfrom all fwmark 0x40000000/0x40000000 lookup 11900\n"), nil
			}
			return []byte("0:\tfrom all lookup local\n"), nil
		case strings.Contains(cmd, "ubus call service list"):
			if coreRunning {
				return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":true,"pid":4242}}}}`), nil
			}
			return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":false}}}}`), nil
		}
		return nil, nil
	}}

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.NativeRoot = filepath.Join(stateRoot, "native")
	gwCfg.RunDir = runDir
	gwCfg.StateDir = filepath.Join(stateRoot, "native", "state")
	gwCfg.NikkiAssets = nikkiAssets
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.MihomoBin = fakeMihomoBin
	gwCfg.CgroupRoot = cgroupRoot
	gwCfg.ProcRoot = procRoot
	gwCfg.Runner = runner

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := NewDaemon(DaemonOptions{
		Version: "0.9.51", StateDir: stateRoot, SocketPath: sockPath, GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- d.Serve(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if info, statErr := os.Stat(sockPath); statErr == nil {
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("expected unix socket mode 0600, got %o", info.Mode().Perm())
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	callRPC := func(method, body string) map[string]any {
		t.Helper()
		raw, rerr := RunRPCD(ctx, sockPath, stateRoot, method, strings.NewReader(body))
		if rerr != nil {
			t.Fatalf("%s failed: %v", method, rerr)
		}
		var out map[string]any
		if uerr := json.Unmarshal(raw, &out); uerr != nil {
			t.Fatalf("%s invalid json %q: %v", method, string(raw), uerr)
		}
		if out["ok"] != true {
			t.Fatalf("%s not ok: %v", method, string(raw))
		}
		return out["result"].(map[string]any)
	}

	// 1. Onboarding registers native subscription and synthesizes v3 policy.
	onb := callRPC("onboarding_apply", `{"request":{"target":"openwrt","subscriptions":[{"id":"alpha","section":"alpha","name":"Alpha","enabled":true}]}}`)
	if onb["configured"] != true || onb["recognized"] != true {
		t.Fatalf("unexpected onboarding result: %v", onb)
	}

	// 2. Enable prepares & attaches gateway and starts Mihomo controller tracking.
	en := callRPC("enable", `{}`)
	if en["enabled"] != true || !coreRunning || !nftActive || !routesActive {
		t.Fatalf("enable did not attach dataplane: core=%v nft=%v routes=%v", coreRunning, nftActive, routesActive)
	}
	if _, err := os.Stat(filepath.Join(gwCfg.StateDir, "ownership.json")); err != nil {
		t.Fatalf("ownership.json missing after enable: %v", err)
	}

	st := callRPC("status", `{}`)
	if st["active"] != true {
		t.Fatalf("expected active=true in status, got %v", st)
	}

	// 3. Hot-reload via config_apply keeps core running without tearing down nftables.
	cfgRes := callRPC("config_apply", `{"request":{"selection":{"region_switch_margin_ms":200}}}`)
	if cfgRes["applied"] != true || !nftActive {
		t.Fatalf("config_apply failed: %v", cfgRes)
	}

	// 4. Region selection & auto fallback work via RPCD.
	if res := callRPC("select_region", `{"egress":"overseas","region":"japan","reconnect":true}`); res["region"] != "japan" {
		t.Fatalf("unexpected select_region result: %v", res)
	}
	if res := callRPC("select_auto", `{"egress":"overseas"}`); res["mode"] != "automatic" {
		t.Fatalf("unexpected select_auto result: %v", res)
	}
	if ev := callRPC("events", `{}`); ev["events"] == nil {
		t.Fatalf("missing events payload: %v", ev)
	}

	cancel()
	if serr := <-errCh; serr != nil {
		t.Fatalf("daemon Serve returned error: %v", serr)
	}

	t.Run("restart hydrates active gateway and disable clears it", func(t *testing.T) {
		restarted, err := NewDaemon(DaemonOptions{
			Version: "0.9.51", StateDir: stateRoot, SocketPath: sockPath, GatewayCfg: &gwCfg,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer restarted.Close()
		if restarted.manifest == nil || restarted.slotPool != nil || restarted.rec.Snapshot().Active {
			t.Fatal("expected a fresh daemon with its staged manifest")
		}
		restarted.reconcileStartupActive(context.Background())
		snapshot := restarted.rec.Snapshot()
		if restarted.slotPool == nil || !snapshot.Active || !snapshot.RuntimeOK {
			t.Fatalf("restart did not hydrate runtime: %+v", snapshot)
		}
		status := restarted.statusPayload(context.Background())
		egresses := status["egresses"].([]map[string]any)
		found := false
		for _, egress := range egresses {
			if egress["id"] == "overseas" {
				found = true
				if egress["state"] != "normal" || egress["data_path"] != "preferred" {
					t.Fatalf("unexpected overseas route after restart: %v", egress)
				}
			}
		}
		if !found {
			t.Fatal("overseas egress missing after restart")
		}

		t.Run("fleet policy preserves local state and rolls back on nft failure", func(t *testing.T) {
			ctx := context.Background()
			p, rev, err := restarted.store.Read()
			if err != nil {
				t.Fatal(err)
			}
			eg := p.Egresses["overseas"]
			eg.ManualRegion = "japan"
			eg.RegionSwitchMarginMS, eg.LeafSwitchMarginMS = 140, 120
			eg.Scope = &policy.Scope{
				Providers: &policy.ScopeFilter{Allow: []string{"alpha"}},
				Nodes:     map[string]policy.ScopeFilter{"alpha": {Exclude: []string{"unused"}}},
			}
			p.Egresses["overseas"] = eg
			p.Automation.RuleRefreshEnabled = true
			p.Automation.RuleRefreshIntervalSeconds = 604800
			p.RoutingRules = []policy.RoutingRule{{Kind: "domain_suffix", Value: "old.example", Target: "direct"}}
			ovPre := "overseas"
			p.Egresses["streaming"] = policy.Egress{DisplayName: "流媒体", Enabled: false, Mode: "automatic", FallbackEgress: &ovPre}
			p.ServiceOverrides = map[string]policy.ServiceOverride{
				"netflix":   {Egress: "streaming"},
				"microsoft": {Egress: "overseas"},
			}
			rev, err = restarted.store.Write(p, rev)
			if err != nil {
				t.Fatal(err)
			}
			// Verify omitting fp.ServiceOverrides still prunes retired egress references like "streaming".
			pruneFP := sitesync.FleetPolicy{
				Revision: 2,
				Egresses: map[string]sitesync.FleetPolicyEgress{
					"overseas": {Enabled: true, DisplayName: "海外加速", Mode: "automatic", AllowRegions: []string{"japan"}},
					"disney":   {Enabled: false, DisplayName: "Disney+", Mode: "automatic", FallbackEgress: &ovPre},
				},
				Safety:       sitesync.FleetPolicySafety{BlockProxyQUIC: true, TailscaleBypass: true},
				RoutingRules: []policy.RoutingRule{},
				Automation:   policy.Automation{Enabled: true, SelectionIntervalSeconds: 7200},
			}
			adapter := &daemonCloudAdapter{d: restarted}
			if err := adapter.ApplyFleetPolicy(ctx, pruneFP); err != nil {
				t.Fatalf("expected legacy service override pruning on ApplyFleetPolicy: %v", err)
			}
			pruned, rev, err := restarted.store.Read()
			if err != nil || len(pruned.ServiceOverrides) != 1 || pruned.ServiceOverrides["microsoft"].Egress != "overseas" {
				t.Fatalf("expected stale streaming override pruned and valid preserved: %+v %v", pruned.ServiceOverrides, err)
			}
			// Restore pre-test policy state before testing nft failure rollback and explicit fp.ServiceOverrides.
			p.ServiceOverrides = map[string]policy.ServiceOverride{"microsoft": {Egress: "overseas"}}
			delete(p.Egresses, "streaming")
			rev, err = restarted.store.Write(p, rev)
			if err != nil {
				t.Fatal(err)
			}
			restarted.apiSrv.SetPolicyState(p, rev)
			// Verify ApplyFleetPolicy preserves device-local Main.ExcludeProtocols across Cloud sync.
			p.Main.ExcludeProtocols = []string{"hysteria2"}
			rev, err = restarted.store.Write(p, rev)
			if err != nil {
				t.Fatal(err)
			}
			restarted.apiSrv.SetPolicyState(p, rev)
			overseas := "overseas"
			fp := sitesync.FleetPolicy{
				Revision: 3,
				Egresses: map[string]sitesync.FleetPolicyEgress{
					"overseas": {Enabled: true, DisplayName: "海外加速", Mode: "automatic", AllowRegions: []string{"japan"}},
					"disney":   {Enabled: false, DisplayName: "Disney+", Mode: "automatic", FallbackEgress: &overseas},
				},
				ServiceOverrides: map[string]policy.ServiceOverride{
					"steam":     {Egress: "overseas"},
					"microsoft": {Target: "direct"},
				},
				Safety:        sitesync.FleetPolicySafety{BlockProxyQUIC: true},
				RoutingRules:  []policy.RoutingRule{{Kind: "ip_cidr", Value: "43.161.216.116/32", Target: "direct"}},
				ServiceProbes: []sitesync.FleetPolicyProbe{{ID: "disney-region", Service: "disney-plus", Kind: "builtin", Mode: "required"}},
				Automation:    policy.Automation{Enabled: true, SelectionIntervalSeconds: 7200},
			}
			previousLive, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			rejectNftReload = true
			err = adapter.ApplyFleetPolicy(ctx, fp)
			rejectNftReload = false
			if err == nil {
				t.Fatal("expected nft validation failure")
			}
			live, err := os.ReadFile(configPath)
			if err != nil || !bytes.Equal(live, previousLive) {
				t.Fatalf("live config was not restored: %v", err)
			}
			_, restoredRev, err := restarted.store.Read()
			if err != nil || restoredRev != rev || restarted.apiSrv.Revision() != rev || tailscaleBypass != "1" || len(directBypassV4) != 0 || !nftActive {
				t.Fatalf("policy or gateway was not restored: rev=%s api=%s bypass=%s directV4=%v nft=%v err=%v",
					restoredRev, restarted.apiSrv.Revision(), tailscaleBypass, directBypassV4, nftActive, err)
			}
			if err := adapter.ApplyFleetPolicy(ctx, fp); err != nil {
				t.Fatal(err)
			}
			next, nextRev, err := restarted.store.Read()
			if err != nil {
				t.Fatal(err)
			}
			got := next.Egresses["overseas"]
			if got.ManualRegion != eg.ManualRegion || got.RegionSwitchMarginMS != eg.RegionSwitchMarginMS ||
				got.LeafSwitchMarginMS != eg.LeafSwitchMarginMS || !reflect.DeepEqual(got.Scope.Providers, eg.Scope.Providers) ||
				!reflect.DeepEqual(got.Scope.Nodes, eg.Scope.Nodes) || !reflect.DeepEqual(next.Providers, p.Providers) ||
				next.RecoveryProfile != p.RecoveryProfile || !next.Automation.RuleRefreshEnabled ||
				next.Automation.RuleRefreshIntervalSeconds != p.Automation.RuleRefreshIntervalSeconds {
				t.Fatalf("local policy fields changed: %+v", next)
			}
			if next.Main.TailscaleBypassEnabled() || !next.Main.BlockProxyQUIC || !slices.Equal(next.Main.ExcludeProtocols, []string{"hysteria2"}) || len(next.RoutingRules) != 1 ||
				len(next.ServiceProbes) != 1 || *next.ServiceProbes[0].Enabled ||
				next.ServiceOverrides["steam"].Egress != "overseas" || next.ServiceOverrides["microsoft"].Target != "direct" ||
				len(next.ServiceOverrides) != 2 ||
				next.Automation.SelectionIntervalSeconds != 7200 || nextRev != restarted.apiSrv.Revision() ||
				tailscaleBypass != "0" || !slices.Equal(directBypassV4, []string{"43.161.216.116/32"}) || len(directBypassV6) != 0 ||
				nftReloads != 1 || !nftActive || !routesActive ||
				!slices.Contains(restarted.manifest.Rules, "DOMAIN-SUFFIX,disneyplus.com,海外加速") {
				t.Fatalf("fleet policy did not reach the active runtime: rev=%s bypass=%s directV4=%v refreshes=%d overrides=%+v", nextRev, tailscaleBypass, directBypassV4, nftReloads, next.ServiceOverrides)
			}
		})

		dis, err := restarted.disableAction(context.Background())
		if err != nil || dis["disabled"] != true || dis["clean"] != true || coreRunning || nftActive || routesActive {
			t.Fatalf("disable left dataplane dirty: %v, %v", dis, err)
		}
		snapshot = restarted.rec.Snapshot()
		if snapshot.Active || snapshot.RuntimeOK || len(snapshot.Routes) != 0 {
			t.Fatalf("disable left active reconciler state: %+v", snapshot)
		}
	})

	// 6. Offline status readback continues cleanly after daemon stops.
	off := callRPC("status", `{}`)
	if off["active"] != false {
		t.Fatalf("expected active=false offline, got %v", off)
	}
}

func TestRunActionOfflineLifecycle(t *testing.T) {
	dir := t.TempDir()
	stateRoot := filepath.Join(dir, "state")
	if err := os.MkdirAll(filepath.Join(stateRoot, "policy-sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	policyBytes, err := os.ReadFile(filepath.Join(repoRoot, "openwrt", "files", "etc", "opl-netfleet", "policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	baseBytes, err := os.ReadFile(filepath.Join(repoRoot, "openwrt", "files", "etc", "opl-netfleet", "policy-sources", "base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "policy.json"), policyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "policy-sources", "base-v2.json"), baseBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(dir, "missing.sock")
	for _, tc := range []struct {
		action string
		args   []string
	}{
		{action: "validate"},
		{action: "validate-schema", args: []string{filepath.Join(stateRoot, "policy.json")}},
		{action: "prepare-recovery", args: []string{"subscription:example"}},
		{action: "status"},
	} {
		out, code := RunAction(context.Background(), sock, stateRoot, tc.action, tc.args)
		if code != 0 {
			t.Fatalf("action %s returned code %d: %s", tc.action, code, string(out))
		}
		var parsed map[string]any
		if err := json.Unmarshal(out, &parsed); err != nil || parsed["ok"] != true {
			t.Fatalf("action %s unexpected output: %s (%v)", tc.action, string(out), err)
		}
	}

	out, code := RunAction(context.Background(), sock, stateRoot, "validate-schema", []string{filepath.Join(dir, "missing.json")})
	if code == 0 {
		t.Fatalf("expected invalid validate-schema to return non-zero, got %s", string(out))
	}
}

func TestHomeUpgradeMigrationUCISyncModesAndDNS(t *testing.T) {
	root := t.TempDir()
	stateRoot := filepath.Join(root, "etc", "opl-netfleet")
	nikkiAssets := filepath.Join(root, "usr", "share", "opl-netfleet", "nikki")
	_ = os.MkdirAll(filepath.Join(stateRoot, "policy-sources"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "profiles"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "subscriptions"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "run", "rulesets"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "state"), 0o700)
	_ = os.MkdirAll(nikkiAssets, 0o755)
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	repoBase, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	var baseObj map[string]any
	_ = json.Unmarshal(repoBase, &baseObj)
	baseObj["rule-providers"] = map[string]any{}
	if svcs, ok := baseObj["services"].([]any); ok {
		kept := []any{}
		for _, item := range svcs {
			sm := item.(map[string]any)
			rules := []any{}
			for _, r := range sm["rules"].([]any) {
				if !strings.HasPrefix(r.(string), "RULE-SET,") {
					rules = append(rules, r)
				}
			}
			if len(rules) > 0 {
				sm["rules"] = rules
				kept = append(kept, sm)
			}
		}
		baseObj["services"] = kept
	}
	strippedBase, _ := json.Marshal(baseObj)
	_ = os.WriteFile(filepath.Join(stateRoot, "policy-sources", "base-v2.json"), strippedBase, 0o600)

	// Seed subscriptions with per-account DNS policies and write legacy v2 policy.json.
	_ = os.WriteFile(filepath.Join(stateRoot, "native", "subscriptions", "alpha.yaml"),
		[]byte("proxies:\n  - {name: '新加坡 01', type: shadowsocks, server: node.alpha.test, port: 443}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(stateRoot, "native", "subscriptions", "beta.yaml"),
		[]byte("dns:\n  proxy-server-nameserver-policy:\n    node1.shared.test: https://doh.shared.test/old\nproxies:\n  - {name: '日本 01', type: trojan, server: node1.shared.test, port: 443}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(stateRoot, "native", "subscriptions", "gamma.yaml"),
		[]byte("dns:\n  proxy-server-nameserver-policy:\n    node2.shared.test: https://doh.shared.test/alt\nproxies:\n  - {name: '台湾 01', type: trojan, server: node2.shared.test, port: 443}\n"), 0o600)

	v2Policy := `{
		"schema_version": 2,
		"main": {"target": "edge", "enabled": true},
		"policy_source": {"kind": "bundle", "ref": "bundle:base-v1"},
		"recovery_profile": {"ref": "subscription:alpha"},
		"providers": {
			"alpha": {"section": "alpha", "enabled": true, "role": "primary", "billing": "buyout"},
			"beta": {"section": "beta", "enabled": true, "role": "primary", "billing": "subscription"},
			"gamma": {"section": "gamma", "enabled": true, "role": "primary", "billing": "subscription"}
		},
		"regions": {"singapore": {"display_name": "新加坡", "mode": "automatic"}, "japan": {"display_name": "日本", "mode": "automatic"}, "taiwan": {"display_name": "台湾", "mode": "automatic"}},
		"provider_regions": {
			"alpha": [{"region": "singapore", "filter": "新加坡"}],
			"beta": [{"region": "japan", "filter": "日本"}],
			"gamma": [{"region": "taiwan", "filter": "台湾"}]
		},
		"capabilities": {
			"standard": {"display_name": "海外加速", "enabled": true, "mode": "automatic"},
			"ai-compatible": {"display_name": "AI 出口", "enabled": true, "mode": "automatic", "excluded_regions": ["hong_kong"]}
		},
		"routing_rules": [{"kind": "domain_suffix", "value": "service.example.test", "capability": "standard"}],
		"service_probes": [{"id": "ai-gemini", "capability": "ai-compatible", "mode": "required", "kind": "http", "url": "https://generativelanguage.googleapis.com/v1beta/models?key=test", "expected_status": 400}]
	}`
	_ = os.WriteFile(filepath.Join(stateRoot, "policy.json"), []byte(v2Policy), 0o600)
	_ = os.WriteFile(filepath.Join(stateRoot, "native", "mixin.json"),
		[]byte(`{"dns":{"default-nameserver":["223.5.5.5"],"proxy-server-nameserver":["system"],"proxy-server-nameserver-policy":{"legacy.node.test":["https://old.example/dns"]}}}`), 0o600)

	uciShow := strings.Join([]string{
		"netfleet.alpha=subscription",
		"netfleet.alpha.name='Provider Alpha'",
		"netfleet.alpha.url='https://alpha.example/sub'",
		"netfleet.alpha.total='10995116277760 B'",
		"netfleet.alpha.avaliable='8700192452521 B'",
		"netfleet.beta=subscription",
		"netfleet.beta.name='Provider Beta'",
		"netfleet.beta.alias='Primary Account'",
		"netfleet.beta.url='https://beta.example/sub'",
		"netfleet.beta.total='536870912000 B'",
		"netfleet.beta.used='540055275804 B'",
		"netfleet.beta.avaliable='-3184363804 B'",
		"netfleet.beta.quota_reset_day='12'",
		"netfleet.gamma=subscription",
		"netfleet.gamma.name='Provider Beta'",
		"netfleet.gamma.alias='Secondary Account'",
		"netfleet.gamma.url='https://gamma.example/sub'",
		"netfleet.gamma.total='536870912000 B'",
		"netfleet.gamma.avaliable='230415160285 B'",
		"netfleet.gamma.quota_reset_day='26'",
	}, "\n") + "\n"

	profileRef := "subscription:alpha"
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "uci show netfleet"):
			return []byte(uciShow), nil
		case strings.Contains(cmd, "uci -q get netfleet.config.profile"):
			return []byte(profileRef + "\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.mixin.dns_proxy_server_nameserver_policy"):
			return []byte("1\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.mixin.dns_nameserver"):
			return []byte("0\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.tcp_mode"):
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "uci -q get netfleet.proxy.udp_mode"):
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "ucode -S"):
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		}
		return nil, nil
	}}

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.NativeRoot = filepath.Join(stateRoot, "native")
	gwCfg.RunDir = filepath.Join(stateRoot, "native", "run")
	gwCfg.StateDir = filepath.Join(stateRoot, "native", "state")
	gwCfg.NikkiAssets = nikkiAssets
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = runner

	d, err := NewDaemon(DaemonOptions{Version: "0.9.52", StateDir: stateRoot, GatewayCfg: &gwCfg})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()

	// 1. Auto-migrated policy.json to v3 and wrote backup policy.v2.bak.json.
	if _, err := os.Stat(filepath.Join(stateRoot, "policy.v2.bak.json")); err != nil {
		t.Fatalf("missing v2 backup: %v", err)
	}
	migrated, _, err := d.store.Read()
	if err != nil || migrated.SchemaVersion != 3 || migrated.PolicySource.Ref != "bundle:base-v2" {
		t.Fatalf("unexpected migrated policy: err=%v %+v", err, migrated)
	}

	// 2. Imported all 3 UCI subscriptions, preserving exhausted negative avaliable as exhausted.
	subs := d.subs.List()
	if len(subs) != 3 {
		t.Fatalf("expected 3 imported subscriptions, got %d", len(subs))
	}
	byID := map[string]string{}
	for _, s := range subs {
		byID[s.ID] = s.Quota.State
	}
	if byID["beta"] != "exhausted" || byID["gamma"] != "available" || byID["alpha"] != "available" {
		t.Fatalf("unexpected quota states: %+v", byID)
	}

	// 3. Operating modes: openwrt when stopped, mihomo when recovery subscription running.
	stOpen := d.statusPayload(context.Background())
	if stOpen["operating_mode"] != "openwrt" || stOpen["active"] != false {
		t.Fatalf("expected openwrt mode, got %v / %v", stOpen["operating_mode"], stOpen["active"])
	}
	cgroupDir := filepath.Join(root, "sys", "fs", "cgroup")
	procDir := filepath.Join(root, "proc")
	const mihomoPID = 5151
	_ = os.MkdirAll(cgroupDir, 0o755)
	_ = os.MkdirAll(filepath.Join(procDir, strconv.Itoa(mihomoPID)), 0o755)
	fakeBin := filepath.Join(root, "mihomo")
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(filepath.Join(procDir, strconv.Itoa(mihomoPID), "cmdline"),
		[]byte(strings.Join([]string{fakeBin, "-d", gwCfg.RunDir, "-f", filepath.Join(gwCfg.RunDir, "config.yaml")}, "\x00")+"\x00"), 0o644)
	gwCfg.MihomoBin = fakeBin
	gwCfg.ProcRoot = procDir
	d.plat.Gateway.cfg = gwCfg
	runner.fn = func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(cmd, "ubus call service list"):
			return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":true,"pid":5151}}}}`), nil
		case strings.Contains(cmd, "uci -q get netfleet.config.profile"):
			return []byte("subscription:alpha\n"), nil
		}
		return nil, nil
	}
	stMihomo := d.statusPayload(context.Background())
	if stMihomo["operating_mode"] != "mihomo" || stMihomo["active"] != false || d.isRuntimeActive(context.Background()) {
		t.Fatalf("expected mihomo direct mode with active=false, got mode=%v active=%v", stMihomo["operating_mode"], stMihomo["active"])
	}

	// 4. Compiled OPL-NetFleet.json retains compiled subscription DNS across RenderProfile even when dns_proxy_server_nameserver_policy=1.
	if _, cerr := d.plat.Compile(context.Background(), migrated, *d.base); cerr != nil {
		t.Fatal(cerr)
	}
	uciSetProfile := func(p string) {
		profileRef = p
		runner.fn = func(name string, args ...string) ([]byte, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(cmd, "uci -q get netfleet.config.profile"):
				return []byte(profileRef + "\n"), nil
			case strings.Contains(cmd, "uci -q get netfleet.mixin.dns_proxy_server_nameserver_policy"):
				return []byte("1\n"), nil
			case strings.Contains(cmd, "uci -q get netfleet.mixin.dns_nameserver"):
				return []byte("0\n"), nil
			case strings.Contains(cmd, "uci -q get netfleet.proxy.tcp_mode"):
				return []byte("tproxy\n"), nil
			case strings.Contains(cmd, "uci -q get netfleet.proxy.udp_mode"):
				return []byte("tproxy\n"), nil
			case strings.Contains(cmd, "ucode -S"):
				return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
			}
			return nil, nil
		}
	}
	uciSetProfile("file:OPL-NetFleet.json")
	rendered, rerr := d.plat.Gateway.RenderProfile(context.Background())
	if rerr != nil {
		t.Fatal(rerr)
	}
	dnsMap := rendered["dns"].(map[string]any)
	if dnsMap["proxy-server-nameserver"] == nil {
		t.Fatalf("expected proxy-server-nameserver preserved from mixin.json")
	}
	if _, hasOldKey := rendered["netfleet-subscription-dns"]; hasOldKey {
		t.Fatalf("temporary netfleet-subscription-dns key leaked into rendered config")
	}
	pPolicy := dnsMap["proxy-server-nameserver-policy"].(map[string]any)
	if pPolicy["node1.shared.test"] == nil || pPolicy["node2.shared.test"] == nil {
		t.Fatalf("compiled subscription DNS was stripped by RenderProfile: %+v", pPolicy)
	}

	// 5. RPCD cloud_status / cloud_bind / cloud_disconnect integrate with site-sync storage without touching proxy_udp_dport.
	rawCloudSt, err := d.DispatchRPC(context.Background(), "cloud_status", nil)
	if err != nil {
		t.Fatalf("cloud_status failed: %v", err)
	}
	stMap, _ := json.Marshal(rawCloudSt)
	if !strings.Contains(string(stMap), `"connected":false`) {
		t.Fatalf("unexpected cloud_status: %s", stMap)
	}
	if _, err := d.DispatchRPC(context.Background(), "cloud_bind", json.RawMessage(`{"request":{"origin":"https://netfleet.example.test","site_id":"lab","device_token":"Ab12Cd34Ab12Cd34Ab12Cd34Ab12Cd34Ab12Cd34XYZ"}}`)); err != nil {
		t.Fatalf("cloud_bind failed: %v", err)
	}
	if err := (&daemonCloudAdapter{d: d}).ApplyCloudPolicy(context.Background(), sitesync.CloudPolicyPatch{
		ProviderRoles: map[string]string{"beta": "reserve"},
	}); err != nil {
		t.Fatalf("ApplyCloudPolicy failed: %v", err)
	}
	updatedPol, _, _ := d.store.Read()
	if updatedPol.Providers["beta"].Role != "reserve" {
		t.Fatalf("expected beta role updated to reserve, got %q", updatedPol.Providers["beta"].Role)
	}
	if _, err := d.DispatchRPC(context.Background(), "cloud_disconnect", nil); err != nil {
		t.Fatalf("cloud_disconnect failed: %v", err)
	}
}

func TestEnsureRulesetsSkipsValidAndRepairsMissing(t *testing.T) {
	stateRoot := t.TempDir()
	goodData := []byte("MRS-GOOD-DATA")
	needData := []byte("MRS-FETCHED-DATA")
	sumHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/need.mrs" {
			_, _ = w.Write(needData)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	lockDoc := map[string]any{
		"rulesets": []map[string]any{
			{"id": "good", "url": srv.URL + "/good.mrs", "size_bytes": len(goodData), "sha256": sumHex(goodData)},
			{"id": "need", "url": srv.URL + "/need.mrs", "size_bytes": len(needData), "sha256": sumHex(needData)},
		},
	}
	lb, _ := json.Marshal(lockDoc)
	_ = os.WriteFile(filepath.Join(stateRoot, "rulesets.lock.json"), lb, 0o600)

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.NativeRoot = filepath.Join(stateRoot, "native")
	gwCfg.RunDir = filepath.Join(stateRoot, "native", "run")
	gwCfg.StateDir = filepath.Join(stateRoot, "native", "state")
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	_ = os.WriteFile(gwCfg.BackendFile, []byte(`{"kind":"native-mihomo"}`), 0o600)
	plat := NewPlatform(stateRoot, NewGateway(gwCfg))
	plat.HTTPClient = srv.Client()

	rsDir := plat.RulesetDir()
	_ = os.MkdirAll(rsDir, 0o700)
	_ = os.WriteFile(filepath.Join(rsDir, "good.mrs"), goodData, 0o600)
	_ = os.WriteFile(filepath.Join(rsDir, "need.mrs"), []byte("corrupted"), 0o600)

	if err := plat.EnsureRulesets(context.Background(), map[string]bool{"good": true, "need": true}); err != nil {
		t.Fatalf("EnsureRulesets failed: %v", err)
	}
	if hits != 1 {
		t.Fatalf("expected exactly 1 download hit (only missing/corrupt need.mrs), got %d", hits)
	}
	got, err := os.ReadFile(filepath.Join(rsDir, "need.mrs"))
	if err != nil || !bytes.Equal(got, needData) {
		t.Fatalf("repaired file mismatch: err=%v data=%q", err, got)
	}
}

func TestDaemonPlatformCompileUsesInstalledBuiltinProbes(t *testing.T) {
	root := t.TempDir()
	probes, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "openwrt", "files", "etc", "opl-netfleet", "probes.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Use a distinct ID to verify that the installed package, rather than the embedded default, drives compilation.
	probes = bytes.Replace(probes, []byte(`"ai-gemini"`), []byte(`"installed-gemini"`), 1)
	if err := os.WriteFile(filepath.Join(root, "probes.v1.json"), probes, 0o600); err != nil {
		t.Fatal(err)
	}
	gwCfg := GatewayConfig{
		StateRoot: root, NativeRoot: filepath.Join(root, "native"), RunDir: filepath.Join(root, "run"), Runner: &fakeRunner{},
	}
	d, err := NewDaemon(DaemonOptions{StateDir: root, GatewayCfg: &gwCfg})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "test"},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Egresses:        map[string]policy.Egress{"gemini": {DisplayName: "Gemini", Enabled: true, Mode: "automatic"}},
		Providers:       map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}},
	}
	base := policy.BaseBundle{Services: []policy.Service{{
		ID: "gemini", DisplayName: "Gemini", DefaultEgress: "gemini", Rules: []string{"DOMAIN,gemini.google.com"},
	}}}
	got, err := d.plat.Compile(context.Background(), p, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range got.Manifest.RouteUnits {
		if unit.Kind == "select" && slices.Equal(unit.ServiceIDs, []string{"gemini"}) &&
			slices.Equal(unit.RequiredProbeIDs, []string{"installed-gemini"}) {
			return
		}
	}
	t.Fatalf("expected independent Gemini route unit from installed probes.v1.json, got %+v", got.Manifest.RouteUnits)
}

func TestCompileAndReloadPreservesSlotsRollsBackAndReconcilesLiveListeners(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	write := func(path string, data []byte) {
		t.Helper()
		if err := atomicWriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	validator := filepath.Join(root, "validate")
	if err := os.WriteFile(validator, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "ucode":
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		case strings.Join(args, " ") == "-q get netfleet.config.profile":
			return []byte("file:OPL-NetFleet.json\n"), nil
		default:
			return nil, nil
		}
	}}
	plat := NewPlatform(root, NewGateway(GatewayConfig{StateRoot: root, Runner: runner, MihomoBin: validator}))
	var reloads atomic.Int32
	var rejectReload atomic.Bool
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/configs" && r.URL.Query().Get("force") == "true":
			reloads.Add(1)
			if rejectReload.Swap(false) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"fixture rejected candidate"}`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_, _ = w.Write([]byte(`{"proxies":{}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/NETFLEET-PROBE-SLOT-0":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer controller.Close()
	plat.MihomoClient = &reconciler.MihomoClient{BaseURL: controller.URL, Client: controller.Client()}
	rec := reconciler.New(plat, nil, filepath.Join(root, "recovery.json"))
	defer rec.Close()
	srv, err := api.NewServer(api.Options{StateDir: root, Reconciler: rec})
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{
		plat: plat, rec: rec, apiSrv: srv, base: &policy.BaseBundle{},
		store: policy.NewStore(filepath.Join(root, "policy.json")),
	}
	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "fixture", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"alpha": {Section: "alpha", Role: "primary", Billing: "subscription", Enabled: true},
		},
		Egresses:  map[string]policy.Egress{"overseas": {DisplayName: "海外加速", Mode: "automatic", Enabled: true}},
		Selection: policy.Selection{ProbeSlotCount: 1},
	}
	writeSub := func(section, node string) {
		t.Helper()
		write(filepath.Join(plat.SubscriptionsDir(), section+".yaml"), []byte(
			"proxies:\n  - {name: "+node+", type: http, server: 127.0.0.1, port: 18080}\n"))
	}
	writeSub("alpha", "fixture-first")

	startProbeProxy := func(password string) int {
		t.Helper()
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			request := r.Clone(r.Context())
			request.Header.Set("Authorization", r.Header.Get("Proxy-Authorization"))
			user, pass, ok := request.BasicAuth()
			if !ok || user != "netfleet" || pass != password {
				http.Error(w, "fixture proxy authentication failed", http.StatusProxyAuthRequired)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(proxy.Close)
		return proxy.Listener.Addr().(*net.TCPAddr).Port
	}
	const portName = "NETFLEET-PROBE-SLOT-0"
	slot := compiler.ProbeSlot{Name: portName, Group: portName, Port: startProbeProxy("fixture-first"), Password: "fixture-first"}
	writeLive := func(slot compiler.ProbeSlot) {
		t.Helper()
		raw, err := marshalJSON(map[string]any{"listeners": []any{
			map[string]any{"type": "http", "name": slot.Name, "proxy": slot.Group, "port": slot.Port,
				"users": []map[string]string{{"username": "netfleet", "password": slot.Password}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		write(plat.EffectiveConfigPath(), raw)
	}
	assertPool := func() {
		t.Helper()
		if d.slotPool == nil {
			t.Fatal("slot pool is missing")
		}
		results, err := d.slotPool.RunBatch(ctx, prober.Node{ProviderID: "alpha", Name: "fixture-first"},
			[]prober.ProbeSpec{{
				ID: "fixture", TimeoutMS: 1000,
				HTTPSteps: []prober.HTTPStep{{URL: "http://probe.invalid/", StepRules: []prober.MatchRule{{
					StatusIn: []int{204}, Verdict: prober.Passed, StopOnMatch: true,
				}}}},
			}}, prober.ProbeExecutor{})
		if err != nil || results["fixture"].State != prober.Passed {
			t.Fatalf("slot pool did not authenticate to the live listener: state=%s, error=%v", results["fixture"].State, err)
		}
	}
	writeLive(slot)
	for _, margin := range []int{150, 160} {
		p.Selection.RegionSwitchMarginMS = margin
		if err := d.compileAndReloadLocked(ctx, p, true); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.manifest.Slots, []compiler.ProbeSlot{slot}) ||
			!slices.Equal(readEffectiveProbeSlots(plat.EffectiveConfigPath(), ""), []compiler.ProbeSlot{slot}) {
			t.Fatal("hot reload changed the probe listener")
		}
		assertPool()
	}

	manifestPath := filepath.Join(plat.ProviderStageDir(), "manifest.json")
	providerPath := filepath.Join(plat.ProviderStageDir(), "provider-alpha.yaml")
	previousFiles := map[string][]byte{}
	for _, path := range []string{plat.CompiledProfilePath(), manifestPath, providerPath, plat.EffectiveConfigPath()} {
		previousFiles[path] = read(path)
	}
	previousManifest := d.manifest
	p.Providers["beta"] = policy.Provider{Section: "beta", Role: "reserve", Billing: "subscription", Enabled: true}
	writeSub("alpha", "fixture-changed")
	writeSub("beta", "fixture-added")
	p.Selection.RegionSwitchMarginMS = 170
	rejectReload.Store(true)
	if err := d.compileAndReloadLocked(ctx, p, true); err == nil || !strings.Contains(err.Error(), "fixture rejected candidate") {
		t.Fatalf("expected controller reload failure, got %v", err)
	}
	if reloads.Load() != 4 {
		t.Fatalf("expected two successful reloads, a rejection, and a rollback, got %d requests", reloads.Load())
	}
	for path, previous := range previousFiles {
		if !bytes.Equal(read(path), previous) {
			t.Errorf("%s was not restored", filepath.Base(path))
		}
	}
	if _, err := os.Stat(filepath.Join(plat.ProviderStageDir(), "provider-beta.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("new provider file was not removed: %v", err)
	}
	if d.manifest != previousManifest {
		t.Error("previous in-memory manifest was not restored")
	}
	events := srv.EventsSnapshotData().Events
	if !slices.ContainsFunc(events, func(e api.Event) bool { return e.Kind == "runtime.reload_failed" }) {
		t.Error("reload failure event is missing")
	}
	assertPool()

	slot.Password = "fixture-live:@"
	slot.Port = startProbeProxy(slot.Password)
	writeLive(slot)
	d.ensureRuntimeClientsLocked(ctx)
	if !slices.Equal(d.manifest.Slots, []compiler.ProbeSlot{slot}) || !bytes.Equal(read(manifestPath), previousFiles[manifestPath]) {
		t.Error("runtime clients did not reconcile the stale manifest against the live listener")
	}
	assertPool()
}

func TestGatewayAttachInstallsAndCleansIPv4LANThrowRoutes(t *testing.T) {
	sockDir, err := os.MkdirTemp("", "nf-gw-throw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	root := t.TempDir()
	stateRoot := filepath.Join(root, "etc", "opl-netfleet")
	runDir := filepath.Join(sockDir, "run")
	stateDir := filepath.Join(stateRoot, "native", "state")
	nikkiAssets := filepath.Join(root, "usr", "share", "opl-netfleet", "nikki")
	_ = os.MkdirAll(stateDir, 0o700)
	_ = os.MkdirAll(runDir, 0o700)
	_ = os.MkdirAll(nikkiAssets, 0o755)
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)

	cgroupRoot := filepath.Join(root, "sys", "fs", "cgroup")
	procRoot := filepath.Join(root, "proc")
	const fakePID = 4242
	_ = os.MkdirAll(cgroupRoot, 0o755)
	_ = os.WriteFile(filepath.Join(cgroupRoot, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(procRoot, strconv.Itoa(fakePID)), 0o755)

	fakeMihomoBin := filepath.Join(root, "mihomo")
	configPath := filepath.Join(runDir, "config.yaml")
	_ = os.WriteFile(filepath.Join(procRoot, strconv.Itoa(fakePID), "cmdline"),
		[]byte(strings.Join([]string{fakeMihomoBin, "-d", runDir, "-f", configPath}, "\x00")+"\x00"), 0o644)
	_ = os.WriteFile(filepath.Join(procRoot, strconv.Itoa(fakePID), "cgroup"),
		[]byte("0::/services/opl-netfleet-core\n"), 0o644)

	controllerSock := filepath.Join(runDir, "controller.sock")
	unixLn, err := net.Listen("unix", controllerSock)
	if err != nil {
		t.Fatal(err)
	}
	defer unixLn.Close()
	unixSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
	})}
	go func() { _ = unixSrv.Serve(unixLn) }()
	defer unixSrv.Close()

	var mainDevRoutesMu sync.Mutex
	mainDevRoutes := "198.51.100.0/24 proto kernel scope link src 198.51.100.1\n198.51.100.55 proto static scope link\ndefault dev br-lan scope link\n"
	nftActive := false
	v4RuleActive := false
	v4LocalActive := false
	v4Throws := map[string]bool{}

	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case cmd == "ubus call service list {\"name\":\"opl-netfleet-core\"}":
			return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":true,"pid":4242}}}}`), nil
		case cmd == "uci -q get netfleet.proxy.ipv4_proxy":
			return []byte("1\n"), nil
		case cmd == "uci -q get netfleet.proxy.ipv6_proxy":
			return []byte("0\n"), nil
		case cmd == "uci -q get netfleet.proxy.lan_inbound_interface":
			return []byte("lan\n"), nil
		case cmd == `ubus call network.interface status {"interface":"lan"}`:
			return []byte(`{"up":true,"l3_device":"br-lan","device":"br-lan"}`), nil
		case cmd == "ip -4 route show table main dev br-lan":
			mainDevRoutesMu.Lock()
			out := mainDevRoutes
			mainDevRoutesMu.Unlock()
			return []byte(out), nil
		case cmd == "utpl -S "+filepath.Join(nikkiAssets, "hijack.ut"):
			return []byte("table inet netfleet { }\n"), nil
		case strings.HasPrefix(cmd, "nft -c -f "):
			return nil, nil
		case strings.HasPrefix(cmd, "nft -f "):
			nftActive = true
			return nil, nil
		case cmd == "nft delete table inet netfleet":
			nftActive = false
			return nil, nil
		case cmd == "nft -j list tables":
			if nftActive {
				return []byte(`{"nftables":[{"table":{"family":"inet","name":"netfleet"}}]}`), nil
			}
			return []byte(`{"nftables":[]}`), nil
		case cmd == "ip -4 route add local default dev lo table 11900":
			v4LocalActive = true
			return nil, nil
		case cmd == "ip -4 route del local default dev lo table 11900":
			v4LocalActive = false
			return nil, nil
		case strings.HasPrefix(cmd, "ip -4 route add throw ") && strings.HasSuffix(cmd, " table 11900"):
			cidr := strings.TrimSuffix(strings.TrimPrefix(cmd, "ip -4 route add throw "), " table 11900")
			v4Throws[cidr] = true
			return nil, nil
		case strings.HasPrefix(cmd, "ip -4 route del throw ") && strings.HasSuffix(cmd, " table 11900"):
			cidr := strings.TrimSuffix(strings.TrimPrefix(cmd, "ip -4 route del throw "), " table 11900")
			delete(v4Throws, cidr)
			return nil, nil
		case cmd == "ip -4 route show table 11900":
			var lines []string
			if v4LocalActive {
				lines = append(lines, "local default dev lo scope host")
			}
			for cidr := range v4Throws {
				// iproute2 omits /32 suffix when printing single-host routes.
				lines = append(lines, "throw "+strings.TrimSuffix(cidr, "/32"))
			}
			if len(lines) == 0 {
				return []byte("Error: ipv4: FIB table does not exist.\n"), errors.New("exit status 2")
			}
			return []byte(strings.Join(lines, "\n") + "\n"), nil
		case cmd == "ip -4 rule add pref 11900 fwmark 0x40000000/0x40000000 table 11900":
			v4RuleActive = true
			return nil, nil
		case cmd == "ip -4 rule del pref 11900 fwmark 0x40000000/0x40000000 table 11900":
			v4RuleActive = false
			return nil, nil
		case cmd == "ip -4 rule show":
			if v4RuleActive {
				return []byte("0:\tfrom all lookup local\n11900:\tfrom all fwmark 0x40000000/0x40000000 lookup 11900\n"), nil
			}
			return []byte("0:\tfrom all lookup local\n"), nil
		}
		return nil, nil
	}}

	gw := NewGateway(GatewayConfig{
		StateRoot:   stateRoot,
		NativeRoot:  filepath.Join(stateRoot, "native"),
		RunDir:      runDir,
		StateDir:    stateDir,
		NikkiAssets: nikkiAssets,
		BackendFile: filepath.Join(stateRoot, "backend.json"),
		MihomoBin:   fakeMihomoBin,
		CgroupRoot:  cgroupRoot,
		ProcRoot:    procRoot,
		Runner:      runner,
	})

	ctx := context.Background()
	st, err := gw.Attach(ctx)
	if err != nil {
		t.Fatalf("Attach() failed: %v", err)
	}
	if st["ready"] != true || st["attached"] != true {
		t.Fatalf("expected attached ready state, got %+v", st)
	}
	wantThrows := []string{"198.51.100.0/24", "198.51.100.55/32"}
	for _, cidr := range wantThrows {
		if !v4Throws[cidr] {
			t.Fatalf("expected throw route for %s to be installed, got %v", cidr, v4Throws)
		}
	}

	own := gw.readOwnership()
	if own == nil || !slices.Equal(own.ThrowRoutes, wantThrows) {
		t.Fatalf("expected ownership throw_routes=%v, got %+v", wantThrows, own)
	}

	// Simulate an externally added LAN subnet so Watch/Status triggers re-attach self-healing.
	mainDevRoutesMu.Lock()
	mainDevRoutes += "203.0.113.0/24 proto kernel scope link src 203.0.113.1\n"
	mainDevRoutesMu.Unlock()
	if st := gw.Status(ctx); st["attached"] != false {
		t.Fatalf("expected attached=false when new LAN subnet lacks throw route, got %+v", st)
	}
	if _, err := gw.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile() failed: %v", err)
	}
	if !v4Throws["203.0.113.0/24"] {
		t.Fatalf("expected Reconcile to install throw route for new LAN subnet, got %v", v4Throws)
	}

	if err := gw.Cleanup(ctx); err != nil {
		t.Fatalf("Cleanup() failed: %v", err)
	}
	if len(v4Throws) != 0 || v4LocalActive || v4RuleActive || nftActive {
		t.Fatalf("expected full cleanup, remaining throws=%v local=%v rule=%v nft=%v", v4Throws, v4LocalActive, v4RuleActive, nftActive)
	}
}

func TestParseUCISectionsUnquotesMultiItemListsAndStatusProjectsLANRuntime(t *testing.T) {
	uciOut := strings.Join([]string{
		"netfleet.@nameserver[0]=nameserver",
		"netfleet.@nameserver[0].enabled='1'",
		"netfleet.@nameserver[0].type='nameserver'",
		"netfleet.@nameserver[0].nameserver='https://223.5.5.5/dns-query' 'https://223.6.6.6/dns-query'",
		"netfleet.alpha=subscription",
		"netfleet.alpha.name='Provider Alpha'",
	}, "\n")
	sections := parseUCISections(uciOut)
	if len(sections) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(sections))
	}
	wantDNS := []string{"https://223.5.5.5/dns-query", "https://223.6.6.6/dns-query"}
	if !slices.Equal(sections[0].Lists["nameserver"], wantDNS) {
		t.Fatalf("expected clean DNS list %v, got %v", wantDNS, sections[0].Lists["nameserver"])
	}
	if sections[1].Options["name"] != "Provider Alpha" {
		t.Fatalf("expected single-quoted option with space preserved, got %q", sections[1].Options["name"])
	}

	root := t.TempDir()
	uiDir := filepath.Join(root, "run", "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch cmd {
		case "uci -q get netfleet.config.profile":
			return []byte("file:OPL-NetFleet.json\n"), nil
		case "uci -q get netfleet.proxy.enabled",
			"uci -q get netfleet.proxy.lan_proxy",
			"uci -q get netfleet.proxy.router_proxy",
			"uci -q get netfleet.proxy.ipv4_proxy",
			"uci -q get netfleet.proxy.ipv4_dns_hijack":
			return []byte("1\n"), nil
		case "uci -q get netfleet.mixin.api_listen":
			return []byte("0.0.0.0:9090\n"), nil
		case `ubus call service list {"name":"opl-netfleet-core"}`:
			return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":true,"pid":4242}}}}`), nil
		}
		return nil, nil
	}}
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = root
	gwCfg.NativeRoot = filepath.Join(root, "native")
	gwCfg.RunDir = filepath.Join(root, "run")
	gwCfg.StateDir = filepath.Join(root, "native", "state")
	gwCfg.BackendFile = filepath.Join(root, "backend.json")
	procDir := filepath.Join(root, "proc")
	fakeBin := filepath.Join(root, "mihomo")
	_ = os.MkdirAll(filepath.Join(procDir, "4242"), 0o755)
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(filepath.Join(procDir, "4242", "cmdline"),
		[]byte(strings.Join([]string{fakeBin, "-d", gwCfg.RunDir, "-f", filepath.Join(gwCfg.RunDir, "config.yaml")}, "\x00")+"\x00"), 0o644)
	gwCfg.MihomoBin = fakeBin
	gwCfg.ProcRoot = procDir
	gwCfg.Runner = runner
	_ = os.WriteFile(gwCfg.BackendFile, []byte(`{"kind":"native-mihomo"}`), 0o600)

	d, err := NewDaemon(DaemonOptions{Version: "1.0.3", StateDir: root, GatewayCfg: &gwCfg})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers:       map[string]policy.Provider{"alpha": {Section: "alpha", Enabled: true, Role: "primary", Billing: "subscription"}},
		Egresses:        map[string]policy.Egress{"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"}},
		Automation:      policy.Automation{Enabled: true, SelectionIntervalSeconds: 1800},
	}
	rev, _ := d.store.Write(p, "")
	d.apiSrv.SetPolicyState(p, rev)

	st := d.statusPayload(context.Background())
	rt := st["runtime"].(map[string]any)
	lan := rt["lan_runtime"].(map[string]any)
	if lan["lan_proxy_enabled"] != true || lan["dns_hijack_enabled"] != true || lan["dashboard_lan_ready"] != true || lan["api_listen"] != "0.0.0.0:9090" {
		t.Fatalf("unexpected lan_runtime projection: %+v", lan)
	}
	sup := rt["supervisor"].(map[string]any)
	if sup["enabled"] != true || sup["installed"] != true {
		t.Fatalf("unexpected supervisor projection: %+v", sup)
	}
}
