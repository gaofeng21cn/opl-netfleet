package macos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func TestDesktopAppFullLifecycleWithRealMihomo(t *testing.T) {
	mihomoPath, err := exec.LookPath("/opt/homebrew/bin/mihomo")
	if err != nil {
		t.Skip("real mihomo binary not available")
	}

	root := filepath.Join("..", "..", "..", "..")
	origBase, err := policy.LoadBaseV2(filepath.Join(root, "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Strip rule-set rules for offline hermetic test without fetching external .mrs files.
	offlineBase := policy.BaseBundle{
		BundleVersion:  origBase.BundleVersion,
		ID:             origBase.ID,
		RuleProviders:  map[string]map[string]any{},
		BusinessGroups: origBase.BusinessGroups,
	}
	for _, svc := range origBase.Services {
		rules := []string{}
		for _, r := range svc.Rules {
			if len(r) < 9 || r[:9] != "RULE-SET," {
				rules = append(rules, r)
			}
		}
		if len(rules) > 0 {
			svc.Rules = rules
			offlineBase.Services = append(offlineBase.Services, svc)
		}
	}

	tmp, err := os.MkdirTemp("", "nf-macos-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })

	stateDir := filepath.Join(tmp, "state")
	webRoot := filepath.Join(tmp, "web")
	dashRoot := filepath.Join(tmp, "dashboard")
	appRoot := filepath.Join(tmp, "app")
	for _, d := range []string{filepath.Join(stateDir, "policy-sources"), webRoot, dashRoot, appRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = policy.AtomicWriteJSON(filepath.Join(stateDir, "policy-sources", "base-v2.json"), offlineBase)
	_ = os.WriteFile(filepath.Join(webRoot, "desktop.html"), []byte("<html>netfleet</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(dashRoot, "index.html"), []byte("<html>zashboard</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "dashboard-meta.json"), []byte(`{"version":"v3.27.0"}`), 0o644)
	_ = os.WriteFile(filepath.Join(appRoot, "build.json"), []byte(`{"package_version":"0.9.51","package_release":"1","channel":"local","source_commit":"0123456789abcdef0123456789abcdef01234567"}`), 0o644)

	// Start a dummy backend proxy target and local subscription server.
	dummyProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer dummyProxy.Close()
	proxyPort := dummyProxy.Listener.Addr().(*net.TCPAddr).Port

	subYAML := fmt.Sprintf("proxies:\n  - name: 香港 01\n    type: http\n    server: 127.0.0.1\n    port: %d\n  - name: 日本 01\n    type: http\n    server: 127.0.0.1\n    port: %d\n", proxyPort, proxyPort)
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("subscription-userinfo", "upload=100; download=200; total=1000; expire=1900000000")
		_, _ = w.Write([]byte(subYAML))
	}))
	defer subSrv.Close()

	sockPath := filepath.Join(tmp, "owner.sock")
	var readyBuf bytes.Buffer
	app, err := NewDesktopApp(DesktopOptions{
		Version:          "0.9.51",
		StateDir:         stateDir,
		CorePath:         mihomoPath,
		HelperPath:       filepath.Join(tmp, "missing-helper"),
		WebRoot:          webRoot,
		DashboardRoot:    dashRoot,
		AppRoot:          appRoot,
		SocketPath:       sockPath,
		HelperSocket:     filepath.Join(tmp, "no-helper.sock"),
		HelperJournal:    filepath.Join(tmp, "no-journal"),
		DisablePrivilege: true,
		ReadyOut:         &readyBuf,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() { serveErr <- app.Serve(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && app.Origin() == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if app.Origin() == "" {
		t.Fatalf("desktop app did not bind HTTP origin; buf=%s", readyBuf.String())
	}

	call := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, app.Origin()+path, &buf)
		req.Header.Set("Authorization", "Bearer "+app.Token())
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", app.Origin())
		}
		resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1) GET /api/state initial projection validates macos shape & components (netfleetd + mihomo).
	code, stResp := call(http.MethodGet, "/api/state", nil)
	if code != 200 || !boolVal(stResp["ok"]) {
		t.Fatalf("initial /api/state failed: code=%d resp=%+v", code, stResp)
	}
	snap := stResp["result"].(map[string]any)
	rt := snap["runtime"].(map[string]any)
	if rt["platform"] != "macos" || rt["mode"] != "direct" {
		t.Fatalf("unexpected runtime: %+v", rt)
	}
	comps := snap["core"].(map[string]any)["components"].([]any)
	if len(comps) != 2 || comps[0].(map[string]any)["id"] != "netfleetd" || comps[1].(map[string]any)["id"] != "mihomo" {
		t.Fatalf("expected netfleetd + mihomo components, got %+v", comps)
	}

	// 2) Add subscription -> auto-discover v3 policy -> compile.
	code, prepResp := call(http.MethodPost, "/api/action", map[string]any{
		"action": "subscription-prepare",
		"id":     "airport_a",
		"subscription": map[string]any{
			"name": "Airport A",
			"url":  subSrv.URL,
		},
	})
	if code != 200 || !boolVal(prepResp["ok"]) {
		t.Fatalf("subscription-prepare failed: %+v", prepResp)
	}

	// 3) Enable NetFleet -> starts real Mihomo.
	code, enResp := call(http.MethodPost, "/api/action", map[string]any{"action": "enable"})
	if code != 200 || !boolVal(enResp["ok"]) {
		t.Fatalf("enable failed: code=%d resp=%+v", code, enResp)
	}

	// 4) Select region + select auto while active.
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "select-region", "egress": "overseas", "region": "japan"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("select-region failed: %+v", r)
	}
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "select-auto", "egress": "overseas"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("select-auto failed: %+v", r)
	}

	// 5) Hot-reload config-apply while active (zero downtime, zero disable).
	_, stAfter := call(http.MethodGet, "/api/state", nil)
	rev := stAfter["result"].(map[string]any)["config"].(map[string]any)["revision"].(string)
	pidBefore := stAfter["result"].(map[string]any)["runtime"].(map[string]any)["pid"]
	code, applyResp := call(http.MethodPost, "/api/action", map[string]any{
		"action": "config-apply",
		"request": map[string]any{
			"revision": rev,
			"safety":   map[string]any{"region_switch_margin_ms": 210},
		},
	})
	if code != 200 || !boolVal(applyResp["ok"]) {
		t.Fatalf("live config-apply failed: code=%d resp=%+v", code, applyResp)
	}
	_, stHot := call(http.MethodGet, "/api/state", nil)
	pidAfter := stHot["result"].(map[string]any)["runtime"].(map[string]any)["pid"]
	if fmt.Sprint(pidBefore) != fmt.Sprint(pidAfter) {
		t.Fatalf("hot-reload restarted Mihomo PID %v -> %v", pidBefore, pidAfter)
	}

	// 6) Verify /api/action connections + dashboard-open + backup-export + unix /miniapp/status.
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "connections"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("connections failed: %+v", r)
	}
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "dashboard-open"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("dashboard-open failed: %+v", r)
	}
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "backup-export"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("backup-export failed: %+v", r)
	}
	unixCli := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
	}}}
	mresp, err := unixCli.Get("http://unix/miniapp/status")
	if err != nil {
		t.Fatal(err)
	}
	var mjson map[string]any
	_ = json.NewDecoder(mresp.Body).Decode(&mjson)
	mresp.Body.Close()
	if mjson["schema"] != "opl-netfleet-miniapp-status.v1" || mjson["mode"] != "netfleet" || !boolVal(mjson["running"]) {
		t.Fatalf("unexpected /miniapp/status: %+v", mjson)
	}

	// 7) Graceful shutdown stops Mihomo cleanly and exits Serve loop.
	if code, r := call(http.MethodPost, "/api/action", map[string]any{"action": "shutdown"}); code != 200 || !boolVal(r["ok"]) {
		t.Fatalf("shutdown failed: %+v", r)
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not exit after shutdown")
	}
}
