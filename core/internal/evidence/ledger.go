package evidence

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	SchemaVersion            = "opl-netfleet-evidence.v2"
	MaxDays                  = 30
	flushMinInterval         = 30 * time.Minute
	nodeFailoverDedupeWindow = 30 * time.Second
)

// DailyStats aggregates one local calendar day's bounded runtime reputation facts.
type DailyStats struct {
	Date            string  `json:"date"`
	Rounds          int     `json:"rounds"`
	AvailableRounds int     `json:"available_rounds"`
	AvailRatioSum   float64 `json:"avail_ratio_sum"`
	EffDelaySumMS   int64   `json:"eff_delay_sum_ms"`
	EffDelayCount   int     `json:"eff_delay_count"`
	RawDelaySumMS   int64   `json:"raw_delay_sum_ms"`
	RawDelayCount   int     `json:"raw_delay_count"`
	ActiveSeconds   int64   `json:"active_seconds"`
	FailoverCount   int     `json:"failover_count"`
	ProbeTotal      int     `json:"probe_total"`
	ProbePassed     int     `json:"probe_passed"`
}

// LedgerFile is the persisted on-disk representation stored in evidence.json.
type LedgerFile struct {
	Schema    string                  `json:"schema"`
	UpdatedAt int64                   `json:"updated_at"`
	Providers map[string][]DailyStats `json:"providers"`
	Regions   map[string][]DailyStats `json:"regions"`
}

// RoundEntitySnap captures one entity's summary at the end of a selection round.
type RoundEntitySnap struct {
	AvailableNodes     int
	TotalNodes         int
	BestEffectiveDelay int
	BestRawDelay       int
	ProbeTotal         int
	ProbePassed        int
}

// DailyBarView projects a single calendar day into a compact status-bar item.
type DailyBarView struct {
	Date                string   `json:"date"`
	State               string   `json:"state"` // ok | degraded | down | no_data
	UptimePct           *float64 `json:"uptime_pct,omitempty"`
	AvgEffectiveDelayMS *int     `json:"avg_effective_delay_ms,omitempty"`
	ActiveHours         float64  `json:"active_hours"`
	FailoverCount       int      `json:"failover_count"`
	ProbePassRatePct    *float64 `json:"probe_pass_rate_pct,omitempty"`
}

// ReputationSummary holds the 30-day rolling evidence summary and renewal recommendation.
type ReputationSummary struct {
	WindowDays             int            `json:"window_days"`
	ObservedDays           int            `json:"observed_days"`
	QuotaExhausted         bool           `json:"quota_exhausted,omitempty"`
	UptimePct              *float64       `json:"uptime_pct,omitempty"`
	AvgNodeAvailabilityPct *float64       `json:"avg_node_availability_pct,omitempty"`
	AvgEffectiveDelayMS    *int           `json:"avg_effective_delay_ms,omitempty"`
	AvgRawDelayMS          *int           `json:"avg_raw_delay_ms,omitempty"`
	ActiveHours            float64        `json:"active_hours"`
	FailoverCount          int            `json:"failover_count"`
	FailoversPerActiveHour *float64       `json:"failovers_per_active_hour,omitempty"`
	MTBFHours              *float64       `json:"mtbf_hours,omitempty"`
	ProbeTotal             int            `json:"probe_total"`
	ProbePassed            int            `json:"probe_passed"`
	ProbePassRatePct       *float64       `json:"probe_pass_rate_pct,omitempty"`
	Grade                  string         `json:"grade"` // insufficient | excellent | good | watch | poor
	GradeLabel             string         `json:"grade_label"`
	Advice                 string         `json:"advice"`
	Days                   []DailyBarView `json:"days"`
}

// ReviewEntity describes a provider or region candidate passed into BuildMonthlyReview.
type ReviewEntity struct {
	ID             string
	DisplayName    string
	Role           string // primary | reserve | ""
	Enabled        bool
	QuotaExhausted bool
}

// MonthlyProviderItem is a ranked provider digest for monthly renewal and role tuning.
type MonthlyProviderItem struct {
	ID                     string   `json:"id"`
	DisplayName            string   `json:"display_name"`
	Role                   string   `json:"role"`
	QuotaExhausted         bool     `json:"quota_exhausted,omitempty"`
	Grade                  string   `json:"grade"`
	GradeLabel             string   `json:"grade_label"`
	UptimePct              *float64 `json:"uptime_pct,omitempty"`
	AvgEffectiveDelayMS    *int     `json:"avg_effective_delay_ms,omitempty"`
	ActiveHours            float64  `json:"active_hours"`
	FailoverCount          int      `json:"failover_count"`
	FailoversPerActiveHour *float64 `json:"failovers_per_active_hour,omitempty"`
	ProbePassRatePct       *float64 `json:"probe_pass_rate_pct,omitempty"`
	Advice                 string   `json:"advice"`
}

// MonthlyRegionItem is a ranked region digest for monthly tuning.
type MonthlyRegionItem struct {
	ID                  string   `json:"id"`
	DisplayName         string   `json:"display_name"`
	Grade               string   `json:"grade"`
	GradeLabel          string   `json:"grade_label"`
	UptimePct           *float64 `json:"uptime_pct,omitempty"`
	AvgEffectiveDelayMS *int     `json:"avg_effective_delay_ms,omitempty"`
	ActiveHours         float64  `json:"active_hours"`
	FailoverCount       int      `json:"failover_count"`
}

// MonthlyReview is the top-level 30-day review payload projected on status.
type MonthlyReview struct {
	WindowDays      int                   `json:"window_days"`
	ObservedDays    int                   `json:"observed_days"`
	UpdatedAt       int64                 `json:"updated_at"`
	Headline        string                `json:"headline"`
	Recommendations []string              `json:"recommendations"`
	Providers       []MonthlyProviderItem `json:"providers"`
	Regions         []MonthlyRegionItem   `json:"regions"`
}

// Ledger manages bounded 30-day rolling daily statistics and throttled atomic persistence.
type Ledger struct {
	mu               sync.RWMutex
	path             string
	data             LedgerFile
	dirty            bool
	lastFlushed      time.Time
	lastNodeFailover map[string]time.Time
	nowFn            func() time.Time
}

// NewLedger loads a persisted evidence.v2 ledger from path if valid, falling back silently
// to an empty ledger when missing, corrupted, or formatted with a legacy schema.
func NewLedger(path string) *Ledger {
	l := &Ledger{
		path: path,
		data: LedgerFile{
			Schema:    SchemaVersion,
			Providers: map[string][]DailyStats{},
			Regions:   map[string][]DailyStats{},
		},
		lastNodeFailover: map[string]time.Time{},
		nowFn:            time.Now,
	}
	if strings.TrimSpace(path) == "" {
		return l
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return l
	}
	var parsed LedgerFile
	if json.Unmarshal(raw, &parsed) != nil || parsed.Schema != SchemaVersion {
		return l
	}
	if parsed.Providers == nil {
		parsed.Providers = map[string][]DailyStats{}
	}
	if parsed.Regions == nil {
		parsed.Regions = map[string][]DailyStats{}
	}
	l.data = parsed
	return l
}

func (l *Ledger) nowOr(now time.Time) time.Time {
	if !now.IsZero() {
		return now
	}
	if l != nil && l.nowFn != nil {
		return l.nowFn()
	}
	return time.Now()
}

func dateKey(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

func cutoffDateKey(t time.Time) string {
	return t.Local().AddDate(0, 0, -(MaxDays - 1)).Format("2006-01-02")
}

func upsertDaily(slice []DailyStats, date string, cutoff string, fn func(*DailyStats)) []DailyStats {
	found := false
	for i := range slice {
		if slice[i].Date == date {
			fn(&slice[i])
			found = true
			break
		}
	}
	if !found {
		var entry DailyStats
		entry.Date = date
		fn(&entry)
		slice = append(slice, entry)
	}
	sort.Slice(slice, func(i, j int) bool { return slice[i].Date < slice[j].Date })
	kept := slice[:0]
	for _, s := range slice {
		if s.Date >= cutoff {
			kept = append(kept, s)
		}
	}
	if len(kept) > MaxDays {
		kept = kept[len(kept)-MaxDays:]
	}
	return append([]DailyStats(nil), kept...)
}

// ObserveRound records one selection round's snapshots for providers and regions.
func (l *Ledger) ObserveRound(providerSnaps map[string]RoundEntitySnap, regionSnaps map[string]RoundEntitySnap, now time.Time) {
	if l == nil {
		return
	}
	t := l.nowOr(now)
	date := dateKey(t)
	cutoff := cutoffDateKey(t)

	l.mu.Lock()
	defer l.mu.Unlock()
	applyRound := func(target map[string][]DailyStats, snaps map[string]RoundEntitySnap) {
		for id, snap := range snaps {
			if id == "" {
				continue
			}
			target[id] = upsertDaily(target[id], date, cutoff, func(d *DailyStats) {
				d.Rounds++
				if snap.AvailableNodes > 0 {
					d.AvailableRounds++
				}
				if snap.TotalNodes > 0 {
					ratio := float64(snap.AvailableNodes) / float64(snap.TotalNodes)
					if ratio > 1 {
						ratio = 1
					}
					d.AvailRatioSum += ratio
				}
				if snap.BestEffectiveDelay > 0 {
					d.EffDelaySumMS += int64(snap.BestEffectiveDelay)
					d.EffDelayCount++
				}
				if snap.BestRawDelay > 0 {
					d.RawDelaySumMS += int64(snap.BestRawDelay)
					d.RawDelayCount++
				}
				d.ProbeTotal += snap.ProbeTotal
				d.ProbePassed += snap.ProbePassed
			})
		}
	}
	applyRound(l.data.Providers, providerSnaps)
	applyRound(l.data.Regions, regionSnaps)
	l.data.UpdatedAt = t.Unix()
	l.dirty = true
}

// ObserveActiveTick credits elapsedSeconds of real traffic duty to each unique active provider and region.
func (l *Ledger) ObserveActiveTick(providerIDs, regionIDs []string, elapsedSeconds int64, now time.Time) {
	if l == nil || elapsedSeconds <= 0 {
		return
	}
	t := l.nowOr(now)
	date := dateKey(t)
	cutoff := cutoffDateKey(t)

	l.mu.Lock()
	defer l.mu.Unlock()
	seenProv := map[string]bool{}
	for _, pid := range providerIDs {
		if pid == "" || seenProv[pid] {
			continue
		}
		seenProv[pid] = true
		l.data.Providers[pid] = upsertDaily(l.data.Providers[pid], date, cutoff, func(d *DailyStats) {
			d.ActiveSeconds += elapsedSeconds
		})
	}
	seenReg := map[string]bool{}
	for _, rid := range regionIDs {
		if rid == "" || seenReg[rid] {
			continue
		}
		seenReg[rid] = true
		l.data.Regions[rid] = upsertDaily(l.data.Regions[rid], date, cutoff, func(d *DailyStats) {
			d.ActiveSeconds += elapsedSeconds
		})
	}
	if len(seenProv) > 0 || len(seenReg) > 0 {
		l.data.UpdatedAt = t.Unix()
		l.dirty = true
	}
}

// ObserveFailover increments the daily failover counter for providerID and regionID.
func (l *Ledger) ObserveFailover(providerID, regionID string, now time.Time) {
	l.ObserveFailoverForNode(providerID, regionID, "", now)
}

// ObserveFailoverForNode increments the daily failover counter for providerID and regionID,
// coalescing duplicate multi-egress triggers caused by the same failed leaf/node within
// nodeFailoverDedupeWindow so one shared leaf glitch counts once rather than N times.
// It returns true if this event incremented the ledger, or false if suppressed as a duplicate.
func (l *Ledger) ObserveFailoverForNode(providerID, regionID, nodeKey string, now time.Time) bool {
	if l == nil || (providerID == "" && regionID == "") {
		return false
	}
	t := l.nowOr(now)
	date := dateKey(t)
	cutoff := cutoffDateKey(t)
	nodeKey = strings.TrimSpace(nodeKey)

	l.mu.Lock()
	defer l.mu.Unlock()
	if nodeKey != "" {
		if l.lastNodeFailover == nil {
			l.lastNodeFailover = map[string]time.Time{}
		}
		if last, ok := l.lastNodeFailover[nodeKey]; ok && !t.Before(last) && t.Sub(last) < nodeFailoverDedupeWindow {
			return false
		}
		if len(l.lastNodeFailover) > 128 {
			for k, ts := range l.lastNodeFailover {
				if t.Sub(ts) > 5*time.Minute {
					delete(l.lastNodeFailover, k)
				}
			}
		}
		l.lastNodeFailover[nodeKey] = t
	}
	if providerID != "" {
		l.data.Providers[providerID] = upsertDaily(l.data.Providers[providerID], date, cutoff, func(d *DailyStats) {
			d.FailoverCount++
		})
	}
	if regionID != "" {
		l.data.Regions[regionID] = upsertDaily(l.data.Regions[regionID], date, cutoff, func(d *DailyStats) {
			d.FailoverCount++
		})
	}
	l.data.UpdatedAt = t.Unix()
	l.dirty = true
	return true
}

// Flush persists the ledger atomically to disk, throttled by flushMinInterval unless force=true.
func (l *Ledger) Flush(force bool) error {
	if l == nil || strings.TrimSpace(l.path) == "" {
		return nil
	}
	now := l.nowOr(time.Time{})

	l.mu.Lock()
	if !l.dirty {
		l.mu.Unlock()
		return nil
	}
	if !force && !l.lastFlushed.IsZero() && now.Sub(l.lastFlushed) < flushMinInterval {
		l.mu.Unlock()
		return nil
	}
	snapshot := l.data
	snapshot.Schema = SchemaVersion
	if snapshot.UpdatedAt == 0 {
		snapshot.UpdatedAt = now.Unix()
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		l.mu.Unlock()
		return err
	}
	raw = append(raw, '\n')
	l.mu.Unlock()

	dir := filepath.Dir(l.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".evidence.tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, l.path); err != nil {
		cleanup()
		return err
	}

	l.mu.Lock()
	l.dirty = false
	l.lastFlushed = now
	l.mu.Unlock()
	return nil
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func isUnprobedZeroDay(d DailyStats) bool {
	return d.AvailableRounds == 0 &&
		d.EffDelayCount == 0 &&
		d.RawDelayCount == 0 &&
		d.ActiveSeconds == 0 &&
		d.FailoverCount == 0 &&
		d.ProbeTotal == 0
}

func dayBarState(d DailyStats) string {
	if d.Rounds == 0 && d.ActiveSeconds == 0 && d.FailoverCount == 0 {
		return "no_data"
	}
	var uptime float64 = 100
	if d.Rounds > 0 {
		uptime = float64(d.AvailableRounds) * 100 / float64(d.Rounds)
	}
	activeHours := float64(d.ActiveSeconds) / 3600.0
	failRate := 0.0
	if activeHours >= 0.1 {
		failRate = float64(d.FailoverCount) / activeHours
	} else if d.FailoverCount > 0 {
		failRate = float64(d.FailoverCount)
	}
	if uptime < 70 || (d.Rounds > 0 && d.AvailableRounds == 0) || failRate > 2.0 {
		return "down"
	}
	if uptime < 95 || failRate > 0.35 || (d.ProbeTotal > 0 && float64(d.ProbePassed)/float64(d.ProbeTotal) < 0.75) {
		return "degraded"
	}
	return "ok"
}

func summarizeStats(entries []DailyStats, isProvider bool, role string, quotaExhausted bool, now time.Time) ReputationSummary {
	byDate := make(map[string]DailyStats, len(entries))
	lastMeasuredDate := ""
	hasTrailingZeroPollution := false
	for _, e := range entries {
		if quotaExhausted && isUnprobedZeroDay(e) {
			if e.Rounds > 0 {
				hasTrailingZeroPollution = true
			}
			continue
		}
		byDate[e.Date] = e
		if e.Date > lastMeasuredDate {
			lastMeasuredDate = e.Date
		}
	}
	// Self-heal the transition day on which a provider ran out of quota mid-day under legacy builds
	// (subsequent skipped rounds inflated d.Rounds without any failovers).
	if quotaExhausted && lastMeasuredDate != "" {
		td := byDate[lastMeasuredDate]
		todayStr := dateKey(now)
		if (hasTrailingZeroPollution || lastMeasuredDate == todayStr) && td.AvailableRounds > 0 && td.FailoverCount == 0 && td.Rounds > td.AvailableRounds {
			td.Rounds = td.AvailableRounds
			if td.AvailRatioSum > float64(td.Rounds) {
				td.AvailRatioSum = float64(td.Rounds)
			}
			byDate[lastMeasuredDate] = td
		}
	}

	var (
		observedDays int
		totalRounds  int
		availRounds  int
		availRatio   float64
		effSum       int64
		effCount     int
		rawSum       int64
		rawCount     int
		activeSec    int64
		failovers    int
		probeTotal   int
		probePassed  int
	)

	days := make([]DailyBarView, MaxDays)
	baseDate := now.Local()
	for i := 0; i < MaxDays; i++ {
		dt := baseDate.AddDate(0, 0, -(MaxDays-1)+i).Format("2006-01-02")
		d, ok := byDate[dt]
		if !ok || (d.Rounds == 0 && d.ActiveSeconds == 0 && d.FailoverCount == 0) {
			days[i] = DailyBarView{Date: dt, State: "no_data"}
			continue
		}
		observedDays++
		totalRounds += d.Rounds
		availRounds += d.AvailableRounds
		availRatio += d.AvailRatioSum
		effSum += d.EffDelaySumMS
		effCount += d.EffDelayCount
		rawSum += d.RawDelaySumMS
		rawCount += d.RawDelayCount
		activeSec += d.ActiveSeconds
		failovers += d.FailoverCount
		probeTotal += d.ProbeTotal
		probePassed += d.ProbePassed

		bar := DailyBarView{
			Date:          dt,
			State:         dayBarState(d),
			ActiveHours:   round1(float64(d.ActiveSeconds) / 3600.0),
			FailoverCount: d.FailoverCount,
		}
		if d.Rounds > 0 {
			u := round1(float64(d.AvailableRounds) * 100 / float64(d.Rounds))
			bar.UptimePct = &u
		}
		if d.EffDelayCount > 0 {
			avg := int(math.Round(float64(d.EffDelaySumMS) / float64(d.EffDelayCount)))
			bar.AvgEffectiveDelayMS = &avg
		}
		if d.ProbeTotal > 0 {
			p := round1(float64(d.ProbePassed) * 100 / float64(d.ProbeTotal))
			bar.ProbePassRatePct = &p
		}
		days[i] = bar
	}

	activeHours := round1(float64(activeSec) / 3600.0)
	summary := ReputationSummary{
		WindowDays:     MaxDays,
		ObservedDays:   observedDays,
		QuotaExhausted: isProvider && quotaExhausted,
		ActiveHours:    activeHours,
		FailoverCount:  failovers,
		ProbeTotal:     probeTotal,
		ProbePassed:    probePassed,
		Days:           days,
	}
	if totalRounds > 0 {
		u := round1(float64(availRounds) * 100 / float64(totalRounds))
		summary.UptimePct = &u
		na := round1(availRatio * 100 / float64(totalRounds))
		summary.AvgNodeAvailabilityPct = &na
	}
	if effCount > 0 {
		avgEff := int(math.Round(float64(effSum) / float64(effCount)))
		summary.AvgEffectiveDelayMS = &avgEff
	}
	if rawCount > 0 {
		avgRaw := int(math.Round(float64(rawSum) / float64(rawCount)))
		summary.AvgRawDelayMS = &avgRaw
	}
	if probeTotal > 0 {
		pp := round1(float64(probePassed) * 100 / float64(probeTotal))
		summary.ProbePassRatePct = &pp
	}
	if activeSec >= 300 {
		rawHours := float64(activeSec) / 3600.0
		rate := round2(float64(failovers) / rawHours)
		summary.FailoversPerActiveHour = &rate
		if failovers > 0 {
			mtbf := round1(rawHours / float64(failovers))
			summary.MTBFHours = &mtbf
		}
	}

	grade, label, advice := gradeSummary(summary, isProvider, role, quotaExhausted)
	summary.Grade = grade
	summary.GradeLabel = label
	summary.Advice = advice
	return summary
}

func gradeSummary(s ReputationSummary, isProvider bool, role string, quotaExhausted bool) (string, string, string) {
	if s.ObservedDays == 0 || (s.UptimePct == nil && s.ActiveHours < 0.2) {
		if isProvider && quotaExhausted {
			return "insufficient", "流量已耗尽", "套餐流量已耗尽，口碑采样已冻结"
		}
		return "insufficient", "数据积累中", "继续运行以积累实测样本"
	}
	uptime := 100.0
	if s.UptimePct != nil {
		uptime = *s.UptimePct
	}
	failRate := 0.0
	if s.FailoversPerActiveHour != nil {
		failRate = *s.FailoversPerActiveHour
	}
	probeRate := 100.0
	if s.ProbePassRatePct != nil {
		probeRate = *s.ProbePassRatePct
	}

	if !isProvider {
		switch {
		case uptime >= 97 && failRate <= 0.15:
			return "excellent", "极稳推荐", "在线率高且极少切流，适合长期优先使用"
		case uptime >= 90 && failRate <= 0.45:
			return "good", "整体稳健", "日常可用性良好，偶有波动可自动消化"
		case uptime >= 75:
			return "watch", "偶有波动", "部分节点偶有掉线，建议保留多机场互备"
		default:
			return "poor", "不稳定", "近期频繁不可用，不建议长期锁定"
		}
	}

	earlySample := s.ObservedDays < 2 && s.ActiveHours < 6.0
	var grade, label, advice string
	switch {
	case uptime >= 97 && failRate <= 0.15 && probeRate >= 80:
		grade, label = "excellent", "主力推荐"
		if role == "reserve" {
			advice = "备用表现极稳，可升为主用"
		} else {
			advice = "低延迟且极少切流，推荐作主力"
		}
	case uptime >= 90 && failRate <= 0.40 && probeRate >= 60:
		grade, label = "good", "表现稳健"
		advice = "整体稳定可靠，可保留在主备队列"
	case earlySample && uptime >= 90 && probeRate >= 75 && failRate < 3.0:
		grade, label = "watch", "偶有切流"
		advice = "首日样本较少；节点池在线正常，个别节点有过切流，继续观察"
	case uptime >= 95 && probeRate >= 75 && failRate <= 1.5:
		grade, label = "watch", "偶有切流"
		if role == "primary" {
			advice = "节点池在线正常，但单节点偶有切流，建议继续观察"
		} else {
			advice = "节点池在线正常，个别节点存在波动，适合作为备用"
		}
	case uptime >= 78 && failRate <= 1.0 && probeRate >= 60:
		grade, label = "watch", "建议观察"
		if role == "primary" {
			advice = "近期切流偏多，建议暂降为备用观察"
		} else {
			advice = "近期存在波动，建议仅作备用观察"
		}
	default:
		grade, label = "poor", "不稳定"
		if uptime >= 95 && probeRate >= 75 {
			advice = "节点池在线，但实战单节点切流频繁，建议调为备用"
		} else if probeRate < 60 && uptime >= 90 {
			advice = "业务探针通过率偏低或切流频繁，建议调为备用"
		} else {
			advice = "在线率偏低或频繁断流，建议降为备用或评估淘汰"
		}
	}

	if quotaExhausted {
		if grade == "excellent" || grade == "good" {
			advice = "耗尽前表现稳健；当前流量已用尽（采样已冻结），建议升档套餐容量或补充流量包"
		} else {
			advice = "套餐流量已耗尽，口碑采样已冻结"
		}
	}
	return grade, label, advice
}

// ProviderSummary returns the 30-day rolling reputation summary for providerID.
func (l *Ledger) ProviderSummary(providerID, role string, now time.Time) ReputationSummary {
	return l.ProviderSummaryWithQuota(providerID, role, false, now)
}

// ProviderSummaryWithQuota returns the 30-day rolling reputation summary for providerID,
// isolating quota exhaustion from transport downtime and self-healing unprobed zero days.
func (l *Ledger) ProviderSummaryWithQuota(providerID, role string, quotaExhausted bool, now time.Time) ReputationSummary {
	t := l.nowOr(now)
	if l == nil {
		return summarizeStats(nil, true, role, quotaExhausted, t)
	}
	l.mu.RLock()
	entries := append([]DailyStats(nil), l.data.Providers[providerID]...)
	l.mu.RUnlock()
	return summarizeStats(entries, true, role, quotaExhausted, t)
}

// RegionSummary returns the 30-day rolling reputation summary for regionID.
func (l *Ledger) RegionSummary(regionID string, now time.Time) ReputationSummary {
	t := l.nowOr(now)
	if l == nil {
		return summarizeStats(nil, false, "", false, t)
	}
	l.mu.RLock()
	entries := append([]DailyStats(nil), l.data.Regions[regionID]...)
	l.mu.RUnlock()
	return summarizeStats(entries, false, "", false, t)
}

func gradeRank(grade string) int {
	switch grade {
	case "excellent":
		return 0
	case "good":
		return 1
	case "watch":
		return 2
	case "poor":
		return 3
	default:
		return 4
	}
}

// BuildMonthlyReview constructs an aggregated 30-day review and actionable tuning advice.
func (l *Ledger) BuildMonthlyReview(providers []ReviewEntity, regions []ReviewEntity, now time.Time) MonthlyReview {
	t := l.nowOr(now)
	var updatedAt int64
	if l != nil {
		l.mu.RLock()
		updatedAt = l.data.UpdatedAt
		l.mu.RUnlock()
	}

	provItems := make([]MonthlyProviderItem, 0, len(providers))
	maxObserved := 0
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		sum := l.ProviderSummaryWithQuota(p.ID, p.Role, p.QuotaExhausted, t)
		if sum.ObservedDays > maxObserved {
			maxObserved = sum.ObservedDays
		}
		name := strings.TrimSpace(p.DisplayName)
		if name == "" {
			name = p.ID
		}
		provItems = append(provItems, MonthlyProviderItem{
			ID:                     p.ID,
			DisplayName:            name,
			Role:                   p.Role,
			QuotaExhausted:         p.QuotaExhausted,
			Grade:                  sum.Grade,
			GradeLabel:             sum.GradeLabel,
			UptimePct:              sum.UptimePct,
			AvgEffectiveDelayMS:    sum.AvgEffectiveDelayMS,
			ActiveHours:            sum.ActiveHours,
			FailoverCount:          sum.FailoverCount,
			FailoversPerActiveHour: sum.FailoversPerActiveHour,
			ProbePassRatePct:       sum.ProbePassRatePct,
			Advice:                 sum.Advice,
		})
	}
	sort.SliceStable(provItems, func(i, j int) bool {
		if gradeRank(provItems[i].Grade) != gradeRank(provItems[j].Grade) {
			return gradeRank(provItems[i].Grade) < gradeRank(provItems[j].Grade)
		}
		di, dj := math.MaxInt, math.MaxInt
		if provItems[i].AvgEffectiveDelayMS != nil {
			di = *provItems[i].AvgEffectiveDelayMS
		}
		if provItems[j].AvgEffectiveDelayMS != nil {
			dj = *provItems[j].AvgEffectiveDelayMS
		}
		if di != dj {
			return di < dj
		}
		return provItems[i].ID < provItems[j].ID
	})

	regItems := make([]MonthlyRegionItem, 0, len(regions))
	for _, r := range regions {
		sum := l.RegionSummary(r.ID, t)
		if sum.ObservedDays > maxObserved {
			maxObserved = sum.ObservedDays
		}
		if sum.ObservedDays == 0 {
			continue
		}
		name := strings.TrimSpace(r.DisplayName)
		if name == "" {
			name = r.ID
		}
		regItems = append(regItems, MonthlyRegionItem{
			ID:                  r.ID,
			DisplayName:         name,
			Grade:               sum.Grade,
			GradeLabel:          sum.GradeLabel,
			UptimePct:           sum.UptimePct,
			AvgEffectiveDelayMS: sum.AvgEffectiveDelayMS,
			ActiveHours:         sum.ActiveHours,
			FailoverCount:       sum.FailoverCount,
		})
	}
	sort.SliceStable(regItems, func(i, j int) bool {
		if gradeRank(regItems[i].Grade) != gradeRank(regItems[j].Grade) {
			return gradeRank(regItems[i].Grade) < gradeRank(regItems[j].Grade)
		}
		di, dj := math.MaxInt, math.MaxInt
		if regItems[i].AvgEffectiveDelayMS != nil {
			di = *regItems[i].AvgEffectiveDelayMS
		}
		if regItems[j].AvgEffectiveDelayMS != nil {
			dj = *regItems[j].AvgEffectiveDelayMS
		}
		if di != dj {
			return di < dj
		}
		return regItems[i].ID < regItems[j].ID
	})
	if len(regItems) > 8 {
		regItems = regItems[:8]
	}

	var recs []string
	var frozenNames []string
	var bestReserve *MonthlyProviderItem
	var weakPrimary *MonthlyProviderItem
	for i := range provItems {
		item := &provItems[i]
		if item.QuotaExhausted {
			if item.Grade == "excellent" || item.Grade == "good" {
				recs = append(recs, fmt.Sprintf("「%s」耗尽前%s，建议升档套餐容量或补充流量包。", item.DisplayName, item.GradeLabel))
			} else if item.Grade == "insufficient" {
				frozenNames = append(frozenNames, item.DisplayName)
			}
			continue
		}
		if item.Role == "reserve" && (item.Grade == "excellent" || item.Grade == "good") && bestReserve == nil {
			bestReserve = item
		}
		if item.Role == "primary" && (item.Grade == "watch" || item.Grade == "poor") && weakPrimary == nil {
			weakPrimary = item
		}
		if item.Grade == "watch" && item.GradeLabel == "偶有切流" {
			recs = append(recs, fmt.Sprintf("「%s」节点池在线正常，偶有单节点切流（%d 次），继续观察即可。", item.DisplayName, item.FailoverCount))
		} else if item.Grade == "poor" {
			recs = append(recs, fmt.Sprintf("「%s」%s。", item.DisplayName, item.Advice))
		}
	}
	if len(frozenNames) > 0 {
		recs = append(recs, fmt.Sprintf("「%s」流量已耗尽，口碑采样已冻结。", strings.Join(frozenNames, "」「")))
	}
	if bestReserve != nil && weakPrimary != nil {
		recs = append(recs, fmt.Sprintf("备用「%s」（%s）综合表现优于主用「%s」，可考虑对调主备。", bestReserve.DisplayName, bestReserve.GradeLabel, weakPrimary.DisplayName))
	} else if bestReserve != nil {
		recs = append(recs, fmt.Sprintf("备用「%s」表现稳健，主力到期时可直接顶替。", bestReserve.DisplayName))
	}
	if len(regItems) > 0 && (regItems[0].Grade == "excellent" || regItems[0].Grade == "good") {
		delayNote := ""
		if regItems[0].AvgEffectiveDelayMS != nil {
			delayNote = fmt.Sprintf("（等效 %dms）", *regItems[0].AvgEffectiveDelayMS)
		}
		recs = append(recs, fmt.Sprintf("当前最稳地区为「%s」%s，自动选优优先使用。", regItems[0].DisplayName, delayNote))
	}
	if len(recs) == 0 {
		if maxObserved == 0 {
			recs = append(recs, "正在积累首轮实测样本，保持运行即可自动生成口碑参考。")
		} else {
			recs = append(recs, "各机场与地区整体表现平稳，无需调整主备。")
		}
	}

	headline := fmt.Sprintf("近 %d 天口碑账本（已累积 %d 天实测）", MaxDays, maxObserved)
	if maxObserved == 0 {
		headline = "30 天口碑账本（正在积累首日样本）"
	}
	return MonthlyReview{
		WindowDays:      MaxDays,
		ObservedDays:    maxObserved,
		UpdatedAt:       updatedAt,
		Headline:        headline,
		Recommendations: recs,
		Providers:       provItems,
		Regions:         regItems,
	}
}
