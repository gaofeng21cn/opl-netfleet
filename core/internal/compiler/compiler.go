package compiler

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"gopkg.in/yaml.v3"
)

const PseudoProxyFilter = `(?i)^(DIRECT|REJECT|PASS|GLOBAL|COMPATIBLE|BLOCK|DIRECT\s*\(.*\))$`

type ProxyNode struct {
	Name       string         `json:"name" yaml:"name"`
	Type       string         `json:"type" yaml:"type"`
	Server     string         `json:"server" yaml:"server"`
	Port       int            `json:"port,omitempty" yaml:"port,omitempty"`
	Raw        map[string]any `json:"-" yaml:"-"`
	ProviderID string         `json:"provider_id,omitempty"`
	RegionID   string         `json:"region_id,omitempty"`
	Role       string         `json:"role,omitempty"`
	Billing    string         `json:"billing,omitempty"`
	UID        string         `json:"uid,omitempty"`
	DelayMS    int            `json:"delay_ms,omitempty"`
}

type Subscription struct {
	ProviderID      string
	Section         string
	Path            string
	Digest          string
	Nodes           []ProxyNode
	Quota           policy.Quota
	ProxyDNS        []string
	ProxyDNSPolicy  map[string][]string
	NormalDNSPolicy map[string][]string
}

type Source struct {
	ProviderID      string
	Section         string
	Path            string
	Content         []byte
	Digest          string
	Nodes           []ProxyNode
	Quota           policy.Quota
	ProxyDNS        []string
	ProxyDNSPolicy  map[string][]string
	NormalDNSPolicy map[string][]string
}

type CompileOptions struct {
	Policy                   policy.PolicyDocumentV3
	Base                     policy.BaseBundle
	BuiltinProbes            *prober.ProbePackage
	Sources                  []Source
	OutputDir                string
	ProbeVersion             string
	ControllerAddr           string
	ControllerSecret         string
	MixedPort                int
	MaxProbeSlots            int
	OmitProbeListeners       bool
	PruneUnusedRuleProviders bool
	ExistingSlots            []ProbeSlot
	Now                      func() time.Time
	PseudoProxyFilter        string
}

type Manifest struct {
	Schema            string              `json:"schema"`
	Version           int                 `json:"version"`
	PolicySHA         string              `json:"policy_sha256"`
	ArtifactSHA       string              `json:"artifact_sha256,omitempty"`
	BuiltByVersion    string              `json:"built_by_version,omitempty"`
	BuiltByCommit     string              `json:"built_by_commit,omitempty"`
	RuleBundleVersion string              `json:"rule_bundle_version,omitempty"`
	GeneratedAt       int64               `json:"generated_at"`
	Providers         []ManifestProvider  `json:"providers"`
	Nodes             []ManifestNode      `json:"nodes"`
	RouteUnits        []RouteUnit         `json:"route_units"`
	Groups            map[string]string   `json:"groups"`
	Slots             []ProbeSlot         `json:"probe_slots"`
	Rules             []string            `json:"rules,omitempty"`
	DNS               map[string][]string `json:"dns,omitempty"`
}

type ManifestProvider struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Role    string `json:"role"`
	Billing string `json:"billing,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Path    string `json:"path,omitempty"`
}

type ManifestNode struct {
	UID         string `json:"uid"`
	ProviderID  string `json:"provider_id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	RegionID    string `json:"region_id,omitempty"`
	Role        string `json:"role"`
	Billing     string `json:"billing,omitempty"`
	Server      string `json:"server,omitempty"`
	DelayMS     int    `json:"delay_ms,omitempty"`
}

type RouteUnit struct {
	ID                  string   `json:"route_unit_id"`
	EgressID            string   `json:"egress_id"`
	Name                string   `json:"name"`
	RequiredProbeIDs    []string `json:"required_probe_ids,omitempty"`
	AdvisoryProbeIDs    []string `json:"advisory_probe_ids,omitempty"`
	ServiceIDs          []string `json:"service_ids,omitempty"`
	Group               string   `json:"group"`
	Kind                string   `json:"kind"`
	FallbackRouteUnitID string   `json:"fallback_route_unit_id,omitempty"`
	Members             []string `json:"members,omitempty"`
}

type ProbeSlot struct {
	Name     string `json:"name"`
	Group    string `json:"group"`
	Port     int    `json:"port"`
	Password string `json:"password"`
}

type Compiled struct {
	Config   map[string]any
	YAML     []byte
	Manifest Manifest
}

func ParseSubscription(data []byte, providerID, section string) (Subscription, error) {
	var root any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return Subscription{}, fmt.Errorf("decode subscription: %w", err)
	}
	root = normalize(root)
	m, ok := root.(map[string]any)
	if !ok {
		return Subscription{}, fmt.Errorf("subscription must be an object")
	}
	s := Subscription{
		ProviderID:      providerID,
		Section:         section,
		Digest:          sha256Hex(data),
		ProxyDNSPolicy:  map[string][]string{},
		NormalDNSPolicy: map[string][]string{},
	}
	if dnsObj, ok := m["dns"].(map[string]any); ok {
		s.ProxyDNS = filterResolvers(stringList(dnsObj["proxy-server-nameserver"]))
		s.ProxyDNSPolicy = parseDNSPolicyMap(dnsObj["proxy-server-nameserver-policy"])
		s.NormalDNSPolicy = parseDNSPolicyMap(dnsObj["nameserver-policy"])
	}
	list, ok := m["proxies"].([]any)
	if !ok {
		return s, nil
	}
	for _, item := range list {
		pm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		node := ProxyNode{Raw: pm, ProviderID: providerID, Role: "primary"}
		hasPortRange := false
		for k, v := range pm {
			switch strings.ToLower(k) {
			case "name":
				node.Name = fmt.Sprint(v)
			case "type":
				node.Type = fmt.Sprint(v)
			case "server":
				node.Server = fmt.Sprint(v)
			case "port":
				node.Port = toInt(v)
			case "ports", "mport":
				if v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
					hasPortRange = true
				}
			}
		}
		if strings.TrimSpace(node.Name) == "" || strings.TrimSpace(node.Server) == "" || isInfoOrPseudoProxy(node.Name, node.Type, node.Server, node.Port, hasPortRange) {
			continue
		}
		node.UID = StableNodeUID(providerID, node.Name, node.Server, node.Port)
		s.Nodes = append(s.Nodes, node)
	}
	return s, nil
}

func ParseSubscriptionFile(path, providerID, section string) (Subscription, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Subscription{}, err
	}
	s, err := ParseSubscription(b, providerID, section)
	if err == nil {
		s.Path = path
	}
	return s, err
}

// SourceFromSubscription converts a parsed Subscription into a Compile Source.
func SourceFromSubscription(sub Subscription, role string, quota policy.Quota, content []byte) Source {
	if role == "" {
		role = "primary"
	}
	nodes := append([]ProxyNode(nil), sub.Nodes...)
	for i := range nodes {
		nodes[i].Role = role
	}
	return Source{
		ProviderID:      sub.ProviderID,
		Section:         sub.Section,
		Path:            sub.Path,
		Content:         content,
		Digest:          sub.Digest,
		Nodes:           nodes,
		Quota:           quota,
		ProxyDNS:        sub.ProxyDNS,
		ProxyDNSPolicy:  sub.ProxyDNSPolicy,
		NormalDNSPolicy: sub.NormalDNSPolicy,
	}
}

func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = normalize(v)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[fmt.Sprint(k)] = normalize(v)
		}
		return out
	case []any:
		for i, v := range x {
			x[i] = normalize(v)
		}
		return x
	default:
		return v
	}
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case uint64:
		return int(x)
	case float64:
		return int(x)
	case string:
		var i int
		_, _ = fmt.Sscan(x, &i)
		return i
	}
	return 0
}

const infoNodePattern = `剩余流量|距离下次重置|套餐到期|过期时间|到期时间|官网|群组|频道|客服|公告|说明|网址|地址|更新订阅|防失联|防迷路|仅能访问|仅访问官网|仅限官网|已到期|流量用完|请续费|续费后|续费使用|流量重置|重置剩余|过滤掉\s*\d+\s*条|traffic\s*reset|expire\s*date|days?\s*left|\b\d+(?:\.\d+)?\s*[KMGT]?B\s*\|`

var infoNodeRegexp, _ = regexp2.Compile(infoNodePattern, regexp2.IgnoreCase)

func isInfoOrPseudoProxy(name, typ, server string, port int, hasPortRange bool) bool {
	if isPseudo(name, typ) {
		return true
	}
	if !hasPortRange && (port <= 1 || port > 65535) {
		return true
	}
	if infoNodeRegexp != nil {
		if m, _ := infoNodeRegexp.FindStringMatch(name); m != nil {
			return true
		}
	}
	return false
}

func isPseudo(name, typ string) bool {
	if strings.TrimSpace(typ) != "" {
		switch strings.ToLower(strings.TrimSpace(typ)) {
		case "direct", "reject", "pass", "block", "global", "compatible", "load-balance", "fallback", "url-test", "select":
			return true
		}
	}
	r, err := regexp2.Compile(PseudoProxyFilter, regexp2.IgnoreCase)
	if err != nil {
		return false
	}
	m, _ := r.FindStringMatch(name)
	return m != nil
}

func StableNodeUID(provider, name, server string, port int) string {
	h := sha256.Sum256([]byte(provider + "\x00" + name + "\x00" + server + fmt.Sprint(port)))
	return hex.EncodeToString(h[:8])
}

func NodeName(provider, name string) string { return fmt.Sprintf("[%s] %s", provider, name) }

func StripNodePrefix(provider, rawName string) string {
	prefix := fmt.Sprintf("[%s] ", provider)
	return strings.TrimPrefix(rawName, prefix)
}

func FilterNodes(source Source, p policy.PolicyDocumentV3, filter string) ([]ProxyNode, error) {
	r, err := regexp2.Compile(filter, regexp2.IgnoreCase)
	if err != nil {
		return nil, err
	}
	out := make([]ProxyNode, 0)
	for _, n := range source.Nodes {
		m, _ := r.FindStringMatch(n.Name)
		if m == nil {
			continue
		}
		n.ProviderID = source.ProviderID
		n.Role = p.Providers[source.ProviderID].Role
		n.Billing = p.Providers[source.ProviderID].Billing
		if n.UID == "" {
			n.UID = StableNodeUID(n.ProviderID, n.Name, n.Server, n.Port)
		}
		out = append(out, n)
	}
	return out, nil
}

func Compile(opts CompileOptions) (Compiled, error) {
	p := opts.Policy
	if err := p.ValidateWithServices(opts.Base.Services); err != nil {
		return Compiled{}, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.PseudoProxyFilter == "" {
		opts.PseudoProxyFilter = PseudoProxyFilter
	}
	policySHA, err := p.Revision()
	if err != nil {
		return Compiled{}, err
	}
	config := map[string]any{
		"mixed-port":      opts.MixedPort,
		"allow-lan":       false,
		"mode":            "rule",
		"log-level":       "warning",
		"proxies":         []any{},
		"proxy-providers": map[string]any{},
		"proxy-groups":    []any{},
		"rules":           []any{},
	}
	if opts.ControllerAddr != "" {
		config["external-controller"] = opts.ControllerAddr
	}
	if opts.ControllerSecret != "" {
		config["secret"] = opts.ControllerSecret
	}
	providersCfg := config["proxy-providers"].(map[string]any)
	proxies := config["proxies"].([]any)
	manifest := Manifest{
		Schema:      "opl-netfleet-manifest.v1",
		Version:     1,
		PolicySHA:   policySHA,
		GeneratedAt: opts.Now().Unix(),
		Groups:      map[string]string{},
		DNS:         map[string][]string{},
	}
	allNodes := map[string][]ProxyNode{}
	fileProviders := map[string]bool{}
	providerIDs := policy.SortedIDs(p.Providers)
	stagedProviderFiles := map[string]string{}
	proxyDNS := []string{}
	excludedProtocols := map[string]bool{}
	for _, proto := range policy.NormalizeProtocolList(p.Main.ExcludeProtocols) {
		excludedProtocols[proto] = true
	}

	if opts.OutputDir != "" {
		if err := os.MkdirAll(opts.OutputDir, 0o700); err != nil {
			return Compiled{}, err
		}
	}

	for _, id := range providerIDs {
		pr := p.Providers[id]
		if !pr.Enabled {
			continue
		}
		src := findSource(opts.Sources, id)
		for _, n := range src.Nodes {
			if excludedProtocols[strings.ToLower(strings.TrimSpace(n.Type))] {
				continue
			}
			n.ProviderID = id
			n.Role = pr.Role
			n.Billing = pr.Billing
			if n.UID == "" {
				n.UID = StableNodeUID(id, n.Name, n.Server, n.Port)
			}
			if n.RegionID == "" {
				n.RegionID = regionForNode(n, id, p)
			}
			allNodes[id] = append(allNodes[id], n)
		}

		providerPath := src.Path
		if len(allNodes[id]) == 0 {
			providerPath = ""
		} else if opts.OutputDir != "" {
			providerPath = filepath.Join(opts.OutputDir, "provider-"+id+".yaml")
			stagedProviderFiles[id] = providerPath
		}
		if providerPath != "" {
			fileProviders[id] = true
			providersCfg[id] = map[string]any{
				"type":         "file",
				"path":         providerPath,
				"health-check": map[string]any{"enable": false},
				"override":     map[string]any{"additional-prefix": fmt.Sprintf("[%s] ", id)},
			}
		} else {
			for _, n := range allNodes[id] {
				proxies = append(proxies, nodeMap(n, NodeName(id, n.Name)))
			}
		}
		manifest.Providers = append(manifest.Providers, ManifestProvider{
			ID:      id,
			Section: pr.Section,
			Role:    pr.Role,
			Billing: pr.Billing,
			Digest:  src.Digest,
			Path:    providerPath,
		})
		for _, n := range allNodes[id] {
			manifest.Nodes = append(manifest.Nodes, ManifestNode{
				UID:         n.UID,
				ProviderID:  id,
				Name:        n.Name,
				DisplayName: n.Name,
				RegionID:    n.RegionID,
				Role:        n.Role,
				Billing:     n.Billing,
				Server:      n.Server,
				DelayMS:     n.DelayMS,
			})
		}

		proxyDNS = append(proxyDNS, filterResolvers(src.ProxyDNS)...)
		srcDNS, err := resolveSourceNodeDNS(src, allNodes[id], manifest.DNS)
		if err != nil {
			return Compiled{}, err
		}
		for serverHost, resolvers := range srcDNS {
			manifest.DNS[serverHost] = resolvers
		}
	}

	if len(manifest.DNS) > 0 {
		proxyDNS = dedupeStrings(proxyDNS)
		if len(proxyDNS) == 0 {
			proxyDNS = []string{"system"}
		}
		dnsPolicy := map[string]any{}
		for host, resolvers := range manifest.DNS {
			if len(resolvers) == 1 {
				dnsPolicy[host] = resolvers[0]
			} else {
				dnsPolicy[host] = resolvers
			}
		}
		config["dns"] = map[string]any{
			"enable":                         false,
			"proxy-server-nameserver":        proxyDNS,
			"proxy-server-nameserver-policy": dnsPolicy,
		}
		config["netfleet-subscription-dns"] = dnsPolicy
	}

	config["proxies"] = proxies
	groups := config["proxy-groups"].([]any)

	sel := p.EffectiveSelection()
	slotCount := sel.ProbeSlotCount
	if slotCount < 1 {
		slotCount = 2
	}
	if slotCount > 4 {
		slotCount = 4
	}
	if opts.MaxProbeSlots > 0 && slotCount > opts.MaxProbeSlots {
		slotCount = opts.MaxProbeSlots
	}
	usedPorts := map[int]bool{}
	slots := make([]ProbeSlot, slotCount)
	for i := range slots {
		name := fmt.Sprintf("NETFLEET-PROBE-SLOT-%d", i)
		existing := ProbeSlot{}
		if i < len(opts.ExistingSlots) && opts.ExistingSlots[i].Name == "" {
			existing = opts.ExistingSlots[i]
		}
		for _, slot := range opts.ExistingSlots {
			if slot.Name == name {
				existing = slot
				break
			}
		}
		slots[i] = ProbeSlot{Name: name, Group: name}
		if existing.Port >= 1024 && existing.Port <= 65535 && !usedPorts[existing.Port] && strings.TrimSpace(existing.Password) != "" {
			slots[i].Port = existing.Port
			slots[i].Password = existing.Password
			usedPorts[existing.Port] = true
		}
	}
	for _, slot := range slots {
		name := slot.Name
		members := []string{"REJECT"}
		for _, n := range manifest.Nodes {
			members = append(members, NodeName(n.ProviderID, n.Name))
		}
		if !opts.OmitProbeListeners && slot.Port == 0 {
			slot.Port = randomPort()
			for usedPorts[slot.Port] {
				slot.Port = randomPort()
			}
			usedPorts[slot.Port] = true
			slot.Password = randomHex(48)
		}
		groups = append(groups, groupConfig(name, "select", members, fileProviders, true))
		manifest.Slots = append(manifest.Slots, slot)
	}
	if !opts.OmitProbeListeners && len(manifest.Slots) > 0 {
		listeners := make([]any, 0, len(manifest.Slots))
		for _, slot := range manifest.Slots {
			listeners = append(listeners, map[string]any{
				"name":   slot.Name,
				"type":   "http",
				"listen": "127.0.0.1",
				"port":   slot.Port,
				"proxy":  slot.Group,
				"users":  []map[string]string{{"username": "netfleet", "password": slot.Password}},
			})
		}
		config["listeners"] = listeners
	}

	// Build 1 flat select group & RouteUnit per enabled egress, ordered by (display_order, id).
	egressIDs := policy.SortedIDs(p.Egresses)
	sort.SliceStable(egressIDs, func(i, j int) bool {
		di, dj := p.Egresses[egressIDs[i]].DisplayOrder, p.Egresses[egressIDs[j]].DisplayOrder
		if di != dj {
			return di < dj
		}
		return egressIDs[i] < egressIDs[j]
	})
	enabledSet := map[string]bool{}
	unitNameByEgress := map[string]string{}
	for _, eid := range egressIDs {
		eg := p.Egresses[eid]
		if eg.Enabled {
			enabledSet[eid] = true
			unitNameByEgress[eid] = eg.DisplayName
		}
	}

	serviceGroups := map[string]string{}
	directServices := map[string][]string{}
	reqByEgress := map[string][]string{}
	advByEgress := map[string][]string{}
	for _, svc := range policy.EffectiveServices(p, opts.Base.Services) {
		egID := policy.ResolveServiceTarget(p, svc, enabledSet)
		if !enabledSet[egID] {
			continue
		}
		directServices[egID] = append(directServices[egID], svc.ID)
		serviceGroups[svc.ID] = unitNameByEgress[egID]
		reqByEgress[egID] = append(reqByEgress[egID], effectiveRequiredProbeIDs(svc.ID, opts.BuiltinProbes, p.ServiceProbes)...)
		advByEgress[egID] = append(advByEgress[egID], effectiveAdvisoryProbeIDs(svc.ID, opts.BuiltinProbes, p.ServiceProbes)...)
	}

	for _, eid := range egressIDs {
		if !enabledSet[eid] {
			continue
		}
		eg := p.Egresses[eid]
		authMembers := nodeNames(authorizedNodes(eid, eg, p, allNodes))
		fallbackID := ""
		fallbackTarget := ""
		if eg.FallbackEgress != nil {
			fallbackID = ResolveEffectiveEgressID(p, *eg.FallbackEgress, enabledSet)
			if fallbackID != "" {
				fallbackTarget = unitNameByEgress[fallbackID]
			}
		}

		groupMembers := make([]string, 0, len(authMembers)+3)
		if eg.StrictIsolation {
			groupMembers = append(groupMembers, "REJECT")
		}
		groupMembers = append(groupMembers, authMembers...)
		if fallbackTarget != "" {
			groupMembers = append(groupMembers, fallbackTarget)
		}
		groupMembers = append(groupMembers, "DIRECT")
		groupMembers = dedupeStrings(groupMembers)

		mainGroup := eg.DisplayName
		groups = append(groups, groupConfig(mainGroup, "select", groupMembers, fileProviders, false))

		required := dedupeStrings(reqByEgress[eid])
		sort.Strings(required)
		reqSet := make(map[string]bool, len(required))
		for _, pid := range required {
			reqSet[pid] = true
		}
		rawAdv := dedupeStrings(advByEgress[eid])
		advisory := make([]string, 0, len(rawAdv))
		for _, pid := range rawAdv {
			if !reqSet[pid] {
				advisory = append(advisory, pid)
			}
		}
		sort.Strings(advisory)

		rid := stableRouteID(eid, nil)
		fbRID := ""
		if fallbackID != "" {
			fbRID = stableRouteID(fallbackID, nil)
		}
		u := RouteUnit{
			ID:                  rid,
			EgressID:            eid,
			Name:                eg.DisplayName,
			RequiredProbeIDs:    required,
			AdvisoryProbeIDs:    advisory,
			ServiceIDs:          directServices[eid],
			Group:               mainGroup,
			Kind:                "select",
			FallbackRouteUnitID: fbRID,
			Members:             authMembers,
		}
		manifest.Groups[mainGroup] = rid
		manifest.RouteUnits = append(manifest.RouteUnits, u)
	}

	config["proxy-groups"] = groups
	rules, ruleProviders := compileRules(p, opts.Base, unitNameByEgress, serviceGroups)
	directDNS := collectDirectDNSMeta(p, opts.Base, unitNameByEgress, serviceGroups)
	if opts.PruneUnusedRuleProviders && len(ruleProviders) > 0 {
		ruleProviders = pruneUnreferencedRuleProviders(ruleProviders, rules, directDNS)
	}
	config["rules"] = rules
	if len(ruleProviders) > 0 {
		config["rule-providers"] = ruleProviders
	}
	if len(directDNS) > 0 {
		config["netfleet-direct-dns"] = directDNS
	}
	manifest.Rules = make([]string, 0, len(rules))
	for _, r := range rules {
		if s, ok := r.(string); ok {
			manifest.Rules = append(manifest.Rules, s)
		}
	}

	if opts.OutputDir != "" {
		for _, id := range providerIDs {
			target, ok := stagedProviderFiles[id]
			if !ok {
				continue
			}
			if err := writeSanitizedProviderFile(target, allNodes[id]); err != nil {
				return Compiled{}, err
			}
		}
	}

	y, err := yaml.Marshal(config)
	if err != nil {
		return Compiled{}, err
	}
	artifactHash := sha256.Sum256(y)
	manifest.ArtifactSHA = hex.EncodeToString(artifactHash[:])
	return Compiled{Config: config, YAML: y, Manifest: manifest}, nil
}

func findSource(s []Source, id string) Source {
	for _, x := range s {
		if x.ProviderID == id {
			return x
		}
	}
	return Source{ProviderID: id}
}

const (
	defaultAnyTLSIdleSessionCheckInterval = 15
	defaultAnyTLSIdleSessionTimeout       = 20
	defaultAnyTLSMinIdleSession           = 0
)

func nodeMap(n ProxyNode, name string) map[string]any {
	m := map[string]any{"name": name, "type": n.Type, "server": n.Server}
	if n.Port > 0 {
		m["port"] = n.Port
	}
	nodeType := strings.TrimSpace(n.Type)
	// Strip subscription-preset Brutal up/down bandwidth caps on Hysteria2 so Mihomo uses adaptive BBR.
	stripBrutalRates := strings.EqualFold(nodeType, "hysteria2")
	isAnyTLS := strings.EqualFold(nodeType, "anytls")
	var hasIdleCheckInterval, hasIdleTimeout, hasMinIdleSession bool
	for k, v := range n.Raw {
		lower := strings.ToLower(k)
		if lower == "name" || lower == "type" || lower == "server" || lower == "port" {
			continue
		}
		if stripBrutalRates && (lower == "up" || lower == "down") {
			continue
		}
		if isAnyTLS {
			switch lower {
			case "idle-session-check-interval":
				hasIdleCheckInterval = true
			case "idle-session-timeout":
				hasIdleTimeout = true
			case "min-idle-session":
				hasMinIdleSession = true
			}
		}
		m[k] = v
	}
	if isAnyTLS {
		if !hasIdleCheckInterval {
			m["idle-session-check-interval"] = defaultAnyTLSIdleSessionCheckInterval
		}
		if !hasIdleTimeout {
			m["idle-session-timeout"] = defaultAnyTLSIdleSessionTimeout
		}
		if !hasMinIdleSession {
			m["min-idle-session"] = defaultAnyTLSMinIdleSession
		}
	}
	return m
}

func writeSanitizedProviderFile(path string, nodes []ProxyNode) error {
	rawNodes := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		// Keep original node name in provider file; Mihomo applies additional-prefix.
		rawNodes = append(rawNodes, nodeMap(n, n.Name))
	}
	payload, err := yaml.Marshal(map[string]any{"proxies": rawNodes})
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".provider-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func regionForNode(n ProxyNode, pid string, p policy.PolicyDocumentV3) string {
	for _, pr := range p.ProviderRegions[pid] {
		r, err := regexp2.Compile(pr.Filter, regexp2.None)
		if err != nil {
			continue
		}
		r.MatchTimeout = 50 * time.Millisecond
		m, _ := r.FindStringMatch(n.Name)
		if m != nil {
			return pr.Region
		}
	}
	return ""
}

func authorizedNodes(eid string, e policy.Egress, p policy.PolicyDocumentV3, all map[string][]ProxyNode) []ProxyNode {
	_ = eid
	out := []ProxyNode{}
	providerIDs := policy.SortedIDs(all)
	for _, pid := range providerIDs {
		if !p.Providers[pid].Enabled {
			continue
		}
		filter := policy.ScopeFilter{}
		if e.Scope != nil && e.Scope.Providers != nil {
			filter = *e.Scope.Providers
		}
		if !filter.Allows(pid, true) {
			continue
		}
		for _, n := range all[pid] {
			if n.RegionID == "" {
				continue
			}
			if e.Scope != nil && e.Scope.Regions != nil && !e.Scope.Regions.Allows(n.RegionID, true) {
				continue
			}
			if e.Scope != nil {
				if nf, ok := e.Scope.Nodes[pid]; ok && !nf.Allows(n.Name, true) {
					continue
				}
			}
			out = append(out, n)
		}
	}
	return out
}

func nodeNames(nodes []ProxyNode) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, NodeName(n.ProviderID, n.Name))
	}
	return dedupeStrings(out)
}

func dedupeStrings(xs []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func effectiveProbeIDsByMode(service, mode string, builtin *prober.ProbePackage, overrides []policy.ServiceProbe) []string {
	if builtin == nil || len(builtin.Probes) == 0 {
		out := []string{}
		for _, p := range overrides {
			if p.Service == service && p.Mode == mode && (p.Enabled == nil || *p.Enabled) {
				out = append(out, p.ID)
			}
		}
		return out
	}
	merged := prober.MergePackage(*builtin, overrides)
	var ids []string
	for _, sp := range merged.Probes {
		if sp.Service == service && sp.Mode == mode && (sp.Enabled == nil || *sp.Enabled) {
			ids = append(ids, sp.ID)
		}
	}
	return ids
}

func effectiveRequiredProbeIDs(service string, builtin *prober.ProbePackage, overrides []policy.ServiceProbe) []string {
	return effectiveProbeIDsByMode(service, "required", builtin, overrides)
}

func effectiveAdvisoryProbeIDs(service string, builtin *prober.ProbePackage, overrides []policy.ServiceProbe) []string {
	return effectiveProbeIDsByMode(service, "advisory", builtin, overrides)
}

func stableRouteID(eid string, probes []string) string {
	h := sha256.New()
	h.Write([]byte(eid))
	for _, p := range probes {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return "ru-" + hex.EncodeToString(h.Sum(nil)[:6])
}

func ResolveEffectiveEgressID(p policy.PolicyDocumentV3, egressID string, enabled map[string]bool) string {
	if egressID == "" || egressID == "direct" {
		return ""
	}
	visited := map[string]bool{}
	for cur := egressID; cur != "" && !visited[cur]; {
		if enabled[cur] {
			return cur
		}
		visited[cur] = true
		fallback := p.Egresses[cur].FallbackEgress
		if fallback == nil {
			break
		}
		cur = *fallback
	}
	if enabled["overseas"] {
		return "overseas"
	}
	for _, id := range policy.SortedIDs(enabled) {
		if enabled[id] {
			return id
		}
	}
	return ""
}

func resolveEffectiveEgressGroup(p policy.PolicyDocumentV3, egressID string, groups map[string]string) string {
	if egressID == "" || egressID == "direct" {
		return "DIRECT"
	}
	enabled := make(map[string]bool, len(groups))
	for id, g := range groups {
		if g != "" {
			enabled[id] = true
		}
	}
	if eff := ResolveEffectiveEgressID(p, egressID, enabled); eff != "" && groups[eff] != "" {
		return groups[eff]
	}
	return "DIRECT"
}

func compileRules(p policy.PolicyDocumentV3, b policy.BaseBundle, groups, serviceGroups map[string]string) ([]any, map[string]any) {
	rules := []any{}
	localDirect := []any{}
	localProxy := []any{}
	for _, r := range p.RoutingRules {
		target := "DIRECT"
		isDirect := r.Target == "direct"
		if !isDirect {
			target = resolveEffectiveEgressGroup(p, r.Egress, groups)
			isDirect = target == "DIRECT"
		}
		var compiledRule string
		if r.Kind == "domain_suffix" {
			compiledRule = "DOMAIN-SUFFIX," + policy.NormalizeDomainSuffix(r.Value) + "," + target
		} else {
			cidr, _ := policy.NormalizeCIDR(r.Value)
			kind := "IP-CIDR"
			if strings.Contains(cidr, ":") {
				kind = "IP-CIDR6"
			}
			compiledRule = kind + "," + cidr + "," + target + ",no-resolve"
		}
		if isDirect {
			localDirect = append(localDirect, compiledRule)
		} else {
			localProxy = append(localProxy, compiledRule)
		}
	}
	providers := map[string]any{}
	for id, v := range b.RuleProviders {
		providers[id] = v
	}
	effServices := policy.EffectiveServices(p, b.Services)
	enabled := make(map[string]bool, len(groups))
	for id, g := range groups {
		if g != "" {
			enabled[id] = true
		}
	}
	serviceTargets := make(map[string]string, len(effServices))
	for _, svc := range effServices {
		if svc.ID == "tailscale-direct" && !p.Main.TailscaleBypassEnabled() {
			continue
		}
		target := serviceGroups[svc.ID]
		if target == "" {
			target = resolveEffectiveEgressGroup(p, policy.ResolveServiceTarget(p, svc, enabled), groups)
		}
		serviceTargets[svc.ID] = target
	}
	emitBlock := func() {
		rules = append(rules, localDirect...)
		if p.Main.BlockProxyQUIC {
			blockProxyQUICRules(effServices, serviceTargets, providers, &rules)
		}
		rules = append(rules, localProxy...)
	}
	emitted := false
	for _, svc := range effServices {
		if svc.ID == "tailscale-direct" && !p.Main.TailscaleBypassEnabled() {
			continue
		}
		if !emitted && svc.ID != "tailscale-direct" {
			emitBlock()
			emitted = true
		}
		target := serviceTargets[svc.ID]
		for _, rule := range svc.Rules {
			rules = append(rules, appendRuleTarget(rule, target))
		}
	}
	if !emitted {
		emitBlock()
	}
	hasMatch := false
	for _, raw := range rules {
		if rule, ok := raw.(string); ok && strings.HasPrefix(rule, "MATCH,") {
			hasMatch = true
			break
		}
	}
	if !hasMatch {
		target := groups["overseas"]
		if target == "" {
			target = "DIRECT"
		}
		rules = append(rules, "MATCH,"+target)
	}
	return rules, providers
}

func pruneUnreferencedRuleProviders(providers map[string]any, rules []any, directDNS map[string]any) map[string]any {
	if len(providers) == 0 {
		return providers
	}
	used := map[string]bool{}
	const token = "RULE-SET,"
	for _, raw := range rules {
		s, ok := raw.(string)
		if !ok {
			continue
		}
		upper := strings.ToUpper(s)
		searchFrom := 0
		for {
			idx := strings.Index(upper[searchFrom:], token)
			if idx < 0 {
				break
			}
			start := searchFrom + idx + len(token)
			end := start
			for end < len(s) && s[end] != ',' && s[end] != ')' {
				end++
			}
			if id := strings.TrimSpace(s[start:end]); id != "" {
				used[id] = true
			}
			searchFrom = end
		}
	}
	if len(directDNS) > 0 {
		for _, id := range stringList(directDNS["rule_sets"]) {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				used[trimmed] = true
			}
		}
	}
	pruned := make(map[string]any, len(used))
	for id, val := range providers {
		if used[id] {
			pruned[id] = val
		}
	}
	return pruned
}

func blockProxyQUICRules(services []policy.Service, serviceTargets map[string]string, providers map[string]any, rules *[]any) {
	seenRuleSets := make(map[string]bool)
	for _, svc := range services {
		if svc.ID == "tailscale-direct" || svc.ID == "overseas-default" {
			continue
		}
		target := serviceTargets[svc.ID]
		if target == "" || target == "DIRECT" {
			continue
		}
		if svc.ID == "youtube" {
			*rules = append(*rules, "AND,((NETWORK,udp),(DST-PORT,443),(DOMAIN-SUFFIX,googlevideo.com)),REJECT")
		}
		for _, raw := range svc.Rules {
			parts := strings.Split(raw, ",")
			if len(parts) < 2 {
				continue
			}
			if strings.ToUpper(strings.TrimSpace(parts[0])) != "RULE-SET" {
				continue
			}
			rpID := strings.TrimSpace(parts[1])
			if rpID == "geolocation-non-cn" || strings.HasPrefix(rpID, "apple-") || !strings.HasSuffix(rpID, "-domain") || seenRuleSets[rpID] {
				continue
			}
			if _, ok := providers[rpID]; ok {
				seenRuleSets[rpID] = true
				*rules = append(*rules, "AND,((NETWORK,udp),(DST-PORT,443),(RULE-SET,"+rpID+")),REJECT")
			}
		}
	}
}

func serviceTarget(p policy.PolicyDocumentV3, svc policy.Service) string {
	enabled := make(map[string]bool, len(p.Egresses))
	for id, eg := range p.Egresses {
		if eg.Enabled {
			enabled[id] = true
		}
	}
	return policy.ResolveServiceTarget(p, svc, enabled)
}

func collectDirectDNSMeta(p policy.PolicyDocumentV3, b policy.BaseBundle, groups, serviceGroups map[string]string) map[string]any {
	var domains, ruleSets, fakeIPFilters []string
	customIDs := make(map[string]bool, len(p.CustomServices))
	for _, cs := range p.CustomServices {
		customIDs[cs.ID] = true
	}
	appendRuleDomain := func(r policy.RoutingRule) {
		if r.Kind != "domain_suffix" {
			return
		}
		if dom := policy.NormalizeDomainSuffix(r.Value); dom != "" {
			domains = append(domains, "+."+dom)
		}
	}
	for _, svc := range policy.EffectiveServices(p, b.Services) {
		if svc.ID == "tailscale-direct" && !p.Main.TailscaleBypassEnabled() {
			continue
		}
		target := serviceGroups[svc.ID]
		if target == "" {
			target = resolveEffectiveEgressGroup(p, serviceTarget(p, svc), groups)
		}
		if target != "DIRECT" {
			continue
		}
		domains = append(domains, svc.DNSDomains...)
		ruleSets = append(ruleSets, svc.DNSRuleSets...)
		fakeIPFilters = append(fakeIPFilters, svc.FakeIPFilter...)
		if customIDs[svc.ID] {
			for _, raw := range svc.Rules {
				parts := strings.Split(raw, ",")
				if len(parts) < 2 {
					continue
				}
				kind := strings.ToUpper(strings.TrimSpace(parts[0]))
				val := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(parts[1]), "."))
				if val == "" {
					continue
				}
				switch kind {
				case "DOMAIN":
					domains = append(domains, val)
				case "DOMAIN-SUFFIX":
					domains = append(domains, "+."+val)
				}
			}
		} else if ov, ok := p.ServiceOverrides[svc.ID]; ok && len(ov.ExtraRules) > 0 {
			for _, r := range ov.ExtraRules {
				appendRuleDomain(r)
			}
		}
	}
	for _, r := range p.RoutingRules {
		if strings.EqualFold(strings.TrimSpace(r.Target), "direct") {
			appendRuleDomain(r)
		}
	}
	domains = dedupeStrings(domains)
	ruleSets = dedupeStrings(ruleSets)
	fakeIPFilters = dedupeStrings(fakeIPFilters)
	out := map[string]any{}
	if len(domains) > 0 {
		out["domains"] = domains
	}
	if len(ruleSets) > 0 {
		out["rule_sets"] = ruleSets
	}
	if len(fakeIPFilters) > 0 {
		out["fake_ip_filter"] = fakeIPFilters
	}
	return out
}

func groupConfig(name, kind string, members []string, files map[string]bool, hidden bool) map[string]any {
	g := map[string]any{"name": name, "type": kind}
	if hidden {
		g["hidden"] = true
	}
	ids := map[string]bool{}
	var exact, static []string
	for _, name := range members {
		id, _, found := strings.Cut(strings.TrimPrefix(name, "["), "] ")
		if strings.HasPrefix(name, "[") && found && files[id] {
			ids[id] = true
			exact = append(exact, regexp.QuoteMeta(name))
			continue
		}
		static = append(static, name)
	}
	if len(static) > 0 {
		g["proxies"] = static
	}
	if len(exact) > 0 {
		g["use"] = policy.SortedIDs(ids)
		g["filter"] = "^(?:" + strings.Join(exact, "|") + ")$"
	}
	return g
}

func appendRuleTarget(rule, target string) string {
	parts := strings.Split(rule, ",")
	if len(parts) > 1 && (parts[0] == "RULE-SET" || parts[0] == "GEOSITE" || parts[0] == "GEOIP" || parts[0] == "IP-CIDR" || parts[0] == "IP-CIDR6") {
		if len(parts) == 3 && parts[2] == "no-resolve" {
			return strings.Join([]string{parts[0], parts[1], target, parts[2]}, ",")
		}
		return strings.Join(append(parts, target), ",")
	}
	return rule + "," + target
}

func stringList(v any) []string {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{strings.TrimSpace(x)}
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return append([]string(nil), x...)
	}
	return nil
}

func isLoopbackResolver(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return true
	}
	if strings.Contains(s, "localhost") || strings.Contains(s, "127.0.0.") || strings.Contains(s, "::1") {
		return true
	}
	return false
}

func filterResolvers(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" || isLoopbackResolver(trimmed) || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func parseDNSPolicyMap(v any) map[string][]string {
	out := map[string][]string{}
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for k, raw := range m {
		rs := filterResolvers(stringList(raw))
		if len(rs) > 0 {
			out[strings.ToLower(strings.TrimSpace(k))] = rs
		}
	}
	return out
}

func matchDNSPolicy(host string, m map[string][]string) []string {
	if len(m) == 0 {
		return nil
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if rs := m[h]; len(rs) > 0 {
		return rs
	}
	bestLen := -1
	var best []string
	for pattern, rs := range m {
		if strings.HasPrefix(pattern, "+.") {
			suffix := strings.TrimPrefix(pattern, "+.")
			if h == suffix || strings.HasSuffix(h, "."+suffix) {
				if len(suffix) > bestLen {
					bestLen = len(suffix)
					best = rs
				}
			}
		}
	}
	return best
}

// resolveSourceNodeDNS extracts per-node-server DNS policies according to the SSOT:
// proxy-server-nameserver-policy -> normal nameserver-policy -> proxy-server-nameserver.
// Conflicting resolvers for the same server domain across accounts fail compilation.
func resolveSourceNodeDNS(src Source, nodes []ProxyNode, existing map[string][]string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, n := range nodes {
		host := strings.ToLower(strings.TrimSpace(n.Server))
		if host == "" || net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") {
			continue
		}
		rs := matchDNSPolicy(host, src.ProxyDNSPolicy)
		if len(rs) == 0 {
			rs = matchDNSPolicy(host, src.NormalDNSPolicy)
		}
		if len(rs) == 0 && len(src.ProxyDNS) > 0 {
			rs = filterResolvers(src.ProxyDNS)
		}
		if len(rs) == 0 {
			continue
		}
		if prev, ok := existing[host]; ok && strings.Join(prev, "|") != strings.Join(rs, "|") {
			return nil, fmt.Errorf("conflicting subscription DNS resolvers for server %q across providers", host)
		}
		if prev, ok := out[host]; ok && strings.Join(prev, "|") != strings.Join(rs, "|") {
			return nil, fmt.Errorf("conflicting subscription DNS resolvers for server %q", host)
		}
		out[host] = append([]string(nil), rs...)
	}
	return out, nil
}

func randomPort() int {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 40000
	}
	return 30000 + int((uint16(b[0])<<8|uint16(b[1]))%20001)
}

func randomHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n)
	}
	return hex.EncodeToString(b)[:n]
}

func sha256Hex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func WriteCompiled(path string, c Compiled) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".compiled-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(c.YAML); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	m := path + ".manifest.json"
	return policy.AtomicWriteJSON(m, c.Manifest)
}

func ValidateCompiled(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var x any
	if yaml.Unmarshal(b, &x) != nil {
		return errors.New("invalid YAML")
	}
	return nil
}

func JSON(v any) ([]byte, error) { return json.Marshal(v) }
