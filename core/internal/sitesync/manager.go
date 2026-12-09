package sitesync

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
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

type syncError string

func (e syncError) Error() string  { return string(e) }
func errInvalid(code string) error { return syncError(code) }

// Options configures a Manager instance.
type Options struct {
	StateDir          string
	BaseDir           string
	RuntimeDir        string
	Adapter           DeviceAdapter
	HTTPClient        *http.Client
	AllowLoopbackHTTP bool
	Clock             func() time.Time
	HostnameFunc      func() string
	ProbeInterval     time.Duration
	ProbeDeadline     time.Duration
}

// Manager implements NetFleet Cloud enrollment, adaptive heartbeat telemetry,
// subscription pool sync/adoption, and remote command execution.
type Manager struct {
	mu                sync.Mutex
	opMu              sync.Mutex
	stateDir          string
	baseDir           string
	runtimeDir        string
	configPath        string
	appliedPath       string
	devicePath        string
	receiptsPath      string
	runtimeReceipt    string
	pollPath          string
	adapter           DeviceAdapter
	client            *http.Client
	allowLoopbackHTTP bool
	clock             func() time.Time
	hostnameFn        func() string
	probeInterval     time.Duration
	probeDeadline     time.Duration
	notifyCh          chan struct{}
}

func NewManager(opts Options) *Manager {
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = "/etc/opl-netfleet"
	}
	baseDir := opts.BaseDir
	if baseDir == "" {
		baseDir = filepath.Join(stateDir, "site-sync")
	}
	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		if stateDir == "/etc/opl-netfleet" {
			runtimeDir = "/var/run/opl-netfleet-site-sync"
		} else {
			runtimeDir = filepath.Join(baseDir, "runtime")
		}
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	hostFn := opts.HostnameFunc
	if hostFn == nil {
		hostFn = func() string {
			h, _ := os.Hostname()
			return h
		}
	}
	probeInt := opts.ProbeInterval
	if probeInt <= 0 {
		probeInt = 3 * time.Second
	}
	probeDL := opts.ProbeDeadline
	if probeDL <= 0 {
		probeDL = 15 * time.Second
	}
	return &Manager{
		stateDir:          stateDir,
		baseDir:           baseDir,
		runtimeDir:        runtimeDir,
		configPath:        filepath.Join(baseDir, "config.json"),
		appliedPath:       filepath.Join(baseDir, "applied.json"),
		devicePath:        filepath.Join(baseDir, "device-id"),
		receiptsPath:      filepath.Join(baseDir, "receipts.json"),
		runtimeReceipt:    filepath.Join(runtimeDir, "receipt.json"),
		pollPath:          filepath.Join(runtimeDir, "poll.json"),
		adapter:           opts.Adapter,
		client:            cli,
		allowLoopbackHTTP: opts.AllowLoopbackHTTP,
		clock:             clock,
		hostnameFn:        hostFn,
		probeInterval:     probeInt,
		probeDeadline:     probeDL,
		notifyCh:          make(chan struct{}, 1),
	}
}

func (m *Manager) SetAdapter(a DeviceAdapter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.adapter = a
}

func (m *Manager) TriggerSync() {
	select {
	case m.notifyCh <- struct{}{}:
	default:
	}
}

func (m *Manager) BaseDir() string { return m.baseDir }

func (m *Manager) ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func (m *Manager) writePrivateBytes(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := m.ensurePrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sync-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (m *Manager) ensureDeviceID() (string, error) {
	if err := m.ensurePrivateDir(m.stateDir); err != nil {
		return "", err
	}
	if err := m.ensurePrivateDir(m.baseDir); err != nil {
		return "", err
	}
	if raw, err := os.ReadFile(m.devicePath); err == nil {
		existing := strings.TrimSpace(string(raw))
		if ValidDeviceID(existing) {
			return existing, nil
		}
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(fmt.Sprintf("%s:%d:", m.hostname(), m.clock().UnixNano())), rnd[:]...))
	id := "dev-" + hex.EncodeToString(sum[:])[:24]
	if err := m.writePrivateBytes(m.devicePath, []byte(id)); err != nil {
		return "", err
	}
	return id, nil
}

func (m *Manager) hostname() string {
	return DefaultSiteName(m.hostnameFn())
}

func (m *Manager) loadConfig() *Config {
	st, err := os.Stat(m.configPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16384 {
		return nil
	}
	b, err := os.ReadFile(m.configPath)
	if err != nil {
		return nil
	}
	var cfg Config
	if json.Unmarshal(b, &cfg) != nil {
		return nil
	}
	if !cfg.Enabled || !ValidOrigin(cfg.Origin, m.allowLoopbackHTTP) || !ValidDeviceToken(cfg.Token) || !ValidSiteID(cfg.SiteID) {
		return nil
	}
	if cfg.Sections == nil {
		cfg.Sections = map[string]string{}
	}
	return &cfg
}

func (m *Manager) loadApplied() *AppliedState {
	b, err := os.ReadFile(m.appliedPath)
	if err != nil {
		return nil
	}
	var st AppliedState
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	return &st
}

// appliedFor keeps revision acknowledgements scoped to their Cloud binding.
func (m *Manager) appliedFor(cfg *Config) AppliedState {
	if state := m.loadApplied(); state != nil && state.SiteID == cfg.SiteID && state.Origin == cfg.Origin {
		state.Revision = max(0, state.Revision)
		state.PolicyRevision = max(0, state.PolicyRevision)
		return *state
	}
	return AppliedState{Origin: cfg.Origin, SiteID: cfg.SiteID}
}

func (m *Manager) loadReceipt() *receiptDisk {
	b, err := os.ReadFile(m.runtimeReceipt)
	if err != nil {
		return nil
	}
	var r receiptDisk
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

func (m *Manager) loadReceipts() []CommandReceipt {
	b, err := os.ReadFile(m.receiptsPath)
	if err != nil {
		return nil
	}
	var list []CommandReceipt
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return list
}

func (m *Manager) appendReceipt(r CommandReceipt) {
	if m.ensurePrivateDir(m.baseDir) != nil {
		return
	}
	existing := m.loadReceipts()
	next := make([]CommandReceipt, 0, len(existing)+1)
	for _, item := range existing {
		if item.ID != "" && item.ID != r.ID {
			next = append(next, item)
		}
	}
	next = append(next, r)
	if len(next) > 32 {
		next = next[len(next)-32:]
	}
	_ = policy.AtomicWriteJSON(m.receiptsPath, next)
}

func (m *Manager) pollIntervalNow(now int64) int {
	b, err := os.ReadFile(m.pollPath)
	if err != nil {
		return 60
	}
	var p pollHintDisk
	if json.Unmarshal(b, &p) == nil && p.IntervalSeconds == 5 && p.Until > now {
		return 5
	}
	return 60
}

func (m *Manager) updatePollHint(interval int, now int64) {
	if m.ensurePrivateDir(m.runtimeDir) != nil {
		return
	}
	if interval == 5 {
		_ = policy.AtomicWriteJSON(m.pollPath, pollHintDisk{IntervalSeconds: 5, Until: now + 95})
	} else if interval > 0 {
		_ = policy.AtomicWriteJSON(m.pollPath, pollHintDisk{IntervalSeconds: 60, Until: 0})
	}
}

func (m *Manager) httpJSON(ctx context.Context, method, origin, path string, body any, bearer string) (int, []byte, error) {
	return m.httpJSONLimit(ctx, method, origin, path, body, bearer, 262144)
}

func (m *Manager) httpJSONLimit(ctx context.Context, method, origin, path string, body any, bearer string, maxBytes int64) (int, []byte, error) {
	if bearer != "" && !ValidBearer(bearer) {
		return 0, nil, errInvalid("invalid_bearer")
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(origin, "/")+path, r)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return resp.StatusCode, nil, errInvalid("response_too_large")
	}
	return resp.StatusCode, raw, nil
}

// Status returns a secret-free status projection of the Cloud site-sync binding.
func (m *Manager) Status(ctx context.Context) StatusSnapshot {
	cfg := m.loadConfig()
	localCount := 0
	m.mu.Lock()
	adapter := m.adapter
	m.mu.Unlock()
	if adapter != nil {
		localCount = len(adapter.ListSubscriptions())
	}
	host := m.hostname()
	if cfg == nil {
		return StatusSnapshot{
			Configured:             false,
			Connected:              false,
			Hostname:               host,
			LocalSubscriptionCount: localCount,
			PollIntervalSeconds:    60,
		}
	}
	applied := m.appliedFor(cfg)
	receipt := m.loadReceipt()
	allReceipts := m.loadReceipts()
	var recent []CommandReceipt
	if len(allReceipts) > 5 {
		recent = append([]CommandReceipt(nil), allReceipts[len(allReceipts)-5:]...)
	} else if len(allReceipts) > 0 {
		recent = append([]CommandReceipt(nil), allReceipts...)
	}
	managedMode := cfg.ManagedSubscriptionsMode
	if managedMode == "" {
		if applied.Revision > 0 {
			managedMode = "cloud"
		} else {
			managedMode = "local"
		}
	}
	siteName := cfg.Name
	if siteName == "" {
		siteName = cfg.SiteID
	}
	out := StatusSnapshot{
		Configured:               true,
		Connected:                true,
		Origin:                   cfg.Origin,
		SiteID:                   cfg.SiteID,
		Name:                     siteName,
		DeviceID:                 cfg.DeviceID,
		Hostname:                 host,
		AutoSections:             cfg.AutoSections,
		AppliedRevision:          applied.Revision,
		AppliedPolicyRevision:    applied.PolicyRevision,
		ManagedSubscriptionsMode: managedMode,
		LocalSubscriptionCount:   localCount,
		PollIntervalSeconds:      m.pollIntervalNow(m.clock().Unix()),
		RecentReceipts:           recent,
	}
	if receipt != nil {
		out.DesiredRevision = receipt.DesiredRevision
		out.DesiredPolicyRevision = receipt.DesiredPolicyRevision
		if receipt.AttemptedAt > 0 {
			ts := receipt.AttemptedAt
			out.LastAttemptedAt = &ts
		}
		okVal := receipt.OK
		out.LastOK = &okVal
		if receipt.Error != "" {
			errVal := receipt.Error
			out.LastError = &errVal
		}
	}
	return out
}

// Enroll pairs this device with NetFleet Cloud using either:
//  1. A short-lived Ed25519 grant_token + origin (headless SSH flow);
//  2. OPL Cloud email + password (+ optional TOTP) discovery against cloud.medopl.com;
//  3. Explicit self-hosted origin + email + password.
func (m *Manager) Enroll(ctx context.Context, req EnrollRequest) (EnrollResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	directOrigin := strings.TrimRight(strings.TrimSpace(req.Origin), "/")
	cloudOrigin := strings.TrimRight(strings.TrimSpace(req.CloudOrigin), "/")
	grantToken := strings.TrimSpace(req.GrantToken)
	email := strings.TrimSpace(req.Email)
	password := req.Password
	totp := strings.TrimSpace(req.TOTPCode)
	siteID := strings.TrimSpace(req.SiteID)
	siteName := strings.TrimSpace(req.Name)
	deviceClass := strings.TrimSpace(req.DeviceClass)
	if deviceClass != "" && deviceClass != "router" && deviceClass != "desktop" && deviceClass != "mobile" {
		return EnrollResult{}, errInvalid("invalid_device_class")
	}
	if siteName == "" {
		siteName = m.hostname()
	}

	if hasControl(siteName) || len(siteName) > 120 {
		return EnrollResult{}, errInvalid("invalid_site_name")
	}
	if siteID != "" && !ValidSiteID(siteID) {
		return EnrollResult{}, errInvalid("invalid_site_id")
	}
	if totp != "" && (len(totp) > 16 || !ValidTOTP(totp)) {
		return EnrollResult{}, errInvalid("invalid_totp_code")
	}

	devID, err := m.ensureDeviceID()
	if err != nil {
		return EnrollResult{}, errInvalid("unsafe_sync_storage")
	}

	existing := m.loadConfig()
	var origin string
	var statusCode int
	var rawResp []byte
	var reqErr error

	switch {
	case grantToken != "":
		if !ValidBearer(grantToken) {
			return EnrollResult{}, errInvalid("invalid_grant_token")
		}
		if directOrigin == "" || !ValidOrigin(directOrigin, m.allowLoopbackHTTP) {
			return EnrollResult{}, errInvalid("invalid_cloud_origin")
		}
		origin = directOrigin
		body := map[string]any{"name": siteName, "device_id": devID}
		if siteID != "" {
			body["site_id"] = siteID
		}
		if deviceClass != "" {
			body["device_class"] = deviceClass
		}
		statusCode, rawResp, reqErr = m.httpJSON(ctx, http.MethodPost, origin, "/api/v1/agent/enroll", body, grantToken)
	case directOrigin != "":
		if email == "" || len(email) > 254 || password == "" || len(password) > 512 {
			return EnrollResult{}, errInvalid("credentials_required")
		}
		if !ValidOrigin(directOrigin, m.allowLoopbackHTTP) {
			return EnrollResult{}, errInvalid("invalid_cloud_origin")
		}
		origin = directOrigin
		body := map[string]any{"email": email, "password": password, "name": siteName, "device_id": devID}
		if siteID != "" {
			body["site_id"] = siteID
		}
		if deviceClass != "" {
			body["device_class"] = deviceClass
		}
		statusCode, rawResp, reqErr = m.httpJSON(ctx, http.MethodPost, origin, "/api/v1/agent/enroll", body, "")
		password = ""
		delete(body, "password")
	default:
		if email == "" || len(email) > 254 || password == "" || len(password) > 512 {
			return EnrollResult{}, errInvalid("credentials_required")
		}
		discovery := cloudOrigin
		if discovery == "" {
			discovery = DefaultCloudOrigin
		}
		if !ValidOrigin(discovery, m.allowLoopbackHTTP) {
			return EnrollResult{}, errInvalid("invalid_cloud_origin")
		}
		grantReq := map[string]any{
			"email":    email,
			"password": password,
			"service":  "netfleet_cloud",
			"scope":    "device:enroll",
		}
		if totp != "" {
			grantReq["totp_code"] = totp
		}
		gCode, gRaw, gErr := m.httpJSON(ctx, http.MethodPost, discovery, "/api/v2/client/service-grant", grantReq, "")
		password = ""
		delete(grantReq, "password")
		if gErr != nil || gCode == 0 {
			return EnrollResult{}, errInvalid("cloud_discovery_unreachable")
		}
		var gd struct {
			Enabled     bool   `json:"enabled"`
			Origin      string `json:"origin"`
			GrantToken  string `json:"grant_token"`
			Requires2FA bool   `json:"requires_2fa"`
			Code        string `json:"code"`
			Error       string `json:"error"`
		}
		_ = json.Unmarshal(gRaw, &gd)
		gCodeErr := firstNonEmpty(gd.Code, gd.Error)
		switch gCode {
		case http.StatusUnauthorized:
			return EnrollResult{}, errInvalid("enroll_unauthorized")
		case http.StatusForbidden:
			if gCodeErr == "service_not_entitled" {
				return EnrollResult{}, errInvalid("service_not_entitled")
			}
			return EnrollResult{}, errInvalid("enroll_forbidden")
		case http.StatusTooManyRequests:
			return EnrollResult{}, errInvalid("rate_limited")
		}
		if gCode == http.StatusOK && gd.Requires2FA {
			return EnrollResult{}, errInvalid("requires_2fa")
		}
		if gCode != http.StatusOK || !gd.Enabled || !ValidBearer(gd.GrantToken) {
			return EnrollResult{}, errInvalid(firstNonEmpty(gCodeErr, "enroll_rejected"))
		}
		dispatched := strings.TrimRight(strings.TrimSpace(gd.Origin), "/")
		if !ValidDispatchedOrigin(dispatched, m.allowLoopbackHTTP) {
			return EnrollResult{}, errInvalid("invalid_dispatched_origin")
		}
		origin = dispatched
		body := map[string]any{"name": siteName, "device_id": devID}
		if siteID != "" {
			body["site_id"] = siteID
		}
		if deviceClass != "" {
			body["device_class"] = deviceClass
		}
		statusCode, rawResp, reqErr = m.httpJSON(ctx, http.MethodPost, origin, "/api/v1/agent/enroll", body, gd.GrantToken)
	}

	if reqErr != nil || statusCode == 0 {
		return EnrollResult{}, errInvalid("cloud_unreachable")
	}
	var enrollResp struct {
		OK          bool   `json:"ok"`
		SiteID      string `json:"site_id"`
		Name        string `json:"name"`
		Revision    int    `json:"revision"`
		DeviceToken string `json:"device_token"`
		Enrolled    string `json:"enrolled"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(rawResp, &enrollResp)
	switch statusCode {
	case http.StatusUnauthorized:
		return EnrollResult{}, errInvalid("enroll_unauthorized")
	case http.StatusForbidden:
		return EnrollResult{}, errInvalid(firstNonEmpty(enrollResp.Error, "enroll_forbidden"))
	case http.StatusConflict:
		return EnrollResult{}, errInvalid(firstNonEmpty(enrollResp.Error, "site_conflict"))
	}
	if statusCode != http.StatusOK || !enrollResp.OK || !ValidSiteID(enrollResp.SiteID) || !ValidDeviceToken(enrollResp.DeviceToken) {
		return EnrollResult{}, errInvalid(firstNonEmpty(enrollResp.Error, "enroll_rejected"))
	}

	finalName := strings.TrimSpace(enrollResp.Name)
	if finalName == "" {
		finalName = siteName
	}
	sections := map[string]string{}
	managedMode := ""
	if existing != nil && existing.SiteID == enrollResp.SiteID && existing.Origin == origin {
		sections = existing.Sections
		managedMode = existing.ManagedSubscriptionsMode
	}
	next := Config{
		Enabled:                  true,
		Origin:                   origin,
		SiteID:                   enrollResp.SiteID,
		Name:                     finalName,
		DeviceID:                 devID,
		Token:                    enrollResp.DeviceToken,
		AutoSections:             true,
		Sections:                 sections,
		ManagedSubscriptionsMode: managedMode,
	}
	if err := policy.AtomicWriteJSON(m.configPath, next); err != nil {
		return EnrollResult{}, errInvalid("config_write_failed")
	}
	m.TriggerSync()
	enrolledState := enrollResp.Enrolled
	if enrolledState == "" {
		enrolledState = "created"
	}
	return EnrollResult{
		Connected: true,
		Origin:    origin,
		SiteID:    next.SiteID,
		Name:      next.Name,
		DeviceID:  devID,
		Revision:  enrollResp.Revision,
		Enrolled:  enrolledState,
	}, nil
}

// Bind stores a pre-issued device_token directly without interactive login.
func (m *Manager) Bind(ctx context.Context, req BindRequest) (EnrollResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	_ = ctx
	origin := strings.TrimRight(strings.TrimSpace(req.Origin), "/")
	siteID := strings.TrimSpace(req.SiteID)
	token := strings.TrimSpace(req.DeviceToken)
	siteName := strings.TrimSpace(req.Name)
	if siteName == "" {
		siteName = m.hostname()
	}
	if !ValidOrigin(origin, m.allowLoopbackHTTP) {
		return EnrollResult{}, errInvalid("invalid_cloud_origin")
	}
	if !ValidSiteID(siteID) {
		return EnrollResult{}, errInvalid("invalid_site_id")
	}
	if !ValidDeviceToken(token) {
		return EnrollResult{}, errInvalid("invalid_device_token")
	}
	if hasControl(siteName) || len(siteName) > 120 {
		return EnrollResult{}, errInvalid("invalid_site_name")
	}
	devID, err := m.ensureDeviceID()
	if err != nil {
		return EnrollResult{}, errInvalid("unsafe_sync_storage")
	}
	autoSec := true
	if req.AutoSections != nil {
		autoSec = *req.AutoSections
	}
	sections := map[string]string{}
	if req.Sections != nil {
		sections = req.Sections
	} else if existing := m.loadConfig(); existing != nil && existing.SiteID == siteID && existing.Origin == origin {
		sections = existing.Sections
	}
	next := Config{
		Enabled:      true,
		Origin:       origin,
		SiteID:       siteID,
		Name:         siteName,
		DeviceID:     devID,
		Token:        token,
		AutoSections: autoSec,
		Sections:     sections,
	}
	if err := policy.AtomicWriteJSON(m.configPath, next); err != nil {
		return EnrollResult{}, errInvalid("config_write_failed")
	}
	m.TriggerSync()
	return EnrollResult{
		Connected: true,
		Origin:    origin,
		SiteID:    siteID,
		Name:      siteName,
		DeviceID:  devID,
		Revision:  0,
		Enrolled:  "bound",
	}, nil
}

// Disconnect unenrolls this site on NetFleet Cloud (best-effort) and clears local sync state.
func (m *Manager) Disconnect(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if cfg := m.loadConfig(); cfg != nil {
		_, _, _ = m.httpJSON(ctx, http.MethodPost, cfg.Origin, "/api/v1/agent/unenroll", nil, cfg.Token)
	}
	for _, p := range []string{m.configPath, m.appliedPath, m.receiptsPath, m.runtimeReceipt, m.pollPath} {
		_ = os.Remove(p)
	}
	return nil
}

// Adopt uploads local HTTPS subscriptions into the user's encrypted Cloud pool.
func (m *Manager) Adopt(ctx context.Context) (AdoptResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	cfg := m.loadConfig()
	if cfg == nil {
		return AdoptResult{}, errInvalid("site_sync_not_connected")
	}
	ids, rev, err := m.adoptLocked(ctx, cfg)
	if err != nil {
		return AdoptResult{}, err
	}
	_, _ = m.syncLocked(ctx, false)
	return AdoptResult{
		AdoptedIDs: ids,
		Revision:   rev,
		Status:     m.Status(ctx),
	}, nil
}

func (m *Manager) adoptLocked(ctx context.Context, cfg *Config) ([]string, int, error) {
	m.mu.Lock()
	adapter := m.adapter
	m.mu.Unlock()
	if adapter == nil {
		return nil, 0, errInvalid("subscriptions_unreadable")
	}
	locals := adapter.ListSubscriptions()
	items := make([]map[string]any, 0, len(locals))
	sentIDs := make([]string, 0, len(locals))
	for _, s := range locals {
		if len(items) == 16 {
			break
		}
		if !ValidLocalSourceID(s.ID) || !ValidHTTPSURL(s.URL, m.allowLoopbackHTTP) {
			continue
		}
		row := map[string]any{
			"id":   s.ID,
			"name": firstNonEmpty(strings.TrimSpace(s.Name), s.ID),
			"url":  s.URL,
		}
		if alias := strings.TrimSpace(s.Alias); alias != "" {
			row["alias"] = alias
		}
		if ua := strings.TrimSpace(s.UserAgent); ua != "" {
			row["user_agent"] = ua
		}
		if ValidHTTPSURL(s.InfoURL, m.allowLoopbackHTTP) {
			row["info_url"] = s.InfoURL
		}
		if s.Quota.ResetDay != nil && *s.Quota.ResetDay >= 1 && *s.Quota.ResetDay <= 31 {
			row["quota_reset_day"] = *s.Quota.ResetDay
		}
		items = append(items, row)
		sentIDs = append(sentIDs, s.ID)
	}
	if len(items) == 0 {
		return nil, 0, errInvalid("no_adoptable_subscriptions")
	}
	code, raw, err := m.httpJSON(ctx, http.MethodPost, cfg.Origin, "/api/v1/agent/adopt-subscriptions", map[string]any{"subscriptions": items}, cfg.Token)
	if err != nil || code != http.StatusOK {
		var errResp struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errResp)
		return nil, 0, errInvalid(firstNonEmpty(errResp.Error, "adopt_failed"))
	}
	var resp struct {
		OK         bool     `json:"ok"`
		AdoptedIDs []string `json:"adopted_ids"`
		Revision   int      `json:"revision"`
		Error      string   `json:"error"`
	}
	if json.Unmarshal(raw, &resp) != nil || !resp.OK {
		return nil, 0, errInvalid(firstNonEmpty(resp.Error, "adopt_failed"))
	}
	next := *cfg
	if next.Sections == nil {
		next.Sections = map[string]string{}
	}
	for i := 0; i < len(resp.AdoptedIDs) && i < len(sentIDs); i++ {
		next.Sections[resp.AdoptedIDs[i]] = sentIDs[i]
	}
	next.ManagedSubscriptionsMode = "cloud"
	_ = policy.AtomicWriteJSON(m.configPath, next)
	applied := m.appliedFor(cfg)
	applied.Revision = resp.Revision
	if err := policy.AtomicWriteJSON(m.appliedPath, applied); err != nil {
		return nil, 0, errInvalid("applied_state_write_failed")
	}
	return resp.AdoptedIDs, resp.Revision, nil
}

// SyncOnce executes a single Cloud heartbeat, subscription sync, and command batch.
func (m *Manager) SyncOnce(ctx context.Context) (SyncResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.syncLocked(ctx, true)
}

func (m *Manager) syncLocked(ctx context.Context, executeCommands bool) (SyncResult, error) {
	cfg := m.loadConfig()
	if cfg == nil {
		return SyncResult{OK: true, State: "disabled"}, nil
	}
	if err := m.ensurePrivateDir(m.runtimeDir); err != nil {
		return SyncResult{OK: false, Error: "unsafe_sync_state"}, errInvalid("unsafe_sync_state")
	}
	m.mu.Lock()
	adapter := m.adapter
	m.mu.Unlock()
	if adapter == nil {
		return SyncResult{OK: false, Error: "status_unavailable"}, errInvalid("status_unavailable")
	}

	now := m.clock()
	nowEpoch := now.Unix()
	earlier := m.loadReceipt()
	var prevSample *TrafficSample
	if earlier != nil {
		prevSample = earlier.Traffic
	}
	applied := m.appliedFor(cfg)

	totals, _ := adapter.TrafficTotals(ctx)
	var sample TrafficSample
	sample.At = nowEpoch
	if totals != nil {
		ub, db := totals.UploadBytes, totals.DownloadBytes
		sample.UploadBytes = &ub
		sample.DownloadBytes = &db
	}

	statusSnap := adapter.StatusSnapshot(ctx)
	if len(statusSnap) == 0 {
		res := SyncResult{OK: false, Error: "status_unavailable", AttemptedAt: nowEpoch}
		_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{OK: false, Error: res.Error, Traffic: &sample, AttemptedAt: nowEpoch})
		return res, errInvalid(res.Error)
	}
	cfgSnap := adapter.ConfigSnapshot(ctx)
	localSubs := adapter.ListSubscriptions()
	receipts := m.loadReceipts()
	event := deriveHeartbeatEvent(statusSnap, adapter.RecentEvents())
	managedMode := cfg.ManagedSubscriptionsMode
	if managedMode == "" {
		if applied.Revision > 0 {
			managedMode = "cloud"
		} else {
			managedMode = "local"
		}
	}

	hbPayload := ProjectHeartbeat(cfg.SiteID, applied.Revision, statusSnap, cfgSnap, localSubs, totals, prevSample, now, cfg.Token, event, receipts, managedMode)
	hbPayload.AppliedPolicyRevision = applied.PolicyRevision
	code, rawResp, reqErr := m.httpJSON(ctx, http.MethodPost, cfg.Origin, "/api/v1/agent/heartbeat", hbPayload, cfg.Token)
	var hbResp heartbeatResponse
	if reqErr == nil {
		_ = json.Unmarshal(rawResp, &hbResp)
	}
	if reqErr != nil || code != http.StatusOK || !hbResp.OK || hbResp.DesiredRevision < 0 {
		res := SyncResult{OK: false, Error: "heartbeat_failed", AttemptedAt: nowEpoch}
		_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{OK: false, Error: res.Error, Traffic: &sample, AttemptedAt: nowEpoch})
		return res, errInvalid(res.Error)
	}
	m.updatePollHint(hbResp.PollIntervalSeconds, nowEpoch)

	desired := hbResp.DesiredRevision
	subsChanged := false
	if desired != applied.Revision {
		subCode, subRaw, subErr := m.httpJSON(ctx, http.MethodGet, cfg.Origin, "/api/v1/agent/subscriptions", nil, cfg.Token)
		if subErr != nil || subCode != http.StatusOK {
			res := SyncResult{OK: false, Error: "subscription_response_rejected", DesiredRevision: &desired, AttemptedAt: nowEpoch}
			_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{OK: false, Error: res.Error, DesiredRevision: &desired, Traffic: &sample, AttemptedAt: nowEpoch})
			return res, errInvalid(res.Error)
		}
		sources, authoritative, verr := ValidateSubscriptionsResponse(subRaw, desired, cfg.Sections, cfg.AutoSections, m.allowLoopbackHTTP)
		if verr != nil {
			res := SyncResult{OK: false, Error: "subscription_response_rejected", DesiredRevision: &desired, AttemptedAt: nowEpoch}
			_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{OK: false, Error: res.Error, DesiredRevision: &desired, Traffic: &sample, AttemptedAt: nowEpoch})
			return res, verr
		}
		if serr := adapter.SyncSubscriptions(ctx, sources, authoritative); serr != nil {
			res := SyncResult{OK: false, Error: "subscription_apply_failed", DesiredRevision: &desired, AttemptedAt: nowEpoch}
			_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{OK: false, Error: res.Error, DesiredRevision: &desired, Traffic: &sample, AttemptedAt: nowEpoch})
			return res, serr
		}
		subsChanged = true
		applied.Revision = desired
		if err := policy.AtomicWriteJSON(m.appliedPath, applied); err != nil {
			return SyncResult{OK: false, Error: "applied_state_write_failed", DesiredRevision: &desired, AttemptedAt: nowEpoch}, err
		}
		if authoritative && cfg.ManagedSubscriptionsMode != "cloud" {
			updatedCfg := *cfg
			updatedCfg.ManagedSubscriptionsMode = "cloud"
			_ = policy.AtomicWriteJSON(m.configPath, updatedCfg)
			cfg = &updatedCfg
		}
	}

	if ValidBundleVersion(hbResp.DesiredRuleBundleVersion) {
		curVer := firstNonEmpty(hbPayload.AppliedRuleBundleVersion, applied.RuleBundleVersion)
		if hbResp.DesiredRuleBundleVersion != curVer {
			if rbAdapter, ok := adapter.(RuleBundleAdapter); ok {
				if err := m.syncRuleBundle(ctx, cfg, rbAdapter, &applied, hbResp.DesiredRuleBundleVersion); err == nil && executeCommands {
					m.TriggerSync()
				}
			}
		}
	}

	var desiredPolicy *int
	fleetPolicyFailed := false
	if hbResp.DesiredPolicyRevision > 0 {
		desiredPolicy = &hbResp.DesiredPolicyRevision
		if *desiredPolicy != applied.PolicyRevision {
			if err := m.syncFleetPolicy(ctx, cfg, adapter, &applied, *desiredPolicy); err != nil {
				fleetPolicyFailed = true
				m.appendReceipt(CommandReceipt{
					ID:         fmt.Sprintf("fleet-policy-%d", *desiredPolicy),
					Kind:       "apply_policy",
					OK:         false,
					Error:      "fleet_policy_apply_failed",
					FinishedAt: m.clock().UTC().Format(time.RFC3339),
				})
			} else if executeCommands {
				m.TriggerSync()
			}
		}
	} else if subsChanged {
		if tsa, ok := adapter.(TrustedSSIDsAdapter); ok {
			_ = m.syncTrustedSSIDsOnly(ctx, cfg, tsa)
		}
	}

	executedAny := false
	if executeCommands && len(hbResp.PendingCommands) > 0 {
		for _, cmd := range hbResp.PendingCommands {
			if !ValidCommandID(cmd.ID) || !validCmdKinds[cmd.Kind] {
				continue
			}
			if receiptSeen(receipts, cmd.ID) {
				continue
			}
			okCmd, errCode, detail := m.executeCommand(ctx, cfg, adapter, cmd)
			rec := CommandReceipt{
				ID:         cmd.ID,
				Kind:       cmd.Kind,
				OK:         okCmd,
				Error:      SanitizeDisplayText(errCode, 120),
				Detail:     detail,
				FinishedAt: m.clock().UTC().Format(time.RFC3339),
			}
			m.appendReceipt(rec)
			_, _, _ = m.httpJSON(ctx, http.MethodPost, cfg.Origin, "/api/v1/agent/command-receipt", rec, cfg.Token)
			receipts = m.loadReceipts()
			if reloaded := m.loadConfig(); reloaded != nil {
				cfg = reloaded
			}
			executedAny = true
		}
	}

	if executedAny && !fleetPolicyFailed {
		if follow, ferr := m.syncLocked(ctx, false); ferr == nil && follow.OK {
			return follow, nil
		}
	}
	res := SyncResult{OK: !fleetPolicyFailed, DesiredRevision: &desired, AttemptedAt: nowEpoch}
	if fleetPolicyFailed {
		res.Error = "fleet_policy_apply_failed"
	}
	_ = policy.AtomicWriteJSON(m.runtimeReceipt, receiptDisk{
		OK: res.OK, Error: res.Error, DesiredRevision: &desired, DesiredPolicyRevision: desiredPolicy,
		Traffic: &sample, AttemptedAt: nowEpoch,
	})
	if fleetPolicyFailed {
		return res, errInvalid(res.Error)
	}
	return res, nil
}

func (m *Manager) syncRuleBundle(ctx context.Context, cfg *Config, rbAdapter RuleBundleAdapter, applied *AppliedState, desiredVer string) error {
	path := "/api/v1/agent/rule-bundle?version=" + desiredVer
	code, raw, err := m.httpJSONLimit(ctx, http.MethodGet, cfg.Origin, path, nil, cfg.Token, 8<<20)
	var resp agentRuleBundleResponse
	if err != nil || code != http.StatusOK || json.Unmarshal(raw, &resp) != nil || !resp.OK ||
		resp.BundleVersion != desiredVer || resp.BundleJSON == "" || resp.SignatureUsign == "" {
		return errInvalid("rule_bundle_response_rejected")
	}
	if ValidHex64(resp.SHA256) {
		sum := sha256.Sum256([]byte(resp.BundleJSON))
		if hex.EncodeToString(sum[:]) != resp.SHA256 {
			return errInvalid("rule_bundle_digest_mismatch")
		}
	}
	if err := rbAdapter.ApplySignedRuleBundle(ctx, []byte(resp.BundleJSON), resp.SignatureUsign, nil, cfg.Origin, cfg.Token); err != nil {
		return err
	}
	applied.RuleBundleVersion = desiredVer
	return policy.AtomicWriteJSON(m.appliedPath, *applied)
}

func (m *Manager) syncTrustedSSIDsOnly(ctx context.Context, cfg *Config, tsa TrustedSSIDsAdapter) error {
	code, raw, err := m.httpJSON(ctx, http.MethodGet, cfg.Origin, "/api/v1/agent/policy", nil, cfg.Token)
	var response agentPolicyResponse
	if err != nil || code != http.StatusOK || json.Unmarshal(raw, &response) != nil || len(response.TrustedSSIDs) == 0 {
		return err
	}
	return tsa.ApplyTrustedSSIDs(ctx, response.TrustedSSIDs)
}

func (m *Manager) syncFleetPolicy(ctx context.Context, cfg *Config, adapter DeviceAdapter, applied *AppliedState, desired int) error {
	code, raw, err := m.httpJSON(ctx, http.MethodGet, cfg.Origin, "/api/v1/agent/policy", nil, cfg.Token)
	var response agentPolicyResponse
	if err != nil || code != http.StatusOK || json.Unmarshal(raw, &response) != nil ||
		response.Revision != desired || response.Policy == nil || response.Policy.Revision != desired {
		return errInvalid("fleet_policy_response_rejected")
	}
	if err := adapter.ApplyFleetPolicy(ctx, *response.Policy); err != nil {
		return err
	}
	if len(response.TrustedSSIDs) > 0 {
		if tsa, ok := adapter.(TrustedSSIDsAdapter); ok {
			_ = tsa.ApplyTrustedSSIDs(ctx, response.TrustedSSIDs)
		}
	}
	applied.PolicyRevision = desired
	return policy.AtomicWriteJSON(m.appliedPath, *applied)
}

func (m *Manager) executeCommand(ctx context.Context, cfg *Config, adapter DeviceAdapter, cmd RemoteCommand) (bool, string, map[string]any) {
	switch cmd.Kind {
	case "adopt_local_subscriptions":
		ids, rev, err := m.adoptLocked(ctx, cfg)
		if err != nil {
			return false, err.Error(), nil
		}
		return true, "", map[string]any{"adopted_ids": ids, "revision": rev}
	case "select_exit":
		egressID := firstNonEmpty(str(cmd.Payload["egress_id"]), str(cmd.Payload["capability"]))
		mode := str(cmd.Payload["mode"])
		regionID := str(cmd.Payload["region_id"])
		if !ValidIdentifier(egressID) || (mode != "automatic" && mode != "region" && mode != "direct") {
			return false, "invalid_exit_selection", nil
		}
		if mode == "region" && !ValidIdentifier(regionID) {
			return false, "invalid_exit_selection", nil
		}
		if err := adapter.SelectExit(ctx, egressID, mode, regionID); err != nil {
			return false, err.Error(), nil
		}
		return true, "", map[string]any{"egress_id": egressID, "mode": mode}
	case "service_card_set":
		sca, ok := adapter.(ServiceCardAdapter)
		if !ok {
			return false, "unsupported_command", nil
		}
		id := str(cmd.Payload["id"])
		if id == "" {
			id = str(cmd.Payload["service_id"])
		}
		if !ValidIdentifier(id) {
			return false, "invalid_service_id", nil
		}
		raw, err := json.Marshal(cmd.Payload)
		if err != nil {
			return false, "invalid_service_card_payload", nil
		}
		var mut policy.ServiceCardMutation
		if json.Unmarshal(raw, &mut) != nil {
			return false, "invalid_service_card_payload", nil
		}
		if mut.TargetMode == "" {
			mut.TargetMode = str(cmd.Payload["target"])
		}
		if mut.Region == "" {
			mut.Region = str(cmd.Payload["region_id"])
		}
		if rt, ok := cmd.Payload["reset_trunk"].(bool); ok && rt && mut.BaseTrunk == "" {
			mut.BaseTrunk = "preset"
		}
		if err := sca.SetServiceCard(ctx, id, mut); err != nil {
			return false, err.Error(), nil
		}
		return true, "", map[string]any{"service_id": id, "activation": mut.Activation}
	case "apply_policy":
		raw, err := json.Marshal(cmd.Payload)
		if err != nil {
			return false, "invalid_policy_payload", nil
		}
		var patch CloudPolicyPatch
		if json.Unmarshal(raw, &patch) != nil {
			return false, "invalid_policy_payload", nil
		}
		if err := adapter.ApplyCloudPolicy(ctx, patch); err != nil {
			return false, err.Error(), nil
		}
		return true, "", nil
	case "refresh_subscriptions":
		if err := adapter.RefreshSubscriptions(ctx); err != nil {
			return false, err.Error(), nil
		}
		return true, "", nil
	case "run_selection":
		if err := adapter.RunSelection(ctx); err != nil {
			return false, err.Error(), nil
		}
		return true, "", nil
	case "check_software_update":
		sua, ok := adapter.(SoftwareUpdateAdapter)
		if !ok {
			return false, "unsupported_command", nil
		}
		res, err := sua.CheckSoftwareUpdate(ctx)
		if err != nil {
			return false, err.Error(), nil
		}
		avail := str(res["available_version"])
		if avail == "" {
			if updMap, _ := res["updater"].(map[string]any); updMap != nil {
				avail = str(updMap["available_version"])
			}
		}
		return true, "", map[string]any{"available_version": avail}
	case "apply_software_update":
		sua, ok := adapter.(SoftwareUpdateAdapter)
		if !ok {
			return false, "unsupported_command", nil
		}
		comp := firstNonEmpty(str(cmd.Payload["component"]), "netfleet")
		ver := str(cmd.Payload["version"])
		res, err := sua.ApplySoftwareUpdate(ctx, comp, ver)
		if err != nil {
			return false, err.Error(), nil
		}
		detail := map[string]any{"component": comp}
		if ver != "" {
			detail["target"] = ver
		}
		if started, ok := res["started"].(bool); ok {
			detail["started"] = started
		}
		return true, "", detail
	case "set_mode":
		target := str(cmd.Payload["mode"])
		if target != "netfleet" && target != "mihomo" && target != "openwrt" {
			return false, "invalid_operating_mode", nil
		}
		allowOffline, _ := cmd.Payload["allow_offline_disconnect"].(bool)
		before := firstNonEmpty(str(adapter.StatusSnapshot(ctx)["operating_mode"]), "netfleet")
		if target == before {
			return true, "", map[string]any{"mode": before, "unchanged": true}
		}
		if err := adapter.SetMode(ctx, target); err != nil {
			return false, err.Error(), nil
		}
		if target == "netfleet" {
			return true, "", map[string]any{"mode": "netfleet", "before_mode": before}
		}
		if m.probeCloudReachable(ctx, cfg, adapter) {
			return true, "", map[string]any{"mode": target, "before_mode": before, "cloud_probe": "ok"}
		}
		if allowOffline {
			return true, "", map[string]any{"mode": target, "before_mode": before, "offline_allowed": true}
		}
		_ = adapter.SetMode(ctx, before)
		return false, "mode_switch_cloud_unreachable_rolled_back", map[string]any{"requested_mode": target, "restored_mode": before}
	default:
		return false, "unsupported_command", nil
	}
}

func (m *Manager) probeCloudReachable(ctx context.Context, cfg *Config, adapter DeviceAdapter) bool {
	deadline := m.clock().Add(m.probeDeadline)
	for {
		snap := adapter.StatusSnapshot(ctx)
		if len(snap) > 0 {
			applied := m.appliedFor(cfg)
			totals, _ := adapter.TrafficTotals(ctx)
			hb := ProjectHeartbeat(cfg.SiteID, applied.Revision, snap, adapter.ConfigSnapshot(ctx), adapter.ListSubscriptions(), totals, nil, m.clock(), cfg.Token, "", m.loadReceipts(), cfg.ManagedSubscriptionsMode)
			hb.AppliedPolicyRevision = applied.PolicyRevision
			code, raw, err := m.httpJSON(ctx, http.MethodPost, cfg.Origin, "/api/v1/agent/heartbeat", hb, cfg.Token)
			var resp heartbeatResponse
			if err == nil && code == http.StatusOK && json.Unmarshal(raw, &resp) == nil && resp.OK {
				return true
			}
		}
		if !m.clock().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(m.probeInterval):
		}
	}
}

// Loop periodically runs Cloud heartbeats when connected, adjusting between
// 60s idle cadence and 5s burst cadence without outbound connections when idle/unpaired.
func (m *Manager) Loop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.notifyCh:
			_, _ = m.SyncOnce(ctx)
		case <-ticker.C:
			cfg := m.loadConfig()
			if cfg == nil {
				continue
			}
			now := m.clock().Unix()
			minInt := int64(m.pollIntervalNow(now))
			if rec := m.loadReceipt(); rec != nil && now-rec.AttemptedAt < minInt {
				continue
			}
			_, _ = m.SyncOnce(ctx)
		}
	}
}

func receiptSeen(items []CommandReceipt, id string) bool {
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func deriveHeartbeatEvent(status map[string]any, events []EventRecord) string {
	if status["recovery"] != nil {
		return "recovering"
	}
	if len(events) == 0 {
		return ""
	}
	last := events[len(events)-1]
	switch last.Action {
	case "refresh":
		if last.OK != nil && !*last.OK {
			return "failed"
		}
		if dm, ok := last.Detail.(map[string]any); ok {
			if cnt, ok := nonNegInt(dm["changed_count"]); ok && cnt > 0 {
				return "updated"
			}
		}
		return "unchanged"
	case "cloud.fleet_policy_applied":
		return "updated"
	case "resume":
		if last.OK != nil && *last.OK {
			return "restored"
		}
	}
	return ""
}

// Ensure unused error import doesn't trigger if refactored.
var _ = errors.Is
