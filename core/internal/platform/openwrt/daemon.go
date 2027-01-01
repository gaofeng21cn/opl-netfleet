package openwrt

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/evidence"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type DaemonOptions struct {
	Version              string
	StateDir             string
	SocketPath           string
	HTTPAddr             string
	BundleFile           string
	ProbesFile           string
	Token                string
	RuleBundlePubKey     string
	DirectCDNAddr        string
	DirectCDNRuntimePath string
	GatewayCfg           *GatewayConfig
	PollInterval               time.Duration
	HealthCheckInterval        time.Duration
	QualificationCheckInterval time.Duration
	Layer1Timeout              time.Duration
}

// Daemon hosts the long-lived OpenWrt control plane on /var/run/opl-netfleet/netfleetd.sock.
type Daemon struct {
	opts         DaemonOptions
	mu           sync.Mutex
	bgMu         sync.Mutex
	bgStateMu    sync.Mutex
	activeCycles map[uint64]context.CancelFunc
	cycleSeq     atomic.Uint64
	generation   atomic.Uint64
	plat         *Platform
	rec          *reconciler.Reconciler
	subs         *subscriptions.Manager
	apiSrv       *api.Server
	base         *policy.BaseBundle
	probes       *prober.ProbePackage
	ruleBundle   *rulebundle.Manager
	directCDN    *directcdn.Manager
	health       *prober.HealthTable
	ledger       *evidence.Ledger
	manifest     *compiler.Manifest
	slotPool     *prober.SlotPool
	store        *policy.Store
	pending      atomic.Bool
	lockFile     *os.File
	httpSrv      *http.Server
	listeners    []net.Listener
	siteSync     *sitesync.Manager

	runtimeHealth           *reconciler.RuntimeHealthMonitor
	runtimeRecoveryAt       time.Time
	runtimeRecoveryCooldown time.Duration
	runtimeReady            func(context.Context) (bool, error)
	runtimeNow              func() time.Time

	healthStreaks                 map[string]int
	healthFailoverAt              map[string]time.Time
	healthProbe                   func(context.Context, []prober.Node) (map[string]bool, error)
	healthReselect                func(context.Context, uint64, string) error
	healthNow                     func() time.Time
	healthCooldown                time.Duration
	lastHealthCheck               time.Time
	lastQualCheck                 time.Time
	qualCheckFn                   func(context.Context, uint64) ([]reconciler.ActiveQualificationDenial, error)
	speedTracker                  *reconciler.TrafficSpeedTracker
	logWatcher                    *reconciler.LogWatcher
	postUpgradeRecompileAttempted bool
}

func RunDaemon(ctx context.Context, opts DaemonOptions) error {
	d, err := NewDaemon(opts)
	if err != nil {
		return err
	}
	return d.Serve(ctx)
}

func NewDaemon(opts DaemonOptions) (*Daemon, error) {
	if opts.StateDir == "" {
		opts.StateDir = "/etc/opl-netfleet"
	}
	if opts.SocketPath == "" {
		opts.SocketPath = "/var/run/opl-netfleet/netfleetd.sock"
	}
	if opts.Version == "" {
		if meta := readBuildMetaFromDisk(""); meta != nil {
			if pv, _ := meta["package_version"].(string); strings.TrimSpace(pv) != "" {
				opts.Version = strings.TrimSpace(pv)
			} else if v, _ := meta["version"].(string); strings.TrimSpace(v) != "" {
				opts.Version = strings.TrimSpace(v)
			}
		}
		if opts.Version == "" {
			opts.Version = "1.4.4"
		}
	}
	if err := ensurePrivateDir(opts.StateDir); err != nil {
		return nil, err
	}
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = opts.StateDir
	if opts.GatewayCfg != nil {
		gwCfg = *opts.GatewayCfg
	}
	gw := NewGateway(gwCfg)
	plat := NewPlatform(opts.StateDir, gw)
	plat.BuildVersion = opts.Version
	if meta := readBuildMetaFromDisk(opts.Version); meta != nil {
		if sc, ok := meta["source_commit"].(string); ok {
			plat.BuildCommit = sc
		}
	}

	rbMgr := rulebundle.NewManager(rulebundle.ManagerOptions{
		StateDir:       opts.StateDir,
		SeedDir:        opts.StateDir,
		RunningVersion: opts.Version,
		EmbeddedPubKey: opts.RuleBundlePubKey,
		HTTPClient:     plat.HTTPClient,
		EnsureRulesetsFn: func(ctx context.Context, lockRaw []byte, mirrorOrigin, bearer string) error {
			return plat.EnsureRulesetsFromLock(ctx, lockRaw, mirrorOrigin, bearer, nil)
		},
	})

	var basePtr *policy.BaseBundle
	var probesPtr *prober.ProbePackage
	var directCDNRaw []byte

	if loaded, _, rbErr := rbMgr.LoadEffective(); rbErr == nil {
		bCopy := loaded.Base
		basePtr = &bCopy
		pCopy := loaded.Probes
		probesPtr = &pCopy
		directCDNRaw = loaded.DirectCDNRaw
		plat.RulesetsLockBytes = loaded.RulesetsLockRaw
		plat.RuleBundleVersion = loaded.Version
	}
	if opts.BundleFile != "" {
		if b, err := policy.LoadBaseV2(opts.BundleFile); err == nil {
			basePtr = &b
		}
	} else if basePtr == nil {
		if b, err := policy.LoadBaseV2(filepath.Join(opts.StateDir, "policy-sources", "base-v2.json")); err == nil {
			basePtr = &b
		}
	}
	if opts.ProbesFile != "" {
		if raw, err := os.ReadFile(opts.ProbesFile); err == nil {
			if pkg, perr := prober.LoadPackage(raw); perr == nil {
				probesPtr = &pkg
			}
		}
	} else if probesPtr == nil {
		if raw, err := os.ReadFile(filepath.Join(opts.StateDir, "probes.v1.json")); err == nil {
			if pkg, perr := prober.LoadPackage(raw); perr == nil {
				probesPtr = &pkg
			}
		} else if pkg, derr := prober.LoadDefaultPackage(); derr == nil {
			probesPtr = &pkg
		}
	}

	subs := subscriptions.NewManager(filepath.Join(opts.StateDir, "subscriptions"))
	_ = subs.Load()
	mclient, _ := plat.ControllerClient(context.Background())
	rec := reconciler.New(plat, mclient, filepath.Join(opts.StateDir, "recovery.json"))

	siteSync := sitesync.NewManager(sitesync.Options{StateDir: opts.StateDir})
	d := &Daemon{
		opts:                    opts,
		plat:                    plat,
		rec:                     rec,
		subs:                    subs,
		base:                    basePtr,
		probes:                  probesPtr,
		ruleBundle:              rbMgr,
		health:                  prober.NewHealthTable(),
		ledger:                  evidence.NewLedger(filepath.Join(opts.StateDir, "evidence.json")),
		store:                   policy.NewStore(filepath.Join(opts.StateDir, "policy.json")),
		siteSync:                siteSync,
		runtimeHealth:           &reconciler.RuntimeHealthMonitor{},
		runtimeRecoveryCooldown: 5 * time.Minute,
		runtimeNow:              time.Now,
		healthStreaks:           map[string]int{},
		healthFailoverAt:        map[string]time.Time{},
		healthNow:               time.Now,
		healthCooldown:          60 * time.Second,
		speedTracker:            reconciler.NewTrafficSpeedTracker(),
		activeCycles:            map[uint64]context.CancelFunc{},
	}
	d.health.HydrateNodeMaxBandwidth(d.ledger.NodeMaxBandwidths())
	dcAddr := opts.DirectCDNAddr
	if dcAddr == "" {
		if opts.StateDir == "/etc/opl-netfleet" {
			dcAddr = "0.0.0.0:18080"
		} else {
			dcAddr = "127.0.0.1:0"
		}
	}
	dcRuntimePath := opts.DirectCDNRuntimePath
	if dcRuntimePath == "" {
		if opts.StateDir == "/etc/opl-netfleet" {
			dcRuntimePath = "/var/run/opl-netfleet/direct-cdn-runtime.json"
		} else {
			dcRuntimePath = filepath.Join(opts.StateDir, "direct-cdn-runtime.json")
		}
	}
	dcMgr := directcdn.NewManager(directcdn.ManagerOptions{
		RuntimePath:   dcRuntimePath,
		ListenAddr:    dcAddr,
		OutboundIface: d.wanOutboundDevice,
		BypassMark:    d.bypassFWMark,
		OnStateChange: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = d.runBackground(ctx, func(cycle context.Context, generation uint64) error {
				p, _, err := d.store.Read()
				if err != nil || !p.Main.Enabled || !d.isRuntimeActive(cycle) {
					return nil
				}
				return d.compileAndReloadUnderBG(cycle, generation, p, true)
			})
		},
	})
	if len(directCDNRaw) > 0 {
		_ = dcMgr.UpdateConfig(directCDNRaw)
	}
	d.directCDN = dcMgr
	d.plat.DirectCDN = dcMgr
	d.plat.Probes = d.probes

	eventsPath := ""
	if opts.StateDir == "/etc/opl-netfleet" {
		eventsPath = "/var/lib/opl-netfleet/events.json"
	}
	apiSrv, err := api.NewServer(api.Options{
		StateDir:      opts.StateDir,
		PolicyPath:    filepath.Join(opts.StateDir, "policy.json"),
		EventsPath:    eventsPath,
		BearerToken:   opts.Token,
		EventCapacity: runtimeprofile.Gateway().EventCapacity,
		Reconciler:    rec,
		Subscriptions: subs,
		BaseBundle:    basePtr,
		Probes:        probesPtr,
		RuleBundle:    rbMgr,
		DirectCDN:     dcMgr,
		Health:        d.health,
		Ledger:        d.ledger,
		Mihomo:        mclient,
		Version:       opts.Version,
		Mode:          "netfleet",
		Cloud:         siteSync,
		OnPolicyApply: func(ctx context.Context, p policy.PolicyDocumentV3) error {
			return d.applyPolicyBackground(ctx, p)
		},
		OnSelect: func(ctx context.Context, egressID, region string, reconnect bool) error {
			return d.selectBackground(ctx, egressID, reconnect)
		},
	})
	if err != nil {
		dcMgr.StopAndCleanup()
		rec.Close()
		return nil, err
	}
	d.apiSrv = apiSrv
	d.logWatcher = reconciler.NewLogWatcher(reconciler.LogWatcherOptions{
		Client: func() *reconciler.MihomoClient {
			if !d.rec.Snapshot().Active {
				return nil
			}
			c, _ := d.plat.ControllerClient(context.Background())
			return c
		},
		Health: d.health,
		Manifest: func() *compiler.Manifest {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.manifest
		},
		Routes: func() []reconciler.RouteState {
			return d.rec.Snapshot().Routes
		},
		ActiveLeafRoutes: d.activeLeafRoutes,
		OnDegradedEgress: func(ctx context.Context, egressID, leaf, nodeUID string, _ float64) {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			_ = d.runBackground(rctx, func(cycle context.Context, generation uint64) error {
				p, _, perr := d.store.Read()
				if perr != nil || !p.Main.Enabled || !d.rec.Snapshot().Active {
					return nil
				}
				if !d.egressUsesLeaf(egressID, leaf) {
					return nil
				}
				nowAt := d.now()
				var provID, regID string
				for _, r := range d.rec.Snapshot().Routes {
					if r.EgressID == egressID && r.DataPath == "preferred" {
						provID, regID = r.ProviderID, r.RegionID
						break
					}
				}
				nodeKey := nonEmptyStr(nodeUID, leaf)
				if d.ledger.ObserveFailoverForNode(provID, regID, nodeKey, nowAt) {
					if nodeUID != "" || provID != "" {
						d.health.ObserveFailoverWithProvider(nodeUID, provID, nowAt)
					}
					d.health.RecordTimelineFailover(provID, regID, nowAt)
				}
				d.apiSrv.EmitEvent("egress.failover", "活动节点出现连续代理会话异常，已触发同区优先重选", map[string]any{
					"egress_id": egressID, "leaf": leaf, "trigger": "passive_log",
				})
				return d.runSelectionTargetUnderBG(cycle, generation, egressID)
			})
		},
		Now: d.now,
	})
	siteSync.SetAdapter(&daemonCloudAdapter{d: d})
	d.syncSubscriptionsFromUCI(context.Background())
	policyPath := filepath.Join(opts.StateDir, "policy.json")
	if p, rev, err := maybeMigratePolicy(policyPath, basePtr, d.store); err == nil {
		apiSrv.SetPolicyState(p, rev)
		_ = dcMgr.ReconcilePolicy(p)
		if b, merr := os.ReadFile(filepath.Join(plat.ProviderStageDir(), "manifest.json")); merr == nil {
			var man compiler.Manifest
			if json.Unmarshal(b, &man) == nil {
				d.manifest = &man
				apiSrv.SetManifest(&man)
			}
		}
	}
	return d, nil
}

type bundleSnapshot struct {
	base              *policy.BaseBundle
	probes            *prober.ProbePackage
	platProbes        *prober.ProbePackage
	rulesetsLockBytes []byte
	ruleBundleVersion string
}

func (d *Daemon) snapshotBundleLocked() bundleSnapshot {
	return bundleSnapshot{
		base:              d.base,
		probes:            d.probes,
		platProbes:        d.plat.Probes,
		rulesetsLockBytes: append([]byte(nil), d.plat.RulesetsLockBytes...),
		ruleBundleVersion: d.plat.RuleBundleVersion,
	}
}

func (d *Daemon) restoreBundleLocked(s bundleSnapshot) {
	d.base = s.base
	d.probes = s.probes
	d.plat.Probes = s.platProbes
	d.plat.RulesetsLockBytes = append([]byte(nil), s.rulesetsLockBytes...)
	d.plat.RuleBundleVersion = s.ruleBundleVersion
	if d.apiSrv != nil {
		d.apiSrv.SetBaseBundle(s.base)
		d.apiSrv.SetProbes(s.probes)
	}
}

func (d *Daemon) applyLoadedBundleLocked(loaded rulebundle.Loaded) {
	bCopy := loaded.Base
	pCopy := loaded.Probes
	d.base = &bCopy
	d.probes = &pCopy
	d.plat.Probes = d.probes
	d.plat.RulesetsLockBytes = loaded.RulesetsLockRaw
	d.plat.RuleBundleVersion = loaded.Version
	if d.apiSrv != nil {
		d.apiSrv.SetBaseBundle(d.base)
		d.apiSrv.SetProbes(d.probes)
	}
	if d.directCDN != nil && len(loaded.DirectCDNRaw) > 0 {
		_ = d.directCDN.UpdateConfig(loaded.DirectCDNRaw)
	}
}

const defaultDirectCDNBypassMark = "0x20000000"

func (d *Daemon) bypassFWMark() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	raw := strings.TrimSpace(d.plat.Gateway.uciGet(ctx, "proxy", "bypass_fwmark", ""))
	if raw == "" {
		return defaultDirectCDNBypassMark
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return defaultDirectCDNBypassMark
	}
	return fields[0]
}

func (d *Daemon) wanOutboundDevice() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UBUSBin, "call", "network.interface", "status", `{"interface":"wan"}`)
	if err != nil || len(out) == 0 {
		return ""
	}
	var st struct {
		L3Device string `json:"l3_device"`
		Device   string `json:"device"`
	}
	if json.Unmarshal(out, &st) != nil {
		return ""
	}
	if strings.TrimSpace(st.L3Device) != "" {
		return strings.TrimSpace(st.L3Device)
	}
	return strings.TrimSpace(st.Device)
}

func (d *Daemon) Close() error {
	if d.ledger != nil {
		_ = d.ledger.Flush(true)
	}
	if d.directCDN != nil {
		d.directCDN.StopAndCleanup()
	}
	if d.rec != nil {
		d.rec.Close()
	}
	return nil
}

func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/openwrt/rpc", d.handleOpenWrtRPC)
	mux.Handle("/", d.apiSrv.Handler())
	return mux
}

var unixUmaskMu sync.Mutex

func listenPrivateUnixSocket(sockPath string) (net.Listener, error) {
	dir := filepath.Dir(sockPath)
	tmpSock := filepath.Join(dir, ".nf.sock")
	if len(tmpSock) < 100 && tmpSock != sockPath {
		_ = os.Remove(tmpSock)
		if ln, err := net.Listen("unix", tmpSock); err == nil {
			if ul, ok := ln.(*net.UnixListener); ok {
				ul.SetUnlinkOnClose(false)
			}
			if cerr := os.Chmod(tmpSock, 0o600); cerr != nil {
				ln.Close()
				_ = os.Remove(tmpSock)
				return nil, cerr
			}
			if rerr := os.Rename(tmpSock, sockPath); rerr != nil {
				ln.Close()
				_ = os.Remove(tmpSock)
				return nil, rerr
			}
			return ln, nil
		}
	}
	unixUmaskMu.Lock()
	oldUmask := syscall.Umask(0o177)
	ln, err := net.Listen("unix", sockPath)
	syscall.Umask(oldUmask)
	unixUmaskMu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (d *Daemon) Serve(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(d.opts.SocketPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(d.opts.SocketPath)
	ln, err := listenPrivateUnixSocket(d.opts.SocketPath)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(d.opts.SocketPath); statErr != nil {
		ln.Close()
		_ = os.Remove(d.opts.SocketPath)
		return statErr
	} else if info.Mode().Perm() != 0o600 {
		ln.Close()
		_ = os.Remove(d.opts.SocketPath)
		return fmt.Errorf("unix socket mode is %o, want 600", info.Mode().Perm())
	}
	srv := &http.Server{Handler: d.Handler()}
	d.httpSrv = srv
	d.listeners = append(d.listeners, ln)
	go func() { _ = srv.Serve(ln) }()

	if d.opts.HTTPAddr != "" {
		if hln, herr := net.Listen("tcp", d.opts.HTTPAddr); herr == nil {
			d.listeners = append(d.listeners, hln)
			go func() { _ = srv.Serve(hln) }()
		}
	}

	bgCtx, cancelBg := context.WithCancel(ctx)
	defer cancelBg()
	go d.automationLoop(bgCtx)
	if d.logWatcher != nil {
		go d.logWatcher.Run(bgCtx)
	}
	if d.directCDN != nil {
		go d.directCDN.Loop(bgCtx)
	}
	if d.siteSync != nil {
		go d.siteSync.Loop(bgCtx)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	select {
	case <-ctx.Done():
	case <-sigCh:
	}
	cancelBg()
	d.cancelActiveCycles()
	shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	for _, l := range d.listeners {
		_ = l.Close()
	}
	_ = os.Remove(d.opts.SocketPath)
	if d.directCDN != nil {
		d.directCDN.StopAndCleanup()
	}
	d.rec.Close()
	return nil
}

func (d *Daemon) cancelActiveCycles() {
	d.bgStateMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(d.activeCycles))
	for _, cancel := range d.activeCycles {
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	d.bgStateMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (d *Daemon) now() time.Time {
	if d.healthNow != nil {
		return d.healthNow()
	}
	return time.Now()
}

func (d *Daemon) healthInterval() time.Duration {
	if d.opts.HealthCheckInterval > 0 {
		return d.opts.HealthCheckInterval
	}
	return 45 * time.Second
}

func (d *Daemon) qualificationInterval() time.Duration {
	if d.opts.QualificationCheckInterval > 0 {
		return d.opts.QualificationCheckInterval
	}
	return 3 * time.Minute
}

func (d *Daemon) currentGeneration() uint64 {
	return d.generation.Load()
}

func (d *Daemon) applyPolicyBackground(ctx context.Context, p policy.PolicyDocumentV3) error {
	return d.compileAndReloadBackground(ctx, d.currentGeneration(), p, true)
}

func (d *Daemon) runBackground(ctx context.Context, fn func(context.Context, uint64) error) error {
	cycleCtx, cancel := context.WithCancel(ctx)
	cycleID := d.cycleSeq.Add(1)
	d.bgStateMu.Lock()
	if d.activeCycles == nil {
		d.activeCycles = map[uint64]context.CancelFunc{}
	}
	d.activeCycles[cycleID] = cancel
	d.bgStateMu.Unlock()
	defer func() {
		cancel()
		d.bgStateMu.Lock()
		delete(d.activeCycles, cycleID)
		d.bgStateMu.Unlock()
	}()

	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	if err := cycleCtx.Err(); err != nil {
		return err
	}
	return fn(cycleCtx, d.currentGeneration())
}

func (d *Daemon) commitGeneration(generation uint64) error {
	if d.generation.Load() != generation {
		return context.Canceled
	}
	return nil
}

func (d *Daemon) reconcileStartupActive(ctx context.Context) {
	if d.rec.Snapshot().Active {
		return
	}
	d.mu.Lock()
	manifestReady := d.manifest != nil
	d.mu.Unlock()
	if !manifestReady || d.rec.Snapshot().Active || !d.isRuntimeActive(ctx) {
		return
	}
	d.mu.Lock()
	if d.manifest == nil {
		d.mu.Unlock()
		return
	}
	manifest := *d.manifest
	p, _, err := d.store.Read()
	if err == nil && p.Main.Enabled {
		d.ensureRuntimeClientsLocked(ctx)
	}
	d.mu.Unlock()
	if err == nil && p.Main.Enabled {
		_ = d.rec.HydrateFromLive(ctx, p, manifest)
	}
}
