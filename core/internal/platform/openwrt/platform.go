package openwrt

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

// Platform implements OpenWrt native-mihomo / nikki-mihomo lifecycle and compilation.
type Platform struct {
	StateRoot    string
	BackendFile  string
	Gateway      *Gateway
	Runner       CommandRunner
	MihomoClient *reconciler.MihomoClient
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
			cli := UnixHTTPClient(p.Gateway.sockPath(), 15*time.Second)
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
		Client:  &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second},
	}, nil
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

	compiled, err := compiler.Compile(compiler.CompileOptions{
		Policy:           pol,
		Base:             base,
		Sources:          sources,
		OutputDir:        p.ProviderStageDir(),
		MixedPort:        mixed,
		ControllerAddr:   listen,
		ControllerSecret: secret,
	})
	if err != nil {
		return compiler.Compiled{}, err
	}
	// Resolve relative rule-provider ./rulesets/<id>.mrs paths into the active ruleset dir,
	// staging missing rulesets from local package or state directories if present.
	if rpMap, ok := compiled.Config["rule-providers"].(map[string]any); ok {
		rsDir := p.RulesetDir()
		if p.BackendKind() == "nikki-mihomo" {
			_ = os.MkdirAll(rsDir, 0o755)
		} else {
			_ = ensurePrivateDir(rsDir)
		}
		for k, v := range rpMap {
			if m, ok := v.(map[string]any); ok {
				if rel, ok := m["path"].(string); ok && strings.HasPrefix(rel, "./rulesets/") {
					name := strings.TrimPrefix(rel, "./rulesets/")
					dst := filepath.Join(rsDir, name)
					m["path"] = dst
					if _, serr := os.Stat(dst); serr != nil {
						for _, srcDir := range []string{
							"/usr/share/opl-netfleet/rulesets",
							filepath.Join(p.StateRoot, "rulesets"),
							filepath.Join(p.StateRoot, "native", "run", "rulesets"),
						} {
							if srcDir == rsDir {
								continue
							}
							if b, rerr := os.ReadFile(filepath.Join(srcDir, name)); rerr == nil {
								_ = atomicWriteFile(dst, b, 0o600)
								break
							}
						}
					}
				}
				rpMap[k] = m
			}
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
