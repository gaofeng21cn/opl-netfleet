package macos

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (a *DesktopApp) coreLogPath() string {
	if strings.TrimSpace(a.opts.LogDir) != "" {
		preferred := filepath.Join(a.opts.LogDir, "core.log")
		if _, err := os.Stat(preferred); err == nil {
			return preferred
		}
		legacy := filepath.Join(a.opts.StateDir, "core.log")
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
		return preferred
	}
	return filepath.Join(a.opts.StateDir, "core.log")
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
	switch act {
	case "cloud-enroll", "cloud-bind", "cloud-sync", "cloud-adopt", "cloud-disconnect":
		return a.dispatchCloudAction(ctx, act, input)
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
		b := readBoundedLogTail(a.coreLogPath(), 24000)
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
	probes := prober.ProbePackage{Schema: "opl-netfleet-probes.v1", Version: "1.2.0"}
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
		Policy:                       p,
		Manifest:                     *a.manifest,
		Probes:                       probes,
		Health:                       a.health,
		SlotPool:                     a.slotPool,
		LatencyURL:                   latURL,
		TargetEgressID:               targetEgressID,
		QuotaByProv:                  quota,
		RemainingBytesByProv:         remainingBytes,
		MaxQualificationCacheEntries: runtimeprofile.Desktop().QualificationCacheMaxEntries,
		Debounce:                     prober.DefaultDebouncePolicy(),
		BandwidthProbeURL:            prober.DefaultBandwidthProbeURL,
		BandwidthObserver:            a.ledger.ObservePeakBandwidth,
	})
	if selErr == nil {
		if targetEgressID == "" {
			a.lastQualCheck = time.Now()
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
