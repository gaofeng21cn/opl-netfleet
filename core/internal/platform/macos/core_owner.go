package macos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"gopkg.in/yaml.v3"
)

type CoreProcessRecord struct {
	CorePath   string `json:"corePath"`
	RuntimeDir string `json:"runtimeDir"`
	ConfigPath string `json:"configPath"`
	PID        int    `json:"pid"`
	UID        int    `json:"uid"`
	Start      string `json:"start"`
	Command    string `json:"command"`
}

// CoreOwner supervises the unprivileged macOS Mihomo core and projects platform settings.
type CoreOwner struct {
	mu          sync.Mutex
	StateDir    string
	LogDir      string
	RuntimeDir  string
	CorePath    string
	PanelRoot   string
	DashboardOK bool
	Network     *NetworkOwner
	GetState    func() DesktopState
	DisableCore bool
	HTTPClient  *http.Client
	cmd         *exec.Cmd
	corePID     int
	tunPID      int
	stopping    bool
	lastError   string
}

func NewCoreOwner(stateDir, corePath, panelRoot string, dashboardOK bool, netOwner *NetworkOwner, getState func() DesktopState) *CoreOwner {
	return &CoreOwner{
		StateDir:    stateDir,
		RuntimeDir:  filepath.Join(stateDir, "backend", "run"),
		CorePath:    corePath,
		PanelRoot:   panelRoot,
		DashboardOK: dashboardOK,
		Network:     netOwner,
		GetState:    getState,
		HTTPClient:  &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 2 * time.Second},
	}
}

func (c *CoreOwner) Controller(ctx context.Context, endpoint string) (map[string]any, error) {
	st := c.GetState()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", st.Ports.Controller, endpoint)
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if st.ControllerSecret != "" {
		req.Header.Set("Authorization", "Bearer "+st.ControllerSecret)
	}
	cli := c.HTTPClient
	if cli == nil {
		cli = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 2 * time.Second}
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("controller status %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *CoreOwner) ReconcileStartup(ctx context.Context) error {
	recPath := filepath.Join(c.StateDir, "core-process.json")
	raw, err := os.ReadFile(recPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var rec CoreProcessRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		_ = os.Remove(recPath)
		return nil
	}
	if rec.PID > 1 {
		if ident := processLStart(rec.PID); ident != "" && ident == rec.Start && rec.UID == os.Getuid() {
			if p, perr := os.FindProcess(rec.PID); perr == nil {
				_ = p.Signal(syscall.SIGTERM)
				for i := 0; i < 30; i++ {
					if processLStart(rec.PID) != rec.Start {
						break
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
		}
	}
	return os.Remove(recPath)
}

func (c *CoreOwner) Status(ctx context.Context) map[string]any {
	c.mu.Lock()
	child := c.cmd
	corePID := c.corePID
	tunPID := c.tunPID
	lastErr := c.lastError
	c.mu.Unlock()

	owned := child != nil && corePID > 0
	var netRunning bool
	if tunPID > 0 && c.Network != nil {
		ns := c.Network.Status(ctx)
		netRunning = boolVal(ns["running"])
	}
	var ver string
	var controllerReady bool
	if owned || netRunning {
		if v, err := c.Controller(ctx, "/version"); err == nil {
			if vs, _ := v["version"].(string); vs != "" {
				ver = vs
				controllerReady = true
			}
		}
	}
	running := (owned || netRunning) && controllerReady
	var pid any
	if owned {
		pid = corePID
	} else if netRunning {
		pid = tunPID
	}
	var errVal any
	if lastErr != "" {
		errVal = lastErr
	}
	var verVal any
	if ver != "" {
		verVal = ver
	}
	return map[string]any{
		"running":         running,
		"pid":             pid,
		"controllerReady": controllerReady,
		"version":         verVal,
		"clean":           !owned && !netRunning,
		"lastError":       errVal,
	}
}

func (c *CoreOwner) ResolveProfile(ref string) (string, error) {
	if !strings.HasPrefix(ref, "file:") && !strings.HasPrefix(ref, "subscription:") {
		return "", errors.New("invalid_profile_reference")
	}
	var kind, name string
	if strings.HasPrefix(ref, "file:") {
		kind = "profiles"
		name = strings.TrimPrefix(ref, "file:")
	} else {
		kind = "subscriptions"
		name = strings.TrimPrefix(ref, "subscription:") + ".yaml"
	}
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return "", errors.New("invalid_profile_reference")
	}
	return filepath.Join(c.StateDir, "backend", kind, name), nil
}

// ParseProfile parses JSON or YAML profile text directly in Go without external yq.
func ParseProfile(raw string) (map[string]any, error) {
	if len(raw) == 0 || len(raw) > 8*1024*1024 {
		return nil, errors.New("invalid_profile")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err == nil && parsed != nil {
		return parsed, nil
	}
	var yval any
	if err := yaml.Unmarshal([]byte(raw), &yval); err != nil {
		return nil, errors.New("profile_yaml_invalid")
	}
	norm := normalizeAny(yval)
	m, ok := norm.(map[string]any)
	if !ok {
		return nil, errors.New("profile_object_required")
	}
	return m, nil
}

// ProjectProfile projects platform listeners, paths, and ports onto a Mihomo config map.
func ProjectProfile(profile map[string]any, st DesktopState, runtimeDir, networkMode, dashboardDir string) (map[string]any, error) {
	if profile == nil {
		return nil, errors.New("profile_object_required")
	}
	normalized := cloneJSONMap(profile)
	origListeners := normalized["listeners"]
	cfg := cloneJSONMap(normalized)
	for _, k := range []string{
		"external-controller-unix", "external-controller-pipe", "external-controller-tls", "external-ui",
		"external-ui-url", "external-ui-name", "external-controller-cors", "tun", "tproxy-port", "redir-port",
		"port", "socks-port", "listeners", "routing-mark", "interface-name", "authentication",
	} {
		delete(cfg, k)
	}
	if dashboardDir != "" {
		cfg["external-ui"] = dashboardDir
	}
	if st.Profile == "file:OPL-NetFleet.json" {
		if rawListeners, ok := origListeners.([]any); ok {
			kept := make([]any, 0, len(rawListeners))
			hex48 := regexp.MustCompile(`^[a-f0-9]{48}$`)
			for _, item := range rawListeners {
				lm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name, _ := lm["name"].(string)
				ltype, _ := lm["type"].(string)
				listen, _ := lm["listen"].(string)
				proxyName, _ := lm["proxy"].(string)
				port := intFromAny(lm["port"])
				if !(name == "NetFleet · 候选验证" || strings.HasPrefix(name, "NetFleet · 探针槽 ") || strings.HasPrefix(name, "NETFLEET-PROBE-SLOT-")) {
					continue
				}
				if ltype != "http" || listen != "127.0.0.1" || proxyName != name || port < 30000 || port >= 50000 ||
					port == st.Ports.Mixed || port == st.Ports.Controller || port == st.Ports.DNS {
					return nil, errors.New("invalid_qualification_listener")
				}
				users, _ := lm["users"].([]any)
				if len(users) == 0 {
					return nil, errors.New("invalid_qualification_listener")
				}
				um, _ := users[0].(map[string]any)
				pw, _ := um["password"].(string)
				if !hex48.MatchString(pw) {
					return nil, errors.New("invalid_qualification_listener")
				}
				kept = append(kept, lm)
			}
			if len(kept) > 0 {
				cfg["listeners"] = kept
			}
		}
	}
	cfg["mixed-port"] = st.Ports.Mixed
	cfg["bind-address"] = "127.0.0.1"
	cfg["allow-lan"] = false
	cfg["external-controller"] = fmt.Sprintf("127.0.0.1:%d", st.Ports.Controller)
	cfg["secret"] = st.ControllerSecret
	cfg["log-level"] = "warning"
	cfg["find-process-mode"] = "off"
	cfg["tun"] = map[string]any{
		"enable":                networkMode == "tun",
		"stack":                 "mixed",
		"auto-route":            true,
		"auto-detect-interface": true,
		"dns-hijack":            []string{"any:53"},
		"route-exclude-address": []string{"100.64.0.0/10"},
	}

	dnsMap := map[string]any{}
	if existingDNS, ok := cfg["dns"].(map[string]any); ok {
		maps.Copy(dnsMap, existingDNS)
	}
	dnsMap["enable"] = true
	dnsMap["listen"] = fmt.Sprintf("127.0.0.1:%d", st.Ports.DNS)
	if _, ok := dnsMap["enhanced-mode"].(string); !ok {
		dnsMap["enhanced-mode"] = "redir-host"
	}
	cfg["dns"] = dnsMap
	compiler.ApplyMihomoDefaults(cfg, st.Profile == "file:OPL-NetFleet.json")
	if st.Profile != "file:OPL-NetFleet.json" {
		if dm, ok := cfg["dns"].(map[string]any); ok {
			if ns, ok := dm["nameserver"].([]any); !ok || len(ns) == 0 {
				if nsStr, ok2 := dm["nameserver"].([]string); !ok2 || len(nsStr) == 0 {
					dm["nameserver"] = []string{"system"}
				}
			}
		}
	}

	baseParent := filepath.Dir(runtimeDir)
	for _, field := range []string{"proxy-providers", "rule-providers"} {
		rawGroup, exists := cfg[field]
		if !exists || rawGroup == nil {
			continue
		}
		gm, ok := rawGroup.(map[string]any)
		if !ok {
			return nil, errors.New("invalid_providers")
		}
		for pname, rawProv := range gm {
			pm, ok := rawProv.(map[string]any)
			if !ok {
				return nil, errors.New("invalid_provider")
			}
			ptype, _ := pm["type"].(string)
			if ptype == "file" {
				pPath, _ := pm["path"].(string)
				if pPath == "" {
					return nil, errors.New("invalid_provider")
				}
				resolved := pPath
				if !filepath.IsAbs(pPath) {
					resolved = filepath.Clean(filepath.Join(runtimeDir, pPath))
				}
				if !strings.HasPrefix(resolved, filepath.Clean(baseParent)+string(os.PathSeparator)) {
					return nil, errors.New("provider_path_outside_private_backend")
				}
				pm["path"] = resolved
			} else {
				pm["path"] = filepath.Join(runtimeDir, field, sanitizeFileToken(pname)+".yaml")
			}
			gm[pname] = pm
		}
		cfg[field] = gm
	}
	return cfg, nil
}

func (c *CoreOwner) Validate(ctx context.Context, profile map[string]any, mode string) (map[string]any, error) {
	if err := os.MkdirAll(c.RuntimeDir, 0o700); err != nil {
		return nil, err
	}
	panelDir := ""
	if c.DashboardOK && c.PanelRoot != "" {
		if _, err := os.Stat(filepath.Join(c.PanelRoot, "index.html")); err == nil {
			uiDst := filepath.Join(c.RuntimeDir, "ui")
			if err := CopyPanelTree(c.PanelRoot, uiDst); err != nil {
				return nil, err
			}
			panelDir = uiDst
		}
	}
	proj, err := ProjectProfile(profile, c.GetState(), c.RuntimeDir, mode, panelDir)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(c.RuntimeDir, "candidate-*.json")
	if err != nil {
		return nil, err
	}
	candPath := tmp.Name()
	tmp.Close()
	defer os.Remove(candPath)
	raw, err := marshalNoEscapeJSON(proj)
	if err != nil {
		return nil, err
	}
	if err := atomicWriteBytes(candPath, raw, 0o600); err != nil {
		return nil, err
	}
	if !c.DisableCore {
		tctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(tctx, c.CorePath, "-d", c.RuntimeDir, "-f", candPath, "-t")
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("mihomo_configuration_rejected: %s", strings.TrimSpace(string(out)))
		}
	}
	return proj, nil
}

func (c *CoreOwner) Start(ctx context.Context, authorize bool) (map[string]any, error) {
	st := c.GetState()
	profilePath, err := c.ResolveProfile(st.Profile)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(profilePath)
	if err != nil {
		return nil, err
	}
	profile, err := ParseProfile(string(raw))
	if err != nil {
		return nil, err
	}
	cfg, err := c.Validate(ctx, profile, st.Network.Mode)
	if err != nil {
		return nil, err
	}
	if err := c.Stop(ctx); err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(c.RuntimeDir, "config.yaml")
	cfgBytes, err := marshalNoEscapeJSON(cfg)
	if err != nil {
		return nil, err
	}
	if err := atomicWriteBytes(cfgPath, cfgBytes, 0o600); err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.lastError = ""
	c.mu.Unlock()

	if st.Network.Mode == "tun" && c.Network != nil {
		res, err := c.Network.Attach(ctx, "tun", 0, cfgPath, authorize)
		if err != nil {
			c.setError(err.Error())
			_ = c.Stop(ctx)
			return nil, err
		}
		c.mu.Lock()
		c.tunPID = intFromAny(res["corePid"])
		c.mu.Unlock()
	} else {
		logRoot := c.StateDir
		if strings.TrimSpace(c.LogDir) != "" {
			logRoot = c.LogDir
		}
		logWriter, err := newBoundedLogWriter(filepath.Join(logRoot, "core.log"), maxCoreLogFileBytes)
		if err != nil {
			return nil, err
		}
		cmd := exec.Command(c.CorePath, "-d", c.RuntimeDir, "-f", cfgPath)
		cmd.Stdout = logWriter
		cmd.Stderr = logWriter
		if err := cmd.Start(); err != nil {
			_ = logWriter.Close()
			c.setError("core_spawn_failed")
			return nil, err
		}
		pid := cmd.Process.Pid
		c.mu.Lock()
		c.cmd = cmd
		c.corePID = pid
		c.mu.Unlock()

		_ = policy.AtomicWriteJSON(filepath.Join(c.StateDir, "core-process.json"), CoreProcessRecord{
			CorePath: c.CorePath, RuntimeDir: c.RuntimeDir, ConfigPath: cfgPath,
			PID: pid, UID: os.Getuid(), Start: processLStart(pid), Command: filepath.Base(c.CorePath),
		})

		go func(owned *exec.Cmd, lw *boundedLogWriter) {
			_ = owned.Wait()
			_ = lw.Close()
			c.mu.Lock()
			wasCurrent := c.cmd == owned
			stopping := c.stopping
			if wasCurrent {
				c.cmd = nil
				c.corePID = 0
				if !stopping {
					c.lastError = "core_exited"
				}
			}
			c.mu.Unlock()
			if wasCurrent && !stopping && c.Network != nil {
				_, _ = c.Network.Detach(context.Background(), false)
			}
		}(cmd, logWriter)
	}

	ready := false
	for i := 0; i < 40; i++ {
		if _, err := c.Controller(ctx, "/version"); err == nil {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			_ = c.Stop(context.Background())
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if !ready {
		c.setError("core_not_ready")
		_ = c.Stop(ctx)
		return nil, errors.New("core_not_ready")
	}
	if st.Network.Mode == "system" && c.Network != nil {
		c.mu.Lock()
		pid := c.corePID
		c.mu.Unlock()
		if _, err := c.Network.Attach(ctx, "system", pid, "", authorize); err != nil {
			c.setError(err.Error())
			_ = c.Stop(ctx)
			return nil, err
		}
	}
	out := c.Status(ctx)
	out["ok"] = true
	return out, nil
}

func (c *CoreOwner) Stop(ctx context.Context) error {
	c.mu.Lock()
	c.stopping = true
	cmd := c.cmd
	pid := c.corePID
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.stopping = false
		c.mu.Unlock()
	}()

	if c.Network != nil {
		if _, err := c.Network.Detach(ctx, false); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.tunPID = 0
	c.mu.Unlock()

	if cmd != nil && pid > 0 {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Signal(syscall.SIGTERM)
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				c.mu.Lock()
				gone := c.cmd == nil
				c.mu.Unlock()
				if gone {
					break
				}
				time.Sleep(80 * time.Millisecond)
			}
			c.mu.Lock()
			still := c.cmd == cmd
			c.mu.Unlock()
			if still {
				_ = p.Kill()
				time.Sleep(150 * time.Millisecond)
			}
		}
	}
	c.mu.Lock()
	c.cmd = nil
	c.corePID = 0
	c.mu.Unlock()
	_ = os.Remove(filepath.Join(c.StateDir, "core-process.json"))
	return nil
}

func (c *CoreOwner) setError(msg string) {
	c.mu.Lock()
	c.lastError = msg
	c.mu.Unlock()
}

// Implement reconciler.Platform directly on CoreOwner so Level 4 recovery & HotReload integrate seamlessly.
func (c *CoreOwner) Ready(ctx context.Context) (bool, error) {
	_, err := c.Controller(ctx, "/version")
	return err == nil, nil
}
func (c *CoreOwner) Recover(ctx context.Context, _ string) error {
	_, err := c.Start(ctx, false)
	return err
}
func (c *CoreOwner) Passthrough(ctx context.Context) (bool, bool, error) {
	if c.Network == nil {
		return true, true, nil
	}
	res, err := c.Network.Detach(ctx, false)
	if err != nil {
		return false, false, err
	}
	return boolVal(res["ok"]), true, nil
}

// CoreSettingRows builds the read-only macOS CoreSection setting projection matching settings.mjs.
func CoreSettingRows(profile, projected, running, overlay map[string]any) []map[string]any {
	type fieldSpec struct {
		id, group, label string
		keys             []string
		profileKeys      []string
	}
	specs := []fieldSpec{
		{"dns.enable", "DNS", "DNS 接管", []string{"dns", "enable"}, nil},
		{"dns.listen", "DNS", "本机 DNS 监听", []string{"dns", "listen"}, nil},
		{"dns.enhanced-mode", "DNS", "解析模式", []string{"dns", "enhanced-mode"}, nil},
		{"dns.nameserver", "DNS", "DNS 服务器", []string{"dns", "nameserver"}, nil},
		{"sniffer.enable", "嗅探", "协议嗅探", []string{"sniffer", "enable"}, nil},
		{"sniffer.sniff", "嗅探", "嗅探协议与端口", []string{"sniffer", "sniff"}, nil},
		{"unified-delay", "传输", "统一延迟测量", []string{"unified-delay"}, nil},
		{"ipv6", "传输", "IPv6", []string{"ipv6"}, nil},
		{"tcp-concurrent", "传输", "TCP 并发连接", []string{"tcp-concurrent"}, nil},
		{"mixed-port", "核心", "本机混合代理端口", []string{"mixed-port"}, nil},
		{"allow-lan", "核心", "局域网访问", []string{"allow-lan"}, nil},
		{"log-level", "核心", "核心日志级别", []string{"log-level"}, nil},
		{"find-process-mode", "核心", "进程匹配", []string{"find-process-mode"}, nil},
	}
	if overlay != nil && overlay["tun"] != nil {
		specs = append(specs,
			fieldSpec{"tun.device", "TUN 会话", "虚拟网卡", []string{"device"}, []string{"tun", "device"}},
			fieldSpec{"tun.stack", "TUN 会话", "协议栈", []string{"stack"}, []string{"tun", "stack"}},
			fieldSpec{"tun.auto-route", "TUN 会话", "自动路由", []string{"auto-route"}, []string{"tun", "auto-route"}},
			fieldSpec{"tun.dns-hijack", "TUN 会话", "DNS 劫持", []string{"dns-hijack"}, []string{"tun", "dns-hijack"}},
		)
	}
	out := make([]map[string]any, 0, len(specs))
	for _, f := range specs {
		pKeys := f.profileKeys
		if pKeys == nil {
			pKeys = f.keys
		}
		declared, hasDecl := mapPath(profile, pKeys)
		var projVal any
		var hasProj bool
		if f.group == "TUN 会话" {
			if tunMap, ok := overlay["tun"].(map[string]any); ok {
				projVal, hasProj = mapPath(tunMap, f.keys)
			}
		} else {
			projVal, hasProj = mapPath(projected, f.keys)
		}
		var ovVal any
		var hasOv bool
		if overlay != nil {
			switch f.id {
			case "dns.enable":
				if v, ok := overlay["dns-enable"]; ok {
					ovVal, hasOv = v, true
				}
			case "dns.listen":
				if b, _ := overlay["dns-listen-removed"].(bool); b {
					ovVal, hasOv = "由 TUN 会话移除（DNS 劫持到内核）", true
				}
			}
		}
		overridden := hasOv || (hasProj && !jsonEqual(projVal, declared))
		effective := declared
		if hasOv {
			effective = ovVal
		} else if hasProj {
			effective = projVal
		}
		src := "core_default"
		if overridden {
			src = "platform"
		} else if hasDecl {
			src = "profile"
		}
		var rtVal any
		if running != nil {
			if f.group == "TUN 会话" {
				if v, ok := mapPath(running, append([]string{"tun"}, f.keys...)); ok {
					rtVal = v
				}
			} else if f.id != "dns.enable" && f.id != "dns.listen" && f.id != "dns.enhanced-mode" && f.id != "dns.nameserver" && f.id != "sniffer.enable" && f.id != "sniffer.sniff" {
				if v, ok := running[f.id]; ok {
					rtVal = v
				}
			}
		}
		out = append(out, map[string]any{
			"id":         f.id,
			"group":      f.group,
			"label":      f.label,
			"source":     src,
			"configured": formatDisplay(effective),
			"declared":   formatDisplay(declared),
			"running":    formatDisplay(rtVal),
		})
	}
	return out
}

func formatDisplay(v any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "开启"
		}
		return "关闭"
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case []string:
		if len(x) == 0 {
			return nil
		}
		return strings.Join(x, "、")
	case []any:
		if len(x) == 0 {
			return nil
		}
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := formatDisplay(it).(string); ok && s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			return nil
		}
		return strings.Join(parts, "、")
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func mapPath(root map[string]any, keys []string) (any, bool) {
	var cur any = root
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok || m == nil {
			return nil, false
		}
		cur, ok = m[k]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func cloneJSONMap(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func marshalNoEscapeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func normalizeAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeAny(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeAny(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeAny(val)
		}
		return out
	default:
		return v
	}
}

func sanitizeFileToken(s string) string {
	return regexp.MustCompile(`[^A-Za-z0-9_.-]`).ReplaceAllString(s, "_")
}

func processLStart(pid int) string {
	out, err := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "lstart=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
