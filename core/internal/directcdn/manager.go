package directcdn

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

const OutboundProxyName = "NETFLEET-DIRECT-OPT"

type PoolRuntimeState struct {
	ID            string   `json:"id"`
	Ecosystem     string   `json:"ecosystem,omitempty"`
	State         string   `json:"state"` // "cold" | "optimized" | "degraded_fallback_dns"
	SelectedIPs   []string `json:"selected_ips"`
	RTTMS         int      `json:"rtt_ms,omitempty"`
	BandwidthMbps float64  `json:"bandwidth_mbps,omitempty"`
	Score         float64  `json:"score,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
}

type persistedRuntime struct {
	Schema    string                      `json:"schema"`
	VIPIPv4   string                      `json:"vip_ipv4"`
	UpdatedAt string                      `json:"updated_at"`
	Pools     map[string]PoolRuntimeState `json:"pools"`
}

type ManagerOptions struct {
	RuntimePath   string
	ListenAddr    string
	OutboundIface func() string
	BypassMark    func() string
	OnStateChange func()
	Clock         func() time.Time
	DialContext   func(ctx context.Context, network, addr, iface string, timeout time.Duration) (net.Conn, error)
}

// Manager coordinates the local HTTP 302 responder, WAN-bound two-stage IP prober,
// automatic circuit-breaker, and paired Mihomo DNS/hosts configuration overlay.
type Manager struct {
	mu         sync.RWMutex
	opts       ManagerOptions
	cfg        Config
	pol        policy.PolicyDocumentV3
	poolState  map[string]PoolRuntimeState
	headLRU    headCache
	httpSrv    *http.Server
	listener   net.Listener
	listenPort int
	querySeq   atomic.Uint32
	probeWake  chan struct{}
}

func NewManager(opts ManagerOptions) *Manager {
	if opts.ListenAddr == "" {
		opts.ListenAddr = "127.0.0.1:0"
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	m := &Manager{
		opts:      opts,
		cfg:       Config{Schema: SchemaV1, VIPIPv4: DefaultVIPIPv4},
		poolState: map[string]PoolRuntimeState{},
		probeWake: make(chan struct{}, 1),
	}
	m.loadPersistedRuntimeLocked()
	return m
}

// TriggerProbe wakes the background probe loop immediately to refresh direct-cdn pools.
func (m *Manager) TriggerProbe() {
	if m == nil || m.probeWake == nil {
		return
	}
	select {
	case m.probeWake <- struct{}{}:
	default:
	}
}

func (m *Manager) clock() time.Time {
	if m.opts.Clock != nil {
		return m.opts.Clock()
	}
	return time.Now()
}

func (m *Manager) outboundIface() string {
	if m.opts.OutboundIface != nil {
		return m.opts.OutboundIface()
	}
	return ""
}

func (m *Manager) dial(ctx context.Context, network, addr, iface string, timeout time.Duration) (net.Conn, error) {
	if m.opts.DialContext != nil {
		return m.opts.DialContext(ctx, network, addr, iface, timeout)
	}
	mark := ""
	if m.opts.BypassMark != nil {
		mark = strings.TrimSpace(m.opts.BypassMark())
	}
	return newBoundDialer(timeout, iface, mark).DialContext(ctx, network, addr)
}

func (m *Manager) loadPersistedRuntimeLocked() {
	if m.opts.RuntimePath == "" {
		return
	}
	raw, err := os.ReadFile(m.opts.RuntimePath)
	if err != nil {
		return
	}
	var saved persistedRuntime
	if json.Unmarshal(raw, &saved) != nil || len(saved.Pools) == 0 {
		return
	}
	for id, st := range saved.Pools {
		if st.State == "optimized" && len(st.SelectedIPs) > 0 {
			m.poolState[id] = st
		}
	}
}

func (m *Manager) persistRuntimeLocked() {
	if m.opts.RuntimePath == "" {
		return
	}
	doc := persistedRuntime{
		Schema:    "opl-netfleet-direct-cdn-runtime.v1",
		VIPIPv4:   nonEmpty(m.cfg.VIPIPv4, DefaultVIPIPv4),
		UpdatedAt: m.clock().UTC().Format(time.RFC3339),
		Pools:     m.poolState,
	}
	_ = os.MkdirAll(filepath.Dir(m.opts.RuntimePath), 0o700)
	_ = policy.AtomicWriteJSON(m.opts.RuntimePath, doc)
}

func (m *Manager) UpdateConfig(raw []byte) error {
	parsed, err := ParseConfig(raw)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = parsed
	nextPools := make(map[string]PoolRuntimeState, len(parsed.IPPools))
	for _, pool := range parsed.IPPools {
		prev, ok := m.poolState[pool.ID]
		if ok && len(prev.SelectedIPs) > 0 {
			var kept []string
			for _, ip := range prev.SelectedIPs {
				if slices.Contains(pool.CandidatesIPv4, ip) {
					kept = append(kept, ip)
				}
			}
			if len(kept) > 0 {
				prev.SelectedIPs = kept
				prev.Ecosystem = pool.Ecosystem
				nextPools[pool.ID] = prev
				continue
			}
		}
		nextPools[pool.ID] = PoolRuntimeState{
			ID:          pool.ID,
			Ecosystem:   pool.Ecosystem,
			State:       "cold",
			SelectedIPs: []string{},
		}
	}
	m.poolState = nextPools
	pol := m.pol
	m.mu.Unlock()
	m.headLRU.clear()
	return m.ReconcilePolicy(pol)
}

func (m *Manager) VIPIPv4() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return nonEmpty(m.cfg.VIPIPv4, DefaultVIPIPv4)
}

func (m *Manager) ListenPort() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.listenPort
}

func ecosystemBypassed(pol policy.PolicyDocumentV3, eco string) (overseas bool, plain bool) {
	if eco == "" {
		return false, false
	}
	if ov, ok := pol.ServiceOverrides[eco]; ok {
		if ov.Egress != "" && ov.Egress != "direct" {
			return true, false
		}
	}
	if pol.EffectiveDirectMode(eco) == "plain" {
		return false, true
	}
	return false, false
}

func (m *Manager) activeRedirectsLocked(pol policy.PolicyDocumentV3) []HTTPRedirect {
	if !pol.Main.DirectCDNOptEnabled() {
		return nil
	}
	var out []HTTPRedirect
	for _, r := range m.cfg.HTTPRedirects {
		if !r.IsEnabled() {
			continue
		}
		overseas, plain := ecosystemBypassed(pol, r.Ecosystem)
		if overseas || plain {
			continue
		}
		if r.ProbeHead != nil && r.ProbeHead.PoolID != "" && strings.TrimSpace(r.FallbackHost) == "" {
			if st, ok := m.poolState[r.ProbeHead.PoolID]; ok && st.State == "degraded_fallback_dns" {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (m *Manager) activeRedirectIDsLocked(pol policy.PolicyDocumentV3) []string {
	active := m.activeRedirectsLocked(pol)
	if len(active) == 0 {
		return nil
	}
	ids := make([]string, 0, len(active))
	for _, r := range active {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	return ids
}

func (m *Manager) lookupActiveRedirect(host string) (HTTPRedirect, bool) {
	if host == "" {
		return HTTPRedirect{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	active := m.activeRedirectsLocked(m.pol)
	for _, r := range active {
		if slices.Contains(r.SourceHosts, host) {
			return r, true
		}
	}
	return HTTPRedirect{}, false
}

// ReconcilePolicy starts or stops the local HTTP 302 responder to match policy escape switches.
func (m *Manager) ReconcilePolicy(pol policy.PolicyDocumentV3) error {
	m.mu.Lock()
	m.pol = pol
	needListener := pol.Main.DirectCDNOptEnabled() && len(m.activeRedirectsLocked(pol)) > 0
	hasListener := m.listener != nil
	if needListener && !hasListener {
		ln, err := net.Listen("tcp", m.opts.ListenAddr)
		if err != nil {
			// Fallback to ephemeral loopback port if configured fixed port is busy in shared test environments.
			ln, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				m.mu.Unlock()
				return err
			}
		}
		srv := &http.Server{
			Handler:           http.HandlerFunc(m.serveHTTP),
			ReadHeaderTimeout: 5 * time.Second,
		}
		m.listener = ln
		m.httpSrv = srv
		if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
			m.listenPort = tcpAddr.Port
		}
		m.mu.Unlock()
		go func() { _ = srv.Serve(ln) }()
		return nil
	}
	if !needListener && hasListener {
		srv := m.httpSrv
		ln := m.listener
		m.httpSrv = nil
		m.listener = nil
		m.listenPort = 0
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if srv != nil {
			_ = srv.Shutdown(ctx)
		}
		if ln != nil {
			_ = ln.Close()
		}
		return nil
	}
	m.mu.Unlock()
	return nil
}

// StopAndCleanup shuts down the 302 responder and removes runtime state files for zero-residue disable.
func (m *Manager) StopAndCleanup() {
	m.mu.Lock()
	srv := m.httpSrv
	ln := m.listener
	m.httpSrv = nil
	m.listener = nil
	m.listenPort = 0
	for id, st := range m.poolState {
		st.State = "cold"
		st.SelectedIPs = []string{}
		st.RTTMS = 0
		st.BandwidthMbps = 0
		st.Score = 0
		m.poolState[id] = st
	}
	rtPath := m.opts.RuntimePath
	m.mu.Unlock()

	m.headLRU.clear()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if rtPath != "" {
		_ = os.Remove(rtPath)
	}
}

type candidateSample struct {
	ip            string
	rttMS         int
	bandwidthMbps float64
	score         float64
}

// RunProbeRound executes the WAN-bound two-stage probe across active IP pools and updates circuit-breaker states.
// It returns true only when Mihomo's compiled config overlay changes (entering/leaving optimized pool IPs or changing active redirects),
// avoiding spurious force reloads on cold-start or degraded-to-degraded no-op transitions.
func (m *Manager) RunProbeRound(ctx context.Context) bool {
	m.mu.RLock()
	cfg := m.cfg
	pol := m.pol
	prevRedirIDs := m.activeRedirectIDsLocked(pol)
	prevStates := make(map[string]PoolRuntimeState, len(m.poolState))
	for k, v := range m.poolState {
		prevStates[k] = v
	}
	m.mu.RUnlock()

	if !pol.Main.DirectCDNOptEnabled() || len(cfg.IPPools) == 0 {
		return false
	}

	iface := m.outboundIface()
	nowISO := m.clock().UTC().Format(time.RFC3339)
	updates := map[string]PoolRuntimeState{}
	overlayChanged := false

	for _, pool := range cfg.IPPools {
		overseas, plain := ecosystemBypassed(pol, pool.Ecosystem)
		if overseas || plain {
			continue
		}
		prev := prevStates[pool.ID]
		discovered := m.discoverPoolCandidates(ctx, pool, iface)
		next := m.probeSinglePool(ctx, pool, prev, iface, nowISO, discovered)
		updates[pool.ID] = next
		prevOpt := prev.State == "optimized" && len(prev.SelectedIPs) > 0
		nextOpt := next.State == "optimized" && len(next.SelectedIPs) > 0
		if prevOpt != nextOpt || (nextOpt && !slices.Equal(prev.SelectedIPs, next.SelectedIPs)) {
			overlayChanged = true
		}
	}

	if len(updates) == 0 {
		return false
	}
	m.mu.Lock()
	for id, st := range updates {
		m.poolState[id] = st
	}
	afterRedirIDs := m.activeRedirectIDsLocked(m.pol)
	if !slices.Equal(prevRedirIDs, afterRedirIDs) {
		overlayChanged = true
	}
	m.persistRuntimeLocked()
	m.mu.Unlock()
	return overlayChanged
}

func (m *Manager) probeSinglePool(ctx context.Context, pool IPPool, prev PoolRuntimeState, iface, nowISO string, discovered []string) PoolRuntimeState {
	out := PoolRuntimeState{
		ID:          pool.ID,
		Ecosystem:   pool.Ecosystem,
		State:       "degraded_fallback_dns",
		SelectedIPs: []string{},
		UpdatedAt:   nowISO,
	}
	candidates := mergeProbeCandidates(pool.CandidatesIPv4, prev.SelectedIPs, discovered, 64)
	if len(candidates) == 0 {
		return out
	}

	tcpTimeout := time.Duration(pool.Probe.TCPTimeoutMS) * time.Millisecond
	if tcpTimeout <= 0 {
		tcpTimeout = 800 * time.Millisecond
	}

	// Stage 1: Bounded 4-way concurrent TCP RTT sweep.
	type tcpRes struct {
		ip    string
		rttMS int
		ok    bool
	}
	results := make([]tcpRes, len(candidates))
	jobs := make(chan int, len(candidates))
	for i := range candidates {
		jobs <- i
	}
	close(jobs)

	workers := 4
	if len(candidates) < workers {
		workers = len(candidates)
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				ip := candidates[idx]
				addr := net.JoinHostPort(ip, strconv.Itoa(pool.Probe.Port))
				start := time.Now()
				conn, err := m.dial(ctx, "tcp", addr, iface, tcpTimeout)
				if err != nil {
					continue
				}
				elapsed := int(time.Since(start).Milliseconds())
				if elapsed < 1 {
					elapsed = 1
				}
				_ = conn.Close()
				results[idx] = tcpRes{ip: ip, rttMS: elapsed, ok: true}
			}
		}()
	}
	wg.Wait()

	var stage1 []tcpRes
	for _, r := range results {
		if r.ok {
			stage1 = append(stage1, r)
		}
	}
	if len(stage1) == 0 {
		return out
	}
	sort.SliceStable(stage1, func(i, j int) bool {
		if stage1[i].rttMS != stage1[j].rttMS {
			return stage1[i].rttMS < stage1[j].rttMS
		}
		return stage1[i].ip < stage1[j].ip
	})

	// Stage 2: Protocol-specific throughput / status verification on top-3 candidates.
	var passed []candidateSample
	if pool.Probe.Protocol == "tcp_rtt" {
		for _, r := range stage1 {
			passed = append(passed, candidateSample{
				ip:    r.ip,
				rttMS: r.rttMS,
				score: 1000.0 / float64(max(r.rttMS, 1)),
			})
		}
	} else {
		limit := 3
		if len(stage1) < limit {
			limit = len(stage1)
		}
		shortlist := stage1[:limit]
		// Also include previous primary IP if it passed Stage 1 so 20% hysteresis compares fairly.
		if len(prev.SelectedIPs) > 0 {
			prevIP := prev.SelectedIPs[0]
			inShortlist := false
			for _, s := range shortlist {
				if s.ip == prevIP {
					inShortlist = true
					break
				}
			}
			if !inShortlist {
				for _, s := range stage1[limit:] {
					if s.ip == prevIP {
						shortlist = append(shortlist, s)
						break
					}
				}
			}
		}
		for _, cand := range shortlist {
			bwMbps, ok := m.probeHTTPRange(ctx, pool, cand.ip, iface)
			if !ok {
				continue
			}
			score := bwMbps + (1000.0 / float64(max(cand.rttMS, 1)))
			passed = append(passed, candidateSample{
				ip:            cand.ip,
				rttMS:         cand.rttMS,
				bandwidthMbps: math.Round(bwMbps*10) / 10,
				score:         score,
			})
		}
	}

	if len(passed) == 0 {
		return out
	}
	sort.SliceStable(passed, func(i, j int) bool {
		if passed[i].score != passed[j].score {
			return passed[i].score > passed[j].score
		}
		return passed[i].rttMS < passed[j].rttMS
	})

	best := passed[0]
	chosenPrimary := best
	// 20% switch hysteresis: retain previous primary IP if it is still healthy and new best is <20% better.
	if prev.State == "optimized" && len(prev.SelectedIPs) > 0 {
		prevPrimary := prev.SelectedIPs[0]
		for _, cand := range passed {
			if cand.ip == prevPrimary {
				if best.ip != prevPrimary && best.score < cand.score*1.20 {
					chosenPrimary = cand
				}
				break
			}
		}
	}

	topK := pool.Probe.TopK
	if topK <= 0 {
		topK = 2
	}
	selected := []string{chosenPrimary.ip}
	for _, cand := range passed {
		if len(selected) >= topK {
			break
		}
		if cand.ip != chosenPrimary.ip {
			selected = append(selected, cand.ip)
		}
	}

	return PoolRuntimeState{
		ID:            pool.ID,
		Ecosystem:     pool.Ecosystem,
		State:         "optimized",
		SelectedIPs:   selected,
		RTTMS:         chosenPrimary.rttMS,
		BandwidthMbps: chosenPrimary.bandwidthMbps,
		Score:         math.Round(chosenPrimary.score*100) / 100,
		UpdatedAt:     nowISO,
	}
}

// discoverPoolCandidates resolves optional domestic DNS seed domains using the
// direct WAN-bound dialer. The static candidates stay first so healthy cached
// selections remain stable while discovered addresses extend the probe set.
func (m *Manager) discoverPoolCandidates(ctx context.Context, pool IPPool, iface string) []string {
	if len(pool.DiscoveryDomains) == 0 || len(pool.DiscoveryResolvers) == 0 {
		return nil
	}
	timeout := time.Duration(pool.Probe.TCPTimeoutMS) * time.Millisecond
	if timeout <= 0 || timeout > 2*time.Second {
		timeout = 2 * time.Second
	}

	type domainResult struct {
		ips []string
	}
	results := make([]domainResult, len(pool.DiscoveryDomains))
	jobs := make(chan int, len(pool.DiscoveryDomains))
	for i := range pool.DiscoveryDomains {
		jobs <- i
	}
	close(jobs)

	workers := 2
	if len(pool.DiscoveryDomains) < workers {
		workers = len(pool.DiscoveryDomains)
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				domain := pool.DiscoveryDomains[idx]
				for _, resolver := range pool.DiscoveryResolvers {
					ips, err := m.lookupIPv4(ctx, domain, resolver, iface, timeout)
					if err != nil {
						continue
					}
					results[idx].ips = ips
					break
				}
			}
		}()
	}
	wg.Wait()

	var discovered []string
	for _, result := range results {
		discovered = append(discovered, result.ips...)
	}
	return discovered
}

func mergeProbeCandidates(static, selected, discovered []string, limit int) []string {
	out := make([]string, 0, len(static)+len(selected)+len(discovered))
	seen := map[string]bool{}
	add := func(values []string) {
		for _, raw := range values {
			ip := net.ParseIP(strings.TrimSpace(raw))
			if ip == nil || ip.To4() == nil {
				continue
			}
			value := ip.To4().String()
			if seen[value] {
				continue
			}
			seen[value] = true
			out = append(out, value)
		}
	}
	add(static)
	add(selected)
	add(discovered)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *Manager) lookupIPv4(ctx context.Context, domain, resolver, iface string, timeout time.Duration) ([]string, error) {
	queryID := uint16(m.querySeq.Add(1))
	query, err := buildDNSQuery(queryID, domain)
	if err != nil {
		return nil, err
	}
	conn, err := m.dial(ctx, "udp", resolver, iface, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}

	response := make([]byte, 4096)
	n, err := conn.Read(response)
	if err != nil {
		return nil, err
	}
	return parseDNSARecords(response[:n], queryID)
}

func buildDNSQuery(id uint16, domain string) ([]byte, error) {
	name := strings.TrimSuffix(strings.TrimSpace(domain), ".")
	if name == "" || len(name) > 253 {
		return nil, errors.New("invalid_dns_name")
	}
	packet := make([]byte, 12, 12+len(name)+6)
	binary.BigEndian.PutUint16(packet[0:2], id)
	binary.BigEndian.PutUint16(packet[2:4], 0x0100)
	binary.BigEndian.PutUint16(packet[4:6], 1)
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return nil, errors.New("invalid_dns_name")
		}
		packet = append(packet, byte(len(label)))
		packet = append(packet, label...)
	}
	packet = append(packet, 0, 0, 1, 0, 1)
	return packet, nil
}

func parseDNSARecords(packet []byte, expectedID uint16) ([]string, error) {
	if len(packet) < 12 || binary.BigEndian.Uint16(packet[0:2]) != expectedID {
		return nil, errors.New("invalid_dns_response")
	}
	flags := binary.BigEndian.Uint16(packet[2:4])
	if flags&0x8000 == 0 {
		return nil, errors.New("dns_response_not_reply")
	}
	qdcount := int(binary.BigEndian.Uint16(packet[4:6]))
	ancount := int(binary.BigEndian.Uint16(packet[6:8]))
	offset := 12
	for i := 0; i < qdcount; i++ {
		var err error
		offset, err = skipDNSName(packet, offset)
		if err != nil || offset+4 > len(packet) {
			return nil, errors.New("invalid_dns_question")
		}
		offset += 4
	}
	var ips []string
	for i := 0; i < ancount; i++ {
		var err error
		offset, err = skipDNSName(packet, offset)
		if err != nil || offset+10 > len(packet) {
			return nil, errors.New("invalid_dns_answer")
		}
		recordType := binary.BigEndian.Uint16(packet[offset : offset+2])
		recordClass := binary.BigEndian.Uint16(packet[offset+2 : offset+4])
		rdlength := int(binary.BigEndian.Uint16(packet[offset+8 : offset+10]))
		offset += 10
		if offset+rdlength > len(packet) {
			return nil, errors.New("invalid_dns_rdata")
		}
		if recordType == 1 && recordClass == 1 && rdlength == 4 {
			ip := net.IP(packet[offset : offset+4]).String()
			if IsNonPrivateIPv4(ip) {
				ips = append(ips, ip)
			}
		}
		offset += rdlength
	}
	if len(ips) == 0 {
		return nil, errors.New("dns_no_usable_a_record")
	}
	return ips, nil
}

func skipDNSName(packet []byte, offset int) (int, error) {
	for {
		if offset >= len(packet) {
			return 0, errors.New("dns_name_out_of_bounds")
		}
		length := int(packet[offset])
		offset++
		if length == 0 {
			return offset, nil
		}
		if length&0xc0 == 0xc0 {
			if offset >= len(packet) {
				return 0, errors.New("dns_pointer_out_of_bounds")
			}
			return offset + 1, nil
		}
		if length&0xc0 != 0 || length > 63 || offset+length > len(packet) {
			return 0, errors.New("invalid_dns_label")
		}
		offset += length
	}
}

func (m *Manager) probeHTTPRange(ctx context.Context, pool IPPool, ip string, iface string) (float64, bool) {
	tcpTimeout := time.Duration(pool.Probe.TCPTimeoutMS) * time.Millisecond
	if tcpTimeout <= 0 {
		tcpTimeout = 800 * time.Millisecond
	}
	readTimeout := time.Duration(pool.Probe.ReadTimeoutMS) * time.Millisecond
	if readTimeout <= 0 {
		readTimeout = 2000 * time.Millisecond
	}
	rangeBytes := pool.Probe.RangeBytes
	if rangeBytes <= 0 {
		rangeBytes = 65536
	}

	rctx, cancel := context.WithTimeout(ctx, tcpTimeout+readTimeout)
	defer cancel()

	addr := net.JoinHostPort(ip, strconv.Itoa(pool.Probe.Port))
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
			return m.dial(dctx, network, addr, iface, tcpTimeout)
		},
	}
	cli := &http.Client{
		Transport: tr,
		Timeout:   tcpTimeout + readTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	hostHdr := strings.TrimSpace(pool.Probe.HostHeader)
	if hostHdr == "" && len(pool.Domains) > 0 {
		hostHdr = pool.Domains[0]
	}
	if hostHdr == "" {
		hostHdr = ip
	}
	reqPath := pool.Probe.Path
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, "http://"+hostHdr+reqPath, nil)
	if err != nil {
		return 0, false
	}
	req.Host = hostHdr
	req.Header.Set("Range", "bytes=0-"+strconv.Itoa(rangeBytes-1))

	start := time.Now()
	resp, err := cli.Do(req)
	if err != nil {
		return 0, false
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, int64(rangeBytes)))
	_ = resp.Body.Close()
	elapsedSec := time.Since(start).Seconds()
	if elapsedSec <= 0.0001 {
		elapsedSec = 0.0001
	}

	statusOK := len(pool.Probe.ExpectedStatus) == 0 || slices.Contains(pool.Probe.ExpectedStatus, resp.StatusCode)
	if !statusOK {
		return 0, false
	}
	bwMbps := (float64(n) * 8.0) / elapsedSec / 1_000_000.0
	return bwMbps, true
}

// Loop periodically runs WAN-bound IP pool probes and invokes OnStateChange when selection or circuit-breaker states change.
func (m *Manager) Loop(ctx context.Context) {
	// Run an initial probe pass shortly after launch or immediately if TriggerProbe arrives early.
	initTimer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-m.probeWake:
		if !initTimer.Stop() {
			select {
			case <-initTimer.C:
			default:
			}
		}
		if m.RunProbeRound(ctx) && m.opts.OnStateChange != nil {
			m.opts.OnStateChange()
		}
	case <-initTimer.C:
		if m.RunProbeRound(ctx) && m.opts.OnStateChange != nil {
			m.opts.OnStateChange()
		}
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	lastProbe := m.clock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.probeWake:
			lastProbe = m.clock()
			if m.RunProbeRound(ctx) && m.opts.OnStateChange != nil {
				m.opts.OnStateChange()
			}
		case <-ticker.C:
			interval := m.minProbeInterval()
			if m.clock().Sub(lastProbe) < interval {
				continue
			}
			lastProbe = m.clock()
			if m.RunProbeRound(ctx) && m.opts.OnStateChange != nil {
				m.opts.OnStateChange()
			}
		}
	}
}

func (m *Manager) minProbeInterval() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	minSec := 1800
	for _, p := range m.cfg.IPPools {
		if p.Probe.IntervalSec > 0 && p.Probe.IntervalSec < minSec {
			minSec = p.Probe.IntervalSec
		}
	}
	if minSec < 60 {
		minSec = 60
	}
	return time.Duration(minSec) * time.Second
}

// ApplyConfigOverlay injects paired hosts + rcode://success AAAA suppression + fake-ip-filter
// (and optional Mihomo HTTP outbound proxy tunnel for non-TProxy hosts) into a Mihomo config map.
// Anti-Blackhole Invariant: rcode://success is NEVER emitted for any domain unless a verified IPv4
// hosts entry is written for that exact domain in the same pass.
func (m *Manager) ApplyConfigOverlay(cfg map[string]any, pol policy.PolicyDocumentV3, useProxyTunnel bool) {
	if cfg == nil || !pol.Main.DirectCDNOptEnabled() {
		return
	}

	m.mu.RLock()
	dcCfg := m.cfg
	vip := nonEmpty(dcCfg.VIPIPv4, DefaultVIPIPv4)
	port := m.listenPort
	activeRedirs := m.activeRedirectsLocked(pol)
	states := make(map[string]PoolRuntimeState, len(m.poolState))
	for k, v := range m.poolState {
		states[k] = v
	}
	m.mu.RUnlock()

	hostsMap := ensureStringAnyMap(cfg["hosts"])
	dnsMap := ensureStringAnyMap(cfg["dns"])
	nsPolicy := ensureStringAnyMap(dnsMap["nameserver-policy"])
	fakeIPFilters := stringSliceFromAny(dnsMap["fake-ip-filter"])

	injectedAnyHost := false
	injectPaired := func(domain, ipv4 string, suppressAAAA bool) {
		dom := strings.ToLower(strings.TrimSpace(domain))
		parsed := net.ParseIP(strings.TrimSpace(ipv4))
		if dom == "" || parsed == nil || parsed.To4() == nil {
			return
		}
		hostsMap[dom] = parsed.To4().String()
		injectedAnyHost = true
		if !slices.Contains(fakeIPFilters, dom) {
			fakeIPFilters = append(fakeIPFilters, dom)
		}
		if suppressAAAA {
			nsPolicy[dom] = "rcode://success"
		}
	}

	// 1. Optimized IP pools (cold or degraded_fallback_dns pools omit both hosts & rcode://success).
	for _, pool := range dcCfg.IPPools {
		overseas, plain := ecosystemBypassed(pol, pool.Ecosystem)
		if overseas || plain {
			continue
		}
		st, ok := states[pool.ID]
		if !ok || st.State != "optimized" || len(st.SelectedIPs) == 0 {
			continue
		}
		primaryIP := st.SelectedIPs[0]
		for _, dom := range pool.Domains {
			injectPaired(dom, primaryIP, pool.ShouldSuppressAAAA())
		}
	}

	// 2. Active VIP HTTP 302 redirects (only when local responder is listening!).
	if port > 0 && len(activeRedirs) > 0 && IsNonPrivateIPv4(vip) {
		for _, redir := range activeRedirs {
			for _, srcHost := range redir.SourceHosts {
				injectPaired(srcHost, vip, true)
			}
		}
		if useProxyTunnel {
			injectOutboundTunnel(cfg, vip, port)
		}
	}

	if !injectedAnyHost {
		return
	}
	cfg["hosts"] = hostsMap
	dnsMap["use-hosts"] = true
	if len(nsPolicy) > 0 {
		dnsMap["nameserver-policy"] = nsPolicy
	}
	if len(fakeIPFilters) > 0 {
		anyFilters := make([]any, 0, len(fakeIPFilters))
		for _, f := range fakeIPFilters {
			anyFilters = append(anyFilters, f)
		}
		dnsMap["fake-ip-filter"] = anyFilters
	}
	cfg["dns"] = dnsMap
}

func injectOutboundTunnel(cfg map[string]any, vip string, port int) {
	var proxies []any
	if existing, ok := cfg["proxies"].([]any); ok {
		for _, item := range existing {
			if pm, ok := item.(map[string]any); ok && pm["name"] == OutboundProxyName {
				continue
			}
			proxies = append(proxies, item)
		}
	}
	proxies = append(proxies, map[string]any{
		"name":   OutboundProxyName,
		"type":   "http",
		"server": "127.0.0.1",
		"port":   port,
	})
	cfg["proxies"] = proxies

	vipRule := "IP-CIDR," + vip + "/32," + OutboundProxyName + ",no-resolve"
	switch curRules := cfg["rules"].(type) {
	case []string:
		filtered := make([]string, 0, len(curRules)+1)
		filtered = append(filtered, vipRule)
		for _, r := range curRules {
			if r != vipRule {
				filtered = append(filtered, r)
			}
		}
		cfg["rules"] = filtered
	case []any:
		filtered := make([]any, 0, len(curRules)+1)
		filtered = append(filtered, vipRule)
		for _, r := range curRules {
			if s, _ := r.(string); s != vipRule {
				filtered = append(filtered, r)
			}
		}
		cfg["rules"] = filtered
	default:
		cfg["rules"] = []any{vipRule}
	}
}

// StatusMap returns the schema-v3 /v1/status.direct_cdn read-only summary map.
func (m *Manager) StatusMap() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pol := m.pol
	enabled := pol.Main.DirectCDNOptEnabled()
	vip := nonEmpty(m.cfg.VIPIPv4, DefaultVIPIPv4)
	activeRedirs := m.activeRedirectsLocked(pol)

	plainSet := map[string]bool{}
	for sid, ov := range pol.ServiceOverrides {
		if ov.Target == "direct" && ov.DirectMode == "plain" {
			plainSet[sid] = true
		}
	}
	plainEcos := make([]string, 0, len(plainSet))
	for eco := range plainSet {
		plainEcos = append(plainEcos, eco)
	}
	sort.Strings(plainEcos)

	poolsOut := make([]map[string]any, 0, len(m.cfg.IPPools))
	for _, pool := range m.cfg.IPPools {
		st, ok := m.poolState[pool.ID]
		if !ok {
			st = PoolRuntimeState{ID: pool.ID, Ecosystem: pool.Ecosystem, State: "cold", SelectedIPs: []string{}}
		}
		stateStr := st.State
		if !enabled {
			stateStr = "disabled"
		} else if overseas, plain := ecosystemBypassed(pol, pool.Ecosystem); overseas || plain {
			stateStr = "bypassed"
		}
		selIPs := st.SelectedIPs
		if selIPs == nil {
			selIPs = []string{}
		}
		row := map[string]any{
			"id":           pool.ID,
			"ecosystem":    pool.Ecosystem,
			"state":        stateStr,
			"selected_ips": append([]string(nil), selIPs...),
			"rtt_ms":       st.RTTMS,
			"updated_at":   st.UpdatedAt,
		}
		if st.BandwidthMbps > 0 {
			row["bandwidth_mbps"] = st.BandwidthMbps
		}
		poolsOut = append(poolsOut, row)
	}

	return map[string]any{
		"enabled":          enabled,
		"vip_ipv4":         vip,
		"listen_port":      m.listenPort,
		"active_redirects": len(activeRedirs),
		"plain_ecosystems": plainEcos,
		"pools":            poolsOut,
	}
}

func ensureStringAnyMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok && m != nil {
		return m
	}
	return map[string]any{}
}

func stringSliceFromAny(v any) []string {
	switch xs := v.(type) {
	case []string:
		return append([]string(nil), xs...)
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
