export type Identity = {
  subject: string;
  email: string;
  role: "owner" | "admin" | "user";
  limits?: {
    max_sites?: number;
  };
};
export type Traffic = Partial<
  Record<
    "upload_bps" | "download_bps" | "upload_bytes" | "download_bytes",
    number
  >
>;
export type RoutingRule = {
  kind: "domain_suffix" | "ip_cidr";
  value: string;
  target?: "direct";
  egress?: string;
};
export type CustomServiceRule = {
  kind: "domain_suffix" | "ip_cidr";
  value: string;
};
export type CustomService = {
  id: string;
  display_name: string;
  base_trunk: "direct" | "overseas";
  rules: CustomServiceRule[];
};
export type FleetPolicyEgress = {
  display_name: string;
  display_order?: number;
  enabled: boolean;
  mode: "automatic" | "manual";
  fallback_egress?: string;
  allow_regions?: string[];
  exclude_regions?: string[];
};
export type FleetPolicyProbe = {
  id: string;
  label?: string;
  service: string;
  enabled: boolean;
  mode: "required" | "advisory";
  kind: "builtin" | "http" | "tls" | "ssh" | "disney_region" | "netflix_region";
  timeout_ms?: number;
  url?: string;
  method?: "GET" | "HEAD";
  expected_status?: number | number[];
  expected_body_contains?: string;
  reject_body_contains?: string;
  host?: string;
  port?: number;
  sni?: string;
  verify_cert?: boolean;
};
export type FleetPolicySafety = {
  block_proxy_quic: boolean;
  tailscale_bypass: boolean;
  direct_cdn_opt?: boolean;
  rule_bundle_pin?: string | null;
};
export type FleetServiceOverride = {
  base_trunk?: "direct" | "overseas";
  target?: "direct";
  direct_mode?: "smart" | "plain";
  egress?: string;
  temporary?: boolean;
  expires_at?: number;
  extra_rules?: CustomServiceRule[];
};
export type FleetPolicy = {
  revision: number;
  updated_at?: string;
  egresses: Record<string, FleetPolicyEgress>;
  service_overrides?: Record<string, FleetServiceOverride>;
  custom_services?: CustomService[];
  service_probes: FleetPolicyProbe[];
  safety: FleetPolicySafety;
  routing_rules: RoutingRule[];
  automation: {
    enabled: boolean;
    selection_interval_seconds: number;
    subscription_refresh_enabled: boolean;
    subscription_refresh_interval_seconds: number;
  };
};
export type FleetPolicyInput = Omit<FleetPolicy, "revision" | "updated_at">;

export type PolicySummaryProvider = {
  id: string;
  section: string;
  display_name?: string;
  enabled: boolean;
  role: "primary" | "reserve";
  billing: "subscription" | "buyout";
};
export type PolicySummaryEgress = {
  id: string;
  display_name: string;
  enabled: boolean;
  mode: "automatic" | "manual";
  region_ids: string[];
  fallback_egress?: string;
  allow_regions?: string[];
  exclude_regions?: string[];
};
export type PolicySummaryService = {
  id: string;
  display_name?: string;
  business_group?: string;
  egress_id?: string;
  route_unit_id?: RouteUnitId;
  probe_ids?: string[];
};
export type PolicySummaryBusinessGroup = {
  id: string;
  display_name: string;
  service_ids: string[];
};
export type PolicySummaryAutomation = {
  enabled: boolean;
  selection_interval_seconds: number;
  subscription_refresh_enabled: boolean;
  subscription_refresh_interval_seconds: number;
  automation_paused?: boolean;
};
export type PolicySummary = {
  revision: string;
  providers: PolicySummaryProvider[];
  egresses: PolicySummaryEgress[];
  services: PolicySummaryService[];
  business_groups: PolicySummaryBusinessGroup[];
  service_overrides?: Record<string, FleetServiceOverride>;
  custom_services?: CustomService[];
  routing_rules: RoutingRule[];
  automation: PolicySummaryAutomation;
  safety?: FleetPolicySafety;
  service_probes?: FleetPolicyProbe[];
};
export type AvailableRegion = {
  id: string;
  name: string;
  available_count?: number;
};
export type LocalSubscriptionMeta = {
  id: string;
  name: string;
  alias?: string;
  display_name?: string;
  user_agent?: string;
  quota_reset_day?: number | null;
  has_url: boolean;
  node_count?: number | null;
};
export type RemoteCommandKind =
  | "adopt_local_subscriptions"
  | "select_exit"
  | "service_card_set"
  | "apply_policy"
  | "refresh_subscriptions"
  | "run_selection"
  | "set_mode"
  | "check_software_update"
  | "apply_software_update";
export type RemoteCommand = {
  id: string;
  kind: RemoteCommandKind;
  payload?: Record<string, unknown>;
  created_at: string;
  config_revision?: number;
};
export type CommandReceipt = {
  id: string;
  kind: RemoteCommandKind;
  ok: boolean;
  error?: string;
  detail?: Record<string, unknown>;
  finished_at: string;
};
export type Qualification = {
  state: "passed" | "denied" | "unknown" | "not_required";
  probe_ids?: string[];
  sampled_at?: string | number;
};
export type RouteUnitId = string;
export type HeartbeatRouteUnit = {
  id: RouteUnitId;
  egress_id: string;
  name?: string;
  required_probe_ids?: string[];
  service_ids?: string[];
  state?: "normal" | "fallback_degraded" | "direct_degraded" | "pending" | "unavailable" | "disabled" | "inactive" | "unknown_grace";
  data_path?: "preferred" | "fallback" | "direct" | "pending" | "unknown" | "native";
  selected_group?: string;
  selected_leaf?: string;
  provider_id?: string;
  region_id?: string;
  role?: "primary" | "reserve";
  fallback_route_unit_id?: RouteUnitId;
  qualification?: Qualification;
};
export type HeartbeatService = {
  id: string;
  display_name?: string;
  business_group?: string;
  egress_id?: string;
  folded_to_egress_id?: string | null;
  route_unit_id?: RouteUnitId;
  probe_ids?: string[];
  state?: HeartbeatRouteUnit["state"];
  data_path?: HeartbeatRouteUnit["data_path"];
  selected_egress_id?: string;
  selected_route_unit_id?: RouteUnitId;
  selected_group?: string;
  selected_leaf?: string;
  provider_id?: string;
  region_id?: string;
  role?: "primary" | "reserve";
  node_id?: string;
  node_name?: string;
  provider_name?: string;
  region_name?: string;
  rtt_ms?: number;
  alive?: boolean;
  qualification?: Qualification;
};
export type HeartbeatServiceCard = {
  id: string;
  display_name?: string;
  is_custom: boolean;
  preset_trunk: "direct" | "overseas";
  base_trunk: "direct" | "overseas";
  trunk_customized: boolean;
  activation: "follow_trunk" | "temporary" | "permanent";
  temporary: boolean;
  expires_at?: number;
  remaining_seconds?: number;
  egress_id?: string;
  card_egress_id?: string;
  shared_egress_id?: string;
  target_mode: "follow_trunk" | "auto" | "region" | "direct";
  manual_region_id?: string;
  selectable_regions?: string[];
  state?: HeartbeatRouteUnit["state"];
  data_path?: HeartbeatRouteUnit["data_path"];
  selected_egress_id?: string;
  provider_id?: string;
  provider_name?: string;
  region_id?: string;
  region_name?: string;
  node_id?: string;
  node_name?: string;
  rtt_ms?: number;
  qualification?: Qualification;
};
export type HeartbeatEgress = {
  id: string;
  display_name?: string;
  display_order?: number;
  mode?: "automatic" | "manual";
  enabled?: boolean;
  temporary?: boolean;
  expires_at?: number;
  fallback_egress?: string;
  route_unit_ids?: RouteUnitId[];
  default_route_unit_id?: RouteUnitId;
  state?: HeartbeatRouteUnit["state"];
  data_path?: HeartbeatRouteUnit["data_path"];
  selected_egress_id?: string;
  selected_route_unit_id?: RouteUnitId;
  selected_group?: string;
  selected_leaf?: string;
  provider_id?: string;
  region_id?: string;
  role?: "primary" | "reserve";
  user_mode?: "automatic" | "manual_region" | "direct";
  manual_region_id?: string;
  automation_paused?: boolean;
  selectable_regions?: string[];
  qualification?: Qualification;
  node_id?: string;
  node_name?: string;
  provider_name?: string;
  region_name?: string;
  rtt_ms?: number;
  alive?: boolean;
};
export type HeartbeatBusinessGroup = {
  id: string;
  display_name?: string;
  display_order?: number;
  service_ids?: string[];
};
export type HeartbeatQuota = {
  provider: string;
  provider_name?: string;
  remaining_bytes?: number;
  total_bytes?: number;
};
export type Heartbeat = {
  site_id: string;
  applied_revision: number;
  applied_policy_revision?: number;
  mode: string;
  route_units: HeartbeatRouteUnit[];
  services: HeartbeatService[];
  service_cards?: HeartbeatServiceCard[];
  egresses: HeartbeatEgress[];
  business_groups: HeartbeatBusinessGroup[];
  selection: { automatic_egress_ids?: string[]; paused_egress_ids?: string[]; automation_paused?: boolean };
  traffic: Traffic;
  quotas?: HeartbeatQuota[];
  recovery?: boolean;
  event?: string;
  available_regions?: AvailableRegion[];
  local_subscriptions?: LocalSubscriptionMeta[];
  policy_summary?: PolicySummary;
  command_receipts?: CommandReceipt[];
  managed_subscriptions_mode?: "cloud" | "local";
  applied_rule_bundle_version?: string;
  rule_bundle_source?: "cloud" | "release_feed" | "bundled_seed";
  direct_cdn_degraded_pools?: string[];
  software_version?: string;
  available_software_version?: string;
  upgrade_state?: "idle" | "queued" | "running" | "succeeded" | "failed";
};
export type Trend = Traffic & { at: string; rtt_ms?: number };
export type Snapshot = {
  last_seen_at: string;
  latest: Heartbeat;
  trend: Trend[];
};
export type DeviceClass = "router" | "desktop" | "mobile";
export type Site = {
  id: string;
  name: string;
  owner: string;
  revision: number;
  config_revision?: number;
  grants: string[];
  provider_roles?: Record<string, "primary" | "reserve">;
  pending_commands?: RemoteCommand[];
  command_receipts?: CommandReceipt[];
  burst_until?: number;
  device_id?: string;
  device_class?: DeviceClass;
  token_hash?: string;
};
export type SubscriptionSeatHolder = {
  kind: "site" | "bundle";
  id: string;
  name: string;
  ips: number;
};
export type Subscription = {
  id: string;
  name: string;
  alias?: string;
  user_agent?: string;
  quota_reset_day?: number;
  max_concurrent_ips?: number;
  billing?: "subscription" | "buyout";
  has_info_url?: boolean;
  fingerprint: string;
  envelope: string;
  owner: string;
};
export type MobileBundleTier = "important" | "standard" | "custom";
export type MobileProviderDelivery = "proxy_url" | "direct_url";
export type MobileBundle = {
  id: string;
  name: string;
  owner: string;
  tier?: MobileBundleTier;
  reserved_ips: number;
  grants: string[];
  provider_roles: Record<string, "primary" | "reserve">;
  provider_delivery: MobileProviderDelivery;
  bypass_ssids?: string[];
  revision: number;
  token_hash?: string;
  last_pulled_at?: string;
  created_at: string;
  updated_at: string;
};
export type Catalog = {
  sites: Record<string, Site>;
  subscriptions: Record<string, Subscription>;
  mobile_bundles?: Record<string, MobileBundle>;
  fleet_policy?: FleetPolicy;
};
export type Change<T> = { result: T; write?: true; removeSnapshot?: string };
export type DeviceTokenBinding = {
  owner: string;
  site_id: string;
};
export type BundleTokenBinding = {
  owner: string;
  bundle_id: string;
};
export interface Store {
  catalog(ownerId: string): Promise<Catalog>;
  deviceContext?(
    ownerId: string,
    siteId: string,
  ): Promise<{ site: Site | null; fleet_policy?: FleetPolicy }>;
  bundleContext?(
    ownerId: string,
    bundleId: string,
  ): Promise<{
    bundle: MobileBundle | null;
    subscriptions: Record<string, Subscription>;
    fleet_policy?: FleetPolicy;
  }>;
  change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>): Promise<T>;
  snapshots(ownerId: string, ids: string[]): Promise<(Snapshot | null)[]>;
  heartbeat<T>(
    ownerId: string,
    siteId: string,
    fn: (
      catalog: Catalog,
      old: Snapshot | null,
    ) => { result: T; snapshot?: Snapshot; writeSite?: boolean },
  ): Promise<T>;
  resolveDeviceToken(tokenHash: string): Promise<DeviceTokenBinding | null>;
  resolveBundleToken?(tokenHash: string): Promise<BundleTokenBinding | null>;
  listTenantIds(): Promise<string[]>;
  ping?(): Promise<boolean> | boolean;
  close?(): Promise<void> | void;
}
