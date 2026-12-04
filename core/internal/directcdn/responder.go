package directcdn

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type headCacheEntry struct {
	key       string
	exists    bool
	expiresAt time.Time
}

type headCache struct {
	mu      sync.Mutex
	entries []headCacheEntry
}

func (c *headCache) get(key string, now time.Time) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < len(c.entries); i++ {
		e := c.entries[i]
		if e.key == key {
			if now.After(e.expiresAt) {
				c.entries = append(c.entries[:i], c.entries[i+1:]...)
				return false, false
			}
			// Move to back (MRU).
			c.entries = append(append(c.entries[:i], c.entries[i+1:]...), e)
			return e.exists, true
		}
	}
	return false, false
}

func (c *headCache) put(key string, exists bool, expiresAt time.Time, maxEntries int) {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < len(c.entries); i++ {
		if c.entries[i].key == key {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			break
		}
	}
	if len(c.entries) >= maxEntries {
		c.entries = c.entries[len(c.entries)-maxEntries+1:]
	}
	c.entries = append(c.entries, headCacheEntry{
		key:       key,
		exists:    exists,
		expiresAt: expiresAt,
	})
}

func (c *headCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

func pathPrefixKey(rawPath string) string {
	cleaned := path.Clean("/" + strings.TrimSpace(rawPath))
	if cleaned == "." || cleaned == "" {
		return "/"
	}
	trimmed := strings.TrimPrefix(cleaned, "/")
	if trimmed == "" {
		return "/"
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) <= 2 {
		return cleaned
	}
	return "/" + parts[0] + "/" + parts[1]
}

func (m *Manager) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		m.handleConnectTunnel(w, r)
		return
	}
	status, hdr := m.evaluateRedirect(r.Context(), r.Method, r.Host, r.URL)
	for k, vals := range hdr {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(status)
}

func (m *Manager) handleConnectTunnel(w http.ResponseWriter, r *http.Request) {
	targetHost, targetPort, splitErr := net.SplitHostPort(r.Host)
	if splitErr != nil {
		targetHost = r.Host
		targetPort = "80"
	}
	if targetPort != "80" {
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	if _, ok := m.lookupActiveRedirect(normalizeHost(targetHost)); !ok {
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	for i := 0; i < 16; i++ {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		innerReq, err := http.ReadRequest(rw.Reader)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(innerReq.Body, 4096))
		_ = innerReq.Body.Close()

		effHost := innerReq.Host
		if effHost == "" {
			effHost = targetHost
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		status, hdr := m.evaluateRedirect(ctx, innerReq.Method, effHost, innerReq.URL)
		cancel()

		closeConn := innerReq.Close || !innerReq.ProtoAtLeast(1, 1)
		if err := writeRawHTTPResponse(rw.Writer, status, hdr, closeConn); err != nil {
			return
		}
		if closeConn {
			return
		}
	}
}

func writeRawHTTPResponse(bw *bufio.Writer, status int, hdr http.Header, closeConn bool) error {
	statusText := http.StatusText(status)
	if statusText == "" {
		statusText = "Status"
	}
	if _, err := fmt.Fprintf(bw, "HTTP/1.1 %d %s\r\n", status, statusText); err != nil {
		return err
	}
	for k, vals := range hdr {
		for _, v := range vals {
			if _, err := fmt.Fprintf(bw, "%s: %s\r\n", k, v); err != nil {
				return err
			}
		}
	}
	if _, err := bw.WriteString("Content-Length: 0\r\n"); err != nil {
		return err
	}
	if closeConn {
		if _, err := bw.WriteString("Connection: close\r\n"); err != nil {
			return err
		}
	}
	if _, err := bw.WriteString("\r\n"); err != nil {
		return err
	}
	return bw.Flush()
}

func (m *Manager) evaluateRedirect(ctx context.Context, method, rawHost string, reqURL *url.URL) (int, http.Header) {
	hdr := make(http.Header)
	hdr.Set("Cache-Control", "no-store, max-age=0")

	if method != http.MethodGet && method != http.MethodHead {
		hdr.Set("Allow", "GET, HEAD")
		return http.StatusMethodNotAllowed, hdr
	}
	host := normalizeHost(rawHost)
	if host == "" && reqURL != nil {
		host = normalizeHost(reqURL.Host)
	}
	rule, ok := m.lookupActiveRedirect(host)
	if !ok {
		return http.StatusMisdirectedRequest, hdr
	}

	destHost := rule.TargetHost
	if rule.ProbeHead != nil && rule.ProbeHead.IsEnabled() && reqURL != nil {
		if !m.checkTargetExists(ctx, rule, reqURL) {
			// A degraded pool keeps its configured domestic TargetHost. Probe
			// failures on a healthy pool retain the existing FallbackHost route.
			if !m.poolDegraded(rule) && strings.TrimSpace(rule.FallbackHost) != "" {
				destHost = rule.FallbackHost
			}
		}
	}

	pathAndQuery := "/"
	if rule.PreservePath() && reqURL != nil {
		ep := reqURL.EscapedPath()
		if ep == "" {
			ep = "/"
		}
		pathAndQuery = ep
		if reqURL.RawQuery != "" {
			pathAndQuery += "?" + reqURL.RawQuery
		}
	}
	hdr.Set("Location", "http://"+destHost+pathAndQuery)
	return http.StatusFound, hdr
}

func (m *Manager) checkTargetExists(ctx context.Context, rule HTTPRedirect, reqURL *url.URL) bool {
	spec := rule.ProbeHead
	if spec == nil {
		return true
	}
	now := m.clock()
	cacheKey := rule.ID + "|" + pathPrefixKey(reqURL.Path)
	if exists, hit := m.headLRU.get(cacheKey, now); hit {
		return exists
	}

	targetAddr, hostHeader, degraded := m.resolveHeadProbeEndpoint(rule)
	if degraded {
		// A degraded IP pool is not a broken domestic domain. Probe the target
		// domain through its normal DNS path so healthy discovered addresses can
		// recover the pool, while the redirect itself still stays on TargetHost.
		return true
	}
	if targetAddr == "" {
		return false
	}

	timeout := time.Duration(spec.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 800 * time.Millisecond
	}
	if timeout > 5*time.Second {
		timeout = 5 * time.Second
	}

	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
			return m.dial(dctx, network, targetAddr, m.outboundIface(), timeout)
		},
	}
	cli := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	ep := reqURL.EscapedPath()
	if ep == "" {
		ep = "/"
	}
	probeURL := "http://" + hostHeader + ep
	if reqURL.RawQuery != "" {
		probeURL += "?" + reqURL.RawQuery
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodHead, probeURL, nil)
	if err != nil {
		return false
	}
	req.Host = hostHeader

	ttl := time.Duration(spec.CacheTTLSec) * time.Second
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	shortTTL := 15 * time.Second
	if ttl < shortTTL {
		shortTTL = ttl
	}

	resp, err := cli.Do(req)
	if err != nil {
		m.headLRU.put(cacheKey, false, now.Add(shortTTL), spec.MaxCacheEntries)
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		m.headLRU.put(cacheKey, true, now.Add(ttl), spec.MaxCacheEntries)
		return true
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		m.headLRU.put(cacheKey, false, now.Add(ttl), spec.MaxCacheEntries)
		return false
	}
	m.headLRU.put(cacheKey, false, now.Add(shortTTL), spec.MaxCacheEntries)
	return false
}

func (m *Manager) resolveHeadProbeEndpoint(rule HTTPRedirect) (targetAddr string, hostHeader string, degraded bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	hostOnly, explicitPort, splitErr := net.SplitHostPort(rule.TargetHost)
	if splitErr != nil {
		hostOnly = rule.TargetHost
		explicitPort = ""
	}
	hostHeader = hostOnly

	port := 80
	if explicitPort != "" {
		if p, err := strconv.Atoi(explicitPort); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}

	if rule.ProbeHead != nil && rule.ProbeHead.PoolID != "" {
		poolID := rule.ProbeHead.PoolID
		if st, ok := m.poolState[poolID]; ok && st.State == "degraded_fallback_dns" {
			return "", hostHeader, true
		}
		var poolCfg *IPPool
		for i := range m.cfg.IPPools {
			if m.cfg.IPPools[i].ID == poolID {
				poolCfg = &m.cfg.IPPools[i]
				break
			}
		}
		if poolCfg != nil && explicitPort == "" && poolCfg.Probe.Protocol == "http_range" && poolCfg.Probe.Port > 0 {
			port = poolCfg.Probe.Port
		}
		if st, ok := m.poolState[poolID]; ok && len(st.SelectedIPs) > 0 {
			return net.JoinHostPort(st.SelectedIPs[0], strconv.Itoa(port)), hostHeader, false
		}
		if poolCfg != nil && len(poolCfg.CandidatesIPv4) > 0 {
			return net.JoinHostPort(poolCfg.CandidatesIPv4[0], strconv.Itoa(port)), hostHeader, false
		}
	}
	return net.JoinHostPort(hostOnly, strconv.Itoa(port)), hostHeader, false
}

func (m *Manager) poolDegraded(rule HTTPRedirect) bool {
	if rule.ProbeHead == nil || rule.ProbeHead.PoolID == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.poolState[rule.ProbeHead.PoolID]
	return ok && st.State == "degraded_fallback_dns"
}
