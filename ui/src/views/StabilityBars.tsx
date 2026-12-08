import { useState } from 'react';
import { providerName } from '../lib/format';
import type {
  DailyBarView,
  MonthlyReviewSummary,
  NodeStabilityView,
  ReputationSummary,
  StatusSnapshot,
  TimelineSlot,
} from '../types';

export const STABILITY_LABELS: Record<string, string> = {
  healthy: '健康稳定',
  warning: '部分波动',
  degraded: '已降级',
  exhausted: '流量耗尽',
  down: '不可用',
  unknown: '待采样',
};

export function stabilityText(state?: string | null): string {
  return STABILITY_LABELS[state || 'unknown'] || '待采样';
}

export function formatRateBps(bps?: number | null): string | null {
  if (bps == null || !Number.isFinite(bps) || bps <= 0) return null;
  if (bps >= 1024 * 1024) return `${(bps / (1024 * 1024)).toFixed(1)} MB/s`;
  if (bps >= 1024) return `${Math.round(bps / 1024)} KB/s`;
  return `${Math.round(bps)} B/s`;
}

export function StabilityPill({ state, extra }: { state?: string | null; extra?: string }) {
  const s = state || 'unknown';
  return (
    <span className={`nf-stability-pill is-${s}`}>
      <span className={`nf-status-dot is-${s}`} aria-hidden="true" />
      <span>{stabilityText(s)}{extra ? ` · ${extra}` : ''}</span>
    </span>
  );
}

const slotTone = (state: string) => {
  switch (state) {
    case 'ok':
      return 'is-ok';
    case 'degraded':
      return 'is-degraded';
    case 'down':
      return 'is-down';
    default:
      return 'is-unknown';
  }
};

const formatHHMM = (unixSec: number) =>
  new Date(unixSec * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

export function Timeline2hStrip({ slots, label }: { slots?: TimelineSlot[] | null; label: string }) {
  if (!slots || !slots.length) return null;
  const activeCount = slots.filter(s => s.state !== 'unknown').length;
  const okCount = slots.filter(s => s.state === 'ok').length;
  const okPct = activeCount > 0 ? Math.round((okCount * 100) / activeCount) : null;
  const centerMeta = okPct == null
    ? '待采样'
    : activeCount < slots.length
      ? `已采样 ${activeCount * 5}m · 平稳 ${okPct}%`
      : `近 2h 平稳 ${okPct}%`;
  return (
    <div className="nf-timeline-block" aria-label={`${label} 近 2 小时稳定性时间条`}>
      <div className="nf-bars-strip" role="list">
        {slots.map((slot, idx) => {
          const timeStr = slot.bucket_unix > 0 ? formatHHMM(slot.bucket_unix) : `时段 ${idx + 1}`;
          const stateStr = slot.state === 'ok' ? '健康' : slot.state === 'degraded' ? '波动/降级' : slot.state === 'down' ? '不可用' : '启动前/未采样';
          const detail = [
            `${timeStr} · ${stateStr}`,
            slot.best_effective_delay_ms ? `等效 ${slot.best_effective_delay_ms} ms` : null,
            slot.total_nodes > 0 ? `健康节点 ${slot.healthy_nodes}/${slot.total_nodes}` : null,
            slot.failover_count > 0 ? `切换 ${slot.failover_count} 次` : null,
          ].filter(Boolean).join(' · ');
          return (
            <span
              key={slot.bucket_unix || idx}
              role="listitem"
              className={`nf-bar-pill ${slotTone(slot.state)}`}
              title={detail}
              aria-label={detail}
            />
          );
        })}
      </div>
      <div className="nf-bars-meta">
        <span>2h 前</span>
        <span>{centerMeta}</span>
        <span>现在</span>
      </div>
    </div>
  );
}

export function Ledger30dStrip({ days, label }: { days?: DailyBarView[] | null; label: string }) {
  if (!days || !days.length) return null;
  return (
    <div className="nf-timeline-block" aria-label={`${label} 近 30 天运行记录条`}>
      <div className="nf-bars-strip is-30d" role="list">
        {days.map((day) => {
          const stateStr = day.state === 'ok' ? '平稳' : day.state === 'degraded' ? '有波动' : day.state === 'down' ? '异常' : '无记录';
          const detail = [
            `${day.date} · ${stateStr}`,
            day.uptime_pct != null ? `可用率 ${day.uptime_pct.toFixed(1)}%` : null,
            day.avg_effective_delay_ms != null ? `等效 ${day.avg_effective_delay_ms} ms` : null,
            day.active_hours > 0 ? `在用 ${day.active_hours.toFixed(1)}h` : null,
            day.failover_count > 0 ? `故障切流 ${day.failover_count} 次` : null,
          ].filter(Boolean).join(' · ');
          return (
            <span
              key={day.date}
              role="listitem"
              className={`nf-bar-pill ${slotTone(day.state)}`}
              title={detail}
              aria-label={detail}
            />
          );
        })}
      </div>
      <div className="nf-bars-meta">
        <span>30 天前</span>
        <span>今日</span>
      </div>
    </div>
  );
}

export function NodePenaltyDetails({ nodes, snapshot }: { nodes?: NodeStabilityView[] | null; snapshot: StatusSnapshot }) {
  if (!nodes || !nodes.length) return null;
  const maxBarScale = 1200;
  return (
    <details className="nf-node-drawer">
      <summary>查看节点稳定性明细（{nodes.length} 个）</summary>
      <ul className="nf-node-list">
        {nodes.map((node) => {
          const raw = node.raw_delay_ms ?? 0;
          const eff = node.effective_delay_ms;
          const bwDelta = node.bandwidth_delta_ms ?? 0;
          const bwPen = bwDelta > 0 ? bwDelta : 0;
          const bwBonus = bwDelta < 0 ? -bwDelta : 0;
          const peakLabel = formatRateBps(node.peak_bps);
          const totalPen = node.jitter_ms + node.node_penalty_ms + node.provider_penalty_ms + bwPen;
          const denom = Math.max(maxBarScale, eff ?? raw);
          const wRaw = raw > 0 ? Math.max(3, Math.round((raw / denom) * 100)) : 0;
          const wJit = node.jitter_ms > 0 ? Math.max(2, Math.round((node.jitter_ms / denom) * 100)) : 0;
          const wPen = (node.node_penalty_ms + node.provider_penalty_ms + bwPen) > 0
            ? Math.max(4, Math.round(((node.node_penalty_ms + node.provider_penalty_ms + bwPen) / denom) * 100))
            : 0;
          return (
            <li key={node.uid} className={`nf-node-item ${node.active_egresses.length ? 'is-in-use' : ''}`}>
              <div className="nf-node-head">
                <div className="nf-node-title">
                  <span className={`nf-status-dot is-${node.state}`} aria-hidden="true" />
                  <strong>{node.name}</strong>
                  <span className="nf-node-tag">{providerName(snapshot, node.provider_id)}</span>
                  <span className="nf-node-tag">{node.bucket_label}</span>
                  {peakLabel && <span className="nf-node-tag is-peak">峰值 {peakLabel}</span>}
                  {node.active_egresses.map((eg) => (
                    <span key={eg} className="nf-node-tag is-active">在用：{eg}</span>
                  ))}
                </div>
                <span className={`nf-node-eff ${totalPen > 100 ? 'is-penalized' : ''}`}>
                  {eff != null ? `等效 ${eff} ms` : node.state === 'exhausted' ? '流量耗尽' : node.state === 'down' ? '不可用' : '待采样'}
                </span>
              </div>
              <div className="nf-penalty-row">
                <div className="nf-penalty-bar" aria-hidden="true">
                  {wRaw > 0 && <span className="is-raw" style={{ width: `${wRaw}%` }} />}
                  {wJit > 0 && <span className="is-jitter" style={{ width: `${wJit}%` }} />}
                  {wPen > 0 && <span className="is-penalty" style={{ width: `${wPen}%` }} />}
                </div>
                <small className="nf-penalty-breakdown">
                  {raw > 0 ? `原始 ${raw}ms` : node.state === 'exhausted' ? '套餐流量已耗尽' : '未取得原始延迟'}
                  {node.jitter_ms > 0 ? ` + 抖动 ${node.jitter_ms}ms` : ''}
                  {node.node_penalty_ms > 0 ? ` + 单节点罚时 ${node.node_penalty_ms}ms` : ''}
                  {bwPen > 0 ? ` + 限速罚时 ${bwPen}ms` : ''}
                  {bwBonus > 0 ? ` - 高速优待 ${bwBonus}ms` : ''}
                  {node.provider_penalty_ms > 0 ? ` + 附加罚时 ${node.provider_penalty_ms}ms` : ''}
                </small>
              </div>
            </li>
          );
        })}
      </ul>
    </details>
  );
}

export function LedgerInspectorSection({ ledger, label }: { ledger?: ReputationSummary | null; label: string }) {
  if (!ledger) return null;
  const failRateStr = ledger.failovers_per_active_hour != null
    ? `${ledger.failovers_per_active_hour.toFixed(2)} 次/h`
    : ledger.active_hours > 0 ? '< 0.01 次/h' : '未累计在用时长';
  return (
    <section className="nf-ledger-section" aria-label={`${label} 近 30 天运行统计`}>
      <h3>近 30 天运行统计</h3>
      <div className="nf-ledger-grade-row">
        <span className={`nf-grade-pill is-${ledger.grade}`}>{ledger.grade_label}</span>
        <small>已记录 {ledger.observed_days} / {ledger.window_days} 天{ledger.quota_exhausted ? ' · 流量耗尽' : ''}</small>
      </div>
      <Ledger30dStrip days={ledger.days} label={label} />
      <dl className="nf-inspector-facts">
        <div><dt>30 天可用率</dt><dd>{ledger.uptime_pct != null ? `${ledger.uptime_pct.toFixed(1)}%` : '暂无样本'}</dd></div>
        <div><dt>均值等效延迟</dt><dd>{ledger.avg_effective_delay_ms != null ? `${ledger.avg_effective_delay_ms} ms` : '暂无样本'}{ledger.avg_raw_delay_ms != null ? `（原始 ${ledger.avg_raw_delay_ms} ms）` : ''}</dd></div>
        {formatRateBps(ledger.peak_bandwidth_bps) && <div><dt>历史峰值网速</dt><dd>{formatRateBps(ledger.peak_bandwidth_bps)}</dd></div>}
        <div><dt>在用 / 切流</dt><dd>{ledger.active_hours.toFixed(1)}h · {ledger.failover_count} 次（{failRateStr}）</dd></div>
        {ledger.mtbf_hours != null && <div><dt>平均无切流间隔</dt><dd>{ledger.mtbf_hours.toFixed(1)}h</dd></div>}
        <div><dt>探针通过率</dt><dd>{ledger.probe_pass_rate_pct != null ? `${ledger.probe_pass_rate_pct.toFixed(1)}%（${ledger.probe_passed}/${ledger.probe_total}）` : '暂无探针记录'}</dd></div>
      </dl>
    </section>
  );
}

function buildMonthlyMarkdown(review: MonthlyReviewSummary): string {
  const lines = [
    `# NetFleet ${review.headline}`,
    '',
    ...review.providers.map(p =>
      `- **${p.display_name}**（${p.role === 'reserve' ? '备用' : '主力'} · ${p.grade_label}）：可用率 ${p.uptime_pct != null ? `${p.uptime_pct.toFixed(1)}%` : '--'}，均值等效 ${p.avg_effective_delay_ms ?? '--'}ms，累计在用 ${p.active_hours.toFixed(1)}h，故障切流 ${p.failover_count} 次`,
    ),
  ];
  return lines.join('\n');
}

export function MonthlyReviewCard({ review }: { review?: MonthlyReviewSummary | null }) {
  const [copied, setCopied] = useState(false);
  if (!review || !review.providers.length) return null;
  const copyReport = async () => {
    try {
      await navigator.clipboard?.writeText(buildMonthlyMarkdown(review));
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  };
  return (
    <section className="nf-monthly-review" aria-label="近 30 天运行统计">
      <div className="nf-monthly-head">
        <h3>{review.headline}</h3>
        <button type="button" className="nf-button-secondary" onClick={copyReport}>
          {copied ? '已复制' : '复制统计'}
        </button>
      </div>
      <div className="nf-unifi-sla-grid">
        {review.providers.map((item) => {
          const exhausted = Boolean(item.quota_exhausted);
          const pillLabel = exhausted && item.grade === 'insufficient' ? '流量已耗尽' : item.grade_label;
          return (
            <div key={item.id} className={`nf-unifi-sla-tile${exhausted ? ' is-exhausted' : ''}`}>
              <div className="nf-unifi-sla-head">
                <div className="nf-unifi-sla-title">
                  <strong>{item.display_name}</strong>
                  <small>{item.role === 'reserve' ? '备用' : '主力'}{formatRateBps(item.peak_bandwidth_bps) ? ` · 峰值 ${formatRateBps(item.peak_bandwidth_bps)}` : ''}</small>
                </div>
                <span className={`nf-grade-pill is-${item.grade}`}>{pillLabel}</span>
              </div>
              <dl className="nf-unifi-sla-metrics">
                <div>
                  <dt>可用率</dt>
                  <dd>{item.uptime_pct != null ? `${item.uptime_pct.toFixed(1)}%` : '--'}</dd>
                </div>
                <div>
                  <dt>均值延迟</dt>
                  <dd>{item.avg_effective_delay_ms != null ? `${item.avg_effective_delay_ms} ms` : '--'}</dd>
                </div>
                <div>
                  <dt>在用 / 切流</dt>
                  <dd className={item.failover_count > 0 ? 'is-warn' : ''}>{item.active_hours.toFixed(1)}h / {item.failover_count} 次</dd>
                </div>
              </dl>
            </div>
          );
        })}
      </div>
    </section>
  );
}
