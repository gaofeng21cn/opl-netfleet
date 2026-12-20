package reconciler

import (
	"context"
	"sort"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
)

// ActiveQualificationOptions configures a lightweight periodic service-qualification
// re-check for currently selected in-use proxy leaves.
type ActiveQualificationOptions struct {
	Policy   policy.PolicyDocumentV3
	Manifest compiler.Manifest
	Probes   prober.ProbePackage
	Health   *prober.HealthTable
	SlotPool *prober.SlotPool
	Executor prober.ProbeExecutor
	Debounce prober.DebouncePolicy
	Now      func() time.Time
	Abort    func() bool
}

// ActiveQualificationDenial records an in-use route unit whose active leaf failed a required service probe.
type ActiveQualificationDenial struct {
	EgressID        string
	Leaf            string
	NodeUID         string
	ProviderID      string
	RegionID        string
	ProbeID         string
	Reason          string
	UnknownExceeded bool
}

// CheckActiveQualifications runs required service qualification probes once per unique
// active in-use leaf and returns deterministic per-egress denials when any required
// probe reports Denied or exceeds UnknownGraceLimit consecutive Unknown rounds.
func (r *Reconciler) CheckActiveQualifications(ctx context.Context, opts ActiveQualificationOptions) ([]ActiveQualificationDenial, error) {
	if r == nil || opts.SlotPool == nil {
		return nil, nil
	}
	if err := selectionAborted(ctx, opts.Abort); err != nil {
		return nil, err
	}
	if opts.Health == nil {
		opts.Health = prober.NewHealthTable()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if opts.Debounce.Now == nil {
		opts.Debounce = prober.DefaultDebouncePolicy()
		opts.Debounce.Now = nowFn
	}

	unitByID := make(map[string]compiler.RouteUnit, len(opts.Manifest.RouteUnits))
	for _, ru := range opts.Manifest.RouteUnits {
		unitByID[ru.ID] = ru
	}
	nodeByFull := make(map[string]compiler.ManifestNode, len(opts.Manifest.Nodes))
	for _, mn := range opts.Manifest.Nodes {
		nodeByFull[compiler.NodeName(mn.ProviderID, mn.Name)] = mn
	}
	provDigestByID := make(map[string]string, len(opts.Manifest.Providers))
	for _, mp := range opts.Manifest.Providers {
		provDigestByID[mp.ID] = mp.Digest
	}
	probeByID := make(map[string]prober.ProbeSpec, len(opts.Probes.Probes))
	for _, sp := range opts.Probes.Probes {
		probeByID[sp.ID] = sp
	}
	policySHA, _ := opts.Policy.Revision()

	type leafTarget struct {
		node     prober.Node
		mn       compiler.ManifestNode
		fullName string
		probeIDs map[string]bool
		specs    []prober.ProbeSpec
		routes   []compiler.RouteUnit
	}
	targetsByFull := map[string]*leafTarget{}
	for _, rs := range r.Snapshot().Routes {
		if rs.DataPath != "preferred" || rs.SelectedLeaf == "" || rs.EgressID == "" {
			continue
		}
		ru, ok := unitByID[rs.ID]
		if !ok || len(ru.RequiredProbeIDs) == 0 {
			continue
		}
		mn, ok := nodeByFull[rs.SelectedLeaf]
		if !ok {
			continue
		}
		lt, exists := targetsByFull[rs.SelectedLeaf]
		if !exists {
			lt = &leafTarget{
				node: prober.Node{
					ProviderID: mn.ProviderID,
					Name:       mn.Name,
					UID:        mn.UID,
					Server:     mn.Server,
					RegionID:   mn.RegionID,
					Role:       mn.Role,
					Billing:    mn.Billing,
					InUse:      true,
				},
				mn:       mn,
				fullName: rs.SelectedLeaf,
				probeIDs: map[string]bool{},
			}
			targetsByFull[rs.SelectedLeaf] = lt
		}
		lt.routes = append(lt.routes, ru)
		for _, pid := range ru.RequiredProbeIDs {
			if lt.probeIDs[pid] {
				continue
			}
			if sp, ok := probeByID[pid]; ok && (sp.Enabled == nil || *sp.Enabled) {
				lt.probeIDs[pid] = true
				lt.specs = append(lt.specs, sp)
			}
		}
	}
	if len(targetsByFull) == 0 {
		return nil, nil
	}

	leafNames := make([]string, 0, len(targetsByFull))
	for full, lt := range targetsByFull {
		if len(lt.specs) > 0 {
			sort.Slice(lt.specs, func(i, j int) bool { return lt.specs[i].ID < lt.specs[j].ID })
			leafNames = append(leafNames, full)
		}
	}
	sort.Strings(leafNames)

	graceLimit := opts.Debounce.UnknownGraceLimit
	if graceLimit <= 0 {
		graceLimit = opts.Policy.EffectiveSelection().UnknownGraceRounds
	}
	if graceLimit <= 0 {
		graceLimit = 1
	}

	type evictedEntry struct {
		res             prober.QualificationResult
		unknownExceeded bool
	}
	denialsByEgress := map[string]ActiveQualificationDenial{}
	for _, full := range leafNames {
		if err := selectionAborted(ctx, opts.Abort); err != nil {
			return nil, err
		}
		lt := targetsByFull[full]
		batchRes, err := opts.SlotPool.RunBatch(ctx, lt.node, lt.specs, opts.Executor)
		if err != nil {
			continue
		}
		nowAt := nowFn()
		provDigest := provDigestByID[lt.mn.ProviderID]
		evictedProbes := map[string]evictedEntry{}
		for _, sp := range lt.specs {
			res, ok := batchRes[sp.ID]
			if !ok {
				continue
			}
			if res.At.IsZero() {
				res.At = nowAt
			}
			key := prober.QualificationKey{
				PolicySHA:      policySHA,
				ProviderDigest: provDigest,
				ServiceID:      sp.Service + ":" + sp.ID,
				NodeUID:        lt.mn.UID,
				ProbeVersion:   opts.Probes.Version,
			}
			prev, hadPrev := opts.Health.GetQualification(key)
			if res.State == prober.Unknown {
				rounds := 1
				if hadPrev && prev.State == prober.Unknown {
					rounds = prev.UnknownRounds + 1
				}
				res.UnknownRounds = rounds
				if rounds > graceLimit {
					evictedProbes[sp.ID] = evictedEntry{res: res, unknownExceeded: true}
				}
			} else {
				res.UnknownRounds = 0
				if res.State == prober.Denied {
					evictedProbes[sp.ID] = evictedEntry{res: res, unknownExceeded: false}
				}
			}
			opts.Health.PutQualification(key, res)
			opts.Health.PutProbeResult(lt.mn.UID, sp.ID, res)
		}
		if len(evictedProbes) == 0 {
			continue
		}
		for _, ru := range lt.routes {
			if _, seen := denialsByEgress[ru.EgressID]; seen {
				continue
			}
			var chosenID string
			var chosen evictedEntry
			found := false
			for _, pid := range ru.RequiredProbeIDs {
				ev, bad := evictedProbes[pid]
				if !bad {
					continue
				}
				if !found || (!ev.unknownExceeded && chosen.unknownExceeded) {
					chosenID = pid
					chosen = ev
					found = true
					if !ev.unknownExceeded {
						break
					}
				}
			}
			if found {
				denialsByEgress[ru.EgressID] = ActiveQualificationDenial{
					EgressID:        ru.EgressID,
					Leaf:            lt.fullName,
					NodeUID:         lt.mn.UID,
					ProviderID:      lt.mn.ProviderID,
					RegionID:        lt.mn.RegionID,
					ProbeID:         chosenID,
					Reason:          chosen.res.Reason,
					UnknownExceeded: chosen.unknownExceeded,
				}
			}
		}
	}

	if len(denialsByEgress) == 0 {
		return nil, nil
	}
	out := make([]ActiveQualificationDenial, 0, len(denialsByEgress))
	for _, d := range denialsByEgress {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EgressID < out[j].EgressID })
	return out, nil
}
