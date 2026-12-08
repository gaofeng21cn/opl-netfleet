import type {
  FleetPolicy,
  MobileBundle,
  MobileBundleTier,
  MobileProviderDelivery,
  Subscription,
} from "../contracts.js";
import { randomToken, sha256 } from "../crypto.js";
import {
  bundleId,
  only,
  record,
  sourceId,
  validBypassSsids,
  validMobileBundleTier,
  validMobileProviderDelivery,
  validReservedIps,
} from "../heartbeat.js";
import { compileMobileProfile } from "../mobile-compiler.js";
import {
  formatMobileProfileSlug,
  formatMobileProfileTitle,
} from "../shared/mobile-slug.js";
import {
  asObject,
  assertSeatLimits,
  deriveBundleId,
  MAX_MOBILE_BUNDLES,
  openSubscriptionPayload,
  publicMobileBundle,
  readMasterKey,
  SeatLimitError,
  unauthorized,
  validName,
  type AppContext,
} from "./app-context.js";
import type { AuthService } from "./auth-service.js";

export class MobileService {
  constructor(
    private readonly ctx: AppContext,
    private readonly auth: AuthService,
  ) {}

  private async resolveBundleByToken(rawToken: string): Promise<{
    owner: string;
    bundle: MobileBundle;
    subscriptions: Record<string, Subscription>;
    fleet_policy?: FleetPolicy;
  } | null> {
    if (typeof rawToken !== "string" || !/^[A-Za-z0-9_-]{43}$/.test(rawToken)) {
      return null;
    }
    const tokenHash = sha256(rawToken);
    if (this.ctx.store.resolveBundleToken) {
      const binding = await this.ctx.store.resolveBundleToken(tokenHash);
      if (!binding) return null;
      if (this.ctx.store.bundleContext) {
        const ctx = await this.ctx.store.bundleContext(
          binding.owner,
          binding.bundle_id,
        );
        if (
          !ctx.bundle ||
          ctx.bundle.owner !== binding.owner ||
          ctx.bundle.token_hash !== tokenHash
        ) {
          return null;
        }
        return {
          owner: binding.owner,
          bundle: ctx.bundle,
          subscriptions: ctx.subscriptions,
          fleet_policy: ctx.fleet_policy,
        };
      }
      const catalog = await this.ctx.store.catalog(binding.owner);
      const bundle = catalog.mobile_bundles?.[binding.bundle_id];
      if (
        !bundle ||
        bundle.owner !== binding.owner ||
        bundle.token_hash !== tokenHash
      ) {
        return null;
      }
      return {
        owner: binding.owner,
        bundle,
        subscriptions: catalog.subscriptions,
        fleet_policy: catalog.fleet_policy,
      };
    }

    for (const ownerId of await this.ctx.store.listTenantIds()) {
      const catalog = await this.ctx.store.catalog(ownerId);
      const bundle = Object.values(catalog.mobile_bundles ?? {}).find(
        (item) => item.owner === ownerId && item.token_hash === tokenHash,
      );
      if (bundle) {
        return {
          owner: ownerId,
          bundle,
          subscriptions: catalog.subscriptions,
          fleet_policy: catalog.fleet_policy,
        };
      }
    }
    return null;
  }

  async listMobileBundles(headers: Headers) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.ctx.store.catalog(auth.owner);
    return {
      status: 200,
      body: {
        mobile_bundles: Object.values(catalog.mobile_bundles ?? {})
          .filter((item) => item.owner === auth.owner)
          .sort((a, b) => a.id.localeCompare(b.id))
          .map(publicMobileBundle),
      },
    };
  }

  async createMobileBundle(headers: Headers, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, [
        "id",
        "name",
        "tier",
        "reserved_ips",
        "grants",
        "provider_roles",
        "provider_delivery",
        "bypass_ssids",
      ]) ||
      !validName(input.name) ||
      (input.id !== undefined && input.id !== "" && !bundleId(input.id)) ||
      (input.tier !== undefined && !validMobileBundleTier(input.tier)) ||
      (input.reserved_ips !== undefined &&
        !validReservedIps(input.reserved_ips)) ||
      !Array.isArray(input.grants) ||
      input.grants.length === 0 ||
      input.grants.length > 16 ||
      !input.grants.every(sourceId) ||
      (input.provider_delivery !== undefined &&
        !validMobileProviderDelivery(input.provider_delivery)) ||
      (input.bypass_ssids !== undefined && !validBypassSsids(input.bypass_ssids))
    ) {
      return { status: 400, body: { error: "invalid_mobile_bundle" } };
    }

    const rawRoles: Record<string, "primary" | "reserve"> = {};
    if (input.provider_roles !== undefined) {
      if (!record(input.provider_roles)) {
        return { status: 400, body: { error: "invalid_mobile_bundle" } };
      }
      for (const [k, v] of Object.entries(input.provider_roles)) {
        if (!sourceId(k) || (v !== "primary" && v !== "reserve")) {
          return { status: 400, body: { error: "invalid_mobile_bundle" } };
        }
        rawRoles[k] = v;
      }
    }

    const tier: MobileBundleTier | undefined = input.tier;
    const reservedIps = input.reserved_ips ?? 1;
    const providerDelivery: MobileProviderDelivery =
      input.provider_delivery ?? "proxy_url";
    const bypassSsids = input.bypass_ssids
      ? [...new Set(input.bypass_ssids)]
      : [];
    const grants = [...new Set(input.grants as string[])].sort();
    const providerRoles: Record<string, "primary" | "reserve"> = {};
    for (const g of grants) {
      providerRoles[g] = rawRoles[g] ?? "primary";
    }
    const plain = randomToken();
    const tokenHash = sha256(plain);
    const nowIso = new Date().toISOString();

    try {
      const created = await this.ctx.store.change(auth.owner, (catalog) => {
        catalog.mobile_bundles ??= {};
        if (Object.keys(catalog.mobile_bundles).length >= MAX_MOBILE_BUNDLES) {
          throw new Error("bundle_limit");
        }
        if (
          grants.some(
            (subId) => catalog.subscriptions[subId]?.owner !== auth.owner,
          )
        ) {
          throw new Error("subscription_not_found");
        }
        const explicitId =
          typeof input.id === "string" && input.id ? input.id : undefined;
        const id =
          explicitId ??
          deriveBundleId(input.name as string, catalog.mobile_bundles);
        if (Object.hasOwn(catalog.mobile_bundles, id)) {
          throw new Error("bundle_exists");
        }
        const bundle: MobileBundle = {
          id,
          name: (input.name as string).trim(),
          owner: auth.owner,
          ...(tier ? { tier } : {}),
          reserved_ips: reservedIps,
          grants,
          provider_roles: providerRoles,
          provider_delivery: providerDelivery,
          ...(bypassSsids.length > 0 ? { bypass_ssids: bypassSsids } : {}),
          revision: 1,
          token_hash: tokenHash,
          created_at: nowIso,
          updated_at: nowIso,
        };
        catalog.mobile_bundles[id] = bundle;
        assertSeatLimits(catalog, auth.owner, grants);
        return { result: publicMobileBundle(bundle), write: true };
      });
      return {
        status: 201,
        body: { bundle: created, bundle_token: plain },
      };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      if (!(error instanceof Error)) throw error;
      if (error.message === "subscription_not_found") {
        return { status: 400, body: { error: "subscription_not_found" } };
      }
      if (["bundle_exists", "bundle_limit"].includes(error.message)) {
        return { status: 409, body: { error: error.message } };
      }
      throw error;
    }
  }

  async updateMobileBundle(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      Object.keys(input).length === 0 ||
      !only(input, [
        "name",
        "tier",
        "reserved_ips",
        "grants",
        "provider_roles",
        "provider_delivery",
        "bypass_ssids",
      ]) ||
      (input.name !== undefined && !validName(input.name)) ||
      (input.tier !== undefined &&
        input.tier !== null &&
        !validMobileBundleTier(input.tier)) ||
      (input.reserved_ips !== undefined &&
        !validReservedIps(input.reserved_ips)) ||
      (input.grants !== undefined &&
        (!Array.isArray(input.grants) ||
          input.grants.length === 0 ||
          input.grants.length > 16 ||
          !input.grants.every(sourceId))) ||
      (input.provider_delivery !== undefined &&
        !validMobileProviderDelivery(input.provider_delivery)) ||
      (input.bypass_ssids !== undefined && !validBypassSsids(input.bypass_ssids))
    ) {
      return { status: 400, body: { error: "invalid_mobile_bundle" } };
    }

    let incomingRoles: Record<string, "primary" | "reserve"> | undefined;
    if (input.provider_roles !== undefined) {
      if (!record(input.provider_roles)) {
        return { status: 400, body: { error: "invalid_mobile_bundle" } };
      }
      incomingRoles = {};
      for (const [k, v] of Object.entries(input.provider_roles)) {
        if (!sourceId(k) || (v !== "primary" && v !== "reserve")) {
          return { status: 400, body: { error: "invalid_mobile_bundle" } };
        }
        incomingRoles[k] = v;
      }
    }

    const nextName = input.name !== undefined ? input.name.trim() : undefined;
    const nextTier: MobileBundleTier | null | undefined = input.tier as
      | MobileBundleTier
      | null
      | undefined;
    const nextReservedIps: number | undefined = input.reserved_ips;
    const nextProviderDelivery: MobileProviderDelivery | undefined =
      input.provider_delivery;
    const nextBypassSsids: string[] | undefined = input.bypass_ssids
      ? [...new Set(input.bypass_ssids)]
      : undefined;

    try {
      const updated = await this.ctx.store.change(auth.owner, (catalog) => {
        const bundle = catalog.mobile_bundles?.[id];
        if (!bundle || bundle.owner !== auth.owner) {
          throw new Error("bundle_not_found");
        }
        const prevGrants = new Set(bundle.grants);
        const prevIps = bundle.reserved_ips;

        if (nextName !== undefined) bundle.name = nextName;
        if (nextTier === null) delete bundle.tier;
        else if (nextTier !== undefined) bundle.tier = nextTier;
        if (nextReservedIps !== undefined) {
          bundle.reserved_ips = nextReservedIps;
        }
        if (nextProviderDelivery !== undefined) {
          bundle.provider_delivery = nextProviderDelivery;
        }
        if (nextBypassSsids !== undefined) {
          if (nextBypassSsids.length > 0) bundle.bypass_ssids = nextBypassSsids;
          else delete bundle.bypass_ssids;
        }
        if (input.grants !== undefined) {
          const nextGrants = [...new Set(input.grants as string[])].sort();
          if (
            nextGrants.some(
              (subId) => catalog.subscriptions[subId]?.owner !== auth.owner,
            )
          ) {
            throw new Error("subscription_not_found");
          }
          bundle.grants = nextGrants;
        }
        const mergedRoles = {
          ...bundle.provider_roles,
          ...(incomingRoles ?? {}),
        };
        const cleanRoles: Record<string, "primary" | "reserve"> = {};
        for (const g of bundle.grants) {
          cleanRoles[g] = mergedRoles[g] ?? "primary";
        }
        bundle.provider_roles = cleanRoles;
        bundle.revision += 1;
        bundle.updated_at = new Date().toISOString();

        if (bundle.token_hash) {
          const checkedSubs =
            bundle.reserved_ips > prevIps
              ? bundle.grants
              : bundle.grants.filter((g) => !prevGrants.has(g));
          assertSeatLimits(catalog, auth.owner, checkedSubs);
        }
        return { result: publicMobileBundle(bundle), write: true };
      });
      return { status: 200, body: { bundle: updated } };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      if (!(error instanceof Error)) throw error;
      if (error.message === "bundle_not_found") {
        return { status: 404, body: { error: "bundle_not_found" } };
      }
      if (error.message === "subscription_not_found") {
        return { status: 400, body: { error: "subscription_not_found" } };
      }
      throw error;
    }
  }

  async deleteMobileBundle(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        const bundle = catalog.mobile_bundles?.[id];
        if (!bundle || bundle.owner !== auth.owner) {
          throw new Error("bundle_not_found");
        }
        delete catalog.mobile_bundles![id];
        return { result: true, write: true };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "bundle_not_found") {
        throw error;
      }
      return { status: 404, body: { error: "bundle_not_found" } };
    }
  }

  async rotateMobileBundleToken(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const plain = randomToken();
    try {
      const updated = await this.ctx.store.change(auth.owner, (catalog) => {
        const bundle = catalog.mobile_bundles?.[id];
        if (!bundle || bundle.owner !== auth.owner) {
          throw new Error("bundle_not_found");
        }
        if (bundle.grants.length === 0) {
          throw new Error("invalid_mobile_bundle");
        }
        const wasInactive = !bundle.token_hash;
        bundle.token_hash = sha256(plain);
        bundle.updated_at = new Date().toISOString();
        if (wasInactive) {
          assertSeatLimits(catalog, auth.owner, bundle.grants);
        }
        return { result: publicMobileBundle(bundle), write: true };
      });
      return {
        status: 200,
        body: { id, bundle_token: plain, bundle: updated },
      };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      if (!(error instanceof Error)) throw error;
      if (error.message === "bundle_not_found") {
        return { status: 404, body: { error: "bundle_not_found" } };
      }
      if (error.message === "invalid_mobile_bundle") {
        return { status: 400, body: { error: "invalid_mobile_bundle" } };
      }
      throw error;
    }
  }

  async revokeMobileBundleToken(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    try {
      const updated = await this.ctx.store.change(auth.owner, (catalog) => {
        const bundle = catalog.mobile_bundles?.[id];
        if (!bundle || bundle.owner !== auth.owner) {
          throw new Error("bundle_not_found");
        }
        delete bundle.token_hash;
        bundle.updated_at = new Date().toISOString();
        return { result: publicMobileBundle(bundle), write: true };
      });
      return { status: 200, body: { ok: true, bundle: updated } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "bundle_not_found") {
        throw error;
      }
      return { status: 404, body: { error: "bundle_not_found" } };
    }
  }

  async mobileProfile(
    rawToken: string,
    target: "stash" | "mihomo",
    publicOrigin: string,
    subscribedUrl?: string,
  ): Promise<
    | {
        status: 200;
        yamlBody: string;
        filename: string;
        profileTitle: string;
        subscriptionUserinfo?: string;
      }
    | { status: number; body: Record<string, unknown> }
  > {
    const ctx = await this.resolveBundleByToken(rawToken);
    if (!ctx) return unauthorized;

    const key = readMasterKey();
    const validSubs = ctx.bundle.grants
      .map((subId) => ctx.subscriptions[subId])
      .filter((s): s is Subscription => Boolean(s && s.owner === ctx.owner));
    if (validSubs.length === 0) {
      return { status: 404, body: { error: "bundle_has_no_valid_grants" } };
    }

    const openedBySubId = new Map<string, { url: string; info_url?: string }>();
    for (const sub of validSubs) {
      openedBySubId.set(
        sub.id,
        openSubscriptionPayload(
          sub.envelope,
          key,
          this.ctx.subscriptionAad(ctx.owner, sub.id),
        ),
      );
    }

    let singleUserinfo: string | undefined;
    if (ctx.bundle.provider_delivery === "proxy_url") {
      const results = await Promise.allSettled(
        validSubs.map(async (sub) => {
          const cachedDns = this.ctx.providerCache.peekServerDns(sub);
          if (cachedDns && validSubs.length > 1) return null;
          const opened = openedBySubId.get(sub.id)!;
          return this.ctx.providerCache.getOrFetch(sub, opened.url);
        }),
      );
      if (validSubs.length === 1 && results[0]?.status === "fulfilled") {
        singleUserinfo = results[0].value?.subscriptionUserinfo;
      }
    }

    const grantedSubscriptions = validSubs.map((sub) => {
      const opened = openedBySubId.get(sub.id)!;
      const providerUrl =
        ctx.bundle.provider_delivery === "direct_url"
          ? opened.url
          : `${publicOrigin}/api/v1/mobile/${encodeURIComponent(rawToken)}/providers/${encodeURIComponent(sub.id)}.yaml`;
      return {
        sub,
        role: ctx.bundle.provider_roles[sub.id] ?? "primary",
        providerUrl,
        serverDns: this.ctx.providerCache.peekServerDns(sub),
      };
    });

    const { base } = this.ctx.ruleBundles.effectiveBaseAndLock(
      ctx.fleet_policy?.safety?.rule_bundle_pin ?? null,
    );
    const slug = formatMobileProfileSlug(ctx.bundle.id);
    const profileTitle = formatMobileProfileTitle(ctx.bundle.name);
    const effectiveSubscribedUrl =
      subscribedUrl ??
      `${publicOrigin}/api/v1/mobile/${encodeURIComponent(rawToken)}/${slug}.yaml`;
    const yamlBody = compileMobileProfile({
      bundle: ctx.bundle,
      grantedSubscriptions,
      fleetPolicy: ctx.fleet_policy,
      base,
      publicOrigin,
      token: rawToken,
      target,
      subscribedUrl: effectiveSubscribedUrl,
    });

    const nowMs = Date.now();
    const lastPullMs = ctx.bundle.last_pulled_at
      ? Date.parse(ctx.bundle.last_pulled_at)
      : 0;
    if (!Number.isFinite(lastPullMs) || nowMs - lastPullMs > 60_000) {
      await this.ctx.store
        .change(ctx.owner, (catalog) => {
          const b = catalog.mobile_bundles?.[ctx.bundle.id];
          if (!b || b.token_hash !== ctx.bundle.token_hash) {
            return { result: false };
          }
          b.last_pulled_at = new Date(nowMs).toISOString();
          return { result: true, write: true };
        })
        .catch(() => false);
    }

    return {
      status: 200,
      yamlBody,
      filename: `${slug}.yaml`,
      profileTitle,
      ...(singleUserinfo ? { subscriptionUserinfo: singleUserinfo } : {}),
    };
  }

  async mobileProvider(
    rawToken: string,
    subId: string,
    forceRefresh = false,
  ): Promise<
    | { status: 200; yamlBody: string; subscriptionUserinfo?: string }
    | { status: number; body: Record<string, unknown> }
  > {
    const ctx = await this.resolveBundleByToken(rawToken);
    if (!ctx) return unauthorized;
    if (!sourceId(subId) || !ctx.bundle.grants.includes(subId)) {
      return { status: 403, body: { error: "provider_not_granted" } };
    }
    const sub = ctx.subscriptions[subId];
    if (!sub || sub.owner !== ctx.owner) {
      return { status: 404, body: { error: "subscription_not_found" } };
    }
    const key = readMasterKey();
    const opened = openSubscriptionPayload(
      sub.envelope,
      key,
      this.ctx.subscriptionAad(ctx.owner, sub.id),
    );
    try {
      const sanitized = await this.ctx.providerCache.getOrFetch(
        sub,
        opened.url,
        forceRefresh,
      );
      return {
        status: 200,
        yamlBody: sanitized.body,
        ...(sanitized.subscriptionUserinfo
          ? { subscriptionUserinfo: sanitized.subscriptionUserinfo }
          : {}),
      };
    } catch {
      return {
        status: 502,
        body: { error: "upstream_provider_unavailable" },
      };
    }
  }

  async mobileRuleset(
    rawToken: string,
    rawName: string,
  ): Promise<
    | { status: 200; rawBody: Buffer }
    | { status: number; body: Record<string, unknown> }
  > {
    const ctx = await this.resolveBundleByToken(rawToken);
    if (!ctx) return unauthorized;
    const cleanId = rawName.replace(/\.mrs$/i, "");
    if (!/^[a-z0-9][a-z0-9-]{0,63}$/.test(cleanId)) {
      return { status: 400, body: { error: "invalid_ruleset_name" } };
    }
    const { rulesetShaById } = this.ctx.ruleBundles.effectiveBaseAndLock(
      ctx.fleet_policy?.safety?.rule_bundle_pin ?? null,
    );
    const expectedSha = rulesetShaById.get(cleanId);
    const bytes = await this.ctx.ruleBundles.getRuleset(cleanId, expectedSha);
    if (!bytes || bytes.byteLength === 0) {
      return { status: 404, body: { error: "ruleset_not_found" } };
    }
    return { status: 200, rawBody: bytes };
  }
}
