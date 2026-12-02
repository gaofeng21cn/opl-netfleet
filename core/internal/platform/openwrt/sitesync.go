package openwrt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

var (
	hbIdentifierRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,47}$`)
	hbRouteUnitRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	hbSiteIDRe     = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	hbSHA256Re     = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type SiteSyncConfig struct {
	Origin              string `json:"origin"`
	SiteID              string `json:"site_id"`
	SiteName            string `json:"site_name,omitempty"`
	DeviceID            string `json:"device_id,omitempty"`
	DeviceToken         string `json:"device_token,omitempty"`
	Enrolled            bool   `json:"enrolled"`
	ManagedMode         string `json:"managed_subscriptions_mode,omitempty"`
	DesiredRevision     int    `json:"desired_revision,omitempty"`
	PollIntervalSeconds int    `json:"poll_interval_seconds,omitempty"`
	LastSyncAt          int64  `json:"last_sync_at,omitempty"`
	LastSuccessAt       int64  `json:"last_success_at,omitempty"`
	LastError           string `json:"last_error,omitempty"`
}

type SiteSyncApplied struct {
	Origin   string `json:"origin"`
	SiteID   string `json:"site_id"`
	Revision int    `json:"revision"`
}

type CloudCommandReceipt struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	Detail     map[string]any `json:"detail,omitempty"`
	FinishedAt string         `json:"finished_at"`
}

type cloudPendingCommand struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload,omitempty"`
}

type siteSyncRuntime struct {
	mu           sync.Mutex
	httpClient   *http.Client
	lastTxAt     time.Time
	lastTxUp     int64
	lastTxDown   int64
	nextPollAt   time.Time
	pollInterval time.Duration
}

func (d *Daemon) siteSyncDir() string {
	return filepath.Join(d.opts.StateDir, "site-sync")
}

func (d *Daemon) ensureSiteSyncRuntime() *siteSyncRuntime {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.siteSync == nil {
		d.siteSync = &siteSyncRuntime{
			httpClient:   &http.Client{Timeout: 15 * time.Second},
			pollInterval: 60 * time.Second,
		}
	}
	return d.siteSync
}

func (d *Daemon) ensureDeviceID() string {
	dir := d.siteSyncDir()
	path := filepath.Join(dir, "device-id")
	if b, err := os.ReadFile(path); err == nil {
		id := strings.TrimSpace(string(b))
		if id != "" {
			return id
		}
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	id := "dev-" + hex.EncodeToString(rnd[:])
	_ = ensurePrivateDir(dir)
	_ = atomicWriteFile(path, []byte(id+"\n"), 0o600)
	return id
}

func (d *Daemon) loadSiteSyncState() (SiteSyncConfig, SiteSyncApplied, []CloudCommandReceipt) {
	dir := d.siteSyncDir()
	var cfg SiteSyncConfig
	var applied SiteSyncApplied
	var receipts []CloudCommandReceipt
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "applied.json")); err == nil {
		_ = json.Unmarshal(b, &applied)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "receipts.json")); err == nil {
		_ = json.Unmarshal(b, &receipts)
	}
	if cfg.Origin == "" && applied.Origin != "" {
		cfg.Origin = applied.Origin
	}
	if cfg.SiteID == "" && applied.SiteID != "" {
		cfg.SiteID = applied.SiteID
	}
	if cfg.DeviceID == "" {
		if b, err := os.ReadFile(filepath.Join(dir, "device-id")); err == nil {
			cfg.DeviceID = strings.TrimSpace(string(b))
		}
	}
	if cfg.ManagedMode == "" {
		if applied.Revision > 0 || cfg.DesiredRevision > 0 {
			cfg.ManagedMode = "cloud"
		} else {
			cfg.ManagedMode = "local"
		}
	}
	if cfg.PollIntervalSeconds <= 0 {
		cfg.PollIntervalSeconds = 60
	}
	return cfg, applied, receipts
}

func (d *Daemon) saveSiteSyncConfig(cfg SiteSyncConfig) error {
	dir := d.siteSyncDir()
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, "config.json"), marshalMust(cfg), 0o600)
}

func (d *Daemon) saveSiteSyncApplied(applied SiteSyncApplied) error {
	dir := d.siteSyncDir()
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, "applied.json"), marshalMust(applied), 0o600)
}

func (d *Daemon) saveSiteSyncReceipts(receipts []CloudCommandReceipt) error {
	dir := d.siteSyncDir()
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	if len(receipts) > 32 {
		receipts = receipts[len(receipts)-32:]
	}
	return atomicWriteFile(filepath.Join(dir, "receipts.json"), marshalMust(receipts), 0o600)
}

func (d *Daemon) cloudStatus(_ context.Context) map[string]any {
	cfg, applied, _ := d.loadSiteSyncState()
	connected := cfg.DeviceToken != "" && cfg.Origin != "" && cfg.SiteID != ""
	needsReenroll := !connected && cfg.Origin != "" && cfg.SiteID != ""
	return map[string]any{
		"configured":                 cfg.Origin != "" && cfg.SiteID != "",
		"connected":                  connected,
		"needs_reenroll":             needsReenroll,
		"origin":                     cfg.Origin,
		"site_id":                    cfg.SiteID,
		"site_name":                  cfg.SiteName,
		"device_id":                  cfg.DeviceID,
		"applied_revision":           applied.Revision,
		"desired_revision":           cfg.DesiredRevision,
		"managed_subscriptions_mode": cfg.ManagedMode,
		"poll_interval_seconds":      cfg.PollIntervalSeconds,
		"last_sync_at":               nullableTimestamp(cfg.LastSyncAt),
		"last_success_at":            nullableTimestamp(cfg.LastSuccessAt),
		"last_error":                 cfg.LastError,
	}
}

func nullableTimestamp(ts int64) any {
	if ts <= 0 {
		return nil
	}
	return ts
}

func (d *Daemon) cloudEnroll(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Origin     string `json:"origin"`
		GrantToken string `json:"grant_token"`
		Token      string `json:"token"`
		Email      string `json:"email"`
		Password   string `json:"password"`
		SiteID     string `json:"site_id"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("invalid_enroll_request")
	}
	cfg, applied, _ := d.loadSiteSyncState()
	origin := strings.TrimRight(strings.TrimSpace(nonEmptyStr(req.Origin, cfg.Origin)), "/")
	if origin == "" {
		return nil, errors.New("cloud_origin_required")
	}
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://127.0.0.1") && !strings.HasPrefix(origin, "http://localhost") {
		return nil, errors.New("cloud_origin_must_be_https")
	}
	deviceID := d.ensureDeviceID()
	siteID := strings.TrimSpace(nonEmptyStr(req.SiteID, cfg.SiteID))
	body := map[string]any{"device_id": deviceID}
	if siteID != "" {
		body["site_id"] = siteID
	}
	if strings.TrimSpace(req.Name) != "" {
		body["name"] = strings.TrimSpace(req.Name)
	}
	grant := strings.TrimSpace(nonEmptyStr(req.GrantToken, req.Token))
	if grant == "" && req.Email != "" && req.Password != "" {
		body["email"] = strings.TrimSpace(req.Email)
		body["password"] = req.Password
	} else if grant == "" {
		return nil, errors.New("enroll_credentials_required")
	}
	payload, _ := json.Marshal(body)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/agent/enroll", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if grant != "" {
		httpReq.Header.Set("Authorization", "Bearer "+grant)
	}
	rt := d.ensureSiteSyncRuntime()
	resp, err := rt.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respBytes, &errBody)
		return nil, errors.New(nonEmptyStr(errBody.Error, fmt.Sprintf("cloud_enroll_http_%d", resp.StatusCode)))
	}
	var out struct {
		OK          bool   `json:"ok"`
		SiteID      string `json:"site_id"`
		Name        string `json:"name"`
		Revision    int    `json:"revision"`
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil || out.DeviceToken == "" || out.SiteID == "" {
		return nil, errors.New("invalid_enroll_response")
	}
	nextCfg := SiteSyncConfig{
		Origin:              origin,
		SiteID:              out.SiteID,
		SiteName:            out.Name,
		DeviceID:            deviceID,
		DeviceToken:         out.DeviceToken,
		Enrolled:            true,
		ManagedMode:         nonEmptyStr(cfg.ManagedMode, "cloud"),
		DesiredRevision:     out.Revision,
		PollIntervalSeconds: 5,
		LastSyncAt:          time.Now().Unix(),
	}
	if err := d.saveSiteSyncConfig(nextCfg); err != nil {
		return nil, err
	}
	if applied.SiteID != out.SiteID || applied.Origin != origin {
		applied.Origin = origin
		applied.SiteID = out.SiteID
		_ = d.saveSiteSyncApplied(applied)
	}
	d.apiSrv.EmitEvent("cloud.enrolled", "已绑定 OPL NetFleet Cloud 站点 "+out.SiteID, nil)
	return d.cloudStatus(ctx), nil
}

func (d *Daemon) cloudDisconnect(ctx context.Context) (map[string]any, error) {
	cfg, _, _ := d.loadSiteSyncState()
	if cfg.Origin != "" && cfg.DeviceToken != "" {
		rt := d.ensureSiteSyncRuntime()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.Origin, "/")+"/api/v1/agent/unenroll", bytes.NewReader([]byte(`{}`)))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+cfg.DeviceToken)
			req.Header.Set("Content-Type", "application/json")
			if resp, derr := rt.httpClient.Do(req); derr == nil {
				_ = resp.Body.Close()
			}
		}
	}
	cfg.DeviceToken = ""
	cfg.Enrolled = false
	cfg.ManagedMode = "local"
	cfg.LastError = ""
	if err := d.saveSiteSyncConfig(cfg); err != nil {
		return nil, err
	}
	d.apiSrv.EmitEvent("cloud.disconnected", "已断开 OPL NetFleet Cloud 同步", nil)
	return d.cloudStatus(ctx), nil
}

func (d *Daemon) cloudSync(ctx context.Context) (map[string]any, error) {
	rt := d.ensureSiteSyncRuntime()
	rt.mu.Lock()
	defer rt.mu.Unlock()

	cfg, applied, receipts := d.loadSiteSyncState()
	if cfg.Origin == "" || cfg.SiteID == "" || cfg.DeviceToken == "" {
		return nil, errors.New("cloud_not_enrolled")
	}
	now := time.Now()
	payload, err := d.BuildHeartbeatPayload(ctx, cfg, applied, receipts, rt, now)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	origin := strings.TrimRight(cfg.Origin, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/agent/heartbeat", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.DeviceToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := rt.httpClient.Do(req)
	cfg.LastSyncAt = now.Unix()
	if err != nil {
		cfg.LastError = err.Error()
		_ = d.saveSiteSyncConfig(cfg)
		return nil, err
	}
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respBytes, &errBody)
		msg := nonEmptyStr(errBody.Error, fmt.Sprintf("cloud_heartbeat_http_%d", resp.StatusCode))
		cfg.LastError = msg
		_ = d.saveSiteSyncConfig(cfg)
		return nil, errors.New(msg)
	}
	var hbResp struct {
		OK                  bool                  `json:"ok"`
		DesiredRevision     int                   `json:"desired_revision"`
		ConfigRevision      int                   `json:"config_revision"`
		PollIntervalSeconds int                   `json:"poll_interval_seconds"`
		PendingCommands     []cloudPendingCommand `json:"pending_commands"`
	}
	if err := json.Unmarshal(respBytes, &hbResp); err != nil {
		cfg.LastError = err.Error()
		_ = d.saveSiteSyncConfig(cfg)
		return nil, err
	}
	cfg.LastError = ""
	cfg.LastSuccessAt = now.Unix()
	cfg.DesiredRevision = hbResp.DesiredRevision
	if hbResp.PollIntervalSeconds > 0 {
		cfg.PollIntervalSeconds = hbResp.PollIntervalSeconds
		rt.pollInterval = time.Duration(hbResp.PollIntervalSeconds) * time.Second
	} else {
		rt.pollInterval = 60 * time.Second
	}
	rt.nextPollAt = time.Now().Add(rt.pollInterval)

	// Clear acknowledged receipts.
	if len(receipts) > 0 {
		receipts = nil
		_ = d.saveSiteSyncReceipts(receipts)
	}

	// Pull updated cloud subscriptions if desired revision advanced.
	if hbResp.DesiredRevision > applied.Revision {
		if syncErr := d.pullCloudSubscriptions(ctx, rt.httpClient, origin, cfg.DeviceToken, &applied); syncErr != nil {
			cfg.LastError = syncErr.Error()
		} else {
			cfg.ManagedMode = "cloud"
		}
	}

	// Execute pending remote commands and emit receipts.
	for _, cmd := range hbResp.PendingCommands {
		rcpt := d.executeCloudCommand(ctx, rt.httpClient, origin, cfg, &applied, cmd)
		receipts = append(receipts, rcpt)
		_ = d.saveSiteSyncReceipts(receipts)
		_ = d.postCloudCommandReceipt(ctx, rt.httpClient, origin, cfg.DeviceToken, rcpt)
	}

	_ = d.saveSiteSyncConfig(cfg)
	return d.cloudStatus(ctx), nil
}

func (d *Daemon) pullCloudSubscriptions(ctx context.Context, cli *http.Client, origin, token string, applied *SiteSyncApplied) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/agent/subscriptions", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cloud_subscriptions_http_%d", resp.StatusCode)
	}
	var body struct {
		Revision      int `json:"revision"`
		Authoritative bool `json:"authoritative"`
		Subscriptions []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Alias         string `json:"alias"`
			URL           string `json:"url"`
			UserAgent     string `json:"user_agent"`
			InfoURL       string `json:"info_url"`
			QuotaResetDay *int   `json:"quota_reset_day"`
			Role          string `json:"role"`
		} `json:"subscriptions"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&body); err != nil {
		return err
	}
	if body.Authoritative && len(body.Subscriptions) > 0 {
		d.mu.Lock()
		for _, sub := range body.Subscriptions {
			if !hbIdentifierRe.MatchString(sub.ID) {
				continue
			}
			src := subscriptions.Source{
				ID:        sub.ID,
				Section:   sub.ID,
				Name:      sub.Name,
				Alias:     sub.Alias,
				URL:       sub.URL,
				UserAgent: nonEmptyStr(sub.UserAgent, "clash.meta"),
				InfoURL:   sub.InfoURL,
				Enabled:   true,
				CachePath: filepath.Join(d.plat.SubscriptionsDir(), sub.ID+".yaml"),
			}
			if sub.QuotaResetDay != nil && *sub.QuotaResetDay >= 1 && *sub.QuotaResetDay <= 31 {
				v := *sub.QuotaResetDay
				src.Quota.ResetDay = &v
				src.Quota.ResetDaySource = "manual"
			}
			_ = d.subs.Upsert(src)
		}
		d.mu.Unlock()
	}
	if body.Revision > applied.Revision {
		applied.Revision = body.Revision
		_ = d.saveSiteSyncApplied(*applied)
	}
	return nil
}

func (d *Daemon) executeCloudCommand(ctx context.Context, cli *http.Client, origin string, cfg SiteSyncConfig, applied *SiteSyncApplied, cmd cloudPendingCommand) CloudCommandReceipt {
	rcpt := CloudCommandReceipt{
		ID:         cmd.ID,
		Kind:       cmd.Kind,
		FinishedAt: time.Now().UTC().Format(time.RFC3339),
	}
	switch cmd.Kind {
	case "run_selection":
		d.mu.Lock()
		err := d.runSelectionLocked(ctx)
		d.mu.Unlock()
		rcpt.OK = err == nil
		if err != nil {
			rcpt.Error = err.Error()
		}
	case "refresh_subscriptions":
		d.mu.Lock()
		_, err := d.refreshSubscriptionsLocked(ctx, "")
		d.mu.Unlock()
		rcpt.OK = err == nil
		if err != nil {
			rcpt.Error = err.Error()
		}
	case "select_exit":
		eg, _ := cmd.Payload["egress"].(string)
		if eg == "" {
			eg, _ = cmd.Payload["egress_id"].(string)
		}
		if eg == "" {
			eg = "overseas"
		}
		reg, _ := cmd.Payload["region"].(string)
		var err error
		if reg != "" {
			_, err = d.selectRegionAction(ctx, eg, reg, true)
		} else {
			_, err = d.selectAutoAction(ctx, eg)
		}
		rcpt.OK = err == nil
		if err != nil {
			rcpt.Error = err.Error()
		}
	case "set_mode":
		mode, _ := cmd.Payload["mode"].(string)
		var err error
		switch mode {
		case "openwrt":
			_, err = d.disableAction(ctx)
		case "netfleet":
			_, err = d.enableAction(ctx)
		default:
			err = errors.New("unsupported_remote_mode")
		}
		rcpt.OK = err == nil
		if err != nil {
			rcpt.Error = err.Error()
		}
	case "adopt_local_subscriptions":
		err := d.adoptLocalToCloud(ctx, cli, origin, cfg.DeviceToken, applied)
		rcpt.OK = err == nil
		if err != nil {
			rcpt.Error = err.Error()
		}
	default:
		rcpt.OK = false
		rcpt.Error = "unsupported_command"
	}
	return rcpt
}

func (d *Daemon) adoptLocalToCloud(ctx context.Context, cli *http.Client, origin, token string, applied *SiteSyncApplied) error {
	list := d.subs.List()
	out := make([]map[string]any, 0, len(list))
	for _, s := range list {
		if s.URL == "" {
			continue
		}
		item := map[string]any{
			"id":         s.ID,
			"name":       nonEmptyStr(s.Name, s.ID),
			"url":        s.URL,
			"user_agent": nonEmptyStr(s.UserAgent, "clash.meta"),
		}
		if s.Alias != "" {
			item["alias"] = s.Alias
		}
		if s.InfoURL != "" {
			item["info_url"] = s.InfoURL
		}
		if s.Quota.ResetDay != nil && *s.Quota.ResetDay >= 1 && *s.Quota.ResetDay <= 31 {
			item["quota_reset_day"] = *s.Quota.ResetDay
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return errors.New("no_local_subscriptions_with_url")
	}
	raw, _ := json.Marshal(map[string]any{"subscriptions": out})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/agent/adopt-subscriptions", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("adopt_http_%d", resp.StatusCode)
	}
	var res struct {
		Revision int `json:"revision"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&res) == nil && res.Revision > applied.Revision {
		applied.Revision = res.Revision
		_ = d.saveSiteSyncApplied(*applied)
	}
	return nil
}

func (d *Daemon) postCloudCommandReceipt(ctx context.Context, cli *http.Client, origin, token string, rcpt CloudCommandReceipt) error {
	raw, _ := json.Marshal(rcpt)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/agent/command-receipt", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// BuildHeartbeatPayload projects live OpenWrt state strictly matching cloud/src/heartbeat.ts.
func (d *Daemon) BuildHeartbeatPayload(ctx context.Context, cfg SiteSyncConfig, applied SiteSyncApplied, receipts []CloudCommandReceipt, rt *siteSyncRuntime, now time.Time) (map[string]any, error) {
	siteID := cfg.SiteID
	if !hbSiteIDRe.MatchString(siteID) {
		return nil, errors.New("invalid_site_id")
	}
	p, _, err := d.store.Read()
	if err != nil {
		return nil, err
	}
	revStr, _ := p.Revision()
	if !hbSHA256Re.MatchString(revStr) {
		sum := sha256.Sum256([]byte(revStr))
		revStr = hex.EncodeToString(sum[:])
	}

	status := d.statusPayload(ctx)
	mode, _ := status["operating_mode"].(string)
	switch mode {
	case "netfleet", "mihomo", "openwrt":
	default:
		mode = "unknown"
	}

	routeStates := map[string]string{
		"normal": trueStr, "fallback_degraded": trueStr, "direct_degraded": trueStr,
		"pending": trueStr, "unavailable": trueStr, "disabled": trueStr, "inactive": trueStr, "unknown_grace": trueStr,
	}
	dataPaths := map[string]string{
		"preferred": trueStr, "fallback": trueStr, "direct": trueStr, "pending": trueStr, "unknown": trueStr, "native": trueStr,
	}
	qualStates := map[string]string{"passed": trueStr, "denied": trueStr, "unknown": trueStr, "not_required": trueStr}

	toNodeID := func(leaf string) string {
		if leaf == "" {
			return ""
		}
		sum := sha256.Sum256([]byte(leaf))
		return "node-" + hex.EncodeToString(sum[:6])
	}
	filterIDs := func(in []string, max int) []string {
		out := []string{}
		for _, v := range in {
			if hbIdentifierRe.MatchString(v) {
				out = append(out, v)
				if len(out) >= max {
					break
				}
			}
		}
		return out
	}
	projectQual := func(raw any) map[string]any {
		qm, _ := raw.(map[string]any)
		st, _ := qm["state"].(string)
		if qualStates[st] == "" {
			st = "unknown"
		}
		q := map[string]any{"state": st}
		if pids, ok := qm["probe_ids"].([]string); ok && len(pids) > 0 {
			q["probe_ids"] = filterIDs(pids, 16)
		}
		return q
	}

	rawUnits, _ := status["route_units"].([]map[string]any)
	hbUnits := make([]map[string]any, 0, len(rawUnits))
	for _, u := range rawUnits {
		uid, _ := u["id"].(string)
		egid, _ := u["egress_id"].(string)
		if !hbRouteUnitRe.MatchString(uid) || !hbIdentifierRe.MatchString(egid) {
			continue
		}
		row := map[string]any{"id": uid, "egress_id": egid}
		if name := clampText(fmt.Sprint(u["name"]), 120); name != "" {
			row["name"] = name
		}
		if rps, _ := u["required_probe_ids"].([]string); len(rps) > 0 {
			row["required_probe_ids"] = filterIDs(rps, 16)
		}
		if sids, _ := u["service_ids"].([]string); len(sids) > 0 {
			row["service_ids"] = filterIDs(sids, 64)
		}
		if st, _ := u["state"].(string); routeStates[st] != "" {
			row["state"] = st
		}
		if dp, _ := u["data_path"].(string); dataPaths[dp] != "" {
			row["data_path"] = dp
		}
		if sg, ok := u["selected_group"].(string); ok && sg != "" {
			row["selected_group"] = clampText(sg, 120)
		}
		if sl, ok := u["selected_leaf"].(string); ok && sl != "" {
			row["selected_leaf"] = clampText(sl, 120)
		}
		if pid, ok := u["provider_id"].(string); ok && hbIdentifierRe.MatchString(pid) {
			row["provider_id"] = pid
		}
		if rid, ok := u["region_id"].(string); ok && hbIdentifierRe.MatchString(rid) {
			row["region_id"] = rid
		}
		if role, ok := u["role"].(string); ok && (role == "primary" || role == "reserve") {
			row["role"] = role
		}
		if fb, ok := u["fallback_route_unit_id"].(string); ok && hbRouteUnitRe.MatchString(fb) {
			row["fallback_route_unit_id"] = fb
		}
		if u["qualification"] != nil {
			row["qualification"] = projectQual(u["qualification"])
		}
		hbUnits = append(hbUnits, row)
	}

	rawServices, _ := status["services"].([]map[string]any)
	hbServices := make([]map[string]any, 0, len(rawServices))
	for _, svc := range rawServices {
		sid, _ := svc["id"].(string)
		if !hbIdentifierRe.MatchString(sid) {
			continue
		}
		row := map[string]any{"id": sid}
		if dn, _ := svc["display_name"].(string); dn != "" {
			row["display_name"] = clampText(dn, 120)
		}
		if bg, _ := svc["business_group"].(string); hbIdentifierRe.MatchString(bg) {
			row["business_group"] = bg
		}
		if eg, _ := svc["egress_id"].(string); hbIdentifierRe.MatchString(eg) {
			row["egress_id"] = eg
		}
		if ruid, ok := svc["route_unit_id"].(string); ok && hbRouteUnitRe.MatchString(ruid) {
			row["route_unit_id"] = ruid
		}
		if pids, _ := svc["probe_ids"].([]string); len(pids) > 0 {
			row["probe_ids"] = filterIDs(pids, 16)
		}
		if st, _ := svc["state"].(string); routeStates[st] != "" {
			row["state"] = st
		}
		if dp, _ := svc["data_path"].(string); dataPaths[dp] != "" {
			row["data_path"] = dp
		}
		if seg, ok := svc["selected_egress_id"].(string); ok && hbIdentifierRe.MatchString(seg) {
			row["selected_egress_id"] = seg
		}
		if sl, ok := svc["selected_leaf"].(string); ok && sl != "" {
			row["selected_leaf"] = clampText(sl, 120)
			row["node_name"] = clampText(sl, 120)
			row["node_id"] = toNodeID(sl)
		}
		if pid, ok := svc["provider_id"].(string); ok && hbIdentifierRe.MatchString(pid) {
			row["provider_id"] = pid
		}
		if rid, ok := svc["region_id"].(string); ok && hbIdentifierRe.MatchString(rid) {
			row["region_id"] = rid
		}
		if role, ok := svc["role"].(string); ok && (role == "primary" || role == "reserve") {
			row["role"] = role
		}
		if svc["qualification"] != nil {
			row["qualification"] = projectQual(svc["qualification"])
		}
		hbServices = append(hbServices, row)
	}

	rawEgresses, _ := status["egresses"].([]map[string]any)
	hbEgresses := make([]map[string]any, 0, len(rawEgresses))
	autoEgressIDs := []string{}
	pausedEgressIDs := []string{}
	for _, eg := range rawEgresses {
		eid, _ := eg["id"].(string)
		if !hbIdentifierRe.MatchString(eid) {
			continue
		}
		row := map[string]any{"id": eid}
		if dn, _ := eg["display_name"].(string); dn != "" {
			row["display_name"] = clampText(dn, 120)
		}
		if ord, ok := eg["display_order"].(int); ok && ord >= 0 {
			row["display_order"] = ord
		}
		if em, _ := eg["mode"].(string); em == "automatic" || em == "manual" {
			row["mode"] = em
			if em == "automatic" {
				autoEgressIDs = append(autoEgressIDs, eid)
			} else {
				pausedEgressIDs = append(pausedEgressIDs, eid)
			}
		}
		if en, ok := eg["enabled"].(bool); ok {
			row["enabled"] = en
		}
		if fb, ok := eg["fallback_egress"].(*string); ok && fb != nil && hbIdentifierRe.MatchString(*fb) {
			row["fallback_egress"] = *fb
		}
		if rids, _ := eg["route_unit_ids"].([]string); len(rids) > 0 {
			validRUs := []string{}
			for _, id := range rids {
				if hbRouteUnitRe.MatchString(id) {
					validRUs = append(validRUs, id)
				}
			}
			row["route_unit_ids"] = validRUs
		}
		if du, ok := eg["default_route_unit_id"].(string); ok && hbRouteUnitRe.MatchString(du) {
			row["default_route_unit_id"] = du
		}
		if st, _ := eg["state"].(string); routeStates[st] != "" {
			row["state"] = st
		}
		if dp, _ := eg["data_path"].(string); dataPaths[dp] != "" {
			row["data_path"] = dp
		}
		if sl, ok := eg["selected_leaf"].(string); ok && sl != "" {
			row["selected_leaf"] = clampText(sl, 120)
			row["node_name"] = clampText(sl, 120)
			row["node_id"] = toNodeID(sl)
		}
		if pid, ok := eg["provider_id"].(string); ok && hbIdentifierRe.MatchString(pid) {
			row["provider_id"] = pid
		}
		if rid, ok := eg["region_id"].(string); ok && hbIdentifierRe.MatchString(rid) {
			row["region_id"] = rid
		}
		if dms, ok := eg["delay_ms"].(int); ok && dms >= 0 && dms <= 600000 {
			row["rtt_ms"] = dms
		}
		if sr, _ := eg["selectable_regions"].([]string); len(sr) > 0 {
			row["selectable_regions"] = filterIDs(sr, 64)
		}
		if um, _ := eg["user_mode"].(string); um == "automatic" || um == "manual_region" || um == "direct" {
			row["user_mode"] = um
		}
		if mr, ok := eg["manual_region_id"].(string); ok && hbIdentifierRe.MatchString(mr) {
			row["manual_region_id"] = mr
		}
		hbEgresses = append(hbEgresses, row)
	}

	rawBGs, _ := status["business_groups"].([]map[string]any)
	hbBGs := make([]map[string]any, 0, len(rawBGs))
	for _, bg := range rawBGs {
		bgid, _ := bg["id"].(string)
		if !hbIdentifierRe.MatchString(bgid) {
			continue
		}
		row := map[string]any{"id": bgid}
		if dn, _ := bg["display_name"].(string); dn != "" {
			row["display_name"] = clampText(dn, 120)
		}
		if ord, ok := bg["display_order"].(int); ok && ord >= 0 {
			row["display_order"] = ord
		}
		if sids, _ := bg["service_ids"].([]string); len(sids) > 0 {
			row["service_ids"] = filterIDs(sids, 64)
		}
		hbBGs = append(hbBGs, row)
	}

	var upTotal, downTotal, upBps, downBps int64
	if mclient, cerr := d.plat.ControllerClient(ctx); cerr == nil && mclient != nil {
		if _, ut, dt, terr := mclient.GetConnectionsSummary(ctx); terr == nil {
			upTotal, downTotal = ut, dt
			if rt != nil && !rt.lastTxAt.IsZero() {
				elapsed := now.Sub(rt.lastTxAt).Seconds()
				if elapsed >= 1 {
					if upTotal >= rt.lastTxUp {
						upBps = int64(float64(upTotal-rt.lastTxUp) / elapsed)
					}
					if downTotal >= rt.lastTxDown {
						downBps = int64(float64(downTotal-rt.lastTxDown) / elapsed)
					}
				}
			}
			if rt != nil {
				rt.lastTxAt = now
				rt.lastTxUp = upTotal
				rt.lastTxDown = downTotal
			}
		}
	}

	subList := d.subs.List()
	subByID := map[string]subscriptions.Source{}
	localSubs := make([]map[string]any, 0, len(subList))
	quotas := make([]map[string]any, 0, len(subList))
	for _, src := range subList {
		subByID[src.ID] = src
		if !hbIdentifierRe.MatchString(src.ID) {
			continue
		}
		name := clampText(nonEmptyStr(src.Name, src.ID), 120)
		item := map[string]any{
			"id":           src.ID,
			"name":         name,
			"display_name": clampText(api.FormatSubscriptionDisplayName(src.Name, src.Alias, src.ID), 160),
			"has_url":      src.URL != "",
			"node_count":   maxInt(src.NodeCount, 0),
		}
		if src.Alias != "" {
			item["alias"] = clampText(src.Alias, 120)
		}
		if src.UserAgent != "" {
			item["user_agent"] = clampText(src.UserAgent, 64)
		}
		if src.Quota.ResetDay != nil && *src.Quota.ResetDay >= 1 && *src.Quota.ResetDay <= 31 {
			item["quota_reset_day"] = *src.Quota.ResetDay
		}
		localSubs = append(localSubs, item)

		qItem := map[string]any{
			"provider":      src.ID,
			"provider_name": clampText(api.FormatSubscriptionDisplayName(src.Name, src.Alias, src.ID), 120),
		}
		if src.Quota.RemainingBytes != nil && *src.Quota.RemainingBytes >= 0 {
			qItem["remaining_bytes"] = *src.Quota.RemainingBytes
		}
		if src.Quota.TotalBytes != nil && *src.Quota.TotalBytes >= 0 {
			qItem["total_bytes"] = *src.Quota.TotalBytes
		}
		if _, hasRem := qItem["remaining_bytes"]; hasRem {
			quotas = append(quotas, qItem)
		}
	}

	rawRegions, _ := status["regions"].([]map[string]any)
	availRegions := make([]map[string]any, 0, len(rawRegions))
	for _, rg := range rawRegions {
		rid, _ := rg["id"].(string)
		if !hbIdentifierRe.MatchString(rid) {
			continue
		}
		cnt, _ := rg["available_count"].(int)
		availRegions = append(availRegions, map[string]any{
			"id":              rid,
			"name":            clampText(fmt.Sprint(rg["display_name"]), 80),
			"available_count": maxInt(cnt, 0),
		})
	}

	// Build strict policy_summary matching validPolicySummary in cloud/src/heartbeat.ts.
	psProviders := make([]map[string]any, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		if !hbIdentifierRe.MatchString(pid) {
			continue
		}
		role := pr.Role
		if role != "reserve" {
			role = "primary"
		}
		billing := pr.Billing
		if billing != "buyout" {
			billing = "subscription"
		}
		src := subByID[pid]
		psProviders = append(psProviders, map[string]any{
			"id":           pid,
			"section":      nonEmptyStr(pr.Section, pid),
			"display_name": clampText(api.FormatSubscriptionDisplayName(src.Name, src.Alias, pid), 120),
			"enabled":      pr.Enabled,
			"role":         role,
			"billing":      billing,
		})
	}
	psEgresses := make([]map[string]any, 0, len(hbEgresses))
	for _, eid := range policy.SortedIDs(p.Egresses) {
		eg := p.Egresses[eid]
		if !hbIdentifierRe.MatchString(eid) {
			continue
		}
		em := eg.Mode
		if em != "manual" {
			em = "automatic"
		}
		regIDs := []string{}
		for _, rid := range policy.SortedIDs(p.Regions) {
			if hbIdentifierRe.MatchString(rid) && (eg.Scope == nil || eg.Scope.Regions == nil || eg.Scope.Regions.Allows(rid, true)) {
				regIDs = append(regIDs, rid)
			}
		}
		item := map[string]any{
			"id":           eid,
			"display_name": clampText(nonEmptyStr(eg.DisplayName, eid), 80),
			"enabled":      eg.Enabled,
			"mode":         em,
			"region_ids":   regIDs,
		}
		if eg.FallbackEgress != nil && hbIdentifierRe.MatchString(*eg.FallbackEgress) {
			item["fallback_egress"] = *eg.FallbackEgress
		}
		psEgresses = append(psEgresses, item)
	}
	psServices := make([]map[string]any, 0, len(hbServices))
	for _, s := range hbServices {
		item := map[string]any{"id": s["id"]}
		for _, k := range []string{"display_name", "business_group", "egress_id", "route_unit_id", "probe_ids"} {
			if v, ok := s[k]; ok {
				item[k] = v
			}
		}
		psServices = append(psServices, item)
	}
	psRules := make([]map[string]any, 0, len(p.RoutingRules))
	for _, r := range p.RoutingRules {
		if r.Kind != "domain_suffix" && r.Kind != "ip_cidr" {
			continue
		}
		val := strings.TrimSpace(r.Value)
		if val == "" {
			continue
		}
		item := map[string]any{"kind": r.Kind, "value": clampText(val, 253)}
		if r.Target == "direct" {
			item["target"] = "direct"
		} else if hbIdentifierRe.MatchString(r.Egress) {
			item["egress"] = r.Egress
		} else {
			continue
		}
		psRules = append(psRules, item)
	}
	selSec := p.Automation.SelectionIntervalSeconds
	if selSec < 300 {
		selSec = 1800
	} else if selSec > 86400 {
		selSec = 86400
	}
	subSec := p.Automation.SubscriptionRefreshIntervalSeconds
	if subSec < 3600 {
		subSec = 43200
	} else if subSec > 604800 {
		subSec = 604800
	}

	managedMode := cfg.ManagedMode
	if managedMode != "cloud" {
		managedMode = "local"
	}

	hb := map[string]any{
		"site_id":          siteID,
		"applied_revision": maxInt(applied.Revision, 0),
		"mode":             mode,
		"route_units":      hbUnits,
		"services":         hbServices,
		"egresses":         hbEgresses,
		"business_groups":  hbBGs,
		"selection": map[string]any{
			"automatic_egress_ids": autoEgressIDs,
			"paused_egress_ids":    pausedEgressIDs,
			"automation_paused":    !p.Automation.Enabled,
		},
		"traffic": map[string]any{
			"upload_bps":     upBps,
			"download_bps":   downBps,
			"upload_bytes":   upTotal,
			"download_bytes": downTotal,
		},
		"quotas":                     quotas,
		"available_regions":          availRegions,
		"local_subscriptions":        localSubs,
		"managed_subscriptions_mode": managedMode,
		"policy_summary": map[string]any{
			"revision":        revStr,
			"providers":       psProviders,
			"egresses":        psEgresses,
			"services":        psServices,
			"business_groups": hbBGs,
			"routing_rules":   psRules,
			"automation": map[string]any{
				"enabled":                               p.Automation.Enabled,
				"selection_interval_seconds":            selSec,
				"subscription_refresh_enabled":          p.Automation.SubscriptionRefreshEnabled,
				"subscription_refresh_interval_seconds": subSec,
				"automation_paused":                     !p.Automation.Enabled,
			},
		},
	}
	if len(receipts) > 0 {
		if len(receipts) > 32 {
			receipts = receipts[len(receipts)-32:]
		}
		hb["command_receipts"] = receipts
	}
	return hb, nil
}

const trueStr = "1"

func clampText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len([]rune(s)) > maxLen {
		r := []rune(s)
		return string(r[:maxLen])
	}
	return s
}

func (d *Daemon) maybeCloudSync(ctx context.Context) {
	cfg, _, _ := d.loadSiteSyncState()
	if cfg.Origin == "" || cfg.SiteID == "" || cfg.DeviceToken == "" {
		return
	}
	rt := d.ensureSiteSyncRuntime()
	if !rt.nextPollAt.IsZero() && time.Now().Before(rt.nextPollAt) {
		return
	}
	_, _ = d.cloudSync(ctx)
}
var _ = sort.Strings

func RunCloudCLI(ctx context.Context, socketPath, stateDir, action string, args []string) ([]byte, int) {
	if socketPath == "" {
		socketPath = DefaultDaemonSocket
	}
	if stateDir == "" {
		stateDir = "/etc/opl-netfleet"
	}
	callDaemon := func(method string, params map[string]any) ([]byte, bool) {
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		cli := UnixHTTPClient(socketPath, 30*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/openwrt/rpc", bytes.NewReader(body))
		if err != nil {
			return nil, false
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := cli.Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		out, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return out, rerr == nil && len(out) > 0
	}

	switch action {
	case "status":
		if out, ok := callDaemon("cloud_get", map[string]any{}); ok {
			return out, 0
		}
		d, err := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-cld-%d.sock", os.Getpid()))})
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		defer d.rec.Close()
		return mustMarshal(map[string]any{"ok": true, "result": d.cloudStatus(ctx)}), 0
	case "sync":
		if out, ok := callDaemon("cloud_sync", map[string]any{}); ok {
			var parsed struct {
				OK bool `json:"ok"`
			}
			if json.Unmarshal(out, &parsed) == nil && parsed.OK {
				return out, 0
			}
			return out, 1
		}
		d, err := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-clds-%d.sock", os.Getpid()))})
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		defer d.rec.Close()
		res, serr := d.cloudSync(ctx)
		if serr != nil {
			return mustMarshal(map[string]any{"ok": false, "error": serr.Error()}), 1
		}
		return mustMarshal(map[string]any{"ok": true, "result": res}), 0
	case "disconnect":
		if out, ok := callDaemon("cloud_disconnect", map[string]any{}); ok {
			return out, 0
		}
		return mustMarshal(map[string]any{"ok": false, "error": "daemon_unavailable"}), 1
	case "enroll":
		params := map[string]any{}
		if len(args) > 0 {
			params["origin"] = args[0]
		}
		if len(args) > 1 {
			params["grant_token"] = args[1]
		}
		if len(args) > 2 {
			params["site_id"] = args[2]
		}
		if out, ok := callDaemon("cloud_enroll", params); ok {
			return out, 0
		}
		return mustMarshal(map[string]any{"ok": false, "error": "daemon_unavailable"}), 1
	default:
		return mustMarshal(map[string]any{"ok": false, "error": "unknown_cloud_action"}), 1
	}
}
