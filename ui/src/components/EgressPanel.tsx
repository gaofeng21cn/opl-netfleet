import { delay, providerName, regionName } from '../lib/format';
import type { EgressStatus, ServiceStatus, StatusSnapshot } from '../types';

const stateName = (state: string) => ({
  normal: '正常',
  fallback_degraded: '已回退至海外加速',
  direct_degraded: '直连降级',
  pending: '等待资格或线路确认',
  unavailable: '当前不可用',
  disabled: '已关闭',
}[state] || '状态待确认');

const qualificationName = (state: string) => ({
  passed: '资格通过',
  denied: '资格不符',
  unknown: '资格待确认',
  not_required: '无需资格探针',
}[state] || '资格待确认');

function routeDescription(snapshot: StatusSnapshot, egress: EgressStatus) {
  if (egress.data_path === 'direct') return '直连';
  const selected = egress.selected_egress_id && egress.selected_egress_id !== egress.id
    ? snapshot.egresses.find(item => item.id === egress.selected_egress_id)
    : egress;
  const segments = [
    selected?.display_name || selected?.id || egress.display_name || egress.id,
    egress.region_id ? regionName(snapshot, egress.region_id) : null,
    egress.provider_id ? providerName(snapshot, egress.provider_id) : null,
    egress.selected_leaf,
  ].filter((item): item is string => Boolean(item));
  return segments.length > 1 ? segments.slice(1).join(' · ') : segments[0] || '线路待确认';
}

function ServiceRows({ services, snapshot }: { services: ServiceStatus[]; snapshot: StatusSnapshot }) {
  if (!services.length) return <p className="nf-empty">当前出口没有对应的业务服务。</p>;
  return <ul className="nf-egress-services">
    {services.map(service => {
      const qualification = service.qualification;
      const route = service.selected_egress_id && service.selected_egress_id !== service.egress_id
        ? snapshot.egresses.find(item => item.id === service.selected_egress_id)?.display_name || service.selected_egress_id
        : null;
      const path = [
        route,
        service.region_id ? regionName(snapshot, service.region_id) : null,
        service.provider_id ? providerName(snapshot, service.provider_id) : null,
        service.selected_leaf,
      ].filter((item): item is string => Boolean(item));
      return <li key={service.id}>
        <span><strong>{service.display_name || service.id}</strong><small>{service.business_group}</small></span>
        <span>{qualificationName(qualification.state)}{qualification.sampled_at ? <small> · {new Date(qualification.sampled_at * 1000).toLocaleString()}</small> : null}</span>
        <span>{path.length ? path.join(' · ') : service.state === 'disabled' ? '未启用' : '线路待确认'}</span>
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
  const selection = egress.user_mode === 'manual_region'
    ? `手动保持 ${regionName(snapshot, egress.manual_region_id || egress.region_id)}`
    : egress.mode === 'automatic' ? '自动选优' : '手动选择';
  const selectedRegion = egress.region_id ? regionName(snapshot, egress.region_id) : null;
  const selectedProvider = egress.provider_id ? providerName(snapshot, egress.provider_id) : null;
  const line = [selectedRegion, selectedProvider, egress.selected_leaf].filter(Boolean).join(' · ');
  const state = attached ? measured ? stateName(egress.state) : '状态待确认' : '未接管';
  const fallback = egress.fallback_egress
    ? `${egress.display_name || egress.id} → ${snapshot.egresses.find(item => item.id === egress.fallback_egress)?.display_name || egress.fallback_egress} → 直连`
    : `${egress.display_name || egress.id} → 直连`;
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
      <div><dt>当前路径</dt><dd>{measured ? routeDescription(snapshot, egress) : attached ? '控制接口暂不可读' : '启用后显示'}</dd></div>
      <div><dt>选择方式</dt><dd>{selection}{egress.automation_paused && <small>后台自动选优暂停</small>}</dd></div>
      <div><dt>延迟</dt><dd>{measured ? delay(egress.delay_ms) : '未测量'}</dd></div>
      <div><dt>回退顺序</dt><dd>{fallback}</dd></div>
    </dl>
    <details className="nf-egress-details" open={!compact}>
      <summary>业务服务与资格状态</summary>
      <ServiceRows services={services} snapshot={snapshot} />
    </details>
  </article>;
}

export const exitMeasurementState = (snapshot: StatusSnapshot, active?: boolean) => {
  const attached = Boolean((active ?? snapshot.active) && snapshot.runtime.netfleet_present !== false);
  return { attached, measured: attached && snapshot.runtime.controller_available !== false };
};
