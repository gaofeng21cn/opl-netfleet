package reconciler

import (
	"context"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type RecoveryState struct {
	Reason      string `json:"reason"`
	RequestedAt int64  `json:"requested_at"`
	RetryAt     int64  `json:"retry_at"`
	ProfileRef  string `json:"profile_ref"`
	State       string `json:"state"`
}

type Reconciler struct {
	queue         chan transaction
	done          chan struct{}
	once          sync.Once
	compiler      func(context.Context) (compiler.Compiled, error)
	mihomo        *MihomoClient
	platform      PlatformAdapter
	stateMu       sync.RWMutex
	state         RuntimeState
	recoveryPath  string
	recovery      RecoveryState
	runtimeHealth RuntimeHealthMonitor
}

type transaction struct {
	ctx    context.Context
	fn     func(context.Context) error
	result chan error
}

func New(platform PlatformAdapter, client *MihomoClient, recoveryPath string) *Reconciler {
	if platform == nil {
		platform = NoopPlatform{}
	}
	r := &Reconciler{
		queue:        make(chan transaction),
		done:         make(chan struct{}),
		platform:     platform,
		mihomo:       client,
		recoveryPath: recoveryPath,
	}
	if recoveryPath != "" {
		_ = r.loadRecovery()
	}
	go r.loop()
	return r
}

func (r *Reconciler) loop() {
	for {
		select {
		case tx := <-r.queue:
			tx.result <- tx.fn(tx.ctx)
		case <-r.done:
			return
		}
	}
}

func (r *Reconciler) Submit(ctx context.Context, fn func(context.Context) error) error {
	result := make(chan error, 1)
	select {
	case r.queue <- transaction{ctx: ctx, fn: fn, result: result}:
	case <-r.done:
		return errors.New("reconciler closed")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-result:
		return err
	case <-r.done:
		return errors.New("reconciler closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Reconciler) Close() { r.once.Do(func() { close(r.done) }) }
func (r *Reconciler) SetCompiler(fn func(context.Context) (compiler.Compiled, error)) {
	r.compiler = fn
}

// SetClient updates the live Mihomo controller client on the reconciler actor goroutine
// without discarding accumulated runtime health/recovery state.
func (r *Reconciler) SetClient(c *MihomoClient) {
	if r == nil {
		return
	}
	_ = r.Submit(context.Background(), func(context.Context) error {
		r.stateMu.Lock()
		r.mihomo = c
		r.stateMu.Unlock()
		return nil
	})
}

func (r *Reconciler) controllerClient() *MihomoClient {
	r.stateMu.RLock()
	defer r.stateMu.RUnlock()
	return r.mihomo
}

func (r *Reconciler) SetRuntimeState(ctx context.Context, active, runtimeOK, clearRoutes bool) error {
	return r.Submit(ctx, func(context.Context) error {
		r.stateMu.Lock()
		defer r.stateMu.Unlock()
		r.state.Active = active
		r.state.RuntimeOK = runtimeOK
		if clearRoutes {
			r.state.Routes = nil
		}
		if runtimeOK {
			r.state.LastError = ""
		}
		r.state.UpdatedAt = time.Now()
		return nil
	})
}

func (r *Reconciler) HydrateFromLive(ctx context.Context, p policy.PolicyDocumentV3, man compiler.Manifest) error {
	client := r.controllerClient()
	if client == nil {
		return errors.New("mihomo client unavailable")
	}
	proxies, err := client.GetProxies(ctx)
	if err != nil {
		return err
	}
	if len(proxies) == 0 {
		return errors.New("mihomo proxies unavailable")
	}

	nodes := make(map[string]compiler.ManifestNode, len(man.Nodes))
	for _, node := range man.Nodes {
		nodes[compiler.NodeName(node.ProviderID, node.Name)] = node
	}
	groupRoutes := make(map[string]string, len(man.RouteUnits))
	for _, unit := range man.RouteUnits {
		groupRoutes[unit.Group] = unit.ID
	}

	routes := make([]RouteState, 0, len(man.RouteUnits))
	for _, unit := range man.RouteUnits {
		if egress, exists := p.Egresses[unit.EgressID]; exists && !egress.Enabled {
			continue
		}
		route := RouteState{
			ID: unit.ID, EgressID: unit.EgressID, Name: unit.Name,
			FallbackRouteUnitID: unit.FallbackRouteUnitID,
		}
		route.SelectedGroup, route.SelectedLeaf, route.DataPath = liveRoutePath(unit, proxies, groupRoutes, nodes)
		switch route.DataPath {
		case "direct":
			route.State = "direct_degraded"
			if unit.EgressID == "direct" {
				route.State = "normal"
			}
		case "fallback":
			route.State = "fallback_degraded"
		case "preferred":
			route.State = "normal"
		}
		if node, exists := nodes[route.SelectedLeaf]; exists {
			route.ProviderID, route.RegionID, route.Role = node.ProviderID, node.RegionID, node.Role
		}
		routes = append(routes, route)
	}

	return r.Submit(ctx, func(context.Context) error {
		r.stateMu.Lock()
		defer r.stateMu.Unlock()
		previous := make(map[string]RouteState, len(r.state.Routes))
		for _, route := range r.state.Routes {
			previous[route.ID] = route
		}
		for i := range routes {
			route := &routes[i]
			prior := previous[route.ID]
			if route.DataPath == "preferred" && prior.DataPath == "preferred" && route.SelectedLeaf == prior.SelectedLeaf {
				route.DelayMS = prior.DelayMS
				route.Qualification = prior.Qualification
				route.UnknownRounds = prior.UnknownRounds
				route.SwitchedAt = prior.SwitchedAt
			}
		}
		r.state.Routes = routes
		r.state.Active = true
		r.state.RuntimeOK = true
		r.state.LastError = ""
		r.state.UpdatedAt = time.Now()
		return nil
	})
}

func liveRoutePath(unit compiler.RouteUnit, proxies map[string]ProxyInfo, groupRoutes map[string]string, nodes map[string]compiler.ManifestNode) (group, leaf, path string) {
	current := unit.Group
	fallback := false
	for depth := 0; depth <= 8; depth++ {
		switch current {
		case "DIRECT", "NETFLEET-DIRECT-GUARD":
			return unit.Group, current, "direct"
		case "", "REJECT", "REJECT-DROP", "COMPATIBLE", "PASS":
			return "", "", ""
		}
		proxy, exists := proxies[current]
		if proxy.Now == "" {
			if _, known := nodes[current]; group != "" && (known || (exists && len(proxy.All) == 0)) {
				if fallback {
					return group, current, "fallback"
				}
				return group, current, "preferred"
			}
			break
		}
		if id := groupRoutes[current]; id != "" && id != unit.ID {
			fallback = true
		}
		group, current = current, proxy.Now
	}
	return "", "", ""
}

func (r *Reconciler) Snapshot() RuntimeState {
	r.stateMu.RLock()
	defer r.stateMu.RUnlock()
	s := r.state
	s.Routes = append([]RouteState(nil), s.Routes...)
	return s
}

func (r *Reconciler) RecoveryInfo() *RecoveryState {
	r.stateMu.RLock()
	defer r.stateMu.RUnlock()
	if r.recovery.State == "" {
		return nil
	}
	cp := r.recovery
	return &cp
}

// SetRoutes stores route unit state inside the serialized mutation queue.
func (r *Reconciler) SetRoutes(ctx context.Context, routes []RouteState) error {
	return r.Submit(ctx, func(context.Context) error {
		r.stateMu.Lock()
		r.state.Routes = append([]RouteState(nil), routes...)
		r.state.UpdatedAt = time.Now()
		r.stateMu.Unlock()
		return nil
	})
}

func (r *Reconciler) Apply(ctx context.Context, compiled compiler.Compiled, configPath string) error {
	return r.Submit(ctx, func(ctx context.Context) error { return r.applyLocked(ctx, compiled, configPath) })
}

func (r *Reconciler) applyLocked(ctx context.Context, compiled compiler.Compiled, configPath string) error {
	if configPath != "" {
		if err := atomicBytes(configPath, compiled.YAML); err != nil {
			return err
		}
		if r.mihomo != nil {
			if err := r.mihomo.PutConfig(ctx, configPath); err != nil {
				return err
			}
		}
	}
	r.stateMu.Lock()
	r.state.Active = true
	r.state.RuntimeOK = true
	r.state.UpdatedAt = time.Now()
	r.state.LastError = ""
	r.stateMu.Unlock()
	return nil
}

// HotReload performs a non-disruptive Level 3 reload using PUT /configs?force=true,
// with best-effort restoration of existing route selections after a successful reload.
func (r *Reconciler) HotReload(ctx context.Context, prevConfigPath string, nextCompiled compiler.Compiled, nextConfigPath, mihomoBin string, closeGroups []string) error {
	return r.Submit(ctx, func(ctx context.Context) error {
		var prevBytes []byte
		if prevConfigPath != "" {
			prevBytes, _ = os.ReadFile(prevConfigPath)
		} else if nextConfigPath != "" {
			prevBytes, _ = os.ReadFile(nextConfigPath)
		}

		snapshot := r.Snapshot().Routes
		choiceByGroup := map[string]string{}
		for _, rs := range snapshot {
			if rs.SelectedGroup != "" && rs.SelectedLeaf != "" {
				choiceByGroup[rs.SelectedGroup] = rs.SelectedLeaf
			}
		}

		if nextConfigPath != "" {
			tmpPath := filepath.Join(filepath.Dir(nextConfigPath), fmt.Sprintf(".validate-%d.yaml", time.Now().UnixNano()))
			if err := atomicBytes(tmpPath, nextCompiled.YAML); err != nil {
				return err
			}
			defer os.Remove(tmpPath)
			if mihomoBin != "" {
				err := ValidateWithMihomo(ctx, mihomoBin, tmpPath)
				os.Remove(tmpPath)
				if err != nil {
					return err
				}
			}
		}

		rollbackInPlace := func(cause error) error {
			if len(prevBytes) == 0 || nextConfigPath == "" {
				return cause
			}
			if werr := atomicBytes(nextConfigPath, prevBytes); werr != nil {
				return fmt.Errorf("%w (rollback write failed: %v)", cause, werr)
			}
			if r.mihomo != nil {
				if perr := r.mihomo.PutConfig(ctx, nextConfigPath); perr != nil {
					return fmt.Errorf("%w (rollback reload failed: %v)", cause, perr)
				}
				for g, leaf := range choiceByGroup {
					_ = r.mihomo.Select(ctx, g, leaf)
				}
			}
			return cause
		}

		if nextConfigPath != "" {
			if err := atomicBytes(nextConfigPath, nextCompiled.YAML); err != nil {
				return err
			}
		}
		if r.mihomo != nil {
			if err := r.mihomo.PutConfig(ctx, nextConfigPath); err != nil {
				return rollbackInPlace(err)
			}
			// Restore previous selections that still exist in the new topology.
			restored := map[string]string{}
			for _, u := range nextCompiled.Manifest.RouteUnits {
				choice, ok := choiceByGroup[u.Group]
				if !ok {
					choice = choiceByGroup[u.Name+" · 优选"]
				}
				if choice == "" || !containsString(u.Members, choice) {
					continue
				}
				if err := r.mihomo.Select(ctx, u.Group, choice); err != nil {
					slog.Warn("reload could not restore selector", "group", u.Group, "error", err)
					continue
				}
				restored[u.Group] = choice
			}
			if len(restored) > 0 {
				proxies, err := r.mihomo.GetProxies(ctx)
				if err != nil {
					slog.Warn("reload could not read selector state", "error", err)
				} else {
					for group, choice := range restored {
						if proxies[group].Now != choice {
							slog.Warn("reload selector choice has not converged", "group", group)
						}
					}
				}
			}
			if len(closeGroups) > 0 {
				_, _ = r.mihomo.CloseGroupConnections(ctx, closeGroups)
			}
		}

		r.stateMu.Lock()
		r.state.Active = true
		r.state.RuntimeOK = true
		r.state.UpdatedAt = time.Now()
		r.state.LastError = ""
		r.stateMu.Unlock()
		return nil
	})
}

func (r *Reconciler) EarlyCommit(ctx context.Context, routeGroup, leaf string) error {
	return r.Submit(ctx, func(ctx context.Context) error {
		if r.mihomo == nil {
			return errors.New("mihomo client is not configured")
		}
		if err := r.mihomo.Select(ctx, routeGroup, leaf); err != nil {
			return err
		}
		now := time.Now()
		r.stateMu.Lock()
		for i := range r.state.Routes {
			if r.state.Routes[i].SelectedGroup == routeGroup || r.state.Routes[i].Name == routeGroup {
				if r.state.Routes[i].SelectedLeaf != "" && r.state.Routes[i].SelectedLeaf != leaf {
					r.state.Routes[i].SwitchedAt = now
				}
				r.state.Routes[i].SelectedLeaf = leaf
				r.state.Routes[i].DataPath = "preferred"
				r.state.Routes[i].State = "normal"
			}
		}
		r.state.UpdatedAt = now
		r.stateMu.Unlock()
		return nil
	})
}

func (r *Reconciler) Enable(ctx context.Context, compiled compiler.Compiled, configPath string) error {
	return r.Submit(ctx, func(ctx context.Context) error {
		ok, err := r.platform.Ready(ctx)
		if err != nil || !ok {
			if err == nil {
				err = errors.New("platform not ready")
			}
			return err
		}
		return r.applyLocked(ctx, compiled, configPath)
	})
}

func (r *Reconciler) Resume(ctx context.Context, compiled compiler.Compiled, configPath string) error {
	return r.Submit(ctx, func(ctx context.Context) error {
		ok, err := r.platform.Ready(ctx)
		if err != nil || !ok {
			if err == nil {
				err = errors.New("platform not ready")
			}
			return err
		}
		if err := r.applyLocked(ctx, compiled, configPath); err != nil {
			return err
		}
		r.stateMu.Lock()
		r.recovery = RecoveryState{}
		r.state.Recovery = ""
		r.state.RuntimeOK = true
		r.stateMu.Unlock()
		if r.recoveryPath != "" {
			_ = os.Remove(r.recoveryPath)
		}
		return nil
	})
}
