import { execFileSync } from 'node:child_process';
import { it } from 'vitest';

it('mounts the packaged product page through its actual ESM and LuCI module adapter', () => {
  const page = new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/app/pages/overview.js', import.meta.url).href;
  execFileSync(process.execPath, ['--input-type=module', '-e', `
    import assert from 'node:assert/strict';
    import { readFile } from 'node:fs/promises';
    function createScope() {
      const controller = new AbortController();
      const effects = [];
      let disposed = false;
      return {
        signal: controller.signal,
        effect(fn) {
          if (typeof fn !== 'function') return () => {};
          if (disposed) { Promise.resolve().then(fn); return () => {}; }
          effects.push(fn);
          return () => {
            const idx = effects.indexOf(fn);
            if (idx >= 0) effects.splice(idx, 1);
          };
        },
        async dispose() {
          if (disposed) return;
          disposed = true;
          controller.abort();
          while (effects.length) {
            const fn = effects.pop();
            try { await fn(); } catch {}
          }
        }
      };
    }
    const nodes = new Map();
    globalThis.E = (tag, attrs = {}, children = []) => {
      const node = { tag, attrs, children: Array.isArray(children) ? children : [children],
        replaceChildren(...values) { this.children = values; }, appendChild(value) { this.children.push(value); },
        getAttribute(name) { return this.attrs[name]; }, setAttribute(name, value) { this.attrs[name] = value; },
        remove() { this.removed = true; if (attrs.id) nodes.delete(attrs.id); } };
      if (attrs.id) nodes.set(attrs.id, node);
      return node;
    };
    globalThis.document = { body: E('body'), documentElement: { dataset: {} }, head: E('head'), getElementById(id) { return nodes.get(id); }, querySelectorAll() { return []; } };
    globalThis.getComputedStyle = () => ({ backgroundColor: 'rgb(30, 30, 30)' });
    globalThis.window = { localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} }, location: { hostname: 'router.example' } };
    const polls = new Set();
    const poll = { add(callback) { polls.add(callback); }, remove(callback) { polls.delete(callback); } };
    const ui = { addNotification() {}, showModal() {}, hideModal() {} };
    const baseclass = { extend(properties) { return class { constructor() { Object.assign(this, properties); } }; } };
    const api = {
      async onboardingGet() { return { required: true, ready: false }; }, async nativeSetupGet() { return null; },
      async subscriptionsGet() { return { sources: [] }; }, async operationGet() { return {}; },
      async configGet() { return { revision: 'config-1' }; }, async dashboardGet() { return { available: false }; }
    };
    const methods = { onboarding_get: 'onboardingGet', native_setup_get: 'nativeSetupGet', subscriptions_get: 'subscriptionsGet', operation_get: 'operationGet', config_get: 'configGet', dashboard_get: 'dashboardGet' };
    const rpc = { declare({ method }) { return async (...params) => ({ ok: true, result: await api[methods[method]](...params) }); } };
    const modules = { baseclass, ui, poll, rpc, fs: {}, request: {} };
    globalThis.L = { env: { rpctimeout: 20 }, require: async name => { assert.ok(Object.hasOwn(modules, name), 'product requires only standard LuCI modules'); return modules[name]; } };
    globalThis.fetch = async url => ({ ok: true, text: () => readFile(new URL(url), 'utf8') });
    const scope = createScope();
    const container = E('section');
    const { mount } = await import(${JSON.stringify(page)});
    await mount({ container, scope, signal: scope.signal, readOnly: true });
    await new Promise(resolve => setImmediate(resolve));
    const text = node => typeof node === 'string' ? node : (node?.children || []).map(text).join('');
    assert.match(text(container), /首次设置 NetFleet/);
    assert.equal(document.documentElement.dataset.netfleetTheme, 'dark');
    assert.equal(nodes.get('netfleet-native-style').attrs.href.endsWith('/netfleet/app/native.css'), true);
    assert.equal(polls.size, 0);
    const content = container.children[0];
    await scope.dispose();
    assert.equal(polls.size, 0);
    assert.equal(content.removed, true);
    assert.equal(nodes.has('netfleet-native-style'), false);
  `], { stdio: 'pipe' });
});

it('renders LuCI egress panel with clean baseline path, localized group, relation pill, and probe verdicts', () => {
  const appBaseUrl = new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/app/', import.meta.url).href;
  execFileSync(process.execPath, ['--input-type=module', '-e', `
    import assert from 'node:assert/strict';
    import { readFile } from 'node:fs/promises';
    import vm from 'node:vm';

    const E = (tag, attrs = {}, children = []) => ({
      tag, attrs, children: Array.isArray(children) ? children : [children],
      classList: { add() {}, remove() {} },
      replaceChildren(...vals) { this.children = vals; },
      addEventListener() {},
      setAttribute(k, v) { this.attrs[k] = v; },
      focus() {},
    });
    const textOf = node => {
      if (node == null || node === false) return '';
      if (typeof node === 'string' || typeof node === 'number') return String(node);
      if (Array.isArray(node)) return node.map(textOf).join('');
      return textOf(node.children);
    };
    const sandbox = {
      E,
      baseclass: { extend: obj => obj },
      ui: {},
      managed: { displayVersion: v => v || '', quotaResetLabel: d => d ? ('每月 ' + d + ' 日重置') : '' },
      Set, Map, Object, Array, String, Number, Boolean, Math, Date, RegExp, JSON,
    };
    async function evalLuciModule(file) {
      const raw = await readFile(new URL(file, ${JSON.stringify(appBaseUrl)}), 'utf8');
      const fnText = raw
        .replace(/^\\/\\*.*?\\*\\/\\s*/s, '')
        .replace(/^(?:'use strict';|'require [^']+';)\\s*/gm, '');
      return vm.runInNewContext('(function(){' + fnText + '})()', sandbox);
    }
    sandbox.viewsShared = await evalLuciModule('views-shared.js');
    sandbox.viewsEvents = await evalLuciModule('views-events.js');
    sandbox.viewsOverviewExits = await evalLuciModule('views-overview-exits.js');
    sandbox.viewsProvidersRegions = await evalLuciModule('views-providers-regions.js');
    const views = await evalLuciModule('product-views.js');
    const status = {
      active: true,
      selection: { region_switch_margin_ms: 150 },
      egresses: [
        { id: 'overseas', display_name: '海外加速', enabled: true, mode: 'automatic', region_id: 'tw', provider_id: 'p1', selected_leaf: 'Taiwan 01', delay_ms: 29, state: 'normal', data_path: 'preferred', user_mode: 'automatic', selectable_regions: ['tw', 'jp'], qualification: { state: 'not_required', probe_ids: [], results: [] } },
        { id: 'openai', display_name: 'OpenAI', enabled: true, mode: 'automatic', fallback_egress: 'overseas', region_id: 'tw', provider_id: 'p1', selected_leaf: 'Taiwan 01', delay_ms: 29, state: 'normal', data_path: 'preferred', user_mode: 'automatic', selectable_regions: ['tw', 'jp'], qualification: { state: 'passed', probe_ids: ['ai-openai'], results: [{ id: 'ai-openai', label: 'OpenAI API', eligibility: 'supported', country: 'TW', ok: true, delay_ms: 68 }] } },
        { id: 'claude', display_name: 'Claude', enabled: false, mode: 'automatic', fallback_egress: 'overseas' },
      ],
      providers: [{ id: 'p1', display_name: 'Kuromis' }],
      regions: [
        { id: 'tw', flag: '🇹🇼', display_name: '台湾' },
        { id: 'jp', flag: '🇯🇵', display_name: '日本' },
      ],
      business_groups: [{ id: 'special', display_name: '特殊规则' }],
      services: [
        { id: 'openai', display_name: 'OpenAI', business_group: 'special', egress_id: 'openai', selected_egress_id: 'openai', region_id: 'tw', provider_id: 'p1', selected_leaf: 'Taiwan 01', delay_ms: 29, state: 'normal', data_path: 'preferred', qualification: { state: 'passed', results: [{ id: 'ai-openai', label: 'OpenAI API', eligibility: 'supported', country: 'TW', ok: true, delay_ms: 68 }] } },
        { id: 'ai-other', display_name: '其他 AI 服务', business_group: 'special', egress_id: 'openai', selected_egress_id: 'openai', region_id: 'tw', provider_id: 'p1', selected_leaf: 'Taiwan 01', state: 'normal', data_path: 'preferred', qualification: { state: 'not_required', results: [] } },
      ],
    };
    const panel = views.egressPanel(status, status.egresses[1], null);
    const rendered = textOf(panel);
    assert.match(rendered, /TW 台湾 · Kuromis · Taiwan 01/);
    assert.doesNotMatch(rendered, /OpenAI · TW 台湾/);
    assert.match(rendered, /特殊规则/);
    assert.match(rendered, /1:1 同组路由/);
    assert.match(rendered, /无需探针/);
    assert.match(rendered, /随分组直达/);
    assert.match(rendered, /OpenAI API：支持 · TW · 68 ms/);
    assert.doesNotMatch(rendered, /独立分叉/);
    assert.doesNotMatch(rendered, /跟随基准/);
    const divergenceList = (panel.children || []).find(node => node?.attrs?.class === 'netfleet-exit-divergences');
    assert.equal(divergenceList, undefined, '1:1 flat egressPanel must not emit divergence strip');
    const overview = textOf(views.overviewExitSummary(status, () => {}));
    assert.match(overview, /固定直连/);
    assert.match(overview, /主干 2 · 默认总兜底/);
    assert.match(overview, /特殊规则子集/);
    assert.match(overview, /与主干同路/);
    assert.match(overview, /已关闭并入海外加速：Claude/);
    assert.doesNotMatch(overview, /分叉/);
    assert.equal(views.route(status, { ...status.egresses[1], selected_leaf: '🇹🇼 Taiwan 01' }).join(' · '), 'TW 台湾 · Kuromis · 🇨🇳 Taiwan 01');

    const provCtrl = {
      siteSyncStatus: { connected: true, managed_subscriptions_mode: 'cloud' },
      manageSubscriptions() {},
      context: { navigate() {} },
    };
    const provStatus = {
      active: true,
      runtime: { netfleet_present: true, controller_available: true },
      subscription_refresh: { enabled: true, interval_seconds: 86400, provider_count: 2, last_result: 'partially_updated' },
      subscriptions: [
        { section: 's1', cache_present: true, last_result: 'updated', node_count: 42 },
        { section: 's2', cache_present: true, last_result: 'Get "https://sub.example.com/api/v1/client/subscribe?token=secret-token-xyz": EOF', node_count: 34 },
      ],
      providers: [
        { id: 'p1', display_name: 'Alpha', subscription_section: 's1', role: 'primary', billing: 'subscription', selected: true, available_region_count: 10, region_count: 10, available_node_count: 40, node_count: 42, node_count_known: true, quota: { state: 'available', remaining_bytes: 53687091200, total_bytes: 107374182400, expires_at: '2027-06-01T00:00:00Z' } },
        { id: 'p2', display_name: 'Beta', subscription_section: 's2', role: 'primary', billing: 'buyout', selected: false, available_region_count: 8, region_count: 8, available_node_count: 29, node_count: 34, node_count_known: true, quota: { state: 'available', remaining_bytes: 8589934592, total_bytes: 21474836480 } },
      ],
      regions: [],
    };
    const provRendered = textOf(views.providersPage(provStatus, provCtrl));
    assert.equal(provRendered.includes('secret-token-xyz'), false);
    assert.equal(provRendered.includes('sub.example.com'), false);
    assert.equal(provRendered.includes('更新失败，继续使用旧缓存'), true);
    assert.equal(provRendered.includes('1 / 2 正常'), true);
    assert.equal(provRendered.includes('云端统一托管'), true);

    const regStatus = {
      active: true,
      runtime: { netfleet_present: true, controller_available: true },
      egresses: [ { id: 'overseas', display_name: '海外加速', enabled: true, region_id: 'sg', selectable_regions: [ 'sg' ] } ],
      providers: [
        { id: 'p1', display_name: 'Alpha', role: 'primary', billing: 'subscription', selected: true, measurement: { sampled_at: 1700000000, best_delay_ms: 42, measured_count: 1, exclusions: {}, entries: [ { provider_id: 'p1', region_id: 'sg', ok: true, delay_ms: 42, quota_state: 'available' } ] }, stability: { state: 'healthy', provider_penalty_ms: 0, best_effective_delay_ms: 48, timeline_2h: [ { bucket_unix: 1700000000, state: 'ok', best_effective_delay_ms: 48, healthy_nodes: 2, total_nodes: 2, failover_count: 0 } ], ledger_30d: { window_days: 30, observed_days: 5, grade: 'excellent', grade_label: '平稳', uptime_pct: 99.5, active_hours: 12, failover_count: 1, advice: '', days: [] } } },
        { id: 'p2', display_name: 'Mojie', role: 'primary', billing: 'buyout', selected: false, quota: { state: 'available', remaining_bytes: 8589934592, total_bytes: 21474836480 }, stability: { state: 'healthy', provider_penalty_ms: 0, best_effective_delay_ms: 54, timeline_2h: [ { bucket_unix: 1700000000, state: 'ok', best_effective_delay_ms: 54, healthy_nodes: 2, total_nodes: 2, failover_count: 0 } ] } }
      ],
      subscriptions: [],
      regions: [ { id: 'sg', display_name: '🇸🇬 新加坡', mode: 'automatic', selected: true, available_provider_count: 1, provider_count: 1, available_node_count: 2, node_count: 2, available_count: 2, measurement: { sampled_at: 1700000000, best_delay_ms: 42, measured_count: 1, exclusions: {} }, stability: { state: 'healthy', best_effective_delay_ms: 48, best_raw_delay_ms: 42, healthy_node_count: 2, degraded_node_count: 0, healthy_provider_count: 1, timeline_2h: [ { bucket_unix: 1700000000, state: 'ok', best_effective_delay_ms: 48, healthy_nodes: 2, total_nodes: 2, failover_count: 0 } ], nodes: [ { uid: 'n1', name: 'SG-01', provider_id: 'p1', role: 'primary', active_egresses: ['海外加速'], available: true, degraded: false, state: 'healthy', raw_delay_ms: 42, jitter_ms: 6, node_penalty_ms: 0, provider_penalty_ms: 0, effective_delay_ms: 48, fail_eff: 0, bucket_label: '健康 · 主用' } ] } } ],
      monthly_review: { window_days: 30, observed_days: 5, headline: '近 30 天运行统计（已记录 5 天）', recommendations: [], providers: [ { id: 'p1', display_name: 'Alpha', role: 'primary', grade: 'excellent', grade_label: '平稳', uptime_pct: 99.5, avg_effective_delay_ms: 48, active_hours: 12, failover_count: 1, advice: '' } ] },
    };
    const regRendered = textOf(views.regionsPage(regStatus, { regionTableState: {} }));
    assert.equal(regRendered.includes('地区稳定性概览'), true);
    assert.equal(regRendered.includes('地区选择'), false);
    assert.equal(regRendered.includes('SG-01'), false);
    const regInspected = textOf(views.regionsPage(regStatus, { regionTableState: { detail: 'sg' } }));
    assert.equal(regInspected.includes('查看节点稳定性明细（1 个）'), true);
    assert.equal(regInspected.includes('SG-01'), true);
    const lockedStatus = {
      ...regStatus,
      egresses: [ { ...regStatus.egresses[0], user_mode: 'manual_region', manual_region_id: 'sg' } ],
    };
    const lockedRendered = textOf(views.regionsPage(lockedStatus, { regionTableState: {}, selectAuto() {} }));
    assert.equal(lockedRendered.includes('当前已手动保持地区'), true);
    assert.equal(lockedRendered.includes('恢复自动'), true);
    assert.equal(panel.children[0].children[0].children.length, 1, 'normal egressPanel suppresses redundant static subtitle');
    const provMonthlyRendered = textOf(views.providersPage(regStatus, provCtrl));
    assert.equal(provMonthlyRendered.includes('近 30 天运行统计（已记录 5 天）'), true);
    assert.equal(provMonthlyRendered.includes('稳定性与等效延迟'), true);
    assert.equal(provMonthlyRendered.includes('+60ms 软权重'), true);
    assert.equal(provMonthlyRendered.includes('99.5%'), true);
    assert.equal(provMonthlyRendered.includes('12.0h / 1 次'), true);
    assert.equal(provMonthlyRendered.includes('主力推荐'), false);

    const summaryRendered = textOf(views.statusSummary({
      active: true,
      operating_mode: 'netfleet',
      runtime: {
        mihomo_running: true,
        controller_available: true,
        lan_runtime: {
          lan_proxy_enabled: true,
          transparent_proxy_ready: true,
          dns_hijack_enabled: true,
          dns_ready: true,
          dashboard_lan_ready: true,
        },
        supervisor: {
          installed: true,
          enabled: true,
          running: true,
          interval_seconds: 1800,
        },
      },
    }));
    assert.equal(summaryRendered.includes('已启用 · 正常'), true);
    assert.equal(summaryRendered.includes('正常 · 局域网访问'), true);
    assert.equal(summaryRendered.includes('运行中 · 每 30 分钟'), true);
    assert.equal(summaryRendered.includes('状态未确认'), false);

    const decisionRendered = textOf(views.overviewDecision(status, {
      events: [{
        ts: 1700000100,
        type: 'egress.failover',
        egress_id: 'overseas',
        region_id: 'tw',
        provider_id: 'p1',
        leaf: 'Taiwan 01',
        initiator: 'auto',
        ok: true,
        reason: '节点突发带宽不足，自动切流',
      }],
    }, () => {}));
    assert.equal(decisionRendered.includes('故障切流'), true);
    assert.equal(decisionRendered.includes('自动巡检'), true);
    assert.equal(decisionRendered.includes('TW 台湾 / Kuromis / Taiwan 01'), true);
  `], { stdio: 'pipe' });
});

it('layers built-in and custom service probes cleanly in LuCI config safety section', () => {
  const configUrl = new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/app/config.js', import.meta.url).href;
  execFileSync(process.execPath, ['--input-type=module', '-e', `
    import assert from 'node:assert/strict';
    import { readFile } from 'node:fs/promises';
    import vm from 'node:vm';

    const source = await readFile(new URL(${JSON.stringify(configUrl)}), 'utf8');
    const fnText = source
      .replace(/^\\/\\*.*?\\*\\/\\s*/s, '')
      .replace(/'use strict';\\s*'require baseclass';\\s*'require ui';\\s*'require netfleet\\.management as management';/, '');
    const E = (tag, attrs = {}, children = []) => ({
      tag, attrs, children: Array.isArray(children) ? children : [children],
    });
    const textOf = node => {
      if (node == null || node === false) return '';
      if (typeof node === 'string' || typeof node === 'number') return String(node);
      if (Array.isArray(node)) return node.map(textOf).join('');
      return textOf(node.children);
    };
    const sandbox = {
      E,
      baseclass: { extend: obj => obj },
      ui: { addNotification() {} },
      management: { network() { return E('div'); }, files() { return E('div'); } },
      Set, Map, Object, Array, String, Number, Boolean, Math, Date, RegExp, JSON,
    };
    const cfg = vm.runInNewContext('(function(){' + fnText + '})()', sandbox);
    const controller = {
      configSection: 'safety',
      liveDataReady: true,
      busy: false,
      context: { readOnly: false },
      status: { runtime: {} },
      redraw() {},
      config: {
        revision: 'rev-1',
        policy_source: { kind: 'bundle', ref: 'bundle:base-v2' },
        recovery_profile: { ref: 'file:Original.json', display_name: '原生配置' },
        backend: { id: 'native-mihomo', display_name: 'NetFleet + Mihomo' },
        providers: [],
        regions: [],
        egresses: [],
        services: [{ id: 'gemini', display_name: 'Gemini' }, { id: 'overseas-default', display_name: '其余海外' }],
        service_overrides: {},
        routing_rules: [],
        builtin_service_probes: [{
          id: 'ai-gemini', label: 'Gemini API', service: 'gemini', kind: 'http',
          default_enabled: true, default_mode: 'required', target: 'https://generativelanguage.googleapis.com/v1beta/models?key=netfleet-probe',
        }],
        service_probes: [
          { id: 'ai-gemini', label: 'Gemini API', service: 'gemini', enabled: false, mode: 'advisory', kind: 'builtin' },
          { id: 'opl-gateway', label: 'OPL Gateway', service: 'overseas-default', enabled: true, mode: 'advisory', kind: 'http', url: 'https://gateway.medopl.com/health', expected_status: 200 },
        ],
        automation: { enabled: true },
        safety: { region_switch_margin_ms: 150, leaf_switch_margin_ms: 150, runtime_grace_seconds: 120, healthcheck_interval_seconds: 300, latency_url: 'https://www.gstatic.com/generate_204', path_probe_url: 'https://www.cloudflare.com/robots.txt', guard_probe_url: 'https://www.cloudflare.com/robots.txt', block_proxy_quic: true, tailscale_bypass: true },
      },
    };
    controller.configDraft = JSON.parse(JSON.stringify(controller.config));
    const pageText = textOf(cfg.render(controller));
    assert.match(pageText, /Tailscale 直连例外/);
    assert.match(pageText, /拦截代理 QUIC/);
    assert.match(pageText, /内置业务探针/);
    assert.match(pageText, /已覆写/);
    assert.match(pageText, /恢复默认/);
    assert.match(pageText, /自定义业务探针/);
    assert.match(pageText, /OPL Gateway/);
    assert.match(cfg.changeText({ scope: 'safety', id: 'ai-gemini', field: 'service_probes', before: null, after: ['advisory'] }, controller), /^Gemini API：/);
    assert.match(cfg.changeText({ scope: 'safety', id: '', field: 'tailscale_bypass', before: true, after: false }, controller), /Tailscale 直连例外/);

    controller.configSection = 'providers';
    controller.siteSyncStatus = { connected: true, managed_subscriptions_mode: 'cloud' };
    controller.configDraft.providers = [
      { id: 'kuromis', section: 's1', display_name: 'Kuromis', enabled: true, role: 'primary', billing: 'subscription', region_ids: ['sg'] },
      { id: 'mojie', section: 's2', display_name: '魔戒.net', enabled: true, role: 'primary', billing: 'buyout', region_ids: ['sg'] },
    ];
    const providersText = textOf(cfg.render(controller));
    assert.equal(providersText.includes('调度层级'), true);
    assert.equal(providersText.includes('计费与权重'), true);
    assert.equal(providersText.includes('+60ms 软权重'), true);
    assert.equal(providersText.includes('OPL Cloud 统一托管'), true);
  `], { stdio: 'pipe' });
});
