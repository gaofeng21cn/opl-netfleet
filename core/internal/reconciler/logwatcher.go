package reconciler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

const (
	defaultLogWatcherCooldown = 30 * time.Second
	defaultPostSwitchGrace    = 5 * time.Second
	logScannerBufSize         = 4096
)

type leafMatcherEntry struct {
	fullName string
	uid      string
}

// LeafIndex provides zero-regex longest-prefix matching from Mihomo log payloads
// to compiled Manifest NodeUIDs and select group names, supporting spaces, CJK,
// emojis, and brackets in node or group names.
type LeafIndex struct {
	policySHA  string
	nodeCount  int
	groupCount int
	byProvider map[string][]leafMatcherEntry
	uidByFull  map[string]string
	groups     []string
}

func isIgnoredPassiveGroup(name string) bool {
	g := strings.TrimSpace(name)
	if g == "" {
		return true
	}
	switch strings.ToUpper(g) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", "BLOCK":
		return true
	}
	if strings.HasPrefix(strings.ToUpper(g), "NETFLEET-PROBE-SLOT-") || strings.HasPrefix(g, "NetFleet · ") {
		return true
	}
	return false
}

// BuildLeafIndex compiles a lookup table keyed by provider ID and route group
// from manifest nodes and route units.
func BuildLeafIndex(man *compiler.Manifest) *LeafIndex {
	idx := &LeafIndex{
		byProvider: map[string][]leafMatcherEntry{},
		uidByFull:  map[string]string{},
	}
	if man == nil {
		return idx
	}
	idx.policySHA = man.PolicySHA
	idx.nodeCount = len(man.Nodes)
	idx.groupCount = len(man.RouteUnits)
	for _, n := range man.Nodes {
		if n.ProviderID == "" || n.Name == "" || n.UID == "" {
			continue
		}
		full := compiler.NodeName(n.ProviderID, n.Name)
		idx.uidByFull[full] = n.UID
		idx.byProvider[n.ProviderID] = append(idx.byProvider[n.ProviderID], leafMatcherEntry{
			fullName: full,
			uid:      n.UID,
		})
	}
	for pid := range idx.byProvider {
		entries := idx.byProvider[pid]
		sort.Slice(entries, func(i, j int) bool {
			if len(entries[i].fullName) != len(entries[j].fullName) {
				return len(entries[i].fullName) > len(entries[j].fullName)
			}
			return entries[i].fullName < entries[j].fullName
		})
		idx.byProvider[pid] = entries
	}

	seenGroups := map[string]bool{}
	for _, ru := range man.RouteUnits {
		for _, g := range []string{strings.TrimSpace(ru.Group), strings.TrimSpace(ru.Name)} {
			if isIgnoredPassiveGroup(g) || seenGroups[g] {
				continue
			}
			seenGroups[g] = true
			idx.groups = append(idx.groups, g)
		}
	}
	sort.Slice(idx.groups, func(i, j int) bool {
		if len(idx.groups[i]) != len(idx.groups[j]) {
			return len(idx.groups[i]) > len(idx.groups[j])
		}
		return idx.groups[i] < idx.groups[j]
	})
	return idx
}

// UIDForLeaf returns the stable NodeUID for a compiled "[provider] node" full name.
func (idx *LeafIndex) UIDForLeaf(fullName string) string {
	if idx == nil {
		return ""
	}
	return idx.uidByFull[fullName]
}

// MatchLastLeaf returns the last matched (fullName, nodeUID) in text so nested
// group chains like Gemini[[p1] TW 04] resolve to the terminal proxy leaf.
func (idx *LeafIndex) MatchLastLeaf(text string) (string, string, bool) {
	if idx == nil || len(idx.byProvider) == 0 || text == "" {
		return "", "", false
	}
	var matchedFull, matchedUID string
	for pos := 0; pos < len(text); {
		openRel := strings.IndexByte(text[pos:], '[')
		if openRel < 0 {
			break
		}
		start := pos + openRel
		closeRel := strings.Index(text[start+1:], "] ")
		if closeRel <= 0 {
			pos = start + 1
			continue
		}
		pid := text[start+1 : start+1+closeRel]
		if candidates, ok := idx.byProvider[pid]; ok {
			tail := text[start:]
			for _, cand := range candidates {
				if strings.HasPrefix(tail, cand.fullName) {
					matchedFull = cand.fullName
					matchedUID = cand.uid
					break
				}
			}
		}
		pos = start + 1
	}
	return matchedFull, matchedUID, matchedUID != ""
}

func isGroupBoundaryByte(b byte) bool {
	switch b {
	case ' ', '\t', '(', '[', ':':
		return true
	default:
		return false
	}
}

// MatchDialGroup resolves Mihomo tunnel warning lines of the form
// "[TCP] dial <GroupName> (match ...)" or "[TCP] dial <GroupName> mihomo --> ..."
// using longest-prefix matching against compiled RouteUnit select groups.
func (idx *LeafIndex) MatchDialGroup(text string) (string, bool) {
	if idx == nil || len(idx.groups) == 0 || len(text) < 6 {
		return "", false
	}
	raw := []byte(text)
	for pos := 0; pos+5 < len(raw); pos++ {
		if asciiLower(raw[pos]) != 'd' ||
			asciiLower(raw[pos+1]) != 'i' ||
			asciiLower(raw[pos+2]) != 'a' ||
			asciiLower(raw[pos+3]) != 'l' ||
			raw[pos+4] != ' ' {
			continue
		}
		if pos > 0 && raw[pos-1] != ' ' && raw[pos-1] != '\t' && raw[pos-1] != ']' {
			continue
		}
		start := pos + 5
		for start < len(text) && text[start] == ' ' {
			start++
		}
		tail := text[start:]
		for _, g := range idx.groups {
			if strings.HasPrefix(tail, g) {
				if len(tail) == len(g) || isGroupBoundaryByte(tail[len(g)]) {
					return g, true
				}
			}
		}
		pos = start - 1
	}
	return "", false
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func containsFoldASCII(haystack []byte, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	first := asciiLower(needle[0])
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		if asciiLower(haystack[i]) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if asciiLower(haystack[i+j]) != asciiLower(needle[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

var passiveFaultKeywords = []string{
	"failed to create session",
	"connection timed out",
	"operation timed out",
	"unexpected eof",
	": eof",
	"i/o timeout",
	"handshake timeout",
	"tls: handshake",
	"connection reset",
	"connection refused",
	"broken pipe",
	"smux",
	"yamux",
	"quic: timeout",
	"no recent network activity",
}

// ClassifyProxyWarning performs a zero-regex, allocation-light filter on a raw
// Mihomo /logs?level=warning line and extracts either an explicit "[provider] node"
// leaf or a compiled "dial <GroupName>" select group.
func ClassifyProxyWarning(rawLine []byte, idx *LeafIndex) (leafFull, nodeUID, groupName string, matched bool) {
	line := bytes.TrimSpace(rawLine)
	if len(line) == 0 || idx == nil {
		return "", "", "", false
	}
	if containsFoldASCII(line, "netfleet-probe-slot-") ||
		containsFoldASCII(line, "dns resolve") ||
		containsFoldASCII(line, "context canceled") ||
		containsFoldASCII(line, "use of closed network connection") ||
		containsFoldASCII(line, "operation was canceled") {
		return "", "", "", false
	}

	faultHit := false
	for _, kw := range passiveFaultKeywords {
		if containsFoldASCII(line, kw) {
			faultHit = true
			break
		}
	}
	if !faultHit && containsFoldASCII(line, "dial ") && containsFoldASCII(line, "context deadline exceeded") {
		faultHit = true
	}
	if !faultHit {
		return "", "", "", false
	}

	payload := ""
	if line[0] == '{' {
		var env struct {
			Type    string `json:"type"`
			Payload string `json:"payload"`
		}
		if json.Unmarshal(line, &env) == nil && env.Payload != "" {
			if env.Type != "" && !strings.EqualFold(env.Type, "warning") && !strings.EqualFold(env.Type, "error") {
				return "", "", "", false
			}
			payload = env.Payload
		}
	}
	if payload == "" {
		payload = string(line)
	}
	if strings.Contains(payload, "NETFLEET-PROBE-SLOT-") || strings.Contains(payload, "NetFleet · ") {
		return "", "", "", false
	}
	if full, uid, ok := idx.MatchLastLeaf(payload); ok {
		return full, uid, "", true
	}
	if g, ok := idx.MatchDialGroup(payload); ok {
		return "", "", g, true
	}
	return "", "", "", false
}

// ClassifyProxyWarningLine preserves explicit "[provider] node" matching for direct callers.
func ClassifyProxyWarningLine(rawLine []byte, idx *LeafIndex) (leafFull string, nodeUID string, matched bool) {
	full, uid, _, ok := ClassifyProxyWarning(rawLine, idx)
	if !ok || uid == "" {
		return "", "", false
	}
	return full, uid, true
}

type LogWatcherOptions struct {
	Client           func() *MihomoClient
	Health           *prober.HealthTable
	Manifest         func() *compiler.Manifest
	Routes           func() []RouteState
	ActiveLeafRoutes func() map[string][]string
	OnDegradedEgress func(ctx context.Context, egressID, leaf, nodeUID string, failEff float64)
	Cooldown         time.Duration
	SwitchGrace      time.Duration
	ReconnectMin     time.Duration
	ReconnectMax     time.Duration
	Now              func() time.Time
}

type degradedTrigger struct {
	egressID string
	leaf     string
	nodeUID  string
	failEff  float64
}

// LogWatcher consumes Mihomo's loopback /logs?level=warning stream with bounded
// 4 KiB line buffers, 10-second per-node failure deduplication, 5-second post-switch
// group grace filtering, and silent Fail-Open.
type LogWatcher struct {
	opts        LogWatcherOptions
	mu          sync.Mutex
	cachedIndex *LeafIndex
	lastTrigger map[string]time.Time
	pending     map[string]bool
	triggerCh   chan degradedTrigger
}

func NewLogWatcher(opts LogWatcherOptions) *LogWatcher {
	if opts.Cooldown <= 0 {
		opts.Cooldown = defaultLogWatcherCooldown
	}
	if opts.SwitchGrace <= 0 {
		opts.SwitchGrace = defaultPostSwitchGrace
	}
	if opts.ReconnectMin <= 0 {
		opts.ReconnectMin = 2 * time.Second
	}
	if opts.ReconnectMax <= 0 {
		opts.ReconnectMax = 30 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &LogWatcher{
		opts:        opts,
		lastTrigger: map[string]time.Time{},
		pending:     map[string]bool{},
		triggerCh:   make(chan degradedTrigger, 16),
	}
}

func (w *LogWatcher) currentIndex() *LeafIndex {
	if w.opts.Manifest == nil {
		return nil
	}
	man := w.opts.Manifest()
	if man == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cachedIndex != nil &&
		w.cachedIndex.policySHA == man.PolicySHA &&
		w.cachedIndex.nodeCount == len(man.Nodes) &&
		w.cachedIndex.groupCount == len(man.RouteUnits) {
		return w.cachedIndex
	}
	w.cachedIndex = BuildLeafIndex(man)
	return w.cachedIndex
}

func (w *LogWatcher) resolveGroupActiveLeaf(routes []RouteState, idx *LeafIndex, groupName string, now time.Time) (string, string, bool) {
	for _, r := range routes {
		if r.DataPath != "preferred" || r.SelectedLeaf == "" {
			continue
		}
		if r.SelectedGroup != groupName && r.Name != groupName {
			continue
		}
		if !r.SwitchedAt.IsZero() {
			elapsed := now.Sub(r.SwitchedAt)
			if elapsed >= 0 && elapsed < w.opts.SwitchGrace {
				return "", "", false
			}
		}
		uid := idx.UIDForLeaf(r.SelectedLeaf)
		if uid == "" {
			return "", "", false
		}
		return r.SelectedLeaf, uid, true
	}
	return "", "", false
}

func (w *LogWatcher) affectedEgressesForLeaf(routes []RouteState, full string) []string {
	var out []string
	for _, r := range routes {
		if r.DataPath != "preferred" || r.SelectedLeaf != full || r.EgressID == "" {
			continue
		}
		if !slices.Contains(out, r.EgressID) {
			out = append(out, r.EgressID)
		}
	}
	if w.opts.ActiveLeafRoutes != nil {
		for _, egID := range w.opts.ActiveLeafRoutes()[full] {
			if egID != "" && !slices.Contains(out, egID) {
				out = append(out, egID)
			}
		}
	}
	return out
}

// IngestLine processes a single log line and schedules coalesced reselection if
// an active leaf crosses the degraded threshold. Exposed for deterministic unit tests.
func (w *LogWatcher) IngestLine(rawLine []byte) bool {
	if w == nil || w.opts.Health == nil {
		return false
	}
	idx := w.currentIndex()
	if idx == nil {
		return false
	}
	full, uid, groupName, ok := ClassifyProxyWarning(rawLine, idx)
	if !ok {
		return false
	}
	now := w.opts.Now()
	var routes []RouteState
	if w.opts.Routes != nil {
		routes = w.opts.Routes()
	}
	if uid == "" {
		if groupName == "" || len(routes) == 0 {
			return false
		}
		var resolved bool
		full, uid, resolved = w.resolveGroupActiveLeaf(routes, idx, groupName, now)
		if !resolved {
			return false
		}
	}

	recorded, failEff, degraded := w.opts.Health.ObservePassiveLogFailure(uid, now)
	if !recorded || !degraded || w.opts.OnDegradedEgress == nil {
		return recorded
	}
	egresses := w.affectedEgressesForLeaf(routes, full)
	if len(egresses) == 0 {
		return true
	}

	w.mu.Lock()
	for _, egID := range egresses {
		if egID == "" || w.pending[egID] {
			continue
		}
		if last := w.lastTrigger[egID]; !last.IsZero() && now.Sub(last) < w.opts.Cooldown {
			continue
		}
		w.lastTrigger[egID] = now
		w.pending[egID] = true
		select {
		case w.triggerCh <- degradedTrigger{egressID: egID, leaf: full, nodeUID: uid, failEff: failEff}:
		default:
			delete(w.pending, egID)
		}
	}
	w.mu.Unlock()
	return true
}

func (w *LogWatcher) workerLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-w.triggerCh:
			if w.opts.OnDegradedEgress != nil {
				w.opts.OnDegradedEgress(ctx, item.egressID, item.leaf, item.nodeUID, item.failEff)
			}
			w.mu.Lock()
			delete(w.pending, item.egressID)
			w.mu.Unlock()
		}
	}
}

// Run subscribes to Mihomo /logs?level=warning until ctx is canceled. Any connection
// or stream failure backs off quietly without affecting dataplane or control loops.
func (w *LogWatcher) Run(ctx context.Context) {
	if w == nil {
		return
	}
	go w.workerLoop(ctx)

	backoff := w.opts.ReconnectMin
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		w.consumeOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= 10*time.Second {
			backoff = w.opts.ReconnectMin
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > w.opts.ReconnectMax {
			backoff = w.opts.ReconnectMax
		}
	}
}

func (w *LogWatcher) consumeOnce(ctx context.Context) {
	if w.opts.Client == nil {
		return
	}
	mc := w.opts.Client()
	if mc == nil || strings.TrimSpace(mc.BaseURL) == "" {
		return
	}
	baseClient := mc.httpClient()
	streamClient := &http.Client{
		Transport: baseClient.Transport,
		Timeout:   0, // Long-lived streaming response; canceled via ctx.
	}
	endpoint := strings.TrimRight(mc.BaseURL, "/") + "/logs?level=warning"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	if mc.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+mc.Secret)
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}

	reader := bufio.NewReaderSize(resp.Body, logScannerBufSize)
	for {
		if ctx.Err() != nil {
			return
		}
		slice, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			// Process the first 4 KiB prefix and discard the remainder of the oversized line
			// so memory stays strictly bounded without halting the stream.
			w.IngestLine(slice)
			for err == bufio.ErrBufferFull {
				_, err = reader.ReadSlice('\n')
			}
			if err != nil {
				return
			}
			continue
		}
		if len(slice) > 0 {
			w.IngestLine(slice)
		}
		if err != nil {
			if err == io.EOF {
				return
			}
			return
		}
	}
}
