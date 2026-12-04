package openwrt

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRenderProfilePreservesRcodeSuccessWhenNameserverPolicyReplaced(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultGatewayConfig()
	cfg.StateRoot = root
	cfg.NativeRoot = filepath.Join(root, "native")
	cfg.RunDir = filepath.Join(root, "native", "run")
	cfg.StateDir = filepath.Join(root, "native", "state")
	cfg.BackendFile = filepath.Join(root, "backend.json")
	cfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case cmd == "uci -q get netfleet.config.profile":
			return []byte("file:OPL-NetFleet.json\n"), nil
		case cmd == "uci -q get netfleet.mixin.dns_nameserver_policy":
			return []byte("1\n"), nil
		case cmd == "uci -q get netfleet.proxy.tcp_mode", cmd == "uci -q get netfleet.proxy.udp_mode":
			return []byte("tproxy\n"), nil
		case strings.Contains(cmd, "ucode -S"):
			return []byte(`{"allow-lan":true,"tproxy-port":7892,"dns":{"enable":true,"listen":"[::]:1053"}}`), nil
		}
		return nil, nil
	}}
	if err := os.MkdirAll(filepath.Join(cfg.NativeRoot, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.BackendFile, []byte(`{"kind":"native-mihomo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.NativeRoot, "profiles", "OPL-NetFleet.json"), []byte(`{
		"hosts":{"assets1.xboxlive.com":"198.19.254.254"},
		"dns":{
			"nameserver":["223.5.5.5"],
			"nameserver-policy":{
				"assets1.xboxlive.com":"rcode://success",
				"unmapped.example":"rcode://success"
			}
		},
		"rules":["MATCH,DIRECT"]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	rendered, err := NewGateway(cfg).RenderProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dnsMap := rendered["dns"].(map[string]any)
	policies := dnsMap["nameserver-policy"].(map[string]any)
	if policies["assets1.xboxlive.com"] != "rcode://success" {
		t.Fatalf("direct-cdn rcode://success policy was stripped: %+v", policies)
	}
	if _, ok := policies["unmapped.example"]; ok {
		t.Fatalf("preserved rcode policy without matching hosts entry: %+v", policies)
	}
}

func TestGatewayWatchHungCoreFailOpenAndTransientRecovery(t *testing.T) {
	t.Run("transient not-ready recovers without cleanup or stop", func(t *testing.T) {
		fixture := newGatewayWatchFixture(t, 80*time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		go func() {
			time.Sleep(30 * time.Millisecond)
			if err := fixture.setControllerReady(true); err != nil {
				t.Errorf("start controller: %v", err)
			}
		}()
		watchErr := fixture.gw.Watch(ctx)
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if fixture.stopped || fixture.nftDeleted {
			t.Fatalf("transient hang triggered fail-open: stopped=%v nftDeleted=%v watchErr=%v calls=%v", fixture.stopped, fixture.nftDeleted, watchErr, fixture.calls)
		}
	})

	t.Run("continuous not-ready cleans hijack and stops core", func(t *testing.T) {
		fixture := newGatewayWatchFixture(t, 50*time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		watchErr := fixture.gw.Watch(ctx)
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if !fixture.nftDeleted || !fixture.stopped {
			t.Fatalf("hung core did not fail open: nftDeleted=%v stopped=%v watchErr=%v calls=%v", fixture.nftDeleted, fixture.stopped, watchErr, fixture.calls)
		}
	})
}

type gatewayWatchFixture struct {
	t           *testing.T
	gw          *Gateway
	mu          sync.Mutex
	nftActive   bool
	coreRun     bool
	stopped     bool
	nftDeleted  bool
	routeActive bool
	ruleActive  bool
	controller  net.Listener
	srv         *http.Server
	calls       []string
}

func newGatewayWatchFixture(t *testing.T, hangGrace time.Duration) *gatewayWatchFixture {
	t.Helper()
	root, err := os.MkdirTemp("", "nf-watch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	stateRoot := filepath.Join(root, "etc", "opl-netfleet")
	runDir := filepath.Join(root, "run")
	stateDir := filepath.Join(root, "state")
	procRoot := filepath.Join(root, "proc")
	cgroupRoot := filepath.Join(root, "cgroup")
	const pid = 4242
	for _, dir := range []string{stateRoot, runDir, stateDir, filepath.Join(procRoot, strconv.Itoa(pid)), cgroupRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cgroupRoot, "cgroup.controllers"), []byte("cpu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "mihomo")
	configPath := filepath.Join(runDir, "config.yaml")
	cmdline := strings.Join([]string{bin, "-d", runDir, "-f", configPath}, "\x00") + "\x00"
	if err := os.WriteFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline"), []byte(cmdline), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgroupRoot, "cgroup.controllers"), []byte("cpu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"), []byte("0::/services/opl-netfleet-core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	own := ownershipState{
		Service: "opl-netfleet-core", CorePID: pid, Table: "11900", Pref: "11900",
		Mark: "0x40000000", Mask: "0x40000000", Families: []int{4},
		ThrowRoutes: []string{"198.51.100.0/24"}, Bridge: map[string]string{},
	}
	if err := policyAtomicWriteJSON(filepath.Join(stateDir, "ownership.json"), own); err != nil {
		t.Fatal(err)
	}

	fixture := &gatewayWatchFixture{t: t, nftActive: true, coreRun: true, routeActive: true, ruleActive: true}
	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.calls = append(fixture.calls, cmd)
		switch {
		case cmd == `ubus call service list {"name":"opl-netfleet-core"}`:
			if fixture.coreRun {
				return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":true,"pid":4242}}}}`), nil
			}
			return []byte(`{"opl-netfleet-core":{"instances":{"core":{"running":false}}}}`), nil
		case cmd == "uci -q get netfleet.proxy.lan_inbound_interface":
			return []byte("lan\n"), nil
		case cmd == `ubus call network.interface status {"interface":"lan"}`:
			return []byte(`{"l3_device":"br-lan","device":"br-lan"}`), nil
		case cmd == "ip -4 route show table main dev br-lan":
			return []byte("198.51.100.0/24 proto kernel scope link src 198.51.100.1\n"), nil
		case cmd == "nft -j list tables":
			if fixture.nftActive {
				return []byte(`{"nftables":[{"table":{"family":"inet","name":"netfleet"}}]}`), nil
			}
			return []byte(`{"nftables":[]}`), nil
		case cmd == "nft delete table inet netfleet":
			fixture.nftActive = false
			fixture.nftDeleted = true
			return nil, nil
		case cmd == "ip -4 rule show":
			if fixture.ruleActive {
				return []byte("11900:\tfrom all fwmark 0x40000000/0x40000000 lookup 11900\n"), nil
			}
			return []byte("0:\tfrom all lookup local\n"), nil
		case cmd == "ip -4 route show table 11900":
			if fixture.routeActive {
				return []byte("local default dev lo scope host\nthrow 198.51.100.0/24\n"), nil
			}
			return []byte("Error: ipv4: FIB table does not exist.\n"), errors.New("exit status 2")
		case strings.HasPrefix(cmd, "ip -4 rule del"):
			fixture.ruleActive = false
			return nil, nil
		case strings.HasPrefix(cmd, "ip -4 route del"):
			fixture.routeActive = false
			return nil, nil
		case strings.HasPrefix(cmd, "sysctl -q -w "):
			return nil, nil
		case cmd == "/etc/init.d/opl-netfleet-core stop":
			fixture.stopped = true
			fixture.coreRun = false
			return nil, nil
		}
		return nil, nil
	}}
	gw := NewGateway(GatewayConfig{
		StateRoot: stateRoot, NativeRoot: filepath.Join(stateRoot, "native"), RunDir: runDir,
		StateDir: stateDir, BackendFile: filepath.Join(stateRoot, "backend.json"),
		MihomoBin: bin, CgroupRoot: cgroupRoot, ProcRoot: procRoot,
		HangGrace: hangGrace, Runner: runner,
	})
	gw.watchInterval = 10 * time.Millisecond
	fixture.gw = gw
	return fixture
}

func (f *gatewayWatchFixture) setControllerReady(ready bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.controller != nil {
		_ = f.controller.Close()
		_ = os.Remove(filepath.Join(f.gw.cfg.RunDir, "controller.sock"))
		f.controller = nil
	}
	if !ready {
		return nil
	}
	ln, err := net.Listen("unix", filepath.Join(f.gw.cfg.RunDir, "controller.sock"))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
	})}
	f.controller = ln
	f.srv = srv
	go func() { _ = srv.Serve(ln) }()
	return nil
}

func policyAtomicWriteJSON(path string, value any) error {
	raw, err := marshalJSON(value)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, raw, 0o600)
}
