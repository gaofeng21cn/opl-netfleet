import { createHmac, randomBytes, timingSafeEqual } from "node:crypto";
import type {
  CommandReceipt,
  FleetPolicy,
  Identity,
  RemoteCommand,
  RemoteCommandKind,
  Site,
  Snapshot,
  Store,
  Subscription,
} from "./contracts.js";
import {
  createIdentityProviderFromEnv,
  type AuthOutcome,
  type IdentityProvider,
} from "./identity.js";
import {
  createOidcProviderFromEnv,
  OIDC_TX_COOKIE_NAME,
  type OidcProvider,
} from "./oidc.js";
import { open, randomToken, readKey, seal, sha256 } from "./crypto.js";
import {
  identifier,
  localSourceId,
  only,
  record,
  siteId,
  sourceId,
  snapshot,
  validAutomationFields,
  validCommandReceipt,
  validEgressRoutingRule,
  validDisplayText,
  validFleetPolicyInput,
  validHeartbeat,
  validOptionalText,
  validServiceCardActionPayload,
} from "./heartbeat.js";
import { writeFleetPolicy } from "./store.js";
import { RuleBundleRegistry, validBundleVersion } from "./rule-bundle.js";

const bearerToken = (value: string | null) =>
  value?.match(/^Bearer ([^\s,]+)$/i)?.[1];
const validName = (value: unknown): value is string =>
  typeof value === "string" &&
  !!value.trim() &&
  value.length <= 120 &&
  !/[\x00-\x1f\x7f]/.test(value);
const validDeviceId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9_-]{8,64}$/.test(value);
const timeout = Number(
  process.env.OPL_NETFLEET_CLOUD_HEARTBEAT_TIMEOUT_MS ?? 180000,
);
const DEFAULT_MAX_SITES = 64;
export const SESSION_MAX_AGE_SECONDS = 30 * 24 * 60 * 60;

function deriveSiteId(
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

function validSourceUrl(value: string) {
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

function validQuotaResetDay(value: unknown): value is number | null | "" | undefined {
  if (value === undefined || value === null || value === "") return true;
  return (
    typeof value === "number" &&
    Number.isSafeInteger(value) &&
    value >= 1 &&
    value <= 31
  );
}

function normalizeAdoptedSourceId(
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

function sealSubscriptionPayload(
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

function openSubscriptionPayload(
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

function publicSubscription(sub: Subscription) {
  return {
    id: sub.id,
    name: sub.name,
    ...(sub.alias ? { alias: sub.alias } : {}),
    ...(sub.user_agent ? { user_agent: sub.user_agent } : {}),
    ...(sub.quota_reset_day !== undefined
      ? { quota_reset_day: sub.quota_reset_day }
      : {}),
    ...(sub.has_info_url ? { has_info_url: true } : {}),
    fingerprint: sub.fingerprint,
  };
}

function commandId() {
  return `cmd-${randomBytes(9).toString("base64url")}`;
}

function mergeReceipts(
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

const unauthorized = { status: 401, body: { error: "unauthorized" } };

const asObject = (value: unknown): Record<string, unknown> | null =>
  record(value) ? value : null;

function parseSemverTuple(raw: unknown): [number, number, number] | null {
  if (typeof raw !== "string") return null;
  const cleaned = raw.trim().replace(/^v/, "").split(/[-+]/, 1)[0];
  const parts = cleaned.split(".");
  if (parts.length !== 3) return null;
  const nums = parts.map((p) => Number(p));
  if (nums.some((n) => !Number.isInteger(n) || n < 0)) return null;
  return [nums[0], nums[1], nums[2]];
}

function isNewerSoftwareVersion(current: unknown, candidate: unknown): boolean {
  const cand = parseSemverTuple(candidate);
  if (!cand) return false;
  const cur = parseSemverTuple(current);
  if (!cur) return true;
  for (let i = 0; i < 3; i += 1) {
    if (cand[i] > cur[i]) return true;
    if (cand[i] < cur[i]) return false;
  }
  return false;
}

function validateSiteActionPayload(
  kind: RemoteCommandKind,
  rawPayload: unknown,
): { payload?: Record<string, unknown>; error?: { status: number; code: string } } {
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

export class CloudApp {
  constructor(
    private readonly store: Store,
    private readonly identity: IdentityProvider = createIdentityProviderFromEnv(),
    private readonly ruleBundles: RuleBundleRegistry = new RuleBundleRegistry(),
    private readonly oidc: OidcProvider = createOidcProviderFromEnv(),
  ) {}

  private owner(identity: Identity) {
    if (!/^[A-Za-z0-9_-]{1,100}$/.test(identity.subject)) {
      throw new Error("invalid_identity_subject");
    }
    return identity.subject;
  }

  private maxSitesFor(identity: Identity) {
    const raw = identity.limits?.max_sites;
    if (typeof raw !== "number" || !Number.isFinite(raw)) {
      return DEFAULT_MAX_SITES;
    }
    return Math.min(DEFAULT_MAX_SITES, Math.max(1, Math.trunc(raw)));
  }

  private subscriptionAad(ownerId: string, id: string) {
    return `tenant:${ownerId}:subscription:${id}`;
  }

  private sessionKey() {
    return readKey(process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE);
  }

  session(identity: Identity) {
    const payload = Buffer.from(
      JSON.stringify({ identity, exp: Date.now() + SESSION_MAX_AGE_SECONDS * 1000 }),
    ).toString("base64url");
    const mac = createHmac("sha256", this.sessionKey())
      .update(payload)
      .digest("base64url");
    return `${payload}.${mac}`;
  }

  async human(headers: Headers) {
    const authorization = headers.get("authorization");
    const bearer = bearerToken(authorization);
    if (authorization && !bearer) return null;
    if (bearer) {
      const identity = await this.identity.authenticate(bearer);
      return identity ? { identity, owner: this.owner(identity) } : null;
    }
    const cookie = headers
      .get("cookie")
      ?.split(";")
      .map((value) => value.trim())
      .find((value) => value.startsWith("opl_netfleet_session="))
      ?.split("=")[1];
    if (!cookie) return null;
    try {
      const [payload, mac] = cookie.split(".");
      const expected = createHmac("sha256", this.sessionKey())
        .update(payload)
        .digest();
      const actual = Buffer.from(mac, "base64url");
      if (
        actual.length !== expected.length ||
        !timingSafeEqual(actual, expected)
      )
        return null;
      const session = JSON.parse(
        Buffer.from(payload, "base64url").toString(),
      ) as { identity: Identity; exp: number };
      return session.exp > Date.now()
        ? { identity: session.identity, owner: this.owner(session.identity) }
        : null;
    } catch {
      return null;
    }
  }

  async device(
    headers: Headers,
  ): Promise<{ owner: string; site: Site; fleet_policy?: FleetPolicy; policyLoaded: boolean } | null> {
    const token = bearerToken(headers.get("authorization"));
    if (!token || !/^[A-Za-z0-9_-]{43}$/.test(token)) return null;
    const tokenHash = sha256(token);
    const binding = await this.store.resolveDeviceToken(tokenHash);
    if (!binding) return null;
    if (this.store.deviceContext) {
      const context = await this.store.deviceContext(binding.owner, binding.site_id);
      const site = context.site;
      if (!site || site.owner !== binding.owner || site.token_hash !== tokenHash) {
        return null;
      }
      return {
        owner: binding.owner,
        site,
        fleet_policy: context.fleet_policy,
        policyLoaded: true,
      };
    }
    const catalog = await this.store.catalog(binding.owner);
    const site = catalog.sites[binding.site_id];
    if (!site || site.owner !== binding.owner || site.token_hash !== tokenHash) {
      return null;
    }
    return {
      owner: binding.owner,
      site,
      fleet_policy: catalog.fleet_policy,
      policyLoaded: true,
    };
  }

  private loginResponse(outcome: AuthOutcome): {
    status: number;
    body: Record<string, unknown>;
    session?: string;
  } {
    switch (outcome.status) {
      case "ok":
        return {
          status: 200,
          body: {
            ok: true,
            user: {
              email: outcome.identity.email,
              role: outcome.identity.role,
            },
          },
          session: this.session(outcome.identity),
        };
      case "requires_2fa":
        return {
          status: 200,
          body: { ok: false, requires_2fa: true },
        };
      case "not_entitled":
        return { status: 403, body: { error: "service_not_entitled" } };
      case "rate_limited":
        return { status: 429, body: { error: "rate_limited" } };
      case "unavailable":
        return { status: 503, body: { error: "service_unavailable" } };
      default:
        return unauthorized;
    }
  }

  oidcStart(
    returnTo?: string | null,
    requestOrigin?: string,
  ): {
    status: number;
    location?: string;
    txCookie?: string;
    body?: Record<string, unknown>;
  } {
    if (!this.oidc.configured) {
      return { status: 503, body: { error: "oidc_unconfigured" } };
    }
    const started = this.oidc.startLogin(
      this.sessionKey(),
      returnTo,
      requestOrigin,
    );
    if (!started) {
      return { status: 503, body: { error: "oidc_unconfigured" } };
    }
    return {
      status: 302,
      location: started.authorizeUrl,
      txCookie: started.txCookie,
    };
  }

  async oidcCallback(
    query: URLSearchParams,
    headers: Headers,
    requestOrigin?: string,
  ): Promise<{
    status: 302;
    location: string;
    session?: string;
  }> {
    const txCookie = headers
      .get("cookie")
      ?.split(";")
      .map((value) => value.trim())
      .find((value) => value.startsWith(`${OIDC_TX_COOKIE_NAME}=`))
      ?.slice(OIDC_TX_COOKIE_NAME.length + 1);
    const outcome = await this.oidc.finishCallback(
      query,
      txCookie,
      this.sessionKey(),
      requestOrigin,
    );
    if (!outcome.ok) {
      return {
        status: 302,
        location: `/?auth_error=${encodeURIComponent(outcome.errorCode)}`,
      };
    }
    this.owner(outcome.identity);
    return {
      status: 302,
      location: outcome.returnTo || "/",
      session: this.session(outcome.identity),
    };
  }

  async login(body: unknown): Promise<{
    status: number;
    body: Record<string, unknown>;
    session?: string;
  }> {
    const input = asObject(body);
    if (!input) return unauthorized;

    if ("email" in input || "password" in input || "totp_code" in input) {
      if (this.identity.mode !== "self-hosted") {
        return { status: 410, body: { error: "password_login_disabled" } };
      }
      if (
        !only(input, ["email", "password"]) ||
        typeof input.email !== "string" ||
        typeof input.password !== "string" ||
        !input.email.trim() ||
        input.email.length > 254 ||
        !input.password ||
        input.password.length > 512 ||
        !this.identity.authenticatePassword
      ) {
        return unauthorized;
      }
      const identity = await this.identity.authenticatePassword(
        input.email,
        input.password,
      );
      return this.loginResponse(
        identity ? { status: "ok", identity } : { status: "unauthorized" },
      );
    }

    if (only(input, ["grant_token"]) && typeof input.grant_token === "string") {
      const identity = this.identity.verifyGrant
        ? await this.identity.verifyGrant(input.grant_token, "console:login")
        : null;
      return this.loginResponse(
        identity ? { status: "ok", identity } : { status: "unauthorized" },
      );
    }

    if (
      only(input, ["token"]) &&
      typeof input.token === "string" &&
      input.token.length > 0 &&
      input.token.length <= 4096
    ) {
      if (this.identity.authenticateBearerDetailed) {
        return this.loginResponse(
          await this.identity.authenticateBearerDetailed(input.token),
        );
      }
      const identity = await this.identity.authenticate(input.token);
      return this.loginResponse(
        identity ? { status: "ok", identity } : { status: "unauthorized" },
      );
    }

    return unauthorized;
  }

  async me(headers: Headers) {
    const auth = await this.human(headers);
    return auth
      ? {
          status: 200,
          body: { email: auth.identity.email, role: auth.identity.role },
        }
      : unauthorized;
  }

  async getPolicy(headers: Headers) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.store.catalog(auth.owner);
    return { status: 200, body: { policy: catalog.fleet_policy ?? null } };
  }

  async updatePolicy(headers: Headers, body: unknown) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    if (!validFleetPolicyInput(body)) {
      return { status: 400, body: { error: "invalid_fleet_policy" } };
    }
    const { policy } = await writeFleetPolicy(this.store, auth.owner, body);
    return { status: 200, body: { ok: true, policy } };
  }

  async agentPolicy(headers: Headers) {
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    const policy = auth.policyLoaded
      ? (auth.fleet_policy ?? null)
      : ((await this.store.catalog(auth.owner)).fleet_policy ?? null);
    return {
      status: 200,
      body: {
        revision: policy?.revision ?? 0,
        policy,
      },
    };
  }

  async agentRuleBundle(headers: Headers, requestedVersion?: string | null) {
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    if (requestedVersion && !validBundleVersion(requestedVersion)) {
      return { status: 400, body: { error: "invalid_bundle_version" } };
    }
    const policy = auth.policyLoaded
      ? auth.fleet_policy
      : (await this.store.catalog(auth.owner)).fleet_policy;
    const targetVersion =
      requestedVersion ||
      this.ruleBundles.desiredVersion(
        policy?.safety?.rule_bundle_pin ?? null,
      );
    const bundle = this.ruleBundles.getBundle(targetVersion);
    if (!bundle) {
      return { status: 404, body: { error: "rule_bundle_not_found" } };
    }
    return {
      status: 200,
      body: {
        ok: true,
        bundle_version: bundle.bundle_version,
        bundle_json: bundle.bundle_json,
        signature_usign: bundle.signature_usign,
        sha256: bundle.sha256,
      },
    };
  }

  async agentRuleset(
    headers: Headers,
    name: string,
    expectedSha256?: string | null,
  ) {
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    if (expectedSha256 && !/^[0-9a-f]{64}$/.test(expectedSha256)) {
      return { status: 400, body: { error: "invalid_ruleset_sha256" } };
    }
    const bytes = await this.ruleBundles.getRuleset(
      name,
      expectedSha256 ?? undefined,
    );
    if (!bytes) {
      return { status: 404, body: { error: "ruleset_not_found" } };
    }
    return { status: 200, rawBody: bytes };
  }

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
      if (!only(input, ["name", "site_id", "device_id"])) {
        return { status: 400, body: { error: "invalid_enroll_request" } };
      }
      identity = this.identity.verifyGrant
        ? await this.identity.verifyGrant(grantToken, "device:enroll")
        : null;
      if (!identity) return unauthorized;
    } else {
      if (
        !only(input, ["email", "password", "name", "site_id", "device_id"]) ||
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
        this.identity.mode === "cloud" ||
        !this.identity.authenticatePassword
      ) {
        return unauthorized;
      }
      identity = await this.identity.authenticatePassword(
        input.email,
        input.password,
      );
      if (!identity) return unauthorized;
    }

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

    const owner = this.owner(identity);
    const maxSites = this.maxSitesFor(identity);
    const plain = randomToken();
    const tokenHash = sha256(plain);
    const customName = hasName ? (input.name as string).trim() : undefined;
    try {
      const enrolled = await this.store.change(owner, (catalog) => {
        const byDevice = deviceId
          ? Object.values(catalog.sites).find(
              (site) => site.owner === owner && site.device_id === deviceId,
            )
          : undefined;
        let existing = byDevice;
        if (!existing && requestedSiteId) {
          if (Object.hasOwn(catalog.sites, requestedSiteId)) {
            const candidate = catalog.sites[requestedSiteId];
            if (candidate.owner !== owner) throw new Error("site_exists");
            existing = candidate;
          }
        }
        if (existing) {
          existing.token_hash = tokenHash;
          if (customName) existing.name = customName;
          if (deviceId) existing.device_id = deviceId;
          return {
            result: {
              ok: true,
              site_id: existing.id,
              name: existing.name,
              revision: existing.revision,
              device_token: plain,
              enrolled: "repaired",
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
        catalog.sites[id] = {
          id,
          name: displayName,
          owner,
          revision: 0,
          grants: [],
          token_hash: tokenHash,
          ...(deviceId ? { device_id: deviceId } : {}),
        };
        return {
          result: {
            ok: true,
            site_id: id,
            name: displayName,
            revision: 0,
            device_token: plain,
            enrolled: "created",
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
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    const removed = await this.store.change(auth.owner, (catalog) => {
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
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    if (!validHeartbeat(body) || body.site_id !== auth.site.id)
      return { status: 400, body: { error: "invalid_heartbeat" } };
    const result = await this.store.heartbeat(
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
        if ((current.burst_until ?? 0) > 0 && (current.burst_until ?? 0) <= now) {
          delete current.burst_until;
          writeSite = true;
        }
        const pending = current.pending_commands ?? [];
        const desiredPolicyRev = catalog.fleet_policy?.revision ?? 0;
        const appliedPolicyRev = body.applied_policy_revision ?? 0;
        const desiredRuleBundleVer = this.ruleBundles.desiredVersion(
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
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    if (!validCommandReceipt(body)) {
      return { status: 400, body: { error: "invalid_command_receipt" } };
    }
    const updated = await this.store.change(auth.owner, (catalog) => {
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
    const auth = await this.device(headers);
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
        quota_reset_day: entry.quota_reset_day === "" ? null : entry.quota_reset_day,
      });
    }

    const key = readKey(process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE);
    try {
      const outcome = await this.store.change(auth.owner, (catalog) => {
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
          if (!subscription && Object.keys(catalog.subscriptions).length >= 64) {
            throw new Error("subscription_limit");
          }
          const existing = subscription?.owner === auth.owner ? subscription : undefined;
          const aad = this.subscriptionAad(auth.owner, id);
          const alias = item.alias ?? existing?.alias;
          const quotaResetDay = item.quota_reset_day === undefined
            ? existing?.quota_reset_day
            : item.quota_reset_day;
          let infoUrl = item.info_url;
          if (infoUrl === undefined && existing?.has_info_url) {
            infoUrl = openSubscriptionPayload(existing.envelope, key, aad).info_url;
          }
          catalog.subscriptions[id] = {
            id,
            name: item.name,
            ...(alias ? { alias } : {}),
            user_agent: item.user_agent,
            ...(typeof quotaResetDay === "number"
              ? { quota_reset_day: quotaResetDay }
              : {}),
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
        const mergedGrants = [...new Set([...current.grants, ...adoptedIds])].sort();
        if (mergedGrants.length > 16) {
          throw new Error("invalid_grants");
        }
        current.grants = mergedGrants;
        current.provider_roles = { ...(current.provider_roles ?? {}) };
        for (const id of adoptedIds) {
          if (!current.provider_roles[id]) current.provider_roles[id] = "primary";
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
    const auth = await this.device(headers);
    if (!auth) return unauthorized;
    const catalog = await this.store.catalog(auth.owner);
    const key = readKey(process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE);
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
      .filter((item) => item?.owner === auth.owner)
      .map((subscription) => {
        const opened = openSubscriptionPayload(
          subscription.envelope,
          key,
          this.subscriptionAad(auth.owner, subscription.id),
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
    const cutoff = Date.now() - timeout;
    const tenantIds = await this.store.listTenantIds();
    const sites: Array<{
      owner_actor_id: string;
      site_id: string;
      last_seen_at: string | null;
      overdue: boolean;
      recovering: boolean;
    }> = [];
    for (const ownerId of tenantIds) {
      const catalog = await this.store.catalog(ownerId);
      const ids = Object.keys(catalog.sites);
      if (!ids.length) continue;
      const snapshots = await this.store.snapshots(ownerId, ids);
      ids.forEach((id, index) => {
        const seen = snapshots[index]?.last_seen_at ?? null;
        const overdue = !seen || Date.parse(seen) < cutoff;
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

  async overview(headers: Headers) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.store.catalog(auth.owner);
    const ids = Object.values(catalog.sites)
      .filter((site) => site.owner === auth.owner)
      .map((site) => site.id);
    const snapshots = await this.store.snapshots(auth.owner, ids);
    const now = Date.now();
    return {
      status: 200,
      body: {
        sites: ids.map((id, index) => {
          const site = catalog.sites[id];
          const snapshot = snapshots[index];
          return {
            id,
            name: site.name,
            ...(site.device_id ? { device_id: site.device_id } : {}),
            revision: site.revision,
            config_revision: site.config_revision ?? 0,
            grants: site.grants,
            provider_roles: site.provider_roles ?? {},
            pending_commands: site.pending_commands ?? [],
            command_receipts: site.command_receipts ?? [],
            burst_active: (site.burst_until ?? 0) > now,
            token_active: !!site.token_hash,
            online:
              !!snapshot &&
              now - Date.parse(snapshot.last_seen_at) < timeout,
            snapshot,
          };
        }),
      },
    };
  }

  async createSite(headers: Headers, body: unknown) {
    const auth = await this.human(headers);
    const input = asObject(body);
    if (!auth) return unauthorized;
    if (
      !input ||
      !only(input, ["id", "name"]) ||
      !siteId(input.id) ||
      !validName(input.name)
    )
      return { status: 400, body: { error: "invalid_site" } };
    const maxSites = this.maxSitesFor(auth.identity);
    try {
      await this.store.change(auth.owner, (catalog) => {
        if (Object.hasOwn(catalog.sites, input.id as string))
          throw new Error("site_exists");
        if (Object.keys(catalog.sites).length >= maxSites)
          throw new Error("site_limit");
        catalog.sites[input.id as string] = {
          id: input.id as string,
          name: input.name as string,
          owner: auth.owner,
          revision: 0,
          grants: [],
        };
        return { result: true, write: true };
      });
      return { status: 201, body: { id: input.id } };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !["site_exists", "site_limit"].includes(error.message)
      )
        throw error;
      return { status: 409, body: { error: error.message } };
    }
  }

  async rotateToken(headers: Headers, id: string) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const plain = randomToken();
    try {
      await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        site.token_hash = sha256(plain);
        return { result: true, write: true };
      });
      return { status: 200, body: { id, device_token: plain } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async revokeToken(headers: Headers, id: string) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        delete site.token_hash;
        return { result: true, write: true };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async renameSite(headers: Headers, id: string, body: unknown) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (!input || !only(input, ["name"]) || !validName(input.name)) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    const name = input.name.trim();
    const updated = await this.store.change(auth.owner, (catalog) => {
      const site = catalog.sites[id];
      if (!site || site.owner !== auth.owner) return { result: null };
      site.name = name;
      return { result: { ok: true, id, name }, write: true };
    });
    return updated
      ? { status: 200, body: updated }
      : { status: 404, body: { error: "site_not_found" } };
  }

  async deleteSite(headers: Headers, id: string) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        delete catalog.sites[id];
        return { result: true, write: true, removeSnapshot: id };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async listSubscriptions(headers: Headers) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.store.catalog(auth.owner);
    return {
      status: 200,
      body: {
        subscriptions: Object.values(catalog.subscriptions)
          .filter((item) => item.owner === auth.owner)
          .map(publicSubscription),
      },
    };
  }

  async createSubscription(headers: Headers, body: unknown) {
    const auth = await this.human(headers);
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
      !validQuotaResetDay(input.quota_reset_day)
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
    const key = readKey(process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE);
    const subscription: Subscription = {
      id: input.id,
      name: input.name.trim(),
      ...(alias ? { alias } : {}),
      ...(userAgent ? { user_agent: userAgent } : {}),
      ...(resetDay !== undefined ? { quota_reset_day: resetDay } : {}),
      ...(infoUrl ? { has_info_url: true } : {}),
      owner: auth.owner,
      fingerprint: sha256(input.url).slice(0, 12),
      envelope: sealSubscriptionPayload(
        { url: input.url, info_url: infoUrl },
        key,
        this.subscriptionAad(auth.owner, input.id),
      ),
    };
    try {
      await this.store.change(auth.owner, (catalog) => {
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
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.store.change(auth.owner, (catalog) => {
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
    const auth = await this.human(headers);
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
      !validQuotaResetDay(body.quota_reset_day)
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
    const updated = await this.store.change(auth.owner, (catalog) => {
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
      if (url || hasInfoField) {
        const key = readKey(process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE);
        const aad = this.subscriptionAad(auth.owner, id);
        const existingSecret = openSubscriptionPayload(item.envelope, key, aad);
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
      }
      return {
        result: publicSubscription(item),
        write: true,
      };
    });
    return updated
      ? { status: 200, body: updated }
      : { status: 404, body: { error: "subscription_not_found" } };
  }

  async grants(headers: Headers, id: string, body: unknown) {
    const auth = await this.human(headers);
    const input = asObject(body);
    if (!auth) return unauthorized;
    if (
      !input ||
      !only(input, ["subscription_ids"]) ||
      !Array.isArray(input.subscription_ids) ||
      input.subscription_ids.length > 16 ||
      !input.subscription_ids.every(sourceId)
    )
      return { status: 400, body: { error: "invalid_grants" } };
    try {
      const revision = await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        const wanted = input.subscription_ids as string[];
        if (
          wanted.some(
            (item) => catalog.subscriptions[item]?.owner !== auth.owner,
          )
        )
          throw new Error("subscription_not_found");
        const grants = [...new Set(wanted)].sort();
        if (grants.join(",") === [...site.grants].sort().join(","))
          return { result: site.revision };
        site.grants = grants;
        site.revision += 1;
        site.burst_until = Date.now() + 90000;
        return { result: site.revision, write: true };
      });
      return { status: 200, body: { ok: true, desired_revision: revision } };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !["site_not_found", "subscription_not_found"].includes(error.message)
      )
        throw error;
      return {
        status: error.message === "subscription_not_found" ? 400 : 404,
        body: { error: error.message },
      };
    }
  }

  private enqueueCommand(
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

  async updateSiteConfig(headers: Headers, id: string, body: unknown) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, [
        "grants",
        "provider_roles",
        "routing_rules",
        "automation",
        "egress_selections",
        "operating_mode",
      ]) ||
      Object.keys(input).length === 0
    ) {
      return { status: 400, body: { error: "invalid_site_config" } };
    }

    if (
      input.grants !== undefined &&
      (!Array.isArray(input.grants) ||
        input.grants.length > 16 ||
        !input.grants.every(sourceId))
    ) {
      return { status: 400, body: { error: "invalid_grants" } };
    }

    if (input.provider_roles !== undefined) {
      if (!record(input.provider_roles)) {
        return { status: 400, body: { error: "invalid_site_config" } };
      }
      for (const [k, v] of Object.entries(input.provider_roles)) {
        if (!localSourceId(k) || (v !== "primary" && v !== "reserve")) {
          return { status: 400, body: { error: "invalid_site_config" } };
        }
      }
    }

    if (
      input.routing_rules !== undefined &&
      (!Array.isArray(input.routing_rules) ||
        input.routing_rules.length > 256 ||
        !input.routing_rules.every(validEgressRoutingRule))
    ) {
      return { status: 400, body: { error: "invalid_routing_rules" } };
    }

    if (
      input.automation !== undefined &&
      !validAutomationFields(input.automation, false)
    ) {
      return { status: 400, body: { error: "invalid_automation" } };
    }

    if (input.egress_selections !== undefined) {
      if (!record(input.egress_selections)) {
        return { status: 400, body: { error: "invalid_exit_selection" } };
      }
      for (const [egressId, sel] of Object.entries(input.egress_selections)) {
        if (
          !identifier(egressId) ||
          !record(sel) ||
          !only(sel, ["mode", "region_id"]) ||
          (sel.mode !== "automatic" && sel.mode !== "region") ||
          (sel.mode === "region" && !identifier(sel.region_id)) ||
          (sel.mode !== "region" && sel.region_id !== undefined)
        ) {
          return { status: 400, body: { error: "invalid_exit_selection" } };
        }
      }
    }

    if (input.operating_mode !== undefined) {
      if (
        !record(input.operating_mode) ||
        !only(input.operating_mode, ["mode", "allow_offline_disconnect"]) ||
        (input.operating_mode.mode !== "netfleet" &&
          input.operating_mode.mode !== "mihomo" &&
          input.operating_mode.mode !== "openwrt") ||
        (input.operating_mode.allow_offline_disconnect !== undefined &&
          typeof input.operating_mode.allow_offline_disconnect !== "boolean")
      ) {
        return { status: 400, body: { error: "invalid_operating_mode" } };
      }
    }

    try {
      const result = await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner) {
          throw new Error("site_not_found");
        }
        const now = Date.now();
        if (input.grants !== undefined) {
          const wanted = input.grants as string[];
          if (
            wanted.some(
              (subId) => catalog.subscriptions[subId]?.owner !== auth.owner,
            )
          ) {
            throw new Error("subscription_not_found");
          }
          const nextGrants = [...new Set(wanted)].sort();
          if (nextGrants.join(",") !== [...site.grants].sort().join(",")) {
            site.grants = nextGrants;
            site.revision += 1;
          }
        }
        if (input.provider_roles !== undefined) {
          site.provider_roles = {
            ...(site.provider_roles ?? {}),
            ...(input.provider_roles as Record<string, "primary" | "reserve">),
          };
        }
        const nextConfigRev = (site.config_revision ?? 0) + 1;
        site.config_revision = nextConfigRev;
        const queued: RemoteCommand[] = [];

        if (
          input.provider_roles !== undefined ||
          input.routing_rules !== undefined ||
          input.automation !== undefined
        ) {
          queued.push(
            this.enqueueCommand(
              site,
              "apply_policy",
              {
                ...(input.provider_roles
                  ? { provider_roles: input.provider_roles }
                  : {}),
                ...(input.routing_rules
                  ? { routing_rules: input.routing_rules }
                  : {}),
                ...(input.automation ? { automation: input.automation } : {}),
              },
              nextConfigRev,
            ),
          );
        }

        if (input.egress_selections !== undefined) {
          for (const [egressId, sel] of Object.entries(
            input.egress_selections as Record<
              string,
              { mode: "automatic" | "region"; region_id?: string }
            >,
          )) {
            queued.push(
              this.enqueueCommand(
                site,
                "select_exit",
                {
                  egress_id: egressId,
                  mode: sel.mode,
                  ...(sel.region_id ? { region_id: sel.region_id } : {}),
                },
                nextConfigRev,
              ),
            );
          }
        }

        if (input.operating_mode !== undefined) {
          const op = input.operating_mode as {
            mode: "netfleet" | "mihomo" | "openwrt";
            allow_offline_disconnect?: boolean;
          };
          queued.push(
            this.enqueueCommand(
              site,
              "set_mode",
              {
                mode: op.mode,
                ...(op.allow_offline_disconnect
                  ? { allow_offline_disconnect: true }
                  : {}),
              },
              nextConfigRev,
            ),
          );
        }

        site.burst_until = now + 90000;
        return {
          result: {
            ok: true,
            desired_revision: site.revision,
            config_revision: site.config_revision,
            queued_commands: queued,
            pending_commands: site.pending_commands ?? [],
          },
          write: true,
        };
      });
      return { status: 200, body: result };
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      if (error.message === "site_not_found")
        return { status: 404, body: { error: "site_not_found" } };
      if (error.message === "subscription_not_found")
        return { status: 400, body: { error: "subscription_not_found" } };
      throw error;
    }
  }

  async dispatchSiteAction(headers: Headers, id: string, body: unknown) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (!input || !only(input, ["kind", "payload"])) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const kind = input.kind;
    if (
      kind !== "refresh_subscriptions" &&
      kind !== "run_selection" &&
      kind !== "adopt_local_subscriptions" &&
      kind !== "select_exit" &&
      kind !== "service_card_set" &&
      kind !== "set_mode" &&
      kind !== "check_software_update" &&
      kind !== "apply_software_update"
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const validated = validateSiteActionPayload(kind, input.payload);
    if (validated.error) {
      return { status: validated.error.status, body: { error: validated.error.code } };
    }

    try {
      const outcome = await this.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner) {
          throw new Error("site_not_found");
        }
        site.config_revision = (site.config_revision ?? 0) + 1;
        const command = this.enqueueCommand(
          site,
          kind,
          validated.payload,
          site.config_revision,
        );
        site.burst_until = Date.now() + 90000;
        return {
          result: {
            ok: true,
            command,
            config_revision: site.config_revision,
            pending_commands: site.pending_commands ?? [],
          },
          write: true,
        };
      });
      return { status: 200, body: outcome };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async dispatchFleetAction(headers: Headers, body: unknown) {
    const auth = await this.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, ["kind", "payload", "site_ids", "only_outdated", "include_offline"])
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const kind = input.kind;
    if (kind !== "check_software_update" && kind !== "apply_software_update") {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const validated = validateSiteActionPayload(kind, input.payload);
    if (validated.error) {
      return { status: validated.error.status, body: { error: validated.error.code } };
    }

    let requestedIds: string[] | null = null;
    if (input.site_ids !== undefined) {
      if (
        !Array.isArray(input.site_ids) ||
        input.site_ids.length === 0 ||
        input.site_ids.length > 64 ||
        !input.site_ids.every(siteId)
      ) {
        return { status: 400, body: { error: "invalid_action" } };
      }
      requestedIds = Array.from(new Set(input.site_ids));
    }
    if (input.only_outdated !== undefined && typeof input.only_outdated !== "boolean") {
      return { status: 400, body: { error: "invalid_action" } };
    }
    if (input.include_offline !== undefined && typeof input.include_offline !== "boolean") {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const onlyOutdated = input.only_outdated ?? false;
    const includeOffline =
      input.include_offline ?? (kind === "check_software_update");

    const preCatalog = await this.store.catalog(auth.owner);
    const candidateIds =
      requestedIds ??
      Object.values(preCatalog.sites)
        .filter((site) => site.owner === auth.owner)
        .map((site) => site.id)
        .sort();
    for (const id of candidateIds) {
      const site = preCatalog.sites[id];
      if (!site || site.owner !== auth.owner) {
        return { status: 404, body: { error: "site_not_found" } };
      }
    }
    const snapshots = await this.store.snapshots(auth.owner, candidateIds);
    const snapshotById: Record<string, Snapshot | null> = {};
    candidateIds.forEach((id, idx) => {
      snapshotById[id] = snapshots[idx] ?? null;
    });

    try {
      const outcome = await this.store.change(auth.owner, (catalog) => {
        const now = Date.now();
        const targetIds =
          requestedIds ??
          Object.values(catalog.sites)
            .filter((site) => site.owner === auth.owner)
            .map((site) => site.id)
            .sort();
        const dispatched: Array<{
          site_id: string;
          name: string;
          command_id: string;
          config_revision: number;
        }> = [];
        const skipped: Array<{
          site_id: string;
          name: string;
          reason: "offline" | "already_running" | "already_pending" | "up_to_date";
        }> = [];

        for (const id of targetIds) {
          const site = catalog.sites[id];
          if (!site || site.owner !== auth.owner) {
            if (requestedIds) throw new Error("site_not_found");
            continue;
          }
          const snap = snapshotById[id] ?? null;
          const latest = snap?.latest;
          const online = !!snap && now - Date.parse(snap.last_seen_at) < timeout;

          if (!includeOffline && !online) {
            skipped.push({ site_id: id, name: site.name, reason: "offline" });
            continue;
          }
          if (kind === "apply_software_update") {
            const running =
              latest?.upgrade_state === "running" ||
              (site.pending_commands ?? []).some(
                (cmd) => cmd.kind === "apply_software_update",
              );
            if (running) {
              skipped.push({ site_id: id, name: site.name, reason: "already_running" });
              continue;
            }
            if (onlyOutdated) {
              const targetVersion =
                typeof validated.payload?.version === "string"
                  ? validated.payload.version
                  : latest?.available_software_version;
              if (!isNewerSoftwareVersion(latest?.software_version, targetVersion)) {
                skipped.push({ site_id: id, name: site.name, reason: "up_to_date" });
                continue;
              }
            }
          } else if (
            (site.pending_commands ?? []).some(
              (cmd) => cmd.kind === "check_software_update",
            )
          ) {
            skipped.push({ site_id: id, name: site.name, reason: "already_pending" });
            continue;
          }

          site.config_revision = (site.config_revision ?? 0) + 1;
          const command = this.enqueueCommand(
            site,
            kind,
            validated.payload,
            site.config_revision,
          );
          site.burst_until = now + 90000;
          dispatched.push({
            site_id: id,
            name: site.name,
            command_id: command.id,
            config_revision: site.config_revision,
          });
        }

        return {
          result: {
            ok: true as const,
            kind,
            dispatched_count: dispatched.length,
            skipped_count: skipped.length,
            dispatched,
            skipped,
          },
          ...(dispatched.length > 0 ? { write: true as const } : {}),
        };
      });
      return { status: 200, body: outcome };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }
}
