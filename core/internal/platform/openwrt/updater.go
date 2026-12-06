package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	operatorLockPath   = "/var/lock/opl-netfleet-operator.lock"
	upgradeWorkRoot    = "/tmp/opl-netfleet-upgrade"
	defaultBuildJSON   = "/usr/share/opl-netfleet/build.json"
	defaultReleaseFeed = "/etc/opl-netfleet/release-feed.json"
	defaultAPKRepoFile = "/etc/apk/repositories.d/opl-netfleet.list"
)

var apkArchFile = "/etc/apk/arch"

type UpdaterPolicy struct {
	Mode                 string           `json:"mode"`
	WindowStart          string           `json:"window_start"`
	WindowEnd            string           `json:"window_end"`
	CheckIntervalSeconds int              `json:"check_interval_seconds"`
	CheckedAt            int64            `json:"checked_at,omitempty"`
	AvailableVersion     string           `json:"available_version,omitempty"`
	AvailableArtifacts   map[string]any   `json:"available_artifacts,omitempty"`
	PreviousVersion      string           `json:"previous_version,omitempty"`
	LastResult           string           `json:"last_result,omitempty"`
	LastError            string           `json:"last_error,omitempty"`
	LastCheckAt          int64            `json:"last_check_at,omitempty"`
	LastOp               *UpgradeOpStatus `json:"last_op,omitempty"`
}

type UpgradeOpStatus struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Phase      string `json:"phase,omitempty"`
	Target     string `json:"target,omitempty"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at,omitempty"`
	Error      string `json:"error,omitempty"`
	Recovery   string `json:"recovery,omitempty"`
}

type releaseFeedConfig struct {
	Schema        string   `json:"schema"`
	URL           string   `json:"url"`
	FallbackURLs  []string `json:"fallback_urls,omitempty"`
	AllowInsecure bool     `json:"allow_insecure,omitempty"`
}

type releaseManifestArtifact struct {
	Package       string `json:"package"`
	Name          string `json:"name"`
	CanonicalName string `json:"canonical_name,omitempty"`
	PackageArch   string `json:"package_arch,omitempty"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size"`
	Version       string `json:"version"`
}

type releaseManifestVariant struct {
	PackageArch         string                    `json:"package_arch"`
	Artifacts           []releaseManifestArtifact `json:"artifacts"`
	DependencyArtifacts []releaseManifestArtifact `json:"dependency_artifacts"`
}

type releaseManifestDoc struct {
	Schema              string                            `json:"schema"`
	PackageVersion      string                            `json:"package_version"`
	PackageFormat       string                            `json:"package_format"`
	PackageArch         string                            `json:"package_arch"`
	BuildTargetArch     string                            `json:"build_target_arch"`
	Artifacts           []releaseManifestArtifact         `json:"artifacts"`
	DependencyArtifacts []releaseManifestArtifact         `json:"dependency_artifacts"`
	ArchVariants        map[string]releaseManifestVariant `json:"arch_variants,omitempty"`
}

func selectManifestArtifacts(man releaseManifestDoc, arch string) ([]releaseManifestArtifact, []releaseManifestArtifact) {
	if arch != "" && arch != "unknown" {
		if variant, ok := man.ArchVariants[arch]; ok {
			return variant.Artifacts, variant.DependencyArtifacts
		}
	}
	return man.Artifacts, man.DependencyArtifacts
}

func defaultUpdaterPolicy() UpdaterPolicy {
	return UpdaterPolicy{
		Mode:                 "notify_only",
		WindowStart:          "03:00",
		WindowEnd:            "05:00",
		CheckIntervalSeconds: 21600,
	}
}

func updaterPolicyPath(stateDir string) string {
	return filepath.Join(nonEmptyStr(stateDir, "/etc/opl-netfleet"), "updater.json")
}

func loadUpdaterPolicy(stateDir string) UpdaterPolicy {
	pol := defaultUpdaterPolicy()
	if b, err := os.ReadFile(updaterPolicyPath(stateDir)); err == nil {
		_ = json.Unmarshal(b, &pol)
	}
	switch pol.Mode {
	case "notify_only", "auto_patch", "manual":
	default:
		pol.Mode = "notify_only"
	}
	if !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(pol.WindowStart) {
		pol.WindowStart = "03:00"
	}
	if !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(pol.WindowEnd) {
		pol.WindowEnd = "05:00"
	}
	if pol.CheckIntervalSeconds < 3600 {
		pol.CheckIntervalSeconds = 21600
	}
	return pol
}

func saveUpdaterPolicy(stateDir string, pol UpdaterPolicy) error {
	if err := ensurePrivateDir(stateDir); err != nil {
		return err
	}
	return atomicWriteFile(updaterPolicyPath(stateDir), marshalMust(pol), 0o600)
}

func readReleaseFeedFromDir(stateDir string) releaseFeedConfig {
	feedPath := filepath.Join(nonEmptyStr(stateDir, "/etc/opl-netfleet"), "release-feed.json")
	if b, err := os.ReadFile(feedPath); err == nil {
		var cfg releaseFeedConfig
		if json.Unmarshal(b, &cfg) == nil && strings.TrimSpace(cfg.URL) != "" {
			cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
			cleaned := make([]string, 0, len(cfg.FallbackURLs))
			for _, u := range cfg.FallbackURLs {
				u = strings.TrimRight(strings.TrimSpace(u), "/")
				if u != "" && u != cfg.URL {
					cleaned = append(cleaned, u)
				}
			}
			cfg.FallbackURLs = cleaned
			return cfg
		}
	}
	if b, err := os.ReadFile(defaultAPKRepoFile); err == nil {
		for _, raw := range strings.Split(string(b), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimSuffix(line, "/packages.adb")
			line = strings.TrimRight(line, "/")
			if line != "" {
				return releaseFeedConfig{URL: line}
			}
		}
	}
	return releaseFeedConfig{}
}

func (d *Daemon) readReleaseFeed() releaseFeedConfig {
	return readReleaseFeedFromDir(d.opts.StateDir)
}

func (d *Daemon) dashboardInfo(ctx context.Context) map[string]any {
	gw := d.plat.Gateway
	uiDir := ""
	for _, cand := range []string{
		"/etc/nikki/run/ui",
		filepath.Join(gw.cfg.RunDir, "ui"),
		filepath.Join(gw.cfg.NativeRoot, "ui"),
	} {
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			if entries, rerr := os.ReadDir(cand); rerr == nil && len(entries) > 0 {
				uiDir = cand
				break
			}
		}
	}
	listen := gw.uciGet(ctx, "mixin", "api_listen", "0.0.0.0:9090")
	secret := gw.uciGet(ctx, "mixin", "api_secret", "")
	uiName := gw.uciGet(ctx, "mixin", "ui_name", "")
	port := 9090
	if idx := strings.LastIndex(listen, ":"); idx >= 0 {
		if p, err := strconv.Atoi(strings.TrimSpace(listen[idx+1:])); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	if uiDir == "" && uiName == "" {
		return map[string]any{
			"available": false,
			"managed":   false,
			"backend":   d.plat.BackendKind(),
			"reason":    "dashboard_assets_missing",
		}
	}
	return map[string]any{
		"available":         true,
		"managed":           false,
		"backend":           d.plat.BackendKind(),
		"port":              port,
		"protocol":          "http",
		"secret":            secret,
		"ui_name":           uiName,
		"path":              uiDir,
		"installed_version": "builtin",
		"reason":            "dashboard_managed_with_core",
	}
}

func (d *Daemon) componentsGet(ctx context.Context) map[string]any {
	pol := loadUpdaterPolicy(d.opts.StateDir)
	feed := d.readReleaseFeed()
	pkgMgr, supported := d.detectPackageManager(ctx)
	arch := d.detectArch(ctx)
	buildMeta := d.readBuildMeta()

	nfInstalled := d.installedPackageVersion(ctx, pkgMgr, "opl-netfleet")
	if nfInstalled == "" {
		nfInstalled, _ = buildMeta["package_version"].(string)
	}
	nfRunning := d.opts.Version
	luciInstalled := d.installedPackageVersion(ctx, pkgMgr, "luci-app-netfleet")
	mihomoInstalled := d.installedPackageVersion(ctx, pkgMgr, "mihomo-meta")
	mihomoRunning := d.detectMihomoVersion(ctx)

	availVer := pol.AvailableVersion
	availMap := pol.AvailableArtifacts
	nfAvail := fmt.Sprint(availMap["opl-netfleet"])
	if nfAvail == "" || nfAvail == "<nil>" {
		nfAvail = availVer
	}
	luciAvail := fmt.Sprint(availMap["luci-app-netfleet"])
	if luciAvail == "" || luciAvail == "<nil>" {
		luciAvail = availVer
	}
	mihomoAvail := fmt.Sprint(availMap["mihomo-meta"])
	if mihomoAvail == "<nil>" {
		mihomoAvail = ""
	}

	nfHasUpdate := nfAvail != "" && compareSimpleVersions(nfAvail, nonEmptyStr(nfInstalled, nfRunning)) > 0
	luciHasUpdate := luciAvail != "" && luciInstalled != "" && compareSimpleVersions(luciAvail, luciInstalled) > 0
	mihomoHasUpdate := mihomoAvail != "" && compareSimpleVersions(mihomoAvail, nonEmptyStr(mihomoInstalled, mihomoRunning)) > 0

	rollbackReady := false
	if pol.PreviousVersion != "" {
		prevDir := filepath.Join(d.opts.StateDir, "upgrade-cache", "previous")
		if ents, err := os.ReadDir(prevDir); err == nil && len(ents) > 0 {
			rollbackReady = true
		}
	}

	comps := []map[string]any{
		{
			"id":                "netfleet",
			"label":             "NetFleet 控制面",
			"managed":           true,
			"installed_version": nonEmptyStr(nfInstalled, nfRunning),
			"running_version":   nfRunning,
			"available_version": nfAvail,
			"update_available":  nfHasUpdate,
			"source":            "running",
		},
		{
			"id":                "luci",
			"label":             "LuCI 接入组件",
			"managed":           true,
			"installed_version": luciInstalled,
			"available_version": luciAvail,
			"update_available":  luciHasUpdate,
			"source":            "package",
		},
		{
			"id":                "mihomo",
			"label":             "Mihomo 核心",
			"managed":           true,
			"installed_version": mihomoInstalled,
			"running_version":   mihomoRunning,
			"available_version": mihomoAvail,
			"update_available":  mihomoHasUpdate,
			"source":            "system",
		},
	}

	return map[string]any{
		"supported":          supported,
		"package_manager":    pkgMgr,
		"architecture":       arch,
		"delivery_mode":      "direct-binary",
		"rollback_available": rollbackReady,
		"previous_version":   pol.PreviousVersion,
		"feed": map[string]any{
			"configured":     feed.URL != "",
			"url":            feed.URL,
			"allow_insecure": feed.AllowInsecure,
			"checked_at":     nullableTimestamp(pol.CheckedAt),
			"error":          pol.LastError,
		},
		"updater":    pol,
		"build":      buildMeta,
		"dashboard":  d.dashboardInfo(ctx),
		"components": comps,
		"site_sync":  d.siteSync.Status(ctx),
	}
}

func (d *Daemon) detectPackageManager(ctx context.Context) (string, bool) {
	if _, err := exec.LookPath("apk"); err == nil {
		return "apk", true
	}
	if _, err := os.Stat("/usr/bin/apk"); err == nil {
		return "apk", true
	}
	if _, err := d.plat.Runner.Run(ctx, "apk", "--print-arch"); err == nil {
		return "apk", true
	}
	if _, err := exec.LookPath("opkg"); err == nil {
		return "opkg", false
	}
	return "unknown", false
}

func detectArchWithRunner(ctx context.Context, runner CommandRunner, buildMeta map[string]any) string {
	if b, err := os.ReadFile(apkArchFile); err == nil {
		if arch := strings.TrimSpace(string(b)); arch != "" {
			return arch
		}
	}
	if buildMeta != nil {
		if a, ok := buildMeta["target_arch"].(string); ok && a != "" {
			return a
		}
	}
	if runner != nil {
		if out, err := runner.Run(ctx, "apk", "--print-arch"); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s
			}
		}
	}
	return "unknown"
}

func (d *Daemon) detectArch(ctx context.Context) string {
	return detectArchWithRunner(ctx, d.plat.Runner, d.readBuildMeta())
}

func readBuildMetaFromDisk(version string) map[string]any {
	out := map[string]any{}
	if version != "" {
		out["version"] = version
	}
	if b, err := os.ReadFile(defaultBuildJSON); err == nil {
		var parsed map[string]any
		if json.Unmarshal(b, &parsed) == nil {
			for k, v := range parsed {
				out[k] = v
			}
		}
	}
	return out
}

func (d *Daemon) readBuildMeta() map[string]any {
	return readBuildMetaFromDisk(d.opts.Version)
}

func extractAPKVersion(pkgName, line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], pkgName+"-") {
		return ""
	}
	ver := strings.TrimPrefix(fields[0], pkgName+"-")
	if len(ver) == 0 || ver[0] < '0' || ver[0] > '9' {
		return ""
	}
	if idx := strings.Index(ver, "-r"); idx > 0 {
		ver = ver[:idx]
	}
	return ver
}

func installedPackageVersionWithRunner(ctx context.Context, runner CommandRunner, pkgMgr, pkgName string) string {
	if pkgMgr != "apk" || runner == nil {
		return ""
	}
	if out, err := runner.Run(ctx, "apk", "list", "-I", pkgName); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if version := extractAPKVersion(pkgName, line); version != "" {
				return version
			}
		}
	}
	if out, err := runner.Run(ctx, "apk", "info", "-e", pkgName); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if version := extractAPKVersion(pkgName, line); version != "" {
				return version
			}
		}
	}
	return ""
}

func (d *Daemon) installedPackageVersion(ctx context.Context, pkgMgr, pkgName string) string {
	return installedPackageVersionWithRunner(ctx, d.plat.Runner, pkgMgr, pkgName)
}

func (d *Daemon) detectMihomoVersion(ctx context.Context) string {
	if mclient, err := d.plat.ControllerClient(ctx); err == nil && mclient != nil {
		if res, verr := mclient.Do(ctx, http.MethodGet, "/version", nil); verr == nil {
			if v, ok := res["version"].(string); ok && v != "" {
				return strings.TrimPrefix(v, "v")
			}
		}
	}
	if bin := d.plat.Gateway.cfg.MihomoBin; bin != "" {
		if out, err := d.plat.Runner.Run(ctx, bin, "-v"); err == nil {
			for _, f := range strings.Fields(string(out)) {
				if strings.HasPrefix(f, "v") && len(f) > 2 && f[1] >= '0' && f[1] <= '9' {
					return strings.TrimPrefix(f, "v")
				}
			}
		}
	}
	return ""
}

func allowedFeedURLs(feed releaseFeedConfig) ([]string, error) {
	if strings.TrimSpace(feed.URL) == "" && len(feed.FallbackURLs) == 0 {
		return nil, errors.New("feed_not_configured")
	}
	raw := make([]string, 0, 1+len(feed.FallbackURLs))
	if u := strings.TrimRight(strings.TrimSpace(feed.URL), "/"); u != "" {
		raw = append(raw, u)
	}
	for _, fb := range feed.FallbackURLs {
		if u := strings.TrimRight(strings.TrimSpace(fb), "/"); u != "" {
			raw = append(raw, u)
		}
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, u := range raw {
		if seen[u] {
			continue
		}
		seen[u] = true
		if !strings.HasPrefix(u, "https://") && !feed.AllowInsecure {
			continue
		}
		out = append(out, u)
	}
	if len(out) == 0 {
		return nil, errors.New("feed_https_required")
	}
	return out, nil
}

func fetchFeedBytes(ctx context.Context, httpCli *http.Client, feed releaseFeedConfig, relPath string, limit int64) ([]byte, int, error) {
	bases, err := allowedFeedURLs(feed)
	if err != nil {
		return nil, 0, err
	}
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 60 * time.Second}
	}
	relPath = strings.TrimLeft(relPath, "/")
	var lastErr error
	var lastCode int
	for _, base := range bases {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+relPath, nil)
		if rerr != nil {
			lastErr = rerr
			continue
		}
		resp, derr := httpCli.Do(req)
		if derr != nil {
			lastErr = derr
			continue
		}
		data, rerr2 := io.ReadAll(io.LimitReader(resp.Body, limit))
		_ = resp.Body.Close()
		if rerr2 == nil && resp.StatusCode == http.StatusOK {
			return data, resp.StatusCode, nil
		}
		lastCode = resp.StatusCode
		if rerr2 != nil {
			lastErr = rerr2
		} else {
			lastErr = fmt.Errorf("http_%d", resp.StatusCode)
		}
	}
	return nil, lastCode, lastErr
}

func (d *Daemon) upgradeCheck(ctx context.Context) (map[string]any, error) {
	pol := loadUpdaterPolicy(d.opts.StateDir)
	feed := d.readReleaseFeed()
	if _, err := allowedFeedURLs(feed); err != nil {
		return nil, err
	}
	httpCli := d.plat.HTTPClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 20 * time.Second}
	}
	body, statusCode, err := fetchFeedBytes(ctx, httpCli, feed, "manifest.json", 2<<20)
	pol.LastCheckAt = time.Now().Unix()
	pol.CheckedAt = pol.LastCheckAt
	if err != nil {
		msg := err.Error()
		if statusCode > 0 {
			msg = fmt.Sprintf("feed_manifest_http_%d", statusCode)
		}
		pol.LastError = msg
		_ = saveUpdaterPolicy(d.opts.StateDir, pol)
		return nil, errors.New(msg)
	}
	var man releaseManifestDoc
	if err := json.Unmarshal(body, &man); err != nil || man.PackageVersion == "" {
		pol.LastError = "invalid_feed_manifest"
		_ = saveUpdaterPolicy(d.opts.StateDir, pol)
		return nil, errors.New("invalid_feed_manifest")
	}
	avail := map[string]any{}
	arts, deps := selectManifestArtifacts(man, d.detectArch(ctx))
	for _, a := range arts {
		avail[a.Package] = a.Version
	}
	for _, a := range deps {
		avail[a.Package] = a.Version
	}
	pol.AvailableVersion = man.PackageVersion
	pol.AvailableArtifacts = avail
	pol.LastError = ""
	_ = saveUpdaterPolicy(d.opts.StateDir, pol)
	_ = atomicWriteFile(filepath.Join(d.opts.StateDir, "latest-manifest.json"), body, 0o600)
	return d.componentsGet(ctx), nil
}

func (d *Daemon) upgradePolicySet(raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Mode                 string `json:"mode"`
		WindowStart          string `json:"window_start"`
		WindowEnd            string `json:"window_end"`
		CheckIntervalSeconds int    `json:"check_interval_seconds"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("invalid_updater_policy")
	}
	pol := loadUpdaterPolicy(d.opts.StateDir)
	switch req.Mode {
	case "notify_only", "auto_patch", "manual":
		pol.Mode = req.Mode
	case "":
	default:
		return nil, errors.New("invalid_updater_mode")
	}
	if req.WindowStart != "" {
		if !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(req.WindowStart) {
			return nil, errors.New("invalid_window")
		}
		pol.WindowStart = req.WindowStart
	}
	if req.WindowEnd != "" {
		if !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(req.WindowEnd) {
			return nil, errors.New("invalid_window")
		}
		pol.WindowEnd = req.WindowEnd
	}
	if req.CheckIntervalSeconds >= 3600 {
		pol.CheckIntervalSeconds = req.CheckIntervalSeconds
	}
	if err := saveUpdaterPolicy(d.opts.StateDir, pol); err != nil {
		return nil, err
	}
	return map[string]any{"saved": true, "updater": pol}, nil
}

func isSafeAPKArtifactName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	return filepath.Base(name) == name && strings.HasSuffix(name, ".apk")
}

func stageAndVerifyArtifactsWith(ctx context.Context, runner CommandRunner, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	if _, err := allowedFeedURLs(feed); err != nil {
		return nil, err
	}
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 90 * time.Second}
	}
	for _, art := range targets {
		if !isSafeAPKArtifactName(art.Name) {
			return nil, fmt.Errorf("unsafe artifact name %q", art.Name)
		}
	}

	payloads := make([][]byte, len(targets))
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for idx, art := range targets {
		wg.Add(1)
		go func(i int, item releaseManifestArtifact) {
			defer wg.Done()
			data, _, derr := fetchFeedBytes(ctx, httpCli, feed, item.Name, 64<<20)
			if derr != nil {
				errs[i] = fmt.Errorf("download %s failed: %w", item.Name, derr)
				return
			}
			sum := sha256.Sum256(data)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), item.SHA256) {
				errs[i] = fmt.Errorf("sha256 mismatch for %s", item.Name)
				return
			}
			if item.Size > 0 && int64(len(data)) != item.Size {
				errs[i] = fmt.Errorf("size mismatch for %s", item.Name)
				return
			}
			payloads[i] = data
		}(idx, art)
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	apkArgs := make([]string, 0, len(targets))
	for i, art := range targets {
		dst := filepath.Join(stageDir, art.Name)
		if werr := atomicWriteFile(dst, payloads[i], 0o600); werr != nil {
			return nil, werr
		}
		if out, verr := runner.Run(ctx, "apk", "verify", dst); verr != nil {
			return nil, fmt.Errorf("apk verify failed for %s: %s", art.Name, strings.TrimSpace(string(out)))
		}
		apkArgs = append(apkArgs, dst)
	}
	return apkArgs, nil
}

func (d *Daemon) stageAndVerifyArtifacts(ctx context.Context, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	return stageAndVerifyArtifactsWith(ctx, d.plat.Runner, feed, httpCli, stageDir, targets)
}

func selectUpgradeTargets(man releaseManifestDoc, arch, component string) []releaseManifestArtifact {
	arts, deps := selectManifestArtifacts(man, arch)
	var targets []releaseManifestArtifact
	for _, a := range arts {
		if component == "" || component == "all" || component == "netfleet" || component == a.Package {
			targets = append(targets, a)
		}
	}
	for _, a := range deps {
		if (component == "mihomo" || component == "all") && a.Package == "mihomo-meta" {
			targets = append(targets, a)
		}
	}
	return targets
}

func acquireOperatorLockTimeout(ctx context.Context, wait time.Duration) (*os.File, error) {
	deadline := time.Now().Add(wait)
	for {
		lockFd, err := acquireOperatorLock()
		if err == nil {
			return lockFd, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (d *Daemon) upgradeApply(ctx context.Context, component, requestedVersion string) (map[string]any, error) {
	feed := d.readReleaseFeed()
	if _, err := allowedFeedURLs(feed); err != nil {
		return nil, err
	}
	lockFd, err := acquireOperatorLock()
	if err != nil {
		return nil, err
	}

	if cur := d.currentUpgradeOp(); cur != nil && cur.State == "running" && cur.StartedAt > 0 && time.Since(time.Unix(cur.StartedAt, 0)) < 10*time.Minute {
		releaseOperatorLock(lockFd)
		return nil, errors.New("mutation_busy")
	}

	component = strings.TrimSpace(component)
	if component == "" {
		component = "netfleet"
	}
	opID := fmt.Sprintf("upg-%d", time.Now().Unix())
	opDir := filepath.Join(upgradeWorkRoot, opID)
	stageDir := filepath.Join(opDir, "staging")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		releaseOperatorLock(lockFd)
		return nil, err
	}

	opStatus := UpgradeOpStatus{
		ID:        opID,
		State:     "running",
		Phase:     "checking",
		Target:    strings.TrimSpace(requestedVersion),
		StartedAt: time.Now().Unix(),
	}
	writeUpgradeOpStatus(opStatus)

	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "/usr/bin/netfleetd"
	}
	exeBytes, err := os.ReadFile(exePath)
	if err != nil {
		releaseOperatorLock(lockFd)
		return nil, err
	}
	workerBin := filepath.Join(opDir, "netfleetd-worker")
	if err := atomicWriteFile(workerBin, exeBytes, 0o755); err != nil {
		releaseOperatorLock(lockFd)
		return nil, err
	}

	logPath := filepath.Join(opDir, "worker.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		releaseOperatorLock(lockFd)
		return nil, err
	}
	cmd := exec.Command(workerBin, "upgrade", "_commit",
		"--op-id", opID,
		"--stage-dir", stageDir,
		"--state-dir", d.opts.StateDir,
		"--component", component,
		"--target", strings.TrimSpace(requestedVersion),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		opStatus.State = "failed"
		opStatus.Error = err.Error()
		opStatus.FinishedAt = time.Now().Unix()
		writeUpgradeOpStatus(opStatus)
		releaseOperatorLock(lockFd)
		return nil, err
	}
	_ = cmd.Process.Release()
	_ = logFile.Close()
	releaseOperatorLock(lockFd)

	targetLabel := nonEmptyStr(strings.TrimSpace(requestedVersion), component)
	d.apiSrv.EmitEvent("upgrade.started", "开始异步升级 "+targetLabel, map[string]any{"op_id": opID, "component": component})
	return map[string]any{"started": true, "operation": opStatus}, nil
}

func recordFailedUpgradeOp(stateDir string, op UpgradeOpStatus, errCode, recovery string) {
	op.State = "failed"
	op.Error = errCode
	if recovery != "" {
		op.Recovery = recovery
	}
	op.FinishedAt = time.Now().Unix()
	writeUpgradeOpStatus(op)
	pol := loadUpdaterPolicy(stateDir)
	pol.LastResult = "failed"
	pol.LastError = errCode
	pol.LastOp = &op
	_ = saveUpdaterPolicy(stateDir, pol)
}

// RunUpgradeCommit executes the detached async upgrade transaction after copying netfleetd to /tmp.
func RunUpgradeCommit(ctx context.Context, opID, stageDir, stateDir, component, targetVer string) error {
	stateDir = nonEmptyStr(stateDir, "/etc/opl-netfleet")
	component = nonEmptyStr(strings.TrimSpace(component), "netfleet")
	targetVer = strings.TrimSpace(targetVer)

	op := UpgradeOpStatus{
		ID:        opID,
		State:     "running",
		Phase:     "checking",
		Target:    targetVer,
		StartedAt: time.Now().Unix(),
	}
	lockFd, lerr := acquireOperatorLockTimeout(ctx, 5*time.Second)
	if lerr != nil {
		recordFailedUpgradeOp(stateDir, op, lerr.Error(), "unchanged")
		return lerr
	}
	defer releaseOperatorLock(lockFd)

	var apks []string
	if ents, err := os.ReadDir(stageDir); err == nil {
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".apk") {
				apks = append(apks, filepath.Join(stageDir, e.Name()))
			}
		}
	}

	runner := ExecRunner{}
	if len(apks) == 0 {
		writeUpgradeOpStatus(op)
		feed := readReleaseFeedFromDir(stateDir)
		if _, err := allowedFeedURLs(feed); err != nil {
			recordFailedUpgradeOp(stateDir, op, err.Error(), "unchanged")
			return err
		}
		httpCli := &http.Client{Timeout: 90 * time.Second}
		body, statusCode, err := fetchFeedBytes(ctx, httpCli, feed, "manifest.json", 2<<20)
		if err != nil {
			msg := err.Error()
			if statusCode > 0 {
				msg = fmt.Sprintf("feed_manifest_http_%d", statusCode)
			}
			recordFailedUpgradeOp(stateDir, op, msg, "unchanged")
			return errors.New(msg)
		}
		var man releaseManifestDoc
		if err := json.Unmarshal(body, &man); err != nil || man.PackageVersion == "" {
			recordFailedUpgradeOp(stateDir, op, "invalid_feed_manifest", "unchanged")
			return errors.New("invalid_feed_manifest")
		}
		buildMeta := readBuildMetaFromDisk("")
		arch := detectArchWithRunner(ctx, runner, buildMeta)
		targets := selectUpgradeTargets(man, arch, component)
		if len(targets) == 0 {
			recordFailedUpgradeOp(stateDir, op, "no_matching_upgrade_artifacts", "unchanged")
			return errors.New("no_matching_upgrade_artifacts")
		}
		if targetVer != "" && man.PackageVersion != targetVer && component != "mihomo" {
			recordFailedUpgradeOp(stateDir, op, "requested_version_unavailable", "unchanged")
			return errors.New("requested_version_unavailable")
		}

		avail := map[string]any{}
		allArts, allDeps := selectManifestArtifacts(man, arch)
		for _, a := range allArts {
			avail[a.Package] = a.Version
		}
		for _, a := range allDeps {
			avail[a.Package] = a.Version
		}
		pol := loadUpdaterPolicy(stateDir)
		now := time.Now().Unix()
		pol.LastCheckAt = now
		pol.CheckedAt = now
		pol.AvailableVersion = man.PackageVersion
		pol.AvailableArtifacts = avail
		pol.LastError = ""
		if curMetaVer, _ := buildMeta["version"].(string); true {
			pol.PreviousVersion = nonEmptyStr(installedPackageVersionWithRunner(ctx, runner, "apk", "opl-netfleet"), curMetaVer)
		}
		_ = saveUpdaterPolicy(stateDir, pol)
		_ = atomicWriteFile(filepath.Join(stateDir, "latest-manifest.json"), body, 0o600)

		if op.Target == "" {
			op.Target = man.PackageVersion
		}
		op.Phase = "downloading"
		writeUpgradeOpStatus(op)
		staged, derr := stageAndVerifyArtifactsWith(ctx, runner, feed, httpCli, stageDir, targets)
		if derr != nil {
			recordFailedUpgradeOp(stateDir, op, derr.Error(), "unchanged")
			return derr
		}
		apks = staged

		op.Phase = "simulating"
		writeUpgradeOpStatus(op)
		simArgs := append([]string{"add", "--no-network", "--repositories-file", "/dev/null", "--simulate"}, apks...)
		if out, serr := runner.Run(ctx, "apk", simArgs...); serr != nil {
			msg := fmt.Sprintf("apk simulate failed: %s", strings.TrimSpace(string(out)))
			recordFailedUpgradeOp(stateDir, op, msg, "unchanged")
			return errors.New(msg)
		}
	}

	if len(apks) == 0 {
		recordFailedUpgradeOp(stateDir, op, "no_apk_staged", "unchanged")
		return errors.New("no_apk_staged")
	}

	op.Phase = "applying"
	writeUpgradeOpStatus(op)
	args := append([]string{"add", "--no-network", "--repositories-file", "/dev/null"}, apks...)
	if out, err := runner.Run(ctx, "apk", args...); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		recordFailedUpgradeOp(stateDir, op, msg, "unchanged")
		return err
	}

	op.Phase = "verifying"
	writeUpgradeOpStatus(op)

	// Wait up to 60s for new netfleetd socket readiness and runtime health.
	deadline := time.Now().Add(60 * time.Second)
	cli := UnixHTTPClient(DefaultDaemonSocket, 5*time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		if req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/healthz", nil); rerr == nil {
			if resp, derr := cli.Do(req); derr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					healthy = true
					break
				}
			}
		}
		time.Sleep(1 * time.Second)
	}
	if healthy {
		// Cache staged APKs for future rollback.
		prevDir := filepath.Join(stateDir, "upgrade-cache", "previous")
		_ = os.RemoveAll(prevDir)
		_ = os.MkdirAll(prevDir, 0o700)
		for _, src := range apks {
			if b, rerr := os.ReadFile(src); rerr == nil {
				_ = atomicWriteFile(filepath.Join(prevDir, filepath.Base(src)), b, 0o600)
			}
		}
		op.State = "succeeded"
		op.Phase = "done"
		op.FinishedAt = time.Now().Unix()
		writeUpgradeOpStatus(op)
		pol := loadUpdaterPolicy(stateDir)
		pol.LastResult = "succeeded"
		pol.LastError = ""
		pol.LastOp = &op
		_ = saveUpdaterPolicy(stateDir, pol)
		return nil
	}

	// Health verification timed out: attempt rollback to cached previous APKs, else DIRECT Fail-Open.
	prevDir := filepath.Join(stateDir, "upgrade-cache", "previous")
	if prevEnts, rerr := os.ReadDir(prevDir); rerr == nil && len(prevEnts) > 0 {
		prevAPKs := []string{}
		for _, pe := range prevEnts {
			if strings.HasSuffix(pe.Name(), ".apk") {
				prevAPKs = append(prevAPKs, filepath.Join(prevDir, pe.Name()))
			}
		}
		if len(prevAPKs) > 0 {
			rbArgs := append([]string{"add", "--no-network", "--repositories-file", "/dev/null", "--force-downgrade"}, prevAPKs...)
			if exec.CommandContext(ctx, "apk", rbArgs...).Run() == nil {
				recordFailedUpgradeOp(stateDir, op, "post_upgrade_health_timeout", "restored")
				return errors.New("post_upgrade_health_timeout_restored")
			}
		}
	}
	_, _ = RunAction(ctx, DefaultDaemonSocket, stateDir, "disable", nil)
	recordFailedUpgradeOp(stateDir, op, "post_upgrade_health_timeout", "direct")
	return errors.New("post_upgrade_health_timeout_fail_open")
}

func (d *Daemon) upgradeRollback(ctx context.Context) (map[string]any, error) {
	prevDir := filepath.Join(d.opts.StateDir, "upgrade-cache", "previous")
	ents, err := os.ReadDir(prevDir)
	if err != nil || len(ents) == 0 {
		return nil, errors.New("rollback_archive_unavailable")
	}
	apks := []string{}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".apk") {
			apks = append(apks, filepath.Join(prevDir, e.Name()))
		}
	}
	if len(apks) == 0 {
		return nil, errors.New("rollback_archive_unavailable")
	}
	args := append([]string{"add", "--no-network", "--repositories-file", "/dev/null", "--force-downgrade"}, apks...)
	if out, err := d.plat.Runner.Run(ctx, "apk", args...); err != nil {
		return nil, fmt.Errorf("rollback_failed: %s", strings.TrimSpace(string(out)))
	}
	return map[string]any{"rolled_back": true}, nil
}

func (d *Daemon) currentUpgradeOp() *UpgradeOpStatus {
	if b, err := os.ReadFile(filepath.Join(upgradeWorkRoot, "current-op.json")); err == nil {
		var op UpgradeOpStatus
		if json.Unmarshal(b, &op) == nil && op.ID != "" {
			return &op
		}
	}
	pol := loadUpdaterPolicy(d.opts.StateDir)
	return pol.LastOp
}

func writeUpgradeOpStatus(op UpgradeOpStatus) {
	_ = os.MkdirAll(upgradeWorkRoot, 0o700)
	_ = atomicWriteFile(filepath.Join(upgradeWorkRoot, "current-op.json"), marshalMust(op), 0o600)
}

func (d *Daemon) maybeAutoUpgrade(ctx context.Context) {
	pol := loadUpdaterPolicy(d.opts.StateDir)
	if pol.Mode == "manual" {
		return
	}
	every := time.Duration(maxInt(pol.CheckIntervalSeconds, 3600)) * time.Second
	if pol.LastCheckAt == 0 || time.Since(time.Unix(pol.LastCheckAt, 0)) >= every {
		_, _ = d.upgradeCheck(ctx)
		pol = loadUpdaterPolicy(d.opts.StateDir)
	}
	if pol.Mode != "auto_patch" || pol.AvailableVersion == "" {
		return
	}
	if !withinWindowHHMM(time.Now(), pol.WindowStart, pol.WindowEnd) {
		return
	}
	curVer := nonEmptyStr(d.installedPackageVersion(ctx, "apk", "opl-netfleet"), d.opts.Version)
	if !isPatchOrMinorUpgrade(curVer, pol.AvailableVersion) {
		return
	}
	if !d.isRuntimeActive(ctx) {
		return
	}
	_, _ = d.upgradeApply(ctx, "netfleet", pol.AvailableVersion)
}

func withinWindowHHMM(now time.Time, startStr, endStr string) bool {
	parseMin := func(s string) (int, bool) {
		parts := strings.Split(s, ":")
		if len(parts) != 2 {
			return 0, false
		}
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return 0, false
		}
		return h*60 + m, true
	}
	s, ok1 := parseMin(startStr)
	e, ok2 := parseMin(endStr)
	if !ok1 || !ok2 {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if s <= e {
		return cur >= s && cur <= e
	}
	return cur >= s || cur <= e
}

func isPatchOrMinorUpgrade(cur, next string) bool {
	cMaj, cMin, cPat, ok1 := parseSemver(cur)
	nMaj, nMin, nPat, ok2 := parseSemver(next)
	if !ok1 || !ok2 {
		return false
	}
	if nMaj != cMaj {
		return false
	}
	return nMin > cMin || (nMin == cMin && nPat > cPat)
}

func compareSimpleVersions(a, b string) int {
	a1, a2, a3, okA := parseSemver(a)
	b1, b2, b3, okB := parseSemver(b)
	if okA && okB {
		for _, pair := range [][2]int{{a1, b1}, {a2, b2}, {a3, b3}} {
			if pair[0] > pair[1] {
				return 1
			}
			if pair[0] < pair[1] {
				return -1
			}
		}
		return 0
	}
	if a > b {
		return 1
	}
	if a < b {
		return -1
	}
	return 0
}

func parseSemver(raw string) (int, int, int, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(clean, "-+"); idx > 0 {
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	x, e1 := strconv.Atoi(parts[0])
	y, e2 := strconv.Atoi(parts[1])
	z, e3 := strconv.Atoi(parts[2])
	return x, y, z, e1 == nil && e2 == nil && e3 == nil
}

func acquireOperatorLock() (*os.File, error) {
	_ = os.MkdirAll(filepath.Dir(operatorLockPath), 0o755)
	f, err := os.OpenFile(operatorLockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, errors.New("mutation_busy")
	}
	return f, nil
}

func releaseOperatorLock(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

func RunUpgradeCLI(ctx context.Context, socketPath, stateDir, action string, args []string) ([]byte, int) {
	if socketPath == "" {
		socketPath = DefaultDaemonSocket
	}
	if stateDir == "" {
		stateDir = "/etc/opl-netfleet"
	}
	callDaemon := func(method string, params map[string]any) ([]byte, bool) {
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		cli := UnixHTTPClient(socketPath, 120*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/openwrt/rpc", strings.NewReader(string(body)))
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
		if out, ok := callDaemon("components_get", map[string]any{}); ok {
			return out, 0
		}
		d, err := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-upg-%d.sock", os.Getpid()))})
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		defer d.rec.Close()
		return mustMarshal(map[string]any{"ok": true, "result": d.componentsGet(ctx)}), 0
	case "check":
		if out, ok := callDaemon("components_check", map[string]any{}); ok {
			return out, 0
		}
		d, err := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-upgc-%d.sock", os.Getpid()))})
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		defer d.rec.Close()
		res, cerr := d.upgradeCheck(ctx)
		if cerr != nil {
			return mustMarshal(map[string]any{"ok": false, "error": cerr.Error()}), 1
		}
		return mustMarshal(map[string]any{"ok": true, "result": res}), 0
	case "apply":
		comp := "netfleet"
		ver := ""
		if len(args) > 0 {
			comp = args[0]
		}
		if len(args) > 1 {
			ver = args[1]
		}
		if out, ok := callDaemon("components_update", map[string]any{"component": comp, "version": ver}); ok {
			return out, 0
		}
		return mustMarshal(map[string]any{"ok": false, "error": "daemon_unavailable"}), 1
	case "rollback":
		if out, ok := callDaemon("components_rollback", map[string]any{}); ok {
			return out, 0
		}
		return mustMarshal(map[string]any{"ok": false, "error": "daemon_unavailable"}), 1
	case "policy":
		if len(args) == 0 {
			return mustMarshal(map[string]any{"ok": true, "result": loadUpdaterPolicy(stateDir)}), 0
		}
		payload := map[string]any{"mode": args[0]}
		if out, ok := callDaemon("components_policy_set", payload); ok {
			return out, 0
		}
		raw, _ := json.Marshal(payload)
		d, err := NewDaemon(DaemonOptions{StateDir: stateDir, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-upgp-%d.sock", os.Getpid()))})
		if err != nil {
			return mustMarshal(map[string]any{"ok": false, "error": err.Error()}), 1
		}
		defer d.rec.Close()
		res, serr := d.upgradePolicySet(raw)
		if serr != nil {
			return mustMarshal(map[string]any{"ok": false, "error": serr.Error()}), 1
		}
		return mustMarshal(map[string]any{"ok": true, "result": res}), 0
	default:
		return mustMarshal(map[string]any{"ok": false, "error": "unknown_upgrade_action"}), 1
	}
}

func (d *Daemon) updaterStatusSummary() map[string]any {
	pol := loadUpdaterPolicy(d.opts.StateDir)
	out := map[string]any{
		"mode":              pol.Mode,
		"available_version": pol.AvailableVersion,
	}
	if op := d.currentUpgradeOp(); op != nil {
		out["last_op"] = map[string]any{
			"id":     op.ID,
			"state":  op.State,
			"phase":  op.Phase,
			"target": op.Target,
			"error":  op.Error,
		}
	}
	return out
}

func nullableTimestamp(ts int64) any {
	if ts <= 0 {
		return nil
	}
	return ts
}
