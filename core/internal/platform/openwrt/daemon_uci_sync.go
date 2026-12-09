package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
