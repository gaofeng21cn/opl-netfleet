export type NullableNumber = number | null | undefined;

export interface Quota {
  state: 'available' | 'exhausted' | 'unknown' | 'disabled' | string;
  remaining_bytes?: number | null;
  total_bytes?: number | null;
  expires_at?: string | null;
  reset_day?: number | null;
  reset_day_source?: 'manual' | null;
}

export interface FailOpenStage {
  kind: 'preferred' | 'provider_tier' | 'direct' | string;
  role?: 'primary' | 'reserve' | string | null;
  provider_ids?: string[];
}

export interface ServiceProbeConfig {
  id: string;
  label?: string;
  service: string;
  enabled?: boolean;
  mode: 'required' | 'advisory';
  kind: 'http' | 'tls' | 'ssh' | 'disney_region' | 'netflix_region' | 'builtin';
  timeout_ms?: number;
  url?: string;
  method?: 'GET' | 'HEAD';
  expected_status?: number | number[];
  expected_body_contains?: string;
  reject_body_contains?: string;
  host?: string;
  port?: number;
  sni?: string;
  verify_cert?: boolean;
}

export interface BuiltinServiceProbeConfig {
  id: string;
  label: string;
  service: string;
  kind: string;
  default_enabled: boolean;
  default_mode: 'required' | 'advisory';
  timeout_ms?: number;
  target: string;
}

export interface ServiceProbeResult {
  id: string;
  label?: string;
  service: string;
  mode: 'required' | 'advisory' | string;
  kind: 'http' | 'tls' | 'ssh' | 'disney_region' | 'netflix_region' | string;
  ok: boolean;
  delay_ms: number | null;
  status_code?: number | null;
  tls_verified?: boolean | null;
  eligibility?: 'supported' | 'restricted' | 'unknown';
  country?: string | null;
  reason?: string | null;
}

export interface ServiceHealthSummary {
  sampled_at: number;
  required_ok: boolean;
  degraded: boolean;
  count: number;
  required_count: number;
  passed_count: number;
  failed_required_ids: string[];
  results: ServiceProbeResult[];
}

export interface Qualification {
  state: 'passed' | 'denied' | 'unknown' | 'not_required' | string;
  probe_ids: string[];
  results: ServiceProbeResult[];
  sampled_at?: number | null;
}

export interface RouteUnitStatus {
  id: string;
  egress_id: string;
  name: string;
  required_probe_ids: string[];
  service_ids: string[];
  state: 'normal' | 'fallback_degraded' | 'direct_degraded' | 'pending' | 'unavailable' | 'disabled' | string;
  data_path: 'preferred' | 'fallback' | 'direct' | 'pending' | 'unknown' | string;
  selected_group?: string | null;
  selected_leaf?: string | null;
  provider_id?: string | null;
  region_id?: string | null;
  role?: 'primary' | 'reserve' | null;
  fallback_route_unit_id?: string | null;
  delay_ms?: number | null;
  qualification: Qualification;
}

export interface ServiceStatus {
  id: string;
  display_name?: string;
  business_group: string;
  egress_id: string;
  folded_to_egress_id?: string | null;
  route_unit_id?: string | null;
  probe_ids: string[];
  state: string;
  data_path: string;
  selected_egress_id?: string | null;
  selected_route_unit_id?: string | null;
  selected_group?: string | null;
  selected_leaf?: string | null;
  provider_id?: string | null;
  region_id?: string | null;
  role?: 'primary' | 'reserve' | null;
  delay_ms?: number | null;
  qualification: Qualification;
}

export interface EgressStatus {
  id: string;
  display_name?: string;
  display_order?: number;
  enabled: boolean;
  mode: 'automatic' | 'manual' | string;
  scope?: Record<string, unknown>;
  fallback_egress?: string | null;
  route_unit_ids: string[];
  default_route_unit_id?: string | null;
  state: string;
  data_path: string;
  selected_egress_id?: string | null;
  selected_route_unit_id?: string | null;
  selected_group?: string | null;
  selected_leaf?: string | null;
  provider_id?: string | null;
  region_id?: string | null;
  role?: 'primary' | 'reserve' | null;
  user_mode?: 'automatic' | 'manual_region' | string;
  manual_region_id?: string | null;
  automation_paused?: boolean;
  selectable_regions?: string[];
  region_switch_margin_ms?: number;
  leaf_switch_margin_ms?: number;
  temporary?: boolean;
  expires_at?: number | null;
  delay_ms?: number | null;
  effective_delay_ms?: number | null;
  degraded?: boolean;
  stability_state?: 'healthy' | 'warning' | 'degraded' | 'down' | 'unknown' | string;
  jitter_ms?: number;
  penalty_ms?: number;
  provider_penalty_ms?: number;
  throttled?: boolean;
  peak_bps?: number | null;
  qualification?: Qualification;
}

export interface CustomServiceRule {
  kind: 'domain_suffix' | 'ip_cidr';
  value: string;
}

export interface CustomServiceConfig {
  id: string;
  display_name: string;
  base_trunk: 'direct' | 'overseas';
  rules: CustomServiceRule[];
}

export interface ServiceCardMutationRequest {
  revision?: string;
  display_name?: string;
  rules?: CustomServiceRule[];
  extra_rules?: CustomServiceRule[];
  has_extra_rules?: boolean;
  delete?: boolean;
  reset_preset?: boolean;
  base_trunk?: 'direct' | 'overseas' | 'preset';
  activation?: 'follow_trunk' | 'temporary' | 'permanent';
  target_mode?: 'auto' | 'region' | 'direct';
  region?: string;
  ttl_seconds?: number;
  allow_regions?: string[];
  exclude_regions?: string[];
  reconnect?: boolean;
}

export interface ServiceCardStatus {
  id: string;
  display_name: string;
  is_custom: boolean;
  preset_trunk: 'direct' | 'overseas';
  base_trunk: 'direct' | 'overseas';
  trunk_customized: boolean;
  activation: 'follow_trunk' | 'temporary' | 'permanent';
  temporary: boolean;
  expires_at?: number | null;
  remaining_seconds?: number | null;
  egress_id: string;
  card_egress_id: string;
  shared_egress_id?: string | null;
  target_mode: 'follow_trunk' | 'auto' | 'region' | 'direct';
  manual_region_id?: string | null;
  allow_regions: string[];
  exclude_regions: string[];
  selectable_regions: string[];
  rules: string[];
  custom_rules: CustomServiceRule[];
  extra_rules: CustomServiceRule[];
  folded_to_egress_id?: string | null;
  route_unit_id?: string | null;
  probe_ids?: string[];
  state?: string;
  data_path?: string;
  selected_egress_id?: string | null;
  selected_route_unit_id?: string | null;
  selected_group?: string | null;
  selected_leaf?: string | null;
  provider_id?: string | null;
  region_id?: string | null;
  role?: 'primary' | 'reserve' | null;
  delay_ms?: number | null;
  effective_delay_ms?: number | null;
  degraded?: boolean;
  stability_state?: 'healthy' | 'warning' | 'degraded' | 'down' | 'unknown' | string;
  jitter_ms?: number;
  penalty_ms?: number;
  provider_penalty_ms?: number;
  qualification?: Qualification;
}

export interface BusinessGroupStatus {
  id: string;
  display_name: string;
  display_order?: number;
  service_ids: string[];
}

export interface MeasurementEntry {
  provider_id: string;
  region_id: string;
  ok: boolean;
  delay_ms: number | null;
  quota_state: string;
  reason: string | null;
  measurement_reason: string | null;
}

export interface Measurement {
  entries?: MeasurementEntry[];
  sampled_at: number;
  best_delay_ms: number | null;
  measured_count: number;
  exclusions: Record<string, number>;
}

export interface TimelineSlot {
  bucket_unix: number;
  state: 'ok' | 'degraded' | 'down' | 'unknown' | string;
  best_effective_delay_ms?: number;
  best_raw_delay_ms?: number;
  healthy_nodes: number;
  total_nodes: number;
  failover_count: number;
}

export interface DailyBarView {
  date: string;
  state: 'ok' | 'degraded' | 'down' | 'no_data' | string;
  uptime_pct?: number | null;
  avg_effective_delay_ms?: number | null;
  peak_bandwidth_bps?: number | null;
  active_hours: number;
  failover_count: number;
  probe_pass_rate_pct?: number | null;
}

export interface ReputationSummary {
  window_days: number;
  observed_days: number;
  quota_exhausted?: boolean;
  uptime_pct?: number | null;
  avg_node_availability_pct?: number | null;
  avg_effective_delay_ms?: number | null;
  avg_raw_delay_ms?: number | null;
  peak_bandwidth_bps?: number | null;
  active_hours: number;
  failover_count: number;
  failovers_per_active_hour?: number | null;
  mtbf_hours?: number | null;
  probe_total: number;
  probe_passed: number;
  probe_pass_rate_pct?: number | null;
  grade: 'insufficient' | 'excellent' | 'good' | 'watch' | 'poor' | string;
  grade_label: string;
  advice: string;
  days: DailyBarView[];
}

export interface NodeStabilityView {
  uid: string;
  name: string;
  provider_id: string;
  role: string;
  active_egresses: string[];
  available: boolean;
  degraded: boolean;
  throttled?: boolean;
  state: 'healthy' | 'degraded' | 'down' | 'exhausted' | 'unknown' | string;
  raw_delay_ms?: number | null;
  jitter_ms: number;
  node_penalty_ms: number;
  provider_penalty_ms: number;
  bandwidth_delta_ms?: number;
  peak_bps?: number | null;
  effective_delay_ms?: number | null;
  fail_eff: number;
  bucket_label: string;
}

export interface ProviderStability {
  state: 'healthy' | 'warning' | 'degraded' | 'down' | 'exhausted' | 'unknown' | string;
  best_effective_delay_ms?: number | null;
  best_raw_delay_ms?: number | null;
  peak_bps?: number | null;
  healthy_node_count: number;
  degraded_node_count: number;
  provider_penalty_ms: number;
  failover_ewma: number;
  timeline_2h: TimelineSlot[];
  ledger_30d?: ReputationSummary;
}

export interface RegionStability {
  state: 'healthy' | 'warning' | 'degraded' | 'down' | 'exhausted' | 'unknown' | string;
  best_effective_delay_ms?: number | null;
  best_raw_delay_ms?: number | null;
  peak_bps?: number | null;
  healthy_node_count: number;
  degraded_node_count: number;
  healthy_provider_count: number;
  timeline_2h: TimelineSlot[];
  ledger_30d?: ReputationSummary;
  nodes: NodeStabilityView[];
}

export interface MonthlyReviewProviderItem {
  id: string;
  display_name: string;
  role: string;
  quota_exhausted?: boolean;
  grade: string;
  grade_label: string;
  uptime_pct?: number | null;
  avg_effective_delay_ms?: number | null;
  peak_bandwidth_bps?: number | null;
  active_hours: number;
  failover_count: number;
  failovers_per_active_hour?: number | null;
  probe_pass_rate_pct?: number | null;
  advice: string;
}

export interface MonthlyReviewRegionItem {
  id: string;
  display_name: string;
  grade: string;
  grade_label: string;
  uptime_pct?: number | null;
  avg_effective_delay_ms?: number | null;
  active_hours: number;
  failover_count: number;
}

export interface MonthlyReviewSummary {
  window_days: number;
  observed_days: number;
  updated_at: number;
  headline: string;
  recommendations: string[];
  providers: MonthlyReviewProviderItem[];
  regions: MonthlyReviewRegionItem[];
}

export interface Provider {
  measurement?: Measurement | null;
  id: string;
  display_name?: string;
  subscription_section?: string | null;
  role: string;
  billing: string;
  quota?: Quota;
  selected?: boolean;
  available_region_count?: number | null;
  region_count?: number | null;
  available_node_count?: number | null;
  node_count?: number | null;
  node_count_known?: boolean;
  available_count?: number | null;
  candidate_count?: number | null;
  best_delay_ms?: number | null;
  last_best_delay_ms?: number | null;
  average_best_delay_ms?: number | null;
  delay_sample_count?: number | null;
  delay_sampled_at?: number | null;
  stability?: ProviderStability | null;
}

export interface SubscriptionStatus {
  section: string;
  ref?: string | null;
  name?: string | null;
  alias?: string | null;
  display_name?: string | null;
  cache_present?: boolean;
  pending_update?: boolean;
  cache_current?: boolean;
  using_previous_cache?: boolean;
  cache_sha256?: string | null;
  node_count?: number | null;
  quota?: Quota;
  last_attempt?: number | null;
  last_success?: number | null;
  last_result?: string | null;
}

export interface Region {
  measurement?: Measurement | null;
  id: string;
  flag?: string | null;
  display_name?: string;
  mode: string;
  selected?: boolean;
  available_provider_count?: number | null;
  provider_count?: number | null;
  available_count?: number | null;
  candidate_count?: number | null;
  available_node_count?: number | null;
  node_count?: number | null;
  last_best_delay_ms?: number | null;
  average_best_delay_ms?: number | null;
  delay_sample_count?: number | null;
  delay_sampled_at?: number | null;
  node_count_known?: boolean;
  stability?: RegionStability | null;
}

export interface DataSourceInfo {
  mode: 'device' | 'live' | 'snapshot' | 'mock';
  label: string;
  target_label?: string;
  read_only: boolean;
  connected?: boolean;
  fetched_at?: number | null;
  duration_ms?: number | null;
}

export interface ClientReadResult {
  status?: StatusSnapshot;
  events?: EventsSnapshot;
  config?: DeviceConfigSnapshot;
  errors?: {
    status?: string;
    events?: string;
    config?: string;
  };
  source: DataSourceInfo;
}

export interface DeviceConfigSnapshot {
  revision: string;
  active: boolean;
  monthly_review?: MonthlyReviewSummary | null;
  pending_apply: boolean;
  backend: {
    id: string;
    display_name: string;
    features?: {
      config_apply?: boolean;
      rule_refresh?: boolean;
    };
  };
  policy_source: { kind: 'bundle' | 'profile'; ref: string; display_name: string };
  policy_source_options: Array<{ kind: 'bundle' | 'profile'; ref: string; display_name: string }>;
  recovery_profile: { ref: string; display_name: string };
  recovery_profile_options: Array<{ ref: string; display_name: string }>;
  providers: Array<{ id: string; section: string; display_name: string; enabled: boolean; role: 'primary' | 'reserve'; billing: 'subscription' | 'buyout'; region_ids: string[] }>;
  provider_options: Array<{ id: string; section: string; display_name: string; region_ids: string[] }>;
  regions: Array<{ id: string; flag?: string | null; display_name: string; display_order?: number | null; mode: 'automatic' | 'manual_only' }>;
  region_options: Array<{ id: string; code: string; display_name: string; display_order: number }>;
  services: Array<{ id: string; display_name: string; ecosystem?: string; business_group: string; default_egress: string; rules: string[] }>;
  service_cards?: ServiceCardStatus[];
  custom_services?: CustomServiceConfig[];
  business_groups: BusinessGroupStatus[];
  egresses: Array<{ id: string; display_name: string; display_order?: number; enabled: boolean; mode: 'automatic' | 'manual'; manual_region?: string; temporary?: boolean; expires_at?: number | null; scope?: { regions?: { allow?: string[]; exclude?: string[]; manual_only?: string[] }; [key: string]: unknown }; fallback_egress?: string | null; region_switch_margin_ms?: number; leaf_switch_margin_ms?: number }>;
  service_overrides: Record<string, { egress?: string; target?: 'direct'; direct_mode?: 'smart' | 'plain'; base_trunk?: 'direct' | 'overseas'; temporary?: boolean; expires_at?: number | null; extra_rules?: CustomServiceRule[] }>;
  routing_rules: Array<{ kind: 'domain_suffix' | 'ip_cidr'; value: string; egress?: string; target?: 'direct' }>;
  service_probes?: ServiceProbeConfig[];
  builtin_service_probes?: BuiltinServiceProbeConfig[];
  automation: { enabled: boolean; selection_interval_seconds: number; subscription_refresh_enabled: boolean; subscription_refresh_interval_seconds: number; rule_refresh_enabled?: boolean; rule_refresh_interval_seconds?: number; plugin_auto_update_enabled?: boolean; plugin_auto_update_interval_seconds?: number };
  health_probes_shared?: boolean;
  safety: { healthcheck_interval_seconds?: number; region_switch_margin_ms: number; leaf_switch_margin_ms: number; runtime_grace_seconds: number; latency_url: string; path_probe_url: string; guard_probe_url: string; block_proxy_quic?: boolean; tailscale_bypass?: boolean; direct_cdn_opt?: boolean; rule_bundle_pin?: string | null };
}

export interface RuleBundleStatus {
  active_version: string;
  seed_version: string;
  source: 'cloud' | 'release_feed' | 'bundled_seed' | string;
  pinned_version?: string | null;
  last_checked_at?: string;
  last_error?: string;
}

export interface DirectCDNPoolStatus {
  id: string;
  ecosystem?: string;
  state: string;
  selected_ips: string[];
  rtt_ms?: number;
  bandwidth_mbps?: number;
  updated_at?: string;
}

export interface DirectCDNStatus {
  enabled: boolean;
  vip_ipv4: string;
  listen_port: number;
  active_redirects: number;
  plain_ecosystems: string[];
  pools: DirectCDNPoolStatus[];
}

export interface StatusSnapshot {
  operating_mode?: 'openwrt' | 'mihomo' | 'netfleet';
  build?: { version?: string | null; release?: string | null; channel?: string | null; source_commit?: string | null; source_tree?: string | null };
  active: boolean;
  monthly_review?: MonthlyReviewSummary | null;
  rule_bundle?: RuleBundleStatus | null;
  direct_cdn?: DirectCDNStatus | null;
  recovery?: { reason: string; requested_at: number; retry_at: number } | null;
  policy_enabled: boolean;
  profile?: string | null;
  policy_source?: { kind: 'bundle' | 'profile'; ref: string } | null;
  recovery_profile?: string | null;
  recovery_profile_display_name?: string | null;
  native_runtime?: Record<string, unknown> | null;
  runtime: {
    backend?: {
      id: string;
      display_name: string;
      features?: {
        config_apply?: boolean;
        rule_refresh?: boolean;
      };
    };
    mihomo_running?: boolean;
    backend_enabled?: boolean;
    netfleet_present?: boolean;
    controller_available?: boolean;
    lan_runtime?: {
      lan_proxy_enabled?: boolean;
      router_proxy_enabled?: boolean;
      dns_hijack_enabled?: boolean;
      transparent_proxy_ready?: boolean;
      dns_ready?: boolean;
      dashboard_lan_ready?: boolean;
      allow_lan?: boolean;
      api_listen?: string | null;
      dns_enabled?: boolean;
      dns_listen?: string | null;
      dns_tcp_wildcard?: boolean;
      dns_udp_wildcard?: boolean;
      dns_hijack_rule_present?: boolean;
      dns_query_ok?: boolean | null;
      tproxy_tcp_wildcard?: boolean;
      tproxy_udp_wildcard?: boolean;
      tproxy_rule_present?: boolean;
      controller_wildcard?: boolean;
      error?: string;
    } | null;
    cleanup?: { ok?: boolean; error?: string } | null;
    passthrough_ready?: boolean;
    supervisor?: {
      installed?: boolean;
      enabled?: boolean;
      running?: boolean;
    };
  };
  selection?: {
    automatic_egress_ids?: string[];
    paused_egress_ids?: string[];
    automation_paused?: boolean;
    region_switch_margin_ms?: number;
    leaf_switch_margin_ms?: number;
    automation?: {
      enabled?: boolean;
      selection_interval_seconds?: number;
      poll_interval_seconds?: number;
      startup_grace_seconds?: number;
      runtime_grace_seconds?: number;
      subscription_refresh_enabled?: boolean;
      subscription_refresh_interval_seconds?: number;
      rule_refresh_enabled?: boolean;
      rule_refresh_interval_seconds?: number;
      plugin_auto_update_enabled?: boolean;
      plugin_auto_update_interval_seconds?: number;
    } | null;
  };
  subscription_refresh?: {
    enabled?: boolean;
    interval_seconds?: number;
    provider_count?: number;
    last_run_at?: number | null;
    last_success_at?: number | null;
    next_run_at?: number | null;
    last_result?: string | null;
    last_ok?: boolean | null;
    last_changed_count?: number | null;
    last_failed_count?: number | null;
    last_reloaded?: boolean | null;
    last_initiator?: string | null;
  } | null;
  subscriptions?: SubscriptionStatus[];
  egresses: EgressStatus[];
  route_units: RouteUnitStatus[];
  services: ServiceStatus[];
  service_cards?: ServiceCardStatus[];
  custom_services?: CustomServiceConfig[];
  business_groups: BusinessGroupStatus[];
  providers: Provider[];
  regions: Region[];
  actions?: {
    can_enable?: boolean;
    can_select_auto?: boolean;
    can_refresh?: boolean;
    can_disable?: boolean;
  };
}

export interface DecisionEvent {
  at: number;
  action: string;
  trigger?: string;
  initiator?: string;
  egress_id?: string | null;
  selected_egress_id?: string | null;
  service_id?: string | null;
  region_id?: string | null;
  provider_id?: string | null;
  leaf?: string | null;
  to_group?: string | null;
  delay_ms?: number | null;
  reason?: string;
  changed_count?: number;
  failed_count?: number;
  ok?: boolean;
  error?: string | null;
  failure_detail?: {
    stage?: string | null;
    selected_group?: string | null;
    leaf?: string | null;
    data_path?: string | null;
    probe?: string | null;
    probe_group?: string | null;
    method?: string | null;
    expected_status?: number | null;
    actual_status?: number | null;
    runtime?: {
      user_mode?: string | null;
      data_path?: string | null;
      selected_group?: string | null;
      leaf?: string | null;
      alive?: boolean | null;
      preferred_group?: string | null;
      preferred_leaf?: string | null;
      path?: string[] | null;
    } | null;
    recovery?: { ok?: boolean; mode?: string | null; reason?: string | null } | null;
  } | null;
}

export interface EventsSnapshot {
  events: DecisionEvent[];
  core_lines?: string[];
  store_valid?: boolean;
  store_error?: string | null;
  core_lines_persistent?: boolean;
  display_names?: {
    egresses?: Record<string, string>;
    services?: Record<string, string>;
    business_groups?: Record<string, string>;
    providers?: Record<string, string>;
    regions?: Record<string, string>;
  };
}

export interface ConnectionRoute {
  destination: string;
  destination_port?: number | string | null;
  network?: string | null;
  rule?: string | null;
  rule_payload?: string | null;
  chains: string[];
}

export interface ConnectionsSnapshot {
  connections: ConnectionRoute[];
  count: number;
  truncated: boolean;
  read_at?: number;
}

export interface NetFleetClient {
  read?(): Promise<ClientReadResult>;
  status(): Promise<StatusSnapshot>;
  events(includeLogs?: boolean): Promise<EventsSnapshot>;
  connections(): Promise<ConnectionsSnapshot>;
  components(): Promise<ComponentsSnapshot>;
  operations(): Promise<OperationsSnapshot>;
  network(): Promise<NetworkSnapshot>;
  maintenance(): Promise<MaintenanceSnapshot>;
  diagnostics(): Promise<DiagnosticsSnapshot>;
  enable(): Promise<unknown>;
  selectAuto(egress: string): Promise<unknown>;
  setServiceCard?(id: string, request: ServiceCardMutationRequest): Promise<unknown>;
  serviceProbe?(service?: string): Promise<ServiceHealthSummary>;
  refresh(): Promise<unknown>;
  disable(): Promise<unknown>;
}

export interface OperationSnapshot {
  can_cancel?: boolean;
  cancel_requested?: boolean;
  write_started?: boolean;
  id: string;
  kind: 'subscription' | 'selection' | 'packages' | 'configuration' | 'mode';
  state: 'queued' | 'running' | 'succeeded' | 'failed' | 'interrupted';
  recovery?: 'restored' | 'failed' | 'direct' | 'native' | 'unchanged' | null;
  requested_mode?: 'openwrt' | 'mihomo' | 'netfleet' | null;
  actual_mode?: 'openwrt' | 'mihomo' | 'netfleet' | null;
  failure_detail?: { group: string | null; http_status: number; transport_code: number; attempts: number } | null;
  phase: string;
  started_at: number;
  updated_at: number;
  finished_at?: number | null;
  completed: number;
  total: number | null;
  subject?: string | null;
  error?: string | null;
}

export interface OperationsSnapshot {
  mode?: OperationSnapshot | null;
  configuration?: OperationSnapshot | null;
  subscription: OperationSnapshot | null;
  selection?: OperationSnapshot | null;
  packages: OperationSnapshot | null;
}

export interface ComponentsSnapshot {
  plugin_packages?: Array<{ name: string; id: string; required?: boolean; description?: string; installed_version: string | null; available_version: string | null; update_available: boolean; dependencies: string[] }>;
  product?: { packages: Array<{ name: string; installed_version?: string | null; available_version?: string | null }>; missing: string[]; updates: string[] };
  supported: boolean;
  backend: string;
  architecture: string;
  feed: { configured: boolean; url: string | null; checked_at: number | null; error: string | null };
  components: Array<{ id: 'netfleet' | 'luci' | 'mihomo'; label: string; installed_version: string | null; running_version: string | null; available_version: string | null; update_available: boolean; managed: boolean; reason: string | null }>;
  dependencies: Array<{ id: string; label: string; installed_version: string | null; available: boolean }>;
  extensions?: Array<ExtensionComponent | PluginComponent>;
  dashboard?: DashboardComponent;
}

export interface PluginComponent {
  id: string;
  instance?: string;
  label: string;
  description?: string;
  presentation?: { label?: string; description?: string };
  product?: { required?: boolean; unloadable?: boolean; retained?: boolean; owner?: string; packages?: string[]; engine?: string };
  kind: 'plugin';
  runtime: 'service' | 'process';
  package: string;
  installed_version: string | null;
  version: string;
  enabled: boolean | null;
  requested_enabled?: boolean | null;
  effective_enabled?: boolean | null;
  failure_reason?: string | null;
  state: string;
  reason: string | null;
  revision?: string;
  configuration?: unknown;
  ui: Array<{ id: string; title: string }>;
}

export interface ExtensionComponent {
  id: string;
  label: string;
  description?: string;
  presentation?: { label?: string; description?: string };
  product?: { required?: boolean; unloadable?: boolean; retained?: boolean; owner?: string; packages?: string[]; engine?: string };
  kind: 'optional' | 'resource';
  package: string;
  installed_version: string | null;
  api_version: number | null;
  compatible: boolean;
  available: boolean;
  state: 'ready' | 'not_installed' | 'incompatible' | 'backend_unsupported' | 'dependency_missing' | 'unknown';
  reason: string | null;
  dependencies: Array<{ id: string; available: boolean | null; installed_version: string | null }>;
  ui: string[];
  configuration?: unknown;
}

export interface DashboardComponent {
  id: 'zashboard';
  label: string;
  installed_version: string | null;
  available_version: string | null;
  available: boolean;
  managed: boolean;
  update_available: boolean;
  checked_at: number | null;
  error: string | null;
  reason: string | null;
  release_url: string | null;
}

export interface DnsPolicy { domain: string; match: 'exact' | 'suffix'; nameservers: string[] }

export interface NetworkSettings {
  dns: { nameservers: string[]; default_nameservers: string[]; proxy_nameservers: string[]; direct_nameservers: string[]; policies: DnsPolicy[]; proxy_policies: DnsPolicy[] };
  lan: { enabled: boolean; interfaces: string[]; rules: Array<{ id: string; enabled: boolean; ipv4: string[]; ipv6: string[]; mac: string[]; proxy: boolean; dns: boolean }> };
  router: { enabled: boolean };
  listeners: { mixed_port: number; http_port: number; socks_port: number; authentication_enabled: boolean; credentials: Array<{ id: string; username: string; password_configured: boolean }> };
}

export interface NetworkSnapshot {
  available: boolean;
  reason?: string | null;
  backend?: string;
  revision: string | null;
  running?: boolean;
  settings: NetworkSettings | null;
  preview_redacted?: boolean;
  resources?: { interfaces: Array<{ name: string; up: boolean; device: string | null }>; preserved_dns_policy_count: number; preserved_proxy_policy_count: number; subscription_dns_count?: number };
}

export interface MaintenanceSnapshot {
  supported: boolean;
  reason?: string | null;
  revision: string | null;
  profiles: Array<{ id: string; ref: string; format: string; size_bytes: number; modified_at: number; referenced: boolean; editable: boolean }>;
  core: { running: boolean; controller_available?: boolean; running_version?: string | null; actions: Array<'restart' | 'reload'> };
  backup?: { format: string; contains_credentials: boolean };
}

export interface DiagnosticWarning {
  code: string;
  severity: string;
  title: string;
  detail: string;
  hint?: string;
}

export interface DiagnosticsSnapshot {
  supported: boolean;
  core_running: boolean;
  controller_available: boolean;
  captured_at: number;
  lines: string[];
  truncated: boolean;
  warnings?: DiagnosticWarning[];
}

export type ViewId = 'overview' | 'exits' | 'providers' | 'regions' | 'config' | 'components' | 'events';

export interface PreviewControls {
  label: string;
  scenario: string;
  scenarios: Array<{ id: string; label: string }>;
  onScenarioChange(scenario: string): void;
}
