import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { Readable } from "node:stream";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { CloudApp } from "../src/app.js";
import { assertDevSeedAllowed, createDevSeededApp } from "../src/dev-seed.js";
import {
  createCloudServer,
  installGracefulShutdown,
  type RouteErrorLogEntry,
} from "../src/server.js";
import { SqliteStore } from "../src/store.js";
import {
  aggregateSourceQuotas,
  classifySite,
  deriveSlugId,
  evaluateSiteSync,
  formatDataPath,
  formatDeviceClass,
  formatDurationSeconds,
  formatMode,
  formatQualification,
  formatRegionName,
  formatRouteState,
  formatRuleKind,
  formatSiteOptionLabel,
  formatUserAgent,
  formatUserMode,
  isActiveVisibleSite,
  isMobileSite,
  sanitizeNodeName,
  shouldShowSiteId,
  siteHealthLabel,
} from "../src/web/api.js";
import { MemoryStore, admin, fleetPolicyInput, heartbeat } from "./helpers.js";

async function dispatchSyntheticRequest(
  server: ReturnType<typeof createCloudServer>,
  method: string,
  url: string,
  headers: Record<string, string> = { host: "localhost" },
) {
  const reqStream = Object.assign(Readable.from([]), {
    method,
    url,
    headers,
  });
  let statusCode = 0;
  const respHeaders = new Map<string, string>();
  const chunks: Buffer[] = [];
  await new Promise<void>((resolve) => {
    const mockRes = {
      headersSent: false,
      destroyed: false,
      setHeader(k: string, v: string) {
        respHeaders.set(k.toLowerCase(), String(v));
      },
      writeHead(code: number, hdrs: Record<string, string | string[]> = {}) {
        statusCode = code;
        this.headersSent = true;
        for (const [k, v] of Object.entries(hdrs)) {
          respHeaders.set(k.toLowerCase(), Array.isArray(v) ? v.join("; ") : String(v));
        }
      },
      end(body?: Buffer | string) {
        if (body) {
          chunks.push(Buffer.isBuffer(body) ? body : Buffer.from(body));
        }
        resolve();
      },
    };
    server.emit("request", reqStream as never, mockRes as never);
  });
  return {
    status: statusCode,
    headers: respHeaders,
    rawBody: Buffer.concat(chunks),
    textBody: Buffer.concat(chunks).toString("utf8"),
  };
}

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

test("UniFi UX cognitive helpers: deriveSlugId, evaluateSiteSync, classifySite policy drift, and aggregateSourceQuotas + favicon serving", async () => {
  assert.equal(
    deriveSlugId(
      "狗狗加速.com",
      "https://sub.doggocloud.invalid/api/v1/client/subscribe?token=abc",
      [],
      { prefix: "sub" },
    ),
    "doggocloud",
  );
  assert.equal(
    deriveSlugId("mojie.net", "", [], { prefix: "sub" }),
    "mojie",
  );
  assert.equal(
    deriveSlugId("Kuromis 主力", "", ["kuromis"], { prefix: "sub" }),
    "kuromis-2",
  );
  assert.match(
    deriveSlugId("纯中文名称", "", [], { prefix: "card", allowUnderscore: false }),
    /^card-[0-9a-z]{4}$/,
  );

  const baseSite = {
    id: "home",
    name: "Home",
    revision: 3,
    grants: ["doggo"],
    pending_commands: [],
    command_receipts: [],
    token_active: true,
    online: true,
    snapshot: {
      last_seen_at: new Date().toISOString(),
      latest: {
        ...heartbeat,
        site_id: "home",
        mode: "netfleet",
        applied_revision: 3,
        applied_policy_revision: 5,
      },
      trend: [],
    },
  };
  const fleetPolicy5 = { ...fleetPolicyInput, revision: 5 };
  const synced = evaluateSiteSync(baseSite as never, fleetPolicy5 as never);
  assert.equal(synced.synced, true);
  assert.equal(synced.tone, "synced");
  assert.equal(synced.label, "已同步");
  assert.equal(synced.summary, "已对齐统一策略 v5");

  const fleetPolicy7 = { ...fleetPolicyInput, revision: 7 };
  const drifting = evaluateSiteSync(baseSite as never, fleetPolicy7 as never);
  assert.equal(drifting.synced, false);
  assert.equal(drifting.policySynced, false);
  assert.equal(drifting.tone, "pending");
  assert.equal(drifting.label, "策略同步中");
  assert.equal(drifting.summary, "统一策略 v5 → v7");

  const health = classifySite(baseSite as never, fleetPolicy7 as never);
  assert.equal(health.health, "attention");
  assert.equal(health.reasons.some((r) => r.includes("v5 → v7")), true);

  // Mobile device visibility & standby classification helpers
  assert.equal(formatDeviceClass("mobile"), "移动设备");
  assert.equal(formatDeviceClass("desktop"), "桌面端");
  assert.equal(formatDeviceClass("router"), "路由器网关");
  assert.equal(siteHealthLabel("standby"), "休眠中");

  const activeMobileSite = {
    ...baseSite,
    id: "iphone-1",
    name: "iPhone",
    device_class: "mobile" as const,
    online: true,
  };
  assert.equal(isMobileSite(activeMobileSite as never), true);
  assert.equal(isActiveVisibleSite(activeMobileSite as never), true);
  assert.equal(
    classifySite(activeMobileSite as never, fleetPolicy5 as never).health,
    "online",
  );

  const dormantMobileSite = {
    ...activeMobileSite,
    online: false,
  };
  assert.equal(isActiveVisibleSite(dormantMobileSite as never), false);
  const dormantHealth = classifySite(dormantMobileSite as never, fleetPolicy5 as never);
  assert.equal(dormantHealth.health, "standby");
  assert.equal(
    evaluateSiteSync(dormantMobileSite as never, fleetPolicy5 as never).label,
    "按需同步",
  );
  assert.equal(
    evaluateSiteSync(dormantMobileSite as never, fleetPolicy7 as never).label,
    "待下次使用同步",
  );

  const neverSeenMobileSite = {
    ...dormantMobileSite,
    snapshot: null,
  };
  assert.equal(isActiveVisibleSite(neverSeenMobileSite as never), false);
  assert.equal(
    classifySite(neverSeenMobileSite as never, fleetPolicy5 as never).health,
    "standby",
  );
  assert.equal(
    evaluateSiteSync(neverSeenMobileSite as never, fleetPolicy5 as never).label,
    "待首次使用",
  );

  const offlineRouterSite = {
    ...baseSite,
    device_class: "router" as const,
    online: false,
  };
  assert.equal(isActiveVisibleSite(offlineRouterSite as never), true);
  assert.equal(
    classifySite(offlineRouterSite as never, fleetPolicy5 as never).health,
    "offline",
  );

  const olderSite = {
    ...baseSite,
    id: "lab",
    name: "Lab",
    snapshot: {
      last_seen_at: new Date(Date.now() - 60_000).toISOString(),
      latest: {
        ...heartbeat,
        site_id: "lab",
        quotas: [
          {
            provider: "doggo",
            provider_name: "狗狗加速.com",
            remaining_bytes: 200 * 1024 ** 3,
            total_bytes: 500 * 1024 ** 3,
          },
        ],
      },
      trend: [],
    },
  };
  const newerSite = {
    ...baseSite,
    id: "home",
    name: "Home",
    snapshot: {
      last_seen_at: new Date().toISOString(),
      latest: {
        ...heartbeat,
        site_id: "home",
        quotas: [
          {
            provider: "doggo",
            provider_name: "狗狗加速.com",
            remaining_bytes: 180 * 1024 ** 3,
            total_bytes: 500 * 1024 ** 3,
          },
        ],
      },
      trend: [],
    },
  };
  const quotas = aggregateSourceQuotas(
    [{ id: "doggo", name: "狗狗加速.com", fingerprint: "fp1" }] as never,
    [olderSite, newerSite] as never,
  );
  const doggoQuota = quotas.get("doggo");
  assert.ok(doggoQuota);
  assert.equal(doggoQuota.reportedBySiteName, "Home");
  assert.equal(doggoQuota.remaining_bytes, 180 * 1024 ** 3);
  assert.equal(doggoQuota.total_bytes, 500 * 1024 ** 3);

  const server = createCloudServer(new CloudApp(new MemoryStore(), admin));
  const favGet = await dispatchSyntheticRequest(server, "GET", "/favicon.svg");
  assert.equal(favGet.status, 200);
  assert.match(favGet.headers.get("content-type") ?? "", /image\/svg\+xml/);
  assert.match(
    favGet.headers.get("content-security-policy") ?? "",
    /img-src 'self' data:/,
  );
  assert.match(favGet.textBody, /<svg/);
  const favEtag = favGet.headers.get("etag");
  assert.ok(favEtag, "Static SVG asset must emit ETag");
  assert.match(favGet.headers.get("cache-control") ?? "", /max-age=86400/);
  const fav304 = await dispatchSyntheticRequest(server, "GET", "/favicon.svg", {
    "if-none-match": favEtag,
  });
  assert.equal(fav304.status, 304);
  assert.equal(fav304.rawBody.byteLength, 0);

  const rootGet = await dispatchSyntheticRequest(server, "GET", "/");
  assert.equal(rootGet.status, 200);
  assert.equal(rootGet.headers.get("cache-control"), "no-cache");
  assert.equal(
    /<script\s+src="\/theme-boot\.js"/i.test(rootGet.textBody),
    false,
    "Built index.html must inline theme-boot.js",
  );
  const inlineMatch = rootGet.textBody.match(/<script(?![^>]*\bsrc\b)[^>]*>([\s\S]*?)<\/script>/i);
  assert.ok(inlineMatch && inlineMatch[1], "Built index.html must include inline theme-boot script");
  const expectedSha = `'sha256-${createHash("sha256").update(inlineMatch[1], "utf8").digest("base64")}'`;
  assert.ok(
    (rootGet.headers.get("content-security-policy") ?? "").includes(`script-src 'self' ${expectedSha}`),
    `Expected CSP script-src inline hash ${expectedSha}`,
  );
  const rootEtag = rootGet.headers.get("etag");
  assert.ok(rootEtag);
  const root304 = await dispatchSyntheticRequest(server, "GET", "/", {
    "if-none-match": rootEtag,
  });
  assert.equal(root304.status, 304);
});

test("createCloudServer enforces socket timeouts, HEAD probes, real /readyz store checks, graceful shutdown, and redacted error logs", async () => {
  const store = new MemoryStore();
  const app = new CloudApp(store, admin);
  const loggedErrors: RouteErrorLogEntry[] = [];
  const server = createCloudServer(app, {
    onError: (entry) => loggedErrors.push(entry),
  });

  assert.equal(server.headersTimeout, 15_000);
  assert.equal(server.requestTimeout, 30_000);
  assert.equal(server.keepAliveTimeout, 5_000);

  // HEAD /favicon.svg returns headers with content-length > 0 and empty body
  const headFav = await dispatchSyntheticRequest(server, "HEAD", "/favicon.svg");
  assert.equal(headFav.status, 200);
  assert.ok(Number(headFav.headers.get("content-length") ?? "0") > 50);
  assert.equal(headFav.rawBody.byteLength, 0);

  // HEAD & GET on /healthz and /readyz when store is healthy
  const headReady = await dispatchSyntheticRequest(server, "HEAD", "/readyz");
  assert.equal(headReady.status, 200);
  assert.equal(headReady.rawBody.byteLength, 0);

  const getReady = await dispatchSyntheticRequest(server, "GET", "/readyz");
  assert.equal(getReady.status, 200);
  assert.deepEqual(JSON.parse(getReady.textBody), { status: "ok" });

  // When store probe fails, /readyz flips to 503 unavailable while /healthz stays 200
  store.healthy = false;
  const unhealthyReady = await dispatchSyntheticRequest(server, "GET", "/readyz");
  assert.equal(unhealthyReady.status, 503);
  assert.deepEqual(JSON.parse(unhealthyReady.textBody), { status: "unavailable" });
  const headUnhealthy = await dispatchSyntheticRequest(server, "HEAD", "/readyz");
  assert.equal(headUnhealthy.status, 503);
  assert.equal(headUnhealthy.rawBody.byteLength, 0);

  const liveness = await dispatchSyntheticRequest(server, "GET", "/healthz");
  assert.equal(liveness.status, 200);
  store.healthy = true;

  // Unhandled route exception redacts 43-char mobile token and strips query string
  const origMobileProfile = app.mobileProfile.bind(app);
  app.mobileProfile = async () => {
    const boom = Object.assign(new TypeError("sensitive upstream URL https://secret.example"), {
      code: "ERR_TEST_BOOM",
    });
    throw boom;
  };
  const secretToken = "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-abcde";
  const errRes = await dispatchSyntheticRequest(
    server,
    "GET",
    `/api/v1/mobile/${secretToken}/NetFleet-vip.yaml?target=stash&secret=topsecret`,
  );
  app.mobileProfile = origMobileProfile;
  assert.equal(errRes.status, 503);
  assert.deepEqual(JSON.parse(errRes.textBody), { error: "service_unavailable" });
  assert.equal(loggedErrors.length, 1);
  assert.deepEqual(loggedErrors[0], {
    method: "GET",
    route: "/api/v1/mobile/[REDACTED]/NetFleet-vip.yaml",
    error_name: "TypeError",
    error_code: "ERR_TEST_BOOM",
  });
  assert.equal(JSON.stringify(loggedErrors).includes(secretToken), false);
  assert.equal(JSON.stringify(loggedErrors).includes("topsecret"), false);

  // Graceful shutdown drains server, closes store, and invokes onExit(0) idempotently
  const exitCodes: number[] = [];
  const lifecycle = installGracefulShutdown(server, app, {
    drainTimeoutMs: 50,
    registerSignals: false,
    onExit: (code) => exitCodes.push(code),
  });
  await Promise.all([lifecycle.shutdown(), lifecycle.shutdown()]);
  assert.equal(store.closed, true);
  assert.deepEqual(exitCodes, [0]);
  lifecycle.dispose();
});

test("assertDevSeedAllowed and createDevSeededApp enforce fail-closed non-production loopback guardrails", async () => {
  assert.throws(
    () => assertDevSeedAllowed({}, "127.0.0.1"),
    /dev_seed_disabled/,
  );
  assert.throws(
    () =>
      assertDevSeedAllowed(
        { OPL_NETFLEET_DEV_SEED: "1", NODE_ENV: "production" },
        "127.0.0.1",
      ),
    /dev_seed_forbidden_in_production/,
  );
  assert.throws(
    () =>
      assertDevSeedAllowed(
        { OPL_NETFLEET_DEV_SEED: "1", K_SERVICE: "netfleet-cloud" },
        "127.0.0.1",
      ),
    /dev_seed_forbidden_in_production/,
  );
  assert.throws(
    () =>
      assertDevSeedAllowed(
        { OPL_NETFLEET_DEV_SEED: "1", NODE_ENV: "development" },
        "0.0.0.0",
      ),
    /dev_seed_requires_loopback_host/,
  );

  const sqlite = new SqliteStore(":memory:");
  const envCopy: NodeJS.ProcessEnv = {
    OPL_NETFLEET_DEV_SEED: "1",
    NODE_ENV: "development",
  };
  try {
    const devApp = await createDevSeededApp(sqlite, envCopy, "127.0.0.1");
    const overview = await devApp.overview(
      new Headers({ authorization: "Bearer dev-seed-token" }),
    );
    assert.equal(overview.status, 200);
    const sites = (
      overview.body as {
        sites: Array<{
          id: string;
          burst_active?: boolean;
          snapshot?: { trend?: unknown[] };
        }>;
      }
    ).sites;
    assert.equal(sites.length, 3);
    assert.equal(sites.every((s) => !s.burst_active), true);
    assert.equal(sites.every((s) => s.snapshot?.trend?.length === 40), true);
    const bundles = await devApp.listMobileBundles(
      new Headers({ authorization: "Bearer dev-seed-token" }),
    );
    assert.equal(bundles.status, 200);
    assert.equal(
      ((bundles.body as { mobile_bundles: unknown[] }).mobile_bundles).length,
      2,
    );

    process.env.OPL_NETFLEET_DEV_SEED = "1";
    const devServer = createCloudServer(devApp);
    const loginRes = await dispatchSyntheticRequest(
      devServer,
      "GET",
      "/api/v1/auth/oidc/login?return_to=%2F%23%2Fpolicy",
      { host: "127.0.0.1:8788" },
    );
    assert.equal(loginRes.status, 302);
    assert.equal(loginRes.headers.get("location"), "/#/policy");
    assert.match(
      loginRes.headers.get("set-cookie") ?? "",
      /^opl_netfleet_session=[^;]+/,
    );

    const evilRedirect = await dispatchSyntheticRequest(
      devServer,
      "GET",
      "/api/v1/auth/oidc/login?return_to=%2F%2Fevil.example",
      { host: "127.0.0.1:8788" },
    );
    assert.equal(evilRedirect.status, 302);
    assert.equal(evilRedirect.headers.get("location"), "/");
  } finally {
    delete process.env.OPL_NETFLEET_DEV_SEED;
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    sqlite.close();
  }
});

test("web CSS @layer cascade architecture and modular controller boundaries stay enforced", () => {
  const cloudRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  const webRoot = path.join(cloudRoot, "src/web");
  const stylesDir = path.join(webRoot, "styles");

  const styleEntry = readFileSync(path.join(webRoot, "style.css"), "utf8");
  assert.match(
    styleEntry,
    /^@layer tokens, base, primitives, shell, views, dialogs;/m,
    "style.css must declare explicit @layer cascade order up front",
  );

  const importedFiles = [...styleEntry.matchAll(/@import\s+"\.\/styles\/([^"]+\.css)";/g)].map(
    (m) => m[1],
  );
  assert.ok(importedFiles.length >= 9, "style.css must import modular CSS shards");

  const diskFiles = readdirSync(stylesDir)
    .filter((f) => f.endsWith(".css"))
    .sort();
  assert.deepEqual(
    [...importedFiles].sort(),
    diskFiles,
    "every CSS shard in src/web/styles/ must be explicitly imported in style.css (no orphaned stylesheets)",
  );

  for (const file of diskFiles) {
    const raw = readFileSync(path.join(stylesDir, file), "utf8");
    const lineCount = raw.split("\n").length;
    assert.ok(
      lineCount <= 620,
      `${file} grew to ${lineCount} lines (keep single-responsibility CSS shards <= 620 lines)`,
    );
    assert.match(
      raw,
      /@layer\s+(tokens|base|primitives|shell|views|dialogs)\s*\{/,
      `${file} must wrap rules inside an explicit @layer block`,
    );
    const stripped = raw
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .trim();
    assert.match(
      stripped,
      /^@layer\s+(tokens|base|primitives|shell|views|dialogs)\s*\{[\s\S]*\}$/,
      `${file} must not leak unlayered top-level CSS rules`,
    );
  }

  const appLines = readFileSync(path.join(webRoot, "App.tsx"), "utf8").split("\n").length;
  assert.ok(
    appLines <= 380,
    `App.tsx grew to ${appLines} lines (keep controller shell thin via src/web/hooks/*)`,
  );

  const heartbeatLines = readFileSync(path.join(cloudRoot, "src/heartbeat.ts"), "utf8").split("\n").length;
  assert.ok(
    heartbeatLines <= 60,
    `heartbeat.ts grew to ${heartbeatLines} lines (keep heartbeat.ts as a thin barrel over src/heartbeat/*)`,
  );
});
