package reconciler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

type PlatformAdapter interface {
	Start(context.Context) error
	Stop(context.Context) error
	Recover(context.Context, string) error
	Passthrough(context.Context) (safe bool, persistent bool, err error)
	Ready(context.Context) (bool, error)
}

type NoopPlatform struct{}

func (NoopPlatform) Start(context.Context) error                     { return nil }
func (NoopPlatform) Stop(context.Context) error                      { return nil }
func (NoopPlatform) Recover(context.Context, string) error           { return nil }
func (NoopPlatform) Passthrough(context.Context) (bool, bool, error) { return true, true, nil }
func (NoopPlatform) Ready(context.Context) (bool, error)             { return true, nil }

type MihomoClient struct {
	BaseURL string
	Secret  string
	Client  *http.Client
}

type ProxyInfo struct {
	Name  string   `json:"name"`
	Type  string   `json:"type"`
	Now   string   `json:"now"`
	All   []string `json:"all"`
	Alive bool     `json:"alive"`
}

type ConnectionInfo struct {
	ID              string         `json:"id"`
	Destination     string         `json:"destination"`
	DestinationPort string         `json:"destination_port"`
	Network         string         `json:"network"`
	Chains          []string       `json:"chains"`
	Rule            string         `json:"rule"`
	RulePayload     string         `json:"rulePayload"`
	Upload          int64          `json:"upload"`
	Download        int64          `json:"download"`
	Metadata        map[string]any `json:"metadata"`
}

// TrafficTotals reports cumulative byte counters from Mihomo /connections.
type TrafficTotals struct {
	UploadBytes   int64 `json:"upload_bytes"`
	DownloadBytes int64 `json:"download_bytes"`
}

func (c *MihomoClient) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

func (c *MihomoClient) Do(ctx context.Context, method, path string, body any) (map[string]any, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, r)
	if err != nil {
		return nil, err
	}
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if msg, ok := out["message"].(string); ok && msg != "" {
			return out, fmt.Errorf("mihomo HTTP %s: %s", resp.Status, msg)
		}
		return out, fmt.Errorf("mihomo HTTP %s", resp.Status)
	}
	return out, nil
}

func (c *MihomoClient) PutConfig(ctx context.Context, configPath string) error {
	_, err := c.Do(ctx, http.MethodPut, "/configs?force=true", map[string]any{"path": configPath})
	return err
}

func (c *MihomoClient) Select(ctx context.Context, group, choice string) error {
	_, err := c.Do(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]any{"name": choice})
	return err
}

// SetSlot implements prober.SlotController so SlotPool can drive Mihomo probe slots directly.
func (c *MihomoClient) SetSlot(ctx context.Context, slot int, providerID, nodeName string) error {
	group := fmt.Sprintf("NETFLEET-PROBE-SLOT-%d", slot)
	target := compiler.NodeName(providerID, nodeName)
	if providerID == "" || strings.HasPrefix(nodeName, "[") {
		target = nodeName
	}
	return c.Select(ctx, group, target)
}

func (c *MihomoClient) GetProxies(ctx context.Context) (map[string]ProxyInfo, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/proxies", nil)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(raw["proxies"])
	if err != nil {
		return nil, err
	}
	var proxies map[string]ProxyInfo
	if err := json.Unmarshal(b, &proxies); err != nil {
		return nil, err
	}
	return proxies, nil
}

func (c *MihomoClient) GetConnections(ctx context.Context) ([]ConnectionInfo, error) {
	conns, _, _, err := c.GetConnectionsSummary(ctx)
	return conns, err
}

func (c *MihomoClient) GetConnectionsSummary(ctx context.Context) ([]ConnectionInfo, int64, int64, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return nil, 0, 0, err
	}
	b, err := json.Marshal(raw["connections"])
	if err != nil {
		return nil, 0, 0, err
	}
	var conns []ConnectionInfo
	if len(b) > 0 && string(b) != "null" {
		if err := json.Unmarshal(b, &conns); err != nil {
			return nil, 0, 0, err
		}
	}
	for i := range conns {
		if conns[i].Metadata != nil {
			if h, _ := conns[i].Metadata["host"].(string); h != "" {
				conns[i].Destination = h
			} else if ip, _ := conns[i].Metadata["destinationIP"].(string); ip != "" {
				conns[i].Destination = ip
			}
			if dp := conns[i].Metadata["destinationPort"]; dp != nil {
				conns[i].DestinationPort = fmt.Sprint(dp)
			}
			if nw, _ := conns[i].Metadata["network"].(string); nw != "" {
				conns[i].Network = nw
			}
		}
	}
	toInt64 := func(v any) int64 {
		switch x := v.(type) {
		case float64:
			return int64(x)
		case int64:
			return x
		case int:
			return int64(x)
		}
		return 0
	}
	return conns, toInt64(raw["uploadTotal"]), toInt64(raw["downloadTotal"]), nil
}

// GetTrafficTotals returns cumulative upload and download bytes from Mihomo /connections.
func (c *MihomoClient) GetTrafficTotals(ctx context.Context) (TrafficTotals, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return TrafficTotals{}, err
	}
	return TrafficTotals{
		UploadBytes:   nonNegativeInt64(raw["uploadTotal"]),
		DownloadBytes: nonNegativeInt64(raw["downloadTotal"]),
	}, nil
}

func nonNegativeInt64(v any) int64 {
	var n int64
	switch x := v.(type) {
	case float64:
		n = int64(x)
	case int64:
		n = x
	case int:
		n = int64(x)
	case json.Number:
		parsed, _ := x.Int64()
		n = parsed
	}
	if n < 0 {
		return 0
	}
	return n
}

func (c *MihomoClient) CloseConnections(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if _, err := c.Do(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *MihomoClient) CloseGroupConnections(ctx context.Context, groups []string) (int, error) {
	if len(groups) == 0 {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	wanted := map[string]bool{}
	for _, g := range groups {
		wanted[g] = true
	}
	ids := []string{}
	for _, conn := range conns {
		for _, chain := range conn.Chains {
			if wanted[chain] {
				ids = append(ids, conn.ID)
				break
			}
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// CloseStaleGroupConnections evicts active connections belonging to group whose
// proxy chain does not route through keepLeaf (for example, connections still
// pinned to a previous node or to a fallback trunk such as 海外加速 -> Gemini).
// When keepLeaf is empty, all connections in group are closed.
func (c *MihomoClient) CloseStaleGroupConnections(ctx context.Context, group, keepLeaf string) (int, error) {
	if strings.TrimSpace(group) == "" {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	ids := []string{}
	for _, conn := range conns {
		inGroup := false
		onKeep := false
		for _, chain := range conn.Chains {
			if chain == group {
				inGroup = true
			}
			if keepLeaf != "" && chain == keepLeaf {
				onKeep = true
			}
		}
		if inGroup && (keepLeaf == "" || !onKeep) {
			ids = append(ids, conn.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

type parsedCIDREntry struct {
	net       *net.IPNet
	canonical string
}

// CloseConnectionsMatchingPayloads evicts active connections matching a service's
// rule-set names, domain suffixes/exact domains, or IP CIDRs when a service card
// switches trunks or activates/deactivates an override. Connections already routed
// through keepGroup (when non-empty) are preserved.
func (c *MihomoClient) CloseConnectionsMatchingPayloads(ctx context.Context, ruleSets, domains, cidrs []string, keepGroup string) (int, error) {
	if len(ruleSets) == 0 && len(domains) == 0 && len(cidrs) == 0 {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	rsSet := make(map[string]bool, len(ruleSets))
	for _, rs := range ruleSets {
		if s := strings.ToLower(strings.TrimSpace(rs)); s != "" {
			rsSet[s] = true
		}
	}
	normDomains := make([]string, 0, len(domains))
	for _, d := range domains {
		if s := policy.NormalizeDomainSuffix(d); s != "" {
			normDomains = append(normDomains, s)
		}
	}
	var parsedNets []parsedCIDREntry
	for _, raw := range cidrs {
		if _, ipNet, perr := net.ParseCIDR(strings.TrimSpace(raw)); perr == nil && ipNet != nil {
			parsedNets = append(parsedNets, parsedCIDREntry{net: ipNet, canonical: strings.ToLower(ipNet.String())})
		}
	}

	ids := []string{}
	for _, conn := range conns {
		if keepGroup != "" && containsString(conn.Chains, keepGroup) {
			continue
		}
		payload := strings.ToLower(strings.TrimSpace(conn.RulePayload))
		matched := payload != "" && rsSet[payload]
		if !matched && len(normDomains) > 0 {
			host := strings.ToLower(strings.TrimSpace(conn.Destination))
			if host == "" && conn.Metadata != nil {
				host, _ = conn.Metadata["host"].(string)
				host = strings.ToLower(strings.TrimSpace(host))
			}
			for _, dom := range normDomains {
				if payload == dom || host == dom || strings.HasSuffix(host, "."+dom) {
					matched = true
					break
				}
			}
		}
		if !matched && len(parsedNets) > 0 {
			var dstIPStr string
			if conn.Metadata != nil {
				dstIPStr, _ = conn.Metadata["destinationIP"].(string)
			}
			if dstIPStr == "" {
				dstIPStr = conn.Destination
			}
			parsedIP := net.ParseIP(strings.TrimSpace(dstIPStr))
			for _, n := range parsedNets {
				if payload == n.canonical || (parsedIP != nil && n.net.Contains(parsedIP)) {
					matched = true
					break
				}
			}
		}
		if matched {
			ids = append(ids, conn.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// buyoutSelectionWeightMS applies a soft +60ms preference weight to non-expiring
// buyout traffic packs so periodic subscriptions (whose quota expires/resets) are
// consumed first when both providers are healthy in primary role, while still
// allowing buyout nodes to win seamlessly if subscription nodes degrade or lag.
const buyoutSelectionWeightMS = 60

type Candidate struct {
	ProviderID, RegionID, NodeUID, NodeName, Role, Billing string
	DelayMS                                                int
	EffectiveDelayMS                                       int
	Degraded                                               bool
	RemainingBytes                                         *int64
	Available                                              bool
	Qualification                                          prober.Verdict
}

func (c Candidate) effectiveDelay() int {
	if c.EffectiveDelayMS > 0 {
		return c.EffectiveDelayMS
	}
	return c.DelayMS
}

func (c Candidate) selectionDelay() int {
	d := c.effectiveDelay()
	if c.Billing == "buyout" {
		d += buyoutSelectionWeightMS
	}
	return d
}

type SelectionDecision struct {
	Candidate Candidate
	Changed   bool
	Reason    string
}

// candidateBucket implements the 6-bucket region-sticky total order in warm
// automatic mode (anchorRegion != "") and the 4-bucket health-role order on
// cold start or manual-region switches:
//
//   Warm (anchorRegion != ""): 0=same+healthy+primary, 1=same+healthy+reserve,
//     2=cross+healthy+primary, 3=cross+healthy+reserve, 4=same+degraded, 5=cross+degraded.
//   Cold (anchorRegion == ""): 0=healthy+primary, 1=healthy+reserve,
//     2=degraded+primary, 3=degraded+reserve.
func candidateBucket(c Candidate, anchorRegion string) int {
	if anchorRegion == "" {
		if !c.Degraded {
			if c.Role == "primary" {
				return 0
			}
			return 1
		}
		if c.Role == "primary" {
			return 2
		}
		return 3
	}
	sameReg := c.RegionID == anchorRegion
	if !c.Degraded {
		if sameReg {
			if c.Role == "primary" {
				return 0
			}
			return 1
		}
		if c.Role == "primary" {
			return 2
		}
		return 3
	}
	if sameReg {
		return 4
	}
	return 5
}

func compareCandidates(a, b Candidate, anchorRegion string) bool {
	ba, bb := candidateBucket(a, anchorRegion), candidateBucket(b, anchorRegion)
	if ba != bb {
		return ba < bb
	}
	if roleRank(a.Role) != roleRank(b.Role) {
		return roleRank(a.Role) < roleRank(b.Role)
	}
	da, db := a.selectionDelay(), b.selectionDelay()
	if da != db {
		return da < db
	}
	if billingRank(a.Billing) != billingRank(b.Billing) {
		return billingRank(a.Billing) < billingRank(b.Billing)
	}
	if a.RemainingBytes != nil && b.RemainingBytes != nil && *a.RemainingBytes != *b.RemainingBytes {
		return *a.RemainingBytes > *b.RemainingBytes
	}
	if a.ProviderID != b.ProviderID {
		return a.ProviderID < b.ProviderID
	}
	return a.NodeUID < b.NodeUID
}

func SelectBest(candidates []Candidate, current *Candidate, manualRegion string, regionMargin, leafMargin int) SelectionDecision {
	if regionMargin < 0 {
		regionMargin = 0
	}
	if leafMargin < 0 {
		leafMargin = 0
	}
	anchorRegion := ""
	if manualRegion == "" && current != nil && current.RegionID != "" {
		anchorRegion = current.RegionID
	}
	eligible := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if !c.Available || c.Qualification == prober.Denied {
			continue
		}
		if manualRegion != "" && c.RegionID != manualRegion {
			continue
		}
		eligible = append(eligible, c)
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		return compareCandidates(eligible[i], eligible[j], anchorRegion)
	})
	if len(eligible) == 0 {
		return SelectionDecision{Reason: "no eligible candidate"}
	}
	best := eligible[0]
	if current == nil {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "first eligible candidate"}
	}
	if manualRegion != "" && current.RegionID != manualRegion {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "manual region changed"}
	}
	if !current.Available || current.Qualification == prober.Denied {
		return SelectionDecision{Candidate: best, Changed: true, Reason: "current candidate unavailable"}
	}
	if same(current, best) {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "current candidate retained"}
	}
	bestBucket := candidateBucket(best, anchorRegion)
	curBucket := candidateBucket(*current, anchorRegion)
	if bestBucket < curBucket {
		reason := "higher stability tier available"
		if current.Degraded && !best.Degraded {
			reason = "degraded candidate escaped"
		} else if roleRank(best.Role) < roleRank(current.Role) {
			reason = "primary tier available"
		}
		return SelectionDecision{Candidate: best, Changed: true, Reason: reason}
	}
	if bestBucket > curBucket {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "region stickiness retained"}
	}
	curEff := current.selectionDelay()
	bestEff := best.selectionDelay()
	if current.Degraded {
		if curEff-bestEff < 35 {
			return SelectionDecision{Candidate: *current, Changed: false, Reason: "leaf switch margin not met"}
		}
		return SelectionDecision{Candidate: best, Changed: true, Reason: "candidate exceeds switch margin"}
	}
	if manualRegion != "" || current.RegionID == "" || best.RegionID == current.RegionID {
		if curEff-bestEff < effectiveSwitchMargin(curEff, leafMargin) {
			return SelectionDecision{Candidate: *current, Changed: false, Reason: "leaf switch margin not met"}
		}
	} else if curEff-bestEff < effectiveSwitchMargin(curEff, regionMargin) {
		return SelectionDecision{Candidate: *current, Changed: false, Reason: "region switch margin not met"}
	}
	return SelectionDecision{Candidate: best, Changed: true, Reason: "candidate exceeds switch margin"}
}

func effectiveSwitchMargin(currentDelayMS, configuredMargin int) int {
	if configuredMargin <= 0 {
		return 0
	}
	if currentDelayMS <= 0 {
		return configuredMargin
	}
	adaptive := currentDelayMS * 30 / 100
	if adaptive < 35 {
		adaptive = 35
	}
	if adaptive < configuredMargin {
		return adaptive
	}
	return configuredMargin
}

func roleRank(v string) int {
	if v == "primary" {
		return 0
	}
	return 1
}

func billingRank(v string) int {
	if v == "buyout" {
		return 1
	}
	return 0
}

func same(a *Candidate, b Candidate) bool {
	return a.ProviderID == b.ProviderID && a.NodeUID == b.NodeUID
}

func DegradedBackoff(failures int) time.Duration {
	steps := []time.Duration{60 * time.Second, 180 * time.Second, 300 * time.Second}
	if failures <= 1 {
		return steps[0]
	}
	if failures >= len(steps) {
		return steps[len(steps)-1]
	}
	return steps[failures-1]
}

type RouteState struct {
	ID, EgressID, Name, SelectedGroup, SelectedLeaf, ProviderID, RegionID, Role, DataPath, State string
	DelayMS                                                                                      int
	Qualification                                                                                prober.Verdict
	FallbackRouteUnitID                                                                          string
	UnknownRounds                                                                                int
	DegradedFailures                                                                             int
	NextRetryAt                                                                                  int64
	SwitchedAt                                                                                   time.Time
}

type RuntimeState struct {
	Active    bool
	RuntimeOK bool
	Recovery  string
	Routes    []RouteState
	LastError string
	UpdatedAt time.Time
}

// RuntimeHealthMonitor turns repeated !Ready observations into one recovery
// trigger per continuous unhealthy episode. A Ready observation resets the
// episode immediately.
type RuntimeHealthMonitor struct {
	UnhealthySince time.Time
	Triggered      bool
}

func (m *RuntimeHealthMonitor) Reset() {
	m.UnhealthySince = time.Time{}
	m.Triggered = false
}

func (m *RuntimeHealthMonitor) Observe(ready bool, grace time.Duration, now time.Time) bool {
	if grace <= 0 {
		grace = 45 * time.Second
	}
	if now.IsZero() {
		now = time.Now()
	}
	if ready {
		m.Reset()
		return false
	}
	if m.UnhealthySince.IsZero() {
		m.UnhealthySince = now
	}
	if m.Triggered || now.Sub(m.UnhealthySince) < grace {
		return false
	}
	m.Triggered = true
	return true
}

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

type RoundOptions struct {
	Policy                policy.PolicyDocumentV3
	Manifest              compiler.Manifest
	Probes                prober.ProbePackage
	Health                *prober.HealthTable
	SlotPool              *prober.SlotPool
	Executor              prober.ProbeExecutor
	Debounce              prober.DebouncePolicy
	LatencyURL            string
	ManualRegion          string
	TargetEgressID        string
	Layer1Client          *http.Client
	QuotaByProv           map[string]string
	RemainingBytesByProv         map[string]int64
	MaxDelayWait                 time.Duration
	MaxQualificationCacheEntries int
	BandwidthProbeURL     string
	BandwidthProbeBytes   int
	BandwidthProbeTimeout time.Duration
	BandwidthObserver     func(providerID, regionID, nodeUID string, bps int64, now time.Time)
	Now                   func() time.Time
	Abort                 func() bool
}

func selectionAborted(ctx context.Context, abort func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if abort != nil && abort() {
		return context.Canceled
	}
	return nil
}

func candidateAllowedInAuto(p policy.PolicyDocumentV3, eg policy.Egress, mn compiler.ManifestNode) bool {
	if reg, ok := p.Regions[mn.RegionID]; ok && reg.Mode == "manual_only" {
		return false
	}
	if eg.Scope != nil {
		if eg.Scope.Providers != nil && !eg.Scope.Providers.Allows(mn.ProviderID, false) {
			return false
		}
		if eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(mn.RegionID, false) {
			return false
		}
		if nf, ok := eg.Scope.Nodes[mn.ProviderID]; ok && !nf.Allows(mn.Name, false) {
			return false
		}
	}
	return true
}

// RunSelectionRound runs Layer 1 delay checks (with early commit), Layer 2 batch
// qualification probes over isolated slots, and Level 2 fallback transitions without
// escalating recoverable unknown verdicts into Level 4 recovery.
func (r *Reconciler) RunSelectionRound(ctx context.Context, opts RoundOptions) error {
	if err := selectionAborted(ctx, opts.Abort); err != nil {
		return err
	}
	client := r.controllerClient()
	if opts.Health == nil {
		opts.Health = prober.NewHealthTable()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Debounce.Now == nil {
		opts.Debounce = prober.DefaultDebouncePolicy()
	}
	sel := opts.Policy.EffectiveSelection()
	if opts.Debounce.UnknownGraceLimit == 0 {
		opts.Debounce.UnknownGraceLimit = sel.UnknownGraceRounds
	}
	policySHA, _ := opts.Policy.Revision()

	// Build current in-use lookup and RouteUnit states.
	currentRoutes := map[string]RouteState{}
	for _, rs := range r.Snapshot().Routes {
		currentRoutes[rs.ID] = rs
	}
	inUseLeaf := map[string]bool{}
	for _, rs := range currentRoutes {
		if rs.SelectedLeaf != "" {
			inUseLeaf[rs.SelectedLeaf] = true
		}
	}

	nodes := make([]prober.Node, 0, len(opts.Manifest.Nodes))
	nodeByFullName := map[string]compiler.ManifestNode{}
	for _, n := range opts.Manifest.Nodes {
		full := compiler.NodeName(n.ProviderID, n.Name)
		nodeByFullName[full] = n
		egManual := false
		for _, eg := range opts.Policy.Egresses {
			if eg.ManualRegion != "" && eg.ManualRegion == n.RegionID {
				egManual = true
			}
		}
		nodes = append(nodes, prober.Node{
			ProviderID:   n.ProviderID,
			Name:         n.Name,
			UID:          n.UID,
			Server:       n.Server,
			RegionID:     n.RegionID,
			Role:         n.Role,
			Billing:      n.Billing,
			InUse:        inUseLeaf[full],
			ManualRegion: egManual,
			QuotaState:   opts.QuotaByProv[n.ProviderID],
		})
	}

	effectiveManualRegion := func(egressID string) string {
		if m := opts.Policy.Egresses[egressID].ManualRegion; m != "" {
			return m
		}
		return opts.ManualRegion
	}
	activeUnits := make([]compiler.RouteUnit, 0, len(opts.Manifest.RouteUnits))
	for _, ru := range opts.Manifest.RouteUnits {
		if opts.TargetEgressID != "" && ru.EgressID != opts.TargetEgressID {
			continue
		}
		activeUnits = append(activeUnits, ru)
	}
	if opts.TargetEgressID != "" && len(activeUnits) == 0 {
		return nil
	}

	l1Nodes := nodes
	if opts.TargetEgressID != "" {
		wanted := map[string]bool{}
		for _, ru := range activeUnits {
			eg := opts.Policy.Egresses[ru.EgressID]
			mr := effectiveManualRegion(ru.EgressID)
			for _, full := range ru.Members {
				mn, ok := nodeByFullName[full]
				if !ok {
					continue
				}
				if mr != "" {
					if mn.RegionID != mr {
						continue
					}
				} else if !candidateAllowedInAuto(opts.Policy, eg, mn) {
					continue
				}
				wanted[full] = true
			}
		}
		l1Nodes = make([]prober.Node, 0, len(wanted))
		for _, n := range nodes {
			if wanted[compiler.NodeName(n.ProviderID, n.Name)] {
				l1Nodes = append(l1Nodes, n)
			}
		}
	}

	unitHasPrimary := map[string]bool{}
	unitHasPrimarySub := map[string]bool{}
	for _, ru := range activeUnits {
		eg := opts.Policy.Egresses[ru.EgressID]
		mr := effectiveManualRegion(ru.EgressID)
		for _, full := range ru.Members {
			mn, ok := nodeByFullName[full]
			if !ok || mn.Role != "primary" {
				continue
			}
			if mr != "" && mn.RegionID != mr {
				continue
			}
			if mr == "" && !candidateAllowedInAuto(opts.Policy, eg, mn) {
				continue
			}
			unitHasPrimary[ru.ID] = true
			if mn.Billing != "buyout" && opts.QuotaByProv[mn.ProviderID] != "exhausted" {
				unitHasPrimarySub[ru.ID] = true
				break
			}
		}
	}

	latencyCfg := prober.Layer1Config{
		GlobalConcurrency:      sel.MaxProbeConcurrency,
		PerProviderConcurrency: sel.PerProviderProbeConcurrency,
		URL:                    opts.LatencyURL,
		Timeout:                2 * time.Second,
		Now:                    opts.Now,
	}
	earlyCommitted := map[string]string{}
	if client != nil && len(l1Nodes) > 0 {
		latencyCfg.Secret = client.Secret
		earlyMu := sync.Mutex{}
		l1Ctx := ctx
		var cancelL1 context.CancelFunc
		if opts.MaxDelayWait > 0 {
			l1Ctx, cancelL1 = context.WithTimeout(ctx, opts.MaxDelayWait)
			defer cancelL1()
		}
		l1Client := opts.Layer1Client
		if l1Client == nil {
			l1Client = client.Client
		}
		_ = prober.RunLayer1(l1Ctx, l1Client, client.BaseURL, l1Nodes, latencyCfg, opts.Health, func(sample prober.Sample) {
			if selectionAborted(ctx, opts.Abort) != nil {
				return
			}
			if sample.State != prober.Available {
				return
			}
			full := compiler.NodeName(sample.Node.ProviderID, sample.Node.Name)
			mn, hasMN := nodeByFullName[full]
			earlyMu.Lock()
			defer earlyMu.Unlock()
			for _, ru := range activeUnits {
				if len(ru.RequiredProbeIDs) > 0 || earlyCommitted[ru.ID] != "" || !containsString(ru.Members, full) {
					continue
				}
				prev := currentRoutes[ru.ID]
				if prev.State == "normal" && prev.DataPath == "preferred" && prev.SelectedLeaf != "" {
					continue
				}
				mr := effectiveManualRegion(ru.EgressID)
				if mr != "" && sample.Node.RegionID != mr {
					continue
				}
				if mr == "" && hasMN && !candidateAllowedInAuto(opts.Policy, opts.Policy.Egresses[ru.EgressID], mn) {
					continue
				}
				if unitHasPrimary[ru.ID] && sample.Node.Role != "primary" {
					continue
				}
				if unitHasPrimarySub[ru.ID] && sample.Node.Billing == "buyout" {
					continue
				}
				if err := client.Select(ctx, ru.Group, full); err == nil {
					earlyCommitted[ru.ID] = full
					_ = r.applyRouteResult(ctx, RouteState{
						ID:            ru.ID,
						EgressID:      ru.EgressID,
						Name:          ru.Name,
						SelectedGroup: ru.Group,
						SelectedLeaf:  full,
						ProviderID:    sample.Node.ProviderID,
						RegionID:      sample.Node.RegionID,
						Role:          sample.Node.Role,
						DataPath:      "preferred",
						State:         "normal",
						DelayMS:       sample.DelayMS,
						Qualification: prober.Passed,
					})
				}
			}
		})
	}
	if opts.TargetEgressID == "" {
		var validUIDs map[string]bool
		if len(opts.Manifest.Nodes) > 0 {
			validUIDs = make(map[string]bool, len(opts.Manifest.Nodes))
			for _, mn := range opts.Manifest.Nodes {
				if mn.UID != "" {
					validUIDs[mn.UID] = true
				}
			}
		}
		opts.Health.CompactMemory(validUIDs, policySHA, opts.MaxQualificationCacheEntries)
		opts.Health.RecordLayer1Round(nodes, opts.QuotaByProv, opts.Now())
	}

	probeByID := map[string]prober.ProbeSpec{}
	for _, sp := range opts.Probes.Probes {
		probeByID[sp.ID] = sp
	}
	unitByID := map[string]compiler.RouteUnit{}
	for _, ru := range opts.Manifest.RouteUnits {
		unitByID[ru.ID] = ru
	}

	baselineUnits := make([]compiler.RouteUnit, 0, len(activeUnits))
	probedUnits := make([]compiler.RouteUnit, 0, len(activeUnits))
	for _, ru := range activeUnits {
		if len(ru.RequiredProbeIDs) == 0 {
			baselineUnits = append(baselineUnits, ru)
		} else {
			probedUnits = append(probedUnits, ru)
		}
	}

	nowAt := opts.Now()
	egressBaseline := map[string]string{}
	buildCandidates := func(ru compiler.RouteUnit) []Candidate {
		eg := opts.Policy.Egresses[ru.EgressID]
		mr := effectiveManualRegion(ru.EgressID)
		candidates := make([]Candidate, 0, len(ru.Members))
		for _, full := range ru.Members {
			mn, ok := nodeByFullName[full]
			if !ok {
				continue
			}
			if mr == "" && !candidateAllowedInAuto(opts.Policy, eg, mn) {
				continue
			}
			sample, hasSample := opts.Health.Get(mn.UID)
			avail := hasSample && sample.State == prober.Available
			effDelay, degraded, _, _, _, _ := opts.Health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, sample.DelayMS, nowAt)
			candidate := Candidate{
				ProviderID:       mn.ProviderID,
				RegionID:         mn.RegionID,
				NodeUID:          mn.UID,
				NodeName:         mn.Name,
				Role:             mn.Role,
				Billing:          mn.Billing,
				DelayMS:          sample.DelayMS,
				EffectiveDelayMS: effDelay,
				Degraded:         degraded,
				Available:        avail,
				Qualification:    prober.Unknown,
			}
			if rem, ok := opts.RemainingBytesByProv[mn.ProviderID]; ok && opts.QuotaByProv[mn.ProviderID] != "exhausted" {
				candidate.RemainingBytes = &rem
			}
			candidates = append(candidates, candidate)
		}
		return candidates
	}
	regionAllowedInAuto := func(eg policy.Egress, regionID string) bool {
		if regionID == "" {
			return false
		}
		if reg, ok := opts.Policy.Regions[regionID]; ok && reg.Mode == "manual_only" {
			return false
		}
		if eg.Scope != nil && eg.Scope.Regions != nil && !eg.Scope.Regions.Allows(regionID, false) {
			return false
		}
		return true
	}
	egressMargins := func(eg policy.Egress) (int, int) {
		regionMargin := sel.RegionSwitchMarginMS
		if eg.RegionSwitchMarginMS > 0 {
			regionMargin = eg.RegionSwitchMarginMS
		}
		leafMargin := sel.LeafSwitchMarginMS
		if eg.LeafSwitchMarginMS > 0 {
			leafMargin = eg.LeafSwitchMarginMS
		}
		return regionMargin, leafMargin
	}

	runAdvisory := func(ru compiler.RouteUnit, node prober.Node) {
		if opts.SlotPool == nil || len(ru.AdvisoryProbeIDs) == 0 || node.Name == "" {
			return
		}
		provDigest := ""
		for _, mp := range opts.Manifest.Providers {
			if mp.ID == node.ProviderID {
				provDigest = mp.Digest
				break
			}
		}
		specs := make([]prober.ProbeSpec, 0, len(ru.AdvisoryProbeIDs))
		for _, pid := range ru.AdvisoryProbeIDs {
			if sp, ok := probeByID[pid]; ok {
				specs = append(specs, sp)
			}
		}
		if len(specs) == 0 {
			return
		}
		uncached := make([]prober.ProbeSpec, 0, len(specs))
		for _, sp := range specs {
			key := prober.QualificationKey{
				PolicySHA: policySHA, ProviderDigest: provDigest,
				ServiceID: sp.Service + ":" + sp.ID, NodeUID: node.UID, ProbeVersion: opts.Probes.Version,
			}
			if res, cached := opts.Health.CachedQualification(key, true, opts.Debounce); cached {
				if _, ok := opts.Health.GetProbeResult(node.UID, sp.ID); !ok {
					opts.Health.PutProbeResult(node.UID, sp.ID, res)
				}
			} else {
				uncached = append(uncached, sp)
			}
		}
		if len(uncached) == 0 {
			return
		}
		batchRes, err := opts.SlotPool.RunBatch(ctx, node, uncached, opts.Executor)
		if err != nil {
			for _, sp := range uncached {
				res := prober.QualificationResult{State: prober.Unknown, Reason: err.Error()}
				if opts.Debounce.Now != nil {
					res.At = opts.Debounce.Now()
				}
				opts.Health.PutProbeResult(node.UID, sp.ID, res)
			}
			return
		}
		for _, sp := range uncached {
			res := batchRes[sp.ID]
			if opts.Debounce.Now != nil {
				res.At = opts.Debounce.Now()
			}
			key := prober.QualificationKey{
				PolicySHA: policySHA, ProviderDigest: provDigest,
				ServiceID: sp.Service + ":" + sp.ID, NodeUID: node.UID, ProbeVersion: opts.Probes.Version,
			}
			opts.Health.PutQualification(key, res)
			opts.Health.PutProbeResult(node.UID, sp.ID, res)
		}
	}

	const maxBandwidthProbesPerRound = 2
	bandwidthProbesUsed := 0
	probeCandidateBandwidth := func(cand Candidate) (bps int64, throttled bool, probed bool) {
		if opts.SlotPool == nil || opts.BandwidthProbeURL == "" || cand.NodeUID == "" || cand.NodeName == "" {
			return 0, false, false
		}
		if bandwidthProbesUsed >= maxBandwidthProbesPerRound || !opts.Health.NeedsBandwidthProbeOnSelect(cand.NodeUID, nowAt) {
			return 0, false, false
		}
		bandwidthProbesUsed++
		measuredBps, _, perr := opts.SlotPool.ProbeBandwidth(
			ctx,
			prober.Node{ProviderID: cand.ProviderID, Name: cand.NodeName, UID: cand.NodeUID},
			opts.BandwidthProbeURL,
			opts.BandwidthProbeBytes,
			opts.BandwidthProbeTimeout,
			opts.Executor.Client,
		)
		if perr != nil || measuredBps <= 0 {
			return 0, false, false
		}
		opts.Health.ObserveBandwidthSample(cand.NodeUID, measuredBps, true, nowAt)
		if measuredBps >= prober.BandwidthThrottleThresholdBps && opts.BandwidthObserver != nil {
			opts.BandwidthObserver(cand.ProviderID, cand.RegionID, cand.NodeUID, measuredBps, nowAt)
		}
		return measuredBps, measuredBps < prober.BandwidthThrottleThresholdBps, true
	}

	// Pass 1: evaluate unprobed route units directly (flat 1:1 select group) and anchor optional baseline.
	for _, ru := range baselineUnits {
		if err := selectionAborted(ctx, opts.Abort); err != nil {
			return err
		}
		eg := opts.Policy.Egresses[ru.EgressID]
		manualRegion := effectiveManualRegion(ru.EgressID)
		regionMargin, leafMargin := egressMargins(eg)
		prev := currentRoutes[ru.ID]
		buildCurCand := func() *Candidate {
			var cur *Candidate
			if prev.SelectedLeaf != "" && containsString(ru.Members, prev.SelectedLeaf) {
				if mn, ok := nodeByFullName[prev.SelectedLeaf]; ok && ((manualRegion != "" && mn.RegionID == manualRegion) || (manualRegion == "" && candidateAllowedInAuto(opts.Policy, eg, mn))) {
					s, hasS := opts.Health.Get(mn.UID)
					avail := hasS && s.State == prober.Available
					effDelay, degraded, _, _, _, _ := opts.Health.EffectiveDelayWithProvider(mn.UID, mn.ProviderID, s.DelayMS, nowAt)
					cur = &Candidate{
						ProviderID: mn.ProviderID, RegionID: mn.RegionID, NodeUID: mn.UID, NodeName: mn.Name, Role: mn.Role, Billing: mn.Billing,
						DelayMS: s.DelayMS, EffectiveDelayMS: effDelay, Degraded: degraded, Available: avail,
					}
				}
			}
			if cur == nil && manualRegion == "" && regionAllowedInAuto(eg, prev.RegionID) {
				cur = &Candidate{RegionID: prev.RegionID, Available: false}
			}
			return cur
		}
		candidates := buildCandidates(ru)
		curCand := buildCurCand()
		dec := SelectBest(candidates, curCand, manualRegion, regionMargin, leafMargin)
		for attempt := 0; attempt < maxBandwidthProbesPerRound && dec.Candidate.NodeName != ""; attempt++ {
			if curCand != nil && curCand.Available && same(curCand, dec.Candidate) {
				break
			}
			_, _, probed := probeCandidateBandwidth(dec.Candidate)
			if !probed {
				break
			}
			prevUID := dec.Candidate.NodeUID
			candidates = buildCandidates(ru)
			curCand = buildCurCand()
			dec = SelectBest(candidates, curCand, manualRegion, regionMargin, leafMargin)
			if dec.Candidate.NodeUID == prevUID {
				break
			}
		}
		if dec.Candidate.NodeName != "" {
			full := compiler.NodeName(dec.Candidate.ProviderID, dec.Candidate.NodeName)
			egressBaseline[ru.EgressID] = full
			switchedFromPrev := (prev.SelectedLeaf != "" && prev.SelectedLeaf != full) || (earlyCommitted[ru.ID] != "" && earlyCommitted[ru.ID] != full)
			needsMihomoSelect := dec.Changed || prev.State != "normal" || switchedFromPrev
			if client != nil && needsMihomoSelect {
				if err := client.Select(ctx, ru.Group, full); err != nil {
					return err
				}
			}
			if client != nil && (switchedFromPrev || opts.TargetEgressID != "" || (prev.State != "" && prev.State != "normal")) {
				_, _ = client.CloseStaleGroupConnections(ctx, ru.Group, full)
			}
			var switchedAt time.Time
			if switchedFromPrev {
				switchedAt = nowAt
			}
			_ = r.applyRouteResult(ctx, RouteState{
				ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name,
				SelectedGroup: ru.Group, SelectedLeaf: full,
				ProviderID: dec.Candidate.ProviderID, RegionID: dec.Candidate.RegionID, Role: dec.Candidate.Role,
				DataPath: "preferred", State: "normal", DelayMS: dec.Candidate.DelayMS, Qualification: prober.Passed,
				SwitchedAt: switchedAt,
			})
			runAdvisory(ru, prober.Node{ProviderID: dec.Candidate.ProviderID, Name: dec.Candidate.NodeName, UID: dec.Candidate.NodeUID})
		} else {
			fbGroup := ""
			if fbUnit, ok := unitByID[ru.FallbackRouteUnitID]; ok {
				fbGroup = fbUnit.Group
			}
			target := "DIRECT"
			if fbGroup != "" {
				target = fbGroup
			}
			if client != nil {
				_ = client.Select(ctx, ru.Group, target)
				if prev.SelectedLeaf != "" {
					_, _ = client.CloseStaleGroupConnections(ctx, ru.Group, target)
				}
			}
			_ = r.Level2Fallback(ctx, ru.ID, fbGroup, "DIRECT")
		}
	}

	// Pass 2: evaluate required-probe route units anchored on their egress baseline, forking only when denied/unavailable.
	for _, ru := range probedUnits {
		if err := selectionAborted(ctx, opts.Abort); err != nil {
			return err
		}
		eg := opts.Policy.Egresses[ru.EgressID]
		manualRegion := effectiveManualRegion(ru.EgressID)
		regionMargin, leafMargin := egressMargins(eg)
		prev := currentRoutes[ru.ID]
		candidates := buildCandidates(ru)

		baselineLeaf := egressBaseline[ru.EgressID]
		prevLeaf := ""
		if prev.SelectedLeaf != "" && containsString(ru.Members, prev.SelectedLeaf) {
			prevLeaf = prev.SelectedLeaf
		}
		anchorRegion := ""
		if manualRegion == "" {
			if prevLeaf != "" {
				if mn, ok := nodeByFullName[prevLeaf]; ok && candidateAllowedInAuto(opts.Policy, eg, mn) {
					anchorRegion = mn.RegionID
				}
			}
			if anchorRegion == "" && regionAllowedInAuto(eg, prev.RegionID) {
				anchorRegion = prev.RegionID
			}
		}
		limit := sel.MaxProbeCandidatesPerUnit
		if limit <= 0 {
			limit = 8
		}
		ordered := orderCandidatesForProbingWithRegion(candidates, prevLeaf, baselineLeaf, manualRegion, anchorRegion, regionMargin, leafMargin, limit)
		ordered = truncateProbeCandidates(ordered, prevLeaf, limit)

		specs := make([]prober.ProbeSpec, 0, len(ru.RequiredProbeIDs))
		for _, pid := range ru.RequiredProbeIDs {
			if sp, ok := probeByID[pid]; ok {
				specs = append(specs, sp)
			}
		}

		var chosen *Candidate
		var chosenVerdict prober.Verdict
		var fallbackThrottled *Candidate
		sawUnknownInUse := false
		unknownRounds := prev.UnknownRounds

		if opts.SlotPool == nil || len(specs) == 0 {
			if len(ordered) > 0 {
				cp := ordered[0]
				chosen = &cp
				chosenVerdict = prober.Unknown
			}
		} else {
			for _, cand := range ordered {
				if err := selectionAborted(ctx, opts.Abort); err != nil {
					return err
				}
				full := compiler.NodeName(cand.ProviderID, cand.NodeName)
				inUse := prevLeaf == full
				provDigest := ""
				for _, mp := range opts.Manifest.Providers {
					if mp.ID == cand.ProviderID {
						provDigest = mp.Digest
						break
					}
				}

				allPassed := true
				anyDenied := false
				anyUnknown := false

				needRun := false
				for _, sp := range specs {
					key := prober.QualificationKey{
						PolicySHA: policySHA, ProviderDigest: provDigest,
						ServiceID: sp.Service + ":" + sp.ID, NodeUID: cand.NodeUID, ProbeVersion: opts.Probes.Version,
					}
					if res, cached := opts.Health.CachedQualification(key, inUse, opts.Debounce); cached {
						if _, ok := opts.Health.GetProbeResult(cand.NodeUID, sp.ID); !ok {
							opts.Health.PutProbeResult(cand.NodeUID, sp.ID, res)
						}
						if res.State == prober.Denied {
							anyDenied = true
							allPassed = false
						} else if res.State == prober.Unknown {
							anyUnknown = true
							allPassed = false
						}
					} else {
						needRun = true
					}
				}
				if needRun && !anyDenied {
					batchRes, err := opts.SlotPool.RunBatch(ctx, prober.Node{ProviderID: cand.ProviderID, Name: cand.NodeName, UID: cand.NodeUID}, specs, opts.Executor)
					if err != nil {
						anyUnknown = true
						allPassed = false
						opts.Health.ObserveFailure(cand.NodeUID, nowAt)
					} else {
						sawUnknownProbe := false
						sawPassedProbe := false
						for _, sp := range specs {
							r := batchRes[sp.ID]
							key := prober.QualificationKey{
								PolicySHA: policySHA, ProviderDigest: provDigest,
								ServiceID: sp.Service + ":" + sp.ID, NodeUID: cand.NodeUID, ProbeVersion: opts.Probes.Version,
							}
							if r.State == prober.Unknown && inUse {
								r, _ = opts.Health.EvaluateCandidate(ctx, key, true, opts.Debounce, func(ctx context.Context) (prober.QualificationResult, error) {
									m, err := opts.SlotPool.RunBatch(ctx, prober.Node{ProviderID: cand.ProviderID, Name: cand.NodeName, UID: cand.NodeUID}, []prober.ProbeSpec{sp}, opts.Executor)
									if err != nil {
										return prober.QualificationResult{State: prober.Unknown, Reason: err.Error(), At: opts.Debounce.Now()}, nil
									}
									res := m[sp.ID]
									if opts.Debounce.Now != nil {
										res.At = opts.Debounce.Now()
									}
									return res, nil
								})
								opts.Health.PutProbeResult(cand.NodeUID, sp.ID, r)
							} else {
								if opts.Debounce.Now != nil {
									r.At = opts.Debounce.Now()
								}
								opts.Health.PutQualification(key, r)
								opts.Health.PutProbeResult(cand.NodeUID, sp.ID, r)
							}
							switch r.State {
							case prober.Passed:
								sawPassedProbe = true
							case prober.Denied:
								anyDenied = true
								allPassed = false
							default:
								anyUnknown = true
								allPassed = false
								sawUnknownProbe = true
								if inUse && r.UnknownRounds > unknownRounds {
									unknownRounds = r.UnknownRounds
								}
							}
						}
						if sawUnknownProbe {
							opts.Health.ObserveFailure(cand.NodeUID, nowAt)
						} else if sawPassedProbe && !anyDenied {
							opts.Health.ObserveSuccess(cand.NodeUID, 0, false, nowAt)
						}
					}
				}

				if allPassed {
					if !inUse {
						if _, throttled, _ := probeCandidateBandwidth(cand); throttled {
							if fallbackThrottled == nil {
								cp := cand
								fallbackThrottled = &cp
							}
							continue
						}
					}
					cp := cand
					chosen = &cp
					chosenVerdict = prober.Passed
					break
				}
				if !anyDenied && anyUnknown && inUse {
					sawUnknownInUse = true
					if unknownRounds <= opts.Debounce.UnknownGraceLimit {
						cp := cand
						chosen = &cp
						chosenVerdict = prober.Unknown
						break
					}
				}
			}
			if chosen == nil && fallbackThrottled != nil {
				chosen = fallbackThrottled
				chosenVerdict = prober.Passed
			}
		}

		if chosen != nil {
			full := compiler.NodeName(chosen.ProviderID, chosen.NodeName)
			if client != nil && (prev.SelectedLeaf != full || prev.State != "normal") {
				if err := client.Select(ctx, ru.Group, full); err != nil {
					return err
				}
			}
			if client != nil && (prev.SelectedLeaf != full || prev.State != "normal" || opts.TargetEgressID != "") {
				_, _ = client.CloseStaleGroupConnections(ctx, ru.Group, full)
			}
			rounds := 0
			if chosenVerdict == prober.Unknown && sawUnknownInUse {
				rounds = unknownRounds
			}
			var switchedAt time.Time
			if prev.SelectedLeaf != "" && prev.SelectedLeaf != full {
				switchedAt = nowAt
			}
			_ = r.applyRouteResult(ctx, RouteState{
				ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name,
				SelectedGroup: ru.Group, SelectedLeaf: full,
				ProviderID: chosen.ProviderID, RegionID: chosen.RegionID, Role: chosen.Role,
				DataPath: "preferred", State: "normal",
				DelayMS: chosen.DelayMS, Qualification: chosenVerdict,
				FallbackRouteUnitID: ru.FallbackRouteUnitID, UnknownRounds: rounds,
				SwitchedAt: switchedAt,
			})
			runAdvisory(ru, prober.Node{ProviderID: chosen.ProviderID, Name: chosen.NodeName, UID: chosen.NodeUID})
			continue
		}

		// Level 2 three-tier fallback chain: special egress -> fallback_egress -> DIRECT.
		fbGroup := ""
		if fbUnit, ok := unitByID[ru.FallbackRouteUnitID]; ok {
			fbGroup = fbUnit.Group
		}
		if fbGroup != "" {
			if client != nil {
				if err := client.Select(ctx, ru.Group, fbGroup); err != nil {
					return err
				}
				if prev.SelectedLeaf != "" {
					_, _ = client.CloseStaleGroupConnections(ctx, ru.Group, fbGroup)
				}
			}
			_ = r.Level2Fallback(ctx, ru.ID, fbGroup, "DIRECT")
		} else {
			if client != nil {
				if err := client.Select(ctx, ru.Group, "DIRECT"); err != nil {
					return err
				}
				if prev.SelectedLeaf != "" {
					_, _ = client.CloseStaleGroupConnections(ctx, ru.Group, "DIRECT")
				}
			}
			_ = r.Level2Fallback(ctx, ru.ID, "", "DIRECT")
		}
	}
	if err := selectionAborted(ctx, opts.Abort); err != nil {
		return err
	}
	return r.SetRuntimeState(ctx, true, true, false)
}

func truncateProbeCandidates(ordered []Candidate, currentLeaf string, limit int) []Candidate {
	if limit <= 0 || len(ordered) <= limit {
		return ordered
	}
	head := append([]Candidate(nil), ordered[:limit]...)
	if currentLeaf == "" {
		return head
	}
	for _, c := range head {
		if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf {
			return head
		}
	}
	for _, c := range ordered[limit:] {
		if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf {
			head[limit-1] = c
			break
		}
	}
	return head
}

func diversifyCandidateTier(tier []Candidate) []Candidate {
	if len(tier) <= 1 {
		return append([]Candidate(nil), tier...)
	}
	type provQueue struct {
		provider string
		items    []Candidate
	}
	type regionQueue struct {
		region    string
		providers []*provQueue
		nextProv  int
	}
	regionMap := map[string]*regionQueue{}
	regionOrder := []*regionQueue{}
	for _, c := range tier {
		rq, ok := regionMap[c.RegionID]
		if !ok {
			rq = &regionQueue{region: c.RegionID}
			regionMap[c.RegionID] = rq
			regionOrder = append(regionOrder, rq)
		}
		var pq *provQueue
		for _, existing := range rq.providers {
			if existing.provider == c.ProviderID {
				pq = existing
				break
			}
		}
		if pq == nil {
			pq = &provQueue{provider: c.ProviderID}
			rq.providers = append(rq.providers, pq)
		}
		pq.items = append(pq.items, c)
	}
	out := make([]Candidate, 0, len(tier))
	for {
		progressed := false
		for _, rq := range regionOrder {
			checked := 0
			for checked < len(rq.providers) {
				idx := (rq.nextProv + checked) % len(rq.providers)
				pq := rq.providers[idx]
				checked++
				if len(pq.items) > 0 {
					out = append(out, pq.items[0])
					pq.items = pq.items[1:]
					rq.nextProv = (idx + 1) % len(rq.providers)
					progressed = true
					break
				}
			}
		}
		if !progressed {
			break
		}
	}
	return out
}

func orderCandidatesForProbing(candidates []Candidate, currentLeaf, baselineLeaf, manualRegion string, regionMargin, leafMargin int) []Candidate {
	return orderCandidatesForProbingWithRegion(candidates, currentLeaf, baselineLeaf, manualRegion, "", regionMargin, leafMargin, 0)
}

func orderCandidatesForProbingWithRegion(candidates []Candidate, currentLeaf, baselineLeaf, manualRegion, anchorRegion string, regionMargin, leafMargin, probeLimit int) []Candidate {
	if regionMargin < 0 {
		regionMargin = 0
	}
	if leafMargin < 0 {
		leafMargin = 0
	}
	if manualRegion == "" && anchorRegion == "" && currentLeaf != "" {
		for _, c := range candidates {
			if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf && c.RegionID != "" {
				anchorRegion = c.RegionID
				break
			}
		}
	}
	if manualRegion != "" {
		anchorRegion = ""
	}

	var inUse *Candidate
	var baseline *Candidate
	rest := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if !c.Available {
			continue
		}
		if manualRegion != "" && c.RegionID != manualRegion {
			continue
		}
		full := compiler.NodeName(c.ProviderID, c.NodeName)
		if currentLeaf != "" && currentLeaf == full {
			cp := c
			inUse = &cp
			continue
		}
		if baselineLeaf != "" && baselineLeaf == full {
			cp := c
			baseline = &cp
			continue
		}
		rest = append(rest, c)
	}
	if baseline != nil {
		rest = append(rest, *baseline)
		baseline = nil
	}

	sort.SliceStable(rest, func(i, j int) bool {
		return compareCandidates(rest[i], rest[j], anchorRegion)
	})

	diversified := make([]Candidate, 0, len(rest))
	for tierStart := 0; tierStart < len(rest); {
		bucket := candidateBucket(rest[tierStart], anchorRegion)
		tierEnd := tierStart + 1
		for tierEnd < len(rest) && candidateBucket(rest[tierEnd], anchorRegion) == bucket {
			tierEnd++
		}
		diversified = append(diversified, diversifyCandidateTier(rest[tierStart:tierEnd])...)
		tierStart = tierEnd
	}

	// When anchorRegion is active and probeLimit > 0, cap initial same-region healthy
	// slots to half the probe budget when cross-region healthy candidates also exist,
	// guaranteeing single-round escape if an entire region gets GeoIP-denied.
	interleaveRegionEscape := func(ordered []Candidate) []Candidate {
		if anchorRegion == "" || probeLimit <= 2 || len(ordered) <= probeLimit {
			return ordered
		}
		sameCap := probeLimit / 2
		if sameCap < 2 {
			sameCap = 2
		}
		var sameHead, sameOverflow, crossHealthy, degradedTail []Candidate
		for _, c := range ordered {
			b := candidateBucket(c, anchorRegion)
			switch {
			case b <= 1:
				if len(sameHead) < sameCap {
					sameHead = append(sameHead, c)
				} else {
					sameOverflow = append(sameOverflow, c)
				}
			case b <= 3:
				crossHealthy = append(crossHealthy, c)
			default:
				degradedTail = append(degradedTail, c)
			}
		}
		if len(crossHealthy) == 0 || len(sameOverflow) == 0 {
			return ordered
		}
		out := make([]Candidate, 0, len(ordered))
		out = append(out, sameHead...)
		out = append(out, crossHealthy...)
		out = append(out, sameOverflow...)
		out = append(out, degradedTail...)
		return out
	}

	if inUse == nil {
		return interleaveRegionEscape(diversified)
	}

	inUseBucket := candidateBucket(*inUse, anchorRegion)
	beatsInUse := func(cand Candidate) bool {
		cBucket := candidateBucket(cand, anchorRegion)
		if cBucket != inUseBucket {
			return cBucket < inUseBucket
		}
		if roleRank(cand.Role) != roleRank(inUse.Role) {
			return roleRank(cand.Role) < roleRank(inUse.Role)
		}
		curEff := inUse.selectionDelay()
		candEff := cand.selectionDelay()
		if inUse.Degraded {
			return curEff-candEff >= 35
		}
		if manualRegion != "" || inUse.RegionID == "" || cand.RegionID == inUse.RegionID {
			return curEff-candEff >= effectiveSwitchMargin(curEff, leafMargin)
		}
		return curEff-candEff >= effectiveSwitchMargin(curEff, regionMargin)
	}

	better := make([]Candidate, 0, len(diversified))
	others := make([]Candidate, 0, len(diversified))
	for _, c := range diversified {
		if beatsInUse(c) {
			better = append(better, c)
		} else {
			others = append(others, c)
		}
	}

	out := make([]Candidate, 0, len(candidates))
	out = append(out, better...)
	out = append(out, *inUse)
	out = append(out, interleaveRegionEscape(others)...)
	return out
}

func (r *Reconciler) applyRouteResult(ctx context.Context, next RouteState) error {
	return r.Submit(ctx, func(context.Context) error {
		r.stateMu.Lock()
		defer r.stateMu.Unlock()
		now := time.Now()
		for i := range r.state.Routes {
			if r.state.Routes[i].ID == next.ID {
				prev := r.state.Routes[i]
				if next.SwitchedAt.IsZero() {
					if prev.SelectedLeaf == next.SelectedLeaf {
						next.SwitchedAt = prev.SwitchedAt
					} else if prev.SelectedLeaf != "" && next.SelectedLeaf != "" {
						next.SwitchedAt = now
					}
				}
				r.state.Routes[i] = next
				r.state.UpdatedAt = now
				return nil
			}
		}
		r.state.Routes = append(r.state.Routes, next)
		r.state.UpdatedAt = now
		return nil
	})
}

func (r *Reconciler) Level2Fallback(ctx context.Context, routeID string, upstream, terminal string) error {
	return r.Submit(ctx, func(context.Context) error {
		r.stateMu.Lock()
		defer r.stateMu.Unlock()
		now := time.Now().Unix()
		idx := -1
		for i := range r.state.Routes {
			if r.state.Routes[i].ID == routeID {
				idx = i
				break
			}
		}
		if idx < 0 {
			r.state.Routes = append(r.state.Routes, RouteState{ID: routeID})
			idx = len(r.state.Routes) - 1
		}
		r.state.Routes[idx].DegradedFailures++
		wait := int64(DegradedBackoff(r.state.Routes[idx].DegradedFailures).Seconds())
		r.state.Routes[idx].NextRetryAt = now + wait
		r.state.Routes[idx].ProviderID = ""
		r.state.Routes[idx].RegionID = ""
		r.state.Routes[idx].Role = ""
		r.state.Routes[idx].DelayMS = 0
		if upstream != "" {
			r.state.Routes[idx].DataPath = "fallback"
			r.state.Routes[idx].State = "fallback_degraded"
			r.state.Routes[idx].SelectedGroup = upstream
			r.state.Routes[idx].SelectedLeaf = ""
		} else {
			r.state.Routes[idx].DataPath = "direct"
			r.state.Routes[idx].State = "direct_degraded"
			r.state.Routes[idx].SelectedGroup = terminal
			r.state.Routes[idx].SelectedLeaf = ""
		}
		r.state.UpdatedAt = time.Now()
		return nil
	})
}

func (r *Reconciler) Recover(ctx context.Context, profileRef, reason string) error {
	return r.Submit(ctx, func(ctx context.Context) error {
		if err := r.platform.Recover(ctx, profileRef); err == nil {
			r.stateMu.Lock()
			r.state.Recovery = "recovered"
			r.state.RuntimeOK = true
			r.recovery = RecoveryState{}
			r.stateMu.Unlock()
			if r.recoveryPath != "" {
				_ = os.Remove(r.recoveryPath)
			}
			return nil
		}
		safe, persistent, err := r.platform.Passthrough(ctx)
		if err != nil || !safe || !persistent {
			if err == nil {
				err = errors.New("passthrough safety not proven")
			}
			return err
		}
		rec := RecoveryState{
			Reason:      reason,
			RequestedAt: time.Now().Unix(),
			RetryAt:     time.Now().Add(300 * time.Second).Unix(),
			ProfileRef:  profileRef,
			State:       "passthrough",
		}
		if r.recoveryPath != "" {
			if err := policy.AtomicWriteJSON(r.recoveryPath, rec); err != nil {
				return err
			}
		}
		r.stateMu.Lock()
		r.recovery = rec
		r.state.Recovery = "passthrough"
		r.state.RuntimeOK = false
		r.state.UpdatedAt = time.Now()
		r.stateMu.Unlock()
		return nil
	})
}

func (r *Reconciler) Monitor(ctx context.Context, grace time.Duration, profileRef string) error {
	if grace <= 0 {
		grace = 45 * time.Second
	}
	poll := 1 * time.Second
	if grace < poll {
		poll = 25 * time.Millisecond
	}
	var mon RuntimeHealthMonitor
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		ok, err := r.platform.Ready(ctx)
		if err == nil && ok {
			mon.Reset()
			return nil
		}
		if mon.Observe(false, grace, time.Now()) {
			return r.Recover(ctx, profileRef, "runtime_grace_exceeded")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Reconciler) loadRecovery() error {
	b, err := os.ReadFile(r.recoveryPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &r.recovery)
}

func containsString(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func atomicBytes(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".netfleet-config-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func ValidateWithMihomo(ctx context.Context, bin, configPath string) error {
	if bin == "" {
		bin = "mihomo"
	}
	dir := filepath.Dir(configPath)
	cmd := exec.CommandContext(ctx, bin, "-d", dir, "-t", "-f", configPath)
	if os.Getenv("SAFE_PATHS") == "" {
		cmd.Env = append(os.Environ(), "SAFE_PATHS="+dir+":"+filepath.Dir(dir))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mihomo validation failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
