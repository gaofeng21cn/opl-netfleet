package dataplane

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/appletunnel"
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
