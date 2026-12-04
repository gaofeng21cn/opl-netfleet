package directcdn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func boolPtr(v bool) *bool { return &v }

func TestParseConfigVIPAndSeedValidation(t *testing.T) {
	for _, badVIP := range []string{
		"10.0.0.1",
		"172.16.0.1",
		"127.0.0.1",
		"169.254.1.1",
		"198.18.0.1",
		"198.18.254.254",
		"2001:db8::1",
		"not-an-ip",
	} {
		if IsNonPrivateIPv4(badVIP) {
			t.Fatalf("IsNonPrivateIPv4 unexpectedly accepted %q", badVIP)
		}
		raw := fmt.Sprintf(`{"schema":"%s","vip_ipv4":%q,"http_redirects":[],"ip_pools":[]}`, SchemaV1, badVIP)
		if _, err := ParseConfig([]byte(raw)); err == nil {
			t.Fatalf("ParseConfig unexpectedly accepted invalid VIP %q", badVIP)
		}
	}
	if !IsNonPrivateIPv4(DefaultVIPIPv4) {
		t.Fatalf("DefaultVIPIPv4 %q rejected", DefaultVIPIPv4)
	}

	seedPath := filepath.Join("..", "..", "..", "openwrt", "files", "etc", "opl-netfleet", "direct-cdn.v1.json")
	seedRaw, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(seedRaw)
	if err != nil {
		t.Fatalf("ParseConfig failed on bundled direct-cdn.v1.json: %v", err)
	}
	if cfg.VIPIPv4 != DefaultVIPIPv4 || len(cfg.HTTPRedirects) == 0 || len(cfg.IPPools) < 2 {
		t.Fatalf("unexpected parsed seed config: %+v", cfg)
	}
	var xboxPool *IPPool
	for i := range cfg.IPPools {
		if cfg.IPPools[i].ID == "xbox-cn-cdn" {
			xboxPool = &cfg.IPPools[i]
			break
		}
	}
	if xboxPool == nil || !slices.Contains(xboxPool.DiscoveryDomains, "assets1.xboxlive.cn") ||
		!slices.Contains(xboxPool.DiscoveryResolvers, "223.5.5.5:53") {
		t.Fatalf("expected xbox domestic discovery config, got %+v", xboxPool)
	}

	aliasCfg, err := ParseConfig([]byte(`{
		"schema":"opl-netfleet-direct-cdn.v1",
		"vip_ipv4":"198.19.254.254",
		"http_redirects":[],
		"ip_pools":[{
			"id":"alias-discovery","domains":["assets1.xboxlive.cn"],
			"seed_domains":["assets2.xboxlive.cn"],
			"dns_resolvers":["119.29.29.29"],
			"candidates_ipv4":["203.0.113.10"],
			"probe":{"protocol":"tcp_rtt","port":443}
		}],
		"future_field":{"ignored":true}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	pool := aliasCfg.IPPools[0]
	if !slices.Equal(pool.DiscoveryDomains, []string{"assets2.xboxlive.cn"}) ||
		!slices.Equal(pool.DiscoveryResolvers, []string{"119.29.29.29:53"}) {
		t.Fatalf("unexpected alias discovery normalization: %+v", pool)
	}
}

func TestDynamicDNSDiscoveryUsesUDPAndMergesCandidates(t *testing.T) {
	ln, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	discoveredIP := net.ParseIP("116.162.169.49").To4()
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		buf := make([]byte, 512)
		n, addr, readErr := ln.ReadFrom(buf)
		if readErr != nil {
			return
		}
		query := buf[:n]
		if len(query) < 12 {
			return
		}
		resp := append([]byte(nil), query...)
		resp[2], resp[3] = 0x81, 0x80
		resp[6], resp[7] = 0, 1
		resp[8], resp[9], resp[10], resp[11] = 0, 0, 0, 0
		resp = append(resp,
			0xc0, 0x0c,
			0x00, 0x01,
			0x00, 0x01,
			0x00, 0x00, 0x00, 0x3c,
			0x00, 0x04,
			discoveredIP[0], discoveredIP[1], discoveredIP[2], discoveredIP[3],
		)
		_, _ = ln.WriteTo(resp, addr)
	}()

	var dialed []string
	mgr := NewManager(ManagerOptions{
		DialContext: func(ctx context.Context, network, addr, iface string, timeout time.Duration) (net.Conn, error) {
			dialed = append(dialed, network+" "+addr+" "+iface)
			var d net.Dialer
			return d.DialContext(ctx, network, ln.LocalAddr().String())
		},
		Clock: func() time.Time { return time.Unix(1, 0) },
	})
	cfgRaw, _ := json.Marshal(Config{
		Schema:  SchemaV1,
		VIPIPv4: DefaultVIPIPv4,
		IPPools: []IPPool{{
			ID:                 "pool-discovery",
			Ecosystem:          "xbox",
			Domains:            []string{"assets1.xboxlive.cn"},
			DiscoveryDomains:   []string{"assets1.xboxlive.cn"},
			DiscoveryResolvers: []string{"127.0.0.1:53"},
			CandidatesIPv4:     []string{"203.0.113.10"},
			Probe:              PoolProbeSpec{Protocol: "tcp_rtt", Port: 443},
		}},
	})
	if err := mgr.UpdateConfig(cfgRaw); err != nil {
		t.Fatal(err)
	}
	mgr.mu.RLock()
	pool := mgr.cfg.IPPools[0]
	mgr.mu.RUnlock()
	got := mgr.discoverPoolCandidates(context.Background(), pool, "wan")
	if !slices.Equal(got, []string{"116.162.169.49"}) {
		t.Fatalf("unexpected discovered addresses: %v", got)
	}
	merged := mergeProbeCandidates(pool.CandidatesIPv4, []string{"203.0.113.11"}, got, 64)
	if !slices.Equal(merged, []string{"203.0.113.10", "203.0.113.11", "116.162.169.49"}) {
		t.Fatalf("unexpected merged candidates: %v", merged)
	}
	if !slices.Contains(dialed, "udp 127.0.0.1:53 wan") {
		t.Fatalf("expected UDP resolver dial through direct iface, got %v", dialed)
	}
	<-serveDone
}

func TestDegradedPoolGETAndHEADKeepDomesticTargetHost(t *testing.T) {
	mgr := NewManager(ManagerOptions{ListenAddr: "127.0.0.1:0"})
	defer mgr.StopAndCleanup()
	cfgRaw, _ := json.Marshal(Config{
		Schema:  SchemaV1,
		VIPIPv4: DefaultVIPIPv4,
		HTTPRedirects: []HTTPRedirect{{
			ID:           "xbox-cn",
			Ecosystem:    "xbox",
			SourceHosts:  []string{"assets1.xboxlive.com"},
			TargetHost:   "assets1.xboxlive.cn",
			FallbackHost: "assets1.xboxlive.com.edgesuite.net",
			ProbeHead:    &ProbeHeadSpec{PoolID: "xbox-cn-cdn"},
		}},
		IPPools: []IPPool{{
			ID:             "xbox-cn-cdn",
			Ecosystem:      "xbox",
			Domains:        []string{"assets1.xboxlive.cn"},
			CandidatesIPv4: []string{"203.0.113.10"},
			Probe:          PoolProbeSpec{Protocol: "http_range", Port: 80},
		}},
	})
	if err := mgr.UpdateConfig(cfgRaw); err != nil {
		t.Fatal(err)
	}
	pol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(true)}}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.poolState["xbox-cn-cdn"] = PoolRuntimeState{
		ID: "xbox-cn-cdn", Ecosystem: "xbox", State: "degraded_fallback_dns", SelectedIPs: []string{},
	}
	mgr.mu.Unlock()

	reqURL, _ := url.Parse("http://assets1.xboxlive.com/path/file.bin?token=abc")
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, hdr := mgr.evaluateRedirect(context.Background(), method, "assets1.xboxlive.com", reqURL)
		if status != http.StatusFound || hdr.Get("Location") != "http://assets1.xboxlive.cn/path/file.bin?token=abc" {
			t.Fatalf("%s degraded redirect = %d %q", method, status, hdr.Get("Location"))
		}
	}
}

func TestStateless302ResponderHeadProbeCacheAndConnectTunnel(t *testing.T) {
	var headHits atomic.Int32
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headHits.Add(1)
		switch {
		case strings.HasPrefix(r.URL.Path, "/okpkg/v1/"):
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/missing/v1/"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/slow/v1/"):
			time.Sleep(220 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer mirrorSrv.Close()
	mirrorHostPort := strings.TrimPrefix(mirrorSrv.URL, "http://")

	mgr := NewManager(ManagerOptions{
		ListenAddr: "127.0.0.1:0",
		DialContext: func(ctx context.Context, network, _, _ string, timeout time.Duration) (net.Conn, error) {
			d := net.Dialer{Timeout: timeout}
			return d.DialContext(ctx, network, mirrorHostPort)
		},
	})
	defer mgr.StopAndCleanup()

	cfgJSON := `{
		"schema": "opl-netfleet-direct-cdn.v1",
		"vip_ipv4": "198.19.254.254",
		"http_redirects": [{
			"id": "eco-alpha-302",
			"ecosystem": "eco-alpha",
			"source_hosts": ["dl-intl-1.example.com", "dl-intl-2.example.com"],
			"target_host": "dl-mirror.example.cn",
			"fallback_host": "dl-fallback.example.net",
			"preserve_path_and_query": true,
			"probe_head": {
				"enabled": true,
				"pool_id": "pool-mirror",
				"timeout_ms": 80,
				"cache_ttl_sec": 1800,
				"max_cache_entries": 64
			}
		}],
		"ip_pools": [{
			"id": "pool-mirror",
			"ecosystem": "eco-alpha",
			"domains": ["dl-mirror.example.cn"],
			"candidates_ipv4": ["203.0.113.10"],
			"probe": {"protocol": "http_range", "port": 80}
		}]
	}`
	pol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(true)}}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	if err := mgr.UpdateConfig([]byte(cfgJSON)); err != nil {
		t.Fatal(err)
	}
	port := mgr.ListenPort()
	if port <= 0 {
		t.Fatalf("expected active responder port, got %d", port)
	}

	noRedirCli := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	doReq := func(method, hostHeader, pathQuery string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, pathQuery), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostHeader
		resp, err := noRedirCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}

	// F8: Unknown Host -> 421 Misdirected Request; POST -> 405 Method Not Allowed.
	if resp := doReq(http.MethodGet, "router-admin.local", "/cgi-bin/luci"); resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("expected 421 on unknown Host, got %d", resp.StatusCode)
	}
	if resp := doReq(http.MethodPost, "dl-intl-1.example.com", "/okpkg/v1/a.bin"); resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("expected 405 on POST, got %d allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}

	// F4: 200 OK on mirror -> 302 to target_host + Cache-Control: no-store, max-age=0 + MRU prefix cache hit.
	resp1 := doReq(http.MethodGet, "dl-intl-1.example.com", "/okpkg/v1/chunk-01.bin?token=abc")
	if resp1.StatusCode != http.StatusFound ||
		resp1.Header.Get("Location") != "http://dl-mirror.example.cn/okpkg/v1/chunk-01.bin?token=abc" ||
		resp1.Header.Get("Cache-Control") != "no-store, max-age=0" {
		t.Fatalf("unexpected 302 hit response: status=%d hdr=%v", resp1.StatusCode, resp1.Header)
	}
	hitsAfterFirst := headHits.Load()
	resp2 := doReq(http.MethodGet, "dl-intl-2.example.com", "/okpkg/v1/chunk-02.bin?token=xyz")
	if resp2.StatusCode != http.StatusFound ||
		resp2.Header.Get("Location") != "http://dl-mirror.example.cn/okpkg/v1/chunk-02.bin?token=xyz" ||
		headHits.Load() != hitsAfterFirst {
		t.Fatalf("expected prefix cache hit without extra HEAD probe: status=%d loc=%q hits=%d->%d",
			resp2.StatusCode, resp2.Header.Get("Location"), hitsAfterFirst, headHits.Load())
	}

	// F4: 404 Not Found on mirror -> auto-fallback to fallback_host.
	resp404 := doReq(http.MethodGet, "dl-intl-1.example.com", "/missing/v1/new-patch.bin?ver=2")
	if resp404.StatusCode != http.StatusFound ||
		resp404.Header.Get("Location") != "http://dl-fallback.example.net/missing/v1/new-patch.bin?ver=2" {
		t.Fatalf("expected 302 fallback_host on 404, got status=%d loc=%q", resp404.StatusCode, resp404.Header.Get("Location"))
	}

	// F4: Timeout (>80ms) on mirror -> auto-fallback to fallback_host without stalling download client.
	respSlow := doReq(http.MethodGet, "dl-intl-1.example.com", "/slow/v1/archive.bin")
	if respSlow.StatusCode != http.StatusFound ||
		respSlow.Header.Get("Location") != "http://dl-fallback.example.net/slow/v1/archive.bin" {
		t.Fatalf("expected 302 fallback_host on HEAD timeout, got status=%d loc=%q", respSlow.StatusCode, respSlow.Header.Get("Location"))
	}

	// Verify HTTP CONNECT :80 proxy tunnel (used on macOS Desktop via NETFLEET-DIRECT-OPT).
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "CONNECT dl-intl-1.example.com:80 HTTP/1.1\r\nHost: dl-intl-1.example.com:80\r\n\r\n")
	br := bufio.NewReader(conn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || connectResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT :80 failed: resp=%+v err=%v", connectResp, err)
	}
	_, _ = fmt.Fprintf(conn, "GET /okpkg/v1/tunneled.bin HTTP/1.1\r\nHost: dl-intl-1.example.com\r\nConnection: close\r\n\r\n")
	innerResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil || innerResp.StatusCode != http.StatusFound ||
		innerResp.Header.Get("Location") != "http://dl-mirror.example.cn/okpkg/v1/tunneled.bin" {
		t.Fatalf("tunneled GET failed: resp=%+v err=%v", innerResp, err)
	}

	// CONNECT to port 443 must be rejected with 421.
	conn443, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn443.Close()
	_, _ = fmt.Fprintf(conn443, "CONNECT dl-intl-1.example.com:443 HTTP/1.1\r\nHost: dl-intl-1.example.com:443\r\n\r\n")
	resp443, err := http.ReadResponse(bufio.NewReader(conn443), &http.Request{Method: http.MethodConnect})
	if err != nil || resp443.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("expected 421 on CONNECT :443, got resp=%+v err=%v", resp443, err)
	}
}

func TestTwoStageProberHysteresisCircuitBreakerEscapeSwitchesAndZeroResidue(t *testing.T) {
	ctx := context.Background()
	payload64K := bytes.Repeat([]byte("A"), 65536)

	var mu sync.Mutex
	candDelays := map[string]time.Duration{
		"203.0.113.10": 60 * time.Millisecond,
		"203.0.113.11": 25 * time.Millisecond,
		"203.0.113.12": 5 * time.Millisecond,
	}
	candFail := map[string]bool{}

	makeCandSrv := func(candIP string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			delay := candDelays[candIP]
			fail := candFail[candIP]
			mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(payload64K)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.Copy(w, bytes.NewReader(payload64K))
		}))
	}
	srv10 := makeCandSrv("203.0.113.10")
	defer srv10.Close()
	srv11 := makeCandSrv("203.0.113.11")
	defer srv11.Close()
	srv12 := makeCandSrv("203.0.113.12")
	defer srv12.Close()

	addrMap := map[string]string{
		"203.0.113.10": strings.TrimPrefix(srv10.URL, "http://"),
		"203.0.113.11": strings.TrimPrefix(srv11.URL, "http://"),
		"203.0.113.12": strings.TrimPrefix(srv12.URL, "http://"),
	}

	rtPath := filepath.Join(t.TempDir(), "direct-cdn-runtime.json")
	mgr := NewManager(ManagerOptions{
		RuntimePath: rtPath,
		ListenAddr:  "127.0.0.1:0",
		DialContext: func(dctx context.Context, network, addr, _ string, timeout time.Duration) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			mu.Lock()
			fail := candFail[host]
			delay := candDelays[host]
			target, ok := addrMap[host]
			mu.Unlock()
			if fail || !ok {
				return nil, fmt.Errorf("candidate_unreachable:%s", host)
			}
			if delay > 0 {
				time.Sleep(delay / 4)
			}
			d := net.Dialer{Timeout: timeout}
			return d.DialContext(dctx, network, target)
		},
	})
	defer mgr.StopAndCleanup()

	cfgJSON := `{
		"schema": "opl-netfleet-direct-cdn.v1",
		"vip_ipv4": "198.19.254.254",
		"http_redirects": [{
			"id": "eco-alpha-redir",
			"ecosystem": "eco-alpha",
			"source_hosts": ["vip-src.example.com"],
			"target_host": "cdn-alpha.example.cn",
			"fallback_host": "cdn-fallback.example.net"
		}],
		"ip_pools": [
			{
				"id": "pool-alpha",
				"ecosystem": "eco-alpha",
				"domains": ["cdn-alpha.example.cn"],
				"suppress_aaaa": true,
				"candidates_ipv4": ["203.0.113.10", "203.0.113.11", "203.0.113.12"],
				"probe": {"protocol": "http_range", "port": 80, "expected_status": [200, 206], "top_k": 2}
			},
			{
				"id": "pool-beta",
				"ecosystem": "eco-beta",
				"domains": ["cdn-beta.example.com"],
				"suppress_aaaa": true,
				"candidates_ipv4": ["203.0.113.11"],
				"probe": {"protocol": "tcp_rtt", "port": 443, "top_k": 1}
			}
		]
	}`
	pol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(true)}}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	if err := mgr.UpdateConfig([]byte(cfgJSON)); err != nil {
		t.Fatal(err)
	}

	// 1. F6 Anti-Blackhole Invariant while pools are "cold":
	// Pool domains must NOT receive rcode://success before an IPv4 hosts entry exists,
	// whereas VIP source_hosts DO have paired hosts[vip-src.example.com]=198.19.254.254 + rcode://success.
	coldCfg := map[string]any{"dns": map[string]any{}}
	mgr.ApplyConfigOverlay(coldCfg, pol, true)
	coldHosts := coldCfg["hosts"].(map[string]any)
	coldNS := coldCfg["dns"].(map[string]any)["nameserver-policy"].(map[string]any)
	if _, hasColdPool := coldNS["cdn-alpha.example.cn"]; hasColdPool {
		t.Fatalf("cold pool violated anti-blackhole invariant: %v", coldNS)
	}
	if coldHosts["vip-src.example.com"] != DefaultVIPIPv4 || coldNS["vip-src.example.com"] != "rcode://success" {
		t.Fatalf("expected paired VIP hosts + rcode://success, got hosts=%v ns=%v", coldHosts, coldNS)
	}

	// 2. Stage 1 + Stage 2 probe selects fastest 203.0.113.12 for pool-alpha and 203.0.113.11 for pool-beta.
	if !mgr.RunProbeRound(ctx) {
		t.Fatal("expected state change on initial RunProbeRound")
	}
	optCfg := map[string]any{"dns": map[string]any{}}
	mgr.ApplyConfigOverlay(optCfg, pol, true)
	optHosts := optCfg["hosts"].(map[string]any)
	optDNS := optCfg["dns"].(map[string]any)
	optNS := optDNS["nameserver-policy"].(map[string]any)
	if optHosts["cdn-alpha.example.cn"] != "203.0.113.12" || optNS["cdn-alpha.example.cn"] != "rcode://success" ||
		optHosts["cdn-beta.example.com"] != "203.0.113.11" || optNS["cdn-beta.example.com"] != "rcode://success" ||
		optDNS["use-hosts"] != true {
		t.Fatalf("unexpected optimized overlay: hosts=%v dns=%v", optHosts, optDNS)
	}
	if _, err := os.Stat(rtPath); err != nil {
		t.Fatalf("expected persisted runtime file %s: %v", rtPath, err)
	}

	// 3. 20% switch hysteresis: deterministic unit check on identical/near-equal score (<20%) vs >20% improvement.
	mgr.mu.Lock()
	mgr.poolState["pool-beta"] = PoolRuntimeState{
		ID:          "pool-beta",
		Ecosystem:   "eco-beta",
		State:       "optimized",
		SelectedIPs: []string{"203.0.113.11"},
		RTTMS:       10,
		Score:       100.0,
	}
	mgr.cfg.IPPools[1].CandidatesIPv4 = []string{"203.0.113.11", "203.0.113.12"}
	mgr.mu.Unlock()
	mu.Lock()
	// Make 203.0.113.12 only ~2% faster than 203.0.113.11 (98ms vs 100ms dial after /4) -> well under 20% hysteresis margin even under CI VM jitter.
	candDelays["203.0.113.11"] = 400 * time.Millisecond
	candDelays["203.0.113.12"] = 392 * time.Millisecond
	mu.Unlock()
	mgr.RunProbeRound(ctx)
	mgr.mu.RLock()
	retained := mgr.poolState["pool-beta"].SelectedIPs[0]
	mgr.mu.RUnlock()
	if retained != "203.0.113.11" {
		t.Fatalf("expected 20%% hysteresis to retain 203.0.113.11, got %s", retained)
	}

	// 4. F1: Per-ecosystem escape switches ("plain" and "overseas") isolate eco-alpha without affecting eco-beta.
	plainPol := pol
	plainPol.ServiceOverrides = map[string]policy.ServiceOverride{
		"eco-alpha": {Target: "direct", DirectMode: "plain"},
	}
	if err := mgr.ReconcilePolicy(plainPol); err != nil {
		t.Fatal(err)
	}
	plainCfg := map[string]any{"dns": map[string]any{}}
	mgr.ApplyConfigOverlay(plainCfg, plainPol, true)
	plainHosts := plainCfg["hosts"].(map[string]any)
	if _, leaked := plainHosts["cdn-alpha.example.cn"]; leaked {
		t.Fatalf("plain ecosystem leaked optimized hosts: %v", plainHosts)
	}
	if _, leakedVIP := plainHosts["vip-src.example.com"]; leakedVIP {
		t.Fatalf("plain ecosystem leaked VIP 302 hosts: %v", plainHosts)
	}
	if plainHosts["cdn-beta.example.com"] != "203.0.113.11" {
		t.Fatalf("eco-beta should remain optimized when eco-alpha is plain: %v", plainHosts)
	}
	statusPlain := mgr.StatusMap()
	if !slices.Equal(statusPlain["plain_ecosystems"].([]string), []string{"eco-alpha"}) {
		t.Fatalf("expected plain_ecosystems=[eco-alpha], got %v", statusPlain["plain_ecosystems"])
	}

	// Restore smart mode and verify F5 automatic circuit-breaker when all pool-alpha candidates fail.
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	candFail["203.0.113.10"] = true
	candFail["203.0.113.11"] = true
	candFail["203.0.113.12"] = true
	mu.Unlock()
	mgr.RunProbeRound(ctx)

	cbCfg := map[string]any{"dns": map[string]any{}}
	mgr.ApplyConfigOverlay(cbCfg, pol, false)
	cbHosts, _ := cbCfg["hosts"].(map[string]any)
	cbNS, _ := cbCfg["dns"].(map[string]any)["nameserver-policy"].(map[string]any)
	if _, hasAlphaHost := cbHosts["cdn-alpha.example.cn"]; hasAlphaHost {
		t.Fatalf("circuit-broken pool must omit hosts entry: %v", cbHosts)
	}
	if _, hasAlphaNS := cbNS["cdn-alpha.example.cn"]; hasAlphaNS {
		t.Fatalf("circuit-broken pool must NEVER emit rcode://success: %v", cbNS)
	}
	// Verify StatusMap surfaces degraded_fallback_dns for observability.
	rawStatus, _ := json.Marshal(mgr.StatusMap())
	if !strings.Contains(string(rawStatus), "degraded_fallback_dns") {
		t.Fatalf("expected degraded_fallback_dns in StatusMap, got %s", rawStatus)
	}

	// 5. F10: Global direct_cdn_opt=false stops responder and omits all overlays; StopAndCleanup removes runtime file.
	offPol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(false)}}
	if err := mgr.ReconcilePolicy(offPol); err != nil {
		t.Fatal(err)
	}
	if mgr.ListenPort() != 0 {
		t.Fatalf("expected responder stopped when direct_cdn_opt=false, port=%d", mgr.ListenPort())
	}
	offCfg := map[string]any{"dns": map[string]any{}}
	mgr.ApplyConfigOverlay(offCfg, offPol, true)
	if _, hasHosts := offCfg["hosts"]; hasHosts {
		t.Fatalf("expected zero hosts overlay when direct_cdn_opt=false: %v", offCfg)
	}

	mgr.StopAndCleanup()
	if _, err := os.Stat(rtPath); !os.IsNotExist(err) {
		t.Fatalf("StopAndCleanup left residual runtime file %s", rtPath)
	}
}

func TestRunProbeRoundAvoidsSpuriousReloadOnColdToDegradedNoop(t *testing.T) {
	ctx := context.Background()
	rtPath := filepath.Join(t.TempDir(), "direct-cdn-runtime.json")

	var mu sync.Mutex
	allFail := true

	mgr := NewManager(ManagerOptions{
		RuntimePath: rtPath,
		ListenAddr:  "127.0.0.1:0",
		DialContext: func(_ context.Context, _, address, _ string, _ time.Duration) (net.Conn, error) {
			mu.Lock()
			fail := allFail
			mu.Unlock()
			if fail {
				return nil, errors.New("offline")
			}
			host, _, _ := net.SplitHostPort(address)
			if host == "203.0.113.10" {
				c1, c2 := net.Pipe()
				go func() {
					_, _ = io.ReadAll(c2)
					_ = c2.Close()
				}()
				return c1, nil
			}
			return nil, errors.New("unreachable")
		},
	})
	defer mgr.StopAndCleanup()

	cfgRaw, _ := json.Marshal(Config{
		Schema:  SchemaV1,
		VIPIPv4: DefaultVIPIPv4,
		HTTPRedirects: []HTTPRedirect{{
			ID:           "redir-fallback",
			Ecosystem:    "xbox",
			SourceHosts:  []string{"assets1.xboxlive.com"},
			TargetHost:   "assets1.xboxlive.cn",
			FallbackHost: "assets1.xboxlive.com.edgesuite.net",
			ProbeHead:    &ProbeHeadSpec{PoolID: "pool-xbox"},
		}},
		IPPools: []IPPool{{
			ID:             "pool-xbox",
			Ecosystem:      "xbox",
			Domains:        []string{"assets1.xboxlive.cn"},
			CandidatesIPv4: []string{"203.0.113.10"},
			Probe:          PoolProbeSpec{Protocol: "tcp_rtt", Port: 443, TCPTimeoutMS: 200, TopK: 1},
		}},
	})
	if err := mgr.UpdateConfig(cfgRaw); err != nil {
		t.Fatal(err)
	}
	pol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(true)}}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}

	// Cold -> degraded_fallback_dns with FallbackHost keeps identical overlay -> must NOT request reload.
	if mgr.RunProbeRound(ctx) {
		t.Fatal("expected cold->degraded_fallback_dns with unchanged overlay to return false")
	}
	rawStatus, _ := json.Marshal(mgr.StatusMap())
	if !strings.Contains(string(rawStatus), "degraded_fallback_dns") {
		t.Fatalf("expected degraded_fallback_dns in status, got %s", rawStatus)
	}

	// Degraded -> optimized changes overlay -> must return true.
	mu.Lock()
	allFail = false
	mu.Unlock()
	if !mgr.RunProbeRound(ctx) {
		t.Fatal("expected degraded->optimized to return true")
	}

	// Optimized -> degraded_fallback_dns changes overlay (circuit breaker) -> must return true.
	mu.Lock()
	allFail = true
	mu.Unlock()
	if !mgr.RunProbeRound(ctx) {
		t.Fatal("expected optimized->degraded_fallback_dns circuit breaker to return true")
	}

	// Redirect without FallbackHost shrinks active redirect list on cold->degraded -> must return true.
	mgr2 := NewManager(ManagerOptions{
		ListenAddr: "127.0.0.1:0",
		DialContext: func(_ context.Context, _, _, _ string, _ time.Duration) (net.Conn, error) {
			return nil, errors.New("offline")
		},
	})
	defer mgr2.StopAndCleanup()
	noFbRaw, _ := json.Marshal(Config{
		Schema:  SchemaV1,
		VIPIPv4: DefaultVIPIPv4,
		HTTPRedirects: []HTTPRedirect{{
			ID:          "redir-strict",
			Ecosystem:   "xbox",
			SourceHosts: []string{"assets1.xboxlive.com"},
			TargetHost:  "assets1.xboxlive.cn",
			ProbeHead:   &ProbeHeadSpec{PoolID: "pool-xbox"},
		}},
		IPPools: []IPPool{{
			ID:             "pool-xbox",
			Ecosystem:      "xbox",
			Domains:        []string{"assets1.xboxlive.cn"},
			CandidatesIPv4: []string{"203.0.113.10"},
			Probe:          PoolProbeSpec{Protocol: "tcp_rtt", Port: 443, TCPTimeoutMS: 200, TopK: 1},
		}},
	})
	if err := mgr2.UpdateConfig(noFbRaw); err != nil {
		t.Fatal(err)
	}
	if err := mgr2.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	if !mgr2.RunProbeRound(ctx) {
		t.Fatal("expected active redirect deactivation without FallbackHost to return true")
	}
}

func TestManagerLoopTriggerProbeAfterStopAndCleanup(t *testing.T) {
	rtPath := filepath.Join(t.TempDir(), "direct-cdn-runtime.json")
	stateChanged := make(chan struct{}, 8)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	tcpPort := ln.Addr().(*net.TCPAddr).Port

	mgr := NewManager(ManagerOptions{
		RuntimePath: rtPath,
		ListenAddr:  "127.0.0.1:0",
		OnStateChange: func() {
			select {
			case stateChanged <- struct{}{}:
			default:
			}
		},
		DialContext: func(ctx context.Context, network, _ string, _ string, timeout time.Duration) (net.Conn, error) {
			var d net.Dialer
			d.Timeout = timeout
			return d.DialContext(ctx, network, ln.Addr().String())
		},
	})
	defer mgr.StopAndCleanup()

	cfgRaw, _ := json.Marshal(Config{
		Schema:  SchemaV1,
		VIPIPv4: DefaultVIPIPv4,
		HTTPRedirects: []HTTPRedirect{{
			ID:           "redir-xbox",
			Ecosystem:    "xbox",
			SourceHosts:  []string{"assets1.xboxlive.com"},
			TargetHost:   "assets1.xboxlive.cn",
			FallbackHost: "assets1.xboxlive.com.edgesuite.net",
			ProbeHead:    &ProbeHeadSpec{PoolID: "xbox-cn-cdn"},
		}},
		IPPools: []IPPool{{
			ID:             "xbox-cn-cdn",
			Ecosystem:      "xbox",
			Domains:        []string{"assets1.xboxlive.cn"},
			CandidatesIPv4: []string{"203.0.113.10"},
			Probe:          PoolProbeSpec{Protocol: "tcp_rtt", Port: tcpPort, TCPTimeoutMS: 200, IntervalSec: 1800, TopK: 1},
		}},
	})
	if err := mgr.UpdateConfig(cfgRaw); err != nil {
		t.Fatal(err)
	}
	pol := policy.PolicyDocumentV3{Main: policy.Main{Enabled: true, DirectCDNOpt: boolPtr(true)}}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		mgr.Loop(ctx)
		close(done)
	}()

	select {
	case <-stateChanged:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial Loop probe")
	}
	if _, err := os.Stat(rtPath); err != nil {
		t.Fatalf("expected initial runtime file %s: %v", rtPath, err)
	}

	mgr.StopAndCleanup()
	if _, err := os.Stat(rtPath); !os.IsNotExist(err) {
		t.Fatalf("expected runtime file deleted on StopAndCleanup, err=%v", err)
	}
	if err := mgr.ReconcilePolicy(pol); err != nil {
		t.Fatal(err)
	}
	mgr.TriggerProbe()

	select {
	case <-stateChanged:
	case <-time.After(2 * time.Second):
		t.Fatal("TriggerProbe did not wake sleeping Loop promptly after StopAndCleanup")
	}
	rawRT, err := os.ReadFile(rtPath)
	if err != nil {
		t.Fatalf("expected runtime file recreated after TriggerProbe: %v", err)
	}
	if !strings.Contains(string(rawRT), `"state": "optimized"`) {
		t.Fatalf("expected xbox-cn-cdn optimized after TriggerProbe, got %s", rawRT)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not exit cleanly")
	}
}
