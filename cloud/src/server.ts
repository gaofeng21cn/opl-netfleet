import { createHash } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import {
  createServer,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from "node:http";
import { fileURLToPath, pathToFileURL } from "node:url";
import { CloudApp, SESSION_MAX_AGE_SECONDS } from "./app.js";
import {
  dispatchDeclarativeJsonRoute,
  readRequestBodyJson,
  redactRouteForLog,
} from "./http-routes.js";
import { OIDC_TX_COOKIE_NAME, OIDC_TX_MAX_AGE_SECONDS } from "./oidc.js";
import { FirestoreStore, SqliteStore } from "./store.js";

const STATIC_MIMES = {
  js: "text/javascript; charset=utf-8",
  css: "text/css; charset=utf-8",
  html: "text/html; charset=utf-8",
  svg: "image/svg+xml; charset=utf-8",
  webp: "image/webp",
  png: "image/png",
  webmanifest: "application/manifest+json; charset=utf-8",
} as const;

export type RouteErrorLogEntry = {
  method: string;
  route: string;
  error_name: string;
  error_code?: string;
};

export type CloudServerOptions = {
  headersTimeoutMs?: number;
  requestTimeoutMs?: number;
  keepAliveTimeoutMs?: number;
  onError?: (entry: RouteErrorLogEntry) => void;
};

function defaultErrorLogger(entry: RouteErrorLogEntry) {
  console.error(
    JSON.stringify({
      level: "error",
      event: "unhandled_route_error",
      ...entry,
    }),
  );
}

function sendJson(
  response: ServerResponse,
  status: number,
  value: unknown,
  headers: Record<string, string | string[]> = {},
  headOnly = false,
) {
  const payload = Buffer.from(JSON.stringify(value), "utf8");
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "cache-control": "no-store",
    "content-length": String(payload.byteLength),
    ...headers,
  });
  response.end(headOnly ? undefined : payload);
}

function resolvePublicOrigin(headers: Headers): string {
  const configured = process.env.OPL_NETFLEET_CLOUD_PUBLIC_ORIGIN?.trim().replace(
    /\/+$/,
    "",
  );
  if (configured && /^https?:\/\/[A-Za-z0-9.:-]+$/i.test(configured)) {
    return configured;
  }
  const rawHost = (
    headers.get("x-forwarded-host") ??
    headers.get("host") ??
    "localhost"
  )
    .split(",")[0]!
    .trim();
  const safeHost = /^[A-Za-z0-9.:-]+$/.test(rawHost) ? rawHost : "localhost";
  const fwdProto = headers
    .get("x-forwarded-proto")
    ?.split(",")[0]
    ?.trim()
    .toLowerCase();
  const isLoopback = /^(?:127\.0\.0\.1|localhost)(?::\d{1,5})?$/i.test(
    safeHost,
  );
  const proto =
    fwdProto === "http" || fwdProto === "https"
      ? fwdProto
      : isLoopback
        ? "http"
        : "https";
  return `${proto}://${safeHost}`;
}

type CachedStaticAsset = {
  content: Buffer;
  etag: string;
  contentType: string;
  cacheControl: string;
};

type StaticAssetCache = {
  assets: Map<string, CachedStaticAsset | null>;
  inlineScriptCsp?: string;
  inlineScriptCspResolved: boolean;
};

function createStaticAssetCache(): StaticAssetCache {
  return {
    assets: new Map(),
    inlineScriptCsp: undefined,
    inlineScriptCspResolved: false,
  };
}

function getStaticAsset(
  cache: StaticAssetCache,
  asset: string,
): CachedStaticAsset | null {
  if (cache.assets.has(asset)) {
    return cache.assets.get(asset) ?? null;
  }
  const full = fileURLToPath(new URL(`../web${asset}`, import.meta.url));
  if (!existsSync(full)) {
    cache.assets.set(asset, null);
    return null;
  }
  const ext = asset.split(".").at(-1) as keyof typeof STATIC_MIMES;
  const content = readFileSync(full);
  const digest = createHash("sha256").update(content).digest("hex").slice(0, 16);
  const isImmutable = asset.startsWith("/assets/");
  const isHtmlOrBoot = ext === "html" || asset === "/theme-boot.js";
  const entry: CachedStaticAsset = {
    content,
    etag: `W/"${digest}"`,
    contentType: STATIC_MIMES[ext] ?? "application/octet-stream",
    cacheControl: isImmutable
      ? "public, max-age=31536000, immutable"
      : isHtmlOrBoot
        ? "no-cache"
        : "public, max-age=86400, stale-while-revalidate=604800",
  };
  cache.assets.set(asset, entry);
  return entry;
}

function getInlineScriptCsp(cache: StaticAssetCache): string | undefined {
  if (cache.inlineScriptCspResolved) {
    return cache.inlineScriptCsp;
  }
  cache.inlineScriptCspResolved = true;
  const indexAsset = getStaticAsset(cache, "/index.html");
  if (!indexAsset) return undefined;
  const html = indexAsset.content.toString("utf8");
  const hashes: string[] = [];
  for (const m of html.matchAll(/<script(?![^>]*\bsrc\b)[^>]*>([\s\S]*?)<\/script>/gi)) {
    if (m[1]) {
      hashes.push(
        `'sha256-${createHash("sha256").update(m[1], "utf8").digest("base64")}'`,
      );
    }
  }
  cache.inlineScriptCsp = hashes.length > 0 ? hashes.join(" ") : undefined;
  return cache.inlineScriptCsp;
}

async function route(
  app: CloudApp,
  request: IncomingMessage,
  response: ServerResponse,
  staticCache: StaticAssetCache,
) {
  response.setHeader("x-content-type-options", "nosniff");
  const inlineScriptCsp = getInlineScriptCsp(staticCache);
  const scriptSrcDirective = inlineScriptCsp
    ? ` script-src 'self' ${inlineScriptCsp};`
    : "";
  response.setHeader(
    "content-security-policy",
    `default-src 'self';${scriptSrcDirective} img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`,
  );

  const parsedUrl = new URL(request.url ?? "/", "http://localhost");
  const path = parsedUrl.pathname;
  const method = request.method ?? "GET";
  const isHead = method === "HEAD";
  const isGetOrHead = method === "GET" || isHead;

  const headers = new Headers();
  for (const [key, value] of Object.entries(request.headers)) {
    if (typeof value === "string") headers.set(key, value);
  }

  const secure =
    !!process.env.K_SERVICE ||
    process.env.OPL_NETFLEET_CLOUD_SECURE_COOKIE !== "0";

  if (isGetOrHead && path === "/healthz") {
    return sendJson(response, 200, { status: "ok" }, {}, isHead);
  }
  if (isGetOrHead && path === "/readyz") {
    const ok = await app.ready();
    return sendJson(
      response,
      ok ? 200 : 503,
      { status: ok ? "ok" : "unavailable" },
      {},
      isHead,
    );
  }

  if (path.startsWith("/api/")) {
    if (
      ["POST", "PUT", "DELETE"].includes(method) &&
      headers.get("sec-fetch-site") === "cross-site"
    ) {
      return sendJson(response, 403, { error: "origin_forbidden" });
    }

    const sessionCookieString = (value: string, age: number) =>
      `opl_netfleet_session=${value}; Path=/; HttpOnly; SameSite=Lax; Max-Age=${age}${secure ? "; Secure" : ""}`;
    const oidcTxCookieString = (value: string, age: number) =>
      `${OIDC_TX_COOKIE_NAME}=${value}; Path=/api/v1/auth/oidc; HttpOnly; SameSite=Lax; Max-Age=${age}${secure ? "; Secure" : ""}`;
    const cookie = (value: string, age: number) => ({
      "set-cookie": sessionCookieString(value, age),
    });
    const loopbackOrigin = (() => {
      const rawHost = headers.get("host")?.trim() ?? "";
      if (/^(?:127\.0\.0\.1|localhost)(?::\d{1,5})?$/i.test(rawHost)) {
        return `http://${rawHost}`;
      }
      return undefined;
    })();

    if (method === "GET" && path === "/api/v1/auth/oidc/login") {
      const rawReturnTo = parsedUrl.searchParams.get("return_to");
      const started = app.oidcStart(
        rawReturnTo,
        loopbackOrigin,
      );
      if (started.status === 302 && started.location && started.txCookie) {
        response.writeHead(302, {
          location: started.location,
          "cache-control": "no-store",
          "set-cookie": oidcTxCookieString(
            started.txCookie,
            OIDC_TX_MAX_AGE_SECONDS,
          ),
        });
        return response.end();
      }
      if (
        started.status === 503 &&
        loopbackOrigin &&
        process.env.OPL_NETFLEET_DEV_SEED === "1" &&
        process.env.NODE_ENV !== "production" &&
        !process.env.K_SERVICE
      ) {
        const devLogin = await app.login({ token: "dev-seed-token" });
        if (devLogin.status === 200 && devLogin.session) {
          const safeReturnTo =
            rawReturnTo && /^\/(?!\/)[\x21-\x7e]*$/.test(rawReturnTo)
              ? rawReturnTo
              : "/";
          response.writeHead(302, {
            location: safeReturnTo,
            "cache-control": "no-store",
            "set-cookie": sessionCookieString(
              devLogin.session,
              SESSION_MAX_AGE_SECONDS,
            ),
          });
          return response.end();
        }
      }
      return sendJson(
        response,
        started.status,
        started.body ?? { error: "oidc_unconfigured" },
      );
    }

    if (method === "GET" && path === "/api/v1/auth/oidc/callback") {
      const callback = await app.oidcCallback(
        parsedUrl.searchParams,
        headers,
        loopbackOrigin,
      );
      const setCookies = [oidcTxCookieString("", 0)];
      if (callback.session) {
        setCookies.push(
          sessionCookieString(callback.session, SESSION_MAX_AGE_SECONDS),
        );
      }
      response.writeHead(302, {
        location: callback.location,
        "cache-control": "no-store",
        "set-cookie": setCookies,
      });
      return response.end();
    }

    if (method === "POST" && path === "/api/v1/auth/login") {
      const login = await app.login(await readRequestBodyJson(request));
      return sendJson(
        response,
        login.status,
        login.body,
        login.session ? cookie(login.session, SESSION_MAX_AGE_SECONDS) : {},
      );
    }

    if (method === "POST" && path === "/api/v1/auth/logout") {
      return sendJson(response, 200, { ok: true }, cookie("", 0));
    }

    const rulesetMatch = path.match(
      /^\/api\/v1\/agent\/rulesets\/([a-z0-9][a-z0-9-]{0,63}(?:\.mrs)?)$/,
    );
    if (isGetOrHead && rulesetMatch) {
      const rsResult = await app.agentRuleset(
        headers,
        rulesetMatch[1]!,
        parsedUrl.searchParams.get("sha256"),
      );
      if ("rawBody" in rsResult) {
        if (!rsResult.rawBody || rsResult.rawBody.byteLength === 0) {
          return sendJson(
            response,
            404,
            { error: "ruleset_not_found" },
            {},
            isHead,
          );
        }
        response.writeHead(rsResult.status, {
          "content-type": "application/octet-stream",
          "cache-control": "public, max-age=31536000, immutable",
          "content-length": String(rsResult.rawBody.byteLength),
        });
        return isHead ? response.end() : response.end(rsResult.rawBody);
      }
      return sendJson(response, rsResult.status, rsResult.body, {}, isHead);
    }

    const mobileProfileMatch = path.match(
      /^\/api\/v1\/mobile\/([A-Za-z0-9_-]{43})\/([A-Za-z0-9._-]{1,64}\.yaml)$/,
    );
    if (isGetOrHead && mobileProfileMatch) {
      const target =
        parsedUrl.searchParams.get("target") === "mihomo" ? "mihomo" : "stash";
      const publicOrigin = resolvePublicOrigin(headers);
      const canonicalUrl = `${publicOrigin}${path}${parsedUrl.search}`;
      const profRes = await app.mobileProfile(
        mobileProfileMatch[1]!,
        target,
        publicOrigin,
        canonicalUrl,
      );
      if ("yamlBody" in profRes) {
        const encodedTitle = Buffer.from(
          profRes.profileTitle,
          "utf8",
        ).toString("base64");
        const encodedUtf8Filename = encodeURIComponent(
          `${profRes.profileTitle}.yaml`,
        );
        const yamlBytes = Buffer.from(profRes.yamlBody, "utf8");
        response.writeHead(profRes.status, {
          "content-type": "text/yaml; charset=utf-8",
          "cache-control": "no-store",
          "content-length": String(yamlBytes.byteLength),
          "profile-title": `base64:${encodedTitle}`,
          "profile-update-interval": "12",
          "profile-web-page-url": `${publicOrigin}/#/subscriptions`,
          "content-disposition": `attachment; filename="${profRes.filename}"; filename*=UTF-8''${encodedUtf8Filename}`,
          ...(profRes.subscriptionUserinfo
            ? { "subscription-userinfo": profRes.subscriptionUserinfo }
            : {}),
        });
        return isHead ? response.end() : response.end(yamlBytes);
      }
      return sendJson(response, profRes.status, profRes.body, {}, isHead);
    }

    const mobileProviderMatch = path.match(
      /^\/api\/v1\/mobile\/([A-Za-z0-9_-]{43})\/providers\/([a-z][a-z0-9_-]{1,47})(?:\.yaml)?$/,
    );
    if (isGetOrHead && mobileProviderMatch) {
      const provRes = await app.mobileProvider(
        mobileProviderMatch[1]!,
        mobileProviderMatch[2]!,
        parsedUrl.searchParams.get("refresh") === "1",
      );
      if ("yamlBody" in provRes) {
        const yamlBytes = Buffer.from(provRes.yamlBody, "utf8");
        response.writeHead(provRes.status, {
          "content-type": "text/yaml; charset=utf-8",
          "cache-control": "private, max-age=120",
          "content-length": String(yamlBytes.byteLength),
          ...(provRes.subscriptionUserinfo
            ? { "subscription-userinfo": provRes.subscriptionUserinfo }
            : {}),
        });
        return isHead ? response.end() : response.end(yamlBytes);
      }
      return sendJson(response, provRes.status, provRes.body, {}, isHead);
    }

    const mobileRulesetMatch = path.match(
      /^\/api\/v1\/mobile\/([A-Za-z0-9_-]{43})\/rulesets\/([a-z0-9][a-z0-9-]{0,63}(?:\.mrs)?)$/,
    );
    if (isGetOrHead && mobileRulesetMatch) {
      const rsRes = await app.mobileRuleset(
        mobileRulesetMatch[1]!,
        mobileRulesetMatch[2]!,
      );
      if ("rawBody" in rsRes) {
        response.writeHead(rsRes.status, {
          "content-type": "application/octet-stream",
          "cache-control": "public, max-age=86400",
          "content-length": String(rsRes.rawBody.byteLength),
        });
        return isHead ? response.end() : response.end(rsRes.rawBody);
      }
      return sendJson(response, rsRes.status, rsRes.body, {}, isHead);
    }

    const jsonResult = await dispatchDeclarativeJsonRoute(
      app,
      method,
      parsedUrl,
      headers,
      request,
    );
    if (jsonResult) {
      return sendJson(response, jsonResult.status, jsonResult.body);
    }
  }

  if (
    isGetOrHead &&
    (path === "/" ||
      path === "/favicon.svg" ||
      path === "/opl-app-icon.webp" ||
      path === "/opl-app-icon-dark.webp" ||
      path === "/apple-touch-icon.png" ||
      path === "/opl-og-card.png" ||
      path === "/manifest.webmanifest" ||
      path === "/theme-boot.js" ||
      (!path.includes("..") &&
        /^\/assets\/[\w.-]+\.(?:js|css|svg|webp|png|woff2)$/.test(path)))
  ) {
    const asset = path === "/" ? "/index.html" : path;
    const entry = getStaticAsset(staticCache, asset);
    if (entry) {
      const ifNoneMatch = headers.get("if-none-match");
      if (
        ifNoneMatch &&
        (ifNoneMatch.trim() === "*" ||
          ifNoneMatch.split(",").some((t) => t.trim() === entry.etag))
      ) {
        response.writeHead(304, {
          etag: entry.etag,
          "cache-control": entry.cacheControl,
        });
        return response.end();
      }
      response.writeHead(200, {
        "content-type": entry.contentType,
        "content-length": String(entry.content.byteLength),
        "cache-control": entry.cacheControl,
        etag: entry.etag,
      });
      return isHead ? response.end() : response.end(entry.content);
    }
  }

  return sendJson(response, 404, { error: "not_found" }, {}, isHead);
}

export function createCloudServer(
  app: CloudApp,
  options: CloudServerOptions = {},
): Server {
  const onError = options.onError ?? defaultErrorLogger;
  const staticCache = createStaticAssetCache();
  const server = createServer((request, response) => {
    void route(app, request, response, staticCache).catch((err: unknown) => {
      const errorObj = err instanceof Error ? err : new Error("unknown_error");
      const code =
        typeof (err as { code?: unknown })?.code === "string"
          ? ((err as { code: string }).code)
          : undefined;
      onError({
        method: request.method ?? "UNKNOWN",
        route: redactRouteForLog(request.url),
        error_name: errorObj.name || "Error",
        ...(code ? { error_code: code } : {}),
      });
      if (!response.headersSent && !response.destroyed) {
        sendJson(
          response,
          503,
          { error: "service_unavailable" },
          {},
          request.method === "HEAD",
        );
      }
    });
  });

  server.headersTimeout = options.headersTimeoutMs ?? 15_000;
  server.requestTimeout = options.requestTimeoutMs ?? 30_000;
  server.keepAliveTimeout = options.keepAliveTimeoutMs ?? 5_000;
  return server;
}

export function installGracefulShutdown(
  server: Server,
  app: CloudApp,
  options: {
    drainTimeoutMs?: number;
    onExit?: (code: number) => void;
    registerSignals?: boolean;
  } = {},
) {
  const drainTimeoutMs = options.drainTimeoutMs ?? 5_000;
  const onExit = options.onExit ?? ((code: number) => process.exit(code));
  let shuttingDown: Promise<void> | null = null;

  const shutdown = (): Promise<void> => {
    if (shuttingDown) return shuttingDown;
    shuttingDown = (async () => {
      let exitCode = 0;
      try {
        await new Promise<void>((resolve) => {
          const forceTimer = setTimeout(() => {
            server.closeAllConnections?.();
            resolve();
          }, drainTimeoutMs);
          forceTimer.unref?.();

          server.close(() => {
            clearTimeout(forceTimer);
            resolve();
          });
          server.closeIdleConnections?.();
        });
      } catch {
        exitCode = 1;
      }

      try {
        await app.close();
      } catch {
        exitCode = 1;
      }

      onExit(exitCode);
    })();
    return shuttingDown;
  };

  const onSigTerm = () => {
    void shutdown();
  };
  const onSigInt = () => {
    void shutdown();
  };

  if (options.registerSignals !== false) {
    process.once("SIGTERM", onSigTerm);
    process.once("SIGINT", onSigInt);
  }

  return {
    shutdown,
    dispose: () => {
      process.removeListener("SIGTERM", onSigTerm);
      process.removeListener("SIGINT", onSigInt);
    },
  };
}

async function startMain() {
  const bindHost = process.env.HOST ?? "0.0.0.0";
  const port = Number(process.env.PORT ?? 8788);
  const store =
    process.env.OPL_NETFLEET_CLOUD_STORE === "firestore"
      ? await FirestoreStore.connect()
      : new SqliteStore(
          process.env.OPL_NETFLEET_CLOUD_SQLITE_FILE ?? ":memory:",
        );

  let app: CloudApp;
  if (process.env.OPL_NETFLEET_DEV_SEED === "1") {
    const { createDevSeededApp } = await import("./dev-seed.js");
    app = await createDevSeededApp(store, process.env, bindHost);
  } else {
    app = new CloudApp(store);
  }

  const server = createCloudServer(app);
  installGracefulShutdown(server, app);
  server.listen(port, bindHost);
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  void startMain().catch((err) => {
    console.error(
      JSON.stringify({
        level: "fatal",
        event: "startup_failed",
        error: err instanceof Error ? err.message : "unknown_startup_error",
      }),
    );
    process.exit(1);
  });
}
