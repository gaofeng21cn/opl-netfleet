package sitesync

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reIdentifier    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,47}$`)
	reRouteUnitID   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	reSiteID        = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	reSourceID      = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,47}$`)
	reLocalSourceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`)
	reDeviceID      = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	reDeviceToken   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	reBearer        = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	reCommandID     = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)
	reHex64         = regexp.MustCompile(`^[a-f0-9]{64}$`)
	reBundleVersion = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}\.\d+$`)
	reDNSLabel      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reAlphaTLD      = regexp.MustCompile(`^[a-z]{2,63}$`)
	reTOTP          = regexp.MustCompile(`^[0-9]{6,8}$`)
	reOrigin        = regexp.MustCompile(`^https://[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*(:[0-9]{1,5})?$`)
)

func ValidIdentifier(v string) bool    { return reIdentifier.MatchString(v) }
func ValidRouteUnitID(v string) bool   { return reRouteUnitID.MatchString(v) }
func ValidSiteID(v string) bool        { return reSiteID.MatchString(v) }
func ValidSourceID(v string) bool      { return reSourceID.MatchString(v) }
func ValidLocalSourceID(v string) bool { return reLocalSourceID.MatchString(v) }
func ValidDeviceID(v string) bool      { return reDeviceID.MatchString(v) }
func ValidDeviceToken(v string) bool   { return reDeviceToken.MatchString(v) }
func ValidBearer(v string) bool        { return len(v) > 0 && len(v) <= 4096 && reBearer.MatchString(v) }
func ValidCommandID(v string) bool     { return reCommandID.MatchString(v) }
func ValidHex64(v string) bool         { return reHex64.MatchString(v) }
func ValidBundleVersion(v string) bool { return reBundleVersion.MatchString(v) }
func ValidTOTP(v string) bool          { return reTOTP.MatchString(v) }

func ValidOrigin(origin string, allowLoopbackHTTP bool) bool {
	if origin == "" || len(origin) > 253 {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	if strings.TrimRight(origin, "/") != u.Scheme+"://"+u.Host {
		return false
	}
	if allowLoopbackHTTP && u.Scheme == "http" {
		host := strings.ToLower(u.Hostname())
		if host == "127.0.0.1" || host == "localhost" {
			return validPort(u.Port())
		}
		return false
	}
	if !reOrigin.MatchString(origin) {
		return false
	}
	return validPort(u.Port())
}

// ValidDispatchedOrigin validates an origin dynamically dispatched by OPL Cloud
// service-grant, rejecting localhost, internal/local domains, and literal IPs
// outside hermetic loopback test harnesses.
func ValidDispatchedOrigin(origin string, allowLoopbackHTTP bool) bool {
	if !ValidOrigin(origin, allowLoopbackHTTP) {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if allowLoopbackHTTP && (host == "127.0.0.1" || host == "localhost") {
		return true
	}
	if net.ParseIP(host) != nil {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if !reDNSLabel.MatchString(label) {
			return false
		}
	}
	tld := labels[len(labels)-1]
	if !reAlphaTLD.MatchString(tld) {
		return false
	}
	if host == "localhost" || host == "home.arpa" || strings.HasSuffix(host, ".home.arpa") {
		return false
	}
	for _, reserved := range []string{".localhost", ".local", ".internal", ".lan", ".localdomain"} {
		if strings.HasSuffix(host, reserved) {
			return false
		}
	}
	return true
}

func validPort(raw string) bool {
	if raw == "" {
		return true
	}
	p, err := strconv.Atoi(raw)
	return err == nil && p >= 1 && p <= 65535
}

func ValidHTTPSURL(raw string, allowLoopbackHTTP bool) bool {
	if raw == "" || len(raw) > 2048 || hasControlOrSpace(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if allowLoopbackHTTP && u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost"
	}
	return false
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// SanitizeDisplayText trims control chars and truncates cleanly by UTF-8 byte budget
// (which upper-bounds JavaScript UTF-16 length).
func SanitizeDisplayText(v string, maxLen int) string {
	var b strings.Builder
	for _, r := range v {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || maxLen <= 0 {
		return ""
	}
	if len(cleaned) <= maxLen {
		return cleaned
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(cleaned[cut]) {
		cut--
	}
	return strings.TrimSpace(cleaned[:cut])
}

func ValidDisplayText(v string, maxLen int) bool {
	if hasControl(v) || len(v) > maxLen {
		return false
	}
	return strings.TrimSpace(v) != ""
}

func DefaultSiteName(hostname string) string {
	if s := SanitizeDisplayText(hostname, 120); s != "" {
		return s
	}
	return "OpenWrt"
}

// ValidateSubscriptionsResponse parses and validates GET /api/v1/agent/subscriptions output,
// mapping remote Cloud subscription IDs into safe local UCI section IDs.
func ValidateSubscriptionsResponse(raw []byte, desiredRevision int, sections map[string]string, autoSections, allowLoopbackHTTP bool) ([]CloudSubscription, bool, error) {
	var payload agentSubscriptionsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false, errInvalid("subscription_response_rejected")
	}
	if payload.Revision != desiredRevision || len(payload.Subscriptions) == 0 {
		return nil, false, errInvalid("subscription_response_rejected")
	}
	mapped := make(map[string]bool, len(payload.Subscriptions))
	out := make([]CloudSubscription, 0, len(payload.Subscriptions))
	for i, entryRaw := range payload.Subscriptions {
		var item struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Alias         string `json:"alias"`
			URL           string `json:"url"`
			UserAgent     string `json:"user_agent"`
			InfoURL       string `json:"info_url"`
			QuotaResetDay *int   `json:"quota_reset_day"`
			Role          string `json:"role"`
		}
		if err := json.Unmarshal(entryRaw, &item); err != nil {
			slog.Warn("skipping malformed Cloud subscription", "index", i)
			continue
		}
		if !ValidSourceID(item.ID) {
			slog.Warn("skipping Cloud subscription with invalid ID", "index", i)
			continue
		}
		sec := sections[item.ID]
		if sec == "" && autoSections {
			sec = strings.ReplaceAll(item.ID, "-", "_")
		}
		if mapped[sec] {
			return nil, false, errInvalid("subscription_response_rejected")
		}
		switch {
		case !ValidLocalSourceID(sec) || strings.Contains(sec, "-"):
			slog.Warn("skipping Cloud subscription with invalid section", "index", i)
			continue
		case !ValidDisplayText(item.Name, 120) || !ValidHTTPSURL(item.URL, allowLoopbackHTTP):
			slog.Warn("skipping Cloud subscription with invalid name or URL", "index", i)
			continue
		case item.Alias != "" && (hasControl(item.Alias) || len(item.Alias) > 120):
			slog.Warn("skipping Cloud subscription with invalid alias", "index", i)
			continue
		case item.UserAgent != "" && (hasControl(item.UserAgent) || len(item.UserAgent) > 64):
			slog.Warn("skipping Cloud subscription with invalid user agent", "index", i)
			continue
		case item.InfoURL != "" && !ValidHTTPSURL(item.InfoURL, allowLoopbackHTTP):
			slog.Warn("skipping Cloud subscription with invalid info URL", "index", i)
			continue
		case item.QuotaResetDay != nil && (*item.QuotaResetDay < 1 || *item.QuotaResetDay > 31):
			slog.Warn("skipping Cloud subscription with invalid quota reset day", "index", i)
			continue
		case item.Role != "" && item.Role != "primary" && item.Role != "reserve":
			slog.Warn("skipping Cloud subscription with invalid role", "index", i)
			continue
		}
		mapped[sec] = true
		out = append(out, CloudSubscription{
			ID:            item.ID,
			Section:       sec,
			Name:          item.Name,
			Alias:         item.Alias,
			URL:           item.URL,
			UserAgent:     item.UserAgent,
			InfoURL:       item.InfoURL,
			QuotaResetDay: item.QuotaResetDay,
			Role:          item.Role,
		})
	}
	if len(out) == 0 {
		return nil, false, errInvalid("subscription_response_rejected")
	}
	// Apply valid updates without replacing the local set from a partial response.
	return out, payload.Authoritative && len(out) == len(payload.Subscriptions), nil
}
