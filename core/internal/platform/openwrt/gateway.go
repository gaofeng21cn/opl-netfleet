package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"gopkg.in/yaml.v3"
)

// CommandRunner abstracts system commands so OpenWrt gateway logic can be tested hermetically.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

type GatewayConfig struct {
	StateRoot   string
	NativeRoot  string
	RunDir      string
	StateDir    string
	NikkiAssets string
	BackendFile string
	ServiceName string
	UCIPackage  string
	MihomoBin   string
	UcodeBin    string
	UtplBin     string
	UCIBin      string
	UBUSBin     string
	NftBin      string
	IPBin       string
	SysctlBin   string
	CgroupRoot  string
	ProcRoot    string
	HangGrace   time.Duration
	Runner      CommandRunner
}

func DefaultGatewayConfig() GatewayConfig {
	return GatewayConfig{
		StateRoot:   "/etc/opl-netfleet",
		NativeRoot:  "/etc/opl-netfleet/native",
		RunDir:      "/etc/opl-netfleet/native/run",
		StateDir:    "/etc/opl-netfleet/native/state",
		NikkiAssets: "/usr/share/opl-netfleet/nikki",
		BackendFile: "/etc/opl-netfleet/backend.json",
		ServiceName: "opl-netfleet-core",
		UCIPackage:  "netfleet",
		MihomoBin:   "/usr/bin/mihomo",
		UcodeBin:    "ucode",
		UtplBin:     "utpl",
		UCIBin:      "uci",
		UBUSBin:     "ubus",
		NftBin:      "nft",
		IPBin:       "ip",
		SysctlBin:   "sysctl",
		CgroupRoot:  "/sys/fs/cgroup",
		ProcRoot:    "/proc",
		HangGrace:   45 * time.Second,
		Runner:      ExecRunner{},
	}
}

type Gateway struct {
	cfg           GatewayConfig
	watchInterval time.Duration
}

func NewGateway(cfg GatewayConfig) *Gateway {
	def := DefaultGatewayConfig()
	if cfg.StateRoot == "" {
		cfg.StateRoot = def.StateRoot
	}
	if cfg.NativeRoot == "" {
		cfg.NativeRoot = filepath.Join(cfg.StateRoot, "native")
	}
	if cfg.RunDir == "" {
		cfg.RunDir = filepath.Join(cfg.NativeRoot, "run")
	}
	if cfg.StateDir == "" {
		cfg.StateDir = filepath.Join(cfg.NativeRoot, "state")
	}
	if cfg.NikkiAssets == "" {
		cfg.NikkiAssets = def.NikkiAssets
	}
	if cfg.BackendFile == "" {
		cfg.BackendFile = filepath.Join(cfg.StateRoot, "backend.json")
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = def.ServiceName
	}
	if cfg.UCIPackage == "" {
		cfg.UCIPackage = def.UCIPackage
	}
	if cfg.MihomoBin == "" {
		cfg.MihomoBin = def.MihomoBin
	}
	if cfg.UcodeBin == "" {
		cfg.UcodeBin = def.UcodeBin
	}
	if cfg.UtplBin == "" {
		cfg.UtplBin = def.UtplBin
	}
	if cfg.UCIBin == "" {
		cfg.UCIBin = def.UCIBin
	}
	if cfg.UBUSBin == "" {
		cfg.UBUSBin = def.UBUSBin
	}
	if cfg.NftBin == "" {
		cfg.NftBin = def.NftBin
	}
	if cfg.IPBin == "" {
		cfg.IPBin = def.IPBin
	}
	if cfg.SysctlBin == "" {
		cfg.SysctlBin = def.SysctlBin
	}
	if cfg.CgroupRoot == "" {
		cfg.CgroupRoot = def.CgroupRoot
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = def.ProcRoot
	}
	if cfg.HangGrace <= 0 {
		cfg.HangGrace = def.HangGrace
	}
	if cfg.Runner == nil {
		cfg.Runner = ExecRunner{}
	}
	return &Gateway{cfg: cfg, watchInterval: 2 * time.Second}
}

type ownershipState struct {
	Service     string            `json:"service"`
	CorePID     int               `json:"core_pid"`
	Table       string            `json:"table"`
	Pref        string            `json:"pref"`
	Mark        string            `json:"mark"`
	Mask        string            `json:"mask"`
	Families    []int             `json:"families"`
	ThrowRoutes []string          `json:"throw_routes,omitempty"`
	Bridge      map[string]string `json:"bridge"`
}

func (g *Gateway) ownershipPath() string { return filepath.Join(g.cfg.StateDir, "ownership.json") }
func (g *Gateway) configPath() string    { return filepath.Join(g.cfg.RunDir, "config.yaml") }
func (g *Gateway) sockPath() string      { return filepath.Join(g.cfg.RunDir, "controller.sock") }

func (g *Gateway) uciGet(ctx context.Context, section, option, fallback string) string {
	key := fmt.Sprintf("%s.%s.%s", g.cfg.UCIPackage, section, option)
	out, err := g.cfg.Runner.Run(ctx, g.cfg.UCIBin, "-q", "get", key)
	if err != nil {
		return fallback
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return fallback
	}
	return val
}

func (g *Gateway) uciBool(ctx context.Context, section, option string) bool {
	return g.uciGet(ctx, section, option, "0") == "1"
}

func (g *Gateway) backendKind() string {
	b, err := os.ReadFile(g.cfg.BackendFile)
	if err != nil {
		return "native-mihomo"
	}
	var m struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(b, &m) == nil && m.Kind != "" {
		return m.Kind
	}
	return "native-mihomo"
}

func (g *Gateway) sourcePath(ref string) (string, error) {
	parts := strings.SplitN(ref, ":", 2)
	if len(parts) != 2 || !regexp.MustCompile(`^[A-Za-z0-9_.-]+$`).MatchString(parts[1]) || strings.Contains(parts[1], "..") {
		return "", errors.New("invalid_profile_reference")
	}
	switch parts[0] {
	case "file":
		return filepath.Join(g.cfg.NativeRoot, "profiles", parts[1]), nil
	case "subscription":
		return filepath.Join(g.cfg.NativeRoot, "subscriptions", parts[1]+".yaml"), nil
	default:
		return "", errors.New("invalid_profile_reference")
	}
}

func (g *Gateway) RenderProfile(ctx context.Context) (map[string]any, error) {
	if g.backendKind() != "native-mihomo" {
		return nil, errors.New("native_backend_not_selected")
	}
	profPath, err := g.sourcePath(g.uciGet(ctx, "config", "profile", ""))
	if err != nil {
		return nil, err
	}
	rawSource, err := os.ReadFile(profPath)
	if err != nil {
		return nil, errors.New("profile_unreadable")
	}
	source, err := ParseYAMLOrJSON(rawSource)
	if err != nil {
		return nil, errors.New("profile_unreadable")
	}

	mixinRaw, err := g.cfg.Runner.Run(ctx, g.cfg.UcodeBin, "-S", filepath.Join(g.cfg.NikkiAssets, "mixin.uc"))
	if err != nil {
		return nil, errors.New("profile_unreadable")
	}
	overlay, err := ParseYAMLOrJSON(mixinRaw)
	if err != nil {
		return nil, errors.New("profile_unreadable")
	}

	extra := map[string]any{}
	if b, err := os.ReadFile(filepath.Join(g.cfg.NativeRoot, "mixin.json")); err == nil {
		if m, perr := ParseYAMLOrJSON(b); perr == nil {
			extra = m
		} else {
			return nil, errors.New("mixin_unreadable")
		}
	}

	autoSubDNS := map[string]any{}
	if rawSubDNS, ok := source["netfleet-subscription-dns"].(map[string]any); ok {
		maps.Copy(autoSubDNS, rawSubDNS)
	}
	delete(source, "netfleet-subscription-dns")

	preservedSuccessPolicies := map[string]any{}
	if g.uciBool(ctx, "mixin", "dns_nameserver_policy") {
		preservedSuccessPolicies = collectSuccessNameserverPolicies(source)
	}
	replacements := map[string][][]string{
		"authentication":                     {{"authentication"}},
		"tun_dns_hijack":                     {{"tun", "dns-hijack"}},
		"fake_ip_filter":                     {{"dns", "fake-ip-filter"}},
		"hosts":                              {{"hosts"}},
		"dns_nameserver":                     {{"dns", "default-nameserver"}, {"dns", "proxy-server-nameserver"}, {"dns", "direct-nameserver"}, {"dns", "nameserver"}, {"dns", "fallback"}},
		"dns_nameserver_policy":              {{"dns", "nameserver-policy"}},
		"dns_proxy_server_nameserver_policy": {{"dns", "proxy-server-nameserver-policy"}},
		"sniffer_force_domain_name":          {{"sniffer", "force-domain"}},
		"sniffer_ignore_domain_name":         {{"sniffer", "skip-domain"}},
		"sniffer_sniff":                      {{"sniffer", "sniff"}},
	}
	for opt, paths := range replacements {
		if !g.uciBool(ctx, "mixin", opt) {
			continue
		}
		for _, p := range paths {
			if len(p) == 1 {
				delete(source, p[0])
			} else if sub, ok := source[p[0]].(map[string]any); ok {
				delete(sub, p[1])
			}
		}
	}
	if replaceSniff, _ := extra["netfleet-replace-sniff"].(bool); replaceSniff {
		if exSniff, ok := extra["sniffer"].(map[string]any); ok && exSniff["sniff"] != nil {
			if srcSniff, ok2 := source["sniffer"].(map[string]any); ok2 {
				delete(srcSniff, "sniff")
			}
		}
	}

	merged := deepMerge(deepMerge(source, extra), overlay)
	delete(merged, "netfleet-replace-sniff")
	delete(merged, "netfleet-subscription-dns")
	for _, field := range []string{"proxies", "proxy-groups", "rules"} {
		addKey := "netfleet-" + field
		if adds, ok := merged[addKey].([]any); ok && len(adds) > 0 {
			existing, _ := merged[field].([]any)
			merged[field] = append(append([]any{}, adds...), existing...)
		}
		delete(merged, addKey)
	}
	// OpenWrt transparent proxy routes remain owned by netfleetd gateway + nftables, never Mihomo TUN.
	if tun, ok := merged["tun"].(map[string]any); ok {
		tun["enable"] = false
		tun["auto-route"] = false
		tun["auto-redirect"] = false
	}
	if listeners, ok := merged["listeners"].([]any); ok {
		for _, l := range listeners {
			if lm, ok := l.(map[string]any); ok && lm["type"] == "tun" {
				return nil, errors.New("tun_mode_not_supported")
			}
		}
	}
	if g.uciGet(ctx, "proxy", "tcp_mode", "tproxy") != "tproxy" || g.uciGet(ctx, "proxy", "udp_mode", "tproxy") != "tproxy" {
		return nil, errors.New("tproxy_mode_required")
	}
	compiler.ApplyMihomoDefaults(merged, true)
	dnsMap, _ := merged["dns"].(map[string]any)
	if dnsMap == nil {
		dnsMap = map[string]any{}
	}
	preserveSuccessPoliciesForHosts(merged, preservedSuccessPolicies)
	dnsEnable, _ := dnsMap["enable"].(bool)
	dnsListen, _ := dnsMap["listen"].(string)
	allowLAN, _ := merged["allow-lan"].(bool)
	if !dnsEnable || dnsListen == "" || toInt(merged["tproxy-port"]) <= 0 || !allowLAN {
		return nil, errors.New("gateway_listeners_required")
	}
	nsPolicy, _ := dnsMap["nameserver-policy"].(map[string]any)
	if nsPolicy == nil {
		nsPolicy = map[string]any{}
	}
	nsPolicy["+.health.opl-netfleet.invalid"] = "rcode://name_error"
	for host, policyValue := range preservedSuccessPolicies {
		nsPolicy[host] = policyValue
	}
	dnsMap["nameserver-policy"] = nsPolicy
	if len(autoSubDNS) > 0 {
		proxyPolicy, _ := dnsMap["proxy-server-nameserver-policy"].(map[string]any)
		if proxyPolicy == nil {
			proxyPolicy = map[string]any{}
		}
		for host, resolvers := range autoSubDNS {
			proxyPolicy[host] = resolvers
		}
		dnsMap["proxy-server-nameserver-policy"] = proxyPolicy
	}
	merged["dns"] = dnsMap
	merged["external-controller-unix"] = g.sockPath()
	return merged, nil
}

func (g *Gateway) withLock(fn func() error) error {
	if g.cfg.StateRoot != "" {
		if _, err := os.Stat(g.cfg.StateRoot); err == nil {
			lockPath := filepath.Join(g.cfg.StateRoot, ".gateway.lock")
			if f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
				defer f.Close()
				if ferr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); ferr == nil {
					defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
				}
			}
		}
	}
	return fn()
}

func (g *Gateway) Prepare(ctx context.Context) (map[string]any, error) {
	var res map[string]any
	err := g.withLock(func() error {
		var perr error
		res, perr = g.prepareLocked(ctx)
		return perr
	})
	return res, err
}

func (g *Gateway) prepareLocked(ctx context.Context) (map[string]any, error) {
	if !g.uciBool(ctx, "config", "enabled") {
		return nil, errors.New("backend_disabled")
	}
	if out, err := g.cfg.Runner.Run(ctx, g.cfg.UBUSBin, "call", "service", "list", `{"name":"nikki"}`); err == nil {
		var parsed struct {
			Nikki struct {
				Instances map[string]struct {
					Running bool `json:"running"`
				} `json:"instances"`
			} `json:"nikki"`
		}
		if json.Unmarshal(out, &parsed) == nil {
			for _, inst := range parsed.Nikki.Instances {
				if inst.Running {
					return nil, errors.New("existing_backend_owner")
				}
			}
		}
	}
	if out, err := g.cfg.Runner.Run(ctx, "pidof", "mihomo"); err == nil && strings.TrimSpace(string(out)) != "" {
		return nil, errors.New("existing_backend_owner")
	}
	for _, dir := range []string{g.cfg.NativeRoot, g.cfg.RunDir, g.cfg.StateDir} {
		if err := ensurePrivateDir(dir); err != nil {
			return nil, errors.New("private_directory_required")
		}
	}
	profile, err := g.RenderProfile(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := marshalJSON(profile)
	if err != nil {
		return nil, errors.New("profile_write_failed")
	}
	cand := filepath.Join(g.cfg.RunDir, "candidate.json")
	if err := atomicWriteFile(cand, raw, 0o600); err != nil {
		return nil, errors.New("profile_write_failed")
	}
	if out, err := g.cfg.Runner.Run(ctx, g.cfg.MihomoBin, "-t", "-d", g.cfg.RunDir, "-f", cand); err != nil {
		_ = os.Remove(cand)
		return nil, fmt.Errorf("invalid_runtime_profile: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Rename(cand, g.configPath()); err != nil {
		_ = os.Remove(cand)
		return nil, errors.New("profile_install_failed")
	}
	sum := sha256.Sum256(raw)
	return map[string]any{"prepared": true, "config_sha256": hex.EncodeToString(sum[:])}, nil
}

func (g *Gateway) processState(ctx context.Context) (registered bool, running bool, pid int) {
	out, err := g.cfg.Runner.Run(ctx, g.cfg.UBUSBin, "call", "service", "list", fmt.Sprintf(`{"name":%q}`, g.cfg.ServiceName))
	if err != nil {
		return false, false, 0
	}
	var parsed map[string]struct {
		Instances map[string]struct {
			Running bool `json:"running"`
			PID     int  `json:"pid"`
		} `json:"instances"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return false, false, 0
	}
	svc, ok := parsed[g.cfg.ServiceName]
	if !ok {
		return false, false, 0
	}
	inst, ok := svc.Instances["core"]
	if !ok || !inst.Running || inst.PID <= 0 {
		return true, false, 0
	}
	cmdlineBytes, rerr := os.ReadFile(filepath.Join(g.cfg.ProcRoot, strconv.Itoa(inst.PID), "cmdline"))
	if rerr != nil {
		return true, false, inst.PID
	}
	expected := strings.Join([]string{g.cfg.MihomoBin, "-d", g.cfg.RunDir, "-f", g.configPath()}, "\x00") + "\x00"
	return true, string(cmdlineBytes) == expected, inst.PID
}

func (g *Gateway) controllerReady(ctx context.Context) bool {
	if _, err := os.Stat(g.sockPath()); err != nil {
		return false
	}
	cli := UnixHTTPClient(g.sockPath(), 2*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/version", nil)
	if err != nil {
		return false
	}
	resp, err := cli.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	var v struct {
		Version string `json:"version"`
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v) == nil && v.Version != ""
}

func (g *Gateway) nftTableExists(ctx context.Context) bool {
	out, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "-j", "list", "tables")
	if err != nil {
		return false
	}
	var res struct {
		NFTables []struct {
			Table struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if json.Unmarshal(out, &res) != nil {
		return false
	}
	for _, row := range res.NFTables {
		if row.Table.Family == "inet" && row.Table.Name == "netfleet" {
			return true
		}
	}
	return false
}

func (g *Gateway) lanIPv4Subnets(ctx context.Context) []string {
	ifaces := strings.Fields(g.uciGet(ctx, "proxy", "lan_inbound_interface", ""))
	if len(ifaces) == 0 {
		return nil
	}
	devSeen := map[string]struct{}{}
	devs := make([]string, 0, len(ifaces))
	for _, iface := range ifaces {
		out, err := g.cfg.Runner.Run(ctx, g.cfg.UBUSBin, "call", "network.interface", "status", fmt.Sprintf(`{"interface":%q}`, iface))
		if err != nil {
			continue
		}
		var status struct {
			L3Device string `json:"l3_device"`
			Device   string `json:"device"`
		}
		if json.Unmarshal(out, &status) != nil {
			continue
		}
		dev := strings.TrimSpace(status.L3Device)
		if dev == "" {
			dev = strings.TrimSpace(status.Device)
		}
		if dev == "" {
			continue
		}
		if _, ok := devSeen[dev]; ok {
			continue
		}
		devSeen[dev] = struct{}{}
		devs = append(devs, dev)
	}
	if len(devs) == 0 {
		return nil
	}
	cidrSeen := map[string]struct{}{}
	out := make([]string, 0, len(devs))
	for _, dev := range devs {
		routesOut, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, "-4", "route", "show", "table", "main", "dev", dev)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(routesOut), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			dst := fields[0]
			switch dst {
			case "default", "local", "broadcast", "multicast", "throw", "unreachable", "prohibit", "blackhole", "anycast", "nat":
				continue
			}
			var normalized string
			if strings.Contains(dst, "/") {
				_, ipNet, perr := net.ParseCIDR(dst)
				if perr != nil || ipNet.IP.To4() == nil {
					continue
				}
				ones, _ := ipNet.Mask.Size()
				if ones == 0 {
					continue
				}
				normalized = ipNet.String()
			} else if ip := net.ParseIP(dst); ip != nil && ip.To4() != nil {
				normalized = ip.To4().String() + "/32"
			} else {
				continue
			}
			if _, ok := cidrSeen[normalized]; ok {
				continue
			}
			cidrSeen[normalized] = struct{}{}
			out = append(out, normalized)
		}
	}
	sort.Strings(out)
	return out
}

func routeTableHasThrow(routesOutput, cidr string) bool {
	trimmedHost := strings.TrimSuffix(cidr, "/32")
	for _, line := range strings.Split(routesOutput, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "throw" {
			if fields[1] == cidr || (trimmedHost != cidr && fields[1] == trimmedHost) {
				return true
			}
		}
	}
	return false
}

func (g *Gateway) routesPresent(ctx context.Context, st ownershipState) bool {
	if _, err := strconv.Atoi(st.Table); err != nil {
		return false
	}
	var curSubnets []string
	if slices.Contains(st.Families, 4) {
		curSubnets = g.lanIPv4Subnets(ctx)
	}
	for _, fam := range st.Families {
		fStr := "-" + strconv.Itoa(fam)
		rules, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "rule", "show")
		if err != nil || !strings.Contains(string(rules), "lookup "+st.Table) {
			return false
		}
		routes, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "route", "show", "table", st.Table)
		if err != nil || !strings.Contains(string(routes), "local default dev lo") {
			return false
		}
		if fam == 4 {
			routesStr := string(routes)
			for _, cidr := range st.ThrowRoutes {
				if !routeTableHasThrow(routesStr, cidr) {
					return false
				}
			}
			for _, cidr := range curSubnets {
				if !routeTableHasThrow(routesStr, cidr) {
					return false
				}
			}
		}
	}
	return true
}

func (g *Gateway) readOwnership() *ownershipState {
	b, err := os.ReadFile(g.ownershipPath())
	if err != nil {
		return nil
	}
	var st ownershipState
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	return &st
}

func (g *Gateway) Status(ctx context.Context) map[string]any {
	reg, coreRun, pid := g.processState(ctx)
	own := g.readOwnership()
	table := g.nftTableExists(ctx)
	attached := own != nil && own.CorePID == pid && table && g.routesPresent(ctx, *own)
	ready := coreRun && g.controllerReady(ctx) && attached
	out := map[string]any{
		"ready":        ready,
		"core_running": coreRun,
		"registered":   reg,
		"attached":     attached,
		"clean":        !table && own == nil,
	}
	if b, err := os.ReadFile(g.configPath()); err == nil {
		sum := sha256.Sum256(b)
		out["config_sha256"] = hex.EncodeToString(sum[:])
	}
	return out
}

func (g *Gateway) Cleanup(ctx context.Context) error {
	return g.withLock(func() error {
		return g.cleanupLocked(ctx)
	})
}

func (g *Gateway) cleanupLocked(ctx context.Context) error {
	own := g.readOwnership()
	if own == nil {
		if g.nftTableExists(ctx) {
			return errors.New("network_owner_unknown")
		}
		return nil
	}
	if own.Service != g.cfg.ServiceName || !regexp.MustCompile(`^[0-9]+$`).MatchString(own.Table) ||
		!regexp.MustCompile(`^[0-9]+$`).MatchString(own.Pref) ||
		!regexp.MustCompile(`^0x[0-9A-Fa-f]+$`).MatchString(own.Mark) ||
		!regexp.MustCompile(`^0x[0-9A-Fa-f]+$`).MatchString(own.Mask) {
		return errors.New("network_owner_invalid")
	}
	if g.nftTableExists(ctx) {
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "delete", "table", "inet", "netfleet"); err != nil {
			return errors.New("interception_cleanup_failed")
		}
	}
	fwMarkMask := own.Mark + "/" + own.Mask
	for _, fam := range own.Families {
		fStr := "-" + strconv.Itoa(fam)
		_, _ = g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "rule", "del", "pref", own.Pref, "fwmark", fwMarkMask, "table", own.Table)
		if fam == 4 {
			for _, cidr := range own.ThrowRoutes {
				_, _ = g.cfg.Runner.Run(ctx, g.cfg.IPBin, "-4", "route", "del", "throw", cidr, "table", own.Table)
			}
		}
		_, _ = g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "route", "del", "local", "default", "dev", "lo", "table", own.Table)
		routes, rerr := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "route", "show", "table", own.Table)
		rules, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "rule", "show")
		if err != nil || !isAbsentTableOrEmpty(routes, rerr) || strings.Contains(string(rules), "lookup "+own.Table) {
			return errors.New("route_cleanup_unconfirmed")
		}
	}
	for name, val := range own.Bridge {
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.SysctlBin, "-q", "-w", fmt.Sprintf("%s=%s", name, val)); err != nil {
			return errors.New("bridge_restore_failed")
		}
	}
	_ = os.Remove(g.ownershipPath())
	return nil
}

func (g *Gateway) Attach(ctx context.Context) (map[string]any, error) {
	var res map[string]any
	err := g.withLock(func() error {
		var aerr error
		res, aerr = g.attachLocked(ctx)
		return aerr
	})
	return res, err
}

func (g *Gateway) refreshRules(ctx context.Context) error {
	return g.withLock(func() error {
		if !boolVal(g.Status(ctx)["ready"]) {
			return errors.New("network_owner_unconfirmed")
		}
		rules, err := g.cfg.Runner.Run(ctx, g.cfg.UtplBin, "-S", filepath.Join(g.cfg.NikkiAssets, "hijack.ut"))
		if err != nil {
			return errors.New("invalid_interception_rules")
		}
		candidate, err := os.CreateTemp(g.cfg.StateDir, "rules-*.nft")
		if err != nil {
			return err
		}
		rulesPath := candidate.Name()
		defer os.Remove(rulesPath)
		_, err = candidate.Write(append([]byte("delete table inet netfleet\n"), rules...))
		if err := errors.Join(err, candidate.Close()); err != nil {
			return err
		}
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "-c", "-f", rulesPath); err != nil {
			return errors.New("invalid_interception_rules")
		}
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "-f", rulesPath); err != nil {
			return errors.New("interception_reload_failed")
		}
		return nil
	})
}

func (g *Gateway) attachLocked(ctx context.Context) (map[string]any, error) {
	if st := g.Status(ctx); boolVal(st["ready"]) {
		return st, nil
	}
	if g.readOwnership() != nil {
		if err := g.cleanupLocked(ctx); err != nil {
			return nil, errors.New("previous_cleanup_failed")
		}
	}
	if g.nftTableExists(ctx) {
		return nil, errors.New("network_owner_conflict")
	}
	deadline := time.Now().Add(120 * time.Second)
	unregisteredChecks := 0
	for {
		reg, run, _ := g.processState(ctx)
		if run && g.controllerReady(ctx) {
			break
		}
		if !reg {
			unregisteredChecks++
			if unregisteredChecks >= 6 {
				return nil, errors.New("core_not_registered")
			}
		} else {
			unregisteredChecks = 0
		}
		if time.Now().After(deadline) {
			return nil, errors.New("core_not_ready")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	_, _, pid := g.processState(ctx)
	if _, err := os.Stat(filepath.Join(g.cfg.CgroupRoot, "cgroup.controllers")); err == nil {
		cgBytes, _ := os.ReadFile(filepath.Join(g.cfg.ProcRoot, strconv.Itoa(pid), "cgroup"))
		if !strings.Contains(string(cgBytes), "0::/services/"+g.cfg.ServiceName) {
			return nil, errors.New("core_cgroup_unconfirmed")
		}
	} else {
		cgName := g.uciGet(ctx, "routing", "cgroup_name", g.cfg.ServiceName)
		cgID := g.uciGet(ctx, "routing", "cgroup_id", "0x12061206")
		if cgName != g.cfg.ServiceName || !regexp.MustCompile(`^0x[0-9A-Fa-f]+$`).MatchString(cgID) {
			return nil, errors.New("invalid_core_cgroup")
		}
		cgDir := filepath.Join(g.cfg.CgroupRoot, "net_cls", cgName)
		if err := os.MkdirAll(cgDir, 0o755); err != nil {
			return nil, errors.New("core_cgroup_unavailable")
		}
		if os.WriteFile(filepath.Join(cgDir, "net_cls.classid"), []byte(cgID), 0o644) != nil ||
			os.WriteFile(filepath.Join(cgDir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0o644) != nil {
			return nil, errors.New("core_cgroup_unavailable")
		}
	}

	table := g.uciGet(ctx, "routing", "tproxy_route_table", "11900")
	pref := g.uciGet(ctx, "routing", "tproxy_rule_pref", "11900")
	mark := g.uciGet(ctx, "routing", "tproxy_fw_mark", "0x40000000")
	mask := g.uciGet(ctx, "routing", "tproxy_fw_mask", "0x40000000")
	tNum, err := strconv.Atoi(table)
	if err != nil || tNum < 1 || tNum == 253 || tNum == 254 || tNum == 255 ||
		!regexp.MustCompile(`^[0-9]+$`).MatchString(pref) ||
		!regexp.MustCompile(`^0x[0-9A-Fa-f]+$`).MatchString(mark) ||
		!regexp.MustCompile(`^0x[0-9A-Fa-f]+$`).MatchString(mask) {
		return nil, errors.New("invalid_routing_identity")
	}

	families := []int{}
	if g.uciBool(ctx, "proxy", "ipv4_proxy") {
		families = append(families, 4)
	}
	if g.uciBool(ctx, "proxy", "ipv6_proxy") {
		families = append(families, 6)
	}
	prefPat := regexp.MustCompile(`(^|\n)` + regexp.QuoteMeta(pref) + `:`)
	for _, fam := range families {
		fStr := "-" + strconv.Itoa(fam)
		rules, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "rule", "show")
		routes, rerr := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "route", "show", "table", table)
		if err != nil || !isAbsentTableOrEmpty(routes, rerr) || strings.Contains(string(rules), "lookup "+table) ||
			prefPat.Match(rules) {
			return nil, errors.New("route_owner_conflict")
		}
	}

	nftBytes, err := g.cfg.Runner.Run(ctx, g.cfg.UtplBin, "-S", filepath.Join(g.cfg.NikkiAssets, "hijack.ut"))
	if err != nil {
		return nil, errors.New("invalid_interception_rules")
	}
	nftPath := filepath.Join(g.cfg.StateDir, "rules.nft")
	if err := atomicWriteFile(nftPath, nftBytes, 0o600); err != nil {
		return nil, errors.New("invalid_interception_rules")
	}
	if _, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "-c", "-f", nftPath); err != nil {
		return nil, errors.New("invalid_interception_rules")
	}

	var throwRoutes []string
	if slices.Contains(families, 4) {
		throwRoutes = g.lanIPv4Subnets(ctx)
	}
	own := ownershipState{
		Service: g.cfg.ServiceName, CorePID: pid, Table: table, Pref: pref, Mark: mark, Mask: mask,
		Families: families, ThrowRoutes: throwRoutes, Bridge: map[string]string{},
	}
	for _, fam := range families {
		name := "net.bridge.bridge-nf-call-iptables"
		if fam == 6 {
			name = "net.bridge.bridge-nf-call-ip6tables"
		}
		if out, err := g.cfg.Runner.Run(ctx, g.cfg.SysctlBin, "-e", "-n", name); err == nil && strings.TrimSpace(string(out)) == "1" {
			own.Bridge[name] = "1"
		}
	}
	if err := policy.AtomicWriteJSON(g.ownershipPath(), own); err != nil {
		return nil, errors.New("ownership_write_failed")
	}

	rollback := func() {
		_ = g.cleanupLocked(ctx)
	}
	for name := range own.Bridge {
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.SysctlBin, "-q", "-w", name+"=0"); err != nil {
			rollback()
			return nil, errors.New("interception_start_failed")
		}
	}
	fwMarkMask := mark + "/" + mask
	for _, fam := range families {
		fStr := "-" + strconv.Itoa(fam)
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "route", "add", "local", "default", "dev", "lo", "table", table); err != nil {
			rollback()
			return nil, errors.New("interception_start_failed")
		}
		if fam == 4 {
			for _, cidr := range throwRoutes {
				if _, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, "-4", "route", "add", "throw", cidr, "table", table); err != nil {
					rollback()
					return nil, errors.New("interception_start_failed")
				}
			}
		}
		if _, err := g.cfg.Runner.Run(ctx, g.cfg.IPBin, fStr, "rule", "add", "pref", pref, "fwmark", fwMarkMask, "table", table); err != nil {
			rollback()
			return nil, errors.New("interception_start_failed")
		}
	}
	if _, err := g.cfg.Runner.Run(ctx, g.cfg.NftBin, "-f", nftPath); err != nil {
		rollback()
		return nil, errors.New("interception_start_failed")
	}
	st := g.Status(ctx)
	if !boolVal(st["ready"]) {
		rollback()
		return nil, errors.New("interception_start_failed")
	}
	return st, nil
}

func (g *Gateway) Reconcile(ctx context.Context) (map[string]any, error) {
	_, running, _ := g.processState(ctx)
	if !running {
		if err := g.Cleanup(ctx); err != nil {
			return nil, err
		}
		return g.Status(ctx), nil
	}
	return g.Attach(ctx)
}

func (g *Gateway) Watch(ctx context.Context) error {
	lastReady := false
	var hangSince time.Time
	initial := g.Status(ctx)
	if !(boolVal(initial["core_running"]) && !boolVal(initial["ready"]) && boolVal(initial["attached"])) {
		_, _ = g.Reconcile(ctx)
	}
	interval := g.watchInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			st := g.Status(ctx)
			coreRun := boolVal(st["core_running"])
			ready := boolVal(st["ready"])
			attached := boolVal(st["attached"])
			clean := boolVal(st["clean"])
			if coreRun && !ready && attached {
				if hangSince.IsZero() {
					hangSince = time.Now()
				}
				if time.Since(hangSince) >= g.cfg.HangGrace {
					if err := g.failOpenHungCore(ctx); err != nil {
						return err
					}
					hangSince = time.Time{}
					lastReady = false
				}
				continue
			}
			hangSince = time.Time{}
			if (coreRun && !ready) || (!coreRun && (!clean || attached)) {
				_, _ = g.Reconcile(ctx)
				lastReady = boolVal(g.Status(ctx)["ready"])
			} else if ready != lastReady {
				lastReady = ready
			}
		}
	}
}

func collectSuccessNameserverPolicies(source map[string]any) map[string]any {
	out := map[string]any{}
	dnsMap, _ := source["dns"].(map[string]any)
	policies, _ := dnsMap["nameserver-policy"].(map[string]any)
	for host, value := range policies {
		if policyValue, ok := value.(string); ok && strings.EqualFold(strings.TrimSpace(policyValue), "rcode://success") {
			out[host] = policyValue
		}
	}
	return out
}

func preserveSuccessPoliciesForHosts(profile map[string]any, preserved map[string]any) {
	hosts, _ := profile["hosts"].(map[string]any)
	for host := range preserved {
		if _, ok := hosts[host]; !ok {
			delete(preserved, host)
		}
	}
}

func (g *Gateway) failOpenHungCore(ctx context.Context) error {
	err := g.withLock(func() error {
		cleanupErr := g.cleanupLocked(ctx)
		_, stopErr := g.cfg.Runner.Run(ctx, "/etc/init.d/"+g.cfg.ServiceName, "stop")
		return errors.Join(cleanupErr, stopErr)
	})
	if err != nil {
		return fmt.Errorf("hung_core_fail_open_failed: %w", err)
	}
	return nil
}

func UnixHTTPClient(sockPath string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", sockPath)
			},
		},
	}
}

func ParseYAMLOrJSON(b []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, errors.New("empty document")
	}
	var jm map[string]any
	if err := json.Unmarshal(b, &jm); err == nil && jm != nil {
		return jm, nil
	}
	var raw any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	norm := normalizeAny(raw)
	m, ok := norm.(map[string]any)
	if !ok {
		return nil, errors.New("expected mapping")
	}
	return m, nil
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

func deepMerge(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	maps.Copy(out, base)
	for k, v := range overlay {
		if om, ok := v.(map[string]any); ok {
			if bm, ok2 := out[k].(map[string]any); ok2 {
				out[k] = deepMerge(bm, om)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func atomicWriteFile(path string, b []byte, mode os.FileMode) error {
	if err := ensurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nf-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func isAbsentTableOrEmpty(routes []byte, err error) bool {
	trimmed := strings.TrimSpace(string(routes))
	if err == nil {
		return trimmed == ""
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "fib table does not exist") || strings.Contains(lower, "no such table")
}
