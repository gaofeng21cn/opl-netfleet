import { useState } from 'react';
import { ConfirmDialog } from './ConfirmDialog';
import { regionName } from '../lib/format';
import type { ServiceCardMutationRequest, ServiceCardStatus, StatusSnapshot } from '../types';

export const GUARDRAIL_SERVICE_IDS = new Set([
  'tailscale-direct',
  'private-direct',
  'cn-direct',
  'overseas-default',
]);

export function cardEgressIdForService(serviceId: string): string {
  return serviceId === 'disney-plus' ? 'disney' : serviceId;
}

export function deriveServiceCards(snapshot: StatusSnapshot): ServiceCardStatus[] {
  if (Array.isArray(snapshot.service_cards) && snapshot.service_cards.length > 0) {
    return snapshot.service_cards;
  }
  const enabledEgresses = new Set(snapshot.egresses.filter(item => item.enabled).map(item => item.id));
  return snapshot.services
    .filter(service => !GUARDRAIL_SERVICE_IDS.has(service.id))
    .map(service => {
      const baseTrunk: 'direct' | 'overseas' = service.egress_id === 'direct' || service.business_group === 'direct' ? 'direct' : 'overseas';
      const cardEgressId = cardEgressIdForService(service.id);
      const active = Boolean(
        service.egress_id &&
        service.egress_id !== 'direct' &&
        service.egress_id !== 'overseas' &&
        !service.folded_to_egress_id &&
        enabledEgresses.has(service.egress_id),
      );
      return {
        id: service.id,
        display_name: service.display_name || service.id,
        is_custom: false,
        preset_trunk: baseTrunk,
        base_trunk: baseTrunk,
        trunk_customized: false,
        activation: active ? 'permanent' : 'follow_trunk',
        temporary: false,
        expires_at: null,
        remaining_seconds: null,
        egress_id: service.egress_id,
        card_egress_id: cardEgressId,
        shared_egress_id: null,
        target_mode: active ? 'auto' : 'follow_trunk',
        manual_region_id: null,
        allow_regions: [],
        exclude_regions: [],
        selectable_regions: snapshot.regions.map(region => region.id),
        rules: [],
        custom_rules: [],
        extra_rules: [],
        state: service.state,
        data_path: service.data_path,
        selected_egress_id: service.selected_egress_id,
        selected_leaf: service.selected_leaf,
        provider_id: service.provider_id,
        region_id: service.region_id,
        delay_ms: service.delay_ms,
        qualification: service.qualification,
      };
    });
}

export function formatCardRemainingTTL(item?: { remaining_seconds?: number | null; expires_at?: number | null } | null): string {
  if (!item) return '临时接管';
  let sec = typeof item.remaining_seconds === 'number' && Number.isFinite(item.remaining_seconds)
    ? item.remaining_seconds
    : null;
  if (sec === null && typeof item.expires_at === 'number' && Number.isFinite(item.expires_at)) {
    sec = Math.max(0, item.expires_at - Math.floor(Date.now() / 1000));
  }
  if (sec === null) return '临时接管';
  if (sec <= 60) return '剩余 <1 分钟';
  if (sec >= 3600) {
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    return `剩余 ${h} 小时${m > 0 ? ` ${m} 分` : ''}`;
  }
  return `剩余 ${Math.ceil(sec / 60)} 分钟`;
}

export function ServiceCardQuickDialog({
  snapshot,
  card,
  blockedReason,
  onCancel,
  onConfirm,
  onOpenWorkbench,
}: {
  snapshot: StatusSnapshot;
  card: ServiceCardStatus;
  blockedReason?: string;
  onCancel(): void;
  onConfirm(id: string, request: ServiceCardMutationRequest): void;
  onOpenWorkbench?(): void;
}) {
  const allRegions = snapshot.regions.map(region => region.id);
  const permRegions = card.selectable_regions?.length ? card.selectable_regions : allRegions;
  const [baseTrunk, setBaseTrunk] = useState<'direct' | 'overseas'>(card.base_trunk === 'direct' ? 'direct' : 'overseas');
  const [activation, setActivation] = useState<'follow_trunk' | 'temporary' | 'permanent'>(
    card.activation === 'follow_trunk' ? 'temporary' : card.activation,
  );
  const [targetMode, setTargetMode] = useState<'auto' | 'region' | 'direct'>(
    card.target_mode && card.target_mode !== 'follow_trunk'
      ? card.target_mode
      : (allRegions.length > 0 ? 'region' : 'auto'),
  );
  const [regionId, setRegionId] = useState(
    card.manual_region_id || card.region_id || permRegions[0] || allRegions[0] || '',
  );
  const [ttlSeconds, setTtlSeconds] = useState<number>(7200);
  const [reconnect, setReconnect] = useState<boolean>(true);

  const regionPool = activation === 'permanent' ? permRegions : allRegions;
  const effectiveTargetMode = activation === 'permanent' && targetMode === 'direct' ? 'auto' : targetMode;
  const effectiveRegion = regionPool.includes(regionId) ? regionId : (regionPool[0] || '');
  const missingRegion = activation !== 'follow_trunk' && effectiveTargetMode === 'region' && !effectiveRegion;
  const reason = blockedReason || (missingRegion ? '当前没有可选的授权地区' : undefined);
  const presetLabel = card.preset_trunk === 'direct' ? '固定直连' : '海外加速';

  return <ConfirmDialog
    title={`业务卡片 · ${card.display_name || card.id}`}
    description={`出厂预设底座：${presetLabel}${card.is_custom ? '（自建卡片）' : ''}。临时接管到期自动归位，切换时可即刻清理旧连接。`}
    confirmLabel="应用卡片策略"
    busy={Boolean(reason)}
    onCancel={onCancel}
    onConfirm={() => {
      if (reason) return;
      const req: ServiceCardMutationRequest = {
        base_trunk: baseTrunk,
        activation,
        reconnect,
      };
      if (activation !== 'follow_trunk') {
        req.target_mode = effectiveTargetMode;
        if (effectiveTargetMode === 'region') req.region = effectiveRegion;
        if (activation === 'temporary') req.ttl_seconds = ttlSeconds;
      }
      onConfirm(card.id, req);
    }}
  >
    <div className="nf-region-dialog-fields nf-card-quick-fields">
      <div>
        <span className="nf-form-label">默认归属底座</span>
        <div className="nf-segmented" role="group" aria-label="默认归属底座">
          <button type="button" className={baseTrunk === 'direct' ? 'is-active' : ''} onClick={() => setBaseTrunk('direct')}>固定直连</button>
          <button type="button" className={baseTrunk === 'overseas' ? 'is-active' : ''} onClick={() => setBaseTrunk('overseas')}>海外加速</button>
        </div>
      </div>

      <div>
        <span className="nf-form-label">策略激活状态</span>
        <div className="nf-segmented is-three" role="group" aria-label="策略激活状态">
          <button type="button" className={activation === 'temporary' ? 'is-active' : ''} onClick={() => setActivation('temporary')}>临时接管</button>
          <button type="button" className={activation === 'permanent' ? 'is-active' : ''} onClick={() => setActivation('permanent')}>长期独立</button>
          <button type="button" className={activation === 'follow_trunk' ? 'is-active' : ''} onClick={() => setActivation('follow_trunk')}>跟随底座</button>
        </div>
      </div>

      {activation !== 'follow_trunk' ? <>
        <label>
          目标选路
          <select value={effectiveTargetMode} onChange={event => setTargetMode(event.target.value as 'auto' | 'region' | 'direct')}>
            <option value="region">锁定指定地区</option>
            <option value="auto">海外自动选优（探针资格 + 延迟）</option>
            {activation === 'temporary' && baseTrunk === 'overseas' && <option value="direct">临时强制直连</option>}
          </select>
        </label>

        {effectiveTargetMode === 'region' && <label>
          目标地区
          <select value={effectiveRegion} onChange={event => setRegionId(event.target.value)}>
            {!effectiveRegion && <option value="">无可选地区</option>}
            {regionPool.map(id => <option key={id} value={id}>{regionName(snapshot, id)}</option>)}
          </select>
        </label>}

        {activation === 'temporary' && <div>
          <span className="nf-form-label">持续时长（到期自动归位）</span>
          <div className="nf-segmented is-four" role="group" aria-label="持续时长">
            {([[1800, '30 分钟'], [7200, '2 小时'], [28800, '8 小时'], [86400, '24 小时']] as const).map(([sec, label]) => (
              <button key={sec} type="button" className={ttlSeconds === sec ? 'is-active' : ''} onClick={() => setTtlSeconds(sec)}>{label}</button>
            ))}
          </div>
        </div>}
      </> : <p className="nf-management-note">将关闭该业务的独立策略组并归入「{baseTrunk === 'direct' ? '固定直连' : '海外加速'}」，对应探针自动休眠。</p>}

      <label className="nf-provider-choice">
        <input type="checkbox" checked={reconnect} onChange={event => setReconnect(event.target.checked)} />
        <span>立即断开此业务已有旧连接，使新策略即刻生效</span>
      </label>

      <div className="nf-card-dialog-links">
        {!card.is_custom && (card.trunk_customized || card.activation !== 'follow_trunk') && (
          <button type="button" className="nf-inline-link" disabled={Boolean(blockedReason)} onClick={() => onConfirm(card.id, { reset_preset: true, reconnect: true })}>
            恢复出厂预设
          </button>
        )}
        {onOpenWorkbench && (
          <button type="button" className="nf-inline-link" onClick={() => { onCancel(); onOpenWorkbench(); }}>
            前往业务卡片库精细配置 →
          </button>
        )}
      </div>

      {reason && <p role="status" className="nf-inline-warning">{reason}</p>}
    </div>
  </ConfirmDialog>;
}
