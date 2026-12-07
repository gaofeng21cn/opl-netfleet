import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { spawnSync } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, readdirSync, rmSync, utimesSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import type {
  Catalog,
  Change,
  DeviceTokenBinding,
  FleetPolicy,
  Identity,
  Snapshot,
  Store,
} from "../src/contracts.js";
import { open, readKey, seal, sha256 } from "../src/crypto.js";
import { OplCloudGrantVerifier, type GrantScope } from "../src/grant.js";
import {
  OplCloudIdentityProvider,
  OplGatewayIdentityProvider,
} from "../src/identity.js";
import { OIDC_TX_COOKIE_NAME, OplCloudOidcClient } from "../src/oidc.js";
import { RuleBundleRegistry } from "../src/rule-bundle.js";
import { FirestoreStore, SqliteStore } from "../src/store.js";
import { createCloudServer } from "../src/server.js";
import {
  formatQualification,
  formatRouteState,
  formatDataPath,
  formatDurationSeconds,
  formatMode,
  formatRegionName,
  formatRuleKind,
  formatSiteOptionLabel,
  formatUserAgent,
  formatUserMode,
  egressAvailableRegions,
  heartbeatEgresses,
  policyEgresses,
  sanitizeNodeName,
  shouldShowSiteId,
} from "../src/web/api.js";

class MemoryStore implements Store {
  tenants = new Map<string, Catalog>();
  snapshotsValue = new Map<string, Snapshot>();
  deviceTokens = new Map<string, DeviceTokenBinding>();

  private catalogFor(ownerId: string): Catalog {
    return this.tenants.get(ownerId) ?? { sites: {}, subscriptions: {} };
  }

  async catalog(ownerId: string) {
    return structuredClone(this.catalogFor(ownerId));
  }

  async change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>) {
    const catalog = structuredClone(this.catalogFor(ownerId));
    const change = fn(catalog);
    if (change.write) {
      for (const [hash, binding] of this.deviceTokens.entries()) {
        if (binding.owner === ownerId) this.deviceTokens.delete(hash);
      }
      for (const site of Object.values(catalog.sites)) {
        if (site.token_hash) {
          this.deviceTokens.set(site.token_hash, {
            owner: ownerId,
            site_id: site.id,
          });
        }
      }
      if (
        Object.keys(catalog.sites).length ||
        Object.keys(catalog.subscriptions).length ||
        catalog.fleet_policy
      ) {
        this.tenants.set(ownerId, catalog);
      } else {
        this.tenants.delete(ownerId);
      }
    }
    if (change.removeSnapshot) {
      this.snapshotsValue.delete(`${ownerId}:${change.removeSnapshot}`);
    }
    return change.result;
  }

  async snapshots(ownerId: string, ids: string[]) {
    return ids.map((id) =>
      structuredClone(this.snapshotsValue.get(`${ownerId}:${id}`) ?? null),
    );
  }

  async heartbeat<T>(
    ownerId: string,
    siteId: string,
    fn: (
      catalog: Catalog,
      old: Snapshot | null,
    ) => { result: T; snapshot?: Snapshot; writeSite?: boolean },
  ) {
    const key = `${ownerId}:${siteId}`;
    const catalog = structuredClone(this.catalogFor(ownerId));
    const result = fn(
      catalog,
      structuredClone(this.snapshotsValue.get(key) ?? null),
    );
    if (result.writeSite && catalog.sites[siteId]) {
      const current = this.catalogFor(ownerId);
      current.sites[siteId] = catalog.sites[siteId];
      this.tenants.set(ownerId, current);
    }
    if (result.snapshot) this.snapshotsValue.set(key, result.snapshot);
    return result.result;
  }

  async resolveDeviceToken(tokenHash: string) {
    return structuredClone(this.deviceTokens.get(tokenHash) ?? null);
  }

  async listTenantIds() {
    return [...this.tenants.keys()].sort();
  }
}

class FakeFirestore {
  documents = new Map<string, unknown>();
  doc(path: string) {
    return { path, get: async () => this.row({ path }) };
  }
  async getAll(...refs: { path: string }[]) {
    return refs.map((ref) => this.row(ref));
  }
  row(ref: { path: string }) {
    return { data: () => structuredClone(this.documents.get(ref.path)) };
  }
  async runTransaction<T>(
    callback: (transaction: {
      get: (ref: { path: string }) => Promise<{ data: () => unknown }>;
      getAll: (...refs: { path: string }[]) => Promise<{ data: () => unknown }[]>;
      set: (ref: { path: string }, value: unknown) => void;
      delete: (ref: { path: string }) => void;
    }) => Promise<T>,
  ) {
    let wrote = false;
    const writes: (() => void)[] = [];
    const assertNoWrite = () => {
      if (wrote) throw new Error("firestore_read_after_write");
    };
    const tx = {
      get: async (ref: { path: string }) => {
        assertNoWrite();
        return this.row(ref);
      },
      getAll: async (...refs: { path: string }[]) => {
        assertNoWrite();
        return refs.map((ref) => this.row(ref));
      },
      set: (ref: { path: string }, value: unknown) => {
        wrote = true;
        writes.push(() => this.documents.set(ref.path, structuredClone(value)));
      },
      delete: (ref: { path: string }) => {
        wrote = true;
        writes.push(() => this.documents.delete(ref.path));
      },
    };
    const result = await callback(tx);
    writes.forEach((write) => write());
    return result;
  }
}

function makeEd25519Keypair() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const jwk = publicKey.export({ format: "jwk" }) as {
    kty: string;
    crv: string;
    x: string;
  };
  const pem = publicKey.export({ format: "pem", type: "spki" }).toString();
  return { publicKey, privateKey, jwk, pem };
}

function signGrant(
  privateKey: ReturnType<typeof generateKeyPairSync>["privateKey"],
  claims: Record<string, unknown>,
  header: Record<string, unknown> = {
    alg: "EdDSA",
    typ: "JWT",
    kid: "kid-1",
  },
) {
  const h = Buffer.from(JSON.stringify(header)).toString("base64url");
  const p = Buffer.from(JSON.stringify(claims)).toString("base64url");
  const input = Buffer.from(`${h}.${p}`, "ascii");
  const sig = sign(null, input, privateKey).toString("base64url");
  return `${h}.${p}.${sig}`;
}

const identity: Identity = {
  subject: "43",
  email: "operator@example.invalid",
  role: "admin",
};
const admin = {
  authenticate: async (value: string) =>
    value === "approved" ? identity : null,
};
const heartbeat = {
  site_id: "site-a",
  applied_revision: 0,
  mode: "mihomo",
  route_units: [],
  services: [],
  egresses: [],
  business_groups: [],
  selection: {},
  traffic: { upload_bps: 100, download_bytes: 250 },
};
const fleetPolicyInput = {
  egresses: {
    overseas: {
      display_name: "海外加速",
      enabled: true,
      mode: "automatic" as const,
      allow_regions: ["jp", "sg"],
      exclude_regions: [],
    },
  },
  service_probes: [],
  safety: { block_proxy_quic: true, tailscale_bypass: true },
  routing_rules: [{ kind: "domain_suffix" as const, value: "example.com", egress: "overseas" }],
  automation: {
    enabled: true,
    selection_interval_seconds: 600,
    subscription_refresh_enabled: true,
    subscription_refresh_interval_seconds: 43200,
  },
};

test("AES-256-GCM envelopes bind ciphertext to both tenant and object", () => {
  const key = Buffer.alloc(32, 3);
  const envelope = seal(
    "https://provider.example.invalid/sub",
    key,
    "tenant:101:subscription:provider-a",
  );
  assert.equal(
    open(envelope, key, "tenant:101:subscription:provider-a"),
    "https://provider.example.invalid/sub",
  );
  assert.throws(() =>
    open(envelope, key, "tenant:202:subscription:provider-a"),
  );
  assert.throws(() =>
    open(envelope, key, "tenant:101:subscription:provider-b"),
  );
  assert.equal(sha256("token").length, 64);
});

test("Gateway identity checks active status and the normalized allow-list", async () => {
  const request = async () =>
    new Response(
      JSON.stringify({
        code: 0,
        data: { id: 9, email: " OPERATOR@example.invalid ", status: "active" },
      }),
    );
  const allowed = new OplGatewayIdentityProvider(
    "https://gateway.example.invalid",
    ["operator@example.invalid"],
    request,
  );
  const denied = new OplGatewayIdentityProvider(
    "https://gateway.example.invalid",
    ["other@example.invalid"],
    request,
  );
  assert.deepEqual(await allowed.authenticate("opaque"), {
    subject: "9",
    email: "operator@example.invalid",
    role: "admin",
  });
  assert.equal(await denied.authenticate("opaque"), null);
  const inactive = new OplGatewayIdentityProvider(
    "https://gateway.example.invalid",
    ["operator@example.invalid"],
    async () =>
      new Response(
        JSON.stringify({
          code: 0,
          data: { id: 9, email: "operator@example.invalid", status: "disabled" },
        }),
      ),
  );
  assert.equal(await inactive.authenticate("opaque"), null);
});

test("Gateway password login verifies allow-list before login, fetches identity, and logs out upstream refresh session", async () => {
  const calls: string[] = [];
  const provider = new OplGatewayIdentityProvider(
    "https://gateway.example.invalid",
    ["operator@example.invalid"],
    async (input, init) => {
      const url = typeof input === "string" ? input : input.url;
      calls.push(`${init?.method ?? "GET"}:${new URL(url).pathname}`);
      if (url.endsWith("/api/v1/auth/login")) {
        const parsed = JSON.parse(String(init?.body ?? "{}")) as Record<
          string,
          unknown
        >;
        if (
          parsed.email === "operator@example.invalid" &&
          parsed.password === "secret-pass"
        ) {
          return new Response(
            JSON.stringify({
              code: 0,
              data: { access_token: "gw-access", refresh_token: "gw-refresh" },
            }),
          );
        }
        return new Response(JSON.stringify({ code: 401 }), { status: 401 });
      }
      if (url.endsWith("/api/v1/auth/me")) {
        return new Response(
          JSON.stringify({
            code: 0,
            data: {
              id: 9,
              email: "operator@example.invalid",
              status: "active",
              role: "owner",
            },
          }),
        );
      }
      if (url.endsWith("/api/v1/auth/logout")) {
        return new Response(JSON.stringify({ code: 0 }));
      }
      return new Response("not found", { status: 404 });
    },
  );

  assert.equal(
    await provider.authenticatePassword("blocked@example.invalid", "secret-pass"),
    null,
  );
  assert.deepEqual(calls, []);

  assert.equal(
    await provider.authenticatePassword("operator@example.invalid", "wrong"),
    null,
  );
  assert.deepEqual(calls, ["POST:/api/v1/auth/login"]);
  calls.length = 0;

  assert.deepEqual(
    await provider.authenticatePassword(" OPERATOR@example.invalid ", "secret-pass"),
    {
      subject: "9",
      email: "operator@example.invalid",
      role: "owner",
    },
  );
  assert.deepEqual(calls, [
    "POST:/api/v1/auth/login",
    "GET:/api/v1/auth/me",
    "POST:/api/v1/auth/logout",
  ]);
});

test("OplCloudGrantVerifier validates Ed25519 grants, JWKS rotation, and enforces claims", async () => {
  const key1 = makeEd25519Keypair();
  const key2 = makeEd25519Keypair();
  const now = 1_800_000_000;
  const baseClaims = {
    iss: "https://cloud.example.invalid",
    sub: "43",
    email: "Alice@Example.Invalid",
    aud: "opl-netfleet-cloud",
    service: "netfleet_cloud",
    scope: "device:enroll",
    role: "user",
    limits: { max_sites: 5 },
    iat: now,
    exp: now + 120,
    jti: "grant-1",
  };

  let jwksFetchCount = 0;
  let serveSecondKey = false;
  const verifier = new OplCloudGrantVerifier({
    issuer: "https://cloud.example.invalid",
    jwksUrl: "https://cloud.example.invalid/.well-known/opl-grant-jwks.json",
    refreshCooldownMs: 0,
    request: async () => {
      jwksFetchCount += 1;
      const keys = serveSecondKey
        ? [
            { ...key1.jwk, alg: "EdDSA", use: "sig", kid: "kid-1" },
            { ...key2.jwk, alg: "EdDSA", use: "sig", kid: "kid-2" },
          ]
        : [{ ...key1.jwk, alg: "EdDSA", use: "sig", kid: "kid-1" }];
      return new Response(JSON.stringify({ keys }), { status: 200 });
    },
  });

  const validToken = signGrant(key1.privateKey, baseClaims);
  assert.deepEqual(
    await verifier.verify(validToken, "device:enroll", now + 10),
    {
      subject: "43",
      email: "alice@example.invalid",
      role: "user",
      limits: { max_sites: 5 },
    },
  );
  assert.equal(jwksFetchCount, 1);

  // Unknown kid triggers refresh after key rotation
  serveSecondKey = true;
  const rotatedToken = signGrant(key2.privateKey, baseClaims, {
    alg: "EdDSA",
    typ: "JWT",
    kid: "kid-2",
  });
  assert.equal(
    (await verifier.verify(rotatedToken, "device:enroll", now + 10))?.subject,
    "43",
  );
  assert.equal(jwksFetchCount, 2);

  // Reject wrong scope, wrong audience, wrong issuer, expired, oversized ttl, tampered signature, non-numeric sub
  assert.equal(await verifier.verify(validToken, "console:login", now + 10), null);
  assert.equal(
    await verifier.verify(
      signGrant(key1.privateKey, { ...baseClaims, aud: "other" }),
      "device:enroll",
      now + 10,
    ),
    null,
  );
  assert.equal(
    await verifier.verify(
      signGrant(key1.privateKey, { ...baseClaims, iss: "https://evil.invalid" }),
      "device:enroll",
      now + 10,
    ),
    null,
  );
  assert.equal(
    await verifier.verify(validToken, "device:enroll", now + 200),
    null,
  );
  assert.equal(
    await verifier.verify(
      signGrant(key1.privateKey, { ...baseClaims, exp: now + 3600 }),
      "device:enroll",
      now + 10,
    ),
    null,
  );
  assert.equal(
    await verifier.verify(
      signGrant(key1.privateKey, { ...baseClaims, sub: "abc" }),
      "device:enroll",
      now + 10,
    ),
    null,
  );
  const tampered = validToken.slice(0, -4) + "AAAA";
  assert.equal(await verifier.verify(tampered, "device:enroll", now + 10), null);

  // Also test static PEM verifier
  const pemVerifier = new OplCloudGrantVerifier({
    issuer: "https://cloud.example.invalid",
    publicKeyRaw: key1.pem,
  });
  assert.equal(
    (await pemVerifier.verify(validToken, "device:enroll", now + 10))?.subject,
    "43",
  );
});

test("OplCloudIdentityProvider handles requires_2fa, service_not_entitled, rate_limited, and verifies returned grants", async () => {
  const keypair = makeEd25519Keypair();
  const nowSec = Math.floor(Date.now() / 1000);
  const verifier = new OplCloudGrantVerifier({
    issuer: "https://cloud.example.invalid",
    publicKeyRaw: JSON.stringify({
      keys: [{ ...keypair.jwk, alg: "EdDSA", use: "sig", kid: "kid-1" }],
    }),
  });
  const provider = new OplCloudIdentityProvider({
    cloudOrigin: "https://cloud.example.invalid",
    verifier,
    request: async (_url, init) => {
      const body = JSON.parse(String(init?.body ?? "{}")) as Record<
        string,
        unknown
      >;
      assert.equal(body.service, "netfleet_cloud");
      assert.equal(body.scope, "console:login");
      if (body.email === "2fa@example.invalid" && !body.totp_code) {
        return new Response(JSON.stringify({ requires_2fa: true }), {
          status: 200,
        });
      }
      if (body.email === "denied@example.invalid") {
        return new Response(
          JSON.stringify({ code: "service_not_entitled" }),
          { status: 403 },
        );
      }
      if (body.email === "busy@example.invalid") {
        return new Response(JSON.stringify({ code: "rate_limited" }), {
          status: 429,
        });
      }
      if (body.email === "2fa@example.invalid" && body.totp_code === "123456") {
        const grant = signGrant(keypair.privateKey, {
          iss: "https://cloud.example.invalid",
          sub: "88",
          email: "2fa@example.invalid",
          aud: "opl-netfleet-cloud",
          service: "netfleet_cloud",
          scope: "console:login",
          role: "user",
          limits: { max_sites: 4 },
          iat: nowSec,
          exp: nowSec + 120,
          jti: "login-grant-1",
        });
        return new Response(
          JSON.stringify({
            enabled: true,
            origin: "https://netfleet.example.invalid",
            grant_token: grant,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ code: "unauthorized" }), {
        status: 401,
      });
    },
  });

  assert.deepEqual(
    await provider.authenticatePasswordDetailed("2fa@example.invalid", "pw"),
    { status: "requires_2fa" },
  );
  assert.deepEqual(
    await provider.authenticatePasswordDetailed("denied@example.invalid", "pw"),
    { status: "not_entitled" },
  );
  assert.deepEqual(
    await provider.authenticatePasswordDetailed("busy@example.invalid", "pw"),
    { status: "rate_limited" },
  );
  assert.deepEqual(
    await provider.authenticatePasswordDetailed(
      "2fa@example.invalid",
      "pw",
      "123456",
    ),
    {
      status: "ok",
      identity: {
        subject: "88",
        email: "2fa@example.invalid",
        role: "user",
        limits: { max_sites: 4 },
      },
    },
  );
});

test("CloudApp disables legacy web password login and issues 30-day sessions via OPL Cloud OIDC PKCE", async (t) => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-cloud-auth-"));
  const sessionPath = path.join(directory, "session-key");
  writeFileSync(sessionPath, Buffer.alloc(32, 4));
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

  const rsaKeys = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const pubJwk = rsaKeys.publicKey.export({ format: "jwk" }) as {
    n: string;
    e: string;
  };
  let capturedChallenge = "";
  let capturedNonce = "";

  const oidc = new OplCloudOidcClient({
    issuer: "https://cloud.example.invalid",
    clientId: "netfleet-web",
    clientSecret: "oidc-secret-xyz",
    redirectUri: "https://netfleet.example.invalid/api/v1/auth/oidc/callback",
    request: async (input, init) => {
      const url = typeof input === "string" ? input : input.url;
      if (url === "https://cloud.example.invalid/.well-known/jwks.json") {
        return new Response(
          JSON.stringify({
            keys: [
              {
                kty: "RSA",
                alg: "RS256",
                use: "sig",
                kid: "oidc-k1",
                n: pubJwk.n,
                e: pubJwk.e,
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url === "https://cloud.example.invalid/oauth2/token") {
        const authHdr = new Headers(init?.headers).get("authorization");
        const expectedAuth = `Basic ${Buffer.from("netfleet-web:oidc-secret-xyz").toString("base64")}`;
        if (authHdr !== expectedAuth) {
          return new Response(JSON.stringify({ error: "invalid_client" }), {
            status: 401,
          });
        }
        const form = new URLSearchParams(String(init?.body ?? ""));
        const verifier = form.get("code_verifier") ?? "";
        const computedChallenge = createHash("sha256")
          .update(verifier)
          .digest("base64url");
        assert.equal(computedChallenge, capturedChallenge);
        assert.equal(form.get("code"), "auth-code-1");
        assert.equal(
          form.get("redirect_uri"),
          "https://netfleet.example.invalid/api/v1/auth/oidc/callback",
        );
        const nowSec = Math.floor(Date.now() / 1000);
        const headerB64 = Buffer.from(
          JSON.stringify({ alg: "RS256", typ: "JWT", kid: "oidc-k1" }),
        ).toString("base64url");
        const claimsB64 = Buffer.from(
          JSON.stringify({
            iss: "https://cloud.example.invalid",
            sub: "43",
            aud: "netfleet-web",
            iat: nowSec,
            exp: nowSec + 300,
            nonce: capturedNonce,
            email: "operator@example.invalid",
            opl_role: "admin",
            opl_limits: { max_sites: 5 },
          }),
        ).toString("base64url");
        const sigB64 = sign(
          "RSA-SHA256",
          Buffer.from(`${headerB64}.${claimsB64}`),
          rsaKeys.privateKey,
        ).toString("base64url");
        return new Response(
          JSON.stringify({
            access_token: "oidc-access-1",
            token_type: "Bearer",
            expires_in: 3600,
            id_token: `${headerB64}.${claimsB64}.${sigB64}`,
          }),
          { status: 200 },
        );
      }
      return new Response("not found", { status: 404 });
    },
  });

  const app = new CloudApp(
    new MemoryStore(),
    {
      mode: "cloud",
      authenticate: async () => null,
    },
    new RuleBundleRegistry(),
    oidc,
  );

  try {
    const disabled = await app.login({
      email: "operator@example.invalid",
      password: "demo-pass",
    });
    assert.equal(disabled.status, 410);
    assert.deepEqual(disabled.body, { error: "password_login_disabled" });
    assert.equal(disabled.session, undefined);

    const started = app.oidcStart("/#/policy");
    assert.equal(started.status, 302);
    assert.ok(started.location);
    assert.ok(started.txCookie);
    const authUrl = new URL(started.location);
    assert.equal(authUrl.origin, "https://cloud.example.invalid");
    assert.equal(authUrl.pathname, "/oauth2/authorize");
    assert.equal(authUrl.searchParams.get("client_id"), "netfleet-web");
    assert.equal(authUrl.searchParams.get("code_challenge_method"), "S256");
    const state = authUrl.searchParams.get("state") ?? "";
    capturedChallenge = authUrl.searchParams.get("code_challenge") ?? "";
    capturedNonce = authUrl.searchParams.get("nonce") ?? "";
    assert.ok(state.length >= 24);

    const badState = await app.oidcCallback(
      new URLSearchParams({ code: "auth-code-1", state: "tampered" }),
      new Headers({ cookie: `${OIDC_TX_COOKIE_NAME}=${started.txCookie}` }),
    );
    assert.equal(badState.location, "/?auth_error=oidc_state_invalid");
    assert.equal(badState.session, undefined);

    const denied = await app.oidcCallback(
      new URLSearchParams({ error: "access_denied", state }),
      new Headers({ cookie: `${OIDC_TX_COOKIE_NAME}=${started.txCookie}` }),
    );
    assert.equal(denied.location, "/?auth_error=service_not_entitled");
    assert.equal(denied.session, undefined);

    const issuedAt = Date.now();
    let now = issuedAt;
    t.mock.method(Date, "now", () => now);
    const okCb = await app.oidcCallback(
      new URLSearchParams({ code: "auth-code-1", state }),
      new Headers({ cookie: `${OIDC_TX_COOKIE_NAME}=${started.txCookie}` }),
    );
    assert.equal(okCb.location, "/#/policy");
    assert.ok(okCb.session);
    const cookieHeader = new Headers({
      cookie: `opl_netfleet_session=${okCb.session}`,
    });
    assert.deepEqual(await app.me(cookieHeader), {
      status: 200,
      body: { email: "operator@example.invalid", role: "admin" },
    });
    assert.equal((await app.overview(cookieHeader)).status, 200);

    now = issuedAt + 30 * 24 * 60 * 60 * 1000 - 1;
    assert.equal((await app.me(cookieHeader)).status, 200);
    now += 1;
    assert.equal((await app.me(cookieHeader)).status, 401);
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("multi-tenant isolation isolates colliding site_id, subscriptions, device tokens, and enforces max_sites", async () => {
  const store = new MemoryStore();
  const keypair = makeEd25519Keypair();
  const verifier = new OplCloudGrantVerifier({
    issuer: "https://cloud.example.invalid",
    publicKeyRaw: keypair.pem,
  });
  const provider = new OplCloudIdentityProvider({
    cloudOrigin: "https://cloud.example.invalid",
    verifier,
  });
  const app = new CloudApp(store, provider);
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-mt-"));
  const masterPath = path.join(directory, "master");
  const sessionPath = path.join(directory, "session");
  writeFileSync(masterPath, Buffer.alloc(32, 5));
  writeFileSync(sessionPath, Buffer.alloc(32, 6));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = masterPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

  const nowSec = Math.floor(Date.now() / 1000);
  const grantFor = (
    sub: string,
    email: string,
    scope: GrantScope,
    maxSites?: number,
  ) =>
    signGrant(keypair.privateKey, {
      iss: "https://cloud.example.invalid",
      sub,
      email,
      aud: "opl-netfleet-cloud",
      service: "netfleet_cloud",
      scope,
      role: "user",
      ...(maxSites ? { limits: { max_sites: maxSites } } : {}),
      iat: nowSec,
      exp: nowSec + 120,
      jti: `jti-${sub}-${scope}`,
    });

  try {
    const enroll101 = grantFor("101", "a@example.invalid", "device:enroll", 2);
    const login101 = grantFor("101", "a@example.invalid", "console:login", 2);
    const enroll202 = grantFor("202", "b@example.invalid", "device:enroll", 2);
    const login202 = grantFor("202", "b@example.invalid", "console:login", 2);

    // Wrong scope rejected
    assert.equal(
      (
        await app.enroll(
          new Headers({ authorization: `Bearer ${login101}` }),
          { name: "Home", device_id: "device-101-alpha" },
        )
      ).status,
      401,
    );
    assert.equal(
      (await app.login({ grant_token: enroll101 })).status,
      401,
    );

    // Cloud mode refuses password in /agent/enroll
    assert.equal(
      (
        await app.enroll(new Headers(), {
          email: "a@example.invalid",
          password: "secret",
        })
      ).status,
      401,
    );

    // Both tenant 101 and tenant 202 can enroll with identical colliding site_id="home"
    const res101 = await app.enroll(
      new Headers({ authorization: `Bearer ${enroll101}` }),
      { site_id: "home", name: "Alice Home", device_id: "device-101-alpha" },
    );
    assert.equal(res101.status, 200);
    const tok101 = (res101.body as { device_token: string }).device_token;

    const res202 = await app.enroll(
      new Headers({ authorization: `Bearer ${enroll202}` }),
      { site_id: "home", name: "Bob Home", device_id: "device-202-alpha" },
    );
    assert.equal(res202.status, 200);
    const tok202 = (res202.body as { device_token: string }).device_token;

    // Both tenants create subscription with colliding id="main-sub" & different secret URLs
    const auth101 = new Headers({ authorization: `Bearer ${login101}` });
    const auth202 = new Headers({ authorization: `Bearer ${login202}` });
    assert.equal(
      (
        await app.createSubscription(auth101, {
          id: "main-sub",
          name: "Alice Sub",
          url: "https://alice.example.invalid/sub",
        })
      ).status,
      201,
    );
    assert.equal(
      (
        await app.createSubscription(auth202, {
          id: "main-sub",
          name: "Bob Sub",
          url: "https://bob.example.invalid/sub",
        })
      ).status,
      201,
    );
    await app.grants(auth101, "home", { subscription_ids: ["main-sub"] });
    await app.grants(auth202, "home", { subscription_ids: ["main-sub"] });

    // Device pull isolates URLs per tenant
    const pull101 = (
      await app.subscriptions(
        new Headers({ authorization: `Bearer ${tok101}` }),
      )
    ).body as { subscriptions: { id: string; url: string }[] };
    assert.equal(pull101.subscriptions[0].url, "https://alice.example.invalid/sub");

    const pull202 = (
      await app.subscriptions(
        new Headers({ authorization: `Bearer ${tok202}` }),
      )
    ).body as { subscriptions: { id: string; url: string }[] };
    assert.equal(pull202.subscriptions[0].url, "https://bob.example.invalid/sub");

    // Cross-tenant overview isolation
    const overview101 = (await app.overview(auth101)).body as {
      sites: { name: string }[];
    };
    assert.deepEqual(
      overview101.sites.map((s) => s.name),
      ["Alice Home"],
    );

    // Tenant 101 has max_sites=2 -> second site succeeds, third hits 409 site_limit
    assert.equal(
      (await app.createSite(auth101, { id: "lab", name: "Alice Lab" })).status,
      201,
    );
    const thirdSite = await app.enroll(
      new Headers({ authorization: `Bearer ${enroll101}` }),
      { name: "Alice Third", device_id: "device-101-third" },
    );
    assert.equal(thirdSite.status, 409);
    assert.deepEqual(thirdSite.body, { error: "site_limit" });
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("self-hosted auto-enrollment creates, idempotently re-pairs by device_id, renames, and unenrolls sites", async () => {
  const store = new MemoryStore();
  const provider = {
    mode: "self-hosted" as const,
    authenticate: async () => null,
    authenticatePassword: async (email: string, password: string) => {
      if (password !== "gw-pass") return null;
      const actor = email.startsWith("owner@") ? "1001" : "1002";
      return { subject: actor, email, role: "owner" as const };
    },
  };
  const app = new CloudApp(store, provider);
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-enroll-"));
  const masterPath = path.join(directory, "master");
  const sessionPath = path.join(directory, "session");
  writeFileSync(masterPath, Buffer.alloc(32, 5));
  writeFileSync(sessionPath, Buffer.alloc(32, 6));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = masterPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

  try {
    assert.equal(
      (
        await app.enroll(new Headers(), {
          email: "owner@example.invalid",
          password: "wrong",
          name: "Home Router",
        })
      ).status,
      401,
    );

    const created = await app.enroll(new Headers(), {
      email: "owner@example.invalid",
      password: "gw-pass",
      name: "家用主路由",
      device_id: "router-device-00112233",
    });
    assert.equal(created.status, 200);
    const createdBody = created.body as {
      ok: boolean;
      site_id: string;
      name: string;
      revision: number;
      device_token: string;
      enrolled: string;
    };
    assert.equal(createdBody.ok, true);
    assert.equal(createdBody.enrolled, "created");
    assert.match(createdBody.site_id, /^site-[a-f0-9]{8}$/);
    assert.equal(createdBody.name, "家用主路由");
    assert.match(createdBody.device_token, /^[A-Za-z0-9_-]{43}$/);

    const login = await app.login({
      email: "owner@example.invalid",
      password: "gw-pass",
    });
    assert.equal(login.status, 200);
    const ownerCookie = new Headers({
      cookie: `opl_netfleet_session=${login.session}`,
    });

    assert.equal(
      (
        await app.createSubscription(ownerCookie, {
          id: "sub-alpha",
          name: "Sub Alpha",
          url: "https://sub.example.invalid/alpha",
        })
      ).status,
      201,
    );
    assert.equal(
      (
        await app.grants(ownerCookie, createdBody.site_id, {
          subscription_ids: ["sub-alpha"],
        })
      ).status,
      200,
    );

    const repaired = await app.enroll(new Headers(), {
      email: "owner@example.invalid",
      password: "gw-pass",
      name: "Home Router Pro",
      device_id: "router-device-00112233",
    });
    assert.equal(repaired.status, 200);
    const repairedBody = repaired.body as typeof createdBody;
    assert.equal(repairedBody.enrolled, "repaired");
    assert.equal(repairedBody.site_id, createdBody.site_id);
    assert.equal(repairedBody.revision, 1);
    assert.notEqual(repairedBody.device_token, createdBody.device_token);

    assert.equal(
      (
        await app.subscriptions(
          new Headers({ authorization: `Bearer ${createdBody.device_token}` }),
        )
      ).status,
      401,
    );
    const newDeviceAuth = new Headers({
      authorization: `Bearer ${repairedBody.device_token}`,
    });
    assert.equal((await app.subscriptions(newDeviceAuth)).status, 200);
    assert.equal(
      (
        await app.heartbeat(newDeviceAuth, {
          site_id: createdBody.site_id,
          applied_revision: 1,
          mode: "netfleet",
          route_units: [],
          services: [],
          egresses: [],
          business_groups: [],
          selection: {},
          traffic: { upload_bytes: 100, download_bytes: 200 },
        })
      ).status,
      200,
    );

    assert.equal(
      (
        await app.renameSite(ownerCookie, createdBody.site_id, {
          name: "Gateway Alpha Edge",
        })
      ).status,
      200,
    );
    const overview = (await app.overview(ownerCookie)).body as {
      sites: { id: string; name: string }[];
    };
    assert.equal(
      overview.sites.find((s) => s.id === createdBody.site_id)?.name,
      "Gateway Alpha Edge",
    );

    // Unenroll revokes token immediately
    assert.equal((await app.unenroll(newDeviceAuth)).status, 200);
    assert.equal((await app.subscriptions(newDeviceAuth)).status, 401);
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("SQLite store preserves multi-tenant catalogs, token index, and snapshots", async () => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-cloud-test-"));
  const store = new SqliteStore(path.join(directory, "store.sqlite"));
  try {
    await store.change("101", (catalog) => {
      catalog.fleet_policy = {
        revision: 3,
        ...fleetPolicyInput,
      };
      catalog.sites["home"] = {
        id: "home",
        name: "A",
        owner: "101",
        revision: 1,
        grants: [],
        token_hash: sha256("token-101"),
      };
      return { result: true, write: true };
    });
    await store.change("202", (catalog) => {
      catalog.sites["home"] = {
        id: "home",
        name: "B",
        owner: "202",
        revision: 3,
        grants: [],
        token_hash: sha256("token-202"),
      };
      return { result: true, write: true };
    });
    assert.deepEqual(await store.listTenantIds(), ["101", "202"]);
    assert.deepEqual((await store.catalog("101")).fleet_policy, {
      revision: 3,
      ...fleetPolicyInput,
    });
    assert.deepEqual(await store.resolveDeviceToken(sha256("token-101")), {
      owner: "101",
      site_id: "home",
    });
    assert.deepEqual(await store.resolveDeviceToken(sha256("token-202")), {
      owner: "202",
      site_id: "home",
    });

    await store.heartbeat("101", "home", (catalog) => {
      assert.equal(catalog.sites["home"].revision, 1);
      assert.equal(catalog.fleet_policy?.revision, 3);
      return {
        result: true,
        snapshot: {
          last_seen_at: new Date().toISOString(),
          latest: { ...heartbeat, site_id: "home" },
          trend: [{ at: new Date().toISOString(), download_bytes: 250 }],
        },
      };
    });
    assert.equal(
      (await store.snapshots("101", ["home"]))[0]?.latest.site_id,
      "home",
    );
    assert.equal((await store.snapshots("202", ["home"]))[0], null);

    await store.change("101", (catalog) => {
      delete catalog.sites["home"];
      return { result: true, write: true, removeSnapshot: "home" };
    });
    assert.equal((await store.snapshots("101", ["home"]))[0], null);
    assert.equal(await store.resolveDeviceToken(sha256("token-101")), null);
    assert.deepEqual(await store.listTenantIds(), ["101", "202"]);
    await store.change("101", (catalog) => {
      delete catalog.fleet_policy;
      return { result: true, write: true };
    });
    assert.equal((await store.catalog("101")).fleet_policy, undefined);
    assert.deepEqual(await store.listTenantIds(), ["202"]);
  } finally {
    store.close();
    rmSync(directory, { recursive: true, force: true });
  }
});

test("Firestore adapter uses tenant-prefixed documents, read-before-write transactions, and snapshots", async () => {
  const db = new FakeFirestore();
  const store = new FirestoreStore(db as never);
  await store.change("101", (catalog) => {
    catalog.fleet_policy = { revision: 2, ...fleetPolicyInput };
    catalog.sites["site-a"] = {
      id: "site-a",
      name: "A",
      owner: "101",
      revision: 2,
      grants: [],
      token_hash: sha256("tok-fs-101"),
    };
    return { result: true, write: true };
  });
  assert.ok(db.documents.has("tenants/101/sites/site-a"));
  assert.equal(db.documents.has("tenants/101/policy/fleet"), true);
  assert.deepEqual(await store.resolveDeviceToken(sha256("tok-fs-101")), {
    owner: "101",
    site_id: "site-a",
  });
  assert.deepEqual(await store.listTenantIds(), ["101"]);

  const revisions = await store.heartbeat("101", "site-a", (catalog) => ({
    result: [catalog.sites["site-a"].revision, catalog.fleet_policy?.revision],
    snapshot: {
      last_seen_at: "2026-01-01T00:00:00.000Z",
      latest: heartbeat,
      trend: [],
    },
  }));
  assert.deepEqual(revisions, [2, 2]);
  assert.equal(
    (await store.snapshots("101", ["site-a", "site-b"]))[0]?.last_seen_at,
    "2026-01-01T00:00:00.000Z",
  );
  assert.equal((await store.snapshots("101", ["site-a", "site-b"]))[1], null);

  await store.change("101", (catalog) => {
    delete catalog.sites["site-a"];
    return { result: true, write: true, removeSnapshot: "site-a" };
  });
  assert.deepEqual((await store.catalog("101")).sites, {});
  assert.deepEqual((await store.catalog("101")).fleet_policy, { revision: 2, ...fleetPolicyInput });
  assert.equal((await store.snapshots("101", ["site-a"]))[0], null);
  assert.equal(await store.resolveDeviceToken(sha256("tok-fs-101")), null);
  assert.deepEqual(await store.listTenantIds(), ["101"]);
  await store.change("101", (catalog) => {
    assert.equal(catalog.fleet_policy?.revision, 2);
    delete catalog.fleet_policy;
    return { result: true, write: true };
  });
  assert.equal(db.documents.has("tenants/101/policy/fleet"), false);
  assert.deepEqual(await store.listTenantIds(), []);
});

test("heartbeat rejects unlisted and private network fields", async () => {
  const { validHeartbeat } = await import("../src/heartbeat.js");
  assert.equal(validHeartbeat(heartbeat), true);
  for (const payload of [
    { ...heartbeat, client_ip: "192.168.1.2" },
    { ...heartbeat, access_url: "https://router.example.invalid" },
    { ...heartbeat, logs: ["raw"] },
    { ...heartbeat, credentials: { token: "secret" } },
    { ...heartbeat, traffic: { ...heartbeat.traffic, local_ip: "10.0.0.1" } },
  ])
    assert.equal(validHeartbeat(payload), false);
});

test("fleet policy validation enforces egress, probe, safety, and routing contracts", async () => {
  const { validFleetPolicyInput, validFleetProbe, validHeartbeat } = await import("../src/heartbeat.js");
  assert.equal(validFleetPolicyInput(fleetPolicyInput), true);
  assert.equal(validFleetPolicyInput({
    ...fleetPolicyInput,
    revision: 100,
    updated_at: "2026-12-03T00:00:00.000Z",
  }), true);
  const overseas = fleetPolicyInput.egresses.overseas;
  const spare = { display_name: "备用", enabled: true, mode: "manual", fallback_egress: "overseas" };
  const probe = {
    id: "health", service: "google", enabled: true, mode: "required", kind: "http",
    url: "https://example.com/health", method: "HEAD", expected_status: [200, 204],
  };
  const chain = { overseas, spare, secondary: { ...spare, fallback_egress: "spare" } };
  assert.equal(validFleetPolicyInput({ ...fleetPolicyInput, egresses: chain, service_probes: [probe] }), true);
  for (const invalid of [
    { ...fleetPolicyInput, egresses: {} },
    { ...fleetPolicyInput, egresses: { overseas: { ...overseas, enabled: false } } },
    { ...fleetPolicyInput, egresses: { overseas, spare: { ...spare, fallback_egress: "spare" } } },
    { ...fleetPolicyInput, egresses: { overseas, spare: { ...spare, fallback_egress: "missing" } } },
    { ...fleetPolicyInput, egresses: { ...chain, overseas: { ...overseas, fallback_egress: "secondary" } } },
    { ...fleetPolicyInput, egresses: { ...chain, spare: { ...spare, enabled: false } } },
    { ...fleetPolicyInput, egresses: { overseas: { ...overseas, allow_regions: Array(65).fill("jp") } } },
    { ...fleetPolicyInput, safety: { ...fleetPolicyInput.safety, unmanaged: true } },
    { ...fleetPolicyInput, service_probes: [probe, probe] },
    { ...fleetPolicyInput, service_probes: Array.from({ length: 17 }, (_, i) => ({ ...probe, id: `probe-${i}` })) },
    { ...fleetPolicyInput, routing_rules: [{ kind: "domain_suffix", value: "example.com" }] },
    { ...fleetPolicyInput, automation: { ...fleetPolicyInput.automation, enabled: undefined } },
    { ...fleetPolicyInput, unexpected: true },
  ]) assert.equal(validFleetPolicyInput(invalid), false);

  assert.equal(validFleetProbe(probe), true);
  const { url, method, expected_status, ...probeBase } = probe;
  for (const [kind, port] of [["tls", 443], ["ssh", 22]] as const) {
    const connection = { ...probeBase, kind, host: "example.invalid", port };
    assert.equal(validFleetProbe(connection), true);
    assert.equal(validFleetProbe({ ...connection, host: "https://example.invalid" }), false);
    assert.equal(validFleetProbe({ ...connection, port: 65536 }), false);
  }
  for (const change of [
    { url: undefined }, { url: "http://example.invalid/probe" }, { id: "bad_id" },
    { service: "two words" }, { method: "POST" }, { expected_status: [200, "204"] },
    { timeout_ms: 499 }, { timeout_ms: 30001 }, { secret: "unexpected" },
  ]) assert.equal(validFleetProbe({ ...probe, ...change }), false);
  assert.equal(validFleetProbe({ ...probe, url: "http://127.0.0.1/health" }), false);
  assert.equal(validFleetProbe({ ...probe, url: "http://127.0.0.1/health" }, true), true);
  assert.equal(validFleetProbe({ ...probe, url: "http://example.invalid/probe" }, true), false);

  const summary = {
    revision: "a".repeat(64),
    providers: [],
    egresses: [{ id: "overseas", display_name: "Overseas", enabled: true, mode: "automatic", region_ids: [], allow_regions: ["jp"], exclude_regions: [] }],
    services: Array.from({ length: 128 }, (_, index) => ({ id: `service-${index}` })),
    business_groups: [],
    routing_rules: [],
    automation: fleetPolicyInput.automation,
    safety: fleetPolicyInput.safety,
    service_probes: [probe],
  };
  assert.equal(validHeartbeat({ ...heartbeat, policy_summary: summary }), true);
  assert.equal(validHeartbeat({ ...heartbeat, policy_summary: { ...summary, services: [...summary.services, { id: "extra" }] } }), false);
  assert.equal(validHeartbeat({ ...heartbeat, policy_summary: { ...summary, service_probes: [{ ...probe, url: undefined }] } }), false);
  assert.equal(validHeartbeat({ ...heartbeat, applied_policy_revision: 1 }), true);
  assert.equal(validHeartbeat({ ...heartbeat, applied_policy_revision: -1 }), false);
});

test("fleet policy HTTP routes authenticate humans and devices, isolate tenants, and drive heartbeats", async () => {
  const store = new SqliteStore(":memory:");
  const httpApp = new CloudApp(store, {
    authenticate: async (token) => token === "owner-43"
      ? identity
      : token === "owner-44"
        ? { ...identity, subject: "44", email: "other@example.invalid" }
        : null,
  });
  const server = createCloudServer(httpApp);
  try {
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    const address = server.address();
    assert.ok(address && typeof address !== "string");
    const origin = `http://127.0.0.1:${address.port}`;
    const request = (route: string, options: { method?: string; token?: string; body?: unknown } = {}) =>
      fetch(origin + route, {
        method: options.method ?? "GET",
        headers: {
          ...(options.token ? { authorization: `Bearer ${options.token}` } : {}),
          ...(options.body !== undefined ? { "content-type": "application/json" } : {}),
        },
        ...(options.body !== undefined ? { body: JSON.stringify(options.body) } : {}),
      });

    assert.equal((await request("/api/v1/policy")).status, 401);
    assert.equal((await request("/api/v1/policy", { method: "PUT", body: fleetPolicyInput })).status, 401);
    assert.equal((await request("/api/v1/agent/policy", { token: "owner-43" })).status, 401);
    assert.deepEqual(await (await request("/api/v1/policy", { token: "owner-43" })).json(), { policy: null });

    for (const [site, token] of [["home", "owner-43"], ["home-two", "owner-43"], ["home", "owner-44"]]) {
      assert.equal((await request("/api/v1/sites", { method: "POST", token, body: { id: site, name: site } })).status, 201);
    }
    const siteToken = async (token: string) => {
      const response = await request("/api/v1/sites/home/token", { method: "POST", token });
      assert.equal(response.status, 200);
      return (await response.json() as { device_token: string }).device_token;
    };
    const homeToken = await siteToken("owner-43");
    const otherToken = await siteToken("owner-44");
    assert.equal((await request("/api/v1/policy", { token: homeToken })).status, 401);
    assert.equal((await request("/api/v1/policy", { method: "PUT", token: homeToken, body: fleetPolicyInput })).status, 401);
    assert.deepEqual(await (await request("/api/v1/agent/policy", { token: otherToken })).json(), { revision: 0, policy: null });

    const malformed = await request("/api/v1/policy", { method: "PUT", token: "owner-43", body: { ...fleetPolicyInput, safety: {} } });
    assert.equal(malformed.status, 400);
    assert.deepEqual(await malformed.json(), { error: "invalid_fleet_policy" });
    const saved = await request("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: { ...fleetPolicyInput, revision: 99, updated_at: "client-value" },
    });
    assert.equal(saved.status, 200);
    const { ok, policy: firstPolicy } = await saved.json() as { ok: boolean; policy: FleetPolicy };
    assert.equal(ok, true);
    assert.equal(firstPolicy.revision, 1);
    assert.notEqual(firstPolicy.updated_at, "client-value");
    const secondSave = await request("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: fleetPolicyInput,
    });
    assert.equal(secondSave.status, 200);
    const { policy } = await secondSave.json() as { policy: FleetPolicy };
    assert.equal(policy.revision, 2);
    assert.deepEqual(await (await request("/api/v1/policy", { token: "owner-43" })).json(), { policy });
    assert.deepEqual(await (await request("/api/v1/policy", { token: "owner-44" })).json(), { policy: null });
    const ownerSites = Object.values((await store.catalog("43")).sites);
    assert.equal(ownerSites.length, 2);
    for (const site of ownerSites) {
      assert.equal(site.burst_until, Date.parse(policy.updated_at ?? "") + 90000);
    }
    assert.equal((await store.catalog("44")).sites.home.burst_until, undefined);

    const agentPolicy = await request("/api/v1/agent/policy", { token: homeToken });
    assert.equal(agentPolicy.status, 200);
    assert.deepEqual(await agentPolicy.json(), { revision: 2, policy });
    const otherPolicy = await request("/api/v1/agent/policy", { token: otherToken });
    assert.equal(otherPolicy.status, 200);
    assert.deepEqual(await otherPolicy.json(), { revision: 0, policy: null });

    const heartbeatResponse = await request("/api/v1/agent/heartbeat", {
      method: "POST",
      token: homeToken,
      body: { ...heartbeat, site_id: "home" },
    });
    assert.equal(heartbeatResponse.status, 200);
    const heartbeatBody = await heartbeatResponse.json() as { desired_policy_revision: number; poll_interval_seconds: number };
    assert.equal(heartbeatBody.desired_policy_revision, 2);
    assert.equal(heartbeatBody.poll_interval_seconds, 5);
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
  }
});

test("heartbeat supports v0.9.58 payloads and compares the applied fleet policy revision", async () => {
  const store = new MemoryStore();
  const app = new CloudApp(store, admin);
  const auth = new Headers({ authorization: "Bearer approved" });
  assert.equal((await app.createSite(auth, { id: "policy-home", name: "Home" })).status, 201);
  const token = (await app.rotateToken(auth, "policy-home")).body.device_token as string;
  const device = new Headers({ authorization: `Bearer ${token}` });
  assert.equal((await app.updatePolicy(auth, fleetPolicyInput)).status, 200);
  await store.change("43", (catalog) => {
    catalog.sites["policy-home"].burst_until = Date.now() - 1;
    return { result: true, write: true };
  });

  const oldRouter = { ...heartbeat, site_id: "policy-home", applied_revision: 0 };
  const oldResponse = await app.heartbeat(device, oldRouter);
  assert.equal(oldResponse.status, 200);
  assert.equal((oldResponse.body as { desired_policy_revision: number }).desired_policy_revision, 1);
  assert.equal((oldResponse.body as { poll_interval_seconds: number }).poll_interval_seconds, 5);

  const stale = await app.heartbeat(device, { ...oldRouter, applied_policy_revision: 2 });
  assert.equal(stale.status, 200);
  assert.equal((stale.body as { poll_interval_seconds: number }).poll_interval_seconds, 5);

  const applied = await app.heartbeat(device, { ...oldRouter, applied_policy_revision: 1 });
  assert.equal(applied.status, 200);
  assert.equal((applied.body as { desired_policy_revision: number }).desired_policy_revision, 1);
  assert.equal((applied.body as { poll_interval_seconds: number }).poll_interval_seconds, 60);

  // Validate v0.9.60 service_overrides round-trip + egress.qualification + service.folded_to_egress_id.
  const badOverride = await app.updatePolicy(auth, {
    ...fleetPolicyInput,
    service_overrides: { steam: { egress: "missing" } },
  });
  assert.equal(badOverride.status, 400);
  const withOverrides = await app.updatePolicy(auth, {
    ...fleetPolicyInput,
    service_overrides: { steam: { egress: "overseas" }, microsoft: { target: "direct" } },
  });
  assert.equal(withOverrides.status, 200);
  assert.deepEqual((withOverrides.body as { policy: FleetPolicy }).policy.service_overrides, {
    steam: { egress: "overseas" },
    microsoft: { target: "direct" },
  });
  const flatHeartbeat = {
    ...oldRouter,
    applied_policy_revision: 2,
    egresses: [{ id: "overseas", display_name: "海外加速", enabled: true, state: "normal", data_path: "preferred", qualification: { state: "passed", probe_ids: ["ai-gemini"] } }],
    services: [{ id: "claude", business_group: "special", egress_id: "claude", folded_to_egress_id: "overseas", selected_egress_id: "overseas", state: "normal", data_path: "preferred" }],
    policy_summary: {
      revision: "a".repeat(64),
      providers: [],
      egresses: [{ id: "overseas", display_name: "海外加速", enabled: true, mode: "automatic", region_ids: [] }],
      services: [],
      business_groups: [],
      routing_rules: [],
      automation: {
        enabled: true,
        selection_interval_seconds: 1800,
        subscription_refresh_enabled: true,
        subscription_refresh_interval_seconds: 43200,
      },
      service_overrides: { steam: { egress: "overseas" } },
    },
  };
  assert.equal((await app.heartbeat(device, flatHeartbeat)).status, 200);
});

test("fleet-policy CLI validates and writes a SQLite policy with a summary-only set response", async () => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-policy-cli-"));
  const database = path.join(directory, "store.sqlite");
  const file = path.join(directory, "policy.json");
  const cloudDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  writeFileSync(file, JSON.stringify(fleetPolicyInput));
  const store = new SqliteStore(database);
  try {
    await store.change("91", (catalog) => {
      for (const id of ["home", "lab"]) {
        catalog.sites[id] = {
          id,
          name: id,
          owner: "91",
          revision: 0,
          grants: [],
        };
      }
      return { result: true, write: true };
    });
    const execute = (...args: string[]) => spawnSync(process.execPath, [
      "--import", "tsx", "src/fleet-policy-cli.ts", "--sqlite", database, ...args,
    ], { cwd: cloudDir, encoding: "utf8" });
    const set = execute("set", "--owner", "91", "--file", file);
    assert.equal(set.status, 0, set.stderr);
    const output = set.stdout.trim();
    assert.deepEqual(JSON.parse(output), { ok: true, revision: 1, sites: 2 });
    assert.equal(output.includes("example.com"), false);
    const owners = execute("list-owners");
    assert.equal(owners.status, 0, owners.stderr);
    assert.deepEqual(JSON.parse(owners.stdout), ["91"]);
    writeFileSync(file, JSON.stringify({ egresses: {} }));
    const rejected = execute("set", "--owner", "91", "--file", file);
    assert.equal(rejected.status, 1);
    const stderrLines = rejected.stderr
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter((line) => line && !line.startsWith("(node:") && !line.startsWith("(Use `node --trace-warnings"));
    assert.deepEqual(stderrLines, ["invalid_fleet_policy"]);
    assert.equal(rejected.stdout, "");

    const get = execute("get", "--owner", "91");
    assert.equal(get.status, 0, get.stderr);
    const { revision, updated_at, ...policy } = JSON.parse(get.stdout);
    assert.equal(revision, 1);
    assert.ok(Number.isFinite(Date.parse(updated_at)));
    assert.deepEqual(policy, fleetPolicyInput);
    for (const site of Object.values((await store.catalog("91")).sites)) {
      assert.ok((site.burst_until ?? 0) > Date.now());
    }
  } finally {
    store.close();
    rmSync(directory, { recursive: true, force: true });
  }
});

test("site tokens, grants, and watchdog isolate subscription distribution and multi-tenant alerts", async () => {
  const directory = mkdtempSync(
    path.join(os.tmpdir(), "netfleet-cloud-secrets-"),
  );
  const keyPath = path.join(directory, "master-key");
  const sessionPath = path.join(directory, "session-key");
  const watchdogPath = path.join(directory, "watchdog-key");
  writeFileSync(keyPath, Buffer.alloc(32, 1));
  writeFileSync(sessionPath, Buffer.alloc(32, 2));
  writeFileSync(watchdogPath, Buffer.alloc(32, 3));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = keyPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;
  process.env.OPL_NETFLEET_CLOUD_WATCHDOG_SECRET_FILE = watchdogPath;
  const store = new MemoryStore();
  const app = new CloudApp(store, admin);
  const auth = new Headers({ authorization: "Bearer approved" });
  try {
    assert.equal((await app.overview(new Headers())).status, 401);
    assert.equal(
      (await app.createSite(auth, { id: "site-a", name: "Site A" })).status,
      201,
    );
    assert.equal(
      (await app.createSite(auth, { id: "site-b", name: "Site B" })).status,
      201,
    );
    const tokenA = (await app.rotateToken(auth, "site-a")).body
      .device_token as string;
    const tokenB = (await app.rotateToken(auth, "site-b")).body
      .device_token as string;
    assert.equal(
      (
        await app.createSubscription(auth, {
          id: "provider-a",
          name: "Provider A",
          url: "https://provider.example.invalid/a",
        })
      ).status,
      201,
    );
    assert.equal(
      (
        await app.createSubscription(auth, {
          id: "provider-b",
          name: "Provider B",
          url: "https://provider.example.invalid/b",
        })
      ).status,
      201,
    );
    await app.grants(auth, "site-a", { subscription_ids: ["provider-a"] });
    await app.grants(auth, "site-b", { subscription_ids: ["provider-b"] });
    const deviceA = new Headers({ authorization: `Bearer ${tokenA}` });
    const deviceB = new Headers({ authorization: `Bearer ${tokenB}` });
    assert.equal(
      (await app.heartbeat(deviceA, { ...heartbeat, applied_revision: 1 }))
        .status,
      200,
    );
    assert.equal(
      (
        await app.heartbeat(
          new Headers({ authorization: "Bearer invalid" }),
          heartbeat,
        )
      ).status,
      401,
    );
    const subscriptionsA = (await app.subscriptions(deviceA)).body as {
      subscriptions: { id: string; url: string }[];
    };
    assert.deepEqual(
      subscriptionsA.subscriptions.map((item) => item.id),
      ["provider-a"],
    );
    assert.equal(
      subscriptionsA.subscriptions[0].url,
      "https://provider.example.invalid/a",
    );
    const subscriptionsB = (await app.subscriptions(deviceB)).body as {
      subscriptions: { id: string }[];
    };
    assert.deepEqual(
      subscriptionsB.subscriptions.map((item) => item.id),
      ["provider-b"],
    );
    const listed = (await app.listSubscriptions(auth)).body as {
      subscriptions: Record<string, unknown>[];
    };
    assert.equal(JSON.stringify(listed).includes("envelope"), false);
    assert.equal(JSON.stringify(listed).includes("https://"), false);
    const watchdog = await app.watchdog(
      new Headers({
        authorization: `Bearer ${Buffer.alloc(32, 3).toString("base64url")}`,
      }),
    );
    assert.equal(watchdog.status, 200);
    assert.deepEqual(
      (watchdog.body as {
        sites: { owner_actor_id: string; site_id: string }[];
      }).sites.map((site) => `${site.owner_actor_id}:${site.site_id}`),
      ["43:site-b"],
    );
    assert.equal(
      (
        await app.watchdog(new Headers({ authorization: "Bearer invalid" }))
      ).status,
      401,
    );
    assert.equal((await app.deleteSite(auth, "site-a")).status, 200);
    assert.equal(store.snapshotsValue.has("43:site-a"), false);
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_WATCHDOG_SECRET_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("Phase 3: heartbeat v3, subscription adoption, UniFi config/actions, receipts, and Firestore writeSite", async () => {
  const { validHeartbeat } = await import("../src/heartbeat.js");
  const longEgressId = "e".repeat(48);
  const longRouteUnitId = `${longEgressId}-${"a".repeat(12)}`;
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-phase3-"));
  const masterPath = path.join(directory, "master");
  const sessionPath = path.join(directory, "session");
  writeFileSync(masterPath, Buffer.alloc(32, 7));
  writeFileSync(sessionPath, Buffer.alloc(32, 8));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = masterPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

  const db = new FakeFirestore();
  const store = new FirestoreStore(db as never);
  const app = new CloudApp(store, admin);
  const auth = new Headers({ authorization: "Bearer approved" });

  try {
    await app.createSite(auth, { id: "home", name: "Home" });
    const deviceToken = (await app.rotateToken(auth, "home")).body
      .device_token as string;
    const deviceHeaders = new Headers({
      authorization: `Bearer ${deviceToken}`,
    });

    // Legacy v1 plain-URL encrypted subscription remains readable
    await store.change("43", (catalog) => {
      catalog.subscriptions["legacy_sub"] = {
        id: "legacy_sub",
        name: "Legacy Airport",
        owner: "43",
        fingerprint: sha256("https://legacy.example.invalid/sub").slice(0, 12),
        envelope: seal(
          "https://legacy.example.invalid/sub",
          Buffer.alloc(32, 7),
          "tenant:43:subscription:legacy_sub",
        ),
      };
      return { result: true, write: true };
    });

    // v3 heartbeat with egress, service, route-unit, and privacy-safe summary data
    const hbV3 = {
      site_id: "home",
      applied_revision: 0,
      mode: "netfleet",
      managed_subscriptions_mode: "local",
      egresses: [{
        id: "overseas",
        display_name: "海外加速",
        display_order: 10,
        enabled: true,
        mode: "automatic",
        state: "normal",
        data_path: "preferred",
        user_mode: "automatic",
        region_id: "hong_kong",
        region_name: "🇭🇰 香港",
        provider_id: "doggo_gmail",
        provider_name: "狗狗加速.com · Gmail账户",
        node_id: "node-abcdef012345",
        node_name: "香港 IEPL 01",
        alive: true,
        rtt_ms: 35,
        route_unit_ids: ["overseas-default"],
        selectable_regions: [],
      }],
      route_units: [
        { id: "overseas-default", egress_id: "overseas", state: "normal", data_path: "preferred" },
        { id: longRouteUnitId, egress_id: longEgressId, state: "unknown_grace", data_path: "native",
          qualification: { state: "unknown", probe_ids: ["probe-a"], sampled_at: 1796112000 } },
      ],
      services: [{ id: "gemini", display_name: "Gemini", business_group: "ai", egress_id: "ai", state: "fallback_degraded", data_path: "fallback",
        selected_egress_id: "overseas", selected_route_unit_id: "overseas-default", qualification: { state: "denied", probe_ids: ["ai-gemini"], sampled_at: "2026-11-29T00:00:00Z" } }],
      business_groups: [{ id: "ai", display_name: "AI", service_ids: ["gemini"] }],
      selection: { automatic_egress_ids: ["overseas"], paused_egress_ids: [], automation_paused: false },
      traffic: { upload_bps: 1200, download_bps: 9800, download_bytes: 50000 },
      quotas: [
        {
          provider: "doggo_gmail",
          provider_name: "狗狗加速.com · Gmail账户",
          remaining_bytes: 9000,
          total_bytes: 10000,
        },
      ],
      available_regions: [
        { id: "hong_kong", name: "🇭🇰 香港", available_count: 3 },
        { id: "singapore", name: "🇸🇬 新加坡", available_count: 6 },
      ],
      local_subscriptions: [
        {
          id: "doggo_gmail",
          name: "狗狗加速.com",
          alias: "Gmail账户",
          display_name: "狗狗加速.com · Gmail账户",
          user_agent: "clash.meta",
          quota_reset_day: 15,
          has_url: true,
          node_count: 40,
        },
      ],
      policy_summary: {
        revision: "a".repeat(64),
        providers: [
          {
            id: "doggo_gmail",
            section: "doggo_gmail",
            display_name: "狗狗加速.com · Gmail账户",
            enabled: true,
            role: "primary",
            billing: "subscription",
          },
        ],
        egresses: [
          { id: "overseas", display_name: "海外加速", enabled: true, mode: "automatic", region_ids: ["hong_kong", "singapore"], fallback_egress: undefined },
          { id: "ai", display_name: "AI 出口", enabled: true, mode: "automatic", region_ids: ["singapore"] },
        ],
        services: [{ id: "gemini", display_name: "Gemini", business_group: "ai", egress_id: "ai", probe_ids: ["ai-gemini"] }],
        business_groups: [{ id: "ai", display_name: "AI", service_ids: ["gemini"] }],
        routing_rules: [
          { kind: "domain_suffix", value: "openai.com", egress: "overseas" },
        ],
        automation: {
          enabled: true,
          selection_interval_seconds: 900,
          subscription_refresh_enabled: true,
          subscription_refresh_interval_seconds: 43200,
        },
      },
    };
    assert.equal(validHeartbeat(hbV3), true);
    assert.equal(heartbeatEgresses(hbV3)[0].selectable_regions?.length, 0);
    assert.equal(validHeartbeat({
      ...hbV3,
      egresses: [...hbV3.egresses, { id: longEgressId, enabled: false, selectable_regions: [] }],
    }), true);
    assert.deepEqual(egressAvailableRegions(heartbeatEgresses(hbV3)[0], hbV3), []);
    assert.equal(JSON.stringify(hbV3).includes("route_units"), true);
    assert.equal(validHeartbeat({
      site_id: "legacy-home",
      applied_revision: 0,
      mode: "netfleet",
      capabilities: [],
      traffic: {},
    }), false);
    assert.equal(validHeartbeat({
      ...hbV3,
      services: [{ ...hbV3.services[0], qualification: { state: "denied", probe_ids: ["ai-gemini"], results: { body: "private response" } } }],
    }), false);
    assert.equal(validHeartbeat({
      ...hbV3,
      policy_summary: {
        ...hbV3.policy_summary,
        routing_rules: [{ kind: "domain_suffix", value: "example.com", capability: "overseas" }],
      },
    }), false);
    assert.deepEqual(policyEgresses(hbV3).map((egress) => egress.id), ["overseas", "ai"]);
    assert.equal(heartbeatEgresses(hbV3)[0].region_id, "hong_kong");
    assert.equal(
      validHeartbeat({
        ...hbV3,
        local_subscriptions: [
          { ...hbV3.local_subscriptions[0], url: "https://leak.invalid" },
        ],
      }),
      false,
    );

    const hbRes1 = await app.heartbeat(deviceHeaders, hbV3);
    assert.equal(hbRes1.status, 200);
    assert.equal((hbRes1.body as { poll_interval_seconds: number }).poll_interval_seconds, 60);

    // Adopt local subscriptions into encrypted v2 vault and auto-grant
    const adoptRes = await app.adoptSubscriptions(deviceHeaders, {
      subscriptions: [
        {
          id: "DoggoGmail",
          name: "狗狗加速.com",
          alias: "Gmail账户",
          url: "https://provider.example.invalid/doggo?tok=secret",
          info_url: "https://provider.example.invalid/info",
          user_agent: "mihomo",
          quota_reset_day: 15,
        },
      ],
    });
    assert.equal(adoptRes.status, 200);
    const adoptedBody = adoptRes.body as {
      ok: boolean;
      adopted_ids: string[];
      grants: string[];
      revision: number;
    };
    assert.deepEqual(adoptedBody.adopted_ids, ["doggogmail"]);
    assert.deepEqual(adoptedBody.grants, ["doggogmail"]);
    assert.equal(adoptedBody.revision, 1);

    const listRes = (await app.listSubscriptions(auth)).body as {
      subscriptions: {
        id: string;
        alias?: string;
        has_info_url?: boolean;
        quota_reset_day?: number;
      }[];
    };
    const adoptedMeta = listRes.subscriptions.find((s) => s.id === "doggogmail");
    assert.equal(adoptedMeta?.alias, "Gmail账户");
    assert.equal(adoptedMeta?.has_info_url, true);
    assert.equal(adoptedMeta?.quota_reset_day, 15);
    assert.equal(JSON.stringify(listRes).includes("https://"), false);

    await app.createSite(auth, { id: "lab", name: "Lab" });
    const labToken = (await app.rotateToken(auth, "lab")).body.device_token as string;
    const labDeviceHeaders = new Headers({ authorization: `Bearer ${labToken}` });
    const readopt = await app.adoptSubscriptions(labDeviceHeaders, {
      subscriptions: [{
        id: "DoggoGmail",
        name: "狗狗加速.com",
        url: "https://provider.example.invalid/doggo?tok=secret",
        user_agent: "mihomo",
      }],
    });
    assert.equal(readopt.status, 200);
    const preserved = (await app.listSubscriptions(auth)).body as {
      subscriptions: { id: string; alias?: string; quota_reset_day?: number; has_info_url?: boolean }[];
    };
    const preservedMeta = preserved.subscriptions.find((item) => item.id === "doggogmail");
    assert.equal(preservedMeta?.alias, "Gmail账户");
    assert.equal(preservedMeta?.quota_reset_day, 15);
    assert.equal(preservedMeta?.has_info_url, true);
    const labSubscriptions = (await app.subscriptions(labDeviceHeaders)).body as {
      subscriptions: { id: string; info_url?: string }[];
    };
    assert.equal(labSubscriptions.subscriptions.find((item) => item.id === "doggogmail")?.info_url,
      "https://provider.example.invalid/info");

    // Grant both legacy + adopted and read agent subscriptions cleanly
    const cfgRes = await app.updateSiteConfig(auth, "home", {
      grants: ["legacy_sub", "doggogmail"],
      provider_roles: { legacy_sub: "reserve", doggogmail: "primary" },
      routing_rules: [
        { kind: "domain_suffix", value: "example.com", target: "direct" },
      ],
      automation: { enabled: true, selection_interval_seconds: 600 },
      egress_selections: { overseas: { mode: "region", region_id: "singapore" } },
      operating_mode: { mode: "mihomo" },
    });
    assert.equal(cfgRes.status, 200);
    const queued = (cfgRes.body as { queued_commands: { id: string; kind: string }[] })
      .queued_commands;
    assert.deepEqual(
      queued.map((c) => c.kind),
      ["apply_policy", "select_exit", "set_mode"],
    );

    const agentSubs = (await app.subscriptions(deviceHeaders)).body as {
      revision: number;
      authoritative: boolean;
      subscriptions: { id: string; url: string; info_url?: string; role: string }[];
    };
    assert.equal(agentSubs.authoritative, true);
    assert.equal(agentSubs.subscriptions.length, 2);
    const adoptedPull = agentSubs.subscriptions.find((s) => s.id === "doggogmail");
    const legacyPull = agentSubs.subscriptions.find((s) => s.id === "legacy_sub");
    assert.equal(adoptedPull?.info_url, "https://provider.example.invalid/info");
    assert.equal(adoptedPull?.role, "primary");
    assert.equal(legacyPull?.url, "https://legacy.example.invalid/sub");
    assert.equal(legacyPull?.role, "reserve");

    // Heartbeat picks up 5s burst poll interval and pending_commands
    const hbRes2 = await app.heartbeat(deviceHeaders, {
      ...hbV3,
      applied_revision: agentSubs.revision,
    });
    assert.equal(hbRes2.status, 200);
    assert.equal((hbRes2.body as { poll_interval_seconds: number }).poll_interval_seconds, 5);
    assert.equal((hbRes2.body as { pending_commands: unknown[] }).pending_commands.length, 3);

    // Direct command-receipt clears pending command, and heartbeat command_receipts clears remaining via Firestore writeSite
    const ackRes = await app.commandReceipt(deviceHeaders, {
      id: queued[0].id,
      kind: "apply_policy",
      ok: true,
      finished_at: "2026-11-29T00:00:00Z",
    });
    assert.equal(ackRes.status, 200);
    assert.equal((ackRes.body as { pending_commands: unknown[] }).pending_commands.length, 2);

    const hbRes3 = await app.heartbeat(deviceHeaders, {
      ...hbV3,
      applied_revision: agentSubs.revision,
      command_receipts: [
        {
          id: queued[1].id,
          kind: "select_exit",
          ok: true,
          finished_at: "2026-11-29T00:00:02Z",
        },
        {
          id: queued[2].id,
          kind: "set_mode",
          ok: false,
          error: "mode_switch_cloud_unreachable_rolled_back",
          finished_at: "2026-11-29T00:00:05Z",
        },
      ],
    });
    assert.equal(hbRes3.status, 200);
    assert.equal((hbRes3.body as { pending_commands: unknown[] }).pending_commands.length, 0);

    // Confirm overview reflects cleared pending_commands and merged receipts in Firestore
    const overview = (await app.overview(auth)).body as {
      sites: {
        id: string;
        pending_commands: unknown[];
        command_receipts: { id: string; ok: boolean; error?: string }[];
      }[];
    };
    assert.equal(overview.sites[0].pending_commands.length, 0);
    assert.equal(overview.sites[0].command_receipts.length, 3);
    assert.equal(
      overview.sites[0].command_receipts.find((r) => r.id === queued[2].id)?.error,
      "mode_switch_cloud_unreachable_rolled_back",
    );
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("web UX formatters hide duplicate-free site slugs, translate paths/rules, and render flags", () => {
  const uniqueSites = [
    { id: "home", name: "Home" },
    { id: "lab", name: "Lab" },
  ];
  assert.equal(shouldShowSiteId(uniqueSites[0], uniqueSites), false);
  assert.equal(formatSiteOptionLabel(uniqueSites[0], uniqueSites), "Home");

  const dupSites = [
    { id: "home", name: "Home" },
    { id: "home-2", name: "home " },
  ];
  assert.equal(shouldShowSiteId(dupSites[0], dupSites), true);
  assert.equal(formatSiteOptionLabel(dupSites[0], dupSites), "Home · home");

  assert.equal(formatDataPath("preferred"), "主用自动路径");
  assert.equal(formatRouteState("normal"), "正常");
  assert.equal(formatRouteState("fallback_degraded"), "已回退");
  assert.equal(formatRouteState("pending"), "等待线路确认");
  assert.equal(formatRouteState("unknown_grace"), "资格待复测");
  assert.equal(formatQualification("passed"), "资格通过");
  assert.equal(formatQualification("denied"), "资格不符");
  assert.equal(formatQualification("unknown"), "资格待确认");
  assert.equal(formatQualification("not_required"), "无需探针");
  assert.equal(formatUserMode("automatic"), "自动选优");
  assert.equal(formatUserMode("manual_region"), "手动保持地区");
  assert.equal(formatDataPath("fallback", "流媒体出口"), "已回退至流媒体出口");
  assert.equal(formatDataPath("manual_region"), "手动指定地区");
  assert.equal(formatMode("netfleet"), "NetFleet 智能托管");
  assert.equal(formatMode("mihomo"), "原生 Mihomo");
  assert.equal(formatMode("openwrt"), "OpenWrt 直通");

  assert.equal(formatRegionName("VN 越南", "vietnam"), "🇻🇳 越南");
  assert.equal(formatRegionName("TH 泰国", "thailand"), "🇹🇭 泰国");
  assert.equal(formatRegionName("ID 印度尼西亚", "indonesia"), "🇮🇩 印度尼西亚");
  assert.equal(formatRegionName("PH 菲律宾", "philippines"), "🇵🇭 菲律宾");
  assert.equal(formatRegionName("UK 英国", "united_kingdom"), "🇬🇧 英国");
  assert.equal(formatRegionName("🇭🇰 香港", "hong_kong"), "🇭🇰 香港");
  assert.equal(formatRegionName("新加坡", "singapore"), "🇸🇬 新加坡");
  assert.equal(formatRegionName("台湾", "taiwan"), "🇨🇳 台湾");
  assert.equal(formatRegionName("TW 台湾", "taiwan"), "🇨🇳 台湾");
  assert.equal(formatRegionName("🇹🇼 台湾", "taiwan"), "🇨🇳 台湾");
  assert.equal(formatRegionName("🏝️ 台湾", "taiwan"), "🇨🇳 台湾");
  assert.equal(formatRegionName("", "taiwan"), "🇨🇳 taiwan");
  assert.equal(sanitizeNodeName("🇹🇼 Taiwan 03"), "🇨🇳 Taiwan 03");

  assert.equal(formatRuleKind("domain_suffix"), "域名后缀");
  assert.equal(formatRuleKind("ip_cidr"), "IP 网段");
  assert.equal(formatDurationSeconds(1800), "30 分钟");
  assert.equal(formatDurationSeconds(43200), "12 小时");
  assert.equal(formatDurationSeconds(86400), "1 天");
  assert.equal(formatUserAgent("clash.meta"), "Clash.Meta");
  assert.equal(formatUserAgent(undefined), "Clash.Meta");
  assert.equal(formatUserAgent("sing-box/1.10"), "sing-box/1.10");
});

test("device:enroll grant enrolls headless device and accepts Go sitesync heartbeat v3", async () => {
  const { privateKey, pem } = makeEd25519Keypair();
  const verifier = new OplCloudGrantVerifier({
    issuer: "https://cloud.medopl.com",
    audience: "opl-netfleet-cloud",
    service: "netfleet_cloud",
    publicKeyRaw: pem,
  });
  const provider = new OplCloudIdentityProvider({
    cloudOrigin: "https://cloud.medopl.com",
    verifier,
  });
  const app = new CloudApp(new MemoryStore(), provider);
  const nowSec = Math.floor(Date.now() / 1000);
  const claimsBase = {
    iss: "https://cloud.medopl.com",
    aud: "opl-netfleet-cloud",
    service: "netfleet_cloud",
    scope: "device:enroll",
    sub: "1042",
    email: "owner@example.invalid",
    role: "user",
    iat: nowSec,
    exp: nowSec + 120,
  };
  const grant1 = signGrant(privateKey, { ...claimsBase, jti: "jti-once-1" });

  const first = await app.enroll(
    new Headers({ authorization: `Bearer ${grant1}` }),
    { site_id: "lab", name: "Lab" },
  );
  assert.equal(first.status, 200);

  const token = (first.body as { device_token: string }).device_token;
  const goHeartbeatPayload = {
    site_id: "lab",
    applied_revision: 0,
    mode: "netfleet",
    route_units: [
      {
        id: "overseas",
        egress_id: "overseas",
        name: "海外加速",
        service_ids: ["google-general"],
        state: "normal",
        data_path: "preferred",
        selected_leaf: "JP-01",
        provider_id: "mojie",
        region_id: "jp",
        role: "primary",
        qualification: { state: "passed", probe_ids: ["p1"] },
      },
    ],
    services: [
      {
        id: "google-general",
        display_name: "Google",
        business_group: "overseas",
        egress_id: "overseas",
        route_unit_id: "overseas",
        state: "normal",
        data_path: "preferred",
        selected_leaf: "JP-01",
        provider_id: "mojie",
        region_id: "jp",
        role: "primary",
        node_id: "node-28e88be0b08e",
        node_name: "JP-01",
        provider_name: "魔戒",
        region_name: "🇯🇵 日本",
        rtt_ms: 42,
        alive: true,
      },
    ],
    egresses: [
      {
        id: "overseas",
        display_name: "海外加速",
        display_order: 10,
        mode: "automatic",
        enabled: true,
        route_unit_ids: ["overseas"],
        state: "normal",
        data_path: "preferred",
        selected_leaf: "JP-01",
        provider_id: "mojie",
        region_id: "jp",
        role: "primary",
        user_mode: "automatic",
        selectable_regions: ["jp", "sg"],
        node_id: "node-28e88be0b08e",
        node_name: "JP-01",
        provider_name: "魔戒",
        region_name: "🇯🇵 日本",
        rtt_ms: 42,
        alive: true,
      },
    ],
    business_groups: [
      {
        id: "overseas",
        display_name: "常规外网",
        display_order: 10,
        service_ids: ["google-general"],
      },
    ],
    selection: { automatic_egress_ids: ["overseas"] },
    traffic: { upload_bytes: 1024, download_bytes: 4096 },
    quotas: [
      {
        provider: "mojie",
        provider_name: "魔戒",
        remaining_bytes: 5000,
        total_bytes: 10000,
      },
    ],
    recovery: false,
    available_regions: [{ id: "jp", name: "🇯🇵 日本", available_count: 3 }],
    local_subscriptions: [
      {
        id: "mojie",
        name: "Mojie",
        display_name: "Mojie",
        has_url: true,
        node_count: 12,
      },
    ],
    policy_summary: {
      revision: "a".repeat(64),
      providers: [
        {
          id: "mojie",
          section: "mojie",
          display_name: "魔戒",
          enabled: true,
          role: "primary",
          billing: "subscription",
        },
      ],
      egresses: [
        {
          id: "overseas",
          display_name: "海外加速",
          enabled: true,
          mode: "automatic",
          region_ids: ["jp", "sg"],
        },
      ],
      services: [
        {
          id: "google-general",
          display_name: "Google",
          business_group: "overseas",
          egress_id: "overseas",
          route_unit_id: "overseas",
        },
      ],
      business_groups: [
        {
          id: "overseas",
          display_name: "常规外网",
          display_order: 10,
          service_ids: ["google-general"],
        },
      ],
      routing_rules: [
        { kind: "domain_suffix", value: "example.com", target: "direct" },
      ],
      automation: {
        enabled: true,
        selection_interval_seconds: 1800,
        subscription_refresh_enabled: true,
        subscription_refresh_interval_seconds: 43200,
      },
    },
    command_receipts: [
      {
        id: "cmd-sel111",
        kind: "select_exit",
        ok: true,
        detail: { egress_id: "overseas", mode: "region" },
        finished_at: "2026-12-02T00:00:00Z",
      },
    ],
    managed_subscriptions_mode: "cloud",
  };
  const hb = await app.heartbeat(
    new Headers({ authorization: `Bearer ${token}` }),
    goHeartbeatPayload,
  );
  assert.equal(hb.status, 200);
});

test("Universal Service Cards: fleet policy custom_services, temporary TTL telemetry, and service_card_set actions", async () => {
  const { validHeartbeat, validFleetPolicyInput, validServiceCardActionPayload } = await import("../src/heartbeat.js");
  const { resolveSiteServiceCards, formatRemainingTTL, importFleetPolicyFromSite } = await import("../src/web/api.js");

  assert.equal(formatRemainingTTL(3660), "剩余 1 小时 1 分");
  assert.equal(formatRemainingTTL(30), "即将恢复");

  assert.equal(
    validServiceCardActionPayload({
      id: "xbox",
      activation: "temporary",
      target_mode: "region",
      region: "japan",
      ttl_seconds: 7200,
      reconnect: true,
    }),
    true,
  );
  // Guardrails cannot be mutated via service_card_set
  assert.equal(
    validServiceCardActionPayload({
      id: "tailscale-direct",
      activation: "temporary",
      ttl_seconds: 3600,
    }),
    false,
  );

  const policyWithCards = {
    ...fleetPolicyInput,
    egresses: {
      ...fleetPolicyInput.egresses,
      "corp-gitlab": {
        display_name: "公司 GitLab",
        display_order: 78,
        enabled: true,
        mode: "automatic" as const,
      },
    },
    service_overrides: {
      xbox: {
        base_trunk: "overseas" as const,
        extra_rules: [{ kind: "domain_suffix" as const, value: "xboxservices.com" }],
      },
      "corp-gitlab": {
        egress: "corp-gitlab",
      },
    },
    custom_services: [
      {
        id: "corp-gitlab",
        display_name: "公司 GitLab",
        base_trunk: "direct" as const,
        rules: [
          { kind: "domain_suffix" as const, value: "gitlab.corp.example" },
          { kind: "ip_cidr" as const, value: "198.51.100.0/24" },
        ],
      },
    ],
  };
  assert.equal(validFleetPolicyInput(policyWithCards), true);

  const store = new SqliteStore(":memory:");
  const app = new CloudApp(store, admin);
  const auth = new Headers({ authorization: "Bearer approved" });
  try {
    assert.equal((await app.createSite(auth, { id: "home", name: "Home" })).status, 201);
    const token = (await app.rotateToken(auth, "home")).body.device_token as string;
    const device = new Headers({ authorization: `Bearer ${token}` });

    const saved = await app.updatePolicy(auth, policyWithCards);
    assert.equal(saved.status, 200);
    const savedPolicy = (saved.body as { policy: FleetPolicy }).policy;
    assert.equal(savedPolicy.custom_services?.length, 1);
    assert.equal(savedPolicy.custom_services?.[0].id, "corp-gitlab");
    assert.equal(savedPolicy.service_overrides?.xbox.base_trunk, "overseas");

    // Dispatch two service_card_set commands for same card id -> deduplicated to latest
    const act1 = await app.dispatchSiteAction(auth, "home", {
      kind: "service_card_set",
      payload: { id: "xbox", activation: "temporary", target_mode: "auto", ttl_seconds: 1800, reconnect: true },
    });
    assert.equal(act1.status, 200);
    const act2 = await app.dispatchSiteAction(auth, "home", {
      kind: "service_card_set",
      payload: { id: "xbox", activation: "temporary", target_mode: "region", region: "japan", ttl_seconds: 7200, reconnect: true },
    });
    assert.equal(act2.status, 200);
    const cmdId = (act2.body as { command: { id: string } }).command.id;

    const expUnix = Math.floor(Date.now() / 1000) + 7100;
    const hbPayload = {
      ...heartbeat,
      site_id: "home",
      mode: "netfleet",
      applied_policy_revision: savedPolicy.revision,
      egresses: [
        { id: "overseas", display_name: "海外加速", enabled: true, state: "normal", data_path: "preferred" },
        { id: "xbox", display_name: "Xbox", enabled: true, temporary: true, expires_at: expUnix, state: "normal", data_path: "preferred", region_id: "japan", region_name: "🇯🇵 日本" },
      ],
      service_cards: [
        {
          id: "xbox",
          display_name: "Xbox",
          is_custom: false,
          preset_trunk: "direct" as const,
          base_trunk: "direct" as const,
          trunk_customized: false,
          activation: "temporary" as const,
          temporary: true,
          expires_at: expUnix,
          remaining_seconds: 7100,
          egress_id: "xbox",
          card_egress_id: "xbox",
          target_mode: "region" as const,
          manual_region_id: "japan",
          selectable_regions: ["japan", "singapore"],
          state: "normal",
          data_path: "preferred",
          selected_egress_id: "xbox",
          region_id: "japan",
          region_name: "🇯🇵 日本",
          rtt_ms: 48,
        },
      ],
      policy_summary: {
        revision: "b".repeat(64),
        providers: [],
        egresses: [
          { id: "overseas", display_name: "海外加速", enabled: true, mode: "automatic" as const, region_ids: [] },
          { id: "xbox", display_name: "Xbox", enabled: true, mode: "manual" as const, region_ids: ["japan"] },
        ],
        services: [],
        business_groups: [],
        service_overrides: {
          xbox: { egress: "xbox", temporary: true, expires_at: expUnix },
          steam: { base_trunk: "overseas" as const },
        },
        custom_services: policyWithCards.custom_services,
        routing_rules: [],
        automation: fleetPolicyInput.automation,
      },
    };
    assert.equal(validHeartbeat(hbPayload), true);
    const hbRes = await app.heartbeat(device, hbPayload);
    assert.equal(hbRes.status, 200);
    const pending = (hbRes.body as { pending_commands: { id: string; kind: string }[] }).pending_commands;
    assert.equal(pending.length, 1);
    assert.equal(pending[0].id, cmdId);

    // Acknowledge service_card_set receipt
    const ack = await app.commandReceipt(device, {
      id: cmdId,
      kind: "service_card_set",
      ok: true,
      detail: { service_id: "xbox", activation: "temporary" },
      finished_at: new Date().toISOString(),
    });
    assert.equal(ack.status, 200);

    const overview = (await app.overview(auth)).body as { sites: Parameters<typeof importFleetPolicyFromSite>[0][] };
    const homeSite = overview.sites[0];
    const resolvedCards = resolveSiteServiceCards(homeSite.snapshot?.latest);
    assert.equal(resolvedCards.length, 1);
    assert.equal(resolvedCards[0].activation, "temporary");

    // Importing Fleet Policy from site skips transient temporary overrides while keeping permanent base_trunk & custom_services
    const imported = importFleetPolicyFromSite(homeSite);
    assert.equal(imported.service_overrides?.xbox, undefined);
    assert.equal(imported.service_overrides?.steam?.base_trunk, "overseas");
    assert.equal(imported.custom_services?.[0]?.id, "corp-gitlab");
  } finally {
    store.close();
  }
});

test("signed rule-bundle distribution, ruleset mirror SHA-256 verification, rule_bundle_pin, and 3-state direct escape policy", async () => {
  const { RuleBundleRegistry } = await import("../src/rule-bundle.js");
  const registry = new RuleBundleRegistry("", "", false);
  const mrsBytes = Buffer.from("MRS_TEST_BINARY_PAYLOAD");
  const mrsSha = sha256(mrsBytes);

  const makeBundleJson = (ver: string) =>
    JSON.stringify({
      schema: "opl-netfleet-rule-bundle.v1",
      bundle_version: ver,
      published_at: "2026-12-04T00:00:00Z",
      min_netfleet_version: "0.9.60",
      artifacts: {
        base_policy_source: { rel_path: "policy-sources/base-v2.json", sha256: "a".repeat(64) },
        rulesets_lock: { rel_path: "rulesets.lock.json", sha256: "b".repeat(64) },
        probes: { rel_path: "probes.v1.json", sha256: "c".repeat(64) },
        direct_cdn: { rel_path: "direct-cdn.v1.json", sha256: "d".repeat(64) },
      },
      payloads: {
        base_policy_source: { bundle_version: 2, id: "base-v2" },
        rulesets_lock: {
          schema: "opl-netfleet-ruleset-lock.v1",
          rulesets: [{ id: "game-platforms-download", url: "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/4d065eb9/geo/geosite/category-game-platforms-download.mrs", size_bytes: mrsBytes.length, sha256: mrsSha }],
        },
        probes: { schema: "opl-netfleet-probes.v1", probes: [] },
        direct_cdn: { schema: "opl-netfleet-direct-cdn.v1", vip_ipv4: "198.19.254.254", http_redirects: [], ip_pools: [] },
      },
    });

  registry.registerBundle(makeBundleJson("2026.12.04.1"), "untrusted comment: sig1\nRWRzaWcx\n");
  registry.registerBundle(makeBundleJson("2026.12.05.1"), "untrusted comment: sig2\nRWRzaWcy\n");
  registry.registerRuleset("game-platforms-download", mrsBytes);

  const store = new SqliteStore(":memory:");
  const httpApp = new CloudApp(store, {
    authenticate: async (tok) => (tok === "owner-43" ? identity : null),
  }, registry);
  const server = createCloudServer(httpApp);
  try {
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    const address = server.address();
    assert.ok(address && typeof address !== "string");
    const origin = `http://127.0.0.1:${address.port}`;
    const req = (route: string, opts: { method?: string; token?: string; body?: unknown } = {}) =>
      fetch(origin + route, {
        method: opts.method ?? "GET",
        headers: {
          ...(opts.token ? { authorization: `Bearer ${opts.token}` } : {}),
          ...(opts.body !== undefined ? { "content-type": "application/json" } : {}),
        },
        ...(opts.body !== undefined ? { body: JSON.stringify(opts.body) } : {}),
      });

    assert.equal((await req("/api/v1/sites", { method: "POST", token: "owner-43", body: { id: "home", name: "Home" } })).status, 201);
    const devToken = ((await (await req("/api/v1/sites/home/token", { method: "POST", token: "owner-43" })).json()) as { device_token: string }).device_token;

    // 1. Heartbeat advertises latest desired_rule_bundle_version=2026.12.05.1 and 5s burst when router is on 2026.12.04.1.
    const hb1 = await req("/api/v1/agent/heartbeat", {
      method: "POST",
      token: devToken,
      body: {
        ...heartbeat,
        site_id: "home",
        applied_rule_bundle_version: "2026.12.04.1",
        rule_bundle_source: "bundled_seed",
        direct_cdn_degraded_pools: ["xbox-cn-cdn"],
      },
    });
    assert.equal(hb1.status, 200);
    const hb1Body = (await hb1.json()) as { desired_rule_bundle_version: string; poll_interval_seconds: number };
    assert.equal(hb1Body.desired_rule_bundle_version, "2026.12.05.1");
    assert.equal(hb1Body.poll_interval_seconds, 5);

    // 2. Agent pulls signed rule bundle & locked .mrs ruleset mirror; wrong sha256 is rejected 404.
    const bundleResp = await req("/api/v1/agent/rule-bundle", { token: devToken });
    assert.equal(bundleResp.status, 200);
    assert.equal(((await bundleResp.json()) as { bundle_version: string }).bundle_version, "2026.12.05.1");

    const mrsOk = await req(`/api/v1/agent/rulesets/game-platforms-download.mrs?sha256=${mrsSha}`, { token: devToken });
    assert.equal(mrsOk.status, 200);
    assert.deepEqual(Buffer.from(await mrsOk.arrayBuffer()), mrsBytes);

    const mrsBad = await req(`/api/v1/agent/rulesets/game-platforms-download.mrs?sha256=${"0".repeat(64)}`, { token: devToken });
    assert.equal(mrsBad.status, 404);

    // 3. Fleet policy pins rule_bundle_pin=2026.12.04.1 + direct_cdn_opt=false + 3-state direct_mode="plain".
    const saved = await req("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: {
        ...fleetPolicyInput,
        safety: {
          block_proxy_quic: true,
          tailscale_bypass: true,
          direct_cdn_opt: false,
          rule_bundle_pin: "2026.12.04.1",
        },
        service_overrides: {
          xbox: { target: "direct", direct_mode: "plain" },
          steam: { egress: "overseas" },
        },
      },
    });
    assert.equal(saved.status, 200);

    const hbPinned = await req("/api/v1/agent/heartbeat", {
      method: "POST",
      token: devToken,
      body: { ...heartbeat, site_id: "home", applied_policy_revision: 1, applied_rule_bundle_version: "2026.12.05.1" },
    });
    assert.equal(hbPinned.status, 200);
    assert.equal(((await hbPinned.json()) as { desired_rule_bundle_version: string }).desired_rule_bundle_version, "2026.12.04.1");

    const pinnedBundle = await req("/api/v1/agent/rule-bundle", { token: devToken });
    assert.equal(pinnedBundle.status, 200);
    assert.equal(((await pinnedBundle.json()) as { bundle_version: string }).bundle_version, "2026.12.04.1");
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
  }
});

test("Software Update Telemetry & Remote Commands: heartbeat validation, enqueueing, and receipt ack", async () => {
  const { validHeartbeat } = await import("../src/heartbeat.js");
  const { hasSoftwareUpdate } = await import("../src/web/api.js");
  assert.equal(hasSoftwareUpdate("0.9.73", "0.9.74"), true);
  assert.equal(hasSoftwareUpdate("0.9.74", "0.9.74"), false);
  assert.equal(
    validHeartbeat({
      ...heartbeat,
      software_version: "0.9.73",
      available_software_version: "0.9.74",
      upgrade_state: "succeeded",
    }),
    true,
  );
  assert.equal(
    validHeartbeat({ ...heartbeat, upgrade_state: "bogus" }),
    false,
  );

  const store = new SqliteStore(":memory:");
  const httpApp = new CloudApp(store, {
    authenticate: async (tok) =>
      tok === "owner-44" || tok === "owner-45"
        ? { ...identity, subject: tok }
        : null,
  });
  const server = createCloudServer(httpApp);
  try {
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    const address = server.address();
    assert.ok(address && typeof address !== "string");
    const origin = `http://127.0.0.1:${address.port}`;
    const req = (route: string, opts: { method?: string; token?: string; body?: unknown } = {}) =>
      fetch(origin + route, {
        method: opts.method ?? "GET",
        headers: {
          ...(opts.token ? { authorization: `Bearer ${opts.token}` } : {}),
          ...(opts.body !== undefined ? { "content-type": "application/json" } : {}),
        },
        ...(opts.body !== undefined ? { body: JSON.stringify(opts.body) } : {}),
      });

    assert.equal((await req("/api/v1/sites", { method: "POST", token: "owner-44", body: { id: "router1", name: "Router 1" } })).status, 201);
    const devToken = ((await (await req("/api/v1/sites/router1/token", { method: "POST", token: "owner-44" })).json()) as { device_token: string }).device_token;

    // Enqueue check_software_update & apply_software_update, verify invalid payload rejected.
    assert.equal(
      (await req("/api/v1/sites/router1/actions", { method: "POST", token: "owner-44", body: { kind: "check_software_update" } })).status,
      200,
    );
    assert.equal(
      (await req("/api/v1/sites/router1/actions", { method: "POST", token: "owner-44", body: { kind: "apply_software_update", payload: { component: "invalid-pkg" } } })).status,
      400,
    );
    const upgRes = await req("/api/v1/sites/router1/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "apply_software_update", payload: { component: "netfleet", version: "0.9.74" } },
    });
    assert.equal(upgRes.status, 200);
    const upgCmd = ((await upgRes.json()) as { command: { id: string; kind: string; payload?: Record<string, unknown> } }).command;
    assert.equal(upgCmd.kind, "apply_software_update");
    assert.equal(upgCmd.payload?.version, "0.9.74");

    const hbResp = await req("/api/v1/agent/heartbeat", {
      method: "POST",
      token: devToken,
      body: { ...heartbeat, site_id: "router1", software_version: "0.9.73", available_software_version: "0.9.74", upgrade_state: "idle" },
    });
    assert.equal(hbResp.status, 200);
    const hbJson = (await hbResp.json()) as { pending_commands: Array<{ id: string; kind: string }> };
    assert.equal(hbJson.pending_commands.length, 2);

    for (const cmd of hbJson.pending_commands) {
      const recResp = await req("/api/v1/agent/command-receipt", {
        method: "POST",
        token: devToken,
        body: { id: cmd.id, kind: cmd.kind, ok: true, finished_at: new Date().toISOString() },
      });
      assert.equal(recResp.status, 200);
    }

    // Fleet batch software update dispatch across online/outdated/running/offline/cross-tenant sites.
    assert.equal((await req("/api/v1/sites", { method: "POST", token: "owner-44", body: { id: "router2", name: "Router 2" } })).status, 201);
    const devToken2 = ((await (await req("/api/v1/sites/router2/token", { method: "POST", token: "owner-44" })).json()) as { device_token: string }).device_token;
    assert.equal(
      (await req("/api/v1/agent/heartbeat", {
        method: "POST",
        token: devToken2,
        body: { ...heartbeat, site_id: "router2", software_version: "0.9.75", available_software_version: "0.9.75", upgrade_state: "idle" },
      })).status,
      200,
    );
    assert.equal((await req("/api/v1/sites", { method: "POST", token: "owner-44", body: { id: "router3", name: "Router 3 (Offline)" } })).status, 201);

    // Other tenant site must remain isolated (404 when targeted, omitted when querying all).
    assert.equal((await req("/api/v1/sites", { method: "POST", token: "owner-45", body: { id: "other-router", name: "Other" } })).status, 201);

    const fleetBad = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "run_selection" },
    });
    assert.equal(fleetBad.status, 400);

    const fleetCrossTenant = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "check_software_update", site_ids: ["router1", "other-router"] },
    });
    assert.equal(fleetCrossTenant.status, 404);

    // Fleet check_software_update defaults include_offline=true: queues router1, router2, router3; skips duplicate check.
    const fleetCheck = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "check_software_update" },
    });
    assert.equal(fleetCheck.status, 200);
    const fleetCheckJson = (await fleetCheck.json()) as {
      ok: boolean;
      dispatched_count: number;
      skipped_count: number;
      dispatched: Array<{ site_id: string }>;
    };
    assert.equal(fleetCheckJson.ok, true);
    assert.equal(fleetCheckJson.dispatched_count, 3);
    assert.deepEqual(
      fleetCheckJson.dispatched.map((d) => d.site_id).sort(),
      ["router1", "router2", "router3"],
    );

    const fleetCheckDup = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "check_software_update", site_ids: ["router1"] },
    });
    assert.equal(fleetCheckDup.status, 200);
    const fleetCheckDupJson = (await fleetCheckDup.json()) as {
      dispatched_count: number;
      skipped: Array<{ site_id: string; reason: string }>;
    };
    assert.equal(fleetCheckDupJson.dispatched_count, 0);
    assert.deepEqual(fleetCheckDupJson.skipped, [{ site_id: "router1", name: "Router 1", reason: "already_pending" }]);

    // Fleet apply_software_update with only_outdated=true & include_offline=false:
    // dispatches router1 (0.9.73 -> 0.9.74), skips router2 (up_to_date), skips router3 (offline).
    const fleetUpgrade = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: {
        kind: "apply_software_update",
        payload: { component: "netfleet" },
        only_outdated: true,
      },
    });
    assert.equal(fleetUpgrade.status, 200);
    const fleetUpgradeJson = (await fleetUpgrade.json()) as {
      dispatched_count: number;
      skipped_count: number;
      dispatched: Array<{ site_id: string }>;
      skipped: Array<{ site_id: string; reason: string }>;
    };
    assert.equal(fleetUpgradeJson.dispatched_count, 1);
    assert.equal(fleetUpgradeJson.dispatched[0].site_id, "router1");
    assert.equal(fleetUpgradeJson.skipped_count, 2);
    assert.deepEqual(
      fleetUpgradeJson.skipped.map((s) => `${s.site_id}:${s.reason}`).sort(),
      ["router2:up_to_date", "router3:offline"],
    );

    // Repeating upgrade while pending/running skips router1 with already_running.
    const fleetUpgradeDup = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "apply_software_update", site_ids: ["router1"] },
    });
    assert.equal(fleetUpgradeDup.status, 200);
    const fleetUpgradeDupJson = (await fleetUpgradeDup.json()) as {
      dispatched_count: number;
      skipped: Array<{ site_id: string; reason: string }>;
    };
    assert.equal(fleetUpgradeDupJson.dispatched_count, 0);
    assert.equal(fleetUpgradeDupJson.skipped[0].reason, "already_running");
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
  }
});

test("readKey caches unchanged key files and invalidates when overwritten", () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-key-cache-"));
  try {
    const keyPath = path.join(dir, "master.key");
    const first = Buffer.alloc(32, 0x11);
    writeFileSync(keyPath, first);
    const cachedA = readKey(keyPath);
    const cachedB = readKey(keyPath);
    assert.equal(cachedA, cachedB);
    assert.deepEqual(cachedA, first);

    const second = Buffer.alloc(32, 0x22);
    writeFileSync(keyPath, second);
    const future = new Date(Date.now() + 5_000);
    utimesSync(keyPath, future, future);
    const updated = readKey(keyPath);
    assert.notEqual(updated, cachedA);
    assert.deepEqual(updated, second);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("RuleBundleRegistry caches disk bundles, discovers new drops, and caps .ruleset-cache", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-bundle-cache-"));
  try {
    const bundleDir = path.join(dir, "bundles");
    const cacheDir = path.join(dir, "cache");
    const v1Dir = path.join(bundleDir, "2026.12.01.1");
    mkdirSync(v1Dir, { recursive: true });
    writeFileSync(
      path.join(v1Dir, "rule-bundle.v1.json"),
      JSON.stringify({ schema: "opl-netfleet-rule-bundle.v1", bundle_version: "2026.12.01.1" }),
    );
    writeFileSync(path.join(v1Dir, "rule-bundle.v1.json.sig"), "sig1");

    const reg = new RuleBundleRegistry(bundleDir, cacheDir, false);
    assert.equal(reg.latestVersion(), "2026.12.01.1");
    assert.equal(reg.latestVersion(), "2026.12.01.1");

    const v2Dir = path.join(bundleDir, "2026.12.02.1");
    mkdirSync(v2Dir, { recursive: true });
    writeFileSync(
      path.join(v2Dir, "rule-bundle.v1.json"),
      JSON.stringify({ schema: "opl-netfleet-rule-bundle.v1", bundle_version: "2026.12.02.1" }),
    );
    writeFileSync(path.join(v2Dir, "rule-bundle.v1.json.sig"), "sig2");
    assert.equal(reg.latestVersion(), "2026.12.02.1");

    mkdirSync(cacheDir, { recursive: true });
    for (let i = 0; i < 66; i += 1) {
      const p = path.join(cacheDir, `${i.toString(16).padStart(64, "0")}.mrs`);
      writeFileSync(p, Buffer.from([i]));
      const ts = new Date(1_700_000_000_000 + i * 1000);
      utimesSync(p, ts, ts);
    }
    (reg as unknown as { pruneRulesetCache(root: string, max?: number): void }).pruneRulesetCache(cacheDir, 64);
    assert.equal(readdirSync(cacheDir).filter((f) => f.endsWith(".mrs")).length, 64);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("SqliteStore deviceContext and selective change keep device auth scoped", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-sqlite-"));
  const store = new SqliteStore(path.join(dir, "state.sqlite"));
  try {
    await store.change("owner-ctx", (catalog) => {
      catalog.sites["s1"] = {
        id: "s1",
        name: "Site 1",
        owner: "owner-ctx",
        grants: ["sub1"],
        revision: 1,
        token_hash: "tok-hash-1",
        created_at: "2026-12-07T00:00:00Z",
      };
      catalog.subscriptions["sub1"] = {
        id: "sub1",
        name: "Sub 1",
        user_agent: "clash",
        has_info_url: false,
        fingerprint: "fp1",
        envelope: "env1",
        owner: "owner-ctx",
      };
      return { result: true, write: true };
    });
    const ctx = await store.deviceContext("owner-ctx", "s1");
    assert.equal(ctx.site?.id, "s1");
    assert.equal(ctx.fleet_policy, undefined);
    const unchanged = await store.change("owner-ctx", () => ({ result: "noop", write: true }));
    assert.equal(unchanged, "noop");
    const cat = await store.catalog("owner-ctx");
    assert.equal(cat.subscriptions["sub1"]?.name, "Sub 1");
  } finally {
    store.close();
    rmSync(dir, { recursive: true, force: true });
  }
});
