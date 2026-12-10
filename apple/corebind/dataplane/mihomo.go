package dataplane

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/appletunnel"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/common/observable"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/component/process"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	LC "github.com/metacubex/mihomo/listener/config"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"golang.org/x/sys/unix"
)

// Options configures the embedded Mihomo in-process dataplane.
type Options struct {
	HomeDir            string
	DisableProcessScan bool
	DefaultTUNStack    string
}

const maxCoreLogLines = 200

// MihomoDataplane implements appletunnel.Dataplane, DelayMeasurer, TrafficProvider,
// ConnectionsReader, LogReader, TUNController, TUNStatusProvider, and Shutdowner
// directly against the embedded Mihomo Go runtime.
type MihomoDataplane struct {
	mu             sync.Mutex
	homeDir        string
	opts           Options
	tunOpts        appletunnel.TUNOptions
	lastRawJSON    []byte
	lastAppliedSHA [32]byte
	hasApplied     bool
	lastTunErr     string
	closed         bool

	logMu         sync.Mutex
	logs          []string
	lastTunLogErr string
	logSub        observable.Subscription[log.Event]
	stopLogs      chan struct{}
}

// NewMihomoDataplane initializes the global Mihomo runtime context inside homeDir.
func NewMihomoDataplane(opts Options) (*MihomoDataplane, error) {
	if strings.TrimSpace(opts.HomeDir) == "" {
		return nil, errors.New("mihomo home_dir is required")
	}
	if err := os.MkdirAll(opts.HomeDir, 0o700); err != nil {
		return nil, err
	}
	if opts.DefaultTUNStack == "" {
		opts.DefaultTUNStack = "gvisor"
	}

	C.SetHomeDir(opts.HomeDir)
	C.SetConfig(filepath.Join(opts.HomeDir, "mihomo-runtime.yaml"))
	log.SetLevel(log.INFO)
	if opts.DisableProcessScan {
		tunnel.SetFindProcessMode(process.FindProcessOff)
	}

	dp := &MihomoDataplane{
		homeDir:  opts.HomeDir,
		opts:     opts,
		logSub:   log.Subscribe(),
		stopLogs: make(chan struct{}),
	}
	go dp.drainLogs()
	return dp, nil
}

func (m *MihomoDataplane) drainLogs() {
	for {
		select {
		case <-m.stopLogs:
			return
		case ev, ok := <-m.logSub:
			if !ok {
				return
			}
			line := fmt.Sprintf("[%s] [%s] %s", time.Now().Format("15:04:05"), strings.ToUpper(ev.Type()), ev.Payload)
			m.logMu.Lock()
			m.logs = append(m.logs, line)
			if len(m.logs) > maxCoreLogLines {
				m.logs = append([]string(nil), m.logs[len(m.logs)-maxCoreLogLines:]...)
			}
			if (ev.LogLevel == log.ERROR || ev.LogLevel == log.WARNING) && strings.Contains(strings.ToLower(ev.Payload), "tun") {
				m.lastTunLogErr = ev.Payload
			}
			m.logMu.Unlock()
		}
	}
}

// ReadLogs returns up to limit recent log lines from the embedded Mihomo core.
func (m *MihomoDataplane) ReadLogs(limit int) []string {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	if len(m.logs) == 0 {
		return []string{}
	}
	if limit <= 0 || limit >= len(m.logs) {
		return append([]string(nil), m.logs...)
	}
	return append([]string(nil), m.logs[len(m.logs)-limit:]...)
}

// ConfigureTUN updates the Darwin utun file descriptor or stack overlay and
// hot-applies it if a compiled NetFleet topology is already active.
func (m *MihomoDataplane) ConfigureTUN(opts appletunnel.TUNOptions) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("mihomo dataplane closed")
	}
	m.tunOpts = opts
	raw := append([]byte(nil), m.lastRawJSON...)
	m.mu.Unlock()

	if !opts.Enable {
		listener.ReCreateTun(LC.Tun{Enable: false}, tunnel.Tunnel)
		return nil
	}
	if len(raw) > 0 {
		return m.ApplyConfig(raw)
	}
	return nil
}

// ApplyConfig overlays any active Darwin utun descriptor onto rawJSON, parses the
// compiled NetFleet configuration in memory, and hot-applies it to Mihomo.
func (m *MihomoDataplane) ApplyConfig(rawJSON []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("mihomo dataplane closed")
	}

	var cfgMap map[string]any
	if err := json.Unmarshal(rawJSON, &cfgMap); err != nil {
		return fmt.Errorf("decode compiled json: %w", err)
	}
	m.lastRawJSON = append([]byte(nil), rawJSON...)

	if m.tunOpts.Enable {
		stack := strings.TrimSpace(m.tunOpts.Stack)
		if stack == "" {
			stack = m.opts.DefaultTUNStack
		}
		mtu := m.tunOpts.MTU
		if mtu <= 0 {
			mtu = 1500
		}
		hijack := m.tunOpts.DNSHijack
		if len(hijack) == 0 {
			hijack = []string{"any:53", "tcp://any:53"}
		}
		tunMap := map[string]any{
			"enable":                true,
			"stack":                 stack,
			"mtu":                   mtu,
			"dns-hijack":            hijack,
			"auto-route":            false,
			"auto-detect-interface": false,
			"recvmsgx":              false,
			"sendmsgx":              false,
		}
		if m.tunOpts.FileDescriptor > 0 {
			tunMap["file-descriptor"] = m.tunOpts.FileDescriptor
			if strings.TrimSpace(m.tunOpts.Device) != "" {
				tunMap["device"] = strings.TrimSpace(m.tunOpts.Device)
			} else {
				tunMap["device"] = "utun-netfleet"
			}
		} else if strings.TrimSpace(m.tunOpts.Device) != "" {
			tunMap["device"] = strings.TrimSpace(m.tunOpts.Device)
		}
		cfgMap["tun"] = tunMap
	}

	canonicalBytes, err := json.Marshal(cfgMap)
	if err != nil {
		return err
	}
	nextSHA := sha256.Sum256(canonicalBytes)
	if m.hasApplied && nextSHA == m.lastAppliedSHA && (!m.tunOpts.Enable || listener.GetTunConf().Enable) {
		return nil
	}

	dupFD := -1
	effectiveBytes := canonicalBytes
	if m.tunOpts.Enable && m.tunOpts.FileDescriptor > 0 {
		dupFD, err = unix.Dup(m.tunOpts.FileDescriptor)
		if err != nil {
			return fmt.Errorf("dup tun fd %d: %w", m.tunOpts.FileDescriptor, err)
		}
		unix.CloseOnExec(dupFD)
		if tunMap, ok := cfgMap["tun"].(map[string]any); ok {
			tunMap["file-descriptor"] = dupFD
			effectiveBytes, err = json.Marshal(cfgMap)
			if err != nil {
				_ = unix.Close(dupFD)
				return err
			}
		}
	}

	// Under iOS 50 MB Jetsam constraints, release previous rule/provider tries before
	// decoding a new batch of .mrs zstd rulesets so two full copies never coexist in RAM.
	if m.hasApplied && m.opts.DisableProcessScan {
		tunnel.UpdateRules(nil, nil, nil)
		runtime.GC()
		debug.FreeOSMemory()
	}
	parsed, err := executor.ParseWithBytes(effectiveBytes)
	if err != nil {
		if dupFD >= 0 {
			_ = unix.Close(dupFD)
		}
		return fmt.Errorf("mihomo parse failed: %w", err)
	}
	if m.tunOpts.Enable {
		// Executor respects config log-level when resetting log level; keep INFO in embedded mobile mode if unset.
		if m.opts.DisableProcessScan && parsed.General.LogLevel > log.INFO {
			parsed.General.LogLevel = log.INFO
		}
	}
	m.logMu.Lock()
	m.lastTunLogErr = ""
	m.logMu.Unlock()

	executor.ApplyConfig(parsed, true)
	for _, prov := range tunnel.Providers() {
		if prov != nil && len(prov.Proxies()) == 0 {
			_ = prov.Initial()
		}
	}
	tunnel.OnRunning()

	if m.tunOpts.Enable && !listener.GetTunConf().Enable {
		// Give async log subscriber a brief beat to capture the ReCreateTun error line.
		time.Sleep(5 * time.Millisecond)
		m.logMu.Lock()
		tunDetail := m.lastTunLogErr
		m.logMu.Unlock()
		if tunDetail == "" {
			tunDetail = "mihomo tun listener did not stay enabled"
		}
		m.lastTunErr = tunDetail
		return fmt.Errorf("tun startup failed: %s", tunDetail)
	}
	m.lastTunErr = ""
	m.lastAppliedSHA = nextSHA
	m.hasApplied = true
	if m.opts.DisableProcessScan {
		runtime.GC()
		debug.FreeOSMemory()
	}
	return nil
}

func lookupProxy(name string) C.Proxy {
	if p, ok := tunnel.Proxies()[name]; ok && p != nil {
		return p
	}
	for _, prov := range tunnel.Providers() {
		if prov == nil {
			continue
		}
		if len(prov.Proxies()) == 0 {
			_ = prov.Initial()
		}
		for _, p := range prov.Proxies() {
			if p != nil && p.Name() == name {
				return p
			}
		}
	}
	return nil
}

// SelectGroup switches an outbound selector group in memory without HTTP REST IPC.
func (m *MihomoDataplane) SelectGroup(group, target string) error {
	p := lookupProxy(group)
	if p == nil {
		return fmt.Errorf("proxy group %q not found", group)
	}
	sel, ok := p.Adapter().(outboundgroup.SelectAble)
	if !ok {
		return fmt.Errorf("proxy %q is not selectable", group)
	}
	return sel.Set(target)
}

// CurrentSelection returns the active leaf name of a selector group for inspection/testing.
func (m *MihomoDataplane) CurrentSelection(group string) string {
	p := lookupProxy(group)
	if p == nil {
		return ""
	}
	if nower, ok := p.Adapter().(interface{ Now() string }); ok {
		return nower.Now()
	}
	if unwrapped := p.Unwrap(nil, false); unwrapped != nil {
		return unwrapped.Name()
	}
	return ""
}

// MeasureNodeDelay runs an in-process URLTest directly against nodeName (supporting
// both inline proxies and file-backed proxy-providers) without opening local TCP ports.
func (m *MihomoDataplane) MeasureNodeDelay(ctx context.Context, nodeName, targetURL string, timeoutMS int) (int, error) {
	p := lookupProxy(nodeName)
	if p == nil {
		return 0, fmt.Errorf("proxy node %q not found", nodeName)
	}
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()

	expectedSpec := "200-299"
	if strings.Contains(strings.ToLower(targetURL), "generate_204") {
		expectedSpec = "204"
	}
	expected, _ := utils.NewUnsignedRanges[uint16](expectedSpec)
	delay, err := p.URLTest(tctx, targetURL, expected)
	if err != nil {
		return 0, err
	}
	if !p.AliveForTestUrl(targetURL) {
		return 0, fmt.Errorf("delay probe status mismatch for %s (expected %s)", targetURL, expectedSpec)
	}
	if delay == 0 {
		return 1, nil
	}
	return int(delay), nil
}

// CloseGroupConnections evicts active connections traversing group that are not
// routed through keepLeaf.
func (m *MihomoDataplane) CloseGroupConnections(group, keepLeaf string) (int, error) {
	if strings.TrimSpace(group) == "" || statistic.DefaultManager == nil {
		return 0, nil
	}
	var toClose []statistic.Tracker
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		info := c.Info()
		if info == nil {
			return true
		}
		inGroup := false
		onKeep := false
		for _, link := range info.Chain {
			if link == group {
				inGroup = true
			}
			if keepLeaf != "" && link == keepLeaf {
				onKeep = true
			}
		}
		if inGroup && (keepLeaf == "" || !onKeep) {
			toClose = append(toClose, c)
		}
		return true
	})
	for _, tr := range toClose {
		_ = tr.Close()
	}
	return len(toClose), nil
}

// CloseAll closes all active tracked proxy sessions (e.g. on Wi-Fi <-> cellular handover).
func (m *MihomoDataplane) CloseAll() error {
	if statistic.DefaultManager == nil {
		return nil
	}
	var all []statistic.Tracker
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		all = append(all, c)
		return true
	})
	for _, tr := range all {
		_ = tr.Close()
	}
	return nil
}

// ReadTraffic snapshots total and instantaneous byte rates plus active session count.
func (m *MihomoDataplane) ReadTraffic() appletunnel.TrafficSnapshot {
	if statistic.DefaultManager == nil {
		return appletunnel.TrafficSnapshot{}
	}
	upTotal, downTotal := statistic.DefaultManager.Total()
	upNow, downNow := statistic.DefaultManager.Now()
	active := 0
	statistic.DefaultManager.Range(func(_ statistic.Tracker) bool {
		active++
		return true
	})
	return appletunnel.TrafficSnapshot{
		UploadTotalBytes:   upTotal,
		DownloadTotalBytes: downTotal,
		UploadBps:          upNow,
		DownloadBps:        downNow,
		ActiveConnections:  active,
		TrackerMemoryBytes: statistic.DefaultManager.Memory(),
	}
}

// ReadConnections snapshots active tracked connections from Mihomo's in-process statistic manager.
func (m *MihomoDataplane) ReadConnections(_ context.Context) ([]appletunnel.ConnectionInfo, error) {
	if statistic.DefaultManager == nil {
		return []appletunnel.ConnectionInfo{}, nil
	}
	out := make([]appletunnel.ConnectionInfo, 0, 32)
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		info := c.Info()
		if info == nil {
			return true
		}
		meta := map[string]any{}
		dest := ""
		destPort := ""
		netStr := ""
		if md := info.Metadata; md != nil {
			netStr = md.NetWork.String()
			meta["network"] = netStr
			meta["type"] = md.Type.String()
			if md.SrcIP.IsValid() {
				meta["sourceIP"] = md.SrcIP.String()
			}
			if md.SrcPort != 0 {
				meta["sourcePort"] = strconv.Itoa(int(md.SrcPort))
			}
			if md.DstIP.IsValid() {
				ipStr := md.DstIP.String()
				meta["destinationIP"] = ipStr
				dest = ipStr
			}
			if md.DstPort != 0 {
				destPort = strconv.Itoa(int(md.DstPort))
				meta["destinationPort"] = destPort
			}
			if md.Host != "" {
				meta["host"] = md.Host
				dest = md.Host
			}
			if md.ProcessPath != "" {
				meta["processPath"] = md.ProcessPath
			}
			meta["dnsMode"] = md.DNSMode.String()
		}
		out = append(out, appletunnel.ConnectionInfo{
			ID:              info.UUID.String(),
			Destination:     dest,
			DestinationPort: destPort,
			Network:         netStr,
			Chains:          append([]string(nil), info.Chain...),
			Rule:            info.Rule,
			RulePayload:     info.RulePayload,
			Upload:          info.UploadTotal.Load(),
			Download:        info.DownloadTotal.Load(),
			Metadata:        meta,
		})
		return true
	})
	return out, nil
}

// TUNStatus reports the current embedded TUN configuration and liveness state.
func (m *MihomoDataplane) TUNStatus() appletunnel.TUNStatus {
	m.mu.Lock()
	opts := m.tunOpts
	lastErr := m.lastTunErr
	m.mu.Unlock()
	conf := listener.GetTunConf()
	mode := ""
	if opts.Enable {
		if opts.FileDescriptor > 0 {
			mode = "fd"
		} else if opts.Device != "" {
			mode = "device"
		}
	}
	return appletunnel.TUNStatus{
		Active:         conf.Enable,
		Mode:           mode,
		Device:         opts.Device,
		FileDescriptor: opts.FileDescriptor,
		Error:          lastErr,
	}
}

// Shutdown tears down active connections, TUN listeners, and Mihomo background workers.
func (m *MihomoDataplane) Shutdown() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()

	if m.stopLogs != nil {
		close(m.stopLogs)
	}
	log.UnSubscribe(m.logSub)
	_ = m.CloseAll()
	listener.ReCreateTun(LC.Tun{Enable: false}, tunnel.Tunnel)
	executor.Shutdown()
	return nil
}
