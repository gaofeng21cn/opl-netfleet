package api

import (
	"context"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"sort"
	"strings"
	"sync"
	"time"
)

// ExecuteProbes runs live probes against the merged default + policy service probes.
func (s *Server) ExecuteProbes(ctx context.Context, service string, probeIDs []string) map[string]any {
	s.mu.RLock()
	pkg := s.probes
	p := s.current
	s.mu.RUnlock()
	if pkg == nil {
		return map[string]any{
			"sampled_at": time.Now().Unix(), "required_ok": true, "degraded": false,
			"count": 0, "required_count": 0, "passed_count": 0,
			"failed_required_ids": []string{}, "results": []any{},
		}
	}
	merged := prober.MergePackage(*pkg, p.ServiceProbes)
	wantID := map[string]bool{}
	for _, id := range probeIDs {
		wantID[id] = true
	}
	selected := make([]prober.ProbeSpec, 0, len(merged.Probes))
	for _, sp := range merged.Probes {
		if sp.Enabled != nil && !*sp.Enabled {
			continue
		}
		if len(wantID) > 0 && !wantID[sp.ID] {
			continue
		}
		if service != "" && sp.Service != service {
			continue
		}
		selected = append(selected, sp)
	}
	exec := prober.ProbeExecutor{}
	results := make([]map[string]any, len(selected))
	reqCount, passedCount := 0, 0
	failedRequired := []string{}

	const workers = 4
	jobs := make(chan int, len(selected))
	for idx := range selected {
		jobs <- idx
	}
	close(jobs)

	var wg sync.WaitGroup
	nWorkers := workers
	if len(selected) < nWorkers {
		nWorkers = len(selected)
	}
	if nWorkers < 1 {
		nWorkers = 1
	}
	for w := 0; w < nWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				sp := selected[idx]
				res, _ := exec.Run(ctx, sp)
				if res.State == prober.Unknown && isTransientProbeFailure(res.Reason) {
					timer := time.NewTimer(300 * time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
					case <-timer.C:
						if retryRes, _ := exec.Run(ctx, sp); retryRes.State != "" {
							res = retryRes
						}
					}
				}
				var delayPtr any
				if res.DelayMS > 0 {
					delayPtr = res.DelayMS
				}
				results[idx] = map[string]any{
					"id":          sp.ID,
					"label":       sp.Label,
					"service":     sp.Service,
					"mode":        sp.Mode,
					"kind":        sp.Kind,
					"ok":          res.State == prober.Passed,
					"delay_ms":    delayPtr,
					"status_code": res.StatusCode,
					"eligibility": res.Eligibility,
					"country":     res.Country,
					"reason":      res.Reason,
				}
			}
		}()
	}
	wg.Wait()

	for idx, sp := range selected {
		if sp.Mode == "required" {
			reqCount++
			if results[idx]["ok"] == true {
				passedCount++
			} else {
				failedRequired = append(failedRequired, sp.ID)
			}
		}
	}
	return map[string]any{
		"sampled_at":          time.Now().Unix(),
		"required_ok":         len(failedRequired) == 0,
		"degraded":            len(failedRequired) > 0,
		"count":               len(results),
		"required_count":      reqCount,
		"passed_count":        passedCount,
		"failed_required_ids": failedRequired,
		"results":             results,
	}
}

func (s *Server) ConnectionsSnapshotData(ctx context.Context, filter map[string]string) (ConnectionsSnapshot, error) {
	conns := []reconciler.ConnectionInfo{}
	s.mu.RLock()
	mihomo := s.mihomo
	connFn := s.connectionsProvider
	s.mu.RUnlock()
	var live []reconciler.ConnectionInfo
	var err error
	if mihomo != nil {
		live, err = mihomo.GetConnections(ctx)
	} else if connFn != nil {
		live, err = connFn(ctx)
	}
	if err != nil {
		return ConnectionsSnapshot{}, err
	}
	for _, c := range live {
		if matchConnectionFilter(c, filter) {
			conns = append(conns, c)
			if len(conns) >= 50 {
				break
			}
		}
	}
	return ConnectionsSnapshot{
		Connections: conns,
		Count:       len(conns),
		Truncated:   len(conns) >= 50,
		ReadAt:      time.Now().Unix(),
		Filter:      filter,
	}, nil
}

func nonNilStringsCopy(xs []string) []string {
	if len(xs) == 0 {
		return []string{}
	}
	return append([]string(nil), xs...)
}

func isTransientProbeFailure(reason string) bool {
	lower := strings.ToLower(reason)
	return strings.Contains(lower, "eof") ||
		strings.Contains(lower, "reset") ||
		strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "refused") ||
		strings.Contains(lower, "tls")
}

func sortedEgressIDs(p policy.PolicyDocumentV3) []string {
	ids := policy.SortedIDs(p.Egresses)
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := p.Egresses[ids[i]], p.Egresses[ids[j]]
		if a.DisplayOrder != b.DisplayOrder {
			return a.DisplayOrder < b.DisplayOrder
		}
		return ids[i] < ids[j]
	})
	return ids
}

func sortedRegionIDs(p policy.PolicyDocumentV3) []string {
	ids := policy.SortedIDs(p.Regions)
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := p.Regions[ids[i]], p.Regions[ids[j]]
		if a.DisplayOrder != b.DisplayOrder {
			return a.DisplayOrder < b.DisplayOrder
		}
		return ids[i] < ids[j]
	})
	return ids
}

func providerRegionIDs(p policy.PolicyDocumentV3, pid string) []string {
	mappings := p.ProviderRegions[pid]
	out := make([]string, 0, len(mappings))
	seen := map[string]bool{}
	for _, m := range mappings {
		if m.Region != "" && !seen[m.Region] {
			seen[m.Region] = true
			out = append(out, m.Region)
		}
	}
	return out
}

func extractString(root map[string]any, section, key, fallback string) string {
	if m, ok := root[section].(map[string]any); ok {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return fallback
}

func extractInt(root map[string]any, section, key string, fallback int) int {
	if m, ok := root[section].(map[string]any); ok {
		switch v := m[key].(type) {
		case float64:
			if int(v) > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		}
	}
	return fallback
}

func extractProbeURL(failOpen map[string]any, role string, fallback string) string {
	hc, _ := failOpen["healthcheck"].(map[string]any)
	targetID := ""
	if role == "path" {
		targetID, _ = hc["path_probe_id"].(string)
	} else {
		targetID, _ = hc["guard_probe_id"].(string)
	}
	if probes, ok := failOpen["probes"].([]any); ok {
		for _, raw := range probes {
			if m, ok := raw.(map[string]any); ok && m["id"] == targetID {
				if u, ok := m["url"].(string); ok && u != "" {
					return u
				}
			}
		}
	}
	return fallback
}
