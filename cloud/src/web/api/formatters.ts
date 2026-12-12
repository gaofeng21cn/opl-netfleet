import type { DeviceClass, RemoteCommandKind } from "../../contracts.js";
import {
  formatMobileProfileSlug,
  formatMobileProfileTitle,
} from "../../shared/mobile-slug.js";
import { hasSoftwareUpdate } from "../../shared/semver.js";
import type { PublicMobileBundle, Site, Source } from "./types.js";

export {
  formatMobileProfileSlug,
  formatMobileProfileTitle,
  hasSoftwareUpdate,
};

export function formatBillingLabel(billing?: "subscription" | "buyout"): string {
  if (billing === "buyout") return "按量买断";
  if (billing === "subscription") return "包月套餐";
  return "未标注";
}

export function formatSeatSummary(
  source: Pick<Source, "max_concurrent_ips" | "allocated_ips">,
): { label: string; full: boolean; warn: boolean } {
  const used = source.allocated_ips ?? 0;
  const max = source.max_concurrent_ips;
  if (max == null) {
    return {
      label: used > 0 ? `不限 IP（已分配 ${used}）` : "不限并发 IP",
      full: false,
      warn: false,
    };
  }
  const full = used >= max;
  const warn = !full && max - used <= 1;
  return {
    label: `${used}/${max} 并发 IP${full ? " · 已满" : ` · 余 ${max - used}`}`,
    full,
    warn,
  };
}

export function formatMobileTopologySummary(
  bundle: Pick<PublicMobileBundle, "grants" | "provider_roles">,
): string {
  let primaryCount = 0;
  let reserveCount = 0;
  for (const gid of bundle.grants) {
    if (bundle.provider_roles[gid] === "reserve") reserveCount += 1;
    else primaryCount += 1;
  }
  if (primaryCount > 0 && reserveCount > 0) {
    return `${primaryCount} 主用 + ${reserveCount} 灾备`;
  }
  return `${bundle.grants.length} 主用优选`;
}

export function suggestDefaultMobileBundleName(
  existing: Array<Pick<PublicMobileBundle, "name">>,
): string {
  const taken = new Set(existing.map((b) => b.name.trim().toLowerCase()));
  const base = "NetFleet Mobile";
  if (!taken.has(base.toLowerCase())) return base;
  for (let i = 2; i <= 32; i += 1) {
    const candidate = `NetFleet Mobile ${i}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
  return base;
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

const HOST_NOISE_LABELS = new Set([
  "www",
  "sub",
  "subs",
  "api",
  "client",
  "portal",
  "subscribe",
  "link",
  "cdn",
  "cloud",
  "app",
  "my",
  "vip",
]);

export function deriveSlugId(
  rawName: string,
  urlOrHint = "",
  existingIds: Iterable<string> = [],
  options?: {
    prefix?: string;
    allowUnderscore?: boolean;
    maxLen?: number;
  },
): string {
  const prefix =
    (options?.prefix ?? "sub").toLowerCase().replace(/[^a-z0-9]/g, "") ||
    "item";
  const allowUnderscore = options?.allowUnderscore ?? true;
  const maxLen = Math.min(46, Math.max(8, options?.maxLen ?? 32));

  const stripTrailingTlds = (input: string): string =>
    input
      .trim()
      .replace(
        /(?:\.(?:com|net|org|cn|io|cc|me|xyz|top|cloud|vip|app|dev|hk|jp|sg|tw|invalid))+\s*$/i,
        "",
      );

  const cleanToken = (input: string): string => {
    const pattern = allowUnderscore ? /[^a-z0-9_-]+/g : /[^a-z0-9-]+/g;
    return input
      .toLowerCase()
      .replace(pattern, "-")
      .replace(/-{2,}/g, "-")
      .replace(/^[-_]+|[-_]+$/g, "");
  };

  let stem = cleanToken(stripTrailingTlds(rawName));

  if (stem.replace(/[-_]/g, "").length < 2 && urlOrHint.trim()) {
    try {
      const parsed = new URL(urlOrHint.trim());
      const parts = parsed.hostname
        .toLowerCase()
        .split(".")
        .filter(Boolean);
      const meaningful = parts.filter(
        (part, idx) =>
          idx < parts.length - 1 &&
          !HOST_NOISE_LABELS.has(part) &&
          part !== "com" &&
          part !== "net" &&
          part !== "org" &&
          part !== "cn" &&
          part !== "io",
      );
      const picked = meaningful[0] ?? parts[0] ?? "";
      const fromUrl = cleanToken(picked);
      if (fromUrl.length >= 2) stem = fromUrl;
    } catch {
      const fromHint = cleanToken(stripTrailingTlds(urlOrHint));
      if (fromHint.length >= 2) stem = fromHint;
    }
  }

  if (!stem || stem.length < 2) {
    const trimmedRaw = rawName.trim();
    if (trimmedRaw) {
      let h = 2166136261;
      for (let i = 0; i < trimmedRaw.length; i += 1) {
        h ^= trimmedRaw.charCodeAt(i);
        h = Math.imul(h, 16777619);
      }
      const hash4 = (h >>> 0).toString(36).padStart(4, "0").slice(-4);
      stem = `${prefix}-${hash4}`;
    } else {
      stem = prefix.length >= 2 ? prefix : `${prefix}-1`;
    }
  } else if (!/^[a-z]/.test(stem)) {
    stem = `${prefix}-${stem}`;
  }

  stem = stem.slice(0, maxLen).replace(/[-_]+$/g, "");
  if (stem.length < 2) {
    stem = `${prefix}-01`;
  }

  const taken = new Set(
    Array.from(existingIds, (item) => item.trim().toLowerCase()),
  );
  if (!taken.has(stem)) return stem;

  for (let i = 2; i <= 99; i += 1) {
    const suffix = `-${i}`;
    const base = stem.slice(0, maxLen - suffix.length).replace(/[-_]+$/g, "");
    const candidate = `${base}${suffix}`;
    if (!taken.has(candidate)) return candidate;
  }
  return `${prefix}-${Date.now().toString(36).slice(-6)}`;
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

export function isMobileSite(site: Pick<Site, "device_class">): boolean {
  return site.device_class === "mobile";
}

export function isActiveVisibleSite(
  site: Pick<Site, "device_class" | "online">,
): boolean {
  return !isMobileSite(site) || site.online;
}

export function formatDeviceClass(deviceClass?: DeviceClass): string {
  switch (deviceClass) {
    case "mobile":
      return "移动设备";
    case "desktop":
      return "桌面端";
    default:
      return "路由器网关";
  }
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
