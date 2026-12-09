package reconciler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func truncateProbeCandidates(ordered []Candidate, currentLeaf string, limit int) []Candidate {
	if limit <= 0 || len(ordered) <= limit {
		return ordered
	}
	head := append([]Candidate(nil), ordered[:limit]...)
	hasCurrent := false
	if currentLeaf != "" {
		for _, c := range head {
			if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf {
				hasCurrent = true
				break
			}
		}
		if !hasCurrent {
			for _, c := range ordered[limit:] {
				if compiler.NodeName(c.ProviderID, c.NodeName) == currentLeaf {
					head[limit-1] = c
					break
				}
			}
		}
	}

	// Ensure every provider present in ordered gets at least one slot in head
	// without evicting index 0 or currentLeaf, preventing faster multi-region
	// providers from starving slower providers (e.g. Gmail SMTP on a reserve/buyout provider).
	counts := make(map[string]int, len(head))
	for _, c := range head {
		counts[c.ProviderID]++
	}
	for _, c := range ordered[limit:] {
		if counts[c.ProviderID] > 0 {
			continue
		}
		for i := limit - 1; i >= 1; i-- {
			if currentLeaf != "" && compiler.NodeName(head[i].ProviderID, head[i].NodeName) == currentLeaf {
				continue
			}
			if counts[head[i].ProviderID] >= 2 {
				counts[head[i].ProviderID]--
				head[i] = c
				counts[c.ProviderID] = 1
				break
			}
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
	providerCount := make(map[string]int)
	out := make([]Candidate, 0, len(tier))
	for {
		progressed := false
		for _, rq := range regionOrder {
			bestIdx := -1
			bestCount := 0
			for checked := 0; checked < len(rq.providers); checked++ {
				idx := (rq.nextProv + checked) % len(rq.providers)
				pq := rq.providers[idx]
				if len(pq.items) == 0 {
					continue
				}
				cnt := providerCount[pq.provider]
				if bestIdx < 0 || cnt < bestCount {
					bestIdx = idx
					bestCount = cnt
				}
			}
			if bestIdx >= 0 {
				pq := rq.providers[bestIdx]
				chosen := pq.items[0]
				out = append(out, chosen)
				pq.items = pq.items[1:]
				providerCount[chosen.ProviderID]++
				rq.nextProv = (bestIdx + 1) % len(rq.providers)
				progressed = true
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
