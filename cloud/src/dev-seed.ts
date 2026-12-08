import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { CloudApp } from "./app.js";
import type { FleetPolicyInput, Heartbeat, Identity, Store } from "./contracts.js";
import type { IdentityProvider } from "./identity.js";
import { createOidcProviderFromEnv } from "./oidc.js";
import { RuleBundleRegistry } from "./rule-bundle.js";

export const DEV_SEED_IDENTITY: Identity = {
  subject: "dev-operator",
  email: "dev@netfleet.example.invalid",
  role: "owner",
};

export function assertDevSeedAllowed(
  env: NodeJS.ProcessEnv,
  bindHost: string,
): void {
  if (env.OPL_NETFLEET_DEV_SEED !== "1") {
    throw new Error("dev_seed_disabled");
  }
  if (env.NODE_ENV === "production" || Boolean(env.K_SERVICE)) {
    throw new Error("dev_seed_forbidden_in_production");
  }
  if (bindHost !== "127.0.0.1") {
    throw new Error("dev_seed_requires_loopback_host");
  }
}

export function createDevIdentityProvider(): IdentityProvider {
  return {
    mode: "self-hosted",
    async authenticate(token: string) {
      return token === "dev-seed-token" ? DEV_SEED_IDENTITY : null;
    },
    async authenticatePassword(email: string, password: string) {
      if (
        email.trim().toLowerCase() === DEV_SEED_IDENTITY.email &&
        password === "netfleet-dev"
      ) {
        return DEV_SEED_IDENTITY;
      }
      return null;
    },
    async verifyGrant(token: string) {
      return token === "dev-enroll-grant" ? DEV_SEED_IDENTITY : null;
    },
  };
}

export async function createDevSeededApp(
  store: Store,
  env: NodeJS.ProcessEnv = process.env,
  bindHost = "127.0.0.1",
): Promise<CloudApp> {
  assertDevSeedAllowed(env, bindHost);

  if (
    !env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE ||
    !env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE
  ) {
    const keyDir = mkdtempSync(join(tmpdir(), "netfleet-dev-keys-"));
    const masterPath = join(keyDir, "master.key");
    const sessionPath = join(keyDir, "session.key");
    writeFileSync(masterPath, Buffer.alloc(32, 0x42));
    writeFileSync(sessionPath, Buffer.alloc(32, 0x24));
    env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE ??= masterPath;
    env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE ??= sessionPath;
  }
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE ??=
    env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE ??=
    env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;

  const app = new CloudApp(
    store,
    createDevIdentityProvider(),
    new RuleBundleRegistry("", "", false),
    createOidcProviderFromEnv(),
  );

  const authHeaders = new Headers({
    authorization: "Bearer dev-seed-token",
  });

  const existing = await app.overview(authHeaders);
  if (
    existing.status === 200 &&
    Array.isArray((existing.body as { sites?: unknown[] }).sites) &&
    ((existing.body as { sites: unknown[] }).sites.length > 0)
  ) {
    return app;
  }

  const policy: FleetPolicyInput = {
    egresses: {
      overseas: {
        display_name: "海外默认",
        display_order: 1,
        enabled: true,
        mode: "automatic",
      },
      gemini: {
        display_name: "Gemini",
        display_order: 2,
        enabled: true,
        mode: "automatic",
        exclude_regions: ["hk", "cn", "mo", "ru"],
      },
      openai: {
        display_name: "OpenAI",
        display_order: 3,
        enabled: true,
        mode: "automatic",
        exclude_regions: ["hk", "cn", "mo", "ru"],
      },
      netflix: {
        display_name: "Netflix",
        display_order: 4,
        enabled: true,
        mode: "automatic",
      },
    },
    service_probes: [
      {
        id: "gemini-probe",
        label: "Gemini 区域资格探针",
        service: "gemini",
        enabled: true,
        mode: "required",
        kind: "builtin",
      },
    ],
    safety: {
      block_proxy_quic: true,
      tailscale_bypass: true,
      direct_cdn_opt: true,
    },
    routing_rules: [
      {
        kind: "domain_suffix",
        value: "corp-lab.example.invalid",
        target: "direct",
      },
    ],
    automation: {
      enabled: true,
      selection_interval_seconds: 1800,
      subscription_refresh_enabled: true,
      subscription_refresh_interval_seconds: 21600,
    },
  };
  await app.updatePolicy(authHeaders, policy);

  await app.createSubscription(authHeaders, {
    id: "carrier-alpha",
    name: "Alpha Carrier",
    alias: "主力一号线",
    url: "https://carrier-alpha.example.invalid/sub/clash",
    quota_reset_day: 1,
    max_concurrent_ips: 5,
    billing: "subscription",
  });
  await app.createSubscription(authHeaders, {
    id: "carrier-backup",
    name: "Reserve Transit",
    alias: "按量灾备包",
    url: "https://carrier-backup.example.invalid/sub/clash",
    max_concurrent_ips: 3,
    billing: "buyout",
  });

  const sitesToSeed = [
    {
      id: "hq-gateway",
      name: "总部核心网关",
      grants: ["carrier-alpha", "carrier-backup"],
      swVersion: "1.0.2",
      availVersion: "1.0.2",
      policyRev: 1,
      dlBps: 42_500_000,
      ulBps: 8_400_000,
    },
    {
      id: "studio-edge",
      name: "研发工作室旁路",
      grants: ["carrier-alpha"],
      swVersion: "1.0.1",
      availVersion: "1.0.2",
      policyRev: 1,
      dlBps: 11_200_000,
      ulBps: 2_100_000,
    },
  ];

  for (const s of sitesToSeed) {
    await app.createSite(authHeaders, { id: s.id, name: s.name });
    const tok = await app.rotateToken(authHeaders, s.id);
    const devToken = (tok.body as { device_token: string }).device_token;
    await app.grants(authHeaders, s.id, { subscription_ids: s.grants });

    const hb: Heartbeat = {
      site_id: s.id,
      applied_revision: 1,
      applied_policy_revision: s.policyRev,
      mode: "netfleet",
      software_version: s.swVersion,
      available_software_version: s.availVersion,
      upgrade_state: "idle",
      managed_subscriptions_mode: "cloud",
      route_units: [
        {
          id: "ru-overseas",
          egress_id: "overseas",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          region_id: "singapore",
          role: "primary",
        },
      ],
      services: [],
      egresses: [
        {
          id: "overseas",
          display_name: "海外默认",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier",
          region_id: "singapore",
          region_name: "SG 新加坡",
          node_name: "SG-BGP-01",
          rtt_ms: 34,
          alive: true,
        },
        {
          id: "gemini",
          display_name: "Gemini",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier",
          region_id: "japan",
          region_name: "JP 日本",
          node_name: "JP-TYO-02",
          rtt_ms: 48,
          alive: true,
          qualification: { state: "passed" },
        },
      ],
      business_groups: [],
      selection: { automatic_egress_ids: ["overseas", "gemini"] },
      available_regions: [
        { id: "hong_kong", name: "HK 香港", available_count: 8 },
        { id: "singapore", name: "SG 新加坡", available_count: 6 },
        { id: "japan", name: "JP 日本", available_count: 6 },
        { id: "united_states", name: "US 美国", available_count: 4 },
      ],
      traffic: {
        download_bps: s.dlBps,
        upload_bps: s.ulBps,
        download_bytes: 184_320_000_000,
        upload_bytes: 32_768_000_000,
      },
      quotas: [
        {
          provider: "carrier-alpha",
          provider_name: "Alpha Carrier",
          remaining_bytes: 380 * 1024 * 1024 * 1024,
          total_bytes: 500 * 1024 * 1024 * 1024,
        },
        {
          provider: "carrier-backup",
          provider_name: "Reserve Transit",
          remaining_bytes: 192 * 1024 * 1024 * 1024,
          total_bytes: 200 * 1024 * 1024 * 1024,
        },
      ],
    };

    await app.heartbeat(
      new Headers({ authorization: `Bearer ${devToken}` }),
      hb,
    );
  }

  await app.createMobileBundle(authHeaders, {
    name: "NetFleet Mobile",
    tier: "important",
    reserved_ips: 2,
    grants: ["carrier-alpha", "carrier-backup"],
    provider_roles: {
      "carrier-alpha": "primary",
      "carrier-backup": "reserve",
    },
    provider_delivery: "proxy_url",
    bypass_ssids: ["OPL-Office-WiFi"],
  });

  return app;
}
