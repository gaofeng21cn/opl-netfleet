package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

var validProfileIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}\.(?:json|yaml|yml)$`)

func (d *Daemon) maintenanceGet(ctx context.Context) map[string]any {
	backend := d.plat.BackendKind()
	supported := backend == "native-mihomo"
	activeRef := d.activeProfileRef(ctx)
	profDir := d.plat.ProfilesDir()
	entries, _ := os.ReadDir(profDir)
	profiles := make([]map[string]any, 0, len(entries))
	h := sha256.New()
	_, _ = h.Write([]byte(activeRef))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !validProfileIDRe.MatchString(name) {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		ref := "file:" + name
		referenced := ref == activeRef
		editable := name != "OPL-NetFleet.json" && !referenced
		modAt := info.ModTime().Unix()
		profiles = append(profiles, map[string]any{
			"id":          name,
			"size_bytes":  info.Size(),
			"modified_at": modAt,
			"referenced":  referenced,
			"editable":    editable,
		})
		fmt.Fprintf(h, "|%s:%d:%d:%v", name, info.Size(), modAt, referenced)
	}
	sort.Slice(profiles, func(i, j int) bool {
		return fmt.Sprint(profiles[i]["id"]) < fmt.Sprint(profiles[j]["id"])
	})
	gw := d.plat.Gateway.Status(ctx)
	coreRunning := boolVal(gw["core_running"])
	actions := []string{}
	if supported && coreRunning {
		actions = []string{"reload", "restart"}
	} else if supported {
		actions = []string{"restart"}
	}
	return map[string]any{
		"supported": supported,
		"backend":   backend,
		"revision":  hex.EncodeToString(h.Sum(nil)[:16]),
		"profiles":  profiles,
		"core": map[string]any{
			"running": coreRunning,
			"actions": actions,
		},
	}
}

func (d *Daemon) profileGet(ctx context.Context, id string) (map[string]any, error) {
	if !validProfileIDRe.MatchString(id) {
		return nil, errors.New("invalid_profile_id")
	}
	path := filepath.Join(d.plat.ProfilesDir(), id)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	activeRef := d.activeProfileRef(ctx)
	editable := id != "OPL-NetFleet.json" && ("file:"+id) != activeRef
	return map[string]any{
		"revision": d.maintenanceGet(ctx)["revision"],
		"profile": map[string]any{
			"id":       id,
			"content":  string(raw),
			"editable": editable,
		},
	}, nil
}

func (d *Daemon) profileSave(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Revision string `json:"revision"`
		ID       string `json:"id"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if !validProfileIDRe.MatchString(req.ID) || req.ID == "OPL-NetFleet.json" {
		return nil, errors.New("invalid_profile_id")
	}
	if len(req.Content) > 8*1024*1024 {
		return nil, errors.New("profile_too_large")
	}
	if ("file:" + req.ID) == d.activeProfileRef(ctx) {
		return nil, errors.New("profile_is_referenced")
	}
	if curRev, _ := d.maintenanceGet(ctx)["revision"].(string); req.Revision != "" && req.Revision != curRev {
		return nil, errors.New("maintenance_revision_changed")
	}
	if _, err := ParseYAMLOrJSON([]byte(req.Content)); err != nil {
		return nil, fmt.Errorf("profile_validation_failed: %w", err)
	}
	profDir := d.plat.ProfilesDir()
	_ = ensurePrivateDir(profDir)
	tmp, err := os.CreateTemp(d.plat.Gateway.cfg.RunDir, "profile-check-*")
	if err != nil {
		tmp, err = os.CreateTemp(profDir, ".profile-check-*")
		if err != nil {
			return nil, err
		}
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	if err := atomicWriteFile(tmpPath, []byte(req.Content), 0o600); err != nil {
		return nil, err
	}
	if mihomoBin := d.plat.Gateway.cfg.MihomoBin; mihomoBin != "" {
		if _, err := os.Stat(mihomoBin); err == nil {
			if out, verr := d.plat.Runner.Run(ctx, mihomoBin, "-t", "-d", d.plat.Gateway.cfg.RunDir, "-f", tmpPath); verr != nil {
				return nil, fmt.Errorf("profile_validation_failed: %s", strings.TrimSpace(string(out)))
			}
		}
	}
	dst := filepath.Join(profDir, req.ID)
	if err := atomicWriteFile(dst, []byte(req.Content), 0o600); err != nil {
		return nil, err
	}
	return map[string]any{"saved": true, "id": req.ID}, nil
}

func (d *Daemon) profileDelete(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Revision string `json:"revision"`
		ID       string `json:"id"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if !validProfileIDRe.MatchString(req.ID) || req.ID == "OPL-NetFleet.json" {
		return nil, errors.New("invalid_profile_id")
	}
	if ("file:" + req.ID) == d.activeProfileRef(ctx) {
		return nil, errors.New("profile_referenced")
	}
	if curRev, _ := d.maintenanceGet(ctx)["revision"].(string); req.Revision != "" && req.Revision != curRev {
		return nil, errors.New("maintenance_revision_changed")
	}
	if err := os.Remove(filepath.Join(d.plat.ProfilesDir(), req.ID)); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true, "id": req.ID}, nil
}

func (d *Daemon) backupExport(_ context.Context) (map[string]any, error) {
	polRaw, err := os.ReadFile(filepath.Join(d.opts.StateDir, "policy.json"))
	if err != nil {
		return nil, err
	}
	var polJSON any
	if err := json.Unmarshal(polRaw, &polJSON); err != nil {
		return nil, err
	}
	backup := map[string]any{
		"schema":        "opl-netfleet-backup.v1",
		"exported_at":   time.Now().Unix(),
		"policy":        polJSON,
		"subscriptions": d.subs.List(),
	}
	return map[string]any{"backup": backup}, nil
}

func (d *Daemon) backupRestore(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Revision string `json:"revision"`
		Confirm  bool   `json:"confirm"`
		Backup   struct {
			Schema        string                 `json:"schema"`
			Policy        json.RawMessage        `json:"policy"`
			Subscriptions []subscriptions.Source `json:"subscriptions"`
		} `json:"backup"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("backup_invalid")
	}
	if !req.Confirm {
		return nil, errors.New("backup_confirmation_required")
	}
	if req.Backup.Schema != "opl-netfleet-backup.v1" || len(req.Backup.Policy) == 0 {
		return nil, errors.New("backup_invalid")
	}
	var nextPol policy.PolicyDocumentV3
	if err := json.Unmarshal(req.Backup.Policy, &nextPol); err != nil {
		return nil, errors.New("backup_invalid")
	}
	var svcs []policy.Service
	if d.base != nil {
		svcs = d.base.Services
	}
	if err := nextPol.ValidateWithServices(svcs); err != nil {
		return nil, fmt.Errorf("backup_invalid: %w", err)
	}

	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	prevPol, _, prevErr := d.store.Read()
	nextRev, err := d.store.Write(nextPol, "")
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	for _, s := range req.Backup.Subscriptions {
		s.CachePath = filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		populateSubscriptionStats(&s, s.CachePath)
		_ = d.subs.Upsert(s)
	}
	d.apiSrv.SetPolicyState(nextPol, nextRev)
	d.mu.Unlock()
	if d.isRuntimeActive(ctx) {
		if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), nextPol, true); err != nil {
			d.mu.Lock()
			if prevErr == nil {
				if rRev, werr := d.store.Write(prevPol, ""); werr == nil {
					d.apiSrv.SetPolicyState(prevPol, rRev)
				}
			}
			d.mu.Unlock()
			return nil, err
		}
	}
	d.apiSrv.EmitEvent("backup.restored", "已从备份恢复 NetFleet 策略与订阅", nil)
	return map[string]any{"restored": true, "revision": nextRev}, nil
}

func (d *Daemon) coreAction(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	if d.plat.BackendKind() != "native-mihomo" {
		return nil, errors.New("native_backend_required")
	}
	var req struct {
		Revision string `json:"revision"`
		Action   string `json:"action"`
		Confirm  bool   `json:"confirm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || !req.Confirm {
		return nil, errors.New("invalid_request")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch req.Action {
	case "reload":
		cli, err := d.plat.ControllerClient(ctx)
		if err != nil {
			return nil, err
		}
		if err := cli.PutConfig(ctx, d.plat.EffectiveConfigPath()); err != nil {
			return nil, err
		}
		d.apiSrv.EmitEvent("core.reloaded", "Mihomo 配置已重载", nil)
	case "restart":
		if _, err := d.plat.Runner.Run(ctx, "/etc/init.d/"+d.plat.Gateway.cfg.ServiceName, "restart"); err != nil {
			return nil, err
		}
		if err := d.waitCoreReady(ctx); err != nil {
			return nil, err
		}
		mclient, _ := d.plat.ControllerClient(ctx)
		if mclient != nil {
			d.rec.SetClient(mclient)
			d.apiSrv.SetMihomoClient(mclient)
		}
		d.apiSrv.EmitEvent("core.restarted", "Mihomo 核心已重启", nil)
	default:
		return nil, errors.New("unknown_action")
	}
	return map[string]any{"ok": true, "action": req.Action}, nil
}

func (d *Daemon) waitCoreReady(ctx context.Context) error {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ok, _ := d.plat.Ready(ctx); ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return errors.New("core_ready_timeout")
}

func (d *Daemon) diagnosticsGet(ctx context.Context) map[string]any {
	lines := d.readCoreLogLines(ctx, 80)
	return map[string]any{
		"lines":      lines,
		"warnings":   d.readSystemWarnings(ctx),
		"persistent": false,
		"status":     d.statusPayload(ctx),
		"gateway":    d.plat.Gateway.Status(ctx),
		"backend":    d.plat.BackendKind(),
	}
}

// DiagnosticWarning represents a read-only system environment warning surfaced in diagnostics.
type DiagnosticWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Hint     string `json:"hint"`
}

var fw4DenyDirectiveRe = regexp.MustCompile(`(?i)\b(?:handle_reject|reject|drop)\b`)

func (d *Daemon) readSystemWarnings(ctx context.Context) []DiagnosticWarning {
	warnings := []DiagnosticWarning{}
	if w := d.detectTailscaleFW4Warning(ctx); w != nil {
		warnings = append(warnings, *w)
	}
	return warnings
}

func (d *Daemon) detectTailscaleFW4Warning(ctx context.Context) *DiagnosticWarning {
	if d == nil || d.plat == nil || d.plat.Runner == nil {
		return nil
	}
	ipBin, nftBin := "ip", "nft"
	if d.plat.Gateway != nil {
		if d.plat.Gateway.cfg.IPBin != "" {
			ipBin = d.plat.Gateway.cfg.IPBin
		}
		if d.plat.Gateway.cfg.NftBin != "" {
			nftBin = d.plat.Gateway.cfg.NftBin
		}
	}

	linkOut, err := d.plat.Runner.Run(ctx, ipBin, "-o", "link", "show")
	if err != nil {
		return nil
	}
	ifaces := activeTailscaleInterfaces(string(linkOut))
	if len(ifaces) == 0 {
		return nil
	}

	inputOut, err := d.plat.Runner.Run(ctx, nftBin, "list", "chain", "inet", "fw4", "input")
	if err != nil {
		return nil
	}
	inputText := string(inputOut)
	var missingInput []string
	for _, iface := range ifaces {
		if !fw4ChainAllowsInterface(inputText, iface) {
			missingInput = append(missingInput, iface)
		}
	}
	if len(missingInput) == 0 {
		return nil
	}

	forwardMissing := false
	if fwdOut, fwdErr := d.plat.Runner.Run(ctx, nftBin, "list", "chain", "inet", "fw4", "forward"); fwdErr == nil {
		fwdText := string(fwdOut)
		for _, iface := range missingInput {
			if !fw4ChainAllowsInterface(fwdText, iface) {
				forwardMissing = true
				break
			}
		}
	}

	ifaceList := strings.Join(missingInput, "、")
	detail := fmt.Sprintf(
		"检测到接口 %s 已启用，但 OpenWrt fw4 的 input 链未配置对应区域或放行规则。经 Tailscale 访问路由器管理面会被系统防火墙拒绝（NetFleet 仅负责代理旁路，不修改 /etc/config/firewall）。",
		ifaceList,
	)
	if forwardMissing {
		detail = fmt.Sprintf(
			"检测到接口 %s 已启用，但 OpenWrt fw4 的 input 与 forward 链均未配置对应区域或放行规则。经 Tailscale 访问路由器或宣告子网会被系统防火墙拒绝（NetFleet 仅负责代理旁路，不修改 /etc/config/firewall）。",
			ifaceList,
		)
	}

	return &DiagnosticWarning{
		Code:     "tailscale_fw4_zone_missing",
		Severity: "warning",
		Title:    "Tailscale 接口缺少 OpenWrt 防火墙放行规则",
		Detail:   detail,
		Hint:     "请在 OpenWrt /etc/config/firewall 中新增独立 tailscale 区域（绑定 device 'tailscale0'、input/output='ACCEPT'、forward='REJECT'）及 tailscale ↔ lan 双向转发，不启用 masq，经 fw4 check 校验后执行 /etc/init.d/firewall reload。",
	}
}

func activeTailscaleInterfaces(linkOutput string) []string {
	seen := make(map[string]struct{})
	for _, line := range strings.Split(linkOutput, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		iface := strings.TrimSpace(parts[1])
		if idx := strings.IndexByte(iface, '@'); idx >= 0 {
			iface = iface[:idx]
		}
		if !strings.HasPrefix(iface, "tailscale") {
			continue
		}
		rest := parts[2]
		start := strings.IndexByte(rest, '<')
		if start < 0 {
			continue
		}
		endRel := strings.IndexByte(rest[start+1:], '>')
		if endRel < 0 {
			continue
		}
		flags := strings.Split(rest[start+1:start+1+endRel], ",")
		for _, flag := range flags {
			if strings.TrimSpace(flag) == "UP" {
				seen[iface] = struct{}{}
				break
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for iface := range seen {
		out = append(out, iface)
	}
	sort.Strings(out)
	return out
}

func fw4ChainAllowsInterface(chainText, iface string) bool {
	if strings.Contains(chainText, `"`+iface+`"`) ||
		strings.Contains(chainText, `"`+iface+`*"`) ||
		strings.Contains(chainText, `"tailscale*"`) {
		return true
	}
	if strings.Contains(chainText, "policy accept;") && !fw4DenyDirectiveRe.MatchString(chainText) {
		return true
	}
	return false
}

func (d *Daemon) readCoreLogLines(ctx context.Context, limit int) []string {
	if limit <= 0 {
		limit = 80
	}
	out, err := d.plat.Runner.Run(ctx, "logread", "-l", fmt.Sprintf("%d", limit), "-e", "mihomo|netfleet")
	if err == nil && len(out) > 0 {
		lines := []string{}
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if s := strings.TrimSpace(ln); s != "" {
				lines = append(lines, s)
			}
		}
		return lines
	}
	// Fallback: inspect Mihomo controller debug/info status if logread is absent in test containers.
	if mclient, cerr := d.plat.ControllerClient(ctx); cerr == nil && mclient != nil {
		if _, verr := mclient.Do(ctx, http.MethodGet, "/version", nil); verr == nil {
			return []string{"Mihomo 控制器在线；当前环境未捕获 syslog 文本日志。"}
		}
	}
	return []string{}
}
