package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
		next, _, err := d.apiSrv.MergeConfigMutation(reqRaw)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		prev, _, prevErr := d.store.Read()
		prevAPIPol := d.apiSrv.CurrentPolicy()
		prevAPIRev := d.apiSrv.Revision()
		prevPending := d.pending.Load()
		newRev, err := d.store.Write(next, "")
		if err != nil {
			d.mu.Unlock()
			return nil, err
		}
		d.apiSrv.SetPolicyState(next, newRev)
		d.pending.Store(false)
		d.mu.Unlock()
		if err := d.compileAndReloadUnderBG(ctx, d.currentGeneration(), next, d.isRuntimeActive(ctx)); err != nil {
			d.mu.Lock()
			var restoreErr error
			if prevErr == nil {
				restoredRev, rerr := d.store.Write(prev, newRev)
				if rerr == nil {
					d.apiSrv.SetPolicyState(prev, restoredRev)
					d.pending.Store(prevPending)
				} else {
					restoreErr = rerr
				}
			} else if errors.Is(prevErr, os.ErrNotExist) {
				_, curRev, curErr := d.store.Read()
				if curErr == nil && curRev == newRev {
					if rerr := os.Remove(d.store.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
						restoreErr = rerr
					} else {
						d.apiSrv.SetPolicyState(prevAPIPol, prevAPIRev)
						d.pending.Store(prevPending)
					}
				} else if curErr != nil && !errors.Is(curErr, os.ErrNotExist) {
					restoreErr = curErr
				}
			} else {
				d.apiSrv.SetPolicyState(prevAPIPol, prevAPIRev)
				d.pending.Store(prevPending)
			}
			d.mu.Unlock()
			if restoreErr != nil {
				return nil, errors.Join(err, fmt.Errorf("rollback policy: %w", restoreErr))
			}
			return nil, err
		}
		return map[string]any{"applied": true, "revision": newRev, "config": d.configPayload(ctx)}, nil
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
	lockBytes := append([]byte(nil), d.plat.RulesetsLockBytes...)
	d.mu.Unlock()
	// Defer retired .mrs cleanup until compilation, HotReload, and generation commit have all succeeded.
	d.plat.PruneUnusedRulesets(lockBytes, d.plat.rulesetIDsInConfig(compiled.Config))
	if hotReload && d.rec.Snapshot().Active {
		_ = d.runSelectionTargetUnderBG(ctx, generation, "")
	}
	return nil
}
