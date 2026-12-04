import type { BuiltinServiceProbeConfig, CustomServiceConfig, CustomServiceRule, DeviceConfigSnapshot, ServiceProbeConfig, StatusSnapshot } from '../types';

export type ConfigSectionId = 'foundation' | 'network' | 'providers' | 'regions' | 'exits' | 'routing' | 'automation' | 'safety' | 'files';

export interface ProviderDraft {
  id: string;
  displayName: string;
  section: string;
  enabled: boolean;
  role: 'primary' | 'reserve';
  billing: 'subscription' | 'buyout';
  availableRegions?: number | null;
  availableNodes?: number | null;
  availablePaths?: number | null;
  regionIds: string[];
}

export interface ProviderOption { id: string; section: string; displayName: string; regionIds: string[] }

export interface RegionDraft {
  id: string;
  displayName: string;
  mode: 'automatic' | 'manual_only';
  availableProviders?: number | null;
  availableNodes?: number | null;
  availablePaths?: number | null;
  flag?: string | null;
  displayOrder?: number | null;
}

export interface RegionOption { id: string; code: string; displayName: string; displayOrder: number }

export interface EgressDraft {
  id: string;
  displayName: string;
  displayOrder?: number;
  enabled: boolean;
  mode: 'automatic' | 'manual';
  manualRegion?: string;
  temporary?: boolean;
  expiresAt?: number | null;
  regionIds: string[];
  fallbackEgress?: string | null;
  scope?: DeviceConfigSnapshot["egresses"][number]["scope"];
  regionSwitchMarginMs?: number;
  leafSwitchMarginMs?: number;
}

export interface RoutingRuleDraft { kind: 'domain_suffix' | 'ip_cidr'; value: string; egress?: string; target?: 'direct' }
export interface ServiceOverrideDraft {
  service: string;
  egress?: string;
  target?: 'direct';
  direct_mode?: 'smart' | 'plain';
  base_trunk?: 'direct' | 'overseas';
  temporary?: boolean;
  expires_at?: number | null;
  extra_rules?: CustomServiceRule[];
}

export interface ConfigDraft {
  backend: string;
  backendDisplayName: string;
  platformFeatures: {
    configApply: boolean;
    ruleRefresh: boolean;
  };
  policySource: { kind: 'bundle' | 'profile'; ref: string; displayName: string };
  policySourceOptions: Array<{ kind: 'bundle' | 'profile'; ref: string; displayName: string }>;
  services: DeviceConfigSnapshot['services'];
  customServices: CustomServiceConfig[];
  businessGroups: DeviceConfigSnapshot['business_groups'];
  recoveryProfile: { ref: string; displayName: string };
  recoveryProfileOptions: Array<{ ref: string; displayName: string }>;
  providers: ProviderDraft[];
  providerOptions: ProviderOption[];
  regions: RegionDraft[];
  regionOptions: RegionOption[];
  egresses: EgressDraft[];
  serviceOverrides: ServiceOverrideDraft[];
  routingRules: RoutingRuleDraft[];
  serviceProbes: ServiceProbeConfig[];
  builtinServiceProbes?: BuiltinServiceProbeConfig[];
  automation: {
    enabled: boolean;
    selectionIntervalSeconds: number;
    subscriptionRefreshEnabled: boolean;
    subscriptionRefreshIntervalSeconds: number;
    ruleRefreshEnabled?: boolean;
    ruleRefreshIntervalSeconds?: number;
  };
  safety: {
    regionSwitchMarginMs: number;
    leafSwitchMarginMs: number;
    runtimeGraceSeconds: number;
    healthcheckIntervalSeconds?: number;
    latencyUrl: string;
    pathProbeUrl: string;
    guardProbeUrl: string;
    sharedHealthProbe: boolean;
    blockProxyQuic: boolean;
    tailscaleBypass: boolean;
    directCdnOpt: boolean;
  };
}

export function configChanges(before: ConfigDraft, after: ConfigDraft): string[] {
  const result: string[] = [];
  const different = (left: unknown, right: unknown) => JSON.stringify(left) !== JSON.stringify(right);
  for (const [key, label] of [['policySource', '策略基础'], ['recoveryProfile', '退出与故障恢复'], ['automation', '自动运行周期'], ['safety', '安全与探针']] as const) {
    if (different(before[key], after[key])) result.push(`${label}已修改`);
  }
  for (const [key, label] of [['providers', '机场'], ['regions', '地区'], ['egresses', '出口']] as const) {
    const previous = new Map(before[key].map(item => [item.id, item]));
    const next = new Map(after[key].map(item => [item.id, item]));
    for (const [id, item] of previous) if (!next.has(id)) result.push(`移除${label}：${item.displayName}`);
    for (const [id, item] of next) {
      if (!previous.has(id)) result.push(`新增${label}：${item.displayName}`);
      else if (different(previous.get(id), item)) result.push(`修改${label}：${item.displayName}`);
    }
  }
  if (different(before.routingRules, after.routingRules)) result.push(`业务规则已修改：${before.routingRules.length} 条 → ${after.routingRules.length} 条`);
  if (different(before.customServices, after.customServices)) result.push(`自建业务卡片已修改：${before.customServices.length} 项 → ${after.customServices.length} 项`);
  if (different(before.serviceOverrides, after.serviceOverrides)) result.push('服务出口已修改');
  if (different(before.serviceProbes, after.serviceProbes)) result.push(`业务实测探针已修改：${before.serviceProbes.length} 条 → ${after.serviceProbes.length} 条`);
  if (different(before.platformFeatures, after.platformFeatures)) result.push('平台能力已修改');
  return result;
}

const providerRole = (value: string): ProviderDraft['role'] => value === 'reserve' ? 'reserve' : 'primary';
const providerBilling = (value: string): ProviderDraft['billing'] => value === 'buyout' ? 'buyout' : 'subscription';
const regionMode = (value: string): RegionDraft['mode'] => value === 'manual_only' ? 'manual_only' : 'automatic';
const egressMode = (value: string): EgressDraft['mode'] => value === 'manual' ? 'manual' : 'automatic';

export function createConfigDraft(status: StatusSnapshot, config?: DeviceConfigSnapshot): ConfigDraft {
  const automation = status.selection?.automation;
  const features = config?.backend.features ?? status.runtime.backend?.features;
  const platformFeatures = {
    configApply: features?.config_apply === true,
    ruleRefresh: features?.rule_refresh === true,
  };
  if (config) return {
    backend: config.backend.id,
    backendDisplayName: config.backend.display_name,
    platformFeatures,
    policySource: { kind: config.policy_source.kind, ref: config.policy_source.ref, displayName: config.policy_source.display_name },
    policySourceOptions: config.policy_source_options.map((item) => ({ kind: item.kind, ref: item.ref, displayName: item.display_name })),
    services: config.services.map(item => ({ ...item, rules: item.rules.slice() })),
    customServices: (config.custom_services ?? []).map(item => ({ ...item, rules: item.rules.map(rule => ({ ...rule })) })),
    businessGroups: config.business_groups.map(item => ({ ...item, service_ids: item.service_ids.slice() })),
    recoveryProfile: { ref: config.recovery_profile.ref, displayName: config.recovery_profile.display_name },
    recoveryProfileOptions: config.recovery_profile_options.map((item) => ({ ref: item.ref, displayName: item.display_name })),
    providers: config.providers.map((provider) => ({
      id: provider.id, section: provider.section, displayName: provider.display_name, enabled: provider.enabled,
      role: provider.role, billing: provider.billing, regionIds: provider.region_ids.slice(),
      availableRegions: status.providers.find((item) => item.id === provider.id)?.available_region_count,
      availableNodes: status.providers.find((item) => item.id === provider.id)?.available_node_count,
      availablePaths: status.providers.find((item) => item.id === provider.id)?.available_count,
    })),
    providerOptions: config.provider_options.map((item) => ({ id: item.id, section: item.section, displayName: item.display_name, regionIds: item.region_ids.slice() })),
    regions: config.regions.map((region) => ({
      id: region.id, displayName: region.display_name, flag: region.flag, displayOrder: region.display_order,
      mode: region.mode,
      availableProviders: status.regions.find((item) => item.id === region.id)?.available_provider_count,
      availableNodes: status.regions.find((item) => item.id === region.id)?.available_node_count,
      availablePaths: status.regions.find((item) => item.id === region.id)?.available_count,
    })),
    regionOptions: config.region_options.map((item) => ({ id: item.id, code: item.code, displayName: item.display_name, displayOrder: item.display_order })),
    egresses: config.egresses.map((egress) => {
      const excluded = egress.scope?.regions?.exclude || [];
      const allowed = egress.scope?.regions?.allow;
      const allIds = config.regions.map(item => item.id);
      const regionIds = allowed ? allowed.slice() : allIds.filter(id => !excluded.includes(id));
      return {
        id: egress.id, displayName: egress.display_name, displayOrder: egress.display_order, enabled: egress.enabled, mode: egress.mode,
        manualRegion: egress.manual_region, temporary: egress.temporary, expiresAt: egress.expires_at,
        regionIds,
        scope: egress.scope, fallbackEgress: egress.fallback_egress,
        regionSwitchMarginMs: egress.region_switch_margin_ms, leafSwitchMarginMs: egress.leaf_switch_margin_ms,
      };
    }),
    serviceOverrides: Object.entries(config.service_overrides).map(([service, value]) => ({
      service,
      ...value,
      ...(value.extra_rules ? { extra_rules: value.extra_rules.map(rule => ({ ...rule })) } : {}),
    })),
    routingRules: config.routing_rules.map((item) => ({ ...item })),
    serviceProbes: (config.service_probes ?? []).map((item) => ({
      ...item,
      ...(Array.isArray(item.expected_status) ? { expected_status: item.expected_status.slice() } : {}),
    })),
    builtinServiceProbes: (config.builtin_service_probes ?? []).map((item) => ({ ...item })),
    automation: {
      enabled: config.automation.enabled,
      selectionIntervalSeconds: config.automation.selection_interval_seconds,
      subscriptionRefreshEnabled: config.automation.subscription_refresh_enabled,
      subscriptionRefreshIntervalSeconds: config.automation.subscription_refresh_interval_seconds,
      ruleRefreshEnabled: config.automation.rule_refresh_enabled ?? false,
      ruleRefreshIntervalSeconds: config.automation.rule_refresh_interval_seconds ?? 604800,
    },
    safety: {
      regionSwitchMarginMs: config.safety.region_switch_margin_ms,
      leafSwitchMarginMs: config.safety.leaf_switch_margin_ms,
      runtimeGraceSeconds: config.safety.runtime_grace_seconds,
      healthcheckIntervalSeconds: config.safety.healthcheck_interval_seconds,
      latencyUrl: config.safety.latency_url,
      pathProbeUrl: config.safety.path_probe_url,
      guardProbeUrl: config.safety.guard_probe_url,
      sharedHealthProbe: config.health_probes_shared === true,
      blockProxyQuic: config.safety.block_proxy_quic !== false,
      tailscaleBypass: config.safety.tailscale_bypass !== false,
      directCdnOpt: config.safety.direct_cdn_opt !== false,
    },
  };
  const visibleRegions = status.regions.filter((region) => (
    (region.available_count ?? 0) > 0 && (region.available_provider_count ?? 0) > 0
  ));
  return {
    backend: status.runtime.backend?.id || 'nikki-mihomo',
    backendDisplayName: status.runtime.backend?.display_name || 'Nikki + Mihomo',
    platformFeatures,
    policySource: { kind: status.policy_source?.kind === 'profile' ? 'profile' : 'bundle', ref: status.policy_source?.ref || 'bundle:base-v2', displayName: status.policy_source?.kind === 'profile' ? '沿用当前配置' : 'NetFleet 内置基础策略' },
    policySourceOptions: [{ kind: status.policy_source?.kind === 'profile' ? 'profile' : 'bundle', ref: status.policy_source?.ref || 'bundle:base-v2', displayName: status.policy_source?.kind === 'profile' ? '沿用当前配置' : 'NetFleet 内置基础策略' }],
    services: status.services.map(item => ({ id: item.id, display_name: item.display_name || item.id, business_group: item.business_group, default_egress: item.egress_id, rules: [] })),
    customServices: (status.custom_services ?? []).map(item => ({ ...item, rules: item.rules.map(rule => ({ ...rule })) })),
    businessGroups: status.business_groups.map(item => ({ ...item, service_ids: item.service_ids.slice() })),
    recoveryProfile: { ref: status.recovery_profile || '', displayName: status.recovery_profile_display_name || '当前原生配置' },
    recoveryProfileOptions: [{ ref: status.recovery_profile || '', displayName: status.recovery_profile_display_name || '当前原生配置' }],
    providers: status.providers.map((provider) => ({
      id: provider.id,
      section: provider.subscription_section || provider.id,
      displayName: provider.display_name || provider.id,
      enabled: true,
      role: providerRole(provider.role),
      billing: providerBilling(provider.billing),
      availableRegions: provider.available_region_count,
      availableNodes: provider.available_node_count,
      availablePaths: provider.available_count,
      regionIds: visibleRegions.map((region) => region.id),
    })),
    providerOptions: status.subscriptions?.map((item) => ({ id: item.section, section: item.section, displayName: item.display_name || item.section, regionIds: visibleRegions.map((region) => region.id) })) || [],
    regions: visibleRegions
      .map((region) => ({
        id: region.id,
        displayName: region.display_name || region.id,
        mode: regionMode(region.mode),
        availableProviders: region.available_provider_count,
        availableNodes: region.available_node_count,
        availablePaths: region.available_count,
        flag: null,
      })),
    regionOptions: visibleRegions.map((region, index) => ({ id: region.id, code: region.display_name?.slice(0, 2) || '', displayName: region.display_name || region.id, displayOrder: (index + 1) * 10 })),
    egresses: status.egresses.map((egress) => ({
      id: egress.id,
      displayName: egress.display_name || egress.id,
      displayOrder: egress.display_order,
      enabled: egress.enabled,
      mode: egressMode(egress.mode),
      temporary: egress.temporary,
      expiresAt: egress.expires_at,
      regionIds: visibleRegions.map((region) => region.id).filter((id) => !((egress.scope?.regions as { exclude?: string[] } | undefined)?.exclude || []).includes(id)),
      scope: egress.scope as EgressDraft['scope'],
      fallbackEgress: egress.fallback_egress,
      regionSwitchMarginMs: egress.region_switch_margin_ms,
      leafSwitchMarginMs: egress.leaf_switch_margin_ms,
    })),
    serviceOverrides: [],
    routingRules: [],
    serviceProbes: [],
    builtinServiceProbes: [],
    automation: {
      enabled: automation?.enabled !== false,
      selectionIntervalSeconds: automation?.selection_interval_seconds || 1800,
      subscriptionRefreshEnabled: automation?.subscription_refresh_enabled !== false,
      subscriptionRefreshIntervalSeconds: automation?.subscription_refresh_interval_seconds || 43200,
      ruleRefreshEnabled: automation?.rule_refresh_enabled ?? false,
      ruleRefreshIntervalSeconds: automation?.rule_refresh_interval_seconds ?? 604800,
    },
    safety: {
      regionSwitchMarginMs: status.selection?.region_switch_margin_ms ?? 150,
      leafSwitchMarginMs: status.selection?.leaf_switch_margin_ms ?? 150,
      runtimeGraceSeconds: automation?.runtime_grace_seconds || 120,
      latencyUrl: 'https://www.gstatic.com/generate_204',
      pathProbeUrl: 'https://www.cloudflare.com/robots.txt',
      guardProbeUrl: 'https://www.cloudflare.com/robots.txt',
      sharedHealthProbe: true,
      blockProxyQuic: true,
      tailscaleBypass: true,
      directCdnOpt: true,
    },
  };
}

export function validateConfigDraft(draft: ConfigDraft): string[] {
  const errors: string[] = [];
  const enabledProviders = draft.providers.filter((provider) => provider.enabled);
  if (!draft.recoveryProfile.ref.trim()) errors.push('请选择退出与故障恢复使用的原生配置。');
  if (enabledProviders.length === 0) errors.push('至少选择一个参与 NetFleet 的机场。');
  if (!enabledProviders.some((provider) => provider.role === 'primary')) errors.push('至少需要一个主用机场。');
  if (!draft.egresses.some((egress) => egress.enabled)) errors.push('至少启用一个出口。');
  if (draft.routingRules.some((rule) => rule.kind === 'domain_suffix' && (!/^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])$/.test(rule.value) || !rule.value.includes('.')))) errors.push('域名规则必须是纯域名后缀。');
  if (draft.routingRules.some((rule) => rule.kind === 'ip_cidr' && !validCidr(rule.value))) errors.push('IP 规则必须是有效的 IPv4 或 IPv6 CIDR。');
  if (draft.routingRules.some((rule) => rule.target === 'direct' ? Boolean(rule.egress) : !draft.egresses.some((item) => item.id === rule.egress))) errors.push('每条规则需要选择一个有效出口或直连。');
  for (const cs of draft.customServices) {
    if (!/^[a-z0-9][a-z0-9-]{0,47}$/.test(cs.id) || ['direct', 'overseas', 'disney'].includes(cs.id)) errors.push(`自建卡片 ID 无效：${cs.id || '空'}`);
    if (!cs.display_name.trim() || !cs.rules.length) errors.push(`自建卡片 ${cs.id} 需要显示名称与至少一条规则。`);
    if (cs.rules.some(rule => rule.kind === 'domain_suffix' ? (!/^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])$/.test(rule.value) || !rule.value.includes('.')) : !validCidr(rule.value))) {
      errors.push(`自建卡片 ${cs.display_name || cs.id} 包含格式无效的域名后缀或 CIDR。`);
    }
  }
  if (draft.serviceProbes.length > 16) errors.push('最多支持 16 条业务实测探针。');
  const probeIds = new Set<string>();
  for (const probe of draft.serviceProbes) {
    if (!/^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(probe.id) || probeIds.has(probe.id)) errors.push(`探针 ID 无效或重复：${probe.id || '空'}`);
    probeIds.add(probe.id);
    if (!draft.services.some((item) => item.id === probe.service) && !draft.customServices.some((item) => item.id === probe.service)) errors.push(`探针 ${probe.id} 必须关联有效服务。`);
    if (probe.kind === 'http') {
      if (!probe.url?.startsWith('https://')) errors.push(`HTTPS 探针 ${probe.id} 必须使用 https:// 地址。`);
      const codes = Array.isArray(probe.expected_status) ? probe.expected_status : [probe.expected_status];
      if (!codes.length || codes.some((code) => !Number.isInteger(code) || Number(code) < 100 || Number(code) > 599)) errors.push(`探针 ${probe.id} 预期状态码无效。`);
    } else if (probe.kind === 'tls') {
      if (!probe.host?.trim() || !Number.isInteger(probe.port) || Number(probe.port) < 1 || Number(probe.port) > 65535) errors.push(`TLS 探针 ${probe.id} 需要有效主机名和端口。`);
    } else if (probe.kind === 'ssh') {
      if (!probe.host?.trim() || !Number.isInteger(probe.port) || Number(probe.port) < 1 || Number(probe.port) > 65535) errors.push(`SSH 探针 ${probe.id} 需要有效主机名和端口。`);
    }
  }
  if (draft.regions.some((region) => !region.displayName.trim())) errors.push('地区显示名称不能为空。');
  if (draft.automation.enabled && draft.automation.selectionIntervalSeconds < 300) errors.push('周期选优不能短于 5 分钟。');
  if (draft.safety.regionSwitchMarginMs < 0 || draft.safety.leafSwitchMarginMs < 0) errors.push('切换门槛不能为负数。');
  if (!draft.safety.latencyUrl.startsWith('https://')) errors.push('测速地址必须使用 HTTPS。');
  if (!draft.safety.pathProbeUrl.startsWith('https://')) errors.push('代理路径检查地址必须使用 HTTPS。');
  if (!draft.safety.guardProbeUrl.startsWith('https://')) errors.push('最终保护地址必须使用 HTTPS。');
  if (draft.safety.sharedHealthProbe && draft.safety.pathProbeUrl !== draft.safety.guardProbeUrl) errors.push('共用健康探针的两个地址必须一致。');
  if (!Number.isInteger(draft.safety.runtimeGraceSeconds) || draft.safety.runtimeGraceSeconds < 15 || draft.safety.runtimeGraceSeconds > 300) errors.push('运行失联保护必须为 15 至 300 秒。');
  return errors;
}

export function validCidr(value: string): boolean {
  const [address, prefix, extra] = value.split('/');
  if (extra !== undefined || prefix === undefined || !/^\d+$/.test(prefix)) return false;
  const length = Number(prefix);
  if (address.includes(':')) {
    if (length > 128 || address.includes('%')) return false;
    try { return new URL(`http://[${address}]/`).hostname.startsWith('['); }
    catch { return false; }
  }
  return length <= 32 && address.split('.').length === 4 && address.split('.').every((part) => /^(0|[1-9]\d{0,2})$/.test(part) && Number(part) <= 255);
}

export function configSummary(draft: ConfigDraft) {
  return {
    providerCount: draft.providers.filter((provider) => provider.enabled).length,
    primaryCount: draft.providers.filter((provider) => provider.enabled && provider.role === 'primary').length,
    reserveCount: draft.providers.filter((provider) => provider.enabled && provider.role === 'reserve').length,
    automaticRegionCount: draft.regions.filter((region) => region.mode === 'automatic').length,
    egressCount: draft.egresses.filter((egress) => egress.enabled).length,
  };
}
