import { renderToStaticMarkup } from 'react-dom/server';
import { Children, isValidElement, type ReactNode } from 'react';
import { describe, expect, it } from 'vitest';
import { fixtureScenarios } from '../data/fixtures';
import type { DeviceConfigSnapshot } from '../types';
import { AutomationSection, FoundationSection, ProvidersSection, SafetySection } from './ConfigSections';
import { configChanges, configSummary, createConfigDraft, validateConfigDraft, validCidr } from './model';
import { desktopConfigRequest } from '../desktop/policy';

function inputIn(node: ReactNode, id: string): { onChange?: (event: { target: { value: string } }) => void } | undefined {
  if (!isValidElement<{ id?: string; children?: ReactNode; onChange?: (event: { target: { value: string } }) => void }>(node)) return undefined;
  if (node.type === 'input' && node.props.id === id) return node.props;
  let found;
  Children.forEach(node.props.children, child => { found ??= inputIn(child, id); });
  return found;
}

describe('本地配置参考模型', () => {
  it('策略基础下拉使用设备候选及真实选中值', () => {
    const status = fixtureScenarios.healthy.status;
    const draft = createConfigDraft(status);
    draft.policySourceOptions = [{ kind: 'profile', ref: 'file:custom.json', displayName: '自定义配置' }];
    draft.policySource = draft.policySourceOptions[0];
    const html = renderToStaticMarkup(<FoundationSection status={status} draft={draft} onChange={() => undefined} />);
    expect(html).toContain('<select id="nf-policy-source">');
    expect(html).toContain('<option value="profile|file:custom.json" selected="">自定义配置</option>');
    expect(html).not.toContain('name="policy-source"');
  });
  it('变更预览区分新增、删除、修改以及同数量规则替换', () => {
    const before = createConfigDraft(fixtureScenarios.healthy.status);
    expect(configChanges(before, structuredClone(before))).toEqual([]);
    before.routingRules = [{ kind: 'domain_suffix', value: 'old.example', target: 'direct' }];
    const after = structuredClone(before);
    const removed = after.providers.pop()!;
    after.providers[0].role = 'reserve';
    after.regions.push({ id: 'new', displayName: '新地区', mode: 'manual_only' });
    after.automation.subscriptionRefreshEnabled = !before.automation.subscriptionRefreshEnabled;
    after.routingRules[0].value = 'new.example';
    expect(configChanges(before, after)).toEqual(expect.arrayContaining([
      `移除机场：${removed.displayName}`, `修改机场：${before.providers[0].displayName}`, '新增地区：新地区',
      '自动运行周期已修改', '业务规则已修改：1 条 → 1 条',
    ]));
  });
  it('原生后端投影保留真实后端身份，不再提供 Nikki 订阅入口', () => {
    const status = structuredClone(fixtureScenarios.nativeInactive.status);
    const draft = createConfigDraft(status);
    expect(draft.backend).toBe('native-mihomo');
    expect(draft.backendDisplayName).toBe('NetFleet + Mihomo');
    const props = { status, draft, onChange: () => undefined };
    const providers = renderToStaticMarkup(<ProvidersSection {...props} />);
    expect(providers).toContain('管理订阅');
    expect(providers).not.toContain('/services/nikki');
    expect(renderToStaticMarkup(<SafetySection {...props} />)).toContain('NetFleet + Mihomo');
  });
  it('只从当前 status 初始化机场、地区和出口资源', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    status.regions.push({
      id: 'switzerland',
      display_name: 'CH 瑞士',
      available_provider_count: 0,
      available_node_count: 0,
      mode: 'automatic',
    }, {
      id: 'detached',
      display_name: 'ZZ 未关联地区',
      available_provider_count: 0,
      available_node_count: 1,
      mode: 'automatic',
    }, {
      id: 'paths-only',
      display_name: 'XX 路径可用',
      available_count: 2,
      available_provider_count: 1,
      available_node_count: null,
      mode: 'automatic',
    });
    const draft = createConfigDraft(status);

    expect(draft.providers.map((item) => item.displayName)).toEqual([
      'Alpha 正式机场', 'Beta 高级机场', 'Gamma 备用机场',
    ]);
    expect(draft.regions.map((item) => item.id)).not.toContain('switzerland');
    expect(draft.regions.map((item) => item.id)).not.toContain('detached');
    expect(draft.regions.map((item) => item.id)).toContain('paths-only');
    expect(draft.regions.find((item) => item.id === 'paths-only')).toMatchObject({ availablePaths: 2, availableNodes: null });
    expect(draft.regions).toHaveLength(status.regions.length - 2);
    expect(draft.egresses.map((item) => item.displayName)).toEqual(['海外加速', 'AI 出口', '流媒体出口']);
    expect(draft.egresses[1].regionIds).not.toContain('hong_kong');
    expect(configSummary(draft)).toMatchObject({ providerCount: 3, primaryCount: 2, reserveCount: 1, egressCount: 3 });
  });

  it('拦截没有主用机场和没有启用出口的草稿', () => {
    const draft = createConfigDraft(fixtureScenarios.healthy.status);
    draft.providers = draft.providers.map((provider) => ({ ...provider, role: 'reserve' }));
    draft.egresses = draft.egresses.map((egress) => ({ ...egress, enabled: false }));

    expect(validateConfigDraft(draft)).toEqual(expect.arrayContaining([
      '至少需要一个主用机场。',
      '至少启用一个出口。',
    ]));
  });

  it('优先使用设备 config projection，不从运行状态猜映射和绑定', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    const config: DeviceConfigSnapshot = {
      revision: 'a'.repeat(64), active: true, pending_apply: false,
      backend: { id: 'nikki-mihomo', display_name: 'Nikki + Mihomo', features: { config_apply: true, rule_refresh: false } },
      policy_source: { kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' },
      policy_source_options: [{ kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' }],
      recovery_profile: { ref: 'subscription:recovery', display_name: '示例恢复配置' },
      recovery_profile_options: [{ ref: 'subscription:recovery', display_name: '示例恢复配置' }],
      providers: [{ id: 'alpha', section: 'alpha-source', display_name: 'Alpha 正式机场', enabled: true, role: 'primary', billing: 'subscription', region_ids: ['japan'] }],
      provider_options: [{ id: 'alpha', section: 'alpha-source', display_name: 'Alpha 正式机场', region_ids: ['japan', 'singapore'] }],
      regions: [{ id: 'japan', flag: 'JP', display_name: '日本', display_order: 10, mode: 'automatic' }],
      region_options: [
        { id: 'japan', code: 'JP', display_name: '日本', display_order: 10 },
        { id: 'singapore', code: 'SG', display_name: '新加坡', display_order: 20 },
      ],
      services: [{ id: 'openai', display_name: 'OpenAI', business_group: 'ai-services', default_egress: 'ai', rules: [] }],
      business_groups: [{ id: 'ai-services', display_name: 'AI 服务', service_ids: ['openai'] }],
      egresses: [{ id: 'overseas', display_name: '海外加速', enabled: true, mode: 'automatic', scope: { regions: { allow: ['japan'] } }, fallback_egress: null }],
      service_overrides: {},
      routing_rules: [{ kind: 'domain_suffix', value: 'example.com', egress: 'overseas' }],
      service_probes: [],
      automation: { enabled: true, selection_interval_seconds: 1800, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200 },
      safety: { region_switch_margin_ms: 150, leaf_switch_margin_ms: 150, runtime_grace_seconds: 45, latency_url: 'https://latency.invalid', path_probe_url: 'https://path.invalid', guard_probe_url: 'https://guard.invalid' },
    };

    const draft = createConfigDraft(status, config);
    expect(draft.providers).toHaveLength(1);
    expect(draft.providers[0].section).toBe('alpha-source');
    expect(draft.providers[0].regionIds).toEqual(['japan']);
    expect(draft.regions.map((item) => item.id)).toEqual(['japan']);
    expect(draft.egresses[0]).toMatchObject({ displayName: '海外加速', fallbackEgress: null });
    expect(draft.services).toEqual([{ id: 'openai', display_name: 'OpenAI', business_group: 'ai-services', default_egress: 'ai', rules: [] }]);
    expect(draft.routingRules).toEqual([{ kind: 'domain_suffix', value: 'example.com', egress: 'overseas' }]);
    expect(desktopConfigRequest(config, draft).safety).toMatchObject({ path_probe_url: 'https://path.invalid', guard_probe_url: 'https://guard.invalid', runtime_grace_seconds: 45, block_proxy_quic: true, tailscale_bypass: true });
    const untouched = structuredClone(draft);
    const distinctForm = SafetySection({ status, draft, onChange: next => Object.assign(draft, next) });
    inputIn(distinctForm, 'nf-path-probe-url')!.onChange!({ target: { value: 'https://new-path.invalid' } });
    expect(desktopConfigRequest(config, draft).safety).toMatchObject({ path_probe_url: 'https://new-path.invalid', guard_probe_url: 'https://guard.invalid' });
    inputIn(SafetySection({ status, draft, onChange: next => Object.assign(draft, next) }), 'nf-guard-probe-url')!.onChange!({ target: { value: 'https://new-guard.invalid' } });
    expect(desktopConfigRequest(config, draft).safety).toMatchObject({ path_probe_url: 'https://new-path.invalid', guard_probe_url: 'https://new-guard.invalid' });
    const sharedConfig = { ...config, health_probes_shared: true, safety: { ...config.safety, guard_probe_url: config.safety.path_probe_url } };
    const sharedDraft = createConfigDraft(status, sharedConfig);
    const sharedForm = SafetySection({ status, draft: sharedDraft, onChange: next => Object.assign(sharedDraft, next) });
    expect(inputIn(sharedForm, 'nf-guard-probe-url')).toBeUndefined();
    inputIn(sharedForm, 'nf-path-probe-url')!.onChange!({ target: { value: 'https://shared.invalid' } });
    expect(desktopConfigRequest(sharedConfig, sharedDraft).safety).toMatchObject({ path_probe_url: 'https://shared.invalid', guard_probe_url: 'https://shared.invalid' });
    const formHtml = renderToStaticMarkup(<SafetySection status={status} draft={untouched} onChange={() => undefined} />);
    expect(formHtml).toContain('id="nf-runtime-grace" type="number" min="15" max="300" value="45"');
    expect(formHtml).toContain('id="nf-tailscale-bypass"');
    expect(formHtml).toContain('id="nf-block-proxy-quic"');
  });

  it('保留零切换门槛，并校验运行失联保护的实际秒数', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    status.selection!.region_switch_margin_ms = 0;
    status.selection!.leaf_switch_margin_ms = 0;
    const draft = createConfigDraft(status);
    expect(draft.safety.regionSwitchMarginMs).toBe(0);
    expect(draft.safety.leafSwitchMarginMs).toBe(0);
    for (const value of [14, 301, 45.5, NaN]) {
      draft.safety.runtimeGraceSeconds = value;
      expect(validateConfigDraft(draft)).toContain('运行失联保护必须为 15 至 300 秒。');
    }
    draft.safety.runtimeGraceSeconds = 45;
    expect(validateConfigDraft(draft)).not.toContain('运行失联保护必须为 15 至 300 秒。');
  });

  it('平台能力只读取 owner 声明，不从后端名称推断', () => {
    const status = structuredClone(fixtureScenarios.native.status);
    status.runtime.backend = { id: 'native-mihomo', display_name: 'NetFleet + Mihomo' };
    const withoutFeatures = createConfigDraft(status);
    expect(withoutFeatures.platformFeatures).toEqual({ configApply: false, ruleRefresh: false });
    const draft = createConfigDraft(status, {
      revision: 'a'.repeat(64), active: true, pending_apply: false,
      backend: { id: 'native-mihomo', display_name: 'NetFleet + Mihomo', features: { config_apply: true, rule_refresh: false } },
      policy_source: { kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' },
      policy_source_options: [{ kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' }],
      recovery_profile: { ref: 'subscription:recovery', display_name: '恢复配置' },
      recovery_profile_options: [], providers: [], provider_options: [], regions: [], region_options: [],
      services: [], business_groups: [], egresses: [], service_overrides: {}, service_probes: [],
      routing_rules: [],
      automation: { enabled: true, selection_interval_seconds: 1800, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200 },
      safety: { region_switch_margin_ms: 150, leaf_switch_margin_ms: 150, runtime_grace_seconds: 120, latency_url: 'https://latency.example.invalid', path_probe_url: 'https://path.example.invalid', guard_probe_url: 'https://guard.example.invalid' },
    });
    expect(draft.platformFeatures).toEqual({ configApply: true, ruleRefresh: false });
    expect(renderToStaticMarkup(<AutomationSection draft={draft} status={status} onChange={() => undefined} />)).not.toContain('定期更新分流数据');
  });

  it('支持 IPv4/IPv6 网段及直连目标，并拒绝非法网段和双重目标', () => {
    expect(validCidr('203.0.113.0/24')).toBe(true);
    expect(validCidr('2001:db8::/32')).toBe(true);
    for (const value of ['999.0.0.0/24', '203.0.113.0/33', '2001:db8::/129', 'bad:address::/64', '203.0.113.1', '127.1/8']) expect(validCidr(value)).toBe(false);
    const draft = createConfigDraft(fixtureScenarios.healthy.status);
    draft.routingRules = [{ kind: 'ip_cidr', value: '2001:db8::/32', target: 'direct' }];
    expect(validateConfigDraft(draft).some(error => error.includes('规则'))).toBe(false);
    draft.routingRules[0].egress = draft.egresses[0].id;
    expect(validateConfigDraft(draft)).toContain('每条规则需要选择一个有效出口或直连。');
  });

  it('投影、差异化并校验业务实测探针，支持 HTTPS 与 TLS 探针表单', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    const baseDraft = createConfigDraft(status);
    const nextDraft = structuredClone(baseDraft);
    nextDraft.serviceProbes = [{
      id: 'gmail-smtp',
      label: 'Gmail SMTP',
      service: 'gmail',
      enabled: true,
      mode: 'required',
      kind: 'tls',
      host: 'smtp.gmail.com',
      port: 465,
      verify_cert: true,
      timeout_ms: 5000,
    }];
    expect(validateConfigDraft(nextDraft)).toEqual([]);
    expect(configChanges(baseDraft, nextDraft)).toContain('业务实测探针已修改：0 条 → 1 条');
    const html = renderToStaticMarkup(<SafetySection status={status} draft={nextDraft} onChange={() => undefined} />);
    expect(html).toContain('业务资格探针');
    expect(html).toContain('smtp.gmail.com:465');
    nextDraft.serviceProbes[0].port = 99999;
    expect(validateConfigDraft(nextDraft)).toContain('TLS 探针 gmail-smtp 需要有效主机名和端口。');

    const layeredDraft = structuredClone(baseDraft);
    layeredDraft.builtinServiceProbes = [{
      id: 'ai-gemini', label: 'Gemini API', service: 'gemini', kind: 'http',
      default_enabled: true, default_mode: 'required', target: 'https://generativelanguage.googleapis.com/v1beta/models?key=netfleet-probe',
    }];
    layeredDraft.serviceProbes = [{ id: 'ai-gemini', label: 'Gemini API', service: 'gemini', enabled: false, mode: 'advisory', kind: 'builtin' }];
    expect(validateConfigDraft(layeredDraft)).toEqual([]);
    const layeredHtml = renderToStaticMarkup(<SafetySection status={status} draft={layeredDraft} onChange={() => undefined} />);
    expect(layeredHtml).toContain('内置业务探针');
    expect(layeredHtml).toContain('已覆写');
    expect(layeredHtml).toContain('恢复默认');
    expect(layeredHtml).toContain('自定义业务探针');

    nextDraft.serviceProbes = [{
      id: 'gateway-ssh',
      label: 'Gateway SSH',
      service: 'gmail',
      enabled: true,
      mode: 'required',
      kind: 'ssh',
      host: 'ssh.example.invalid',
      port: 22,
      timeout_ms: 5000,
    }];
    expect(validateConfigDraft(nextDraft)).toEqual([]);
    const sshHtml = renderToStaticMarkup(<SafetySection status={status} draft={nextDraft} onChange={() => undefined} />);
    expect(sshHtml).toContain('SSH');
    expect(sshHtml).toContain('ssh.example.invalid:22');
    nextDraft.serviceProbes[0].port = 0;
    expect(validateConfigDraft(nextDraft)).toContain('SSH 探针 gateway-ssh 需要有效主机名和端口。');
  });

  it('直连下载 CDN 优选全局开关与单生态三态逃生可序列化往返', () => {
    const status = structuredClone(fixtureScenarios.healthy.status);
    const config: DeviceConfigSnapshot = {
      revision: 'b'.repeat(64), active: true, pending_apply: false,
      backend: { id: 'native-mihomo', display_name: 'NetFleet + Mihomo', features: { config_apply: true, rule_refresh: false } },
      policy_source: { kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' },
      policy_source_options: [{ kind: 'bundle', ref: 'bundle:base-v2', display_name: 'NetFleet 内置基础策略' }],
      recovery_profile: { ref: 'subscription:recovery', display_name: '恢复配置' },
      recovery_profile_options: [{ ref: 'subscription:recovery', display_name: '恢复配置' }],
      providers: [{ id: 'alpha', section: 'alpha-source', display_name: 'Alpha 正式机场', enabled: true, role: 'primary', billing: 'subscription', region_ids: ['japan'] }],
      provider_options: [{ id: 'alpha', section: 'alpha-source', display_name: 'Alpha 正式机场', region_ids: ['japan'] }],
      regions: [{ id: 'japan', flag: 'JP', display_name: '日本', display_order: 10, mode: 'automatic' }],
      region_options: [{ id: 'japan', code: 'JP', display_name: '日本', display_order: 10 }],
      services: [
        { id: 'xbox', display_name: 'Xbox', business_group: 'direct', default_egress: 'direct', rules: [] },
        { id: 'steam', display_name: 'Steam', business_group: 'direct', default_egress: 'direct', rules: [] },
      ],
      business_groups: [{ id: 'direct', display_name: '默认直连', service_ids: ['xbox', 'steam'] }],
      egresses: [{ id: 'overseas', display_name: '海外加速', enabled: true, mode: 'automatic', scope: { regions: { allow: ['japan'] } }, fallback_egress: null }],
      service_overrides: { xbox: { target: 'direct', direct_mode: 'plain' }, steam: { egress: 'overseas' } },
      routing_rules: [],
      service_probes: [],
      automation: { enabled: true, selection_interval_seconds: 1800, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200 },
      safety: { region_switch_margin_ms: 150, leaf_switch_margin_ms: 150, runtime_grace_seconds: 45, latency_url: 'https://latency.invalid', path_probe_url: 'https://path.invalid', guard_probe_url: 'https://guard.invalid', direct_cdn_opt: false },
    };
    const draft = createConfigDraft(status, config);
    expect(draft.safety.directCdnOpt).toBe(false);
    const safetyHtml = renderToStaticMarkup(<SafetySection status={status} draft={draft} onChange={() => undefined} />);
    expect(safetyHtml).toContain('id="nf-direct-cdn-opt"');
    const req = desktopConfigRequest(config, draft);
    expect(req.safety).toMatchObject({ direct_cdn_opt: false });
    expect(req.service_overrides).toEqual({
      xbox: { target: 'direct', direct_mode: 'plain' },
      steam: { egress: 'overseas' },
    });
  });
});
