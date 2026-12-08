import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { mkdtempSync, rmSync, utimesSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import { open, readKey, seal, sha256 } from "../src/crypto.js";
import { OplCloudGrantVerifier } from "../src/grant.js";
import {
  OplCloudIdentityProvider,
  OplGatewayIdentityProvider,
} from "../src/identity.js";
import { OIDC_TX_COOKIE_NAME, OplCloudOidcClient } from "../src/oidc.js";
import { RuleBundleRegistry } from "../src/rule-bundle.js";
import { MemoryStore, makeEd25519Keypair, signGrant } from "./helpers.js";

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
