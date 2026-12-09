import { exitMeasurementState } from '../components/EgressPanel';
import { delay, regionName } from '../lib/format';
import type { StatusSnapshot, ViewId } from '../types';
import type { DesktopPlatform, DesktopSnapshot, NetworkMode } from './types';

// The AppKit host renders its native toolbar, sidebar selection, and status menu
// from this projection and sends every choice back through the page's own
// serialized action path. Keeping the model here means native chrome and page
// content read the same facts, and it stays testable without a running window.

export interface HostRegion {
  id: string;
  name: string;
  selected: boolean;
}

export interface HostExit {
  id: string;
  name: string;
  current: string;
  detail: string;
  automatic: boolean;
  paused: boolean;
  selectable: boolean;
  regions: HostRegion[];
}

export interface HostState {
  running: boolean;
  configured: boolean;
  busy: boolean;
  mode: string;
  networkMode: NetworkMode;
  address: string;
  summary: string;
  exits: HostExit[];
  automationPaused: boolean;
  view?: ViewId;
  connected?: boolean;
  canSelect?: boolean;
  dashboardReady?: boolean;
  dashboardReason?: string;
  platform?: DesktopPlatform;
  cloudConnected?: boolean;
  demoMode?: boolean;
}

const currentPath = (status: StatusSnapshot, egress: StatusSnapshot['egresses'][number], attached: boolean, measured: boolean) => {
  if (!attached) return '未接管';
  if (!measured) return '状态待确认';
  if (egress.data_path === 'direct') return '直连';
  if (egress.state === 'fallback_degraded') return '已回退';
  if (egress.state === 'direct_degraded') return '直连降级';
  return regionName(status, egress.region_id);
};

const currentDetail = (egress: StatusSnapshot['egresses'][number], measured: boolean) => {
  if (!measured) return '未测量';
  if (egress.state === 'direct_degraded') return '回退链已耗尽';
  return `${delay(egress.delay_ms)} · ${egress.state === 'normal' ? '健康' : '待确认'}`;
};

export function hostState(snapshot: DesktopSnapshot | null, busy: boolean): HostState {
  const runtime = snapshot?.runtime;
  const status = snapshot?.status ?? null;
  const configured = Boolean(runtime?.configured);
  const running = Boolean(runtime?.running);
  const attached = Boolean(status && running && runtime?.mode === 'netfleet' && status.active);
  const exits: HostExit[] = [];
  if (status) {
    const measurement = exitMeasurementState(status, attached);
    const selected = new Set(status.regions.filter(region => region.selected).map(region => region.id));
    for (const egress of status.egresses.filter(item => item.enabled)) {
      // The menu only offers regions authorized for this egress by its owner.
      // backend already marked selectable for that exit.
      const ids = egress.selectable_regions || [];
      const held = egress.user_mode === 'manual_region' ? egress.manual_region_id || egress.region_id : null;
      exits.push({
        id: egress.id,
        name: egress.display_name || egress.id,
        current: currentPath(status, egress, measurement.attached, measurement.measured),
        detail: currentDetail(egress, measured(measurement.measured)),
        automatic: egress.user_mode === 'automatic',
        paused: Boolean(status.selection?.automation_paused),
        selectable: Boolean(ids.length),
        regions: ids.map(id => ({ id, name: regionName(status, id), selected: held === id || (!held && selected.has(id)) })),
      });
    }
  }
  const primary = exits[0];
  return {
    running,
    configured,
    busy,
    mode: runtime?.mode ?? 'unconfirmed',
    networkMode: runtime?.networkMode ?? 'explicit',
    address: runtime ? `127.0.0.1:${runtime.ports.mixed}` : '',
    summary: !running ? '代理已停止' : primary ? `${primary.name} ${primary.current}` : '增强代理运行中',
    exits,
    automationPaused: Boolean(status?.selection?.automation_paused),
    platform: runtime?.platform,
    cloudConnected: Boolean(snapshot?.cloud?.connected),
    demoMode: Boolean(snapshot?.apple?.demoMode),
  };
}

function measured(flag: boolean): boolean {
  return flag;
}
