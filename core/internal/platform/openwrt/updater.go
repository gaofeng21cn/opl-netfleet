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
	Schema        string `json:"schema"`
	URL           string `json:"url"`
	AllowInsecure bool   `json:"allow_insecure,omitempty"`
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

func (d *Daemon) readReleaseFeed() releaseFeedConfig {
	feedPath := filepath.Join(d.opts.StateDir, "release-feed.json")
	if b, err := os.ReadFile(feedPath); err == nil {
		var cfg releaseFeedConfig
		if json.Unmarshal(b, &cfg) == nil && cfg.URL != "" {
			cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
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

func (d *Daemon) detectArch(ctx context.Context) string {
	if b, err := os.ReadFile(apkArchFile); err == nil {
		if arch := strings.TrimSpace(string(b)); arch != "" {
			return arch
		}
	}
	if meta := d.readBuildMeta(); meta != nil {
		if a, ok := meta["target_arch"].(string); ok && a != "" {
			return a
		}
	}
	if out, err := d.plat.Runner.Run(ctx, "apk", "--print-arch"); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	return "unknown"
}

func (d *Daemon) readBuildMeta() map[string]any {
	out := map[string]any{"version": d.opts.Version}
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

func (d *Daemon) installedPackageVersion(ctx context.Context, pkgMgr, pkgName string) string {
	if pkgMgr != "apk" {
		return ""
	}
	if out, err := d.plat.Runner.Run(ctx, "apk", "list", "-I", pkgName); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if version := extractAPKVersion(pkgName, line); version != "" {
				return version
			}
		}
	}
	if out, err := d.plat.Runner.Run(ctx, "apk", "info", "-e", pkgName); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if version := extractAPKVersion(pkgName, line); version != "" {
				return version
			}
		}
	}
	return ""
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

func (d *Daemon) upgradeCheck(ctx context.Context) (map[string]any, error) {
	pol := loadUpdaterPolicy(d.opts.StateDir)
	feed := d.readReleaseFeed()
	if feed.URL == "" {
		return nil, errors.New("feed_not_configured")
	}
	if !strings.HasPrefix(feed.URL, "https://") && !feed.AllowInsecure {
		return nil, errors.New("feed_https_required")
	}
	httpCli := d.plat.HTTPClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL+"/manifest.json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpCli.Do(req)
	pol.LastCheckAt = time.Now().Unix()
	pol.CheckedAt = pol.LastCheckAt
	if err != nil {
		pol.LastError = err.Error()
		_ = saveUpdaterPolicy(d.opts.StateDir, pol)
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("feed_manifest_http_%d", resp.StatusCode)
		if err != nil {
			msg = err.Error()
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

func (d *Daemon) stageAndVerifyArtifacts(ctx context.Context, feed releaseFeedConfig, httpCli *http.Client, stageDir string, targets []releaseManifestArtifact) ([]string, error) {
	apkArgs := make([]string, 0, len(targets))
	for _, art := range targets {
		if !isSafeAPKArtifactName(art.Name) {
			return nil, fmt.Errorf("unsafe artifact name %q", art.Name)
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL+"/"+art.Name, nil)
		if rerr != nil {
			return nil, rerr
		}
		resp, derr := httpCli.Do(req)
		if derr != nil {
			return nil, derr
		}
		data, rerr2 := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		_ = resp.Body.Close()
		if rerr2 != nil || resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("download %s failed", art.Name)
		}
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), art.SHA256) {
			return nil, fmt.Errorf("sha256 mismatch for %s", art.Name)
		}
		if art.Size > 0 && int64(len(data)) != art.Size {
			return nil, fmt.Errorf("size mismatch for %s", art.Name)
		}
		dst := filepath.Join(stageDir, art.Name)
		if werr := atomicWriteFile(dst, data, 0o600); werr != nil {
			return nil, werr
		}
		if out, verr := d.plat.Runner.Run(ctx, "apk", "verify", dst); verr != nil {
			return nil, fmt.Errorf("apk verify failed for %s: %s", art.Name, strings.TrimSpace(string(out)))
		}
		apkArgs = append(apkArgs, dst)
	}
	return apkArgs, nil
}

func (d *Daemon) upgradeApply(ctx context.Context, component, requestedVersion string) (map[string]any, error) {
	feed := d.readReleaseFeed()
	if feed.URL == "" {
		return nil, errors.New("feed_not_configured")
	}
	lockFd, err := acquireOperatorLock()
	if err != nil {
		return nil, err
	}
	defer releaseOperatorLock(lockFd)

	if _, err := d.upgradeCheck(ctx); err != nil {
		return nil, err
	}
	rawMan, err := os.ReadFile(filepath.Join(d.opts.StateDir, "latest-manifest.json"))
	if err != nil {
		return nil, err
	}
	var man releaseManifestDoc
	if err := json.Unmarshal(rawMan, &man); err != nil {
		return nil, errors.New("invalid_feed_manifest")
	}

	arts, deps := selectManifestArtifacts(man, d.detectArch(ctx))
	var targets []releaseManifestArtifact
	for _, a := range arts {
		if component == "" || component == "all" || component == "netfleet" || component == a.Package {
			targets = append(targets, a)
		}
	}
	for _, a := range deps {
		if component == "mihomo" && a.Package == "mihomo-meta" {
			targets = append(targets, a)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("no_matching_upgrade_artifacts")
	}
	if requestedVersion != "" && man.PackageVersion != requestedVersion && component != "mihomo" {
		return nil, errors.New("requested_version_unavailable")
	}

	opID := fmt.Sprintf("upg-%d", time.Now().Unix())
	opDir := filepath.Join(upgradeWorkRoot, opID)
	stageDir := filepath.Join(opDir, "staging")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, err
	}
	httpCli := d.plat.HTTPClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 90 * time.Second}
	}

	apkArgs, err := d.stageAndVerifyArtifacts(ctx, feed, httpCli, stageDir, targets)
	if err != nil {
		return nil, err
	}
	simArgs := append([]string{"add", "--no-network", "--repositories-file", "/dev/null", "--simulate"}, apkArgs...)
	if out, serr := d.plat.Runner.Run(ctx, "apk", simArgs...); serr != nil {
		return nil, fmt.Errorf("apk simulate failed: %s", strings.TrimSpace(string(out)))
	}

	pol := loadUpdaterPolicy(d.opts.StateDir)
	pol.PreviousVersion = nonEmptyStr(d.installedPackageVersion(ctx, "apk", "opl-netfleet"), d.opts.Version)
	_ = saveUpdaterPolicy(d.opts.StateDir, pol)

	opStatus := UpgradeOpStatus{
		ID:        opID,
		State:     "running",
		Phase:     "staging",
		Target:    man.PackageVersion,
		StartedAt: time.Now().Unix(),
	}
	writeUpgradeOpStatus(opStatus)

	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "/usr/bin/netfleetd"
	}
	exeBytes, err := os.ReadFile(exePath)
	if err != nil {
		return nil, err
	}
	workerBin := filepath.Join(opDir, "netfleetd-worker")
	if err := atomicWriteFile(workerBin, exeBytes, 0o755); err != nil {
		return nil, err
	}

	logPath := filepath.Join(opDir, "worker.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(workerBin, "upgrade", "_commit",
		"--op-id", opID,
		"--stage-dir", stageDir,
		"--state-dir", d.opts.StateDir,
		"--target", man.PackageVersion,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	_ = cmd.Process.Release()
	_ = logFile.Close()

	d.apiSrv.EmitEvent("upgrade.started", "开始升级到 "+man.PackageVersion, map[string]any{"op_id": opID})
	return map[string]any{"started": true, "operation": opStatus}, nil
}

// RunUpgradeCommit executes the detached upgrade transaction after copying netfleetd to /tmp.
func RunUpgradeCommit(ctx context.Context, opID, stageDir, stateDir, targetVer string) error {
	op := UpgradeOpStatus{
		ID:        opID,
		State:     "running",
		Phase:     "applying",
		Target:    targetVer,
		StartedAt: time.Now().Unix(),
	}
	writeUpgradeOpStatus(op)

	ents, err := os.ReadDir(stageDir)
	if err != nil || len(ents) == 0 {
		op.State = "failed"
		op.Error = "staging_empty"
		op.FinishedAt = time.Now().Unix()
		writeUpgradeOpStatus(op)
		return errors.New("staging_empty")
	}
	apks := make([]string, 0, len(ents))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".apk") {
			apks = append(apks, filepath.Join(stageDir, e.Name()))
		}
	}
	if len(apks) == 0 {
		op.State = "failed"
		op.Error = "no_apk_staged"
		op.FinishedAt = time.Now().Unix()
		writeUpgradeOpStatus(op)
		return errors.New("no_apk_staged")
	}

	args := append([]string{"add", "--no-network", "--repositories-file", "/dev/null"}, apks...)
	if out, err := exec.CommandContext(ctx, "apk", args...).CombinedOutput(); err != nil {
		op.State = "failed"
		op.Error = strings.TrimSpace(string(out))
		op.Recovery = "unchanged"
		op.FinishedAt = time.Now().Unix()
		writeUpgradeOpStatus(op)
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
		pol.LastOp = &op
		_ = saveUpdaterPolicy(stateDir, pol)
		return nil
	}

	// Health verification timed out: attempt rollback to cached previous APKs, else DIRECT Fail-Open.
	op.Error = "post_upgrade_health_timeout"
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
				op.State = "failed"
				op.Recovery = "restored"
				op.FinishedAt = time.Now().Unix()
				writeUpgradeOpStatus(op)
				return errors.New("post_upgrade_health_timeout_restored")
			}
		}
	}
	_, _ = RunAction(ctx, DefaultDaemonSocket, stateDir, "disable", nil)
	op.State = "failed"
	op.Recovery = "direct"
	op.FinishedAt = time.Now().Unix()
	writeUpgradeOpStatus(op)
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

func nullableTimestamp(ts int64) any {
	if ts <= 0 {
		return nil
	}
	return ts
}
