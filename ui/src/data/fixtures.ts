import type { EventsSnapshot, StatusSnapshot } from '../types';

const gib = (value: number) => value * 1024 * 1024 * 1024;

const passed = (probeId: string, service: string, country?: string) => ({
  state: 'passed' as const,
  probe_ids: [probeId],
  sampled_at: 1788146100,
  results: [{
    id: probeId,
    service,
    mode: 'required',
    kind: service === 'disney-plus' ? 'disney_region' as const : 'http' as const,
    ok: true,
    delay_ms: 184,
    eligibility: country ? 'supported' as const : undefined,
    country: country || null,
  }],
});

const healthy: StatusSnapshot = {
  active: true,
  policy_enabled: true,
  profile: 'file:opl-netfleet/mvp.json',
  policy_source: { kind: 'profile', ref: 'subscription:source' },
  recovery_profile: 'subscription:recovery',
  recovery_profile_display_name: '示例恢复配置',
  runtime: {
    backend: { id: 'nikki-mihomo', display_name: 'Nikki + Mihomo', features: { config_apply: true, rule_refresh: false } },
    mihomo_running: true,
    backend_enabled: true,
    netfleet_present: true,
    controller_available: true,
    lan_runtime: {
      transparent_proxy_ready: true,
      dns_ready: true,
      dashboard_lan_ready: true,
      allow_lan: true,
      api_listen: '0.0.0.0:9090',
      dns_enabled: true,
      dns_listen: '[::]:1053',
      dns_tcp_wildcard: true,
      dns_udp_wildcard: true,
      dns_hijack_rule_present: true,
      dns_query_ok: true,
      tproxy_tcp_wildcard: true,
      tproxy_udp_wildcard: true,
      tproxy_rule_present: true,
      controller_wildcard: true,
    },
    supervisor: { installed: true, enabled: true, running: true },
  },
  selection: {
    automatic_egress_ids: ['overseas', 'ai', 'streaming'],
    paused_egress_ids: [],
    automation_paused: false,
    region_switch_margin_ms: 150,
    leaf_switch_margin_ms: 150,
    automation: { enabled: true, selection_interval_seconds: 1800, poll_interval_seconds: 15, startup_grace_seconds: 120, runtime_grace_seconds: 45, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200 },
  },
  subscription_refresh: {
    enabled: true, interval_seconds: 43200, provider_count: 3, last_run_at: 1788146100, last_success_at: 1788146100, next_run_at: 1788189300,
    last_result: 'unchanged', last_ok: true, last_changed_count: 0, last_failed_count: 0, last_reloaded: false,
  },
  subscriptions: [
    { section: 'alpha-source', ref: 'subscription:alpha-source', display_name: 'Alpha 正式机场', cache_present: true, cache_sha256: 'a'.repeat(64), node_count: 48, quota: { state: 'available', remaining_bytes: gib(812.6) }, last_attempt: 1788146100, last_success: 1788146100, last_result: 'unchanged' },
    { section: 'beta-source', ref: 'subscription:beta-source', display_name: 'Beta 高级机场', cache_present: true, cache_sha256: 'b'.repeat(64), node_count: 34, quota: { state: 'available', remaining_bytes: gib(526.3) }, last_attempt: 1788146100, last_success: 1788146100, last_result: 'updated' },
    { section: 'gamma-source', ref: 'subscription:gamma-source', display_name: 'Gamma 备用机场', cache_present: true, cache_sha256: 'c'.repeat(64), node_count: 21, quota: { state: 'unknown' }, last_attempt: null, last_success: null, last_result: null },
  ],
  egresses: [
    {
      id: 'overseas', display_name: '海外加速', display_order: 10, enabled: true, mode: 'automatic',
      route_unit_ids: ['ru-overseas'], default_route_unit_id: 'ru-overseas', fallback_egress: null,
      state: 'normal', data_path: 'preferred', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas',
      selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary',
      user_mode: 'automatic', selectable_regions: ['japan', 'singapore', 'hong_kong', 'taiwan', 'united_states'], delay_ms: 78,
    },
    {
      id: 'ai', display_name: 'AI 出口', display_order: 20, enabled: true, mode: 'automatic', fallback_egress: 'overseas', scope: { regions: { exclude: ['hong_kong'] } },
      route_unit_ids: ['ru-ai'], default_route_unit_id: 'ru-ai', state: 'normal', data_path: 'preferred',
      selected_egress_id: 'ai', selected_route_unit_id: 'ru-ai', selected_group: 'AI-OUTBOUND', selected_leaf: 'SG-Singapore-01',
      provider_id: 'beta', region_id: 'singapore', role: 'primary', user_mode: 'automatic',
      selectable_regions: ['japan', 'singapore', 'taiwan', 'united_states'], delay_ms: 102,
    },
    {
      id: 'streaming', display_name: '流媒体出口', display_order: 30, enabled: true, mode: 'automatic', fallback_egress: 'overseas',
      route_unit_ids: ['ru-streaming'], default_route_unit_id: 'ru-streaming', state: 'normal', data_path: 'preferred',
      selected_egress_id: 'streaming', selected_route_unit_id: 'ru-streaming', selected_group: 'STREAMING-OUTBOUND', selected_leaf: 'US-LosAngeles-01',
      provider_id: 'gamma', region_id: 'united_states', role: 'reserve', user_mode: 'automatic',
      selectable_regions: ['japan', 'singapore', 'taiwan', 'united_states'], delay_ms: 168,
    },
  ],
  route_units: [
    { id: 'ru-overseas', egress_id: 'overseas', name: '海外加速', required_probe_ids: [], service_ids: ['google', 'gmail', 'drive', 'youtube'], state: 'normal', data_path: 'preferred', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null }, delay_ms: 78 },
    { id: 'ru-ai', egress_id: 'ai', name: 'AI 出口', required_probe_ids: ['openai-https'], service_ids: ['openai', 'claude', 'gemini'], state: 'normal', data_path: 'preferred', selected_group: 'AI-OUTBOUND', selected_leaf: 'SG-Singapore-01', provider_id: 'beta', region_id: 'singapore', role: 'primary', fallback_route_unit_id: 'ru-overseas', qualification: passed('openai-https', 'openai'), delay_ms: 102 },
    { id: 'ru-streaming', egress_id: 'streaming', name: '流媒体出口', required_probe_ids: ['disney-plus-region', 'netflix-region'], service_ids: ['disney-plus', 'netflix'], state: 'normal', data_path: 'preferred', selected_group: 'STREAMING-OUTBOUND', selected_leaf: 'US-LosAngeles-01', provider_id: 'gamma', region_id: 'united_states', role: 'reserve', fallback_route_unit_id: 'ru-overseas', qualification: passed('disney-plus-region', 'disney-plus', 'US'), delay_ms: 168 },
  ],
  services: [
    { id: 'google', display_name: 'Google', business_group: 'overseas-services', egress_id: 'overseas', route_unit_id: 'ru-overseas', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'gmail', display_name: 'Gmail', business_group: 'overseas-services', egress_id: 'overseas', route_unit_id: 'ru-overseas', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'drive', display_name: 'Google Drive', business_group: 'overseas-services', egress_id: 'overseas', route_unit_id: 'ru-overseas', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'youtube', display_name: 'YouTube', business_group: 'overseas-services', egress_id: 'overseas', route_unit_id: 'ru-overseas', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'openai', display_name: 'OpenAI', business_group: 'ai-services', egress_id: 'ai', route_unit_id: 'ru-ai', probe_ids: ['openai-https'], state: 'normal', data_path: 'preferred', selected_egress_id: 'ai', selected_route_unit_id: 'ru-ai', selected_group: 'AI-OUTBOUND', selected_leaf: 'SG-Singapore-01', provider_id: 'beta', region_id: 'singapore', role: 'primary', qualification: passed('openai-https', 'openai') },
    { id: 'claude', display_name: 'Claude', business_group: 'ai-services', egress_id: 'ai', route_unit_id: 'ru-ai', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'ai', selected_route_unit_id: 'ru-ai', selected_group: 'AI-OUTBOUND', selected_leaf: 'SG-Singapore-01', provider_id: 'beta', region_id: 'singapore', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'gemini', display_name: 'Gemini', business_group: 'ai-services', egress_id: 'ai', route_unit_id: 'ru-ai', probe_ids: [], state: 'normal', data_path: 'preferred', selected_egress_id: 'ai', selected_route_unit_id: 'ru-ai', selected_group: 'AI-OUTBOUND', selected_leaf: 'SG-Singapore-01', provider_id: 'beta', region_id: 'singapore', role: 'primary', qualification: { state: 'not_required', probe_ids: [], results: [], sampled_at: null } },
    { id: 'disney-plus', display_name: 'Disney+', business_group: 'streaming-services', egress_id: 'streaming', route_unit_id: 'ru-streaming', probe_ids: ['disney-plus-region'], state: 'normal', data_path: 'preferred', selected_egress_id: 'streaming', selected_route_unit_id: 'ru-streaming', selected_group: 'STREAMING-OUTBOUND', selected_leaf: 'US-LosAngeles-01', provider_id: 'gamma', region_id: 'united_states', role: 'reserve', qualification: passed('disney-plus-region', 'disney-plus', 'US') },
    { id: 'netflix', display_name: 'Netflix', business_group: 'streaming-services', egress_id: 'streaming', route_unit_id: 'ru-streaming', probe_ids: ['netflix-region'], state: 'normal', data_path: 'preferred', selected_egress_id: 'streaming', selected_route_unit_id: 'ru-streaming', selected_group: 'STREAMING-OUTBOUND', selected_leaf: 'US-LosAngeles-01', provider_id: 'gamma', region_id: 'united_states', role: 'reserve', qualification: passed('netflix-region', 'netflix', 'US') },
  ],
  business_groups: [
    { id: 'overseas-services', display_name: '海外基础服务', display_order: 10, service_ids: ['google', 'gmail', 'drive', 'youtube'] },
    { id: 'ai-services', display_name: 'AI 服务', display_order: 20, service_ids: ['openai', 'claude', 'gemini'] },
    { id: 'streaming-services', display_name: '流媒体', display_order: 30, service_ids: ['disney-plus', 'netflix'] },
  ],
  providers: [
    { id: 'alpha', display_name: 'Alpha 正式机场', subscription_section: 'alpha-source', role: 'primary', billing: 'subscription', selected: true, available_region_count: 4, region_count: 5, available_node_count: 42, node_count: 46, node_count_known: true, available_count: 18, candidate_count: 20, best_delay_ms: 78, last_best_delay_ms: 78, average_best_delay_ms: 84, delay_sample_count: 24, quota: { state: 'available', remaining_bytes: gib(812.6) } },
    { id: 'beta', display_name: 'Beta 高级机场', subscription_section: 'beta-source', role: 'primary', billing: 'subscription', selected: true, available_region_count: 5, region_count: 5, available_node_count: 31, node_count: 34, node_count_known: true, available_count: 16, candidate_count: 18, best_delay_ms: 102, last_best_delay_ms: 102, average_best_delay_ms: 118, delay_sample_count: 24, quota: { state: 'available', remaining_bytes: gib(526.3) } },
    { id: 'gamma', display_name: 'Gamma 备用机场', subscription_section: 'gamma-source', role: 'reserve', billing: 'buyout', selected: true, available_region_count: 3, region_count: 4, available_node_count: 14, node_count: 19, node_count_known: true, available_count: 8, candidate_count: 12, best_delay_ms: 168, last_best_delay_ms: 168, average_best_delay_ms: 168, delay_sample_count: 1, quota: { state: 'unknown' } },
  ],
  regions: [
    { id: 'japan', display_name: '🇯🇵 日本', mode: 'automatic', selected: true, available_provider_count: 2, provider_count: 3, available_count: 4, available_node_count: 11, node_count: 13, last_best_delay_ms: 78, average_best_delay_ms: 84, delay_sample_count: 24 },
    { id: 'singapore', display_name: '🇸🇬 新加坡', mode: 'automatic', selected: true, available_provider_count: 2, provider_count: 2, available_count: 4, available_node_count: 8, node_count: 9, last_best_delay_ms: 102, average_best_delay_ms: 118, delay_sample_count: 24 },
    { id: 'hong_kong', display_name: '🇭🇰 香港', mode: 'automatic', available_provider_count: 2, provider_count: 2, available_count: 3, available_node_count: 7, node_count: 8, last_best_delay_ms: 92, average_best_delay_ms: 101, delay_sample_count: 24 },
    { id: 'taiwan', display_name: '🇹🇼 台湾', mode: 'automatic', available_provider_count: 2, provider_count: 2, available_count: 2, available_node_count: 5, node_count: 6, last_best_delay_ms: 96, average_best_delay_ms: 96, delay_sample_count: 1 },
    { id: 'united_states', display_name: '🇺🇸 美国', mode: 'automatic', available_provider_count: 3, provider_count: 3, available_count: 2, available_node_count: 9, node_count: 12, last_best_delay_ms: 168, average_best_delay_ms: 176, delay_sample_count: 24 },
  ],
  actions: { can_enable: false, can_select_auto: true, can_refresh: true, can_disable: true },
};

const events: EventsSnapshot = {
  display_names: {
    egresses: { overseas: '海外加速', ai: 'AI 出口', streaming: '流媒体出口' },
    services: { google: 'Google', gmail: 'Gmail', drive: 'Google Drive', youtube: 'YouTube', openai: 'OpenAI', claude: 'Claude', gemini: 'Gemini', 'disney-plus': 'Disney+', netflix: 'Netflix' },
    business_groups: { 'overseas-services': '海外基础服务', 'ai-services': 'AI 服务', 'streaming-services': '流媒体' },
    providers: { alpha: 'Alpha 正式机场', beta: 'Beta 高级机场', gamma: 'Gamma 备用机场' },
    regions: { japan: '🇯🇵 日本', singapore: '🇸🇬 新加坡', hong_kong: '🇭🇰 香港', taiwan: '🇹🇼 台湾', united_states: '🇺🇸 美国' },
  },
  events: [
    { at: 1788144300, action: 'enable', initiator: 'luci', egress_id: 'overseas', region_id: 'japan', provider_id: 'alpha', leaf: 'JP-Tokyo-02', delay_ms: 78, reason: 'fastest_eligible' },
    { at: 1788146100, action: 'select', trigger: 'scheduled', initiator: 'supervisor', egress_id: 'overseas', region_id: 'japan', provider_id: 'alpha', leaf: 'JP-Tokyo-02', delay_ms: 78, reason: 'current_region_fastest' },
    { at: 1788146101, action: 'select', trigger: 'scheduled', initiator: 'supervisor', egress_id: 'ai', region_id: 'singapore', provider_id: 'beta', leaf: 'SG-Singapore-01', delay_ms: 102, reason: 'fastest_eligible' },
  ],
  core_lines: [
    'NETFLEET-SELECT egress=overseas outcome=kept_current_region delay_ms=78',
    'NETFLEET-SELECT egress=ai outcome=fastest_eligible delay_ms=102',
  ],
};

const degraded: StatusSnapshot = structuredClone(healthy);
degraded.egresses[1] = {
  ...degraded.egresses[1], state: 'fallback_degraded', data_path: 'fallback', selected_egress_id: 'overseas',
  selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02',
  provider_id: 'alpha', region_id: 'japan', role: 'primary',
};
degraded.services = degraded.services.map(service => service.egress_id === 'ai'
  ? { ...service, state: 'fallback_degraded', data_path: 'fallback', selected_egress_id: 'overseas', selected_route_unit_id: 'ru-overseas', selected_group: 'OUTBOUND', selected_leaf: 'JP-Tokyo-02', provider_id: 'alpha', region_id: 'japan', role: 'primary' }
  : service);
degraded.providers[0].available_region_count = 0;
degraded.providers[0].available_count = 0;
degraded.providers[0].available_node_count = 0;
degraded.providers[0].best_delay_ms = null;

const inactive: StatusSnapshot = structuredClone(healthy);
inactive.active = false;
inactive.runtime.netfleet_present = false;
inactive.runtime.supervisor = { installed: true, enabled: true, running: false };
inactive.profile = 'subscription:base';
inactive.actions = { can_enable: true, can_select_auto: false, can_disable: false };
inactive.egresses = inactive.egresses.map(egress => ({ ...egress, state: 'inactive', data_path: 'native', selected_leaf: null, selected_group: null, provider_id: null, region_id: null }));
inactive.route_units = inactive.route_units.map(unit => ({ ...unit, state: 'inactive', data_path: 'native', selected_leaf: null, selected_group: null, provider_id: null, region_id: null }));
inactive.services = inactive.services.map(service => ({ ...service, state: 'inactive', data_path: 'native', selected_leaf: null, selected_group: null, provider_id: null, region_id: null }));

const native: StatusSnapshot = structuredClone(healthy);
native.runtime.backend = { id: 'native-mihomo', display_name: 'NetFleet + Mihomo', features: { config_apply: true, rule_refresh: true } };
const nativeInactive: StatusSnapshot = structuredClone(inactive);
nativeInactive.runtime.backend = { id: 'native-mihomo', display_name: 'NetFleet + Mihomo', features: { config_apply: true, rule_refresh: true } };

export const fixtureScenarios = {
  healthy: { label: '健康运行', status: healthy, events },
  degraded: { label: '出口回退至海外加速', status: degraded, events },
  inactive: { label: '原生配置', status: inactive, events },
  native: { label: '独立后端运行', status: native, events },
  nativeInactive: { label: '独立后端已关闭', status: nativeInactive, events },
};

export type FixtureScenario = keyof typeof fixtureScenarios;
