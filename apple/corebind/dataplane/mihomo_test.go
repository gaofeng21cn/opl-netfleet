package dataplane

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/appletunnel"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

func writeJSONFixture(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func startLocalHTTPForwardProxy(t *testing.T, artificialDelay time.Duration) (string, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if artificialDelay > 0 {
			time.Sleep(artificialDelay)
		}
		if r.Method == http.MethodConnect {
			upConn, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				upConn.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			cliConn, _, err := hj.Hijack()
			if err != nil {
				upConn.Close()
				return
			}
			_, _ = cliConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() {
				defer upConn.Close()
				defer cliConn.Close()
				_, _ = io.Copy(upConn, cliConn)
			}()
			go func() {
				defer upConn.Close()
				defer cliConn.Close()
				_, _ = io.Copy(cliConn, upConn)
			}()
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func TestEmbeddedMihomoDataplaneEndToEndWithAppleTunnelEngine(t *testing.T) {
	probeTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer probeTarget.Close()

	sgHost, sgPort := startLocalHTTPForwardProxy(t, 5*time.Millisecond)
	jpHost, jpPort := startLocalHTTPForwardProxy(t, 85*time.Millisecond)

	appGroup := t.TempDir()
	for _, sub := range []string{"policy-sources", "subscriptions", "mihomo-home"} {
		if err := os.MkdirAll(filepath.Join(appGroup, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	base := map[string]any{
		"id":             "base-v2",
		"bundle_version": 2,
		"rule-providers": map[string]any{},
		"services": []map[string]any{
			{
				"id":             "openai",
				"display_name":   "OpenAI",
				"business_group": "ai",
				"default_egress": "openai",
				"rules":          []string{"DOMAIN-SUFFIX,openai.com"},
			},
		},
	}
	writeJSONFixture(t, filepath.Join(appGroup, "policy-sources", "base-v2.json"), base)

	subDoc := map[string]any{
		"proxies": []map[string]any{
			{"name": "SG-01", "type": "http", "server": sgHost, "port": sgPort},
			{"name": "JP-01", "type": "http", "server": jpHost, "port": jpPort},
		},
	}
	writeJSONFixture(t, filepath.Join(appGroup, "subscriptions", "doggy.yaml"), subDoc)

	pol := map[string]any{
		"schema_version":   3,
		"main":             map[string]any{"target": "apple", "enabled": true},
		"policy_source":    map[string]any{"kind": "bundle", "ref": "bundle:base-v2"},
		"recovery_profile": map[string]any{"ref": "file:Original.json"},
		"providers": map[string]any{
			"doggy": map[string]any{"section": "doggy", "enabled": true, "role": "primary", "billing": "subscription"},
		},
		"regions": map[string]any{
			"sg": map[string]any{"display_name": "Singapore", "mode": "auto"},
			"jp": map[string]any{"display_name": "Japan", "mode": "auto"},
		},
		"provider_regions": map[string]any{
			"doggy": []map[string]any{
				{"region": "sg", "filter": "SG"},
				{"region": "jp", "filter": "JP"},
			},
		},
		"egresses": map[string]any{
			"overseas": map[string]any{"display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"},
			"openai":   map[string]any{"display_name": "OpenAI", "enabled": true, "display_order": 2, "mode": "automatic"},
		},
		"checks": map[string]any{
			"latency": map[string]any{"url": probeTarget.URL},
		},
	}
	writeJSONFixture(t, filepath.Join(appGroup, "policy.json"), pol)

	dp, err := NewMihomoDataplane(Options{
		HomeDir:            appGroup,
		DisableProcessScan: true,
	})
	if err != nil {
		t.Fatalf("NewMihomoDataplane: %v", err)
	}

	eng, err := appletunnel.NewEngine(appletunnel.Config{
		ProfileKind: appletunnel.KindMobileExtension,
		AppGroupDir: appGroup,
	}, dp)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("CompileAndStart: %v", err)
	}

	routes, err := eng.ProbeAndSelect(context.Background(), "")
	if err != nil {
		t.Fatalf("ProbeAndSelect: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("expected 2 route states, got %d", len(routes))
	}
	if got := dp.CurrentSelection("海外加速"); got != "[doggy] SG-01" {
		t.Fatalf("expected embedded Mihomo selector 海外加速=[doggy] SG-01, got %q", got)
	}

	code, body := eng.DispatchAPI(http.MethodPost, "/v1/egresses/openai/select", []byte(`{"region":"jp","reconnect":true}`))
	if code != http.StatusOK {
		t.Fatalf("POST /v1/egresses/openai/select code=%d body=%s", code, string(body))
	}
	if got := dp.CurrentSelection("OpenAI"); got != "[doggy] JP-01" {
		t.Fatalf("expected embedded Mihomo selector OpenAI=[doggy] JP-01, got %q", got)
	}

	metrics := eng.RuntimeMetrics()
	if metrics.HeapInuseBytes >= 50<<20 {
		t.Fatalf("expected HeapInuseBytes well below 50 MiB, got %d bytes", metrics.HeapInuseBytes)
	}
}

func startRewriteHTTPForwardProxy(t *testing.T, rewrites map[string]string) (string, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Host
		if override, ok := rewrites[strings.ToLower(target)]; ok {
			target = override
		}
		if r.Method == http.MethodConnect {
			upConn, err := net.DialTimeout("tcp", target, 3*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				upConn.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			cliConn, _, err := hj.Hijack()
			if err != nil {
				upConn.Close()
				return
			}
			_, _ = cliConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() {
				defer upConn.Close()
				defer cliConn.Close()
				_, _ = io.Copy(upConn, cliConn)
			}()
			go func() {
				defer upConn.Close()
				defer cliConn.Close()
				_, _ = io.Copy(cliConn, upConn)
			}()
			return
		}
		http.Error(w, "connect required", http.StatusMethodNotAllowed)
	}))
	t.Cleanup(srv.Close)
	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func inetChecksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func transportChecksum(srcIP, dstIP net.IP, proto uint8, seg []byte) uint16 {
	pseudo := make([]byte, 12+len(seg))
	copy(pseudo[0:4], srcIP.To4())
	copy(pseudo[4:8], dstIP.To4())
	pseudo[8] = 0
	pseudo[9] = proto
	binary.BigEndian.PutUint16(pseudo[10:12], uint16(len(seg)))
	copy(pseudo[12:], seg)
	return inetChecksum(pseudo)
}

func buildIPv4Packet(srcIP, dstIP net.IP, proto uint8, payload []byte) []byte {
	totalLen := 20 + len(payload)
	pkt := make([]byte, 4+totalLen)
	// 4-byte Darwin utun AF_INET header
	pkt[3] = byte(unix.AF_INET)
	ip := pkt[4:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(ip[4:6], 0x1234)
	ip[6] = 0x40 // DF
	ip[8] = 64   // TTL
	ip[9] = proto
	copy(ip[12:16], srcIP.To4())
	copy(ip[16:20], dstIP.To4())
	binary.BigEndian.PutUint16(ip[10:12], inetChecksum(ip[:20]))
	copy(ip[20:], payload)
	return pkt
}

func buildUDPIPv4Packet(srcIP, dstIP net.IP, srcPort, dstPort uint16, payload []byte) []byte {
	seg := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(seg[0:2], srcPort)
	binary.BigEndian.PutUint16(seg[2:4], dstPort)
	binary.BigEndian.PutUint16(seg[4:6], uint16(len(seg)))
	copy(seg[8:], payload)
	binary.BigEndian.PutUint16(seg[6:8], transportChecksum(srcIP, dstIP, 17, seg))
	return buildIPv4Packet(srcIP, dstIP, 17, seg)
}

func buildTCPIPv4Packet(srcIP, dstIP net.IP, srcPort, dstPort uint16, seq, ack uint32, flags uint8, payload []byte) []byte {
	seg := make([]byte, 20+len(payload))
	binary.BigEndian.PutUint16(seg[0:2], srcPort)
	binary.BigEndian.PutUint16(seg[2:4], dstPort)
	binary.BigEndian.PutUint32(seg[4:8], seq)
	binary.BigEndian.PutUint32(seg[8:12], ack)
	seg[12] = 5 << 4 // 20-byte TCP header
	seg[13] = flags
	binary.BigEndian.PutUint16(seg[14:16], 65535)
	copy(seg[20:], payload)
	binary.BigEndian.PutUint16(seg[16:18], transportChecksum(srcIP, dstIP, 6, seg))
	return buildIPv4Packet(srcIP, dstIP, 6, seg)
}

func readTUNIPv4Packet(t *testing.T, fd int, timeout time.Duration) (proto uint8, srcIP, dstIP net.IP, transport []byte) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		n, err := unix.Read(fd, buf)
		if err != nil || n < 24 {
			continue
		}
		if buf[3] != byte(unix.AF_INET) {
			continue
		}
		ip := buf[4:n]
		if ip[0]>>4 != 4 {
			continue
		}
		ihl := int(ip[0]&0x0f) * 4
		if len(ip) < ihl {
			continue
		}
		return ip[9], net.IP(append([]byte(nil), ip[12:16]...)), net.IP(append([]byte(nil), ip[16:20]...)), append([]byte(nil), ip[ihl:]...)
	}
	t.Fatalf("timed out waiting for IPv4 packet from TUN socket")
	return 0, nil, nil, nil
}

func TestIOSProjectionSanitizesDNSAndReportsControllerAvailable(t *testing.T) {
	builtinDir, err := filepath.Abs(filepath.Join("..", "..", "Resources", "builtin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(builtinDir, "policy-sources", "base-v2.json")); err != nil {
		t.Fatalf("expected shipped builtin dir at %s: %v", builtinDir, err)
	}

	probeTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer probeTarget.Close()
	pxHost, pxPort := startLocalHTTPForwardProxy(t, 2*time.Millisecond)

	appGroup := t.TempDir()
	for _, sub := range []string{"subscriptions", "rulesets", "providers"} {
		if err := os.MkdirAll(filepath.Join(appGroup, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Include one real IP proxy for live ProbeAndSelect plus a hostname proxy to verify no "system" resolver remains.
	subDoc := map[string]any{
		"proxies": []map[string]any{
			{"name": "HK-01", "type": "http", "server": pxHost, "port": pxPort},
			{"name": "US-Domain", "type": "http", "server": "edge.example.invalid", "port": 443},
		},
	}
	writeJSONFixture(t, filepath.Join(appGroup, "subscriptions", "cloudsub.yaml"), subDoc)

	pol := map[string]any{
		"schema_version":   3,
		"main":             map[string]any{"target": "apple", "enabled": true},
		"policy_source":    map[string]any{"kind": "bundle", "ref": "bundle:base-v2"},
		"recovery_profile": map[string]any{"ref": "file:Original.json"},
		"providers": map[string]any{
			"cloudsub": map[string]any{"section": "cloudsub", "enabled": true, "role": "primary", "billing": "subscription"},
		},
		"regions": map[string]any{
			"hk": map[string]any{"display_name": "Hong Kong", "mode": "auto"},
			"us": map[string]any{"display_name": "United States", "mode": "auto"},
		},
		"provider_regions": map[string]any{
			"cloudsub": []map[string]any{
				{"region": "hk", "filter": "HK"},
				{"region": "us", "filter": "US"},
			},
		},
		"egresses": map[string]any{
			"overseas": map[string]any{"display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"},
		},
		"checks": map[string]any{
			"latency": map[string]any{"url": probeTarget.URL},
		},
	}
	writeJSONFixture(t, filepath.Join(appGroup, "policy.json"), pol)

	dp, err := NewMihomoDataplane(Options{
		HomeDir:            appGroup,
		DisableProcessScan: true,
	})
	if err != nil {
		t.Fatalf("NewMihomoDataplane: %v", err)
	}

	eng, err := appletunnel.NewEngine(appletunnel.Config{
		ProfileKind: appletunnel.KindMobileExtension,
		AppGroupDir: appGroup,
		BuiltinDir:  builtinDir,
	}, dp)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("CompileAndStart: %v", err)
	}

	dp.mu.Lock()
	rawCfg := append([]byte(nil), dp.lastRawJSON...)
	dp.mu.Unlock()
	if strings.Contains(strings.ToLower(string(rawCfg)), `"system"`) {
		t.Fatalf("compiled iOS config must not reference system /etc/resolv.conf resolver: %s", string(rawCfg))
	}
	var cfgMap map[string]any
	if err := json.Unmarshal(rawCfg, &cfgMap); err != nil {
		t.Fatal(err)
	}
	dnsMap, _ := cfgMap["dns"].(map[string]any)
	if dnsMap["enhanced-mode"] != "fake-ip" {
		t.Fatalf("expected fake-ip DNS mode, got %v", dnsMap["enhanced-mode"])
	}
	sniffer, _ := cfgMap["sniffer"].(map[string]any)
	if sniffer["enable"] != true {
		t.Fatalf("expected sniffer enabled in iOS config, got %+v", sniffer)
	}

	if _, err := eng.ProbeAndSelect(context.Background(), ""); err != nil {
		t.Fatalf("ProbeAndSelect: %v", err)
	}

	code, statusBytes := eng.DispatchAPI(http.MethodGet, "/v1/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/status code=%d body=%s", code, string(statusBytes))
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Runtime struct {
				ControllerAvailable bool `json:"controller_available"`
				NetFleetPresent     bool `json:"netfleet_present"`
				MihomoRunning       bool `json:"mihomo_running"`
				RuntimeOK           bool `json:"runtime_ok"`
			} `json:"runtime"`
			Providers []struct {
				ID          string         `json:"id"`
				BestDelayMS *int           `json:"best_delay_ms"`
				Measurement map[string]any `json:"measurement"`
			} `json:"providers"`
			Regions []struct {
				ID              string `json:"id"`
				LastBestDelayMS *int   `json:"last_best_delay_ms"`
			} `json:"regions"`
			Egresses []struct {
				ID      string `json:"id"`
				DelayMS *int   `json:"delay_ms"`
			} `json:"egresses"`
		} `json:"result"`
	}
	if err := json.Unmarshal(statusBytes, &env); err != nil {
		t.Fatalf("decode /v1/status: %v", err)
	}
	r := env.Result.Runtime
	if !r.ControllerAvailable || !r.NetFleetPresent || !r.MihomoRunning || !r.RuntimeOK {
		t.Fatalf("expected all runtime flags true, got %+v", r)
	}
	if len(env.Result.Providers) == 0 || env.Result.Providers[0].BestDelayMS == nil || *env.Result.Providers[0].BestDelayMS <= 0 || env.Result.Providers[0].Measurement == nil {
		t.Fatalf("expected populated provider latency & measurement after ProbeAndSelect, got %+v", env.Result.Providers)
	}
	if len(env.Result.Egresses) == 0 || env.Result.Egresses[0].DelayMS == nil || *env.Result.Egresses[0].DelayMS <= 0 {
		t.Fatalf("expected egress delay_ms populated, got %+v", env.Result.Egresses)
	}
	foundHKDelay := false
	for _, reg := range env.Result.Regions {
		if reg.ID == "hk" && reg.LastBestDelayMS != nil && *reg.LastBestDelayMS > 0 {
			foundHKDelay = true
		}
	}
	if !foundHKDelay {
		t.Fatalf("expected hk region last_best_delay_ms populated, got %+v", env.Result.Regions)
	}
}

func TestTUNPacketFlowFakeIPDNSAndYouTubeProxyRouting(t *testing.T) {
	builtinDir, err := filepath.Abs(filepath.Join("..", "..", "Resources", "builtin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(builtinDir, "rulesets", "youtube-domain.mrs")); err != nil {
		t.Fatalf("expected shipped youtube-domain.mrs at %s: %v", builtinDir, err)
	}

	upstreamYT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generate_204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		payload := "YOUTUBE_OK host=" + r.Host
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, payload)
	}))
	defer upstreamYT.Close()
	ytAddr := upstreamYT.Listener.Addr().String()

	pxHost, pxPort := startRewriteHTTPForwardProxy(t, map[string]string{
		"www.youtube.com:80": ytAddr,
		"youtube.com:80":     ytAddr,
	})

	appGroup := t.TempDir()
	for _, sub := range []string{"subscriptions", "rulesets", "providers"} {
		if err := os.MkdirAll(filepath.Join(appGroup, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeJSONFixture(t, filepath.Join(appGroup, "subscriptions", "doggy.yaml"), map[string]any{
		"proxies": []map[string]any{
			{"name": "YT-SG-01", "type": "http", "server": pxHost, "port": pxPort},
		},
	})
	writeJSONFixture(t, filepath.Join(appGroup, "policy.json"), map[string]any{
		"schema_version":   3,
		"main":             map[string]any{"target": "apple", "enabled": true},
		"policy_source":    map[string]any{"kind": "bundle", "ref": "bundle:base-v2"},
		"recovery_profile": map[string]any{"ref": "file:Original.json"},
		"providers": map[string]any{
			"doggy": map[string]any{"section": "doggy", "enabled": true, "role": "primary", "billing": "subscription"},
		},
		"regions": map[string]any{
			"sg": map[string]any{"display_name": "Singapore", "mode": "auto"},
		},
		"provider_regions": map[string]any{
			"doggy": []map[string]any{{"region": "sg", "filter": "YT-SG"}},
		},
		"egresses": map[string]any{
			"overseas": map[string]any{"display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"},
		},
		"checks": map[string]any{
			"latency": map[string]any{"url": upstreamYT.URL + "/generate_204"},
		},
	})

	sv, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	defer unix.Close(sv[0])
	defer unix.Close(sv[1])
	for _, fd := range sv {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 262144)
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 262144)
	}
	_ = unix.SetsockoptTimeval(sv[1], unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 3})

	dp, err := NewMihomoDataplane(Options{
		HomeDir:            appGroup,
		DisableProcessScan: true,
	})
	if err != nil {
		t.Fatalf("NewMihomoDataplane: %v", err)
	}
	eng, err := appletunnel.NewEngine(appletunnel.Config{
		ProfileKind: appletunnel.KindMobileExtension,
		AppGroupDir: appGroup,
		BuiltinDir:  builtinDir,
	}, dp)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// Configure TUN BEFORE CompileAndStart so startup applies config + TUN in one pass.
	if err := eng.ConfigureTUN(appletunnel.TUNOptions{
		Enable:         true,
		FileDescriptor: sv[0],
		Stack:          "gvisor",
		MTU:            1500,
		DNSHijack:      []string{"any:53", "tcp://any:53"},
	}); err != nil {
		t.Fatalf("ConfigureTUN: %v", err)
	}
	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("CompileAndStart: %v", err)
	}
	if st := dp.TUNStatus(); !st.Active {
		t.Fatalf("expected TUNStatus().Active == true, got %+v", st)
	}
	// Run a second compile/apply (simulating reconcile) and confirm dup() preserved sv[0].
	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("reconcile CompileAndStart: %v", err)
	}
	if _, err := eng.ProbeAndSelect(context.Background(), ""); err != nil {
		t.Fatalf("ProbeAndSelect: %v", err)
	}

	clientIP := net.ParseIP("198.18.0.1")
	dnsVIP := net.ParseIP("198.19.0.2")

	// 1) Inject raw IPv4+UDP DNS query for www.youtube.com -> expect Fake-IP 198.18.x.y back.
	q := new(dns.Msg)
	q.SetQuestion("www.youtube.com.", dns.TypeA)
	q.RecursionDesired = true
	qWire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(sv[1], buildUDPIPv4Packet(clientIP, dnsVIP, 54321, 53, qWire)); err != nil {
		t.Fatalf("write DNS UDP packet to TUN: %v", err)
	}

	var fakeIP net.IP
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		proto, _, _, trans := readTUNIPv4Packet(t, sv[1], time.Second)
		if proto != 17 || len(trans) < 8 {
			continue
		}
		dstPort := binary.BigEndian.Uint16(trans[2:4])
		if dstPort != 54321 {
			continue
		}
		resp := new(dns.Msg)
		if err := resp.Unpack(trans[8:]); err != nil {
			t.Fatalf("unpack DNS response: %v", err)
		}
		for _, ans := range resp.Answer {
			if a, ok := ans.(*dns.A); ok {
				fakeIP = a.A.To4()
				break
			}
		}
		if fakeIP != nil {
			break
		}
	}
	if fakeIP == nil || fakeIP[0] != 198 || fakeIP[1] != 18 {
		t.Fatalf("expected Fake-IP in 198.18.0.0/16 for www.youtube.com, got %v", fakeIP)
	}

	// 2) Drive raw TCP handshake + HTTP GET / HTTP/1.1 to Fake-IP:80 across TUN -> selected proxy -> upstreamYT.
	const cliPort = uint16(55123)
	const dstPort = uint16(80)
	cliSeq := uint32(0x10000001)
	if _, err := unix.Write(sv[1], buildTCPIPv4Packet(clientIP, fakeIP, cliPort, dstPort, cliSeq, 0, 0x02, nil)); err != nil {
		t.Fatalf("write TCP SYN: %v", err)
	}

	var srvNext uint32
	gotSynAck := false
	synDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(synDeadline) {
		proto, src, _, trans := readTUNIPv4Packet(t, sv[1], time.Second)
		if proto != 6 || !src.Equal(fakeIP) || len(trans) < 20 {
			continue
		}
		if binary.BigEndian.Uint16(trans[2:4]) != cliPort {
			continue
		}
		flags := trans[13]
		if flags&0x12 == 0x12 {
			srvSeq := binary.BigEndian.Uint32(trans[4:8])
			srvNext = srvSeq + 1
			gotSynAck = true
			break
		}
	}
	if !gotSynAck {
		t.Fatalf("timed out waiting for SYN-ACK from TUN gVisor stack")
	}

	cliSeq++
	// Complete handshake + send HTTP GET request.
	if _, err := unix.Write(sv[1], buildTCPIPv4Packet(clientIP, fakeIP, cliPort, dstPort, cliSeq, srvNext, 0x10, nil)); err != nil {
		t.Fatal(err)
	}
	httpReq := []byte("GET / HTTP/1.1\r\nHost: www.youtube.com\r\nConnection: keep-alive\r\n\r\n")
	if _, err := unix.Write(sv[1], buildTCPIPv4Packet(clientIP, fakeIP, cliPort, dstPort, cliSeq, srvNext, 0x18, httpReq)); err != nil {
		t.Fatal(err)
	}
	cliSeq += uint32(len(httpReq))

	var bodyBuf bytes.Buffer
	httpDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(httpDeadline) {
		proto, src, _, trans := readTUNIPv4Packet(t, sv[1], 1500*time.Millisecond)
		if proto != 6 || !src.Equal(fakeIP) || len(trans) < 20 {
			continue
		}
		if binary.BigEndian.Uint16(trans[2:4]) != cliPort {
			continue
		}
		dataOff := int(trans[12]>>4) * 4
		if dataOff < 20 || dataOff > len(trans) {
			continue
		}
		seq := binary.BigEndian.Uint32(trans[4:8])
		flags := trans[13]
		payload := trans[dataOff:]
		if len(payload) > 0 && seq == srvNext {
			bodyBuf.Write(payload)
			srvNext += uint32(len(payload))
		}
		if flags&0x01 != 0 && seq == srvNext {
			srvNext++
		}
		if len(payload) > 0 || flags&0x01 != 0 {
			_, _ = unix.Write(sv[1], buildTCPIPv4Packet(clientIP, fakeIP, cliPort, dstPort, cliSeq, srvNext, 0x10, nil))
		}
		if strings.Contains(bodyBuf.String(), "YOUTUBE_OK host=www.youtube.com") {
			break
		}
	}
	if !strings.Contains(bodyBuf.String(), "YOUTUBE_OK host=www.youtube.com") {
		t.Fatalf("expected HTTP response through TUN + proxy for www.youtube.com, got %q", bodyBuf.String())
	}

	// Verify /v1/connections records the live keep-alive YouTube flow and its proxy chain.
	connCode, connBytes := eng.DispatchAPI(http.MethodGet, "/v1/connections", nil)
	if connCode != http.StatusOK || !strings.Contains(string(connBytes), "www.youtube.com") {
		t.Fatalf("expected /v1/connections to contain www.youtube.com, code=%d body=%s", connCode, string(connBytes))
	}

	// Send FIN to tear down the test TCP stream cleanly.
	_, _ = unix.Write(sv[1], buildTCPIPv4Packet(clientIP, fakeIP, cliPort, dstPort, cliSeq, srvNext, 0x11, nil))

	// Verify /v1/logs exposes real Mihomo logs.
	logCode, logBytes := eng.DispatchAPI(http.MethodGet, "/v1/logs?limit=50", nil)
	if logCode != http.StatusOK || len(logBytes) == 0 {
		t.Fatalf("GET /v1/logs failed: code=%d body=%s", logCode, string(logBytes))
	}
}

func TestMeasureNodeDelayRejectsCaptive200OnGenerate204(t *testing.T) {
	captiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("captive portal login"))
	}))
	defer captiveSrv.Close()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer okSrv.Close()

	proxyHost, proxyPort := startLocalHTTPForwardProxy(t, 0)
	dp, err := NewMihomoDataplane(Options{
		HomeDir:            t.TempDir(),
		DisableProcessScan: true,
	})
	if err != nil {
		t.Fatalf("NewMihomoDataplane: %v", err)
	}
	defer dp.CloseAll()

	rawCfg, err := json.Marshal(map[string]any{
		"proxies": []map[string]any{
			{"name": "test-node", "type": "http", "server": proxyHost, "port": proxyPort},
		},
		"proxy-groups": []map[string]any{
			{"name": "GLOBAL", "type": "select", "proxies": []string{"test-node", "DIRECT"}},
		},
		"rules": []string{"MATCH,DIRECT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := dp.ApplyConfig(rawCfg); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	if d, err := dp.MeasureNodeDelay(context.Background(), "test-node", captiveSrv.URL+"/generate_204", 2500); err == nil {
		t.Fatalf("expected HTTP 200 captive response on /generate_204 to fail URLTest, got delay=%d", d)
	}
	delay, err := dp.MeasureNodeDelay(context.Background(), "test-node", okSrv.URL+"/generate_204", 2500)
	if err != nil || delay <= 0 {
		t.Fatalf("expected HTTP 204 response on /generate_204 to succeed with positive delay, got delay=%d err=%v", delay, err)
	}
}
