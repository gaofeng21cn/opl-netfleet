import type { Subscription } from "../contracts.js";
import { sha256 } from "../crypto.js";
import { only, record, sourceId, validOptionalText } from "../heartbeat.js";
import {
  asObject,
  assertSeatLimits,
  computeSeatUsage,
  openSubscriptionPayload,
  publicSubscription,
  readMasterKey,
  sealSubscriptionPayload,
  SeatLimitError,
  unauthorized,
  validName,
  validOptionalBilling,
  validOptionalMaxIps,
  validQuotaResetDay,
  validSourceUrl,
  type AppContext,
} from "./app-context.js";
import type { AuthService } from "./auth-service.js";

export class SubscriptionsService {
  constructor(
    private readonly ctx: AppContext,
    private readonly auth: AuthService,
  ) {}

  async listSubscriptions(headers: Headers) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.ctx.store.catalog(auth.owner);
    const usage = computeSeatUsage(catalog, auth.owner);
    return {
      status: 200,
      body: {
        subscriptions: Object.values(catalog.subscriptions)
          .filter((item) => item.owner === auth.owner)
          .map((item) => publicSubscription(item, usage.get(item.id))),
      },
    };
  }

  async createSubscription(headers: Headers, body: unknown) {
    const auth = await this.auth.human(headers);
    const input = asObject(body);
    if (!auth) return unauthorized;
    if (
      !input ||
      !only(input, [
        "id",
        "name",
        "url",
        "alias",
        "user_agent",
        "info_url",
        "quota_reset_day",
        "max_concurrent_ips",
        "billing",
      ]) ||
      typeof input.id !== "string" ||
      !sourceId(input.id) ||
      !validName(input.name) ||
      typeof input.url !== "string" ||
      !validSourceUrl(input.url) ||
      (input.alias !== undefined && !validOptionalText(input.alias, 120)) ||
      (input.user_agent !== undefined &&
        !validOptionalText(input.user_agent, 64)) ||
      (input.info_url !== undefined &&
        input.info_url !== "" &&
        (typeof input.info_url !== "string" ||
          !validSourceUrl(input.info_url))) ||
      !validQuotaResetDay(input.quota_reset_day) ||
      !validOptionalMaxIps(input.max_concurrent_ips) ||
      !validOptionalBilling(input.billing)
    )
      return { status: 400, body: { error: "invalid_subscription" } };
    const alias =
      typeof input.alias === "string" && input.alias.trim()
        ? input.alias.trim()
        : undefined;
    const userAgent =
      typeof input.user_agent === "string" && input.user_agent.trim()
        ? input.user_agent.trim()
        : undefined;
    const infoUrl =
      typeof input.info_url === "string" && input.info_url
        ? input.info_url
        : undefined;
    const resetDay =
      typeof input.quota_reset_day === "number"
        ? input.quota_reset_day
        : undefined;
    const maxIps =
      typeof input.max_concurrent_ips === "number"
        ? input.max_concurrent_ips
        : undefined;
    const billing =
      input.billing === "subscription" || input.billing === "buyout"
        ? input.billing
        : undefined;
    const key = readMasterKey();
    const subscription: Subscription = {
      id: input.id,
      name: input.name.trim(),
      ...(alias ? { alias } : {}),
      ...(userAgent ? { user_agent: userAgent } : {}),
      ...(resetDay !== undefined ? { quota_reset_day: resetDay } : {}),
      ...(maxIps !== undefined ? { max_concurrent_ips: maxIps } : {}),
      ...(billing ? { billing } : {}),
      ...(infoUrl ? { has_info_url: true } : {}),
      owner: auth.owner,
      fingerprint: sha256(input.url).slice(0, 12),
      envelope: sealSubscriptionPayload(
        { url: input.url, info_url: infoUrl },
        key,
        this.ctx.subscriptionAad(auth.owner, input.id),
      ),
    };
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        if (Object.hasOwn(catalog.subscriptions, subscription.id))
          throw new Error("subscription_exists");
        if (Object.keys(catalog.subscriptions).length >= 64)
          throw new Error("subscription_limit");
        catalog.subscriptions[subscription.id] = subscription;
        return { result: true, write: true };
      });
      return {
        status: 201,
        body: publicSubscription(subscription),
      };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !["subscription_exists", "subscription_limit"].includes(error.message)
      )
        throw error;
      return { status: 409, body: { error: error.message } };
    }
  }

  async deleteSubscription(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        const subscription = catalog.subscriptions[id];
        if (!subscription || subscription.owner !== auth.owner)
          throw new Error("subscription_not_found");
        delete catalog.subscriptions[id];
        const now = Date.now();
        Object.values(catalog.sites)
          .filter(
            (site) => site.owner === auth.owner && site.grants.includes(id),
          )
          .forEach((site) => {
            site.grants = site.grants.filter((grant) => grant !== id);
            if (site.provider_roles) delete site.provider_roles[id];
            site.revision += 1;
            site.burst_until = now + 90000;
          });
        Object.values(catalog.mobile_bundles ?? {})
          .filter(
            (bundle) =>
              bundle.owner === auth.owner && bundle.grants.includes(id),
          )
          .forEach((bundle) => {
            bundle.grants = bundle.grants.filter((grant) => grant !== id);
            delete bundle.provider_roles[id];
            if (bundle.grants.length === 0) {
              delete bundle.token_hash;
            }
            bundle.revision += 1;
            bundle.updated_at = new Date(now).toISOString();
          });
        return { result: true, write: true };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        error.message !== "subscription_not_found"
      )
        throw error;
      return { status: 404, body: { error: "subscription_not_found" } };
    }
  }

  async updateSubscription(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    if (
      !record(body) ||
      !only(body, [
        "name",
        "url",
        "alias",
        "user_agent",
        "info_url",
        "quota_reset_day",
        "max_concurrent_ips",
        "billing",
      ]) ||
      !validName(body.name) ||
      (body.url !== undefined &&
        body.url !== "" &&
        (typeof body.url !== "string" || !validSourceUrl(body.url))) ||
      (body.alias !== undefined && !validOptionalText(body.alias, 120)) ||
      (body.user_agent !== undefined &&
        !validOptionalText(body.user_agent, 64)) ||
      (body.info_url !== undefined &&
        body.info_url !== "" &&
        (typeof body.info_url !== "string" ||
          !validSourceUrl(body.info_url))) ||
      !validQuotaResetDay(body.quota_reset_day) ||
      !validOptionalMaxIps(body.max_concurrent_ips) ||
      !validOptionalBilling(body.billing)
    ) {
      return { status: 400, body: { error: "invalid_subscription" } };
    }
    const name = body.name.trim();
    const url = typeof body.url === "string" ? body.url : "";
    const hasAliasField = "alias" in body;
    const alias =
      typeof body.alias === "string" && body.alias.trim()
        ? body.alias.trim()
        : undefined;
    const hasUaField = "user_agent" in body;
    const userAgent =
      typeof body.user_agent === "string" && body.user_agent.trim()
        ? body.user_agent.trim()
        : undefined;
    const hasInfoField = "info_url" in body;
    const infoUrl =
      typeof body.info_url === "string" && body.info_url
        ? body.info_url
        : undefined;
    const hasResetField = "quota_reset_day" in body;
    const resetDay =
      typeof body.quota_reset_day === "number"
        ? body.quota_reset_day
        : undefined;
    const hasMaxIpsField = "max_concurrent_ips" in body;
    const maxIps =
      typeof body.max_concurrent_ips === "number"
        ? body.max_concurrent_ips
        : undefined;
    const hasBillingField = "billing" in body;
    const billing =
      body.billing === "subscription" || body.billing === "buyout"
        ? body.billing
        : undefined;
    try {
      const updated = await this.ctx.store.change(auth.owner, (catalog) => {
        const item = catalog.subscriptions[id];
        if (item?.owner !== auth.owner) return { result: null };
        let shouldBumpRevision = item.name !== name;
        item.name = name;
        if (hasAliasField && item.alias !== alias) {
          if (alias) item.alias = alias;
          else delete item.alias;
          shouldBumpRevision = true;
        }
        if (hasUaField && item.user_agent !== userAgent) {
          if (userAgent) item.user_agent = userAgent;
          else delete item.user_agent;
          shouldBumpRevision = true;
        }
        if (hasResetField && item.quota_reset_day !== resetDay) {
          if (resetDay !== undefined) item.quota_reset_day = resetDay;
          else delete item.quota_reset_day;
          shouldBumpRevision = true;
        }
        if (hasMaxIpsField && item.max_concurrent_ips !== maxIps) {
          if (maxIps !== undefined) item.max_concurrent_ips = maxIps;
          else delete item.max_concurrent_ips;
        }
        if (hasBillingField && item.billing !== billing) {
          if (billing) item.billing = billing;
          else delete item.billing;
        }
        const usage = assertSeatLimits(
          catalog,
          auth.owner,
          maxIps !== undefined ? [id] : [],
        );
        if (url || hasInfoField) {
          const key = readMasterKey();
          const aad = this.ctx.subscriptionAad(auth.owner, id);
          const existingSecret = openSubscriptionPayload(
            item.envelope,
            key,
            aad,
          );
          const nextUrl = url || existingSecret.url;
          const nextInfo = hasInfoField ? infoUrl : existingSecret.info_url;
          const nextFp = sha256(nextUrl).slice(0, 12);
          if (
            nextFp !== item.fingerprint ||
            nextInfo !== existingSecret.info_url
          ) {
            item.fingerprint = nextFp;
            if (nextInfo) item.has_info_url = true;
            else delete item.has_info_url;
            item.envelope = sealSubscriptionPayload(
              { url: nextUrl, info_url: nextInfo },
              key,
              aad,
            );
            shouldBumpRevision = true;
          }
        }
        if (shouldBumpRevision) {
          const now = Date.now();
          for (const site of Object.values(catalog.sites)) {
            if (site.owner === auth.owner && site.grants.includes(id)) {
              site.revision += 1;
              site.burst_until = now + 90000;
            }
          }
          for (const bundle of Object.values(catalog.mobile_bundles ?? {})) {
            if (bundle.owner === auth.owner && bundle.grants.includes(id)) {
              bundle.revision += 1;
              bundle.updated_at = new Date(now).toISOString();
            }
          }
        }
        return {
          result: publicSubscription(item, usage.get(id)),
          write: true,
        };
      });
      return updated
        ? { status: 200, body: updated }
        : { status: 404, body: { error: "subscription_not_found" } };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      throw error;
    }
  }
}
