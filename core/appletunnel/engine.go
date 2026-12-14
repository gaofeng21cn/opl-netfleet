package appletunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/evidence"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

const (
	// KindMobileExtension selects the strict 50 MB Jetsam-safe iOS PacketTunnel budget.
	KindMobileExtension = string(runtimeprofile.KindMobileExtension)
	// KindDesktop selects the 64 MiB 4-slot macOS desktop / PacketTunnel budget.
	KindDesktop = string(runtimeprofile.KindDesktop)
	// KindGateway selects the 32 MiB OpenWrt router gateway budget.
	KindGateway = string(runtimeprofile.KindGateway)
)

// Dataplane abstracts the in-process embedded Mihomo packet-tunnel engine shared by
// iOS and macOS NEPacketTunnelProvider hosts without requiring child processes or
// loopback controller sockets.
type Dataplane interface {
	ApplyConfig(rawJSON []byte) error
	SelectGroup(group, target string) error
	CloseGroupConnections(group, keepLeaf string) (int, error)
	CloseAll() error
}

// DelayMeasurer is an optional capability implemented by embedded Mihomo dataplanes
// to run Layer-1 node latency probes directly in memory without loopback TCP listeners.
type DelayMeasurer interface {
	MeasureNodeDelay(ctx context.Context, nodeName, targetURL string, timeoutMS int) (int, error)
}

// TrafficSnapshot reports live byte counters and active session count from the embedded dataplane.
type TrafficSnapshot struct {
	UploadTotalBytes   int64  `json:"upload_total_bytes"`
	DownloadTotalBytes int64  `json:"download_total_bytes"`
	UploadBps          int64  `json:"upload_bps"`
	DownloadBps        int64  `json:"download_bps"`
	ActiveConnections  int    `json:"active_connections"`
	TrackerMemoryBytes uint64 `json:"tracker_memory_bytes"`
}

// TrafficProvider is an optional capability implemented by embedded dataplanes.
type TrafficProvider interface {
	ReadTraffic() TrafficSnapshot
}

// TUNOptions configures the embedded packet-tunnel interface (Darwin utun fd or device name).
type TUNOptions struct {
	Enable         bool     `json:"enable"`
	FileDescriptor int      `json:"file_descriptor,omitempty"`
	Device         string   `json:"device,omitempty"`
	Stack          string   `json:"stack,omitempty"`
	MTU            int      `json:"mtu,omitempty"`
	DNSHijack      []string `json:"dns_hijack,omitempty"`
}

// TUNController is an optional capability allowing NEPacketTunnelProvider to attach
// or detach a Darwin utun file descriptor dynamically.
type TUNController interface {
	ConfigureTUN(opts TUNOptions) error
}

// Shutdowner is an optional lifecycle hook for releasing embedded dataplane listeners on Close.
type Shutdowner interface {
	Shutdown() error
}

// ConnectionInfo mirrors live tracked flow fields across the appletunnel module boundary.
type ConnectionInfo struct {
	ID              string         `json:"id"`
	Destination     string         `json:"destination"`
	DestinationPort string         `json:"destination_port"`
	Network         string         `json:"network"`
	Chains          []string       `json:"chains"`
	Rule            string         `json:"rule"`
	RulePayload     string         `json:"rulePayload"`
	Upload          int64          `json:"upload"`
	Download        int64          `json:"download"`
	Metadata        map[string]any `json:"metadata"`
}

// ConnectionsReader is an optional capability allowing embedded dataplanes to expose active connections.
type ConnectionsReader interface {
	ReadConnections(ctx context.Context) ([]ConnectionInfo, error)
}

// LogReader is an optional capability allowing embedded dataplanes to expose recent core logs.
type LogReader interface {
	ReadLogs(limit int) []string
}

// TUNStatus reports the runtime attachment state of the embedded packet-tunnel interface.
type TUNStatus struct {
	Active         bool   `json:"active"`
	Mode           string `json:"mode,omitempty"`
	Device         string `json:"device,omitempty"`
	FileDescriptor int    `json:"file_descriptor,omitempty"`
	Error          string `json:"error,omitempty"`
}

// TUNStatusProvider is an optional capability implemented by embedded dataplanes.
type TUNStatusProvider interface {
	TUNStatus() TUNStatus
}

// RuntimeMetrics exposes Go heap, goroutine, tunnel bypass, and dataplane counters
// so NEPacketTunnelProvider can monitor proximity to iOS's 50 MB Jetsam ceiling.
type RuntimeMetrics struct {
	ProfileKind        string          `json:"profile_kind"`
	SoftHeapLimitBytes int64           `json:"soft_heap_limit_bytes"`
	HeapAllocBytes     uint64          `json:"heap_alloc_bytes"`
	HeapInuseBytes     uint64          `json:"heap_inuse_bytes"`
	SysBytes           uint64          `json:"sys_bytes"`
	NumGoroutine       int             `json:"num_goroutine"`
	Bypassed           bool            `json:"bypassed"`
	NetworkType        string          `json:"network_type,omitempty"`
	SSID               string          `json:"ssid,omitempty"`
	Traffic            TrafficSnapshot `json:"traffic"`
	TUN                TUNStatus       `json:"tun"`
}

// Config configures the unified Apple NEPacketTunnelProvider control-plane engine.
// Pass ProfileKind="mobile_extension" on iOS (50 MB Jetsam envelope) or
// ProfileKind="desktop" on macOS (64 MiB soft heap + local mixed-port listener).
type Config struct {
	ProfileKind             string   `json:"profile_kind"`
	AppGroupDir             string   `json:"app_group_dir"`
	BuiltinDir              string   `json:"builtin_dir,omitempty"`
	Version                 string   `json:"version,omitempty"`
	MixedPort               int      `json:"mixed_port,omitempty"`
	AllowSimulatorMixedPort bool     `json:"allow_simulator_mixed_port,omitempty"`
	TrustedSSIDs            []string `json:"trusted_ssids,omitempty"`
	AllowLoopbackCloud      bool     `json:"allow_loopback_cloud,omitempty"`
}

// NetworkTransition summarizes how the engine reacted to an NWPathMonitor update.
type NetworkTransition struct {
	NetworkType string `json:"network_type"`
	SSID        string `json:"ssid,omitempty"`
	Bypassed    bool   `json:"bypassed"`
	Action      string `json:"action"`
}

// Engine embeds the full OPL NetFleet Go intelligence core inside an Apple
// NEPacketTunnelProvider process on both iOS and macOS.
type Engine struct {
	mu           sync.Mutex
	cfg          Config
	budget       runtimeprofile.Budget
	dp           Dataplane
	store        *policy.Store
	subs         *subscriptions.Manager
	health       *prober.HealthTable
	ledger       *evidence.Ledger
	ruleBundle   *rulebundle.Manager
	siteSync     *sitesync.Manager
	rec          *reconciler.Reconciler
	apiSrv       *api.Server
	base         *policy.BaseBundle
	probes       *prober.ProbePackage
	manifest     *compiler.Manifest
	trustedSSIDs map[string]bool
	bypassed     bool
	activeNet    string
	activeSSID   string
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	bgWG         sync.WaitGroup
	closed       bool
}

// NewEngine initializes the single-process Apple tunnel engine inside AppGroupDir
// and applies the target platform's soft heap limit.
func NewEngine(cfg Config, dp Dataplane) (*Engine, error) {
	if strings.TrimSpace(cfg.AppGroupDir) == "" {
		return nil, errors.New("app_group_dir is required")
	}
	if cfg.Version == "" {
		cfg.Version = "1.4.0"
	}
	kind := runtimeprofile.Kind(strings.TrimSpace(cfg.ProfileKind))
	if kind == "" {
		kind = runtimeprofile.KindMobileExtension
	}
	budget := runtimeprofile.ForKind(kind)
	budget.EmbeddedSingleProcess = true
	budget.ApplyProcessMemoryLimit(os.Getenv("GOMEMLIMIT") != "")

	for _, rel := range []string{"", "subscriptions", "providers", "rulesets", "telemetry"} {
		dir := cfg.AppGroupDir
		if rel != "" {
			dir = filepath.Join(cfg.AppGroupDir, rel)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}

	seedDir := cfg.BuiltinDir
	if seedDir == "" {
		seedDir = cfg.AppGroupDir
	}
	rb := rulebundle.NewManager(rulebundle.ManagerOptions{
		StateDir:       cfg.AppGroupDir,
		SeedDir:        seedDir,
		RunningVersion: cfg.Version,
	})

	var basePtr *policy.BaseBundle
	var probesPtr *prober.ProbePackage
	if loaded, _, err := rb.LoadEffective(); err == nil {
		bCopy := loaded.Base
		pCopy := loaded.Probes
		basePtr = &bCopy
		probesPtr = &pCopy
	}
	if basePtr == nil {
		for _, rootDir := range []string{cfg.AppGroupDir, cfg.BuiltinDir} {
			if rootDir == "" {
				continue
			}
			if b, err := policy.LoadBaseV2(filepath.Join(rootDir, "policy-sources", "base-v2.json")); err == nil {
				basePtr = &b
				break
			}
		}
	}
	if probesPtr == nil {
		for _, rootDir := range []string{cfg.AppGroupDir, cfg.BuiltinDir} {
			if rootDir == "" {
				continue
			}
			if raw, err := os.ReadFile(filepath.Join(rootDir, "probes.v1.json")); err == nil {
				if pkg, perr := prober.LoadPackage(raw); perr == nil {
					probesPtr = &pkg
					break
				}
			}
		}
		if probesPtr == nil {
			if pkg, err := prober.LoadDefaultPackage(); err == nil {
				probesPtr = &pkg
			}
		}
	}

	subs := subscriptions.NewManager(filepath.Join(cfg.AppGroupDir, "subscriptions"))
	_ = subs.Load()
	health := prober.NewHealthTable()
	ledger := evidence.NewLedger(filepath.Join(cfg.AppGroupDir, "evidence.json"))
	health.HydrateNodeMaxBandwidth(ledger.NodeMaxBandwidths())
	siteMgr := sitesync.NewManager(sitesync.Options{
		StateDir:          cfg.AppGroupDir,
		AllowLoopbackHTTP: cfg.AllowLoopbackCloud,
	})
	rec := reconciler.New(reconciler.NoopPlatform{}, nil, filepath.Join(cfg.AppGroupDir, "recovery.json"))
	bgCtx, bgCancel := context.WithCancel(context.Background())

	eng := &Engine{
		cfg:          cfg,
		budget:       budget,
		dp:           dp,
		store:        policy.NewStore(filepath.Join(cfg.AppGroupDir, "policy.json")),
		subs:         subs,
		health:       health,
		ledger:       ledger,
		ruleBundle:   rb,
		siteSync:     siteMgr,
		rec:          rec,
		base:         basePtr,
		probes:       probesPtr,
		trustedSSIDs: normalizeSSIDSet(cfg.TrustedSSIDs),
		bgCtx:        bgCtx,
		bgCancel:     bgCancel,
	}

	var connProvider func(context.Context) ([]reconciler.ConnectionInfo, error)
	if cr, ok := dp.(ConnectionsReader); ok && cr != nil {
		connProvider = func(ctx context.Context) ([]reconciler.ConnectionInfo, error) {
			rawConns, err := cr.ReadConnections(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]reconciler.ConnectionInfo, 0, len(rawConns))
			for _, c := range rawConns {
				out = append(out, reconciler.ConnectionInfo{
					ID:              c.ID,
					Destination:     c.Destination,
					DestinationPort: c.DestinationPort,
					Network:         c.Network,
					Chains:          c.Chains,
					Rule:            c.Rule,
					RulePayload:     c.RulePayload,
					Upload:          c.Upload,
					Download:        c.Download,
					Metadata:        c.Metadata,
				})
			}
			return out, nil
		}
	}
	var logProvider func(int) []string
	if lr, ok := dp.(LogReader); ok && lr != nil {
		logProvider = lr.ReadLogs
	}

	srv, err := api.NewServer(api.Options{
		StateDir:            cfg.AppGroupDir,
		PolicyPath:          filepath.Join(cfg.AppGroupDir, "policy.json"),
		EventsPath:          filepath.Join(cfg.AppGroupDir, "events.json"),
		EventCapacity:       budget.EventCapacity,
		Reconciler:          rec,
		Subscriptions:       subs,
		BaseBundle:          basePtr,
		Probes:              probesPtr,
		Health:              health,
		Ledger:              ledger,
		RuleBundle:          rb,
		Cloud:               siteMgr,
		Version:             cfg.Version,
		Mode:                "netfleet",
		StatusOptions:       eng.projectionOptions,
		ConnectionsProvider: connProvider,
		CoreLogsProvider:    logProvider,
		OnPolicyApply: func(ctx context.Context, p policy.PolicyDocumentV3) error {
			_, err := eng.compileAndApply(ctx, p)
			return err
		},
		OnSelect: func(ctx context.Context, egressID, region string, reconnect bool) error {
			return eng.handleSelect(ctx, egressID, region, reconnect)
		},
	})
	if err != nil {
		bgCancel()
		rec.Close()
		return nil, err
	}
	eng.apiSrv = srv
	siteMgr.SetAdapter(&appleCloudAdapter{e: eng})
	eng.bgWG.Add(1)
	go func() {
		defer eng.bgWG.Done()
		siteMgr.Loop(eng.bgCtx)
	}()
	return eng, nil
}

// Budget returns the active RuntimeProfile budget governing this tunnel instance.
func (e *Engine) Budget() runtimeprofile.Budget {
	return e.budget
}

// ConfigureTUN forwards Darwin utun file descriptor or stack updates to the embedded dataplane.
func (e *Engine) ConfigureTUN(opts TUNOptions) error {
	e.mu.Lock()
	dp := e.dp
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return errors.New("engine closed")
	}
	tc, ok := dp.(TUNController)
	if !ok || tc == nil {
		return errors.New("dataplane does not support TUN configuration")
	}
	return tc.ConfigureTUN(opts)
}

// DispatchAPI executes a Control API v1 request (/v1/* or /healthz) completely
// in memory with zero TCP/Unix listener overhead, suitable for SwiftUI <-> Extension
// sendProviderMessage IPC on both iOS and macOS.
func (e *Engine) DispatchAPI(method, path string, body []byte) (int, []byte) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if strings.EqualFold(method, "POST") && path == "/v1/apple/synthesize" {
		return e.handleSynthesizeHTTP(body)
	}
	req := httptest.NewRequest(method, "http://appletunnel.local"+path, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.apiSrv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// CompileAndStart compiles the active PolicyDocumentV3 under the platform's
// RuntimeProfile budget, projects the Apple tunnel DNS/ruleset overlay, and pushes
// the resulting config into the embedded Dataplane.
func (e *Engine) CompileAndStart(ctx context.Context) (*compiler.Manifest, error) {
	if e.subs != nil {
		_ = e.subs.Load()
	}
	pol, rev, err := e.store.Read()
	if err != nil {
		return nil, err
	}
	if e.apiSrv != nil {
		e.apiSrv.SetPolicyState(pol, rev)
	}
	man, err := e.compileAndApply(ctx, pol)
	if err != nil {
		return nil, err
	}
	e.persistStatusSnapshot()
	e.triggerCloudSync()
	return man, nil
}

func (e *Engine) compileAndApply(ctx context.Context, pol policy.PolicyDocumentV3) (*compiler.Manifest, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("engine closed")
	}
	if e.base == nil {
		return nil, errors.New("base_bundle_missing")
	}

	pol.Selection = e.budget.ClampSelection(pol.EffectiveSelection())

	sources := e.loadSubscriptionSources(pol)
	mixedPort := 0
	if (e.budget.Kind == runtimeprofile.KindDesktop || e.cfg.AllowSimulatorMixedPort) && e.cfg.MixedPort > 0 {
		mixedPort = e.cfg.MixedPort
	}

	compiled, err := compiler.Compile(compiler.CompileOptions{
		Policy:                   pol,
		Base:                     *e.base,
		BuiltinProbes:            e.probes,
		Sources:                  sources,
		OutputDir:                filepath.Join(e.cfg.AppGroupDir, "providers"),
		MixedPort:                mixedPort,
		MaxProbeSlots:            e.budget.MaxProbeSlots,
		OmitProbeListeners:       e.budget.Kind == runtimeprofile.KindMobileExtension,
		PruneUnusedRuleProviders: e.budget.PruneUnusedRuleProviders,
	})
	if err != nil {
		return nil, err
	}

	e.projectAppleTunnelConfig(compiled.Config)
	rawJSON, err := json.Marshal(compiled.Config)
	if err != nil {
		return nil, err
	}
	if err := policy.AtomicWriteJSON(filepath.Join(e.cfg.AppGroupDir, "compiled-manifest.json"), compiled.Manifest); err != nil {
		return nil, err
	}
	if e.dp != nil && !e.bypassed {
		if err := e.dp.ApplyConfig(rawJSON); err != nil {
			return nil, err
		}
	}

	man := compiled.Manifest
	e.manifest = &man
	e.apiSrv.SetManifest(&man)

	validUIDs := make(map[string]bool, len(man.Nodes))
	for _, n := range man.Nodes {
		if n.UID != "" {
			validUIDs[n.UID] = true
		}
	}
	e.health.CompactMemory(validUIDs, man.PolicySHA, e.budget.QualificationCacheMaxEntries)
	_ = e.rec.SetRuntimeState(ctx, !e.bypassed, true, false)
	return &man, nil
}

func (e *Engine) projectAppleTunnelConfig(cfg map[string]any) {
	if !e.budget.EnableExternalUI {
		delete(cfg, "external-ui")
	}
	cfg["ipv6"] = false
	cfg["profile"] = map[string]any{
		"store-selected": false,
		"store-fake-ip":  false,
	}
	if rpMap, ok := cfg["rule-providers"].(map[string]any); ok {
		for k, v := range rpMap {
			if m, ok := v.(map[string]any); ok {
				if rel, ok := m["path"].(string); ok && strings.HasPrefix(rel, "./rulesets/") {
					name := strings.TrimPrefix(rel, "./rulesets/")
					appCopy := filepath.Join(e.cfg.AppGroupDir, "rulesets", name)
					if _, err := os.Stat(appCopy); err != nil && e.cfg.BuiltinDir != "" {
						builtinCopy := filepath.Join(e.cfg.BuiltinDir, "rulesets", name)
						if data, rerr := os.ReadFile(builtinCopy); rerr == nil {
							_ = os.WriteFile(appCopy, data, 0o600)
						}
					}
					m["path"] = appCopy
				}
				rpMap[k] = m
			}
		}
	}
	if e.budget.PreferFakeIPDNS {
		fallbackDNS := []string{"223.5.5.5", "119.29.29.29"}
		dnsMap, _ := cfg["dns"].(map[string]any)
		if dnsMap == nil {
			dnsMap = map[string]any{}
		}
		dnsMap["enable"] = true
		dnsMap["ipv6"] = false
		dnsMap["enhanced-mode"] = "fake-ip"
		dnsMap["fake-ip-range"] = "198.18.0.1/16"
		// iOS has no /etc/resolv.conf, so strip "system"/"dhcp://" resolvers everywhere.
		dnsMap["default-nameserver"] = sanitizeIOSDNSList(dnsMap["default-nameserver"], fallbackDNS)
		dnsMap["nameserver"] = sanitizeIOSDNSList(dnsMap["nameserver"], fallbackDNS)
		dnsMap["direct-nameserver"] = sanitizeIOSDNSList(dnsMap["direct-nameserver"], fallbackDNS)
		dnsMap["proxy-server-nameserver"] = sanitizeIOSDNSList(dnsMap["proxy-server-nameserver"], fallbackDNS)
		for _, policyKey := range []string{"proxy-server-nameserver-policy", "nameserver-policy"} {
			if rawPol, ok := dnsMap[policyKey].(map[string]any); ok {
				dnsMap[policyKey] = sanitizeIOSDNSPolicyMap(rawPol, fallbackDNS)
			}
		}

		essentialFilters := []string{
			"*.lan",
			"*.local",
			"localhost.ptlogin2.qq.com",
			"time.*.com",
			"time.*.gov",
			"time.*.edu.cn",
			"time.*.apple.com",
			"time-ios.apple.com",
			"ntp.*.com",
			"*.ntp.org.cn",
			"captive.apple.com",
			"connectivitycheck.gstatic.com",
			"+.stun.*.*",
			"+.stun.*.*.*",
			"*.msftconnecttest.com",
			"*.msftncsi.com",
			"mesu.apple.com",
			"swscan.apple.com",
		}
		mergedFilters := append([]string(nil), essentialFilters...)
		mergedFilters = append(mergedFilters, stringSliceFromAny(dnsMap["fake-ip-filter"])...)
		if directMeta, ok := cfg["netfleet-direct-dns"].(map[string]any); ok {
			mergedFilters = append(mergedFilters, stringSliceFromAny(directMeta["fake_ip_filter"])...)
		}
		dnsMap["fake-ip-filter"] = dedupeNonEmptyStrings(mergedFilters)
		cfg["dns"] = dnsMap

		cfg["sniffer"] = map[string]any{
			"enable":               true,
			"force-dns-mapping":    true,
			"parse-pure-ip":        true,
			"override-destination": true,
			"skip-src-address":     []string{"127.0.0.1/32", "::1/128"},
			"sniff": map[string]any{
				"HTTP": map[string]any{"ports": []any{80, "8080-8880"}, "override-destination": true},
				"TLS":  map[string]any{"ports": []any{443, 8443}},
				"QUIC": map[string]any{"ports": []any{443, 8443}},
			},
			"skip-domain": []string{"Mijia Cloud", "+.push.apple.com"},
		}
	}
}

func stringSliceFromAny(raw any) []string {
	switch xs := raw.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(xs) != "" {
			return []string{xs}
		}
	}
	return nil
}

func dedupeNonEmptyStrings(xs []string) []string {
	seen := make(map[string]bool, len(xs))
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		clean := strings.TrimSpace(x)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func sanitizeIOSDNSList(raw any, fallback []string) []string {
	cleaned := make([]string, 0, len(fallback))
	seen := map[string]bool{}
	for _, entry := range stringSliceFromAny(raw) {
		trimmed := strings.TrimSpace(entry)
		lower := strings.ToLower(trimmed)
		if trimmed == "" || lower == "system" || strings.HasPrefix(lower, "dhcp://") {
			continue
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return append([]string(nil), fallback...)
	}
	return cleaned
}

func sanitizeIOSDNSPolicyMap(raw map[string]any, fallback []string) map[string]any {
	out := make(map[string]any, len(raw))
	for host, val := range raw {
		switch v := val.(type) {
		case string:
			sanitized := sanitizeIOSDNSList(v, fallback)
			if len(sanitized) == 1 {
				out[host] = sanitized[0]
			} else {
				out[host] = sanitized
			}
		default:
			sanitized := sanitizeIOSDNSList(v, fallback)
			if len(sanitized) == 1 {
				out[host] = sanitized[0]
			} else {
				out[host] = sanitized
			}
		}
	}
	return out
}

func (e *Engine) loadSubscriptionSources(pol policy.PolicyDocumentV3) []compiler.Source {
	var sources []compiler.Source
	byID := map[string]subscriptions.Source{}
	for _, s := range e.subs.List() {
		byID[s.ID] = s
		if s.Section != "" {
			byID[s.Section] = s
		}
	}
	for _, pid := range policy.SortedIDs(pol.Providers) {
		pr := pol.Providers[pid]
		if !pr.Enabled {
			continue
		}
		sec := pr.Section
		if sec == "" {
			sec = pid
		}
		subPath := filepath.Join(e.cfg.AppGroupDir, "subscriptions", sec+".yaml")
		if rec, ok := byID[pid]; ok && rec.CachePath != "" {
			subPath = rec.CachePath
		}
		sub, err := compiler.ParseSubscriptionFile(subPath, pid, sec)
		if err != nil {
			continue
		}
		var quota policy.Quota
		if pr.Quota != nil {
			quota = *pr.Quota
		}
		sources = append(sources, compiler.SourceFromSubscription(sub, pr.Role, quota, nil))
	}
	return sources
}

// ProbeAndSelect runs in-process Layer-1 latency probes (when Dataplane implements
// DelayMeasurer) bounded by RuntimeProfile concurrency caps, evaluates the shared
// 6-bucket reconciler.SelectBest algorithm across target RouteUnits, commits group
// choices into the embedded Dataplane, and updates Reconciler RouteStates.
func (e *Engine) ProbeAndSelect(ctx context.Context, targetEgressID string) ([]reconciler.RouteState, error) {
	pol, _, err := e.store.Read()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, errors.New("engine closed")
	}
	if e.manifest == nil || e.bypassed {
		e.mu.Unlock()
		return e.rec.Snapshot().Routes, nil
	}
	man := *e.manifest
	dp := e.dp
	budget := e.budget
	e.mu.Unlock()

	sel := budget.ClampSelection(pol.EffectiveSelection())
	nowAt := time.Now()
	exhaustedProvs, quotaByProv := e.effectiveQuotaStates(pol, nowAt)

	latURL := "https://www.gstatic.com/generate_204"
	if l, ok := pol.Checks["latency"].(map[string]any); ok {
		if u, ok := l["url"].(string); ok {
			trimmed := strings.TrimSpace(u)
			if trimmed != "" && !strings.Contains(trimmed, "127.0.0.1:1/") && !strings.HasSuffix(trimmed, "127.0.0.1:1") {
				latURL = trimmed
			}
		}
	}

	nodeByFull := make(map[string]compiler.ManifestNode, len(man.Nodes))
	for _, n := range man.Nodes {
		nodeByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}

	activeUnits := make([]compiler.RouteUnit, 0, len(man.RouteUnits))
	wantedFull := map[string]bool{}
	for _, ru := range man.RouteUnits {
		if targetEgressID != "" && ru.EgressID != targetEgressID {
			continue
		}
		activeUnits = append(activeUnits, ru)
		mr := pol.Egresses[ru.EgressID].ManualRegion
		for _, member := range ru.Members {
			if mn, ok := nodeByFull[member]; ok {
				if exhaustedProvs[mn.ProviderID] {
					continue
				}
				if mr != "" && mn.RegionID != mr {
					continue
				}
				wantedFull[member] = true
			}
		}
	}

	if measurer, ok := dp.(DelayMeasurer); ok && measurer != nil && len(wantedFull) > 0 {
		globalCap := sel.MaxProbeConcurrency
		if budget.Kind == runtimeprofile.KindMobileExtension {
			if globalCap < 8 {
				globalCap = 8
			}
		} else if globalCap <= 0 {
			globalCap = 3
		}
		perProvCap := sel.PerProviderProbeConcurrency
		if budget.Kind == runtimeprofile.KindMobileExtension {
			if perProvCap < 4 {
				perProvCap = 4
			}
		} else if perProvCap <= 0 {
			perProvCap = 1
		}
		globalSem := make(chan struct{}, globalCap)
		provSems := map[string]chan struct{}{}
		for _, n := range man.Nodes {
			if _, exists := provSems[n.ProviderID]; !exists {
				provSems[n.ProviderID] = make(chan struct{}, perProvCap)
			}
		}

		probeList := make([]string, 0, len(wantedFull))
		for full := range wantedFull {
			probeList = append(probeList, full)
		}
		sort.Strings(probeList)

		var wg sync.WaitGroup
		for _, full := range probeList {
			mn := nodeByFull[full]
			wg.Add(1)
			go func(fullLeaf string, node compiler.ManifestNode) {
				defer wg.Done()
				select {
				case globalSem <- struct{}{}:
					defer func() { <-globalSem }()
				case <-ctx.Done():
					return
				}
				psem := provSems[node.ProviderID]
				select {
				case psem <- struct{}{}:
					defer func() { <-psem }()
				case <-ctx.Done():
					return
				}
				delayMS, derr := measurer.MeasureNodeDelay(ctx, fullLeaf, latURL, 3000)
				pNode := prober.Node{
					ProviderID: node.ProviderID,
					Name:       node.Name,
					UID:        node.UID,
					Server:     node.Server,
					RegionID:   node.RegionID,
					Role:       node.Role,
					Billing:    node.Billing,
				}
				if derr == nil && delayMS > 0 {
					e.health.Put(prober.Sample{Node: pNode, State: prober.Available, DelayMS: delayMS, At: nowAt})
				} else {
					errMsg := "delay probe failed"
					if derr != nil {
						errMsg = derr.Error()
					}
					e.health.Put(prober.Sample{Node: pNode, State: prober.Failed, Error: errMsg, At: nowAt})
				}
			}(full, mn)
		}
		wg.Wait()

		allNodes := make([]prober.Node, 0, len(man.Nodes))
		for _, node := range man.Nodes {
			allNodes = append(allNodes, prober.Node{
				ProviderID: node.ProviderID,
				Name:       node.Name,
				UID:        node.UID,
				Server:     node.Server,
				RegionID:   node.RegionID,
				Role:       node.Role,
				Billing:    node.Billing,
				QuotaState: quotaByProv[node.ProviderID],
			})
		}
		e.health.RecordLayer1Round(allNodes, quotaByProv, nowAt)
	}

	existingByID := map[string]reconciler.RouteState{}
	for _, r := range e.rec.Snapshot().Routes {
		existingByID[r.ID] = r
	}
	unitByID := map[string]compiler.RouteUnit{}
	for _, ru := range man.RouteUnits {
		unitByID[ru.ID] = ru
	}

	updatedByID := make(map[string]reconciler.RouteState, len(man.RouteUnits))
	for k, v := range existingByID {
		updatedByID[k] = v
	}

	for _, ru := range activeUnits {
		eg := pol.Egresses[ru.EgressID]
		manualRegion := eg.ManualRegion
		regionMargin := sel.RegionSwitchMarginMS
		if eg.RegionSwitchMarginMS > 0 {
			regionMargin = eg.RegionSwitchMarginMS
		}
		leafMargin := sel.LeafSwitchMarginMS
		if eg.LeafSwitchMarginMS > 0 {
			leafMargin = eg.LeafSwitchMarginMS
		}

		candidates := make([]reconciler.Candidate, 0, len(ru.Members))
		for _, full := range ru.Members {
			mn, ok := nodeByFull[full]
			if !ok {
				continue
			}
			if exhaustedProvs[mn.ProviderID] {
				continue
			}
			if manualRegion == "" {
				if reg, rok := pol.Regions[mn.RegionID]; rok && reg.Mode == "manual_only" {
					continue
				}
			}
			smp, hasSmp := e.health.Get(mn.UID)
			avail := hasSmp && smp.State == prober.Available
			effDelay, degraded, _, _, _, _ := e.health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, smp.DelayMS, nowAt)
			candidates = append(candidates, reconciler.Candidate{
				ProviderID:       mn.ProviderID,
				RegionID:         mn.RegionID,
				NodeUID:          mn.UID,
				NodeName:         mn.Name,
				Role:             mn.Role,
				Billing:          mn.Billing,
				DelayMS:          smp.DelayMS,
				EffectiveDelayMS: effDelay,
				Degraded:         degraded,
				Available:        avail,
				Qualification:    prober.Passed,
			})
		}

		prev := existingByID[ru.ID]
		var curCand *reconciler.Candidate
		if prev.SelectedLeaf != "" {
			if mn, ok := nodeByFull[prev.SelectedLeaf]; ok && !exhaustedProvs[mn.ProviderID] {
				smp, hasSmp := e.health.Get(mn.UID)
				avail := hasSmp && smp.State == prober.Available
				effDelay, degraded, _, _, _, _ := e.health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, smp.DelayMS, nowAt)
				curCand = &reconciler.Candidate{
					ProviderID:       mn.ProviderID,
					RegionID:         mn.RegionID,
					NodeUID:          mn.UID,
					NodeName:         mn.Name,
					Role:             mn.Role,
					Billing:          mn.Billing,
					DelayMS:          smp.DelayMS,
					EffectiveDelayMS: effDelay,
					Degraded:         degraded,
					Available:        avail,
					Qualification:    prober.Passed,
				}
			}
		}

		dec := reconciler.SelectBest(candidates, curCand, manualRegion, regionMargin, leafMargin)
		if dec.Candidate.NodeName != "" {
			full := compiler.NodeName(dec.Candidate.ProviderID, dec.Candidate.NodeName)
			if dp != nil && (dec.Changed || prev.SelectedLeaf != full || prev.State != "normal") {
				if err := dp.SelectGroup(ru.Group, full); err != nil {
					return nil, err
				}
				if prev.SelectedLeaf != "" && prev.SelectedLeaf != full {
					_, _ = dp.CloseGroupConnections(ru.Group, full)
				}
			}
			switchedAt := prev.SwitchedAt
			if prev.SelectedLeaf != full {
				switchedAt = nowAt
			}
			updatedByID[ru.ID] = reconciler.RouteState{
				ID:                  ru.ID,
				EgressID:            ru.EgressID,
				Name:                ru.Name,
				SelectedGroup:       ru.Group,
				SelectedLeaf:        full,
				ProviderID:          dec.Candidate.ProviderID,
				RegionID:            dec.Candidate.RegionID,
				Role:                dec.Candidate.Role,
				DataPath:            "preferred",
				State:               "normal",
				DelayMS:             dec.Candidate.DelayMS,
				Qualification:       prober.Passed,
				FallbackRouteUnitID: ru.FallbackRouteUnitID,
				SwitchedAt:          switchedAt,
			}
		} else {
			target := "DIRECT"
			dataPath := "direct"
			state := "direct_degraded"
			if fbUnit, ok := unitByID[ru.FallbackRouteUnitID]; ok && fbUnit.Group != "" {
				target = fbUnit.Group
				dataPath = "fallback"
				state = "fallback_degraded"
			}
			if dp != nil {
				_ = dp.SelectGroup(ru.Group, target)
			}
			updatedByID[ru.ID] = reconciler.RouteState{
				ID:                  ru.ID,
				EgressID:            ru.EgressID,
				Name:                ru.Name,
				SelectedGroup:       target,
				DataPath:            dataPath,
				State:               state,
				FallbackRouteUnitID: ru.FallbackRouteUnitID,
			}
		}
	}

	orderedRoutes := make([]reconciler.RouteState, 0, len(man.RouteUnits))
	for _, ru := range man.RouteUnits {
		if rs, ok := updatedByID[ru.ID]; ok {
			orderedRoutes = append(orderedRoutes, rs)
		}
	}
	_ = e.rec.SetRoutes(ctx, orderedRoutes)
	normalCount := 0
	var primaryLeaf string
	var primaryDelay int
	var primaryEgress, primaryRegion, primaryProv string
	for _, rs := range orderedRoutes {
		if rs.State == "normal" {
			normalCount++
			if primaryLeaf == "" || rs.EgressID == "overseas" {
				primaryLeaf = rs.SelectedLeaf
				primaryDelay = rs.DelayMS
				primaryEgress = rs.EgressID
				primaryRegion = rs.RegionID
				primaryProv = rs.ProviderID
			}
		}
	}
	if len(wantedFull) > 0 {
		detail := map[string]any{
			"probed_nodes":  len(wantedFull),
			"normal_routes": normalCount,
		}
		if primaryEgress != "" {
			detail["egress_id"] = primaryEgress
		}
		if primaryRegion != "" {
			detail["region_id"] = primaryRegion
		}
		if primaryProv != "" {
			detail["provider_id"] = primaryProv
		}
		if primaryLeaf != "" {
			detail["leaf"] = primaryLeaf
		}
		if primaryDelay > 0 {
			d := primaryDelay
			e.apiSrv.EmitDecisionEvent(api.Event{
				Action:     "route.selected",
				Kind:       "route.selected",
				Message:    fmt.Sprintf("节点实测完成（%d 节点，%d 出口正常）", len(wantedFull), normalCount),
				EgressID:   primaryEgress,
				ProviderID: primaryProv,
				RegionID:   primaryRegion,
				Leaf:       primaryLeaf,
				DelayMS:    &d,
				Detail:     detail,
			})
		} else {
			e.apiSrv.EmitEvent("route.selected", fmt.Sprintf("节点实测完成（%d 节点，%d 出口正常）", len(wantedFull), normalCount), detail)
		}
	}
	e.persistStatusSnapshot()
	e.triggerCloudSync()
	return orderedRoutes, nil
}

func (e *Engine) handleSelect(ctx context.Context, egressID, region string, reconnect bool) error {
	target := egressID
	if region == "" || egressID == "auto" {
		target = ""
	}
	e.mu.Lock()
	_, hasMeasurer := e.dp.(DelayMeasurer)
	e.mu.Unlock()
	if hasMeasurer {
		routes, err := e.ProbeAndSelect(ctx, target)
		if err != nil {
			return err
		}
		if reconnect {
			e.mu.Lock()
			dp := e.dp
			e.mu.Unlock()
			if dp != nil {
				for _, rs := range routes {
					if (target == "" || rs.EgressID == target) && rs.SelectedGroup != "" {
						_, _ = dp.CloseGroupConnections(rs.SelectedGroup, rs.SelectedLeaf)
					}
				}
			}
		}
		return nil
	}
	return e.applyStaticRegionSelect(egressID, region, reconnect)
}

func (e *Engine) applyStaticRegionSelect(egressID, region string, reconnect bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.manifest == nil || e.dp == nil || e.bypassed {
		return nil
	}
	var targetUnit *compiler.RouteUnit
	for i := range e.manifest.RouteUnits {
		if e.manifest.RouteUnits[i].EgressID == egressID {
			targetUnit = &e.manifest.RouteUnits[i]
			break
		}
	}
	if targetUnit == nil {
		return nil
	}
	var chosen string
	for _, n := range e.manifest.Nodes {
		if region != "" && n.RegionID != region {
			continue
		}
		full := compiler.NodeName(n.ProviderID, n.Name)
		for _, member := range targetUnit.Members {
			if member == full {
				chosen = full
				break
			}
		}
		if chosen != "" {
			break
		}
	}
	if chosen == "" {
		return nil
	}
	if err := e.dp.SelectGroup(targetUnit.Group, chosen); err != nil {
		return err
	}
	if reconnect {
		_, _ = e.dp.CloseGroupConnections(targetUnit.Group, chosen)
	}
	return nil
}

// RuntimeMetrics snapshots Go memory usage, tunnel bypass state, and live dataplane counters.
func (e *Engine) RuntimeMetrics() RuntimeMetrics {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	e.mu.Lock()
	dp := e.dp
	kind := string(e.budget.Kind)
	softCap := e.budget.SoftHeapLimitBytes
	bypassed := e.bypassed
	netType := e.activeNet
	ssid := e.activeSSID
	e.mu.Unlock()

	var traffic TrafficSnapshot
	if tp, ok := dp.(TrafficProvider); ok && tp != nil {
		traffic = tp.ReadTraffic()
	}
	var tunStatus TUNStatus
	if tsp, ok := dp.(TUNStatusProvider); ok && tsp != nil {
		tunStatus = tsp.TUNStatus()
	}

	return RuntimeMetrics{
		ProfileKind:        kind,
		SoftHeapLimitBytes: softCap,
		HeapAllocBytes:     ms.HeapAlloc,
		HeapInuseBytes:     ms.HeapInuse,
		SysBytes:           ms.Sys,
		NumGoroutine:       runtime.NumGoroutine(),
		Bypassed:           bypassed,
		NetworkType:        netType,
		SSID:               ssid,
		Traffic:            traffic,
		TUN:                tunStatus,
	}
}

// SetTrustedSSIDs updates the Wi-Fi SSID allowlist where an upstream OPL NetFleet
// OpenWrt LAN gateway already provides transparent proxy service, allowing the
// device to pause its local tunnel and avoid double encapsulation.
func (e *Engine) SetTrustedSSIDs(ssids []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trustedSSIDs = normalizeSSIDSet(ssids)
}

// OnNetworkChanged handles NWPathMonitor path/SSID changes on iOS and macOS.
func (e *Engine) OnNetworkChanged(networkType, ssid string) NetworkTransition {
	e.mu.Lock()
	defer e.mu.Unlock()

	normNet := strings.ToLower(strings.TrimSpace(networkType))
	cleanSSID := strings.TrimSpace(ssid)
	shouldBypass := normNet == "wifi" && cleanSSID != "" && e.trustedSSIDs[strings.ToLower(cleanSSID)]

	prevBypassed := e.bypassed
	prevNet := e.activeNet
	e.activeNet = normNet
	e.activeSSID = cleanSSID
	e.bypassed = shouldBypass

	action := "steady"
	switch {
	case shouldBypass && !prevBypassed:
		if e.dp != nil {
			_ = e.dp.CloseAll()
		}
		_ = e.rec.SetRuntimeState(context.Background(), false, true, false)
		action = "entered_trusted_ssid_bypass"
	case !shouldBypass && prevBypassed:
		_ = e.rec.SetRuntimeState(context.Background(), true, true, false)
		action = "resumed_from_trusted_ssid"
	case !shouldBypass && prevNet != "" && prevNet != normNet:
		if e.dp != nil {
			_ = e.dp.CloseAll()
		}
		action = "flushed_on_interface_handover"
	}

	return NetworkTransition{
		NetworkType: normNet,
		SSID:        cleanSSID,
		Bypassed:    shouldBypass,
		Action:      action,
	}
}

// OnMemoryWarning responds to Darwin / NEPacketTunnelProvider memory pressure by
// halving cached qualification entries and returning unused Go heap pages to XNU.
func (e *Engine) OnMemoryWarning() prober.CompactionStats {
	e.mu.Lock()
	var validUIDs map[string]bool
	var policySHA string
	if e.manifest != nil {
		policySHA = e.manifest.PolicySHA
		validUIDs = make(map[string]bool, len(e.manifest.Nodes))
		for _, n := range e.manifest.Nodes {
			if n.UID != "" {
				validUIDs[n.UID] = true
			}
		}
	}
	emergencyCap := e.budget.QualificationCacheMaxEntries / 2
	if emergencyCap < 32 {
		emergencyCap = 32
	}
	e.mu.Unlock()

	stats := e.health.CompactMemory(validUIDs, policySHA, emergencyCap)
	runtime.GC()
	debug.FreeOSMemory()
	return stats
}

// Close flushes evidence and releases background reconciler and dataplane resources.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	bgCancel := e.bgCancel
	dp := e.dp
	ledger := e.ledger
	rec := e.rec
	e.mu.Unlock()

	if bgCancel != nil {
		bgCancel()
	}
	e.bgWG.Wait()

	if sh, ok := dp.(Shutdowner); ok && sh != nil {
		_ = sh.Shutdown()
	} else if dp != nil {
		_ = dp.CloseAll()
	}
	if ledger != nil {
		_ = ledger.Flush(true)
	}
	if rec != nil {
		rec.Close()
	}
	return nil
}

func (e *Engine) isBypassed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bypassed
}

func (e *Engine) triggerCloudSync() {
	e.mu.Lock()
	closed := e.closed
	siteSync := e.siteSync
	e.mu.Unlock()
	if closed || siteSync == nil {
		return
	}
	siteSync.TriggerSync()
}

func (e *Engine) persistStatusSnapshot() {
	e.mu.Lock()
	closed := e.closed
	apiSrv := e.apiSrv
	appGroupDir := e.cfg.AppGroupDir
	e.mu.Unlock()
	if closed || apiSrv == nil || strings.TrimSpace(appGroupDir) == "" {
		return
	}
	snap := apiSrv.BuildStatusSnapshot(e.projectionOptions())
	target := filepath.Join(appGroupDir, "telemetry", "latest-status.json")
	_ = policy.AtomicWriteJSON(target, snap)
}

func (e *Engine) effectiveQuotaStates(pol policy.PolicyDocumentV3, now time.Time) (map[string]bool, map[string]string) {
	exhausted := make(map[string]bool, len(pol.Providers))
	states := make(map[string]string, len(pol.Providers))
	bySec := map[string]subscriptions.Source{}
	if e.subs != nil {
		_ = e.subs.Load()
		for _, s := range e.subs.List() {
			if s.ID != "" {
				bySec[s.ID] = s
			}
			if s.Section != "" {
				bySec[s.Section] = s
			}
		}
	}
	for pid, pr := range pol.Providers {
		if pr.Quota != nil && pr.Quota.State != "" {
			states[pid] = pr.Quota.State
		}
		if isQuotaExhausted(pr.Quota, now) {
			exhausted[pid] = true
			states[pid] = "exhausted"
		}
		sec := pr.Section
		if sec == "" {
			sec = pid
		}
		if src, ok := bySec[pid]; ok || bySec[sec].ID != "" {
			if !ok {
				src = bySec[sec]
			}
			cq := convertSubscriptionQuota(src.Quota)
			if states[pid] == "" && cq.State != "" {
				states[pid] = cq.State
			}
			if isQuotaExhausted(&cq, now) {
				exhausted[pid] = true
				states[pid] = "exhausted"
			}
		}
	}
	return exhausted, states
}

func isQuotaExhausted(q *policy.Quota, now time.Time) bool {
	if q == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(q.State), "exhausted") {
		return true
	}
	if q.RemainingBytes != nil && *q.RemainingBytes <= 0 {
		return true
	}
	if q.TotalBytes != nil && *q.TotalBytes == 0 {
		return true
	}
	if q.ExpiresAt != nil {
		raw := strings.TrimSpace(*q.ExpiresAt)
		if raw != "" {
			exp, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				exp, err = time.Parse(time.RFC3339, raw)
			}
			if err == nil && !exp.IsZero() && !exp.After(now) {
				return true
			}
		}
	}
	return false
}

func normalizeSSIDSet(ssids []string) map[string]bool {
	out := make(map[string]bool, len(ssids))
	for _, s := range ssids {
		if clean := strings.ToLower(strings.TrimSpace(s)); clean != "" {
			out[clean] = true
		}
	}
	return out
}
