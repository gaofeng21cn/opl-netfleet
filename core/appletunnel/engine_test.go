package appletunnel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
)

type recordingDataplane struct {
	mu          sync.Mutex
	appliedJSON []byte
	selections  map[string]string
	delays      map[string]int
	probed      []string
	tunOpts     TUNOptions
	closeAllCnt int
	shutdownCnt int
}

func (r *recordingDataplane) ApplyConfig(rawJSON []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appliedJSON = append([]byte(nil), rawJSON...)
	return nil
}

func (r *recordingDataplane) SelectGroup(group, target string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.selections == nil {
		r.selections = map[string]string{}
	}
	r.selections[group] = target
	return nil
}

func (r *recordingDataplane) MeasureNodeDelay(_ context.Context, nodeName, _ string, _ int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probed = append(r.probed, nodeName)
	if len(r.delays) == 0 {
		return 35, nil
	}
	d, ok := r.delays[nodeName]
	if !ok || d <= 0 {
		return 0, errors.New("probe timeout")
	}
	return d, nil
}

func (r *recordingDataplane) ReadTraffic() TrafficSnapshot {
	return TrafficSnapshot{
		UploadTotalBytes:   4096,
		DownloadTotalBytes: 16384,
		ActiveConnections:  3,
	}
}

func (r *recordingDataplane) ConfigureTUN(opts TUNOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tunOpts = opts
	return nil
}

func (r *recordingDataplane) CloseGroupConnections(_, _ string) (int, error) {
	return 1, nil
}

func (r *recordingDataplane) CloseAll() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeAllCnt++
	return nil
}

func (r *recordingDataplane) Shutdown() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shutdownCnt++
	return nil
}

func seedTestAppGroup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "policy-sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "subscriptions"), 0o700); err != nil {
		t.Fatal(err)
	}

	base := policy.BaseBundle{
		ID:            "base-v2",
		BundleVersion: 2,
		RuleProviders: map[string]map[string]any{
			"openai-domain": {
				"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/openai-domain.mrs",
			},
			"unused-archive-domain": {
				"type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/unused-archive-domain.mrs",
			},
		},
		Services: []policy.Service{
			{
				ID:            "openai",
				DisplayName:   "OpenAI",
				BusinessGroup: "ai",
				DefaultEgress: "openai",
				Rules:         []string{"RULE-SET,openai-domain"},
			},
		},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(dir, "policy-sources", "base-v2.json"), base); err != nil {
		t.Fatal(err)
	}

	subDoc := map[string]any{
		"proxies": []map[string]any{
			{"name": "SG-01", "type": "http", "server": "sg1.medopl.net", "port": 443},
			{"name": "JP-01", "type": "http", "server": "jp1.medopl.net", "port": 443},
		},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(dir, "subscriptions", "doggy.yaml"), subDoc); err != nil {
		t.Fatal(err)
	}

	pol := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "apple", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"doggy": {Section: "doggy", Enabled: true, Role: "primary", Billing: "subscription"},
		},
		Regions: map[string]policy.Region{
			"sg": {DisplayName: "Singapore", Mode: "auto"},
			"jp": {DisplayName: "Japan", Mode: "auto"},
		},
		ProviderRegions: map[string][]policy.ProviderRegion{
			"doggy": {
				{Region: "sg", Filter: "SG"},
				{Region: "jp", Filter: "JP"},
			},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, DisplayOrder: 1, Mode: "automatic"},
			"openai":   {DisplayName: "OpenAI", Enabled: true, DisplayOrder: 2, Mode: "automatic"},
		},
		Selection: policy.Selection{
			ProbeSlotCount:            4,
			MaxProbeConcurrency:       16,
			MaxProbeCandidatesPerUnit: 12,
		},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(dir, "policy.json"), pol); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMobileAndDesktopIsomorphicEngineProfiles(t *testing.T) {
	iosDir := seedTestAppGroup(t)
	iosDP := &recordingDataplane{
		delays: map[string]int{
			"[doggy] SG-01": 24,
			"[doggy] JP-01": 58,
		},
	}
	iosEng, err := NewEngine(Config{
		ProfileKind:  string(runtimeprofile.KindMobileExtension),
		AppGroupDir:  iosDir,
		MixedPort:    7890,
		TrustedSSIDs: []string{"OPL-Home-5G", "OPL-Lab"},
	}, iosDP)
	if err != nil {
		t.Fatalf("NewEngine(iOS): %v", err)
	}

	if err := iosEng.ConfigureTUN(TUNOptions{Enable: true, FileDescriptor: 19, Stack: "gvisor", MTU: 1500}); err != nil {
		t.Fatalf("ConfigureTUN: %v", err)
	}
	if iosDP.tunOpts.FileDescriptor != 19 {
		t.Fatalf("expected TUN fd=19 forwarded, got %+v", iosDP.tunOpts)
	}

	man, err := iosEng.CompileAndStart(context.Background())
	if err != nil {
		t.Fatalf("CompileAndStart(iOS): %v", err)
	}
	if len(man.Slots) != 1 {
		t.Fatalf("expected iOS probe slots clamped to 1, got %d", len(man.Slots))
	}

	routes, err := iosEng.ProbeAndSelect(context.Background(), "")
	if err != nil {
		t.Fatalf("ProbeAndSelect(iOS): %v", err)
	}
	if len(routes) != 2 || iosDP.selections["海外加速"] != "[doggy] SG-01" {
		t.Fatalf("expected lowest-latency SG-01 chosen automatically, got selections=%+v routes=%+v", iosDP.selections, routes)
	}

	var iosCfg map[string]any
	if err := json.Unmarshal(iosDP.appliedJSON, &iosCfg); err != nil {
		t.Fatalf("unmarshal applied iOS config: %v", err)
	}
	if _, hasListeners := iosCfg["listeners"]; hasListeners {
		t.Fatalf("expected iOS config to omit TCP probe listeners")
	}
	if mp, _ := iosCfg["mixed-port"].(float64); mp != 0 {
		t.Fatalf("expected iOS mixed-port=0, got %v", mp)
	}
	rpMap, _ := iosCfg["rule-providers"].(map[string]any)
	if _, ok := rpMap["openai-domain"]; !ok {
		t.Fatalf("expected referenced openai-domain ruleset to remain")
	}
	if _, ok := rpMap["unused-archive-domain"]; ok {
		t.Fatalf("expected unreferenced unused-archive-domain ruleset to be pruned")
	}
	dnsMap, _ := iosCfg["dns"].(map[string]any)
	if dnsMap["enhanced-mode"] != "fake-ip" {
		t.Fatalf("expected iOS Fake-IP DNS projection, got %v", dnsMap["enhanced-mode"])
	}

	code, body := iosEng.DispatchAPI(http.MethodGet, "/v1/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/status status=%d body=%s", code, string(body))
	}
	code, body = iosEng.DispatchAPI(http.MethodPost, "/v1/egresses/openai/select", []byte(`{"region":"jp","reconnect":true}`))
	if code != http.StatusOK {
		t.Fatalf("POST /v1/egresses/openai/select status=%d body=%s", code, string(body))
	}
	if got := iosDP.selections["OpenAI"]; got != "[doggy] JP-01" {
		t.Fatalf("expected dataplane group OpenAI selected [doggy] JP-01, got %q", got)
	}

	metrics := iosEng.RuntimeMetrics()
	if metrics.HeapAllocBytes == 0 || metrics.Traffic.DownloadTotalBytes != 16384 {
		t.Fatalf("unexpected RuntimeMetrics: %+v", metrics)
	}

	tr := iosEng.OnNetworkChanged("wifi", "opl-home-5g")
	if !tr.Bypassed || tr.Action != "entered_trusted_ssid_bypass" {
		t.Fatalf("unexpected trusted SSID transition: %+v", tr)
	}
	tr2 := iosEng.OnNetworkChanged("cellular", "")
	if tr2.Bypassed || tr2.Action != "resumed_from_trusted_ssid" {
		t.Fatalf("unexpected cellular resume transition: %+v", tr2)
	}

	for i := 0; i < 150; i++ {
		iosEng.health.PutQualification(prober.QualificationKey{
			PolicySHA:    man.PolicySHA,
			ServiceID:    "svc",
			NodeUID:      man.Nodes[0].UID,
			ProbeVersion: string(rune('a'+(i%26))) + time.Unix(int64(i), 0).UTC().Format(time.RFC3339Nano),
		}, prober.QualificationResult{State: prober.Passed, At: time.Unix(int64(i), 0)})
	}
	cStats := iosEng.OnMemoryWarning()
	if cStats.RemainingQuals > iosEng.Budget().QualificationCacheMaxEntries/2 {
		t.Fatalf("expected emergency compaction <= %d entries, got %d", iosEng.Budget().QualificationCacheMaxEntries/2, cStats.RemainingQuals)
	}
	if err := iosEng.Close(); err != nil || iosDP.shutdownCnt != 1 {
		t.Fatalf("expected Shutdown hook invoked once on Close, err=%v cnt=%d", err, iosDP.shutdownCnt)
	}

	macDir := seedTestAppGroup(t)
	macDP := &recordingDataplane{}
	macEng, err := NewEngine(Config{
		ProfileKind: string(runtimeprofile.KindDesktop),
		AppGroupDir: macDir,
		MixedPort:   7890,
	}, macDP)
	if err != nil {
		t.Fatalf("NewEngine(macOS): %v", err)
	}
	defer macEng.Close()

	macMan, err := macEng.CompileAndStart(context.Background())
	if err != nil {
		t.Fatalf("CompileAndStart(macOS): %v", err)
	}
	if len(macMan.Slots) != 4 {
		t.Fatalf("expected macOS desktop budget to preserve 4 probe slots, got %d", len(macMan.Slots))
	}
	var macCfg map[string]any
	if err := json.Unmarshal(macDP.appliedJSON, &macCfg); err != nil {
		t.Fatalf("unmarshal applied macOS config: %v", err)
	}
	if mp, _ := macCfg["mixed-port"].(float64); mp != 7890 {
		t.Fatalf("expected macOS mixed-port=7890, got %v", mp)
	}
	if listeners, _ := macCfg["listeners"].([]any); len(listeners) != 4 {
		t.Fatalf("expected macOS config to retain 4 probe listeners, got %d", len(listeners))
	}
}

func TestProbeAndSelectSkipsExhaustedPrimaryAndFailsOverToReserve(t *testing.T) {
	dir := seedTestAppGroup(t)
	subsDir := filepath.Join(dir, "subscriptions")
	doggoDoc := map[string]any{
		"proxies": []map[string]any{
			{"name": "HK-AntiLost", "type": "http", "server": "dg.invalid", "port": 443},
			{"name": "JP-AntiLost", "type": "http", "server": "dg2.invalid", "port": 443},
		},
	}
	mojieDoc := map[string]any{
		"proxies": []map[string]any{
			{"name": "HK-01", "type": "http", "server": "mj1.invalid", "port": 443},
			{"name": "JP-01", "type": "http", "server": "mj2.invalid", "port": 443},
		},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(subsDir, "doggo.yaml"), doggoDoc); err != nil {
		t.Fatal(err)
	}
	if err := policy.AtomicWriteJSON(filepath.Join(subsDir, "mojie.yaml"), mojieDoc); err != nil {
		t.Fatal(err)
	}

	remZero := int64(0)
	remAvail := int64(10 * 1024 * 1024)
	pol, _, err := policy.NewStore(filepath.Join(dir, "policy.json")).Read()
	if err != nil {
		t.Fatal(err)
	}
	pol.Providers = map[string]policy.Provider{
		"doggo": {
			Section: "doggo", Enabled: true, Role: "primary", Billing: "subscription",
			Quota: &policy.Quota{State: "available", RemainingBytes: &remZero},
		},
		"mojie": {
			Section: "mojie", Enabled: true, Role: "reserve", Billing: "buyout",
			Quota: &policy.Quota{State: "available", RemainingBytes: &remAvail},
		},
	}
	pol.Regions["hk"] = policy.Region{DisplayName: "Hong Kong", Mode: "automatic"}
	pol.ProviderRegions = map[string][]policy.ProviderRegion{
		"doggo": {{Region: "hk", Filter: "HK"}, {Region: "jp", Filter: "JP"}},
		"mojie": {{Region: "hk", Filter: "HK"}, {Region: "jp", Filter: "JP"}},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(dir, "policy.json"), pol); err != nil {
		t.Fatal(err)
	}

	dp := &recordingDataplane{
		delays: map[string]int{
			"[doggo] HK-AntiLost": 5,
			"[doggo] JP-AntiLost": 8,
			"[mojie] HK-01":       42,
			"[mojie] JP-01":       68,
		},
	}
	eng, err := NewEngine(Config{ProfileKind: KindMobileExtension, AppGroupDir: dir}, dp)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("CompileAndStart: %v", err)
	}
	routes, err := eng.ProbeAndSelect(context.Background(), "")
	if err != nil {
		t.Fatalf("ProbeAndSelect: %v", err)
	}
	dp.mu.Lock()
	probedCopy := append([]string(nil), dp.probed...)
	overseasSel := dp.selections["海外加速"]
	dp.mu.Unlock()

	for _, p := range probedCopy {
		if strings.HasPrefix(p, "[doggo]") {
			t.Fatalf("exhausted provider doggo should not be probed, probed=%v", probedCopy)
		}
	}
	if overseasSel != "[mojie] HK-01" {
		t.Fatalf("expected failover to [mojie] HK-01, got %q (routes=%+v)", overseasSel, routes)
	}

	snapBytes, err := os.ReadFile(filepath.Join(dir, "telemetry", "latest-status.json"))
	if err != nil || !strings.Contains(string(snapBytes), `"mojie"`) || !strings.Contains(string(snapBytes), `"HK-01"`) {
		t.Fatalf("expected persisted telemetry/latest-status.json containing mojie/HK-01, err=%v body=%s", err, string(snapBytes))
	}

	// Verify expired expires_at on remaining_bytes > 0 is also skipped via /v1/egresses/overseas/auto.
	remPositive := int64(5 * 1024 * 1024)
	pastExp := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	pol.Providers["doggo"] = policy.Provider{
		Section: "doggo", Enabled: true, Role: "primary", Billing: "subscription",
		Quota: &policy.Quota{State: "available", RemainingBytes: &remPositive, ExpiresAt: &pastExp},
	}
	if err := policy.AtomicWriteJSON(filepath.Join(dir, "policy.json"), pol); err != nil {
		t.Fatal(err)
	}
	_, _ = eng.CompileAndStart(context.Background())

	dp.mu.Lock()
	dp.probed = nil
	dp.mu.Unlock()
	code, body := eng.DispatchAPI(http.MethodPost, "/v1/egresses/overseas/auto", []byte(`{"reconnect":true}`))
	if code != http.StatusOK {
		t.Fatalf("POST /v1/egresses/overseas/auto failed: %d %s", code, string(body))
	}
	dp.mu.Lock()
	defer dp.mu.Unlock()
	for _, p := range dp.probed {
		if strings.HasPrefix(p, "[doggo]") {
			t.Fatalf("expired provider doggo should not be probed on auto select, probed=%v", dp.probed)
		}
	}
	if dp.selections["海外加速"] != "[mojie] HK-01" || dp.selections["OpenAI"] == "" {
		t.Fatalf("expected all automatic egresses refreshed after auto select, got %+v", dp.selections)
	}
}

func TestEngineCloudHeartbeatLoopAutoBeatsAndStopsOnClose(t *testing.T) {
	dir := seedTestAppGroup(t)
	tok := strings.Repeat("a", 43)
	hbCh := make(chan map[string]any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+tok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		select {
		case hbCh <- payload:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"desired_revision":0,"poll_interval_seconds":60}`))
	}))
	defer srv.Close()

	cfgDir := filepath.Join(dir, "site-sync")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := policy.AtomicWriteJSON(filepath.Join(cfgDir, "config.json"), sitesync.Config{
		Enabled:  true,
		Origin:   srv.URL,
		SiteID:   "ios-test",
		DeviceID: "dev-ios-test1234",
		Token:    tok,
	}); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		ProfileKind:        KindMobileExtension,
		AppGroupDir:        dir,
		AllowLoopbackCloud: true,
	}, &recordingDataplane{})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.CompileAndStart(context.Background()); err != nil {
		t.Fatalf("CompileAndStart: %v", err)
	}

	select {
	case hb := <-hbCh:
		if hb["egresses"] == nil || hb["policy_summary"] == nil || hb["site_id"] != "ios-test" {
			t.Fatalf("expected non-empty telemetry in automatic heartbeat, got %+v", hb)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for automatic Cloud heartbeat from Engine loop")
	}

	closedCh := make(chan error, 1)
	go func() {
		closedCh <- eng.Close()
	}()
	select {
	case err := <-closedCh:
		if err != nil {
			t.Fatalf("Engine.Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Engine.Close did not terminate background heartbeat loop promptly")
	}
}
