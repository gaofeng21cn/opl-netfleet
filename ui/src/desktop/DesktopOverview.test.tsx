import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { fixtureScenarios } from '../data/fixtures';
import { EgressPanel } from '../components/EgressPanel';
import { sourcePreparation } from './presentation';
import { DesktopOverview, overviewAttention } from './DesktopOverview';
import type { DesktopSnapshot } from './types';

const snapshot = (): DesktopSnapshot => ({
  runtime: { platform: 'macos', running: false, configured: true, mode: 'direct', requestedMode: 'direct', networkMode: 'explicit', ports: { mixed: 7890, controller: 9090, dns: 1053 }, controllerReady: false, clean: true, pid: null, version: null, lastError: null },
  policy: null, subscriptions: {}, status: structuredClone(fixtureScenarios.healthy.status), events: null, config: null, configError: null, network: { clean: true }, error: null,
  core: { profile: null, mode: 'explicit', running: false, overlay: false, rows: [], components: [], identity: null },
  dashboard: { available: false, version: null, reason: 'core_not_running' },
});
const render = (value: DesktopSnapshot) => renderToStaticMarkup(<DesktopOverview snapshot={value} disabled={false} canSelect={false} onNavigate={() => undefined} onSelect={() => undefined} />);

describe('桌面出口视图的状态证据', () => {
  it('主动停止不报故障，意外停止和未恢复网络仍需处理', () => {
    const value = snapshot();
    expect(overviewAttention(value)).toEqual([]);
    value.runtime.requestedMode = 'netfleet';
    expect(overviewAttention(value)).toContain('代理意外停止，请重新启动或查看诊断。');
    value.network.recoveryRequired = true;
    expect(overviewAttention(value)).toContain('网络恢复尚未确认，请查看诊断。');
  });

  it('停止时不展示旧的测速或资格，并保留出口配置状态', () => {
    const value = snapshot();
    value.status!.egresses = [{ ...value.status!.egresses[0], enabled: true }];
    value.status!.egresses[0].user_mode = 'manual_region';
    const html = render(value);
    expect(html).toContain('手动保持');
    expect(html).toContain('未接管');
    expect(html).not.toContain('78 ms');
    expect(html).not.toContain('自动选优');
  });

  it('出口详情显示业务级资格及特殊出口回退路径', () => {
    const status = fixtureScenarios.healthy.status;
    const html = renderToStaticMarkup(<EgressPanel snapshot={status} egress={status.egresses[2]} />);
    expect(html).toContain('流媒体出口 → 海外加速 → 直连');
    expect(html).toContain('Disney+');
    expect(html).toContain('资格通过');
    expect(html).toContain('Netflix');
  });

  it('运行时回退展示被选中的海外加速线路', () => {
    const status = fixtureScenarios.degraded.status;
    const html = renderToStaticMarkup(<EgressPanel snapshot={status} egress={status.egresses[1]} />);
    expect(html).toContain('已回退至海外加速');
    expect(html).toContain('JP 日本 · Alpha 正式机场');
  });

  it('出口卡片展示本地化业务分组、分叉标识与统一探针文案', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    status.services = status.services.map(svc =>
      svc.id === 'gemini'
        ? {
          ...svc,
          region_id: 'japan',
          provider_id: 'alpha',
          selected_leaf: 'JP-Tokyo-02',
          delay_ms: 78,
        }
        : svc,
    );
    const html = renderToStaticMarkup(<EgressPanel snapshot={status} egress={status.egresses[1]} />);
    expect(html).toContain('含 1 项分叉');
    expect(html).toContain('独立分叉');
    expect(html).toContain('跟随基准');
    expect(html).toContain('AI 服务');
    expect(html).not.toContain('ai-services');
    expect(html).toContain('无需探针');
    expect(html).toContain('openai-https：通过 · 184 ms');

    const compactHtml = renderToStaticMarkup(<EgressPanel snapshot={status} egress={status.egresses[1]} compact active />);
    expect(compactHtml).toContain('nf-exit-divergences');
    expect(compactHtml).toContain('JP 日本 · Alpha 正式机场 · JP-Tokyo-02');

    const streamingHtml = renderToStaticMarkup(<EgressPanel snapshot={status} egress={status.egresses[2]} />);
    expect(streamingHtml).toContain('支持 · US · 184 ms');
    expect(streamingHtml).toContain('流媒体');
  });
});

describe('来源与业务归属证据', () => {
  it('已有 owner 缓存优先于缺失的桌面下载记录', () => {
    const value = snapshot();
    value.subscriptions.source = { name: '来源', enabled: true, hasUrl: true };
    value.status!.subscriptions = [{ section: 'source', cache_present: true }] as NonNullable<typeof value.status>['subscriptions'];
    expect(sourcePreparation(value, 'source')).toBe('已有可用订阅');
    value.status!.subscriptions = [];
    expect(sourcePreparation(value, 'source')).toBe('下载记录未提供');
    value.subscriptions.source.imported = true;
    value.subscriptions.source.hasUrl = false;
    expect(sourcePreparation(value, 'source')).toContain('本地导入');
  });
});
