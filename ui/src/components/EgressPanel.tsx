import { businessGroupName, delay, egressName, egressStateName, providerName, qualificationName, regionName } from '../lib/format';
import type { EgressStatus, ServiceProbeResult, ServiceStatus, StatusSnapshot } from '../types';

function routeDescription(snapshot: StatusSnapshot, egress: EgressStatus) {
  if (egress.data_path === 'direct') return egress.id === 'direct' ? '直连' : '直连降级';
  const fallback = egress.selected_egress_id && egress.selected_egress_id !== egress.id
    ? snapshot.egresses.find(item => item.id === egress.selected_egress_id)
    : null;
  const segments = [
    fallback ? `回退至 ${egressName(fallback)}` : null,
    egress.region_id ? regionName(snapshot, egress.region_id) : null,
    egress.provider_id ? providerName(snapshot, egress.provider_id) : null,
    egress.selected_leaf,
  ].filter((item): item is string => Boolean(item));
  return segments.length ? segments.join(' · ') : '线路待确认';
}

function serviceRouteRelation(service: ServiceStatus, egress: EgressStatus) {
  if (service.egress_id === 'direct') return { label: '固定直连', cls: 'is-muted', forked: false, degraded: false };
  if (service.data_path === 'direct' || service.state === 'direct_degraded') {
    return { label: '直连降级', cls: 'is-warning', forked: false, degraded: true };
  }
  if (service.data_path === 'fallback' || service.state === 'fallback_degraded' ||
    (service.selected_egress_id && service.selected_egress_id !== service.egress_id)) {
    return { label: '已回退', cls: 'is-warning', forked: false, degraded: true };
  }
  if (egress.selected_leaf && service.selected_leaf && (
    service.region_id !== egress.region_id ||
    service.provider_id !== egress.provider_id ||
    service.selected_leaf !== egress.selected_leaf
  )) {
    return { label: '独立分叉', cls: 'is-accent', forked: true, degraded: false };
  }
  return { label: '跟随基准', cls: 'is-muted', forked: false, degraded: false };
}

function probeResultLabel(item: ServiceProbeResult): { text: string; cls: string } {
  if (item.eligibility === 'supported') {
    return { text: item.country ? `支持 · ${item.country}` : '支持', cls: 'is-ok' };
  }
  if (item.eligibility === 'restricted') {
    if (item.kind === 'ssh' || item.kind === 'tls') {
      return { text: '端口受限', cls: 'is-warning' };
    }
    return { text: '地区受限', cls: 'is-warning' };
  }
  if (item.eligibility === 'unknown') {
    return { text: '待确认', cls: 'is-muted' };
  }
  return item.ok ? { text: '通过', cls: 'is-ok' } : { text: '未通过', cls: 'is-warning' };
}

function servicePathLabel(snapshot: StatusSnapshot, service: ServiceStatus) {
  if (service.data_path === 'direct') return service.egress_id === 'direct' ? '直连' : '直连降级';
  const fallback = service.selected_egress_id && service.selected_egress_id !== service.egress_id
    ? snapshot.egresses.find(item => item.id === service.selected_egress_id)
    : null;
  const path = [
    fallback ? `回退至 ${egressName(fallback)}` : null,
    service.region_id ? regionName(snapshot, service.region_id) : null,
    service.provider_id ? providerName(snapshot, service.provider_id) : null,
    service.selected_leaf,
  ].filter((item): item is string => Boolean(item));
  return path.length ? path.join(' · ') : service.state === 'disabled' ? '未启用' : '线路待确认';
}

function ServiceRows({ services, snapshot, egress }: { services: ServiceStatus[]; snapshot: StatusSnapshot; egress: EgressStatus }) {
  if (!services.length) return <p className="nf-empty">当前出口没有对应的业务服务。</p>;
  return <ul className="nf-egress-services">
    {services.map(service => {
      const qualification = service.qualification;
      const rel = serviceRouteRelation(service, egress);
      const results = qualification.results || [];
      return <li key={service.id}>
        <span><strong>{service.display_name || service.id}</strong><small>{businessGroupName(snapshot, service.business_group)}</small></span>
        <span>
          <span className={`nf-qual-pill ${qualification.state === 'passed' ? 'is-ok' : qualification.state === 'denied' ? 'is-warning' : 'is-muted'}`}>{qualificationName(qualification.state)}</span>
          {qualification.sampled_at ? <small> · {new Date(qualification.sampled_at * 1000).toLocaleString()}</small> : null}
          {results.length > 0 && <small className="nf-probe-list">{results.map(item => {
            const verdict = probeResultLabel(item);
            return <span key={item.id} className={verdict.cls}>{item.label || item.id}：{verdict.text}{item.delay_ms != null ? ` · ${item.delay_ms} ms` : ''}</span>;
          })}</small>}
          {results.length === 0 && <small className="nf-probe-empty">{qualification.state === 'not_required' ? '随出口基准' : '尚无实测记录'}</small>}
        </span>
        <span className="nf-route-col">
          <span>{servicePathLabel(snapshot, service)}</span>
          <span className={`nf-qual-pill ${rel.cls}`}>{rel.label}</span>
          {rel.forked && service.delay_ms != null ? <small>{delay(service.delay_ms)}</small> : null}
        </span>
      </li>;
    })}
  </ul>;
}

export function EgressPanel({ snapshot, egress, compact = false, onChooseRegion, onSelectAuto, onOpen, active, disabled = false }: {
  snapshot: StatusSnapshot;
  egress: EgressStatus;
  compact?: boolean;
  disabled?: boolean;
  active?: boolean;
  onChooseRegion?(): void;
  onSelectAuto?(): void;
  onOpen?(): void;
}) {
  const attached = Boolean((active ?? snapshot.active) && snapshot.runtime.netfleet_present !== false);
  const measured = attached && snapshot.runtime.controller_available !== false;
  const services = snapshot.services.filter(service => service.egress_id === egress.id);
  const relations = services.map(service => ({ service, rel: serviceRouteRelation(service, egress) }));
  const diverged = measured ? relations.filter(item => item.rel.forked || item.rel.degraded) : [];
  const forkedCount = relations.filter(item => item.rel.forked).length;
  const degradedCount = relations.filter(item => item.rel.degraded).length;
  const selection = egress.user_mode === 'manual_region'
    ? `手动保持 ${regionName(snapshot, egress.manual_region_id || egress.region_id)}`
    : egress.mode === 'automatic' ? '自动选优' : '手动选择';
  const state = attached ? measured ? egressStateName(egress, snapshot) : '状态待确认' : '未接管';
  const fallback = egress.fallback_egress
    ? `${egress.display_name || egress.id} → ${snapshot.egresses.find(item => item.id === egress.fallback_egress)?.display_name || egress.fallback_egress} → 直连`
    : `${egress.display_name || egress.id} → 直连`;
  const pathHint = measured && forkedCount > 0 && degradedCount > 0
    ? `含 ${forkedCount} 项独立分叉 · ${degradedCount} 项已回退`
    : measured && forkedCount > 0 ? `含 ${forkedCount} 项分叉`
    : measured && degradedCount > 0 ? `含 ${degradedCount} 项回退` : null;
  const detailSummary = services.length
    ? `服务路由与资格明细（${services.length} 项服务 · ${forkedCount > 0 ? `含 ${forkedCount} 项分叉` : degradedCount > 0 ? `含 ${degradedCount} 项回退` : '均跟随基准'}）`
    : '服务路由与资格明细';
  const chooser = <button type="button" className="nf-button-secondary" disabled={disabled || !onChooseRegion || !egress.selectable_regions?.length} onClick={onChooseRegion}>指定地区</button>;
  return <article className={compact ? 'nf-egress-row' : 'nf-egress-panel'}>
    <div className="nf-egress-heading">
      <div><h2>{egress.display_name || egress.id}</h2><p>{state}</p></div>
      <div className="nf-egress-actions">
        {onSelectAuto && egress.user_mode === 'manual_region' && <button type="button" className="nf-button-secondary" disabled={disabled} onClick={onSelectAuto}>恢复自动选优</button>}
        {disabled && onOpen ? <button type="button" className="nf-button-secondary" onClick={onOpen}>查看详情</button> : chooser}
      </div>
    </div>
    <dl className="nf-egress-facts">
      <div><dt>当前路径</dt><dd>{measured ? routeDescription(snapshot, egress) : attached ? '控制接口暂不可读' : '启用后显示'}{pathHint && <small>{pathHint}</small>}</dd></div>
      <div><dt>选择方式</dt><dd>{selection}{egress.automation_paused && <small>后台自动选优暂停</small>}</dd></div>
      <div><dt>延迟</dt><dd>{measured ? delay(egress.delay_ms) : '未测量'}</dd></div>
      <div><dt>回退链路</dt><dd>{fallback}</dd></div>
    </dl>
    {compact && diverged.length > 0 && <ul className="nf-exit-divergences" aria-label="独立分叉与回退服务">
      {diverged.map(({ service, rel }) => <li key={service.id}>
        <strong>{service.display_name || service.id}</strong>
        <span className={`nf-qual-pill ${rel.cls}`}>{rel.label}</span>
        <span>{servicePathLabel(snapshot, service)}</span>
        {service.delay_ms != null ? <small>{delay(service.delay_ms)}</small> : null}
      </li>)}
    </ul>}
    <details className="nf-egress-details" open={!compact}>
      <summary>{detailSummary}</summary>
      <ServiceRows services={services} snapshot={snapshot} egress={egress} />
    </details>
  </article>;
}

export const exitMeasurementState = (snapshot: StatusSnapshot, active?: boolean) => {
  const attached = Boolean((active ?? snapshot.active) && snapshot.runtime.netfleet_present !== false);
  return { attached, measured: attached && snapshot.runtime.controller_available !== false };
};
