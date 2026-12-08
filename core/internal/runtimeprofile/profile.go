package runtimeprofile

import (
	"os"
	"runtime/debug"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

// Kind identifies the target execution envelope while keeping control-plane
// policy, compilation, probing, and selection semantics 100% isomorphic.
type Kind string

const (
	// KindGateway targets Linux/OpenWrt LAN transparent-proxy routers where
	// kernel nftables/TPROXY and an isolated Mihomo process own packet forwarding.
	KindGateway Kind = "gateway"

	// KindDesktop targets macOS desktop hosts (either standalone daemon or
	// macOS NetworkExtension System/App Extension without iOS's 50 MB Jetsam cap).
	KindDesktop Kind = "desktop"

	// KindMobileExtension targets iOS NEPacketTunnelProvider where the entire
	// single-process Go control plane + embedded dataplane must stay well below
	// Apple's 50 MB Jetsam hard limit.
	KindMobileExtension Kind = "mobile_extension"
)

// Budget parameterizes memory, concurrency, and projection bounds for a runtime
// envelope without forking policy or routing behavior across platforms.
type Budget struct {
	Kind                         Kind  `json:"kind"`
	SoftHeapLimitBytes           int64 `json:"soft_heap_limit_bytes"`
	GCPercent                    int   `json:"gc_percent,omitempty"`
	EventCapacity                int   `json:"event_capacity"`
	MaxLogFileBytes              int64 `json:"max_log_file_bytes"`
	MaxProbeSlots                int   `json:"max_probe_slots"`
	MaxProbeConcurrency          int   `json:"max_probe_concurrency"`
	MaxPerProviderConcurrency    int   `json:"max_per_provider_concurrency"`
	MaxProbeCandidatesPerUnit    int   `json:"max_probe_candidates_per_unit"`
	QualificationCacheMaxEntries int   `json:"qualification_cache_max_entries"`
	PruneUnusedRuleProviders     bool  `json:"prune_unused_rule_providers"`
	EmbeddedSingleProcess        bool  `json:"embedded_single_process"`
	EnableExternalUI             bool  `json:"enable_external_ui"`
	PreferFakeIPDNS              bool  `json:"prefer_fake_ip_dns"`
}

// Gateway returns the resource envelope for OpenWrt/Linux LAN gateways.
func Gateway() Budget {
	return Budget{
		Kind:                         KindGateway,
		SoftHeapLimitBytes:           32 << 20, // 32 MiB soft Go heap guard for embedded routers
		EventCapacity:                256,
		MaxLogFileBytes:              1 << 20,
		MaxProbeSlots:                4,
		MaxProbeConcurrency:          8,
		MaxPerProviderConcurrency:    2,
		MaxProbeCandidatesPerUnit:    8,
		QualificationCacheMaxEntries: 1024,
		PruneUnusedRuleProviders:     true,
		EmbeddedSingleProcess:        false,
		EnableExternalUI:             true,
		PreferFakeIPDNS:              false,
	}
}

// Desktop returns the resource envelope for macOS desktop and macOS PacketTunnel hosts.
func Desktop() Budget {
	return Budget{
		Kind:                         KindDesktop,
		SoftHeapLimitBytes:           64 << 20, // 64 MiB soft Go heap; generous desktop headroom
		EventCapacity:                256,
		MaxLogFileBytes:              1 << 20,
		MaxProbeSlots:                4,
		MaxProbeConcurrency:          8,
		MaxPerProviderConcurrency:    2,
		MaxProbeCandidatesPerUnit:    8,
		QualificationCacheMaxEntries: 1024,
		PruneUnusedRuleProviders:     true,
		EmbeddedSingleProcess:        false,
		EnableExternalUI:             true,
		PreferFakeIPDNS:              false,
	}
}

// MobileExtension returns the strict 50 MB Jetsam-safe envelope for iOS NEPacketTunnelProvider.
func MobileExtension() Budget {
	return Budget{
		Kind:                         KindMobileExtension,
		SoftHeapLimitBytes:           12 << 20, // 12 MiB Go soft heap cap + GOGC=30 reuses zstd buffers across .mrs parses
		GCPercent:                    30,
		EventCapacity:                64,
		MaxLogFileBytes:              256 << 10, // 256 KiB rotating ring on flash
		MaxProbeSlots:                1,
		MaxProbeConcurrency:          3,
		MaxPerProviderConcurrency:    1,
		MaxProbeCandidatesPerUnit:    4,
		QualificationCacheMaxEntries: 192,
		PruneUnusedRuleProviders:     true,
		EmbeddedSingleProcess:        true,
		EnableExternalUI:             false,
		PreferFakeIPDNS:              true,
	}
}

// ForKind resolves a canonical Budget for kind, defaulting to Gateway if unknown.
func ForKind(kind Kind) Budget {
	switch kind {
	case KindDesktop:
		return Desktop()
	case KindMobileExtension:
		return MobileExtension()
	default:
		return Gateway()
	}
}

// ApplyProcessMemoryLimit configures Go's runtime soft memory limit unless
// respectEnvOverride is true (meaning GOMEMLIMIT was explicitly set externally).
func (b Budget) ApplyProcessMemoryLimit(respectEnvOverride bool) int64 {
	if b.GCPercent > 0 && os.Getenv("GOGC") == "" {
		debug.SetGCPercent(b.GCPercent)
	}
	if respectEnvOverride || b.SoftHeapLimitBytes <= 0 {
		return -1
	}
	return debug.SetMemoryLimit(b.SoftHeapLimitBytes)
}

// ClampSelection bounds policy selection concurrency and slot fan-out to the
// active runtime envelope while preserving user-configured switch margins and
// unknown grace rounds untouched.
func (b Budget) ClampSelection(sel policy.Selection) policy.Selection {
	if b.MaxProbeSlots > 0 && (sel.ProbeSlotCount <= 0 || sel.ProbeSlotCount > b.MaxProbeSlots) {
		sel.ProbeSlotCount = b.MaxProbeSlots
	}
	if b.MaxProbeConcurrency > 0 && (sel.MaxProbeConcurrency <= 0 || sel.MaxProbeConcurrency > b.MaxProbeConcurrency) {
		sel.MaxProbeConcurrency = b.MaxProbeConcurrency
	}
	if b.MaxPerProviderConcurrency > 0 && (sel.PerProviderProbeConcurrency <= 0 || sel.PerProviderProbeConcurrency > b.MaxPerProviderConcurrency) {
		sel.PerProviderProbeConcurrency = b.MaxPerProviderConcurrency
	}
	if b.MaxProbeCandidatesPerUnit > 0 && (sel.MaxProbeCandidatesPerUnit <= 0 || sel.MaxProbeCandidatesPerUnit > b.MaxProbeCandidatesPerUnit) {
		sel.MaxProbeCandidatesPerUnit = b.MaxProbeCandidatesPerUnit
	}
	return sel
}
