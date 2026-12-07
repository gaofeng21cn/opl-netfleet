import type {
  AvailableRegion,
  CommandReceipt,
  CustomService,
  CustomServiceRule,
  FleetPolicy,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetServiceOverride,
  Heartbeat,
  HeartbeatEgress,
  HeartbeatServiceCard,
  Qualification,
  RemoteCommand,
  RemoteCommandKind,
  RoutingRule,
  Snapshot,
  Trend,
} from "../contracts.js";

export type {
  CustomService,
  CustomServiceRule,
  FleetPolicy,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetServiceOverride,
  HeartbeatServiceCard,
};

export type AuthUser = {
  email: string;
  role: "owner" | "admin" | "user";
};

export type Site = {
  id: string;
  name: string;
  device_id?: string;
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
  has_info_url?: boolean;
  fingerprint: string;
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
export type SiteHealth = "online" | "attention" | "offline";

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
  invalid_subscription: "请填写规范的小写订阅 ID、名称与 HTTPS 订阅链接。",
  subscription_exists: "该订阅 ID 已存在。",
  subscription_limit: "已达到最大订阅池数量限制（64）。",
  subscription_not_found: "未找到该订阅源，或已被移除。",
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

  constructor(readonly status: number, code?: string) {
    super(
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
    const code =
      payload && typeof payload === "object" && "error" in payload && typeof payload.error === "string"
        ? payload.error
        : undefined;
    throw new ApiError(response.status, code);
  }
  return payload as T;
}

export function formatBytes(value: number | undefined): string {
  if (value == null || !Number.isFinite(value)) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let current = value;
  let unit = 0;
  while (current >= 1024 && unit < units.length - 1) {
    current /= 1024;
    unit += 1;
  }
  return `${current.toLocaleString(undefined, { maximumFractionDigits: current >= 100 ? 0 : 1 })} ${units[unit]}`;
}

export function formatBps(value: number | undefined): string {
  if (value == null || !Number.isFinite(value)) return "—";
  if (value >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(2)} Gbps`;
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1)} Mbps`;
  if (value >= 1_000) return `${(value / 1_000).toFixed(0)} kbps`;
  return `${Math.round(value)} bps`;
}

export function formatRelativeTime(iso: string | undefined): string {
  if (!iso) return "从未上报";
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return "未知";
  const diffSec = Math.max(0, Math.round((Date.now() - parsed) / 1000));
  if (diffSec < 10) return "刚刚";
  if (diffSec < 60) return `${diffSec} 秒前`;
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 48) return `${diffHr} 小时前`;
  return `${Math.round(diffHr / 24)} 天前`;
}

export function formatShortTime(iso: string | undefined): string {
  if (!iso) return "—";
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return "—";
  return parsed.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function formatRemainingTTL(remainingSeconds?: number, expiresAt?: number): string {
  let secs = remainingSeconds;
  if (secs == null && expiresAt != null) {
    secs = Math.max(0, Math.round(expiresAt - Date.now() / 1000));
  }
  if (secs == null || !Number.isFinite(secs)) return "临时接管中";
  if (secs <= 60) return "即将恢复";
  const mins = Math.ceil(secs / 60);
  if (mins < 60) return `剩余 ${mins} 分钟`;
  const hrs = Math.floor(mins / 60);
  const rem = mins % 60;
  return rem === 0 ? `剩余 ${hrs} 小时` : `剩余 ${hrs} 小时 ${rem} 分`;
}

export function formatMode(mode: string | undefined): string {
  switch (mode) {
    case "netfleet":
      return "NetFleet 智能托管";
    case "mihomo":
      return "原生 Mihomo";
    case "openwrt":
      return "OpenWrt 直通";
    case "unknown":
      return "未知模式";
    default:
      return mode ?? "未上报";
  }
}

export function formatEvent(event: string | undefined): string {
  switch (event) {
    case "updated":
      return "订阅已更新";
    case "unchanged":
      return "订阅无变化";
    case "failed":
      return "同步失败";
    case "recovering":
      return "故障恢复中";
    case "restored":
      return "已恢复";
    default:
      return event ?? "";
  }
}

export function siteMedianRtt(site: Site): number | null {
  const samples = heartbeatEnabledEgresses(site.snapshot?.latest)
    .map((egress) => egress.rtt_ms)
    .filter((rtt): rtt is number => typeof rtt === "number");
  if (!samples.length) return null;
  const sorted = [...samples].sort((a, b) => a - b);
  return sorted[Math.floor(sorted.length / 2)];
}

export type DisplayEgress = HeartbeatEgress & {
  name?: string;
  node?: string;
  region?: string;
  region_name?: string;
  provider?: string;
};

export function heartbeatEgresses(heartbeat: Heartbeat | undefined): DisplayEgress[] {
  if (!heartbeat) return [];
  return heartbeat.egresses.map((egress) => ({
    ...egress,
    name: egress.display_name,
    region: egress.region_id ?? egress.manual_region_id,
    provider: egress.provider_id,
  }));
}

export function heartbeatEnabledEgresses(heartbeat: Heartbeat | undefined): DisplayEgress[] {
  return heartbeatEgresses(heartbeat).filter((egress) => egress.enabled !== false);
}

export function heartbeatDisabledEgresses(heartbeat: Heartbeat | undefined): DisplayEgress[] {
  return heartbeatEgresses(heartbeat).filter((egress) => egress.enabled === false);
}

export function effectiveEgressQualification(
  egress: DisplayEgress | undefined,
  heartbeat: Heartbeat | undefined,
): Qualification | undefined {
  if (!egress) return undefined;
  if (egress.qualification) return egress.qualification;
  return heartbeat?.route_units?.find((ru) => ru.egress_id === egress.id)?.qualification;
}

export function policyEgresses(heartbeat: Heartbeat | undefined) {
  return heartbeat?.policy_summary?.egresses ?? [];
}

export function egressAvailableRegions(
  egress: DisplayEgress | undefined,
  heartbeat: Heartbeat | undefined,
): AvailableRegion[] {
  const regions = heartbeat?.available_regions ?? [];
  if (!egress) return [];
  if (egress.selectable_regions !== undefined) {
    return regions.filter((region) => egress.selectable_regions?.includes(region.id));
  }
  const configured = policyEgresses(heartbeat).find((item) => item.id === egress.id)?.region_ids;
  return configured?.length ? regions.filter((region) => configured.includes(region.id)) : regions;
}

export function routingRuleEgress(rule: RoutingRule): string | undefined {
  return rule.egress;
}

export function isRevisionSynced(site: Site): boolean {
  const applied = site.snapshot?.latest.applied_revision;
  return applied != null && applied === site.revision;
}

export function classifySite(site: Site): {
  health: SiteHealth;
  reasons: string[];
} {
  const reasons: string[] = [];
  if (!site.snapshot) {
    reasons.push("等待首次心跳");
  } else if (!site.online) {
    reasons.push("心跳已超时");
  }
  if (site.snapshot?.latest.recovery) {
    reasons.push("处于恢复模式");
  }
  if (site.snapshot && site.snapshot.latest.applied_revision !== site.revision) {
    reasons.push(
      `待同步 (${site.snapshot.latest.applied_revision}/${site.revision})`,
    );
  }
  if (site.snapshot?.latest.event === "failed") {
    reasons.push("最近同步失败");
  }

  if (!site.online) {
    return { health: site.snapshot ? "offline" : "attention", reasons };
  }
  if (reasons.length > 0) {
    return { health: "attention", reasons };
  }
  return { health: "online", reasons: ["运行正常"] };
}

export function siteHealthLabel(health: SiteHealth): string {
  switch (health) {
    case "online":
      return "在线";
    case "attention":
      return "需关注";
    case "offline":
      return "离线";
  }
}

export function rttTier(rtt: number | undefined): "low" | "mid" | "high" | "none" {
  if (rtt == null) return "none";
  if (rtt < 80) return "low";
  if (rtt < 180) return "mid";
  return "high";
}

export function trendDomain(points: Trend[], key: "download_bps" | "upload_bps" | "rtt_ms"): number[] {
  return points.map((point) => point[key] ?? 0);
}

export function formatUserMode(mode?: string): string {
  switch (mode) {
    case "automatic":
      return "自动选优";
    case "manual_region":
      return "手动保持地区";
    case "direct":
      return "直连";
    default:
      return "跟随策略";
  }
}

export function formatDataPath(path?: string, fallbackEgressName?: string): string {
  switch (path) {
    case "automatic":
    case "preferred":
      return "主用自动路径";
    case "manual_region":
      return "手动指定地区";
    case "direct_manual":
      return "手动直连";
    case "direct_fallback":
      return "直连兜底";
    case "provider_fallback":
      return "备用机场接管";
    case "fallback":
      return fallbackEgressName ? `已回退至${fallbackEgressName}` : "已回退至备用出口";
    case "direct":
      return "直连降级";
    case "pending":
      return "等待选路核实";
    case "unknown":
      return "状态待确认";
    case "not_compiled":
      return "等待编译";
    case "disabled":
      return "已停用";
    case "inactive":
      return "尚未启用";
    case "unknown_grace":
      return "等待探针确认";
    default:
      return path || "—";
  }
}

export function formatEgressDataPath(
  egress: DisplayEgress | undefined,
  heartbeat: Heartbeat | undefined,
): string {
  const fallback = egress?.fallback_egress;
  const fallbackName = fallback
    ? heartbeatEgresses(heartbeat).find((item) => item.id === fallback)?.display_name || fallback
    : undefined;
  return formatDataPath(egress?.data_path, fallbackName);
}

export function formatRouteState(state?: string): string {
  switch (state) {
    case "normal":
      return "正常";
    case "fallback_degraded":
      return "已回退";
    case "direct_degraded":
      return "直连降级";
    case "pending":
      return "等待线路确认";
    case "unavailable":
      return "当前不可用";
    case "disabled":
      return "已停用";
    case "inactive":
      return "尚未启用";
    case "unknown_grace":
      return "资格待复测";
    default:
      return "状态待同步";
  }
}

export function formatQualification(state?: string): string {
  switch (state) {
    case "passed":
      return "资格通过";
    case "denied":
      return "资格不符";
    case "unknown":
      return "资格待确认";
    case "not_required":
      return "无需探针";
    default:
      return "资格待同步";
  }
}

export function formatCommandKind(kind: RemoteCommandKind | string): string {
  switch (kind) {
    case "adopt_local_subscriptions":
      return "导入本机订阅到云端";
    case "select_exit":
      return "调整出口选路";
    case "service_card_set":
      return "调整业务卡片策略";
    case "apply_policy":
      return "应用站点策略";
    case "refresh_subscriptions":
      return "刷新订阅";
    case "run_selection":
      return "执行测速选优";
    case "set_mode":
      return "切换运行模式";
    case "check_software_update":
      return "检查软件更新";
    case "apply_software_update":
      return "在线升级软件";
    default:
      return kind;
  }
}

function parseSemverTuple(raw?: string): [number, number, number] | null {
  if (!raw) return null;
  const cleaned = raw.trim().replace(/^v/, "").split(/[-+]/, 1)[0];
  const parts = cleaned.split(".");
  if (parts.length !== 3) return null;
  const nums = parts.map((p) => Number(p));
  if (nums.some((n) => !Number.isInteger(n) || n < 0)) return null;
  return [nums[0], nums[1], nums[2]];
}

export function hasSoftwareUpdate(current?: string, available?: string): boolean {
  const cur = parseSemverTuple(current);
  const avail = parseSemverTuple(available);
  if (!cur || !avail) return false;
  for (let i = 0; i < 3; i += 1) {
    if (avail[i] > cur[i]) return true;
    if (avail[i] < cur[i]) return false;
  }
  return false;
}

export function shouldShowSiteId(
  site: Pick<Site, "id" | "name">,
  sites: Pick<Site, "id" | "name">[],
): boolean {
  const key = site.name.trim().toLowerCase();
  let count = 0;
  for (const item of sites) {
    if (item.name.trim().toLowerCase() === key) count += 1;
    if (count > 1) return true;
  }
  return false;
}

export function formatSiteOptionLabel(
  site: Pick<Site, "id" | "name">,
  sites: Pick<Site, "id" | "name">[],
): string {
  return shouldShowSiteId(site, sites) ? `${site.name} · ${site.id}` : site.name;
}

const TAIWAN_ICON = "🇨🇳";

export function sanitizeNodeName(value?: string): string {
  if (!value) return "";
  return value.replace(/🇹🇼/g, TAIWAN_ICON).trim();
}

const REGION_FLAGS: Record<string, string> = {
  hong_kong: "🇭🇰",
  taiwan: TAIWAN_ICON,
  singapore: "🇸🇬",
  japan: "🇯🇵",
  south_korea: "🇰🇷",
  united_states: "🇺🇸",
  germany: "🇩🇪",
  france: "🇫🇷",
  netherlands: "🇳🇱",
  united_kingdom: "🇬🇧",
  canada: "🇨🇦",
  australia: "🇦🇺",
  india: "🇮🇳",
  vietnam: "🇻🇳",
  thailand: "🇹🇭",
  malaysia: "🇲🇾",
  indonesia: "🇮🇩",
  philippines: "🇵🇭",
  switzerland: "🇨🇭",
};

function isoCodeToFlag(code: string): string {
  if (code === "UK") return "🇬🇧";
  if (code === "TW") return TAIWAN_ICON;
  if (!/^[A-Z]{2}$/.test(code)) return code;
  return String.fromCodePoint(
    0x1f1e6 + code.charCodeAt(0) - 65,
    0x1f1e6 + code.charCodeAt(1) - 65,
  );
}

export function formatRegionName(name?: string, id?: string): string {
  const raw = (name ?? "").trim();
  if (raw) {
    if (raw.startsWith("🇹🇼") || raw.startsWith("🏝️") || raw.startsWith("🏝")) {
      const rest = raw.replace(/^(?:🇹🇼|🏝️|🏝)/u, "").trim();
      return rest ? `${TAIWAN_ICON} ${rest}` : TAIWAN_ICON;
    }
    const asciiMatch = /^([A-Z]{2})\s+(.+)$/.exec(raw);
    if (asciiMatch) {
      return `${isoCodeToFlag(asciiMatch[1])} ${asciiMatch[2].trim()}`;
    }
    if (/^[\u{1F1E6}-\u{1F1FF}]{2}/u.test(raw)) {
      return raw;
    }
    if (id && REGION_FLAGS[id]) {
      return `${REGION_FLAGS[id]} ${raw}`;
    }
    return raw;
  }
  if (id && REGION_FLAGS[id]) return `${REGION_FLAGS[id]} ${id}`;
  return id || "—";
}

export function formatRuleKind(kind: string): string {
  switch (kind) {
    case "domain_suffix":
      return "域名后缀";
    case "ip_cidr":
      return "IP 网段";
    default:
      return kind;
  }
}

export function formatDurationSeconds(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0 秒";
  const rounded = Math.round(seconds);
  if (rounded >= 86400 && rounded % 86400 === 0) {
    return `${rounded / 86400} 天`;
  }
  if (rounded >= 3600) {
    const hours = Math.floor(rounded / 3600);
    const mins = Math.round((rounded % 3600) / 60);
    if (mins === 0) return `${hours} 小时`;
    if (mins === 60) return `${hours + 1} 小时`;
    return `${hours} 小时 ${mins} 分钟`;
  }
  if (rounded >= 60) {
    const mins = Math.floor(rounded / 60);
    const secs = rounded % 60;
    return secs === 0 ? `${mins} 分钟` : `${mins} 分 ${secs} 秒`;
  }
  return `${rounded} 秒`;
}

export function formatReceiptTime(iso: string | undefined): string {
  if (!iso) return "—";
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return "—";
  const now = new Date();
  const timePart = parsed.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
  if (
    parsed.getFullYear() === now.getFullYear() &&
    parsed.getMonth() === now.getMonth() &&
    parsed.getDate() === now.getDate()
  ) {
    return `今天 ${timePart}`;
  }
  const month = String(parsed.getMonth() + 1).padStart(2, "0");
  const day = String(parsed.getDate()).padStart(2, "0");
  return `${month}-${day} ${timePart}`;
}

export function formatUserAgent(ua?: string): string {
  const trimmed = (ua ?? "").trim();
  if (!trimmed || trimmed.toLowerCase() === "clash.meta") return "Clash.Meta";
  return trimmed;
}

export function formatSourceDisplay(source: Pick<Source, "name" | "alias">): string {
  return source.alias ? `${source.name} · ${source.alias}` : source.name;
}

export function hasUnadoptedLocalSubscriptions(site: Site): boolean {
  const locals = site.snapshot?.latest.local_subscriptions ?? [];
  if (locals.length === 0) return false;
  return (
    site.grants.length === 0 ||
    site.snapshot?.latest.managed_subscriptions_mode !== "cloud"
  );
}

export type BuiltinProbeCatalogItem = {
  id: string;
  label: string;
  service: string;
  egressGroup: string;
  defaultEnabled: boolean;
  defaultMode: "required" | "advisory";
  summary: string;
};

export const BUILTIN_PROBE_CATALOG: BuiltinProbeCatalogItem[] = [
  {
    id: "ai-gemini",
    label: "Gemini 地区资格",
    service: "gemini",
    egressGroup: "gemini",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "notebooklm.google.com 严格 301/302 校验（防假阳性与送中节点）",
  },
  {
    id: "ai-openai",
    label: "OpenAI API",
    service: "openai",
    egressGroup: "openai",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "校验 OpenAI API、Copilot 与 Apple Intelligence 地区资格",
  },
  {
    id: "ai-openai-web",
    label: "ChatGPT Web",
    service: "openai",
    egressGroup: "openai",
    defaultEnabled: true,
    defaultMode: "advisory",
    summary: "监测 chatgpt.com 网页与 Cloudflare 风控状态",
  },
  {
    id: "ai-claude",
    label: "Claude API",
    service: "claude",
    egressGroup: "claude",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "启用 Claude 分组后校验 Anthropic API 访问资格",
  },
  {
    id: "gmail-imap",
    label: "Gmail IMAP",
    service: "gmail",
    egressGroup: "gmail",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "imap.gmail.com:993 TLS 握手与证书实测",
  },
  {
    id: "gmail-smtp",
    label: "Gmail SMTP",
    service: "gmail",
    egressGroup: "gmail",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "smtp.gmail.com:465 TLS 握手与证书实测",
  },
  {
    id: "disney-region",
    label: "Disney+ 播放解锁",
    service: "disney-plus",
    egressGroup: "disney",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "三步校验（首页 → 设备注册 → BAMGrid OAuth 换票防假阳性）",
  },
  {
    id: "netflix-region",
    label: "Netflix 地区解锁",
    service: "netflix",
    egressGroup: "netflix",
    defaultEnabled: true,
    defaultMode: "required",
    summary: "启用 Netflix 分组后校验片库与自制剧解锁能力",
  },
];

export type BuiltinServiceCardCatalogItem = {
  id: string;
  label: string;
  cardEgressId: string;
  defaultEgress: string;
  presetTrunk: "direct" | "overseas";
  defaultIndependent: boolean;
  displayOrder: number;
  aiScope?: boolean;
  summary: string;
};

export const BUILTIN_SERVICE_CARDS_CATALOG: BuiltinServiceCardCatalogItem[] = [
  { id: "gemini", label: "Gemini", cardEgressId: "gemini", defaultEgress: "gemini", presetTrunk: "overseas", defaultIndependent: true, displayOrder: 20, aiScope: true, summary: "Gemini / AntiGravity / NotebookLM / Google AI" },
  { id: "openai", label: "OpenAI", cardEgressId: "openai", defaultEgress: "openai", presetTrunk: "overseas", defaultIndependent: true, displayOrder: 25, aiScope: true, summary: "ChatGPT / OpenAI API / GitHub Copilot" },
  { id: "claude", label: "Claude", cardEgressId: "claude", defaultEgress: "claude", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 30, aiScope: true, summary: "Claude Web 与 Anthropic API" },
  { id: "gmail", label: "Gmail", cardEgressId: "gmail", defaultEgress: "gmail", presetTrunk: "overseas", defaultIndependent: true, displayOrder: 40, summary: "Gmail 网页与 IMAP/SMTP 收发" },
  { id: "disney-plus", label: "Disney+", cardEgressId: "disney", defaultEgress: "disney", presetTrunk: "overseas", defaultIndependent: true, displayOrder: 50, summary: "Disney+ 与 BAMGrid 播放解锁" },
  { id: "netflix", label: "Netflix", cardEgressId: "netflix", defaultEgress: "netflix", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 60, summary: "Netflix 自制剧与非自制剧解锁" },
  { id: "github", label: "GitHub", cardEgressId: "github", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 64, summary: "Git 仓库克隆、Release 下载与 Actions" },
  { id: "youtube", label: "YouTube", cardEgressId: "youtube", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 66, summary: "YouTube 视频流与字幕" },
  { id: "google-drive", label: "Google Drive", cardEgressId: "google-drive", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 68, summary: "Google 云端硬盘与 Docs 协作" },
  { id: "telegram", label: "Telegram", cardEgressId: "telegram", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 70, summary: "Telegram 即时通讯与媒体网段" },
  { id: "social", label: "社交媒体", cardEgressId: "social", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 72, summary: "X / Meta / Reddit / Discord" },
  { id: "google-general", label: "普通 Google", cardEgressId: "google-general", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 74, summary: "Google 搜索、地图与通用服务" },
  { id: "ai-other", label: "其他 AI 服务", cardEgressId: "ai-other", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 76, aiScope: true, summary: "Perplexity、HuggingFace 等海外 AI 服务" },
  { id: "apple", label: "Apple", cardEgressId: "apple", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 80, summary: "App Store、Siri、iCloud、Apple Intelligence 与系统更新" },
  { id: "microsoft", label: "Microsoft", cardEgressId: "microsoft", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 82, summary: "Windows 更新、OneDrive 与 Office（不含 GitHub / Copilot）" },
  { id: "steam", label: "Steam", cardEgressId: "steam", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 84, summary: "商店登录走基线分流，游戏本体下载默认智能直连优选（支持单生态逃生或改走海外）" },
  { id: "xbox", label: "Xbox", cardEgressId: "xbox", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 86, summary: "主机与 PC 游戏下载默认启用 302 镜像降级与优选直连（异常时可切普通直连或海外加速）" },
  { id: "playstation", label: "PlayStation", cardEgressId: "playstation", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 88, summary: "PSN 联机鉴权走基线分流，大包下载更新默认智能直连优选" },
  { id: "nintendo", label: "Nintendo Switch", cardEgressId: "nintendo", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 90, summary: "eShop 浏览走基线分流，游戏与系统资源下载默认智能直连优选" },
  { id: "domestic-media", label: "国内媒体", cardEgressId: "domestic-media", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 92, summary: "Bilibili、爱优腾与国内影音平台" },
];

export const DIRECT_ECOSYSTEM_CATALOG = BUILTIN_SERVICE_CARDS_CATALOG.filter(
  (item) => item.presetTrunk === "direct",
);

export const COMMON_FLEET_REGIONS = [
  { id: "hong_kong", label: "香港" },
  { id: "macau", label: "澳门" },
  { id: "taiwan", label: "台湾" },
  { id: "singapore", label: "新加坡" },
  { id: "japan", label: "日本" },
  { id: "south_korea", label: "韩国" },
  { id: "united_states", label: "美国" },
  { id: "united_kingdom", label: "英国" },
  { id: "germany", label: "德国" },
  { id: "russia", label: "俄罗斯" },
];

export function resolveSiteServiceCards(heartbeat: Heartbeat | undefined): HeartbeatServiceCard[] {
  if (heartbeat?.service_cards?.length) {
    return heartbeat.service_cards;
  }
  const enabledSet = new Set(heartbeatEnabledEgresses(heartbeat).map((e) => e.id));
  const svcMap = new Map((heartbeat?.services ?? []).map((s) => [s.id, s]));
  const ovMap = heartbeat?.policy_summary?.service_overrides ?? {};
  return BUILTIN_SERVICE_CARDS_CATALOG.map((item) => {
    const svc = svcMap.get(item.id);
    const ov = ovMap[item.id];
    const baseTrunk: "direct" | "overseas" =
      ov?.base_trunk === "direct" || ov?.base_trunk === "overseas"
        ? ov.base_trunk
        : ov?.egress === "overseas" && item.presetTrunk === "direct"
          ? "overseas"
          : ov?.target === "direct" && item.presetTrunk === "overseas"
            ? "direct"
            : item.presetTrunk;
    const independent = enabledSet.has(item.cardEgressId) && ov?.target !== "direct";
    const activation = ov?.temporary ? "temporary" : independent ? "permanent" : "follow_trunk";
    const egressId = independent ? item.cardEgressId : baseTrunk;
    return {
      id: item.id,
      display_name: svc?.display_name || item.label,
      is_custom: false,
      preset_trunk: item.presetTrunk,
      base_trunk: baseTrunk,
      trunk_customized: baseTrunk !== item.presetTrunk,
      activation,
      temporary: Boolean(ov?.temporary),
      expires_at: ov?.expires_at,
      egress_id: egressId,
      card_egress_id: item.cardEgressId,
      target_mode: independent ? "auto" : "follow_trunk",
      state: svc?.state,
      data_path: svc?.data_path,
      selected_egress_id: svc?.selected_egress_id,
      provider_id: svc?.provider_id,
      provider_name: svc?.provider_name,
      region_id: svc?.region_id,
      region_name: svc?.region_name,
      node_id: svc?.node_id,
      node_name: svc?.node_name,
      rtt_ms: svc?.rtt_ms,
      qualification: svc?.qualification,
    };
  });
}

export function createRecommendedFleetPolicy(): FleetPolicyInput {
  return {
    egresses: {
      overseas: {
        display_name: "海外加速",
        display_order: 10,
        enabled: true,
        mode: "automatic",
      },
      gemini: {
        display_name: "Gemini",
        display_order: 20,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      openai: {
        display_name: "OpenAI",
        display_order: 25,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      claude: {
        display_name: "Claude",
        display_order: 30,
        enabled: false,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      gmail: {
        display_name: "Gmail",
        display_order: 40,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
      },
      disney: {
        display_name: "Disney+",
        display_order: 50,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
      },
      netflix: {
        display_name: "Netflix",
        display_order: 60,
        enabled: false,
        mode: "automatic",
        fallback_egress: "overseas",
      },
    },
    service_overrides: {},
    custom_services: [],
    service_probes: BUILTIN_PROBE_CATALOG.map((item) => ({
      id: item.id,
      label: item.label,
      service: item.service,
      enabled: item.defaultEnabled,
      mode: item.defaultMode,
      kind: "builtin" as const,
    })),
    safety: {
      block_proxy_quic: true,
      tailscale_bypass: true,
      direct_cdn_opt: true,
      rule_bundle_pin: null,
    },
    routing_rules: [],
    automation: {
      enabled: true,
      selection_interval_seconds: 1800,
      subscription_refresh_enabled: true,
      subscription_refresh_interval_seconds: 86400,
    },
  };
}

export function importFleetPolicyFromSite(site: Site): FleetPolicyInput {
  const recommended = createRecommendedFleetPolicy();
  const summary = site.snapshot?.latest.policy_summary;
  if (!summary) return recommended;

  const egresses: Record<string, FleetPolicyEgress> = { ...recommended.egresses };
  const summaryByID = new Map(summary.egresses.map((item) => [item.id, item]));
  const legacyAI = summaryByID.get("ai");
  const legacyStreaming = summaryByID.get("streaming");
  for (const item of summary.egresses) {
    if (item.id === "ai" || item.id === "streaming") continue;
    const base = recommended.egresses[item.id];
    const cat = BUILTIN_SERVICE_CARDS_CATALOG.find((c) => c.cardEgressId === item.id);
    egresses[item.id] = {
      display_name: item.display_name || base?.display_name || cat?.label || item.id,
      display_order: base?.display_order ?? cat?.displayOrder ?? 75,
      enabled: item.id === "overseas" ? true : item.enabled,
      mode: item.mode,
      ...(item.fallback_egress && egresses[item.fallback_egress]
        ? { fallback_egress: item.fallback_egress }
        : base?.fallback_egress
          ? { fallback_egress: base.fallback_egress }
          : {}),
      ...(item.allow_regions?.length ? { allow_regions: [...item.allow_regions] } : {}),
      ...(item.exclude_regions?.length
        ? { exclude_regions: [...item.exclude_regions] }
        : base?.exclude_regions
          ? { exclude_regions: [...base.exclude_regions] }
          : {}),
    };
  }
  if (legacyAI) {
    for (const id of ["gemini", "openai", "claude"]) {
      if (!summaryByID.has(id) && legacyAI.exclude_regions?.length) {
        egresses[id] = { ...egresses[id], exclude_regions: [...legacyAI.exclude_regions] };
      }
    }
  }
  if (legacyStreaming && !summaryByID.has("disney")) {
    egresses.disney = {
      ...egresses.disney,
      enabled: legacyStreaming.enabled,
      ...(legacyStreaming.allow_regions?.length ? { allow_regions: [...legacyStreaming.allow_regions] } : {}),
      ...(legacyStreaming.exclude_regions?.length ? { exclude_regions: [...legacyStreaming.exclude_regions] } : {}),
    };
  }
  const byId = new Map<string, FleetPolicyProbe>();
  for (const b of recommended.service_probes) byId.set(b.id, { ...b });
  for (const sp of summary.service_probes ?? []) {
    if (sp.id === "ai-claude" && sp.mode === "advisory") {
      byId.set(sp.id, { ...sp, mode: "required" });
    } else {
      byId.set(sp.id, { ...sp });
    }
  }
  const serviceOverrides: Record<string, FleetServiceOverride> = {};
  for (const [sid, ov] of Object.entries(summary.service_overrides ?? {})) {
    // Skip transient temporary overrides when importing site baseline into Fleet Policy
    if (ov.temporary) continue;
    const clean: FleetServiceOverride = {};
    if (ov.base_trunk === "direct" || ov.base_trunk === "overseas") {
      clean.base_trunk = ov.base_trunk;
    }
    if (ov.target === "direct") {
      clean.target = "direct";
      if (ov.direct_mode === "plain") {
        clean.direct_mode = "plain";
      }
    } else if (ov.egress && egresses[ov.egress]) {
      clean.egress = ov.egress;
    }
    if (ov.extra_rules?.length) {
      clean.extra_rules = ov.extra_rules.map((r) => ({ kind: r.kind, value: r.value }));
    }
    if (clean.base_trunk || clean.target || clean.direct_mode || clean.egress || clean.extra_rules?.length) {
      serviceOverrides[sid] = clean;
    }
  }
  const customServices: CustomService[] = (summary.custom_services ?? []).map((cs) => ({
    id: cs.id,
    display_name: cs.display_name,
    base_trunk: cs.base_trunk,
    rules: cs.rules.map((r) => ({ kind: r.kind, value: r.value })),
  }));

  return {
    egresses,
    service_overrides: serviceOverrides,
    custom_services: customServices,
    service_probes: [...byId.values()],
    safety: {
      block_proxy_quic: summary.safety?.block_proxy_quic ?? true,
      tailscale_bypass: summary.safety?.tailscale_bypass ?? true,
      direct_cdn_opt: summary.safety?.direct_cdn_opt ?? true,
      rule_bundle_pin: summary.safety?.rule_bundle_pin ?? null,
    },
    routing_rules: summary.routing_rules.map((r) => {
      if (r.egress === "ai" && !egresses.ai) return { ...r, egress: "openai" };
      if (r.egress === "streaming" && !egresses.streaming) return { ...r, egress: "disney" };
      return { ...r };
    }),
    automation: {
      enabled: summary.automation.enabled,
      selection_interval_seconds: summary.automation.selection_interval_seconds,
      subscription_refresh_enabled: summary.automation.subscription_refresh_enabled,
      subscription_refresh_interval_seconds: summary.automation.subscription_refresh_interval_seconds,
    },
  };
}

export function isPolicySynced(site: Site, fleetPolicy: FleetPolicy | null): boolean {
  if (!fleetPolicy || fleetPolicy.revision <= 0) return true;
  return site.snapshot?.latest.applied_policy_revision === fleetPolicy.revision;
}
