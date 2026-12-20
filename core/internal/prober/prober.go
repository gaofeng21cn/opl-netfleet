package prober

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2"
	"github.com/gaofeng21cn/opl-netfleet/core/contracts"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

type Verdict string

const (
	Passed  Verdict = "passed"
	Denied  Verdict = "denied"
	Unknown Verdict = "unknown"
)

type SampleState string

const (
	Available SampleState = "available"
	Failed    SampleState = "failed"
	Pending   SampleState = "unknown"
)

type Node struct {
	ProviderID, Name, UID, Server, RegionID, Role, Billing string
	Port                                                   int
	DelayMS                                                int
	InUse                                                  bool
	ManualRegion                                           bool
	QuotaState                                             string
}

type Layer1Config struct {
	GlobalConcurrency      int
	PerProviderConcurrency int
	URL                    string
	Secret                 string
	Timeout                time.Duration
	Now                    func() time.Time
}

type Sample struct {
	Node       Node
	State      SampleState
	DelayMS    int
	StatusCode int
	Error      string
	At         time.Time
}

type DebouncePolicy struct {
	SelectionTTL      time.Duration
	InUsePassedTTL    time.Duration
	DeniedCooldown    time.Duration
	MaxDeniedCooldown time.Duration
	DeniedDecayWindow time.Duration
	UnknownBackoff    time.Duration
	UnknownRetryDelay time.Duration
	UnknownGraceLimit int
	Now               func() time.Time
}

const (
	defaultInUsePassedTTL    = 3 * time.Minute
	defaultMaxDeniedCooldown = 2 * time.Hour
	defaultDeniedDecayWindow = 6 * time.Hour
	maxDeniedStreakCap       = 8
	maxHTTPStepSamples       = 5
)

func DefaultDebouncePolicy() DebouncePolicy {
	return DebouncePolicy{
		SelectionTTL:      30 * time.Minute,
		InUsePassedTTL:    defaultInUsePassedTTL,
		DeniedCooldown:    300 * time.Second,
		MaxDeniedCooldown: defaultMaxDeniedCooldown,
		DeniedDecayWindow: defaultDeniedDecayWindow,
		UnknownBackoff:    30 * time.Second,
		UnknownRetryDelay: 2 * time.Second,
		UnknownGraceLimit: 1,
		Now:               time.Now,
	}
}

type ProbeResultKey struct {
	NodeUID string
	ProbeID string
}

type MeasurementEntry struct {
	ProviderID        string `json:"provider_id"`
	RegionID          string `json:"region_id"`
	OK                bool   `json:"ok"`
	DelayMS           *int   `json:"delay_ms,omitempty"`
	QuotaState        string `json:"quota_state,omitempty"`
	MeasurementReason string `json:"measurement_reason,omitempty"`
}

type MeasurementSummary struct {
	BestDelayMS   *int               `json:"best_delay_ms"`
	MeasuredCount int                `json:"measured_count"`
	SampledAt     int64              `json:"sampled_at"`
	Exclusions    map[string]int     `json:"exclusions"`
	Entries       []MeasurementEntry `json:"entries"`
}

type DelayStats struct {
	LastBestDelayMS    *int
	AverageBestDelayMS *int
	DelaySampleCount   int
	DelaySampledAt     *int64
}

type delayAccumulator struct {
	sum   int64
	count int
	last  int
	at    int64
}

type HealthTable struct {
	mu                sync.RWMutex
	entries           map[string]Sample
	stability         map[string]NodeStability
	bandwidth         map[string]NodeBandwidth
	providerStability map[string]ProviderStability
	regionTimeline    map[string][]TimelineSlot
	providerTimeline  map[string][]TimelineSlot
	qualification     map[QualificationKey]QualificationResult
	probeResults      map[ProbeResultKey]QualificationResult
	provMeasure       map[string]MeasurementSummary
	regMeasure        map[string]MeasurementSummary
	provDelay         map[string]*delayAccumulator
	regDelay          map[string]*delayAccumulator
}

func NewHealthTable() *HealthTable {
	return &HealthTable{
		entries:           map[string]Sample{},
		stability:         map[string]NodeStability{},
		bandwidth:         map[string]NodeBandwidth{},
		providerStability: map[string]ProviderStability{},
		regionTimeline:    map[string][]TimelineSlot{},
		providerTimeline:  map[string][]TimelineSlot{},
		qualification:     map[QualificationKey]QualificationResult{},
		probeResults:      map[ProbeResultKey]QualificationResult{},
		provMeasure:       map[string]MeasurementSummary{},
		regMeasure:        map[string]MeasurementSummary{},
		provDelay:         map[string]*delayAccumulator{},
		regDelay:          map[string]*delayAccumulator{},
	}
}

func (t *HealthTable) Put(sample Sample) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sample.At.IsZero() {
		sample.At = time.Now()
	}
	t.entries[sample.Node.UID] = sample
	if sample.Node.UID != "" {
		switch {
		case sample.State == Available && sample.DelayMS > 0:
			t.observeSuccessLocked(sample.Node.UID, sample.DelayMS, true, sample.At)
		case sample.State == Failed:
			t.observeFailureLocked(sample.Node.UID, 0, sample.At)
		}
	}
}

func (t *HealthTable) Get(uid string) (Sample, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	s, ok := t.entries[uid]
	return s, ok
}

func (t *HealthTable) Snapshot() []Sample {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]Sample, 0, len(t.entries))
	for _, v := range t.entries {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node.UID < out[j].Node.UID })
	return out
}

func (t *HealthTable) PutQualification(k QualificationKey, v QualificationResult) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v.At.IsZero() {
		v.At = time.Now()
	}
	prevStreak := 0
	var prevDeniedAt time.Time
	recordPrev := func(cur QualificationResult) {
		if cur.DeniedStreak > prevStreak {
			prevStreak = cur.DeniedStreak
		}
		if cur.LastDeniedAt.After(prevDeniedAt) {
			prevDeniedAt = cur.LastDeniedAt
		}
	}
	if cur, ok := t.qualification[k]; ok {
		recordPrev(cur)
	}
	for existing, cur := range t.qualification {
		if existing != k &&
			existing.ServiceID == k.ServiceID &&
			existing.NodeUID == k.NodeUID &&
			existing.ProbeVersion == k.ProbeVersion {
			recordPrev(cur)
			delete(t.qualification, existing)
		}
	}
	if !prevDeniedAt.IsZero() && v.At.Sub(prevDeniedAt) >= defaultDeniedDecayWindow {
		prevStreak = 0
		prevDeniedAt = time.Time{}
	}
	if v.State == Denied {
		nextStreak := prevStreak + 1
		if nextStreak > maxDeniedStreakCap {
			nextStreak = maxDeniedStreakCap
		}
		if v.DeniedStreak < nextStreak {
			v.DeniedStreak = nextStreak
		}
		if v.LastDeniedAt.IsZero() {
			v.LastDeniedAt = v.At
		}
	} else {
		if v.DeniedStreak == 0 && prevStreak > 0 {
			v.DeniedStreak = prevStreak
		}
		if v.LastDeniedAt.IsZero() && !prevDeniedAt.IsZero() {
			v.LastDeniedAt = prevDeniedAt
		}
	}
	t.qualification[k] = v
}

// PruneQualificationGenerations evicts cached qualification entries whose PolicySHA
// or ProviderDigest belongs to retired configuration generations.
func (t *HealthTable) PruneQualificationGenerations(activePolicySHA string, activeProviderDigests map[string]bool) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	pruned := 0
	for k := range t.qualification {
		policyStale := activePolicySHA != "" && k.PolicySHA != activePolicySHA
		providerStale := len(activeProviderDigests) > 0 && k.ProviderDigest != "" && !activeProviderDigests[k.ProviderDigest]
		if policyStale || providerStale {
			delete(t.qualification, k)
			pruned++
		}
	}
	return pruned
}

func (t *HealthTable) QualificationLen() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.qualification)
}

func (t *HealthTable) GetQualification(k QualificationKey) (QualificationResult, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v, ok := t.qualification[k]
	return v, ok
}

func (t *HealthTable) PutProbeResult(nodeUID, probeID string, v QualificationResult) {
	if nodeUID == "" || probeID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.probeResults == nil {
		t.probeResults = map[ProbeResultKey]QualificationResult{}
	}
	if v.At.IsZero() {
		v.At = time.Now()
	}
	t.probeResults[ProbeResultKey{NodeUID: nodeUID, ProbeID: probeID}] = v
}

func (t *HealthTable) GetProbeResult(nodeUID, probeID string) (QualificationResult, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v, ok := t.probeResults[ProbeResultKey{NodeUID: nodeUID, ProbeID: probeID}]
	return v, ok
}

func (t *HealthTable) ProviderMeasurement(providerID string) (MeasurementSummary, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	m, ok := t.provMeasure[providerID]
	return m, ok
}

func (t *HealthTable) RegionMeasurement(regionID string) (MeasurementSummary, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	m, ok := t.regMeasure[regionID]
	return m, ok
}

func (t *HealthTable) ProviderDelayStats(providerID string) DelayStats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return readDelayStats(t.provDelay[providerID])
}

func (t *HealthTable) RegionDelayStats(regionID string) DelayStats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return readDelayStats(t.regDelay[regionID])
}

func readDelayStats(acc *delayAccumulator) DelayStats {
	if acc == nil || acc.count == 0 {
		return DelayStats{}
	}
	last := acc.last
	avg := int(acc.sum / int64(acc.count))
	at := acc.at
	return DelayStats{
		LastBestDelayMS:    &last,
		AverageBestDelayMS: &avg,
		DelaySampleCount:   acc.count,
		DelaySampledAt:     &at,
	}
}

func (t *HealthTable) RecordLayer1Round(nodes []Node, quotaByProv map[string]string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	ts := at.Unix()

	type pairKey struct {
		provider string
		region   string
	}
	type pairAgg struct {
		best      int
		hasDelay  bool
		exhausted bool
		reason    string
	}
	pairs := map[pairKey]*pairAgg{}

	t.mu.RLock()
	for _, n := range nodes {
		if n.ProviderID == "" || n.RegionID == "" {
			continue
		}
		k := pairKey{provider: n.ProviderID, region: n.RegionID}
		pa := pairs[k]
		if pa == nil {
			pa = &pairAgg{}
			pairs[k] = pa
		}
		qs := n.QuotaState
		if qs == "" && quotaByProv != nil {
			qs = quotaByProv[n.ProviderID]
		}
		if qs == "exhausted" {
			pa.exhausted = true
			continue
		}
		smp, ok := t.entries[n.UID]
		if ok && smp.State == Available && smp.DelayMS > 0 {
			if !pa.hasDelay || smp.DelayMS < pa.best {
				pa.best = smp.DelayMS
				pa.hasDelay = true
			}
		} else if pa.reason == "" {
			if !ok {
				pa.reason = "leaf_latency_unrecorded"
			} else {
				pa.reason = "leaf_latency_failed"
			}
		}
	}
	t.mu.RUnlock()

	provEntries := map[string][]MeasurementEntry{}
	regEntries := map[string][]MeasurementEntry{}
	for k, pa := range pairs {
		entry := MeasurementEntry{
			ProviderID: k.provider,
			RegionID:   k.region,
			OK:         pa.hasDelay && !pa.exhausted,
		}
		if pa.exhausted {
			entry.QuotaState = "exhausted"
			entry.MeasurementReason = "quota_exhausted"
		} else if pa.hasDelay {
			d := pa.best
			entry.DelayMS = &d
		} else {
			entry.MeasurementReason = nonEmpty(pa.reason, "delay_unavailable")
		}
		provEntries[k.provider] = append(provEntries[k.provider], entry)
		regEntries[k.region] = append(regEntries[k.region], entry)
	}

	buildSummary := func(entries []MeasurementEntry) MeasurementSummary {
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].ProviderID != entries[j].ProviderID {
				return entries[i].ProviderID < entries[j].ProviderID
			}
			return entries[i].RegionID < entries[j].RegionID
		})
		exclusions := map[string]int{}
		measured := 0
		var best *int
		for _, e := range entries {
			if e.QuotaState == "exhausted" {
				exclusions["quota_exhausted"]++
				continue
			}
			if e.OK && e.DelayMS != nil {
				measured++
				if best == nil || *e.DelayMS < *best {
					v := *e.DelayMS
					best = &v
				}
			}
		}
		if entries == nil {
			entries = []MeasurementEntry{}
		}
		return MeasurementSummary{
			BestDelayMS:   best,
			MeasuredCount: measured,
			SampledAt:     ts,
			Exclusions:    exclusions,
			Entries:       entries,
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.provMeasure == nil {
		t.provMeasure = map[string]MeasurementSummary{}
	}
	if t.regMeasure == nil {
		t.regMeasure = map[string]MeasurementSummary{}
	}
	if t.provDelay == nil {
		t.provDelay = map[string]*delayAccumulator{}
	}
	if t.regDelay == nil {
		t.regDelay = map[string]*delayAccumulator{}
	}
	for pid, entries := range provEntries {
		sum := buildSummary(entries)
		t.provMeasure[pid] = sum
		if sum.BestDelayMS != nil {
			acc := t.provDelay[pid]
			if acc == nil {
				acc = &delayAccumulator{}
				t.provDelay[pid] = acc
			}
			acc.sum += int64(*sum.BestDelayMS)
			acc.count++
			acc.last = *sum.BestDelayMS
			acc.at = ts
		}
		if sum.MeasuredCount > 0 && sum.MeasuredCount*2 >= len(entries) {
			t.observeProviderHealthyRoundLocked(pid, at)
		}
	}
	for rid, entries := range regEntries {
		sum := buildSummary(entries)
		t.regMeasure[rid] = sum
		if sum.BestDelayMS != nil {
			acc := t.regDelay[rid]
			if acc == nil {
				acc = &delayAccumulator{}
				t.regDelay[rid] = acc
			}
			acc.sum += int64(*sum.BestDelayMS)
			acc.count++
			acc.last = *sum.BestDelayMS
			acc.at = ts
		}
	}
}

func effectiveDeniedCooldown(dp DebouncePolicy, streak int) time.Duration {
	base := dp.DeniedCooldown
	if base <= 0 {
		return 0
	}
	maxCooldown := dp.MaxDeniedCooldown
	if maxCooldown <= base || streak <= 1 {
		return base
	}
	cd := base
	for i := 1; i < streak; i++ {
		if cd >= maxCooldown {
			return maxCooldown
		}
		if cd > maxCooldown/3 {
			return maxCooldown
		}
		cd *= 3
	}
	if cd > maxCooldown {
		return maxCooldown
	}
	return cd
}

// CachedQualification evaluates whether an existing qualification entry is still
// within its valid cache/cooldown window under the debounce rules.
func (t *HealthTable) CachedQualification(k QualificationKey, inUse bool, dp DebouncePolicy) (QualificationResult, bool) {
	if dp.Now == nil {
		dp.Now = time.Now
	}
	res, ok := t.GetQualification(k)
	if !ok {
		return QualificationResult{}, false
	}
	now := dp.Now()
	age := now.Sub(res.At)
	switch res.State {
	case Passed:
		ttl := dp.SelectionTTL
		if inUse && dp.InUsePassedTTL > 0 && (ttl <= 0 || dp.InUsePassedTTL < ttl) {
			ttl = dp.InUsePassedTTL
		}
		if ttl > 0 && age < ttl {
			return res, true
		}
	case Denied:
		decayWindow := dp.DeniedDecayWindow
		if decayWindow <= 0 {
			decayWindow = defaultDeniedDecayWindow
		}
		if !res.LastDeniedAt.IsZero() && now.Sub(res.LastDeniedAt) >= decayWindow {
			return QualificationResult{}, false
		}
		cooldown := effectiveDeniedCooldown(dp, res.DeniedStreak)
		if cooldown > 0 && age < cooldown {
			return res, true
		}
	case Unknown:
		if !inUse && dp.UnknownBackoff > 0 && age < dp.UnknownBackoff {
			return res, true
		}
	}
	return QualificationResult{}, false
}

// EvaluateCandidate executes a probe with unknown-retry and grace tracking.
func (t *HealthTable) EvaluateCandidate(ctx context.Context, k QualificationKey, inUse bool, dp DebouncePolicy, run func(context.Context) (QualificationResult, error)) (QualificationResult, error) {
	if dp.Now == nil {
		dp.Now = time.Now
	}
	if !inUse {
		if cached, ok := t.CachedQualification(k, false, dp); ok {
			return cached, nil
		}
	}
	prev, hadPrev := t.GetQualification(k)
	res, err := run(ctx)
	if err != nil {
		res = QualificationResult{State: Unknown, Reason: err.Error(), At: dp.Now()}
	}
	if res.State == Unknown && inUse {
		if dp.UnknownRetryDelay > 0 {
			timer := time.NewTimer(dp.UnknownRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return QualificationResult{State: Unknown, Reason: ctx.Err().Error(), At: dp.Now()}, ctx.Err()
			case <-timer.C:
			}
		}
		if retry, rerr := run(ctx); rerr == nil {
			res = retry
		}
	}
	if res.At.IsZero() {
		res.At = dp.Now()
	}
	if res.State == Unknown {
		rounds := 1
		if hadPrev && prev.State == Unknown {
			rounds = prev.UnknownRounds + 1
		}
		res.UnknownRounds = rounds
	} else {
		res.UnknownRounds = 0
	}
	t.PutQualification(k, res)
	return res, nil
}

var defaultLayer1ControllerClient = &http.Client{
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     60 * time.Second,
	},
}

func RunLayer1(ctx context.Context, client *http.Client, controllerURL string, nodes []Node, cfg Layer1Config, table *HealthTable, onSample func(Sample)) error {
	if client == nil {
		client = defaultLayer1ControllerClient
	}
	if table == nil {
		table = NewHealthTable()
	}
	if cfg.GlobalConcurrency <= 0 {
		cfg.GlobalConcurrency = 8
	}
	if cfg.PerProviderConcurrency <= 0 {
		cfg.PerProviderConcurrency = 2
	}
	if cfg.URL == "" {
		cfg.URL = "https://www.gstatic.com/generate_204"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 8 * time.Second
	}
	ordered := append([]Node(nil), nodes...)
	sort.SliceStable(ordered, func(i, j int) bool {
		pi, pj := priority(ordered[i]), priority(ordered[j])
		if pi != pj {
			return pi < pj
		}
		if ordered[i].ProviderID != ordered[j].ProviderID {
			return ordered[i].ProviderID < ordered[j].ProviderID
		}
		return ordered[i].Name < ordered[j].Name
	})
	global := make(chan struct{}, cfg.GlobalConcurrency)
	providers := map[string]chan struct{}{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, node := range ordered {
		if strings.EqualFold(node.QuotaState, "exhausted") {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		mu.Lock()
		ps := providers[node.ProviderID]
		if ps == nil {
			ps = make(chan struct{}, cfg.PerProviderConcurrency)
			providers[node.ProviderID] = ps
		}
		mu.Unlock()
		wg.Add(1)
		go func(n Node, ps chan struct{}) {
			defer wg.Done()
			select {
			case global <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-global }()
			select {
			case ps <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-ps }()
			sample := delay(ctx, client, controllerURL, cfg.Secret, n, cfg.URL, cfg.Timeout, cfg.Now)
			table.Put(sample)
			if onSample != nil {
				onSample(sample)
			}
		}(node, ps)
	}
	wg.Wait()
	return ctx.Err()
}

const activeHealthConfirmFailThreshold = 0.15

// RunActiveLayer1 probes active in-use nodes via RunLayer1 and performs one immediate
// confirmation re-probe for suspicious nodes (already on a failure streak or with
// EffectiveFail >= 0.15) that pass probe 1, preventing flapping leaves from resetting
// failover streaks on a single lucky reply. Healthy steady-state nodes incur zero extra probes.
func RunActiveLayer1(ctx context.Context, client *http.Client, controllerURL string, nodes []Node, cfg Layer1Config, table *HealthTable, suspiciousUIDs map[string]bool, onSample func(Sample)) error {
	now := time.Now()
	if cfg.Now != nil {
		now = cfg.Now()
	}
	nodeKey := func(n Node) string {
		if n.UID != "" {
			return n.UID
		}
		return n.ProviderID + ":" + n.Name
	}
	needsConfirm := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if (n.UID != "" && suspiciousUIDs[n.UID]) || (table != nil && n.UID != "" && table.EffectiveFail(n.UID, now) >= activeHealthConfirmFailThreshold) {
			needsConfirm[nodeKey(n)] = true
		}
	}

	var mu sync.Mutex
	finalByKey := make(map[string]Sample, len(nodes))
	err := RunLayer1(ctx, client, controllerURL, nodes, cfg, table, func(sample Sample) {
		mu.Lock()
		finalByKey[nodeKey(sample.Node)] = sample
		mu.Unlock()
	})

	var confirmNodes []Node
	for _, n := range nodes {
		key := nodeKey(n)
		if smp, ok := finalByKey[key]; ok && smp.State == Available && needsConfirm[key] {
			confirmNodes = append(confirmNodes, n)
		}
	}
	if len(confirmNodes) > 0 && ctx.Err() == nil {
		err2 := RunLayer1(ctx, client, controllerURL, confirmNodes, cfg, table, func(sample Sample) {
			mu.Lock()
			finalByKey[nodeKey(sample.Node)] = sample
			mu.Unlock()
		})
		if err == nil {
			err = err2
		}
	}

	if onSample != nil {
		seen := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			key := nodeKey(n)
			if seen[key] {
				continue
			}
			seen[key] = true
			if smp, ok := finalByKey[key]; ok {
				onSample(smp)
			}
		}
	}
	return err
}

func priority(n Node) int {
	if n.InUse || n.ManualRegion {
		return 0
	}
	isBuyout := n.Billing == "buyout"
	if n.Role == "primary" && n.RegionID != "" {
		if isBuyout {
			return 2
		}
		return 1
	}
	if n.Role == "primary" {
		if isBuyout {
			return 4
		}
		return 3
	}
	if isBuyout {
		return 6
	}
	return 5
}

func delay(ctx context.Context, client *http.Client, base, secret string, n Node, target string, timeout time.Duration, nowFn func() time.Time) Sample {
	start := time.Now()
	if nowFn != nil {
		start = nowFn()
	}
	s := Sample{Node: n, State: Failed, At: start}
	if n.Name == "" {
		s.Error = "node name is empty"
		return s
	}
	mihomoName := fmt.Sprintf("[%s] %s", n.ProviderID, n.Name)
	if n.ProviderID == "" || strings.HasPrefix(n.Name, "[") {
		mihomoName = n.Name
	}
	baseTrim := strings.TrimRight(base, "/")
	q := "url=" + url.QueryEscape(target) + "&timeout=" + fmt.Sprint(timeout.Milliseconds()) + "&expected=200-399"
	endpoints := make([]string, 0, 2)
	if n.ProviderID != "" {
		endpoints = append(endpoints, baseTrim+"/providers/proxies/"+url.PathEscape(n.ProviderID)+"/"+url.PathEscape(mihomoName)+"/healthcheck?"+q)
	}
	endpoints = append(endpoints, baseTrim+"/proxies/"+url.PathEscape(mihomoName)+"/delay?"+q)

	reqCtx, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()
	for idx, endpoint := range endpoints {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			s.Error = err.Error()
			return s
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := client.Do(req)
		if err != nil {
			s.Error = err.Error()
			return s
		}
		var body struct {
			Delay int `json:"delay"`
		}
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		resp.Body.Close()
		// Fall back to /proxies/{name}/delay if this node is inline rather than inside a provider.
		if resp.StatusCode == http.StatusNotFound && idx+1 < len(endpoints) {
			continue
		}
		if decErr != nil {
			s.Error = decErr.Error()
			return s
		}
		s.StatusCode = resp.StatusCode
		s.DelayMS = body.Delay
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && body.Delay > 0 {
			s.State = Available
			s.Error = ""
		} else {
			s.Error = resp.Status
		}
		return s
	}
	return s
}

type QualificationKey struct{ PolicySHA, ProviderDigest, ServiceID, NodeUID, ProbeVersion string }

type QualificationResult struct {
	State         Verdict   `json:"state"`
	DelayMS       int       `json:"delay_ms"`
	StatusCode    int       `json:"status_code,omitempty"`
	TLSVerified   *bool     `json:"tls_verified,omitempty"`
	Eligibility   string    `json:"eligibility,omitempty"`
	Country       string    `json:"country,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	At            time.Time
	UnknownRounds int       `json:"unknown_rounds,omitempty"`
	DeniedStreak  int       `json:"denied_streak,omitempty"`
	LastDeniedAt  time.Time `json:"last_denied_at,omitempty"`
}

type ProbePackage struct {
	Schema  string      `json:"schema"`
	Version string      `json:"version"`
	Probes  []ProbeSpec `json:"probes"`
}

type ProbeSpec struct {
	ID           string       `json:"id"`
	Label        string       `json:"label,omitempty"`
	Service      string       `json:"service"`
	Enabled      *bool        `json:"enabled,omitempty"`
	Mode         string       `json:"mode"`
	Kind         string       `json:"kind"`
	TimeoutMS    int          `json:"timeout_ms,omitempty"`
	HTTPSteps    []HTTPStep   `json:"http_steps,omitempty"`
	TLSStep      *TLSStep     `json:"tls_step,omitempty"`
	SSHStep      *SSHStep     `json:"ssh_step,omitempty"`
	VerdictRules VerdictRules `json:"verdict_rules,omitempty"`
}

type HTTPStep struct {
	Name                 string            `json:"name"`
	Method               string            `json:"method"`
	URL                  string            `json:"url"`
	Headers              map[string]string `json:"headers,omitempty"`
	Body                 string            `json:"body,omitempty"`
	FollowRedirects      bool              `json:"follow_redirects,omitempty"`
	MaxBytes             int               `json:"max_bytes,omitempty"`
	Samples              int               `json:"samples,omitempty"`
	DialMode             string            `json:"dial_mode,omitempty"`
	IgnoreTransportError bool              `json:"ignore_transport_error,omitempty"`
	Extract              []Extraction      `json:"extract,omitempty"`
	StepRules            []MatchRule       `json:"step_rules,omitempty"`
}

type TLSStep struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	SNI        string `json:"sni,omitempty"`
	VerifyCert bool   `json:"verify_cert,omitempty"`
	Samples    int    `json:"samples,omitempty"`
}

type SSHStep struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type Extraction struct {
	Var        string `json:"var"`
	From       string `json:"from"`
	HeaderName string `json:"header_name,omitempty"`
	Kind       string `json:"kind"`
	Pattern    string `json:"pattern,omitempty"`
	ScriptID   string `json:"script_id,omitempty"`
	JSONPath   string `json:"json_path,omitempty"`
	Group      int    `json:"group,omitempty"`
	Uppercase  bool   `json:"uppercase,omitempty"`
	Required   bool   `json:"required,omitempty"`
}

type MatchRule struct {
	Verdict           Verdict        `json:"verdict"`
	Reason            string         `json:"reason"`
	StopOnMatch       bool           `json:"stop_on_match,omitempty"`
	StatusIn          []int          `json:"status_in,omitempty"`
	RedirectURLRegex  string         `json:"redirect_url_regex,omitempty"`
	BodyContains      string         `json:"body_contains,omitempty"`
	BodyNotContains   string         `json:"body_not_contains,omitempty"`
	BodyRegex         string         `json:"body_regex,omitempty"`
	JSONPathEquals    map[string]any `json:"json_path_equals,omitempty"`
	JSONArrayAnyMatch *ArrayAnyMatch `json:"json_array_any_match,omitempty"`
	RegionVar         string         `json:"region_var,omitempty"`
	RequireVar        string         `json:"require_var,omitempty"`
}

type ArrayAnyMatch struct {
	Path        string   `json:"path"`
	ContainsAny []string `json:"contains_any"`
}

type VerdictRules struct {
	DefaultVerdict Verdict     `json:"default_verdict,omitempty"`
	DefaultReason  string      `json:"default_reason,omitempty"`
	Rules          []MatchRule `json:"rules,omitempty"`
}

func LoadPackage(data []byte) (ProbePackage, error) {
	var p ProbePackage
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	if err := ValidatePackage(p); err != nil {
		return p, err
	}
	return p, nil
}

func LoadDefaultPackage() (ProbePackage, error) { return LoadPackage(contracts.DefaultProbesV1) }

func ValidatePackage(p ProbePackage) error {
	if p.Schema != "opl-netfleet-probes.v1" {
		return fmt.Errorf("unsupported probe schema")
	}
	if strings.TrimSpace(p.Version) == "" {
		return fmt.Errorf("probe version is required")
	}
	if len(p.Probes) == 0 {
		return errors.New("probe package is empty")
	}
	seen := map[string]bool{}
	for _, x := range p.Probes {
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(x.ID) {
			return fmt.Errorf("invalid probe id %q", x.ID)
		}
		if seen[x.ID] {
			return fmt.Errorf("duplicate probe %q", x.ID)
		}
		seen[x.ID] = true
		if x.Mode != "required" && x.Mode != "advisory" {
			return fmt.Errorf("probe %q mode invalid", x.ID)
		}
		if x.Kind != "http" && x.Kind != "tls" && x.Kind != "ssh" {
			return fmt.Errorf("probe %q kind invalid", x.ID)
		}
		if x.Kind == "http" && len(x.HTTPSteps) == 0 {
			return fmt.Errorf("probe %q has no http_steps", x.ID)
		}
		for _, st := range x.HTTPSteps {
			switch st.DialMode {
			case "", "domain", "ipv4_literal", "ipv6_literal":
			default:
				return fmt.Errorf("probe %q step %q invalid dial_mode %q", x.ID, st.Name, st.DialMode)
			}
		}
		if x.Kind == "tls" && x.TLSStep == nil {
			return fmt.Errorf("probe %q has no tls_step", x.ID)
		}
		if x.Kind == "ssh" && (x.SSHStep == nil || strings.TrimSpace(x.SSHStep.Host) == "" || x.SSHStep.Port < 1 || x.SSHStep.Port > 65535) {
			return fmt.Errorf("probe %q has invalid ssh_step", x.ID)
		}
	}
	return nil
}

func isRetiredBuiltinProbeOverride(x policy.ServiceProbe) bool {
	return x.ID == "ai-gemini" && strings.Contains(strings.ToLower(x.URL), "generativelanguage.googleapis.com/v1beta/models")
}

func MergePackage(base ProbePackage, overrides []policy.ServiceProbe) ProbePackage {
	out := ProbePackage{Schema: base.Schema, Version: base.Version, Probes: append([]ProbeSpec(nil), base.Probes...)}
	byID := map[string]int{}
	for i, x := range out.Probes {
		byID[x.ID] = i
	}
	for _, x := range overrides {
		if idx, ok := byID[x.ID]; ok && (x.Kind == "builtin" || x.Kind == "disney_region" || x.Kind == "netflix_region" || isRetiredBuiltinProbeOverride(x) || (x.URL == "" && x.Host == "")) {
			spec := &out.Probes[idx]
			if x.Enabled != nil {
				spec.Enabled = x.Enabled
			}
			if x.Mode != "" {
				spec.Mode = x.Mode
			}
			if x.TimeoutMS > 0 {
				spec.TimeoutMS = x.TimeoutMS
			}
			if x.Label != "" {
				spec.Label = x.Label
			}
			continue
		}
		if x.Kind == "builtin" {
			continue
		}
		q := ProbeSpec{ID: x.ID, Label: x.Label, Service: x.Service, Enabled: x.Enabled, Mode: x.Mode, Kind: x.Kind, TimeoutMS: x.TimeoutMS}
		if x.URL != "" {
			q.Kind = "http"
			rules := []MatchRule{{
				Verdict:         Passed,
				Reason:          "expected",
				StopOnMatch:     true,
				StatusIn:        statusList(x.ExpectedStatus),
				BodyContains:    x.ExpectedBodyContains,
				BodyNotContains: x.RejectBodyContains,
			}}
			if x.RejectBodyContains != "" {
				rules = append([]MatchRule{{Verdict: Denied, Reason: "rejected", StopOnMatch: true, BodyContains: x.RejectBodyContains}}, rules...)
			}
			q.HTTPSteps = []HTTPStep{{
				Name:      x.ID,
				Method:    nonEmpty(x.Method, "GET"),
				URL:       x.URL,
				StepRules: rules,
			}}
		}
		if x.Kind == "tls" {
			q.TLSStep = &TLSStep{Host: x.Host, Port: x.Port, SNI: x.SNI, VerifyCert: x.VerifyCert == nil || *x.VerifyCert}
		}
		if x.Kind == "ssh" {
			port := x.Port
			if port <= 0 {
				port = 22
			}
			q.SSHStep = &SSHStep{Host: x.Host, Port: port}
		}
		if i, ok := byID[q.ID]; ok {
			out.Probes[i] = q
		} else {
			byID[q.ID] = len(out.Probes)
			out.Probes = append(out.Probes, q)
		}
	}
	return out
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func statusList(v any) []int {
	switch x := v.(type) {
	case int:
		return []int{x}
	case float64:
		return []int{int(x)}
	case []any:
		o := []int{}
		for _, i := range x {
			o = append(o, toInt(i))
		}
		return o
	}
	return nil
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case json.Number:
		i, _ := x.Int64()
		return int(i)
	}
	return 0
}

type ProbeExecutor struct {
	Client   *http.Client
	Timeout  time.Duration
	ProxyURL string
	// TLSInsecure skips cert verification only when a probe explicitly sets verify_cert=false,
	// or when an isolated test injects custom RootCAs via Client.Transport.
	RootCAs   interface{ Subjects() [][]byte }
	ResolveIP func(ctx context.Context, host, family string) (string, error)
}

func (e ProbeExecutor) Run(ctx context.Context, p ProbeSpec) (QualificationResult, error) {
	start := time.Now()
	timeout := e.Timeout
	if timeout <= 0 && p.TimeoutMS > 0 {
		timeout = time.Duration(p.TimeoutMS) * time.Millisecond
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	e.Timeout = timeout
	if p.Kind == "tls" {
		return e.runTLS(ctx, p, start)
	}
	if p.Kind == "ssh" {
		return e.runSSH(ctx, p, start)
	}
	return e.runHTTP(ctx, p, start)
}

const (
	maxPooledProxyTransports = 128
	literalIPCacheTTL        = 15 * time.Minute
	maxLiteralIPCacheEntries = 256
	literalResolveTimeout    = 3 * time.Second
)

type cachedLiteralIP struct {
	ip        string
	expiresAt time.Time
}

var (
	proxyTransportsMu sync.Mutex
	proxyTransports   = map[string]*http.Transport{}

	literalIPCacheMu sync.Mutex
	literalIPCache   = map[string]cachedLiteralIP{}
)

func isValidPublicLiteralIP(ip net.IP, family string) bool {
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	switch family {
	case "ipv4":
		if v4 == nil {
			return false
		}
		// Reject RFC 2544 benchmark / Mihomo fake-IP space 198.18.0.0/15.
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return false
		}
	case "ipv6":
		if v4 != nil {
			return false
		}
	default:
		return false
	}
	if ip.IsUnspecified() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() {
		return false
	}
	return true
}

func getCachedLiteralIP(key string, now time.Time) (string, bool) {
	literalIPCacheMu.Lock()
	defer literalIPCacheMu.Unlock()
	ent, ok := literalIPCache[key]
	if !ok {
		return "", false
	}
	if !ent.expiresAt.After(now) {
		delete(literalIPCache, key)
		return "", false
	}
	return ent.ip, true
}

func putCachedLiteralIP(key, ip string, now time.Time) {
	literalIPCacheMu.Lock()
	defer literalIPCacheMu.Unlock()
	if len(literalIPCache) >= maxLiteralIPCacheEntries {
		for k, ent := range literalIPCache {
			if !ent.expiresAt.After(now) {
				delete(literalIPCache, k)
			}
		}
	}
	if len(literalIPCache) >= maxLiteralIPCacheEntries {
		for k := range literalIPCache {
			delete(literalIPCache, k)
			break
		}
	}
	literalIPCache[key] = cachedLiteralIP{
		ip:        ip,
		expiresAt: now.Add(literalIPCacheTTL),
	}
}

func (e ProbeExecutor) queryDoHJSON(ctx context.Context, client http.Client, endpoint, host, family string) (string, error) {
	qType := "A"
	wantType := 1
	if family == "ipv6" {
		qType = "AAAA"
		wantType = 28
	}
	u := fmt.Sprintf("%s?name=%s&type=%s", endpoint, url.QueryEscape(host), qType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("doh status %d", resp.StatusCode)
	}
	var payload struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Status != 0 {
		return "", fmt.Errorf("doh rcode %d", payload.Status)
	}
	for _, ans := range payload.Answer {
		if ans.Type != wantType {
			continue
		}
		parsed := net.ParseIP(strings.TrimSpace(ans.Data))
		if isValidPublicLiteralIP(parsed, family) {
			return parsed.String(), nil
		}
	}
	return "", fmt.Errorf("no valid public %s record for %s", family, host)
}

func (e ProbeExecutor) resolveStepIP(ctx context.Context, host, family string) (string, error) {
	if e.ResolveIP != nil {
		return e.ResolveIP(ctx, host, family)
	}
	if parsed := net.ParseIP(host); parsed != nil {
		isV4 := parsed.To4() != nil
		if (family == "ipv4" && isV4) || (family == "ipv6" && !isV4) {
			return host, nil
		}
		return "", fmt.Errorf("host %q does not match %s", host, family)
	}
	now := time.Now()
	cacheKey := host + "|" + family
	if cached, ok := getCachedLiteralIP(cacheKey, now); ok {
		return cached, nil
	}
	timeout := literalResolveTimeout
	if e.Timeout > 0 && e.Timeout < timeout {
		timeout = e.Timeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := e.buildHTTPClient(false)
	endpoints := []string{
		"https://1.1.1.1/dns-query",
		"https://8.8.8.8/resolve",
	}
	var lastErr error
	for _, ep := range endpoints {
		ipStr, err := e.queryDoHJSON(rctx, client, ep, host, family)
		if err == nil && ipStr != "" {
			putCachedLiteralIP(cacheKey, ipStr, now)
			return ipStr, nil
		}
		lastErr = err
	}
	if e.ProxyURL == "" {
		netName := "ip4"
		if family == "ipv6" {
			netName = "ip6"
		}
		if ips, err := net.DefaultResolver.LookupIP(rctx, netName, host); err == nil {
			for _, ip := range ips {
				if isValidPublicLiteralIP(ip, family) {
					ipStr := ip.String()
					putCachedLiteralIP(cacheKey, ipStr, now)
					return ipStr, nil
				}
			}
		} else if lastErr == nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("failed to resolve %s literal IP for %s", family, host)
	}
	return "", lastErr
}

func (e ProbeExecutor) buildLiteralHTTPClient(follow bool, resolvedIP, origHost, port string) (http.Client, func()) {
	var client http.Client
	if e.Client != nil {
		client = *e.Client
	}
	var tr *http.Transport
	if baseTr, ok := client.Transport.(*http.Transport); ok && baseTr != nil {
		tr = baseTr.Clone()
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	tr.ForceAttemptHTTP2 = true
	tr.TLSHandshakeTimeout = 10 * time.Second
	if tr.TLSClientConfig != nil {
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	} else {
		tr.TLSClientConfig = &tls.Config{}
	}
	tr.TLSClientConfig.ServerName = origHost
	targetAddr := net.JoinHostPort(resolvedIP, port)
	tr.DialContext = func(dctx context.Context, _, _ string) (net.Conn, error) {
		return e.dialProxyOrDirect(dctx, targetAddr)
	}
	client.Transport = tr
	if follow {
		client.CheckRedirect = nil
	} else {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client, tr.CloseIdleConnections
}

func sharedProxyTransport(rawProxyURL string, pu *url.URL) *http.Transport {
	proxyTransportsMu.Lock()
	defer proxyTransportsMu.Unlock()
	if tr, ok := proxyTransports[rawProxyURL]; ok {
		return tr
	}
	if len(proxyTransports) >= maxPooledProxyTransports {
		for k, old := range proxyTransports {
			old.CloseIdleConnections()
			delete(proxyTransports, k)
			break
		}
	}
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = http.ProxyURL(pu)
	base.DisableKeepAlives = true
	base.TLSHandshakeTimeout = 10 * time.Second
	proxyTransports[rawProxyURL] = base
	return base
}

func (e ProbeExecutor) buildHTTPClient(follow bool) http.Client {
	var client http.Client
	if e.Client != nil {
		client = *e.Client
	}
	if e.ProxyURL != "" {
		if pu, err := url.Parse(e.ProxyURL); err == nil {
			if tr, ok := client.Transport.(*http.Transport); ok && tr != nil {
				base := tr.Clone()
				base.Proxy = http.ProxyURL(pu)
				base.DisableKeepAlives = true
				client.Transport = base
			} else {
				client.Transport = sharedProxyTransport(e.ProxyURL, pu)
			}
		}
	}
	if follow {
		client.CheckRedirect = nil
	} else {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client
}

type stepAttemptResult struct {
	result       QualificationResult
	matched      bool
	stopped      bool
	transportErr bool
	vars         map[string]string
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func stepRequiresPass(step HTTPStep) bool {
	for _, rule := range step.StepRules {
		if rule.Verdict == Passed {
			return true
		}
	}
	return false
}

func (e ProbeExecutor) runHTTPStepOnce(ctx context.Context, step HTTPStep, baseVars map[string]string, start time.Time) stepAttemptResult {
	vars := cloneStringMap(baseVars)
	u := expand(step.URL, vars)
	reqCtx, cancel := context.WithTimeout(ctx, e.Timeout)
	req, err := http.NewRequestWithContext(reqCtx, nonEmpty(step.Method, "GET"), u, strings.NewReader(expand(step.Body, vars)))
	if err != nil {
		cancel()
		return stepAttemptResult{
			result:  QualificationResult{State: Unknown, Eligibility: "unknown", Reason: err.Error(), DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()},
			matched: true,
			stopped: true,
			vars:    vars,
		}
	}
	for k, v := range step.Headers {
		req.Header.Set(k, expand(v, vars))
	}

	var client http.Client
	var cleanup func()
	switch step.DialMode {
	case "ipv4_literal", "ipv6_literal":
		family := "ipv4"
		if step.DialMode == "ipv6_literal" {
			family = "ipv6"
		}
		origHost := req.URL.Hostname()
		port := req.URL.Port()
		if port == "" {
			if strings.EqualFold(req.URL.Scheme, "http") {
				port = "80"
			} else {
				port = "443"
			}
		}
		resolvedIP, rerr := e.resolveStepIP(reqCtx, origHost, family)
		if rerr != nil {
			cancel()
			return stepAttemptResult{
				result:       QualificationResult{State: Unknown, Eligibility: "unknown", Reason: rerr.Error(), DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()},
				matched:      true,
				stopped:      true,
				transportErr: true,
				vars:         vars,
			}
		}
		if req.Host == "" {
			req.Host = req.URL.Host
		}
		client, cleanup = e.buildLiteralHTTPClient(step.FollowRedirects, resolvedIP, origHost, port)
	default:
		client = e.buildHTTPClient(step.FollowRedirects)
	}
	if cleanup != nil {
		defer cleanup()
	}

	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return stepAttemptResult{
			result:       QualificationResult{State: Unknown, Eligibility: "unknown", Reason: err.Error(), DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()},
			matched:      true,
			stopped:      true,
			transportErr: true,
			vars:         vars,
		}
	}
	max := step.MaxBytes
	if max <= 0 {
		max = 2 << 20
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, int64(max)))
	resp.Body.Close()
	cancel()
	text := string(body)

	// Evaluate explicit deny short-circuit rules (e.g. 3xx geo redirect) before required extractions.
	for _, rule := range step.StepRules {
		if rule.Verdict == Denied && rule.StopOnMatch && matches(rule, resp, text, vars) {
			return stepAttemptResult{
				result: QualificationResult{
					State:       rule.Verdict,
					Eligibility: eligibilityFor(rule.Verdict),
					StatusCode:  resp.StatusCode,
					Reason:      rule.Reason,
					Country:     vars[rule.RegionVar],
					At:          time.Now(),
					DelayMS:     int(time.Since(start).Milliseconds()),
				},
				matched: true,
				stopped: true,
				vars:    vars,
			}
		}
	}

	if err := extractVars(step.Extract, resp, text, vars); err != nil {
		return stepAttemptResult{
			result:  QualificationResult{State: Unknown, Eligibility: "unknown", StatusCode: resp.StatusCode, Reason: err.Error(), DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()},
			matched: true,
			stopped: true,
			vars:    vars,
		}
	}

	var last QualificationResult
	matched := false
	for _, rule := range step.StepRules {
		if matches(rule, resp, text, vars) {
			res := QualificationResult{
				State:       rule.Verdict,
				Eligibility: eligibilityFor(rule.Verdict),
				StatusCode:  resp.StatusCode,
				Reason:      rule.Reason,
				Country:     vars[rule.RegionVar],
				At:          time.Now(),
				DelayMS:     int(time.Since(start).Milliseconds()),
			}
			if rule.StopOnMatch {
				return stepAttemptResult{result: res, matched: true, stopped: true, vars: vars}
			}
			last = res
			matched = true
		}
	}
	return stepAttemptResult{result: last, matched: matched, stopped: false, vars: vars}
}

func (e ProbeExecutor) runHTTP(ctx context.Context, p ProbeSpec, start time.Time) (QualificationResult, error) {
	vars := map[string]string{}
	defaultVerdict := p.VerdictRules.DefaultVerdict
	if defaultVerdict == "" {
		defaultVerdict = Unknown
	}
	defaultReason := nonEmpty(p.VerdictRules.DefaultReason, "probe_inconclusive")
	last := QualificationResult{State: defaultVerdict, Reason: defaultReason, Eligibility: eligibilityFor(defaultVerdict)}

	for _, step := range p.HTTPSteps {
		samples := step.Samples
		if samples > maxHTTPStepSamples {
			samples = maxHTTPStepSamples
		}
		if samples <= 1 {
			attempt := e.runHTTPStepOnce(ctx, step, vars, start)
			if attempt.transportErr && step.IgnoreTransportError {
				continue
			}
			for k, v := range attempt.vars {
				vars[k] = v
			}
			if attempt.stopped {
				return attempt.result, nil
			}
			if attempt.matched {
				last = attempt.result
				continue
			}
			if stepRequiresPass(step) {
				return QualificationResult{
					State:       defaultVerdict,
					Eligibility: eligibilityFor(defaultVerdict),
					Reason:      defaultReason,
					DelayMS:     int(time.Since(start).Milliseconds()),
					At:          time.Now(),
				}, nil
			}
			continue
		}

		sampleCtx, cancelSamples := context.WithCancel(ctx)
		attempts := make([]stepAttemptResult, samples)
		var wg sync.WaitGroup
		for i := 0; i < samples; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res := e.runHTTPStepOnce(sampleCtx, step, vars, start)
				attempts[idx] = res
				if res.matched && res.result.State == Denied {
					cancelSamples()
				}
			}(i)
		}
		wg.Wait()
		cancelSamples()

		passedCount := 0
		transportErrCount := 0
		var firstPassed *stepAttemptResult
		var firstUnknown *stepAttemptResult
		for i := range attempts {
			a := &attempts[i]
			if a.transportErr {
				transportErrCount++
			}
			if !a.matched {
				continue
			}
			if a.result.State == Denied {
				return a.result, nil
			}
			if a.result.State == Passed {
				passedCount++
				if firstPassed == nil {
					firstPassed = a
				}
			} else if firstUnknown == nil {
				firstUnknown = a
			}
		}

		quorum := (samples + 1) / 2
		if passedCount >= quorum && firstPassed != nil {
			for k, v := range firstPassed.vars {
				vars[k] = v
			}
			if firstPassed.stopped {
				return firstPassed.result, nil
			}
			last = firstPassed.result
			continue
		}
		if step.IgnoreTransportError && transportErrCount == samples {
			continue
		}
		if firstUnknown != nil {
			return firstUnknown.result, nil
		}
		if stepRequiresPass(step) {
			return QualificationResult{
				State:       defaultVerdict,
				Eligibility: eligibilityFor(defaultVerdict),
				Reason:      defaultReason,
				DelayMS:     int(time.Since(start).Milliseconds()),
				At:          time.Now(),
			}, nil
		}
	}

	last.DelayMS = int(time.Since(start).Milliseconds())
	last.At = time.Now()
	return last, nil
}

func (e ProbeExecutor) runTLS(ctx context.Context, p ProbeSpec, start time.Time) (QualificationResult, error) {
	step := p.TLSStep
	if step == nil {
		return QualificationResult{State: Unknown, Eligibility: "unknown", Reason: "missing tls_step"}, nil
	}
	host := step.Host
	if step.Port > 0 {
		host = net.JoinHostPort(step.Host, fmt.Sprint(step.Port))
	}
	samples := step.Samples
	if samples < 1 {
		samples = 1
	}
	if samples > 5 {
		samples = 5
	}
	cfg := &tls.Config{ServerName: nonEmpty(step.SNI, step.Host), InsecureSkipVerify: !step.VerifyCert}
	if e.Client != nil {
		if tr, ok := e.Client.Transport.(*http.Transport); ok && tr != nil && tr.TLSClientConfig != nil {
			if tr.TLSClientConfig.RootCAs != nil {
				cfg.RootCAs = tr.TLSClientConfig.RootCAs
			}
		}
	}
	for i := 0; i < samples; i++ {
		conn, err := e.dialProxyOrDirect(ctx, host)
		if err != nil {
			if strings.Contains(err.Error(), "proxy CONNECT failed:") && (strings.Contains(err.Error(), " 403 ") || strings.HasSuffix(err.Error(), " 403")) {
				return QualificationResult{
					State:       Denied,
					Eligibility: "restricted",
					Reason:      "tls_port_blocked",
					DelayMS:     int(time.Since(start).Milliseconds()),
					At:          time.Now(),
				}, nil
			}
			reason := err.Error()
			if i > 0 {
				reason = fmt.Sprintf("sample_%d: %s", i+1, reason)
			}
			return QualificationResult{State: Unknown, Eligibility: "unknown", Reason: reason, DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()}, nil
		}
		deadline := time.Now().Add(e.Timeout)
		if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
		_ = conn.SetDeadline(deadline)
		hsCtx, cancel := context.WithTimeout(ctx, e.Timeout)
		tc := tls.Client(conn, cfg)
		hsErr := tc.HandshakeContext(hsCtx)
		cancel()
		_ = conn.SetDeadline(time.Time{})
		_ = conn.Close()
		if hsErr != nil {
			reason := hsErr.Error()
			if i > 0 {
				reason = fmt.Sprintf("sample_%d: %s", i+1, reason)
			}
			return QualificationResult{State: Unknown, Eligibility: "unknown", Reason: reason, DelayMS: int(time.Since(start).Milliseconds()), At: time.Now()}, nil
		}
	}
	ok := true
	return QualificationResult{
		State:       Passed,
		Eligibility: "supported",
		TLSVerified: &ok,
		Reason:      nonEmpty(p.VerdictRules.DefaultReason, "tls_verified"),
		DelayMS:     int(time.Since(start).Milliseconds()),
		At:          time.Now(),
	}, nil
}

func (e ProbeExecutor) runSSH(ctx context.Context, p ProbeSpec, start time.Time) (QualificationResult, error) {
	step := p.SSHStep
	if step == nil || strings.TrimSpace(step.Host) == "" {
		return QualificationResult{State: Unknown, Eligibility: "unknown", Reason: "missing ssh_step"}, nil
	}
	port := step.Port
	if port <= 0 {
		port = 22
	}
	target := net.JoinHostPort(step.Host, fmt.Sprint(port))
	conn, err := e.dialProxyOrDirect(ctx, target)
	if err != nil {
		if strings.Contains(err.Error(), "proxy CONNECT failed:") && (strings.Contains(err.Error(), " 403 ") || strings.HasSuffix(err.Error(), " 403")) {
			return QualificationResult{
				State:       Denied,
				Eligibility: "restricted",
				Reason:      "ssh_port_blocked",
				DelayMS:     int(time.Since(start).Milliseconds()),
				At:          time.Now(),
			}, nil
		}
		return QualificationResult{
			State:       Unknown,
			Eligibility: "unknown",
			Reason:      err.Error(),
			DelayMS:     int(time.Since(start).Milliseconds()),
			At:          time.Now(),
		}, nil
	}
	defer conn.Close()
	deadline := time.Now().Add(e.Timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	// Send client identification first so first-packet proxies initiate upstream dial immediately.
	if _, err := io.WriteString(conn, "SSH-2.0-NetFleetProbe\r\n"); err != nil {
		return QualificationResult{
			State:       Unknown,
			Eligibility: "unknown",
			Reason:      err.Error(),
			DelayMS:     int(time.Since(start).Milliseconds()),
			At:          time.Now(),
		}, nil
	}
	reader := bufio.NewReader(io.LimitReader(conn, 4096))
	sawData := false
	var readErr error
	for i := 0; i < 16; i++ {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed != "" {
			sawData = true
		}
		if strings.HasPrefix(trimmed, "SSH-2.0-") || strings.HasPrefix(trimmed, "SSH-1.99-") {
			return QualificationResult{
				State:       Passed,
				Eligibility: "supported",
				Reason:      nonEmpty(p.VerdictRules.DefaultReason, "ssh_banner_verified"),
				DelayMS:     int(time.Since(start).Milliseconds()),
				At:          time.Now(),
			}, nil
		}
		if err != nil {
			readErr = err
			break
		}
	}
	if sawData {
		return QualificationResult{
			State:       Denied,
			Eligibility: "restricted",
			Reason:      "ssh_banner_invalid",
			DelayMS:     int(time.Since(start).Milliseconds()),
			At:          time.Now(),
		}, nil
	}
	reason := "ssh_banner_eof"
	if readErr != nil {
		reason = readErr.Error()
	}
	return QualificationResult{
		State:       Unknown,
		Eligibility: "unknown",
		Reason:      reason,
		DelayMS:     int(time.Since(start).Milliseconds()),
		At:          time.Now(),
	}, nil
}

func (e ProbeExecutor) dialProxyOrDirect(ctx context.Context, targetHostPort string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, e.Timeout)
	defer cancel()
	d := net.Dialer{Timeout: e.Timeout}
	if e.ProxyURL == "" {
		return d.DialContext(dialCtx, "tcp", targetHostPort)
	}
	pu, err := url.Parse(e.ProxyURL)
	if err != nil {
		return nil, err
	}
	conn, err := d.DialContext(dialCtx, "tcp", pu.Host)
	if err != nil {
		return nil, err
	}
	var authHeader string
	if pu.User != nil {
		pass, _ := pu.User.Password()
		cred := pu.User.Username() + ":" + pass
		authHeader = "Proxy-Authorization: Basic " + encodeBase64(cred) + "\r\n"
	}
	connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", targetHostPort, targetHostPort, authHeader)
	if dl, ok := dialCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := io.WriteString(conn, connectReq); err != nil {
		conn.Close()
		return nil, err
	}
	buf := make([]byte, 0, 512)
	one := make([]byte, 1)
	for len(buf) < 4096 {
		n, err := conn.Read(one)
		if n > 0 {
			buf = append(buf, one[0])
			if len(buf) >= 4 && string(buf[len(buf)-4:]) == "\r\n\r\n" {
				break
			}
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
	}
	if len(buf) < 4 || string(buf[len(buf)-4:]) != "\r\n\r\n" {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT response too large or incomplete")
	}
	_ = conn.SetDeadline(time.Time{})
	firstLine := strings.SplitN(string(buf), "\r\n", 2)[0]
	if !strings.Contains(firstLine, " 200 ") {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT failed: %s", firstLine)
	}
	return conn, nil
}

func encodeBase64(s string) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	b := []byte(s)
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		v := uint32(b[i]) << 16
		if i+1 < len(b) {
			v |= uint32(b[i+1]) << 8
		}
		if i+2 < len(b) {
			v |= uint32(b[i+2])
		}
		out.WriteByte(table[(v>>18)&0x3F])
		out.WriteByte(table[(v>>12)&0x3F])
		if i+1 < len(b) {
			out.WriteByte(table[(v>>6)&0x3F])
		} else {
			out.WriteByte('=')
		}
		if i+2 < len(b) {
			out.WriteByte(table[v&0x3F])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

func eligibilityFor(v Verdict) string {
	switch v {
	case Passed:
		return "supported"
	case Denied:
		return "restricted"
	default:
		return "unknown"
	}
}

func expand(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
	}
	return s
}

func extractVars(xs []Extraction, resp *http.Response, body string, vars map[string]string) error {
	for _, x := range xs {
		var source string
		switch x.From {
		case "body":
			source = body
		case "final_url":
			if resp.Request != nil && resp.Request.URL != nil {
				source = resp.Request.URL.String()
			}
		case "redirect_url":
			source = resp.Header.Get("Location")
		case "header":
			source = resp.Header.Get(x.HeaderName)
		}
		var value string
		switch x.Kind {
		case "regex":
			r, err := regexp2.Compile(x.Pattern, regexp2.None)
			if err != nil {
				return err
			}
			m, err := r.FindStringMatch(source)
			if err != nil {
				return err
			}
			if m != nil {
				g := x.Group
				if g < 0 || g >= m.GroupCount() {
					g = 0
				}
				value = m.GroupByNumber(g).String()
			}
		case "json_path", "html_script_json_path":
			raw, ok := jsonPathValue(source, x.JSONPath, x.ScriptID)
			if ok && raw != nil {
				value = fmt.Sprint(raw)
				if x.Pattern != "" {
					r, err := regexp2.Compile(x.Pattern, regexp2.None)
					if err != nil {
						return err
					}
					if m, _ := r.FindStringMatch(value); m == nil {
						value = ""
					}
				}
			}
		default:
			return fmt.Errorf("unsupported extraction kind %q", x.Kind)
		}
		if value == "" && x.Required {
			return fmt.Errorf("required variable %q missing", x.Var)
		}
		if x.Uppercase {
			value = strings.ToUpper(value)
		}
		if value != "" {
			vars[x.Var] = value
		}
	}
	return nil
}

func jsonPathValue(body, path, scriptID string) (any, bool) {
	if scriptID != "" {
		re := regexp.MustCompile(`(?s)<script[^>]*id=["']` + regexp.QuoteMeta(scriptID) + `["'][^>]*>(.*?)</script>`)
		m := re.FindStringSubmatch(body)
		if len(m) <= 1 {
			return nil, false
		}
		body = m[1]
	}
	var x any
	if err := json.Unmarshal([]byte(body), &x); err != nil {
		return nil, false
	}
	for _, p := range strings.Split(strings.TrimPrefix(path, "$."), ".") {
		if p == "" {
			continue
		}
		m, ok := x.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[p]
		if !exists {
			return nil, false
		}
		x = val
	}
	return x, true
}

func matches(r MatchRule, resp *http.Response, body string, vars map[string]string) bool {
	if len(r.StatusIn) > 0 && !containsInt(r.StatusIn, resp.StatusCode) {
		return false
	}
	if r.RedirectURLRegex != "" {
		target := resp.Header.Get("Location")
		if target == "" && resp.Request != nil && resp.Request.URL != nil {
			target = resp.Request.URL.String()
		}
		ok, _ := regexp.MatchString(r.RedirectURLRegex, target)
		if !ok {
			return false
		}
	}
	if r.BodyContains != "" && !strings.Contains(body, r.BodyContains) {
		return false
	}
	if r.BodyNotContains != "" && strings.Contains(body, r.BodyNotContains) {
		return false
	}
	if r.BodyRegex != "" {
		ok, _ := regexp.MatchString(r.BodyRegex, body)
		if !ok {
			return false
		}
	}
	for path, expected := range r.JSONPathEquals {
		actual, ok := jsonPathValue(body, path, "")
		if !ok || !jsonValueEquals(actual, expected) {
			return false
		}
	}
	if r.JSONArrayAnyMatch != nil {
		arrVal, ok := jsonPathValue(body, r.JSONArrayAnyMatch.Path, "")
		arr, isSlice := arrVal.([]any)
		if !ok || !isSlice || !arrayContainsAny(arr, r.JSONArrayAnyMatch.ContainsAny) {
			return false
		}
	}
	if r.RequireVar != "" && vars[r.RequireVar] == "" {
		return false
	}
	if r.RegionVar != "" && vars[r.RegionVar] == "" {
		return false
	}
	return true
}

func jsonValueEquals(actual, expected any) bool {
	if reflect.DeepEqual(actual, expected) {
		return true
	}
	af, aok := toFloat(actual)
	ef, eok := toFloat(expected)
	if aok && eok {
		return af == ef
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func arrayContainsAny(arr []any, needles []string) bool {
	if len(needles) == 0 {
		return false
	}
	for _, item := range arr {
		b, err := json.Marshal(item)
		if err != nil {
			continue
		}
		low := strings.ToLower(string(b))
		for _, needle := range needles {
			if strings.Contains(low, strings.ToLower(needle)) {
				return true
			}
		}
	}
	return false
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

type SlotController interface {
	SetSlot(context.Context, int, string, string) error
}

type SlotPool struct {
	slots      chan int
	controller SlotController
	names      []string
	proxyURLs  []string
}

func NewSlotPool(count int, controller SlotController, proxyURLs ...string) *SlotPool {
	if count < 1 {
		count = 2
	}
	if count > 4 {
		count = 4
	}
	ch := make(chan int, count)
	names := make([]string, count)
	for i := 0; i < count; i++ {
		ch <- i
		names[i] = fmt.Sprintf("NETFLEET-PROBE-SLOT-%d", i)
	}
	return &SlotPool{slots: ch, controller: controller, names: names, proxyURLs: proxyURLs}
}

func (p *SlotPool) RunBatch(ctx context.Context, node Node, probes []ProbeSpec, exec ProbeExecutor) (map[string]QualificationResult, error) {
	select {
	case slot := <-p.slots:
		defer func() { p.slots <- slot }()
		if p.controller != nil {
			if err := p.controller.SetSlot(ctx, slot, node.ProviderID, node.Name); err != nil {
				return nil, err
			}
		}
		slotExec := exec
		if slot < len(p.proxyURLs) && p.proxyURLs[slot] != "" {
			slotExec.ProxyURL = p.proxyURLs[slot]
		}
		out := map[string]QualificationResult{}
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, probe := range probes {
			if probe.Enabled != nil && !(*probe.Enabled) {
				continue
			}
			probe := probe
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, _ := slotExec.Run(ctx, probe)
				mu.Lock()
				out[probe.ID] = r
				mu.Unlock()
			}()
		}
		wg.Wait()
		return out, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
