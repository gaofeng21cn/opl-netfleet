import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import { OplCloudGrantVerifier, type GrantScope } from "../src/grant.js";
import { OplCloudIdentityProvider } from "../src/identity.js";
import { MemoryStore, fleetPolicyInput, makeEd25519Keypair, signGrant } from "./helpers.js";

test("enroll auto-grants seat-eligible subscriptions, assigns buyout->reserve, honors auto_grant:false, accepts human Bearer/OIDC auth, and exposes trusted_ssids in agentPolicy", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "netfleet-auto-delivery-"));
  const masterPath = path.join(dir, "master.key");
  const sessionPath = path.join(dir, "session.key");
  writeFileSync(masterPath, Buffer.alloc(32, 7));
  writeFileSync(sessionPath, Buffer.alloc(32, 8));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = masterPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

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
    request: (async (input: RequestInfo | URL, init?: RequestInit) => {
      const authHdr = new Headers(init?.headers).get("authorization");
      const nowSec = Math.floor(Date.now() / 1000);
      if (String(input).endsWith("/api/v2/client/service-grant") && authHdr === "Bearer opl-human-oauth-token") {
        const consoleGrant = signGrant(privateKey, {
          iss: "https://cloud.medopl.com",
          sub: "5001",
          email: "alice@example.invalid",
          aud: "opl-netfleet-cloud",
          service: "netfleet_cloud",
          scope: "console:login",
          role: "user",
          iat: nowSec,
          exp: nowSec + 120,
          jti: "jti-human-exchange",
        });
        return new Response(JSON.stringify({ enabled: true, grant_token: consoleGrant }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "unauthorized" }), { status: 401 });
    }) as typeof fetch,
  });

  const store = new MemoryStore();
  const app = new CloudApp(store, provider);
  const nowSec = Math.floor(Date.now() / 1000);
  const grant = (scope: GrantScope, jti: string) =>
    signGrant(privateKey, {
      iss: "https://cloud.medopl.com",
      sub: "5001",
      email: "alice@example.invalid",
      aud: "opl-netfleet-cloud",
      service: "netfleet_cloud",
      scope,
      role: "user",
      iat: nowSec,
      exp: nowSec + 120,
      jti,
    });

  try {
    const adminAuth = new Headers({ authorization: `Bearer ${grant("console:login", "jti-admin")}` });

    assert.equal(
      (
        await app.createSubscription(adminAuth, {
          id: "sub-limited",
          name: "Limited VIP",
          url: "https://vip.example.invalid/sub",
          max_concurrent_ips: 1,
          billing: "subscription",
        })
      ).status,
      201,
    );
    assert.equal(
      (
        await app.createSubscription(adminAuth, {
          id: "sub-buyout",
          name: "Backup Pack",
          url: "https://backup.example.invalid/sub",
          billing: "buyout",
        })
      ).status,
      201,
    );

    // Pre-occupy sub-limited's single IP seat with a router site.
    assert.equal(
      (await app.createSite(adminAuth, { id: "router-main", name: "Main Router" })).status,
      201,
    );
    assert.equal(
      (
        await app.grants(adminAuth, "router-main", {
          subscription_ids: ["sub-limited"],
        })
      ).status,
      200,
    );

    // Seed mobile bundle with trusted bypass SSIDs + fleet policy.
    assert.equal(
      (
        await app.createMobileBundle(adminAuth, {
          id: "iphone-pro",
          name: "Alice iPhone",
          reserved_ips: 1,
          grants: ["sub-buyout"],
          bypass_ssids: ["Office-5G", "Home-WiFi", "Office-5G"],
        })
      ).status,
      201,
    );
    assert.equal((await app.updatePolicy(adminAuth, fleetPolicyInput)).status, 200);

    // 1) Enroll via device:enroll grant -> auto-grants sub-buyout (reserve), skips full sub-limited.
    const enrollRes = await app.enroll(
      new Headers({ authorization: `Bearer ${grant("device:enroll", "jti-ios-1")}` }),
      {
        name: "Alice Mac",
        device_id: "mac-dev-0001",
        device_class: "desktop",
      },
    );
    assert.equal(enrollRes.status, 200);
    const enrollBody = enrollRes.body as {
      ok: boolean;
      site_id: string;
      revision: number;
      device_token: string;
      auto_granted_ids?: string[];
      skipped_full_ids?: string[];
    };
    assert.equal(enrollBody.ok, true);
    assert.equal(enrollBody.revision, 1);
    assert.deepEqual(enrollBody.auto_granted_ids, ["sub-buyout"]);
    assert.deepEqual(enrollBody.skipped_full_ids, ["sub-limited"]);

    const macAuth = new Headers({ authorization: `Bearer ${enrollBody.device_token}` });
    const subsRes = await app.subscriptions(macAuth);
    assert.equal(subsRes.status, 200);
    const subsBody = subsRes.body as {
      revision: number;
      authoritative: boolean;
      subscriptions: Array<{ id: string; role: string }>;
    };
    assert.equal(subsBody.authoritative, true);
    assert.equal(subsBody.revision, 1);
    assert.deepEqual(
      subsBody.subscriptions.map((s) => `${s.id}:${s.role}`),
      ["sub-buyout:reserve"],
    );

    const policyRes = await app.agentPolicy(macAuth);
    assert.equal(policyRes.status, 200);
    const policyBody = policyRes.body as {
      revision: number;
      policy: unknown;
      trusted_ssids?: string[];
    };
    assert.equal(policyBody.revision, 1);
    assert.deepEqual(policyBody.trusted_ssids, ["Home-WiFi", "Office-5G"]);

    // 2) auto_grant: false keeps empty grants and revision 0.
    const optOutRes = await app.enroll(
      new Headers({ authorization: `Bearer ${grant("device:enroll", "jti-optout")}` }),
      {
        name: "Empty Router",
        device_id: "router-empty-01",
        device_class: "router",
        auto_grant: false,
      },
    );
    assert.equal(optOutRes.status, 200);
    const optOutBody = optOutRes.body as typeof enrollBody;
    assert.equal(optOutBody.revision, 0);
    assert.equal(optOutBody.auto_granted_ids, undefined);

    // 3) Human Bearer OAuth/OPL Cloud token can also enroll mobile device directly.
    const humanEnroll = await app.enroll(
      new Headers({ authorization: "Bearer opl-human-oauth-token" }),
      {
        name: "Alice iPhone Duo",
        device_id: "ios-duo-0001",
        device_class: "mobile",
      },
    );
    assert.equal(humanEnroll.status, 200);
    const humanBody = humanEnroll.body as typeof enrollBody;
    assert.deepEqual(humanBody.auto_granted_ids, ["sub-buyout"]);
    assert.equal(humanBody.revision, 1);

    // 4) Wrong-scope console:login grant JWT MUST still be rejected on enroll!
    const badScopeEnroll = await app.enroll(
      new Headers({ authorization: `Bearer ${grant("console:login", "jti-wrong-scope")}` }),
      {
        name: "Wrong Scope",
        device_id: "bad-scope-0001",
      },
    );
    assert.equal(badScopeEnroll.status, 401);

    // 5) overview exposes persisted device_class for desktop, router, and mobile sites.
    const overviewRes = await app.overview(adminAuth);
    assert.equal(overviewRes.status, 200);
    const listedSites = (
      overviewRes.body as {
        sites: Array<{ id: string; device_class?: string }>;
      }
    ).sites;
    assert.equal(
      listedSites.find((s) => s.id === enrollBody.site_id)?.device_class,
      "desktop",
    );
    assert.equal(
      listedSites.find((s) => s.id === optOutBody.site_id)?.device_class,
      "router",
    );
    assert.equal(
      listedSites.find((s) => s.id === humanBody.site_id)?.device_class,
      "mobile",
    );
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(dir, { recursive: true, force: true });
  }
});
