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

it('states a candidate latency failure without inventing a cause', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const region = snapshot.regions.find(item => item.id === 'singapore')!;
  const provider = snapshot.providers[0];
  region.measurement = { sampled_at: 1788853251, best_delay_ms: null, measured_count: 0, exclusions: { group_latency_failed: 1 }, entries: [
    { provider_id: provider.id, region_id: region.id, ok: false, delay_ms: null, quota_state: 'available', reason: 'group_latency_failed', measurement_reason: 'group_latency_failed' },
  ] };
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).toContain('候选线路测速失败');
  expect(html).toContain('测速失败仅表示未取得有效延迟，核心不提供更细的错误原因');
  expect(html).not.toContain('未提供底层错误');
});

it('collapses empty directory rows while keeping loaded, usable and selected regions visible', () => {
  const snapshot = structuredClone(fixtureScenarios.healthy.status);
  const empty = { id: 'empty', display_name: '空目录地区', mode: 'automatic', available_count: 0,
    available_provider_count: 0, provider_count: 0, node_count: null };
  snapshot.regions = [empty,
    { ...empty, id: 'loaded', display_name: '已有机场地区', provider_count: 4, node_count: 5 },
    { ...empty, id: 'usable', display_name: '节点未知但路径可用地区', available_count: 1, available_provider_count: 1, provider_count: 1 },
    { ...empty, id: 'selected', display_name: '当前使用地区', selected: true },
  ];
  const html = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(html).not.toContain('空目录地区');
  expect(html).toContain('已有机场地区');
  expect(html).toContain('节点未知但路径可用地区');
  expect(html).toContain('当前使用地区');
  expect(html).toContain('显示 3 个');
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain('展开暂无资源的地区（1）');

  snapshot.active = false;
  const inactive = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(inactive).toContain('空目录地区');
  expect(inactive).not.toContain('展开暂无资源的地区');
  snapshot.active = true;
  snapshot.runtime.controller_available = false;
  const unreadable = renderToStaticMarkup(<RegionTable snapshot={snapshot} />);
  expect(unreadable).toContain('空目录地区');
  expect(unreadable).not.toContain('展开暂无资源的地区');
});
