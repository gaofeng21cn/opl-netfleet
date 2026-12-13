import type {
  CustomService,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetServiceOverride,
  Heartbeat,
  HeartbeatServiceCard,
} from "../../contracts.js";
import { heartbeatEnabledEgresses } from "./telemetry.js";
import type { Site } from "./types.js";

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
    summary: "notebooklm.google.com 3 并发新鲜连接严格 301/302 校验（防轮转出口/双栈分裂与送中节点）",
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
  { id: "nintendo", label: "Nintendo Switch", cardEgressId: "nintendo", defaultEgress: "overseas", presetTrunk: "overseas", defaultIndependent: false, displayOrder: 78, summary: "Nintendo Switch eShop、联机服务与游戏更新默认走海外加速" },
  { id: "apple", label: "Apple", cardEgressId: "apple", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 80, summary: "App Store、Siri、iCloud、Apple Intelligence 与系统更新" },
  { id: "microsoft", label: "Microsoft", cardEgressId: "microsoft", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 82, summary: "Windows 更新、OneDrive 与 Office（不含 GitHub / Copilot）" },
  { id: "steam", label: "Steam", cardEgressId: "steam", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 84, summary: "商店登录走基线分流，游戏本体下载默认智能直连优选（支持单生态逃生或改走海外）" },
  { id: "xbox", label: "Xbox", cardEgressId: "xbox", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 86, summary: "主机与 PC 游戏下载默认启用 302 镜像降级与优选直连（异常时可切普通直连或海外加速）" },
  { id: "playstation", label: "PlayStation", cardEgressId: "playstation", defaultEgress: "direct", presetTrunk: "direct", defaultIndependent: false, displayOrder: 88, summary: "PSN 联机鉴权走基线分流，大包下载更新默认智能直连优选" },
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
