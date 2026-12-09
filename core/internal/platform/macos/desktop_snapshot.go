package macos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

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

	var cloudSnap any
	if a.siteSync != nil {
		cloudSnap = a.siteSync.Status(ctx)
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
		"cloud":         cloudSnap,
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
	existing := map[string]subscriptions.Source{}
	for _, s := range a.subs.List() {
		existing[s.ID] = s
	}
	for id, rec := range st.Subscriptions {
		q := existing[id].Quota
		if rec.Userinfo != "" {
			parsedQ := subscriptions.ParseSubscriptionUserinfo(rec.Userinfo)
			if q.ResetDay != nil {
				parsedQ.ResetDay = q.ResetDay
				parsedQ.ResetDaySource = q.ResetDaySource
			}
			q = parsedQ
		}
		if rec.QuotaResetDay != nil {
			rd := *rec.QuotaResetDay
			q.ResetDay = &rd
			q.ResetDaySource = "manual"
		}
		var al string
		if rec.Alias != nil {
			al = *rec.Alias
		}
		_ = a.subs.Upsert(subscriptions.Source{
			ID:        id,
			Section:   id,
			Name:      rec.Name,
			Alias:     al,
			URL:       rec.URL,
			UserAgent: rec.UserAgent,
			InfoURL:   rec.InfoURL,
			Enabled:   rec.Enabled,
			Imported:  rec.Imported,
			NodeCount: rec.NodeCount,
			Quota:     q,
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
