package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

type Envelope struct {
	OK       bool    `json:"ok"`
	Revision *string `json:"revision,omitempty"`
	Result   any     `json:"result,omitempty"`
	Error    string  `json:"error,omitempty"`
	Detail   any     `json:"detail,omitempty"`
}

type PolicyMutationRequest struct {
	Revision string                  `json:"revision,omitempty"`
	DryRun   bool                    `json:"dry_run,omitempty"`
	Policy   policy.PolicyDocumentV3 `json:"policy"`
}

type SelectRegionRequest struct {
	Region    string `json:"region"`
	Reconnect bool   `json:"reconnect,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

type ModeMutationRequest struct {
	Mode         string  `json:"mode"`
	ExpectedMode *string `json:"expected_mode,omitempty"`
	Revision     string  `json:"revision,omitempty"`
}

type Event struct {
	ID      uint64 `json:"id"`
	At      int64  `json:"at"`
	Action  string `json:"action"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Detail  any    `json:"detail,omitempty"`
}

type EventsSnapshot struct {
	Events []Event `json:"events"`
	NextID uint64  `json:"next_id"`
}

type ConnectionsSnapshot struct {
	Connections []reconciler.ConnectionInfo `json:"connections"`
	Count       int                         `json:"count"`
	Truncated   bool                        `json:"truncated"`
	ReadAt      int64                       `json:"read_at"`
	Filter      map[string]string           `json:"filter,omitempty"`
}

type Server struct {
	mu          sync.RWMutex
	store       *policy.Store
	current     policy.PolicyDocumentV3
	revision    string
	rec         *reconciler.Reconciler
	subs        *subscriptions.Manager
	base        *policy.BaseBundle
	probes      *prober.ProbePackage
	health      *prober.HealthTable
	mihomo      *reconciler.MihomoClient
	slotPool    *prober.SlotPool
	manifest    *compiler.Manifest
	onApply     func(context.Context, policy.PolicyDocumentV3) error
	onSelect    func(context.Context, string, string, bool) error
	version     string
	token       string
	events      []Event
	nextEvent   uint64
	eventCap    int
	mode        string
	cloudCfg    map[string]any
	started     time.Time
	httpServers []*http.Server
	listeners   []net.Listener
}

type Options struct {
	StateDir      string
	PolicyPath    string
	BearerToken   string
	EventCapacity int
	Reconciler    *reconciler.Reconciler
	Subscriptions *subscriptions.Manager
	BaseBundle    *policy.BaseBundle
	Probes        *prober.ProbePackage
	Health        *prober.HealthTable
	Mihomo        *reconciler.MihomoClient
	SlotPool      *prober.SlotPool
	Manifest      *compiler.Manifest
	OnPolicyApply func(context.Context, policy.PolicyDocumentV3) error
	OnSelect      func(context.Context, string, string, bool) error
	Version       string
	Mode          string
}

func NewServer(opts Options) (*Server, error) {
	if opts.StateDir == "" {
		opts.StateDir = os.TempDir()
	}
	if opts.PolicyPath == "" {
		opts.PolicyPath = filepath.Join(opts.StateDir, "policy.json")
	}
	if opts.EventCapacity <= 0 {
		opts.EventCapacity = 256
	}
	if opts.Health == nil {
		opts.Health = prober.NewHealthTable()
	}
	if opts.Probes == nil {
		if pkg, err := prober.LoadDefaultPackage(); err == nil {
			opts.Probes = &pkg
		}
	}
	if opts.Version == "" {
		opts.Version = "0.0.0-phase2"
	}
	s := &Server{
		store:    policy.NewStore(opts.PolicyPath),
		rec:      opts.Reconciler,
		subs:     opts.Subscriptions,
		base:     opts.BaseBundle,
		probes:   opts.Probes,
		health:   opts.Health,
		mihomo:   opts.Mihomo,
		slotPool: opts.SlotPool,
		manifest: opts.Manifest,
		onApply:  opts.OnPolicyApply,
		onSelect: opts.OnSelect,
		version:  opts.Version,
		token:    opts.BearerToken,
		eventCap: opts.EventCapacity,
		mode:     opts.Mode,
		cloudCfg: map[string]any{"configured": false},
		started:  time.Now(),
	}
	if s.mode == "" {
		s.mode = "netfleet"
	}
	if p, r, err := s.store.Read(); err == nil {
		s.current = p
		s.revision = r
	}
	return s, nil
}

func (s *Server) SetManifest(m *compiler.Manifest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifest = m
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && r.Header.Get("Authorization") != "Bearer "+s.token {
		write(w, http.StatusUnauthorized, Envelope{OK: false, Error: "unauthorized"})
		return
	}
	if r.URL.Path == "/healthz" {
		write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{"started_at": s.started.Unix(), "version": s.version}})
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "not found"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && path == "policy":
		s.getPolicy(w)
	case (r.Method == http.MethodPut || r.Method == http.MethodPost) && path == "policy":
		s.mutatePolicy(w, r, false)
	case r.Method == http.MethodPost && path == "policy/validate":
		s.mutatePolicy(w, r, true)
	case r.Method == http.MethodPost && path == "policy/apply":
		s.mutatePolicy(w, r, false)
	case r.Method == http.MethodGet && path == "status":
		s.getStatus(w)
	case r.Method == http.MethodGet && path == "events":
		s.getEvents(w)
	case r.Method == http.MethodGet && path == "connections":
		s.getConnections(w, r)
	case r.Method == http.MethodGet && path == "mode":
		s.getMode(w)
	case r.Method == http.MethodPost && path == "mode":
		s.postMode(w, r)
	case r.Method == http.MethodGet && path == "subscriptions":
		s.getSubscriptions(w)
	case r.Method == http.MethodPost && path == "subscriptions":
		s.postSubscription(w, r)
	case r.Method == http.MethodPost && path == "subscriptions/refresh":
		s.refreshSubscriptions(w, r)
	case r.Method == http.MethodPost && path == "probes/run":
		s.probesRun(w, r)
	case len(parts) == 3 && parts[0] == "egresses" && parts[2] == "select" && r.Method == http.MethodPost:
		s.selectRegion(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "egresses" && parts[2] == "auto" && r.Method == http.MethodPost:
		s.autoRegion(w, parts[1])
	case len(parts) == 2 && parts[0] == "subscriptions" && r.Method == http.MethodDelete:
		s.deleteSubscription(w, parts[1])
	case r.Method == http.MethodGet && path == "extensions":
		s.getExtensions(w)
	case r.Method == http.MethodPost && path == "extensions/update":
		s.updateExtensions(w, r)
	case r.Method == http.MethodGet && path == "maintenance":
		s.maintenance(w)
	case r.Method == http.MethodPost && path == "maintenance/core":
		s.maintenance(w)
	case r.Method == http.MethodGet && path == "cloud":
		s.getCloud(w)
	case r.Method == http.MethodPost && (path == "cloud/enroll" || path == "cloud/site-sync"):
		s.postCloud(w, r)
	default:
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "unknown endpoint"})
	}
}

func (s *Server) getPolicy(w http.ResponseWriter) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rev := s.revision
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: s.current})
}

func (s *Server) mutatePolicy(w http.ResponseWriter, r *http.Request, validateOnly bool) {
	var req PolicyMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	var services []policy.Service
	if s.base != nil {
		services = s.base.Services
	}
	if err := req.Policy.ValidateWithServices(services); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	s.mu.RLock()
	cur := s.revision
	s.mu.RUnlock()
	if req.Revision != "" && req.Revision != cur {
		write(w, http.StatusConflict, Envelope{OK: false, Revision: &cur, Error: "revision conflict"})
		return
	}
	if validateOnly || req.DryRun {
		write(w, http.StatusOK, Envelope{OK: true, Revision: &cur, Result: map[string]any{"valid": true, "policy": req.Policy}})
		return
	}
	rev, err := s.store.Write(req.Policy, req.Revision)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "conflict") {
			status = http.StatusConflict
		}
		write(w, status, Envelope{OK: false, Error: err.Error()})
		return
	}
	if s.onApply != nil {
		if err := s.onApply(r.Context(), req.Policy); err != nil {
			write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &rev, Error: err.Error()})
			return
		}
	}
	s.mu.Lock()
	s.current = req.Policy
	s.revision = rev
	s.mu.Unlock()
	s.emit("policy.updated", "policy accepted", nil)
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"applied": true}})
}

func (s *Server) getStatus(w http.ResponseWriter) {
	s.mu.RLock()
	p, rev, mode, manifest, base := s.current, s.revision, s.mode, s.manifest, s.base
	s.mu.RUnlock()

	runtime := map[string]any{
		"runtime_ok":           false,
		"mihomo_running":       false,
		"controller_available": s.mihomo != nil,
		"started_at":           s.started.Unix(),
	}
	active := p.Main.Enabled
	var recovery any
	routeByID := map[string]reconciler.RouteState{}
	if s.rec != nil {
		snap := s.rec.Snapshot()
		runtime["runtime_ok"] = snap.RuntimeOK
		runtime["mihomo_running"] = snap.RuntimeOK
		runtime["recovery"] = snap.Recovery
		if snap.Active {
			active = true
		}
		if recInfo := s.rec.RecoveryInfo(); recInfo != nil {
			recovery = recInfo
		}
		for _, rs := range snap.Routes {
			routeByID[rs.ID] = rs
		}
	}

	// Build projected route units, egresses, providers, regions, and services.
	egressUnits := map[string][]string{}
	routeUnitsOut := []map[string]any{}
	serviceToUnit := map[string]reconciler.RouteState{}
	if manifest != nil {
		for _, ru := range manifest.RouteUnits {
			egressUnits[ru.EgressID] = append(egressUnits[ru.EgressID], ru.ID)
			rs := routeByID[ru.ID]
			if rs.ID == "" {
				rs = reconciler.RouteState{ID: ru.ID, EgressID: ru.EgressID, Name: ru.Name, DataPath: "unknown", State: "pending"}
			}
			displayLeaf := rs.SelectedLeaf
			if rs.ProviderID != "" {
				displayLeaf = compiler.StripNodePrefix(rs.ProviderID, displayLeaf)
			}
			routeUnitsOut = append(routeUnitsOut, map[string]any{
				"id":                     ru.ID,
				"egress_id":              ru.EgressID,
				"name":                   ru.Group,
				"required_probe_ids":     ru.RequiredProbeIDs,
				"service_ids":            ru.ServiceIDs,
				"state":                  nonEmptyString(rs.State, "pending"),
				"data_path":              nonEmptyString(rs.DataPath, "unknown"),
				"selected_group":         rs.SelectedGroup,
				"selected_leaf":          displayLeaf,
				"provider_id":            rs.ProviderID,
				"region_id":              rs.RegionID,
				"role":                   rs.Role,
				"fallback_route_unit_id": ru.FallbackRouteUnitID,
				"delay_ms":               rs.DelayMS,
				"qualification": map[string]any{
					"state":     qualState(ru.RequiredProbeIDs, rs.Qualification),
					"probe_ids": ru.RequiredProbeIDs,
					"results":   []any{},
				},
			})
			for _, sid := range ru.ServiceIDs {
				serviceToUnit[sid] = rs
			}
		}
	}

	egressesOut := make([]map[string]any, 0, len(p.Egresses))
	for _, eid := range policy.SortedIDs(p.Egresses) {
		eg := p.Egresses[eid]
		userMode := "automatic"
		if eg.ManualRegion != "" || eg.Mode == "manual" {
			userMode = "manual_region"
		}
		selectable := []string{}
		for _, rid := range policy.SortedIDs(p.Regions) {
			if eg.Scope == nil || eg.Scope.Regions == nil || eg.Scope.Regions.Allows(rid, true) {
				selectable = append(selectable, rid)
			}
		}
		egressesOut = append(egressesOut, map[string]any{
			"id":                      eid,
			"display_name":            eg.DisplayName,
			"display_order":           eg.DisplayOrder,
			"enabled":                 eg.Enabled,
			"mode":                    eg.Mode,
			"user_mode":               userMode,
			"manual_region_id":        nullableString(eg.ManualRegion),
			"fallback_egress":         eg.FallbackEgress,
			"route_unit_ids":          nonNilStrings(egressUnits[eid]),
			"selectable_regions":      selectable,
			"region_switch_margin_ms": eg.RegionSwitchMarginMS,
			"leaf_switch_margin_ms":   eg.LeafSwitchMarginMS,
		})
	}

	providersOut := make([]map[string]any, 0, len(p.Providers))
	for _, pid := range policy.SortedIDs(p.Providers) {
		pr := p.Providers[pid]
		providersOut = append(providersOut, map[string]any{
			"id":                   pid,
			"subscription_section": pr.Section,
			"role":                 pr.Role,
			"billing":              pr.Billing,
			"enabled":              pr.Enabled,
			"quota":                pr.Quota,
		})
	}

	regionsOut := make([]map[string]any, 0, len(p.Regions))
	for _, rid := range policy.SortedIDs(p.Regions) {
		reg := p.Regions[rid]
		regionsOut = append(regionsOut, map[string]any{
			"id":           rid,
			"display_name": reg.DisplayName,
			"flag":         reg.Flag,
			"mode":         reg.Mode,
		})
	}

	servicesOut := []map[string]any{}
	businessGroupsOut := []map[string]any{}
	if base != nil {
		groupServices := map[string][]string{}
		for _, svc := range base.Services {
			rs := serviceToUnit[svc.ID]
			groupServices[svc.BusinessGroup] = append(groupServices[svc.BusinessGroup], svc.ID)
			displayLeaf := rs.SelectedLeaf
			if rs.ProviderID != "" {
				displayLeaf = compiler.StripNodePrefix(rs.ProviderID, displayLeaf)
			}
			servicesOut = append(servicesOut, map[string]any{
				"id":             svc.ID,
				"display_name":   svc.DisplayName,
				"business_group": svc.BusinessGroup,
				"egress_id":      svc.DefaultEgress,
				"route_unit_id":  nullableString(rs.ID),
				"state":          nonEmptyString(rs.State, "pending"),
				"data_path":      nonEmptyString(rs.DataPath, "unknown"),
				"selected_leaf":  nullableString(displayLeaf),
				"provider_id":    nullableString(rs.ProviderID),
				"region_id":      nullableString(rs.RegionID),
			})
		}
		for _, bg := range base.BusinessGroups {
			businessGroupsOut = append(businessGroupsOut, map[string]any{
				"id":            bg.ID,
				"display_name":  bg.DisplayName,
				"display_order": bg.DisplayOrder,
				"service_ids":   nonNilStrings(groupServices[bg.ID]),
			})
		}
	}

	subsOut := []subscriptions.Source{}
	if s.subs != nil {
		subsOut = s.subs.List()
	}

	result := map[string]any{
		"operating_mode":       mode,
		"build":                map[string]any{"version": s.version},
		"active":               active,
		"recovery":             recovery,
		"policy_enabled":       p.Main.Enabled,
		"profile":              p.PolicySource.Ref,
		"policy_source":        p.PolicySource,
		"recovery_profile":     p.RecoveryProfile.Ref,
		"runtime":              runtime,
		"selection":            p.EffectiveSelection(),
		"subscription_refresh": nil,
		"subscriptions":        subsOut,
		"egresses":             egressesOut,
		"route_units":          routeUnitsOut,
		"services":             servicesOut,
		"business_groups":      businessGroupsOut,
		"providers":            providersOut,
		"regions":              regionsOut,
	}
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: result})
}

func (s *Server) getEvents(w http.ResponseWriter) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]Event(nil), s.events...)
	write(w, http.StatusOK, Envelope{OK: true, Result: EventsSnapshot{Events: out, NextID: s.nextEvent}})
}

func (s *Server) getConnections(w http.ResponseWriter, r *http.Request) {
	filter := map[string]string{}
	for _, k := range []string{"host", "ip", "rule", "proxy"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			filter[k] = v
		}
	}
	conns := []reconciler.ConnectionInfo{}
	if s.mihomo != nil {
		live, err := s.mihomo.GetConnections(r.Context())
		if err != nil {
			write(w, http.StatusBadGateway, Envelope{OK: false, Error: err.Error()})
			return
		}
		for _, c := range live {
			if matchConnectionFilter(c, filter) {
				conns = append(conns, c)
				if len(conns) >= 50 {
					break
				}
			}
		}
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: ConnectionsSnapshot{
		Connections: conns,
		Count:       len(conns),
		Truncated:   len(conns) >= 50,
		ReadAt:      time.Now().Unix(),
		Filter:      filter,
	}})
}

func matchConnectionFilter(c reconciler.ConnectionInfo, f map[string]string) bool {
	if len(f) == 0 {
		return true
	}
	if h, ok := f["host"]; ok {
		mh := strings.ToLower(fmt.Sprint(c.Metadata["host"]))
		h = strings.ToLower(h)
		if mh != h && !strings.HasSuffix(mh, "."+h) {
			return false
		}
	}
	if ip, ok := f["ip"]; ok && fmt.Sprint(c.Metadata["destinationIP"]) != ip {
		return false
	}
	if rule, ok := f["rule"]; ok && !strings.EqualFold(c.Rule, rule) {
		return false
	}
	if proxy, ok := f["proxy"]; ok {
		matched := false
		for _, ch := range c.Chains {
			if strings.Contains(ch, proxy) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (s *Server) getMode(w http.ResponseWriter) {
	s.mu.RLock()
	m, rev := s.mode, s.revision
	s.mu.RUnlock()
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"mode": m}})
}

func (s *Server) postMode(w http.ResponseWriter, r *http.Request) {
	var req ModeMutationRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Mode == "" {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "invalid mode request"})
		return
	}
	s.mu.Lock()
	if req.ExpectedMode != nil && *req.ExpectedMode != s.mode {
		s.mu.Unlock()
		write(w, http.StatusConflict, Envelope{OK: false, Error: "mode conflict"})
		return
	}
	s.mode = req.Mode
	rev := s.revision
	s.mu.Unlock()
	s.emit("mode.changed", req.Mode, nil)
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"mode": req.Mode}})
}

func (s *Server) selectRegion(w http.ResponseWriter, r *http.Request, id string) {
	var req SelectRegionRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Region == "" {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "region is required"})
		return
	}
	s.mu.Lock()
	e, ok := s.current.Egresses[id]
	if !ok {
		s.mu.Unlock()
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "unknown egress"})
		return
	}
	if _, rok := s.current.Regions[req.Region]; !rok {
		s.mu.Unlock()
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "unknown region"})
		return
	}
	if e.Scope != nil && e.Scope.Regions != nil && !e.Scope.Regions.Allows(req.Region, true) {
		s.mu.Unlock()
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "region not permitted by egress scope"})
		return
	}
	e.ManualRegion = req.Region
	e.Mode = "manual"
	s.current.Egresses[id] = e
	rev, err := s.store.Write(s.current, req.Revision)
	if err == nil {
		s.revision = rev
	}
	s.mu.Unlock()
	if err != nil {
		write(w, http.StatusConflict, Envelope{OK: false, Error: err.Error()})
		return
	}
	if s.onSelect != nil {
		if err := s.onSelect(r.Context(), id, req.Region, req.Reconnect); err != nil {
			write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &rev, Error: err.Error()})
			return
		}
	}
	s.emit("egress.selected", id, map[string]any{"region": req.Region})
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"egress": id, "region": req.Region}})
}

func (s *Server) autoRegion(w http.ResponseWriter, id string) {
	s.mu.Lock()
	e, ok := s.current.Egresses[id]
	if !ok {
		s.mu.Unlock()
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "unknown egress"})
		return
	}
	e.ManualRegion = ""
	e.Mode = "automatic"
	s.current.Egresses[id] = e
	rev, err := s.store.Write(s.current, s.revision)
	if err == nil {
		s.revision = rev
	}
	s.mu.Unlock()
	if err != nil {
		write(w, http.StatusConflict, Envelope{OK: false, Error: err.Error()})
		return
	}
	if s.onSelect != nil {
		_ = s.onSelect(context.Background(), id, "", false)
	}
	s.emit("egress.auto", id, nil)
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"egress": id, "mode": "automatic"}})
}

func (s *Server) getSubscriptions(w http.ResponseWriter) {
	if s.subs == nil {
		write(w, http.StatusOK, Envelope{OK: true, Result: []any{}})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: s.subs.List()})
}

func (s *Server) postSubscription(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		write(w, http.StatusNotImplemented, Envelope{OK: false, Error: "subscriptions unavailable"})
		return
	}
	var src subscriptions.Source
	if json.NewDecoder(r.Body).Decode(&src) != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "invalid subscription"})
		return
	}
	if err := s.subs.Upsert(src); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: src})
}

func (s *Server) deleteSubscription(w http.ResponseWriter, id string) {
	if s.subs == nil {
		write(w, http.StatusNotImplemented, Envelope{OK: false, Error: "subscriptions unavailable"})
		return
	}
	if err := s.subs.Delete(id); err != nil {
		write(w, http.StatusNotFound, Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true})
}

func (s *Server) refreshSubscriptions(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		write(w, http.StatusNotImplemented, Envelope{OK: false, Error: "subscriptions unavailable"})
		return
	}
	var req struct {
		IDs   []string `json:"ids"`
		Force bool     `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	result, err := s.subs.Refresh(r.Context(), req.IDs, req.Force)
	if err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error(), Result: result})
		return
	}
	s.emit("subscriptions.refreshed", "subscription refresh completed", nil)
	write(w, http.StatusOK, Envelope{OK: true, Result: result})
}

func (s *Server) probesRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service  string   `json:"service"`
		ProbeIDs []string `json:"probe_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.mu.RLock()
	pkg := s.probes
	p := s.current
	s.mu.RUnlock()
	if pkg == nil {
		write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{"sampled_at": time.Now().Unix(), "required_ok": true, "degraded": false, "count": 0, "required_count": 0, "passed_count": 0, "failed_required_ids": []string{}, "results": []any{}}})
		return
	}
	merged := prober.MergePackage(*pkg, p.ServiceProbes)
	selected := make([]prober.ProbeSpec, 0, len(merged.Probes))
	wantID := map[string]bool{}
	for _, id := range req.ProbeIDs {
		wantID[id] = true
	}
	for _, sp := range merged.Probes {
		if sp.Enabled != nil && !*sp.Enabled {
			continue
		}
		if len(wantID) > 0 && !wantID[sp.ID] {
			continue
		}
		if req.Service != "" && sp.Service != req.Service {
			continue
		}
		selected = append(selected, sp)
	}
	exec := prober.ProbeExecutor{}
	results := make([]map[string]any, 0, len(selected))
	reqCount, passedCount := 0, 0
	failedRequired := []string{}
	for _, sp := range selected {
		res, _ := exec.Run(r.Context(), sp)
		ok := res.State == prober.Passed
		if sp.Mode == "required" {
			reqCount++
			if ok {
				passedCount++
			} else {
				failedRequired = append(failedRequired, sp.ID)
			}
		}
		results = append(results, map[string]any{
			"id":          sp.ID,
			"label":       sp.Label,
			"service":     sp.Service,
			"mode":        sp.Mode,
			"kind":        sp.Kind,
			"ok":          ok,
			"delay_ms":    res.DelayMS,
			"status_code": res.StatusCode,
			"eligibility": res.Eligibility,
			"country":     res.Country,
			"reason":      res.Reason,
		})
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{
		"sampled_at":          time.Now().Unix(),
		"required_ok":         len(failedRequired) == 0,
		"degraded":            len(failedRequired) > 0,
		"count":               len(results),
		"required_count":      reqCount,
		"passed_count":        passedCount,
		"failed_required_ids": failedRequired,
		"results":             results,
	}})
}

func (s *Server) getExtensions(w http.ResponseWriter) {
	s.mu.RLock()
	probes := s.probes
	base := s.base
	s.mu.RUnlock()
	out := map[string]any{
		"core":    "netfleetd",
		"version": s.version,
	}
	if probes != nil {
		out["probes_v1"] = map[string]any{"version": probes.Version, "count": len(probes.Probes)}
	}
	if base != nil {
		out["ruleset_bundle"] = map[string]any{"id": base.ID, "version": base.BundleVersion, "services": len(base.Services)}
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: out})
}

func (s *Server) updateExtensions(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	pkg, err := prober.LoadPackage(raw)
	if err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	s.mu.Lock()
	s.probes = &pkg
	s.mu.Unlock()
	s.emit("extensions.updated", "probes.v1 hot reloaded", map[string]any{"version": pkg.Version, "count": len(pkg.Probes)})
	write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{"probes_version": pkg.Version, "count": len(pkg.Probes)}})
}

func (s *Server) maintenance(w http.ResponseWriter) {
	write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{"supported": true, "core": map[string]any{"running": s.rec != nil}}})
}

func (s *Server) getCloud(w http.ResponseWriter) {
	s.mu.RLock()
	cfg := s.cloudCfg
	s.mu.RUnlock()
	write(w, http.StatusOK, Envelope{OK: true, Result: cfg})
}

func (s *Server) postCloud(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: err.Error()})
		return
	}
	s.mu.Lock()
	for k, v := range body {
		s.cloudCfg[k] = v
	}
	s.mu.Unlock()
	write(w, http.StatusOK, Envelope{OK: true, Result: s.cloudCfg})
}

func (s *Server) emit(kind, msg string, detail any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextEvent++
	s.events = append(s.events, Event{ID: s.nextEvent, At: time.Now().UnixMilli(), Action: kind, Kind: kind, Message: msg, Detail: detail})
	if len(s.events) > s.eventCap {
		s.events = s.events[len(s.events)-s.eventCap:]
	}
}

func write(w http.ResponseWriter, status int, v Envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) ListenUnix(ctx context.Context, path string) (net.Listener, error) {
	if path == "" {
		return nil, errors.New("socket path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	srv := &http.Server{Handler: s.Handler()}
	s.mu.Lock()
	s.httpServers = append(s.httpServers, srv)
	s.listeners = append(s.listeners, ln)
	s.mu.Unlock()
	go func() { <-ctx.Done(); _ = srv.Shutdown(context.Background()); _ = ln.Close() }()
	go func() { _ = srv.Serve(ln) }()
	return ln, nil
}

func (s *Server) ListenHTTP(ctx context.Context, addr string) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: s.Handler()}
	s.mu.Lock()
	s.httpServers = append(s.httpServers, srv)
	s.listeners = append(s.listeners, ln)
	s.mu.Unlock()
	go func() { <-ctx.Done(); _ = srv.Shutdown(context.Background()); _ = ln.Close() }()
	go func() { _ = srv.Serve(ln) }()
	return ln, nil
}

func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	servers := append([]*http.Server(nil), s.httpServers...)
	listeners := append([]net.Listener(nil), s.listeners...)
	s.httpServers = nil
	s.listeners = nil
	s.mu.Unlock()
	var first error
	for _, srv := range servers {
		if err := srv.Shutdown(ctx); err != nil && first == nil {
			first = err
		}
	}
	for _, ln := range listeners {
		_ = ln.Close()
	}
	return first
}

func ParseBearerToken(raw string) string {
	return strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
}
func (s *Server) Revision() string { s.mu.RLock(); defer s.mu.RUnlock(); return s.revision }
func (s *Server) CurrentPolicy() policy.PolicyDocumentV3 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}
func HTTPAddress(ln net.Listener) string {
	if ln == nil {
		return ""
	}
	return ln.Addr().String()
}
func UnixSocketMode(path string) os.FileMode {
	if st, err := os.Stat(path); err == nil {
		return st.Mode().Perm()
	}
	return 0
}
func Atoi(v string) int { n, _ := strconv.Atoi(v); return n }
func ErrorEnvelope(err error) Envelope {
	if err == nil {
		return Envelope{OK: true}
	}
	return Envelope{OK: false, Error: err.Error()}
}
func (s *Server) Wait(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
func (s *Server) String() string                 { return fmt.Sprintf("netfleetd API revision=%s", s.Revision()) }

func nonEmptyString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func nonNilStrings(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	sort.Strings(xs)
	return xs
}
func qualState(reqIDs []string, verdict prober.Verdict) string {
	if len(reqIDs) == 0 {
		return "not_required"
	}
	if verdict == "" {
		return string(prober.Unknown)
	}
	return string(verdict)
}
