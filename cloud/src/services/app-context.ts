import { randomBytes } from "node:crypto";
import type {
  Catalog,
  CommandReceipt,
  Identity,
  MobileBundle,
  RemoteCommand,
  RemoteCommandKind,
  Site,
  Store,
  Subscription,
  SubscriptionSeatHolder,
} from "../contracts.js";
import { open, randomToken, readKey, seal, sha256 } from "../crypto.js";
import {
  identifier,
  only,
  record,
  sourceId,
  validBilling,
  validMaxConcurrentIps,
  validServiceCardActionPayload,
} from "../heartbeat.js";
import type { IdentityProvider } from "../identity.js";
import type { ProviderProxyCache } from "../mobile-compiler.js";
import type { OidcProvider } from "../oidc.js";
import type { RuleBundleRegistry } from "../rule-bundle.js";

export const SESSION_MAX_AGE_SECONDS = 30 * 24 * 60 * 60;
export const DEFAULT_MAX_SITES = 64;
export const MAX_MOBILE_BUNDLES = 32;
export const HEARTBEAT_TIMEOUT_MS = Number(
  process.env.OPL_NETFLEET_CLOUD_HEARTBEAT_TIMEOUT_MS ?? 180_000,
);
export const unauthorized = { status: 401, body: { error: "unauthorized" } };

export const bearerToken = (value: string | null) =>
  value?.match(/^Bearer ([^\s,]+)$/i)?.[1];

export const validName = (value: unknown): value is string =>
  typeof value === "string" &&
  !!value.trim() &&
  value.length <= 120 &&
  !/[\x00-\x1f\x7f]/.test(value);

export const validDeviceId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9_-]{8,64}$/.test(value);

export const asObject = (value: unknown): Record<string, unknown> | null =>
  record(value) ? value : null;

export interface AppContext {
  readonly store: Store;
  readonly identity: IdentityProvider;
  readonly ruleBundles: RuleBundleRegistry;
  readonly oidc: OidcProvider;
  readonly providerCache: ProviderProxyCache;
  owner(identity: Identity): string;
  maxSitesFor(identity: Identity): number;
  subscriptionAad(ownerId: string, id: string): string;
  sessionKey(): Buffer;
}

export function deriveSiteId(
  name: string,
  deviceId: string | undefined,
  sites: Record<string, { id: string }>,
): string {
  let base = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 36)
    .replace(/-+$/, "");
  if (!/^[a-z][a-z0-9-]{1,35}$/.test(base)) {
    const seed = deviceId
      ? sha256(deviceId).slice(0, 8)
      : sha256(randomToken()).slice(0, 8);
    base = `site-${seed}`;
  }
  if (!Object.hasOwn(sites, base)) return base;
  for (let i = 1; i <= 64; i += 1) {
    const candidate = `${base.slice(0, 40)}-${i}`;
    if (!Object.hasOwn(sites, candidate)) return candidate;
  }
  return `site-${sha256(randomToken()).slice(0, 10)}`;
}

export function deriveBundleId(
  name: string,
  bundles: Record<string, { id: string }>,
): string {
  let base = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 36)
    .replace(/-+$/, "");
  if (!/^[a-z][a-z0-9_-]{1,35}$/.test(base)) {
    base = `netfleet-${sha256(randomToken()).slice(0, 8)}`;
  }
  if (!Object.hasOwn(bundles, base)) return base;
  for (let i = 2; i <= 64; i += 1) {
    const candidate = `${base.slice(0, 40)}-${i}`;
    if (!Object.hasOwn(bundles, candidate)) return candidate;
  }
  return `netfleet-${sha256(randomToken()).slice(0, 10)}`;
}

export function validSourceUrl(value: string) {
  if (
    value.length > 2048 ||
    /[\s\x00-\x1f]/.test(value) ||
    !value.startsWith("https://")
  )
    return false;
  try {
    const url = new URL(value);
    return !!url.hostname && !url.username && !url.password && !url.hash;
  } catch {
    return false;
  }
}

export function validQuotaResetDay(
  value: unknown,
): value is number | null | "" | undefined {
  if (value === undefined || value === null || value === "") return true;
  return (
    typeof value === "number" &&
    Number.isSafeInteger(value) &&
    value >= 1 &&
    value <= 31
  );
}

export function validOptionalMaxIps(
  value: unknown,
): value is number | null | "" | undefined {
  if (value === undefined || value === null || value === "") return true;
  return validMaxConcurrentIps(value);
}

export function validOptionalBilling(
  value: unknown,
): value is "subscription" | "buyout" | null | "" | undefined {
  if (value === undefined || value === null || value === "") return true;
  return validBilling(value);
}

export type SeatUsageEntry = {
  allocated_ips: number;
  remaining_ips: number | null;
  seat_holders: SubscriptionSeatHolder[];
};

export class SeatLimitError extends Error {
  constructor(
    readonly details: {
      subscription_id: string;
      subscription_name: string;
      max_concurrent_ips: number;
      allocated_ips: number;
      seat_holders: SubscriptionSeatHolder[];
    },
  ) {
    super("subscription_ip_limit_exceeded");
  }
}

export function computeSeatUsage(
  catalog: Catalog,
  ownerId: string,
): Map<string, SeatUsageEntry> {
  const usage = new Map<string, SeatUsageEntry>();
  for (const sub of Object.values(catalog.subscriptions)) {
    if (sub.owner !== ownerId) continue;
    usage.set(sub.id, {
      allocated_ips: 0,
      remaining_ips:
        sub.max_concurrent_ips !== undefined ? sub.max_concurrent_ips : null,
      seat_holders: [],
    });
  }
  const sites = Object.values(catalog.sites)
    .filter((s) => s.owner === ownerId)
    .sort((a, b) => a.id.localeCompare(b.id));
  for (const site of sites) {
    for (const subId of new Set(site.grants)) {
      const entry = usage.get(subId);
      if (!entry) continue;
      entry.allocated_ips += 1;
      entry.seat_holders.push({
        kind: "site",
        id: site.id,
        name: site.name,
        ips: 1,
      });
    }
  }
  const bundles = Object.values(catalog.mobile_bundles ?? {})
    .filter((b) => b.owner === ownerId && Boolean(b.token_hash))
    .sort((a, b) => a.id.localeCompare(b.id));
  for (const bundle of bundles) {
    for (const subId of new Set(bundle.grants)) {
      const entry = usage.get(subId);
      if (!entry) continue;
      entry.allocated_ips += bundle.reserved_ips;
      entry.seat_holders.push({
        kind: "bundle",
        id: bundle.id,
        name: bundle.name,
        ips: bundle.reserved_ips,
      });
    }
  }
  for (const [subId, entry] of usage.entries()) {
    const sub = catalog.subscriptions[subId];
    entry.remaining_ips =
      sub?.max_concurrent_ips !== undefined
        ? Math.max(0, sub.max_concurrent_ips - entry.allocated_ips)
        : null;
  }
  return usage;
}

export function assertSeatLimits(
  catalog: Catalog,
  ownerId: string,
  checkedSubIds: Iterable<string>,
): Map<string, SeatUsageEntry> {
  const usage = computeSeatUsage(catalog, ownerId);
  for (const subId of new Set(checkedSubIds)) {
    const sub = catalog.subscriptions[subId];
    const entry = usage.get(subId);
    if (
      sub &&
      entry &&
      sub.max_concurrent_ips !== undefined &&
      entry.allocated_ips > sub.max_concurrent_ips
    ) {
      throw new SeatLimitError({
        subscription_id: sub.id,
        subscription_name: sub.name,
        max_concurrent_ips: sub.max_concurrent_ips,
        allocated_ips: entry.allocated_ips,
        seat_holders: entry.seat_holders,
      });
    }
  }
  return usage;
}

export function normalizeAdoptedSourceId(
  rawId: string,
  subscriptions: Record<string, Subscription>,
  ownerId: string,
): string {
  const existing = Object.hasOwn(subscriptions, rawId)
    ? subscriptions[rawId]
    : undefined;
  if (sourceId(rawId) && (!existing || existing.owner === ownerId)) {
    return rawId;
  }
  let base = rawId
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "_");
  if (!/^[a-z]/.test(base)) base = `sub_${base}`;
  base = base.slice(0, 44);
  if (!sourceId(base)) base = `sub_${sha256(rawId).slice(0, 8)}`;
  const ownerExisting = Object.hasOwn(subscriptions, base)
    ? subscriptions[base]
    : undefined;
  if (!ownerExisting || ownerExisting.owner === ownerId) return base;
  for (let i = 1; i <= 32; i += 1) {
    const candidate = `${base.slice(0, 40)}_${i}`;
    const taken = Object.hasOwn(subscriptions, candidate)
      ? subscriptions[candidate]
      : undefined;
    if (!taken || taken.owner === ownerId) return candidate;
  }
  return `sub_${sha256(randomToken()).slice(0, 10)}`;
}

export function sealSubscriptionPayload(
  payload: { url: string; info_url?: string },
  key: Buffer,
  aad: string,
): string {
  const body = JSON.stringify({
    v: 2,
    url: payload.url,
    ...(payload.info_url ? { info_url: payload.info_url } : {}),
  });
  return seal(body, key, aad);
}

export function openSubscriptionPayload(
  envelope: string,
  key: Buffer,
  aad: string,
): { url: string; info_url?: string } {
  const plain = open(envelope, key, aad);
  if (plain.startsWith("{")) {
    try {
      const parsed = JSON.parse(plain) as { url?: unknown; info_url?: unknown };
      if (typeof parsed.url === "string") {
        return {
          url: parsed.url,
          ...(typeof parsed.info_url === "string" && parsed.info_url
            ? { info_url: parsed.info_url }
            : {}),
        };
      }
    } catch {
      // Fallback to raw plain string
    }
  }
  return { url: plain };
}

export function publicSubscription(sub: Subscription, seat?: SeatUsageEntry) {
  return {
    id: sub.id,
    name: sub.name,
    ...(sub.alias ? { alias: sub.alias } : {}),
    ...(sub.user_agent ? { user_agent: sub.user_agent } : {}),
    ...(sub.quota_reset_day !== undefined
      ? { quota_reset_day: sub.quota_reset_day }
      : {}),
    ...(sub.max_concurrent_ips !== undefined
      ? { max_concurrent_ips: sub.max_concurrent_ips }
      : {}),
    ...(sub.billing ? { billing: sub.billing } : {}),
    ...(sub.has_info_url ? { has_info_url: true } : {}),
    fingerprint: sub.fingerprint,
    allocated_ips: seat?.allocated_ips ?? 0,
    remaining_ips:
      seat !== undefined
        ? seat.remaining_ips
        : sub.max_concurrent_ips !== undefined
          ? sub.max_concurrent_ips
          : null,
    seat_holders: seat?.seat_holders ?? [],
  };
}

export function publicMobileBundle(bundle: MobileBundle) {
  return {
    id: bundle.id,
    name: bundle.name,
    ...(bundle.tier ? { tier: bundle.tier } : {}),
    reserved_ips: bundle.reserved_ips,
    grants: bundle.grants,
    provider_roles: bundle.provider_roles,
    provider_delivery: bundle.provider_delivery,
    bypass_ssids: bundle.bypass_ssids ?? [],
    revision: bundle.revision,
    token_active: Boolean(bundle.token_hash),
    ...(bundle.last_pulled_at ? { last_pulled_at: bundle.last_pulled_at } : {}),
    created_at: bundle.created_at,
    updated_at: bundle.updated_at,
  };
}

export function commandId() {
  return `cmd-${randomBytes(9).toString("base64url")}`;
}

export function enqueueCommand(
  site: Site,
  kind: RemoteCommandKind,
  payload: Record<string, unknown> | undefined,
  configRevision: number,
): RemoteCommand {
  const cmd: RemoteCommand = {
    id: commandId(),
    kind,
    ...(payload && Object.keys(payload).length ? { payload } : {}),
    created_at: new Date().toISOString(),
    config_revision: configRevision,
  };
  const pending = [...(site.pending_commands ?? [])].filter((existing) => {
    if (existing.kind !== kind) return true;
    if (kind === "select_exit") {
      return existing.payload?.egress_id !== payload?.egress_id;
    }
    if (kind === "service_card_set") {
      return existing.payload?.id !== payload?.id;
    }
    return false;
  });
  pending.push(cmd);
  site.pending_commands = pending.slice(-20);
  return cmd;
}

export function mergeReceipts(
  existing: CommandReceipt[] | undefined,
  incoming: CommandReceipt[],
): CommandReceipt[] {
  const merged = [...incoming, ...(existing ?? [])];
  const seen = new Set<string>();
  const out: CommandReceipt[] = [];
  for (const item of merged) {
    if (seen.has(item.id)) continue;
    seen.add(item.id);
    out.push(item);
    if (out.length >= 20) break;
  }
  return out;
}

export function validateSiteActionPayload(
  kind: RemoteCommandKind,
  rawPayload: unknown,
): {
  payload?: Record<string, unknown>;
  error?: { status: number; code: string };
} {
  const payload = rawPayload === undefined ? undefined : asObject(rawPayload);
  if (rawPayload !== undefined && !payload) {
    return { error: { status: 400, code: "invalid_action" } };
  }
  if (kind === "select_exit") {
    if (
      !payload ||
      !only(payload, ["egress_id", "mode", "region_id"]) ||
      !identifier(payload.egress_id) ||
      (payload.mode !== "automatic" && payload.mode !== "region") ||
      (payload.mode === "region" && !identifier(payload.region_id)) ||
      (payload.mode !== "region" && payload.region_id !== undefined)
    ) {
      return { error: { status: 400, code: "invalid_exit_selection" } };
    }
  } else if (kind === "service_card_set") {
    if (!payload || !validServiceCardActionPayload(payload)) {
      return { error: { status: 400, code: "invalid_action" } };
    }
  } else if (kind === "set_mode") {
    if (
      !payload ||
      !only(payload, ["mode", "allow_offline_disconnect"]) ||
      (payload.mode !== "netfleet" &&
        payload.mode !== "mihomo" &&
        payload.mode !== "openwrt") ||
      (payload.allow_offline_disconnect !== undefined &&
        typeof payload.allow_offline_disconnect !== "boolean")
    ) {
      return { error: { status: 400, code: "invalid_operating_mode" } };
    }
  } else if (kind === "apply_software_update") {
    if (payload) {
      if (!only(payload, ["component", "version"])) {
        return { error: { status: 400, code: "invalid_action" } };
      }
      if (
        payload.component !== undefined &&
        payload.component !== "netfleet" &&
        payload.component !== "all" &&
        payload.component !== "mihomo" &&
        payload.component !== "opl-netfleet" &&
        payload.component !== "luci-app-netfleet"
      ) {
        return { error: { status: 400, code: "invalid_action" } };
      }
      if (
        payload.version !== undefined &&
        (typeof payload.version !== "string" ||
          !/^[A-Za-z0-9.+_-]{1,32}$/.test(payload.version))
      ) {
        return { error: { status: 400, code: "invalid_action" } };
      }
    }
  } else if (payload && Object.keys(payload).length > 0) {
    return { error: { status: 400, code: "invalid_action" } };
  }
  return { payload: payload ?? undefined };
}

export function readMasterKey(): Buffer {
  return readKey(process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE);
}
