package reconciler

import (
	"context"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"net/http"
	"sync"
	"time"
)

type RoundOptions struct {
	Policy                       policy.PolicyDocumentV3
	Manifest                     compiler.Manifest
	Probes                       prober.ProbePackage
	Health                       *prober.HealthTable
	SlotPool                     *prober.SlotPool
	Executor                     prober.ProbeExecutor
	Debounce                     prober.DebouncePolicy
	LatencyURL                   string
	ManualRegion                 string
	TargetEgressID               string
	Layer1Client                 *http.Client
	QuotaByProv                  map[string]string
	RemainingBytesByProv         map[string]int64
	MaxDelayWait                 time.Duration
	MaxQualificationCacheEntries int
	BandwidthProbeURL            string
	BandwidthProbeBytes          int
	BandwidthProbeTimeout        time.Duration
	BandwidthObserver            func(providerID, regionID, nodeUID string, bps int64, now time.Time)
	Now                          func() time.Time
	Abort                        func() bool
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
