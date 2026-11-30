import { useState } from 'react';
import { ConfirmDialog } from './ConfirmDialog';
import { capabilityName, capabilityRoute, regionName } from '../lib/format';
import type { StatusSnapshot } from '../types';

export function RegionSelectionDialog({ snapshot, initialCapability, initialRegion, blockedReason, onCancel, onConfirm }: {
  snapshot: StatusSnapshot;
  initialCapability?: string;
  initialRegion?: string;
  blockedReason?: string;
  onCancel(): void;
  onConfirm(capability: string, region: string, reconnect: boolean): void;
}) {
  const [capabilityId, setCapabilityId] = useState(initialCapability || '');
  const [regionId, setRegionId] = useState(initialRegion || '');
  const [reconnect, setReconnect] = useState(false);
  const capabilities = snapshot.capabilities.filter(item => item.can_select_region &&
    (!initialRegion || item.selectable_regions?.includes(initialRegion)));
  const capability = capabilities.find(item => item.id === capabilityId) || capabilities[0];
  const regions = capability?.selectable_regions || [];
  const preferred = regionId || capability?.manual_region_id || capability?.region_id;
  const region = regions.find(id => id === preferred) || regions[0] || '';
  const reason = blockedReason || (!capability || !region ? '当前没有可切换的授权地区' : undefined);
  return <ConfirmDialog title="指定地区" description="重新应用配置后保留选区。必要探针会在该地区内复验线路。" confirmLabel="确认切换" busy={Boolean(reason)} onCancel={onCancel}
    onConfirm={() => { if (!reason && capability && regions.includes(region)) onConfirm(capability.id, region, reconnect); }}>
    <div className="nf-region-dialog-fields">
      <label>出口<select value={capability?.id || ''} disabled={Boolean(reason)} onChange={event => { setCapabilityId(event.target.value); setRegionId(initialRegion || ''); }}>
        {!capability && <option value="">无可选出口</option>}
        {capabilities.map(item => <option value={item.id} key={item.id}>{capabilityName(item)}</option>)}
      </select></label>
      {capability && <p>当前路径：{capabilityRoute(snapshot, capability).join(' → ')}</p>}
      <label>保持地区<select value={region} disabled={Boolean(reason)} onChange={event => setRegionId(event.target.value)}>
        {!region && <option value="">无授权地区</option>}
        {regions.map(id => <option value={id} key={id}>{regionName(snapshot, id)}</option>)}
      </select></label>
      <label><input type="checkbox" checked={reconnect} onChange={event => setReconnect(event.target.checked)} />让此出口已有连接也使用新地区</label>
      {reason && <p role="status" className="nf-inline-warning">{reason}</p>}
    </div>
  </ConfirmDialog>;
}
