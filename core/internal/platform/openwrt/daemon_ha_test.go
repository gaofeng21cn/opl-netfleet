package openwrt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

func newTestDaemonForHA(t *testing.T, ctrl *httptest.Server) *Daemon {
	t.Helper()
	root := t.TempDir()
	stateRoot := filepath.Join(root, "etc", "opl-netfleet")
	runDir := filepath.Join(stateRoot, "native", "run")
	stateDir := filepath.Join(stateRoot, "native", "state")
	for _, dir := range []string{
		stateRoot,
		filepath.Join(stateRoot, "policy-sources"),
		filepath.Join(stateRoot, "subscriptions"),
		runDir,
		stateDir,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "backend.json"), []byte(`{"kind":"native-mihomo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "policy-sources", "base-v2.json"), []byte(`{"schema":"opl-netfleet-base.v2","services":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	p := policy.PolicyDocumentV3{
		SchemaVersion:   3,
		Main:            policy.Main{Target: "openwrt", Enabled: true},
		PolicySource:    policy.PolicySource{Kind: "bundle", Ref: "bundle:base-v2"},
		RecoveryProfile: policy.RecoveryProfile{Ref: "file:Original.json"},
		Providers: map[string]policy.Provider{
			"p1": {Section: "p1", Billing: "subscription", Role: "primary", Enabled: true},
		},
		Regions: map[string]policy.Region{
			"tw": {DisplayName: "台湾", Mode: "automatic"},
		},
		Egresses: map[string]policy.Egress{
			"overseas": {DisplayName: "海外加速", Enabled: true, Mode: "automatic"},
		},
		Automation: policy.Automation{
			Enabled:             true,
			RuntimeGraceSeconds: 45,
		},
	}
	store := policy.NewStore(filepath.Join(stateRoot, "policy.json"))
	if _, err := store.Write(p, ""); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		return nil, nil
	}}
	gwCfg := DefaultGatewayConfig()
	gwCfg.StateRoot = stateRoot
	gwCfg.NativeRoot = filepath.Join(stateRoot, "native")
	gwCfg.RunDir = runDir
	gwCfg.StateDir = stateDir
	gwCfg.BackendFile = filepath.Join(stateRoot, "backend.json")
	gwCfg.Runner = runner

	sockPath := filepath.Join(t.TempDir(), "daemon.sock")
	d, err := NewDaemon(DaemonOptions{
		Version:             "0.9.67-test",
		StateDir:            stateRoot,
		SocketPath:          sockPath,
		DirectCDNAddr:       "127.0.0.1:0",
		HealthCheckInterval: 10 * time.Millisecond,
		GatewayCfg:          &gwCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ctrl != nil {
		mclient := &reconciler.MihomoClient{BaseURL: ctrl.URL, Client: ctrl.Client()}
		d.rec.SetClient(mclient)
		d.apiSrv.SetMihomoClient(mclient)
	}
	t.Cleanup(func() {
		if d.directCDN != nil {
			d.directCDN.StopAndCleanup()
		}
		if d.rec != nil {
			d.rec.Close()
		}
	})
	return d
}

func TestDaemonLockSplitNonBlockingAndDisableCancelsCycle(t *testing.T) {
	d := newTestDaemonForHA(t, nil)

	cycleStarted := make(chan struct{})
	cycleCanceled := make(chan struct{})
	var bgErr error
	var bgDone sync.WaitGroup
	bgDone.Add(1)
	go func() {
		defer bgDone.Done()
		bgErr = d.runBackground(context.Background(), func(cycle context.Context, gen uint64) error {
			close(cycleStarted)
			<-cycle.Done()
			close(cycleCanceled)
			// Simulate late commit rejection after disable bumps generation.
			return d.commitGeneration(gen)
		})
	}()

	select {
	case <-cycleStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background cycle did not start")
	}

	// Read-only RPC must NOT block while bgMu is held by slow background I/O.
	statusDone := make(chan error, 1)
	go func() {
		_, err := d.DispatchRPC(context.Background(), "status", nil)
		statusDone <- err
	}()
	select {
	case err := <-statusDone:
		if err != nil {
			t.Fatalf("status RPC failed while background busy: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("status RPC blocked behind bgMu slow operation")
	}

	// disableAction cancels the active cycle, bumps generation, and releases cleanly.
	genBefore := d.currentGeneration()
	res, err := d.disableAction(context.Background())
	if err != nil {
		t.Fatalf("disableAction failed: %v", err)
	}
	if res["disabled"] != true {
		t.Fatalf("unexpected disable result: %v", res)
	}
	if d.currentGeneration() <= genBefore {
		t.Fatalf("expected generation increment on disable, before=%d after=%d", genBefore, d.currentGeneration())
	}

	select {
	case <-cycleCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("disableAction did not cancel in-flight background cycle")
	}
	bgDone.Wait()
	if bgErr == nil {
		t.Fatalf("expected canceled/stale generation error from interrupted background cycle")
	}

	// Verify runBackground remains operational for subsequent loop iterations after disableAction.
	var secondGen uint64
	if err := d.runBackground(context.Background(), func(_ context.Context, gen uint64) error {
		secondGen = gen
		return nil
	}); err != nil {
		t.Fatalf("subsequent runBackground after disable failed: %v", err)
	}
	if secondGen != d.currentGeneration() {
		t.Fatalf("expected generation %d, got %d", d.currentGeneration(), secondGen)
	}
}

func TestDaemonActiveNodeHealthWatchdogConsecutiveFailures(t *testing.T) {
	d := newTestDaemonForHA(t, nil)

	leaf := compiler.NodeName("p1", "TW 01")
	d.manifest = &compiler.Manifest{
		Schema:  "opl-netfleet-manifest.v3",
		Version: 3,
		Nodes: []compiler.ManifestNode{
			{ProviderID: "p1", Name: "TW 01", UID: "p1:tw-01", RegionID: "tw", Role: "primary"},
		},
	}
	if err := d.rec.SetRuntimeState(context.Background(), true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID:           "ru-overseas",
		EgressID:     "overseas",
		RegionID:     "tw",
		SelectedLeaf: leaf,
		DataPath:     "preferred",
	}}); err != nil {
		t.Fatal(err)
	}

	var probeAlive atomic.Bool
	probeAlive.Store(false)
	d.healthProbe = func(_ context.Context, nodes []prober.Node) (map[string]bool, error) {
		out := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			out[compiler.NodeName(n.ProviderID, n.Name)] = probeAlive.Load()
		}
		return out, nil
	}
	var reselectMu sync.Mutex
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselectMu.Lock()
		reselected = append(reselected, egressID)
		reselectMu.Unlock()
		return nil
	}
	now := time.Unix(1700000000, 0)
	d.healthNow = func() time.Time { return now }

	// Tick 1: single transient failure -> streak=1, no failover yet.
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeHealth(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	if len(reselected) != 0 {
		t.Fatalf("single transient failure must not trigger failover: %v", reselected)
	}

	// Tick 2: healthy recovery -> streak resets to 0.
	probeAlive.Store(true)
	now = now.Add(45 * time.Second)
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeHealth(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	if d.healthStreaks[healthStreakKey("overseas", leaf)] != 0 {
		t.Fatalf("expected streak reset on healthy probe, got %d", d.healthStreaks[healthStreakKey("overseas", leaf)])
	}

	// Ticks 3 & 4: two consecutive failures -> targeted failover + egress.failover event.
	probeAlive.Store(false)
	now = now.Add(45 * time.Second)
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeHealth(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	if len(reselected) != 0 {
		t.Fatalf("first consecutive failure after reset must not trigger failover yet")
	}
	now = now.Add(45 * time.Second)
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeHealth(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	reselectMu.Lock()
	gotReselected := append([]string(nil), reselected...)
	reselectMu.Unlock()
	if len(gotReselected) != 1 || gotReselected[0] != "overseas" {
		t.Fatalf("expected targeted failover for overseas after 2 consecutive failures, got %v", gotReselected)
	}
	if !d.health.IsDegraded("p1:tw-01", now) || d.health.EffectiveFail("p1:tw-01", now) < 0.50 {
		t.Fatalf("expected evicted active leaf to be explicitly demoted (fail_eff >= 0.50), got %.3f", d.health.EffectiveFail("p1:tw-01", now))
	}

	events := d.apiSrv.EventsPayload(nil)
	foundFailoverEvent := false
	for _, ev := range events.Events {
		if ev.Kind == "egress.failover" || ev.Action == "egress.failover" {
			foundFailoverEvent = true
			break
		}
	}
	if !foundFailoverEvent {
		t.Fatalf("expected egress.failover event after consecutive health failures, got %+v", events.Events)
	}
}

func countEventsByName(d *Daemon, name string) int {
	n := 0
	for _, ev := range d.apiSrv.EventsPayload(nil).Events {
		if ev.Kind == name || ev.Action == name {
			n++
		}
	}
	return n
}

func TestDaemonRuntimeGraceContinuousUnhealthyTriggersRecoveryOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d := newTestDaemonForHA(t, srv)
	p, _, err := d.store.Read()
	if err != nil {
		t.Fatal(err)
	}

	var ready atomic.Bool
	ready.Store(false)
	d.runtimeReady = func(context.Context) (bool, error) {
		return ready.Load(), nil
	}
	curNow := time.Unix(1700001000, 0)
	d.runtimeNow = func() time.Time { return curNow }

	// t=0s & t=30s !Ready (< 45s grace), followed by Ready at t=35s -> no recovery.
	for _, step := range []struct {
		at    time.Duration
		ready bool
	}{
		{0, false},
		{30 * time.Second, false},
		{35 * time.Second, true},
	} {
		curNow = time.Unix(1700001000, 0).Add(step.at)
		ready.Store(step.ready)
		if err := d.checkRuntimeHealth(context.Background(), d.currentGeneration(), p); err != nil {
			t.Fatal(err)
		}
	}
	if countEventsByName(d, "runtime.recovery_triggered") != 0 {
		t.Fatalf("transient !Ready must not trigger recovery: %+v", d.apiSrv.EventsPayload(nil).Events)
	}

	// Continuous !Ready starting at t=40s -> triggers exactly once at t=85s (45s elapsed).
	ready.Store(false)
	curNow = time.Unix(1700001000, 0).Add(40 * time.Second)
	if err := d.checkRuntimeHealth(context.Background(), d.currentGeneration(), p); err != nil {
		t.Fatal(err)
	}
	curNow = time.Unix(1700001000, 0).Add(70 * time.Second)
	if err := d.checkRuntimeHealth(context.Background(), d.currentGeneration(), p); err != nil {
		t.Fatal(err)
	}
	if countEventsByName(d, "runtime.recovery_triggered") != 0 {
		t.Fatalf("recovery triggered early at 30s < 45s grace")
	}

	curNow = time.Unix(1700001000, 0).Add(85 * time.Second)
	_ = d.checkRuntimeHealth(context.Background(), d.currentGeneration(), p)

	if got := countEventsByName(d, "runtime.recovery_triggered"); got != 1 {
		t.Fatalf("expected exactly 1 runtime.recovery_triggered event at >=45s grace, got %d (events=%+v)", got, d.apiSrv.EventsPayload(nil).Events)
	}

	// Further !Ready checks within cooldown do not trigger duplicate recovery storms.
	curNow = time.Unix(1700001000, 0).Add(100 * time.Second)
	_ = d.checkRuntimeHealth(context.Background(), d.currentGeneration(), p)
	if got := countEventsByName(d, "runtime.recovery_triggered"); got != 1 {
		t.Fatalf("expected cooldown to suppress duplicate recovery triggers, got %d", got)
	}
}

func TestDaemonBypassFWMarkDefaultsAndExplicitOverride(t *testing.T) {
	d := newTestDaemonForHA(t, nil)

	var bypassVal string
	d.plat.Gateway.cfg.Runner = &fakeRunner{fn: func(name string, args ...string) ([]byte, error) {
		if len(args) >= 3 && args[0] == "-q" && args[1] == "get" && args[2] == "netfleet.proxy.bypass_fwmark" {
			if bypassVal == "" {
				return nil, os.ErrNotExist
			}
			return []byte(bypassVal + "\n"), nil
		}
		return nil, nil
	}}

	if got := d.bypassFWMark(); got != "0x20000000" {
		t.Fatalf("expected default direct-cdn bypass mark 0x20000000, got %q", got)
	}

	bypassVal = "0x40000000/0x40000000 0x10"
	if got := d.bypassFWMark(); got != "0x40000000/0x40000000" {
		t.Fatalf("expected first explicit bypass_fwmark token, got %q", got)
	}
}

func TestDaemonActiveQualificationDenialTriggersTargetedFailoverAndCooldown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"v1.19.30"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d := newTestDaemonForHA(t, srv)
	leaf := "[p1] jp-08"
	d.manifest = &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "p1:jp-08", ProviderID: "p1", Name: "jp-08", RegionID: "jp", Role: "primary"},
		},
		RouteUnits: []compiler.RouteUnit{
			{ID: "ru-gemini", EgressID: "gemini", Name: "Gemini", Group: "Gemini", RequiredProbeIDs: []string{"ai-gemini"}},
		},
	}
	if err := d.rec.SetRoutes(context.Background(), []reconciler.RouteState{{
		ID:           "ru-gemini",
		EgressID:     "gemini",
		Name:         "Gemini",
		ProviderID:   "p1",
		RegionID:     "jp",
		SelectedLeaf: leaf,
		DataPath:     "preferred",
		State:        "normal",
	}}); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1700005000, 0)
	d.healthNow = func() time.Time { return now }

	var reselectMu sync.Mutex
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselectMu.Lock()
		reselected = append(reselected, egressID)
		reselectMu.Unlock()
		return nil
	}
	d.qualCheckFn = func(context.Context, uint64) ([]reconciler.ActiveQualificationDenial, error) {
		return []reconciler.ActiveQualificationDenial{{
			EgressID:   "gemini",
			Leaf:       leaf,
			NodeUID:    "p1:jp-08",
			ProviderID: "p1",
			RegionID:   "jp",
			ProbeID:    "ai-gemini",
			Reason:     "gemini_location_restricted",
		}}, nil
	}

	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeQualification(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	reselectMu.Lock()
	got := append([]string(nil), reselected...)
	reselectMu.Unlock()
	if len(got) != 1 || got[0] != "gemini" {
		t.Fatalf("expected targeted failover for gemini, got %v", got)
	}

	// Transport NodeStability must remain clean so other egresses (e.g. overseas) are not penalized.
	if d.health.EffectiveFail("p1:jp-08", now) > 0 {
		t.Fatalf("service geo denial must not penalize global transport FailEWMA, got %.3f", d.health.EffectiveFail("p1:jp-08", now))
	}

	// Repeat call inside 60s healthCooldown must be suppressed.
	now = now.Add(20 * time.Second)
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeQualification(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	reselectMu.Lock()
	gotLen := len(reselected)
	reselectMu.Unlock()
	if gotLen != 1 {
		t.Fatalf("expected cooldown to suppress duplicate qualification failover, got %d calls", gotLen)
	}

	foundTrigger := false
	for _, ev := range d.apiSrv.EventsPayload(nil).Events {
		if ev.Kind == "egress.failover" || ev.Action == "egress.failover" {
			if det, ok := ev.Detail.(map[string]any); ok && det["trigger"] == "qualification_denied" {
				foundTrigger = true
				break
			}
		}
	}
	if !foundTrigger {
		t.Fatalf("expected egress.failover event with trigger=qualification_denied, got %+v", d.apiSrv.EventsPayload(nil).Events)
	}
}

func TestDaemonActiveQualificationUnknownExceededPenalizesNodeAndProvider(t *testing.T) {
	d := newTestDaemonForHA(t, nil)
	leaf := "[p1] jp-09"
	d.manifest = &compiler.Manifest{
		Nodes: []compiler.ManifestNode{
			{UID: "p1:jp-09", ProviderID: "p1", Name: "jp-09", RegionID: "jp", Role: "primary"},
		},
	}
	now := time.Unix(1700006000, 0)
	d.healthNow = func() time.Time { return now }
	var reselected []string
	d.healthReselect = func(_ context.Context, _ uint64, egressID string) error {
		reselected = append(reselected, egressID)
		return nil
	}
	d.qualCheckFn = func(context.Context, uint64) ([]reconciler.ActiveQualificationDenial, error) {
		return []reconciler.ActiveQualificationDenial{{
			EgressID:        "gmail",
			Leaf:            leaf,
			NodeUID:         "p1:jp-09",
			ProviderID:      "p1",
			RegionID:        "jp",
			ProbeID:         "gmail-smtp",
			Reason:          "smtp_timeout",
			UnknownExceeded: true,
		}}, nil
	}
	if err := d.runBackground(context.Background(), func(ctx context.Context, gen uint64) error {
		return d.checkActiveNodeQualification(ctx, gen)
	}); err != nil {
		t.Fatal(err)
	}
	if len(reselected) != 1 || reselected[0] != "gmail" {
		t.Fatalf("expected targeted failover for gmail, got %v", reselected)
	}
	if got := d.health.EffectiveFail("p1:jp-09", now); got < 0.50 {
		t.Fatalf("expected UnknownExceeded qualification eviction to call ObserveFailoverWithProvider (fail_eff >= 0.50), got %.3f", got)
	}
}
