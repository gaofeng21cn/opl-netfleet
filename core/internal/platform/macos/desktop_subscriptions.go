package macos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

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
