package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

func buildServiceCardsProjection(
	p policy.PolicyDocumentV3,
	base *policy.BaseBundle,
	servicesStatus []map[string]any,
	nowUnix int64,
) []map[string]any {
	var baseServices []policy.Service
	if base != nil {
		baseServices = base.Services
	}
	baseByID := make(map[string]policy.Service, len(baseServices))
	for _, s := range baseServices {
		baseByID[s.ID] = s
	}
	customByID := make(map[string]policy.CustomService, len(p.CustomServices))
	for _, cs := range p.CustomServices {
		customByID[cs.ID] = cs
	}
	statusByID := make(map[string]map[string]any, len(servicesStatus))
	for _, row := range servicesStatus {
		if id, _ := row["id"].(string); id != "" {
			statusByID[id] = row
		}
	}
	enabledEgresses := make(map[string]bool, len(p.Egresses))
	for eid, eg := range p.Egresses {
		if eg.Enabled {
			enabledEgresses[eid] = true
		}
	}
	allRegionIDs := sortedRegionIDs(p)

	effServices := policy.EffectiveServices(p, baseServices)
	out := make([]map[string]any, 0, len(effServices))
	for _, svc := range effServices {
		if policy.IsGuardrailService(svc.ID) {
			continue
		}
		origSvc := svc
		if bs, ok := baseByID[svc.ID]; ok {
			origSvc = bs
		}
		cs, isCustom := customByID[svc.ID]
		presetTrunk := policy.PresetBaseTrunk(origSvc)
		baseTrunk := policy.EffectiveBaseTrunk(p, origSvc)
		if isCustom && (cs.BaseTrunk == "direct" || cs.BaseTrunk == "overseas") {
			presetTrunk = cs.BaseTrunk
			baseTrunk = cs.BaseTrunk
		}
		ov, hasOv := p.ServiceOverrides[svc.ID]
		cardEgressID := policy.CardEgressID(svc.ID)
		cardEg, hasCardEg := p.Egresses[cardEgressID]
		targetEgress := policy.ResolveServiceTarget(p, svc, enabledEgresses)

		activation := "follow_trunk"
		var expiresAtPtr *int64
		if hasOv && ov.Temporary && ov.ExpiresAt != nil {
			activation = "temporary"
			expiresAtPtr = ov.ExpiresAt
		} else if hasCardEg && cardEg.Enabled && cardEg.Temporary && cardEg.ExpiresAt != nil {
			activation = "temporary"
			expiresAtPtr = cardEg.ExpiresAt
		} else if hasCardEg && cardEg.Enabled && targetEgress == cardEgressID {
			activation = "permanent"
		} else if hasOv && ov.Egress != "" && ov.Egress != "direct" && ov.Egress != "overseas" && enabledEgresses[ov.Egress] {
			activation = "permanent"
		}

		targetMode := "follow_trunk"
		manualRegion := ""
		if activation != "follow_trunk" {
			if targetEgress == "direct" {
				targetMode = "direct"
			} else {
				activeEg := cardEg
				if targetEgress != cardEgressID {
					activeEg = p.Egresses[targetEgress]
				}
				if activeEg.ManualRegion != "" || activeEg.Mode == "manual" {
					targetMode = "region"
					manualRegion = activeEg.ManualRegion
				} else {
					targetMode = "auto"
				}
			}
		}

		var allowRegions, excludeRegions []string
		selectable := make([]string, 0, len(allRegionIDs))
		if hasCardEg && cardEg.Scope != nil && cardEg.Scope.Regions != nil {
			allowRegions = nonNilStringsCopy(cardEg.Scope.Regions.Allow)
			excludeRegions = nonNilStringsCopy(cardEg.Scope.Regions.Exclude)
			for _, rid := range allRegionIDs {
				if cardEg.Scope.Regions.Allows(rid, true) {
					selectable = append(selectable, rid)
				}
			}
		} else {
			allowRegions = []string{}
			excludeRegions = []string{}
			selectable = append(selectable, allRegionIDs...)
		}

		var expVal, remVal any
		if expiresAtPtr != nil {
			expVal = *expiresAtPtr
			rem := *expiresAtPtr - nowUnix
			if rem < 0 {
				rem = 0
			}
			remVal = rem
		}

		sharedEgress := ""
		if activation == "follow_trunk" && targetEgress != "direct" && targetEgress != "overseas" && targetEgress != cardEgressID && enabledEgresses[targetEgress] {
			sharedEgress = targetEgress
		}

		extraRules := ov.ExtraRules
		if extraRules == nil {
			extraRules = []policy.RoutingRule{}
		}
		customRules := cs.Rules
		if customRules == nil {
			customRules = []policy.RoutingRule{}
		}

		card := map[string]any{
			"id":                 svc.ID,
			"display_name":       svc.DisplayName,
			"is_custom":          isCustom,
			"preset_trunk":       presetTrunk,
			"base_trunk":         baseTrunk,
			"trunk_customized":   !isCustom && baseTrunk != presetTrunk,
			"activation":         activation,
			"temporary":          activation == "temporary",
			"expires_at":         expVal,
			"remaining_seconds":  remVal,
			"egress_id":          targetEgress,
			"card_egress_id":     cardEgressID,
			"shared_egress_id":   nullableString(sharedEgress),
			"target_mode":        targetMode,
			"manual_region_id":   nullableString(manualRegion),
			"allow_regions":      allowRegions,
			"exclude_regions":    excludeRegions,
			"selectable_regions": selectable,
			"rules":              nonNilStringsCopy(svc.Rules),
			"custom_rules":       customRules,
			"extra_rules":        extraRules,
		}
		if stRow, ok := statusByID[svc.ID]; ok {
			for _, k := range []string{
				"folded_to_egress_id", "route_unit_id", "probe_ids",
				"state", "data_path", "selected_egress_id", "selected_route_unit_id",
				"selected_group", "selected_leaf", "provider_id", "region_id",
				"role", "delay_ms", "qualification",
			} {
				card[k] = stRow[k]
			}
		}
		out = append(out, card)
	}
	return out
}

// EvictServiceCardConnections closes active Mihomo connections belonging to svcID
// across both its dedicated card group (if any) and its underlying rule-set/domain/CIDR payloads.
func EvictServiceCardConnections(
	ctx context.Context,
	mihomo *reconciler.MihomoClient,
	prev, next policy.PolicyDocumentV3,
	baseServices []policy.Service,
	svcID string,
) {
	if mihomo == nil || strings.TrimSpace(svcID) == "" {
		return
	}
	cardEgID := policy.CardEgressID(svcID)
	var groups []string
	if eg, ok := prev.Egresses[cardEgID]; ok && eg.DisplayName != "" {
		groups = append(groups, eg.DisplayName)
	}
	if eg, ok := next.Egresses[cardEgID]; ok && eg.DisplayName != "" {
		groups = append(groups, eg.DisplayName)
	}
	if len(groups) > 0 {
		_, _ = mihomo.CloseGroupConnections(ctx, groups)
	}

	var found *policy.Service
	for _, s := range policy.EffectiveServices(next, baseServices) {
		if s.ID == svcID {
			cp := s
			found = &cp
			break
		}
	}
	if found == nil {
		for _, s := range policy.EffectiveServices(prev, baseServices) {
			if s.ID == svcID {
				cp := s
				found = &cp
				break
			}
		}
	}
	if found != nil {
		rs, doms, cidrs := policy.ExtractServiceMatchPayloads(*found)
		keepGroup := ""
		if eg, ok := next.Egresses[cardEgID]; ok && eg.Enabled && eg.DisplayName != "" {
			// If the card's dedicated group is already active and connections are already routed via it,
			// CloseGroupConnections above already cleared stale ones if needed; passing "" evicts all
			// leftover trunk/DIRECT connections so they re-enter the newly compiled rules cleanly.
			keepGroup = ""
		}
		_, _ = mihomo.CloseConnectionsMatchingPayloads(ctx, rs, doms, cidrs, keepGroup)
	}
}

func (s *Server) mutateServiceCard(w http.ResponseWriter, r *http.Request, urlID string) {
	var body struct {
		ID string `json:"id,omitempty"`
		policy.ServiceCardMutation
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	id := strings.TrimSpace(urlID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	s.mu.RLock()
	cur := s.current
	curRev := s.revision
	base := s.base
	mihomo := s.mihomo
	s.mu.RUnlock()

	if body.Revision != "" && curRev != "" && body.Revision != curRev {
		write(w, http.StatusConflict, Envelope{OK: false, Revision: &curRev, Error: "revision conflict"})
		return
	}
	var baseServices []policy.Service
	if base != nil {
		baseServices = base.Services
	}
	next, targetEg, err := policy.ApplyServiceCardMutation(cur, baseServices, id, body.ServiceCardMutation, time.Now().Unix())
	if err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	rev, err := s.store.Write(next, body.Revision)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "conflict") {
			status = http.StatusConflict
		}
		write(w, status, Envelope{OK: false, Error: err.Error()})
		return
	}
	reconnect := body.Reconnect == nil || *body.Reconnect
	if s.onApply != nil {
		if err := s.onApply(r.Context(), next); err != nil {
			_, _ = s.store.Write(cur, rev)
			write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &curRev, Error: err.Error()})
			return
		}
	}
	if reconnect {
		EvictServiceCardConnections(r.Context(), mihomo, cur, next, baseServices, id)
	}
	s.SetPolicyState(next, rev)
	s.emit("service_card.updated", id, map[string]any{
		"service_id": id,
		"activation": body.Activation,
		"base_trunk": body.BaseTrunk,
		"egress_id":  targetEg,
	})
	write(w, http.StatusOK, Envelope{
		OK:       true,
		Revision: &rev,
		Result: map[string]any{
			"service_id": id,
			"egress_id":  nullableString(targetEg),
			"applied":    true,
		},
	})
}
