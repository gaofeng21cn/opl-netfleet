package openwrt

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultBuildJSON             = "/usr/share/opl-netfleet/build.json"
	defaultReleaseFeed           = "/etc/opl-netfleet/release-feed.json"
	defaultAPKRepoFile           = "/etc/apk/repositories.d/opl-netfleet.list"
	defaultMirrorOrigin          = "https://dl.medopl.com"
	canonicalGitHubReleasePrefix = "https://github.com/gaofeng21cn/opl-netfleet/releases/"
	mirrorReleasePathPrefix      = "/netfleet-releases/"
)

var (
	operatorLockPath              = "/var/lock/opl-netfleet-operator.lock"
	upgradeWorkRoot               = "/tmp/opl-netfleet-upgrade"
	upgradeCommitRunner CommandRunner = ExecRunner{}
	upgradeHealthSocket           = DefaultDaemonSocket
	upgradeHealthTimeout          = 60 * time.Second
	upgradeHealthPoll             = 1 * time.Second
)

var errInvalidFeedManifest = errors.New("invalid_feed_manifest")

var feedReadIdleTimeout = 30 * time.Second

var (
	apkArchFile        = "/etc/apk/arch"
	openwrtReleaseFile = "/etc/openwrt_release"
	pkgMgrLookPath     = exec.LookPath
	pkgMgrStat         = os.Stat
)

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
	PackageArch            string                    `json:"package_arch"`
	Artifacts              []releaseManifestArtifact `json:"artifacts"`
	DependencyArtifacts    []releaseManifestArtifact `json:"dependency_artifacts"`
	IPKArtifacts           []releaseManifestArtifact `json:"ipk_artifacts,omitempty"`
	IPKDependencyArtifacts []releaseManifestArtifact `json:"ipk_dependency_artifacts,omitempty"`
}

type releaseManifestDoc struct {
	Schema                 string                            `json:"schema"`
	PackageVersion         string                            `json:"package_version"`
	PackageFormat          string                            `json:"package_format"`
	PackageArch            string                            `json:"package_arch"`
	BuildTargetArch        string                            `json:"build_target_arch"`
	Artifacts              []releaseManifestArtifact         `json:"artifacts"`
	DependencyArtifacts    []releaseManifestArtifact         `json:"dependency_artifacts"`
	IPKArtifacts           []releaseManifestArtifact         `json:"ipk_artifacts,omitempty"`
	IPKDependencyArtifacts []releaseManifestArtifact         `json:"ipk_dependency_artifacts,omitempty"`
	ArchVariants           map[string]releaseManifestVariant `json:"arch_variants,omitempty"`
}

func selectManifestArtifacts(man releaseManifestDoc, arch string) ([]releaseManifestArtifact, []releaseManifestArtifact) {
	return selectManifestArtifactsForPkgMgr(man, "apk", arch)
}

func selectManifestArtifactsForPkgMgr(man releaseManifestDoc, pkgMgr, arch string) ([]releaseManifestArtifact, []releaseManifestArtifact) {
	if pkgMgr == "opkg" {
		if man.PackageFormat == "ipk" {
			return man.Artifacts, man.DependencyArtifacts
		}
		if arch != "" && arch != "unknown" {
			if variant, ok := man.ArchVariants[arch]; ok && len(variant.IPKArtifacts) > 0 {
				return variant.IPKArtifacts, variant.IPKDependencyArtifacts
			}
		}
		return man.IPKArtifacts, man.IPKDependencyArtifacts
	}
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
	if op := d.currentUpgradeOp(); op != nil {
		pol.LastOp = op
	}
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

func detectPackageManagerWithRunner(ctx context.Context, runner CommandRunner) (string, bool) {
	if _, err := pkgMgrLookPath("apk"); err == nil {
		return "apk", true
	}
	if _, err := pkgMgrStat("/usr/bin/apk"); err == nil {
		return "apk", true
	}
	if runner != nil {
		if _, err := runner.Run(ctx, "apk", "--print-arch"); err == nil {
			return "apk", true
		}
	}
	if _, err := pkgMgrLookPath("opkg"); err == nil {
		return "opkg", true
	}
	for _, cand := range []string{"/bin/opkg", "/usr/bin/opkg"} {
		if _, err := pkgMgrStat(cand); err == nil {
			return "opkg", true
		}
	}
	if runner != nil {
		if _, err := runner.Run(ctx, "opkg", "--version"); err == nil {
			return "opkg", true
		}
	}
	return "unknown", false
}

func (d *Daemon) detectPackageManager(ctx context.Context) (string, bool) {
	return detectPackageManagerWithRunner(ctx, d.plat.Runner)
}

func parseOpenWrtReleaseArch(content string) string {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "DISTRIB_ARCH=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "DISTRIB_ARCH="))
		val = strings.Trim(val, `"'`)
		if val != "" {
			return val
		}
	}
	return ""
}

func parseOPKGArchOutput(out string) string {
	bestArch := ""
	bestPrio := -1
	for _, raw := range strings.Split(out, "\n") {
		fields := strings.Fields(raw)
		if len(fields) != 3 || fields[0] != "arch" {
			continue
		}
		archName := fields[1]
		if archName == "all" || archName == "noarch" {
			continue
		}
		prio, err := strconv.Atoi(fields[2])
		if err != nil {
			continue
		}
		if prio > bestPrio {
			bestPrio = prio
			bestArch = archName
		}
	}
	return bestArch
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
	if b, err := os.ReadFile(openwrtReleaseFile); err == nil {
		if arch := parseOpenWrtReleaseArch(string(b)); arch != "" {
			return arch
		}
	}
	if runner != nil {
		if out, err := runner.Run(ctx, "apk", "--print-arch"); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s
			}
		}
		if out, err := runner.Run(ctx, "opkg", "print-architecture"); err == nil {
			if arch := parseOPKGArchOutput(string(out)); arch != "" {
				return arch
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

func extractOPKGVersion(pkgName, line string) string {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != pkgName || fields[1] != "-" {
		return ""
	}
	ver := fields[2]
	if len(ver) == 0 || ver[0] < '0' || ver[0] > '9' {
		return ""
	}
	if idx := strings.Index(ver, "-r"); idx > 0 {
		ver = ver[:idx]
	}
	return ver
}

func installedPackageVersionWithRunner(ctx context.Context, runner CommandRunner, pkgMgr, pkgName string) string {
	if runner == nil {
		return ""
	}
	if pkgMgr == "opkg" {
		if out, err := runner.Run(ctx, "opkg", "list-installed", pkgName); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if version := extractOPKGVersion(pkgName, line); version != "" {
					return version
				}
			}
		}
		return ""
	}
	if pkgMgr != "apk" {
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

func deriveMirrorFeedURL(rawURL string) string {
	if strings.TrimSpace(os.Getenv("OPL_DISABLE_MIRROR")) == "1" {
		return ""
	}
	origin := strings.TrimSpace(os.Getenv("OPL_MIRROR_BASE_URL"))
	if origin == "" {
		origin = strings.TrimSpace(os.Getenv("OPL_DL_MIRROR_BASE_URL"))
	}
	if origin == "" {
		origin = defaultMirrorOrigin
	}
	origin = strings.TrimRight(origin, "/")
	u, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if !strings.HasPrefix(trimmed, canonicalGitHubReleasePrefix) {
		return ""
	}
	suffix := strings.TrimPrefix(trimmed, canonicalGitHubReleasePrefix)
	if suffix == "" {
		return ""
	}
	return origin + mirrorReleasePathPrefix + suffix
}

func allowedFeedURLs(feed releaseFeedConfig) ([]string, error) {
	primary := strings.TrimRight(strings.TrimSpace(feed.URL), "/")
	hasExplicitFallbacks := false
	raw := make([]string, 0, 2+len(feed.FallbackURLs))
	fallbacks := make([]string, 0, len(feed.FallbackURLs))
	for _, fb := range feed.FallbackURLs {
		if u := strings.TrimRight(strings.TrimSpace(fb), "/"); u != "" {
			hasExplicitFallbacks = true
			fallbacks = append(fallbacks, u)
		}
	}
	if primary == "" && len(fallbacks) == 0 {
		return nil, errors.New("feed_not_configured")
	}

	derived := deriveMirrorFeedURL(primary)
	if !hasExplicitFallbacks && derived != "" && derived != primary {
		raw = append(raw, derived, primary)
	} else {
		if primary != "" {
			raw = append(raw, primary)
		}
		raw = append(raw, fallbacks...)
		if derived != "" {
			raw = append(raw, derived)
		}
	}

	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, u := range raw {
		if u == "" || seen[u] {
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

func prioritizeFeedBase(feed releaseFeedConfig, winner string) releaseFeedConfig {
	winner = strings.TrimRight(strings.TrimSpace(winner), "/")
	bases, err := allowedFeedURLs(feed)
	if err != nil || winner == "" {
		return feed
	}
	ordered := make([]string, 0, len(bases)+1)
	seen := map[string]bool{}
	add := func(u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		ordered = append(ordered, u)
	}
	add(winner)
	for _, b := range bases {
		add(b)
	}
	if len(ordered) == 0 {
		return feed
	}
	out := releaseFeedConfig{
		Schema:        feed.Schema,
		URL:           ordered[0],
		AllowInsecure: feed.AllowInsecure,
	}
	if len(ordered) > 1 {
		out.FallbackURLs = ordered[1:]
	}
	return out
}

func boundedMirrorTransportClient(timeout, headerTimeout time.Duration) *http.Client {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	if headerTimeout > 0 {
		tr.ResponseHeaderTimeout = headerTimeout
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

type manifestAttempt struct {
	base       string
	body       []byte
	man        releaseManifestDoc
	statusCode int
	err        error
}

func fetchFeedManifestFastest(ctx context.Context, httpCli *http.Client, feed releaseFeedConfig, limit int64) ([]byte, releaseManifestDoc, string, int, error) {
	bases, err := allowedFeedURLs(feed)
	if err != nil {
		return nil, releaseManifestDoc{}, "", 0, err
	}
	if httpCli == nil {
		httpCli = boundedMirrorTransportClient(20*time.Second, 12*time.Second)
	}

	fetchOne := func(reqCtx context.Context, base string) manifestAttempt {
		req, rerr := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(base, "/")+"/manifest.json", nil)
		if rerr != nil {
			return manifestAttempt{base: base, err: rerr}
		}
		resp, derr := httpCli.Do(req)
		if derr != nil {
			return manifestAttempt{base: base, err: derr}
		}
		data, rerr2 := io.ReadAll(io.LimitReader(resp.Body, limit))
		_ = resp.Body.Close()
		if rerr2 != nil {
			return manifestAttempt{base: base, statusCode: resp.StatusCode, err: rerr2}
		}
		if resp.StatusCode != http.StatusOK {
			return manifestAttempt{base: base, statusCode: resp.StatusCode, err: fmt.Errorf("http_%d", resp.StatusCode)}
		}
		var man releaseManifestDoc
		if jerr := json.Unmarshal(data, &man); jerr != nil || man.PackageVersion == "" {
			return manifestAttempt{base: base, statusCode: 0, err: errInvalidFeedManifest}
		}
		return manifestAttempt{base: base, body: data, man: man, statusCode: http.StatusOK}
	}

	if len(bases) == 1 {
		res := fetchOne(ctx, bases[0])
		return res.body, res.man, res.base, res.statusCode, res.err
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan manifestAttempt, len(bases))
	for _, base := range bases {
		go func(target string) {
			results <- fetchOne(raceCtx, target)
		}(base)
	}

	var sawInvalid bool
	var bestCode int
	var bestErr error
	for i := 0; i < len(bases); i++ {
		res := <-results
		if res.err == nil {
			cancel()
			return res.body, res.man, res.base, http.StatusOK, nil
		}
		if errors.Is(res.err, errInvalidFeedManifest) {
			sawInvalid = true
		} else if res.statusCode > 0 && bestCode == 0 {
			bestCode = res.statusCode
			bestErr = res.err
		} else if bestErr == nil {
			bestErr = res.err
		}
	}
	if sawInvalid {
		return nil, releaseManifestDoc{}, "", 0, errInvalidFeedManifest
	}
	return nil, releaseManifestDoc{}, "", bestCode, bestErr
}

func readBodyWithIdleTimeout(ctx context.Context, body io.ReadCloser, limit int64, idle time.Duration) ([]byte, error) {
	if idle <= 0 {
		idle = 30 * time.Second
	}
	defer body.Close()

	var timedOut atomic.Bool
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()

	stopOnCtxCancel := context.AfterFunc(watchCtx, func() {
		_ = body.Close()
	})
	defer stopOnCtxCancel()

	timer := time.AfterFunc(idle, func() {
		timedOut.Store(true)
		cancelWatch()
	})
	defer timer.Stop()

	reader := io.LimitReader(body, limit)
	var out []byte
	buf := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			timer.Reset(idle)
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			if timedOut.Load() {
				return nil, errors.New("stream_read_idle_timeout")
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
	}
}

func fetchFeedBytes(ctx context.Context, httpCli *http.Client, feed releaseFeedConfig, relPath string, limit int64) ([]byte, int, error) {
	bases, err := allowedFeedURLs(feed)
	if err != nil {
		return nil, 0, err
	}
	if httpCli == nil {
		httpCli = boundedMirrorTransportClient(10*time.Minute, 15*time.Second)
	}
	relPath = strings.TrimLeft(relPath, "/")
	var lastErr error
	var lastCode int
	for _, base := range bases {
		reqCtx, cancelAttempt := context.WithCancel(ctx)
		req, rerr := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/"+relPath, nil)
		if rerr != nil {
			cancelAttempt()
			lastErr = rerr
			continue
		}
		resp, derr := httpCli.Do(req)
		if derr != nil {
			cancelAttempt()
			lastErr = derr
			continue
		}
		data, rerr2 := readBodyWithIdleTimeout(reqCtx, resp.Body, limit, feedReadIdleTimeout)
		cancelAttempt()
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
		httpCli = boundedMirrorTransportClient(20*time.Second, 12*time.Second)
	}
	body, man, _, statusCode, err := fetchFeedManifestFastest(ctx, httpCli, feed, 2<<20)
	pol.LastCheckAt = time.Now().Unix()
	pol.CheckedAt = pol.LastCheckAt
	if err != nil {
		msg := err.Error()
		if !errors.Is(err, errInvalidFeedManifest) && statusCode > 0 {
			msg = fmt.Sprintf("feed_manifest_http_%d", statusCode)
		}
		pol.LastError = msg
		_ = saveUpdaterPolicy(d.opts.StateDir, pol)
		return nil, errors.New(msg)
	}
	pkgMgr, supported := d.detectPackageManager(ctx)
	if !supported {
		return nil, errors.New("unsupported_package_manager")
	}
	avail := map[string]any{}
	arts, deps := selectManifestArtifactsForPkgMgr(man, pkgMgr, d.detectArch(ctx))
	if len(arts) == 0 {
		pol.LastError = pkgMgr + "_artifacts_unavailable"
		pol.AvailableVersion = ""
		pol.AvailableArtifacts = nil
		_ = saveUpdaterPolicy(d.opts.StateDir, pol)
		return nil, errors.New(pol.LastError)
	}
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

func isSafePackageArtifactName(name, pkgMgr string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	ext := ".apk"
	if pkgMgr == "opkg" {
		ext = ".ipk"
	}
	return filepath.Base(name) == name && strings.HasSuffix(name, ext)
}

func isSafeAPKArtifactName(name string) bool {
	return isSafePackageArtifactName(name, "apk")
}

func verifyIPKArchive(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid ipk gzip header: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var hasControl, hasData, validDebian bool
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("invalid ipk tar archive: %w", err)
		}
		clean := strings.TrimPrefix(hdr.Name, "./")
		switch clean {
		case "debian-binary":
			raw, rerr := io.ReadAll(io.LimitReader(tr, 64))
			if rerr != nil {
				return rerr
			}
			validDebian = strings.TrimSpace(string(raw)) == "2.0"
		case "control.tar.gz":
			hasControl = hdr.Size > 0
		case "data.tar.gz":
			hasData = hdr.Size > 0
		}
	}
	if !validDebian || !hasControl || !hasData {
		return errors.New("incomplete ipk archive members")
	}
	return nil
}

func stageAndVerifyArtifactsWith(ctx context.Context, runner CommandRunner, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	return stageAndVerifyArtifactsForPkgMgrWith(ctx, runner, "apk", feed, httpCli, stageDir, targets)
}

func stageAndVerifyArtifactsForPkgMgrWith(ctx context.Context, runner CommandRunner, pkgMgr string, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	if _, err := allowedFeedURLs(feed); err != nil {
		return nil, err
	}
	if httpCli == nil {
		httpCli = boundedMirrorTransportClient(10*time.Minute, 15*time.Second)
	}
	for _, art := range targets {
		if !isSafePackageArtifactName(art.Name, pkgMgr) {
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

	staged := make([]string, 0, len(targets))
	for i, art := range targets {
		dst := filepath.Join(stageDir, art.Name)
		if werr := atomicWriteFile(dst, payloads[i], 0o600); werr != nil {
			return nil, werr
		}
		if pkgMgr == "opkg" {
			if verr := verifyIPKArchive(dst); verr != nil {
				return nil, fmt.Errorf("ipk verify failed for %s: %w", art.Name, verr)
			}
		} else {
			if out, verr := runner.Run(ctx, "apk", "verify", dst); verr != nil {
				return nil, fmt.Errorf("apk verify failed for %s: %s", art.Name, strings.TrimSpace(string(out)))
			}
		}
		staged = append(staged, dst)
	}
	return staged, nil
}

func (d *Daemon) stageAndVerifyArtifacts(ctx context.Context, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	pkgMgr, supported := d.detectPackageManager(ctx)
	if !supported {
		return nil, errors.New("unsupported_package_manager")
	}
	return stageAndVerifyArtifactsForPkgMgrWith(ctx, d.plat.Runner, pkgMgr, feed, httpCli, stageDir, targets)
}

func selectUpgradeTargets(man releaseManifestDoc, arch, component string) []releaseManifestArtifact {
	return selectUpgradeTargetsForPkgMgr(man, "apk", arch, component)
}

func selectUpgradeTargetsForPkgMgr(man releaseManifestDoc, pkgMgr, arch, component string) []releaseManifestArtifact {
	arts, deps := selectManifestArtifactsForPkgMgr(man, pkgMgr, arch)
	var oplTargets, otherTargets []releaseManifestArtifact
	for _, a := range arts {
		if component == "" || component == "all" || component == "netfleet" || component == a.Package {
			if a.Package == "opl-netfleet" {
				oplTargets = append(oplTargets, a)
			} else {
				otherTargets = append(otherTargets, a)
			}
		}
	}
	for _, a := range deps {
		if (component == "mihomo" || component == "all") && a.Package == "mihomo-meta" {
			oplTargets = append(oplTargets, a)
		}
	}
	return append(oplTargets, otherTargets...)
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

func collectPackageFiles(dir, ext string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ext) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	// Install core daemon/mihomo packages before luci-app-netfleet for deterministic opkg dep order.
	rank := func(p string) int {
		base := filepath.Base(p)
		switch {
		case strings.HasPrefix(base, "opl-netfleet"):
			return 0
		case strings.HasPrefix(base, "mihomo-meta"):
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return filepath.Base(out[i]) < filepath.Base(out[j])
	})
	return out
}

func packageInstallArgs(pkgMgr string, simulate, downgrade bool, pkgs []string) (string, []string) {
	if pkgMgr == "opkg" {
		args := []string{"install"}
		if simulate {
			args = append(args, "--noaction")
		}
		if downgrade {
			args = append(args, "--force-downgrade", "--force-reinstall")
		}
		return "opkg", append(args, pkgs...)
	}
	args := []string{"add", "--no-network", "--repositories-file", "/dev/null"}
	if simulate {
		args = append(args, "--simulate")
	}
	if downgrade {
		args = append(args, "--force-downgrade")
	}
	return "apk", append(args, pkgs...)
}

func samePackageSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	digest := func(path string) (string, bool) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", false
		}
		sum := sha256.Sum256(raw)
		return filepath.Base(path) + ":" + hex.EncodeToString(sum[:]), true
	}
	setA := make(map[string]int, len(a))
	for _, p := range a {
		key, ok := digest(p)
		if !ok {
			return false
		}
		setA[key]++
	}
	for _, p := range b {
		key, ok := digest(p)
		if !ok || setA[key] == 0 {
			return false
		}
		setA[key]--
	}
	return true
}

func replacePackageDir(srcFiles []string, dstDir string) error {
	parent := filepath.Dir(dstDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(parent, "."+filepath.Base(dstDir)+"-*.tmp")
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	for _, src := range srcFiles {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := atomicWriteFile(filepath.Join(tmpDir, filepath.Base(src)), b, 0o600); err != nil {
			return err
		}
	}
	bakDir := dstDir + ".bak"
	_ = os.RemoveAll(bakDir)
	hadDst := false
	if _, err := os.Stat(dstDir); err == nil {
		if err := os.Rename(dstDir, bakDir); err != nil {
			return err
		}
		hadDst = true
	}
	if err := os.Rename(tmpDir, dstDir); err != nil {
		if hadDst {
			_ = os.Rename(bakDir, dstDir)
		}
		return err
	}
	cleanupTmp = false
	if hadDst {
		_ = os.RemoveAll(bakDir)
	}
	return nil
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

	runner := upgradeCommitRunner
	if runner == nil {
		runner = ExecRunner{}
	}
	pkgMgr, supported := detectPackageManagerWithRunner(ctx, runner)
	if !supported {
		recordFailedUpgradeOp(stateDir, op, "unsupported_package_manager", "unchanged")
		return errors.New("unsupported_package_manager")
	}
	ext := ".apk"
	if pkgMgr == "opkg" {
		ext = ".ipk"
	}

	pkgs := collectPackageFiles(stageDir, ext)
	if len(pkgs) == 0 {
		writeUpgradeOpStatus(op)
		feed := readReleaseFeedFromDir(stateDir)
		if _, err := allowedFeedURLs(feed); err != nil {
			recordFailedUpgradeOp(stateDir, op, err.Error(), "unchanged")
			return err
		}
		manifestCli := boundedMirrorTransportClient(25*time.Second, 12*time.Second)
		body, man, winnerBase, statusCode, err := fetchFeedManifestFastest(ctx, manifestCli, feed, 2<<20)
		if err != nil {
			msg := err.Error()
			if !errors.Is(err, errInvalidFeedManifest) && statusCode > 0 {
				msg = fmt.Sprintf("feed_manifest_http_%d", statusCode)
			}
			recordFailedUpgradeOp(stateDir, op, msg, "unchanged")
			return errors.New(msg)
		}
		orderedFeed := prioritizeFeedBase(feed, winnerBase)
		stageCli := boundedMirrorTransportClient(10*time.Minute, 15*time.Second)
		buildMeta := readBuildMetaFromDisk("")
		arch := detectArchWithRunner(ctx, runner, buildMeta)
		targets := selectUpgradeTargetsForPkgMgr(man, pkgMgr, arch, component)
		if len(targets) == 0 {
			recordFailedUpgradeOp(stateDir, op, "no_matching_upgrade_artifacts", "unchanged")
			return errors.New("no_matching_upgrade_artifacts")
		}
		if targetVer != "" && man.PackageVersion != targetVer && component != "mihomo" {
			recordFailedUpgradeOp(stateDir, op, "requested_version_unavailable", "unchanged")
			return errors.New("requested_version_unavailable")
		}

		avail := map[string]any{}
		allArts, allDeps := selectManifestArtifactsForPkgMgr(man, pkgMgr, arch)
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
			pol.PreviousVersion = nonEmptyStr(installedPackageVersionWithRunner(ctx, runner, pkgMgr, "opl-netfleet"), curMetaVer)
		}
		_ = saveUpdaterPolicy(stateDir, pol)
		_ = atomicWriteFile(filepath.Join(stateDir, "latest-manifest.json"), body, 0o600)

		if op.Target == "" {
			op.Target = man.PackageVersion
		}
		op.Phase = "downloading"
		writeUpgradeOpStatus(op)
		staged, derr := stageAndVerifyArtifactsForPkgMgrWith(ctx, runner, pkgMgr, orderedFeed, stageCli, stageDir, targets)
		if derr != nil {
			recordFailedUpgradeOp(stateDir, op, derr.Error(), "unchanged")
			return derr
		}
		pkgs = staged

		op.Phase = "simulating"
		writeUpgradeOpStatus(op)
		simBin, simArgs := packageInstallArgs(pkgMgr, true, false, pkgs)
		if out, serr := runner.Run(ctx, simBin, simArgs...); serr != nil {
			msg := fmt.Sprintf("%s simulate failed: %s", pkgMgr, strings.TrimSpace(string(out)))
			recordFailedUpgradeOp(stateDir, op, msg, "unchanged")
			return errors.New(msg)
		}
	}

	if len(pkgs) == 0 {
		recordFailedUpgradeOp(stateDir, op, "no_package_staged", "unchanged")
		return errors.New("no_package_staged")
	}

	// Preserve the currently running V_old packages in upgrade-cache/previous before installing V_new.
	cacheRoot := filepath.Join(stateDir, "upgrade-cache")
	curDir := filepath.Join(cacheRoot, "current")
	prevDir := filepath.Join(cacheRoot, "previous")
	if curPkgs := collectPackageFiles(curDir, ext); len(curPkgs) > 0 && !samePackageSet(curPkgs, pkgs) {
		if err := replacePackageDir(curPkgs, prevDir); err != nil {
			recordFailedUpgradeOp(stateDir, op, "previous_backup_failed: "+err.Error(), "unchanged")
			return err
		}
	}

	op.Phase = "applying"
	writeUpgradeOpStatus(op)
	appBin, appArgs := packageInstallArgs(pkgMgr, false, false, pkgs)
	if out, err := runner.Run(ctx, appBin, appArgs...); err != nil {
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
	deadline := time.Now().Add(upgradeHealthTimeout)
	cli := UnixHTTPClient(upgradeHealthSocket, 5*time.Second)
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
		time.Sleep(upgradeHealthPoll)
	}
	if healthy {
		// Record the newly verified packages as current so the next upgrade rotates them into previous/
		// without overwriting the V_old rollback archive.
		_ = replacePackageDir(pkgs, curDir)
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

	// Health verification timed out: attempt rollback to cached previous packages, else DIRECT Fail-Open.
	if prevPkgs := collectPackageFiles(prevDir, ext); len(prevPkgs) > 0 {
		rbBin, rbArgs := packageInstallArgs(pkgMgr, false, true, prevPkgs)
		if _, rerr := runner.Run(ctx, rbBin, rbArgs...); rerr == nil {
			recordFailedUpgradeOp(stateDir, op, "post_upgrade_health_timeout", "restored")
			return errors.New("post_upgrade_health_timeout_restored")
		}
	}
	_, _ = RunAction(ctx, upgradeHealthSocket, stateDir, "disable", nil)
	recordFailedUpgradeOp(stateDir, op, "post_upgrade_health_timeout", "direct")
	return errors.New("post_upgrade_health_timeout_fail_open")
}

func (d *Daemon) upgradeRollback(ctx context.Context) (map[string]any, error) {
	lockFd, err := acquireOperatorLock()
	if err != nil {
		return nil, err
	}
	defer releaseOperatorLock(lockFd)
	pkgMgr, supported := d.detectPackageManager(ctx)
	if !supported {
		return nil, errors.New("unsupported_package_manager")
	}
	ext := ".apk"
	if pkgMgr == "opkg" {
		ext = ".ipk"
	}
	prevDir := filepath.Join(d.opts.StateDir, "upgrade-cache", "previous")
	prevPkgs := collectPackageFiles(prevDir, ext)
	if len(prevPkgs) == 0 {
		return nil, errors.New("rollback_archive_unavailable")
	}
	rbBin, rbArgs := packageInstallArgs(pkgMgr, false, true, prevPkgs)
	if out, err := d.plat.Runner.Run(ctx, rbBin, rbArgs...); err != nil {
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
	pkgMgr, supported := d.detectPackageManager(ctx)
	if !supported {
		return
	}
	curVer := nonEmptyStr(d.installedPackageVersion(ctx, pkgMgr, "opl-netfleet"), d.opts.Version)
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
