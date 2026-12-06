import {
  createHash,
  createPublicKey,
  randomBytes,
  timingSafeEqual,
  verify,
  type KeyObject,
} from "node:crypto";
import { readFileSync } from "node:fs";
import type { Identity } from "./contracts.js";
import { open, seal } from "./crypto.js";

export const OIDC_TX_COOKIE_NAME = "opl_netfleet_oidc_tx";
export const OIDC_TX_MAX_AGE_SECONDS = 600;
const OIDC_TX_AAD = "netfleet:oidc:tx:v1";
const JWKS_CACHE_TTL_MS = 5 * 60 * 1000;

export type OidcCallbackOutcome =
  | { ok: true; identity: Identity; returnTo: string }
  | {
      ok: false;
      errorCode:
        | "oidc_unconfigured"
        | "oidc_state_invalid"
        | "service_not_entitled"
        | "oidc_denied"
        | "rate_limited"
        | "service_unavailable"
        | "unauthorized";
    };

export interface OidcProvider {
  readonly configured: boolean;
  startLogin(
    sessionKey: Buffer,
    returnTo?: string | null,
    requestOrigin?: string,
  ): { authorizeUrl: string; txCookie: string } | null;
  finishCallback(
    query: URLSearchParams,
    txCookie: string | undefined,
    sessionKey: Buffer,
    requestOrigin?: string,
  ): Promise<OidcCallbackOutcome>;
}

interface StoredOidcTx {
  v: 1;
  state: string;
  nonce: string;
  codeVerifier: string;
  redirectUri: string;
  returnTo: string;
  exp: number;
}

interface RsaJwk {
  kty?: string;
  alg?: string;
  use?: string;
  kid?: string;
  n?: string;
  e?: string;
}

function normalizeOrigin(raw: string | undefined): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (!trimmed) return undefined;
  const parsed = new URL(trimmed);
  const loopbackHttp =
    parsed.protocol === "http:" &&
    (parsed.hostname === "127.0.0.1" || parsed.hostname === "localhost");
  if ((parsed.protocol !== "https:" && !loopbackHttp) || parsed.origin !== trimmed) {
    throw new Error("oidc_requires_https_origin");
  }
  return trimmed;
}

function sanitizeReturnTo(raw: string | null | undefined): string {
  if (!raw) return "/";
  const trimmed = raw.trim();
  if (
    !trimmed.startsWith("/") ||
    trimmed.startsWith("//") ||
    trimmed.length > 256 ||
    /[\x00-\x1f\s\\]/.test(trimmed)
  ) {
    return "/";
  }
  return trimmed;
}

function constantTimeEquals(a: string, b: string): boolean {
  const bufA = Buffer.from(a, "utf8");
  const bufB = Buffer.from(b, "utf8");
  return bufA.length === bufB.length && timingSafeEqual(bufA, bufB);
}

function decodeJwtSegment(segment: string): Record<string, unknown> | null {
  try {
    const parsed = JSON.parse(Buffer.from(segment, "base64url").toString("utf8"));
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
}

function readSecretFromEnv(
  directValue: string | undefined,
  filePath: string | undefined,
): string | undefined {
  if (filePath?.trim()) {
    const raw = readFileSync(filePath.trim(), "utf8").trim();
    if (raw) return raw;
  }
  const trimmed = directValue?.trim();
  return trimmed ? trimmed : undefined;
}

export class OplCloudOidcClient implements OidcProvider {
  readonly configured: boolean;
  private readonly issuer?: string;
  private readonly clientId?: string;
  private readonly clientSecret?: string;
  private readonly redirectUri?: string;
  private readonly publicOrigin?: string;
  private readonly jwksUrl?: string;
  private readonly scopes: string[];
  private readonly request: typeof fetch;
  private jwksCache: { fetchedAt: number; keys: Map<string, KeyObject> } | null =
    null;

  constructor(options: {
    issuer?: string;
    clientId?: string;
    clientSecret?: string;
    redirectUri?: string;
    publicOrigin?: string;
    jwksUrl?: string;
    scopes?: string[];
    request?: typeof fetch;
  }) {
    this.issuer = normalizeOrigin(options.issuer);
    this.clientId = options.clientId?.trim() || undefined;
    this.clientSecret = options.clientSecret?.trim() || undefined;
    this.publicOrigin = normalizeOrigin(options.publicOrigin);
    this.redirectUri = options.redirectUri?.trim() || undefined;
    if (this.redirectUri) {
      const parsed = new URL(this.redirectUri);
      const loopbackHttp =
        parsed.protocol === "http:" &&
        (parsed.hostname === "127.0.0.1" || parsed.hostname === "localhost");
      if ((parsed.protocol !== "https:" && !loopbackHttp) || parsed.hash) {
        throw new Error("invalid_oidc_redirect_uri");
      }
    }
    this.jwksUrl =
      options.jwksUrl?.trim() ||
      (this.issuer ? `${this.issuer}/.well-known/jwks.json` : undefined);
    this.scopes = options.scopes?.length
      ? options.scopes
      : ["openid", "profile", "email"];
    this.request = options.request ?? fetch;
    this.configured = Boolean(
      this.issuer && this.clientId && this.clientSecret && this.jwksUrl,
    );
  }

  private resolveRedirectUri(requestOrigin?: string): string | null {
    if (this.redirectUri) return this.redirectUri;
    const base = this.publicOrigin ?? normalizeOrigin(requestOrigin);
    if (!base) return null;
    return `${base}/api/v1/auth/oidc/callback`;
  }

  startLogin(
    sessionKey: Buffer,
    returnTo?: string | null,
    requestOrigin?: string,
  ): { authorizeUrl: string; txCookie: string } | null {
    if (!this.configured || !this.issuer || !this.clientId) return null;
    const redirectUri = this.resolveRedirectUri(requestOrigin);
    if (!redirectUri) return null;

    const state = randomBytes(24).toString("base64url");
    const nonce = randomBytes(24).toString("base64url");
    const codeVerifier = randomBytes(32).toString("base64url");
    const codeChallenge = createHash("sha256")
      .update(codeVerifier)
      .digest("base64url");

    const tx: StoredOidcTx = {
      v: 1,
      state,
      nonce,
      codeVerifier,
      redirectUri,
      returnTo: sanitizeReturnTo(returnTo),
      exp: Date.now() + OIDC_TX_MAX_AGE_SECONDS * 1000,
    };
    const txCookie = seal(JSON.stringify(tx), sessionKey, OIDC_TX_AAD);
    const params = new URLSearchParams({
      client_id: this.clientId,
      redirect_uri: redirectUri,
      response_type: "code",
      scope: this.scopes.join(" "),
      state,
      nonce,
      code_challenge: codeChallenge,
      code_challenge_method: "S256",
    });
    return {
      authorizeUrl: `${this.issuer}/oauth2/authorize?${params.toString()}`,
      txCookie,
    };
  }

  private async loadPublicKey(kid: string, forceRefresh = false): Promise<KeyObject | null> {
    if (!this.jwksUrl) return null;
    const now = Date.now();
    if (
      !forceRefresh &&
      this.jwksCache &&
      now - this.jwksCache.fetchedAt < JWKS_CACHE_TTL_MS
    ) {
      const hit = this.jwksCache.keys.get(kid);
      if (hit) return hit;
    }

    const response = await this.request(this.jwksUrl, {
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(6000),
      redirect: "error",
    });
    if (!response.ok) {
      throw new Error(`oidc_jwks_http_${response.status}`);
    }
    const body = (await response.json()) as { keys?: unknown };
    if (!Array.isArray(body?.keys)) {
      throw new Error("oidc_jwks_invalid");
    }
    const keys = new Map<string, KeyObject>();
    for (const item of body.keys) {
      const jwk = item as RsaJwk;
      if (
        jwk?.kty !== "RSA" ||
        typeof jwk.kid !== "string" ||
        !jwk.kid ||
        typeof jwk.n !== "string" ||
        typeof jwk.e !== "string"
      ) {
        continue;
      }
      if (jwk.use && jwk.use !== "sig") continue;
      if (jwk.alg && jwk.alg !== "RS256") continue;
      try {
        const pub = createPublicKey({
          key: { kty: "RSA", n: jwk.n, e: jwk.e },
          format: "jwk",
        });
        keys.set(jwk.kid, pub);
      } catch {
        // Ignore malformed non-matching keys
      }
    }
    this.jwksCache = { fetchedAt: now, keys };
    return keys.get(kid) ?? null;
  }

  private async verifyIdToken(
    idToken: string,
    expectedNonce: string,
  ): Promise<{
    sub: string;
    email?: string;
    role: Identity["role"];
    limits?: Identity["limits"];
  } | null> {
    if (!this.issuer || !this.clientId) return null;
    const parts = idToken.split(".");
    if (parts.length !== 3) return null;
    const header = decodeJwtSegment(parts[0]);
    const claims = decodeJwtSegment(parts[1]);
    if (!header || !claims) return null;
    if (header.alg !== "RS256" || typeof header.kid !== "string" || !header.kid) {
      return null;
    }

    let pubKey = await this.loadPublicKey(header.kid, false);
    if (!pubKey) {
      pubKey = await this.loadPublicKey(header.kid, true);
    }
    if (!pubKey) return null;

    let signature: Buffer;
    try {
      signature = Buffer.from(parts[2], "base64url");
    } catch {
      return null;
    }
    const signingInput = Buffer.from(`${parts[0]}.${parts[1]}`, "utf8");
    if (!verify("RSA-SHA256", signingInput, pubKey, signature)) {
      return null;
    }

    const nowSec = Math.floor(Date.now() / 1000);
    if (claims.iss !== this.issuer) return null;
    const aud = claims.aud;
    const audOk =
      aud === this.clientId ||
      (Array.isArray(aud) && aud.includes(this.clientId));
    if (!audOk) return null;
    if (typeof claims.exp !== "number" || claims.exp <= nowSec - 5) return null;
    if (typeof claims.iat !== "number" || claims.iat > nowSec + 60) return null;
    if (
      typeof claims.nonce !== "string" ||
      !constantTimeEquals(claims.nonce, expectedNonce)
    ) {
      return null;
    }
    if (
      typeof claims.sub !== "string" ||
      !/^[A-Za-z0-9_-]{1,100}$/.test(claims.sub)
    ) {
      return null;
    }

    const role: Identity["role"] =
      claims.opl_role === "owner"
        ? "owner"
        : claims.opl_role === "admin"
          ? "admin"
          : "user";
    let limits: Identity["limits"];
    if (
      claims.opl_limits &&
      typeof claims.opl_limits === "object" &&
      !Array.isArray(claims.opl_limits)
    ) {
      const rawMaxSites = (claims.opl_limits as Record<string, unknown>).max_sites;
      if (typeof rawMaxSites === "number" && Number.isFinite(rawMaxSites)) {
        limits = { max_sites: Math.trunc(rawMaxSites) };
      }
    }
    const email =
      typeof claims.email === "string" && claims.email.trim()
        ? claims.email.trim().toLowerCase()
        : undefined;
    return { sub: claims.sub, email, role, ...(limits ? { limits } : {}) };
  }

  private async fetchUserInfoEmail(accessToken: string): Promise<string | null> {
    if (!this.issuer || !accessToken) return null;
    const response = await this.request(`${this.issuer}/oauth2/userinfo`, {
      headers: {
        Authorization: `Bearer ${accessToken}`,
        Accept: "application/json",
      },
      signal: AbortSignal.timeout(6000),
      redirect: "error",
    });
    if (!response.ok) return null;
    const payload = (await response.json()) as Record<string, unknown>;
    return typeof payload?.email === "string" && payload.email.trim()
      ? payload.email.trim().toLowerCase()
      : null;
  }

  async finishCallback(
    query: URLSearchParams,
    txCookie: string | undefined,
    sessionKey: Buffer,
  ): Promise<OidcCallbackOutcome> {
    if (!this.configured || !this.issuer || !this.clientId || !this.clientSecret) {
      return { ok: false, errorCode: "oidc_unconfigured" };
    }
    if (!txCookie) {
      return { ok: false, errorCode: "oidc_state_invalid" };
    }

    let tx: StoredOidcTx;
    try {
      const raw = open(txCookie, sessionKey, OIDC_TX_AAD);
      tx = JSON.parse(raw) as StoredOidcTx;
    } catch {
      return { ok: false, errorCode: "oidc_state_invalid" };
    }

    const stateParam = query.get("state") ?? "";
    if (
      tx?.v !== 1 ||
      typeof tx.state !== "string" ||
      typeof tx.nonce !== "string" ||
      typeof tx.codeVerifier !== "string" ||
      typeof tx.redirectUri !== "string" ||
      typeof tx.exp !== "number" ||
      tx.exp <= Date.now() ||
      !stateParam ||
      !constantTimeEquals(stateParam, tx.state)
    ) {
      return { ok: false, errorCode: "oidc_state_invalid" };
    }

    const oauthError = query.get("error");
    if (oauthError) {
      return {
        ok: false,
        errorCode:
          oauthError === "access_denied" ? "service_not_entitled" : "oidc_denied",
      };
    }

    const code = query.get("code")?.trim() ?? "";
    if (!code || code.length > 512) {
      return { ok: false, errorCode: "unauthorized" };
    }

    const basicAuth = Buffer.from(
      `${encodeURIComponent(this.clientId)}:${encodeURIComponent(this.clientSecret)}`,
      "utf8",
    ).toString("base64");

    let tokenResponse: Response;
    try {
      tokenResponse = await this.request(`${this.issuer}/oauth2/token`, {
        method: "POST",
        headers: {
          Authorization: `Basic ${basicAuth}`,
          "Content-Type": "application/x-www-form-urlencoded",
          Accept: "application/json",
        },
        body: new URLSearchParams({
          grant_type: "authorization_code",
          code,
          redirect_uri: tx.redirectUri,
          code_verifier: tx.codeVerifier,
        }).toString(),
        signal: AbortSignal.timeout(8000),
        redirect: "error",
      });
    } catch {
      return { ok: false, errorCode: "service_unavailable" };
    }

    let tokenPayload: Record<string, unknown> | null = null;
    try {
      const parsed = await tokenResponse.json();
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        tokenPayload = parsed as Record<string, unknown>;
      }
    } catch {}

    if (tokenResponse.status === 429) {
      return { ok: false, errorCode: "rate_limited" };
    }
    if (tokenResponse.status >= 500) {
      return { ok: false, errorCode: "service_unavailable" };
    }
    if (!tokenResponse.ok) {
      const desc = String(tokenPayload?.error_description ?? "");
      if (tokenResponse.status === 403 || desc.includes("entitle")) {
        return { ok: false, errorCode: "service_not_entitled" };
      }
      return { ok: false, errorCode: "unauthorized" };
    }

    const idToken =
      typeof tokenPayload?.id_token === "string" ? tokenPayload.id_token : "";
    const accessToken =
      typeof tokenPayload?.access_token === "string"
        ? tokenPayload.access_token
        : "";
    if (!idToken) {
      return { ok: false, errorCode: "unauthorized" };
    }

    let verified: {
      sub: string;
      email?: string;
      role: Identity["role"];
      limits?: Identity["limits"];
    } | null;
    try {
      verified = await this.verifyIdToken(idToken, tx.nonce);
    } catch {
      return { ok: false, errorCode: "service_unavailable" };
    }
    if (!verified) {
      return { ok: false, errorCode: "unauthorized" };
    }

    let email = verified.email;
    if (!email && accessToken) {
      try {
        email = (await this.fetchUserInfoEmail(accessToken)) ?? undefined;
      } catch {
        return { ok: false, errorCode: "service_unavailable" };
      }
    }
    if (!email) {
      return { ok: false, errorCode: "unauthorized" };
    }

    return {
      ok: true,
      identity: {
        subject: verified.sub,
        email,
        role: verified.role,
        ...(verified.limits ? { limits: verified.limits } : {}),
      },
      returnTo: sanitizeReturnTo(tx.returnTo),
    };
  }
}

export function createOidcProviderFromEnv(
  env: Record<string, string | undefined> = process.env,
  request: typeof fetch = fetch,
): OidcProvider {
  const issuer =
    env.OPL_OIDC_ISSUER?.trim() ||
    env.OPL_CLOUD_ISSUER?.trim() ||
    env.OPL_CLOUD_ORIGIN?.trim();
  const clientId = env.OPL_OIDC_CLIENT_ID?.trim();
  const clientSecret = readSecretFromEnv(
    env.OPL_OIDC_CLIENT_SECRET,
    env.OPL_OIDC_CLIENT_SECRET_FILE,
  );
  const redirectUri = env.OPL_OIDC_REDIRECT_URI?.trim();
  const publicOrigin = env.OPL_NETFLEET_PUBLIC_ORIGIN?.trim();
  const jwksUrl = env.OPL_OIDC_JWKS_URL?.trim();

  return new OplCloudOidcClient({
    issuer,
    clientId,
    clientSecret,
    redirectUri,
    publicOrigin,
    jwksUrl,
    request,
  });
}
