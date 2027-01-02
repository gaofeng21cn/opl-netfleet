package macos

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type DesktopOptions struct {
	Version           string
	StateDir          string
	LogDir            string
	RuntimeRoot       string
	WebRoot           string
	BuiltinRoot       string
	DashboardRoot     string
	DashboardMetaPath string
	AppRoot           string
	InstallScript     string
	BrandLogoPath     string
	CorePath          string
	HelperPath        string
	HelperSocket      string
	HelperJournal     string
	DisablePrivilege   bool
	DisableCore        bool
	AllowLoopbackCloud bool
	ParentPID          int
	HTTPAddr          string // optional override (e.g. ":0"); defaults to "127.0.0.1:0"
	SocketPath        string // optional override for /v1 + /miniapp socket
	HTTPClient        *http.Client
	ReadyOut          io.Writer
}

type SubscriptionRecord struct {
	Name          string        `json:"name"`
	Alias         *string       `json:"alias,omitempty"`
	URL           string        `json:"url,omitempty"`
	InfoURL       string        `json:"info_url,omitempty"`
	UserAgent     string        `json:"user_agent,omitempty"`
	QuotaResetDay *int          `json:"quota_reset_day,omitempty"`
	Enabled       bool          `json:"enabled"`
	Imported      bool          `json:"imported,omitempty"`
	Quota         *policy.Quota `json:"quota,omitempty"`
	Userinfo      string        `json:"subscriptionUserinfo,omitempty"`
	UpdatedAt     string        `json:"updatedAt,omitempty"`
	NodeCount     int           `json:"nodeCount,omitempty"`
}

type DesktopState struct {
	Schema        string                        `json:"schema"`
	Profile       string                        `json:"profile"`
	Enabled       bool                          `json:"enabled"`
	Mode          string                        `json:"mode"`
	Configured    bool                          `json:"configured"`
	Subscriptions map[string]SubscriptionRecord `json:"subscriptions"`
	Network       struct {
		Mode string `json:"mode"`
	} `json:"network"`
	Scheduler struct {
		Enabled bool `json:"enabled"`
		Running bool `json:"running"`
	} `json:"scheduler"`
	ControllerSecret string `json:"controllerSecret"`
	Ports            Ports  `json:"ports"`
}

// DesktopApp owns the macOS desktop lifecycle without Node, UCode, or yq.
type DesktopApp struct {
	opts             DesktopOptions
	stateMu          sync.RWMutex
	actionMu         sync.Mutex
	state            DesktopState
	statePath        string
	policyPath       string
	network          *NetworkOwner
	core             *CoreOwner
	panel            *PanelManager
	panelState       *PanelState
	apiSrv           *api.Server
	siteSync         *sitesync.Manager
	rec              *reconciler.Reconciler
	subs             *subscriptions.Manager
	health           *prober.HealthTable
	ledger           *evidence.Ledger
	manifest         *compiler.Manifest
	base             *policy.BaseBundle
	probes           *prober.ProbePackage
	ruleBundle       *rulebundle.Manager
	directCDN        *directcdn.Manager
	slotPool         *prober.SlotPool
	speedTracker     *reconciler.TrafficSpeedTracker
	logWatcher       *reconciler.LogWatcher
	healthStreaks    map[string]int
	healthFailoverAt map[string]time.Time
	lastQualCheck    time.Time
	webToken         string
	origin           string
	originHost       string
	lastError        string
	configErr        string
	closing          bool
	webSrv           *http.Server
	rpcSrv           *http.Server
	ownerLock        *os.File
	doneCh           chan struct{}
	closeOnce        sync.Once
}

func RunDesktop(ctx context.Context, opts DesktopOptions) error {
	app, err := NewDesktopApp(opts)
	if err != nil {
		return err
	}
	return app.Serve(ctx)
}

func NewDesktopApp(opts DesktopOptions) (*DesktopApp, error) {
	if opts.StateDir == "" {
		return nil, errors.New("state directory is required")
	}
	if opts.Version == "" {
		opts.Version = "1.4.5"
	}
	if opts.CorePath == "" && opts.RuntimeRoot != "" {
		opts.CorePath = filepath.Join(opts.RuntimeRoot, "bin", "mihomo")
	}
	if opts.HelperPath == "" && opts.RuntimeRoot != "" {
		opts.HelperPath = filepath.Join(opts.RuntimeRoot, "bin", "netfleet-network-helper")
	}
	for _, rel := range []string{"", "backend/profiles", "backend/subscriptions", "backend/run"} {
		p := opts.StateDir
		if rel != "" {
			p = filepath.Join(opts.StateDir, rel)
		}
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
		_ = os.Chmod(p, 0o700)
	}

	lockPath := filepath.Join(opts.StateDir, "owner.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lf.Close()
		return nil, errors.New("desktop_owner_already_running")
	}

	app := &DesktopApp{
		opts:         opts,
		statePath:    filepath.Join(opts.StateDir, "state.json"),
		policyPath:   filepath.Join(opts.StateDir, "policy.json"),
		ownerLock:    lf,
		health:       prober.NewHealthTable(),
		ledger:       evidence.NewLedger(filepath.Join(opts.StateDir, "evidence.json")),
		speedTracker: reconciler.NewTrafficSpeedTracker(),
		webToken:     randomHexString(32),
		doneCh:       make(chan struct{}),
	}
	app.health.HydrateNodeMaxBandwidth(app.ledger.NodeMaxBandwidths())

	if err := app.loadOrInitState(); err != nil {
		lf.Close()
		return nil, err
	}
	if err := InstallBuiltin(opts.BuiltinRoot, opts.StateDir); err != nil {
		lf.Close()
		return nil, err
	}

	seedRoot := opts.StateDir
	if _, err := os.Stat(filepath.Join(seedRoot, "policy-sources", "base-v2.json")); err != nil && opts.BuiltinRoot != "" {
		seedRoot = opts.BuiltinRoot
	}
	app.ruleBundle = rulebundle.NewManager(rulebundle.ManagerOptions{
		StateDir:       opts.StateDir,
		SeedDir:        seedRoot,
		RunningVersion: opts.Version,
		HTTPClient:     opts.HTTPClient,
	})
	var basePtr *policy.BaseBundle
	var probesPtr *prober.ProbePackage
	var directCDNRaw []byte
	if loaded, _, rbErr := app.ruleBundle.LoadEffective(); rbErr == nil {
		bCopy := loaded.Base
		pCopy := loaded.Probes
		basePtr = &bCopy
		probesPtr = &pCopy
		directCDNRaw = loaded.DirectCDNRaw
	}
	if basePtr == nil {
		if b, err := policy.LoadBaseV2(filepath.Join(opts.StateDir, "policy-sources", "base-v2.json")); err == nil {
			basePtr = &b
		} else if opts.BuiltinRoot != "" {
			if b, err := policy.LoadBaseV2(filepath.Join(opts.BuiltinRoot, "policy-sources", "base-v2.json")); err == nil {
				basePtr = &b
			}
		}
	}
	app.base = basePtr
	if probesPtr == nil {
		if pkg, err := prober.LoadDefaultPackage(); err == nil {
			probesPtr = &pkg
		}
	}
	app.probes = probesPtr

	app.directCDN = directcdn.NewManager(directcdn.ManagerOptions{
		RuntimePath: filepath.Join(opts.StateDir, "backend", "run", "direct-cdn-runtime.json"),
		ListenAddr:  "127.0.0.1:0",
		OnStateChange: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			app.actionMu.Lock()
			defer app.actionMu.Unlock()
			st := app.snapshotState()
			if st.Mode == "netfleet" && boolVal(app.core.Status(ctx)["running"]) {
				if p, _, err := policy.NewStore(app.policyPath).Read(); err == nil {
					_ = app.applyCompiledPolicy(ctx, p, true)
				}
			}
		},
	})
	if len(directCDNRaw) > 0 {
		_ = app.directCDN.UpdateConfig(directCDNRaw)
	}

	app.network = &NetworkOwner{
		StateDir:         opts.StateDir,
		CorePath:         opts.CorePath,
		HelperPath:       opts.HelperPath,
		InstallScript:    opts.InstallScript,
		SocketPath:       opts.HelperSocket,
		JournalPath:      opts.HelperJournal,
		Ports:            app.state.Ports,
		OwnerPID:         os.Getpid(),
		DisablePrivilege: opts.DisablePrivilege,
	}

	metaPath := opts.DashboardMetaPath
	if metaPath == "" && opts.DashboardRoot != "" {
		metaPath = filepath.Join(filepath.Dir(opts.DashboardRoot), "dashboard-meta.json")
	}
	app.panel = &PanelManager{
		DashboardRoot: opts.DashboardRoot,
		MetaPath:      metaPath,
		PanelRoot:     filepath.Join(opts.StateDir, "panel"),
		StatePath:     filepath.Join(opts.StateDir, "panel.json"),
		UpdatePath:    filepath.Join(opts.StateDir, "updates.json"),
		Client:        opts.HTTPClient,
	}
	if ps, err := app.panel.Seed(); err == nil {
		app.panelState = ps
	}

	app.core = NewCoreOwner(
		opts.StateDir, opts.CorePath, app.panel.PanelRoot, app.panelState != nil,
		app.network, func() DesktopState { app.stateMu.RLock(); defer app.stateMu.RUnlock(); return app.state },
	)
	app.core.LogDir = opts.LogDir
	app.core.DisableCore = opts.DisableCore
	if err := app.core.ReconcileStartup(context.Background()); err != nil {
		app.directCDN.StopAndCleanup()
		lf.Close()
		return nil, err
	}

	app.subs = subscriptions.NewManager(filepath.Join(opts.StateDir, "subscriptions"))
	_ = app.subs.Load()
	app.syncSubsManagerLocked()

	app.siteSync = sitesync.NewManager(sitesync.Options{
		StateDir:          opts.StateDir,
		HTTPClient:        opts.HTTPClient,
		AllowLoopbackHTTP: opts.AllowLoopbackCloud,
	})

	app.rec = reconciler.New(&corePlatformAdapter{core: app.core}, nil, filepath.Join(opts.StateDir, "recovery.json"))
	app.apiSrv, err = api.NewServer(api.Options{
		StateDir:      opts.StateDir,
		PolicyPath:    app.policyPath,
		EventCapacity: runtimeprofile.Desktop().EventCapacity,
		Reconciler:    app.rec,
		Subscriptions: app.subs,
		BaseBundle:    app.base,
		Probes:        app.probes,
		RuleBundle:    app.ruleBundle,
		DirectCDN:     app.directCDN,
		Health:        app.health,
		Ledger:        app.ledger,
		Cloud:         app.siteSync,
		Version:       opts.Version,
		Mode:          "direct",
		OnPolicyApply: func(ctx context.Context, p policy.PolicyDocumentV3) error {
			return app.applyCompiledPolicy(ctx, p, true)
		},
		OnSelect: func(ctx context.Context, egressID, region string, reconnect bool) error {
			return app.handleSelect(ctx, egressID, region, reconnect)
		},
	})
	if err != nil {
		app.directCDN.StopAndCleanup()
		app.rec.Close()
		lf.Close()
		return nil, err
	}
	app.siteSync.SetAdapter(&desktopCloudAdapter{app: app})
	app.healthStreaks = map[string]int{}
	app.healthFailoverAt = map[string]time.Time{}
	app.logWatcher = reconciler.NewLogWatcher(reconciler.LogWatcherOptions{
		Client: app.activeControllerClient,
		Health: app.health,
		Manifest: func() *compiler.Manifest {
			app.stateMu.RLock()
			defer app.stateMu.RUnlock()
			return app.manifest
		},
		Routes: func() []reconciler.RouteState {
			if app.rec == nil {
				return nil
			}
			return app.rec.Snapshot().Routes
		},
		ActiveLeafRoutes: app.activeLeafRoutes,
		OnDegradedEgress: func(ctx context.Context, egressID, leaf, nodeUID string, _ float64) {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			app.actionMu.Lock()
			defer app.actionMu.Unlock()
			st := app.snapshotState()
			if st.Mode != "netfleet" || app.closing || !boolVal(app.core.Status(rctx)["running"]) {
				return
			}
			if !app.egressUsesLeaf(egressID, leaf) {
				return
			}
			nowAt := time.Now()
			var provID, regID string
			for _, r := range app.rec.Snapshot().Routes {
				if r.EgressID == egressID && r.DataPath == "preferred" {
					provID, regID = r.ProviderID, r.RegionID
					break
				}
			}
			nodeKey := leaf
			if nodeUID != "" {
				nodeKey = nodeUID
			}
			if app.ledger.ObserveFailoverForNode(provID, regID, nodeKey, nowAt) {
				if nodeUID != "" || provID != "" {
					app.health.ObserveFailoverWithProvider(nodeUID, provID, nowAt)
				}
				app.health.RecordTimelineFailover(provID, regID, nowAt)
			}
			app.apiSrv.EmitEvent("egress.failover", "活动节点出现连续代理会话异常，已触发同区优先重选", map[string]any{
				"egress_id": egressID, "leaf": leaf, "trigger": "passive_log",
			})
			_ = app.runSelectionTargetLocked(rctx, egressID)
		},
	})
	return app, nil
}

func (a *DesktopApp) Origin() string { a.stateMu.RLock(); defer a.stateMu.RUnlock(); return a.origin }
func (a *DesktopApp) Token() string  { return a.webToken }

func (a *DesktopApp) Serve(ctx context.Context) error {
	addr := a.opts.HTTPAddr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	webLn, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	origin := "http://" + webLn.Addr().String()
	originHost := webLn.Addr().String()
	a.stateMu.Lock()
	a.origin = origin
	a.originHost = originHost
	a.stateMu.Unlock()

	a.webSrv = &http.Server{Handler: http.HandlerFunc(a.serveWeb)}
	go func() { _ = a.webSrv.Serve(webLn) }()

	sockPath := a.opts.SocketPath
	if sockPath == "" {
		sum := sha256.Sum256([]byte(a.opts.StateDir))
		sockDir := filepath.Join(os.TempDir(), fmt.Sprintf("opl-netfleet-%d-%s", os.Getuid(), hex.EncodeToString(sum[:6])))
		sockPath = filepath.Join(sockDir, "owner.sock")
	}
	sockDir := filepath.Dir(sockPath)
	if err := os.MkdirAll(sockDir, 0o700); err == nil {
		_ = os.Chmod(sockDir, 0o700)
		if dirInfo, stErr := os.Lstat(sockDir); stErr == nil && dirInfo.IsDir() && (dirInfo.Mode()&os.ModeSymlink) == 0 {
			_ = os.Remove(sockPath)
			if rpcLn, rerr := net.Listen("unix", sockPath); rerr == nil {
				_ = os.Chmod(sockPath, 0o600)
				a.rpcSrv = &http.Server{Handler: http.HandlerFunc(a.serveSocket)}
				go func() { _ = a.rpcSrv.Serve(rpcLn) }()
			}
		}
	}

	out := a.opts.ReadyOut
	if out == nil {
		out = os.Stdout
	}
	_, _ = fmt.Fprintf(out, "{\"url\":%s}\n", mustJSONString(fmt.Sprintf("%s/?token=%s", origin, a.webToken)))

	bgCtx, cancelBg := context.WithCancel(ctx)
	defer cancelBg()
	go a.schedulerLoop(bgCtx)
	if a.siteSync != nil {
		go a.siteSync.Loop(bgCtx)
	}
	if a.logWatcher != nil {
		go a.logWatcher.Run(bgCtx)
	}
	if a.directCDN != nil {
		go a.directCDN.Loop(bgCtx)
	}
	if a.opts.ParentPID > 1 {
		go a.parentWatchLoop(bgCtx)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	select {
	case <-ctx.Done():
		_ = a.Shutdown(context.Background())
	case <-sigCh:
		_ = a.Shutdown(context.Background())
	case <-a.doneCh:
	}

	shCtx, cancelSh := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelSh()
	if a.webSrv != nil {
		_ = a.webSrv.Shutdown(shCtx)
	}
	if a.rpcSrv != nil {
		_ = a.rpcSrv.Shutdown(shCtx)
	}
	_ = os.Remove(sockPath)
	if a.directCDN != nil {
		a.directCDN.StopAndCleanup()
	}
	a.rec.Close()
	if a.ownerLock != nil {
		_ = a.ownerLock.Close()
	}
	return nil
}

func (a *DesktopApp) Shutdown(ctx context.Context) error {
	a.actionMu.Lock()
	defer a.actionMu.Unlock()
	return a.shutdownLocked(ctx)
}

func (a *DesktopApp) shutdownLocked(ctx context.Context) error {
	if a.ledger != nil {
		_ = a.ledger.Flush(true)
	}
	if a.directCDN != nil {
		a.directCDN.StopAndCleanup()
	}
	if err := a.core.Stop(ctx); err != nil {
		a.lastError = err.Error()
		return err
	}
	if _, err := a.network.Detach(ctx, true); err != nil {
		a.lastError = err.Error()
		return err
	}
	a.stateMu.Lock()
	a.closing = true
	a.state.Enabled = false
	a.state.Mode = "direct"
	a.state.Scheduler.Enabled = false
	a.state.Scheduler.Running = false
	err := a.saveStateLocked()
	a.stateMu.Unlock()
	if err != nil {
		a.lastError = "state_record_failed:" + err.Error()
	}
	a.apiSrv.SetMode("direct")
	a.closeOnce.Do(func() {
		go func() {
			time.Sleep(150 * time.Millisecond)
			close(a.doneCh)
		}()
	})
	return nil
}

func (a *DesktopApp) schedulerLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	lastSelect := time.Now()
	lastHealth := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.doneCh:
			return
		case <-ticker.C:
			a.stateMu.RLock()
			isNetfleet := a.state.Mode == "netfleet" && !a.closing
			running := a.state.Scheduler.Running && isNetfleet
			a.stateMu.RUnlock()
			if !isNetfleet {
				continue
			}
			now := time.Now()
			a.actionMu.Lock()
			a.expireTemporaryCardsLocked(ctx)
			if running && a.manifest != nil && a.core.Status(ctx)["running"] == true {
				a.samplePassiveTrafficSpeedLocked(ctx, now)
				selEvery := 1800 * time.Second
				if p, _, perr := policy.NewStore(a.policyPath).Read(); perr == nil {
					sec := p.DefaultAutomation().SelectionIntervalSeconds
					if sec < 300 {
						sec = 300
					}
					selEvery = time.Duration(sec) * time.Second
				}
				healthEvery := 45 * time.Second
				if a.hasActiveHealthStreakLocked() {
					healthEvery = 15 * time.Second
				}
				if a.slotPool != nil && now.Sub(lastSelect) >= selEvery {
					_ = a.runSelectionLocked(ctx)
					lastSelect = time.Now()
					a.lastQualCheck = lastSelect
				} else if lastHealth.IsZero() || now.Sub(lastHealth) >= healthEvery {
					lastHealth = now
					a.checkActiveNodeHealthLocked(ctx, now)
				}
				if a.slotPool != nil {
					if a.lastQualCheck.IsZero() {
						a.lastQualCheck = now
					} else if now.Sub(a.lastQualCheck) >= 3*time.Minute {
						a.lastQualCheck = now
						a.checkActiveNodeQualificationLocked(ctx, now)
					}
				}
			}
			a.actionMu.Unlock()
		}
	}
}

func (a *DesktopApp) activeControllerClient() *reconciler.MihomoClient {
	st := a.snapshotState()
	if st.Mode != "netfleet" || a.closing || st.Ports.Controller <= 0 {
		return nil
	}
	ctrlHost := net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), fmt.Sprint(st.Ports.Controller))
	return &reconciler.MihomoClient{
		BaseURL: "http://" + ctrlHost,
		Secret:  st.ControllerSecret,
		Client:  &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 4 * time.Second},
	}
}

func (a *DesktopApp) egressUsesLeaf(egressID, leaf string) bool {
	if a.rec == nil || egressID == "" || leaf == "" {
		return false
	}
	for _, r := range a.rec.Snapshot().Routes {
		if r.EgressID == egressID && r.DataPath == "preferred" && r.SelectedLeaf == leaf {
			return true
		}
	}
	return false
}

func (a *DesktopApp) activeLeafRoutes() map[string][]string {
	if a.rec == nil {
		return nil
	}
	routes := a.rec.Snapshot().Routes
	out := map[string][]string{}
	for _, r := range routes {
		if r.DataPath != "preferred" || r.SelectedLeaf == "" || r.EgressID == "" {
			continue
		}
		found := false
		for _, existing := range out[r.SelectedLeaf] {
			if existing == r.EgressID {
				found = true
				break
			}
		}
		if !found {
			out[r.SelectedLeaf] = append(out[r.SelectedLeaf], r.EgressID)
		}
	}
	return out
}

func (a *DesktopApp) samplePassiveTrafficSpeedLocked(ctx context.Context, now time.Time) {
	if a.speedTracker == nil || a.rec == nil || a.manifest == nil {
		return
	}
	mclient := a.activeControllerClient()
	if mclient == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	conns, err := mclient.GetConnections(cctx)
	cancel()
	if err != nil {
		return
	}
	nodesByFull := make(map[string]compiler.ManifestNode, len(a.manifest.Nodes))
	for _, n := range a.manifest.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	choked := a.speedTracker.Sample(conns, nodesByFull, a.health, a.ledger.ObservePeakBandwidth, now)
	if len(choked) == 0 || a.slotPool == nil {
		return
	}
	leafEgresses := a.activeLeafRoutes()
	mn := choked[0]
	full := compiler.NodeName(mn.ProviderID, mn.Name)
	egresses := leafEgresses[full]
	if len(egresses) == 0 {
		return
	}
	bps, _, perr := a.slotPool.ProbeBandwidth(ctx, prober.Node{ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID}, prober.DefaultBandwidthProbeURL, prober.DefaultBandwidthProbeBytes, 2500*time.Millisecond, nil)
	if perr != nil || bps <= 0 {
		return
	}
	a.health.ObserveBandwidthSample(mn.UID, bps, true, now)
	if bps >= prober.BandwidthThrottleThresholdBps {
		a.ledger.ObservePeakBandwidth(mn.ProviderID, mn.RegionID, mn.UID, bps, now)
		return
	}
	if a.healthFailoverAt == nil {
		a.healthFailoverAt = map[string]time.Time{}
	}
	for _, egID := range egresses {
		if egID == "" {
			continue
		}
		if last := a.healthFailoverAt[egID]; !last.IsZero() && now.Sub(last) < 60*time.Second {
			continue
		}
		a.healthFailoverAt[egID] = now
		nodeKey := full
		if mn.UID != "" {
			nodeKey = mn.UID
		}
		if a.ledger.ObserveFailoverForNode(mn.ProviderID, mn.RegionID, nodeKey, now) {
			a.health.ObserveFailoverWithProvider(mn.UID, mn.ProviderID, now)
			a.health.RecordTimelineFailover(mn.ProviderID, mn.RegionID, now)
		}
		a.apiSrv.EmitEvent("egress.failover", "活动节点实测吞吐受限，已触发高速节点重选", map[string]any{
			"egress_id": egID, "leaf": full, "measured_bps": bps, "trigger": "bandwidth_choke",
		})
		_ = a.runSelectionTargetLocked(ctx, egID)
	}
}

func (a *DesktopApp) hasActiveHealthStreakLocked() bool {
	for _, streak := range a.healthStreaks {
		if streak > 0 {
			return true
		}
	}
	return false
}

func (a *DesktopApp) checkActiveNodeHealthLocked(ctx context.Context, now time.Time) {
	if a.rec == nil || a.manifest == nil {
		return
	}
	mclient := a.activeControllerClient()
	if mclient == nil {
		return
	}
	nodesByFull := map[string]compiler.ManifestNode{}
	for _, n := range a.manifest.Nodes {
		nodesByFull[compiler.NodeName(n.ProviderID, n.Name)] = n
	}
	leafEgresses := a.activeLeafRoutes()
	activeNodes := map[string]prober.Node{}
	for _, route := range a.rec.Snapshot().Routes {
		if route.DataPath != "preferred" || route.SelectedLeaf == "" {
			continue
		}
		if _, exists := activeNodes[route.SelectedLeaf]; exists {
			continue
		}
		if mn, ok := nodesByFull[route.SelectedLeaf]; ok {
			activeNodes[route.SelectedLeaf] = prober.Node{
				ProviderID: mn.ProviderID, Name: mn.Name, UID: mn.UID,
				Server: mn.Server, RegionID: mn.RegionID, Role: mn.Role, InUse: true,
			}
		}
	}
	if len(activeNodes) == 0 {
		return
	}
	nodes := make([]prober.Node, 0, len(activeNodes))
	for _, n := range activeNodes {
		nodes = append(nodes, n)
	}
	suspiciousUIDs := map[string]bool{}
	anySuspicious := false
	for _, n := range nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		if a.healthStreaks[full] > 0 && n.UID != "" {
			suspiciousUIDs[n.UID] = true
			anySuspicious = true
		}
		if !anySuspicious && a.health != nil && n.UID != "" && a.health.EffectiveFail(n.UID, now) >= 0.15 {
			anySuspicious = true
		}
	}
	budget := 3 * time.Second
	if anySuspicious {
		budget = 6 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var resultsMu sync.Mutex
	results := make(map[string]bool, len(nodes))
	_ = prober.RunActiveLayer1(pctx, mclient.Client, mclient.BaseURL, nodes, prober.Layer1Config{
		GlobalConcurrency: len(nodes), PerProviderConcurrency: len(nodes), Secret: mclient.Secret, Timeout: 3 * time.Second,
		Now: func() time.Time { return now },
	}, a.health, suspiciousUIDs, func(sample prober.Sample) {
		full := compiler.NodeName(sample.Node.ProviderID, sample.Node.Name)
		avail := sample.State == prober.Available
		resultsMu.Lock()
		results[full] = avail
		resultsMu.Unlock()
	})
	if a.healthStreaks == nil {
		a.healthStreaks = map[string]int{}
	}
	if a.healthFailoverAt == nil {
		a.healthFailoverAt = map[string]time.Time{}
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
	if a.ledger != nil {
		a.ledger.ObserveActiveTick(activeProviders, activeRegions, 45, now)
		_ = a.ledger.Flush(false)
	}
	quotaByProv := map[string]string{}
	if a.subs != nil {
		for _, s := range a.subs.List() {
			if s.Quota.State != "" {
				quotaByProv[s.ID] = s.Quota.State
				if s.Section != "" {
					quotaByProv[s.Section] = s.Quota.State
				}
			}
		}
	}
	api.RecordTimelineTickWithQuota(a.health, a.manifest, quotaByProv, now)
	seenEg := map[string]bool{}
	for _, n := range nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		if results[full] {
			a.healthStreaks[full] = 0
			continue
		}
		a.healthStreaks[full]++
		degraded := n.UID != "" && a.health.IsDegraded(n.UID, now)
		if a.healthStreaks[full] < 2 && !degraded {
			continue
		}
		triggered := false
		for _, egID := range leafEgresses[full] {
			if egID == "" || seenEg[egID] {
				continue
			}
			if last := a.healthFailoverAt[egID]; !last.IsZero() && now.Sub(last) < 60*time.Second {
				continue
			}
			a.healthFailoverAt[egID] = now
			seenEg[egID] = true
			triggered = true
			nodeKey := full
			if n.UID != "" {
				nodeKey = n.UID
			}
			if a.ledger.ObserveFailoverForNode(n.ProviderID, n.RegionID, nodeKey, now) {
				a.health.ObserveFailoverWithProvider(n.UID, n.ProviderID, now)
				a.health.RecordTimelineFailover(n.ProviderID, n.RegionID, now)
			}
			msg := "活动节点连续健康检查失败，已触发同区优先重选"
			detail := map[string]any{
				"egress_id": egID, "leaf": full, "failures": a.healthStreaks[full],
			}
			if degraded && a.healthStreaks[full] < 2 {
				msg = "活动节点间歇异常且稳定性已降级，已触发同区优先重选"
				detail["trigger"] = "intermittent_degraded"
			}
			a.apiSrv.EmitEvent("egress.failover", msg, detail)
			_ = a.runSelectionTargetLocked(ctx, egID)
		}
		if triggered {
			a.healthStreaks[full] = 0
		}
	}
}

func (a *DesktopApp) checkActiveNodeQualificationLocked(ctx context.Context, now time.Time) {
	if a.rec == nil || a.manifest == nil || a.slotPool == nil {
		return
	}
	p, _, err := policy.NewStore(a.policyPath).Read()
	if err != nil || !p.Main.Enabled {
		return
	}
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.3.0"}
	if a.probes != nil {
		probes = *a.probes
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	dp := prober.DefaultDebouncePolicy()
	dp.Now = func() time.Time { return now }
	if sel := p.EffectiveSelection(); sel.UnknownGraceRounds > 0 {
		dp.UnknownGraceLimit = sel.UnknownGraceRounds
	}
	denials, err := a.rec.CheckActiveQualifications(ctx, reconciler.ActiveQualificationOptions{
		Policy:   p,
		Manifest: *a.manifest,
		Probes:   probes,
		Health:   a.health,
		SlotPool: a.slotPool,
		Debounce: dp,
		Now:      func() time.Time { return now },
	})
	if err != nil || len(denials) == 0 {
		return
	}
	if a.healthFailoverAt == nil {
		a.healthFailoverAt = map[string]time.Time{}
	}
	for _, item := range denials {
		if item.EgressID == "" {
			continue
		}
		if last := a.healthFailoverAt[item.EgressID]; !last.IsZero() && now.Sub(last) < 60*time.Second {
			continue
		}
		a.healthFailoverAt[item.EgressID] = now
		nodeKey := item.Leaf
		if item.NodeUID != "" {
			nodeKey = item.NodeUID
		}
		if a.ledger != nil && a.ledger.ObserveFailoverForNode(item.ProviderID, item.RegionID, nodeKey, now) {
			// Keep global transport FailEWMA clean for service-specific geo denials; only penalize on UnknownExceeded timeouts.
			if item.UnknownExceeded {
				a.health.ObserveFailoverWithProvider(item.NodeUID, item.ProviderID, now)
			}
			a.health.RecordTimelineFailover(item.ProviderID, item.RegionID, now)
		}
		msg := "活动节点服务资格实测被拒，已触发同区优先重选"
		trigger := "qualification_denied"
		if item.UnknownExceeded {
			msg = "活动节点服务资格连续探测超时，已触发同区优先重选"
			trigger = "qualification_unknown_exceeded"
		}
		a.apiSrv.EmitEvent("egress.failover", msg, map[string]any{
			"egress_id": item.EgressID,
			"leaf":      item.Leaf,
			"probe_id":  item.ProbeID,
			"reason":    item.Reason,
			"trigger":   trigger,
		})
		_ = a.runSelectionTargetLocked(ctx, item.EgressID)
	}
}

func (a *DesktopApp) parentWatchLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.doneCh:
			return
		case <-ticker.C:
			if syscall.Kill(a.opts.ParentPID, 0) != nil {
				_ = a.Shutdown(context.Background())
				return
			}
		}
	}
}
