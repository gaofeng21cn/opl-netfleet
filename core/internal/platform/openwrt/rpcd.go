package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const DefaultDaemonSocket = "/var/run/opl-netfleet/netfleetd.sock"

var rpcdSchema = map[string]any{
	"status":                map[string]any{},
	"events":                map[string]any{"include_logs": "Boolean"},
	"connections":           map[string]any{},
	"probe":                 map[string]any{},
	"service_probe":         map[string]any{"capability": "String", "service": "String"},
	"config_get":            map[string]any{},
	"config_validate":       map[string]any{"request": map[string]any{}},
	"config_save":           map[string]any{"request": map[string]any{}},
	"config_apply":          map[string]any{"request": map[string]any{}},
	"compile":               map[string]any{},
	"enable":                map[string]any{},
	"select_auto":           map[string]any{"capability": "String", "egress": "String"},
	"select_region":         map[string]any{"capability": "String", "egress": "String", "region": "String", "reconnect": "Boolean"},
	"refresh":               map[string]any{},
	"disable":               map[string]any{},
	"subscriptions_get":     map[string]any{},
	"subscriptions_set":     map[string]any{"request": map[string]any{}},
	"subscriptions_refresh": map[string]any{"id": "String"},
	"onboarding_get":        map[string]any{},
	"onboarding_apply":      map[string]any{"request": map[string]any{}},
	"native_setup_get":      map[string]any{},
	"native_setup_apply":    map[string]any{"request": map[string]any{}},
	"network_get":           map[string]any{},
	"network_validate":      map[string]any{"request": map[string]any{}},
	"network_apply":         map[string]any{"request": map[string]any{}},
	"maintenance_get":       map[string]any{},
	"diagnostics_get":       map[string]any{},
	"dashboard_get":         map[string]any{},
	"components_get":        map[string]any{},
	"operation_get":         map[string]any{},
}

func RPCDListJSON() []byte {
	b, _ := json.Marshal(rpcdSchema)
	return b
}

// RunRPCD executes one OpenWrt rpcd call against the live netfleetd daemon socket,
// falling back to offline status/config projection if netfleetd is stopped.
func RunRPCD(ctx context.Context, socketPath, stateDir, method string, stdin io.Reader) ([]byte, error) {
	if socketPath == "" {
		socketPath = DefaultDaemonSocket
	}
	if stateDir == "" {
		stateDir = "/etc/opl-netfleet"
	}
	if method == "list" {
		return RPCDListJSON(), nil
	}
	if _, ok := rpcdSchema[method]; !ok {
		return mustMarshal(map[string]any{"ok": false, "error": "unknown_method"}), nil
	}
	var payload json.RawMessage
	if stdin != nil {
		raw, err := io.ReadAll(io.LimitReader(stdin, 32<<20))
		if err == nil && len(bytes.TrimSpace(raw)) > 0 {
			payload = raw
		}
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}

	reqBody, _ := json.Marshal(map[string]any{"method": method, "params": payload})
	cli := UnixHTTPClient(socketPath, 240*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/openwrt/rpc", bytes.NewReader(reqBody))
	if err != nil {
		return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err == nil {
		defer resp.Body.Close()
		out, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if rerr == nil && len(out) > 0 {
			return out, nil
		}
	}

	// Safe offline readback when netfleetd daemon is stopped (e.g. during upgrade/pre-onboarding).
	if method == "status" || method == "config_get" || method == "onboarding_get" || method == "components_get" || method == "diagnostics_get" || method == "operation_get" {
		d, derr := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-off-%d.sock", os.Getpid()))})
		if derr == nil {
			defer d.rec.Close()
			res, dispErr := d.DispatchRPC(ctx, method, payload)
			if dispErr == nil {
				return mustMarshal(map[string]any{"ok": true, "result": res}), nil
			}
		}
	}
	return mustMarshal(map[string]any{"ok": false, "error": "daemon_unavailable"}), nil
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return append(b, '\n')
}
