package subscriptions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

var redactURLPattern = regexp.MustCompile(`https?://[^\s"']+`)

type Source struct {
	ID                  string                     `json:"id"`
	Section             string                     `json:"section"`
	Name                string                     `json:"name,omitempty"`
	Alias               string                     `json:"alias,omitempty"`
	URL                 string                     `json:"url"`
	UserAgent           string                     `json:"user_agent,omitempty"`
	InfoURL             string                     `json:"info_url,omitempty"`
	Enabled             bool                       `json:"enabled"`
	Imported            bool                       `json:"imported,omitempty"`
	Digest              string                     `json:"digest,omitempty"`
	CachePath           string                     `json:"cache_path,omitempty"`
	NodeCount           int                        `json:"node_count,omitempty"`
	Quota               Quota                      `json:"quota"`
	LastAttempt         int64                      `json:"last_attempt,omitempty"`
	LastSuccess         int64                      `json:"last_success,omitempty"`
	LastResult          string                     `json:"last_result,omitempty"`
	ConsecutiveFailures int                        `json:"consecutive_failures,omitempty"`
	NextRetryAt         int64                      `json:"next_retry_at,omitempty"`
	Extra               map[string]json.RawMessage `json:"-"`
}

func (s Source) HasCache() bool {
	if strings.TrimSpace(s.Digest) != "" {
		return true
	}
	if strings.TrimSpace(s.CachePath) == "" {
		return false
	}
	st, err := os.Stat(s.CachePath)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// NormalizeLastResult maps any non-canonical or legacy raw error text in LastResult
// to a stable status code without leaking subscription URLs or tokens.
func NormalizeLastResult(lastResult string, hasCache bool) string {
	v := strings.TrimSpace(lastResult)
	switch v {
	case "", "pending", "updated", "cache_updated", "partially_updated", "unchanged",
		"failed", "update_failed", "upstream_unavailable",
		"active_precondition_failed", "rollback_restored", "rollback_failed":
		return v
	default:
		if hasCache {
			return "update_failed"
		}
		return "failed"
	}
}

func sanitizeFetchError(err error) string {
	if err == nil {
		return ""
	}
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil {
		err = uerr.Err
	}
	msg := strings.TrimSpace(redactURLPattern.ReplaceAllString(err.Error(), "<redacted-url>"))
	if msg == "" {
		return "subscription_fetch_failed"
	}
	return msg
}

type Quota struct {
	State          string `json:"state"`
	RemainingBytes *int64 `json:"remaining_bytes,omitempty"`
	TotalBytes     *int64 `json:"total_bytes,omitempty"`
	UploadBytes    *int64 `json:"upload_bytes,omitempty"`
	DownloadBytes  *int64 `json:"download_bytes,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
	ResetDay       *int   `json:"reset_day,omitempty"`
	ResetDaySource string `json:"reset_day_source,omitempty"`
}

type Snapshot struct {
	Sources   []Source `json:"sources"`
	UpdatedAt int64    `json:"updated_at"`
}

type Manager struct {
	mu        sync.Mutex
	Dir       string
	StatePath string
	Snapshot  Snapshot
	Client    *http.Client
	Clock     func() time.Time
}

func NewManager(dir string) *Manager {
	return &Manager{
		Dir:       dir,
		StatePath: filepath.Join(dir, "subscriptions.json"),
		Clock:     time.Now,
	}
}

func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := os.ReadFile(m.StatePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &m.Snapshot); err != nil {
		return err
	}
	for i := range m.Snapshot.Sources {
		s := &m.Snapshot.Sources[i]
		s.LastResult = NormalizeLastResult(s.LastResult, s.HasCache())
	}
	return nil
}

func (m *Manager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked()
}

func (m *Manager) saveLocked() error {
	m.Snapshot.UpdatedAt = m.Clock().Unix()
	return policy.AtomicWriteJSON(m.StatePath, m.Snapshot)
}

func (m *Manager) List() []Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Source(nil), m.Snapshot.Sources...)
}

func (m *Manager) Upsert(src Source) error {
	if strings.TrimSpace(src.ID) == "" || strings.TrimSpace(src.Section) == "" {
		return fmt.Errorf("subscription id and section are required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.Snapshot.Sources {
		if x.ID == src.ID {
			if src.URL == "" {
				src.URL = x.URL
			}
			if src.CachePath == "" {
				src.CachePath = x.CachePath
			}
			if src.Digest == "" {
				src.Digest = x.Digest
			}
			if src.LastAttempt == 0 {
				src.LastAttempt = x.LastAttempt
			}
			if src.LastSuccess == 0 {
				src.LastSuccess = x.LastSuccess
			}
			if src.Quota.State == "" {
				src.Quota = x.Quota
			}
			if src.NodeCount == 0 {
				src.NodeCount = x.NodeCount
			}
			src.LastResult = NormalizeLastResult(src.LastResult, src.HasCache())
			m.Snapshot.Sources[i] = src
			return m.saveLocked()
		}
	}
	if src.CachePath == "" {
		src.CachePath = filepath.Join(m.Dir, "cache", src.ID+".yaml")
	}
	if src.Quota.State == "" {
		src.Quota.State = "unknown"
	}
	src.LastResult = NormalizeLastResult(src.LastResult, src.HasCache())
	m.Snapshot.Sources = append(m.Snapshot.Sources, src)
	return m.saveLocked()
}

func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.Snapshot.Sources {
		if x.ID == id {
			m.Snapshot.Sources = append(m.Snapshot.Sources[:i], m.Snapshot.Sources[i+1:]...)
			return m.saveLocked()
		}
	}
	return os.ErrNotExist
}

type RefreshResult struct {
	ID      string `json:"id"`
	Changed bool   `json:"changed"`
	Digest  string `json:"digest"`
	Bytes   int    `json:"bytes"`
	Error   string `json:"error,omitempty"`
	Quota   Quota  `json:"quota"`
}

func (m *Manager) Refresh(ctx context.Context, ids []string, force bool) ([]RefreshResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	if len(ids) == 0 {
		for _, s := range m.Snapshot.Sources {
			wanted[s.ID] = true
		}
	}
	client := m.Client
	if client == nil {
		// Never leak ambient proxy variables into subscription refreshes.
		client = &http.Client{
			Timeout:   30 * time.Second,
			Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		}
	}
	results := make([]RefreshResult, 0, len(wanted))
	for i := range m.Snapshot.Sources {
		s := &m.Snapshot.Sources[i]
		if !wanted[s.ID] || !s.Enabled {
			continue
		}
		now := m.Clock().Unix()
		if !force && s.NextRetryAt > now {
			results = append(results, RefreshResult{ID: s.ID, Digest: s.Digest, Quota: s.Quota, Error: "backoff"})
			continue
		}
		s.LastAttempt = now
		body, header, err := download(ctx, client, s.URL, s.UserAgent)
		result := RefreshResult{ID: s.ID, Digest: s.Digest, Quota: s.Quota}
		if err != nil {
			s.ConsecutiveFailures++
			s.NextRetryAt = now + backoff(s.ConsecutiveFailures)
			if s.HasCache() {
				s.LastResult = "update_failed"
			} else {
				s.LastResult = "failed"
			}
			result.Error = sanitizeFetchError(err)
			results = append(results, result)
			continue
		}
		infoHeader := header.Get("Subscription-Userinfo")
		if s.InfoURL != "" {
			if _, ih, err := download(ctx, client, s.InfoURL, s.UserAgent); err == nil {
				if v := ih.Get("Subscription-Userinfo"); v != "" {
					infoHeader = v
				}
			}
		}
		quota := parseUserinfoAt(infoHeader, m.Clock())
		if s.Quota.ResetDay != nil {
			quota.ResetDay = s.Quota.ResetDay
			quota.ResetDaySource = s.Quota.ResetDaySource
		}
		digest := sha256Hex(body)
		result.Digest = digest
		result.Bytes = len(body)
		result.Quota = quota
		result.Changed = digest != s.Digest
		if s.CachePath == "" {
			s.CachePath = filepath.Join(m.Dir, "cache", s.ID+".yaml")
		}
		if err := atomicFile(s.CachePath, body); err != nil {
			s.ConsecutiveFailures++
			s.NextRetryAt = now + backoff(s.ConsecutiveFailures)
			if s.HasCache() {
				s.LastResult = "update_failed"
			} else {
				s.LastResult = "failed"
			}
			result.Error = sanitizeFetchError(err)
			results = append(results, result)
			continue
		}
		s.Digest = digest
		s.Quota = quota
		s.LastSuccess = now
		s.ConsecutiveFailures = 0
		s.NextRetryAt = 0
		if result.Changed {
			s.LastResult = "updated"
		} else {
			s.LastResult = "unchanged"
		}
		results = append(results, result)
	}
	if err := m.saveLocked(); err != nil {
		return results, err
	}
	return results, nil
}

func download(ctx context.Context, c *http.Client, raw, ua string) ([]byte, http.Header, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, fmt.Errorf("subscription URL is empty")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(ua) != "" {
		req.Header.Set("User-Agent", ua)
	} else {
		req.Header.Set("User-Agent", "clash.meta")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.Header, fmt.Errorf("subscription HTTP %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return b, resp.Header, err
}

func parseUserinfo(v string) Quota {
	q := Quota{State: "unknown"}
	var upload, download *int64
	for _, part := range strings.Split(v, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "upload":
			x := n
			upload = &x
			q.UploadBytes = &x
		case "download":
			x := n
			download = &x
			q.DownloadBytes = &x
		case "total":
			x := n
			q.TotalBytes = &x
		case "expire":
			if n > 0 {
				q.ExpiresAt = time.Unix(n, 0).UTC().Format(time.RFC3339)
			}
		case "remaining":
			x := n
			q.RemainingBytes = &x
		}
	}
	if q.RemainingBytes == nil && q.TotalBytes != nil {
		used := int64(0)
		if upload != nil {
			used += *upload
		}
		if download != nil {
			used += *download
		}
		rem := *q.TotalBytes - used
		if rem < 0 {
			rem = 0
		}
		q.RemainingBytes = &rem
	}
	if q.RemainingBytes != nil && *q.RemainingBytes == 0 {
		q.State = "exhausted"
	} else if q.TotalBytes != nil && *q.TotalBytes == 0 {
		q.State = "exhausted"
	} else if q.TotalBytes != nil || q.RemainingBytes != nil {
		q.State = "available"
	}
	return q
}

func parseUserinfoAt(v string, now time.Time) Quota {
	q := parseUserinfo(v)
	if raw := strings.TrimSpace(q.ExpiresAt); raw != "" {
		exp, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			exp, err = time.Parse(time.RFC3339, raw)
		}
		if err == nil && !exp.IsZero() && !exp.After(now) {
			q.State = "exhausted"
		}
	}
	return q
}

func backoff(f int) int64 {
	dur := []int64{300, 900, 3600, 14400, 43200}
	if f < 1 {
		f = 1
	}
	if f > len(dur) {
		f = len(dur)
	}
	return dur[f-1]
}

func atomicFile(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".subscription-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func sha256Hex(b []byte) string                { h := sha256.Sum256(b); return fmt.Sprintf("%x", h[:]) }
func ParseSubscriptionUserinfo(v string) Quota { return parseUserinfo(v) }
func BackoffSeconds(failures int) int64        { return backoff(failures) }
func EncodeBasic(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}
