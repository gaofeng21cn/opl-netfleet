package reconciler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

type PlatformAdapter interface {
	Start(context.Context) error
	Stop(context.Context) error
	Recover(context.Context, string) error
	Passthrough(context.Context) (safe bool, persistent bool, err error)
	Ready(context.Context) (bool, error)
}

type NoopPlatform struct{}

func (NoopPlatform) Start(context.Context) error                     { return nil }
func (NoopPlatform) Stop(context.Context) error                      { return nil }
func (NoopPlatform) Recover(context.Context, string) error           { return nil }
func (NoopPlatform) Passthrough(context.Context) (bool, bool, error) { return true, true, nil }
func (NoopPlatform) Ready(context.Context) (bool, error)             { return true, nil }

type MihomoClient struct {
	BaseURL string
	Secret  string
	Client  *http.Client
}

type ProxyInfo struct {
	Name  string   `json:"name"`
	Type  string   `json:"type"`
	Now   string   `json:"now"`
	All   []string `json:"all"`
	Alive bool     `json:"alive"`
}

type ConnectionInfo struct {
	ID              string         `json:"id"`
	Destination     string         `json:"destination"`
	DestinationPort string         `json:"destination_port"`
	Network         string         `json:"network"`
	Chains          []string       `json:"chains"`
	Rule            string         `json:"rule"`
	RulePayload     string         `json:"rulePayload"`
	Upload          int64          `json:"upload"`
	Download        int64          `json:"download"`
	Metadata        map[string]any `json:"metadata"`
}

// TrafficTotals reports cumulative byte counters from Mihomo /connections.
type TrafficTotals struct {
	UploadBytes   int64 `json:"upload_bytes"`
	DownloadBytes int64 `json:"download_bytes"`
}

func (c *MihomoClient) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

func (c *MihomoClient) Do(ctx context.Context, method, path string, body any) (map[string]any, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, r)
	if err != nil {
		return nil, err
	}
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if msg, ok := out["message"].(string); ok && msg != "" {
			return out, fmt.Errorf("mihomo HTTP %s: %s", resp.Status, msg)
		}
		return out, fmt.Errorf("mihomo HTTP %s", resp.Status)
	}
	return out, nil
}

func (c *MihomoClient) PutConfig(ctx context.Context, configPath string) error {
	_, err := c.Do(ctx, http.MethodPut, "/configs?force=true", map[string]any{"path": configPath})
	return err
}

func (c *MihomoClient) Select(ctx context.Context, group, choice string) error {
	_, err := c.Do(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]any{"name": choice})
	return err
}

// SetSlot implements prober.SlotController so SlotPool can drive Mihomo probe slots directly.
func (c *MihomoClient) SetSlot(ctx context.Context, slot int, providerID, nodeName string) error {
	group := fmt.Sprintf("NETFLEET-PROBE-SLOT-%d", slot)
	target := compiler.NodeName(providerID, nodeName)
	if providerID == "" || strings.HasPrefix(nodeName, "[") {
		target = nodeName
	}
	return c.Select(ctx, group, target)
}

func (c *MihomoClient) GetProxies(ctx context.Context) (map[string]ProxyInfo, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/proxies", nil)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(raw["proxies"])
	if err != nil {
		return nil, err
	}
	var proxies map[string]ProxyInfo
	if err := json.Unmarshal(b, &proxies); err != nil {
		return nil, err
	}
	return proxies, nil
}

func (c *MihomoClient) GetConnections(ctx context.Context) ([]ConnectionInfo, error) {
	conns, _, _, err := c.GetConnectionsSummary(ctx)
	return conns, err
}

func (c *MihomoClient) GetConnectionsSummary(ctx context.Context) ([]ConnectionInfo, int64, int64, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return nil, 0, 0, err
	}
	b, err := json.Marshal(raw["connections"])
	if err != nil {
		return nil, 0, 0, err
	}
	var conns []ConnectionInfo
	if len(b) > 0 && string(b) != "null" {
		if err := json.Unmarshal(b, &conns); err != nil {
			return nil, 0, 0, err
		}
	}
	for i := range conns {
		if conns[i].Metadata != nil {
			if h, _ := conns[i].Metadata["host"].(string); h != "" {
				conns[i].Destination = h
			} else if ip, _ := conns[i].Metadata["destinationIP"].(string); ip != "" {
				conns[i].Destination = ip
			}
			if dp := conns[i].Metadata["destinationPort"]; dp != nil {
				conns[i].DestinationPort = fmt.Sprint(dp)
			}
			if nw, _ := conns[i].Metadata["network"].(string); nw != "" {
				conns[i].Network = nw
			}
		}
	}
	toInt64 := func(v any) int64 {
		switch x := v.(type) {
		case float64:
			return int64(x)
		case int64:
			return x
		case int:
			return int64(x)
		}
		return 0
	}
	return conns, toInt64(raw["uploadTotal"]), toInt64(raw["downloadTotal"]), nil
}

// GetTrafficTotals returns cumulative upload and download bytes from Mihomo /connections.
func (c *MihomoClient) GetTrafficTotals(ctx context.Context) (TrafficTotals, error) {
	raw, err := c.Do(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return TrafficTotals{}, err
	}
	return TrafficTotals{
		UploadBytes:   nonNegativeInt64(raw["uploadTotal"]),
		DownloadBytes: nonNegativeInt64(raw["downloadTotal"]),
	}, nil
}

func nonNegativeInt64(v any) int64 {
	var n int64
	switch x := v.(type) {
	case float64:
		n = int64(x)
	case int64:
		n = x
	case int:
		n = int64(x)
	case json.Number:
		parsed, _ := x.Int64()
		n = parsed
	}
	if n < 0 {
		return 0
	}
	return n
}

func (c *MihomoClient) CloseConnections(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if _, err := c.Do(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *MihomoClient) CloseGroupConnections(ctx context.Context, groups []string) (int, error) {
	if len(groups) == 0 {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	wanted := map[string]bool{}
	for _, g := range groups {
		wanted[g] = true
	}
	ids := []string{}
	for _, conn := range conns {
		for _, chain := range conn.Chains {
			if wanted[chain] {
				ids = append(ids, conn.ID)
				break
			}
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// CloseStaleGroupConnections evicts active connections belonging to group whose
// proxy chain does not route through keepLeaf (for example, connections still
// pinned to a previous node or to a fallback trunk such as 海外加速 -> Gemini).
// When keepLeaf is empty, all connections in group are closed.
func (c *MihomoClient) CloseStaleGroupConnections(ctx context.Context, group, keepLeaf string) (int, error) {
	if strings.TrimSpace(group) == "" {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	ids := []string{}
	for _, conn := range conns {
		inGroup := false
		onKeep := false
		for _, chain := range conn.Chains {
			if chain == group {
				inGroup = true
			}
			if keepLeaf != "" && chain == keepLeaf {
				onKeep = true
			}
		}
		if inGroup && (keepLeaf == "" || !onKeep) {
			ids = append(ids, conn.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

type parsedCIDREntry struct {
	net       *net.IPNet
	canonical string
}

// CloseConnectionsMatchingPayloads evicts active connections matching a service's
// rule-set names, domain suffixes/exact domains, or IP CIDRs when a service card
// switches trunks or activates/deactivates an override. Connections already routed
// through keepGroup (when non-empty) are preserved.
func (c *MihomoClient) CloseConnectionsMatchingPayloads(ctx context.Context, ruleSets, domains, cidrs []string, keepGroup string) (int, error) {
	if len(ruleSets) == 0 && len(domains) == 0 && len(cidrs) == 0 {
		return 0, nil
	}
	conns, err := c.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	rsSet := make(map[string]bool, len(ruleSets))
	for _, rs := range ruleSets {
		if s := strings.ToLower(strings.TrimSpace(rs)); s != "" {
			rsSet[s] = true
		}
	}
	normDomains := make([]string, 0, len(domains))
	for _, d := range domains {
		if s := policy.NormalizeDomainSuffix(d); s != "" {
			normDomains = append(normDomains, s)
		}
	}
	var parsedNets []parsedCIDREntry
	for _, raw := range cidrs {
		if _, ipNet, perr := net.ParseCIDR(strings.TrimSpace(raw)); perr == nil && ipNet != nil {
			parsedNets = append(parsedNets, parsedCIDREntry{net: ipNet, canonical: strings.ToLower(ipNet.String())})
		}
	}

	ids := []string{}
	for _, conn := range conns {
		if keepGroup != "" && containsString(conn.Chains, keepGroup) {
			continue
		}
		payload := strings.ToLower(strings.TrimSpace(conn.RulePayload))
		matched := payload != "" && rsSet[payload]
		if !matched && len(normDomains) > 0 {
			host := strings.ToLower(strings.TrimSpace(conn.Destination))
			if host == "" && conn.Metadata != nil {
				host, _ = conn.Metadata["host"].(string)
				host = strings.ToLower(strings.TrimSpace(host))
			}
			for _, dom := range normDomains {
				if payload == dom || host == dom || strings.HasSuffix(host, "."+dom) {
					matched = true
					break
				}
			}
		}
		if !matched && len(parsedNets) > 0 {
			var dstIPStr string
			if conn.Metadata != nil {
				dstIPStr, _ = conn.Metadata["destinationIP"].(string)
			}
			if dstIPStr == "" {
				dstIPStr = conn.Destination
			}
			parsedIP := net.ParseIP(strings.TrimSpace(dstIPStr))
			for _, n := range parsedNets {
				if payload == n.canonical || (parsedIP != nil && n.net.Contains(parsedIP)) {
					matched = true
					break
				}
			}
		}
		if matched {
			ids = append(ids, conn.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := c.CloseConnections(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}
