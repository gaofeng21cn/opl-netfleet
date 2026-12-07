import {
  createServer,
  type IncomingMessage,
  type ServerResponse,
} from "node:http";
import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath, pathToFileURL } from "node:url";
import { CloudApp, SESSION_MAX_AGE_SECONDS } from "./app.js";
import { OIDC_TX_COOKIE_NAME, OIDC_TX_MAX_AGE_SECONDS } from "./oidc.js";
import { FirestoreStore, SqliteStore } from "./store.js";

const files = { js: "text/javascript", css: "text/css", html: "text/html" };

async function body(request: IncomingMessage) {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    size += chunk.length;
    if (size > 262144) return null;
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    return null;
  }
}

function json(
  response: ServerResponse,
  status: number,
  value: unknown,
  headers = {},
) {
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "cache-control": "no-store",
    ...headers,
  });
  response.end(JSON.stringify(value));
}

async function route(app: CloudApp, request: IncomingMessage, response: ServerResponse) {
  response.setHeader("x-content-type-options", "nosniff");
  response.setHeader(
    "content-security-policy",
    "default-src 'self'; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
  );
  const parsedUrl = new URL(request.url ?? "/", "http://localhost");
  const path = parsedUrl.pathname;
  const method = request.method;
  const headers = new Headers();
  for (const [key, value] of Object.entries(request.headers))
    if (typeof value === "string") headers.set(key, value);
  const secure =
    !!process.env.K_SERVICE ||
    process.env.OPL_NETFLEET_CLOUD_SECURE_COOKIE !== "0";
  if (method === "GET" && ["/readyz", "/healthz"].includes(path))
    return json(response, 200, { status: "ok" });

  if (path.startsWith("/api/")) {
    if (
      ["POST", "PUT", "DELETE"].includes(method ?? "") &&
      headers.get("sec-fetch-site") === "cross-site"
    ) {
      return json(response, 403, { error: "origin_forbidden" });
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
      const started = app.oidcStart(
        parsedUrl.searchParams.get("return_to"),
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
      return json(response, started.status, started.body ?? { error: "oidc_unconfigured" });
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
      const login = await app.login(await body(request));
      return json(
        response,
        login.status,
        login.body,
        login.session ? cookie(login.session, SESSION_MAX_AGE_SECONDS) : {},
      );
    }
    if (method === "POST" && path === "/api/v1/auth/logout")
      return json(response, 200, { ok: true }, cookie("", 0));

    const rulesetMatch = path.match(
      /^\/api\/v1\/agent\/rulesets\/([a-z0-9][a-z0-9-]{0,63}(?:\.mrs)?)$/,
    );
    if (method === "GET" && rulesetMatch) {
      const rsResult = await app.agentRuleset(
        headers,
        rulesetMatch[1],
        parsedUrl.searchParams.get("sha256"),
      );
      if ("rawBody" in rsResult) {
        if (!rsResult.rawBody || rsResult.rawBody.byteLength === 0) {
          return json(response, 404, { error: "ruleset_not_found" });
        }
        response.writeHead(rsResult.status, {
          "content-type": "application/octet-stream",
          "cache-control": "public, max-age=31536000, immutable",
        });
        return response.end(rsResult.rawBody);
      }
      return json(response, rsResult.status, rsResult.body);
    }

    const site = path.match(
      /^\/api\/v1\/sites\/([a-z][a-z0-9-]{1,47})(?:\/(token|grants|config|actions))?$/,
    );
    const source = path.match(
      /^\/api\/v1\/subscriptions\/([a-z][a-z0-9_-]{1,47})$/,
    );
    let result;
    if (method === "GET" && path === "/api/v1/auth/me")
      result = await app.me(headers);
    else if (method === "GET" && path === "/api/v1/policy")
      result = await app.getPolicy(headers);
    else if (method === "PUT" && path === "/api/v1/policy")
      result = await app.updatePolicy(headers, await body(request));
    else if (method === "POST" && path === "/api/v1/agent/enroll")
      result = await app.enroll(headers, await body(request));
    else if (method === "POST" && path === "/api/v1/agent/unenroll")
      result = await app.unenroll(headers);
    else if (method === "POST" && path === "/api/v1/agent/heartbeat")
      result = await app.heartbeat(headers, await body(request));
    else if (method === "GET" && path === "/api/v1/agent/subscriptions")
      result = await app.subscriptions(headers);
    else if (method === "GET" && path === "/api/v1/agent/policy")
      result = await app.agentPolicy(headers);
    else if (method === "GET" && path === "/api/v1/agent/rule-bundle")
      result = await app.agentRuleBundle(
        headers,
        parsedUrl.searchParams.get("version"),
      );
    else if (
      method === "POST" &&
      path === "/api/v1/agent/adopt-subscriptions"
    )
      result = await app.adoptSubscriptions(headers, await body(request));
    else if (method === "POST" && path === "/api/v1/agent/command-receipt")
      result = await app.commandReceipt(headers, await body(request));
    else if (method === "POST" && path === "/api/v1/internal/watchdog")
      result = await app.watchdog(headers);
    else if (method === "GET" && path === "/api/v1/sites")
      result = await app.overview(headers);
    else if (method === "POST" && path === "/api/v1/sites")
      result = await app.createSite(headers, await body(request));
    else if (method === "POST" && path === "/api/v1/sites/actions")
      result = await app.dispatchFleetAction(headers, await body(request));
    else if (site?.[2] === "token" && method === "POST")
      result = await app.rotateToken(headers, site[1]);
    else if (site?.[2] === "token" && method === "DELETE")
      result = await app.revokeToken(headers, site[1]);
    else if (site?.[2] === "grants" && method === "PUT")
      result = await app.grants(headers, site[1], await body(request));
    else if (site?.[2] === "config" && method === "PUT")
      result = await app.updateSiteConfig(headers, site[1], await body(request));
    else if (site?.[2] === "actions" && method === "POST")
      result = await app.dispatchSiteAction(
        headers,
        site[1],
        await body(request),
      );
    else if (site && !site[2] && method === "PUT")
      result = await app.renameSite(headers, site[1], await body(request));
    else if (site && !site[2] && method === "DELETE")
      result = await app.deleteSite(headers, site[1]);
    else if (method === "GET" && path === "/api/v1/subscriptions")
      result = await app.listSubscriptions(headers);
    else if (method === "POST" && path === "/api/v1/subscriptions")
      result = await app.createSubscription(headers, await body(request));
    else if (source && method === "PUT")
      result = await app.updateSubscription(
        headers,
        source[1],
        await body(request),
      );
    else if (source && method === "DELETE")
      result = await app.deleteSubscription(headers, source[1]);
    if (result) return json(response, result.status, result.body);
  }

  if (
    method === "GET" &&
    (path === "/" || /^\/assets\/[\w-]+\.(?:js|css)$/.test(path))
  ) {
    const asset = path === "/" ? "/index.html" : path;
    const full = fileURLToPath(new URL(`../web${asset}`, import.meta.url));
    if (existsSync(full)) {
      const type = asset.split(".").at(-1) as keyof typeof files;
      response.writeHead(200, {
        "content-type": `${files[type]}; charset=utf-8`,
        "cache-control":
          type === "html" ? "no-cache" : "public, max-age=31536000, immutable",
      });
      return response.end(readFileSync(full));
    }
  }
  return json(response, 404, { error: "not_found" });
}

export function createCloudServer(app: CloudApp) {
  return createServer((request, response) => {
    void route(app, request, response).catch(() => {
      if (!response.headersSent && !response.destroyed)
        json(response, 503, { error: "service_unavailable" });
    });
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const store = process.env.OPL_NETFLEET_CLOUD_STORE === "firestore"
    ? new FirestoreStore()
    : new SqliteStore(process.env.OPL_NETFLEET_CLOUD_SQLITE_FILE ?? ":memory:");
  const port = Number(process.env.PORT ?? 8788);
  createCloudServer(new CloudApp(store)).listen(port, "0.0.0.0");
}
