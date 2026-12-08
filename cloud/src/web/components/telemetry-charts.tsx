import type { Trend } from "../../contracts.js";
import { formatBps, formatShortTime, rttTier } from "../api.js";

export function ThroughputSparkline({
  points,
  label,
}: {
  points: Trend[];
  label: string;
}) {
  const recent = points.slice(-24);
  const series = recent.map((point) => point.download_bps ?? point.upload_bps ?? 0);
  if (series.length < 2) {
    return <span className="muted mono-xs">暂无采样</span>;
  }
  const width = 112;
  const height = 26;
  const padY = 3;
  const max = Math.max(1, ...series);
  const coords = series.map((value, index) => {
    const x = (index / (series.length - 1)) * width;
    const y = height - padY - (value / max) * (height - padY * 2);
    return { x: Number(x.toFixed(1)), y: Number(y.toFixed(1)) };
  });
  const line = coords.map((p, idx) => `${idx === 0 ? "M" : "L"}${p.x} ${p.y}`).join(" ");
  const area = `${line} L${width} ${height} L0 ${height} Z`;
  const last = coords[coords.length - 1];

  return (
    <svg
      className="sparkline-svg"
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      aria-label={label}
    >
      <path className="spark-area" d={area} />
      <path className="spark-line" d={line} />
      <circle className="spark-dot" cx={last.x} cy={last.y} r="2.2" />
    </svg>
  );
}

export function PulseStrip({
  points,
  online,
  slots = 40,
}: {
  points: Trend[];
  online: boolean;
  slots?: number;
}) {
  const slice = points.slice(-slots);
  const pad = Math.max(0, slots - slice.length);
  const width = slots * 6;
  const height = 22;

  return (
    <svg
      className="pulse-svg"
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      aria-label={
        slice.length
          ? `${slice.length} 个心跳采样窗口（${online ? "在线" : "离线"}）`
          : "暂无心跳历史"
      }
    >
      {Array.from({ length: slots }, (_, index) => {
        const point = index >= pad ? slice[index - pad] : undefined;
        const tier = point ? rttTier(point.rtt_ms) : "empty";
        const cls = point
          ? tier === "high"
            ? "pulse-tick is-high"
            : tier === "mid"
              ? "pulse-tick is-mid"
              : "pulse-tick is-ok"
          : "pulse-tick is-empty";
        return (
          <rect
            key={index}
            className={cls}
            x={index * 6 + 1}
            y={point ? 2 : 6}
            width="3.6"
            height={point ? 18 : 10}
            rx="1.2"
          >
            {point && (
              <title>
                {`${formatShortTime(point.at)} · ${
                  point.rtt_ms != null ? `${point.rtt_ms} ms` : "无 RTT"
                } · 下行 ${formatBps(point.download_bps)}`}
              </title>
            )}
          </rect>
        );
      })}
    </svg>
  );
}

export function ThroughputAreaChart({ points }: { points: Trend[] }) {
  const recent = points.slice(-48);
  const down = recent.map((p) => p.download_bps ?? 0);
  const up = recent.map((p) => p.upload_bps ?? 0);
  const hasAny = recent.some(
    (p) => p.download_bps != null || p.upload_bps != null,
  );
  if (recent.length < 2 || !hasAny) {
    return (
      <div className="chart-empty">
        <p className="muted">至少需要 2 个速率采样窗口才能绘制吞吐趋势。</p>
      </div>
    );
  }

  const width = 620;
  const height = 160;
  const padX = 6;
  const padY = 12;
  const maxRate = Math.max(1000, ...down, ...up);
  const plotW = width - padX * 2;
  const plotH = height - padY * 2;

  const toPath = (values: number[]) =>
    values
      .map((val, idx) => {
        const x = padX + (idx / (values.length - 1)) * plotW;
        const y = padY + plotH - (val / maxRate) * plotH;
        return `${idx === 0 ? "M" : "L"}${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(" ");

  const downLine = toPath(down);
  const downArea = `${downLine} L${(padX + plotW).toFixed(1)} ${padY + plotH} L${padX} ${padY + plotH} Z`;
  const upLine = toPath(up);
  const peakDown = Math.max(...down);
  const peakUp = Math.max(...up);
  const latest = recent[recent.length - 1];

  return (
    <div className="chart-frame">
      <div className="chart-meta-row">
        <div className="chart-legend">
          <span className="legend-item">
            <span className="legend-swatch is-primary" aria-hidden="true" />
            下行 <strong>{formatBps(latest.download_bps)}</strong>
            <span className="muted">峰值 {formatBps(peakDown)}</span>
          </span>
          <span className="legend-item">
            <span className="legend-swatch is-secondary" aria-hidden="true" />
            上行 <strong>{formatBps(latest.upload_bps)}</strong>
            <span className="muted">峰值 {formatBps(peakUp)}</span>
          </span>
        </div>
        <span className="muted mono-xs">量程上限 {formatBps(maxRate)}</span>
      </div>
      <svg
        className="telemetry-svg"
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label="上下行吞吐趋势图"
      >
        {[0, 0.25, 0.5, 0.75, 1].map((step) => {
          const y = Number((padY + plotH * step).toFixed(1));
          return (
            <line
              key={step}
              className="chart-grid"
              x1={padX}
              y1={y}
              x2={width - padX}
              y2={y}
            />
          );
        })}
        <path className="chart-area-primary" d={downArea} />
        <path className="chart-line-secondary" d={upLine} />
        <path className="chart-line-primary" d={downLine} />
      </svg>
      <div className="chart-axis mono-xs muted">
        <span>{formatShortTime(recent[0].at)}</span>
        <span>{recent.length} 个窗口（10 分钟粒度）</span>
        <span>{formatShortTime(latest.at)}</span>
      </div>
    </div>
  );
}

export function RttBarChart({ points }: { points: Trend[] }) {
  const recent = points.slice(-40).filter((p) => p.rtt_ms != null);
  if (!recent.length) {
    return (
      <div className="chart-empty">
        <p className="muted">近期采样窗口内暂无出口 RTT 测量数据。</p>
      </div>
    );
  }

  const width = 620;
  const height = 136;
  const padX = 6;
  const padY = 12;
  const plotW = width - padX * 2;
  const plotH = height - padY * 2;
  const values = recent.map((p) => p.rtt_ms ?? 0);
  const maxRtt = Math.max(50, ...values);
  const avgRtt = Math.round(values.reduce((sum, v) => sum + v, 0) / values.length);
  const latestRtt = values[values.length - 1];
  const slotW = plotW / recent.length;
  const barW = Math.max(3, Math.min(12, slotW - 3));

  return (
    <div className="chart-frame">
      <div className="chart-meta-row">
        <div className="chart-legend">
          <span className="legend-item">
            最新 <strong>{latestRtt} ms</strong>
          </span>
          <span className="legend-item">
            均值 <strong>{avgRtt} ms</strong>
          </span>
          <span className="legend-item">
            峰值 <strong>{Math.max(...values)} ms</strong>
          </span>
        </div>
        <span className="muted mono-xs">量程 0–{maxRtt} ms</span>
      </div>
      <svg
        className="telemetry-svg"
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label="出口 RTT 延迟柱状图"
      >
        {[0, 0.5, 1].map((step) => {
          const y = Number((padY + plotH * step).toFixed(1));
          return (
            <line
              key={step}
              className="chart-grid"
              x1={padX}
              y1={y}
              x2={width - padX}
              y2={y}
            />
          );
        })}
        {recent.map((point, index) => {
          const value = point.rtt_ms ?? 0;
          const barH = Math.max(4, (value / maxRtt) * plotH);
          const x = padX + index * slotW + (slotW - barW) / 2;
          const y = padY + plotH - barH;
          const tier = rttTier(value);
          return (
            <rect
              key={point.at}
              className={`rtt-bar is-${tier}`}
              x={Number(x.toFixed(1))}
              y={Number(y.toFixed(1))}
              width={Number(barW.toFixed(1))}
              height={Number(barH.toFixed(1))}
              rx="1.5"
            >
              <title>{`${formatShortTime(point.at)} · ${value} ms`}</title>
            </rect>
          );
        })}
      </svg>
      <div className="chart-axis mono-xs muted">
        <span>{formatShortTime(recent[0].at)}</span>
        <span>{recent.length} 个延迟窗口</span>
        <span>{formatShortTime(recent[recent.length - 1].at)}</span>
      </div>
    </div>
  );
}

export function QuotaProgressSvg({
  remaining,
  total,
}: {
  remaining: number;
  total: number;
}) {
  const ratio = total > 0 ? Math.max(0, Math.min(1, remaining / total)) : 0;
  const fillWidth = Number((ratio * 200).toFixed(1));
  const tone = ratio <= 0.1 ? "is-danger" : ratio <= 0.25 ? "is-warn" : "is-ok";

  return (
    <svg
      className="quota-svg"
      viewBox="0 0 200 8"
      preserveAspectRatio="none"
      role="img"
      aria-label={`剩余配额 ${Math.round(ratio * 100)}%`}
    >
      <rect className="quota-track" x="0" y="0" width="200" height="8" rx="4" />
      <rect
        className={`quota-fill ${tone}`}
        x="0"
        y="0"
        width={fillWidth}
        height="8"
        rx="4"
      />
    </svg>
  );
}
