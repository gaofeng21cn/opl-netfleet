package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/runtimeprofile"
)

// Platform implements OpenWrt native-mihomo / nikki-mihomo lifecycle and compilation.
type Platform struct {
	StateRoot         string
	BackendFile       string
	Gateway           *Gateway
	Runner            CommandRunner
	MihomoClient      *reconciler.MihomoClient
	HTTPClient        *http.Client
	Probes            *prober.ProbePackage
	DirectCDN         *directcdn.Manager
	RulesetsLockBytes []byte
	BuildVersion      string
	BuildCommit       string
	RuleBundleVersion string
}

func NewPlatform(stateRoot string, gw *Gateway) *Platform {
	if stateRoot == "" {
		stateRoot = "/etc/opl-netfleet"
	}
	if gw == nil {
		gw = NewGateway(GatewayConfig{StateRoot: stateRoot})
	}
	return &Platform{
		StateRoot:   stateRoot,
		BackendFile: gw.cfg.BackendFile,
		Gateway:     gw,
		Runner:      gw.cfg.Runner,
	}
}

func (p *Platform) BackendKind() string {
	return p.Gateway.backendKind()
}

func (p *Platform) ProfilesDir() string {
	if p.BackendKind() == "nikki-mihomo" {
		return "/etc/nikki/profiles"
	}
	return filepath.Join(p.Gateway.cfg.NativeRoot, "profiles")
}

func (p *Platform) SubscriptionsDir() string {
	if p.BackendKind() == "nikki-mihomo" {
		return "/etc/nikki/subscriptions"
	}
	return filepath.Join(p.Gateway.cfg.NativeRoot, "subscriptions")
}

func (p *Platform) ProviderStageDir() string {
	if p.BackendKind() == "nikki-mihomo" {
		return "/etc/nikki/profiles/opl-netfleet"
	}
	return filepath.Join(p.Gateway.cfg.RunDir, "providers")
}

func (p *Platform) RulesetDir() string {
	if p.BackendKind() == "nikki-mihomo" {
		return "/etc/nikki/run/rulesets"
	}
	return filepath.Join(p.Gateway.cfg.RunDir, "rulesets")
}

func (p *Platform) EffectiveConfigPath() string {
	if p.BackendKind() == "nikki-mihomo" {
		return "/etc/nikki/run/config.yaml"
	}
	return p.Gateway.configPath()
}

func (p *Platform) CompiledProfilePath() string {
	return filepath.Join(p.ProfilesDir(), "OPL-NetFleet.json")
}

func (p *Platform) ControllerClient(ctx context.Context) (*reconciler.MihomoClient, error) {
	if p.MihomoClient != nil {
		return p.MihomoClient, nil
	}
	secret := p.Gateway.uciGet(ctx, "mixin", "api_secret", "")
	if p.BackendKind() == "native-mihomo" {
		if _, err := os.Stat(p.Gateway.sockPath()); err == nil {
			cli := UnixHTTPClient(p.Gateway.sockPath(), 30*time.Second)
			return &reconciler.MihomoClient{BaseURL: "http://localhost", Secret: secret, Client: cli}, nil
		}
	}
	listen := p.Gateway.uciGet(ctx, "mixin", "api_listen", "127.0.0.1:9090")
	hostPort := strings.Replace(listen, "0.0.0.0:", "127.0.0.1:", 1)
	if !strings.HasPrefix(hostPort, "http") {
		hostPort = "http://" + hostPort
	}
	return &reconciler.MihomoClient{
		BaseURL: hostPort,
		Secret:  secret,
		Client:  &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 5 * time.Second},
	}, nil
}

func readEffectiveProbeSlots(configPath, manifestPath string) []compiler.ProbeSlot {
	var slots []compiler.ProbeSlot
	if raw, err := os.ReadFile(configPath); err == nil {
		if config, err := ParseYAMLOrJSON(raw); err == nil {
			listeners, _ := config["listeners"].([]any)
			for _, entry := range listeners {
				listener, _ := entry.(map[string]any)
				name, _ := listener["name"].(string)
				if listener["type"] != "http" || !strings.HasPrefix(name, "NETFLEET-PROBE-SLOT-") {
					continue
				}
				users, _ := listener["users"].([]any)
				if len(users) == 0 {
					continue
				}
				user, _ := users[0].(map[string]any)
				password, _ := user["password"].(string)
				group, _ := listener["proxy"].(string)
				port := toInt(listener["port"])
				if port >= 1024 && port <= 65535 && strings.TrimSpace(password) != "" {
					slots = append(slots, compiler.ProbeSlot{Name: name, Group: group, Port: port, Password: password})
				}
			}
		}
	}
	if len(slots) > 0 {
		sort.Slice(slots, func(i, j int) bool { return slots[i].Name < slots[j].Name })
		return slots
	}
	if manifestPath != "" {
		var manifest compiler.Manifest
		if raw, err := os.ReadFile(manifestPath); err == nil && json.Unmarshal(raw, &manifest) == nil {
			return manifest.Slots
		}
	}
	return nil
}

func (p *Platform) StageSources(pol policy.PolicyDocumentV3) ([]compiler.Source, []string, error) {
	sources := []compiler.Source{}
	var allNames []string
	for _, pid := range policy.SortedIDs(pol.Providers) {
		pr := pol.Providers[pid]
		if !pr.Enabled {
			continue
		}
		sec := pr.Section
		if sec == "" {
			sec = pid
		}
		subPath := filepath.Join(p.SubscriptionsDir(), sec+".yaml")
		sub, err := compiler.ParseSubscriptionFile(subPath, pid, sec)
		if err != nil {
			continue
		}
		var quota policy.Quota
		if pr.Quota != nil {
			quota = *pr.Quota
		}
		sources = append(sources, compiler.SourceFromSubscription(sub, pr.Role, quota, nil))
		for _, n := range sub.Nodes {
			allNames = append(allNames, n.Name)
		}
	}
	return sources, allNames, nil
}

func (p *Platform) Compile(ctx context.Context, pol policy.PolicyDocumentV3, base policy.BaseBundle) (compiler.Compiled, error) {
	sources, _, err := p.StageSources(pol)
	if err != nil {
		return compiler.Compiled{}, err
	}
	mixed := toInt(p.Gateway.uciGet(ctx, "mixin", "mixed_port", "7890"))
	secret := p.Gateway.uciGet(ctx, "mixin", "api_secret", "")
	listen := p.Gateway.uciGet(ctx, "mixin", "api_listen", "0.0.0.0:9090")

	budget := runtimeprofile.Gateway()
	compiled, err := compiler.Compile(compiler.CompileOptions{
		Policy:                   pol,
		Base:                     base,
		BuiltinProbes:            p.Probes,
		Sources:                  sources,
		OutputDir:                p.ProviderStageDir(),
		ExistingSlots:            readEffectiveProbeSlots(p.EffectiveConfigPath(), filepath.Join(p.ProviderStageDir(), "manifest.json")),
		MixedPort:                mixed,
		MaxProbeSlots:            budget.MaxProbeSlots,
		PruneUnusedRuleProviders: budget.PruneUnusedRuleProviders,
		ControllerAddr:           listen,
		ControllerSecret:         secret,
	})
	if err != nil {
		return compiler.Compiled{}, err
	}
	compiled.Manifest.BuiltByVersion = p.BuildVersion
	compiled.Manifest.BuiltByCommit = p.BuildCommit
	compiled.Manifest.RuleBundleVersion = p.RuleBundleVersion
	if p.DirectCDN != nil {
		_ = p.DirectCDN.ReconcilePolicy(pol)
		p.DirectCDN.ApplyConfigOverlay(compiled.Config, pol, p.BackendKind() == "nikki-mihomo")
	}
	// Resolve relative rule-provider ./rulesets/<id>.mrs paths into the active ruleset dir,
	// staging missing rulesets from local directories or locked upstream mirrors if present.
	if rpMap, ok := compiled.Config["rule-providers"].(map[string]any); ok && len(rpMap) > 0 {
		rsDir := p.RulesetDir()
		if p.BackendKind() == "nikki-mihomo" {
			_ = os.MkdirAll(rsDir, 0o755)
		} else {
			_ = ensurePrivateDir(rsDir)
		}
		needed := map[string]bool{}
		for k, v := range rpMap {
			if m, ok := v.(map[string]any); ok {
				if rel, ok := m["path"].(string); ok && strings.HasPrefix(rel, "./rulesets/") {
					name := strings.TrimPrefix(rel, "./rulesets/")
					id := strings.TrimSuffix(name, ".mrs")
					needed[id] = true
					m["path"] = filepath.Join(rsDir, name)
				}
				rpMap[k] = m
			}
		}
		if err := p.EnsureRulesets(ctx, needed); err != nil {
			return compiler.Compiled{}, err
		}
	}
	rawJSON, err := marshalJSON(compiled.Config)
	if err != nil {
		return compiler.Compiled{}, err
	}
	if err := atomicWriteFile(p.CompiledProfilePath(), rawJSON, 0o600); err != nil {
		return compiler.Compiled{}, err
	}
	if err := atomicWriteFile(filepath.Join(p.ProviderStageDir(), "manifest.json"), marshalMust(compiled.Manifest), 0o600); err != nil {
		return compiler.Compiled{}, err
	}
	compiled.YAML = rawJSON
	return compiled, nil
}

// Implement reconciler.PlatformAdapter for native-mihomo & nikki-mihomo.
func (p *Platform) Start(ctx context.Context) error {
	if p.BackendKind() == "nikki-mihomo" {
		_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "nikki.config.enabled=1")
		_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "nikki.config.profile=file:OPL-NetFleet.json")
		_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "commit", "nikki")
		_, err := p.Runner.Run(ctx, "/etc/init.d/nikki", "restart")
		return err
	}
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "netfleet.config.enabled=1")
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "netfleet.config.profile=file:OPL-NetFleet.json")
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "commit", "netfleet")
	if _, err := p.Runner.Run(ctx, "/etc/init.d/"+p.Gateway.cfg.ServiceName, "restart"); err != nil {
		return err
	}
	_, err := p.Gateway.Attach(ctx)
	return err
}

func (p *Platform) Stop(ctx context.Context) error {
	if p.BackendKind() == "nikki-mihomo" {
		_, err := p.Runner.Run(ctx, "/etc/init.d/nikki", "stop")
		return err
	}
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "netfleet.config.enabled=0")
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "commit", "netfleet")
	_, err := p.Runner.Run(ctx, "/etc/init.d/"+p.Gateway.cfg.ServiceName, "stop")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, run, _ := p.Gateway.processState(ctx)
		pidOut, pidErr := p.Runner.Run(ctx, "pidof", "mihomo")
		if !run && (pidErr != nil || strings.TrimSpace(string(pidOut)) == "") {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	_ = p.Gateway.Cleanup(ctx)
	return err
}

func (p *Platform) Recover(ctx context.Context, ref string) error {
	if ref == "" {
		ref = "file:Original.json"
	}
	if p.BackendKind() == "nikki-mihomo" {
		_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "nikki.config.profile="+ref)
		_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "commit", "nikki")
		_, err := p.Runner.Run(ctx, "/etc/init.d/nikki", "restart")
		return err
	}
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "set", "netfleet.config.profile="+ref)
	_, _ = p.Runner.Run(ctx, p.Gateway.cfg.UCIBin, "commit", "netfleet")
	_, err := p.Runner.Run(ctx, "/etc/init.d/"+p.Gateway.cfg.ServiceName, "restart")
	return err
}

func (p *Platform) Passthrough(ctx context.Context) (bool, bool, error) {
	if p.BackendKind() == "nikki-mihomo" {
		_, err := p.Runner.Run(ctx, "/etc/init.d/nikki", "stop")
		return err == nil, true, err
	}
	_, _ = p.Runner.Run(ctx, "/etc/init.d/"+p.Gateway.cfg.ServiceName, "stop")
	err := p.Gateway.Cleanup(ctx)
	st := p.Gateway.Status(ctx)
	return err == nil && boolVal(st["clean"]), true, err
}

func (p *Platform) Ready(ctx context.Context) (bool, error) {
	if p.BackendKind() == "nikki-mihomo" {
		cli, err := p.ControllerClient(ctx)
		if err != nil {
			return false, nil
		}
		_, verr := cli.Do(ctx, http.MethodGet, "/version", nil)
		return verr == nil, nil
	}
	st := p.Gateway.Status(ctx)
	return boolVal(st["ready"]), nil
}

func marshalMust(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(b, '\n')
}

type rulesetLockSpec struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

type rulesetLockDocument struct {
	Rulesets []rulesetLockSpec `json:"rulesets"`
}

func (p *Platform) effectiveRulesetsLockBytes() ([]byte, error) {
	if len(p.RulesetsLockBytes) > 0 {
		return p.RulesetsLockBytes, nil
	}
	activeLock := filepath.Join(p.StateRoot, "rule-bundle", "active", "rulesets.lock.json")
	if b, err := os.ReadFile(activeLock); err == nil && len(b) > 0 {
		return b, nil
	}
	b, err := os.ReadFile(filepath.Join(p.StateRoot, "rulesets.lock.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return b, nil
}

// EnsureRulesets verifies locked .mrs files in RulesetDir, copying valid local copies
// and downloading missing or mismatched rulesets with strict size and SHA-256 checks.
func (p *Platform) EnsureRulesets(ctx context.Context, onlyIDs map[string]bool) error {
	lockBytes, err := p.effectiveRulesetsLockBytes()
	if err != nil || len(lockBytes) == 0 {
		return err
	}
	return p.EnsureRulesetsFromLock(ctx, lockBytes, "", "", onlyIDs)
}

func (p *Platform) EnsureRulesetsFromLock(ctx context.Context, lockBytes []byte, mirrorOrigin, bearerToken string, onlyIDs map[string]bool) error {
	if len(lockBytes) == 0 {
		return nil
	}
	var lock rulesetLockDocument
	if err := json.Unmarshal(lockBytes, &lock); err != nil {
		return fmt.Errorf("parse rulesets.lock.json: %w", err)
	}
	rsDir := p.RulesetDir()
	mode := os.FileMode(0o600)
	if p.BackendKind() == "nikki-mihomo" {
		_ = os.MkdirAll(rsDir, 0o755)
		mode = 0o644
	} else {
		_ = ensurePrivateDir(rsDir)
	}
	cacheDir := filepath.Join(p.StateRoot, "rulesets")
	_ = os.MkdirAll(cacheDir, 0o755)

	searchDirs := []string{
		"/usr/share/opl-netfleet/rulesets",
		cacheDir,
		filepath.Join(p.StateRoot, "native", "run", "rulesets"),
	}
	httpCli := p.HTTPClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 20 * time.Second}
	}

	downloadVerified := func(reqURL, bearer string, wantSize int64, wantSHA string) ([]byte, bool) {
		if reqURL == "" {
			return nil, false
		}
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if reqErr != nil {
			return nil, false
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, doErr := httpCli.Do(req)
		if doErr != nil {
			return nil, false
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK || !matchesRulesetDigest(body, wantSize, wantSHA) {
			return nil, false
		}
		return body, true
	}

	var failed []string
	lockIDs := map[string]bool{}
	trimmedMirror := strings.TrimRight(strings.TrimSpace(mirrorOrigin), "/")
	for _, rs := range lock.Rulesets {
		if rs.ID != "" {
			lockIDs[rs.ID] = true
		}
		if rs.ID == "" || (len(onlyIDs) > 0 && !onlyIDs[rs.ID]) {
			continue
		}
		name := rs.ID + ".mrs"
		dst := filepath.Join(rsDir, name)
		if data, rerr := os.ReadFile(dst); rerr == nil && matchesRulesetDigest(data, rs.SizeBytes, rs.SHA256) {
			continue
		}
		staged := false
		for _, dir := range searchDirs {
			if dir == rsDir {
				continue
			}
			if data, rerr := os.ReadFile(filepath.Join(dir, name)); rerr == nil && matchesRulesetDigest(data, rs.SizeBytes, rs.SHA256) {
				if werr := atomicWriteFile(dst, data, mode); werr == nil {
					staged = true
					break
				}
			}
		}
		if staged {
			continue
		}
		var body []byte
		var ok bool
		if trimmedMirror != "" {
			mirrorURL := fmt.Sprintf("%s/api/v1/agent/rulesets/%s?sha256=%s", trimmedMirror, name, rs.SHA256)
			body, ok = downloadVerified(mirrorURL, bearerToken, rs.SizeBytes, rs.SHA256)
		}
		if !ok && rs.URL != "" {
			body, ok = downloadVerified(rs.URL, "", rs.SizeBytes, rs.SHA256)
		}
		if !ok {
			failed = append(failed, rs.ID)
			continue
		}
		if cacheDir != rsDir {
			_ = atomicWriteFile(filepath.Join(cacheDir, name), body, 0o644)
		}
		if werr := atomicWriteFile(dst, body, mode); werr != nil {
			failed = append(failed, rs.ID)
		}
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		return fmt.Errorf("missing or invalid rulesets: %s", strings.Join(failed, ", "))
	}
	// Retired .mrs cleanup is deferred to PruneUnusedRulesets after reload and commit succeed.
	return nil
}

func (p *Platform) rulesetIDsInConfig(cfg map[string]any) map[string]bool {
	rpMap, ok := cfg["rule-providers"].(map[string]any)
	if !ok || len(rpMap) == 0 {
		return nil
	}
	cleanRSDir := filepath.Clean(p.RulesetDir())
	ids := map[string]bool{}
	for _, v := range rpMap {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		rawPath, _ := m["path"].(string)
		if !strings.HasSuffix(rawPath, ".mrs") {
			continue
		}
		if strings.HasPrefix(rawPath, "./rulesets/") || filepath.Clean(filepath.Dir(rawPath)) == cleanRSDir {
			id := strings.TrimSuffix(filepath.Base(rawPath), ".mrs")
			if id != "" {
				ids[id] = true
			}
		}
	}
	return ids
}

// PruneUnusedRulesets removes retired .mrs files from the active ruleset and cache directories
// once a newly compiled profile has been reloaded and committed.
func (p *Platform) PruneUnusedRulesets(lockBytes []byte, keepIDs map[string]bool) {
	if len(keepIDs) == 0 {
		return
	}
	if len(lockBytes) == 0 {
		var err error
		lockBytes, err = p.effectiveRulesetsLockBytes()
		if err != nil || len(lockBytes) == 0 {
			return
		}
	}
	var lock rulesetLockDocument
	if err := json.Unmarshal(lockBytes, &lock); err != nil {
		return
	}
	lockIDs := make(map[string]bool, len(lock.Rulesets))
	for _, rs := range lock.Rulesets {
		if rs.ID != "" {
			lockIDs[rs.ID] = true
		}
	}
	rsDir := p.RulesetDir()
	cacheDir := filepath.Join(p.StateRoot, "rulesets")
	for _, dir := range []string{rsDir, cacheDir} {
		if entries, rerr := os.ReadDir(dir); rerr == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mrs") {
					continue
				}
				id := strings.TrimSuffix(entry.Name(), ".mrs")
				if !lockIDs[id] && !keepIDs[id] {
					_ = os.Remove(filepath.Join(dir, entry.Name()))
				}
			}
		}
	}
}

func matchesRulesetDigest(data []byte, wantSize int64, wantSHA string) bool {
	if len(data) == 0 {
		return false
	}
	if wantSize > 0 && int64(len(data)) != wantSize {
		return false
	}
	if wantSHA != "" {
		sum := sha256.Sum256(data)
		if !bytes.EqualFold([]byte(hex.EncodeToString(sum[:])), []byte(wantSHA)) {
			return false
		}
	}
	return true
}
