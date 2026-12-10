package appletunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
)

type mockCloudTunnelDP struct {
	applied [][]byte
	selects [][2]string
}

func (m *mockCloudTunnelDP) ApplyConfig(rawJSON []byte) error {
	m.applied = append(m.applied, append([]byte(nil), rawJSON...))
	return nil
}

func (m *mockCloudTunnelDP) SelectGroup(group, target string) error {
	m.selects = append(m.selects, [2]string{group, target})
	return nil
}

func (m *mockCloudTunnelDP) CloseGroupConnections(string, string) (int, error) {
	return 0, nil
}

func (m *mockCloudTunnelDP) CloseAll() error { return nil }

func seedMinimalBaseBundle(t *testing.T, root string) {
	t.Helper()
	srcDir := filepath.Join(root, "policy-sources")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	baseJSON := `{
  "id": "base-v2",
  "bundle_version": 2,
  "business_groups": [
    {"id": "ai", "display_name": "AI 助手", "display_order": 10}
  ],
  "rule-providers": {},
  "services": [
    {
      "id": "gemini-web",
      "display_name": "Gemini",
      "business_group": "ai",
      "default_egress": "gemini",
      "rules": ["DOMAIN-SUFFIX,gemini.google.com"]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(srcDir, "base-v2.json"), []byte(baseJSON), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSynthesizeEndpointAndCloudAdapterWiring(t *testing.T) {
	appGroup := t.TempDir()
	seedMinimalBaseBundle(t, appGroup)

	subsDir := filepath.Join(appGroup, "subscriptions")
	if err := os.MkdirAll(subsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	doggyYAML := `proxies:
  - { name: "🇯🇵 日本 01", type: ss, server: jp1.invalid, port: 443, cipher: aes-128-gcm, password: " secret " }
  - { name: "🇸🇬 新加坡 01", type: ss, server: sg1.invalid, port: 443, cipher: aes-128-gcm, password: " secret " }
`
	mojieYAML := `proxies:
  - { name: "🇺🇸 美国 灾备 01", type: ss, server: us1.invalid, port: 443, cipher: aes-128-gcm, password: " secret " }
`
	if err := os.WriteFile(filepath.Join(subsDir, "doggy_a.yaml"), []byte(doggyYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subsDir, "mojie.yaml"), []byte(mojieYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	dp := &mockCloudTunnelDP{}
	eng, err := NewEngine(Config{
		ProfileKind: KindMobileExtension,
		AppGroupDir: appGroup,
	}, dp)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	synthPayload, _ := json.Marshal(SynthesizeRequest{
		ProviderRoles: map[string]string{
			"doggy_a": "primary",
			"mojie":   "reserve",
		},
		ProviderBilling: map[string]string{
			"mojie": "buyout",
		},
	})
	code, resp := eng.DispatchAPI(http.MethodPost, "/v1/apple/synthesize", synthPayload)
	if code != http.StatusOK {
		t.Fatalf("POST /v1/apple/synthesize status=%d body=%s", code, string(resp))
	}

	pol, _, err := eng.store.Read()
	if err != nil {
		t.Fatalf("read synthesized policy: %v", err)
	}
	if pol.Providers["doggy_a"].Role != "primary" || pol.Providers["mojie"].Role != "reserve" || pol.Providers["mojie"].Billing != "buyout" {
		t.Fatalf("unexpected provider roles/billing: %+v", pol.Providers)
	}
	for _, rid := range []string{"japan", "singapore", "usa"} {
		if _, ok := pol.Regions[rid]; !ok {
			t.Fatalf("expected discovered region %s in %+v", rid, pol.Regions)
		}
	}
	if len(dp.applied) == 0 {
		t.Fatalf("expected dataplane ApplyConfig after synthesis")
	}

	// Verify /v1/cloud status works without adapter_missing errors.
	cloudCode, cloudBody := eng.DispatchAPI(http.MethodGet, "/v1/cloud", nil)
	if cloudCode != http.StatusOK {
		t.Fatalf("GET /v1/cloud status=%d body=%s", cloudCode, string(cloudBody))
	}
	var cloudEnv api.Envelope
	if err := json.Unmarshal(cloudBody, &cloudEnv); err != nil || !cloudEnv.OK {
		t.Fatalf("decode /v1/cloud: err=%v env=%+v", err, cloudEnv)
	}

	// Verify adapter SelectExit + SetServiceCard mutations preserve overrides across re-synthesis.
	adapter := &appleCloudAdapter{e: eng}
	if err := adapter.SelectExit(context.Background(), "overseas", "region", "singapore"); err != nil {
		t.Fatalf("SelectExit: %v", err)
	}
	if err := adapter.SetServiceCard(context.Background(), "gemini-web", policy.ServiceCardMutation{
		Activation: "temporary",
		TargetMode: "region",
		Region:     "japan",
		TTLSeconds: 3600,
	}); err != nil {
		t.Fatalf("SetServiceCard: %v", err)
	}

	// Verify SyncSubscriptions pulls upstream provider YAML via custom transport and preserves temporary service card override.
	eng.subs.Client = &http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Subscription-Userinfo", "upload=0; download=1024; total=10737418240")
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader([]byte(doggyYAML))),
				Request:    req,
			}, nil
		}),
	}

	if err := adapter.SyncSubscriptions(context.Background(), []sitesync.CloudSubscription{
		{ID: "doggy_cloud", Section: "doggy_cloud", Name: "NetFleet · 双狗狗主用", URL: "https://sub.invalid/doggy.yaml", Role: "primary"},
	}, true); err != nil {
		t.Fatalf("SyncSubscriptions: %v", err)
	}

	afterSync, _, err := eng.store.Read()
	if err != nil {
		t.Fatalf("read policy after sync: %v", err)
	}
	if !afterSync.Providers["doggy_cloud"].Enabled {
		t.Fatalf("expected doggy_cloud provider enabled: %+v", afterSync.Providers)
	}
	if !afterSync.ServiceOverrides["gemini-web"].Temporary {
		t.Fatalf("expected temporary service card override preserved across sync: %+v", afterSync.ServiceOverrides)
	}

	if err := adapter.ApplyTrustedSSIDs(context.Background(), []string{"Home-5G", "Office-WiFi", "Home-5G"}); err != nil {
		t.Fatalf("ApplyTrustedSSIDs: %v", err)
	}
	odRaw, err := os.ReadFile(filepath.Join(appGroup, "on-demand.json"))
	if err != nil {
		t.Fatalf("read on-demand.json: %v", err)
	}
	var od struct {
		Enabled          bool     `json:"enabled"`
		TrustedWiFiSSIDs []string `json:"trustedWiFiSSIDs"`
	}
	if err := json.Unmarshal(odRaw, &od); err != nil {
		t.Fatalf("decode on-demand.json: %v", err)
	}
	if !od.Enabled || len(od.TrustedWiFiSSIDs) != 2 || od.TrustedWiFiSSIDs[0] != "Home-5G" || od.TrustedWiFiSSIDs[1] != "Office-WiFi" {
		t.Fatalf("unexpected on-demand.json after ApplyTrustedSSIDs: %+v", od)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSyncSubscriptionsRetainsZeroValidNodePrimaryAndAllowsPartialFailure(t *testing.T) {
	appGroup := t.TempDir()
	seedMinimalBaseBundle(t, appGroup)

	dp := &recordingDataplane{
		delays: map[string]int{
			"[mojie] 🇭🇰 香港 01": 35,
			"[mojie] 🇯🇵 日本 01": 55,
		},
	}
	eng, err := NewEngine(Config{
		ProfileKind: string(runtimeprofile.KindMobileExtension),
		AppGroupDir: appGroup,
	}, dp)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	doggoOnlyAntiLostYAML := `proxies:
  - { name: "防失联专用(仅能访问官网)(hy2)", type: hysteria2, server: dg6.invalid, port: 42532, password: p }
  - { name: "❗请续费使用❗", type: ss, server: 127.0.0.1, port: 1080, cipher: aes-128-gcm, password: p }
`
	mojieValidYAML := `proxies:
  - { name: "🇭🇰 香港 01", type: ss, server: hk1.mojie.invalid, port: 443, cipher: aes-128-gcm, password: p }
  - { name: "🇯🇵 日本 01", type: ss, server: jp1.mojie.invalid, port: 443, cipher: aes-128-gcm, password: p }
`

	eng.subs.Client = &http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			hdr := make(http.Header)
			switch req.URL.String() {
			case "https://sub.invalid/doggo.yaml":
				hdr.Set("Subscription-Userinfo", "upload=500; download=500; total=1000")
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader([]byte(doggoOnlyAntiLostYAML))),
					Request:    req,
				}, nil
			case "https://sub.invalid/mojie.yaml":
				hdr.Set("Subscription-Userinfo", "upload=0; download=0; total=10737418240")
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader([]byte(mojieValidYAML))),
					Request:    req,
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Status:     "502 Bad Gateway",
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader([]byte("bad gateway"))),
					Request:    req,
				}, nil
			}
		}),
	}

	adapter := &appleCloudAdapter{e: eng}
	err = adapter.SyncSubscriptions(context.Background(), []sitesync.CloudSubscription{
		{ID: "doggo", Section: "doggo", Name: "Doggo", URL: "https://sub.invalid/doggo.yaml", Role: "primary"},
		{ID: "mojie", Section: "mojie", Name: "Mojie", URL: "https://sub.invalid/mojie.yaml", Role: "reserve"},
		{ID: "broken", Section: "broken", Name: "Broken", URL: "https://sub.invalid/broken.yaml", Role: "reserve"},
	}, true)
	if err != nil {
		t.Fatalf("expected SyncSubscriptions partial-failure success, got %v", err)
	}

	pol, _, err := eng.store.Read()
	if err != nil {
		t.Fatalf("store.Read: %v", err)
	}
	if !pol.Providers["doggo"].Enabled || len(pol.ProviderRegions["doggo"]) != 0 {
		t.Fatalf("expected doggo enabled with 0 provider regions, got prov=%+v regions=%+v", pol.Providers["doggo"], pol.ProviderRegions["doggo"])
	}
	if len(pol.ProviderRegions["mojie"]) == 0 {
		t.Fatalf("expected mojie populated with region mappings: %+v", pol.ProviderRegions)
	}
	if err := pol.ValidateWithServices(eng.base.Services); err != nil {
		t.Fatalf("ValidateWithServices: %v", err)
	}
	doggoNodeCount := -1
	for _, s := range eng.subs.List() {
		if s.ID == "doggo" {
			doggoNodeCount = s.NodeCount
		}
	}
	if doggoNodeCount != 0 {
		t.Fatalf("expected doggo subscription NodeCount == 0, got %d", doggoNodeCount)
	}
	dp.mu.Lock()
	sel := dp.selections["海外加速"]
	dp.mu.Unlock()
	if sel != "[mojie] 🇭🇰 香港 01" {
		t.Fatalf("expected overseas egress to select [mojie] 🇭🇰 香港 01, got %q", sel)
	}
}
