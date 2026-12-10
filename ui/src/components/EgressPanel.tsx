import { businessGroupName, delay, egressName, egressStateName, providerName, qualificationName, regionName, sanitizeFlagText } from '../lib/format';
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
    egress.selected_leaf ? sanitizeFlagText(egress.selected_leaf) : null,
  ].filter((item): item is string => Boolean(item));
  return segments.length ? segments.join(' · ') : '线路待确认';
}

function serviceRouteRelation(service: ServiceStatus, snapshot: StatusSnapshot) {
  if (service.egress_id === 'direct') return { label: '固定直连', cls: 'is-muted', degraded: false };
  if (service.folded_to_egress_id) {
    const folded = snapshot.egresses.find(item => item.id === service.folded_to_egress_id);
    return { label: `已并入 ${folded ? egressName(folded) : service.folded_to_egress_id}`, cls: 'is-muted', degraded: false };
  }
  if (service.data_path === 'direct' || service.state === 'direct_degraded') {
    return { label: '直连降级', cls: 'is-warning', degraded: true };
  }
  if (service.data_path === 'fallback' || service.state === 'fallback_degraded' ||
    (service.selected_egress_id && service.selected_egress_id !== service.egress_id)) {
    return { label: '已回退', cls: 'is-warning', degraded: true };
  }
  return { label: '1:1 同组路由', cls: 'is-muted', degraded: false };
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
    service.selected_leaf ? sanitizeFlagText(service.selected_leaf) : null,
  ].filter((item): item is string => Boolean(item));
  return path.length ? path.join(' · ') : service.state === 'disabled' ? '未启用' : '线路待确认';
}

function ServiceRows({ services, snapshot }: { services: ServiceStatus[]; snapshot: StatusSnapshot }) {
  if (!services.length) return <p className="nf-empty">当前出口没有对应的业务服务。</p>;
  return <ul className="nf-egress-services">
    {services.map(service => {
      const qualification = service.qualification;
      const rel = serviceRouteRelation(service, snapshot);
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
          {results.length === 0 && <small className="nf-probe-empty">{qualification.state === 'not_required' ? '随分组直达' : '尚无实测记录'}</small>}
        </span>
        <span className="nf-route-col">
          <span>{servicePathLabel(snapshot, service)}</span>
          <span className={`nf-qual-pill ${rel.cls}`}>{rel.label}</span>
        </span>
      </li>;
    })}
  </ul>;
}

function egressQualification(snapshot: StatusSnapshot, egress: EgressStatus) {
  if (egress.qualification) return egress.qualification;
  const ruId = egress.default_route_unit_id || egress.selected_route_unit_id;
  return snapshot.route_units.find(item => (ruId && item.id === ruId) || item.egress_id === egress.id)?.qualification;
}

export function EgressPanel({
  snapshot,
  egress,
  compact = false,
  defaultDetailsOpen,
  onChooseRegion,
  onSelectAuto,
  onConfigureCard,
  onRestoreTrunk,
  onOpen,
  active,
  disabled = false,
}: {
  snapshot: StatusSnapshot;
  egress: EgressStatus;
  compact?: boolean;
  defaultDetailsOpen?: boolean;
  disabled?: boolean;
  active?: boolean;
  onChooseRegion?(): void;
  onSelectAuto?(): void;
  onConfigureCard?(): void;
  onRestoreTrunk?(): void;
  onOpen?(): void;
}) {
  const { attached, measured } = exitMeasurementState(snapshot, active);
  const services = snapshot.services.filter(service => service.egress_id === egress.id);
  const relations = services.map(service => ({ service, rel: serviceRouteRelation(service, snapshot) }));
  const degradedCount = relations.filter(item => item.rel.degraded).length;
  const boundCard = snapshot.service_cards?.find(card => card.card_egress_id === egress.id || card.id === egress.id);
  const isTemporary = Boolean(egress.temporary || boundCard?.temporary);
  const selection = egress.user_mode === 'manual_region'
    ? `手动保持 ${regionName(snapshot, egress.manual_region_id || egress.region_id)}`
    : egress.mode === 'automatic' ? '自动选优' : '手动选择';
  const state = attached ? measured ? egressStateName(egress, snapshot) : '状态待确认' : '未接管';
  const fallback = egress.fallback_egress
    ? `${egress.display_name || egress.id} → ${snapshot.egresses.find(item => item.id === egress.fallback_egress)?.display_name || egress.fallback_egress} → 直连`
    : `${egress.display_name || egress.id} → 直连`;
  const qual = measured ? egressQualification(snapshot, egress) : undefined;
  const pathHint = measured && degradedCount > 0 ? `含 ${degradedCount} 项已回退` : null;
  const detailSummary = services.length
    ? `服务归属与探针明细（${services.length} 项服务${degradedCount > 0 ? ` · ${degradedCount} 项已回退` : ''}）`
    : '服务归属与探针明细';
  const chooser = <button type="button" className="nf-button-secondary" disabled={disabled || !onChooseRegion || !egress.selectable_regions?.length} onClick={onChooseRegion}>指定地区</button>;
  const title = <>{egress.display_name || egress.id}{isTemporary && <span className="nf-qual-pill is-warning">临时接管</span>}</>;
  const path = measured ? routeDescription(snapshot, egress) : attached ? '控制接口暂不可读' : '启用后显示';
  const actions = <div className="nf-exit-actions">
    {isTemporary && onRestoreTrunk && <button type="button" className="nf-button-secondary" disabled={disabled} onClick={onRestoreTrunk}>
      {boundCard?.base_trunk === 'direct' ? '恢复直连' : '并回海外加速'}
    </button>}
    {boundCard && onConfigureCard && !compact && <button type="button" className="nf-button-secondary" disabled={disabled} onClick={onConfigureCard}>卡片策略</button>}
    {onSelectAuto && egress.user_mode === 'manual_region' && <button type="button" className="nf-button-secondary" disabled={disabled} onClick={onSelectAuto}>恢复自动选优</button>}
    {disabled && onOpen ? <button type="button" className="nf-button-secondary" onClick={onOpen}>查看详情</button> : chooser}
  </div>;
  const facts = <dl className="nf-exit-current">
    <div className="nf-exit-path"><dt>当前路径</dt><dd title={path}>{path}{pathHint && <small>{pathHint}</small>}</dd></div>
    <div><dt>选择方式</dt><dd>{selection}{egress.automation_paused && <small>后台自动选优暂停</small>}</dd></div>
    {measured ? <>
      <div><dt>延迟</dt><dd>{delay(egress.delay_ms)}</dd></div>
      <div><dt>健康状态</dt><dd>{state}{qual && <small>{qualificationName(qual.state)}</small>}</dd></div>
    </> : <div className="nf-exit-measure"><dt>本轮测量</dt><dd>{state}<small>未测量</small></dd></div>}
  </dl>;
  const details = <details className="nf-exit-details" open={defaultDetailsOpen ?? (!compact && services.length > 0)}>
    <summary>{detailSummary}</summary>
    <dl className="nf-exit-detail-fields"><div><dt>回退链路</dt><dd>{fallback}</dd></div></dl>
    <ServiceRows services={services} snapshot={snapshot} />
  </details>;
  if (compact) return <article className="nf-exit-row">
    <h3>{title}</h3>
    {facts}
    {actions}
    {details}
  </article>;
  return <article className="nf-exit-panel">
    <div className="nf-exit-panel-heading"><h2>{title}</h2>{actions}</div>
    {facts}
    {details}
  </article>;
}

export const exitMeasurementState = (snapshot: StatusSnapshot, active?: boolean) => {
  const attached = Boolean((active ?? snapshot.active) && snapshot.runtime.netfleet_present !== false);
  return { attached, measured: attached && snapshot.runtime.controller_available !== false };
};
