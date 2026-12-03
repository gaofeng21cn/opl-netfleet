package e2e

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

const mihomoBin = "/opt/homebrew/bin/mihomo"

func TestMihomoPhase2Scenarios(t *testing.T) {
	if _, err := os.Stat(mihomoBin); err != nil {
		t.Skip("local Mihomo is unavailable")
	}
	t.Run("A-compile", testScenarioACompile)
	t.Run("B-early-commit", testScenarioBEarlyCommit)
	t.Run("C-slot-isolation", testScenarioCSlotIsolation)
	t.Run("D-hot-reload", testScenarioDHotReload)
	t.Run("E-unknown-grace", testScenarioEUnknownGrace)
	t.Run("F-level2-fallback", testScenarioFLevel2Fallback)
	t.Run("G-level4-recovery", testScenarioGLevel4Recovery)
}

func loadFixtures(t *testing.T) (policy.BaseBundle, policy.PolicyDocumentV3) {
	t.Helper()
	root := filepath.Join("..", "..", "..")
	base, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	return base, p
}

func testScenarioACompile(t *testing.T) {
	base, p := loadFixtures(t)
	regions := []string{"hong_kong", "japan", "singapore", "taiwan", "us", "uk", "de", "kr", "ca", "au"}
	for _, r := range regions {
		p.Regions[r] = policy.Region{DisplayName: strings.ToUpper(r), Mode: "automatic"}
	}
	p.Providers = map[string]policy.Provider{}
	p.ProviderRegions = map[string][]policy.ProviderRegion{}
	sources := make([]compiler.Source, 0, 4)
	outDir := t.TempDir()

	for i := 0; i < 4; i++ {
		pid := fmt.Sprintf("prov_%d", i)
		role := "primary"
		if i == 3 {
			role = "reserve"
		}
		p.Providers[pid] = policy.Provider{Section: pid, Enabled: true, Role: role, Billing: "subscription"}
		var regs []policy.ProviderRegion
		var nodes []compiler.ProxyNode
		for _, r := range regions {
			regs = append(regs, policy.ProviderRegion{Region: r, Filter: "(?i)" + r})
			nodes = append(nodes, compiler.ProxyNode{
				Name:   r + "-node",
				Type:   "http",
				Server: "127.0.0.1",
				Port:   18080 + i,
				Raw:    map[string]any{"name": r + "-node", "type": "http", "server": "127.0.0.1", "port": 18080 + i},
			})
		}
		p.ProviderRegions[pid] = regs
		sources = append(sources, compiler.Source{ProviderID: pid, Section: pid, Nodes: nodes})
	}
	compiled, err := compiler.Compile(compiler.CompileOptions{Policy: p, Base: base, Sources: sources, OutputDir: outDir})
	if err != nil {
		t.Fatal(err)
	}
	groups := compiled.Config["proxy-groups"].([]any)
	if len(groups) > 25 {
		t.Fatalf("group count=%d exceeds 25", len(groups))
	}
	for _, g := range groups {
		name := g.(map[string]any)["name"].(string)
		if strings.HasPrefix(name, "NETFLEET-REGION-") || strings.Contains(name, "×") {
			t.Fatalf("forbidden group name %q", name)
		}
	}
	cfgPath := filepath.Join(outDir, "config.yaml")
	if err := compiler.WriteCompiled(cfgPath, compiled); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.ValidateWithMihomo(context.Background(), mihomoBin, cfgPath); err != nil {
		t.Fatal(err)
	}
}

func testScenarioBEarlyCommit(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generate_204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte("early-commit-ok"))
	}))
	defer targetSrv.Close()

	fastProxy := newTaggedProxy(t, "fast", "")
	defer fastProxy.Close()

	// Slow proxy accepts TCP connections and sleeps 2.5s so slow-node stays blocked past EarlyCommit.
	slowLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer slowLn.Close()
	go func() {
		for {
			c, err := slowLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				time.Sleep(2500 * time.Millisecond)
				_ = conn.Close()
			}(c)
		}
	}()
	slowPort := slowLn.Addr().(*net.TCPAddr).Port

	base, p := loadFixtures(t)
	// Strip rule-providers that need remote mrs files so local Mihomo starts offline cleanly.
	base = offlineBaseBundle(base)
	p = singleEgressPolicy(p, targetSrv.URL+"/generate_204")
	p.Providers = map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}}
	p.Regions = map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "fast|slow"}}}

	sources := []compiler.Source{{
		ProviderID: "p1",
		Section:    "p1",
		Nodes: []compiler.ProxyNode{
			{Name: "fast", Type: "http", Server: "127.0.0.1", Port: srvPort(fastProxy), Raw: map[string]any{"name": "fast", "type": "http", "server": "127.0.0.1", "port": srvPort(fastProxy)}},
			{Name: "slow", Type: "http", Server: "127.0.0.1", Port: slowPort, Raw: map[string]any{"name": "slow", "type": "http", "server": "127.0.0.1", "port": slowPort}},
		},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()

	rec := reconciler.New(reconciler.NoopPlatform{}, h.client, "")
	defer rec.Close()
	tbl := prober.NewHealthTable()

	nodes := []prober.Node{
		{ProviderID: "p1", Name: "fast", UID: h.compiled.Manifest.Nodes[0].UID, Role: "primary", RegionID: "jp"},
		{ProviderID: "p1", Name: "slow", UID: h.compiled.Manifest.Nodes[1].UID, Role: "primary", RegionID: "jp"},
	}

	start := time.Now()
	earlyReady := make(chan time.Duration, 1)
	l1Ctx, cancelL1 := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelL1()

	go func() {
		_ = prober.RunLayer1(l1Ctx, &http.Client{}, h.client.BaseURL, nodes, prober.Layer1Config{
			GlobalConcurrency: 2, PerProviderConcurrency: 2, URL: targetSrv.URL + "/generate_204",
			Secret: h.secret, Timeout: 2 * time.Second,
		}, tbl, func(s prober.Sample) {
			if s.State == prober.Available && s.Node.Name == "fast" {
				if err := rec.EarlyCommit(context.Background(), "海外加速 · 优选", "[p1] fast"); err == nil {
					select {
					case earlyReady <- time.Since(start):
					default:
					}
				}
			}
		})
	}()

	select {
	case dur := <-earlyReady:
		if dur >= 1500*time.Millisecond {
			t.Fatalf("EarlyCommit took too long (%v), blocked behind slow node", dur)
		}
		t.Logf("EarlyCommit switched fast-node in %v while slow-node still probing", dur)
	case <-time.After(2 * time.Second):
		t.Fatalf("EarlyCommit timed out waiting for fast-node")
	}

	// Verify live HTTP traffic immediately flows through Mihomo -> fastProxy -> targetSrv.
	proxyClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(h.mixedURL)}, Timeout: 3 * time.Second}
	resp, err := proxyClient.Get(targetSrv.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "early-commit-ok" {
		t.Fatalf("unexpected response via early-committed route: status=%d body=%q", resp.StatusCode, body)
	}
}

func testScenarioCSlotIsolation(t *testing.T) {
	// Because Mihomo HTTP outbounds tunnel via CONNECT, route nodeA to allowTarget
	// and transparently tunnel nodeB to denyTarget while both run the exact same probe URLs.
	allowTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1beta/models":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"status":"INVALID_ARGUMENT","message":"API_KEY_INVALID"}}`))
		case "/disney-home":
			_, _ = w.Write([]byte(`<html><script id="app-config">{"sdk":{"bootstrapConfiguration":{"clientApiKey":"k-123"}}}</script></html>`))
		case "/disney-graphql":
			_, _ = w.Write([]byte(`{"data":{"registerDevice":{"grant":{"assertion":"device-assertion"}}},"extensions":{"sdk":{"session":{"inSupportedLocation":true,"location":{"countryCode":"JP"}}}}}`))
		case "/disney-token":
			_, _ = w.Write([]byte(`{"access_token":"fixture-token"}`))
		}
	}))
	defer allowTarget.Close()

	denyTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1beta/models":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`User location is not supported`))
		case "/disney-home":
			_, _ = w.Write([]byte(`<html><script id="app-config">{"sdk":{"bootstrapConfiguration":{"clientApiKey":"k-123"}}}</script></html>`))
		case "/disney-graphql":
			_, _ = w.Write([]byte(`{"extensions":{"sdk":{"session":{"inSupportedLocation":false,"location":{"countryCode":"HK"}}}},"errors":[{"extensions":{"code":"forbidden-location"}}]}`))
		}
	}))
	defer denyTarget.Close()

	proxyA := newTaggedProxy(t, "nodeA", "")
	defer proxyA.Close()
	proxyB := newTaggedProxy(t, "nodeB", strings.TrimPrefix(denyTarget.URL, "http://"))
	defer proxyB.Close()
	probeTarget := allowTarget

	base, p := loadFixtures(t)
	base = offlineBaseBundle(base)
	p = singleEgressPolicy(p, probeTarget.URL)
	p.Selection.ProbeSlotCount = 2
	p.Providers = map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}}
	p.Regions = map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "node"}}}

	sources := []compiler.Source{{
		ProviderID: "p1", Section: "p1",
		Nodes: []compiler.ProxyNode{
			{Name: "nodeA", Type: "http", Server: "127.0.0.1", Port: srvPort(proxyA), Raw: map[string]any{"name": "nodeA", "type": "http", "server": "127.0.0.1", "port": srvPort(proxyA)}},
			{Name: "nodeB", Type: "http", Server: "127.0.0.1", Port: srvPort(proxyB), Raw: map[string]any{"name": "nodeB", "type": "http", "server": "127.0.0.1", "port": srvPort(proxyB)}},
		},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()

	pkg, err := prober.LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	var gemSpec, disSpec prober.ProbeSpec
	for _, sp := range pkg.Probes {
		switch sp.ID {
		case "ai-gemini":
			sp.HTTPSteps[0].URL = probeTarget.URL + "/v1beta/models"
			gemSpec = sp
		case "disney-region":
			sp.HTTPSteps[0].URL = probeTarget.URL + "/disney-home"
			sp.HTTPSteps[1].URL = probeTarget.URL + "/disney-graphql"
			sp.HTTPSteps[2].URL = probeTarget.URL + "/disney-token"
			disSpec = sp
		}
	}

	slotURLs := make([]string, len(h.compiled.Manifest.Slots))
	for i, sl := range h.compiled.Manifest.Slots {
		slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
	}
	pool := prober.NewSlotPool(len(slotURLs), h.client, slotURLs...)

	var wg sync.WaitGroup
	var resA, resB map[string]prober.QualificationResult
	var errA, errB error

	wg.Add(2)
	go func() {
		defer wg.Done()
		resA, errA = pool.RunBatch(context.Background(), prober.Node{ProviderID: "p1", Name: "nodeA"}, []prober.ProbeSpec{gemSpec, disSpec}, prober.ProbeExecutor{})
	}()
	go func() {
		defer wg.Done()
		resB, errB = pool.RunBatch(context.Background(), prober.Node{ProviderID: "p1", Name: "nodeB"}, []prober.ProbeSpec{gemSpec, disSpec}, prober.ProbeExecutor{})
	}()
	wg.Wait()

	if errA != nil || errB != nil {
		t.Fatalf("slot batch failed: errA=%v errB=%v", errA, errB)
	}
	if resA["ai-gemini"].State != prober.Passed || resA["disney-region"].State != prober.Passed || resA["disney-region"].Country != "JP" {
		t.Fatalf("expected nodeA passed via isolated slot, got %+v", resA)
	}
	if resB["ai-gemini"].State != prober.Denied || resB["disney-region"].State != prober.Denied {
		t.Fatalf("expected nodeB denied via isolated slot, got %+v", resB)
	}
}

func testScenarioDHotReload(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hot-reload-live"))
	}))
	defer targetSrv.Close()

	proxy1 := newTaggedProxy(t, "n1", "")
	defer proxy1.Close()

	base, p := loadFixtures(t)
	base = offlineBaseBundle(base)
	p = singleEgressPolicy(p, targetSrv.URL)
	p.Providers = map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}}
	p.Regions = map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "node"}}}

	sources := []compiler.Source{{
		ProviderID: "p1", Section: "p1",
		Nodes: []compiler.ProxyNode{
			{Name: "node-1", Type: "http", Server: "127.0.0.1", Port: srvPort(proxy1), Raw: map[string]any{"name": "node-1", "type": "http", "server": "127.0.0.1", "port": srvPort(proxy1)}},
			{Name: "node-2", Type: "http", Server: "127.0.0.1", Port: srvPort(proxy1), Raw: map[string]any{"name": "node-2", "type": "http", "server": "127.0.0.1", "port": srvPort(proxy1)}},
		},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()
	origPID := h.pid

	rec := reconciler.New(reconciler.NoopPlatform{}, h.client, "")
	defer rec.Close()
	ru := h.compiled.Manifest.RouteUnits[0]
	_ = rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name,
		SelectedGroup: "海外加速 · 优选", SelectedLeaf: "[p1] node-2",
		DataPath: "preferred", State: "normal",
	}})
	if err := h.client.Select(context.Background(), "海外加速 · 优选", "[p1] node-2"); err != nil {
		t.Fatal(err)
	}

	// Mutate policy with an additional routing rule and hot-reload without restarting Mihomo.
	p.RoutingRules = append(p.RoutingRules, policy.RoutingRule{Kind: "domain_suffix", Value: "local-direct.invalid", Target: "direct"})
	nextCompiled, err := compiler.Compile(compiler.CompileOptions{
		Policy: p, Base: base, Sources: sources, OutputDir: h.dir,
		MixedPort: h.mixedPort, ControllerAddr: h.controllerAddr, ControllerSecret: h.secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.HotReload(context.Background(), h.configPath, nextCompiled, h.configPath, mihomoBin, nil); err != nil {
		t.Fatalf("HotReload failed: %v", err)
	}
	if h.pid != origPID {
		t.Fatalf("Mihomo restarted: pid changed %d -> %d", origPID, h.pid)
	}
	proxies, err := h.client.GetProxies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := proxies["海外加速 · 优选"].Now; got != "[p1] node-2" {
		t.Fatalf("selector not restored in place after hot reload: got %q want [p1] node-2", got)
	}
	proxyClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(h.mixedURL)}, Timeout: 3 * time.Second}
	resp, err := proxyClient.Get(targetSrv.URL + "/check")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("post-reload traffic failed: %d", resp.StatusCode)
	}
}

func testScenarioEUnknownGrace(t *testing.T) {
	var return500 atomic.Bool
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generate_204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if return500.Load() {
			http.Error(w, "upstream busy", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`API_KEY_INVALID`))
	}))
	defer probeSrv.Close()

	proxy1 := newTaggedProxy(t, "jp", "")
	defer proxy1.Close()

	base, p := loadFixtures(t)
	base = offlineBaseBundle(base)
	p = twoEgressPolicy(p, probeSrv.URL+"/generate_204", probeSrv.URL+"/gemini")

	sources := []compiler.Source{{
		ProviderID: "p1", Section: "p1",
		Nodes: []compiler.ProxyNode{
			{Name: "jp-good", Type: "http", Server: "127.0.0.1", Port: srvPort(proxy1), Raw: map[string]any{"name": "jp-good", "type": "http", "server": "127.0.0.1", "port": srvPort(proxy1)}},
		},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()

	plat := &countingPlatform{ready: true}
	rec := reconciler.New(plat, h.client, filepath.Join(t.TempDir(), "recovery.json"))
	defer rec.Close()
	pkg := buildTestProbes(probeSrv.URL + "/gemini")
	tbl := prober.NewHealthTable()
	slotURLs := slotURLsFromManifest(h.compiled.Manifest)
	pool := prober.NewSlotPool(len(slotURLs), h.client, slotURLs...)

	opts := reconciler.RoundOptions{
		Policy: p, Manifest: h.compiled.Manifest, Probes: pkg, Health: tbl, SlotPool: pool,
		LatencyURL: probeSrv.URL + "/generate_204",
		Debounce: prober.DebouncePolicy{
			SelectionTTL: 30 * time.Minute, DeniedCooldown: 300 * time.Second,
			UnknownBackoff: 30 * time.Second, UnknownRetryDelay: 10 * time.Millisecond, UnknownGraceLimit: 1,
		},
	}
	if err := rec.RunSelectionRound(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	// Now probe transiently errors with 500 -> unknown grace keeps current node without Level 4 Recover.
	return500.Store(true)
	if err := rec.RunSelectionRound(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if plat.recoverCalls.Load() != 0 {
		t.Fatalf("unknown verdict must not trigger Level 4 Recover, got %d calls", plat.recoverCalls.Load())
	}
	proxies, _ := h.client.GetProxies(context.Background())
	var aiGroup string
	for _, ru := range h.compiled.Manifest.RouteUnits {
		if len(ru.RequiredProbeIDs) > 0 {
			aiGroup = ru.Group
		}
	}
	if proxies[aiGroup].Now != "[p1] jp-good" {
		t.Fatalf("expected jp-good kept under unknown grace, got %q", proxies[aiGroup].Now)
	}
}

func testScenarioFLevel2Fallback(t *testing.T) {
	var denyAI atomic.Bool
	var proxyDown atomic.Bool
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generate_204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if denyAI.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`location denied`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`API_KEY_INVALID`))
	}))
	defer probeSrv.Close()

	proxy1 := newToggleableProxy(t, "", &proxyDown)
	defer proxy1.Close()

	base, p := loadFixtures(t)
	base = offlineBaseBundle(base)
	p = twoEgressPolicy(p, probeSrv.URL+"/generate_204", probeSrv.URL+"/gemini")

	sources := []compiler.Source{{
		ProviderID: "p1", Section: "p1",
		Nodes: []compiler.ProxyNode{
			{Name: "jp-good", Type: "http", Server: "127.0.0.1", Port: srvPort(proxy1), Raw: map[string]any{"name": "jp-good", "type": "http", "server": "127.0.0.1", "port": srvPort(proxy1)}},
		},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()

	rec := reconciler.New(reconciler.NoopPlatform{}, h.client, "")
	defer rec.Close()
	pkg := buildTestProbes(probeSrv.URL + "/gemini")
	tbl := prober.NewHealthTable()
	slotURLs := slotURLsFromManifest(h.compiled.Manifest)
	pool := prober.NewSlotPool(len(slotURLs), h.client, slotURLs...)

	clockNow := time.Unix(1_700_000_000, 0)
	opts := reconciler.RoundOptions{
		Policy: p, Manifest: h.compiled.Manifest, Probes: pkg, Health: tbl, SlotPool: pool,
		LatencyURL: probeSrv.URL + "/generate_204",
		Debounce: prober.DebouncePolicy{
			SelectionTTL: 30 * time.Minute, DeniedCooldown: 300 * time.Second,
			UnknownBackoff: 30 * time.Second, UnknownRetryDelay: 10 * time.Millisecond, UnknownGraceLimit: 1,
			Now: func() time.Time { return clockNow },
		},
	}

	// 1) All AI candidates return 403 -> AI RouteUnit falls back to overseas ("海外加速").
	denyAI.Store(true)
	if err := rec.RunSelectionRound(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	var aiUnitID, aiGroup string
	for _, ru := range h.compiled.Manifest.RouteUnits {
		if len(ru.RequiredProbeIDs) > 0 {
			aiUnitID = ru.ID
			aiGroup = ru.Group
		}
	}
	proxies, _ := h.client.GetProxies(context.Background())
	if proxies[aiGroup].Now != "海外加速" {
		t.Fatalf("expected AI group fallback to 海外加速, got %q", proxies[aiGroup].Now)
	}
	snap := rec.Snapshot()
	if routeState(snap, aiUnitID) != "fallback_degraded" {
		t.Fatalf("expected fallback_degraded, got %q", routeState(snap, aiUnitID))
	}

	// 2) Exhaust overseas backbone too -> Level 2 falls back to DIRECT.
	proxyDown.Store(true)
	if err := rec.RunSelectionRound(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	var overseasUnitID string
	for _, ru := range h.compiled.Manifest.RouteUnits {
		if ru.EgressID == "overseas" {
			overseasUnitID = ru.ID
		}
	}
	snap = rec.Snapshot()
	if routeState(snap, overseasUnitID) != "direct_degraded" {
		t.Fatalf("expected overseas direct_degraded, got %q", routeState(snap, overseasUnitID))
	}

	// 3) Advance past 300s cooldown & restore probe -> auto-recovers back to [p1] jp-good.
	denyAI.Store(false)
	proxyDown.Store(false)
	clockNow = clockNow.Add(301 * time.Second)
	if err := rec.RunSelectionRound(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	proxies, _ = h.client.GetProxies(context.Background())
	if proxies[aiGroup].Now != "[p1] jp-good" {
		t.Fatalf("expected recovery to [p1] jp-good, got %q", proxies[aiGroup].Now)
	}
	if st := routeState(rec.Snapshot(), aiUnitID); st != "normal" {
		t.Fatalf("expected normal state after recovery, got %q", st)
	}
}

func testScenarioGLevel4Recovery(t *testing.T) {
	base, p := loadFixtures(t)
	base = offlineBaseBundle(base)
	p = singleEgressPolicy(p, "https://www.gstatic.com/generate_204")
	p.Providers = map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}}
	p.Regions = map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "node"}}}
	proxy1 := newTaggedProxy(t, "node", "")
	defer proxy1.Close()

	sources := []compiler.Source{{
		ProviderID: "p1", Section: "p1",
		Nodes: []compiler.ProxyNode{{Name: "node-1", Type: "http", Server: "127.0.0.1", Port: srvPort(proxy1), Raw: map[string]any{"name": "node-1", "type": "http", "server": "127.0.0.1", "port": srvPort(proxy1)}}},
	}}

	h := startCompiledMihomo(t, p, base, sources)
	defer h.Close()

	plat := &countingPlatform{ready: true, recoverErr: fmt.Errorf("recovery profile unavailable")}
	recPath := filepath.Join(t.TempDir(), "recovery.json")
	rec := reconciler.New(plat, h.client, recPath)
	defer rec.Close()

	// Kill real Mihomo process to simulate sudden core loss.
	_ = h.cmd.Process.Kill()
	_, _ = h.cmd.Process.Wait()
	plat.ready = false

	if err := rec.Monitor(context.Background(), 100*time.Millisecond, "subscription:backup"); err != nil {
		t.Fatal(err)
	}
	if plat.recoverCalls.Load() != 1 || plat.passthroughCalls.Load() != 1 {
		t.Fatalf("expected Recover -> Passthrough escalation, got recover=%d passthrough=%d", plat.recoverCalls.Load(), plat.passthroughCalls.Load())
	}
	if _, err := os.Stat(recPath); err != nil {
		t.Fatalf("expected recovery.json persisted: %v", err)
	}

	// Bring platform back and Resume.
	plat.ready = true
	if err := rec.Resume(context.Background(), compiler.Compiled{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(recPath); !os.IsNotExist(err) {
		t.Fatalf("expected recovery.json cleared after Resume, err=%v", err)
	}
}

// --- Helpers ---

type mihomoHandle struct {
	cmd            *exec.Cmd
	dir            string
	configPath     string
	mixedPort      int
	controllerAddr string
	secret         string
	mixedURL       *url.URL
	pid            int
	compiled       compiler.Compiled
	client         *reconciler.MihomoClient
}

func (h *mihomoHandle) Close() {
	if h.cmd != nil && h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
		_, _ = h.cmd.Process.Wait()
	}
}

func startCompiledMihomo(t *testing.T, p policy.PolicyDocumentV3, base policy.BaseBundle, sources []compiler.Source) *mihomoHandle {
	t.Helper()
	dir := t.TempDir()
	mixed := randomFreePort(t)
	ctrl := randomFreePort(t)
	ctrlAddr := fmt.Sprintf("127.0.0.1:%d", ctrl)
	secret := "e2e-secret"

	compiled, err := compiler.Compile(compiler.CompileOptions{
		Policy: p, Base: base, Sources: sources, OutputDir: dir,
		MixedPort: mixed, ControllerAddr: ctrlAddr, ControllerSecret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := compiler.WriteCompiled(cfgPath, compiled); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(mihomoBin, "-d", dir, "-f", cfgPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	client := &reconciler.MihomoClient{BaseURL: "http://" + ctrlAddr, Secret: secret, Client: &http.Client{Timeout: 3 * time.Second}}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if proxies, err := client.GetProxies(context.Background()); err == nil && len(proxies) > 0 {
			mixedURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixed))
			return &mihomoHandle{
				cmd: cmd, dir: dir, configPath: cfgPath, mixedPort: mixed,
				controllerAddr: ctrlAddr, secret: secret, mixedURL: mixedURL,
				pid: cmd.Process.Pid, compiled: compiled, client: client,
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	t.Fatalf("mihomo controller %s did not become ready", ctrlAddr)
	return nil
}

func offlineBaseBundle(b policy.BaseBundle) policy.BaseBundle {
	// Keep explicit domain/port services + MATCH without requiring external .mrs files.
	out := policy.BaseBundle{BundleVersion: b.BundleVersion, ID: b.ID, RuleProviders: map[string]map[string]any{}, BusinessGroups: b.BusinessGroups}
	for _, svc := range b.Services {
		filtered := []string{}
		for _, r := range svc.Rules {
			if !strings.HasPrefix(r, "RULE-SET,") {
				filtered = append(filtered, r)
			}
		}
		if len(filtered) > 0 {
			svc.Rules = filtered
			out.Services = append(out.Services, svc)
		}
	}
	return out
}

func singleEgressPolicy(p policy.PolicyDocumentV3, latencyURL string) policy.PolicyDocumentV3 {
	p.Egresses = map[string]policy.Egress{
		"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
	}
	p.ServiceProbes = nil
	p.Checks = map[string]any{"latency": map[string]any{"method": "mihomo_delay", "url": latencyURL, "timeout_ms": 2000, "expected_status": 204}}
	p.FailOpen = map[string]any{"healthcheck": map[string]any{"guard_probe_id": "g1"}, "probes": []any{map[string]any{"id": "g1", "url": latencyURL, "expected_status": 204}}}
	return p
}

func twoEgressPolicy(p policy.PolicyDocumentV3, latencyURL, geminiURL string) policy.PolicyDocumentV3 {
	ov := "overseas"
	p.Providers = map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}}
	p.Regions = map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}}
	p.ProviderRegions = map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "jp"}}}
	p.Egresses = map[string]policy.Egress{
		"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		"ai":       {DisplayName: "AI 出口", Enabled: true, Mode: "automatic", FallbackEgress: &ov},
	}
	p.ServiceProbes = []policy.ServiceProbe{{
		ID: "ai-gemini", Label: "Gemini API", Service: "gemini", Mode: "required", Kind: "http",
		URL: geminiURL, Method: "GET", ExpectedStatus: 400, ExpectedBodyContains: "API_KEY_INVALID", TimeoutMS: 2000,
	}}
	p.Checks = map[string]any{"latency": map[string]any{"method": "mihomo_delay", "url": latencyURL, "timeout_ms": 2000, "expected_status": 204}}
	p.FailOpen = map[string]any{"healthcheck": map[string]any{"guard_probe_id": "g1"}, "probes": []any{map[string]any{"id": "g1", "url": latencyURL, "expected_status": 204}}}
	return p
}

func buildTestProbes(geminiURL string) prober.ProbePackage {
	return prober.ProbePackage{
		Schema: "opl-netfleet-probes.v1", Version: "1.0.0",
		Probes: []prober.ProbeSpec{{
			ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", TimeoutMS: 2000,
			HTTPSteps: []prober.HTTPStep{{
				Name: "gemini", Method: "GET", URL: geminiURL,
				StepRules: []prober.MatchRule{
					{Verdict: prober.Passed, Reason: "gemini_supported", StopOnMatch: true, StatusIn: []int{400}, BodyContains: "API_KEY_INVALID"},
					{Verdict: prober.Denied, Reason: "gemini_denied", StopOnMatch: true, StatusIn: []int{403}},
				},
			}},
		}},
	}
}

func slotURLsFromManifest(m compiler.Manifest) []string {
	urls := make([]string, len(m.Slots))
	for i, s := range m.Slots {
		urls[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", s.Password, s.Port)
	}
	return urls
}

func routeState(snap reconciler.RuntimeState, id string) string {
	for _, r := range snap.Routes {
		if r.ID == id {
			return r.State
		}
	}
	return ""
}

func randomFreePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return p
}

func srvPort(s *httptest.Server) int { return s.Listener.Addr().(*net.TCPAddr).Port }

func newTaggedProxy(t *testing.T, _ string, rewriteHostPort string) *httptest.Server {
	return newToggleableProxy(t, rewriteHostPort, nil)
}

func newToggleableProxy(t *testing.T, rewriteHostPort string, down *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down != nil && down.Load() {
			http.Error(w, "proxy down", http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodConnect {
			target := r.Host
			if rewriteHostPort != "" {
				target = rewriteHostPort
			}
			dst, err := net.Dial("tcp", target)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				dst.Close()
				return
			}
			client, rw, err := hj.Hijack()
			if err != nil {
				dst.Close()
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
			_ = rw.Flush()
			go io.Copy(dst, client)
			go io.Copy(client, dst)
			return
		}
		if !r.URL.IsAbs() {
			http.Error(w, "proxy URL required", http.StatusBadRequest)
			return
		}
		targetURL := r.URL.String()
		if rewriteHostPort != "" {
			u := *r.URL
			u.Host = rewriteHostPort
			targetURL = u.String()
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := (&http.Transport{Proxy: nil}).RoundTrip(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
}

type countingPlatform struct {
	ready            bool
	recoverErr       error
	recoverCalls     atomic.Int32
	passthroughCalls atomic.Int32
}

func (c *countingPlatform) Start(context.Context) error         { return nil }
func (c *countingPlatform) Stop(context.Context) error          { return nil }
func (c *countingPlatform) Ready(context.Context) (bool, error) { return c.ready, nil }
func (c *countingPlatform) Recover(context.Context, string) error {
	c.recoverCalls.Add(1)
	return c.recoverErr
}
func (c *countingPlatform) Passthrough(context.Context) (bool, bool, error) {
	c.passthroughCalls.Add(1)
	return true, true, nil
}
