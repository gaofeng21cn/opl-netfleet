import { createHmac, timingSafeEqual } from "node:crypto";
import type { FleetPolicy, Identity, Site } from "../contracts.js";
import { sha256 } from "../crypto.js";
import { only } from "../heartbeat.js";
import type { AuthOutcome } from "../identity.js";
import { OIDC_TX_COOKIE_NAME } from "../oidc.js";
import {
  asObject,
  bearerToken,
  SESSION_MAX_AGE_SECONDS,
  unauthorized,
  type AppContext,
} from "./app-context.js";

export type HumanAuth = {
  identity: Identity;
  owner: string;
};

export type DeviceAuth = {
  owner: string;
  site: Site;
  fleet_policy?: FleetPolicy;
  policyLoaded: boolean;
};

export class AuthService {
  constructor(private readonly ctx: AppContext) {}

  session(identity: Identity): string {
    const payload = Buffer.from(
      JSON.stringify({
        identity,
        exp: Date.now() + SESSION_MAX_AGE_SECONDS * 1000,
      }),
    ).toString("base64url");
    const mac = createHmac("sha256", this.ctx.sessionKey())
      .update(payload)
      .digest("base64url");
    return `${payload}.${mac}`;
  }

  async human(headers: Headers): Promise<HumanAuth | null> {
    const authorization = headers.get("authorization");
    const bearer = bearerToken(authorization);
    if (authorization && !bearer) return null;
    if (bearer) {
      const identity = await this.ctx.identity.authenticate(bearer);
      return identity ? { identity, owner: this.ctx.owner(identity) } : null;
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
      if (!payload || !mac) return null;
      const expected = createHmac("sha256", this.ctx.sessionKey())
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
        ? { identity: session.identity, owner: this.ctx.owner(session.identity) }
        : null;
    } catch {
      return null;
    }
  }

  async device(headers: Headers): Promise<DeviceAuth | null> {
    const token = bearerToken(headers.get("authorization"));
    if (!token || !/^[A-Za-z0-9_-]{43}$/.test(token)) return null;
    const tokenHash = sha256(token);
    const binding = await this.ctx.store.resolveDeviceToken(tokenHash);
    if (!binding) return null;
    if (this.ctx.store.deviceContext) {
      const context = await this.ctx.store.deviceContext(
        binding.owner,
        binding.site_id,
      );
      const site = context.site;
      if (
        !site ||
        site.owner !== binding.owner ||
        site.token_hash !== tokenHash
      ) {
        return null;
      }
      return {
        owner: binding.owner,
        site,
        fleet_policy: context.fleet_policy,
        policyLoaded: true,
      };
    }
    const catalog = await this.ctx.store.catalog(binding.owner);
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
    if (!this.ctx.oidc.configured) {
      return { status: 503, body: { error: "oidc_unconfigured" } };
    }
    const started = this.ctx.oidc.startLogin(
      this.ctx.sessionKey(),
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
    const outcome = await this.ctx.oidc.finishCallback(
      query,
      txCookie,
      this.ctx.sessionKey(),
      requestOrigin,
    );
    if (!outcome.ok) {
      return {
        status: 302,
        location: `/?auth_error=${encodeURIComponent(outcome.errorCode)}`,
      };
    }
    this.ctx.owner(outcome.identity);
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
      if (this.ctx.identity.mode !== "self-hosted") {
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
        !this.ctx.identity.authenticatePassword
      ) {
        return unauthorized;
      }
      const identity = await this.ctx.identity.authenticatePassword(
        input.email,
        input.password,
      );
      return this.loginResponse(
        identity ? { status: "ok", identity } : { status: "unauthorized" },
      );
    }

    if (only(input, ["grant_token"]) && typeof input.grant_token === "string") {
      const identity = this.ctx.identity.verifyGrant
        ? await this.ctx.identity.verifyGrant(input.grant_token, "console:login")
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
      if (this.ctx.identity.authenticateBearerDetailed) {
        return this.loginResponse(
          await this.ctx.identity.authenticateBearerDetailed(input.token),
        );
      }
      const identity = await this.ctx.identity.authenticate(input.token);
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
}
