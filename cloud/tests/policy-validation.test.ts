import assert from "node:assert/strict";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import { BUILTIN_BASE_V2, BUILTIN_RULESETS_LOCK } from "../src/builtin-base.js";
import type { FleetPolicy } from "../src/contracts.js";
import { createCloudServer } from "../src/server.js";
import { SqliteStore } from "../src/store.js";
import { fleetPolicyInput, heartbeat, identity } from "./helpers.js";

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
  const { validFleetPolicyInput, validFleetProbe, validHeartbeat } =
    await import("../src/heartbeat.js");
  assert.equal(validFleetPolicyInput(fleetPolicyInput), true);
  assert.equal(
    validFleetPolicyInput({
      ...fleetPolicyInput,
      revision: 100,
      updated_at: "2026-12-03T00:00:00.000Z",
    }),
    true,
  );
  const overseas = fleetPolicyInput.egresses.overseas;
  const spare = {
    display_name: "备用",
    enabled: true,
    mode: "manual",
    fallback_egress: "overseas",
  };
  const probe = {
    id: "health",
    service: "google",
    enabled: true,
    mode: "required",
    kind: "http",
    url: "https://example.com/health",
    method: "HEAD",
    expected_status: [200, 204],
  };
  const chain = {
    overseas,
    spare,
    secondary: { ...spare, fallback_egress: "spare" },
  };
  assert.equal(
    validFleetPolicyInput({
      ...fleetPolicyInput,
      egresses: chain,
      service_probes: [probe],
    }),
    true,
  );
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
    {
      ...fleetPolicyInput,
      service_probes: Array.from({ length: 17 }, (_, i) => ({
        ...probe,
        id: `probe-${i}`,
      })),
    },
    { ...fleetPolicyInput, routing_rules: [{ kind: "domain_suffix", value: "example.com" }] },
    { ...fleetPolicyInput, automation: { ...fleetPolicyInput.automation, enabled: undefined } },
    { ...fleetPolicyInput, unexpected: true },
  ])
    assert.equal(validFleetPolicyInput(invalid), false);

  assert.equal(validFleetProbe(probe), true);
  const { url, method, expected_status, ...probeBase } = probe;
  for (const [kind, port] of [
    ["tls", 443],
    ["ssh", 22],
  ] as const) {
    const connection = { ...probeBase, kind, host: "example.invalid", port };
    assert.equal(validFleetProbe(connection), true);
    assert.equal(
      validFleetProbe({ ...connection, host: "https://example.invalid" }),
      false,
    );
    assert.equal(validFleetProbe({ ...connection, port: 65536 }), false);
  }
  for (const change of [
    { url: undefined },
    { url: "http://example.invalid/probe" },
    { id: "bad_id" },
    { service: "two words" },
    { method: "POST" },
    { expected_status: [200, "204"] },
    { timeout_ms: 499 },
    { timeout_ms: 30001 },
    { secret: "unexpected" },
  ])
    assert.equal(validFleetProbe({ ...probe, ...change }), false);
  assert.equal(
    validFleetProbe({ ...probe, url: "http://127.0.0.1/health" }),
    false,
  );
  assert.equal(
    validFleetProbe({ ...probe, url: "http://127.0.0.1/health" }, true),
    true,
  );
  assert.equal(
    validFleetProbe({ ...probe, url: "http://example.invalid/probe" }, true),
    false,
  );

  const summary = {
    revision: "a".repeat(64),
    providers: [],
    egresses: [
      {
        id: "overseas",
        display_name: "Overseas",
        enabled: true,
        mode: "automatic",
        region_ids: [],
        allow_regions: ["jp"],
        exclude_regions: [],
      },
    ],
    services: Array.from({ length: 128 }, (_, index) => ({
      id: `service-${index}`,
    })),
    business_groups: [],
    routing_rules: [],
    automation: fleetPolicyInput.automation,
    safety: fleetPolicyInput.safety,
    service_probes: [probe],
  };
  assert.equal(validHeartbeat({ ...heartbeat, policy_summary: summary }), true);
  assert.equal(
    validHeartbeat({
      ...heartbeat,
      policy_summary: {
        ...summary,
        services: [...summary.services, { id: "extra" }],
      },
    }),
    false,
  );
  assert.equal(
    validHeartbeat({
      ...heartbeat,
      policy_summary: {
        ...summary,
        service_probes: [{ ...probe, url: undefined }],
      },
    }),
    false,
  );
  assert.equal(validHeartbeat({ ...heartbeat, applied_policy_revision: 1 }), true);
  assert.equal(validHeartbeat({ ...heartbeat, applied_policy_revision: -1 }), false);
});

test("fleet policy HTTP routes authenticate humans and devices, isolate tenants, and drive heartbeats", async () => {
  const store = new SqliteStore(":memory:");
  const httpApp = new CloudApp(store, {
    authenticate: async (token) =>
      token === "owner-43"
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
    const request = (
      route: string,
      options: { method?: string; token?: string; body?: unknown } = {},
    ) =>
      fetch(origin + route, {
        method: options.method ?? "GET",
        headers: {
          ...(options.token ? { authorization: `Bearer ${options.token}` } : {}),
          ...(options.body !== undefined
            ? { "content-type": "application/json" }
            : {}),
        },
        ...(options.body !== undefined
          ? { body: JSON.stringify(options.body) }
          : {}),
      });

    assert.equal((await request("/api/v1/policy")).status, 401);
    assert.equal(
      (await request("/api/v1/policy", { method: "PUT", body: fleetPolicyInput }))
        .status,
      401,
    );
    assert.equal(
      (await request("/api/v1/agent/policy", { token: "owner-43" })).status,
      401,
    );
    assert.deepEqual(
      await (await request("/api/v1/policy", { token: "owner-43" })).json(),
      { policy: null },
    );

    for (const [site, token] of [
      ["home", "owner-43"],
      ["home-two", "owner-43"],
      ["home", "owner-44"],
    ]) {
      assert.equal(
        (
          await request("/api/v1/sites", {
            method: "POST",
            token,
            body: { id: site, name: site },
          })
        ).status,
        201,
      );
    }
    const siteToken = async (token: string) => {
      const response = await request("/api/v1/sites/home/token", {
        method: "POST",
        token,
      });
      assert.equal(response.status, 200);
      return ((await response.json()) as { device_token: string }).device_token;
    };
    const homeToken = await siteToken("owner-43");
    const otherToken = await siteToken("owner-44");
    assert.equal(
      (await request("/api/v1/policy", { token: homeToken })).status,
      401,
    );
    assert.equal(
      (
        await request("/api/v1/policy", {
          method: "PUT",
          token: homeToken,
          body: fleetPolicyInput,
        })
      ).status,
      401,
    );
    assert.deepEqual(
      await (await request("/api/v1/agent/policy", { token: otherToken })).json(),
      { revision: 0, policy: null },
    );

    const malformed = await request("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: { ...fleetPolicyInput, safety: {} },
    });
    assert.equal(malformed.status, 400);
    assert.deepEqual(await malformed.json(), { error: "invalid_fleet_policy" });
    const saved = await request("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: { ...fleetPolicyInput, revision: 99, updated_at: "client-value" },
    });
    assert.equal(saved.status, 200);
    const { ok, policy: firstPolicy } = (await saved.json()) as {
      ok: boolean;
      policy: FleetPolicy;
    };
    assert.equal(ok, true);
    assert.equal(firstPolicy.revision, 1);
    assert.notEqual(firstPolicy.updated_at, "client-value");
    const secondSave = await request("/api/v1/policy", {
      method: "PUT",
      token: "owner-43",
      body: fleetPolicyInput,
    });
    assert.equal(secondSave.status, 200);
    const { policy } = (await secondSave.json()) as { policy: FleetPolicy };
    assert.equal(policy.revision, 2);
    assert.deepEqual(
      await (await request("/api/v1/policy", { token: "owner-43" })).json(),
      { policy },
    );
    assert.deepEqual(
      await (await request("/api/v1/policy", { token: "owner-44" })).json(),
      { policy: null },
    );
    const ownerSites = Object.values((await store.catalog("43")).sites);
    assert.equal(ownerSites.length, 2);
    for (const site of ownerSites) {
      assert.equal(
        site.burst_until,
        Date.parse(policy.updated_at ?? "") + 90000,
      );
    }
    assert.equal((await store.catalog("44")).sites.home.burst_until, undefined);

    const agentPolicy = await request("/api/v1/agent/policy", {
      token: homeToken,
    });
    assert.equal(agentPolicy.status, 200);
    assert.deepEqual(await agentPolicy.json(), { revision: 2, policy });
    const otherPolicy = await request("/api/v1/agent/policy", {
      token: otherToken,
    });
    assert.equal(otherPolicy.status, 200);
    assert.deepEqual(await otherPolicy.json(), { revision: 0, policy: null });

    const heartbeatResponse = await request("/api/v1/agent/heartbeat", {
      method: "POST",
      token: homeToken,
      body: { ...heartbeat, site_id: "home" },
    });
    assert.equal(heartbeatResponse.status, 200);
    const heartbeatBody = (await heartbeatResponse.json()) as {
      desired_policy_revision: number;
      poll_interval_seconds: number;
    };
    assert.equal(heartbeatBody.desired_policy_revision, 2);
    assert.equal(heartbeatBody.poll_interval_seconds, 5);
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
  }
});

test("BUILTIN_BASE_V2 and BUILTIN_RULESETS_LOCK stay aligned with openwrt seed files", async () => {
  const repoRoot = path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    "../..",
  );
  const diskBase = JSON.parse(
    readFileSync(
      path.join(
        repoRoot,
        "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json",
      ),
      "utf8",
    ),
  );
  const diskLock = JSON.parse(
    readFileSync(
      path.join(repoRoot, "openwrt/files/etc/opl-netfleet/rulesets.lock.json"),
      "utf8",
    ),
  );
  assert.deepEqual(BUILTIN_BASE_V2, diskBase);
  assert.deepEqual(BUILTIN_RULESETS_LOCK, diskLock);
});
