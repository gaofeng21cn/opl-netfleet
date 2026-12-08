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
        display_name: "海外加速",
        display_order: 1,
        enabled: true,
        mode: "automatic",
      },
      gemini: {
        display_name: "Gemini",
        display_order: 2,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      openai: {
        display_name: "OpenAI",
        display_order: 3,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      claude: {
        display_name: "Claude",
        display_order: 4,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
        exclude_regions: ["hong_kong", "macau", "russia"],
      },
      netflix: {
        display_name: "Netflix",
        display_order: 5,
        enabled: true,
        mode: "automatic",
        fallback_egress: "overseas",
      },
    },
    service_probes: [
      {
        id: "ai-gemini",
        label: "Gemini 地区准入",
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
      {
        kind: "domain_suffix",
        value: "api-edge.example.invalid",
        egress: "overseas",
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
    id: "carrier-beta",
    name: "Beta Line",
    alias: "双线二号包",
    url: "https://carrier-beta.example.invalid/sub/clash",
    quota_reset_day: 15,
    max_concurrent_ips: 5,
    billing: "subscription",
  });
  await app.createSubscription(authHeaders, {
    id: "carrier-backup",
    name: "Reserve Transit",
    alias: "按量灾备包",
    url: "https://carrier-backup.example.invalid/sub/clash",
    billing: "buyout",
  });

  const sitesToSeed = [
    {
      id: "home-gateway",
      name: "Home",
      grants: ["carrier-alpha", "carrier-beta", "carrier-backup"],
      swVersion: "1.0.2",
      availVersion: "1.0.2",
      policyRev: 1,
      dlBps: 387_000,
      ulBps: 2_700_000,
      baseRtt: 42,
      regionId: "singapore",
      regionName: "🇸🇬 新加坡",
      nodeName: "新加坡 SG-HY2",
      specialState: "normal" as const,
    },
    {
      id: "office-edge",
      name: "Office",
      grants: ["carrier-alpha", "carrier-backup"],
      swVersion: "1.0.0",
      availVersion: "1.0.2",
      policyRev: 1,
      dlBps: 4_500_000,
      ulBps: 84_000,
      baseRtt: 215,
      regionId: "singapore",
      regionName: "🇸🇬 新加坡",
      nodeName: "新加坡 SG-HY2",
      specialState: "normal" as const,
    },
    {
      id: "studio-lab",
      name: "Lab",
      grants: ["carrier-alpha", "carrier-beta"],
      swVersion: "1.0.0",
      availVersion: "1.0.2",
      policyRev: 1,
      dlBps: 52_000,
      ulBps: 14_000,
      baseRtt: 94,
      regionId: "hong_kong",
      regionName: "🇭🇰 香港",
      nodeName: "🇭🇰 Hong Kong 01",
      specialState: "fallback_degraded" as const,
    },
  ];

  const expUnix = Math.floor(Date.now() / 1000) + 5400;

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
          region_id: s.regionId,
          role: "primary",
        },
      ],
      services: [],
      egresses: [
        {
          id: "overseas",
          display_name: "海外加速",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          region_id: s.regionId,
          region_name: s.regionName,
          node_name: s.nodeName,
          rtt_ms: s.baseRtt,
          alive: true,
        },
        {
          id: "gemini",
          display_name: "Gemini",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: s.specialState,
          data_path: s.specialState === "normal" ? "preferred" : "fallback",
          fallback_egress: "overseas",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          region_id: "japan",
          region_name: "🇯🇵 日本",
          node_name: "JP-TYO-02",
          rtt_ms: s.baseRtt + 12,
          alive: true,
          qualification: { state: "passed" },
        },
        {
          id: "openai",
          display_name: "OpenAI",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          region_id: "singapore",
          region_name: "🇸🇬 新加坡",
          node_name: "SG-BGP-02",
          rtt_ms: s.baseRtt + 6,
          alive: true,
          qualification: { state: "passed" },
        },
        {
          id: "claude",
          display_name: "Claude",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          region_id: "united_states",
          region_name: "🇺🇸 美国",
          node_name: "US-LAX-01",
          rtt_ms: 148,
          alive: true,
          qualification: { state: "passed" },
        },
        {
          id: "netflix",
          display_name: "Netflix",
          enabled: true,
          mode: "automatic",
          user_mode: "automatic",
          state: "normal",
          data_path: "preferred",
          provider_id: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          region_id: "singapore",
          region_name: "🇸🇬 新加坡",
          node_name: "SG-NF-01",
          rtt_ms: s.baseRtt + 4,
          alive: true,
        },
      ],
      service_cards: [
        {
          id: "apple",
          display_name: "Apple 服务与系统更新",
          is_custom: false,
          preset_trunk: "direct",
          base_trunk: "direct",
          trunk_customized: false,
          activation: "follow_trunk",
          temporary: false,
          target_mode: "direct",
          egress_id: "direct",
          card_egress_id: "apple",
          state: "normal",
          data_path: "native",
        },
        {
          id: "steam",
          display_name: "Steam 下载与商店",
          is_custom: false,
          preset_trunk: "direct",
          base_trunk: "direct",
          trunk_customized: false,
          activation: "temporary",
          temporary: true,
          expires_at: expUnix,
          remaining_seconds: 5400,
          egress_id: "steam",
          card_egress_id: "steam",
          target_mode: "region",
          manual_region_id: "japan",
          region_id: "japan",
          region_name: "🇯🇵 日本",
          node_name: "JP-TYO-01",
          rtt_ms: 52,
          state: "normal",
          data_path: "preferred",
        },
        {
          id: "youtube",
          display_name: "YouTube",
          is_custom: false,
          preset_trunk: "overseas",
          base_trunk: "overseas",
          trunk_customized: false,
          activation: "follow_trunk",
          temporary: false,
          target_mode: "auto",
          egress_id: "overseas",
          card_egress_id: "youtube",
          state: "normal",
          data_path: "preferred",
        },
        {
          id: "github",
          display_name: "GitHub",
          is_custom: false,
          preset_trunk: "overseas",
          base_trunk: "overseas",
          trunk_customized: false,
          activation: "follow_trunk",
          temporary: false,
          target_mode: "auto",
          egress_id: "overseas",
          card_egress_id: "github",
          state: "normal",
          data_path: "preferred",
        },
      ],
      business_groups: [],
      selection: { automatic_egress_ids: ["overseas", "gemini", "openai", "claude", "netflix"] },
      available_regions: [
        { id: "hong_kong", name: "🇭🇰 香港", available_count: 8 },
        { id: "singapore", name: "🇸🇬 新加坡", available_count: 6 },
        { id: "japan", name: "🇯🇵 日本", available_count: 6 },
        { id: "united_states", name: "🇺🇸 美国", available_count: 4 },
      ],
      policy_summary: {
        revision: "a".repeat(64),
        providers: [
          {
            id: "carrier-alpha",
            section: "carrier_alpha",
            display_name: "Alpha Carrier · 主力一号线",
            enabled: true,
            role: "primary",
            billing: "subscription",
          },
          {
            id: "carrier-backup",
            section: "carrier_backup",
            display_name: "Reserve Transit · 按量灾备包",
            enabled: true,
            role: "reserve",
            billing: "buyout",
          },
        ],
        egresses: [
          { id: "overseas", display_name: "海外加速", enabled: true, mode: "automatic", region_ids: [] },
          { id: "gemini", display_name: "Gemini", enabled: true, mode: "automatic", region_ids: [] },
        ],
        services: [],
        business_groups: [],
        routing_rules: policy.routing_rules,
        automation: policy.automation,
      },
      traffic: {
        download_bps: s.dlBps,
        upload_bps: s.ulBps,
        download_bytes: 184_320_000_000,
        upload_bytes: 32_768_000_000,
      },
      quotas: [
        {
          provider: "carrier-alpha",
          provider_name: "Alpha Carrier · 主力一号线",
          remaining_bytes: 380 * 1024 * 1024 * 1024,
          total_bytes: 500 * 1024 * 1024 * 1024,
        },
        {
          provider: "carrier-beta",
          provider_name: "Beta Line · 双线二号包",
          remaining_bytes: 68 * 1024 * 1024 * 1024,
          total_bytes: 400 * 1024 * 1024 * 1024,
        },
        {
          provider: "carrier-backup",
          provider_name: "Reserve Transit · 按量灾备包",
          remaining_bytes: 192 * 1024 * 1024 * 1024,
          total_bytes: 200 * 1024 * 1024 * 1024,
        },
      ],
    };

    await app.heartbeat(
      new Headers({ authorization: `Bearer ${devToken}` }),
      hb,
    );

    // Populate multi-point trend history so sparklines, area charts, RTT bar charts & pulse strips render richly
    await store.heartbeat(DEV_SEED_IDENTITY.subject, s.id, (_cat, old) => {
      if (!old) return { result: false };
      const nowMs = Date.now();
      const trend = Array.from({ length: 40 }, (_, idx) => {
        const wave = Math.sin(idx * 0.55) * 0.35 + 0.75;
        return {
          at: new Date(nowMs - (39 - idx) * 600_000).toISOString(),
          download_bps: Math.round(s.dlBps * wave + (idx % 4) * 120_000),
          upload_bps: Math.round(s.ulBps * (0.6 + (idx % 3) * 0.25)),
          rtt_ms: Math.max(18, Math.round(s.baseRtt + Math.cos(idx * 0.7) * 14)),
        };
      });
      return {
        result: true,
        snapshot: {
          ...old,
          trend,
        },
      };
    });
  }

  await app.createMobileBundle(authHeaders, {
    name: "主力随身设备",
    tier: "important",
    reserved_ips: 2,
    grants: ["carrier-alpha", "carrier-backup"],
    provider_roles: {
      "carrier-alpha": "primary",
      "carrier-backup": "reserve",
    },
    provider_delivery: "proxy_url",
    bypass_ssids: ["OPL-Home-5G", "OPL-Office"],
  });

  await app.createMobileBundle(authHeaders, {
    name: "轻量备用平板",
    reserved_ips: 1,
    grants: ["carrier-beta"],
    provider_roles: {
      "carrier-beta": "primary",
    },
    provider_delivery: "proxy_url",
  });

  await store.change(DEV_SEED_IDENTITY.subject, (cat) => {
    for (const site of Object.values(cat.sites)) {
      delete site.burst_until;
    }
    return { result: true, write: true };
  });

  return app;
}
