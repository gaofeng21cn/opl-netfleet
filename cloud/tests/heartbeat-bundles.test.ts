import assert from "node:assert/strict";
import { once } from "node:events";
import {
  mkdirSync,
  mkdtempSync,
  readdirSync,
  rmSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import type { FleetPolicy } from "../src/contracts.js";
import { seal, sha256 } from "../src/crypto.js";
import { RuleBundleRegistry } from "../src/rule-bundle.js";
import { createCloudServer } from "../src/server.js";
import { FirestoreStore, SqliteStore } from "../src/store.js";
import {
  egressAvailableRegions,
  heartbeatEgresses,
  policyEgresses,
} from "../src/web/api.js";
import {
  FakeFirestore,
  MemoryStore,
  admin,
  fleetPolicyInput,
  heartbeat,
  identity,
} from "./helpers.js";

test("heartbeat supports v0.9.58 payloads and compares the applied fleet policy revision", async () => {
  const store = new MemoryStore();
  const app = new CloudApp(store, admin);
  const auth = new Headers({ authorization: "Bearer approved" });
  assert.equal(
    (await app.createSite(auth, { id: "policy-home", name: "Home" })).status,
    201,
  );
  const token = (await app.rotateToken(auth, "policy-home")).body
    .device_token as string;
  const device = new Headers({ authorization: `Bearer ${token}` });
  assert.equal((await app.updatePolicy(auth, fleetPolicyInput)).status, 200);
  await store.change("43", (catalog) => {
    catalog.sites["policy-home"].burst_until = Date.now() - 1;
    return { result: true, write: true };
  });

  const oldRouter = { ...heartbeat, site_id: "policy-home", applied_revision: 0 };
  const oldResponse = await app.heartbeat(device, oldRouter);
  assert.equal(oldResponse.status, 200);
  assert.equal(
    (oldResponse.body as { desired_policy_revision: number })
      .desired_policy_revision,
    1,
  );
  assert.equal(
    (oldResponse.body as { poll_interval_seconds: number }).poll_interval_seconds,
    5,
  );

  const stale = await app.heartbeat(device, {
    ...oldRouter,
    applied_policy_revision: 2,
  });
  assert.equal(stale.status, 200);
  assert.equal(
    (stale.body as { poll_interval_seconds: number }).poll_interval_seconds,
    5,
  );

  const applied = await app.heartbeat(device, {
    ...oldRouter,
    applied_policy_revision: 1,
  });
  assert.equal(applied.status, 200);
  assert.equal(
    (applied.body as { desired_policy_revision: number }).desired_policy_revision,
    1,
  );
  assert.equal(
    (applied.body as { poll_interval_seconds: number }).poll_interval_seconds,
    60,
  );

  const badOverride = await app.updatePolicy(auth, {
    ...fleetPolicyInput,
    service_overrides: { steam: { egress: "missing" } },
  });
  assert.equal(badOverride.status, 400);
  const withOverrides = await app.updatePolicy(auth, {
    ...fleetPolicyInput,
    service_overrides: {
      steam: { egress: "overseas" },
      microsoft: { target: "direct" },
    },
  });
  assert.equal(withOverrides.status, 200);
  assert.deepEqual(
    (withOverrides.body as { policy: FleetPolicy }).policy.service_overrides,
    {
      steam: { egress: "overseas" },
      microsoft: { target: "direct" },
    },
  );
  const flatHeartbeat = {
    ...oldRouter,
    applied_policy_revision: 2,
    egresses: [
      {
        id: "overseas",
        display_name: "海外加速",
        enabled: true,
        state: "normal",
        data_path: "preferred",
        qualification: { state: "passed", probe_ids: ["ai-gemini"] },
      },
    ],
    services: [
      {
        id: "claude",
        business_group: "special",
        egress_id: "claude",
        folded_to_egress_id: "overseas",
        selected_egress_id: "overseas",
        state: "normal",
        data_path: "preferred",
      },
    ],
    policy_summary: {
      revision: "a".repeat(64),
      providers: [],
      egresses: [
        {
          id: "overseas",
          display_name: "海外加速",
          enabled: true,
          mode: "automatic",
          region_ids: [],
        },
      ],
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

    const hbV3 = {
      site_id: "home",
      applied_revision: 0,
      mode: "netfleet",
      managed_subscriptions_mode: "local",
      egresses: [
        {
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
        },
      ],
      route_units: [
        {
          id: "overseas-default",
          egress_id: "overseas",
          state: "normal",
          data_path: "preferred",
        },
        {
          id: longRouteUnitId,
          egress_id: longEgressId,
          state: "unknown_grace",
          data_path: "native",
          qualification: {
            state: "unknown",
            probe_ids: ["probe-a"],
            sampled_at: 1796112000,
          },
        },
      ],
      services: [
        {
          id: "gemini",
          display_name: "Gemini",
          business_group: "ai",
          egress_id: "ai",
          state: "fallback_degraded",
          data_path: "fallback",
          selected_egress_id: "overseas",
          selected_route_unit_id: "overseas-default",
          qualification: {
            state: "denied",
            probe_ids: ["ai-gemini"],
            sampled_at: "2026-11-29T00:00:00Z",
          },
        },
      ],
      business_groups: [
        { id: "ai", display_name: "AI", service_ids: ["gemini"] },
      ],
      selection: {
        automatic_egress_ids: ["overseas"],
        paused_egress_ids: [],
        automation_paused: false,
      },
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
          {
            id: "overseas",
            display_name: "海外加速",
            enabled: true,
            mode: "automatic",
            region_ids: ["hong_kong", "singapore"],
            fallback_egress: undefined,
          },
          {
            id: "ai",
            display_name: "AI 出口",
            enabled: true,
            mode: "automatic",
            region_ids: ["singapore"],
          },
        ],
        services: [
          {
            id: "gemini",
            display_name: "Gemini",
            business_group: "ai",
            egress_id: "ai",
            probe_ids: ["ai-gemini"],
          },
        ],
        business_groups: [
          { id: "ai", display_name: "AI", service_ids: ["gemini"] },
        ],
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
    assert.equal(
      validHeartbeat({
        ...hbV3,
        egresses: [
          ...hbV3.egresses,
          { id: longEgressId, enabled: false, selectable_regions: [] },
        ],
      }),
      true,
    );
    assert.deepEqual(egressAvailableRegions(heartbeatEgresses(hbV3)[0], hbV3), []);
    assert.equal(JSON.stringify(hbV3).includes("route_units"), true);
    assert.equal(
      validHeartbeat({
        site_id: "legacy-home",
        applied_revision: 0,
        mode: "netfleet",
        capabilities: [],
        traffic: {},
      }),
      false,
    );
    assert.equal(
      validHeartbeat({
        ...hbV3,
        services: [
          {
            ...hbV3.services[0],
            qualification: {
              state: "denied",
              probe_ids: ["ai-gemini"],
              results: { body: "private response" },
            },
          },
        ],
      }),
      false,
    );
    assert.equal(
      validHeartbeat({
        ...hbV3,
        policy_summary: {
          ...hbV3.policy_summary,
          routing_rules: [
            {
              kind: "domain_suffix",
              value: "example.com",
              capability: "overseas",
            },
          ],
        },
      }),
      false,
    );
    assert.deepEqual(
      policyEgresses(hbV3).map((egress) => egress.id),
      ["overseas", "ai"],
    );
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
    assert.equal(
      (hbRes1.body as { poll_interval_seconds: number }).poll_interval_seconds,
      60,
    );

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
    const adoptedMeta = listRes.subscriptions.find(
      (s) => s.id === "doggogmail",
    );
    assert.equal(adoptedMeta?.alias, "Gmail账户");
    assert.equal(adoptedMeta?.has_info_url, true);
    assert.equal(adoptedMeta?.quota_reset_day, 15);
    assert.equal(JSON.stringify(listRes).includes("https://"), false);

    await app.createSite(auth, { id: "lab", name: "Lab" });
    const labToken = (await app.rotateToken(auth, "lab")).body
      .device_token as string;
    const labDeviceHeaders = new Headers({
      authorization: `Bearer ${labToken}`,
    });
    const readopt = await app.adoptSubscriptions(labDeviceHeaders, {
      subscriptions: [
        {
          id: "DoggoGmail",
          name: "狗狗加速.com",
          url: "https://provider.example.invalid/doggo?tok=secret",
          user_agent: "mihomo",
        },
      ],
    });
    assert.equal(readopt.status, 200);
    const preserved = (await app.listSubscriptions(auth)).body as {
      subscriptions: {
        id: string;
        alias?: string;
        quota_reset_day?: number;
        has_info_url?: boolean;
      }[];
    };
    const preservedMeta = preserved.subscriptions.find(
      (item) => item.id === "doggogmail",
    );
    assert.equal(preservedMeta?.alias, "Gmail账户");
    assert.equal(preservedMeta?.quota_reset_day, 15);
    assert.equal(preservedMeta?.has_info_url, true);
    const labSubscriptions = (await app.subscriptions(labDeviceHeaders))
      .body as {
      subscriptions: { id: string; info_url?: string }[];
    };
    assert.equal(
      labSubscriptions.subscriptions.find((item) => item.id === "doggogmail")
        ?.info_url,
      "https://provider.example.invalid/info",
    );

    const cfgRes = await app.updateSiteConfig(auth, "home", {
      grants: ["legacy_sub", "doggogmail"],
      provider_roles: { legacy_sub: "reserve", doggogmail: "primary" },
      routing_rules: [
        { kind: "domain_suffix", value: "example.com", target: "direct" },
      ],
      automation: { enabled: true, selection_interval_seconds: 600 },
      egress_selections: {
        overseas: { mode: "region", region_id: "singapore" },
      },
      operating_mode: { mode: "mihomo" },
    });
    assert.equal(cfgRes.status, 200);
    const queued = (
      cfgRes.body as { queued_commands: { id: string; kind: string }[] }
    ).queued_commands;
    assert.deepEqual(
      queued.map((c) => c.kind),
      ["apply_policy", "select_exit", "set_mode"],
    );

    const agentSubs = (await app.subscriptions(deviceHeaders)).body as {
      revision: number;
      authoritative: boolean;
      subscriptions: {
        id: string;
        url: string;
        info_url?: string;
        role: string;
      }[];
    };
    assert.equal(agentSubs.authoritative, true);
    assert.equal(agentSubs.subscriptions.length, 2);
    const adoptedPull = agentSubs.subscriptions.find(
      (s) => s.id === "doggogmail",
    );
    const legacyPull = agentSubs.subscriptions.find(
      (s) => s.id === "legacy_sub",
    );
    assert.equal(adoptedPull?.info_url, "https://provider.example.invalid/info");
    assert.equal(adoptedPull?.role, "primary");
    assert.equal(legacyPull?.url, "https://legacy.example.invalid/sub");
    assert.equal(legacyPull?.role, "reserve");

    const hbRes2 = await app.heartbeat(deviceHeaders, {
      ...hbV3,
      applied_revision: agentSubs.revision,
    });
    assert.equal(hbRes2.status, 200);
    assert.equal(
      (hbRes2.body as { poll_interval_seconds: number }).poll_interval_seconds,
      5,
    );
    assert.equal(
      (hbRes2.body as { pending_commands: unknown[] }).pending_commands.length,
      3,
    );

    const ackRes = await app.commandReceipt(deviceHeaders, {
      id: queued[0].id,
      kind: "apply_policy",
      ok: true,
      finished_at: "2026-11-29T00:00:00Z",
    });
    assert.equal(ackRes.status, 200);
    assert.equal(
      (ackRes.body as { pending_commands: unknown[] }).pending_commands.length,
      2,
    );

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
    assert.equal(
      (hbRes3.body as { pending_commands: unknown[] }).pending_commands.length,
      0,
    );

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
      overview.sites[0].command_receipts.find((r) => r.id === queued[2].id)
        ?.error,
      "mode_switch_cloud_unreachable_rolled_back",
    );
  } finally {
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(directory, { recursive: true, force: true });
  }
});

test("Universal Service Cards: fleet policy custom_services, temporary TTL telemetry, and service_card_set actions", async () => {
  const {
    validHeartbeat,
    validFleetPolicyInput,
    validServiceCardActionPayload,
  } = await import("../src/heartbeat.js");
  const {
    resolveSiteServiceCards,
    formatRemainingTTL,
    importFleetPolicyFromSite,
  } = await import("../src/web/api.js");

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
        extra_rules: [
          { kind: "domain_suffix" as const, value: "xboxservices.com" },
        ],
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
    assert.equal(
      (await app.createSite(auth, { id: "home", name: "Home" })).status,
      201,
    );
    const token = (await app.rotateToken(auth, "home")).body
      .device_token as string;
    const device = new Headers({ authorization: `Bearer ${token}` });

    const saved = await app.updatePolicy(auth, policyWithCards);
    assert.equal(saved.status, 200);
    const savedPolicy = (saved.body as { policy: FleetPolicy }).policy;
    assert.equal(savedPolicy.custom_services?.length, 1);
    assert.equal(savedPolicy.custom_services?.[0].id, "corp-gitlab");
    assert.equal(savedPolicy.service_overrides?.xbox.base_trunk, "overseas");

    const act1 = await app.dispatchSiteAction(auth, "home", {
      kind: "service_card_set",
      payload: {
        id: "xbox",
        activation: "temporary",
        target_mode: "auto",
        ttl_seconds: 1800,
        reconnect: true,
      },
    });
    assert.equal(act1.status, 200);
    const act2 = await app.dispatchSiteAction(auth, "home", {
      kind: "service_card_set",
      payload: {
        id: "xbox",
        activation: "temporary",
        target_mode: "region",
        region: "japan",
        ttl_seconds: 7200,
        reconnect: true,
      },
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
        {
          id: "overseas",
          display_name: "海外加速",
          enabled: true,
          state: "normal",
          data_path: "preferred",
        },
        {
          id: "xbox",
          display_name: "Xbox",
          enabled: true,
          temporary: true,
          expires_at: expUnix,
          state: "normal",
          data_path: "preferred",
          region_id: "japan",
          region_name: "🇯🇵 日本",
        },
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
          {
            id: "overseas",
            display_name: "海外加速",
            enabled: true,
            mode: "automatic" as const,
            region_ids: [],
          },
          {
            id: "xbox",
            display_name: "Xbox",
            enabled: true,
            mode: "manual" as const,
            region_ids: ["japan"],
          },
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
    const pending = (
      hbRes.body as { pending_commands: { id: string; kind: string }[] }
    ).pending_commands;
    assert.equal(pending.length, 1);
    assert.equal(pending[0].id, cmdId);

    const ack = await app.commandReceipt(device, {
      id: cmdId,
      kind: "service_card_set",
      ok: true,
      detail: { service_id: "xbox", activation: "temporary" },
      finished_at: new Date().toISOString(),
    });
    assert.equal(ack.status, 200);

    const overview = (await app.overview(auth)).body as {
      sites: Parameters<typeof importFleetPolicyFromSite>[0][];
    };
    const homeSite = overview.sites[0];
    const resolvedCards = resolveSiteServiceCards(homeSite.snapshot?.latest);
    assert.equal(resolvedCards.length, 1);
    assert.equal(resolvedCards[0].activation, "temporary");

    const imported = importFleetPolicyFromSite(homeSite);
    assert.equal(imported.service_overrides?.xbox, undefined);
    assert.equal(imported.service_overrides?.steam?.base_trunk, "overseas");
    assert.equal(imported.custom_services?.[0]?.id, "corp-gitlab");
  } finally {
    store.close();
  }
});

test("signed rule-bundle distribution, ruleset mirror SHA-256 verification, rule_bundle_pin, and 3-state direct escape policy", async () => {
  const registry = new RuleBundleRegistry("", "", false);
  const mrsBytes = Buffer.from("MRS_TEST_BINARY_PAYLOAD");
  const mrsSha = sha256(mrsBytes);
  const mirrorHost = "https://raw.githubusercontent.com";

  const makeBundleJson = (ver: string) =>
    JSON.stringify({
      schema: "opl-netfleet-rule-bundle.v1",
      bundle_version: ver,
      published_at: "2026-12-04T00:00:00Z",
      min_netfleet_version: "0.9.60",
      artifacts: {
        base_policy_source: {
          rel_path: "policy-sources/base-v2.json",
          sha256: "a".repeat(64),
        },
        rulesets_lock: {
          rel_path: "rulesets.lock.json",
          sha256: "b".repeat(64),
        },
        probes: { rel_path: "probes.v1.json", sha256: "c".repeat(64) },
        direct_cdn: { rel_path: "direct-cdn.v1.json", sha256: "d".repeat(64) },
      },
      payloads: {
        base_policy_source: { bundle_version: 2, id: "base-v2" },
        rulesets_lock: {
          schema: "opl-netfleet-ruleset-lock.v1",
          rulesets: [
            {
              id: "game-platforms-download",
              url: `${mirrorHost}/MetaCubeX/meta-rules-dat/4d065eb9/geo/geosite/category-game-platforms-download.mrs`,
              size_bytes: mrsBytes.length,
              sha256: mrsSha,
            },
          ],
        },
        probes: { schema: "opl-netfleet-probes.v1", probes: [] },
        direct_cdn: {
          schema: "opl-netfleet-direct-cdn.v1",
          vip_ipv4: "198.19.254.254",
          http_redirects: [],
          ip_pools: [],
        },
      },
    });

  registry.registerBundle(
    makeBundleJson("2026.12.04.1"),
    "untrusted comment: sig1\nRWRzaWcx\n",
  );
  registry.registerBundle(
    makeBundleJson("2026.12.05.1"),
    "untrusted comment: sig2\nRWRzaWcy\n",
  );
  registry.registerRuleset("game-platforms-download", mrsBytes);

  const store = new SqliteStore(":memory:");
  const httpApp = new CloudApp(
    store,
    {
      authenticate: async (tok) => (tok === "owner-43" ? identity : null),
    },
    registry,
  );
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
          token: "owner-43",
          body: { id: "home", name: "Home" },
        })
      ).status,
      201,
    );
    const devToken = (
      (await (
        await req("/api/v1/sites/home/token", {
          method: "POST",
          token: "owner-43",
        })
      ).json()) as { device_token: string }
    ).device_token;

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
    const hb1Body = (await hb1.json()) as {
      desired_rule_bundle_version: string;
      poll_interval_seconds: number;
    };
    assert.equal(hb1Body.desired_rule_bundle_version, "2026.12.05.1");
    assert.equal(hb1Body.poll_interval_seconds, 5);

    const bundleResp = await req("/api/v1/agent/rule-bundle", {
      token: devToken,
    });
    assert.equal(bundleResp.status, 200);
    assert.equal(
      ((await bundleResp.json()) as { bundle_version: string }).bundle_version,
      "2026.12.05.1",
    );

    const mrsOk = await req(
      `/api/v1/agent/rulesets/game-platforms-download.mrs?sha256=${mrsSha}`,
      { token: devToken },
    );
    assert.equal(mrsOk.status, 200);
    assert.deepEqual(Buffer.from(await mrsOk.arrayBuffer()), mrsBytes);

    const mrsHead = await req(
      `/api/v1/agent/rulesets/game-platforms-download.mrs?sha256=${mrsSha}`,
      { method: "HEAD", token: devToken },
    );
    assert.equal(mrsHead.status, 200);
    assert.equal(
      Number(mrsHead.headers.get("content-length") ?? "0"),
      mrsBytes.byteLength,
    );

    const mrsBad = await req(
      `/api/v1/agent/rulesets/game-platforms-download.mrs?sha256=${"0".repeat(64)}`,
      { token: devToken },
    );
    assert.equal(mrsBad.status, 404);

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
      body: {
        ...heartbeat,
        site_id: "home",
        applied_policy_revision: 1,
        applied_rule_bundle_version: "2026.12.05.1",
      },
    });
    assert.equal(hbPinned.status, 200);
    assert.equal(
      ((await hbPinned.json()) as { desired_rule_bundle_version: string })
        .desired_rule_bundle_version,
      "2026.12.04.1",
    );

    const pinnedBundle = await req("/api/v1/agent/rule-bundle", {
      token: devToken,
    });
    assert.equal(pinnedBundle.status, 200);
    assert.equal(
      ((await pinnedBundle.json()) as { bundle_version: string }).bundle_version,
      "2026.12.04.1",
    );
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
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
      JSON.stringify({
        schema: "opl-netfleet-rule-bundle.v1",
        bundle_version: "2026.12.01.1",
      }),
    );
    writeFileSync(path.join(v1Dir, "rule-bundle.v1.json.sig"), "sig1");

    const reg = new RuleBundleRegistry(bundleDir, cacheDir, false);
    assert.equal(reg.latestVersion(), "2026.12.01.1");
    assert.equal(reg.latestVersion(), "2026.12.01.1");

    const v2Dir = path.join(bundleDir, "2026.12.02.1");
    mkdirSync(v2Dir, { recursive: true });
    writeFileSync(
      path.join(v2Dir, "rule-bundle.v1.json"),
      JSON.stringify({
        schema: "opl-netfleet-rule-bundle.v1",
        bundle_version: "2026.12.02.1",
      }),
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
    (
      reg as unknown as { pruneRulesetCache(root: string, max?: number): void }
    ).pruneRulesetCache(cacheDir, 64);
    assert.equal(
      readdirSync(cacheDir).filter((f) => f.endsWith(".mrs")).length,
      64,
    );
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("RuleBundleRegistry deduplicates concurrent upstream .mrs fetches via Singleflight and aborts oversized streams", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-rs-sf-"));
  const realFetch = globalThis.fetch;
  try {
    const validBytes = Buffer.from("MRS_SINGLEFLIGHT_OK_BYTES");
    const validSha = sha256(validBytes);
    const mirrorBase =
      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/4d065eb9/geo/geosite";
    const oversizedUrl = `${mirrorBase}/oversized.mrs`;
    const validUrl = `${mirrorBase}/singleflight.mrs`;

    let validFetchCount = 0;
    let oversizedChunksPulled = 0;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url =
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (url === validUrl) {
        validFetchCount += 1;
        await new Promise((resolve) => setTimeout(resolve, 25));
        return new Response(validBytes, { status: 200 });
      }
      if (url === oversizedUrl) {
        const stream = new ReadableStream<Uint8Array>({
          pull(controller) {
            oversizedChunksPulled += 1;
            controller.enqueue(new Uint8Array(1024));
          },
        });
        return new Response(stream, { status: 200 });
      }
      return new Response("not_found", { status: 404 });
    }) as typeof fetch;

    const reg = new RuleBundleRegistry("", path.join(dir, "cache"), true);
    reg.registerBundle(
      JSON.stringify({
        schema: "opl-netfleet-rule-bundle.v1",
        bundle_version: "2026.12.08.1",
        payloads: {
          rulesets_lock: {
            rulesets: [
              {
                id: "singleflight-rs",
                url: validUrl,
                size_bytes: validBytes.byteLength,
                sha256: validSha,
              },
              {
                id: "oversized-rs",
                url: oversizedUrl,
                size_bytes: 512,
                sha256: "f".repeat(64),
              },
            ],
          },
        },
      }),
      "sig-sf",
    );

    const results = await Promise.all(
      Array.from({ length: 6 }, () =>
        reg.getRuleset("singleflight-rs", validSha),
      ),
    );
    assert.equal(validFetchCount, 1);
    for (const r of results) {
      assert.deepEqual(r, validBytes);
    }

    const oversizedRes = await reg.getRuleset("oversized-rs", "f".repeat(64));
    assert.equal(oversizedRes, null);
    assert.ok(oversizedChunksPulled <= 3);
  } finally {
    globalThis.fetch = realFetch;
    rmSync(dir, { recursive: true, force: true });
  }
});
