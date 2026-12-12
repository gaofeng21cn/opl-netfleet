import type {
  AvailableRegion,
  FleetPolicy,
  Heartbeat,
  HeartbeatEgress,
  Qualification,
  RoutingRule,
  Trend,
} from "../../contracts.js";
import { formatDataPath, isMobileSite } from "./formatters.js";
import type { Site, SiteHealth, Source } from "./types.js";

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

export type SiteSyncEvaluation = {
  synced: boolean;
  tone: "synced" | "pending" | "offline";
  label: string;
  summary: string;
  subSynced: boolean;
  policySynced: boolean;
  pendingCount: number;
};

export function evaluateSiteSync(
  site: Site,
  fleetPolicy?: FleetPolicy | null,
): SiteSyncEvaluation {
  const pendingCount = site.pending_commands?.length ?? 0;
  const subSynced = isRevisionSynced(site);
  const policyActive = Boolean(fleetPolicy && fleetPolicy.revision > 0);
  const policySynced = isPolicySynced(site, fleetPolicy ?? null);
  const latest = site.snapshot?.latest;

  if (isMobileSite(site) && !site.online) {
    if (!site.snapshot) {
      return {
        synced: false,
        tone: "pending",
        label: "待首次使用",
        summary: "移动设备首次使用时将自动同步",
        subSynced: false,
        policySynced: false,
        pendingCount,
      };
    }
    const allAligned = subSynced && policySynced && pendingCount === 0;
    return {
      synced: allAligned,
      tone: allAligned ? "synced" : "pending",
      label: allAligned ? "按需同步" : "待下次使用同步",
      summary: allAligned
        ? "移动设备休眠中 · 配置已对齐"
        : "移动设备下次使用时将自动应用待定变更",
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  if (!site.snapshot) {
    return {
      synced: false,
      tone: "pending",
      label: "待首次连接",
      summary: "等待路由器首次上报状态",
      subSynced: false,
      policySynced: false,
      pendingCount,
    };
  }

  if (!site.online) {
    const allAligned = subSynced && policySynced && pendingCount === 0;
    return {
      synced: allAligned,
      tone: "offline",
      label: allAligned ? "离线前已同步" : "离线待下发",
      summary: allAligned
        ? "离线前配置已对齐"
        : "设备上线后将自动应用待定变更",
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  if (pendingCount > 0) {
    return {
      synced: false,
      tone: "pending",
      label: "指令下发中",
      summary: `${pendingCount} 项远程操作正在同步至路由器`,
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  if (!subSynced && !policySynced && fleetPolicy) {
    return {
      synced: false,
      tone: "pending",
      label: "配置同步中",
      summary: `订阅与统一策略 v${fleetPolicy.revision} 正在下发`,
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  if (!policySynced && fleetPolicy) {
    return {
      synced: false,
      tone: "pending",
      label: "策略同步中",
      summary: `统一策略 v${latest?.applied_policy_revision ?? 0} → v${fleetPolicy.revision}`,
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  if (!subSynced) {
    return {
      synced: false,
      tone: "pending",
      label: "订阅同步中",
      summary: `订阅配置 v${latest?.applied_revision ?? 0} → v${site.revision}`,
      subSynced,
      policySynced,
      pendingCount,
    };
  }

  return {
    synced: true,
    tone: "synced",
    label: "已同步",
    summary:
      policyActive && fleetPolicy
        ? `已对齐统一策略 v${fleetPolicy.revision}`
        : `本机独立策略 · 授权 ${site.grants.length} 条订阅`,
    subSynced,
    policySynced,
    pendingCount,
  };
}

export type AggregatedSourceQuota = {
  sourceId: string;
  remaining_bytes?: number;
  total_bytes?: number;
  reportedBySiteId: string;
  reportedBySiteName: string;
  reportedAt: string;
  exhausted: boolean;
  lowWarning: boolean;
  ratio: number | null;
};

export function aggregateSourceQuotas(
  sources: Source[],
  sites: Site[],
): Map<string, AggregatedSourceQuota> {
  const result = new Map<string, AggregatedSourceQuota>();
  if (!sources.length || !sites.length) return result;

  const canonicalByAlias = new Map<string, string>();
  for (const src of sources) {
    canonicalByAlias.set(src.id, src.id);
    canonicalByAlias.set(src.id.toLowerCase(), src.id);
    canonicalByAlias.set(src.id.replace(/-/g, "_").toLowerCase(), src.id);
  }

  const bestSeenAt = new Map<string, number>();

  for (const site of sites) {
    const snap = site.snapshot;
    if (!snap) continue;
    const quotas = snap.latest.quotas ?? [];
    if (!quotas.length) continue;

    const seenMs = Date.parse(snap.last_seen_at);
    const rankMs = Number.isFinite(seenMs) ? seenMs : 0;

    const siteMap = new Map<string, string>(canonicalByAlias);
    for (const p of snap.latest.policy_summary?.providers ?? []) {
      const matched =
        canonicalByAlias.get(p.id.toLowerCase()) ??
        canonicalByAlias.get(p.section.toLowerCase());
      if (matched) {
        siteMap.set(p.id.toLowerCase(), matched);
        siteMap.set(p.section.toLowerCase(), matched);
      }
    }

    for (const q of quotas) {
      const sourceId =
        siteMap.get(q.provider.toLowerCase()) ??
        siteMap.get(q.provider.replace(/-/g, "_").toLowerCase());
      if (!sourceId) continue;

      const prevMs = bestSeenAt.get(sourceId) ?? -1;
      const prev = result.get(sourceId);
      const hasNumbers = q.remaining_bytes != null;
      const prevHasNumbers = prev?.remaining_bytes != null;
      if (
        prev &&
        ((prevHasNumbers && !hasNumbers) ||
          (prevHasNumbers === hasNumbers && rankMs < prevMs))
      ) {
        continue;
      }

      const ratio =
        q.remaining_bytes != null && q.total_bytes != null && q.total_bytes > 0
          ? Math.max(0, Math.min(1, remainingRatioSafe(q.remaining_bytes, q.total_bytes)))
          : null;
      const exhausted = q.remaining_bytes === 0;
      const lowWarning = !exhausted && ratio !== null && ratio <= 0.15;

      bestSeenAt.set(sourceId, rankMs);
      result.set(sourceId, {
        sourceId,
        remaining_bytes: q.remaining_bytes,
        total_bytes: q.total_bytes,
        reportedBySiteId: site.id,
        reportedBySiteName: site.name,
        reportedAt: snap.last_seen_at,
        exhausted,
        lowWarning,
        ratio,
      });
    }
  }

  return result;
}

function remainingRatioSafe(remaining: number, total: number): number {
  return total > 0 ? remaining / total : 0;
}

export function classifySite(
  site: Site,
  fleetPolicy?: FleetPolicy | null,
): {
  health: SiteHealth;
  reasons: string[];
} {
  if (isMobileSite(site) && !site.online) {
    return {
      health: "standby",
      reasons: [
        site.snapshot ? "移动设备休眠中 · 按需上线" : "移动设备待首次使用",
      ],
    };
  }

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
      `订阅同步中 (${site.snapshot.latest.applied_revision}/${site.revision})`,
    );
  }
  if (site.snapshot && fleetPolicy && !isPolicySynced(site, fleetPolicy)) {
    reasons.push(
      `策略同步中 (v${site.snapshot.latest.applied_policy_revision ?? 0} → v${fleetPolicy.revision})`,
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
    case "standby":
      return "休眠中";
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

export function isPolicySynced(site: Site, fleetPolicy: FleetPolicy | null): boolean {
  if (!fleetPolicy || fleetPolicy.revision <= 0) return true;
  return site.snapshot?.latest.applied_policy_revision === fleetPolicy.revision;
}
