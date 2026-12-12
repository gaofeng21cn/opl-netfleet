import { timingSafeEqual } from "node:crypto";
import type { Catalog, DeviceClass, Identity, Site } from "../contracts.js";
import { randomToken, readKey, sha256 } from "../crypto.js";
import {
  localSourceId,
  only,
  record,
  siteId,
  snapshot,
  validCommandReceipt,
  validHeartbeat,
  validOptionalText,
} from "../heartbeat.js";
import {
  asObject,
  bearerToken,
  computeSeatUsage,
  deriveSiteId,
  HEARTBEAT_TIMEOUT_MS,
  mergeReceipts,
  normalizeAdoptedSourceId,
  openSubscriptionPayload,
  readMasterKey,
  sealSubscriptionPayload,
  unauthorized,
  validDeviceId,
  validName,
  validQuotaResetDay,
  validSourceUrl,
  type AppContext,
} from "./app-context.js";
import type { AuthService } from "./auth-service.js";

export const DEVICE_CLASSES = new Set<DeviceClass>(["router", "desktop", "mobile"]);

function looksLikeScopedServiceGrant(token: string): boolean {
  const parts = token.split(".");
  if (parts.length !== 3) return false;
  try {
    const claims = JSON.parse(
      Buffer.from(parts[1]!, "base64url").toString("utf8"),
    ) as { service?: unknown; scope?: unknown };
    return (
      claims?.service === "netfleet_cloud" ||
      claims?.scope === "console:login" ||
      claims?.scope === "device:enroll"
    );
  } catch {
    return false;
  }
}

function applyAutoGrants(
  catalog: Catalog,
  owner: string,
  site: Site,
): { autoGrantedIds: string[]; skippedFullIds: string[] } {
  const usage = computeSeatUsage(catalog, owner);
  const subs = Object.values(catalog.subscriptions)
    .filter((sub) => sub.owner === owner)
    .sort((a, b) => a.id.localeCompare(b.id));
  const grantedIds: string[] = [];
  const skippedFullIds: string[] = [];
  for (const sub of subs) {
    if (grantedIds.length >= 16) break;
    const used = usage.get(sub.id)?.allocated_ips ?? 0;
    if (
      sub.max_concurrent_ips !== undefined &&
      used + 1 > sub.max_concurrent_ips
    ) {
      skippedFullIds.push(sub.id);
      continue;
    }
    grantedIds.push(sub.id);
  }
  if (grantedIds.length > 0) {
    site.grants = grantedIds;
    site.provider_roles = { ...(site.provider_roles ?? {}) };
    for (const id of grantedIds) {
      const sub = catalog.subscriptions[id];
      if (!site.provider_roles[id]) {
        site.provider_roles[id] =
          sub?.billing === "buyout" ? "reserve" : "primary";
      }
    }
    site.revision = Math.max(site.revision, 1);
  }
  return { autoGrantedIds: grantedIds, skippedFullIds };
}

export class AgentService {
  constructor(
    private readonly ctx: AppContext,
    private readonly auth: AuthService,
  ) {}

  async enroll(headers: Headers, body: unknown) {
    const input = asObject(body);
    if (!input) {
      return { status: 400, body: { error: "invalid_enroll_request" } };
    }

    const authorization = headers.get("authorization");
    let identity: Identity | null = null;
    if (authorization !== null) {
      const grantToken = bearerToken(authorization);
      if (!grantToken) return unauthorized;
      if (
        !only(input, [
          "name",
          "site_id",
          "device_id",
          "device_class",
          "auto_grant",
        ])
      ) {
        return { status: 400, body: { error: "invalid_enroll_request" } };
      }
      identity = this.ctx.identity.verifyGrant
        ? await this.ctx.identity.verifyGrant(grantToken, "device:enroll")
        : null;
      if (!identity && !looksLikeScopedServiceGrant(grantToken)) {
        const human = await this.auth.human(headers);
        identity = human?.identity ?? null;
      }
      if (!identity) return unauthorized;
    } else if (
      headers.get("cookie") &&
      !("email" in input) &&
      !("password" in input)
    ) {
      if (
        !only(input, [
          "name",
          "site_id",
          "device_id",
          "device_class",
          "auto_grant",
        ])
      ) {
        return { status: 400, body: { error: "invalid_enroll_request" } };
      }
      const human = await this.auth.human(headers);
      identity = human?.identity ?? null;
      if (!identity) return unauthorized;
    } else {
      if (
        !only(input, [
          "email",
          "password",
          "name",
          "site_id",
          "device_id",
          "device_class",
          "auto_grant",
        ]) ||
        typeof input.email !== "string" ||
        !input.email.trim() ||
        input.email.length > 254 ||
        typeof input.password !== "string" ||
        !input.password ||
        input.password.length > 512
      ) {
        return { status: 400, body: { error: "invalid_enroll_request" } };
      }
      if (
        this.ctx.identity.mode === "cloud" ||
        !this.ctx.identity.authenticatePassword
      ) {
        return unauthorized;
      }
      identity = await this.ctx.identity.authenticatePassword(
        input.email,
        input.password,
      );
      if (!identity) return unauthorized;
    }

    if (
      input.device_class !== undefined &&
      (typeof input.device_class !== "string" ||
        !DEVICE_CLASSES.has(input.device_class as DeviceClass))
    ) {
      return { status: 400, body: { error: "invalid_enroll_request" } };
    }
    if (
      input.auto_grant !== undefined &&
      typeof input.auto_grant !== "boolean"
    ) {
      return { status: 400, body: { error: "invalid_enroll_request" } };
    }
    const autoGrantEnabled = input.auto_grant !== false;

    const hasName = input.name !== undefined && input.name !== "";
    if (hasName && !validName(input.name)) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    const requestedSiteId =
      input.site_id === undefined || input.site_id === ""
        ? undefined
        : input.site_id;
    if (requestedSiteId !== undefined && !siteId(requestedSiteId)) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    const deviceId =
      input.device_id === undefined || input.device_id === ""
        ? undefined
        : input.device_id;
    if (deviceId !== undefined && !validDeviceId(deviceId)) {
      return { status: 400, body: { error: "invalid_device_id" } };
    }

    const deviceClass =
      typeof input.device_class === "string"
        ? (input.device_class as DeviceClass)
        : undefined;
    const owner = this.ctx.owner(identity);
    const maxSites = this.ctx.maxSitesFor(identity);
    const plain = randomToken();
    const tokenHash = sha256(plain);
    const customName = hasName ? (input.name as string).trim() : undefined;
    try {
      const enrolled = await this.ctx.store.change(owner, (catalog) => {
        const byDevice = deviceId
          ? Object.values(catalog.sites).find(
              (site) => site.owner === owner && site.device_id === deviceId,
            )
          : undefined;
        let existing = byDevice;
        if (!existing && requestedSiteId) {
          if (Object.hasOwn(catalog.sites, requestedSiteId)) {
            const candidate = catalog.sites[requestedSiteId]!;
            if (candidate.owner !== owner) throw new Error("site_exists");
            existing = candidate;
          }
        }
        if (existing) {
          existing.token_hash = tokenHash;
          if (customName) existing.name = customName;
          if (deviceId) existing.device_id = deviceId;
          if (deviceClass) existing.device_class = deviceClass;
          let autoGrantedIds: string[] = [];
          let skippedFullIds: string[] = [];
          if (autoGrantEnabled && existing.grants.length === 0) {
            const granted = applyAutoGrants(catalog, owner, existing);
            autoGrantedIds = granted.autoGrantedIds;
            skippedFullIds = granted.skippedFullIds;
          }
          return {
            result: {
              ok: true,
              site_id: existing.id,
              name: existing.name,
              revision: existing.revision,
              device_token: plain,
              enrolled: "repaired",
              ...(autoGrantedIds.length > 0
                ? { auto_granted_ids: autoGrantedIds }
                : {}),
              ...(skippedFullIds.length > 0
                ? { skipped_full_ids: skippedFullIds }
                : {}),
            },
            write: true,
          };
        }
        if (Object.keys(catalog.sites).length >= maxSites) {
          throw new Error("site_limit");
        }
        const displayName = customName || requestedSiteId || "Managed Gateway";
        const id =
          requestedSiteId ?? deriveSiteId(displayName, deviceId, catalog.sites);
        const createdSite: Site = {
          id,
          name: displayName,
          owner,
          revision: 0,
          grants: [],
          token_hash: tokenHash,
          ...(deviceId ? { device_id: deviceId } : {}),
          ...(deviceClass ? { device_class: deviceClass } : {}),
        };
        let autoGrantedIds: string[] = [];
        let skippedFullIds: string[] = [];
        if (autoGrantEnabled) {
          const granted = applyAutoGrants(catalog, owner, createdSite);
          autoGrantedIds = granted.autoGrantedIds;
          skippedFullIds = granted.skippedFullIds;
        }
        catalog.sites[id] = createdSite;
        return {
          result: {
            ok: true,
            site_id: id,
            name: displayName,
            revision: createdSite.revision,
            device_token: plain,
            enrolled: "created",
            ...(autoGrantedIds.length > 0
              ? { auto_granted_ids: autoGrantedIds }
              : {}),
            ...(skippedFullIds.length > 0
              ? { skipped_full_ids: skippedFullIds }
              : {}),
          },
          write: true,
        };
      });
      return { status: 200, body: enrolled };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !["site_exists", "site_limit"].includes(error.message)
      )
        throw error;
      return { status: 409, body: { error: error.message } };
    }
  }

  async unenroll(headers: Headers) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    const removed = await this.ctx.store.change(auth.owner, (catalog) => {
      const current = catalog.sites[auth.site.id];
      if (!current || current.token_hash !== auth.site.token_hash) {
        return { result: false };
      }
      delete current.token_hash;
      return { result: true, write: true };
    });
    return removed
      ? { status: 200, body: { ok: true, site_id: auth.site.id } }
      : unauthorized;
  }

  async heartbeat(headers: Headers, body: unknown) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    if (!validHeartbeat(body) || body.site_id !== auth.site.id)
      return { status: 400, body: { error: "invalid_heartbeat" } };
    const result = await this.ctx.store.heartbeat(
      auth.owner,
      auth.site.id,
      (catalog, old) => {
        const current = catalog.sites[auth.site.id];
        if (!current || current.token_hash !== auth.site.token_hash)
          return { result: null };
        const now = Date.now();
        let writeSite = false;
        const incomingReceipts = body.command_receipts ?? [];
        if (incomingReceipts.length > 0) {
          const doneIds = new Set(incomingReceipts.map((item) => item.id));
          const beforePending = current.pending_commands ?? [];
          const nextPending = beforePending.filter(
            (cmd) => !doneIds.has(cmd.id),
          );
          if (nextPending.length !== beforePending.length) {
            current.pending_commands = nextPending;
            writeSite = true;
          }
          const existingIds = new Set(
            (current.command_receipts ?? []).map((item) => item.id),
          );
          if (incomingReceipts.some((item) => !existingIds.has(item.id))) {
            current.command_receipts = mergeReceipts(
              current.command_receipts,
              incomingReceipts,
            );
            writeSite = true;
          }
        }
        if (
          (current.burst_until ?? 0) > 0 &&
          (current.burst_until ?? 0) <= now
        ) {
          delete current.burst_until;
          writeSite = true;
        }
        const pending = current.pending_commands ?? [];
        const desiredPolicyRev = catalog.fleet_policy?.revision ?? 0;
        const appliedPolicyRev = body.applied_policy_revision ?? 0;
        const desiredRuleBundleVer = this.ctx.ruleBundles.desiredVersion(
          catalog.fleet_policy?.safety?.rule_bundle_pin ?? null,
        );
        const pollInterval =
          pending.length > 0 ||
          (current.burst_until ?? 0) > now ||
          current.revision !== body.applied_revision ||
          (desiredPolicyRev > 0 && desiredPolicyRev !== appliedPolicyRev) ||
          (desiredRuleBundleVer !== null &&
            desiredRuleBundleVer !== body.applied_rule_bundle_version)
            ? 5
            : 60;
        return {
          result: {
            ok: true,
            desired_revision: current.revision,
            desired_policy_revision: desiredPolicyRev,
            ...(desiredRuleBundleVer
              ? { desired_rule_bundle_version: desiredRuleBundleVer }
              : {}),
            config_revision: current.config_revision ?? 0,
            server_time: new Date(now).toISOString(),
            poll_interval_seconds: pollInterval,
            pending_commands: pending,
          },
          snapshot: snapshot(old, body, now),
          writeSite,
        };
      },
    );
    return result ? { status: 200, body: result } : unauthorized;
  }

  async commandReceipt(headers: Headers, body: unknown) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    if (!validCommandReceipt(body)) {
      return { status: 400, body: { error: "invalid_command_receipt" } };
    }
    const updated = await this.ctx.store.change(auth.owner, (catalog) => {
      const current = catalog.sites[auth.site.id];
      if (!current || current.token_hash !== auth.site.token_hash) {
        return { result: null };
      }
      current.pending_commands = (current.pending_commands ?? []).filter(
        (cmd) => cmd.id !== body.id,
      );
      current.command_receipts = mergeReceipts(current.command_receipts, [
        body,
      ]);
      current.burst_until = Date.now() + 90000;
      return {
        result: {
          ok: true,
          pending_commands: current.pending_commands,
          command_receipts: current.command_receipts,
        },
        write: true,
      };
    });
    return updated ? { status: 200, body: updated } : unauthorized;
  }

  async adoptSubscriptions(headers: Headers, body: unknown) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, ["subscriptions"]) ||
      !Array.isArray(input.subscriptions) ||
      input.subscriptions.length === 0 ||
      input.subscriptions.length > 16
    ) {
      return { status: 400, body: { error: "invalid_subscription" } };
    }
    const items: {
      rawId: string;
      name: string;
      alias?: string;
      url: string;
      user_agent: string;
      info_url?: string;
      quota_reset_day?: number | null;
    }[] = [];
    for (const entry of input.subscriptions) {
      if (
        !record(entry) ||
        !only(entry, [
          "id",
          "name",
          "alias",
          "url",
          "user_agent",
          "info_url",
          "quota_reset_day",
        ]) ||
        !localSourceId(entry.id) ||
        !validName(entry.name) ||
        typeof entry.url !== "string" ||
        !validSourceUrl(entry.url) ||
        (entry.alias !== undefined && !validOptionalText(entry.alias, 120)) ||
        (entry.user_agent !== undefined &&
          !validOptionalText(entry.user_agent, 64)) ||
        (entry.info_url !== undefined &&
          entry.info_url !== "" &&
          (typeof entry.info_url !== "string" ||
            !validSourceUrl(entry.info_url))) ||
        !validQuotaResetDay(entry.quota_reset_day)
      ) {
        return { status: 400, body: { error: "invalid_subscription" } };
      }
      const ua =
        typeof entry.user_agent === "string" && entry.user_agent.trim()
          ? entry.user_agent.trim()
          : "clash.meta";
      items.push({
        rawId: entry.id,
        name: entry.name.trim(),
        alias: entry.alias?.trim(),
        url: entry.url,
        user_agent: ua,
        info_url: entry.info_url,
        quota_reset_day:
          entry.quota_reset_day === "" ? null : entry.quota_reset_day,
      });
    }

    const key = readMasterKey();
    try {
      const outcome = await this.ctx.store.change(auth.owner, (catalog) => {
        const current = catalog.sites[auth.site.id];
        if (!current || current.token_hash !== auth.site.token_hash) {
          throw new Error("unauthorized");
        }
        const adoptedIds: string[] = [];
        for (const item of items) {
          const id = normalizeAdoptedSourceId(
            item.rawId,
            catalog.subscriptions,
            auth.owner,
          );
          const subscription = catalog.subscriptions[id];
          if (
            !subscription &&
            Object.keys(catalog.subscriptions).length >= 64
          ) {
            throw new Error("subscription_limit");
          }
          const existing =
            subscription?.owner === auth.owner ? subscription : undefined;
          const aad = this.ctx.subscriptionAad(auth.owner, id);
          const alias = item.alias ?? existing?.alias;
          const quotaResetDay =
            item.quota_reset_day === undefined
              ? existing?.quota_reset_day
              : item.quota_reset_day;
          let infoUrl = item.info_url;
          if (infoUrl === undefined && existing?.has_info_url) {
            infoUrl = openSubscriptionPayload(
              existing.envelope,
              key,
              aad,
            ).info_url;
          }
          catalog.subscriptions[id] = {
            id,
            name: item.name,
            ...(alias ? { alias } : {}),
            user_agent: item.user_agent,
            ...(typeof quotaResetDay === "number"
              ? { quota_reset_day: quotaResetDay }
              : {}),
            ...(existing?.max_concurrent_ips !== undefined
              ? { max_concurrent_ips: existing.max_concurrent_ips }
              : {}),
            ...(existing?.billing ? { billing: existing.billing } : {}),
            ...(infoUrl ? { has_info_url: true } : {}),
            owner: auth.owner,
            fingerprint: sha256(item.url).slice(0, 12),
            envelope: sealSubscriptionPayload(
              { url: item.url, info_url: infoUrl },
              key,
              aad,
            ),
          };
          if (!adoptedIds.includes(id)) adoptedIds.push(id);
        }
        const usageBefore = computeSeatUsage(catalog, auth.owner);
        const grantableIds: string[] = [];
        const skippedFullIds: string[] = [];
        for (const id of adoptedIds) {
          if (current.grants.includes(id)) {
            grantableIds.push(id);
            continue;
          }
          const sub = catalog.subscriptions[id];
          const used = usageBefore.get(id)?.allocated_ips ?? 0;
          if (
            sub?.max_concurrent_ips !== undefined &&
            used + 1 > sub.max_concurrent_ips
          ) {
            skippedFullIds.push(id);
          } else {
            grantableIds.push(id);
          }
        }
        const mergedGrants = [
          ...new Set([...current.grants, ...grantableIds]),
        ].sort();
        if (mergedGrants.length > 16) {
          throw new Error("invalid_grants");
        }
        current.grants = mergedGrants;
        current.provider_roles = { ...(current.provider_roles ?? {}) };
        for (const id of grantableIds) {
          if (!current.provider_roles[id])
            current.provider_roles[id] = "primary";
        }
        current.revision += 1;
        current.burst_until = Date.now() + 90000;
        if (current.pending_commands?.length) {
          current.pending_commands = current.pending_commands.filter(
            (cmd) => cmd.kind !== "adopt_local_subscriptions",
          );
        }
        return {
          result: {
            ok: true,
            adopted_ids: adoptedIds,
            grants: current.grants,
            ...(skippedFullIds.length > 0
              ? { skipped_full_ids: skippedFullIds }
              : {}),
            revision: current.revision,
          },
          write: true,
        };
      });
      return { status: 200, body: outcome };
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      if (error.message === "unauthorized") return unauthorized;
      if (error.message === "subscription_limit")
        return { status: 409, body: { error: "subscription_limit" } };
      if (error.message === "invalid_grants")
        return { status: 400, body: { error: "invalid_grants" } };
      throw error;
    }
  }

  async subscriptions(headers: Headers) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    const catalog = await this.ctx.store.catalog(auth.owner);
    const key = readMasterKey();
    const current = catalog.sites[auth.site.id];
    if (
      !current ||
      current.owner !== auth.owner ||
      current.token_hash !== auth.site.token_hash
    ) {
      return unauthorized;
    }
    const rows = current.grants
      .map((id) => catalog.subscriptions[id])
      .filter((item): item is NonNullable<typeof item> => item?.owner === auth.owner)
      .map((subscription) => {
        const opened = openSubscriptionPayload(
          subscription.envelope,
          key,
          this.ctx.subscriptionAad(auth.owner, subscription.id),
        );
        return {
          id: subscription.id,
          name: subscription.name,
          ...(subscription.alias ? { alias: subscription.alias } : {}),
          url: opened.url,
          ...(subscription.user_agent
            ? { user_agent: subscription.user_agent }
            : {}),
          ...(opened.info_url ? { info_url: opened.info_url } : {}),
          ...(subscription.quota_reset_day !== undefined
            ? { quota_reset_day: subscription.quota_reset_day }
            : {}),
          role: current.provider_roles?.[subscription.id] ?? "primary",
        };
      });
    return {
      status: 200,
      body: {
        revision: current.revision,
        authoritative: rows.length > 0,
        subscriptions: rows,
      },
    };
  }

  async watchdog(headers: Headers) {
    const provided = bearerToken(headers.get("authorization"));
    const path = process.env.OPL_NETFLEET_CLOUD_WATCHDOG_SECRET_FILE;
    if (
      !provided ||
      !path ||
      !timingSafeEqual(
        Buffer.from(sha256(provided), "hex"),
        Buffer.from(sha256(readKey(path).toString("base64url")), "hex"),
      )
    )
      return unauthorized;
    const cutoff = Date.now() - HEARTBEAT_TIMEOUT_MS;
    const tenantIds = await this.ctx.store.listTenantIds();
    const sites: Array<{
      owner_actor_id: string;
      site_id: string;
      last_seen_at: string | null;
      overdue: boolean;
      recovering: boolean;
    }> = [];
    for (const ownerId of tenantIds) {
      const catalog = await this.ctx.store.catalog(ownerId);
      const ids = Object.keys(catalog.sites);
      if (!ids.length) continue;
      const snapshots = await this.ctx.store.snapshots(ownerId, ids);
      ids.forEach((id, index) => {
        const isMobile = catalog.sites[id]?.device_class === "mobile";
        const seen = snapshots[index]?.last_seen_at ?? null;
        const overdue = !isMobile && (!seen || Date.parse(seen) < cutoff);
        const recovering = snapshots[index]?.latest.recovery === true;
        if (overdue || recovering) {
          sites.push({
            owner_actor_id: ownerId,
            site_id: id,
            last_seen_at: seen,
            overdue,
            recovering,
          });
        }
      });
    }
    return {
      status: 200,
      body: {
        ok: true,
        overdue_count: sites.filter((site) => site.overdue).length,
        sites,
      },
    };
  }
}
