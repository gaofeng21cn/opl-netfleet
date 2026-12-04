package directcdn

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const (
	SchemaV1       = "opl-netfleet-direct-cdn.v1"
	DefaultVIPIPv4 = "198.19.254.254"
)

var validIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type Config struct {
	Schema        string         `json:"schema"`
	VIPIPv4       string         `json:"vip_ipv4"`
	HTTPRedirects []HTTPRedirect `json:"http_redirects"`
	IPPools       []IPPool       `json:"ip_pools"`
}

type HTTPRedirect struct {
	ID                   string         `json:"id"`
	Ecosystem            string         `json:"ecosystem,omitempty"`
	Enabled              *bool          `json:"enabled,omitempty"`
	SourceHosts          []string       `json:"source_hosts"`
	TargetHost           string         `json:"target_host"`
	FallbackHost         string         `json:"fallback_host,omitempty"`
	PreservePathAndQuery *bool          `json:"preserve_path_and_query,omitempty"`
	ProbeHead            *ProbeHeadSpec `json:"probe_head,omitempty"`
}

func (r HTTPRedirect) IsEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

func (r HTTPRedirect) PreservePath() bool {
	return r.PreservePathAndQuery == nil || *r.PreservePathAndQuery
}

type ProbeHeadSpec struct {
	Enabled         *bool  `json:"enabled,omitempty"`
	PoolID          string `json:"pool_id"`
	TimeoutMS       int    `json:"timeout_ms,omitempty"`
	CacheTTLSec     int    `json:"cache_ttl_sec,omitempty"`
	MaxCacheEntries int    `json:"max_cache_entries,omitempty"`
}

func (p ProbeHeadSpec) IsEnabled() bool {
	return p.Enabled == nil || *p.Enabled
}

type IPPool struct {
	ID                 string        `json:"id"`
	Ecosystem          string        `json:"ecosystem,omitempty"`
	Domains            []string      `json:"domains"`
	DiscoveryDomains   []string      `json:"discovery_domains,omitempty"`
	SeedDomains        []string      `json:"seed_domains,omitempty"`
	DiscoveryResolvers []string      `json:"discovery_resolvers,omitempty"`
	DNSResolvers       []string      `json:"dns_resolvers,omitempty"`
	SuppressAAAA       *bool         `json:"suppress_aaaa,omitempty"`
	FallbackPoolID     *string       `json:"fallback_pool_id,omitempty"`
	CandidatesIPv4     []string      `json:"candidates_ipv4"`
	Probe              PoolProbeSpec `json:"probe"`
}

func (p IPPool) ShouldSuppressAAAA() bool {
	return p.SuppressAAAA == nil || *p.SuppressAAAA
}

type PoolProbeSpec struct {
	Protocol       string `json:"protocol"`
	Port           int    `json:"port"`
	HostHeader     string `json:"host_header,omitempty"`
	Path           string `json:"path,omitempty"`
	ExpectedStatus []int  `json:"expected_status,omitempty"`
	RangeBytes     int    `json:"range_bytes,omitempty"`
	TCPTimeoutMS   int    `json:"tcp_timeout_ms,omitempty"`
	ReadTimeoutMS  int    `json:"read_timeout_ms,omitempty"`
	IntervalSec    int    `json:"interval_sec,omitempty"`
	TopK           int    `json:"top_k,omitempty"`
}

// IsNonPrivateIPv4 checks that ipStr is a valid unicast IPv4 address outside
// RFC 1918 private space, loopback, link-local, and Mihomo's default 198.18.0.0/16 fake-ip range.
func IsNonPrivateIPv4(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsPrivate() || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	// Keep orthogonal to Mihomo default fake-ip-range 198.18.0.1/16.
	if v4[0] == 198 && v4[1] == 18 {
		return false
	}
	return true
}

func ParseConfig(raw []byte) (Config, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return Config{Schema: SchemaV1, VIPIPv4: DefaultVIPIPv4}, nil
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("invalid_direct_cdn_json: %w", err)
	}
	if cfg.Schema != SchemaV1 {
		return Config{}, errors.New("unsupported_direct_cdn_schema")
	}
	if strings.TrimSpace(cfg.VIPIPv4) == "" {
		cfg.VIPIPv4 = DefaultVIPIPv4
	}
	if !IsNonPrivateIPv4(cfg.VIPIPv4) {
		return Config{}, errors.New("invalid_direct_cdn_vip_ipv4")
	}

	seenPools := map[string]bool{}
	for i := range cfg.IPPools {
		p := &cfg.IPPools[i]
		p.ID = strings.TrimSpace(p.ID)
		if !validIDPattern.MatchString(p.ID) || seenPools[p.ID] {
			return Config{}, fmt.Errorf("invalid_pool_id:%s", p.ID)
		}
		seenPools[p.ID] = true
		if len(p.Domains) == 0 {
			return Config{}, fmt.Errorf("empty_pool_domains:%s", p.ID)
		}
		cleanDomains := make([]string, 0, len(p.Domains))
		for _, d := range p.Domains {
			dn := strings.ToLower(strings.TrimSpace(d))
			if dn == "" || strings.ContainsAny(dn, " /\t\r\n") {
				return Config{}, fmt.Errorf("invalid_pool_domain:%s", p.ID)
			}
			cleanDomains = append(cleanDomains, dn)
		}
		p.Domains = cleanDomains

		discoveryDomains := append(append([]string(nil), p.DiscoveryDomains...), p.SeedDomains...)
		cleanDiscoveryDomains := make([]string, 0, len(discoveryDomains))
		seenDiscoveryDomains := map[string]bool{}
		for _, d := range discoveryDomains {
			dn := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
			if dn == "" || strings.ContainsAny(dn, " /\t\r\n") {
				return Config{}, fmt.Errorf("invalid_discovery_domain:%s", p.ID)
			}
			if !seenDiscoveryDomains[dn] {
				seenDiscoveryDomains[dn] = true
				cleanDiscoveryDomains = append(cleanDiscoveryDomains, dn)
			}
		}
		p.DiscoveryDomains = cleanDiscoveryDomains
		p.SeedDomains = nil

		resolvers := append(append([]string(nil), p.DiscoveryResolvers...), p.DNSResolvers...)
		if len(resolvers) == 0 && len(cleanDiscoveryDomains) > 0 {
			resolvers = []string{"223.5.5.5:53", "119.29.29.29:53"}
		}
		cleanResolvers := make([]string, 0, len(resolvers))
		seenResolvers := map[string]bool{}
		for _, rawResolver := range resolvers {
			resolver, err := normalizeDNSResolver(rawResolver)
			if err != nil {
				return Config{}, fmt.Errorf("invalid_discovery_resolver:%s:%w", p.ID, err)
			}
			if !seenResolvers[resolver] {
				seenResolvers[resolver] = true
				cleanResolvers = append(cleanResolvers, resolver)
			}
		}
		p.DiscoveryResolvers = cleanResolvers
		p.DNSResolvers = nil

		cleanIPs := make([]string, 0, len(p.CandidatesIPv4))
		for _, rawIP := range p.CandidatesIPv4 {
			parsed := net.ParseIP(strings.TrimSpace(rawIP))
			if parsed == nil || parsed.To4() == nil {
				return Config{}, fmt.Errorf("invalid_candidate_ipv4:%s", p.ID)
			}
			cleanIPs = append(cleanIPs, parsed.To4().String())
		}
		p.CandidatesIPv4 = cleanIPs

		if p.Probe.Protocol != "tcp_rtt" && p.Probe.Protocol != "http_range" {
			return Config{}, fmt.Errorf("invalid_probe_protocol:%s", p.ID)
		}
		if p.Probe.Port < 1 || p.Probe.Port > 65535 {
			return Config{}, fmt.Errorf("invalid_probe_port:%s", p.ID)
		}
		if p.Probe.Path == "" {
			p.Probe.Path = "/"
		}
		if p.Probe.RangeBytes <= 0 {
			p.Probe.RangeBytes = 65536
		}
		if p.Probe.TCPTimeoutMS <= 0 {
			p.Probe.TCPTimeoutMS = 800
		}
		if p.Probe.ReadTimeoutMS <= 0 {
			p.Probe.ReadTimeoutMS = 2000
		}
		if p.Probe.IntervalSec <= 0 {
			p.Probe.IntervalSec = 1800
		}
		if p.Probe.TopK <= 0 {
			p.Probe.TopK = 2
		}
		if p.Probe.Protocol == "http_range" && len(p.Probe.ExpectedStatus) == 0 {
			p.Probe.ExpectedStatus = []int{200, 206, 400, 403, 404}
		}
	}

	seenRedirects := map[string]bool{}
	seenSourceHosts := map[string]bool{}
	for i := range cfg.HTTPRedirects {
		r := &cfg.HTTPRedirects[i]
		r.ID = strings.TrimSpace(r.ID)
		if !validIDPattern.MatchString(r.ID) || seenRedirects[r.ID] {
			return Config{}, fmt.Errorf("invalid_redirect_id:%s", r.ID)
		}
		seenRedirects[r.ID] = true
		r.TargetHost = strings.ToLower(strings.TrimSpace(r.TargetHost))
		r.FallbackHost = strings.ToLower(strings.TrimSpace(r.FallbackHost))
		if r.TargetHost == "" || strings.ContainsAny(r.TargetHost, " /\t\r\n") {
			return Config{}, fmt.Errorf("invalid_redirect_target_host:%s", r.ID)
		}
		if r.FallbackHost != "" && strings.ContainsAny(r.FallbackHost, " /\t\r\n") {
			return Config{}, fmt.Errorf("invalid_redirect_fallback_host:%s", r.ID)
		}
		if len(r.SourceHosts) == 0 {
			return Config{}, fmt.Errorf("empty_redirect_source_hosts:%s", r.ID)
		}
		cleanSources := make([]string, 0, len(r.SourceHosts))
		for _, sh := range r.SourceHosts {
			h := normalizeHost(sh)
			if h == "" || strings.ContainsAny(h, " /\t\r\n") || seenSourceHosts[h] {
				return Config{}, fmt.Errorf("invalid_or_duplicate_source_host:%s", r.ID)
			}
			seenSourceHosts[h] = true
			cleanSources = append(cleanSources, h)
		}
		r.SourceHosts = cleanSources
		if r.ProbeHead != nil {
			if r.ProbeHead.TimeoutMS <= 0 {
				r.ProbeHead.TimeoutMS = 800
			}
			if r.ProbeHead.CacheTTLSec <= 0 {
				r.ProbeHead.CacheTTLSec = 1800
			}
			if r.ProbeHead.MaxCacheEntries <= 0 {
				r.ProbeHead.MaxCacheEntries = 256
			}
		}
	}
	return cfg, nil
}

func normalizeHost(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(s, "[]")
}

func normalizeDNSResolver(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("empty_resolver")
	}
	host := value
	port := "53"
	if parsedHost, parsedPort, err := net.SplitHostPort(value); err == nil {
		host = parsedHost
		port = parsedPort
	} else if strings.Contains(value, ":") {
		return "", errors.New("resolver_port_required")
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return "", errors.New("resolver_must_be_ipv4")
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", errors.New("invalid_resolver_port")
	}
	return net.JoinHostPort(ip.To4().String(), strconv.Itoa(portNum)), nil
}
