import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { fixtureScenarios } from '../data/fixtures';
import { OverviewDigest } from '../components/OverviewDigest';
import { EventsView } from '../views/EventsView';
import { eventDelay, eventReason, eventResult, latestDecision } from './format';
import type { DecisionEvent, EventsSnapshot } from '../types';

const luciAppBase = new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/app/', import.meta.url);
const baseclassStub = { extend: (value: Record<string, unknown>) => value };
const eStub = (tag: string, attrs: object, children: unknown) => ({ tag, attrs, children });
function loadLuciModule(file: string, deps: Record<string, unknown> = {}) {
  const src = readFileSync(new URL(file, luciAppBase), 'utf8');
  const keys = Object.keys(deps);
  return new Function('baseclass', 'E', ...keys, src)(
    baseclassStub,
    eStub,
    ...keys.map((k) => deps[k]),
  ) as Record<string, (...args: any[]) => any>;
}
const viewsShared = loadLuciModule('views-shared.js');
const viewsEvents = loadLuciModule('views-events.js', { viewsShared });
const viewsOverviewExits = loadLuciModule('views-overview-exits.js', { viewsShared, viewsEvents });
const viewsProvidersRegions = loadLuciModule('views-providers-regions.js', { viewsShared });
const native = loadLuciModule('product-views.js', {
  viewsShared,
  viewsEvents,
  viewsOverviewExits,
  viewsProvidersRegions,
});
const status = fixtureScenarios.healthy.status;
const route: DecisionEvent = { at: 100, action: 'select', trigger: 'refresh', egress_id: 'overseas', region_id: 'japan', provider_id: 'alpha', delay_ms: 10, reason: 'current_region_fastest' };
const refresh: DecisionEvent = { at: 101, action: 'refresh', reason: 'updated', changed_count: 3, failed_count: 0 };
const failedEnable: DecisionEvent = {
  at: 102, action: 'enable', egress_id: 'overseas', reason: 'preferred_path_unavailable', ok: false,
  error: 'preferred_path_unavailable',
  failure_detail: {
    stage: 'preferred_path_unavailable', selected_group: 'JP', leaf: 'JP-Tokyo-02', data_path: 'unknown',
    probe: 'path', probe_group: 'AUTO-PREFERRED', method: 'HEAD', expected_status: 204, actual_status: 0,
    runtime: { data_path: 'unknown', alive: false, path: ['OUTBOUND', 'AUTO-PREFERRED', 'DIRECT'] },
    recovery: { ok: true, mode: 'native_profile' },
  },
};
const snapshot: EventsSnapshot = { ...fixtureScenarios.healthy.events, events: [route, failedEnable, refresh] };

describe.each([
  ['React', { latestDecision, eventResult, eventDelay, eventReason }],
  ['LuCI', native],
] as const)('%s 事件语义', (_name, surface) => {
  it('订阅摘要不覆盖最近选路，同秒按最后写入取值', () => {
    expect(surface.latestDecision(snapshot.events)).toEqual(route);
    const second = { ...route, egress_id: 'ai' };
    expect(surface.latestDecision([route, second, refresh])).toEqual(second);
    expect(surface.latestDecision([refresh])).toBeNull();
    expect(surface.latestDecision([])).toBeNull();
    expect(surface.latestDecision([route, failedEnable])).toEqual(route);
  });
  it('更新缺少路由和延迟不是恢复原生或测量失败', () => {
    expect(surface.eventResult(snapshot, refresh)).toBe('更新 3 个机场，失败 0 个');
    expect(surface.eventDelay(refresh)).toBe('不适用');
    expect(surface.eventResult(snapshot, { at: 1, action: 'select' })).toBe('未记录选路结果');
    expect(surface.eventResult(snapshot, { ...refresh, reason: 'update_failed', changed_count: 0, failed_count: 3 })).toBe('更新 0 个机场，失败 3 个');
    expect(surface.eventResult(snapshot, { ...refresh, reason: 'rollback_restored' })).toBe('更新未生效，已恢复更新前状态');
    expect(surface.eventResult(snapshot, { ...route, to_group: 'DIRECT', region_id: null, provider_id: null })).toBe('直连');
  });
  it('真实恢复仍展示原生或直通，不用当前状态改写历史', () => {
    const restored = { at: 102, action: 'disable', reason: 'native_restored' };
    expect(surface.latestDecision([...snapshot.events, restored])).toEqual(restored);
    expect(surface.eventResult(snapshot, restored)).toBe('已恢复原生配置');
    expect(surface.eventDelay(restored)).toBe('不适用');
    expect(surface.eventResult(snapshot, { ...restored, reason: 'native_restore_failed_passthrough' })).toBe('已恢复网络直通');
  });

  it('失败事件保留阶段诊断但不覆盖最近成功决策', () => {
    expect(surface.eventResult(snapshot, failedEnable)).toBe('操作失败');
    expect(surface.eventReason(status, failedEnable)).toContain('首选路径不可用（preferred_path_unavailable）');
    expect(surface.eventReason(status, failedEnable)).toContain('探针 path / AUTO-PREFERRED / HEAD，预期 204，未收到 HTTP 响应');
    expect(surface.eventReason(status, failedEnable)).toContain('路径 OUTBOUND → AUTO-PREFERRED → DIRECT，路径未验证为可用');
    expect(surface.eventReason(status, failedEnable)).toContain('已恢复原生配置');
  });
});

it('React 与 LuCI 的概览及事件真实渲染使用事件类型', () => {
  const overviews = [
    renderToStaticMarkup(<OverviewDigest status={status} events={snapshot} onOpen={() => undefined} />),
    JSON.stringify(native.overviewDigest(status, snapshot, () => undefined)),
  ];
  for (const output of overviews) {
    expect(output).toContain('10 ms');
    expect(output).toContain('当前地区仍为最快');
    expect(output).not.toContain('订阅更新完成并重载');
    expect(output).not.toContain('Nikki 原生配置');
    expect(output).not.toContain('首选路径不可用');
  }
  const eventPages = [
    renderToStaticMarkup(<EventsView status={status} snapshot={snapshot} connections={{ connections: [], count: 0, truncated: false }} connectionsLoading={false} />),
    JSON.stringify(native.eventsPage(status, snapshot, { connections: [] }, false, null, 0, () => undefined)),
  ];
  for (const output of eventPages) {
    expect(output).toContain('更新 3 个机场，失败 0 个');
    expect(output).toContain('订阅更新后选优');
    expect(output).toContain('不适用');
    expect(output).not.toContain('Nikki 原生配置');
    expect(output).toContain('启用失败');
    expect(output).toContain('首选路径不可用（preferred_path_unavailable）');
  }
});
