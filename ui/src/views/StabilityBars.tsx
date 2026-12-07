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
  return (
    <div className="nf-timeline-block" aria-label={`${label} 近 2 小时稳定性时间条`}>
      <div className="nf-bars-strip" role="list">
        {slots.map((slot, idx) => {
          const timeStr = slot.bucket_unix > 0 ? formatHHMM(slot.bucket_unix) : `时段 ${idx + 1}`;
          const stateStr = slot.state === 'ok' ? '健康' : slot.state === 'degraded' ? '波动/降级' : slot.state === 'down' ? '不可用' : '无采样';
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
        <span>{okPct == null ? '待采样' : `近 2h 平稳 ${okPct}%`}</span>
        <span>现在</span>
      </div>
    </div>
  );
}

export function Ledger30dStrip({ days, label }: { days?: DailyBarView[] | null; label: string }) {
  if (!days || !days.length) return null;
  return (
    <div className="nf-timeline-block" aria-label={`${label} 近 30 天口碑条`}>
      <div className="nf-bars-strip is-30d" role="list">
        {days.map((day) => {
          const stateStr = day.state === 'ok' ? '稳定' : day.state === 'degraded' ? '波动' : day.state === 'down' ? '欠佳' : '无记录';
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
          const totalPen = node.jitter_ms + node.node_penalty_ms + node.provider_penalty_ms;
          const denom = Math.max(maxBarScale, eff ?? raw);
          const wRaw = raw > 0 ? Math.max(3, Math.round((raw / denom) * 100)) : 0;
          const wJit = node.jitter_ms > 0 ? Math.max(2, Math.round((node.jitter_ms / denom) * 100)) : 0;
          const wPen = (node.node_penalty_ms + node.provider_penalty_ms) > 0
            ? Math.max(4, Math.round(((node.node_penalty_ms + node.provider_penalty_ms) / denom) * 100))
            : 0;
          return (
            <li key={node.uid} className={`nf-node-item ${node.active_egresses.length ? 'is-in-use' : ''}`}>
              <div className="nf-node-head">
                <div className="nf-node-title">
                  <span className={`nf-status-dot is-${node.state}`} aria-hidden="true" />
                  <strong>{node.name}</strong>
                  <span className="nf-node-tag">{providerName(snapshot, node.provider_id)}</span>
                  <span className="nf-node-tag">{node.bucket_label}</span>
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
                  {node.node_penalty_ms > 0 ? ` + 节点罚时 ${node.node_penalty_ms}ms` : ''}
                  {node.provider_penalty_ms > 0 ? ` + 机场连带 ${node.provider_penalty_ms}ms` : ''}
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
    ? `${ledger.failovers_per_active_hour.toFixed(2)} 次/在用小时`
    : ledger.active_hours > 0 ? '极低（采样累积中）' : '暂无实战计时';
  return (
    <section className="nf-ledger-section" aria-label={`${label} 30 天口碑账本`}>
      <h3>30 天口碑账本</h3>
      <div className="nf-ledger-grade-row">
        <span className={`nf-grade-pill is-${ledger.grade}`}>{ledger.grade_label}</span>
        <small>已观测 {ledger.observed_days} / {ledger.window_days} 天{ledger.quota_exhausted ? ' · 配额已冻' : ''}</small>
      </div>
      <Ledger30dStrip days={ledger.days} label={label} />
      <dl className="nf-inspector-facts">
        <div><dt>30 天可用率</dt><dd>{ledger.uptime_pct != null ? `${ledger.uptime_pct.toFixed(1)}%` : '暂无样本'}</dd></div>
        <div><dt>长期等效延迟</dt><dd>{ledger.avg_effective_delay_ms != null ? `${ledger.avg_effective_delay_ms} ms` : '暂无样本'}{ledger.avg_raw_delay_ms != null ? `（原始 ${ledger.avg_raw_delay_ms} ms）` : ''}</dd></div>
        <div><dt>实战在用 / 断流</dt><dd>{ledger.active_hours.toFixed(1)} 小时 · {ledger.failover_count} 次（{failRateStr}）</dd></div>
        {ledger.mtbf_hours != null && <div><dt>平均稳定间隔</dt><dd>{ledger.mtbf_hours.toFixed(1)} 小时 / 次</dd></div>}
        <div><dt>探针通过率</dt><dd>{ledger.probe_pass_rate_pct != null ? `${ledger.probe_pass_rate_pct.toFixed(1)}%（${ledger.probe_passed}/${ledger.probe_total}）` : '暂无探针记录'}</dd></div>
      </dl>
      <p className="nf-ledger-advice">{ledger.advice}</p>
    </section>
  );
}

function buildMonthlyMarkdown(review: MonthlyReviewSummary): string {
  const lines = [
    `# NetFleet ${review.headline}`,
    '',
    '## 月度建议',
    ...(review.recommendations.length ? review.recommendations.map(r => `- ${r}`) : ['- 暂无建议']),
    '',
    '## 机场 30 天口碑榜',
    ...review.providers.map(p =>
      `- **${p.display_name}**（${p.role === 'reserve' ? '备用' : '主用'} · ${p.grade_label}）：可用率 ${p.uptime_pct != null ? `${p.uptime_pct.toFixed(1)}%` : '待采样'}，等效 ${p.avg_effective_delay_ms ?? '--'}ms，在用 ${p.active_hours.toFixed(1)}h / 切流 ${p.failover_count} 次 — ${p.advice}`,
    ),
  ];
  return lines.join('\n');
}

export function MonthlyReviewCard({ review }: { review?: MonthlyReviewSummary | null }) {
  const [copied, setCopied] = useState(false);
  if (!review) return null;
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
    <section className="nf-monthly-review" aria-label="30 天口碑与月度调优参考">
      <div className="nf-monthly-head">
        <div>
          <h3>{review.headline}</h3>
          <p>按近 30 天在线率、切流次数与等效延迟综合评估，辅助续费与主备决策。</p>
        </div>
        <button type="button" className="nf-button-secondary" onClick={copyReport}>
          {copied ? '已复制月度报告' : '复制月度报告'}
        </button>
      </div>
      {review.providers.length > 0 && (
        <div className="nf-monthly-grades">
          {review.providers.map((item) => (
            <span key={item.id} className="nf-monthly-chip">
              <strong>{item.display_name}</strong>
              <span className={`nf-grade-pill is-${item.grade}`}>{item.grade_label}</span>
              {item.quota_exhausted && item.grade !== 'insufficient' && <small>流量已尽</small>}
              {item.uptime_pct != null && <small>在线 {item.uptime_pct.toFixed(1)}%</small>}
              {item.avg_effective_delay_ms != null && <small>{item.avg_effective_delay_ms}ms</small>}
              {item.failover_count > 0 && <small className="nf-chip-failover">切流 {item.failover_count} 次</small>}
            </span>
          ))}
        </div>
      )}
      {review.recommendations.length > 0 && (
        <ul className="nf-monthly-recs">
          {review.recommendations.map((rec, idx) => <li key={idx}>{rec}</li>)}
        </ul>
      )}
    </section>
  );
}
