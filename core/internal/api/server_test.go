package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

func samplePolicy() policy.PolicyDocumentV3 {
	return policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "test", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "subscription:p1"},
		Providers:       map[string]policy.Provider{"p1": {Section: "p1", Enabled: true, Role: "primary", Billing: "subscription"}},
		Regions:         map[string]policy.Region{"jp": {DisplayName: "日本", Mode: "automatic"}},
		ProviderRegions: map[string][]policy.ProviderRegion{"p1": {{Region: "jp", Filter: "JP"}}},
		Egresses:        map[string]policy.Egress{"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"}},
	}
}

func TestAPIServerAuthConcurrencyStatusAndHotProbeReload(t *testing.T) {
	dir := t.TempDir()
	subs := subscriptions.NewManager(filepath.Join(dir, "subs"))
	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(dir, "recovery.json"))
	defer rec.Close()

	var appliedCount int
	srv, err := NewServer(Options{
		StateDir:      dir,
		BearerToken:   "secret-tok",
		Reconciler:    rec,
		Subscriptions: subs,
		EventCapacity: 4,
		OnPolicyApply: func(_ context.Context, _ policy.PolicyDocumentV3) error {
			appliedCount++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetManifest(&compiler.Manifest{
		RouteUnits: []compiler.RouteUnit{{
			ID: "ru-1", EgressID: "overseas", Name: "海外加速", Group: "海外加速", Kind: "fallback",
		}},
	})
	_ = rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID: "ru-1", EgressID: "overseas", Name: "海外加速", SelectedGroup: "海外加速 · 优选",
		SelectedLeaf: "[p1] JP-01", ProviderID: "p1", RegionID: "jp", Role: "primary",
		DataPath: "preferred", State: "normal",
	}})

	// Verify Unix socket 0600 permissions inside a short path for macOS sun_path limits.
	sockDir, err := os.MkdirTemp("", "nf-api-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "d.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := srv.ListenUnix(ctx, sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if mode := UnixSocketMode(sockPath); mode != 0o600 {
		t.Fatalf("unix socket mode=%o want 0600", mode)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated request rejected.
	r, _ := http.Get(ts.URL + "/v1/status")
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", r.StatusCode)
	}

	// Put valid policy -> appliedCount increments, returns revision.
	doJSON := func(method, path string, body any) (int, Envelope) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Authorization", "Bearer secret-tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var env Envelope
		_ = json.NewDecoder(resp.Body).Decode(&env)
		return resp.StatusCode, env
	}

	code, env := doJSON("PUT", "/v1/policy", PolicyMutationRequest{Policy: samplePolicy()})
	if code != http.StatusOK || !env.OK || env.Revision == nil || appliedCount != 1 {
		t.Fatalf("PUT policy failed: code=%d env=%+v applied=%d", code, env, appliedCount)
	}

	// Stale revision must return 409 Conflict.
	code, _ = doJSON("PUT", "/v1/policy", PolicyMutationRequest{Revision: "stale-rev", Policy: samplePolicy()})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 on stale revision, got %d", code)
	}

	// Status strips "[p1] " internal prefix.
	code, env = doJSON("GET", "/v1/status", nil)
	if code != http.StatusOK {
		t.Fatalf("status failed: %d", code)
	}
	b, _ := json.Marshal(env.Result)
	if !bytes.Contains(b, []byte(`"selected_leaf":"JP-01"`)) {
		t.Fatalf("expected stripped selected_leaf JP-01 in %s", b)
	}

	// Select manual region & switch back to auto.
	code, _ = doJSON("POST", "/v1/egresses/overseas/select", SelectRegionRequest{Region: "jp", Revision: *env.Revision})
	if code != http.StatusOK {
		t.Fatalf("select region failed: %d", code)
	}
	code, _ = doJSON("POST", "/v1/egresses/overseas/auto", nil)
	if code != http.StatusOK {
		t.Fatalf("auto region failed: %d", code)
	}

	// Hot reload probes.v1 declarative package and reject bad JSON.
	code, _ = doJSON("POST", "/v1/extensions/update", map[string]any{"schema": "bad"})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid probes package, got %d", code)
	}
	validPkg := prober.ProbePackage{
		Schema: "opl-netfleet-probes.v1", Version: "2.0.0",
		Probes: []prober.ProbeSpec{{ID: "custom", Service: "gemini", Mode: "required", Kind: "http", HTTPSteps: []prober.HTTPStep{{Name: "s", Method: "GET", URL: "https://example.invalid"}}}},
	}
	code, _ = doJSON("POST", "/v1/extensions/update", validPkg)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on valid probes hot reload, got %d", code)
	}

	// Event ring buffer bounded at capacity 4.
	for i := 0; i < 6; i++ {
		srv.emit("test", "msg", nil)
	}
	code, env = doJSON("GET", "/v1/events", nil)
	if code != http.StatusOK {
		t.Fatalf("events failed: %d", code)
	}
	var evSnap EventsSnapshot
	eb, _ := json.Marshal(env.Result)
	_ = json.Unmarshal(eb, &evSnap)
	if len(evSnap.Events) != 4 {
		t.Fatalf("expected bounded 4 events, got %d", len(evSnap.Events))
	}
	if evSnap.Events[0].At > 1e11 {
		t.Fatalf("expected Event.At in Unix seconds, got %d", evSnap.Events[0].At)
	}
	if evSnap.DisplayNames["egresses"]["overseas"] == "" {
		t.Fatalf("expected display_names populated in EventsSnapshot, got %+v", evSnap.DisplayNames)
	}
	// Reloading server from the same StateDir preserves persisted event ring buffer.
	reloaded, err := NewServer(Options{StateDir: dir, EventCapacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.EventsSnapshotData(); len(got.Events) != 4 || got.NextID != evSnap.NextID {
		t.Fatalf("expected persisted events restored across restart, got %+v", got)
	}

	// Verify HTTP request succeeds over the 0600 Unix socket too.
	uclient := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return net.Dial("unix", sockPath)
	}}}
	ureq, _ := http.NewRequest("GET", "http://unix/healthz", nil)
	ureq.Header.Set("Authorization", "Bearer secret-tok")
	uresp, err := uclient.Do(ureq)
	if err != nil {
		t.Fatal(err)
	}
	uresp.Body.Close()
	if uresp.StatusCode != http.StatusOK {
		t.Fatalf("unix healthz=%d", uresp.StatusCode)
	}

	// Verify /v1/cloud binds and redacts tokens cleanly.
	code, env = doJSON("GET", "/v1/cloud", nil)
	if code != http.StatusOK || !env.OK {
		t.Fatalf("GET /v1/cloud failed: code=%d env=%+v", code, env)
	}
	cloudBytes, _ := json.Marshal(env.Result)
	if !bytes.Contains(cloudBytes, []byte(`"connected":false`)) {
		t.Fatalf("expected disconnected cloud status, got %s", cloudBytes)
	}
	devToken := "Ab12Cd34Ab12Cd34Ab12Cd34Ab12Cd34Ab12Cd34XYZ"
	code, env = doJSON("POST", "/v1/cloud/bind", map[string]any{
		"origin":       "https://netfleet.example.test",
		"site_id":      "lab",
		"name":         "Lab",
		"device_token": devToken,
	})
	if code != http.StatusOK || !env.OK {
		t.Fatalf("POST /v1/cloud/bind failed: code=%d env=%+v", code, env)
	}
	code, env = doJSON("GET", "/v1/cloud", nil)
	cloudBytes, _ = json.Marshal(env.Result)
	if !bytes.Contains(cloudBytes, []byte(`"connected":true`)) || bytes.Contains(cloudBytes, []byte(devToken)) {
		t.Fatalf("unexpected/leaky cloud status after bind: %s", cloudBytes)
	}
	code, _ = doJSON("POST", "/v1/cloud/disconnect", nil)
	if code != http.StatusOK {
		t.Fatalf("POST /v1/cloud/disconnect failed: %d", code)
	}
}
