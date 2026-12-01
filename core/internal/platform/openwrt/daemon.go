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
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

type DaemonOptions struct {
	Version    string
	StateDir   string
	SocketPath string
	HTTPAddr   string
	BundleFile string
	ProbesFile string
	Token      string
	GatewayCfg *GatewayConfig
}

// Daemon hosts the long-lived OpenWrt control plane on /var/run/opl-netfleet/netfleetd.sock.
type Daemon struct {
	opts      DaemonOptions
	mu        sync.Mutex
	plat      *Platform
	rec       *reconciler.Reconciler
	subs      *subscriptions.Manager
	apiSrv    *api.Server
	base      *policy.BaseBundle
	probes    *prober.ProbePackage
	health    *prober.HealthTable
	manifest  *compiler.Manifest
	slotPool  *prober.SlotPool
	store     *policy.Store
	pending   bool
	lockFile  *os.File
	httpSrv   *http.Server
	listeners []net.Listener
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

	bundlePath := opts.BundleFile
	if bundlePath == "" {
		bundlePath = filepath.Join(opts.StateDir, "policy-sources", "base-v2.json")
	}
	var basePtr *policy.BaseBundle
	if b, err := policy.LoadBaseV2(bundlePath); err == nil {
		basePtr = &b
	}
	var probesPtr *prober.ProbePackage
	probesPath := opts.ProbesFile
	if probesPath == "" {
		probesPath = filepath.Join(opts.StateDir, "probes.v1.json")
	}
	if raw, err := os.ReadFile(probesPath); err == nil {
		if pkg, perr := prober.LoadPackage(raw); perr == nil {
			probesPtr = &pkg
		}
	} else if pkg, derr := prober.LoadDefaultPackage(); derr == nil {
		probesPtr = &pkg
	}

	subs := subscriptions.NewManager(filepath.Join(opts.StateDir, "subscriptions"))
	_ = subs.Load()
	mclient, _ := plat.ControllerClient(context.Background())
	rec := reconciler.New(plat, mclient, filepath.Join(opts.StateDir, "recovery.json"))

	d := &Daemon{
		opts:   opts,
		plat:   plat,
		rec:    rec,
		subs:   subs,
		base:   basePtr,
		probes: probesPtr,
		health: prober.NewHealthTable(),
		store:  policy.NewStore(filepath.Join(opts.StateDir, "policy.json")),
	}
	apiSrv, err := api.NewServer(api.Options{
		StateDir:      opts.StateDir,
		PolicyPath:    filepath.Join(opts.StateDir, "policy.json"),
		BearerToken:   opts.Token,
		Reconciler:    rec,
		Subscriptions: subs,
		BaseBundle:    basePtr,
		Probes:        probesPtr,
		Health:        d.health,
		Mihomo:        mclient,
		Version:       opts.Version,
		Mode:          "netfleet",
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
		rec.Close()
		return nil, err
	}
	d.apiSrv = apiSrv
	d.syncSubscriptionsFromUCI(context.Background())
	policyPath := filepath.Join(opts.StateDir, "policy.json")
	if p, rev, err := maybeMigratePolicy(policyPath, basePtr, d.store); err == nil {
		apiSrv.SetPolicyState(p, rev)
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
	d.rec.Close()
	return nil
}

func (d *Daemon) automationLoop(ctx context.Context) {
	pollTick := time.NewTicker(15 * time.Second)
	defer pollTick.Stop()
	lastSelect := time.Time{}
	lastRefresh := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-pollTick.C:
			p, _, err := d.store.Read()
			if err != nil || !p.Main.Enabled || !p.Automation.Enabled {
				continue
			}
			d.mu.Lock()
			if d.manifest != nil && d.rec.Snapshot().Active {
				selEvery := time.Duration(maxInt(p.Automation.SelectionIntervalSeconds, 300)) * time.Second
				if lastSelect.IsZero() || time.Since(lastSelect) >= selEvery {
					_ = d.runSelectionLocked(ctx)
					lastSelect = time.Now()
				}
				if p.Automation.SubscriptionRefreshEnabled {
					refEvery := time.Duration(maxInt(p.Automation.SubscriptionRefreshIntervalSeconds, 1800)) * time.Second
					if lastRefresh.IsZero() || time.Since(lastRefresh) >= refEvery {
						_, _ = d.refreshSubscriptionsLocked(ctx, "")
						lastRefresh = time.Now()
					}
				}
			}
			d.mu.Unlock()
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
		return d.apiSrv.EventsSnapshotData(), nil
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
		_, rev, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		return map[string]any{"valid": true, "revision": rev}, nil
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
		return map[string]any{"subscriptions": d.subs.List(), "dir": d.plat.SubscriptionsDir()}, nil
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
		return d.plat.Gateway.Status(ctx), nil
	case "network_validate":
		return map[string]any{"valid": true}, nil
	case "native_setup_apply", "network_apply":
		return map[string]any{"applied": true}, nil
	case "maintenance_get", "diagnostics_get":
		return map[string]any{"status": d.statusPayload(ctx), "gateway": d.plat.Gateway.Status(ctx), "backend": d.plat.BackendKind()}, nil
	case "components_get":
		return map[string]any{
			"supported": true,
			"components": []map[string]any{
				{"id": "netfleetd", "label": "NetFleet 控制面", "version": d.opts.Version, "source": "running"},
				{"id": "mihomo", "label": "Mihomo 核心", "source": "system"},
			},
		}, nil
	case "dashboard_get":
		return map[string]any{"available": true, "backend": d.plat.BackendKind()}, nil
	case "operation_get":
		return map[string]any{"configuration": nil, "packages": nil, "subscription": nil}, nil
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

func (d *Daemon) compileAndReloadLocked(ctx context.Context, p policy.PolicyDocumentV3, hotReload bool) error {
	if d.base == nil {
		return errors.New("base_bundle_missing")
	}
	compiled, err := d.plat.Compile(ctx, p, *d.base)
	if err != nil {
		return err
	}
	man := compiled.Manifest
	d.manifest = &man
	d.apiSrv.SetManifest(d.manifest)

	mclient, _ := d.plat.ControllerClient(ctx)
	if mclient != nil {
		d.rec.SetClient(mclient)
		d.apiSrv.SetMihomoClient(mclient)
		if len(man.Slots) > 0 {
			slotURLs := make([]string, len(man.Slots))
			for i, sl := range man.Slots {
				slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
			}
			d.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
		}
	}
	if hotReload {
		effPath := d.plat.EffectiveConfigPath()
		nextCfg := compiled
		if d.plat.BackendKind() == "native-mihomo" {
			rendered, rerr := d.plat.Gateway.RenderProfile(ctx)
			if rerr != nil {
				return rerr
			}
			raw, _ := marshalJSON(rendered)
			nextCfg.YAML = raw
		}
		if err := d.rec.HotReload(ctx, effPath, nextCfg, effPath, d.plat.Gateway.cfg.MihomoBin, nil); err != nil {
			return err
		}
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
	if err := d.plat.Start(ctx); err != nil {
		return nil, err
	}
	mclient, _ := d.plat.ControllerClient(ctx)
	if mclient != nil {
		d.rec.SetClient(mclient)
		d.apiSrv.SetMihomoClient(mclient)
		if d.manifest != nil && len(d.manifest.Slots) > 0 {
			slotURLs := make([]string, len(d.manifest.Slots))
			for i, sl := range d.manifest.Slots {
				slotURLs[i] = fmt.Sprintf("http://netfleet:%s@127.0.0.1:%d", sl.Password, sl.Port)
			}
			d.slotPool = prober.NewSlotPool(len(slotURLs), mclient, slotURLs...)
		}
	}
	_ = d.runSelectionLocked(ctx)
	d.apiSrv.EmitEvent("runtime.enabled", "NetFleet 已启用", nil)
	return map[string]any{"enabled": true, "status": d.statusPayload(ctx)}, nil
}

func (d *Daemon) disableAction(ctx context.Context) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p, rev, err := d.store.Read(); err == nil {
		p.Main.Enabled = false
		if nextRev, werr := d.store.Write(p, rev); werr == nil {
			d.apiSrv.SetPolicyState(p, nextRev)
		}
	}
	if err := d.plat.Stop(ctx); err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("runtime.disabled", "已停用 NetFleet 接管并恢复直连/原生状态", nil)
	return map[string]any{"disabled": true, "clean": boolVal(d.plat.Gateway.Status(ctx)["clean"])}, nil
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
	d.apiSrv.SetPolicyState(p, nextRev)
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		_ = d.runSelectionLocked(ctx)
	}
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
	d.apiSrv.SetPolicyState(p, nextRev)
	if err := d.onSelectLocked(ctx, egressID, reconnect); err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("egress.selected", egressID, map[string]any{"region": region})
	return map[string]any{"egress": egressID, "region": region, "reconnect": reconnect}, nil
}

func (d *Daemon) onSelectLocked(ctx context.Context, egressID string, reconnect bool) error {
	if d.manifest != nil && d.isRuntimeActive(ctx) {
		if err := d.runSelectionLocked(ctx); err != nil {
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
	p, _, err := d.store.Read()
	if err != nil || d.manifest == nil {
		return err
	}
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.0.0"}
	if d.probes != nil {
		probes = *d.probes
	}
	probes = prober.MergePackage(probes, p.ServiceProbes)
	quota := map[string]string{}
	for _, s := range d.subs.List() {
		if s.Quota.State != "" {
			quota[s.ID] = s.Quota.State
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
		LatencyURL: latURL, QuotaByProv: quota, Debounce: prober.DefaultDebouncePolicy(),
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

func (d *Daemon) subscriptionsSet(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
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
