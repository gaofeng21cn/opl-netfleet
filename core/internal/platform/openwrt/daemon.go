package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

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
	PollInterval         time.Duration
	HealthCheckInterval  time.Duration
	Layer1Timeout        time.Duration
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
			opts.Version = "1.1.0"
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

func (d *Daemon) automationLoop(ctx context.Context) {
	pollEvery := d.opts.PollInterval
	if pollEvery <= 0 {
		pollEvery = 15 * time.Second
	}
	pollTick := time.NewTicker(pollEvery)
	defer pollTick.Stop()
	lastSelect := time.Time{}
	lastRefresh := time.Time{}
	lastBundleFeedCheck := time.Time{}
	startup := true
	for {
		_ = d.runBackground(ctx, func(cycle context.Context, generation uint64) error {
			return d.automationCycle(cycle, generation, startup, &lastSelect, &lastRefresh)
		})
		if !startup {
			if d.ruleBundle != nil && (d.siteSync == nil || !d.siteSync.Status(ctx).Connected) {
				if lastBundleFeedCheck.IsZero() || time.Since(lastBundleFeedCheck) >= 12*time.Hour {
					lastBundleFeedCheck = time.Now()
					_ = d.runBackground(ctx, func(cycle context.Context, generation uint64) error {
						feed := d.readReleaseFeed()
						if feed.URL == "" {
							return nil
						}
						changed, loaded, ferr := d.ruleBundle.SyncFromReleaseFeed(cycle, feed.URL, feed.AllowInsecure)
						if ferr != nil || !changed {
							return nil
						}
						d.mu.Lock()
						d.applyLoadedBundleLocked(loaded)
						curPol, _, rerr := d.store.Read()
						d.mu.Unlock()
						if rerr == nil && d.isRuntimeActive(cycle) {
							return d.compileAndReloadUnderBG(cycle, generation, curPol, true)
						}
						return nil
					})
				}
			}
			d.maybeAutoUpgrade(ctx)
		}
		startup = false
		select {
		case <-ctx.Done():
			return
		case <-pollTick.C:
		}
	}
}

func (d *Daemon) automationCycle(ctx context.Context, generation uint64, startup bool, lastSelect, lastRefresh *time.Time) error {
	d.reconcileStartupActive(ctx)
	d.expireTemporaryCardsUnderBG(ctx, generation)

	now := d.now()
	d.mu.Lock()
	p, _, err := d.store.Read()
	manifestReady := d.manifest != nil
	runtimeActive := d.rec.Snapshot().Active
	healthInterval := d.healthInterval()
	d.mu.Unlock()
	if err != nil || !p.Main.Enabled {
		d.resetRuntimeHealth()
		return nil
	}

	if err := d.checkRuntimeHealth(ctx, generation, p); err != nil {
		return err
	}
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	if !manifestReady || !runtimeActive {
		return nil
	}
	if startup {
		d.maybePostUpgradeHotRecompile(ctx, generation, p)
	}
	d.samplePassiveTrafficSpeed(ctx, generation)
	if p.Automation.Enabled {
		selEvery := time.Duration(maxInt(p.Automation.SelectionIntervalSeconds, 300)) * time.Second
		if lastSelect.IsZero() || now.Sub(*lastSelect) >= selEvery {
			if err := d.runSelectionTargetUnderBG(ctx, generation, ""); err != nil {
				return err
			}
			*lastSelect = d.now()
		}
		if !startup && p.Automation.SubscriptionRefreshEnabled {
			refEvery := time.Duration(maxInt(p.Automation.SubscriptionRefreshIntervalSeconds, 1800)) * time.Second
			if lastRefresh.IsZero() || now.Sub(*lastRefresh) >= refEvery {
				if _, err := d.refreshSubscriptionsUnderBG(ctx, generation, ""); err != nil {
					fmt.Fprintf(os.Stderr, "netfleetd: subscription refresh failed: %v\n", err)
				}
				*lastRefresh = d.now()
			}
		}
	}
	if lastHealth := d.lastHealthCheck; lastHealth.IsZero() || now.Sub(lastHealth) >= healthInterval {
		d.lastHealthCheck = now
		if err := d.checkActiveNodeHealth(ctx, generation); err != nil {
			return err
		}
	}
	return nil
}

func (d *Daemon) needsPostUpgradeRecompileLocked() bool {
	if d.manifest == nil {
		return false
	}
	if d.plat.BuildVersion != "" && d.plat.BuildVersion != "dev" && d.manifest.BuiltByVersion != d.plat.BuildVersion {
		return true
	}
	if d.plat.BuildCommit != "" && d.manifest.BuiltByCommit != d.plat.BuildCommit {
		return true
	}
	if d.plat.RuleBundleVersion != "" && d.manifest.RuleBundleVersion != d.plat.RuleBundleVersion {
		return true
	}
	return false
}

func (d *Daemon) maybePostUpgradeHotRecompile(ctx context.Context, generation uint64, p policy.PolicyDocumentV3) {
	d.mu.Lock()
	if d.postUpgradeRecompileAttempted || !d.needsPostUpgradeRecompileLocked() {
		d.mu.Unlock()
		return
	}
	d.postUpgradeRecompileAttempted = true
	prevVersion := d.manifest.BuiltByVersion
	prevBundle := d.manifest.RuleBundleVersion
	d.mu.Unlock()

	if err := d.compileAndReloadUnderBG(ctx, generation, p, true); err != nil {
		fmt.Fprintf(os.Stderr, "netfleetd: post-upgrade hot recompile skipped/failed: %v\n", err)
		d.apiSrv.EmitEvent("runtime.post_upgrade_recompile_failed", "版本升级后自动热重编失败，继续沿用现有配置", map[string]any{
			"error": err.Error(),
		})
		return
	}
	d.apiSrv.EmitEvent("runtime.post_upgrade_recompiled", "检测到版本或规则包升级，已完成无感热重编", map[string]any{
		"previous_version":      prevVersion,
		"version":               d.plat.BuildVersion,
		"previous_rule_bundle":  prevBundle,
		"rule_bundle_version":   d.plat.RuleBundleVersion,
	})
}

func (d *Daemon) resetRuntimeHealth() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runtimeHealth.Reset()
}

func (d *Daemon) checkRuntimeHealth(ctx context.Context, generation uint64, p policy.PolicyDocumentV3) error {
	readyFn := d.runtimeReady
	if readyFn == nil {
		readyFn = d.plat.Ready
	}
	ready, _ := readyFn(ctx)
	now := d.runtimeNow()
	if now.IsZero() {
		now = time.Now()
	}
	d.mu.Lock()
	if !d.runtimeRecoveryAt.IsZero() && now.Sub(d.runtimeRecoveryAt) < d.runtimeRecoveryCooldown {
		d.mu.Unlock()
		return nil
	}
	trigger := d.runtimeHealth.Observe(ready, d.runtimeGraceLocked(p), now)
	if trigger {
		d.runtimeRecoveryAt = now
	}
	d.mu.Unlock()
	if !trigger {
		return nil
	}
	d.mu.Lock()
	grace := d.runtimeGraceLocked(p)
	d.mu.Unlock()
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.apiSrv.EmitEvent("runtime.recovery_triggered", "运行时连续未就绪，已触发恢复", map[string]any{
		"grace_seconds": int(grace / time.Second),
	})
	ref := p.RecoveryProfile.Ref
	if ref == "" {
		ref = "file:Original.json"
	}
	err := d.rec.Recover(ctx, ref, "runtime_grace_exceeded")
	if err != nil {
		d.apiSrv.EmitEvent("runtime.recovery_failed", "运行时恢复失败", map[string]any{"error": err.Error()})
		return err
	}
	return nil
}

func (d *Daemon) runtimeGraceLocked(p policy.PolicyDocumentV3) time.Duration {
	seconds := p.Automation.RuntimeGraceSeconds
	if seconds <= 0 {
		seconds = 45
	}
	return time.Duration(seconds) * time.Second
}

func (d *Daemon) checkActiveNodeHealth(ctx context.Context, generation uint64) error {
	d.mu.Lock()
	routes := d.rec.Snapshot().Routes
	manifest := d.manifest
	if manifest == nil {
		d.mu.Unlock()
		return nil
	}
	man := *manifest
	probeFn := d.healthProbe
	d.mu.Unlock()

	nodesByFull := map[string]compiler.ManifestNode{}
	for _, n := range man.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	leafEgresses := map[string][]string{}
	activeNodes := map[string]prober.Node{}
	for _, route := range routes {
		if route.DataPath != "preferred" || route.SelectedLeaf == "" {
			continue
		}
		if route.EgressID != "" && !slices.Contains(leafEgresses[route.SelectedLeaf], route.EgressID) {
			leafEgresses[route.SelectedLeaf] = append(leafEgresses[route.SelectedLeaf], route.EgressID)
		}
		if _, exists := activeNodes[route.SelectedLeaf]; exists {
			continue
		}
		mn, ok := nodesByFull[route.SelectedLeaf]
		if !ok {
			continue
		}
		activeNodes[route.SelectedLeaf] = prober.Node{
			ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID,
			Server: mn.Server, RegionID: mn.RegionID, Role: mn.Role,
			InUse: true,
		}
	}
	if len(activeNodes) == 0 {
		return nil
	}
	nodes := make([]prober.Node, 0, len(activeNodes))
	for _, n := range activeNodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].UID < nodes[j].UID })

	now := d.now()
	var results map[string]bool
	var err error
	if probeFn != nil {
		results, err = probeFn(ctx, nodes)
		if err == nil {
			for _, n := range nodes {
				full := compiler.NodeName(n.ProviderID, n.Name)
				if results[full] {
					d.health.ObserveSuccess(n.UID, 0, false, now)
				} else {
					d.health.ObserveFailure(n.UID, now)
				}
			}
		}
	} else {
		results, err = d.probeActiveNodes(ctx, nodes)
	}
	if err != nil {
		return err
	}
	type reselectTarget struct {
		egressID   string
		leaf       string
		uid        string
		providerID string
		regionID   string
	}
	activeProviders := make([]string, 0, len(nodes))
	activeRegions := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.ProviderID != "" {
			activeProviders = append(activeProviders, n.ProviderID)
		}
		if n.RegionID != "" {
			activeRegions = append(activeRegions, n.RegionID)
		}
	}
	if d.ledger != nil {
		d.ledger.ObserveActiveTick(activeProviders, activeRegions, 45, now)
		_ = d.ledger.Flush(false)
	}
	quotaByProv := map[string]string{}
	if d.subs != nil {
		for _, s := range d.subs.List() {
			if s.Quota.State != "" {
				quotaByProv[s.ID] = s.Quota.State
				if s.Section != "" {
					quotaByProv[s.Section] = s.Quota.State
				}
			}
		}
	}
	api.RecordTimelineTickWithQuota(d.health, &man, quotaByProv, now)
	var toReselect []reselectTarget
	d.mu.Lock()
	for _, n := range nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		egresses := leafEgresses[full]
		if results[full] {
			d.healthStreaks[full] = 0
			continue
		}
		d.healthStreaks[full]++
		if d.healthStreaks[full] < 2 || len(egresses) == 0 {
			continue
		}
		triggeredAny := false
		for _, egressID := range egresses {
			if last := d.healthFailoverAt[egressID]; !last.IsZero() && now.Sub(last) < d.healthCooldown {
				continue
			}
			d.healthFailoverAt[egressID] = now
			triggeredAny = true
			toReselect = append(toReselect, reselectTarget{
				egressID: egressID, leaf: full, uid: n.UID, providerID: n.ProviderID, regionID: n.RegionID,
			})
		}
		if triggeredAny {
			d.healthStreaks[full] = 0
		}
	}
	d.mu.Unlock()

	for _, item := range toReselect {
		if cerr := d.commitGeneration(generation); cerr != nil {
			return cerr
		}
		nodeKey := nonEmptyStr(item.uid, item.leaf)
		if d.ledger.ObserveFailoverForNode(item.providerID, item.regionID, nodeKey, now) {
			d.health.ObserveFailoverWithProvider(item.uid, item.providerID, now)
			d.health.RecordTimelineFailover(item.providerID, item.regionID, now)
		}
		d.apiSrv.EmitEvent("egress.failover", "活动节点连续健康检查失败，已触发定向重选", map[string]any{
			"egress_id": item.egressID, "leaf": item.leaf, "failures": 2,
		})
		if d.healthReselect != nil {
			err = errors.Join(err, d.healthReselect(ctx, generation, item.egressID))
		} else {
			err = errors.Join(err, d.runSelectionTargetUnderBG(ctx, generation, item.egressID))
		}
	}
	return err
}

func (d *Daemon) egressUsesLeaf(egressID, leaf string) bool {
	if egressID == "" || leaf == "" {
		return false
	}
	for _, r := range d.rec.Snapshot().Routes {
		if r.EgressID == egressID && r.DataPath == "preferred" && r.SelectedLeaf == leaf {
			return true
		}
	}
	return false
}

func (d *Daemon) samplePassiveTrafficSpeed(ctx context.Context, generation uint64) {
	if d.speedTracker == nil {
		return
	}
	d.mu.Lock()
	manifest := d.manifest
	slotPool := d.slotPool
	if manifest == nil {
		d.mu.Unlock()
		return
	}
	man := *manifest
	d.mu.Unlock()

	client, err := d.plat.ControllerClient(ctx)
	if err != nil || client == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	conns, cerr := client.GetConnections(cctx)
	cancel()
	if cerr != nil {
		return
	}
	nodesByFull := make(map[string]compiler.ManifestNode, len(man.Nodes))
	for _, n := range man.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	now := d.now()
	choked := d.speedTracker.Sample(conns, nodesByFull, d.health, d.ledger.ObservePeakBandwidth, now)
	if len(choked) == 0 || slotPool == nil {
		return
	}
	leafEgresses := d.activeLeafRoutes()
	mn := choked[0]
	full := compiler.NodeName(mn.ProviderID, mn.Name)
	egresses := leafEgresses[full]
	if len(egresses) == 0 {
		return
	}
	bps, _, perr := slotPool.ProbeBandwidth(ctx, prober.Node{ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID}, prober.DefaultBandwidthProbeURL, prober.DefaultBandwidthProbeBytes, 2500*time.Millisecond, nil)
	if perr != nil || bps <= 0 {
		return
	}
	d.health.ObserveBandwidthSample(mn.UID, bps, true, now)
	if bps >= prober.BandwidthThrottleThresholdBps {
		d.ledger.ObservePeakBandwidth(mn.ProviderID, mn.RegionID, mn.UID, bps, now)
		return
	}
	var targets []string
	d.mu.Lock()
	for _, egID := range egresses {
		if last := d.healthFailoverAt[egID]; !last.IsZero() && now.Sub(last) < d.healthCooldown {
			continue
		}
		d.healthFailoverAt[egID] = now
		targets = append(targets, egID)
	}
	d.mu.Unlock()
	for _, egID := range targets {
		if d.commitGeneration(generation) != nil {
			return
		}
		nodeKey := nonEmptyStr(mn.UID, full)
		if d.ledger.ObserveFailoverForNode(mn.ProviderID, mn.RegionID, nodeKey, now) {
			d.health.ObserveFailoverWithProvider(mn.UID, mn.ProviderID, now)
			d.health.RecordTimelineFailover(mn.ProviderID, mn.RegionID, now)
		}
		d.apiSrv.EmitEvent("egress.failover", "活动节点实测吞吐受限，已触发高速节点重选", map[string]any{
			"egress_id": egID, "leaf": full, "measured_bps": bps, "trigger": "bandwidth_choke",
		})
		_ = d.runSelectionTargetUnderBG(ctx, generation, egID)
	}
}

func (d *Daemon) activeLeafRoutes() map[string][]string {
	routes := d.rec.Snapshot().Routes
	out := map[string][]string{}
	for _, r := range routes {
		if r.DataPath != "preferred" || r.SelectedLeaf == "" || r.EgressID == "" {
			continue
		}
		if !slices.Contains(out[r.SelectedLeaf], r.EgressID) {
			out[r.SelectedLeaf] = append(out[r.SelectedLeaf], r.EgressID)
		}
	}
	return out
}

func (d *Daemon) probeActiveNodes(ctx context.Context, nodes []prober.Node) (map[string]bool, error) {
	client, err := d.plat.ControllerClient(ctx)
	if err != nil || client == nil {
		return nil, err
	}
	timeout := d.opts.Layer1Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var resultsMu sync.Mutex
	results := make(map[string]bool, len(nodes))
	_ = prober.RunLayer1(probeCtx, client.Client, client.BaseURL, nodes, prober.Layer1Config{
		GlobalConcurrency: len(nodes), PerProviderConcurrency: len(nodes), Secret: client.Secret, Timeout: timeout, Now: d.now,
	}, d.health, func(sample prober.Sample) {
		full := compiler.NodeName(sample.Node.ProviderID, sample.Node.Name)
		avail := sample.State == prober.Available
		resultsMu.Lock()
		results[full] = avail
		resultsMu.Unlock()
	})
	return results, nil
}

func (d *Daemon) handleOpenWrtRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRPCJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&req); err != nil {
		writeRPCJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_request"})
		return
	}
	res, err := d.DispatchRPC(r.Context(), req.Method, req.Params)
	if err != nil {
		writeRPCJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeRPCJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (d *Daemon) DispatchRPC(ctx context.Context, method string, rawParams json.RawMessage) (any, error) {
	var params map[string]any
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &params)
	}
	if params == nil {
		params = map[string]any{}
	}

	switch method {
	case "status":
		return d.statusPayload(ctx), nil
	case "events":
		var lines []string
		if inc, hasInc := params["include_logs"].(bool); !hasInc || inc {
			lines = d.readCoreLogLines(ctx, 80)
		}
		return d.apiSrv.EventsPayload(lines), nil
	case "connections":
		return d.apiSrv.ConnectionsSnapshotData(ctx, nil)
	case "probe", "service_probe":
		svc, _ := params["service"].(string)
		if svc == "" {
			svc, _ = params["capability"].(string)
		}
		res := d.apiSrv.ExecuteProbes(ctx, svc, nil)
		res["ok"] = res["required_ok"]
		return res, nil
	case "config_get":
		return d.configPayload(ctx), nil
	case "config_validate":
		reqRaw := extractRPCRequest(params, rawParams)
		cur, _, _ := d.store.Read()
		next, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		baseCopy := d.base
		d.mu.Unlock()
		return map[string]any{
			"valid":    true,
			"revision": rev,
			"changes":  api.DiffPolicies(cur, next, baseCopy),
		}, nil
	case "config_save":
		d.mu.Lock()
		reqRaw := extractRPCRequest(params, rawParams)
		next, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			d.mu.Unlock()
			return nil, err
		}
		if _, err := d.store.Write(next, ""); err != nil {
			d.mu.Unlock()
			return nil, err
		}
		d.apiSrv.SetPolicyState(next, rev)
		d.pending.Store(true)
		d.mu.Unlock()
		return map[string]any{"saved": true, "revision": rev, "config": d.configPayload(ctx)}, nil
	case "config_apply":
		d.bgMu.Lock()
		defer d.bgMu.Unlock()
		reqRaw := extractRPCRequest(params, rawParams)
		next, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		if _, err := d.store.Write(next, ""); err != nil {
			d.mu.Unlock()
			return nil, err
		}
		d.apiSrv.SetPolicyState(next, rev)
		d.pending.Store(false)
		d.mu.Unlock()
		if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), next, d.isRuntimeActive(ctx)); err != nil {
			return nil, err
		}
		return map[string]any{"applied": true, "revision": rev, "config": d.configPayload(ctx)}, nil
	case "service_card_set":
		id, _ := params["id"].(string)
		reqRaw := extractRPCRequest(params, rawParams)
		return d.serviceCardSetAction(ctx, id, reqRaw)
	case "compile":
		p, _, err := d.store.Read()
		if err != nil {
			return nil, err
		}
		if err := d.compileAndReloadBackground(ctx, d.currentGeneration(), p, false); err != nil {
			return nil, err
		}
		return map[string]any{"compiled": true}, nil
	case "enable":
		return d.enableAction(ctx)
	case "disable":
		return d.disableAction(ctx)
	case "select_auto":
		eg, _ := params["egress"].(string)
		if eg == "" {
			eg, _ = params["capability"].(string)
		}
		if eg == "" {
			eg = "overseas"
		}
		return d.selectAutoAction(ctx, eg)
	case "select_region":
		eg, _ := params["egress"].(string)
		if eg == "" {
			eg, _ = params["capability"].(string)
		}
		if eg == "" {
			eg = "overseas"
		}
		reg, _ := params["region"].(string)
		reconn, _ := params["reconnect"].(bool)
		return d.selectRegionAction(ctx, eg, reg, reconn)
	case "refresh":
		return d.refreshSubscriptionsBackground(ctx, d.currentGeneration(), "")
	case "subscriptions_get":
		return d.subscriptionsGet(ctx), nil
	case "subscriptions_set":
		return d.subscriptionsSet(ctx, extractRPCRequest(params, rawParams))
	case "subscriptions_refresh":
		id, _ := params["id"].(string)
		return d.refreshSubscriptionsBackground(ctx, d.currentGeneration(), id)
	case "onboarding_get":
		return d.onboardingGet(ctx), nil
	case "onboarding_apply":
		return d.onboardingApply(ctx, extractRPCRequest(params, rawParams))
	case "native_setup_get", "network_get":
		return d.networkGet(ctx), nil
	case "network_validate":
		return d.networkValidate(ctx, extractRPCRequest(params, rawParams))
	case "native_setup_apply", "network_apply":
		return d.networkApply(ctx, extractRPCRequest(params, rawParams))
	case "maintenance_get":
		return d.maintenanceGet(ctx), nil
	case "profile_get":
		id, _ := params["id"].(string)
		return d.profileGet(ctx, id)
	case "profile_save":
		return d.profileSave(ctx, extractRPCRequest(params, rawParams))
	case "profile_delete":
		return d.profileDelete(ctx, extractRPCRequest(params, rawParams))
	case "backup_export":
		return d.backupExport(ctx)
	case "backup_restore":
		return d.backupRestore(ctx, extractRPCRequest(params, rawParams))
	case "core_action":
		return d.coreAction(ctx, extractRPCRequest(params, rawParams))
	case "diagnostics_get":
		return d.diagnosticsGet(ctx), nil
	case "components_get":
		return d.componentsGet(ctx), nil
	case "components_check":
		return d.upgradeCheck(ctx)
	case "components_update":
		comp, _ := params["component"].(string)
		ver, _ := params["version"].(string)
		return d.upgradeApply(ctx, comp, ver)
	case "components_rollback":
		return d.upgradeRollback(ctx)
	case "components_policy_set":
		return d.upgradePolicySet(extractRPCRequest(params, rawParams))
	case "dashboard_get":
		return d.dashboardInfo(ctx), nil
	case "operation_get":
		return map[string]any{"configuration": nil, "packages": d.currentUpgradeOp(), "subscription": nil}, nil
	case "cloud_status", "cloud_get":
		return d.siteSync.Status(ctx), nil
	case "cloud_enroll":
		reqRaw := extractRPCRequest(params, rawParams)
		var req sitesync.EnrollRequest
		if json.Unmarshal(reqRaw, &req) != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		return d.siteSync.Enroll(ctx, req)
	case "cloud_bind":
		reqRaw := extractRPCRequest(params, rawParams)
		var req sitesync.BindRequest
		if json.Unmarshal(reqRaw, &req) != nil {
			return nil, errors.New("invalid_enroll_params")
		}
		return d.siteSync.Bind(ctx, req)
	case "cloud_sync":
		res, err := d.siteSync.SyncOnce(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"sync": res, "status": d.siteSync.Status(ctx)}, nil
	case "cloud_adopt":
		return d.siteSync.Adopt(ctx)
	case "cloud_disconnect":
		if err := d.siteSync.Disconnect(ctx); err != nil {
			return nil, err
		}
		return d.siteSync.Status(ctx), nil
	default:
		return nil, errors.New("unknown_method")
	}
}

func (d *Daemon) activeProfileRef(ctx context.Context) string {
	if d.plat.BackendKind() == "nikki-mihomo" {
		out, err := d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "-q", "get", "nikki.config.profile")
		if err == nil {
			return strings.TrimSpace(string(out))
		}
		return ""
	}
	return strings.TrimSpace(d.plat.Gateway.uciGet(ctx, "config", "profile", ""))
}

func (d *Daemon) isRuntimeActive(ctx context.Context) bool {
	prof := d.activeProfileRef(ctx)
	if prof != "" && prof != "file:OPL-NetFleet.json" {
		return false
	}
	if d.plat.BackendKind() == "native-mihomo" {
		ready, _ := d.plat.Ready(ctx)
		return ready && prof == "file:OPL-NetFleet.json"
	}
	if d.rec.Snapshot().Active {
		return true
	}
	ready, _ := d.plat.Ready(ctx)
	return ready
}

func (d *Daemon) syncKernelBypassUCI(ctx context.Context, p policy.PolicyDocumentV3) (bool, error) {
	changed, _, err := d.applyKernelBypassUCI(ctx, p)
	return changed, err
}

func (d *Daemon) applyKernelBypassUCI(ctx context.Context, p policy.PolicyDocumentV3) (bool, func(context.Context) error, error) {
	g := d.plat.Gateway
	uci, pkg := g.cfg.UCIBin, g.cfg.UCIPackage
	run := func(ctx context.Context, args ...string) error {
		_, err := d.plat.Runner.Run(ctx, uci, args...)
		if err != nil {
			return fmt.Errorf("kernel bypass UCI %s: %w", args[0], err)
		}
		return nil
	}
	get := func(key string) (string, error) {
		out, err := d.plat.Runner.Run(ctx, uci, "-q", "get", key)
		value := strings.TrimSpace(string(out))
		var exit *exec.ExitError
		if value == "" && errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", nil // UCI uses exit 1 for an absent option.
		}
		return value, err
	}

	enabled := p.Main.TailscaleBypassEnabled()
	key := pkg + ".proxy.tailscale_bypass"
	raw, err := get(key)
	if err != nil {
		return false, nil, err
	}

	type edit struct{ apply, undo [][]string }
	var edits []edit
	changed := (raw != "0") != enabled
	want := "0"
	if enabled {
		want = "1"
	}
	if raw != want {
		undo := [][]string{{"delete", key}}
		if raw != "" {
			undo = [][]string{{"set", key + "=" + raw}}
		}
		edits = append(edits, edit{[][]string{{"set", key + "=" + want}}, undo})
	}
	if enabled {
		show, showErr := d.plat.Runner.Run(ctx, uci, "show", pkg)
		if showErr != nil {
			return false, nil, showErr
		}
		if strings.TrimSpace(string(show)) != "" {
			dscp, err := get(pkg + ".proxy.bypass_dscp")
			if err != nil {
				return false, nil, err
			}
			if !slices.Contains(strings.Fields(dscp), "4") {
				arg := pkg + ".proxy.bypass_dscp=4"
				edits = append(edits, edit{[][]string{{"add_list", arg}}, [][]string{{"del_list", arg}}})
				changed = true
			}
			for _, section := range parseUCISections(string(show)) {
				if section.Kind != "router_access_control" || section.Options["proxy"] != "0" {
					continue
				}
				cgroups := strings.FieldsFunc(section.Options["cgroup"], func(r rune) bool {
					return r == '\'' || r == '"' || r == ' ' || r == '\t'
				})
				if !slices.Contains(cgroups, "services/tailscale") {
					arg := pkg + "." + section.Name + ".cgroup=services/tailscale"
					edits = append(edits, edit{[][]string{{"add_list", arg}}, [][]string{{"del_list", arg}}})
					changed = true
				}
				break
			}
		}
	}

	var baseServices []policy.Service
	d.mu.Lock()
	if d.base != nil {
		baseServices = d.base.Services
	}
	d.mu.Unlock()
	allDirectRules := append([]policy.RoutingRule(nil), p.RoutingRules...)
	allDirectRules = append(allDirectRules, policy.DirectServiceCIDRs(p, baseServices)...)
	wantV4, wantV6 := directBypassCIDRs(allDirectRules)
	for _, spec := range []struct {
		suffix string
		want   []string
	}{
		{".proxy.direct_bypass_ip", wantV4},
		{".proxy.direct_bypass_ip6", wantV6},
	} {
		listKey := pkg + spec.suffix
		listRaw, err := get(listKey)
		if err != nil {
			return false, nil, err
		}
		cur := parseUCIList(listRaw)
		if slices.Equal(cur, spec.want) {
			continue
		}
		changed = true
		if len(cur) > 0 || strings.TrimSpace(listRaw) != "" {
			undo := make([][]string, 0, len(cur))
			for _, item := range cur {
				undo = append(undo, []string{"add_list", listKey + "=" + item})
			}
			edits = append(edits, edit{
				apply: [][]string{{"delete", listKey}},
				undo:  undo,
			})
		}
		for _, item := range spec.want {
			arg := listKey + "=" + item
			edits = append(edits, edit{
				apply: [][]string{{"add_list", arg}},
				undo:  [][]string{{"del_list", arg}},
			})
		}
	}

	if d.directCDN != nil {
		var wantVIP, wantPort string
		if p.Main.Enabled && p.Main.DirectCDNOptEnabled() {
			port := d.directCDN.ListenPort()
			activeCnt, _ := d.directCDN.StatusMap()["active_redirects"].(int)
			if port >= 1024 && port <= 65535 && activeCnt > 0 {
				wantVIP = d.directCDN.VIPIPv4()
				wantPort = strconv.Itoa(port)
			}
		}
		for _, optSpec := range []struct {
			suffix string
			want   string
		}{
			{".proxy.direct_cdn_vip", wantVIP},
			{".proxy.direct_cdn_port", wantPort},
		} {
			optKey := pkg + optSpec.suffix
			curVal, err := get(optKey)
			if err != nil {
				return false, nil, err
			}
			if curVal == optSpec.want {
				continue
			}
			changed = true
			var undo [][]string
			if curVal != "" {
				undo = [][]string{{"set", optKey + "=" + curVal}}
			} else {
				undo = [][]string{{"delete", optKey}}
			}
			if optSpec.want == "" {
				edits = append(edits, edit{apply: [][]string{{"delete", optKey}}, undo: undo})
			} else {
				edits = append(edits, edit{apply: [][]string{{"set", optKey + "=" + optSpec.want}}, undo: undo})
			}
		}
	}

	if len(edits) == 0 {
		return false, nil, nil
	}
	count := 0
	restore := func(ctx context.Context) error {
		var err error
		for i := count - 1; i >= 0; i-- {
			for _, args := range edits[i].undo {
				err = errors.Join(err, run(ctx, args...))
			}
		}
		if count > 0 {
			err = errors.Join(err, run(ctx, "commit", pkg))
		}
		return err
	}
	for _, ed := range edits {
		for _, args := range ed.apply {
			if err := run(ctx, args...); err != nil {
				return false, nil, errors.Join(err, restore(context.WithoutCancel(ctx)))
			}
		}
		count++
	}
	if err := run(ctx, "commit", pkg); err != nil {
		return false, nil, errors.Join(err, restore(context.WithoutCancel(ctx)))
	}
	return changed, restore, nil
}

func directBypassCIDRs(rules []policy.RoutingRule) ([]string, []string) {
	v4Set := make(map[string]struct{})
	v6Set := make(map[string]struct{})
	for _, rule := range rules {
		if rule.Kind != "ip_cidr" || rule.Target != "direct" {
			continue
		}
		ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(rule.Value))
		if err != nil {
			continue
		}
		ones, _ := ipNet.Mask.Size()
		if ones == 0 {
			continue
		}
		cidr := ipNet.String()
		if ip.To4() != nil {
			v4Set[cidr] = struct{}{}
		} else {
			v6Set[cidr] = struct{}{}
		}
	}
	return sortedSetKeys(v4Set), sortedSetKeys(v6Set)
}

func parseUCIList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\'' || r == '"' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(fields))
	for _, item := range fields {
		seen[item] = struct{}{}
	}
	return sortedSetKeys(seen)
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for item := range set {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func (d *Daemon) ensureRuntimeClientsLocked(ctx context.Context) {
	mclient, _ := d.plat.ControllerClient(ctx)
	if mclient == nil {
		return
	}
	d.rec.SetClient(mclient)
	d.apiSrv.SetMihomoClient(mclient)
	d.slotPool = nil
	var slots []compiler.ProbeSlot
	if d.manifest != nil {
		slots = d.manifest.Slots
	}
	if liveSlots := readEffectiveProbeSlots(d.plat.EffectiveConfigPath(), ""); len(liveSlots) > 0 {
		slots = liveSlots
		if d.manifest != nil && !slices.Equal(d.manifest.Slots, slots) {
			manifest := *d.manifest
			manifest.Slots = slots
			d.manifest = &manifest
			d.apiSrv.SetManifest(d.manifest)
		}
	}
	if len(slots) == 0 {
		return
	}
	slotURLs := make([]string, len(slots))
	for i, slot := range slots {
		proxy := url.URL{
			Scheme: "http",
			User:   url.UserPassword("netfleet", slot.Password),
			Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(slot.Port)),
		}
		slotURLs[i] = proxy.String()
	}
	d.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
}

func (d *Daemon) compileAndReloadLocked(ctx context.Context, p policy.PolicyDocumentV3, hotReload bool) error {
	return d.compileAndReloadBackground(ctx, d.currentGeneration(), p, hotReload)
}

func (d *Daemon) compileAndReloadBackground(ctx context.Context, generation uint64, p policy.PolicyDocumentV3, hotReload bool) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.compileAndReloadUnderBG(ctx, generation, p, hotReload)
}

func (d *Daemon) compileAndReloadUnderBG(ctx context.Context, generation uint64, p policy.PolicyDocumentV3, hotReload bool) error {
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.mu.Lock()
	baseCopy := d.base
	prevManifest := d.manifest
	d.mu.Unlock()
	if baseCopy == nil {
		return errors.New("base_bundle_missing")
	}
	profilePath := d.plat.CompiledProfilePath()
	manifestPath := filepath.Join(d.plat.ProviderStageDir(), "manifest.json")
	providerPattern := filepath.Join(d.plat.ProviderStageDir(), "provider-*.yaml")
	prevFiles := map[string][]byte{}
	var restoreBypass func(context.Context) error
	var restoreLive func(context.Context) error
	if hotReload {
		providers, err := filepath.Glob(providerPattern)
		if err != nil {
			return err
		}
		for _, path := range append(providers, profilePath, manifestPath) {
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("snapshot compiled file: %w", err)
			}
			prevFiles[path] = data
		}
	}
	rollbackCompiled := func(cause error) error {
		currentProviders, listErr := filepath.Glob(providerPattern)
		restoreErr := listErr
		for _, path := range append(currentProviders, profilePath, manifestPath) {
			if _, existed := prevFiles[path]; existed {
				continue
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				restoreErr = errors.Join(restoreErr, err)
			}
		}
		for path, data := range prevFiles {
			restoreErr = errors.Join(restoreErr, atomicWriteFile(path, data, 0o600))
		}
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if restoreBypass != nil {
			restoreErr = errors.Join(restoreErr, restoreBypass(rollbackCtx))
		}
		if restoreLive != nil {
			restoreErr = errors.Join(restoreErr, restoreLive(rollbackCtx))
		}
		d.mu.Lock()
		d.manifest = prevManifest
		d.apiSrv.SetManifest(prevManifest)
		d.ensureRuntimeClientsLocked(ctx)
		d.mu.Unlock()
		message := "配置热重载失败并已回滚"
		if restoreErr != nil {
			cause = errors.Join(cause, fmt.Errorf("restore compiled files: %w", restoreErr))
			message = "配置热重载失败且产物回滚不完整"
		}
		fmt.Fprintf(os.Stderr, "netfleetd: hot reload failed: %v\n", cause)
		d.apiSrv.EmitEvent("runtime.reload_failed", message, map[string]any{"error": cause.Error()})
		return cause
	}

	compiled, err := d.plat.Compile(ctx, p, *baseCopy)
	if err != nil {
		if hotReload {
			return rollbackCompiled(err)
		}
		return err
	}
	if hotReload {
		mclient, err := d.plat.ControllerClient(ctx)
		if err != nil {
			return rollbackCompiled(err)
		}
		d.rec.SetClient(mclient)
		effPath := d.plat.EffectiveConfigPath()
		nextCfg := compiled
		if d.plat.BackendKind() == "native-mihomo" {
			rendered, err := d.plat.Gateway.RenderProfile(ctx)
			if err != nil {
				return rollbackCompiled(err)
			}
			nextCfg.YAML, err = marshalJSON(rendered)
			if err != nil {
				return rollbackCompiled(err)
			}
		}
		var bypassChanged bool
		var previousConfig []byte
		if d.plat.BackendKind() == "native-mihomo" {
			previousConfig, err = os.ReadFile(effPath)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return rollbackCompiled(fmt.Errorf("snapshot live config: %w", err))
			}
			bypassChanged, restoreBypass, err = d.applyKernelBypassUCI(ctx, p)
			if err != nil {
				return rollbackCompiled(err)
			}
		}
		if err := d.rec.HotReload(ctx, effPath, nextCfg, effPath, d.plat.Gateway.cfg.MihomoBin, nil); err != nil {
			return rollbackCompiled(err)
		}
		if bypassChanged {
			if err := d.plat.Gateway.refreshRules(ctx); err != nil {
				restoreLive = func(ctx context.Context) error {
					if len(previousConfig) == 0 {
						return nil
					}
					if err := atomicWriteFile(effPath, previousConfig, 0o600); err != nil {
						return err
					}
					return mclient.PutConfig(ctx, effPath)
				}
				return rollbackCompiled(err)
			}
		}
	}

	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.mu.Lock()
	d.manifest = &compiled.Manifest
	d.apiSrv.SetManifest(d.manifest)
	d.ensureRuntimeClientsLocked(ctx)
	d.mu.Unlock()
	if hotReload && d.rec.Snapshot().Active {
		_ = d.runSelectionTargetUnderBG(ctx, generation, "")
	}
	return nil
}

func (d *Daemon) enableAction(ctx context.Context) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, errors.New("policy_unreadable")
	}
	p.Main.Enabled = true
	if nextRev, werr := d.store.Write(p, rev); werr == nil {
		d.apiSrv.SetPolicyState(p, nextRev)
	}
	d.mu.Unlock()
	generation := d.currentGeneration()
	if err := d.compileAndReloadUnderBG(ctx, generation, p, false); err != nil {
		return nil, err
	}
	if d.plat.BackendKind() == "native-mihomo" {
		if _, err := d.syncKernelBypassUCI(ctx, p); err != nil {
			return nil, err
		}
	}
	if err := d.plat.Start(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.ensureRuntimeClientsLocked(ctx)
	d.mu.Unlock()
	if err := d.rec.SetRuntimeState(ctx, true, true, false); err != nil {
		return nil, err
	}
	_ = d.runSelectionTargetUnderBG(ctx, generation, "")
	if d.directCDN != nil {
		d.directCDN.TriggerProbe()
	}
	d.apiSrv.EmitEvent("runtime.enabled", "NetFleet 已启用", nil)
	return map[string]any{"enabled": true, "status": d.statusPayload(ctx)}, nil
}

func (d *Daemon) disableAction(ctx context.Context) (map[string]any, error) {
	d.generation.Add(1)
	d.cancelActiveCycles()
	d.mu.Lock()
	d.runtimeHealth.Reset()
	d.runtimeRecoveryAt = time.Time{}
	d.mu.Unlock()
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	if d.directCDN != nil {
		d.directCDN.StopAndCleanup()
	}
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err == nil {
		p.Main.Enabled = false
		if nextRev, werr := d.store.Write(p, rev); werr == nil {
			d.apiSrv.SetPolicyState(p, nextRev)
		}
	}
	d.mu.Unlock()
	if err == nil && d.plat.BackendKind() == "native-mihomo" {
		_, _ = d.syncKernelBypassUCI(ctx, p)
	}
	if err := d.plat.Stop(ctx); err != nil {
		return nil, err
	}
	if err := d.rec.SetRuntimeState(ctx, false, false, true); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.runtimeHealth.Reset()
	d.runtimeRecoveryAt = time.Time{}
	d.mu.Unlock()
	d.apiSrv.EmitEvent("runtime.disabled", "已停用 NetFleet 接管并恢复直连/原生状态", nil)
	return map[string]any{"disabled": true, "clean": boolVal(d.plat.Gateway.Status(ctx)["clean"])}, nil
}

func (d *Daemon) serviceCardSetAction(ctx context.Context, paramID string, reqRaw json.RawMessage) (map[string]any, error) {
	var body struct {
		ID string `json:"id,omitempty"`
		policy.ServiceCardMutation
	}
	if len(reqRaw) > 0 {
		if err := json.Unmarshal(reqRaw, &body); err != nil {
			return nil, fmt.Errorf("service_card_request_unreadable: %w", err)
		}
	}
	id := strings.TrimSpace(paramID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	d.bgMu.Lock()
	defer d.bgMu.Unlock()

	d.mu.Lock()
	cur, curRev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, errors.New("policy_unreadable")
	}
	if body.Revision != "" && curRev != "" && body.Revision != curRev {
		d.mu.Unlock()
		return nil, errors.New("config_revision_conflict")
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, targetEg, err := policy.ApplyServiceCardMutation(cur, baseServices, id, body.ServiceCardMutation, time.Now().Unix())
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.mu.Unlock()

	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), next, active); err != nil {
		d.mu.Lock()
		_, _ = d.store.Write(cur, "")
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(next, rev)
	d.pending.Store(false)
	reconnect := body.Reconnect == nil || *body.Reconnect
	if active && reconnect {
		if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
			api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, id)
		}
	}
	d.apiSrv.EmitEvent("service_card.updated", id, map[string]any{
		"service_id": id,
		"activation": body.Activation,
		"base_trunk": body.BaseTrunk,
		"egress_id":  targetEg,
	})
	return map[string]any{
		"applied":    true,
		"revision":   rev,
		"service_id": id,
		"egress_id":  targetEg,
		"status":     d.statusPayload(ctx),
		"config":     d.configPayload(ctx),
	}, nil
}

func (d *Daemon) expireTemporaryCardsUnderBG(ctx context.Context, generation uint64) {
	d.mu.Lock()
	cur, _, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, expiredIDs, changed := policy.ExpireTemporaryOverrides(cur, baseServices, time.Now().Unix())
	if !changed {
		d.mu.Unlock()
		return
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadUnderBG(ctx, generation, next, active); err != nil {
		d.mu.Lock()
		_, _ = d.store.Write(cur, "")
		d.mu.Unlock()
		return
	}
	d.apiSrv.SetPolicyState(next, rev)
	if active {
		if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
			for _, sid := range expiredIDs {
				api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, sid)
			}
		}
	}
	for _, sid := range expiredIDs {
		d.apiSrv.EmitEvent("service_card.expired", sid+" 临时规则到期已自动归位", map[string]any{"service_id": sid})
	}
}

func (d *Daemon) selectAutoAction(ctx context.Context, egressID string) (map[string]any, error) {
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown egress")
	}
	eg.Mode = "automatic"
	eg.ManualRegion = ""
	p.Egresses[egressID] = eg
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(p, nextRev)
	d.mu.Unlock()
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		_ = d.runSelectionTargetBackground(ctx, d.currentGeneration(), egressID)
	}
	d.apiSrv.EmitEvent("egress.auto", egressID, nil)
	return map[string]any{"egress": egressID, "mode": "automatic"}, nil
}

func (d *Daemon) selectRegionAction(ctx context.Context, egressID, region string, reconnect bool) (map[string]any, error) {
	if region == "" {
		return nil, errors.New("region_required")
	}
	d.mu.Lock()
	p, rev, err := d.store.Read()
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown egress")
	}
	if _, ok := p.Regions[region]; !ok {
		d.mu.Unlock()
		return nil, errors.New("unknown region")
	}
	if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(region, true) {
		d.mu.Unlock()
		return nil, errors.New("region not permitted by egress scope")
	}
	eg.Mode = "manual"
	eg.ManualRegion = region
	p.Egresses[egressID] = eg
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(p, nextRev)
	d.mu.Unlock()
	err = d.selectBackground(ctx, egressID, reconnect)
	if err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("egress.selected", egressID, map[string]any{"region": region})
	return map[string]any{"egress": egressID, "region": region, "reconnect": reconnect}, nil
}

func (d *Daemon) onSelectLocked(ctx context.Context, egressID string, reconnect bool) error {
	return d.selectBackground(ctx, egressID, reconnect)
}

func (d *Daemon) selectBackground(ctx context.Context, egressID string, reconnect bool) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.selectUnderBG(ctx, d.currentGeneration(), egressID, reconnect)
}

func (d *Daemon) selectUnderBG(ctx context.Context, generation uint64, egressID string, reconnect bool) error {
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	d.mu.Lock()
	manifest := d.manifest
	d.mu.Unlock()
	if manifest != nil && d.isRuntimeActive(ctx) {
		if err := d.runSelectionTargetUnderBG(ctx, generation, egressID); err != nil {
			return err
		}
		if reconnect {
			if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
				d.mu.Lock()
				curMan := d.manifest
				d.mu.Unlock()
				if curMan != nil {
					for _, ru := range curMan.RouteUnits {
						if ru.EgressID == egressID {
							_, _ = mclient.CloseGroupConnections(ctx, []string{ru.Group})
						}
					}
				}
			}
		}
	}
	return nil
}

func (d *Daemon) runSelectionLocked(ctx context.Context) error {
	return d.runSelectionTargetBackground(ctx, d.currentGeneration(), "")
}

func (d *Daemon) runSelectionTargetLocked(ctx context.Context, targetEgressID string) error {
	return d.runSelectionTargetBackground(ctx, d.currentGeneration(), targetEgressID)
}

func (d *Daemon) runSelectionBackground(ctx context.Context, generation uint64, targetEgressID string) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.runSelectionTargetUnderBG(ctx, generation, targetEgressID)
}

func (d *Daemon) runSelectionTargetBackground(ctx context.Context, generation uint64, targetEgressID string) error {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.runSelectionTargetUnderBG(ctx, generation, targetEgressID)
}

func (d *Daemon) runSelectionTargetUnderBG(ctx context.Context, generation uint64, targetEgressID string) error {
	if err := d.commitGeneration(generation); err != nil {
		return err
	}
	p, _, err := d.store.Read()
	if err != nil {
		return err
	}
	d.mu.Lock()
	if d.manifest == nil {
		d.mu.Unlock()
		return nil
	}
	manifest := *d.manifest
	slotPool := d.slotPool
	probesPkg := d.probes
	if slotPool == nil && len(manifest.Slots) > 0 {
		d.ensureRuntimeClientsLocked(ctx)
		manifest = *d.manifest
		slotPool = d.slotPool
	}
	d.mu.Unlock()
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.1.0"}
	if probesPkg != nil {
		probes = *probesPkg
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	quota := map[string]string{}
	remainingBytes := map[string]int64{}
	subBySection := map[string]subscriptions.Source{}
	if d.subs != nil {
		for _, s := range d.subs.List() {
			if s.Section != "" {
				subBySection[s.Section] = s
			}
			if s.Quota.State != "" {
				quota[s.ID] = s.Quota.State
			}
			if s.Quota.State == "available" && s.Quota.RemainingBytes != nil && *s.Quota.RemainingBytes > 0 {
				remainingBytes[s.ID] = *s.Quota.RemainingBytes
			}
		}
	}
	for pid, pr := range p.Providers {
		if quota[pid] == "" && pr.Section != "" {
			if src, ok := subBySection[pr.Section]; ok && src.Quota.State != "" {
				quota[pid] = src.Quota.State
				if src.Quota.State == "available" && src.Quota.RemainingBytes != nil && *src.Quota.RemainingBytes > 0 {
					remainingBytes[pid] = *src.Quota.RemainingBytes
				}
			}
		}
		if quota[pid] == "" && pr.Quota != nil && pr.Quota.State != "" {
			quota[pid] = pr.Quota.State
		}
	}
	latURL := "https://www.gstatic.com/generate_204"
	if l, ok := p.Checks["latency"].(map[string]any); ok {
		if u, ok := l["url"].(string); ok && u != "" {
			latURL = u
		}
	}
	dp := prober.DefaultDebouncePolicy()
	dp.Now = d.now
	selErr := d.rec.RunSelectionRound(ctx, reconciler.RoundOptions{
		Policy: p, Manifest: manifest, Probes: probes, Health: d.health, SlotPool: slotPool,
		LatencyURL: latURL, TargetEgressID: targetEgressID, QuotaByProv: quota, RemainingBytesByProv: remainingBytes, Debounce: dp,
		MaxQualificationCacheEntries: runtimeprofile.Gateway().QualificationCacheMaxEntries,
		BandwidthProbeURL:            prober.DefaultBandwidthProbeURL,
		BandwidthObserver:            d.ledger.ObservePeakBandwidth,
		Now:               d.now,
		Abort:             func() bool { return d.currentGeneration() != generation },
	})
	if selErr == nil {
		if targetEgressID == "" {
			api.RecordRoundEvidenceWithQuota(d.health, d.ledger, &manifest, d.rec.Snapshot().Routes, quota, d.now())
			_ = d.ledger.Flush(false)
		} else {
			api.RecordTimelineTickWithQuota(d.health, &manifest, quota, d.now())
		}
	}
	return selErr
}

func (d *Daemon) refreshSubscriptionsLocked(ctx context.Context, targetID string) (map[string]any, error) {
	return d.refreshSubscriptionsBackground(ctx, d.currentGeneration(), targetID)
}

func (d *Daemon) refreshSubscriptionsBackground(ctx context.Context, generation uint64, targetID string) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	return d.refreshSubscriptionsUnderBG(ctx, generation, targetID)
}

func (d *Daemon) refreshSubscriptionsUnderBG(ctx context.Context, generation uint64, targetID string) (map[string]any, error) {
	if err := d.commitGeneration(generation); err != nil {
		return nil, err
	}
	var ids []string
	if targetID != "" {
		ids = []string{targetID}
	}
	res, err := d.subs.Refresh(ctx, ids, targetID != "")
	if err != nil {
		return map[string]any{"ok": false, "reason": err.Error()}, err
	}
	reloaded := false
	for _, item := range res {
		if item.Changed {
			src := d.subs.List()
			for _, s := range src {
				if s.ID == item.ID && s.CachePath != "" {
					if raw, rerr := os.ReadFile(s.CachePath); rerr == nil {
						dst := filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
						_ = atomicWriteFile(dst, raw, 0o600)
						reloaded = true
					}
				}
			}
		}
	}
	if reloaded {
		if p, _, rerr := d.store.Read(); rerr == nil && d.isRuntimeActive(ctx) {
			if err := d.compileAndReloadUnderBG(ctx, generation, p, true); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"ok": true, "reloaded": reloaded, "results": res}, nil
}

func (d *Daemon) subscriptionsGet(ctx context.Context) map[string]any {
	list := d.subs.List()
	rawList, _ := json.Marshal(list)
	sources := make([]map[string]any, 0, len(list))
	for _, s := range list {
		sec := nonEmptyStr(s.Section, s.ID)
		cachePresent := s.CachePath != "" || s.Digest != ""
		normResult := subscriptions.NormalizeLastResult(s.LastResult, s.HasCache() || cachePresent)
		sources = append(sources, map[string]any{
			"id":                   s.ID,
			"section":              sec,
			"name":                 nonEmptyStr(s.Name, s.ID),
			"alias":                s.Alias,
			"display_name":         api.FormatSubscriptionDisplayName(s.Name, s.Alias, sec),
			"url":                  s.URL,
			"user_agent":           nonEmptyStr(s.UserAgent, "clash.meta"),
			"info_url":             s.InfoURL,
			"quota_reset_day":      s.Quota.ResetDay,
			"node_count":           s.NodeCount,
			"has_url":              s.URL != "",
			"has_info_url":         s.InfoURL != "",
			"cache_present":        cachePresent,
			"cache_current":        s.Digest != "",
			"pending_update":       (s.URL != "" && s.Digest == "") || normResult == "pending",
			"using_previous_cache": s.CachePath != "" && normResult != "" && normResult != "updated" && normResult != "unchanged",
			"quota":                s.Quota,
			"last_attempt":         s.LastAttempt,
			"last_success":         s.LastSuccess,
			"last_result":          normResult,
		})
	}
	return map[string]any{
		"managed_by":    "netfleet",
		"revision":      sha256HexBytes(rawList),
		"sources":       sources,
		"subscriptions": list,
		"dir":           d.plat.SubscriptionsDir(),
		"site_sync":     d.siteSync.Status(ctx),
	}
}

func (d *Daemon) subscriptionsSet(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var single struct {
		Revision string `json:"revision"`
		Delete   bool   `json:"delete"`
		Source   *struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Alias         string `json:"alias"`
			URL           string `json:"url"`
			UserAgent     string `json:"user_agent"`
			InfoURL       string `json:"info_url"`
			QuotaResetDay *int   `json:"quota_reset_day"`
		} `json:"source"`
	}
	if json.Unmarshal(raw, &single) == nil && single.Source != nil {
		id := strings.TrimSpace(single.Source.ID)
		if !validSubSectionID.MatchString(id) {
			return nil, errors.New("invalid_subscription_id")
		}
		if single.Delete {
			_ = d.subs.Delete(id)
			_, _ = d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "delete", "netfleet."+id)
			_, _ = d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "commit", "netfleet")
			return d.subscriptionsGet(ctx), nil
		}
		var existing subscriptions.Source
		for _, cur := range d.subs.List() {
			if cur.ID == id {
				existing = cur
				break
			}
		}
		existing.ID = id
		existing.Section = nonEmptyStr(existing.Section, id)
		existing.Name = single.Source.Name
		existing.Alias = single.Source.Alias
		if single.Source.URL != "" {
			existing.URL = single.Source.URL
		}
		existing.UserAgent = nonEmptyStr(single.Source.UserAgent, "clash.meta")
		existing.InfoURL = single.Source.InfoURL
		existing.Enabled = true
		existing.CachePath = filepath.Join(d.plat.SubscriptionsDir(), existing.Section+".yaml")
		if single.Source.QuotaResetDay != nil && *single.Source.QuotaResetDay >= 1 && *single.Source.QuotaResetDay <= 31 {
			v := *single.Source.QuotaResetDay
			existing.Quota.ResetDay = &v
			existing.Quota.ResetDaySource = "manual"
		} else {
			existing.Quota.ResetDay = nil
			existing.Quota.ResetDaySource = ""
		}
		populateSubscriptionStats(&existing, existing.CachePath)
		if err := d.subs.Upsert(existing); err != nil {
			return nil, err
		}
		pkg := nonEmptyStr(d.plat.Gateway.cfg.UCIPackage, "netfleet")
		uciBin := d.plat.Gateway.cfg.UCIBin
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+"=subscription")
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".name="+existing.Name)
		if existing.Alias != "" {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".alias="+existing.Alias)
		} else {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "delete", pkg+"."+id+".alias")
		}
		if existing.URL != "" {
			_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".url="+existing.URL)
		}
		_, _ = d.plat.Runner.Run(ctx, uciBin, "set", pkg+"."+id+".user_agent="+existing.UserAgent)
		_, _ = d.plat.Runner.Run(ctx, uciBin, "commit", pkg)
		return d.subscriptionsGet(ctx), nil
	}

	var items []subscriptions.Source
	if json.Unmarshal(raw, &items) != nil {
		var obj struct {
			Subscriptions []subscriptions.Source `json:"subscriptions"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, errors.New("invalid_subscriptions")
		}
		items = obj.Subscriptions
	}
	for _, s := range items {
		if !regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`).MatchString(s.ID) {
			return nil, errors.New("invalid_subscription_id")
		}
		s.CachePath = filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		populateSubscriptionStats(&s, s.CachePath)
		if err := d.subs.Upsert(s); err != nil {
			return nil, err
		}
	}
	return map[string]any{"saved": true, "subscriptions": d.subs.List()}, nil
}

func (d *Daemon) onboardingGet(ctx context.Context) map[string]any {
	_, _, err := d.store.Read()
	return map[string]any{
		"configured":    err == nil,
		"backend":       d.plat.BackendKind(),
		"subscriptions": d.subs.List(),
	}
}

func (d *Daemon) onboardingApply(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	d.bgMu.Lock()
	defer d.bgMu.Unlock()
	d.mu.Lock()
	var req struct {
		Target        string                 `json:"target"`
		Subscriptions []subscriptions.Source `json:"subscriptions"`
	}
	_ = json.Unmarshal(raw, &req)
	for _, s := range req.Subscriptions {
		s.Enabled = true
		s.CachePath = filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		populateSubscriptionStats(&s, s.CachePath)
		if err := d.subs.Upsert(s); err != nil {
			d.mu.Unlock()
			return nil, err
		}
	}
	var inputs []policy.DiscoverInput
	for _, s := range d.subs.List() {
		if !s.Enabled {
			continue
		}
		var names []string
		subPath := filepath.Join(d.plat.SubscriptionsDir(), nonEmptyStr(s.Section, s.ID)+".yaml")
		if sub, err := compiler.ParseSubscriptionFile(subPath, s.ID, nonEmptyStr(s.Section, s.ID)); err == nil {
			for _, n := range sub.Nodes {
				names = append(names, n.Name)
			}
		}
		var qPtr *policy.Quota
		if s.Quota.State != "" || s.Quota.TotalBytes != nil || s.Quota.RemainingBytes != nil {
			var expPtr, rdsPtr *string
			if s.Quota.ExpiresAt != "" {
				exp := s.Quota.ExpiresAt
				expPtr = &exp
			}
			if s.Quota.ResetDaySource != "" {
				rds := s.Quota.ResetDaySource
				rdsPtr = &rds
			}
			qPtr = &policy.Quota{
				State:          s.Quota.State,
				RemainingBytes: s.Quota.RemainingBytes,
				TotalBytes:     s.Quota.TotalBytes,
				ExpiresAt:      expPtr,
				ResetDay:       s.Quota.ResetDay,
				ResetDaySource: rdsPtr,
			}
		}
		inputs = append(inputs, policy.DiscoverInput{ID: s.ID, Section: nonEmptyStr(s.Section, s.ID), Quota: qPtr, NodeNames: names})
	}
	target := nonEmptyStr(req.Target, "openwrt")
	doc, recognized, err := policy.SynthesizePolicy(target, "file:Original.json", inputs, nil, nil)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	rev, err := d.store.Write(doc, "")
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.apiSrv.SetPolicyState(doc, rev)
	hasBase := d.base != nil
	d.mu.Unlock()
	if hasBase {
		_ = d.compileAndReloadUnderBG(ctx, d.currentGeneration(), doc, false)
	}
	return map[string]any{"configured": true, "recognized": recognized, "revision": rev}, nil
}

func populateSubscriptionStats(s *subscriptions.Source, subPath string) {
	sec := nonEmptyStr(s.Section, s.ID)
	if sub, err := compiler.ParseSubscriptionFile(subPath, s.ID, sec); err == nil {
		s.NodeCount = len(sub.Nodes)
	}
	if s.Digest == "" {
		if raw, err := os.ReadFile(subPath); err == nil {
			sum := sha256.Sum256(raw)
			s.Digest = hex.EncodeToString(sum[:])
		}
	}
}

func isLANAccessibleListen(listen string) bool {
	s := strings.TrimSpace(listen)
	if s == "" {
		return false
	}
	host := s
	if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	} else if idx := strings.LastIndex(s, ":"); idx >= 0 {
		host = s[:idx]
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" || host == "*" || strings.EqualFold(host, "0.0.0.0") || host == "::" {
		return true
	}
	if strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsLoopback()
	}
	return true
}

func (d *Daemon) statusPayload(ctx context.Context) map[string]any {
	gwAccess := d.plat.Gateway
	gw := gwAccess.Status(ctx)
	gwReady := boolVal(gw["ready"])
	coreRunning := boolVal(gw["core_running"])
	prof := d.activeProfileRef(ctx)
	isNetfleetProf := prof == "file:OPL-NetFleet.json"
	active := false
	if d.plat.BackendKind() == "native-mihomo" {
		active = gwReady && isNetfleetProf
	} else {
		active = (d.rec.Snapshot().Active || gwReady) && (prof == "" || isNetfleetProf)
	}
	mode := "openwrt"
	if active {
		mode = "netfleet"
	} else if gwReady || coreRunning {
		mode = "mihomo"
	}
	proxyEnabled := gwAccess.uciGet(ctx, "proxy", "enabled", "1") != "0"
	routerProxyEnabled := proxyEnabled && gwAccess.uciGet(ctx, "proxy", "router_proxy", "1") != "0"
	lanProxyEnabled := proxyEnabled && gwAccess.uciGet(ctx, "proxy", "lan_proxy", "1") != "0" &&
		(gwAccess.uciGet(ctx, "proxy", "ipv4_proxy", "1") != "0" || gwAccess.uciGet(ctx, "proxy", "ipv6_proxy", "1") != "0")
	dnsHijackEnabled := proxyEnabled &&
		(gwAccess.uciGet(ctx, "proxy", "ipv4_dns_hijack", "1") != "0" || gwAccess.uciGet(ctx, "proxy", "ipv6_dns_hijack", "1") != "0")
	apiListen := strings.TrimSpace(gwAccess.uciGet(ctx, "mixin", "api_listen", "0.0.0.0:9090"))
	dash := d.dashboardInfo(ctx)
	dashboardLANReady := (coreRunning || active) && boolVal(dash["available"]) && isLANAccessibleListen(apiListen)
	pol, _, polErr := d.store.Read()
	autoEnabled := polErr == nil && pol.Automation.Enabled
	selInterval := 1800
	if polErr == nil && pol.Automation.SelectionIntervalSeconds > 0 {
		selInterval = pol.Automation.SelectionIntervalSeconds
	}
	out := d.apiSrv.BuildStatusSnapshot(api.ProjectionOptions{
		BackendID:     d.plat.BackendKind(),
		BackendName:   "Mihomo 核心",
		OperatingMode: mode,
		Active:        &active,
		PendingApply:  d.pending.Load(),
		RuleRefresh:   true,
		RuntimeExtras: map[string]any{
			"mihomo_running":   coreRunning || active,
			"netfleet_present": true,
			"active_profile":   prof,
			"lan_runtime": map[string]any{
				"lan_proxy_enabled":       lanProxyEnabled,
				"router_proxy_enabled":    routerProxyEnabled,
				"dns_hijack_enabled":      dnsHijackEnabled,
				"transparent_proxy_ready": gwReady && lanProxyEnabled,
				"dns_ready":               gwReady && dnsHijackEnabled,
				"api_listen":              apiListen,
				"dashboard_lan_ready":     dashboardLANReady,
				"controller_wildcard":     isLANAccessibleListen(apiListen),
			},
			"supervisor": map[string]any{
				"installed":        true,
				"enabled":          autoEnabled,
				"running":          active && autoEnabled,
				"interval_seconds": selInterval,
			},
			"gateway":           gw,
			"backend_enabled":   active || gwReady,
			"passthrough_ready": boolVal(gw["clean"]),
		},
	})
	out["updater"] = d.updaterStatusSummary()
	return out
}

func (d *Daemon) configPayload(ctx context.Context) map[string]any {
	active := d.isRuntimeActive(ctx)
	return d.apiSrv.BuildDeviceConfigSnapshot(api.ProjectionOptions{
		BackendID:     d.plat.BackendKind(),
		BackendName:   "Mihomo 核心",
		OperatingMode: "netfleet",
		Active:        &active,
		PendingApply:  d.pending.Load(),
		RuleRefresh:   true,
	})
}

func maybeMigratePolicy(policyPath string, base *policy.BaseBundle, store *policy.Store) (policy.PolicyDocumentV3, string, error) {
	raw, err := os.ReadFile(policyPath)
	if err != nil {
		return policy.PolicyDocumentV3{}, "", err
	}
	var hdr struct {
		SchemaVersion int `json:"schema_version"`
	}
	if json.Unmarshal(raw, &hdr) == nil && hdr.SchemaVersion > 0 && hdr.SchemaVersion < 3 && base != nil {
		bakPath := filepath.Join(filepath.Dir(policyPath), "policy.v2.bak.json")
		if _, statErr := os.Stat(bakPath); os.IsNotExist(statErr) {
			_ = atomicWriteFile(bakPath, raw, 0o600)
		}
		migrated, merr := policy.MigrateV2ToV3(raw, *base)
		if merr != nil {
			return policy.PolicyDocumentV3{}, "", merr
		}
		rev, werr := store.Write(migrated, "")
		if werr != nil {
			return policy.PolicyDocumentV3{}, "", werr
		}
		return migrated, rev, nil
	}
	return store.Read()
}

var validSubSectionID = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

func unquoteUCI(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, `'`)
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func parseByteString(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "B")
	s = strings.TrimSuffix(s, "b")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func (d *Daemon) syncSubscriptionsFromUCI(ctx context.Context) {
	pkg := d.plat.Gateway.cfg.UCIPackage
	if pkg == "" {
		pkg = "netfleet"
	}
	out, err := d.plat.Runner.Run(ctx, d.plat.Gateway.cfg.UCIBin, "show", pkg)
	if err != nil || len(out) == 0 {
		return
	}
	secTypes := map[string]string{}
	secOpts := map[string]map[string]string{}
	prefix := pkg + "."
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := unquoteUCI(line[eq+1:])
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		if dot := strings.IndexByte(rest, '.'); dot >= 0 {
			sec := rest[:dot]
			opt := rest[dot+1:]
			if secOpts[sec] == nil {
				secOpts[sec] = map[string]string{}
			}
			secOpts[sec][opt] = val
		} else {
			secTypes[rest] = val
		}
	}
	existing := map[string]subscriptions.Source{}
	for _, s := range d.subs.List() {
		existing[s.ID] = s
	}
	secs := make([]string, 0, len(secTypes))
	for sec, typ := range secTypes {
		if typ == "subscription" && validSubSectionID.MatchString(sec) {
			secs = append(secs, sec)
		}
	}
	sort.Strings(secs)
	for _, sec := range secs {
		opts := secOpts[sec]
		cur, hasCur := existing[sec]
		if hasCur && cur.URL != "" && cur.Quota.State != "" && cur.Quota.State != "unknown" {
			continue
		}
		q := subscriptions.Quota{State: "unknown"}
		totalVal, hasTotal := parseByteString(opts["total"])
		uploadVal, hasUpload := parseByteString(opts["upload"])
		downloadVal, hasDownload := parseByteString(opts["download"])
		usedVal, hasUsed := parseByteString(opts["used"])
		remVal, hasRem := parseByteString(opts["avaliable"])
		if !hasRem {
			remVal, hasRem = parseByteString(opts["available"])
		}
		if hasTotal {
			v := totalVal
			q.TotalBytes = &v
		}
		if hasUpload {
			v := uploadVal
			q.UploadBytes = &v
		}
		if hasDownload {
			v := downloadVal
			q.DownloadBytes = &v
		}
		if !hasRem && hasTotal && hasUsed {
			remVal = totalVal - usedVal
			hasRem = true
		}
		if hasRem {
			clamped := remVal
			if clamped < 0 {
				clamped = 0
			}
			q.RemainingBytes = &clamped
			if remVal <= 0 || (hasTotal && totalVal <= 0) || (hasTotal && hasUsed && usedVal >= totalVal) {
				q.State = "exhausted"
			} else {
				q.State = "available"
			}
		} else if hasTotal {
			if totalVal <= 0 {
				q.State = "exhausted"
			} else {
				q.State = "available"
			}
		}
		if exp := strings.TrimSpace(opts["expire"]); exp != "" {
			if t, perr := time.ParseInLocation("2006-01-02 15:04:05", exp, time.Local); perr == nil {
				q.ExpiresAt = t.UTC().Format(time.RFC3339)
			} else {
				q.ExpiresAt = exp
			}
		}
		if rd, rerr := strconv.Atoi(strings.TrimSpace(opts["quota_reset_day"])); rerr == nil && rd >= 1 && rd <= 31 {
			v := rd
			q.ResetDay = &v
			q.ResetDaySource = "manual"
		}
		lastAttempt, _ := strconv.ParseInt(strings.TrimSpace(opts["last_attempt"]), 10, 64)
		lastSuccess, _ := strconv.ParseInt(strings.TrimSpace(opts["last_success"]), 10, 64)
		src := subscriptions.Source{
			ID:          sec,
			Section:     sec,
			Name:        nonEmptyStr(opts["name"], cur.Name),
			Alias:       nonEmptyStr(opts["alias"], cur.Alias),
			URL:         nonEmptyStr(opts["url"], cur.URL),
			UserAgent:   nonEmptyStr(opts["user_agent"], cur.UserAgent),
			InfoURL:     nonEmptyStr(opts["info_url"], cur.InfoURL),
			Enabled:     true,
			Imported:    true,
			Digest:      cur.Digest,
			CachePath:   nonEmptyStr(cur.CachePath, filepath.Join(d.plat.SubscriptionsDir(), sec+".yaml")),
			NodeCount:   cur.NodeCount,
			Quota:       q,
			LastAttempt: maxInt64(lastAttempt, cur.LastAttempt),
			LastSuccess: maxInt64(lastSuccess, cur.LastSuccess),
			LastResult:  nonEmptyStr(opts["last_result"], cur.LastResult),
		}
		if hasCur && q.State == "unknown" && cur.Quota.State != "" {
			src.Quota = cur.Quota
		}
		populateSubscriptionStats(&src, src.CachePath)
		_ = d.subs.Upsert(src)
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func extractRPCRequest(params map[string]any, raw json.RawMessage) json.RawMessage {
	if sub, ok := params["request"]; ok && sub != nil {
		if b, err := json.Marshal(sub); err == nil {
			return b
		}
	}
	return raw
}

func writeRPCJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func nonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
