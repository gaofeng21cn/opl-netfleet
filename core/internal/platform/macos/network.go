package macos

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultHelperPath         = "/Library/PrivilegedHelperTools/org.opl.netfleet.network"
	DefaultPrivilegedCorePath = "/Library/Application Support/OPL NetFleet/Privileged/mihomo"
	DefaultHelperSocket       = "/var/run/opl-netfleet-network/control.sock"
	DefaultHelperJournal      = "/var/run/opl-netfleet-network/recovery-required"
)

type Ports struct {
	Mixed      int `json:"mixed"`
	Controller int `json:"controller"`
	DNS        int `json:"dns"`
}

// NetworkOwner owns macOS system-proxy / TUN attachment via the root NetworkHelper daemon.
type NetworkOwner struct {
	StateDir           string
	CorePath           string
	HelperPath         string
	PrivilegedHelper   string
	PrivilegedCorePath string
	InstallScript      string
	SocketPath         string
	JournalPath        string
	Ports              Ports
	OwnerPID           int
	DisablePrivilege   bool
}

func (n *NetworkOwner) helperTarget() string {
	if n.PrivilegedHelper != "" {
		return n.PrivilegedHelper
	}
	return DefaultHelperPath
}

func (n *NetworkOwner) coreTarget() string {
	if n.PrivilegedCorePath != "" {
		return n.PrivilegedCorePath
	}
	return DefaultPrivilegedCorePath
}

func (n *NetworkOwner) socketPath() string {
	if n.SocketPath != "" {
		return n.SocketPath
	}
	return DefaultHelperSocket
}

func (n *NetworkOwner) journalPath() string {
	if n.JournalPath != "" {
		return n.JournalPath
	}
	return DefaultHelperJournal
}

func (n *NetworkOwner) command(ctx context.Context, msg map[string]any, timeout time.Duration) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "unix", n.socketPath())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if _, err := conn.Write(raw); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(line, &out); err != nil {
		return nil, errors.New("network helper returned invalid JSON")
	}
	return out, nil
}

func (n *NetworkOwner) Status(ctx context.Context) map[string]any {
	helperState := "needs-install"
	if info, err := os.Stat(n.helperTarget()); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o022 == 0 {
		helperState = "installed"
	}
	if res, err := n.command(ctx, map[string]any{"action": "status", "ownerPid": n.OwnerPID}, 3*time.Second); err == nil {
		ownerMatch := intFromAny(res["ownerPid"]) == n.OwnerPID
		running, _ := res["running"].(bool)
		phase, _ := res["phase"].(string)
		recovery, _ := res["recoveryRequired"].(bool)
		res["helper"] = "installed"
		res["owned"] = ownerMatch
		res["authorized"] = ownerMatch
		res["ready"] = ownerMatch && running && phase == "active"
		res["clean"] = !running && !recovery
		return res
	}
	_, jerr := os.Stat(n.journalPath())
	recoveryRequired := jerr == nil
	return map[string]any{
		"mode":             "explicit",
		"running":          false,
		"helper":           helperState,
		"recoveryRequired": recoveryRequired,
		"ready":            false,
		"clean":            !recoveryRequired,
		"authorized":       false,
		"owned":            false,
	}
}

func (n *NetworkOwner) Install(ctx context.Context, authorize bool) (map[string]any, error) {
	if !authorize {
		return map[string]any{"ok": false, "status": "not-authorized"}, errors.New("not-authorized")
	}
	if _, err := os.Stat(n.HelperPath); err != nil {
		return map[string]any{"ok": false, "status": "build-required"}, errors.New("build-required")
	}
	if _, err := os.Stat(n.CorePath); err != nil {
		return map[string]any{"ok": false, "status": "build-required"}, errors.New("build-required")
	}
	if _, err := os.Stat(n.InstallScript); err != nil {
		return map[string]any{"ok": false, "status": "build-required"}, errors.New("build-required")
	}
	if n.DisablePrivilege {
		return map[string]any{"ok": false, "status": "not-authorized"}, errors.New("not-authorized")
	}
	shell := fmt.Sprintf("/bin/sh %s %s %s", shellQuote(n.InstallScript), shellQuote(n.HelperPath), shellQuote(n.CorePath))
	if err := runAdminShell(ctx, shell); err != nil {
		return map[string]any{"ok": false, "status": "not-authorized", "error": err.Error()}, errors.New("not-authorized")
	}
	st := n.Status(ctx)
	ok := st["helper"] == "installed"
	return map[string]any{"ok": ok, "status": st["helper"]}, nil
}

func (n *NetworkOwner) Attach(ctx context.Context, mode string, corePID int, configPath string, authorize bool) (map[string]any, error) {
	if mode != "explicit" && mode != "system" && mode != "tun" {
		return nil, errors.New("invalid_network_mode")
	}
	before := n.Status(ctx)
	if mode == "explicit" {
		if boolVal(before["owned"]) || boolVal(before["running"]) || boolVal(before["recoveryRequired"]) {
			return n.Detach(ctx, true)
		}
		return map[string]any{"ok": true, "mode": mode, "running": false, "ready": true}, nil
	}
	if boolVal(before["running"]) {
		if boolVal(before["owned"]) && before["mode"] == mode {
			before["ok"] = true
			return before, nil
		}
		return map[string]any{"ok": false, "status": "owner-conflict", "mode": before["mode"]}, errors.New("owner-conflict")
	}
	if before["helper"] != "installed" {
		return map[string]any{"ok": false, "status": before["helper"]}, fmt.Errorf("%v", before["helper"])
	}
	if boolVal(before["owned"]) && before["mode"] == mode {
		msg := map[string]any{"action": "attach", "ownerPid": n.OwnerPID}
		if corePID > 0 {
			msg["corePid"] = corePID
		}
		if configPath != "" {
			msg["configPath"] = configPath
		}
		res, err := n.command(ctx, msg, 60*time.Second)
		if err != nil {
			return map[string]any{"ok": false, "status": "attach-failed", "error": err.Error()}, err
		}
		res["ready"] = boolVal(res["ok"]) && res["phase"] == "active"
		return res, nil
	}
	if boolVal(before["owned"]) {
		return map[string]any{"ok": false, "status": "owner-conflict"}, errors.New("owner-conflict")
	}
	if !authorize || n.DisablePrivilege {
		return map[string]any{"ok": false, "status": "not-authorized"}, errors.New("not-authorized")
	}
	if n.Ports.Mixed < 1024 || n.Ports.Mixed > 65535 {
		return nil, errors.New("invalid mixed proxy port")
	}
	args := []string{n.helperTarget(), "attach", mode, fmt.Sprint(n.OwnerPID), fmt.Sprint(n.Ports.Mixed)}
	if mode == "system" {
		if corePID <= 1 {
			return nil, errors.New("system proxy requires a running owned core")
		}
		args = append(args, fmt.Sprint(corePID), n.StateDir)
	} else {
		if !filepath.IsAbs(configPath) {
			return nil, errors.New("TUN requires an absolute validated config path")
		}
		args = append(args, configPath, n.StateDir)
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	shell := strings.Join(quoted, " ") + " >/dev/null 2>&1 < /dev/null &"
	if err := runAdminShell(ctx, shell); err != nil {
		return map[string]any{"ok": false, "status": "not-authorized", "error": err.Error()}, errors.New("not-authorized")
	}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		cur := n.Status(ctx)
		if boolVal(cur["owned"]) && boolVal(cur["running"]) {
			cur["ok"] = true
			cur["ready"] = cur["phase"] == "active"
			return cur, nil
		}
		if boolVal(cur["owned"]) && cur["error"] != nil {
			cur["ok"] = false
			cur["status"] = "attach-failed"
			return cur, fmt.Errorf("%v", cur["error"])
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return map[string]any{"ok": false, "status": "attach-failed"}, errors.New("privileged helper did not establish a network session")
}

func (n *NetworkOwner) Detach(ctx context.Context, closeSession bool) (map[string]any, error) {
	cur := n.Status(ctx)
	if !boolVal(cur["owned"]) && !boolVal(cur["running"]) {
		rec := boolVal(cur["recoveryRequired"])
		st := "detached"
		if rec {
			st = "recovery-required"
		}
		return map[string]any{"ok": !rec, "mode": "explicit", "status": st}, nil
	}
	if !boolVal(cur["owned"]) {
		return map[string]any{"ok": false, "status": "owner-conflict"}, errors.New("owner-conflict")
	}
	res, err := n.command(ctx, map[string]any{
		"action":   "detach",
		"ownerPid": n.OwnerPID,
		"close":    closeSession,
	}, 8*time.Second)
	if err != nil {
		return map[string]any{"ok": false, "status": "recovery-required", "error": err.Error()}, err
	}
	if boolVal(res["ok"]) {
		res["mode"] = "explicit"
	} else {
		res["mode"] = cur["mode"]
	}
	return res, nil
}

// ComponentsSync compares bundled vs privileged binary digests without triggering elevation.
func (n *NetworkOwner) ComponentsSync() map[string]any {
	helperSt := compareDigest(n.HelperPath, n.helperTarget())
	coreSt := compareDigest(n.CorePath, n.coreTarget())
	overall := "match"
	if helperSt == "missing" || coreSt == "missing" {
		overall = "missing"
	} else if helperSt == "outdated" || coreSt == "outdated" {
		overall = "outdated"
	} else if helperSt == "unbundled" || coreSt == "unbundled" {
		overall = "unbundled"
	}
	return map[string]any{"state": overall, "helper": helperSt, "core": coreSt}
}

func compareDigest(bundled, installed string) string {
	b, err := os.ReadFile(bundled)
	if err != nil {
		return "unbundled"
	}
	i, err := os.ReadFile(installed)
	if err != nil {
		return "missing"
	}
	hb := sha256.Sum256(b)
	hi := sha256.Sum256(i)
	if hex.EncodeToString(hb[:]) == hex.EncodeToString(hi[:]) {
		return "match"
	}
	return "outdated"
}

func runAdminShell(ctx context.Context, shellCmd string) error {
	payload, _ := json.Marshal(shellCmd)
	c, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "/usr/bin/osascript", "-e", "do shell script "+string(payload)+" with administrator privileges")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case int64:
		return int(x)
	}
	return 0
}
