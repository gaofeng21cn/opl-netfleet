import type {
  AvailableRegion,
  CommandReceipt,
  CustomService,
  CustomServiceRule,
  DeviceClass,
  FleetPolicy,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetServiceOverride,
  Heartbeat,
  HeartbeatEgress,
  HeartbeatServiceCard,
  MobileProviderDelivery,
  Qualification,
  RemoteCommand,
  RemoteCommandKind,
  RoutingRule,
  Snapshot,
  SubscriptionSeatHolder,
  Trend,
} from "../../contracts.js";

export type {
  CustomService,
  CustomServiceRule,
  DeviceClass,
  FleetPolicy,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetServiceOverride,
  HeartbeatServiceCard,
  MobileProviderDelivery,
  SubscriptionSeatHolder,
};

export type AuthUser = {
  email: string;
  role: "owner" | "admin" | "user";
};

export type Site = {
  id: string;
  name: string;
  device_id?: string;
  device_class?: DeviceClass;
  revision: number;
  config_revision?: number;
  grants: string[];
  provider_roles?: Record<string, "primary" | "reserve">;
  pending_commands?: RemoteCommand[];
  command_receipts?: CommandReceipt[];
  burst_active?: boolean;
  token_active: boolean;
  online: boolean;
  snapshot: Snapshot | null;
};

export type Source = {
  id: string;
  name: string;
  alias?: string;
  user_agent?: string;
  quota_reset_day?: number;
  max_concurrent_ips?: number;
  billing?: "subscription" | "buyout";
  has_info_url?: boolean;
  fingerprint: string;
  allocated_ips?: number;
  remaining_ips?: number | null;
  seat_holders?: SubscriptionSeatHolder[];
};

export type PublicMobileBundle = {
  id: string;
  name: string;
  reserved_ips: number;
  grants: string[];
  provider_roles: Record<string, "primary" | "reserve">;
  provider_delivery: MobileProviderDelivery;
  bypass_ssids: string[];
  revision: number;
  token_active: boolean;
  last_pulled_at?: string;
  created_at: string;
  updated_at: string;
};

export type MobileBundleInput = {
  id?: string;
  name: string;
  reserved_ips: number;
  grants: string[];
  provider_roles: Record<string, "primary" | "reserve">;
  provider_delivery: MobileProviderDelivery;
  bypass_ssids: string[];
};

export type SiteConfigPatch = {
  grants?: string[];
  provider_roles?: Record<string, "primary" | "reserve">;
  routing_rules?: RoutingRule[];
  automation?: {
    enabled?: boolean;
    selection_interval_seconds?: number;
    subscription_refresh_enabled?: boolean;
    subscription_refresh_interval_seconds?: number;
  };
  egress_selections?: Record<
    string,
    { mode: "automatic" | "region"; region_id?: string }
  >;
  operating_mode?: {
    mode: "netfleet" | "mihomo" | "openwrt";
    allow_offline_disconnect?: boolean;
  };
};

export type Verb = "GET" | "POST" | "PUT" | "DELETE";
export type ThemeMode = "system" | "light" | "dark";
export type SiteFilter = "all" | "online" | "attention" | "offline";
export type ViewMode = "table" | "cards";
export type SiteHealth = "online" | "attention" | "offline" | "standby";

export type FleetActionResult = {
  ok: true;
  kind: "check_software_update" | "apply_software_update";
  dispatched_count: number;
  skipped_count: number;
  dispatched: Array<{
    site_id: string;
    name: string;
    command_id: string;
    config_revision: number;
  }>;
  skipped: Array<{
    site_id: string;
    name: string;
    reason: "offline" | "already_running" | "already_pending" | "up_to_date";
  }>;
};

const ERROR_MESSAGES: Record<string, string> = {
  unauthorized: "登录状态校验未通过或会话已过期，请使用 OPL Cloud 重新登录。",
  service_not_entitled:
    "当前 OPL Cloud 账号尚未开通 OPL NetFleet Cloud 服务权限，请联系平台管理员在 OPL Cloud 控制台开通。",
  oidc_state_invalid: "单点登录校验参数已过期或不匹配，请重新发起 OPL Cloud 登录。",
  oidc_denied: "OPL Cloud 授权未完成或已被取消，请重试。",
  oidc_unconfigured: "当前服务尚未完成 OPL Cloud OIDC 配置，请联系管理员。",
  password_login_disabled: "已全面启用 OPL Cloud 统一单点登录，请点击按钮跳转登录。",
  rate_limited: "登录尝试过于频繁，请稍后再试。",
  origin_forbidden: "同源策略已拦截跨站状态修改请求。",
  invalid_site: "站点 ID 须符合 ^[a-z][a-z0-9-]{1,47}$，显示名称须为 1–120 个可打印字符。",
  site_exists: "该站点 ID 已存在。",
  site_limit: "已达到当前账号允许纳管的最大站点数量上限。",
  site_not_found: "未找到该站点，或当前账号无权操作。",
  invalid_subscription: "请填写规范的小写订阅 ID、名称、HTTPS 订阅链接与合法的并发 IP 席位上限。",
  subscription_exists: "该订阅 ID 已存在。",
  subscription_limit: "已达到最大订阅池数量限制（64）。",
  subscription_not_found: "未找到该订阅源，或已被移除。",
  subscription_ip_limit_exceeded: "该订阅的并发 IP 席位已达上限，请先释放席位或调高上限后再分配。",
  invalid_mobile_bundle: "请填写规范的移动合成订阅名称、预留 IP 席位数，并至少勾选 1 条可用机场订阅。",
  bundle_exists: "该移动合成订阅标识已存在。",
  bundle_limit: "已达到移动合成订阅数量限制（32）。",
  bundle_not_found: "未找到该移动合成订阅，或已被删除。",
  provider_not_granted: "当前移动合成订阅未授权访问该上游订阅源。",
  upstream_provider_unavailable: "拉取上游机场订阅超时或格式无效，请稍后重试。",
  invalid_grants: "授权列表须为有效订阅 ID（单站点最多 16 条）。",
  invalid_site_config: "站点配置参数格式无效，请检查字段范围后重试。",
  invalid_routing_rules: "分流规则格式无效，请检查域名后缀或 CIDR 格式。",
  invalid_automation: "自动化周期须在合法区间（选优 300–86400 秒，订阅刷新 3600–604800 秒）。",
  invalid_exit_selection: "出口切换参数无效，请选择自动选优或可用地区。",
  invalid_operating_mode: "运行模式参数无效。",
  invalid_fleet_policy: "统一策略配置无效，请确保「海外加速」开启且分流规则、探针与自动化参数合法。",
  fleet_policy_apply_failed: "站点应用统一策略失败，已回滚以保持原本地网络可用。",
  invalid_action: "未知远程操作指令或参数不合法。",
  mode_switch_cloud_unreachable_rolled_back: "切换模式后 15 秒内无法连接云端控制面，已自动回滚至原运行模式以防失联。",
  service_unavailable: "云端控制面暂时不可用，请稍后重试。",
};

export function resolveAuthErrorMessage(code: string | null | undefined): string {
  if (!code) return "";
  return ERROR_MESSAGES[code] ?? `单点登录失败（${code}）。`;
}

export class ApiError extends Error {
  readonly code?: string;

  constructor(readonly status: number, code?: string, detailMessage?: string) {
    super(
      detailMessage ||
        (code && ERROR_MESSAGES[code]) ||
        `请求失败（HTTP ${status}${code ? ` · ${code}` : ""}）。`,
    );
    this.code = code;
  }
}

export async function api<T>(
  path: string,
  method: Verb = "GET",
  data?: unknown,
): Promise<T> {
  const response = await fetch(`/api/v1${path}`, {
    method,
    headers:
      data === undefined ? undefined : { "content-type": "application/json" },
    body: data === undefined ? undefined : JSON.stringify(data),
  });
  let payload: unknown = null;
  try {
    payload = await response.json();
  } catch {
    payload = null;
  }
  if (!response.ok) {
    const obj = payload && typeof payload === "object" ? (payload as Record<string, unknown>) : null;
    const code = obj && typeof obj.error === "string" ? obj.error : undefined;
    let detailMessage: string | undefined;
    if (
      code === "subscription_ip_limit_exceeded" &&
      obj &&
      typeof obj.subscription_name === "string" &&
      typeof obj.max_concurrent_ips === "number" &&
      typeof obj.allocated_ips === "number"
    ) {
      const holders = Array.isArray(obj.seat_holders)
        ? obj.seat_holders
            .map((h) =>
              h && typeof h === "object" && "name" in h
                ? `${String((h as { name: unknown }).name)}(${Number((h as { ips?: unknown }).ips ?? 1)} IP)`
                : "",
            )
            .filter(Boolean)
            .join("、")
        : "";
      detailMessage = `订阅「${obj.subscription_name}」并发 IP 席位超限（上限 ${obj.max_concurrent_ips}，请求后达 ${obj.allocated_ips}${holders ? ` · 占用方：${holders}` : ""}）。`;
    }
    throw new ApiError(response.status, code, detailMessage);
  }
  return payload as T;
}
