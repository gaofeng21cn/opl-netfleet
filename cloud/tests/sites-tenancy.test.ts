import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import { OplCloudGrantVerifier, type GrantScope } from "../src/grant.js";
import { OplCloudIdentityProvider } from "../src/identity.js";
import { createCloudServer } from "../src/server.js";
import { SqliteStore } from "../src/store.js";
import {
  MemoryStore,
  admin,
  heartbeat,
  identity,
  makeEd25519Keypair,
  signGrant,
} from "./helpers.js";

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

    assert.equal(
      (
        await app.enroll(new Headers(), {
          email: "a@example.invalid",
          password: "secret",
        })
      ).status,
      401,
    );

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

    const overview101 = (await app.overview(auth101)).body as {
      sites: { name: string }[];
    };
    assert.deepEqual(
      overview101.sites.map((s) => s.name),
      ["Alice Home"],
    );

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

    assert.equal((await app.unenroll(newDeviceAuth)).status, 200);
    assert.equal((await app.subscriptions(newDeviceAuth)).status, 401);
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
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
    assert.equal(
      (
        await app.createSite(auth, {
          id: "mobile-idle",
          name: "Idle iPhone",
          device_class: "mobile",
        })
      ).status,
      201,
    );
    assert.equal(
      (
        await app.createSite(auth, {
          id: "mobile-bad",
          name: "Invalid Class",
          device_class: "smartwatch",
        })
      ).status,
      400,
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
      (
        watchdog.body as {
          sites: { owner_actor_id: string; site_id: string }[];
        }
      ).sites.map((site) => `${site.owner_actor_id}:${site.site_id}`),
      ["43:site-b"],
    );
    assert.equal(
      (
        await app.renameSite(auth, "mobile-idle", {
          device_class: "mobile",
        })
      ).status,
      200,
    );
    assert.equal(
      (
        await app.renameSite(auth, "mobile-idle", {
          device_class: "tablet",
        })
      ).status,
      400,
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
    const req = (
      route: string,
      opts: { method?: string; token?: string; body?: unknown } = {},
    ) =>
      fetch(origin + route, {
        method: opts.method ?? "GET",
        headers: {
          ...(opts.token ? { authorization: `Bearer ${opts.token}` } : {}),
          ...(opts.body !== undefined
            ? { "content-type": "application/json" }
            : {}),
        },
        ...(opts.body !== undefined ? { body: JSON.stringify(opts.body) } : {}),
      });

    assert.equal(
      (
        await req("/api/v1/sites", {
          method: "POST",
          token: "owner-44",
          body: { id: "router1", name: "Router 1" },
        })
      ).status,
      201,
    );
    const devToken = (
      (await (
        await req("/api/v1/sites/router1/token", {
          method: "POST",
          token: "owner-44",
        })
      ).json()) as { device_token: string }
    ).device_token;

    assert.equal(
      (
        await req("/api/v1/sites/router1/actions", {
          method: "POST",
          token: "owner-44",
          body: { kind: "check_software_update" },
        })
      ).status,
      200,
    );
    assert.equal(
      (
        await req("/api/v1/sites/router1/actions", {
          method: "POST",
          token: "owner-44",
          body: {
            kind: "apply_software_update",
            payload: { component: "invalid-pkg" },
          },
        })
      ).status,
      400,
    );
    const upgRes = await req("/api/v1/sites/router1/actions", {
      method: "POST",
      token: "owner-44",
      body: {
        kind: "apply_software_update",
        payload: { component: "netfleet", version: "0.9.74" },
      },
    });
    assert.equal(upgRes.status, 200);
    const upgCmd = (
      (await upgRes.json()) as {
        command: { id: string; kind: string; payload?: Record<string, unknown> };
      }
    ).command;
    assert.equal(upgCmd.kind, "apply_software_update");
    assert.equal(upgCmd.payload?.version, "0.9.74");

    const hbResp = await req("/api/v1/agent/heartbeat", {
      method: "POST",
      token: devToken,
      body: {
        ...heartbeat,
        site_id: "router1",
        software_version: "0.9.73",
        available_software_version: "0.9.74",
        upgrade_state: "idle",
      },
    });
    assert.equal(hbResp.status, 200);
    const hbJson = (await hbResp.json()) as {
      pending_commands: Array<{ id: string; kind: string }>;
    };
    assert.equal(hbJson.pending_commands.length, 2);

    for (const cmd of hbJson.pending_commands) {
      const recResp = await req("/api/v1/agent/command-receipt", {
        method: "POST",
        token: devToken,
        body: {
          id: cmd.id,
          kind: cmd.kind,
          ok: true,
          finished_at: new Date().toISOString(),
        },
      });
      assert.equal(recResp.status, 200);
    }

    assert.equal(
      (
        await req("/api/v1/sites", {
          method: "POST",
          token: "owner-44",
          body: { id: "router2", name: "Router 2" },
        })
      ).status,
      201,
    );
    const devToken2 = (
      (await (
        await req("/api/v1/sites/router2/token", {
          method: "POST",
          token: "owner-44",
        })
      ).json()) as { device_token: string }
    ).device_token;
    assert.equal(
      (
        await req("/api/v1/agent/heartbeat", {
          method: "POST",
          token: devToken2,
          body: {
            ...heartbeat,
            site_id: "router2",
            software_version: "0.9.75",
            available_software_version: "0.9.75",
            upgrade_state: "idle",
          },
        })
      ).status,
      200,
    );
    assert.equal(
      (
        await req("/api/v1/sites", {
          method: "POST",
          token: "owner-44",
          body: { id: "router3", name: "Router 3 (Offline)" },
        })
      ).status,
      201,
    );

    assert.equal(
      (
        await req("/api/v1/sites", {
          method: "POST",
          token: "owner-45",
          body: { id: "other-router", name: "Other" },
        })
      ).status,
      201,
    );

    const fleetBad = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "run_selection" },
    });
    assert.equal(fleetBad.status, 400);

    const fleetCrossTenant = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: {
        kind: "check_software_update",
        site_ids: ["router1", "other-router"],
      },
    });
    assert.equal(fleetCrossTenant.status, 404);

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
    assert.deepEqual(fleetCheckDupJson.skipped, [
      { site_id: "router1", name: "Router 1", reason: "already_pending" },
    ]);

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

    // Offline mobile devices are skipped by fleet-wide update checks so they do not queue stale commands.
    assert.equal(
      (
        await req("/api/v1/sites", {
          method: "POST",
          token: "owner-44",
          body: {
            id: "mobile-1",
            name: "iPhone 1",
            device_class: "mobile",
          },
        })
      ).status,
      201,
    );
    const fleetCheckWithMobile = await req("/api/v1/sites/actions", {
      method: "POST",
      token: "owner-44",
      body: { kind: "check_software_update" },
    });
    assert.equal(fleetCheckWithMobile.status, 200);
    const fleetCheckWithMobileJson = (await fleetCheckWithMobile.json()) as {
      dispatched_count: number;
      skipped: Array<{ site_id: string; reason: string }>;
    };
    assert.equal(fleetCheckWithMobileJson.dispatched_count, 0);
    assert.equal(
      fleetCheckWithMobileJson.skipped.some(
        (s) => s.site_id === "mobile-1" && s.reason === "offline",
      ),
      true,
    );
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
  }
});
