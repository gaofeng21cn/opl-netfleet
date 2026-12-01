import { useState } from 'react';
import { ConfirmDialog } from './ConfirmDialog';
import { providerName, regionName } from '../lib/format';
import type { StatusSnapshot } from '../types';

export function RegionSelectionDialog({ snapshot, initialEgress, initialRegion, blockedReason, onCancel, onConfirm }: {
  snapshot: StatusSnapshot;
  initialEgress?: string;
  initialRegion?: string;
  blockedReason?: string;
  onCancel(): void;
  onConfirm(egress: string, region: string, reconnect: boolean): void;
}) {
  const [egressId, setEgressId] = useState(initialEgress || '');
  const [regionId, setRegionId] = useState(initialRegion || '');
  const [reconnect, setReconnect] = useState(false);
  const egresses = snapshot.egresses.filter(item => item.enabled && item.selectable_regions?.length &&
    (!initialRegion || item.selectable_regions.includes(initialRegion)));
  const egress = egresses.find(item => item.id === egressId) || egresses[0];
  const regions = egress?.selectable_regions || [];
  const preferred = regionId || egress?.manual_region_id || egress?.region_id;
  const region = regions.find(id => id === preferred) || regions[0] || '';
  const reason = blockedReason || (!egress || !region ? '当前没有可切换的授权地区' : undefined);
  const path = egress ? [
    egress.selected_egress_id && egress.selected_egress_id !== egress.id
      ? snapshot.egresses.find(item => item.id === egress.selected_egress_id)?.display_name || egress.selected_egress_id
      : null,
    egress.region_id ? regionName(snapshot, egress.region_id) : null,
    egress.provider_id ? providerName(snapshot, egress.provider_id) : null,
    egress.selected_leaf,
  ].filter(Boolean).join(' · ') : '';
  return <ConfirmDialog title="指定地区" description="出口下所有业务服务共享该地区范围，自动选择会在此地区内继续验证线路资格。" confirmLabel="确认切换" busy={Boolean(reason)} onCancel={onCancel}
    onConfirm={() => { if (!reason && egress && regions.includes(region)) onConfirm(egress.id, region, reconnect); }}>
    <div className="nf-region-dialog-fields">
      <label>出口<select value={egress?.id || ''} disabled={Boolean(reason)} onChange={event => { setEgressId(event.target.value); setRegionId(initialRegion || ''); }}>
        {!egress && <option value="">无可选出口</option>}
        {egresses.map(item => <option value={item.id} key={item.id}>{item.display_name || item.id}</option>)}
      </select></label>
      {egress && <p>当前路径：{path || '线路待确认'}</p>}
      <label>保持地区<select value={region} disabled={Boolean(reason)} onChange={event => setRegionId(event.target.value)}>
        {!region && <option value="">无授权地区</option>}
        {regions.map(id => <option value={id} key={id}>{regionName(snapshot, id)}</option>)}
      </select></label>
      <label><input type="checkbox" checked={reconnect} onChange={event => setReconnect(event.target.checked)} />让此出口已有连接也使用新地区</label>
      {reason && <p role="status" className="nf-inline-warning">{reason}</p>}
    </div>
  </ConfirmDialog>;
}
