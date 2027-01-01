package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
	"github.com/gaofeng21cn/opl-netfleet/core/internal/directcdn"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/evidence"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/rulebundle"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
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
	ID               uint64 `json:"id"`
	At               int64  `json:"at"`
	Action           string `json:"action"`
	Kind             string `json:"kind"`
	Message          string `json:"message"`
	Detail           any    `json:"detail,omitempty"`
	Trigger          string `json:"trigger,omitempty"`
	Initiator        string `json:"initiator,omitempty"`
	EgressID         string `json:"egress_id,omitempty"`
	SelectedEgressID string `json:"selected_egress_id,omitempty"`
	ServiceID        string `json:"service_id,omitempty"`
	ProviderID       string `json:"provider_id,omitempty"`
	RegionID         string `json:"region_id,omitempty"`
	Leaf             string `json:"leaf,omitempty"`
	DelayMS          *int   `json:"delay_ms,omitempty"`
	Reason           string `json:"reason,omitempty"`
	ToGroup          string `json:"to_group,omitempty"`
	ChangedCount     *int   `json:"changed_count,omitempty"`
	FailedCount      *int   `json:"failed_count,omitempty"`
	OK               *bool  `json:"ok,omitempty"`
	Error            string `json:"error,omitempty"`
	FailureDetail    any    `json:"failure_detail,omitempty"`
}

type EventsSnapshot struct {
	Events              []Event                      `json:"events"`
	NextID              uint64                       `json:"next_id"`
	StoreValid          bool                         `json:"store_valid"`
	DisplayNames        map[string]map[string]string `json:"display_names"`
	CoreLines           []string                     `json:"core_lines"`
	CoreLinesPersistent bool                         `json:"core_lines_persistent"`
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
	ledger      *evidence.Ledger
	mihomo      *reconciler.MihomoClient
	slotPool    *prober.SlotPool
	manifest    *compiler.Manifest
	ruleBundle  *rulebundle.Manager
	directCDN   *directcdn.Manager
	onApply             func(context.Context, policy.PolicyDocumentV3) error
	onSelect            func(context.Context, string, string, bool) error
	statusOptions       func() ProjectionOptions
	connectionsProvider func(context.Context) ([]reconciler.ConnectionInfo, error)
	coreLogsProvider    func(int) []string
	version             string
	token       string
	events      []Event
	nextEvent   uint64
	eventCap    int
	eventsPath  string
	mode        string
	cloudMgr    *sitesync.Manager
	started     time.Time
	httpServers []*http.Server
	listeners   []net.Listener
}

type Options struct {
	StateDir      string
	PolicyPath    string
	EventsPath    string
	BearerToken   string
	EventCapacity int
	Reconciler    *reconciler.Reconciler
	Subscriptions *subscriptions.Manager
	BaseBundle    *policy.BaseBundle
	Probes        *prober.ProbePackage
	Health        *prober.HealthTable
	Ledger        *evidence.Ledger
	Mihomo        *reconciler.MihomoClient
	SlotPool      *prober.SlotPool
	Manifest      *compiler.Manifest
	RuleBundle    *rulebundle.Manager
	DirectCDN     *directcdn.Manager
	OnPolicyApply       func(context.Context, policy.PolicyDocumentV3) error
	OnSelect            func(context.Context, string, string, bool) error
	StatusOptions       func() ProjectionOptions
	ConnectionsProvider func(context.Context) ([]reconciler.ConnectionInfo, error)
	CoreLogsProvider    func(int) []string
	Version             string
	Mode          string
	Cloud         *sitesync.Manager
}

func NewServer(opts Options) (*Server, error) {
	if opts.StateDir == "" {
		opts.StateDir = os.TempDir()
	}
	if opts.PolicyPath == "" {
		opts.PolicyPath = filepath.Join(opts.StateDir, "policy.json")
	}
	eventsPath := opts.EventsPath
	if eventsPath == "" {
		eventsPath = filepath.Join(opts.StateDir, "events.json")
	}
	if opts.EventCapacity <= 0 {
		opts.EventCapacity = 256
	}
	if opts.Health == nil {
		opts.Health = prober.NewHealthTable()
	}
	ledger := opts.Ledger
	if ledger == nil {
		ledger = evidence.NewLedger("")
	}
	if opts.Probes == nil {
		if pkg, err := prober.LoadDefaultPackage(); err == nil {
			opts.Probes = &pkg
		}
	}
	if opts.Version == "" {
		opts.Version = "0.0.0-phase2"
	}
	cloudMgr := opts.Cloud
	if cloudMgr == nil {
		cloudMgr = sitesync.NewManager(sitesync.Options{StateDir: opts.StateDir})
	}
	s := &Server{
		store:      policy.NewStore(opts.PolicyPath),
		rec:        opts.Reconciler,
		subs:       opts.Subscriptions,
		base:       opts.BaseBundle,
		probes:     opts.Probes,
		health:     opts.Health,
		ledger:     ledger,
		mihomo:     opts.Mihomo,
		slotPool:   opts.SlotPool,
		manifest:   opts.Manifest,
		ruleBundle: opts.RuleBundle,
		directCDN:  opts.DirectCDN,
		onApply:             opts.OnPolicyApply,
		onSelect:            opts.OnSelect,
		statusOptions:       opts.StatusOptions,
		connectionsProvider: opts.ConnectionsProvider,
		coreLogsProvider:    opts.CoreLogsProvider,
		version:             opts.Version,
		token:      opts.BearerToken,
		eventCap:   opts.EventCapacity,
		eventsPath: eventsPath,
		mode:       opts.Mode,
		cloudMgr:   cloudMgr,
		started:    time.Now(),
	}
	if s.mode == "" {
		s.mode = "netfleet"
	}
	s.loadEventsLocked()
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

func (s *Server) SetLedger(l *evidence.Ledger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l == nil {
		l = evidence.NewLedger("")
	}
	s.ledger = l
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

func bearerTokenMatches(headerVal, expectedToken string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(headerVal, prefix) {
		return false
	}
	gotDigest := sha256.Sum256([]byte(headerVal[len(prefix):]))
	wantDigest := sha256.Sum256([]byte(expectedToken))
	return subtle.ConstantTimeCompare(gotDigest[:], wantDigest[:]) == 1
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && !bearerTokenMatches(r.Header.Get("Authorization"), s.token) {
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
	case r.Method == http.MethodGet && path == "logs":
		s.getLogs(w, r)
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
		s.autoRegion(w, r, parts[1])
	case r.Method == http.MethodPost && path == "service-cards":
		s.mutateServiceCard(w, r, "")
	case len(parts) == 2 && parts[0] == "service-cards" && r.Method == http.MethodPost:
		s.mutateServiceCard(w, r, parts[1])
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
		s.getCloud(w, r)
	case r.Method == http.MethodPost && (path == "cloud/enroll" || path == "cloud/site-sync"):
		s.postCloudEnroll(w, r)
	case r.Method == http.MethodPost && path == "cloud/bind":
		s.postCloudBind(w, r)
	case r.Method == http.MethodPost && path == "cloud/sync":
		s.postCloudSync(w, r)
	case r.Method == http.MethodPost && path == "cloud/adopt":
		s.postCloudAdopt(w, r)
	case r.Method == http.MethodPost && path == "cloud/disconnect":
		s.postCloudDisconnect(w, r)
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
	prevDisk, prevDiskRev, prevDiskErr := s.store.Read()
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
			var restoreErr error
			respRev := rev
			if prevDiskErr == nil {
				restoredRev, rerr := s.store.Write(prevDisk, rev)
				if rerr == nil {
					respRev = restoredRev
				} else {
					restoreErr = rerr
				}
			} else if errors.Is(prevDiskErr, os.ErrNotExist) {
				_, curDiskRev, curDiskErr := s.store.Read()
				if curDiskErr == nil && curDiskRev == rev {
					if rerr := os.Remove(s.store.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
						restoreErr = rerr
					} else {
						respRev = cur
					}
				} else if curDiskErr != nil && !errors.Is(curDiskErr, os.ErrNotExist) {
					restoreErr = curDiskErr
				}
			} else {
				respRev = prevDiskRev
			}
			if restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("rollback policy: %w", restoreErr))
			}
			write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &respRev, Error: err.Error()})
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
	rev := s.revision
	optFn := s.statusOptions
	s.mu.RUnlock()
	var opts ProjectionOptions
	if optFn != nil {
		opts = optFn()
	}
	result := s.BuildStatusSnapshot(opts)
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: result})
}

func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	limit := 120
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
			if limit > 400 {
				limit = 400
			}
		}
	}
	s.mu.RLock()
	logFn := s.coreLogsProvider
	s.mu.RUnlock()
	var lines []string
	if logFn != nil {
		lines = logFn(limit)
	}
	if lines == nil {
		lines = []string{}
	}
	write(w, http.StatusOK, Envelope{
		OK: true,
		Result: map[string]any{
			"lines": lines,
			"count": len(lines),
			"text":  strings.Join(lines, "\n"),
		},
	})
}

func (s *Server) getEvents(w http.ResponseWriter) {
	write(w, http.StatusOK, Envelope{OK: true, Result: s.EventsSnapshotData()})
}

func (s *Server) getConnections(w http.ResponseWriter, r *http.Request) {
	filter := map[string]string{}
	for _, k := range []string{"host", "ip", "rule", "proxy"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			filter[k] = v
		}
	}
	snap, err := s.ConnectionsSnapshotData(r.Context(), filter)
	if err != nil {
		write(w, http.StatusBadGateway, Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: snap})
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

func clonePolicyWithEgress(cur policy.PolicyDocumentV3, id string, eg policy.Egress) policy.PolicyDocumentV3 {
	next := cur
	next.Egresses = make(map[string]policy.Egress, len(cur.Egresses))
	for k, v := range cur.Egresses {
		next.Egresses[k] = v
	}
	next.Egresses[id] = eg
	return next
}

func (s *Server) selectRegion(w http.ResponseWriter, r *http.Request, id string) {
	var req SelectRegionRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Region == "" {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "region is required"})
		return
	}
	s.mu.RLock()
	e, ok := s.current.Egresses[id]
	_, rok := s.current.Regions[req.Region]
	cur := s.current
	s.mu.RUnlock()
	if !ok {
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "unknown egress"})
		return
	}
	if !rok {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "unknown region"})
		return
	}
	if e.Scope != nil && e.Scope.Regions != nil && !e.Scope.Regions.Allows(req.Region, true) {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "region not permitted by egress scope"})
		return
	}
	e.ManualRegion = req.Region
	e.Mode = "manual"
	next := clonePolicyWithEgress(cur, id, e)
	rev, err := s.store.Write(next, req.Revision)
	if err != nil {
		write(w, http.StatusConflict, Envelope{OK: false, Error: err.Error()})
		return
	}
	var selErr error
	if s.onSelect != nil {
		selErr = s.onSelect(r.Context(), id, req.Region, req.Reconnect)
	}
	s.SetPolicyState(next, rev)
	if selErr != nil {
		write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &rev, Error: selErr.Error()})
		return
	}
	s.emit("egress.selected", id, map[string]any{"region": req.Region})
	write(w, http.StatusOK, Envelope{OK: true, Revision: &rev, Result: map[string]any{"egress": id, "region": req.Region}})
}

func (s *Server) autoRegion(w http.ResponseWriter, r *http.Request, id string) {
	var req struct {
		Reconnect *bool  `json:"reconnect,omitempty"`
		Revision  string `json:"revision,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	s.mu.RLock()
	e, ok := s.current.Egresses[id]
	cur := s.current
	curRev := s.revision
	s.mu.RUnlock()
	if !ok {
		write(w, http.StatusNotFound, Envelope{OK: false, Error: "unknown egress"})
		return
	}
	expectedRev := curRev
	if req.Revision != "" {
		expectedRev = req.Revision
	}
	e.ManualRegion = ""
	e.Mode = "automatic"
	next := clonePolicyWithEgress(cur, id, e)
	rev, err := s.store.Write(next, expectedRev)
	if err != nil {
		write(w, http.StatusConflict, Envelope{OK: false, Error: err.Error()})
		return
	}
	reconn := req.Reconnect != nil && *req.Reconnect
	var selErr error
	if s.onSelect != nil {
		selErr = s.onSelect(r.Context(), id, "", reconn)
	}
	s.SetPolicyState(next, rev)
	if selErr != nil {
		write(w, http.StatusBadGateway, Envelope{OK: false, Revision: &rev, Error: selErr.Error()})
		return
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
	write(w, http.StatusOK, Envelope{OK: true, Result: s.ExecuteProbes(r.Context(), req.Service, req.ProbeIDs)})
}

func (s *Server) getExtensions(w http.ResponseWriter) {
	s.mu.RLock()
	probes := s.probes
	base := s.base
	rb := s.ruleBundle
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
	if rb != nil {
		out["rule_bundle"] = rb.StatusSnapshot()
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

func (s *Server) CloudManager() *sitesync.Manager {
	return s.cloudMgr
}

func (s *Server) getCloud(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, Envelope{OK: true, Result: s.cloudMgr.Status(r.Context())})
}

func (s *Server) postCloudEnroll(w http.ResponseWriter, r *http.Request) {
	var req sitesync.EnrollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "invalid_enroll_params"})
		return
	}
	res, err := s.cloudMgr.Enroll(r.Context(), req)
	if err != nil {
		write(w, cloudErrorStatus(err), Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: res})
}

func (s *Server) postCloudBind(w http.ResponseWriter, r *http.Request) {
	var req sitesync.BindRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		write(w, http.StatusBadRequest, Envelope{OK: false, Error: "invalid_enroll_params"})
		return
	}
	res, err := s.cloudMgr.Bind(r.Context(), req)
	if err != nil {
		write(w, cloudErrorStatus(err), Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: res})
}

func (s *Server) postCloudSync(w http.ResponseWriter, r *http.Request) {
	res, err := s.cloudMgr.SyncOnce(r.Context())
	if err != nil {
		write(w, cloudErrorStatus(err), Envelope{OK: false, Error: err.Error(), Result: res})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: map[string]any{"sync": res, "status": s.cloudMgr.Status(r.Context())}})
}

func (s *Server) postCloudAdopt(w http.ResponseWriter, r *http.Request) {
	res, err := s.cloudMgr.Adopt(r.Context())
	if err != nil {
		write(w, cloudErrorStatus(err), Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: res})
}

func (s *Server) postCloudDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.cloudMgr.Disconnect(r.Context()); err != nil {
		write(w, http.StatusInternalServerError, Envelope{OK: false, Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Envelope{OK: true, Result: s.cloudMgr.Status(r.Context())})
}

func cloudErrorStatus(err error) int {
	switch err.Error() {
	case "enroll_unauthorized":
		return http.StatusUnauthorized
	case "service_not_entitled", "enroll_forbidden":
		return http.StatusForbidden
	case "site_conflict":
		return http.StatusConflict
	case "rate_limited":
		return http.StatusTooManyRequests
	case "cloud_discovery_unreachable", "cloud_unreachable", "heartbeat_failed", "adopt_failed":
		return http.StatusBadGateway
	default:
		return http.StatusBadRequest
	}
}

func (s *Server) emit(kind, msg string, detail any) {
	s.EmitDecisionEvent(Event{
		Action:  kind,
		Kind:    kind,
		Message: msg,
		Detail:  detail,
	})
}

func detailString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if str, isStr := v.(string); isStr && strings.TrimSpace(str) != "" {
				return strings.TrimSpace(str)
			}
		}
	}
	return ""
}

func normalizeDecisionEvent(ev Event) Event {
	if ev.Kind == "" {
		ev.Kind = ev.Action
	}
	if ev.Action == "" {
		ev.Action = ev.Kind
	}
	detailMap, _ := ev.Detail.(map[string]any)
	if ev.EgressID == "" {
		ev.EgressID = detailString(detailMap, "egress_id", "egress")
		if ev.EgressID == "" && (ev.Action == "egress.selected" || ev.Action == "egress.auto") && strings.TrimSpace(ev.Message) != "" {
			ev.EgressID = strings.TrimSpace(ev.Message)
		}
	}
	if ev.ServiceID == "" {
		ev.ServiceID = detailString(detailMap, "service_id", "service")
	}
	if ev.RegionID == "" {
		ev.RegionID = detailString(detailMap, "region_id", "region")
	}
	if ev.ProviderID == "" {
		ev.ProviderID = detailString(detailMap, "provider_id", "provider")
	}
	if ev.Leaf == "" {
		ev.Leaf = detailString(detailMap, "leaf")
	}
	if strings.HasPrefix(ev.Leaf, "[") {
		if closeIdx := strings.Index(ev.Leaf, "] "); closeIdx > 1 {
			if ev.ProviderID == "" {
				ev.ProviderID = strings.TrimSpace(ev.Leaf[1:closeIdx])
			}
			ev.Leaf = strings.TrimSpace(ev.Leaf[closeIdx+2:])
		}
	}
	if ev.Trigger == "" {
		ev.Trigger = detailString(detailMap, "trigger")
	}
	if ev.Error == "" {
		ev.Error = detailString(detailMap, "error")
	}
	if ev.OK == nil {
		okVal := ev.Error == "" && !strings.HasSuffix(ev.Action, "_failed") && !strings.HasSuffix(ev.Action, ".failed")
		ev.OK = &okVal
	}
	if ev.Initiator == "" {
		switch ev.Action {
		case "egress.failover", "runtime.post_upgrade_recompiled", "runtime.post_upgrade_recompile_failed",
			"runtime.recovery_triggered", "runtime.recovery_failed", "service_card.expired":
			ev.Initiator = "supervisor"
		case "egress.selected", "egress.auto", "service_card.updated", "network.updated", "policy.updated",
			"runtime.enabled", "runtime.disabled", "upgrade.started", "subscriptions.refreshed",
			"extensions.updated", "mode.changed", "runtime.reload_failed":
			ev.Initiator = "manual"
		}
	}
	if ev.Reason == "" {
		switch ev.Action {
		case "egress.selected":
			ev.Reason = "手动指定出口地区"
		case "egress.auto":
			ev.Reason = "恢复自动选优"
		case "service_card.updated":
			act := detailString(detailMap, "activation")
			switch act {
			case "temporary":
				ev.Reason = "启用临时独立分流"
			case "permanent":
				ev.Reason = "启用常驻独立分流"
			case "follow_trunk":
				ev.Reason = "恢复跟随默认通道"
			default:
				ev.Reason = "更新业务分流规则"
			}
		default:
			msg := strings.TrimSpace(ev.Message)
			if msg != "" && msg != ev.EgressID {
				ev.Reason = msg
			}
		}
	}
	return ev
}

func (s *Server) EmitDecisionEvent(ev Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextEvent++
	ev.ID = s.nextEvent
	if ev.At <= 0 {
		ev.At = time.Now().Unix()
	}
	ev = normalizeDecisionEvent(ev)
	s.events = append(s.events, ev)
	if len(s.events) > s.eventCap {
		s.events = s.events[len(s.events)-s.eventCap:]
	}
	s.persistEventsLocked()
}

type persistedEvents struct {
	Events []Event `json:"events"`
	NextID uint64  `json:"next_id"`
}

func (s *Server) loadEventsLocked() {
	if s.eventsPath == "" {
		return
	}
	raw, err := os.ReadFile(s.eventsPath)
	if err != nil {
		return
	}
	var saved persistedEvents
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	if len(saved.Events) > s.eventCap {
		saved.Events = saved.Events[len(saved.Events)-s.eventCap:]
	}
	for i := range saved.Events {
		saved.Events[i] = normalizeDecisionEvent(saved.Events[i])
	}
	s.events = saved.Events
	s.nextEvent = saved.NextID
	for _, ev := range s.events {
		if ev.ID > s.nextEvent {
			s.nextEvent = ev.ID
		}
	}
}

func (s *Server) persistEventsLocked() {
	if s.eventsPath == "" {
		return
	}
	b, err := json.Marshal(persistedEvents{Events: s.events, NextID: s.nextEvent})
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.eventsPath), 0o700)
	tmp := s.eventsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		_ = os.Rename(tmp, s.eventsPath)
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
