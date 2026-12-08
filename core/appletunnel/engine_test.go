package appletunnel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
)

type recordingDataplane struct {
	mu          sync.Mutex
	appliedJSON []byte
	selections  map[string]string
	delays      map[string]int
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
