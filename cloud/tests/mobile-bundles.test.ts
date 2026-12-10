import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { CloudApp } from "../src/app.js";
import type { Subscription } from "../src/contracts.js";
import { sha256 } from "../src/crypto.js";
import { ProviderProxyCache, parseClashYaml } from "../src/mobile-compiler.js";
import { sanitizeUpstreamProviderPayload } from "../src/mobile/provider-sanitizer.js";
import { RuleBundleRegistry } from "../src/rule-bundle.js";
import { createCloudServer } from "../src/server.js";
import { FirestoreStore, SqliteStore } from "../src/store.js";
import {
  formatMobileProfileSlug,
  formatMobileProfileTitle,
  formatMobileTopologySummary,
  suggestDefaultMobileBundleName,
} from "../src/web/api.js";
import { FakeFirestore, identity } from "./helpers.js";

test("Concurrent IP seat ledger and selective Stash mobile bundles enforce 409 limits, dual-account node/DNS sanitization, and 403 isolation", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-mobile-"));
  const masterPath = path.join(dir, "master.key");
  const sessionPath = path.join(dir, "session.key");
  writeFileSync(masterPath, Buffer.alloc(32, 0x33));
  writeFileSync(sessionPath, Buffer.alloc(32, 0x44));
  process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE = masterPath;
  process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE = sessionPath;

  const registry = new RuleBundleRegistry("", "", false);
  const cnDomainMrs = Buffer.from("MRS_CN_DOMAIN_FIXTURE");
  registry.registerBundle(
    JSON.stringify({
      schema: "opl-netfleet-rule-bundle.v1",
      bundle_version: "2026.12.07.1",
      payloads: {
        rulesets_lock: {
          rulesets: [
            {
              id: "cn-domain",
              url: "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/4d065eb9/geo/geosite/cn.mrs",
              size_bytes: cnDomainMrs.length,
              sha256: sha256(cnDomainMrs),
            },
          ],
        },
      },
    }),
    "sig-mobile-test",
  );
  registry.registerRuleset("cn-domain", cnDomainMrs);

  const realFetch = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.href
          : input.url;
    if (url === "https://upstream.example.invalid/doggo-hotmail") {
      return new Response(
        [
          "hy2-common: &hy2_base",
          "  type: hysteria2",
          "  skip-cert-verify: true",
          "proxies:",
          "- name: 剩余流量：888 GB",
          "  type: ss",
          "  server: 127.0.0.1",
          "  port: 1",
          "  cipher: aes-256-gcm",
          '  password: "x"',
          "- name: 🇭🇰 香港 IEPL 01",
          "  <<: *hy2_base",
          "  server: shared.doggodns.example",
          '  ports: "30000-50000"',
          '  password: "123456"',
          "  alpn:",
          "  - h3",
          '  Up: "50 Mbps"',
          '  DOWN: "200 Mbps"',
          "- name: 🇯🇵 日本 01",
          "  type: ss",
          "  server: jp-hotmail.doggodns.example",
          "  port: 8388",
          "  cipher: aes-256-gcm",
          '  password: "p1"',
          "dns:",
          "  proxy-server-nameserver:",
          "  - 127.0.0.1:53",
          "  - https://doh.doggo.example/hotmail-token",
        ].join("\n"),
        {
          status: 200,
          headers: {
            "subscription-userinfo":
              "upload=100; download=200; total=10000; expire=1893456000",
          },
        },
      );
    }
    if (url === "https://upstream.example.invalid/doggo-gmail") {
      return new Response(
        [
          "proxies:",
          '  - { name: "套餐到期：2027-12-31", type: ss, server: localhost, port: 443, cipher: aes-256-gcm, password: "x" }',
          '  - { name: "🇭🇰 香港 IEPL 01", type: hysteria2, server: shared.doggodns.example, port: 443, password: "654321", up: "30 Mbps", down: "100 Mbps" }',
          '  - { name: "🇸🇬 新加坡 01", type: ss, server: sg-gmail.doggodns.example, port: 8388, cipher: aes-256-gcm, password: "p2" }',
          "dns:",
          "  proxy-server-nameserver-policy:",
          '    "+.doggodns.example": "https://doh.doggo.example/gmail-token"',
        ].join("\n"),
        { status: 200 },
      );
    }
    if (url === "https://upstream.example.invalid/mojie") {
      return new Response(
        [
          "proxies:",
          '  - { name: "🇺🇸 美国 按量 01", type: trojan, server: us1.mojie.example, port: 443, password: "mj" }',
        ].join("\n"),
        {
          status: 200,
          headers: {
            "subscription-userinfo": "upload=10; download=20; total=50000",
          },
        },
      );
    }
    return realFetch(input as never, init);
  }) as typeof fetch;

  const store = new SqliteStore(path.join(dir, "mobile.sqlite"));
  const fsDb = new FakeFirestore();
  const fsStore = new FirestoreStore(fsDb as never);
  const httpApp = new CloudApp(
    store,
    { authenticate: async (tok) => (tok === "owner-43" ? identity : null) },
    registry,
  );
  const server = createCloudServer(httpApp);

  try {
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    const addr = server.address();
    assert.ok(addr && typeof addr !== "string");
    const origin = `http://127.0.0.1:${addr.port}`;
    const req = (
      route: string,
      opts: { method?: string; token?: string; body?: unknown } = {},
    ) =>
      realFetch(origin + route, {
        method: opts.method ?? "GET",
        headers: {
          ...(opts.token ? { authorization: `Bearer ${opts.token}` } : {}),
          ...(opts.body !== undefined
            ? { "content-type": "application/json" }
            : {}),
        },
        ...(opts.body !== undefined ? { body: JSON.stringify(opts.body) } : {}),
      });

    await fsStore.change("43", (cat) => {
      cat.mobile_bundles = {
        "vip-fs": {
          id: "vip-fs",
          name: "VIP FS",
          owner: "43",
          tier: "important",
          reserved_ips: 1,
          grants: ["mojie"],
          provider_roles: { mojie: "primary" },
          provider_delivery: "proxy_url",
          revision: 1,
          token_hash: sha256("fs-bundle-tok"),
          created_at: "2026-12-07T00:00:00Z",
          updated_at: "2026-12-07T00:00:00Z",
        },
      };
      return { result: true, write: true };
    });
    assert.deepEqual(
      await fsStore.resolveBundleToken(sha256("fs-bundle-tok")),
      {
        owner: "43",
        bundle_id: "vip-fs",
      },
    );
    assert.equal(
      (await fsStore.bundleContext("43", "vip-fs")).bundle?.name,
      "VIP FS",
    );

    for (const sub of [
      {
        id: "kuromis",
        name: "kuromis",
        url: "https://upstream.example.invalid/kuromis",
        max_concurrent_ips: 2,
        billing: "subscription",
      },
      {
        id: "doggo",
        name: "狗狗加速.com",
        alias: "Hotmail账户",
        url: "https://upstream.example.invalid/doggo-hotmail",
        max_concurrent_ips: 5,
        billing: "subscription",
      },
      {
        id: "doggo_gmail",
        name: "狗狗加速.com",
        alias: "Gmail账户",
        url: "https://upstream.example.invalid/doggo-gmail",
        max_concurrent_ips: 5,
        billing: "subscription",
      },
      {
        id: "mojie",
        name: "mojie.net",
        url: "https://upstream.example.invalid/mojie",
        billing: "buyout",
      },
    ]) {
      const r = await req("/api/v1/subscriptions", {
        method: "POST",
        token: "owner-43",
        body: sub,
      });
      assert.equal(r.status, 201);
    }

    for (const [id, name, grants] of [
      ["home", "Home", ["kuromis", "doggo", "doggo_gmail", "mojie"]],
      ["lab", "Lab", ["kuromis", "doggo", "doggo_gmail", "mojie"]],
      ["hospital", "Hospital", ["doggo", "doggo_gmail", "mojie"]],
    ] as const) {
      assert.equal(
        (
          await req("/api/v1/sites", {
            method: "POST",
            token: "owner-43",
            body: { id, name },
          })
        ).status,
        201,
      );
      assert.equal(
        (
          await req(`/api/v1/sites/${id}/grants`, {
            method: "PUT",
            token: "owner-43",
            body: { subscription_ids: [...grants] },
          })
        ).status,
        200,
      );
    }

    const overSite = await req("/api/v1/sites/hospital/grants", {
      method: "PUT",
      token: "owner-43",
      body: { subscription_ids: ["kuromis", "doggo", "doggo_gmail", "mojie"] },
    });
    assert.equal(overSite.status, 409);
    const overSiteJson = (await overSite.json()) as {
      error: string;
      subscription_id: string;
      max_concurrent_ips: number;
      allocated_ips: number;
    };
    assert.equal(overSiteJson.error, "subscription_ip_limit_exceeded");
    assert.equal(overSiteJson.subscription_id, "kuromis");
    assert.equal(overSiteJson.max_concurrent_ips, 2);
    assert.equal(overSiteJson.allocated_ips, 3);

    const shrinkDoggo = await req("/api/v1/subscriptions/doggo", {
      method: "PUT",
      token: "owner-43",
      body: {
        name: "狗狗加速.com",
        alias: "Hotmail账户",
        max_concurrent_ips: 2,
        billing: "subscription",
      },
    });
    assert.equal(shrinkDoggo.status, 409);

    const overBundle = await req("/api/v1/mobile-bundles", {
      method: "POST",
      token: "owner-43",
      body: {
        id: "bad-bundle",
        name: "Illegal All-4 Bundle",
        reserved_ips: 1,
        grants: ["kuromis", "doggo", "mojie"],
      },
    });
    assert.equal(overBundle.status, 409);

    const vipRes = await req("/api/v1/mobile-bundles", {
      method: "POST",
      token: "owner-43",
      body: {
        id: "vip-mobile",
        name: "重要设备",
        reserved_ips: 1,
        grants: ["doggo", "doggo_gmail", "mojie"],
        provider_roles: {
          doggo: "primary",
          doggo_gmail: "primary",
          mojie: "reserve",
        },
        provider_delivery: "proxy_url",
        bypass_ssids: ["OPL-Home-5G", "OPL-Lab"],
      },
    });
    assert.equal(vipRes.status, 201);
    const vipCreated = (await vipRes.json()) as {
      bundle: {
        id: string;
        token_active: boolean;
        tier?: string;
        grants: string[];
        provider_roles: Record<string, "primary" | "reserve">;
      };
      bundle_token: string;
    };
    assert.equal(vipCreated.bundle.id, "vip-mobile");
    assert.equal(vipCreated.bundle.tier, undefined);
    assert.equal(formatMobileTopologySummary(vipCreated.bundle), "2 主用 + 1 灾备");
    assert.equal(vipCreated.bundle.token_active, true);
    assert.match(vipCreated.bundle_token, /^[A-Za-z0-9_-]{43}$/);

    const subList = (await (
      await req("/api/v1/subscriptions", { token: "owner-43" })
    ).json()) as {
      subscriptions: Array<{
        id: string;
        allocated_ips: number;
        remaining_ips: number | null;
      }>;
    };
    assert.equal(
      subList.subscriptions.find((s) => s.id === "kuromis")?.remaining_ips,
      0,
    );
    assert.equal(
      subList.subscriptions.find((s) => s.id === "doggo")?.allocated_ips,
      4,
    );
    assert.equal(
      subList.subscriptions.find((s) => s.id === "doggo")?.remaining_ips,
      1,
    );
    assert.equal(
      subList.subscriptions.find((s) => s.id === "mojie")?.remaining_ips,
      null,
    );

    assert.equal(formatMobileProfileSlug("vip-mobile"), "NetFleet-vip");
    assert.equal(formatMobileProfileTitle("重要设备"), "NetFleet · 重要设备");
    assert.equal(
      formatMobileProfileTitle("NetFleet · 重要设备"),
      "NetFleet · 重要设备",
    );
    assert.equal(
      suggestDefaultMobileBundleName([{ name: "NetFleet Mobile" }]),
      "NetFleet Mobile 2",
    );
    const vipHeadResp = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/NetFleet-vip.yaml`,
      { method: "HEAD" },
    );
    assert.equal(vipHeadResp.status, 200);
    assert.equal(
      vipHeadResp.headers.get("profile-title"),
      `base64:${Buffer.from("NetFleet · 重要设备", "utf8").toString("base64")}`,
    );
    assert.match(
      vipHeadResp.headers.get("content-disposition") ?? "",
      /filename="NetFleet-vip\.yaml"/,
    );
    assert.match(
      vipHeadResp.headers.get("content-disposition") ?? "",
      /filename\*=UTF-8''NetFleet/,
    );
    const vipStashResp = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/NetFleet-vip.yaml`,
    );
    assert.equal(vipStashResp.status, 200);
    assert.equal(
      (await req(`/api/v1/mobile/${vipCreated.bundle_token}/stash.yaml`)).status,
      200,
    );
    const vipStashText = await vipStashResp.text();
    assert.match(
      vipStashText,
      /^#SUBSCRIBED http:\/\/127\.0\.0\.1:\d+\/api\/v1\/mobile\/.+\/NetFleet-vip\.yaml\n/,
    );
    assert.equal(vipStashText.includes("upstream.example.invalid"), false);
    assert.equal(vipStashText.includes("kuromis"), false);
    const vipDoc = parseClashYaml(vipStashText) as Record<string, unknown>;
    const vipGroups = vipDoc["proxy-groups"] as Array<Record<string, unknown>>;
    const primarySmart = vipGroups.find((g) => g.name === "⚡ 主力自动");
    const reserveLazy = vipGroups.find((g) => g.name === "🛟 灾备自动");
    const failoverGrp = vipGroups.find((g) => g.name === "🛡️ 自动主备");
    const ssidGrp = vipGroups.find((g) => g.name === "🏠 场景路由");
    assert.equal(primarySmart?.type, "smart");
    assert.deepEqual(primarySmart?.use, ["doggo", "doggo_gmail"]);
    assert.equal(reserveLazy?.type, "url-test");
    assert.equal(reserveLazy?.lazy, true);
    assert.equal(reserveLazy?.hidden, true);
    assert.deepEqual(reserveLazy?.use, ["mojie"]);
    assert.equal(failoverGrp?.type, "fallback");
    assert.equal(failoverGrp?.lazy, true);
    assert.equal(
      ssidGrp?.["ssid-policy"],
      "OPL-Home-5G:DIRECT,OPL-Lab:DIRECT,cellular:🛡️ 自动主备,default:🛡️ 自动主备",
    );

    const nsPolicy = (vipDoc.dns as Record<string, unknown>)[
      "nameserver-policy"
    ] as Record<string, unknown>;
    assert.equal(
      nsPolicy["jp-hotmail.doggodns.example"],
      "https://doh.doggo.example/hotmail-token",
    );
    assert.equal(
      nsPolicy["sg-gmail.doggodns.example"],
      "https://doh.doggo.example/gmail-token",
    );
    assert.equal(nsPolicy["shared.doggodns.example"], undefined);

    const kuromisForbidden = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/providers/kuromis.yaml`,
    );
    assert.equal(kuromisForbidden.status, 403);

    const doggoHotmailResp = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/providers/doggo.yaml`,
    );
    assert.equal(doggoHotmailResp.status, 200);
    assert.match(
      doggoHotmailResp.headers.get("subscription-userinfo") ?? "",
      /total=10000/,
    );
    // Also verify HEAD on provider and ruleset returns empty body + accurate content-length
    const doggoHead = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/providers/doggo.yaml`,
      { method: "HEAD" },
    );
    assert.equal(doggoHead.status, 200);
    assert.equal((await doggoHead.text()).length, 0);

    const doggoHotmailYaml = await doggoHotmailResp.text();
    const doggoGmailYaml = await (
      await req(
        `/api/v1/mobile/${vipCreated.bundle_token}/providers/doggo_gmail.yaml`,
      )
    ).text();
    assert.equal(doggoHotmailYaml.includes("剩余流量"), false);
    assert.equal(doggoHotmailYaml.includes("50 Mbps"), false);
    assert.equal(doggoGmailYaml.includes("套餐到期"), false);

    const pHotmail = (
      parseClashYaml(doggoHotmailYaml) as {
        proxies: Array<{ name: string; password: string }>;
      }
    ).proxies;
    const pGmail = (
      parseClashYaml(doggoGmailYaml) as {
        proxies: Array<{ name: string; password: string }>;
      }
    ).proxies;
    assert.equal(pHotmail.length, 2);
    assert.equal(pHotmail[0]?.name, "🇭🇰 香港 IEPL 01 · 狗狗加速·Hotmail");
    assert.equal(pGmail[0]?.name, "🇭🇰 香港 IEPL 01 · 狗狗加速·Gmail");
    assert.notEqual(pHotmail[0]?.name, pGmail[0]?.name);
    assert.equal(typeof pHotmail[0]?.password, "string");

    const mrsHead = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/rulesets/cn-domain.mrs`,
      { method: "HEAD" },
    );
    assert.equal(mrsHead.status, 200);
    assert.equal(
      Number(mrsHead.headers.get("content-length") ?? "0"),
      cnDomainMrs.byteLength,
    );
    const mrsResp = await req(
      `/api/v1/mobile/${vipCreated.bundle_token}/rulesets/cn-domain.mrs`,
    );
    assert.equal(mrsResp.status, 200);
    assert.deepEqual(Buffer.from(await mrsResp.arrayBuffer()), cnDomainMrs);

    const stdRes = await req("/api/v1/mobile-bundles", {
      method: "POST",
      token: "owner-43",
      body: {
        name: "普通设备",
        reserved_ips: 1,
        grants: ["mojie"],
      },
    });
    assert.equal(stdRes.status, 201);
    const stdCreated = (await stdRes.json()) as {
      bundle: {
        id: string;
        tier?: string;
        grants: string[];
        provider_roles: Record<string, "primary" | "reserve">;
      };
      bundle_token: string;
    };
    assert.match(stdCreated.bundle.id, /^netfleet-[0-9a-f]{8}$/);
    assert.equal(stdCreated.bundle.tier, undefined);
    assert.equal(formatMobileTopologySummary(stdCreated.bundle), "1 主用优选");
    const stdToken = stdCreated.bundle_token;
    const stdStash = await (
      await req(`/api/v1/mobile/${stdToken}/stash.yaml`)
    ).text();
    assert.equal(stdStash.includes("doggo"), false);
    assert.equal(stdStash.includes("kuromis"), false);
    assert.equal(stdStash.includes("🛟 灾备自动"), false);
    assert.equal(
      (await req(`/api/v1/mobile/${stdToken}/providers/doggo.yaml`)).status,
      403,
    );

    assert.equal(
      (
        await req("/api/v1/mobile-bundles/vip-mobile/token", {
          method: "DELETE",
          token: "owner-43",
        })
      ).status,
      200,
    );
    assert.equal(
      (await req(`/api/v1/mobile/${vipCreated.bundle_token}/stash.yaml`)).status,
      401,
    );
    const afterRevoke = (await (
      await req("/api/v1/subscriptions", { token: "owner-43" })
    ).json()) as {
      subscriptions: Array<{ id: string; allocated_ips: number }>;
    };
    assert.equal(
      afterRevoke.subscriptions.find((s) => s.id === "doggo")?.allocated_ips,
      3,
    );
  } finally {
    globalThis.fetch = realFetch;
    await new Promise<void>((resolve) => server.close(() => resolve()));
    store.close();
    delete process.env.OPL_NETFLEET_CLOUD_MASTER_KEY_FILE;
    delete process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE;
    rmSync(dir, { recursive: true, force: true });
  }
});

test("ProviderProxyCache deduplicates concurrent upstream fetches via Singleflight and aborts >3 MiB streaming responses mid-stream", async () => {
  const realFetch = globalThis.fetch;
  let fetchCalls = 0;
  let oversizedChunksPulled = 0;

  const subOk: Subscription = {
    id: "sf-carrier",
    name: "Singleflight Carrier",
    owner: "43",
    fingerprint: "fp-sf-123456",
    envelope: "env",
  };
  const subBig: Subscription = {
    id: "big-carrier",
    name: "Oversized Carrier",
    owner: "43",
    fingerprint: "fp-big-12345",
    envelope: "env",
  };

  try {
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url =
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (url === "https://upstream.example.invalid/sf") {
        fetchCalls += 1;
        await new Promise((resolve) => setTimeout(resolve, 30));
        return new Response(
          [
            "proxies:",
            '  - { name: "🇸🇬 SG 01", type: trojan, server: sg1.sf.example, port: 443, password: "ok" }',
          ].join("\n"),
          { status: 200 },
        );
      }
      if (url === "https://upstream.example.invalid/huge-stream") {
        const chunk = new Uint8Array(512 * 1024).fill(0x41); // 512 KiB per chunk, no Content-Length
        const stream = new ReadableStream<Uint8Array>({
          pull(controller) {
            oversizedChunksPulled += 1;
            controller.enqueue(chunk);
          },
        });
        return new Response(stream, { status: 200 });
      }
      return new Response("not_found", { status: 404 });
    }) as typeof fetch;

    const cache = new ProviderProxyCache(60_000, 86_400_000, 16);
    const concurrent = await Promise.all(
      Array.from({ length: 8 }, () =>
        cache.getOrFetch(
          subOk,
          "https://upstream.example.invalid/sf",
          false,
        ),
      ),
    );
    assert.equal(fetchCalls, 1);
    for (const item of concurrent) {
      assert.equal(item.nodeCount, 1);
      assert.match(item.body, /sg1\.sf\.example/);
    }

    await assert.rejects(
      () =>
        cache.getOrFetch(
          subBig,
          "https://upstream.example.invalid/huge-stream",
          true,
        ),
      /upstream_payload_too_large/,
    );
    // 3 MiB = 6 * 512 KiB, so chunk #7 triggers mid-stream cancellation (< 10 chunks pulled)
    assert.ok(oversizedChunksPulled >= 7 && oversizedChunksPulled <= 9);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("sanitizeUpstreamProviderPayload strips anti-lost, expired, reset, filtered-count, and quota info nodes", () => {
  const rawYaml = [
    "proxies:",
    '  - { name: "防失联专用(仅能访问官网)(hy2)", type: hysteria2, server: dg6.invalid, port: 42532, password: p }',
    '  - { name: "防失联专用(仅能访问官网)(AnyTLS)", type: anytls, server: dg6.invalid, port: 4430, password: p }',
    '  - { name: "❗您已到期或流量用完❗", type: ss, server: 1.1.1.1, port: 1080, cipher: aes-128-gcm, password: p }',
    '  - { name: "❗请续费使用❗", type: ss, server: 1.1.1.1, port: 1080, cipher: aes-128-gcm, password: p }',
    '  - { name: "❗续费后更新订阅❗", type: ss, server: 1.1.1.1, port: 1080, cipher: aes-128-gcm, password: p }',
    '  - { name: "❗官网 https://go.dg6.me❗", type: ss, server: 1.1.1.1, port: 1080, cipher: aes-128-gcm, password: p }',
    '  - { name: "Traffic Reset：3 Days Left", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "Expire Date：2027/03/13", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "533.28 GB | 1000 GB", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "剩余流量：7985.85 GB", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "套餐到期：长期有效", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "过滤掉10条线路", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "🇭🇰 HK 01", type: ss, server: hk1.valid.example, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "🇯🇵 JP 01", type: ss, server: jp1.valid.example, port: 443, cipher: aes-128-gcm, password: p }',
    '  - { name: "🇸🇬 SG 01", type: ss, server: sg1.valid.example, port: 443, cipher: aes-128-gcm, password: p }',
  ].join("\n");

  const sanitized = sanitizeUpstreamProviderPayload(rawYaml, {
    id: "sub-test",
    name: "Test Provider",
    alias: "测试",
  });

  assert.equal(sanitized.nodeCount, 3);
  for (const dropped of [
    "防失联",
    "您已到期",
    "请续费",
    "续费后",
    "go.dg6.me",
    "Traffic Reset",
    "Expire Date",
    "533.28 GB | 1000 GB",
    "剩余流量",
    "套餐到期",
    "过滤掉10条",
  ]) {
    assert.ok(!sanitized.body.includes(dropped), `expected ${dropped} stripped from body`);
  }
  for (const kept of ["🇭🇰 HK 01", "🇯🇵 JP 01", "🇸🇬 SG 01"]) {
    assert.ok(sanitized.body.includes(kept), `expected ${kept} retained in body`);
  }
});
