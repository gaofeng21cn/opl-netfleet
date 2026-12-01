import { describe, expect, it } from 'vitest';
import { fixtureScenarios } from '../data/fixtures';
import { averageDelay, countPair, delay, delayClass, displayEventName, egressModeName, egressRoute, egressStateName, eventReason, eventResult, providerExpiry, quota, quotaResetLabel, recoveryPreferredLabel, regionName, regionalDisplayName, sortProvidersForDisplay, sortRegionsForDisplay, sourceFreshness, sourceTargetLabel } from './format';

describe('资源和出口显示', () => {
  it('只显示有效月重置参考日，不猜测未知日期', () => {
    expect(quotaResetLabel(1)).toBe('每月 1 日重置');
    expect(quotaResetLabel(31)).toBe('每月 31 日重置');
    for (const day of [null, undefined, 0, 32, 1.5, NaN]) expect(quotaResetLabel(day)).toBe('');
  });

  it('未知计数和延迟不伪装为零值', () => {
    expect(delay(null)).toBe('未测量');
    expect(countPair(null, 5)).toBe('未提供');
  });

  it('延迟着色读取 status 门槛，不写死 150', () => {
    const snapshot = structuredClone(fixtureScenarios.healthy.status);
    snapshot.selection = { ...snapshot.selection, region_switch_margin_ms: 100 };
    expect(delayClass(78, snapshot.selection?.region_switch_margin_ms)).toBe('is-ok');
    expect(delayClass(168, snapshot.selection?.region_switch_margin_ms)).toBe('is-warning');
    expect(delayClass(100, snapshot.selection?.region_switch_margin_ms)).toBe('is-ok');
    expect(delayClass(168, null)).toBe('');
    expect(delayClass(null, 100)).toBe('');
  });

  it('出口展示实际的三层回退路径和运行时选择方式', () => {
    const status = fixtureScenarios.healthy.status;
    expect(egressRoute(status, status.egresses[2])).toEqual(['流媒体出口', 'US 美国', 'Gamma 备用机场', 'US-LosAngeles-01']);
    expect(egressModeName(status.egresses[1])).toBe('自动选优');
    expect(egressStateName(status.egresses[1])).toBe('正常');
    const degraded = fixtureScenarios.degraded.status;
    expect(egressRoute(degraded, degraded.egresses[1])).toEqual(['海外加速', 'JP 日本', 'Alpha 正式机场', 'JP-Tokyo-02']);
    expect(egressStateName(degraded.egresses[1])).toBe('已回退至海外加速');
  });

  it('地区旗帜使用通用转换，不硬编码单个地区', () => {
    expect(regionalDisplayName('🇯🇵 日本')).toBe('JP 日本');
    expect(regionalDisplayName('🇹🇼 台湾')).toBe('TW 台湾');
    expect(regionalDisplayName('🇭🇰 香港')).toBe('HK 香港');
    expect(regionalDisplayName('JP 日本')).toBe('JP 日本');
    expect(regionName(fixtureScenarios.healthy.status, 'japan')).toBe('JP 日本');
    expect(displayEventName(fixtureScenarios.healthy.events, 'regions', 'japan')).toBe('JP 日本');
  });

  it('单样本不重复显示平均值，多样本显示真实平均', () => {
    expect(averageDelay(null, 0)).toBe('暂无有效测量');
    expect(averageDelay(96, 1)).toBe('仅 1 次测量');
    expect(averageDelay(84, 24)).toBe('84 ms');
    expect(averageDelay(78, 2)).toBe('78 ms');
  });

  it('订阅到期和用量读取 owner 提供的值', () => {
    expect(providerExpiry({ id: 'subscription', role: 'primary', billing: 'subscription', quota: { state: 'available', remaining_bytes: 10, expires_at: '2027-03-12 16:00:00' } })).toBe('2027-03-12');
    expect(providerExpiry({ id: 'missing', role: 'primary', billing: 'subscription', quota: { state: 'unknown' } })).toBe('机场未返回到期时间');
    expect(providerExpiry({ id: 'buyout', role: 'reserve', billing: 'buyout', quota: { state: 'unknown', expires_at: '2027-03-12' } })).toBe('不限时间');
    expect(providerExpiry({ id: 'unknown', role: 'reserve', billing: 'unknown', quota: { state: 'unknown' } })).toBe('计费方式未确认');
    expect(quota({ state: 'available', remaining_bytes: 1024 })).toBe('1.0 KiB');
  });

  it('资源表按 owner 已选和展示事实排序，不改变运行选择', () => {
    const snapshot = structuredClone(fixtureScenarios.healthy.status);
    snapshot.regions = [
      { id: 'z', display_name: '🇿🇦 南非', mode: 'automatic', available_count: 1, available_node_count: 4, available_provider_count: 2, last_best_delay_ms: 80, average_best_delay_ms: 90 },
      { id: 'b', display_name: '🇧🇷 巴西', mode: 'automatic', available_count: 1, available_node_count: 5, available_provider_count: 2, last_best_delay_ms: 80, average_best_delay_ms: 90 },
      { id: 'a', display_name: '🇦🇷 阿根廷', mode: 'automatic', available_count: 1, available_node_count: 5, available_provider_count: 3, last_best_delay_ms: 80, average_best_delay_ms: 90 },
      { id: 'selected', display_name: '🇯🇵 日本', mode: 'automatic', selected: true, available_count: 1, available_node_count: 1, available_provider_count: 1, last_best_delay_ms: 999, average_best_delay_ms: 999 },
    ];
    snapshot.providers = [
      { id: 'z', display_name: 'Zulu', role: 'primary', billing: 'subscription', available_region_count: 2, best_delay_ms: 20 },
      { id: 'a', display_name: 'Alpha', role: 'primary', billing: 'subscription', available_region_count: 2, best_delay_ms: 20 },
      { id: 'selected', display_name: 'Selected', role: 'primary', billing: 'subscription', selected: true, available_region_count: 0, best_delay_ms: 999 },
    ];
    expect(sortRegionsForDisplay(snapshot).map((region) => region.id)).toEqual(['a', 'b', 'z', 'selected']);
    expect(sortProvidersForDisplay(snapshot).map((provider) => provider.id)).toEqual(['selected', 'a', 'z']);
  });

  it('节点库存未知时仍按候选路径统计地区可用性', () => {
    const snapshot = structuredClone(fixtureScenarios.healthy.status);
    snapshot.regions = [{ id: 'unknown-inventory', display_name: '🇭🇰 香港', mode: 'automatic', available_count: 2, candidate_count: 3, available_provider_count: 1, provider_count: 2, available_node_count: null, node_count: null, node_count_known: false }];
    expect(sortRegionsForDisplay(snapshot).map((region) => region.id)).toEqual(['unknown-inventory']);
  });

  it('恢复区优先使用 owner 名称，并显示清楚的回退状态', () => {
    const snapshot = structuredClone(fixtureScenarios.healthy.status);
    expect(recoveryPreferredLabel(snapshot)).toBe('示例恢复配置 原生配置');
    snapshot.recovery_profile_display_name = null;
    expect(recoveryPreferredLabel(snapshot)).toBe('当前原生配置');
  });

  it('新鲜度只反映本次本机读取结果', () => {
    const live = { mode: 'live' as const, label: '设备实时只读', target_label: '示例设备', read_only: true, connected: true, fetched_at: 1_788_000_000 };
    expect(sourceFreshness(live)).toBe('刚刚更新');
    expect(sourceFreshness({ ...live, connected: false })).toBe('读取失败');
    expect(sourceFreshness(live, '设备状态读取失败')).toBe('读取失败');
    expect(sourceFreshness({ ...live, fetched_at: null, connected: true })).toBe('尚未读取');
    expect(sourceTargetLabel(live)).toBe('示例设备');
    expect(sourceTargetLabel({ ...live, target_label: undefined })).not.toBe('当前 OpenWrt');
  });
});

it('事件显示 outlet/service 归属、回退结果及详细故障原因', () => {
  const status = fixtureScenarios.healthy.status;
  const events = fixtureScenarios.healthy.events;
  const event = events.events[2];
  expect(displayEventName(events, 'egresses', event.egress_id)).toBe('AI 出口');
  expect(eventResult(events, event)).toContain('新加坡');
  expect(eventReason(status, event)).toBe('同轮最快合格候选');
  expect(eventReason(status, { at: 2, action: 'select', reason: 'unknown_grace' })).toBe('unknown_grace');
});
