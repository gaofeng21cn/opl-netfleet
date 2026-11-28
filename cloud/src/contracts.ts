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
  capability?: string;
};
export type PolicySummaryProvider = {
  id: string;
  section: string;
  display_name?: string;
  enabled: boolean;
  role: "primary" | "reserve";
  billing: "subscription" | "buyout";
};
export type PolicySummaryCapability = {
  id: string;
  display_name: string;
  enabled: boolean;
  mode: "automatic" | "manual";
  region_ids: string[];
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
  capabilities: PolicySummaryCapability[];
  routing_rules: RoutingRule[];
  automation: PolicySummaryAutomation;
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
  | "apply_policy"
  | "refresh_subscriptions"
  | "run_selection"
  | "set_mode";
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
export type HeartbeatCapability = {
  id: string;
  name?: string;
  region?: string;
  region_name?: string;
  node?: string;
  node_name?: string;
  rtt_ms?: number;
  provider?: string;
  provider_name?: string;
  user_mode?: "automatic" | "manual_region" | "direct";
  data_path?: string;
  alive?: boolean;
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
  mode: string;
  capabilities: HeartbeatCapability[];
  traffic: Traffic;
  quotas?: HeartbeatQuota[];
  recovery?: boolean;
  event?: string;
  available_regions?: AvailableRegion[];
  local_subscriptions?: LocalSubscriptionMeta[];
  policy_summary?: PolicySummary;
  command_receipts?: CommandReceipt[];
  managed_subscriptions_mode?: "cloud" | "local";
};
export type Trend = Traffic & { at: string; rtt_ms?: number };
export type Snapshot = {
  last_seen_at: string;
  latest: Heartbeat;
  trend: Trend[];
};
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
  token_hash?: string;
};
export type Subscription = {
  id: string;
  name: string;
  alias?: string;
  user_agent?: string;
  quota_reset_day?: number;
  has_info_url?: boolean;
  fingerprint: string;
  envelope: string;
  owner: string;
};
export type Catalog = {
  sites: Record<string, Site>;
  subscriptions: Record<string, Subscription>;
};
export type Change<T> = { result: T; write?: true; removeSnapshot?: string };
export type DeviceTokenBinding = {
  owner: string;
  site_id: string;
};
export interface Store {
  catalog(ownerId: string): Promise<Catalog>;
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
  listTenantIds(): Promise<string[]>;
}
