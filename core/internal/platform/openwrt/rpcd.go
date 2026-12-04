package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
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
	"service_card_set":      map[string]any{"id": "String", "request": map[string]any{}},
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
	"profile_get":           map[string]any{"id": "String"},
	"profile_save":          map[string]any{"request": map[string]any{}},
	"profile_delete":        map[string]any{"request": map[string]any{}},
	"backup_export":         map[string]any{},
	"backup_restore":        map[string]any{"request": map[string]any{}},
	"core_action":           map[string]any{"request": map[string]any{}},
	"diagnostics_get":       map[string]any{},
	"dashboard_get":         map[string]any{},
	"components_get":        map[string]any{},
	"components_check":      map[string]any{},
	"components_update":     map[string]any{"component": "String", "version": "String"},
	"components_rollback":   map[string]any{},
	"components_policy_set": map[string]any{"request": map[string]any{}},
	"operation_get":         map[string]any{},
	"cloud_status":          map[string]any{},
	"cloud_get":             map[string]any{},
	"cloud_enroll":          map[string]any{"request": map[string]any{}},
	"cloud_bind":            map[string]any{"request": map[string]any{}},
	"cloud_sync":            map[string]any{},
	"cloud_adopt":           map[string]any{},
	"cloud_disconnect":      map[string]any{},
}

func RPCDListJSON() []byte {
	b, _ := json.Marshal(rpcdSchema)
	return b
}

func rpcClientTimeout(method string) time.Duration {
	switch method {
	case "status", "cloud_status", "cloud_get", "events", "connections",
		"diagnostics_get", "config_get", "subscriptions_get", "components_get",
		"operation_get", "network_get", "maintenance_get", "dashboard_get",
		"onboarding_get", "native_setup_get", "profile_get":
		return 15 * time.Second
	default:
		return 240 * time.Second
	}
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
	cli := UnixHTTPClient(socketPath, rpcClientTimeout(method))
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
	switch method {
	case "status", "config_get", "onboarding_get", "components_get", "diagnostics_get", "operation_get", "cloud_status", "cloud_get", "network_get", "maintenance_get", "dashboard_get", "subscriptions_get":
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

// RunAction executes deployment/lifecycle actions against a live netfleetd daemon
// when running or offline via direct state/policy evaluation during upgrades.
func RunAction(ctx context.Context, socketPath, stateDir, action string, args []string) ([]byte, int) {
	if socketPath == "" {
		socketPath = DefaultDaemonSocket
	}
	if stateDir == "" {
		stateDir = "/etc/opl-netfleet"
	}
	validatePolicy := func(policyPath string, migrate bool) (string, error) {
		bundlePath := filepath.Join(stateDir, "policy-sources", "base-v2.json")
		var basePtr *policy.BaseBundle
		if _, statErr := os.Stat(bundlePath); statErr == nil {
			b, berr := policy.LoadBaseV2(bundlePath)
			if berr != nil {
				return "", berr
			}
			basePtr = &b
		}
		var (
			p   policy.PolicyDocumentV3
			err error
		)
		if migrate {
			p, _, err = maybeMigratePolicy(policyPath, basePtr, policy.NewStore(policyPath))
		} else {
			p, err = policy.Load(policyPath)
		}
		if err != nil {
			return "", err
		}
		if basePtr != nil {
			if verr := p.ValidateWithServices(basePtr.Services); verr != nil {
				return "", verr
			}
		} else if verr := p.Validate(); verr != nil {
			return "", verr
		}
		rev, _ := p.Revision()
		return rev, nil
	}

	switch action {
	case "validate":
		rev, err := validatePolicy(filepath.Join(stateDir, "policy.json"), true)
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		return mustMarshal(map[string]any{"ok": true, "result": map[string]any{"valid": true, "revision": rev}}), 0
	case "validate-schema":
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return mustMarshal(map[string]any{"ok": false, "error": "policy_path_required"}), 1
		}
		rev, err := validatePolicy(args[0], false)
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		return mustMarshal(map[string]any{"ok": true, "result": map[string]any{"valid": true, "revision": rev}}), 0
	case "prepare-recovery":
		p, err := policy.Load(filepath.Join(stateDir, "policy.json"))
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		ref := strings.TrimSpace(p.RecoveryProfile.Ref)
		if ref == "" {
			return mustMarshal(map[string]any{"ok": false, "error": "recovery_profile_missing"}), 1
		}
		if len(args) >= 2 && args[1] == "restart" {
			gw := NewGateway(GatewayConfig{StateRoot: stateDir})
			if gw.backendKind() == "nikki-mihomo" {
				if info, serr := os.Stat("/etc/init.d/nikki"); serr == nil && info.Mode().Perm()&0o111 != 0 {
					if rerr := exec.CommandContext(ctx, "/etc/init.d/nikki", "restart").Run(); rerr != nil {
						return mustMarshal(map[string]any{"ok": false, "error": rerr.Error()}), 1
					}
				}
			}
		}
		return mustMarshal(map[string]any{"ok": true, "result": map[string]any{"recovery_profile": ref}}), 0
	case "status", "probe", "compile", "enable", "disable":
		normalize := func(raw []byte) ([]byte, int) {
			var parsed map[string]any
			if uerr := json.Unmarshal(raw, &parsed); uerr != nil {
				return raw, 1
			}
			if okVal, _ := parsed["ok"].(bool); !okVal {
				return raw, 1
			}
			if action == "probe" {
				if res, ok := parsed["result"].(map[string]any); ok {
					reqOK, hasReq := res["required_ok"].(bool)
					resOK, hasOK := res["ok"].(bool)
					if (hasReq && !reqOK) || (hasOK && !resOK) {
						parsed["ok"] = false
						parsed["error"] = "protected_probe_failed"
						return mustMarshal(parsed), 1
					}
				}
			}
			return raw, 0
		}

		reqBody, _ := json.Marshal(map[string]any{"method": action, "params": json.RawMessage(`{}`)})
		cli := UnixHTTPClient(socketPath, rpcClientTimeout(action))
		if req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/openwrt/rpc", bytes.NewReader(reqBody)); rerr == nil {
			req.Header.Set("Content-Type", "application/json")
			if resp, derr := cli.Do(req); derr == nil {
				out, rerr2 := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
				resp.Body.Close()
				if rerr2 == nil && len(bytes.TrimSpace(out)) > 0 {
					var probe map[string]any
					if json.Unmarshal(out, &probe) == nil {
						return normalize(out)
					}
				}
			}
		}

		d, derr := NewDaemon(DaemonOptions{
			StateDir:   stateDir,
			SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-act-%d.sock", os.Getpid())),
		})
		if derr != nil {
			return mustMarshal(map[string]any{"ok": false, "error": derr.Error()}), 1
		}
		defer d.rec.Close()
		res, dispErr := d.DispatchRPC(ctx, action, json.RawMessage(`{}`))
		if dispErr != nil {
			return mustMarshal(map[string]any{"ok": false, "error": dispErr.Error()}), 1
		}
		return normalize(mustMarshal(map[string]any{"ok": true, "result": res}))
	default:
		return mustMarshal(map[string]any{"ok": false, "error": "unknown_action"}), 1
	}
}
