package openwrt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSiteSyncEnrollSyncPullAndBuildHeartbeat(t *testing.T) {
	stateRoot := t.TempDir()
	ssDir := filepath.Join(stateRoot, "site-sync")
	_ = os.MkdirAll(ssDir, 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "policy-sources"), 0o700)
	_ = os.MkdirAll(filepath.Join(stateRoot, "native", "subscriptions"), 0o700)
	_ = os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600)
	_ = os.WriteFile(filepath.Join(ssDir, "device-id"), []byte("dev-0123456789abcdef01234567\n"), 0o600)
	_ = os.WriteFile(filepath.Join(ssDir, "applied.json"), []byte(`{"origin":"http://127.0.0.1","site_id":"home","revision":1}`), 0o600)

	repoBase, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(stateRoot, "policy-sources", "base-v2.json"), repoBase, 0o600)
	repoPol, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "openwrt/files/etc/opl-netfleet/policy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(stateRoot, "policy.json"), repoPol, 0o600)

	var gotHeartbeat atomic.Int32
	var pulledSubs atomic.Int32
	var receipted atomic.Int32
	var lastHB []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent/enroll":
			_, _ = w.Write([]byte(`{"ok":true,"site_id":"home","name":"Home Router","revision":2,"device_token":"tok-abc"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent/heartbeat":
			if r.Header.Get("Authorization") != "Bearer tok-abc" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			n := gotHeartbeat.Add(1)
			buf := make([]byte, r.ContentLength)
			_, _ = r.Body.Read(buf)
			lastHB = buf
			if n == 1 {
				_, _ = w.Write([]byte(`{"ok":true,"desired_revision":2,"config_revision":0,"poll_interval_seconds":5,"pending_commands":[{"id":"cmd-123456","kind":"refresh_subscriptions"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"ok":true,"desired_revision":2,"config_revision":0,"poll_interval_seconds":60,"pending_commands":[]}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agent/subscriptions":
			pulledSubs.Add(1)
			_, _ = w.Write([]byte(`{"revision":2,"authoritative":true,"subscriptions":[{"id":"p1","name":"Airport","alias":"Account 1","url":"https://example.invalid/sub","user_agent":"clash.meta","role":"primary"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent/command-receipt":
			receipted.Add(1)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.NativeRoot = filepath.Join(stateRoot, "native")
	gwCfg.RunDir = filepath.Join(stateRoot, "native", "run")
	gwCfg.StateDir = filepath.Join(stateRoot, "native", "state")
	gwCfg.Runner = &fakeRunner{}
	d, err := NewDaemon(DaemonOptions{
		StateDir:   stateRoot,
		SocketPath: filepath.Join(t.TempDir(), "sock"),
		GatewayCfg: &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.rec.Close()

	st := d.cloudStatus(context.Background())
	if st["needs_reenroll"] != true || st["site_id"] != "home" {
		t.Fatalf("expected existing applied.json detected as needs_reenroll, got %+v", st)
	}

	enrollReq, _ := json.Marshal(map[string]any{"origin": srv.URL, "grant_token": "grant-123", "site_id": "home"})
	if _, err := d.cloudEnroll(context.Background(), enrollReq); err != nil {
		t.Fatalf("cloudEnroll failed: %v", err)
	}
	syncRes, err := d.cloudSync(context.Background())
	if err != nil {
		t.Fatalf("cloudSync failed: %v", err)
	}
	if syncRes["connected"] != true || syncRes["applied_revision"] != 2 {
		t.Fatalf("unexpected sync status: %+v", syncRes)
	}
	if gotHeartbeat.Load() < 1 || pulledSubs.Load() != 1 || receipted.Load() != 1 || len(lastHB) == 0 {
		t.Fatalf("expected heartbeat/pull/receipt sequence, hb=%d subs=%d rcpt=%d", gotHeartbeat.Load(), pulledSubs.Load(), receipted.Load())
	}
	_ = time.Now()
}
