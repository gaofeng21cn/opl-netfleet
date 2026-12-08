package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

type NetworkPolicyItem struct {
	Match       string   `json:"match"`
	Domain      string   `json:"domain"`
	Nameservers []string `json:"nameservers"`
}

type NetworkLANRule struct {
	ID      string   `json:"id"`
	Enabled bool     `json:"enabled"`
	IPv4    []string `json:"ipv4"`
	IPv6    []string `json:"ipv6"`
	MAC     []string `json:"mac"`
	Proxy   bool     `json:"proxy"`
	DNS     bool     `json:"dns"`
}

type NetworkCredential struct {
	ID                 string `json:"id"`
	Username           string `json:"username"`
	Password           string `json:"password,omitempty"`
	PasswordConfigured bool   `json:"password_configured"`
}

type NetworkSettings struct {
	DNS struct {
		Nameservers        []string            `json:"nameservers"`
		DefaultNameservers []string            `json:"default_nameservers"`
		ProxyNameservers   []string            `json:"proxy_nameservers"`
		DirectNameservers  []string            `json:"direct_nameservers"`
		Policies           []NetworkPolicyItem `json:"policies"`
		ProxyPolicies      []NetworkPolicyItem `json:"proxy_policies"`
	} `json:"dns"`
	Router struct {
		Enabled bool `json:"enabled"`
	} `json:"router"`
	LAN struct {
		Enabled    bool             `json:"enabled"`
		Interfaces []string         `json:"interfaces"`
		Rules      []NetworkLANRule `json:"rules"`
	} `json:"lan"`
	Listeners struct {
		MixedPort             int                 `json:"mixed_port"`
		HTTPPort              int                 `json:"http_port"`
		SOCKSPort             int                 `json:"socks_port"`
		AuthenticationEnabled bool                `json:"authentication_enabled"`
		Credentials           []NetworkCredential `json:"credentials"`
	} `json:"listeners"`
	Advanced map[string]any `json:"advanced"`
}

type advancedFieldSpec struct {
	ID      string   `json:"id"`
	UCIKey  string   `json:"-"`
	Label   string   `json:"label"`
	Group   string   `json:"group"`
	Kind    string   `json:"kind"`
	Options []string `json:"options,omitempty"`
	Min     *int     `json:"min,omitempty"`
	Max     *int     `json:"max,omitempty"`
}

var openwrtAdvancedSpecs = []advancedFieldSpec{
	{ID: "geodata_loader", UCIKey: "geodata_loader", Label: "GeoData 加载器", Group: "规则数据", Kind: "enum", Options: []string{"memconservative", "standard"}},
	{ID: "geoip_format", UCIKey: "geoip_format", Label: "GeoIP 格式", Group: "规则数据", Kind: "enum", Options: []string{"mrs", "dat"}},
	{ID: "geox_auto_update", UCIKey: "geox_auto_update", Label: "自动更新 GeoX", Group: "规则数据", Kind: "bool"},
	{ID: "geox_update_interval", UCIKey: "geox_update_interval", Label: "GeoX 更新周期（小时）", Group: "规则数据", Kind: "int"},
	{ID: "ipv6", UCIKey: "ipv6", Label: "IPv6 代理支持", Group: "基础设置", Kind: "bool"},
	{ID: "allow_lan", UCIKey: "allow_lan", Label: "允许局域网接入", Group: "基础设置", Kind: "bool"},
	{ID: "log_level", UCIKey: "log_level", Label: "Mihomo 日志级别", Group: "基础设置", Kind: "enum", Options: []string{"debug", "info", "warning", "error", "silent"}},
	{ID: "unify_delay", UCIKey: "unify_delay", Label: "统一延迟测量", Group: "连接与延迟", Kind: "bool"},
	{ID: "tcp_concurrent", UCIKey: "tcp_concurrent", Label: "TCP 并发连接", Group: "连接与延迟", Kind: "bool"},
	{ID: "sniffer", UCIKey: "sniffer", Label: "域名嗅探（Sniffer）", Group: "连接与延迟", Kind: "bool"},
	{ID: "dns_mode", UCIKey: "dns_mode", Label: "DNS 增强模式", Group: "DNS 高级", Kind: "enum", Options: []string{"redir-host", "fake-ip"}},
	{ID: "fake_ip_range", UCIKey: "fake_ip_range", Label: "Fake-IP 网段", Group: "DNS 高级", Kind: "text"},
}

type networkUCISection struct {
	Kind    string
	Name    string
	Options map[string]string
	Lists   map[string][]string
}

func (d *Daemon) networkGet(ctx context.Context) map[string]any {
	backend := d.plat.BackendKind()
	if backend != "native-mihomo" {
		return map[string]any{
			"available": false,
			"backend":   backend,
			"reason":    "native_backend_required",
		}
	}
	settings, preservedDNS, preservedProxy, subDNSCount, explanation := d.readNetworkSettings(ctx)
	ifaces := d.listNetworkInterfaces(ctx)
	rev := networkSettingsRevision(settings)
	gw := d.plat.Gateway.Status(ctx)
	fieldsOut := make([]map[string]any, 0, len(openwrtAdvancedSpecs))
	for _, spec := range openwrtAdvancedSpecs {
		item := map[string]any{
			"id":    spec.ID,
			"label": spec.Label,
			"group": spec.Group,
			"kind":  spec.Kind,
		}
		if len(spec.Options) > 0 {
			item["options"] = spec.Options
		}
		fieldsOut = append(fieldsOut, item)
	}
	return map[string]any{
		"available": true,
		"backend":   backend,
		"running":   boolVal(gw["ready"]),
		"revision":  rev,
		"settings":  settings,
		"resources": map[string]any{
			"interfaces":                   ifaces,
			"preserved_dns_policy_count":   preservedDNS,
			"preserved_proxy_policy_count": preservedProxy,
			"subscription_dns_count":       subDNSCount,
			"advanced_fields":              fieldsOut,
		},
		"explanation": explanation,
	}
}

func (d *Daemon) readNetworkSettings(ctx context.Context) (NetworkSettings, int, int, int, []map[string]any) {
	var s NetworkSettings
	s.DNS.Nameservers = []string{}
	s.DNS.DefaultNameservers = []string{}
	s.DNS.ProxyNameservers = []string{}
	s.DNS.DirectNameservers = []string{}
	s.DNS.Policies = []NetworkPolicyItem{}
	s.DNS.ProxyPolicies = []NetworkPolicyItem{}
	s.LAN.Interfaces = []string{}
	s.LAN.Rules = []NetworkLANRule{}
	s.Listeners.Credentials = []NetworkCredential{}
	s.Advanced = map[string]any{}

	gw := d.plat.Gateway
	s.Router.Enabled = gw.uciGet(ctx, "proxy", "router_proxy", "1") == "1"
	s.LAN.Enabled = gw.uciGet(ctx, "proxy", "lan_proxy", "1") == "1"
	s.LAN.Interfaces = strings.Fields(gw.uciGet(ctx, "proxy", "lan_inbound_interface", "lan"))
	if len(s.LAN.Interfaces) == 0 {
		s.LAN.Interfaces = []string{"lan"}
	}
	s.Listeners.MixedPort = toInt(gw.uciGet(ctx, "mixin", "mixed_port", "7890"))
	s.Listeners.HTTPPort = toInt(gw.uciGet(ctx, "mixin", "http_port", "0"))
	s.Listeners.SOCKSPort = toInt(gw.uciGet(ctx, "mixin", "socks_port", "0"))
	s.Listeners.AuthenticationEnabled = gw.uciGet(ctx, "mixin", "authentication", "0") == "1"

	out, _ := d.plat.Runner.Run(ctx, gw.cfg.UCIBin, "-q", "show", "netfleet")
	sections := parseUCISections(string(out))

	preservedDNS, preservedProxy, subDNSCount := 0, 0, 0
	for _, sec := range sections {
		switch sec.Kind {
		case "nameserver":
			if sec.Options["enabled"] == "0" {
				continue
			}
			vals := sec.Lists["nameserver"]
			if len(vals) == 0 && sec.Options["nameserver"] != "" {
				vals = strings.Fields(sec.Options["nameserver"])
			}
			switch sec.Options["type"] {
			case "nameserver":
				s.DNS.Nameservers = append(s.DNS.Nameservers, vals...)
			case "default-nameserver":
				s.DNS.DefaultNameservers = append(s.DNS.DefaultNameservers, vals...)
			case "proxy-server-nameserver":
				s.DNS.ProxyNameservers = append(s.DNS.ProxyNameservers, vals...)
			case "direct-nameserver":
				s.DNS.DirectNameservers = append(s.DNS.DirectNameservers, vals...)
			}
		case "nameserver_policy":
			if sec.Options["enabled"] == "0" {
				continue
			}
			matcher := sec.Options["matcher"]
			if strings.HasPrefix(matcher, "geosite:") || strings.HasPrefix(matcher, "rule-set:") {
				preservedDNS++
				continue
			}
			matchKind, domain := parseUCIDomainMatcher(matcher)
			s.DNS.Policies = append(s.DNS.Policies, NetworkPolicyItem{
				Match: matchKind, Domain: domain, Nameservers: nonNilList(sec.Lists["nameserver"]),
			})
		case "proxy_server_nameserver_policy":
			if sec.Options["enabled"] == "0" {
				continue
			}
			matcher := sec.Options["matcher"]
			if strings.HasPrefix(matcher, "geosite:") || strings.HasPrefix(matcher, "rule-set:") {
				preservedProxy++
				continue
			}
			matchKind, domain := parseUCIDomainMatcher(matcher)
			s.DNS.ProxyPolicies = append(s.DNS.ProxyPolicies, NetworkPolicyItem{
				Match: matchKind, Domain: domain, Nameservers: nonNilList(sec.Lists["nameserver"]),
			})
		case "lan_access_control":
			s.LAN.Rules = append(s.LAN.Rules, NetworkLANRule{
				ID:      sec.Name,
				Enabled: sec.Options["enabled"] != "0",
				IPv4:    nonNilList(sec.Lists["ipv4"]),
				IPv6:    nonNilList(sec.Lists["ipv6"]),
				MAC:     nonNilList(sec.Lists["mac"]),
				Proxy:   sec.Options["proxy"] != "0",
				DNS:     sec.Options["dns"] != "0",
			})
		case "authentication":
			s.Listeners.Credentials = append(s.Listeners.Credentials, NetworkCredential{
				ID:                 sec.Name,
				Username:           sec.Options["username"],
				PasswordConfigured: sec.Options["password"] != "",
			})
		}
	}

	if d.manifest != nil {
		seenHosts := map[string]bool{}
		for _, n := range d.manifest.Nodes {
			if n.Server != "" && !seenHosts[n.Server] && net.ParseIP(n.Server) == nil {
				seenHosts[n.Server] = true
				subDNSCount++
			}
		}
	}

	gwActive := boolVal(gw.Status(ctx)["ready"])
	explanations := make([]map[string]any, 0, len(openwrtAdvancedSpecs))
	for _, spec := range openwrtAdvancedSpecs {
		raw := strings.TrimSpace(gw.uciGet(ctx, "mixin", spec.UCIKey, ""))
		var val any
		src := "core_default"
		if raw != "" {
			src = "override"
			switch spec.Kind {
			case "bool":
				val = raw == "1" || strings.EqualFold(raw, "true")
			case "int":
				if n, err := strconv.Atoi(raw); err == nil {
					val = n
				}
			default:
				val = raw
			}
		}
		s.Advanced[spec.ID] = val
		explanations = append(explanations, map[string]any{
			"id":         spec.ID,
			"source":     src,
			"configured": val,
			"active":     gwActive,
			"running":    val,
		})
	}
	return s, preservedDNS, preservedProxy, subDNSCount, explanations
}

func (d *Daemon) networkValidate(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	if d.plat.BackendKind() != "native-mihomo" {
		return nil, errors.New("native_backend_required")
	}
	var req struct {
		Revision string          `json:"revision"`
		Settings NetworkSettings `json:"settings"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("network_invalid")
	}
	cur, _, _, _, _ := d.readNetworkSettings(ctx)
	curRev := networkSettingsRevision(cur)
	if req.Revision != "" && req.Revision != curRev {
		return nil, errors.New("network_revision_conflict")
	}
	if errs := validateNetworkSettings(req.Settings, d.listNetworkInterfaces(ctx)); len(errs) > 0 {
		return map[string]any{"valid": false, "errors": errs}, errors.New("network_invalid")
	}
	changes := diffNetworkSettings(cur, req.Settings)
	return map[string]any{
		"valid":            true,
		"revision":         networkSettingsRevision(req.Settings),
		"restart_required": len(changes) > 0,
		"changes":          changes,
	}, nil
}

func (d *Daemon) networkApply(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	if d.plat.BackendKind() != "native-mihomo" {
		return nil, errors.New("native_backend_required")
	}
	var req struct {
		Revision string          `json:"revision"`
		Settings NetworkSettings `json:"settings"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("network_invalid")
	}
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	cur, _, _, _, _ := d.readNetworkSettings(ctx)
	curRev := networkSettingsRevision(cur)
	if req.Revision != "" && req.Revision != curRev {
		return nil, errors.New("network_revision_conflict")
	}
	if errs := validateNetworkSettings(req.Settings, d.listNetworkInterfaces(ctx)); len(errs) > 0 {
		return nil, errors.New("network_invalid")
	}

	uciPath := "/etc/config/netfleet"
	backup, _ := os.ReadFile(uciPath)
	if err := d.writeNetworkUCI(ctx, cur, req.Settings); err != nil {
		if len(backup) > 0 {
			_ = atomicWriteFile(uciPath, backup, 0o600)
			_, _, _ = backup, uciPath, d.restoreNetworkUCI(ctx, backup)
		}
		return nil, err
	}
	if _, err := d.plat.Gateway.RenderProfile(ctx); err != nil {
		_ = d.restoreNetworkUCI(ctx, backup)
		return nil, fmt.Errorf("network_runtime_profile_invalid: %w", err)
	}
	if d.isRuntimeActive(ctx) {
		d.mu.Lock()
		p, _, rerr := d.store.Read()
		d.mu.Unlock()
		if rerr != nil {
			_ = d.restoreNetworkUCI(ctx, backup)
			return nil, rerr
		}
		if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), p, true); err != nil {
			_ = d.restoreNetworkUCI(ctx, backup)
			return nil, fmt.Errorf("network_effective_mismatch: %w", err)
		}
	}
	d.apiSrv.EmitEvent("network.updated", "网络接入配置已更新", nil)
	return map[string]any{"applied": true, "revision": networkSettingsRevision(req.Settings)}, nil
}

func (d *Daemon) restoreNetworkUCI(ctx context.Context, backup []byte) error {
	if len(backup) == 0 {
		return nil
	}
	if err := atomicWriteFile("/etc/config/netfleet", backup, 0o600); err != nil {
		return err
	}
	_, err := d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "commit", "netfleet")
	return err
}

func (d *Daemon) writeNetworkUCI(ctx context.Context, cur, next NetworkSettings) error {
	uciBin := d.plat.Gateway.cfg.UCIBin
	runUCI := func(args ...string) error {
		_, err := d.plat.Runner.Run(ctx, uciBin, args...)
		return err
	}
	_ = runUCI("set", "netfleet.proxy.router_proxy="+boolToUCI(next.Router.Enabled))
	_ = runUCI("set", "netfleet.proxy.lan_proxy="+boolToUCI(next.LAN.Enabled))
	_ = runUCI("delete", "netfleet.proxy.lan_inbound_interface")
	for _, iface := range next.LAN.Interfaces {
		_ = runUCI("add_list", "netfleet.proxy.lan_inbound_interface="+iface)
	}
	_ = runUCI("set", fmt.Sprintf("netfleet.mixin.mixed_port=%d", next.Listeners.MixedPort))
	_ = runUCI("set", fmt.Sprintf("netfleet.mixin.http_port=%d", next.Listeners.HTTPPort))
	_ = runUCI("set", fmt.Sprintf("netfleet.mixin.socks_port=%d", next.Listeners.SOCKSPort))
	_ = runUCI("set", "netfleet.mixin.authentication="+boolToUCI(next.Listeners.AuthenticationEnabled))

	for _, spec := range openwrtAdvancedSpecs {
		val, exists := next.Advanced[spec.ID]
		if !exists || val == nil || fmt.Sprint(val) == "" {
			_ = runUCI("delete", "netfleet.mixin."+spec.UCIKey)
			continue
		}
		switch spec.Kind {
		case "bool":
			b, _ := val.(bool)
			_ = runUCI("set", "netfleet.mixin."+spec.UCIKey+"="+boolToUCI(b))
		default:
			_ = runUCI("set", "netfleet.mixin."+spec.UCIKey+"="+fmt.Sprint(val))
		}
	}

	// Preserve existing passwords when Password is omitted during edit.
	out, _ := d.plat.Runner.Run(ctx, uciBin, "-q", "show", "netfleet")
	existingAuthPass := map[string]string{}
	for _, sec := range parseUCISections(string(out)) {
		if sec.Kind == "authentication" {
			existingAuthPass[sec.Name] = sec.Options["password"]
		}
	}
	for _, kind := range []string{"nameserver", "nameserver_policy", "proxy_server_nameserver_policy", "lan_access_control", "authentication"} {
		for {
			if err := runUCI("delete", "netfleet.@"+kind+"[0]"); err != nil {
				break
			}
		}
	}
	writeNS := func(typ string, vals []string) {
		if len(vals) == 0 {
			return
		}
		_ = runUCI("add", "netfleet", "nameserver")
		_ = runUCI("set", "netfleet.@nameserver[-1].enabled=1")
		_ = runUCI("set", "netfleet.@nameserver[-1].type="+typ)
		for _, v := range vals {
			_ = runUCI("add_list", "netfleet.@nameserver[-1].nameserver="+v)
		}
	}
	writeNS("nameserver", next.DNS.Nameservers)
	writeNS("default-nameserver", next.DNS.DefaultNameservers)
	writeNS("proxy-server-nameserver", next.DNS.ProxyNameservers)
	writeNS("direct-nameserver", next.DNS.DirectNameservers)
	for _, pol := range next.DNS.Policies {
		matcher := pol.Domain
		if pol.Match == "suffix" && !strings.HasPrefix(matcher, "+.") {
			matcher = "+." + matcher
		}
		_ = runUCI("add", "netfleet", "nameserver_policy")
		_ = runUCI("set", "netfleet.@nameserver_policy[-1].enabled=1")
		_ = runUCI("set", "netfleet.@nameserver_policy[-1].matcher="+matcher)
		for _, v := range pol.Nameservers {
			_ = runUCI("add_list", "netfleet.@nameserver_policy[-1].nameserver="+v)
		}
	}
	for _, pol := range next.DNS.ProxyPolicies {
		matcher := pol.Domain
		if pol.Match == "suffix" && !strings.HasPrefix(matcher, "+.") {
			matcher = "+." + matcher
		}
		_ = runUCI("add", "netfleet", "proxy_server_nameserver_policy")
		_ = runUCI("set", "netfleet.@proxy_server_nameserver_policy[-1].enabled=1")
		_ = runUCI("set", "netfleet.@proxy_server_nameserver_policy[-1].matcher="+matcher)
		for _, v := range pol.Nameservers {
			_ = runUCI("add_list", "netfleet.@proxy_server_nameserver_policy[-1].nameserver="+v)
		}
	}
	for _, rule := range next.LAN.Rules {
		_ = runUCI("add", "netfleet", "lan_access_control")
		_ = runUCI("set", "netfleet.@lan_access_control[-1].enabled="+boolToUCI(rule.Enabled))
		_ = runUCI("set", "netfleet.@lan_access_control[-1].proxy="+boolToUCI(rule.Proxy))
		_ = runUCI("set", "netfleet.@lan_access_control[-1].dns="+boolToUCI(rule.DNS))
		for _, x := range rule.IPv4 {
			_ = runUCI("add_list", "netfleet.@lan_access_control[-1].ipv4="+x)
		}
		for _, x := range rule.IPv6 {
			_ = runUCI("add_list", "netfleet.@lan_access_control[-1].ipv6="+x)
		}
		for _, x := range rule.MAC {
			_ = runUCI("add_list", "netfleet.@lan_access_control[-1].mac="+x)
		}
	}
	for _, cred := range next.Listeners.Credentials {
		pass := cred.Password
		if pass == "" {
			pass = existingAuthPass[cred.ID]
		}
		_ = runUCI("add", "netfleet", "authentication")
		_ = runUCI("set", "netfleet.@authentication[-1].enabled=1")
		_ = runUCI("set", "netfleet.@authentication[-1].username="+cred.Username)
		_ = runUCI("set", "netfleet.@authentication[-1].password="+pass)
	}
	_ = cur
	return runUCI("commit", "netfleet")
}

func validateNetworkSettings(s NetworkSettings, ifaces []map[string]any) []map[string]string {
	errs := []map[string]string{}
	addErr := func(field, reason string) { errs = append(errs, map[string]string{"field": field, "reason": reason}) }
	seenPort := map[int]bool{}
	for _, p := range []int{s.Listeners.MixedPort, s.Listeners.HTTPPort, s.Listeners.SOCKSPort} {
		if p < 0 || p > 65535 {
			addErr("listeners", "invalid_or_reserved_port")
		} else if p > 0 {
			if seenPort[p] {
				addErr("listeners", "invalid_or_reserved_port")
			}
			seenPort[p] = true
		}
	}
	if s.Listeners.MixedPort <= 0 && s.Listeners.HTTPPort <= 0 {
		addErr("listeners", "http_probe_listener_required")
	}
	if len(s.LAN.Interfaces) == 0 && s.LAN.Enabled {
		addErr("lan.interfaces", "interface_required")
	}
	knownIfaces := map[string]bool{}
	for _, item := range ifaces {
		if name, _ := item["name"].(string); name != "" {
			knownIfaces[name] = true
		}
	}
	if len(knownIfaces) > 0 {
		for _, iface := range s.LAN.Interfaces {
			if !knownIfaces[iface] {
				addErr("lan.interfaces", "unknown_interface")
			}
		}
	}
	if s.Listeners.AuthenticationEnabled {
		if len(s.Listeners.Credentials) == 0 {
			addErr("listeners.credentials", "credential_required")
		}
		seenUser := map[string]bool{}
		for _, c := range s.Listeners.Credentials {
			if strings.TrimSpace(c.Username) == "" || seenUser[c.Username] {
				addErr("listeners.credentials", "invalid_username")
			}
			seenUser[c.Username] = true
			if c.Password == "" && !c.PasswordConfigured {
				addErr("listeners.credentials", "password_required")
			}
		}
	}
	return errs
}

func diffNetworkSettings(a, b NetworkSettings) []map[string]any {
	changes := []map[string]any{}
	add := func(cat, label string, before, after any, inherited bool) {
		changes = append(changes, map[string]any{"category": cat, "label": label, "before": before, "after": after, "inherited": inherited})
	}
	if strings.Join(a.DNS.Nameservers, ",") != strings.Join(b.DNS.Nameservers, ",") {
		add("network", "常规 DNS", a.DNS.Nameservers, b.DNS.Nameservers, false)
	}
	if a.Router.Enabled != b.Router.Enabled {
		add("network", "路由器本机代理", a.Router.Enabled, b.Router.Enabled, false)
	}
	if a.LAN.Enabled != b.LAN.Enabled {
		add("network", "局域网设备代理", a.LAN.Enabled, b.LAN.Enabled, false)
	}
	if a.Listeners.MixedPort != b.Listeners.MixedPort {
		add("network", "混合代理端口", a.Listeners.MixedPort, b.Listeners.MixedPort, false)
	}
	if a.Listeners.HTTPPort != b.Listeners.HTTPPort {
		add("network", "HTTP 代理端口", a.Listeners.HTTPPort, b.Listeners.HTTPPort, false)
	}
	if a.Listeners.SOCKSPort != b.Listeners.SOCKSPort {
		add("network", "SOCKS 代理端口", a.Listeners.SOCKSPort, b.Listeners.SOCKSPort, false)
	}
	for _, spec := range openwrtAdvancedSpecs {
		va, vb := a.Advanced[spec.ID], b.Advanced[spec.ID]
		if fmt.Sprint(va) != fmt.Sprint(vb) {
			add("advanced", spec.Label, va, vb, vb == nil)
		}
	}
	return changes
}

func (d *Daemon) listNetworkInterfaces(ctx context.Context) []map[string]any {
	out, err := d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UBUSBin, "call", "network.interface", "dump")
	if err == nil {
		var parsed struct {
			Interface []struct {
				Interface string `json:"interface"`
				Up        bool   `json:"up"`
			} `json:"interface"`
		}
		if json.Unmarshal(out, &parsed) == nil && len(parsed.Interface) > 0 {
			res := make([]map[string]any, 0, len(parsed.Interface))
			for _, it := range parsed.Interface {
				if it.Interface == "" || it.Interface == "loopback" {
					continue
				}
				res = append(res, map[string]any{"name": it.Interface, "up": it.Up})
			}
			if len(res) > 0 {
				return res
			}
		}
	}
	return []map[string]any{{"name": "lan", "up": true}}
}

func splitUCITokens(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var tokens []string
	var cur strings.Builder
	hasToken := false
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
		case inDouble:
			if ch == '"' {
				inDouble = false
			} else if ch == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else {
				cur.WriteByte(ch)
			}
		default:
			if ch == '\'' {
				inSingle = true
				hasToken = true
			} else if ch == '"' {
				inDouble = true
				hasToken = true
			} else if ch == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				hasToken = true
			} else if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				if hasToken {
					tokens = append(tokens, cur.String())
					cur.Reset()
					hasToken = false
				}
			} else {
				cur.WriteByte(ch)
				hasToken = true
			}
		}
	}
	if hasToken {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func parseUCISections(output string) []*networkUCISection {
	order := []*networkUCISection{}
	byName := map[string]*networkUCISection{}
	ensure := func(secName string) *networkUCISection {
		if s, ok := byName[secName]; ok {
			return s
		}
		s := &networkUCISection{Name: secName, Options: map[string]string{}, Lists: map[string][]string{}}
		byName[secName] = s
		order = append(order, s)
		return s
	}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "netfleet.") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		lhs := line[len("netfleet."):eq]
		rawRHS := strings.TrimSpace(line[eq+1:])
		tokens := splitUCITokens(rawRHS)
		parts := strings.Split(lhs, ".")
		switch len(parts) {
		case 1:
			sec := ensure(parts[0])
			if len(tokens) > 0 {
				sec.Kind = tokens[0]
			} else {
				sec.Kind = unquoteUCI(rawRHS)
			}
		case 2:
			sec := ensure(parts[0])
			if sec.Kind == "" {
				sec.Kind = inferKind(parts[0])
			}
			switch len(tokens) {
			case 0:
				sec.Options[parts[1]] = unquoteUCI(rawRHS)
			case 1:
				sec.Options[parts[1]] = tokens[0]
				sec.Lists[parts[1]] = tokens
			default:
				sec.Options[parts[1]] = strings.Join(tokens, " ")
				sec.Lists[parts[1]] = tokens
			}
		}
	}
	return order
}

func inferKind(name string) string {
	for _, kind := range []string{"nameserver_policy", "proxy_server_nameserver_policy", "nameserver", "lan_access_control", "router_access_control", "authentication"} {
		if strings.HasPrefix(name, "@"+kind) || name == kind {
			return kind
		}
	}
	return name
}

func parseUCIDomainMatcher(m string) (string, string) {
	if strings.HasPrefix(m, "+.") {
		return "suffix", strings.TrimPrefix(m, "+.")
	}
	return "exact", m
}

func boolToUCI(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func nonNilList(xs []string) []string {
	if len(xs) == 0 {
		return []string{}
	}
	return xs
}

func networkSettingsRevision(s NetworkSettings) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}
