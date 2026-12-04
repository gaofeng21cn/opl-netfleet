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
	"syscall"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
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
}

// Daemon hosts the long-lived OpenWrt control plane on /var/run/opl-netfleet/netfleetd.sock.
type Daemon struct {
	opts       DaemonOptions
	mu         sync.Mutex
	plat       *Platform
	rec        *reconciler.Reconciler
	subs       *subscriptions.Manager
	apiSrv     *api.Server
	base       *policy.BaseBundle
	probes     *prober.ProbePackage
	ruleBundle *rulebundle.Manager
	directCDN  *directcdn.Manager
	health     *prober.HealthTable
	manifest   *compiler.Manifest
	slotPool   *prober.SlotPool
	store      *policy.Store
	pending    bool
	lockFile   *os.File
	httpSrv    *http.Server
	listeners  []net.Listener
	siteSync   *sitesync.Manager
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
		opts.Version = "0.9.51"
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
		opts:       opts,
		plat:       plat,
		rec:        rec,
		subs:       subs,
		base:       basePtr,
		probes:     probesPtr,
		ruleBundle: rbMgr,
		health:     prober.NewHealthTable(),
		store:      policy.NewStore(filepath.Join(opts.StateDir, "policy.json")),
		siteSync:   siteSync,
	}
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
		OnStateChange: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			d.mu.Lock()
			defer d.mu.Unlock()
			if p, _, err := d.store.Read(); err == nil && p.Main.Enabled && d.isRuntimeActive(ctx) {
				_ = d.compileAndReloadLocked(ctx, p, true)
			}
		},
	})
	if len(directCDNRaw) > 0 {
		_ = dcMgr.UpdateConfig(directCDNRaw)
	}
	d.directCDN = dcMgr
	d.plat.DirectCDN = dcMgr
	d.plat.Probes = d.probes

	apiSrv, err := api.NewServer(api.Options{
		StateDir:      opts.StateDir,
		PolicyPath:    filepath.Join(opts.StateDir, "policy.json"),
		BearerToken:   opts.Token,
		Reconciler:    rec,
		Subscriptions: subs,
		BaseBundle:    basePtr,
		Probes:        probesPtr,
		RuleBundle:    rbMgr,
		DirectCDN:     dcMgr,
		Health:        d.health,
		Mihomo:        mclient,
		Version:       opts.Version,
		Mode:          "netfleet",
		Cloud:         siteSync,
		OnPolicyApply: func(ctx context.Context, p policy.PolicyDocumentV3) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.compileAndReloadLocked(ctx, p, true)
		},
		OnSelect: func(ctx context.Context, egressID, region string, reconnect bool) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.onSelectLocked(ctx, egressID, reconnect)
		},
	})
	if err != nil {
		dcMgr.StopAndCleanup()
		rec.Close()
		return nil, err
	}
	d.apiSrv = apiSrv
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
	if d.apiSrv != nil {
		d.apiSrv.SetBaseBundle(d.base)
		d.apiSrv.SetProbes(d.probes)
	}
	if d.directCDN != nil && len(loaded.DirectCDNRaw) > 0 {
		_ = d.directCDN.UpdateConfig(loaded.DirectCDNRaw)
	}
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

func (d *Daemon) Serve(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(d.opts.SocketPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(d.opts.SocketPath)
	ln, err := net.Listen("unix", d.opts.SocketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(d.opts.SocketPath, 0o600); err != nil {
		ln.Close()
		return err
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

func (d *Daemon) reconcileStartupActive(ctx context.Context) {
	if d.rec.Snapshot().Active {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.manifest == nil || d.rec.Snapshot().Active || !d.isRuntimeActive(ctx) {
		return
	}
	d.ensureRuntimeClientsLocked(ctx)
	if p, _, err := d.store.Read(); err == nil && p.Main.Enabled {
		_ = d.rec.HydrateFromLive(ctx, p, *d.manifest)
	}
}

func (d *Daemon) automationLoop(ctx context.Context) {
	pollTick := time.NewTicker(15 * time.Second)
	defer pollTick.Stop()
	lastSelect := time.Time{}
	lastRefresh := time.Time{}
	lastBundleFeedCheck := time.Time{}
	startup := true
	for {
		d.reconcileStartupActive(ctx)
		d.mu.Lock()
		d.expireTemporaryCardsLocked(ctx)
		p, _, err := d.store.Read()
		if err == nil && p.Main.Enabled && p.Automation.Enabled && d.manifest != nil && d.rec.Snapshot().Active {
			selEvery := time.Duration(maxInt(p.Automation.SelectionIntervalSeconds, 300)) * time.Second
			if lastSelect.IsZero() || time.Since(lastSelect) >= selEvery {
				_ = d.runSelectionLocked(ctx)
				lastSelect = time.Now()
			}
			if !startup && p.Automation.SubscriptionRefreshEnabled {
				refEvery := time.Duration(maxInt(p.Automation.SubscriptionRefreshIntervalSeconds, 1800)) * time.Second
				if lastRefresh.IsZero() || time.Since(lastRefresh) >= refEvery {
					if _, err := d.refreshSubscriptionsLocked(ctx, ""); err != nil {
						fmt.Fprintf(os.Stderr, "netfleetd: subscription refresh failed: %v\n", err)
					}
					lastRefresh = time.Now()
				}
			}
		}
		d.mu.Unlock()
		if !startup {
			if d.ruleBundle != nil && (d.siteSync == nil || !d.siteSync.Status(ctx).Connected) {
				if lastBundleFeedCheck.IsZero() || time.Since(lastBundleFeedCheck) >= 12*time.Hour {
					lastBundleFeedCheck = time.Now()
					if feed := d.readReleaseFeed(); feed.URL != "" {
						if changed, loaded, ferr := d.ruleBundle.SyncFromReleaseFeed(ctx, feed.URL, feed.AllowInsecure); ferr == nil && changed {
							d.mu.Lock()
							d.applyLoadedBundleLocked(loaded)
							if curPol, _, rerr := d.store.Read(); rerr == nil && d.isRuntimeActive(ctx) {
								_ = d.compileAndReloadLocked(ctx, curPol, true)
							}
							d.mu.Unlock()
						}
					}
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
		return map[string]any{
			"valid":    true,
			"revision": rev,
			"changes":  api.DiffPolicies(cur, next, d.base),
		}, nil
	case "config_save":
		d.mu.Lock()
		defer d.mu.Unlock()
		reqRaw := extractRPCRequest(params, rawParams)
		next, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		if _, err := d.store.Write(next, ""); err != nil {
			return nil, err
		}
		d.apiSrv.SetPolicyState(next, rev)
		d.pending = true
		return map[string]any{"saved": true, "revision": rev, "config": d.configPayload(ctx)}, nil
	case "config_apply":
		d.mu.Lock()
		defer d.mu.Unlock()
		reqRaw := extractRPCRequest(params, rawParams)
		next, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		if _, err := d.store.Write(next, ""); err != nil {
			return nil, err
		}
		d.apiSrv.SetPolicyState(next, rev)
		if err := d.compileAndReloadLocked(ctx, next, d.isRuntimeActive(ctx)); err != nil {
			return nil, err
		}
		d.pending = false
		return map[string]any{"applied": true, "revision": rev, "config": d.configPayload(ctx)}, nil
	case "service_card_set":
		id, _ := params["id"].(string)
		reqRaw := extractRPCRequest(params, rawParams)
		return d.serviceCardSetAction(ctx, id, reqRaw)
	case "compile":
		d.mu.Lock()
		defer d.mu.Unlock()
		p, _, err := d.store.Read()
		if err != nil {
			return nil, err
		}
		if err := d.compileAndReloadLocked(ctx, p, false); err != nil {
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
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.refreshSubscriptionsLocked(ctx, "")
	case "subscriptions_get":
		return d.subscriptionsGet(ctx), nil
	case "subscriptions_set":
		return d.subscriptionsSet(ctx, extractRPCRequest(params, rawParams))
	case "subscriptions_refresh":
		id, _ := params["id"].(string)
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.refreshSubscriptionsLocked(ctx, id)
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
	if d.base != nil {
		baseServices = d.base.Services
	}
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
	if d.base == nil {
		return errors.New("base_bundle_missing")
	}
	profilePath := d.plat.CompiledProfilePath()
	manifestPath := filepath.Join(d.plat.ProviderStageDir(), "manifest.json")
	providerPattern := filepath.Join(d.plat.ProviderStageDir(), "provider-*.yaml")
	prevManifest := d.manifest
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
		d.manifest = prevManifest
		d.apiSrv.SetManifest(prevManifest)
		d.ensureRuntimeClientsLocked(ctx)
		message := "配置热重载失败并已回滚"
		if restoreErr != nil {
			cause = errors.Join(cause, fmt.Errorf("restore compiled files: %w", restoreErr))
			message = "配置热重载失败且产物回滚不完整"
		}
		fmt.Fprintf(os.Stderr, "netfleetd: hot reload failed: %v\n", cause)
		d.apiSrv.EmitEvent("runtime.reload_failed", message, map[string]any{"error": cause.Error()})
		return cause
	}

	compiled, err := d.plat.Compile(ctx, p, *d.base)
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

	d.manifest = &compiled.Manifest
	d.apiSrv.SetManifest(d.manifest)
	d.ensureRuntimeClientsLocked(ctx)
	if hotReload {
		_ = d.runSelectionLocked(ctx)
	}
	return nil
}

func (d *Daemon) enableAction(ctx context.Context) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, rev, err := d.store.Read()
	if err != nil {
		return nil, errors.New("policy_unreadable")
	}
	p.Main.Enabled = true
	if nextRev, werr := d.store.Write(p, rev); werr == nil {
		d.apiSrv.SetPolicyState(p, nextRev)
	}
	if err := d.compileAndReloadLocked(ctx, p, false); err != nil {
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
	d.ensureRuntimeClientsLocked(ctx)
	if err := d.rec.SetRuntimeState(ctx, true, true, false); err != nil {
		return nil, err
	}
	_ = d.runSelectionLocked(ctx)
	d.apiSrv.EmitEvent("runtime.enabled", "NetFleet 已启用", nil)
	return map[string]any{"enabled": true, "status": d.statusPayload(ctx)}, nil
}

func (d *Daemon) disableAction(ctx context.Context) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.directCDN != nil {
		d.directCDN.StopAndCleanup()
	}
	if p, rev, err := d.store.Read(); err == nil {
		p.Main.Enabled = false
		if nextRev, werr := d.store.Write(p, rev); werr == nil {
			d.apiSrv.SetPolicyState(p, nextRev)
		}
		if d.plat.BackendKind() == "native-mihomo" {
			_, _ = d.syncKernelBypassUCI(ctx, p)
		}
	}
	if err := d.plat.Stop(ctx); err != nil {
		return nil, err
	}
	if err := d.rec.SetRuntimeState(ctx, false, false, true); err != nil {
		return nil, err
	}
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
	d.mu.Lock()
	defer d.mu.Unlock()
	cur, curRev, err := d.store.Read()
	if err != nil {
		return nil, errors.New("policy_unreadable")
	}
	if body.Revision != "" && curRev != "" && body.Revision != curRev {
		return nil, errors.New("config_revision_conflict")
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, targetEg, err := policy.ApplyServiceCardMutation(cur, baseServices, id, body.ServiceCardMutation, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		return nil, err
	}
	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadLocked(ctx, next, active); err != nil {
		_, _ = d.store.Write(cur, "")
		return nil, err
	}
	d.apiSrv.SetPolicyState(next, rev)
	d.pending = false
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

func (d *Daemon) expireTemporaryCardsLocked(ctx context.Context) {
	cur, _, err := d.store.Read()
	if err != nil {
		return
	}
	var baseServices []policy.Service
	if d.base != nil {
		baseServices = d.base.Services
	}
	next, expiredIDs, changed := policy.ExpireTemporaryOverrides(cur, baseServices, time.Now().Unix())
	if !changed {
		return
	}
	rev, err := d.store.Write(next, "")
	if err != nil {
		return
	}
	active := d.isRuntimeActive(ctx)
	if err := d.compileAndReloadLocked(ctx, next, active); err != nil {
		_, _ = d.store.Write(cur, "")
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
	defer d.mu.Unlock()
	p, rev, err := d.store.Read()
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
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		return nil, err
	}
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		_ = d.runSelectionTargetLocked(ctx, egressID)
	}
	d.apiSrv.SetPolicyState(p, nextRev)
	d.apiSrv.EmitEvent("egress.auto", egressID, nil)
	return map[string]any{"egress": egressID, "mode": "automatic"}, nil
}

func (d *Daemon) selectRegionAction(ctx context.Context, egressID, region string, reconnect bool) (map[string]any, error) {
	if region == "" {
		return nil, errors.New("region_required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p, rev, err := d.store.Read()
	if err != nil {
		return nil, err
	}
	eg, ok := p.Egresses[egressID]
	if !ok {
		return nil, errors.New("unknown egress")
	}
	if _, ok := p.Regions[region]; !ok {
		return nil, errors.New("unknown region")
	}
	if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(region, true) {
		return nil, errors.New("region not permitted by egress scope")
	}
	eg.Mode = "manual"
	eg.ManualRegion = region
	p.Egresses[egressID] = eg
	nextRev, err := d.store.Write(p, rev)
	if err != nil {
		return nil, err
	}
	err = d.onSelectLocked(ctx, egressID, reconnect)
	d.apiSrv.SetPolicyState(p, nextRev)
	if err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("egress.selected", egressID, map[string]any{"region": region})
	return map[string]any{"egress": egressID, "region": region, "reconnect": reconnect}, nil
}

func (d *Daemon) onSelectLocked(ctx context.Context, egressID string, reconnect bool) error {
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		if err := d.runSelectionTargetLocked(ctx, egressID); err != nil {
			return err
		}
		if reconnect {
			if mclient, _ := d.plat.ControllerClient(ctx); mclient != nil {
				for _, ru := range d.manifest.RouteUnits {
					if ru.EgressID == egressID {
						_, _ = mclient.CloseGroupConnections(ctx, []string{ru.Group})
					}
				}
			}
		}
	}
	return nil
}

func (d *Daemon) runSelectionLocked(ctx context.Context) error {
	return d.runSelectionTargetLocked(ctx, "")
}

func (d *Daemon) runSelectionTargetLocked(ctx context.Context, targetEgressID string) error {
	p, _, err := d.store.Read()
	if err != nil || d.manifest == nil {
		return err
	}
	if d.slotPool == nil && len(d.manifest.Slots) > 0 {
		d.ensureRuntimeClientsLocked(ctx)
	}
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.1.0"}
	if d.probes != nil {
		probes = *d.probes
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	quota := map[string]string{}
	remainingBytes := map[string]int64{}
	for _, s := range d.subs.List() {
		if s.Quota.State != "" {
			quota[s.ID] = s.Quota.State
		}
		if s.Quota.State == "available" && s.Quota.RemainingBytes != nil && *s.Quota.RemainingBytes > 0 {
			remainingBytes[s.ID] = *s.Quota.RemainingBytes
		}
	}
	latURL := "https://www.gstatic.com/generate_204"
	if l, ok := p.Checks["latency"].(map[string]any); ok {
		if u, ok := l["url"].(string); ok && u != "" {
			latURL = u
		}
	}
	return d.rec.RunSelectionRound(ctx, reconciler.RoundOptions{
		Policy: p, Manifest: *d.manifest, Probes: probes, Health: d.health, SlotPool: d.slotPool,
		LatencyURL: latURL, TargetEgressID: targetEgressID, QuotaByProv: quota, RemainingBytesByProv: remainingBytes, Debounce: prober.DefaultDebouncePolicy(),
	})
}

func (d *Daemon) refreshSubscriptionsLocked(ctx context.Context, targetID string) (map[string]any, error) {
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
			if err := d.compileAndReloadLocked(ctx, p, true); err != nil {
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
	d.mu.Lock()
	defer d.mu.Unlock()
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
		inputs = append(inputs, policy.DiscoverInput{ID: s.ID, Section: nonEmptyStr(s.Section, s.ID), NodeNames: names})
	}
	target := nonEmptyStr(req.Target, "openwrt")
	doc, recognized, err := policy.SynthesizePolicy(target, "file:Original.json", inputs, nil, nil)
	if err != nil {
		return nil, err
	}
	rev, err := d.store.Write(doc, "")
	if err != nil {
		return nil, err
	}
	d.apiSrv.SetPolicyState(doc, rev)
	if d.base != nil {
		_ = d.compileAndReloadLocked(ctx, doc, false)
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

func (d *Daemon) statusPayload(ctx context.Context) map[string]any {
	gw := d.plat.Gateway.Status(ctx)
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
	return d.apiSrv.BuildStatusSnapshot(api.ProjectionOptions{
		BackendID:     d.plat.BackendKind(),
		BackendName:   "Mihomo 核心",
		OperatingMode: mode,
		Active:        &active,
		PendingApply:  d.pending,
		RuleRefresh:   true,
		RuntimeExtras: map[string]any{
			"mihomo_running":    coreRunning || active,
			"netfleet_present":  true,
			"active_profile":    prof,
			"lan_runtime":       map[string]any{"transparent_proxy_ready": gwReady, "dns_ready": gwReady},
			"gateway":           gw,
			"backend_enabled":   active || gwReady,
			"passthrough_ready": boolVal(gw["clean"]),
		},
	})
}

func (d *Daemon) configPayload(ctx context.Context) map[string]any {
	active := d.isRuntimeActive(ctx)
	return d.apiSrv.BuildDeviceConfigSnapshot(api.ProjectionOptions{
		BackendID:     d.plat.BackendKind(),
		BackendName:   "Mihomo 核心",
		OperatingMode: "netfleet",
		Active:        &active,
		PendingApply:  d.pending,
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
