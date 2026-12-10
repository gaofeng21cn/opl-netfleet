package sitesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

func TestValidateSubscriptionsKeepsValidRowsInPartialResponse(t *testing.T) {
	rows := make([]map[string]any, 0, 20)
	for i := range 17 {
		id := fmt.Sprintf("source-%d", i)
		rows = append(rows, map[string]any{"id": id, "name": id, "url": "https://example.invalid/sub"})
	}
	rows = append(rows,
		map[string]any{"id": "info", "name": "Info", "url": "https://example.invalid/sub", "info_url": "http://example.invalid/quota"},
		map[string]any{"id": "alias", "name": "Alias", "url": "https://example.invalid/sub", "alias": "bad\nline"},
		map[string]any{"id": "agent", "name": "Agent", "url": "https://example.invalid/sub", "user_agent": strings.Repeat("x", 65)},
	)
	for _, count := range []int{17, len(rows)} {
		raw, err := json.Marshal(map[string]any{"revision": 3, "authoritative": true, "subscriptions": rows[:count]})
		if err != nil {
			t.Fatal(err)
		}
		got, authoritative, err := ValidateSubscriptionsResponse(raw, 3, nil, true, false)
		if err != nil || len(got) != 17 || authoritative != (count == 17) {
			t.Fatalf("rows=%d: kept=%d authoritative=%v err=%v", count, len(got), authoritative, err)
		}
		if got[0].Section != "source_0" || got[16].Section != "source_16" {
			t.Fatalf("unexpected local section mappings: %v, %v", got[0].Section, got[16].Section)
		}
	}
}

type fakeAdapter struct {
	mu             sync.Mutex
	mode           string
	recovery       any
	subs           []subscriptions.Source
	synced         [][]CloudSubscription
	syncedAuth     []bool
	syncErr        error
	selectCalls    []string
	policyPatches  []CloudPolicyPatch
	fleetPolicies  []FleetPolicy
	fleetPolicyErr error
	refreshed      int
	ranSelection   int
	checkErr         error
	checkResult      map[string]any
	applyErr         error
	applyCalls       []string
	modeHistory    []string
	setModeErr     error
	traffic        *reconciler.TrafficTotals
}

func (f *fakeAdapter) CheckSoftwareUpdate(_ context.Context) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	if f.checkResult != nil {
		return f.checkResult, nil
	}
	return map[string]any{"available_version": "0.9.74"}, nil
}

func (f *fakeAdapter) ApplySoftwareUpdate(_ context.Context, component, version string) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applyCalls = append(f.applyCalls, component+":"+version)
	if f.applyErr != nil {
		return nil, f.applyErr
	}
	return map[string]any{"started": true}, nil
}

func (f *fakeAdapter) StatusSnapshot(_ context.Context) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mode
	if m == "" {
		m = "netfleet"
	}
	return map[string]any{
		"operating_mode": m,
		"recovery":       f.recovery,
		"route_units": []map[string]any{{
			"id":            "overseas",
			"egress_id":     "overseas",
			"name":          "海外加速",
			"service_ids":   []string{"google-general"},
			"state":         "normal",
			"data_path":     "preferred",
			"selected_leaf": "JP-01",
			"provider_id":   "mojie",
			"region_id":     "jp",
			"role":          "primary",
			"qualification": map[string]any{"state": "passed", "probe_ids": []string{"p1"}, "results": []any{}},
		}},
		"services": []map[string]any{{
			"id":             "google-general",
			"display_name":   "Google",
			"business_group": "overseas",
			"egress_id":      "overseas",
			"route_unit_id":  "overseas",
			"state":          "normal",
			"data_path":      "preferred",
			"selected_leaf":  "JP-01",
			"provider_id":    "mojie",
			"region_id":      "jp",
			"role":           "primary",
			"delay_ms":       42,
			"alive":          true,
		}, {
			"id":                  "claude",
			"display_name":        "Claude",
			"business_group":      "special",
			"egress_id":           "claude",
			"folded_to_egress_id": "overseas",
			"selected_egress_id":  "overseas",
			"selected_leaf":       "JP-01",
			"state":               "normal",
			"data_path":           "preferred",
		}},
		"egresses": []map[string]any{{
			"id":                 "overseas",
			"display_name":       "海外加速",
			"display_order":      10,
			"mode":               "automatic",
			"enabled":            true,
			"route_unit_ids":     []string{"overseas"},
			"state":              "normal",
			"data_path":          "preferred",
			"selected_leaf":      "JP-01",
			"provider_id":        "mojie",
			"region_id":          "jp",
			"role":               "primary",
			"user_mode":          "automatic",
			"selectable_regions": []string{"jp", "sg"},
			"delay_ms":           42,
			"alive":              true,
			"qualification": map[string]any{
				"state":     "not_required",
				"probe_ids": []string{},
			},
		}},
		"business_groups": []map[string]any{{
			"id":            "overseas",
			"display_name":  "海外加速",
			"display_order": 10,
			"service_ids":   []string{"google-general"},
		}},
		"providers": []map[string]any{{
			"id":           "mojie",
			"display_name": "魔戒",
			"quota": map[string]any{
				"state":           "available",
				"remaining_bytes": int64(5000),
				"total_bytes":     int64(10000),
			},
		}},
		"regions": []map[string]any{{
			"id":                   "jp",
			"display_name":         "🇯🇵 日本",
			"available_node_count": 3,
		}},
	}
}

func (f *fakeAdapter) ConfigSnapshot(_ context.Context) map[string]any {
	fallback := "overseas"
	return map[string]any{
		"revision": strings.Repeat("a", 64),
		"providers": []map[string]any{{
			"id":           "mojie",
			"section":      "mojie",
			"display_name": "魔戒",
			"enabled":      true,
			"role":         "primary",
			"billing":      "subscription",
		}},
		"egresses": []map[string]any{{
			"id":              "overseas",
			"display_name":    "海外加速",
			"enabled":         true,
			"mode":            "automatic",
			"allow_regions":   []string{"jp", "sg"},
			"exclude_regions": []string{"hk"},
		}, {
			"id": "disney", "display_name": "Disney+", "mode": "automatic",
			"fallback_egress": &fallback,
		}},
		"service_overrides": map[string]policy.ServiceOverride{
			"steam": {Egress: "overseas"},
		},
		"safety": map[string]any{"block_proxy_quic": true, "tailscale_bypass": false},
		"service_probes": []policy.ServiceProbe{{
			ID: "disney-region", Service: "disney-plus", Kind: "builtin", Mode: "advisory", TimeoutMS: 9000,
		}},
		"routing_rules": []map[string]any{{
			"kind":   "domain_suffix",
			"value":  "example.com",
			"target": "direct",
		}},
		"automation": map[string]any{
			"enabled":                               true,
			"selection_interval_seconds":            1800,
			"subscription_refresh_enabled":          true,
			"subscription_refresh_interval_seconds": 43200,
		},
	}
}

func TestFleetPolicySyncRetriesRejectedAndFailedRevisions(t *testing.T) {
	ctx := context.Background()
	token := strings.Repeat("x", 43)
	adapter := &fakeAdapter{}
	var desired, fetched int
	var heartbeats []HeartbeatPayload
	var paths []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/agent/heartbeat":
			var hb HeartbeatPayload
			if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
				t.Error(err)
			}
			heartbeats = append(heartbeats, hb)
			_ = json.NewEncoder(w).Encode(heartbeatResponse{OK: true, DesiredRevision: 2, DesiredPolicyRevision: desired})
		case "/api/v1/agent/policy":
			_ = json.NewEncoder(w).Encode(agentPolicyResponse{Revision: fetched, Policy: &FleetPolicy{
				Revision: fetched, RoutingRules: []policy.RoutingRule{}, ServiceProbes: []FleetPolicyProbe{},
				Egresses: map[string]FleetPolicyEgress{"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	mgr := NewManager(Options{StateDir: t.TempDir(), Adapter: adapter, AllowLoopbackHTTP: true})
	if _, err := mgr.Bind(ctx, BindRequest{Origin: server.URL, SiteID: "lab", DeviceToken: token}); err != nil {
		t.Fatal(err)
	}
	if err := policy.AtomicWriteJSON(mgr.appliedPath, AppliedState{Origin: server.URL, SiteID: "lab", Revision: 2, PolicyRevision: 6}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                    string
		fetched, applied, calls int
		applyErr                error
	}{
		{"revision mismatch", 8, 6, 0, nil},
		{"local apply failure", 7, 6, 0, errors.New("hot reload rejected")},
		{"retry succeeds", 7, 7, 1, nil},
		{"already applied", 7, 7, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			desired, fetched = 7, tc.fetched
			mu.Unlock()
			adapter.fleetPolicyErr = tc.applyErr
			result, err := mgr.SyncOnce(ctx)
			status := mgr.Status(ctx)
			if tc.applied == 6 {
				if err == nil || result.OK || result.Error != "fleet_policy_apply_failed" || status.LastError == nil || *status.LastError != result.Error {
					t.Fatalf("expected failed fleet policy receipt, got %+v %+v %v", result, status, err)
				}
			} else if err != nil || !result.OK {
				t.Fatalf("sync failed: %+v %v", result, err)
			}
			onDisk := mgr.loadApplied()
			if onDisk == nil || onDisk.Revision != 2 || onDisk.PolicyRevision != tc.applied ||
				status.AppliedPolicyRevision != tc.applied || status.DesiredPolicyRevision == nil ||
				*status.DesiredPolicyRevision != 7 || len(adapter.fleetPolicies) != tc.calls {
				t.Fatalf("unexpected revision or calls: %+v %+v %+v", onDisk, status, adapter.fleetPolicies)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	const heartbeat = "POST /api/v1/agent/heartbeat"
	const fetch = "GET /api/v1/agent/policy"
	if !slices.Equal(paths, []string{heartbeat, fetch, heartbeat, fetch, heartbeat, fetch, heartbeat}) ||
		heartbeats[0].AppliedPolicyRevision != 6 || heartbeats[3].AppliedPolicyRevision != 7 ||
		adapter.fleetPolicies[0].RoutingRules == nil {
		t.Fatalf("unexpected fleet sync sequence: %v", paths)
	}
	summary := heartbeats[0].PolicySummary
	if summary == nil || summary.Safety == nil || !summary.Safety.BlockProxyQUIC || summary.Safety.TailscaleBypass ||
		len(summary.ServiceProbes) != 1 || !summary.ServiceProbes[0].Enabled || summary.ServiceProbes[0].TimeoutMS != 9000 ||
		summary.ServiceOverrides["steam"].Egress != "overseas" ||
		!slices.Equal(summary.Egresses[0].AllowRegions, []string{"jp", "sg"}) ||
		!slices.Equal(summary.Egresses[0].ExcludeRegions, []string{"hk"}) || summary.Egresses[1].FallbackEgress != "overseas" ||
		heartbeats[0].Egresses[0].Qualification == nil || heartbeats[0].Egresses[0].Qualification.State != "not_required" ||
		len(heartbeats[0].Services) != 2 || heartbeats[0].Services[1].FoldedToEgressID != "overseas" {
		t.Fatalf("unexpected heartbeat policy summary or telemetry: summary=%+v hb=%+v", summary, heartbeats[0])
	}
}

func TestFleetPolicyProbeConversionPreservesDisabledState(t *testing.T) {
	disabled := false
	projected := projectFleetProbes([]policy.ServiceProbe{{
		ID: "disney-region", Service: "disney-plus", Enabled: &disabled, Mode: "required", Kind: "builtin",
	}})
	if len(projected) != 1 || projected[0].Enabled {
		t.Fatalf("disabled fleet probe state was not projected: %+v", projected)
	}
	encoded, err := json.Marshal(projected[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded FleetPolicyProbe
	if err := json.Unmarshal(encoded, &decoded); err != nil || decoded.Enabled {
		t.Fatalf("disabled fleet probe state did not round-trip: %+v err=%v", decoded, err)
	}
}

func (f *fakeAdapter) ListSubscriptions() []subscriptions.Source {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]subscriptions.Source(nil), f.subs...)
}

func (f *fakeAdapter) TrafficTotals(_ context.Context) (*reconciler.TrafficTotals, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.traffic, nil
}

func (f *fakeAdapter) RecentEvents() []EventRecord { return nil }

func (f *fakeAdapter) SyncSubscriptions(_ context.Context, sources []CloudSubscription, authoritative bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.syncErr != nil {
		return f.syncErr
	}
	f.synced = append(f.synced, sources)
	f.syncedAuth = append(f.syncedAuth, authoritative)
	return nil
}

func (f *fakeAdapter) SelectExit(_ context.Context, egressID, mode, regionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.selectCalls = append(f.selectCalls, egressID+":"+mode+":"+regionID)
	return nil
}

func (f *fakeAdapter) ApplyCloudPolicy(_ context.Context, patch CloudPolicyPatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.policyPatches = append(f.policyPatches, patch)
	return nil
}

func (f *fakeAdapter) ApplyFleetPolicy(_ context.Context, fp FleetPolicy) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fleetPolicyErr != nil {
		return f.fleetPolicyErr
	}
	f.fleetPolicies = append(f.fleetPolicies, fp)
	return nil
}

func (f *fakeAdapter) RefreshSubscriptions(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed++
	return nil
}

func (f *fakeAdapter) RunSelection(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ranSelection++
	return nil
}

func (f *fakeAdapter) SetMode(_ context.Context, targetMode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setModeErr != nil {
		return f.setModeErr
	}
	f.mode = targetMode
	f.modeHistory = append(f.modeHistory, targetMode)
	return nil
}

func TestHeadlessGrantEnrollBindStatusAndDisconnect(t *testing.T) {
	devToken := strings.Repeat("Ab12Cd34", 5) + "XYZ" // 43 chars
	var sawAuthHeader string
	var sawBody map[string]any
	unenrolled := false

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agent/enroll":
			sawAuthHeader = r.Header.Get("Authorization")
			_ = json.NewDecoder(r.Body).Decode(&sawBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"site_id":      "lab",
				"name":         "Lab Gateway",
				"revision":     2,
				"device_token": devToken,
				"enrolled":     "created",
			})
		case "/api/v1/agent/unenroll":
			if r.Header.Get("Authorization") == "Bearer "+devToken {
				unenrolled = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cloudSrv.Close()

	stateDir := t.TempDir()
	adapter := &fakeAdapter{subs: []subscriptions.Source{{ID: "mojie", Section: "mojie", Name: "Mojie", URL: "https://example.invalid/sub"}}}
	mgr := NewManager(Options{
		StateDir:          stateDir,
		Adapter:           adapter,
		AllowLoopbackHTTP: true,
		HostnameFunc:      func() string { return "lab-qhora" },
	})

	res, err := mgr.Enroll(context.Background(), EnrollRequest{
		Origin:     cloudSrv.URL,
		GrantToken: "hdr.payload.sig",
		SiteID:     "lab",
		Name:       "Lab Gateway",
	})
	if err != nil {
		t.Fatalf("grant enroll failed: %v", err)
	}
	if !res.Connected || res.SiteID != "lab" || res.Revision != 2 || res.Enrolled != "created" {
		t.Fatalf("unexpected enroll result: %+v", res)
	}
	if sawAuthHeader != "Bearer hdr.payload.sig" {
		t.Fatalf("expected grant bearer header, got %q", sawAuthHeader)
	}
	if _, hasPass := sawBody["password"]; hasPass {
		t.Fatal("password field must not be sent on grant enroll")
	}

	// Verify config.json mode 0600 and status redacts token.
	info, err := os.Stat(filepath.Join(stateDir, "site-sync", "config.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config.json perm=%v err=%v want 0600", info.Mode().Perm(), err)
	}
	st := mgr.Status(context.Background())
	rawStatus, _ := json.Marshal(st)
	if strings.Contains(string(rawStatus), devToken) {
		t.Fatal("Status() leaked raw device_token")
	}
	if !st.Connected || st.SiteID != "lab" || st.LocalSubscriptionCount != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Test Disconnect calls unenroll and cleans files while preserving device-id.
	if err := mgr.Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !unenrolled {
		t.Fatal("expected unenroll call to Cloud")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "site-sync", "config.json")); !os.IsNotExist(err) {
		t.Fatal("config.json should be removed on disconnect")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "site-sync", "device-id")); err != nil {
		t.Fatal("device-id should be preserved across disconnect")
	}

	// Test pre-issued token Bind.
	bindRes, err := mgr.Bind(context.Background(), BindRequest{
		Origin:      cloudSrv.URL,
		SiteID:      "home",
		Name:        "Home",
		DeviceToken: devToken,
	})
	if err != nil || !bindRes.Connected || bindRes.SiteID != "home" || bindRes.Enrolled != "bound" {
		t.Fatalf("bind failed: res=%+v err=%v", bindRes, err)
	}
}

func TestOplCloudDiscoveryAndSSRFRejection(t *testing.T) {
	devToken := strings.Repeat("Zx98Yv76", 5) + "QRS"
	dispatchedOrigin := ""

	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/agent/enroll" && r.Header.Get("Authorization") == "Bearer grant-123" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "site_id": "office", "name": "Office", "revision": 0, "device_token": devToken,
			})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer agentSrv.Close()
	dispatchedOrigin = agentSrv.URL

	discoverySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req["email"] {
		case "blocked@example.test":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "service_not_entitled"})
		case "2fa@example.test":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false, "requires_2fa": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"enabled": true, "origin": dispatchedOrigin, "grant_token": "grant-123",
			})
		}
	}))
	defer discoverySrv.Close()

	mgr := NewManager(Options{StateDir: t.TempDir(), AllowLoopbackHTTP: true})
	if _, err := mgr.Enroll(context.Background(), EnrollRequest{CloudOrigin: discoverySrv.URL, Email: "blocked@example.test", Password: "pw"}); err == nil || err.Error() != "service_not_entitled" {
		t.Fatalf("expected service_not_entitled, got %v", err)
	}
	if _, err := mgr.Enroll(context.Background(), EnrollRequest{CloudOrigin: discoverySrv.URL, Email: "2fa@example.test", Password: "pw"}); err == nil || err.Error() != "requires_2fa" {
		t.Fatalf("expected requires_2fa, got %v", err)
	}
	res, err := mgr.Enroll(context.Background(), EnrollRequest{CloudOrigin: discoverySrv.URL, Email: "ok@example.test", Password: "pw", SiteID: "office"})
	if err != nil || res.SiteID != "office" {
		t.Fatalf("expected discovery enroll success, got res=%+v err=%v", res, err)
	}

	// Without loopback bypass, private/local dispatched origins MUST be rejected.
	for _, bad := range []string{"http://127.0.0.1:8788", "https://127.0.0.1", "https://router.local", "https://netfleet.internal", "https://10.0.0.1"} {
		if ValidDispatchedOrigin(bad, false) {
			t.Fatalf("ValidDispatchedOrigin unexpectedly accepted %s", bad)
		}
	}
	if !ValidDispatchedOrigin("https://netfleet.medopl.com", false) {
		t.Fatal("ValidDispatchedOrigin rejected https://netfleet.medopl.com")
	}
}

func TestLegacyConfigCompatHeartbeatSyncCommandsAndFailOpen(t *testing.T) {
	devToken := strings.Repeat("Lm45No67", 5) + "PQR"
	stateDir := t.TempDir()
	syncDir := filepath.Join(stateDir, "site-sync")
	_ = os.MkdirAll(syncDir, 0o700)
	_ = os.WriteFile(filepath.Join(syncDir, "device-id"), []byte("dev-f6bc09d8a82754bf15fc704c"), 0o600)
	_ = os.WriteFile(filepath.Join(syncDir, "config.json"), []byte(`{
		"enabled": true,
		"origin": "",
		"site_id": "home",
		"name": "Home",
		"device_id": "dev-f6bc09d8a82754bf15fc704c",
		"token": "`+devToken+`",
		"auto_sections": true,
		"sections": {"mojie": "mojie"},
		"managed_subscriptions_mode": "cloud"
	}`), 0o600)

	var mu sync.Mutex
	var heartbeats []HeartbeatPayload
	var receipts []CommandReceipt
	desiredRev := 3
	pending := []RemoteCommand{
		{ID: "cmd-sel111", Kind: "select_exit", Payload: map[string]any{"egress_id": "overseas", "mode": "region", "region_id": "sg"}},
		{ID: "cmd-pol222", Kind: "apply_policy", Payload: map[string]any{"provider_roles": map[string]any{"mojie": "reserve"}}},
		{ID: "cmd-ref333", Kind: "refresh_subscriptions"},
		{ID: "cmd-run444", Kind: "run_selection"},
	}

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+devToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/agent/heartbeat":
			var hb HeartbeatPayload
			if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// Verify private subscription URLs NEVER leak in local_subscriptions.
			rawHB, _ := json.Marshal(hb)
			if strings.Contains(string(rawHB), "secret-sub-url") {
				t.Errorf("heartbeat leaked subscription URL: %s", rawHB)
			}
			heartbeats = append(heartbeats, hb)
			curPending := pending
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "desired_revision": desiredRev, "poll_interval_seconds": 5, "pending_commands": curPending,
			})
		case "/api/v1/agent/subscriptions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"revision": desiredRev, "authoritative": true,
				"subscriptions": []map[string]any{
					{"id": "mojie", "name": "魔戒", "url": "https://example.invalid/mojie", "role": "primary"},
					{"id": "doggo-main", "name": "Doggo", "url": "https://example.invalid/doggo", "role": "reserve"},
				},
			})
		case "/api/v1/agent/command-receipt":
			var rec CommandReceipt
			_ = json.NewDecoder(r.Body).Decode(&rec)
			receipts = append(receipts, rec)
			filtered := pending[:0]
			for _, cmd := range pending {
				if cmd.ID != rec.ID {
					filtered = append(filtered, cmd)
				}
			}
			pending = filtered
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer cloudSrv.Close()

	// Update seeded legacy config with httptest origin.
	b, _ := os.ReadFile(filepath.Join(syncDir, "config.json"))
	b = []byte(strings.Replace(string(b), `"origin": ""`, `"origin": "`+cloudSrv.URL+`"`, 1))
	_ = os.WriteFile(filepath.Join(syncDir, "config.json"), b, 0o600)

	adapter := &fakeAdapter{
		mode:    "netfleet",
		subs:    []subscriptions.Source{{ID: "mojie", Section: "mojie", Name: "Mojie", URL: "https://secret-sub-url.example.invalid/sub", NodeCount: 12}},
		traffic: &reconciler.TrafficTotals{UploadBytes: 1024, DownloadBytes: 4096},
	}
	now := time.Unix(1700000000, 0)
	mgr := NewManager(Options{
		StateDir:          stateDir,
		Adapter:           adapter,
		AllowLoopbackHTTP: true,
		Clock:             func() time.Time { return now },
	})

	// 1. Fail-Open: if SyncSubscriptions returns error, applied.json MUST NOT update to 3.
	adapter.syncErr = errors.New("apply_boom")
	if _, err := mgr.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected sync error on Fail-Open test")
	}
	if st := mgr.Status(context.Background()); st.AppliedRevision != 0 {
		t.Fatalf("Fail-Open violated: applied_revision=%d want 0", st.AppliedRevision)
	}

	// 2. Normal sync succeeds: updates applied_revision=3, maps doggo-main -> doggo_main via auto_sections, executes commands.
	adapter.syncErr = nil
	res, err := mgr.SyncOnce(context.Background())
	if err != nil || !res.OK {
		t.Fatalf("SyncOnce failed: res=%+v err=%v", res, err)
	}
	st := mgr.Status(context.Background())
	if st.AppliedRevision != 3 || st.PollIntervalSeconds != 5 || len(receipts) != 4 {
		t.Fatalf("unexpected post-sync state: st=%+v receipts=%d", st, len(receipts))
	}
	if len(adapter.synced) != 1 || len(adapter.synced[0]) != 2 || adapter.synced[0][1].Section != "doggo_main" || !adapter.syncedAuth[0] {
		t.Fatalf("unexpected synced sources: %+v", adapter.synced)
	}
	if !slices.Equal(adapter.selectCalls, []string{"overseas:region:sg"}) || len(adapter.policyPatches) != 1 || adapter.refreshed != 1 || adapter.ranSelection != 1 {
		t.Fatalf("command execution mismatch: select=%v patches=%v ref=%d run=%d", adapter.selectCalls, adapter.policyPatches, adapter.refreshed, adapter.ranSelection)
	}
	if len(heartbeats) < 3 || heartbeats[len(heartbeats)-1].AppliedRevision != 3 || len(heartbeats[len(heartbeats)-1].CommandReceipts) != 4 {
		t.Fatalf("expected follow-up heartbeat with applied_revision=3 and 4 receipts, got %+v", heartbeats)
	}
}

func TestSetModeGuardedRollbackOnUnreachableCloud(t *testing.T) {
	devToken := strings.Repeat("Pq12Rs34", 5) + "TUV"
	var mu sync.Mutex
	cloudUp := true
	pendingCmds := []RemoteCommand{{ID: "cmd-mode1", Kind: "set_mode", Payload: map[string]any{"mode": "openwrt"}}}
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/agent/heartbeat":
			if !cloudUp {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "desired_revision": 0, "poll_interval_seconds": 60,
				"pending_commands": pendingCmds,
			})
		case "/api/v1/agent/command-receipt":
			pendingCmds = nil
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer cloudSrv.Close()

	adapter := &fakeAdapter{mode: "netfleet"}
	mgr := NewManager(Options{
		StateDir:          t.TempDir(),
		Adapter:           adapter,
		AllowLoopbackHTTP: true,
		ProbeInterval:     10 * time.Millisecond,
		ProbeDeadline:     40 * time.Millisecond,
	})
	if _, err := mgr.Bind(context.Background(), BindRequest{Origin: cloudSrv.URL, SiteID: "lab", DeviceToken: devToken}); err != nil {
		t.Fatal(err)
	}

	// Simulate cloud becoming unreachable right after initial heartbeat while switching mode.
	hbCount := 0
	now := time.Now()
	mgr.clock = func() time.Time {
		now = now.Add(25 * time.Millisecond)
		adapter.mu.Lock()
		if len(adapter.modeHistory) > 0 {
			mu.Lock()
			cloudUp = false
			mu.Unlock()
		}
		adapter.mu.Unlock()
		hbCount++
		return now
	}

	if _, err := mgr.SyncOnce(context.Background()); err != nil {
		t.Fatalf("SyncOnce returned unexpected error: %v", err)
	}
	if !slices.Equal(adapter.modeHistory, []string{"openwrt", "netfleet"}) {
		t.Fatalf("expected rollback from openwrt to netfleet, got %v", adapter.modeHistory)
	}
	recs := mgr.loadReceipts()
	if recs[0].OK || recs[0].Error != "mode_switch_cloud_unreachable_rolled_back" {
		t.Fatalf("expected rollback receipt, got %+v", recs)
	}
}

func TestHeartbeatProjectsSoftwareVersionAndExecutesUpdateCommands(t *testing.T) {
	hb := ProjectHeartbeat(
		"home",
		2,
		map[string]any{
			"operating_mode": "netfleet",
			"build":          map[string]any{"version": "0.9.73"},
			"updater": map[string]any{
				"mode":              "notify_only",
				"available_version": "0.9.74",
				"last_op": map[string]any{
					"state": "succeeded",
				},
			},
			"route_units":     []any{},
			"services":        []any{},
			"egresses":        []any{},
			"business_groups": []any{},
		},
		map[string]any{},
		nil,
		nil,
		nil,
		time.Unix(1700000000, 0),
		"",
		"updated",
		nil,
		"cloud",
	)
	if hb.SoftwareVersion != "0.9.73" || hb.AvailableSoftwareVersion != "0.9.74" || hb.UpgradeState != "succeeded" {
		t.Fatalf("unexpected projected software telemetry: ver=%q avail=%q state=%q", hb.SoftwareVersion, hb.AvailableSoftwareVersion, hb.UpgradeState)
	}

	devToken := strings.Repeat("Ab12Cd34", 5) + "EFG"
	var receipts []CommandReceipt
	pending := []RemoteCommand{
		{ID: "cmd-chk1", Kind: "check_software_update"},
		{ID: "cmd-upg1", Kind: "apply_software_update", Payload: map[string]any{"component": "netfleet", "version": "0.9.74"}},
	}
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agent/heartbeat":
			cur := pending
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "desired_revision": 0, "poll_interval_seconds": 30, "pending_commands": cur,
			})
		case "/api/v1/agent/command-receipt":
			var rec CommandReceipt
			_ = json.NewDecoder(r.Body).Decode(&rec)
			receipts = append(receipts, rec)
			next := pending[:0]
			for _, cmd := range pending {
				if cmd.ID != rec.ID {
					next = append(next, cmd)
				}
			}
			pending = next
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer cloudSrv.Close()

	adapter := &fakeAdapter{mode: "netfleet", checkResult: map[string]any{"available_version": "0.9.74"}}
	mgr := NewManager(Options{
		StateDir:          t.TempDir(),
		Adapter:           adapter,
		AllowLoopbackHTTP: true,
	})
	if _, err := mgr.Bind(context.Background(), BindRequest{Origin: cloudSrv.URL, SiteID: "home", DeviceToken: devToken}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SyncOnce(context.Background()); err != nil {
		t.Fatalf("SyncOnce failed: %v", err)
	}
	if len(receipts) != 2 || !receipts[0].OK || !receipts[1].OK {
		t.Fatalf("expected 2 OK receipts, got %+v", receipts)
	}
	if receipts[0].Detail["available_version"] != "0.9.74" || !slices.Equal(adapter.applyCalls, []string{"netfleet:0.9.74"}) {
		t.Fatalf("unexpected software update execution: receipt0=%+v applyCalls=%v", receipts[0], adapter.applyCalls)
	}
}

type fakeTrustedAdapter struct {
	fakeAdapter
	ssids []string
}

func (f *fakeTrustedAdapter) ApplyTrustedSSIDs(_ context.Context, incoming []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ssids = append([]string(nil), incoming...)
	return nil
}

func TestEnrollDeviceClassAndTrustedSSIDsSync(t *testing.T) {
	devToken := strings.Repeat("Zy98Xw76", 5) + "ABC"
	var seenClass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agent/enroll":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenClass, _ = body["device_class"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "site_id": "iphone-pro", "name": "iPhone Pro", "revision": 1, "device_token": devToken, "enrolled": "created",
			})
		case "/api/v1/agent/heartbeat":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "desired_revision": 1, "desired_policy_revision": 0, "poll_interval_seconds": 60, "pending_commands": []any{},
			})
		case "/api/v1/agent/subscriptions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"revision": 1, "authoritative": true,
				"subscriptions": []map[string]any{{"id": "sub-1", "name": "Sub One", "url": "https://sub.example.invalid/1"}},
			})
		case "/api/v1/agent/policy":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"revision": 0, "policy": nil, "trusted_ssids": []string{"Home-5G", "Office-WiFi"},
			})
		}
	}))
	defer srv.Close()

	adapter := &fakeTrustedAdapter{fakeAdapter: fakeAdapter{mode: "netfleet"}}
	mgr := NewManager(Options{StateDir: t.TempDir(), Adapter: adapter, AllowLoopbackHTTP: true})
	if _, err := mgr.Enroll(context.Background(), EnrollRequest{
		Origin: srv.URL, Email: "alice@example.invalid", Password: "pw", DeviceClass: "mobile",
	}); err != nil {
		t.Fatalf("Enroll failed: %v", err)
	}
	if seenClass != "mobile" {
		t.Fatalf("expected device_class=mobile, got %q", seenClass)
	}
	if _, err := mgr.SyncOnce(context.Background()); err != nil {
		t.Fatalf("SyncOnce failed: %v", err)
	}
	if !slices.Equal(adapter.ssids, []string{"Home-5G", "Office-WiFi"}) {
		t.Fatalf("expected trusted SSIDs synced, got %v", adapter.ssids)
	}
}

func TestHeartbeatProjectsStructAndMapProviderQuotas(t *testing.T) {
	zero := int64(0)
	totDoggo := int64(536870912000)
	availMojie := int64(8573839291854)
	totMojie := int64(10995116277760)
	hb := ProjectHeartbeat(
		"sim-ios-verify",
		1,
		map[string]any{
			"operating_mode": "netfleet",
			"providers": []map[string]any{
				{
					"id":           "doggo",
					"display_name": "狗狗加速",
					"quota": subscriptions.Quota{
						State:          "exhausted",
						RemainingBytes: &zero,
						TotalBytes:     &totDoggo,
					},
				},
				{
					"id":           "mojie",
					"display_name": "魔戒.net",
					"quota": &policy.Quota{
						State:          "available",
						RemainingBytes: &availMojie,
						TotalBytes:     &totMojie,
					},
				},
			},
			"route_units":     []any{},
			"services":        []any{},
			"egresses":        []any{},
			"business_groups": []any{},
		},
		map[string]any{},
		nil,
		nil,
		nil,
		time.Unix(1700000000, 0),
		"",
		"",
		nil,
		"cloud",
	)
	if len(hb.Quotas) != 2 {
		t.Fatalf("expected 2 projected quotas, got %+v", hb.Quotas)
	}
	if hb.Quotas[0].Provider != "doggo" || hb.Quotas[0].RemainingBytes == nil || *hb.Quotas[0].RemainingBytes != 0 || hb.Quotas[0].TotalBytes == nil || *hb.Quotas[0].TotalBytes != totDoggo {
		t.Fatalf("unexpected doggo quota projection: %+v", hb.Quotas[0])
	}
	if hb.Quotas[1].Provider != "mojie" || hb.Quotas[1].RemainingBytes == nil || *hb.Quotas[1].RemainingBytes != availMojie || hb.Quotas[1].TotalBytes == nil || *hb.Quotas[1].TotalBytes != totMojie {
		t.Fatalf("unexpected mojie quota projection: %+v", hb.Quotas[1])
	}
}
