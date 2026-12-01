import { AlertTriangle, BellRing, ChevronRight, Globe2, PlaneTakeoff } from 'lucide-react';
import { averageDelay, delay, displayEventName, eventDelay, eventReason, eventResult, latestDecision, providerName, regionName, sortRegionsForDisplay } from '../lib/format';
import type { EventsSnapshot, StatusSnapshot } from '../types';

type SummaryTarget = 'providers' | 'regions' | 'events';
type DigestFact = { key?: string; value: string; strong?: boolean; muted?: boolean };

// Desktop reads the same three summaries as one row per object. Each row states
// the current facts inline and opens the owning page from anywhere on the row.
function DigestRow({ icon: Icon, label, title, facts, onOpen }: {
  icon: typeof PlaneTakeoff; label: string; title: string; facts: DigestFact[]; onOpen(): void;
}) {
  return <button type="button" className="nf-desktop-digest-row" title={title} onClick={onOpen}>
    <span className="nf-desktop-digest-label"><Icon aria-hidden="true" />{label}</span>
    <span className="nf-desktop-digest-facts">{facts.map((fact, index) => <span key={index}>
      {fact.key && <span className="nf-desktop-digest-key">{fact.key}</span>}
      <span className={fact.strong ? 'nf-desktop-digest-strong' : fact.muted ? 'nf-desktop-digest-muted' : undefined}>{fact.value}</span>
    </span>)}</span>
    <ChevronRight aria-hidden="true" />
  </button>;
}

const finite = (value?: number | null) => value != null && Number.isFinite(Number(value));

const fastest = <T,>(items: T[], value: (item: T) => number | null | undefined) => items.reduce<T | null>((best, item) => {
  if (!finite(value(item))) return best;
  if (!best || Number(value(item)) < Number(value(best))) return item;
  return best;
}, null);

const joined = (values: string[]) => values.length > 0 ? values.join('、') : '暂无';

export function OverviewDigest({
  status,
  events,
  onOpen,
  platform = 'openwrt',
  showAttention = true,
  showMeasurementNote = true,
  measured,
}: {
  platform?: 'openwrt' | 'desktop';
  status: StatusSnapshot;
  events: EventsSnapshot;
  showAttention?: boolean;
  showMeasurementNote?: boolean;
  // Owner readback wins when the host runtime is fresher than the status projection.
  measured?: boolean;
  onOpen(target: SummaryTarget): void;
}) {
  const availabilityMeasured = measured ?? Boolean(
    status.active && status.runtime.netfleet_present && status.runtime.controller_available,
  );
  const availableProviders = status.providers.filter((provider) => (
    availabilityMeasured && Number(provider.available_count) > 0 && Number(provider.available_region_count) > 0
  ));
  const selectedProviders = availabilityMeasured ? status.providers.filter((provider) => provider.selected) : [];
  const fastestProvider = fastest(availableProviders, (provider) => provider.last_best_delay_ms ?? provider.best_delay_ms);
  const fastestAverageProvider = fastest(
    availableProviders.filter((provider) => Number(provider.delay_sample_count) >= 2),
    (provider) => provider.average_best_delay_ms,
  );

  const availableRegions = availabilityMeasured ? sortRegionsForDisplay(status) : [];
  const selectedRegions = availabilityMeasured ? status.regions.filter((region) => region.selected) : [];
  const fastestRegion = fastest(availableRegions, (region) => region.last_best_delay_ms);
  const fastestAverageRegion = fastest(
    availableRegions.filter((region) => Number(region.delay_sample_count) >= 2),
    (region) => region.average_best_delay_ms,
  );
  const latest = latestDecision(events.events);

  const unavailableProviders = status.providers.filter((provider) => (
    provider.selected === true &&
    provider.quota?.state !== 'exhausted' &&
    !(Number(provider.delay_sample_count) === 0 && (provider.measurement?.measured_count ?? 0) === 0 && (provider.measurement?.entries?.length ?? 0) > 0) &&
    ((provider.available_count != null && Number(provider.available_count) === 0) ||
    (provider.available_region_count != null && Number(provider.available_region_count) === 0)
    )
  ));
  const measurementFailedProviders = status.providers.filter((provider) => (
    provider.selected === true &&
    provider.quota?.state !== 'exhausted' &&
    Number(provider.delay_sample_count) === 0 &&
    (provider.measurement?.measured_count ?? 0) === 0 &&
    (provider.measurement?.entries?.length ?? 0) > 0 &&
    ((provider.available_count != null && Number(provider.available_count) === 0) ||
    (provider.available_region_count != null && Number(provider.available_region_count) === 0))
  ));
  const unavailableSelectedRegions = status.regions.filter((region) => (
    region.selected &&
    region.available_count != null && region.available_provider_count != null &&
    (Number(region.available_count) === 0 || Number(region.available_provider_count) === 0)
  ));
  const attention = [
    !status.runtime.mihomo_running ? 'Mihomo 未运行' : null,
    !status.runtime.controller_available ? '设备控制接口不可用' : null,
    platform === 'openwrt' && status.active && !status.runtime.lan_runtime?.transparent_proxy_ready ? 'LAN 透明代理不可用' : null,
    availabilityMeasured && unavailableProviders.length > 0 ? `不可用机场：${unavailableProviders.map((provider) => providerName(status, provider.id)).join('、')}` : null,
    availabilityMeasured && measurementFailedProviders.length > 0 ? `机场测速失败：${measurementFailedProviders.map((provider) => providerName(status, provider.id)).join('、')}` : null,
    unavailableSelectedRegions.length > 0 ? `当前使用地区已无可用路径：${unavailableSelectedRegions.map((region) => regionName(status, region.id)).join('、')}` : null,
  ].filter((item): item is string => Boolean(item));

  if (platform === 'desktop') return <>
    <section className="nf-desktop-digest" aria-label="机场、地区与最近决策摘要">
      <DigestRow icon={PlaneTakeoff} label="机场态势" title="查看全部机场" onOpen={() => onOpen('providers')} facts={availabilityMeasured ? [
        { value: `${availableProviders.length} / ${status.providers.length} 可用`, strong: true },
        { key: '当前使用', value: joined(selectedProviders.map((provider) => providerName(status, provider.id))) },
        { key: '最近测量最快', value: fastestProvider ? `${providerName(status, fastestProvider.id)} ${delay(fastestProvider.last_best_delay_ms ?? fastestProvider.best_delay_ms)}` : '未测量' },
        { key: '历史平均最低', value: fastestAverageProvider ? `${providerName(status, fastestAverageProvider.id)} ${averageDelay(fastestAverageProvider.average_best_delay_ms, fastestAverageProvider.delay_sample_count)}` : '样本不足' },
      ] : [{ value: '未测量', strong: true }, { value: 'NetFleet 未接管', muted: true }]} />
      <DigestRow icon={Globe2} label="地区态势" title="查看全部地区" onOpen={() => onOpen('regions')} facts={availabilityMeasured ? [
        { value: `${availableRegions.length} 个当前可用`, strong: true },
        { key: '当前使用', value: joined(selectedRegions.map((region) => regionName(status, region.id))) },
        { key: '最近测量最快', value: fastestRegion ? `${regionName(status, fastestRegion.id)} ${delay(fastestRegion.last_best_delay_ms)}` : '未测量' },
        { key: '历史平均最低', value: fastestAverageRegion ? `${regionName(status, fastestAverageRegion.id)} ${averageDelay(fastestAverageRegion.average_best_delay_ms, fastestAverageRegion.delay_sample_count)}` : '样本不足' },
      ] : [{ value: '未测量', strong: true }, { value: 'NetFleet 未接管', muted: true }]} />
      <DigestRow icon={BellRing} label="最近决策" title="查看全部事件" onOpen={() => onOpen('events')} facts={latest ? [
        { value: new Date(latest.at * 1000).toLocaleString(), muted: true },
        { value: displayEventName(events, 'egresses', latest.egress_id || latest.selected_egress_id), strong: true },
        { value: eventResult(events, latest) },
        { key: '延迟', value: eventDelay(latest) },
        { key: '原因', value: eventReason(status, latest) },
      ] : [{ value: '暂无决策记录', muted: true }]} />
    </section>

    {showMeasurementNote && !availabilityMeasured && <p className="nf-overview-empty">NetFleet 当前未接管，机场和地区的实时可用性未测量。</p>}

    {showAttention && attention.length > 0 && <section className="nf-overview-attention" aria-label="需要关注">
      <div><AlertTriangle aria-hidden="true" /><strong>需要关注</strong></div>
      <ul>{attention.map((item) => <li key={item}>{item}</li>)}</ul>
    </section>}
  </>;

  return (
    <>
      <section className="nf-overview-insights" aria-label="运行摘要">
        <article className="nf-overview-insight">
          <div className="nf-overview-insight-heading"><span><PlaneTakeoff aria-hidden="true" />机场态势</span><button type="button" onClick={() => onOpen('providers')} title="查看全部机场"><ChevronRight aria-hidden="true" /></button></div>
          <strong className="nf-overview-count">{availabilityMeasured ? availableProviders.length : '未测量'}<small>{availabilityMeasured ? ` / ${status.providers.length} 可用` : ' NetFleet 未接管'}</small></strong>
          <dl className="nf-overview-facts">
            <div><dt>当前使用</dt><dd>{joined(selectedProviders.map((provider) => providerName(status, provider.id)))}</dd></div>
            <div><dt>最近测量最快</dt><dd>{fastestProvider ? `${providerName(status, fastestProvider.id)} · ${delay(fastestProvider.last_best_delay_ms ?? fastestProvider.best_delay_ms)}` : '未测量'}</dd></div>
            <div><dt>历史平均最低</dt><dd>{fastestAverageProvider ? `${providerName(status, fastestAverageProvider.id)} · ${averageDelay(fastestAverageProvider.average_best_delay_ms, fastestAverageProvider.delay_sample_count)}` : '样本不足'}</dd></div>
          </dl>
        </article>

        <article className="nf-overview-insight">
          <div className="nf-overview-insight-heading"><span><Globe2 aria-hidden="true" />地区态势</span><button type="button" onClick={() => onOpen('regions')} title="查看全部地区"><ChevronRight aria-hidden="true" /></button></div>
          <strong className="nf-overview-count">{availabilityMeasured ? availableRegions.length : '未测量'}<small>{availabilityMeasured ? ' 个当前可用' : ' NetFleet 未接管'}</small></strong>
          <dl className="nf-overview-facts">
            <div><dt>当前使用</dt><dd>{joined(selectedRegions.map((region) => regionName(status, region.id)))}</dd></div>
            <div><dt>最近测量最快</dt><dd>{fastestRegion ? `${regionName(status, fastestRegion.id)} · ${delay(fastestRegion.last_best_delay_ms)}` : '未测量'}</dd></div>
            <div><dt>历史平均最低</dt><dd>{fastestAverageRegion ? `${regionName(status, fastestAverageRegion.id)} · ${averageDelay(fastestAverageRegion.average_best_delay_ms, fastestAverageRegion.delay_sample_count)}` : '样本不足'}</dd></div>
          </dl>
        </article>

        <article className="nf-overview-insight nf-overview-decision">
          <div className="nf-overview-insight-heading"><span><BellRing aria-hidden="true" />最近决策</span><button type="button" onClick={() => onOpen('events')} title="查看全部事件"><ChevronRight aria-hidden="true" /></button></div>
          {latest ? <>
            <time dateTime={new Date(latest.at * 1000).toISOString()}>{new Date(latest.at * 1000).toLocaleString()}</time>
            <strong>{displayEventName(events, 'egresses', latest.egress_id || latest.selected_egress_id)}</strong>
            <p>{eventResult(events, latest)}</p>
            <dl className="nf-overview-decision-meta">
              <div><dt>延迟</dt><dd>{eventDelay(latest)}</dd></div>
              <div><dt>原因</dt><dd>{eventReason(status, latest)}</dd></div>
            </dl>
          </> : <p className="nf-overview-empty">暂无决策记录</p>}
        </article>
      </section>

      {showMeasurementNote && !availabilityMeasured && <p className="nf-overview-empty">NetFleet 当前未接管，机场和地区的实时可用性未测量。</p>}

      {showAttention && attention.length > 0 && <section className="nf-overview-attention" aria-label="需要关注">
        <div><AlertTriangle aria-hidden="true" /><strong>需要关注</strong></div>
        <ul>{attention.map((item) => <li key={item}>{item}</li>)}</ul>
      </section>}
    </>
  );
}
