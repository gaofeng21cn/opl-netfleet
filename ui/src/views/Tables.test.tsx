import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it } from 'vitest';
import { fixtureScenarios } from '../data/fixtures';
import { ProviderTable, RegionTable } from './Tables';

it('sanitizes raw subscription errors in ProviderTable and counts failed sources accurately', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  snapshot.subscriptions![1].last_result = 'Get "https://sub.example.com/api/v1/client/subscribe?token=secret-token-xyz": EOF';
  const html = renderToStaticMarkup(<ProviderTable snapshot={snapshot} full />);
  expect(html).not.toContain('secret-token-xyz');
  expect(html).not.toContain('sub.example.com');
  expect(html).toContain('更新失败，继续使用旧缓存');
  expect(html).toContain('2 / 3 正常');
  expect(html).toContain('nf-col-status is-warning');
});

it('keeps the failed latest round separate from historical latency', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const region = snapshot.regions.find(item => item.id === 'singapore')!;
  region.last_best_delay_ms = 39;
  region.measurement = { sampled_at: 1788853151, best_delay_ms: null, measured_count: 0, exclusions: { latency_health_failed: 1 } };
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).toContain('未取得有效测速');
  expect(html).toContain('未取得候选线路的测速成功记录；旧记录未保留细节：1 项');
  expect(html).toContain('39 ms');
  region.measurement = { sampled_at: 1788853251, best_delay_ms: 54, measured_count: 1, exclusions: {} };
  const recovered = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(recovered).toContain('54 ms');
  expect(recovered).not.toContain('未取得有效测速');
});

it('shows successful results alongside quota exclusions and names every candidate', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const region = snapshot.regions.find(item => item.id === 'singapore')!;
  const provider = snapshot.providers[0];
  region.measurement = { sampled_at: 1788853251, best_delay_ms: 41, measured_count: 1, exclusions: { quota_exhausted: 2 }, entries: [
    { provider_id: provider.id, region_id: region.id, ok: true, delay_ms: 41, quota_state: 'available', reason: null, measurement_reason: null },
    { provider_id: 'exhausted-provider', region_id: region.id, ok: false, delay_ms: null, quota_state: 'exhausted', reason: 'quota_exhausted', measurement_reason: 'leaf_latency_unrecorded' },
  ] };
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).toContain('1 项测速成功');
  expect(html).toContain('2 项流量耗尽');
  expect(html).toContain('41 ms');
  expect(html).toContain('采样于');
  expect(html).toContain('exhausted-provider');
  expect(html).toContain('所选节点缺少该测速目标的健康记录');
  expect(html).toContain('流量已耗尽，不参与选优');
  expect(html).toContain('<details><summary>查看测速详情');
  expect(html).not.toContain('未通过');
});

it('states a candidate latency failure in the UniFi probe matrix without inventing a cause', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const region = snapshot.regions.find(item => item.id === 'singapore')!;
  const provider = snapshot.providers[0];
  region.measurement = { sampled_at: 1788853251, best_delay_ms: null, measured_count: 0, exclusions: { group_latency_failed: 1 }, entries: [
    { provider_id: provider.id, region_id: region.id, ok: false, delay_ms: null, quota_state: 'available', reason: 'group_latency_failed', measurement_reason: 'group_latency_failed' },
  ] };
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).toContain('nf-probe-grid');
  expect(html).toContain('候选线路测速失败');
  expect(html).not.toContain('未提供底层错误');
});

it('collapses zero-available-node directory rows while keeping available-node, usable and selected regions visible', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const empty = { id: 'empty', display_name: '空目录地区', mode: 'automatic', available_count: 0,
    available_provider_count: 0, provider_count: 0, node_count: null };
  snapshot.regions = [empty,
    { ...empty, id: 'zero-nodes', display_name: '零可用节点地区', provider_count: 4, available_node_count: 0, node_count: 5 },
    { ...empty, id: 'has-nodes', display_name: '有可用节点地区', provider_count: 2, available_node_count: 2, node_count: 5 },
    { ...empty, id: 'usable', display_name: '节点未知但路径可用地区', available_count: 1, available_provider_count: 1, provider_count: 1 },
    { ...empty, id: 'selected', display_name: '当前使用地区', selected: true },
  ];
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).not.toContain('空目录地区');
  expect(html).not.toContain('零可用节点地区');
  expect(html).toContain('有可用节点地区');
  expect(html).toContain('节点未知但路径可用地区');
  expect(html).toContain('当前使用地区');
  expect(html).toContain('显示 3 个');
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain('展开无可用节点的地区（2）');

  snapshot.active = false;
  const inactive = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(inactive).toContain('空目录地区');
  expect(inactive).toContain('零可用节点地区');
  expect(inactive).not.toContain('展开无可用节点的地区');
  snapshot.active = true;
  snapshot.runtime.controller_available = false;
  const unreadable = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(unreadable).toContain('空目录地区');
  expect(unreadable).toContain('零可用节点地区');
  expect(unreadable).not.toContain('展开无可用节点的地区');
});

it('renders region stability bars, node penalty breakdown, and 30-day provider reputation ledger', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const region = snapshot.regions.find(item => item.id === 'singapore')!;
  const provider = snapshot.providers[0];
  region.stability = {
    state: 'warning',
    best_effective_delay_ms: 114,
    best_raw_delay_ms: 106,
    healthy_node_count: 1,
    degraded_node_count: 1,
    healthy_provider_count: 1,
    timeline_2h: [
      { bucket_unix: 1700000000, state: 'ok', best_effective_delay_ms: 48, best_raw_delay_ms: 42, healthy_nodes: 2, total_nodes: 2, failover_count: 0 },
      { bucket_unix: 1700000300, state: 'degraded', best_effective_delay_ms: 114, best_raw_delay_ms: 106, healthy_nodes: 1, total_nodes: 2, failover_count: 1 },
    ],
    nodes: [
      {
        uid: 'u1', name: 'SG-Steady', provider_id: provider.id, role: 'reserve', active_egresses: ['Gemini'],
        available: true, degraded: false, state: 'healthy', raw_delay_ms: 106, jitter_ms: 8, node_penalty_ms: 0, provider_penalty_ms: 0,
        effective_delay_ms: 114, fail_eff: 0, bucket_label: '健康 · 备用',
      },
      {
        uid: 'u2', name: 'SG-Flap', provider_id: provider.id, role: 'primary', active_egresses: [],
        available: true, degraded: true, state: 'degraded', raw_delay_ms: 29, jitter_ms: 12, node_penalty_ms: 1000, provider_penalty_ms: 180,
        effective_delay_ms: 1221, fail_eff: 0.5, bucket_label: '降级 · 主用',
      },
    ],
  };
  provider.stability = {
    state: 'warning',
    best_effective_delay_ms: 114,
    best_raw_delay_ms: 106,
    healthy_node_count: 1,
    degraded_node_count: 1,
    provider_penalty_ms: 0,
    failover_ewma: 0.57,
    timeline_2h: region.stability.timeline_2h,
    ledger_30d: {
      window_days: 30,
      observed_days: 12,
      uptime_pct: 96.4,
      avg_effective_delay_ms: 88,
      avg_raw_delay_ms: 72,
      active_hours: 48.5,
      failover_count: 3,
      failovers_per_active_hour: 0.06,
      mtbf_hours: 16.2,
      probe_total: 20,
      probe_passed: 19,
      probe_pass_rate_pct: 95,
      grade: 'good',
      grade_label: '正常',
      advice: '可用率 96.4% · 均值 88ms · 切流 3 次',
      days: [{ date: '2026-12-07', state: 'ok', uptime_pct: 98, avg_effective_delay_ms: 88, active_hours: 12, failover_count: 0 }],
    },
  };
  snapshot.monthly_review = {
    window_days: 30,
    observed_days: 12,
    updated_at: 1700000500,
    headline: '近 30 天运行统计（已记录 12 天）',
    recommendations: [],
    providers: [{
      id: provider.id, display_name: provider.display_name || provider.id, role: 'primary', grade: 'good', grade_label: '正常',
      uptime_pct: 96.4, avg_effective_delay_ms: 88, active_hours: 48.5, failover_count: 3, failovers_per_active_hour: 0.06, probe_pass_rate_pct: 95,
      advice: '可用率 96.4% · 均值 88ms · 切流 3 次',
    }],
    regions: [],
  };

  const regionHtml = renderToStaticMarkup(<RegionTable snapshot={snapshot} full />);
  expect(regionHtml).toContain('地区稳定性概览');
  expect(regionHtml).toContain('查看节点稳定性明细（2 个）');
  expect(regionHtml).toContain('等效 <strong>114 ms</strong>');
  expect(regionHtml).toContain('SG-Flap');
  expect(regionHtml).toContain('单节点罚时 1000ms');

  const providerHtml = renderToStaticMarkup(<ProviderTable snapshot={snapshot} full />);
  expect(providerHtml).toContain('近 30 天运行统计（已记录 12 天）');
  expect(providerHtml).toContain('稳定性与等效延迟');
  expect(providerHtml).toContain('nf-unifi-sla-grid');
  expect(providerHtml).toContain('正常');
  expect(providerHtml).toContain('复制统计');
  expect(providerHtml).not.toContain('主力推荐');
});
