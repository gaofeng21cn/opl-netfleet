package macos

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

type DesktopOptions struct {
	Version           string
	StateDir          string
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
	DisablePrivilege  bool
	DisableCore       bool
	ParentPID         int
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
	opts       DesktopOptions
	stateMu    sync.RWMutex
	actionMu   sync.Mutex
	state      DesktopState
	statePath  string
	policyPath string
	network    *NetworkOwner
	core       *CoreOwner
	panel      *PanelManager
	panelState *PanelState
	apiSrv     *api.Server
	rec        *reconciler.Reconciler
	subs       *subscriptions.Manager
	health     *prober.HealthTable
	ledger     *evidence.Ledger
	manifest   *compiler.Manifest
	base       *policy.BaseBundle
	probes     *prober.ProbePackage
	ruleBundle *rulebundle.Manager
	directCDN        *directcdn.Manager
	slotPool         *prober.SlotPool
	speedTracker     *reconciler.TrafficSpeedTracker
	logWatcher       *reconciler.LogWatcher
	healthStreaks    map[string]int
	healthFailoverAt map[string]time.Time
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
		opts.Version = "0.1.0-netfleetd"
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
	app.core.DisableCore = opts.DisableCore
	if err := app.core.ReconcileStartup(context.Background()); err != nil {
		app.directCDN.StopAndCleanup()
		lf.Close()
		return nil, err
	}

	app.subs = subscriptions.NewManager(filepath.Join(opts.StateDir, "subscriptions"))
	_ = app.subs.Load()
	app.syncSubsManagerLocked()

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
				if a.slotPool != nil && now.Sub(lastSelect) >= selEvery {
					_ = a.runSelectionLocked(ctx)
					lastSelect = time.Now()
				} else if lastHealth.IsZero() || now.Sub(lastHealth) >= 45*time.Second {
					lastHealth = now
					a.checkActiveNodeHealthLocked(ctx, now)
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
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var resultsMu sync.Mutex
	results := make(map[string]bool, len(nodes))
	_ = prober.RunLayer1(pctx, mclient.Client, mclient.BaseURL, nodes, prober.Layer1Config{
		GlobalConcurrency: len(nodes), PerProviderConcurrency: len(nodes), Secret: mclient.Secret, Timeout: 3 * time.Second,
	}, a.health, func(sample prober.Sample) {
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
		if a.healthStreaks[full] < 2 {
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
			a.apiSrv.EmitEvent("egress.failover", "活动节点连续健康检查失败，已触发同区优先重选", map[string]any{
				"egress_id": egID, "leaf": full, "failures": 2,
			})
			_ = a.runSelectionTargetLocked(ctx, egID)
		}
		if triggered {
			a.healthStreaks[full] = 0
		}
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

func (a *DesktopApp) serveSocket(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/miniapp/status" {
		if r.Method != http.MethodGet {
			writeJSONResp(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		st := a.miniappStatus(r.Context())
		writeJSONResp(w, http.StatusOK, st)
		return
	}
	a.apiSrv.Handler().ServeHTTP(w, r)
}

func (a *DesktopApp) miniappStatus(ctx context.Context) map[string]any {
	rt := a.core.Status(ctx)
	ns := a.network.Status(ctx)
	a.stateMu.RLock()
	st := a.state
	a.stateMu.RUnlock()
	mode := "unconfirmed"
	if boolVal(rt["running"]) {
		if st.Profile == "file:OPL-NetFleet.json" {
			mode = "netfleet"
		} else {
			mode = "mihomo"
		}
	} else if ns["clean"] != false && !boolVal(ns["recoveryRequired"]) {
		mode = "direct"
	}
	netMode := st.Network.Mode
	if netMode != "explicit" && netMode != "system" && netMode != "tun" {
		netMode = "unknown"
	}
	return map[string]any{
		"schema":            "opl-netfleet-miniapp-status.v1",
		"platform":          "macos",
		"mode":              mode,
		"network_mode":      netMode,
		"running":           boolVal(rt["running"]),
		"configured":        st.Configured,
		"recovery_required": boolVal(ns["recoveryRequired"]),
		"read_at":           time.Now().UTC().Format(time.RFC3339),
	}
}

func (a *DesktopApp) serveWeb(w http.ResponseWriter, r *http.Request) {
	a.stateMu.RLock()
	origin := a.origin
	originHost := a.originHost
	a.stateMu.RUnlock()
	if originHost != "" && r.Host != originHost {
		writeJSONResp(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_host"})
		return
	}
	if r.URL.Path == "/favicon.ico" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		gotAuth := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		wantAuth := sha256.Sum256([]byte("Bearer " + a.webToken))
		if subtle.ConstantTimeCompare(gotAuth[:], wantAuth[:]) != 1 {
			writeJSONResp(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		if orig := r.Header.Get("Origin"); orig != "" && orig != origin {
			writeJSONResp(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_origin"})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/state" {
			writeJSONResp(w, http.StatusOK, map[string]any{"ok": true, "result": a.buildDesktopSnapshot(r.Context())})
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/action" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeJSONResp(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_request"})
			return
		}
		var input map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&input); err != nil || input == nil {
			writeJSONResp(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_action"})
			return
		}
		res, err := a.dispatchAction(r.Context(), input)
		if err != nil {
			writeJSONResp(w, http.StatusBadRequest, map[string]any{"ok": false, "error": a.redact(err.Error())})
			return
		}
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true, "result": res})
		return
	}
	if r.Method != http.MethodGet {
		writeJSONResp(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	a.serveStaticAsset(w, r.URL.Path)
}

func (a *DesktopApp) serveStaticAsset(w http.ResponseWriter, reqPath string) {
	var file, ctype string
	if reqPath == "/" {
		file = filepath.Join(a.opts.WebRoot, "desktop.html")
		ctype = "text/html; charset=utf-8"
	} else if reqPath == "/logo.png" {
		file = a.opts.BrandLogoPath
		ctype = "image/png"
	} else {
		validAsset := regexp.MustCompile(`^/assets/[A-Za-z0-9_-]+\.(js|css|svg|png|woff2)$`)
		if !validAsset.MatchString(reqPath) {
			writeJSONResp(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
			return
		}
		file = filepath.Join(a.opts.WebRoot, strings.TrimPrefix(reqPath, "/"))
		switch filepath.Ext(file) {
		case ".js":
			ctype = "text/javascript; charset=utf-8"
		case ".css":
			ctype = "text/css; charset=utf-8"
		case ".svg":
			ctype = "image/svg+xml"
		case ".png":
			ctype = "image/png"
		case ".woff2":
			ctype = "font/woff2"
		}
	}
	if file == "" {
		writeJSONResp(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
		return
	}
	b, err := os.ReadFile(file)
	if err != nil {
		writeJSONResp(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (a *DesktopApp) dispatchAction(ctx context.Context, input map[string]any) (any, error) {
	act, _ := input["action"].(string)
	if act == "" {
		return nil, errors.New("invalid_action")
	}
	authorize := boolVal(input["authorize"])
	a.actionMu.Lock()
	defer a.actionMu.Unlock()

	switch act {
	case "shutdown":
		if err := a.shutdownLocked(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"stopped": true}, nil
	case "logs":
		b := readBoundedLogTail(filepath.Join(a.opts.StateDir, "core.log"), 24000)
		return map[string]any{"text": a.redact(string(b))}, nil
	case "connections":
		rt := a.core.Status(ctx)
		if !boolVal(rt["clean"]) && !boolVal(rt["controllerReady"]) {
			return nil, errors.New("controller_unavailable")
		}
		if boolVal(rt["clean"]) {
			return api.ConnectionsSnapshot{Connections: []reconciler.ConnectionInfo{}, ReadAt: time.Now().Unix()}, nil
		}
		snap, err := a.apiSrv.ConnectionsSnapshotData(ctx, nil)
		if err != nil {
			return nil, errors.New("mihomo_connections_unavailable")
		}
		return snap, nil
	case "dashboard-open":
		return a.dashboardURL(ctx)
	case "update-check":
		return a.panel.CheckUpdates(ctx, boolVal(input["force"])), nil
	case "dashboard-update":
		res, err := a.panel.ApplyUpdate(ctx, a.core.RuntimeDir)
		if err != nil {
			return nil, err
		}
		if ps := a.panel.ReadState(); ps != nil {
			a.panelState = ps
			a.core.DashboardOK = true
		}
		return res, nil
	case "network-install":
		return a.network.Install(ctx, authorize)
	case "network":
		return a.setNetworkMode(ctx, stringVal(input["mode"]), authorize)
	case "mode":
		return a.setMode(ctx, stringVal(input["mode"]), authorize)
	case "enable":
		return a.enableNetFleet(ctx, authorize)
	case "disable":
		return a.disableNetFleet(ctx)
	case "compile":
		return a.compileAction(ctx)
	case "select-auto":
		return a.selectAutoAction(ctx, stringVal(input["egress"]))
	case "select-region":
		return a.selectRegionAction(ctx, stringVal(input["egress"]), stringVal(input["region"]), boolVal(input["reconnect"]))
	case "service-probe":
		return a.serviceProbeAction(ctx, stringVal(input["service"]))
	case "refresh":
		return a.refreshAction(ctx)
	case "subscription-prepare":
		return a.prepareSubscription(ctx, input)
	case "subscriptions-set":
		return a.replaceSubscriptions(ctx, input["subscriptions"])
	case "use-builtin-policy":
		return a.useBuiltinPolicy(ctx)
	case "configure":
		return a.configureAction(ctx, input, nil)
	case "save-policy":
		return a.saveRawPolicy(input["policy"])
	case "config-save":
		return a.configMutationAction(ctx, input["request"], false)
	case "config-apply":
		return a.configMutationAction(ctx, input["request"], true)
	case "service-card-set":
		reqObj := input["request"]
		if reqObj == nil {
			reqObj = input
		}
		return a.serviceCardSetAction(ctx, stringVal(input["id"]), reqObj)
	case "backup-export":
		return a.backupExport()
	case "backup-restore":
		return a.backupRestore(ctx, input["backup"])
	default:
		return nil, errors.New("unknown_action")
	}
}

func (a *DesktopApp) enableNetFleet(ctx context.Context, authorize bool) (map[string]any, error) {
	if _, err := os.Stat(a.policyPath); os.IsNotExist(err) {
		p, _, derr := a.discoverAndSavePolicy(ctx)
		if derr != nil {
			return nil, derr
		}
		a.apiSrv.SetPolicyState(p, revisionOf(p))
	}
	if _, err := a.compileAction(ctx); err != nil {
		return nil, err
	}
	a.stateMu.Lock()
	a.state.Profile = "file:OPL-NetFleet.json"
	a.state.Enabled = true
	a.state.Mode = "netfleet"
	a.state.Scheduler.Enabled = true
	a.state.Scheduler.Running = true
	_ = a.saveStateLocked()
	a.stateMu.Unlock()

	if _, err := a.core.Start(ctx, authorize); err != nil {
		return nil, err
	}
	st := a.snapshotState()
	ctrlURL := fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller)
	mclient := &reconciler.MihomoClient{BaseURL: ctrlURL, Secret: st.ControllerSecret}
	a.apiSrv.SetMihomoClient(mclient)
	a.apiSrv.SetMode("netfleet")
	a.rec.Close()
	a.rec = reconciler.New(&corePlatformAdapter{core: a.core}, mclient, filepath.Join(a.opts.StateDir, "recovery.json"))
	a.apiSrv.SetReconciler(a.rec)
	if a.manifest != nil && len(a.manifest.Slots) > 0 {
		slotURLs := make([]string, len(a.manifest.Slots))
		for i, sl := range a.manifest.Slots {
			slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
		}
		a.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
	}
	_ = a.runSelectionLocked(ctx)
	a.apiSrv.EmitEvent("runtime.enabled", "NetFleet 增强代理已启用", nil)
	return map[string]any{"enabled": true, "mode": "netfleet"}, nil
}

func (a *DesktopApp) disableNetFleet(ctx context.Context) (map[string]any, error) {
	if a.directCDN != nil {
		a.directCDN.StopAndCleanup()
	}
	origPath := filepath.Join(a.opts.StateDir, "backend", "profiles", "Original.json")
	if _, err := os.Stat(origPath); err == nil {
		a.stateMu.Lock()
		a.state.Profile = "file:Original.json"
		a.state.Mode = "mihomo"
		a.state.Scheduler.Enabled = false
		a.state.Scheduler.Running = false
		_ = a.saveStateLocked()
		a.stateMu.Unlock()
		a.apiSrv.SetMode("mihomo")
		if _, err := a.core.Start(ctx, false); err != nil {
			return nil, err
		}
		a.apiSrv.EmitEvent("runtime.disabled", "已退出 NetFleet 增强模式并恢复原生配置", nil)
		return map[string]any{"mode": "mihomo"}, nil
	}
	return a.setMode(ctx, "direct", false)
}

func (a *DesktopApp) setMode(ctx context.Context, mode string, authorize bool) (map[string]any, error) {
	switch mode {
	case "netfleet":
		return a.enableNetFleet(ctx, authorize)
	case "direct":
		if a.directCDN != nil {
			a.directCDN.StopAndCleanup()
		}
		if err := a.core.Stop(ctx); err != nil {
			return nil, err
		}
		a.stateMu.Lock()
		a.state.Enabled = false
		a.state.Mode = "direct"
		a.state.Scheduler.Enabled = false
		a.state.Scheduler.Running = false
		_ = a.saveStateLocked()
		a.stateMu.Unlock()
		_ = os.Remove(filepath.Join(a.opts.StateDir, "recovery.json"))
		a.apiSrv.SetMode("direct")
		a.apiSrv.SetMihomoClient(nil)
		a.apiSrv.EmitEvent("mode.direct", "已停止代理并恢复系统直连", nil)
		return map[string]any{"mode": "direct"}, nil
	case "mihomo":
		if a.snapshotState().Profile == "file:OPL-NetFleet.json" {
			return a.disableNetFleet(ctx)
		}
		if a.directCDN != nil {
			a.directCDN.StopAndCleanup()
		}
		a.stateMu.Lock()
		a.state.Enabled = true
		a.state.Mode = "mihomo"
		a.state.Scheduler.Enabled = false
		a.state.Scheduler.Running = false
		_ = a.saveStateLocked()
		a.stateMu.Unlock()
		if _, err := a.core.Start(ctx, authorize); err != nil {
			return nil, err
		}
		a.apiSrv.SetMode("mihomo")
		return map[string]any{"mode": "mihomo"}, nil
	default:
		return nil, errors.New("invalid_mode")
	}
}

func (a *DesktopApp) setNetworkMode(ctx context.Context, mode string, authorize bool) (map[string]any, error) {
	if mode != "explicit" && mode != "system" && mode != "tun" {
		return nil, errors.New("invalid_network_mode")
	}
	before := a.snapshotState().Network.Mode
	wasRunning := boolVal(a.core.Status(ctx)["running"])
	if mode != "explicit" && a.network.Status(ctx)["helper"] == "needs-install" {
		if _, err := a.network.Install(ctx, authorize); err != nil {
			return nil, err
		}
	}
	if err := a.core.Stop(ctx); err != nil {
		return nil, err
	}
	if before != mode {
		if _, err := a.network.Detach(ctx, true); err != nil {
			return nil, err
		}
	}
	a.stateMu.Lock()
	a.state.Network.Mode = mode
	_ = a.saveStateLocked()
	a.stateMu.Unlock()
	if wasRunning {
		if _, err := a.core.Start(ctx, authorize); err != nil {
			a.stateMu.Lock()
			a.state.Network.Mode = before
			_ = a.saveStateLocked()
			a.stateMu.Unlock()
			if before == "explicit" {
				_, _ = a.core.Start(ctx, false)
			} else {
				a.stateMu.Lock()
				a.state.Enabled = false
				a.state.Mode = "direct"
				a.state.Scheduler.Enabled = false
				a.state.Scheduler.Running = false
				_ = a.saveStateLocked()
				a.stateMu.Unlock()
			}
			return nil, err
		}
	}
	return map[string]any{"networkMode": mode, "running": boolVal(a.core.Status(ctx)["running"])}, nil
}

func (a *DesktopApp) compileAction(ctx context.Context) (map[string]any, error) {
	p, _, err := a.loadOrDiscoverPolicy(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.applyCompiledPolicy(ctx, p, false); err != nil {
		return nil, err
	}
	return map[string]any{"compiled": true, "revision": revisionOf(p)}, nil
}

func (a *DesktopApp) applyCompiledPolicy(ctx context.Context, p policy.PolicyDocumentV3, hotReload bool) error {
	if a.base == nil {
		return errors.New("builtin_policy_missing")
	}
	if err := VerifyInstalledBuiltin(a.opts.BuiltinRoot, a.opts.StateDir); err != nil {
		if a.opts.BuiltinRoot != "" {
			return err
		}
	}
	st := a.snapshotState()
	sources, err := LoadSourcesFromDisk(a.opts.StateDir, p, st.Subscriptions)
	if err != nil {
		return err
	}
	var existingSlots []compiler.ProbeSlot
	if a.manifest != nil {
		existingSlots = a.manifest.Slots
	}
	budget := runtimeprofile.Desktop()
	compiled, err := compiler.Compile(compiler.CompileOptions{
		ExistingSlots:            existingSlots,
		Policy:                   p,
		Base:                     *a.base,
		BuiltinProbes:            a.probes,
		Sources:                  sources,
		OutputDir:                a.core.RuntimeDir,
		MixedPort:                st.Ports.Mixed,
		MaxProbeSlots:            budget.MaxProbeSlots,
		PruneUnusedRuleProviders: budget.PruneUnusedRuleProviders,
		ControllerAddr:           fmt.Sprintf("127.0.0.1:%d", st.Ports.Controller),
		ControllerSecret:         st.ControllerSecret,
	})
	if err != nil {
		a.configErr = err.Error()
		return err
	}
	if a.directCDN != nil {
		_ = a.directCDN.ReconcilePolicy(p)
		a.directCDN.ApplyConfigOverlay(compiled.Config, p, true)
	}
	if a.panelState != nil && a.panel.PanelRoot != "" {
		uiDst := filepath.Join(a.core.RuntimeDir, "ui")
		if copyErr := CopyPanelTree(a.panel.PanelRoot, uiDst); copyErr == nil {
			compiled.Config["external-ui"] = uiDst
		}
	}
	// Make rule-provider paths absolute inside backend/run/rulesets so both explicit & TUN sessions resolve cleanly.
	if rpMap, ok := compiled.Config["rule-providers"].(map[string]any); ok {
		for k, v := range rpMap {
			if m, ok := v.(map[string]any); ok {
				if rel, ok := m["path"].(string); ok && strings.HasPrefix(rel, "./") {
					m["path"] = filepath.Join(a.core.RuntimeDir, strings.TrimPrefix(rel, "./"))
				}
				rpMap[k] = m
			}
		}
	}
	uiDir, _ := compiled.Config["external-ui"].(string)
	projected, err := ProjectProfile(compiled.Config, DesktopState{Profile: "file:OPL-NetFleet.json", Ports: st.Ports, ControllerSecret: st.ControllerSecret}, a.core.RuntimeDir, st.Network.Mode, uiDir)
	if err != nil {
		a.configErr = err.Error()
		return err
	}
	if _, verr := a.core.Validate(ctx, compiled.Config, st.Network.Mode); verr != nil {
		a.configErr = verr.Error()
		return verr
	}

	rawJSON, err := marshalNoEscapeJSON(projected)
	if err != nil {
		return err
	}
	outProfile := filepath.Join(a.opts.StateDir, "backend", "profiles", "OPL-NetFleet.json")
	if err := atomicWriteBytes(outProfile, rawJSON, 0o600); err != nil {
		return err
	}
	man := compiled.Manifest
	a.manifest = &man
	a.apiSrv.SetManifest(a.manifest)
	a.configErr = ""

	if hotReload && boolVal(a.core.Status(ctx)["running"]) && st.Mode == "netfleet" {
		cfgFile := filepath.Join(a.core.RuntimeDir, "config.yaml")
		nextCompiled := compiler.Compiled{Config: projected, YAML: rawJSON, Manifest: man}
		if err := a.rec.HotReload(ctx, cfgFile, nextCompiled, cfgFile, a.opts.CorePath, nil); err != nil {
			return err
		}
		if len(a.manifest.Slots) > 0 {
			mclient := &reconciler.MihomoClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller), Secret: st.ControllerSecret}
			slotURLs := make([]string, len(a.manifest.Slots))
			for i, sl := range a.manifest.Slots {
				slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
			}
			a.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
		}
		_ = a.runSelectionLocked(ctx)
	}
	return nil
}

func (a *DesktopApp) runSelectionLocked(ctx context.Context) error {
	return a.runSelectionTargetLocked(ctx, "")
}

func (a *DesktopApp) runSelectionTargetLocked(ctx context.Context, targetEgressID string) error {
	p, _, err := policy.NewStore(a.policyPath).Read()
	if err != nil || a.manifest == nil {
		return err
	}
	if a.slotPool == nil && len(a.manifest.Slots) > 0 {
		st := a.snapshotState()
		if st.Ports.Controller > 0 {
			mclient := &reconciler.MihomoClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller), Secret: st.ControllerSecret}
			a.rec.SetClient(mclient)
			a.apiSrv.SetMihomoClient(mclient)
			slotURLs := make([]string, len(a.manifest.Slots))
			for i, sl := range a.manifest.Slots {
				slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
			}
			a.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
		}
	}
	latURL := extractString(p.Checks, "latency", "url", "https://www.gstatic.com/generate_204")
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.1.0"}
	if a.probes != nil {
		probes = *a.probes
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	quota := map[string]string{}
	remainingBytes := map[string]int64{}
	subBySection := map[string]subscriptions.Source{}
	if a.subs != nil {
		for _, s := range a.subs.List() {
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
	selErr := a.rec.RunSelectionRound(ctx, reconciler.RoundOptions{
		Policy:               p,
		Manifest:             *a.manifest,
		Probes:               probes,
		Health:               a.health,
		SlotPool:             a.slotPool,
		LatencyURL:           latURL,
		TargetEgressID:       targetEgressID,
		QuotaByProv:          quota,
		RemainingBytesByProv: remainingBytes,
		MaxQualificationCacheEntries: runtimeprofile.Desktop().QualificationCacheMaxEntries,
		Debounce:                     prober.DefaultDebouncePolicy(),
		BandwidthProbeURL:            prober.DefaultBandwidthProbeURL,
		BandwidthObserver:    a.ledger.ObservePeakBandwidth,
	})
	if selErr == nil {
		if targetEgressID == "" {
			api.RecordRoundEvidenceWithQuota(a.health, a.ledger, a.manifest, a.rec.Snapshot().Routes, quota, time.Now())
			_ = a.ledger.Flush(false)
		} else {
			api.RecordTimelineTickWithQuota(a.health, a.manifest, quota, time.Now())
		}
	}
	return selErr
}

func (a *DesktopApp) selectAutoAction(ctx context.Context, egressID string) (map[string]any, error) {
	if egressID == "" {
		egressID = "overseas"
	}
	store := policy.NewStore(a.policyPath)
	p, rev, err := store.Read()
	if err != nil {
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		return nil, errors.New("unknown egress")
	}
	eg.Mode = "automatic"
	eg.ManualRegion = ""
	p.Egresses[egressID] = eg
	nextRev, err := store.Write(p, rev)
	if err != nil {
		return nil, err
	}
	if a.manifest != nil && boolVal(a.core.Status(ctx)["running"]) {
		_ = a.runSelectionTargetLocked(ctx, egressID)
	}
	a.apiSrv.SetPolicyState(p, nextRev)
	a.apiSrv.EmitEvent("egress.auto", egressID+" 切换为自动选优", nil)
	return map[string]any{"egress": egressID, "mode": "automatic"}, nil
}

func (a *DesktopApp) selectRegionAction(ctx context.Context, egressID, region string, reconnect bool) (map[string]any, error) {
	if egressID == "" {
		egressID = "overseas"
	}
	if region == "" {
		return nil, errors.New("region_required")
	}
	return a.handleSelectWithStore(ctx, egressID, region, reconnect)
}

func (a *DesktopApp) handleSelect(ctx context.Context, egressID, region string, reconnect bool) error {
	if a.manifest != nil && boolVal(a.core.Status(ctx)["running"]) {
		if err := a.runSelectionTargetLocked(ctx, egressID); err != nil {
			return err
		}
		if reconnect {
			st := a.snapshotState()
			mclient := &reconciler.MihomoClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller), Secret: st.ControllerSecret}
			for _, ru := range a.manifest.RouteUnits {
				if ru.EgressID == egressID {
					_, _ = mclient.CloseGroupConnections(ctx, []string{ru.Group})
				}
			}
		}
	}
	return nil
}

func (a *DesktopApp) handleSelectWithStore(ctx context.Context, egressID, region string, reconnect bool) (map[string]any, error) {
	store := policy.NewStore(a.policyPath)
	p, rev, err := store.Read()
	if err != nil {
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		return nil, errors.New("unknown egress")
	}
	if _, rok := p.Regions[region]; !rok {
		return nil, errors.New("unknown region")
	}
	if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(region, true) {
		return nil, errors.New("region not permitted by egress scope")
	}
	eg.Mode = "manual"
	eg.ManualRegion = region
	p.Egresses[egressID] = eg
	nextRev, err := store.Write(p, rev)
	if err != nil {
		return nil, err
	}
	err = a.handleSelect(ctx, egressID, region, reconnect)
	a.apiSrv.SetPolicyState(p, nextRev)
	if err != nil {
		return nil, err
	}
	a.apiSrv.EmitEvent("egress.selected", fmt.Sprintf("%s 手动锁定地区 %s", egressID, region), map[string]any{"egress": egressID, "region": region})
	return map[string]any{"egress": egressID, "region": region, "reconnect": reconnect}, nil
}

func (a *DesktopApp) serviceProbeAction(ctx context.Context, service string) (map[string]any, error) {
	return a.apiSrv.ExecuteProbes(ctx, service, nil), nil
}

func (a *DesktopApp) refreshAction(ctx context.Context) (map[string]any, error) {
	st := a.snapshotState()
	reloaded := false
	for id, rec := range st.Subscriptions {
		if !rec.Enabled || rec.URL == "" {
			continue
		}
		if _, err := a.downloadAndCacheSubscription(ctx, id, rec); err == nil {
			reloaded = true
		}
	}
	p, _, err := policy.NewStore(a.policyPath).Read()
	if err == nil && boolVal(a.core.Status(ctx)["running"]) && st.Mode == "netfleet" {
		if err := a.applyCompiledPolicy(ctx, p, true); err != nil {
			return nil, err
		}
	}
	msg := "订阅检查完成，当前配置保持可用。"
	if reloaded {
		msg = "订阅已更新，运行配置已重载并验证。"
	}
	return map[string]any{"result": map[string]any{"ok": true, "reloaded": reloaded}, "message": msg}, nil
}

func (a *DesktopApp) prepareSubscription(ctx context.Context, input map[string]any) (map[string]any, error) {
	id := stringVal(input["id"])
	if id == "" {
		id = "airport_" + randomHexString(6)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`).MatchString(id) {
		return nil, errors.New("invalid_subscription_id")
	}
	subMap, _ := input["subscription"].(map[string]any)
	a.stateMu.RLock()
	oldRec := a.state.Subscriptions[id]
	allSubs := a.state.Subscriptions
	a.stateMu.RUnlock()

	rec := oldRec
	if !rec.Enabled {
		rec.Enabled = true
	}
	if subMap != nil {
		if v := stringVal(subMap["name"]); v != "" {
			rec.Name = v
		}
		if v := stringVal(subMap["url"]); v != "" {
			rec.URL = v
		}
		if v := stringVal(subMap["info_url"]); v != "" {
			rec.InfoURL = v
		}
		if v := stringVal(subMap["user_agent"]); v != "" {
			rec.UserAgent = v
		}
		if en, ok := subMap["enabled"].(bool); ok {
			rec.Enabled = en
		}
	}
	if rec.Name == "" {
		rec.Name = id
	}
	if rec.URL == "" {
		return nil, errors.New("subscription_url_required")
	}
	if rec.InfoURL != "" && rec.InfoURL == rec.URL {
		return nil, errors.New("subscription_info_url_conflict")
	}
	for k, existing := range allSubs {
		if k != id && existing.URL == rec.URL {
			return nil, errors.New("subscription_already_exists")
		}
	}
	first := !a.snapshotState().Configured
	parsed, err := a.downloadAndCacheSubscription(ctx, id, rec)
	if err != nil {
		return nil, err
	}
	origPath := filepath.Join(a.opts.StateDir, "backend", "profiles", "Original.json")
	if first {
		proxies := make([]any, 0, len(parsed.Nodes))
		names := make([]string, 0, len(parsed.Nodes))
		for _, n := range parsed.Nodes {
			proxies = append(proxies, n.Raw)
			names = append(names, n.Name)
		}
		orig := map[string]any{
			"proxies":      proxies,
			"proxy-groups": []any{map[string]any{"name": "Proxy", "type": "select", "proxies": names}},
			"rules":        []any{"MATCH,Proxy"},
		}
		b, _ := marshalNoEscapeJSON(orig)
		if err := atomicWriteBytes(origPath, b, 0o600); err != nil {
			return nil, err
		}
	}

	p, recognized, derr := a.discoverAndSavePolicy(ctx)
	if derr != nil {
		return map[string]any{
			"id": id, "saved": true, "ready": false,
			"message": "订阅已保存并校验，但无法自动识别地区或主入口。请在配置中补充地区映射或导入完整配置。",
		}, nil
	}
	a.apiSrv.SetPolicyState(p, revisionOf(p))
	if err := a.applyCompiledPolicy(ctx, p, false); err != nil {
		return map[string]any{
			"id": id, "saved": true, "ready": false,
			"message": "订阅已保存，业务配置尚未编译成功。请在配置中检查并重新编译，代理仍未启动。",
		}, nil
	}
	return map[string]any{
		"id": id, "saved": true, "ready": recognized,
		"message": fmt.Sprintf("已更新 %d 条节点记录并编译。可在概览启动代理；本机流量接入未改变。", len(parsed.Nodes)),
	}, nil
}

func (a *DesktopApp) downloadAndCacheSubscription(ctx context.Context, id string, rec SubscriptionRecord) (compiler.Subscription, error) {
	cli := a.opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 45 * time.Second}
	}
	ua := rec.UserAgent
	if ua == "" {
		ua = "clash.meta"
	}
	rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, rec.URL, nil)
	if err != nil {
		return compiler.Subscription{}, errors.New("subscription_download_failed")
	}
	req.Header.Set("User-Agent", ua)
	resp, err := cli.Do(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp != nil {
			resp.Body.Close()
		}
		return compiler.Subscription{}, errors.New("subscription_download_failed")
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024+1))
	resp.Body.Close()
	if rerr != nil {
		return compiler.Subscription{}, errors.New("subscription_download_failed")
	}
	if len(body) > 8*1024*1024 {
		return compiler.Subscription{}, errors.New("subscription_too_large")
	}
	sub, err := compiler.ParseSubscription(body, id, id)
	if err != nil {
		return compiler.Subscription{}, errors.New("profile_yaml_invalid")
	}
	if len(sub.Nodes) == 0 {
		return compiler.Subscription{}, errors.New("subscription_has_no_nodes")
	}
	if err := a.validateSubscriptionNodes(ctx, sub.Nodes); err != nil {
		return compiler.Subscription{}, err
	}
	userinfo := resp.Header.Get("subscription-userinfo")
	if rec.InfoURL != "" {
		ireq, _ := http.NewRequestWithContext(rctx, http.MethodGet, rec.InfoURL, nil)
		ireq.Header.Set("User-Agent", ua)
		if iresp, ierr := cli.Do(ireq); ierr == nil {
			if iresp.StatusCode >= 200 && iresp.StatusCode < 300 {
				if hdr := iresp.Header.Get("subscription-userinfo"); hdr != "" {
					userinfo = hdr
				}
			}
			iresp.Body.Close()
		}
	}

	rawNodes := make([]any, 0, len(sub.Nodes))
	for _, n := range sub.Nodes {
		rawNodes = append(rawNodes, n.Raw)
	}
	cachedObj := map[string]any{"proxies": rawNodes}
	if len(sub.ProxyDNS) > 0 || len(sub.ProxyDNSPolicy) > 0 || len(sub.NormalDNSPolicy) > 0 {
		dnsMap := map[string]any{}
		if len(sub.ProxyDNS) > 0 {
			dnsMap["proxy-server-nameserver"] = sub.ProxyDNS
		}
		if len(sub.ProxyDNSPolicy) > 0 {
			dnsMap["proxy-server-nameserver-policy"] = sub.ProxyDNSPolicy
		}
		if len(sub.NormalDNSPolicy) > 0 {
			dnsMap["nameserver-policy"] = sub.NormalDNSPolicy
		}
		cachedObj["dns"] = dnsMap
	}
	cacheBytes, err := marshalNoEscapeJSON(cachedObj)
	if err != nil {
		return compiler.Subscription{}, err
	}
	cachePath := filepath.Join(a.opts.StateDir, "backend", "subscriptions", id+".yaml")
	if err := atomicWriteBytes(cachePath, cacheBytes, 0o600); err != nil {
		return compiler.Subscription{}, err
	}

	rec.Userinfo = userinfo
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	rec.NodeCount = len(sub.Nodes)
	a.stateMu.Lock()
	a.state.Subscriptions[id] = rec
	a.state.Configured = true
	_ = a.saveStateLocked()
	a.stateMu.Unlock()
	a.syncSubsManagerLocked()
	return sub, nil
}

func (a *DesktopApp) validateSubscriptionNodes(ctx context.Context, nodes []compiler.ProxyNode) error {
	if a.opts.DisableCore {
		return nil
	}
	proxies := make([]any, 0, len(nodes))
	for _, n := range nodes {
		proxies = append(proxies, n.Raw)
	}
	_, err := a.core.Validate(ctx, map[string]any{"proxies": proxies, "rules": []string{"MATCH,DIRECT"}}, "explicit")
	return err
}

func (a *DesktopApp) discoverAndSavePolicy(ctx context.Context) (policy.PolicyDocumentV3, bool, error) {
	st := a.snapshotState()
	var existing *policy.PolicyDocumentV3
	if cur, _, err := policy.NewStore(a.policyPath).Read(); err == nil {
		existing = &cur
	}
	doc, recognized, err := DiscoverPolicy(a.opts.StateDir, st.Subscriptions, existing, a.probes)
	if err != nil {
		return policy.PolicyDocumentV3{}, false, err
	}
	var services []policy.Service
	if a.base != nil {
		services = a.base.Services
	}
	if err := doc.ValidateWithServices(services); err != nil {
		return policy.PolicyDocumentV3{}, false, err
	}
	if err := policy.AtomicWriteJSON(a.policyPath, doc); err != nil {
		return policy.PolicyDocumentV3{}, false, err
	}
	return doc, recognized, nil
}

func (a *DesktopApp) loadOrDiscoverPolicy(ctx context.Context) (policy.PolicyDocumentV3, bool, error) {
	p, _, err := policy.NewStore(a.policyPath).Read()
	if err == nil {
		return p, true, nil
	}
	return a.discoverAndSavePolicy(ctx)
}

func (a *DesktopApp) replaceSubscriptions(ctx context.Context, raw any) (map[string]any, error) {
	if boolVal(a.core.Status(ctx)["running"]) {
		return nil, errors.New("stop_proxy_before_subscription_change")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.New("invalid_subscriptions")
	}
	var incoming map[string]SubscriptionRecord
	if err := json.Unmarshal(b, &incoming); err != nil {
		return nil, errors.New("invalid_subscriptions")
	}
	enabledCount := 0
	for id, rec := range incoming {
		if !regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`).MatchString(id) {
			return nil, errors.New("invalid_subscription_id")
		}
		if rec.Enabled {
			enabledCount++
		}
	}
	if enabledCount == 0 {
		return nil, errors.New("last_provider_required")
	}
	a.stateMu.Lock()
	for id := range a.state.Subscriptions {
		if _, ok := incoming[id]; !ok {
			_ = os.Remove(filepath.Join(a.opts.StateDir, "backend", "subscriptions", id+".yaml"))
		}
	}
	for id, rec := range incoming {
		if prev, ok := a.state.Subscriptions[id]; ok {
			if rec.Userinfo == "" {
				rec.Userinfo = prev.Userinfo
			}
			if rec.UpdatedAt == "" {
				rec.UpdatedAt = prev.UpdatedAt
			}
			if rec.NodeCount == 0 {
				rec.NodeCount = prev.NodeCount
			}
			if rec.Quota == nil {
				rec.Quota = prev.Quota
			}
		}
		incoming[id] = rec
	}
	a.state.Subscriptions = incoming
	_ = a.saveStateLocked()
	a.stateMu.Unlock()
	a.syncSubsManagerLocked()

	p, _, err := a.discoverAndSavePolicy(ctx)
	if err != nil {
		return map[string]any{"saved": true, "ready": false, "message": "来源变更已保存，请检查配置并重新编译。代理仍未启动。"}, nil
	}
	a.apiSrv.SetPolicyState(p, revisionOf(p))
	if err := a.applyCompiledPolicy(ctx, p, false); err != nil {
		return map[string]any{"saved": true, "ready": false, "message": "来源变更已保存，请检查配置并重新编译。代理仍未启动。"}, nil
	}
	return map[string]any{"saved": true, "message": "订阅来源已保存，业务配置已同步。"}, nil
}

func (a *DesktopApp) useBuiltinPolicy(ctx context.Context) (map[string]any, error) {
	if boolVal(a.core.Status(ctx)["running"]) {
		return nil, errors.New("stop_proxy_before_policy_change")
	}
	p, _, err := a.discoverAndSavePolicy(ctx)
	if err != nil {
		return nil, err
	}
	a.apiSrv.SetPolicyState(p, revisionOf(p))
	if err := a.applyCompiledPolicy(ctx, p, false); err != nil {
		return nil, err
	}
	return map[string]any{"saved": true, "ready": true, "message": "已使用 NetFleet 内置策略：三大分组与独立特殊规则出口已就绪。订阅和本机流量接入已保留。"}, nil
}

func (a *DesktopApp) configureAction(ctx context.Context, input map[string]any, caches map[string]any) (map[string]any, error) {
	if boolVal(a.core.Status(ctx)["running"]) {
		return nil, errors.New("stop_proxy_before_import")
	}
	rawProfile := input["profile"]
	var profMap map[string]any
	switch v := rawProfile.(type) {
	case string:
		p, err := ParseProfile(v)
		if err != nil {
			return nil, err
		}
		profMap = p
	case map[string]any:
		profMap = v
	default:
		return nil, errors.New("profile_object_required")
	}
	if _, err := a.core.Validate(ctx, profMap, "explicit"); err != nil {
		return nil, err
	}
	b, _ := marshalNoEscapeJSON(profMap)
	if err := atomicWriteBytes(filepath.Join(a.opts.StateDir, "backend", "profiles", "Original.json"), b, 0o600); err != nil {
		return nil, err
	}
	if rawPol, ok := input["policy"]; ok && rawPol != nil {
		if _, err := a.saveRawPolicy(rawPol); err != nil {
			return nil, err
		}
	}
	a.stateMu.Lock()
	if rawSubs, ok := input["subscriptions"].(map[string]any); ok {
		sb, _ := json.Marshal(rawSubs)
		var subs map[string]SubscriptionRecord
		if json.Unmarshal(sb, &subs) == nil {
			a.state.Subscriptions = subs
		}
	} else if proxies, ok := profMap["proxies"].([]any); ok && len(proxies) > 0 && len(caches) == 0 {
		cb, _ := marshalNoEscapeJSON(map[string]any{"proxies": proxies})
		_ = atomicWriteBytes(filepath.Join(a.opts.StateDir, "backend", "subscriptions", "imported.yaml"), cb, 0o600)
		a.state.Subscriptions["imported"] = SubscriptionRecord{Name: "导入的节点", Imported: true, Enabled: true, NodeCount: len(proxies)}
	}
	for id, val := range caches {
		cb, _ := marshalNoEscapeJSON(val)
		_ = atomicWriteBytes(filepath.Join(a.opts.StateDir, "backend", "subscriptions", id+".yaml"), cb, 0o600)
	}
	a.state.Profile = "file:Original.json"
	a.state.Enabled = false
	a.state.Configured = true
	a.state.Mode = "direct"
	a.state.Scheduler.Enabled = false
	a.state.Scheduler.Running = false
	_ = a.saveStateLocked()
	a.stateMu.Unlock()
	a.syncSubsManagerLocked()
	return map[string]any{"configured": true, "policyRequired": input["policy"] == nil}, nil
}

func (a *DesktopApp) saveRawPolicy(raw any) (map[string]any, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.New("invalid_policy")
	}
	var p policy.PolicyDocumentV3
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, errors.New("invalid_policy")
	}
	var services []policy.Service
	if a.base != nil {
		services = a.base.Services
	}
	if err := p.ValidateWithServices(services); err != nil {
		return nil, errors.New("invalid_policy")
	}
	if err := policy.AtomicWriteJSON(a.policyPath, p); err != nil {
		return nil, err
	}
	a.apiSrv.SetPolicyState(p, revisionOf(p))
	return map[string]any{"saved": true}, nil
}

func (a *DesktopApp) configMutationAction(ctx context.Context, rawReq any, hotApply bool) (map[string]any, error) {
	if rawReq == nil {
		return nil, errors.New("config_request_unreadable")
	}
	b, err := json.Marshal(rawReq)
	if err != nil {
		return nil, errors.New("config_request_unreadable")
	}
	next, nextRev, err := a.apiSrv.MergeConfigMutation(b)
	if err != nil {
		return nil, err
	}
	if err := policy.AtomicWriteJSON(a.policyPath, next); err != nil {
		return nil, err
	}
	a.apiSrv.SetPolicyState(next, nextRev)
	active := false
	if hotApply {
		if err := a.applyCompiledPolicy(ctx, next, true); err != nil {
			return nil, err
		}
		active = a.snapshotState().Mode == "netfleet" && boolVal(a.core.Status(ctx)["running"])
	}
	a.apiSrv.EmitEvent("config.updated", "业务配置已更新", map[string]any{"hot_reload": hotApply, "revision": nextRev})
	return map[string]any{
		"saved":  true,
		"config": a.apiSrv.BuildDeviceConfigSnapshot(api.ProjectionOptions{BackendID: "native-mihomo", BackendName: "Mihomo 核心", Active: &active}),
	}, nil
}

func (a *DesktopApp) serviceCardSetAction(ctx context.Context, paramID string, rawReq any) (map[string]any, error) {
	var body struct {
		ID string `json:"id,omitempty"`
		policy.ServiceCardMutation
	}
	if rawReq != nil {
		b, err := json.Marshal(rawReq)
		if err != nil || json.Unmarshal(b, &body) != nil {
			return nil, errors.New("service_card_request_unreadable")
		}
	}
	id := strings.TrimSpace(paramID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	store := policy.NewStore(a.policyPath)
	cur, curRev, err := store.Read()
	if err != nil {
		return nil, errors.New("policy_unreadable")
	}
	if body.Revision != "" && curRev != "" && body.Revision != curRev {
		return nil, errors.New("config_revision_conflict")
	}
	var baseServices []policy.Service
	if a.base != nil {
		baseServices = a.base.Services
	}
	next, targetEg, err := policy.ApplyServiceCardMutation(cur, baseServices, id, body.ServiceCardMutation, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	rev, err := store.Write(next, "")
	if err != nil {
		return nil, err
	}
	if err := a.applyCompiledPolicy(ctx, next, true); err != nil {
		_, _ = store.Write(cur, "")
		return nil, err
	}
	a.apiSrv.SetPolicyState(next, rev)
	st := a.snapshotState()
	active := st.Mode == "netfleet" && boolVal(a.core.Status(ctx)["running"])
	reconnect := body.Reconnect == nil || *body.Reconnect
	if active && reconnect && st.Ports.Controller > 0 {
		mclient := &reconciler.MihomoClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller), Secret: st.ControllerSecret}
		api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, id)
	}
	a.apiSrv.EmitEvent("service_card.updated", fmt.Sprintf("业务卡片 %s 已更新", id), map[string]any{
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
		"status":     a.apiSrv.BuildStatusSnapshot(api.ProjectionOptions{BackendID: "native-mihomo", BackendName: "Mihomo 核心", OperatingMode: st.Mode, Active: &active}),
		"config":     a.apiSrv.BuildDeviceConfigSnapshot(api.ProjectionOptions{BackendID: "native-mihomo", BackendName: "Mihomo 核心", Active: &active}),
	}, nil
}

func (a *DesktopApp) expireTemporaryCardsLocked(ctx context.Context) {
	store := policy.NewStore(a.policyPath)
	cur, _, err := store.Read()
	if err != nil {
		return
	}
	var baseServices []policy.Service
	if a.base != nil {
		baseServices = a.base.Services
	}
	next, expiredIDs, changed := policy.ExpireTemporaryOverrides(cur, baseServices, time.Now().Unix())
	if !changed {
		return
	}
	rev, err := store.Write(next, "")
	if err != nil {
		return
	}
	if err := a.applyCompiledPolicy(ctx, next, true); err != nil {
		_, _ = store.Write(cur, "")
		return
	}
	a.apiSrv.SetPolicyState(next, rev)
	st := a.snapshotState()
	if st.Mode == "netfleet" && boolVal(a.core.Status(ctx)["running"]) && st.Ports.Controller > 0 {
		mclient := &reconciler.MihomoClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", st.Ports.Controller), Secret: st.ControllerSecret}
		for _, sid := range expiredIDs {
			api.EvictServiceCardConnections(ctx, mclient, cur, next, baseServices, sid)
		}
	}
	for _, sid := range expiredIDs {
		a.apiSrv.EmitEvent("service_card.expired", sid+" 临时规则到期已自动归位", map[string]any{"service_id": sid})
	}
}

func (a *DesktopApp) backupExport() (map[string]any, error) {
	origBytes, err := os.ReadFile(filepath.Join(a.opts.StateDir, "backend", "profiles", "Original.json"))
	if err != nil {
		return nil, errors.New("policy_unreadable")
	}
	var orig any
	_ = json.Unmarshal(origBytes, &orig)
	var pol any
	if pb, perr := os.ReadFile(a.policyPath); perr == nil {
		_ = json.Unmarshal(pb, &pol)
	}
	st := a.snapshotState()
	caches := map[string]any{}
	for id := range st.Subscriptions {
		if cb, err := os.ReadFile(filepath.Join(a.opts.StateDir, "backend", "subscriptions", id+".yaml")); err == nil {
			if obj, perr := ParseProfile(string(cb)); perr == nil {
				caches[id] = obj
			}
		}
	}
	return map[string]any{
		"schema":        "opl-netfleet-macos-backup.v1",
		"profile":       orig,
		"policy":        pol,
		"subscriptions": st.Subscriptions,
		"caches":        caches,
	}, nil
}

func (a *DesktopApp) backupRestore(ctx context.Context, raw any) (map[string]any, error) {
	if boolVal(a.core.Status(ctx)["running"]) {
		return nil, errors.New("stop_proxy_before_restore")
	}
	bm, ok := raw.(map[string]any)
	if !ok || bm["schema"] != "opl-netfleet-macos-backup.v1" {
		return nil, errors.New("invalid_backup")
	}
	caches, ok := bm["caches"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid_backup")
	}
	for id, val := range caches {
		cm, ok := val.(map[string]any)
		if !regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`).MatchString(id) || !ok {
			return nil, errors.New("invalid_backup_cache")
		}
		proxies, _ := cm["proxies"].([]any)
		if err := a.core.DisableCoreErrCheck(ctx, proxies); err != nil {
			return nil, err
		}
	}
	if _, err := a.configureAction(ctx, bm, caches); err != nil {
		return nil, err
	}
	return map[string]any{"restored": true}, nil
}

func (c *CoreOwner) DisableCoreErrCheck(ctx context.Context, proxies []any) error {
	if len(proxies) == 0 {
		return errors.New("invalid_backup_cache")
	}
	_, err := c.Validate(ctx, map[string]any{"proxies": proxies, "rules": []string{"MATCH,DIRECT"}}, "explicit")
	return err
}

func (a *DesktopApp) dashboardURL(ctx context.Context) (map[string]any, error) {
	rt := a.core.Status(ctx)
	if a.panelState == nil {
		return nil, errors.New("dashboard_assets_missing")
	}
	if !boolVal(rt["running"]) {
		return nil, errors.New("core_not_running")
	}
	if !boolVal(rt["controllerReady"]) {
		return nil, errors.New("controller_unavailable")
	}
	st := a.snapshotState()
	u := fmt.Sprintf("http://127.0.0.1:%d/ui/?hostname=127.0.0.1&host=127.0.0.1&port=%d&secret=%s#/setup",
		st.Ports.Controller, st.Ports.Controller, st.ControllerSecret)
	return map[string]any{"ok": true, "url": u}, nil
}

func (a *DesktopApp) buildDesktopSnapshot(ctx context.Context) map[string]any {
	rt := a.core.Status(ctx)
	ns := a.network.Status(ctx)
	st := a.snapshotState()

	actualMode := "unconfirmed"
	if boolVal(rt["running"]) {
		if st.Profile == "file:OPL-NetFleet.json" {
			actualMode = "netfleet"
		} else {
			actualMode = "mihomo"
		}
	} else if ns["clean"] != false && !boolVal(ns["recoveryRequired"]) {
		actualMode = "direct"
	}

	subsOut := map[string]any{}
	for id, rec := range st.Subscriptions {
		ua := rec.UserAgent
		if ua == "" {
			ua = "clash.meta"
		}
		subsOut[id] = map[string]any{
			"name":          rec.Name,
			"alias":         rec.Alias,
			"enabled":       rec.Enabled,
			"imported":      rec.Imported,
			"hasUrl":        rec.URL != "",
			"hasInfoUrl":    rec.InfoURL != "",
			"quotaResetDay": rec.QuotaResetDay,
			"userAgent":     ua,
			"updatedAt":     nullableStringVal(rec.UpdatedAt),
			"nodeCount":     rec.NodeCount,
		}
	}

	var rawPolicy any
	if pb, err := os.ReadFile(a.policyPath); err == nil {
		_ = json.Unmarshal(pb, &rawPolicy)
	}

	var statusSnap, configSnap any
	cfgErr := a.configErr
	if rawPolicy != nil {
		active := actualMode == "netfleet"
		opts := api.ProjectionOptions{
			BackendID:       "native-mihomo",
			BackendName:     "Mihomo 核心",
			OperatingMode:   actualMode,
			Active:          &active,
			RuleRefresh:     false,
			RecoveryDisplay: "当前原生配置",
		}
		statusSnap = a.apiSrv.BuildStatusSnapshot(opts)
		configSnap = a.apiSrv.BuildDeviceConfigSnapshot(opts)
	}

	var runningCfg map[string]any
	if boolVal(rt["running"]) {
		runningCfg, _ = a.core.Controller(ctx, "/configs")
	}
	var overlay map[string]any
	if st.Network.Mode == "tun" && boolVal(ns["running"]) {
		overlay, _ = ns["overlay"].(map[string]any)
	}
	var srcProfile, projProfile map[string]any
	if ppath, err := a.core.ResolveProfile(st.Profile); err == nil {
		if pb, err := os.ReadFile(ppath); err == nil {
			if pm, err := ParseProfile(string(pb)); err == nil {
				srcProfile = pm
				projProfile, _ = ProjectProfile(pm, st, a.core.RuntimeDir, st.Network.Mode, "")
			}
		}
	}

	mihomoVer := stringVal(rt["version"])
	mihomoSrc := "running"
	if mihomoVer == "" {
		mihomoVer = probeBinaryVersion(a.opts.CorePath, "-v", `v(\d+\.\d+\.\d+)`)
		mihomoSrc = "runtime"
	}
	var buildIdent any
	if a.opts.AppRoot != "" {
		if ib, err := os.ReadFile(filepath.Join(a.opts.AppRoot, "build.json")); err == nil {
			var im map[string]any
			if json.Unmarshal(ib, &im) == nil {
				buildIdent = map[string]any{
					"version":            im["package_version"],
					"release":            im["package_release"],
					"channel":            im["channel"],
					"source_commit":      im["source_commit"],
					"source_tree":        im["source_tree"],
					"working_tree_dirty": boolVal(im["working_tree_dirty"]),
				}
			}
		}
	}

	dashReason := any(nil)
	if a.panelState == nil {
		dashReason = "dashboard_assets_missing"
	} else if !boolVal(rt["running"]) {
		dashReason = "core_not_running"
	} else if !boolVal(rt["controllerReady"]) {
		dashReason = "controller_unavailable"
	}

	var errVal any
	if a.lastError != "" {
		errVal = a.lastError
	}
	var cfgErrVal any
	if cfgErr != "" {
		cfgErrVal = cfgErr
	}

	return map[string]any{
		"runtime": map[string]any{
			"platform":        "macos",
			"running":         rt["running"],
			"configured":      st.Configured,
			"mode":            actualMode,
			"requestedMode":   st.Mode,
			"networkMode":     st.Network.Mode,
			"ports":           st.Ports,
			"controllerReady": rt["controllerReady"],
			"clean":           rt["clean"],
			"pid":             rt["pid"],
			"version":         rt["version"],
			"lastError":       errVal,
		},
		"policy":        rawPolicy,
		"subscriptions": subsOut,
		"status":        statusSnap,
		"events":        a.apiSrv.EventsSnapshotData(),
		"config":        configSnap,
		"configError":   cfgErrVal,
		"network":       ns,
		"core": map[string]any{
			"profile":         st.Profile,
			"mode":            st.Network.Mode,
			"running":         boolVal(rt["running"]),
			"overlay":         overlay != nil,
			"components_sync": a.network.ComponentsSync(),
			"rows":            CoreSettingRows(srcProfile, projProfile, runningCfg, overlay),
			"components": []map[string]any{
				{"id": "netfleetd", "label": "NetFleet 控制面", "version": a.opts.Version, "source": "running"},
				{"id": "mihomo", "label": "Mihomo 核心", "version": nullableStringVal(mihomoVer), "source": mihomoSrc},
			},
			"identity": buildIdent,
		},
		"dashboard": map[string]any{
			"available": dashReason == nil,
			"version": func() any {
				if a.panelState == nil {
					return nil
				}
				return a.panelState.Version
			}(),
			"source": func() any {
				if a.panelState == nil {
					return nil
				}
				return a.panelState.Source
			}(),
			"reason": dashReason,
		},
		"error": errVal,
	}
}

func (a *DesktopApp) loadOrInitState() error {
	b, err := os.ReadFile(a.statePath)
	if os.IsNotExist(err) {
		pMixed, _ := allocFreePort()
		pCtrl, _ := allocFreePort()
		pDNS, _ := allocFreePort()
		a.state = DesktopState{
			Schema:           "opl-netfleet-macos-state.v1",
			Profile:          "file:Original.json",
			Mode:             "direct",
			Subscriptions:    map[string]SubscriptionRecord{},
			ControllerSecret: randomHexString(32),
			Ports:            Ports{Mixed: pMixed, Controller: pCtrl, DNS: pDNS},
		}
		a.state.Network.Mode = "explicit"
		return a.saveStateLocked()
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &a.state); err != nil || a.state.Schema != "opl-netfleet-macos-state.v1" {
		return errors.New("unknown_state_schema")
	}
	if a.state.Subscriptions == nil {
		a.state.Subscriptions = map[string]SubscriptionRecord{}
	}
	if a.state.Network.Mode == "" {
		a.state.Network.Mode = "explicit"
	}
	// Never silently reclaim the machine's network on launch.
	a.state.Enabled = false
	a.state.Mode = "direct"
	a.state.Scheduler.Enabled = false
	a.state.Scheduler.Running = false
	return a.saveStateLocked()
}

func (a *DesktopApp) saveStateLocked() error {
	return policy.AtomicWriteJSON(a.statePath, a.state)
}

func (a *DesktopApp) snapshotState() DesktopState {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.state
}

func (a *DesktopApp) syncSubsManagerLocked() {
	if a.subs == nil {
		return
	}
	st := a.snapshotState()
	for id, rec := range st.Subscriptions {
		_ = a.subs.Upsert(subscriptions.Source{
			ID:        id,
			Section:   id,
			Name:      rec.Name,
			URL:       rec.URL,
			UserAgent: rec.UserAgent,
			InfoURL:   rec.InfoURL,
			Enabled:   rec.Enabled,
			Imported:  rec.Imported,
			NodeCount: rec.NodeCount,
			CachePath: filepath.Join(a.opts.StateDir, "backend", "subscriptions", id+".yaml"),
		})
	}
}

func (a *DesktopApp) redact(msg string) string {
	out := regexp.MustCompile(`https?://[^\s"']+`).ReplaceAllString(msg, "[URL]")
	st := a.snapshotState()
	for _, s := range []string{st.ControllerSecret, a.webToken} {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[redacted]")
		}
	}
	for _, rec := range st.Subscriptions {
		if rec.URL != "" {
			out = strings.ReplaceAll(out, rec.URL, "[redacted]")
		}
	}
	return out
}

func writeJSONResp(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func allocFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func randomHexString(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func nullableStringVal(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func revisionOf(p policy.PolicyDocumentV3) string {
	r, _ := p.Revision()
	return r
}

type corePlatformAdapter struct{ core *CoreOwner }

func (p *corePlatformAdapter) Start(ctx context.Context) error {
	_, err := p.core.Start(ctx, false)
	return err
}
func (p *corePlatformAdapter) Stop(ctx context.Context) error          { return p.core.Stop(ctx) }
func (p *corePlatformAdapter) Ready(ctx context.Context) (bool, error) { return p.core.Ready(ctx) }
func (p *corePlatformAdapter) Recover(ctx context.Context, ref string) error {
	return p.core.Recover(ctx, ref)
}
func (p *corePlatformAdapter) Passthrough(ctx context.Context) (bool, bool, error) {
	return p.core.Passthrough(ctx)
}

func extractString(root map[string]any, section, key, fallback string) string {
	if m, ok := root[section].(map[string]any); ok {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return fallback
}

func probeBinaryVersion(bin, flagArg, pat string) string {
	if bin == "" {
		return ""
	}
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, bin, flagArg).CombinedOutput()
	if err != nil {
		return ""
	}
	m := regexp.MustCompile(pat).FindStringSubmatch(string(out))
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}
