import type { IncomingMessage } from "node:http";
import type { CloudApp } from "./app.js";

export type JsonRouteResponse = {
  status: number;
  body: unknown;
};

type RouteContext = {
  app: CloudApp;
  headers: Headers;
  url: URL;
  readJsonBody: () => Promise<unknown>;
  params: string[];
};

type DeclarativeRoute = {
  method: "GET" | "POST" | "PUT" | "DELETE";
  pattern: RegExp;
  handle: (ctx: RouteContext) => Promise<JsonRouteResponse>;
};

const SITE_ID = "([a-z][a-z0-9-]{1,47})";
const SOURCE_ID = "([a-z][a-z0-9_-]{1,47})";
const BUNDLE_ID = "([a-z][a-z0-9_-]{1,47})";

const JSON_API_ROUTES: DeclarativeRoute[] = [
  {
    method: "GET",
    pattern: /^\/api\/v1\/auth\/me$/,
    handle: ({ app, headers }) => app.me(headers),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/policy$/,
    handle: ({ app, headers }) => app.getPolicy(headers),
  },
  {
    method: "PUT",
    pattern: /^\/api\/v1\/policy$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.updatePolicy(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/agent\/enroll$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.enroll(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/agent\/unenroll$/,
    handle: ({ app, headers }) => app.unenroll(headers),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/agent\/heartbeat$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.heartbeat(headers, await readJsonBody()),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/agent\/subscriptions$/,
    handle: ({ app, headers }) => app.subscriptions(headers),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/agent\/policy$/,
    handle: ({ app, headers }) => app.agentPolicy(headers),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/agent\/rule-bundle$/,
    handle: ({ app, headers, url }) =>
      app.agentRuleBundle(headers, url.searchParams.get("version")),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/agent\/adopt-subscriptions$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.adoptSubscriptions(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/agent\/command-receipt$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.commandReceipt(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/internal\/watchdog$/,
    handle: ({ app, headers }) => app.watchdog(headers),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/sites$/,
    handle: ({ app, headers }) => app.overview(headers),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/sites$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.createSite(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/sites\/actions$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.dispatchFleetAction(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}/token$`),
    handle: ({ app, headers, params }) => app.rotateToken(headers, params[0]!),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}/token$`),
    handle: ({ app, headers, params }) => app.revokeToken(headers, params[0]!),
  },
  {
    method: "PUT",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}/grants$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.grants(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "PUT",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}/config$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.updateSiteConfig(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}/actions$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.dispatchSiteAction(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "PUT",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.renameSite(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^/api/v1/sites/${SITE_ID}$`),
    handle: ({ app, headers, params }) => app.deleteSite(headers, params[0]!),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/subscriptions$/,
    handle: ({ app, headers }) => app.listSubscriptions(headers),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/subscriptions$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.createSubscription(headers, await readJsonBody()),
  },
  {
    method: "PUT",
    pattern: new RegExp(`^/api/v1/subscriptions/${SOURCE_ID}$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.updateSubscription(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^/api/v1/subscriptions/${SOURCE_ID}$`),
    handle: ({ app, headers, params }) =>
      app.deleteSubscription(headers, params[0]!),
  },
  {
    method: "GET",
    pattern: /^\/api\/v1\/mobile-bundles$/,
    handle: ({ app, headers }) => app.listMobileBundles(headers),
  },
  {
    method: "POST",
    pattern: /^\/api\/v1\/mobile-bundles$/,
    handle: async ({ app, headers, readJsonBody }) =>
      app.createMobileBundle(headers, await readJsonBody()),
  },
  {
    method: "POST",
    pattern: new RegExp(`^/api/v1/mobile-bundles/${BUNDLE_ID}/token$`),
    handle: ({ app, headers, params }) =>
      app.rotateMobileBundleToken(headers, params[0]!),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^/api/v1/mobile-bundles/${BUNDLE_ID}/token$`),
    handle: ({ app, headers, params }) =>
      app.revokeMobileBundleToken(headers, params[0]!),
  },
  {
    method: "PUT",
    pattern: new RegExp(`^/api/v1/mobile-bundles/${BUNDLE_ID}$`),
    handle: async ({ app, headers, params, readJsonBody }) =>
      app.updateMobileBundle(headers, params[0]!, await readJsonBody()),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^/api/v1/mobile-bundles/${BUNDLE_ID}$`),
    handle: ({ app, headers, params }) =>
      app.deleteMobileBundle(headers, params[0]!),
  },
];

export async function readRequestBodyJson(
  request: IncomingMessage,
  maxBytes = 262_144,
): Promise<unknown> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += buf.length;
    if (size > maxBytes) return null;
    chunks.push(buf);
  }
  try {
    return JSON.parse(Buffer.concat(chunks, size).toString("utf8"));
  } catch {
    return null;
  }
}

export async function dispatchDeclarativeJsonRoute(
  app: CloudApp,
  method: string | undefined,
  url: URL,
  headers: Headers,
  request: IncomingMessage,
): Promise<JsonRouteResponse | null> {
  if (!method) return null;
  for (const route of JSON_API_ROUTES) {
    if (route.method !== method) continue;
    const match = route.pattern.exec(url.pathname);
    if (!match) continue;
    let bodyLoaded = false;
    let cachedBody: unknown = null;
    const readJsonBody = async () => {
      if (!bodyLoaded) {
        cachedBody = await readRequestBodyJson(request);
        bodyLoaded = true;
      }
      return cachedBody;
    };
    return route.handle({
      app,
      headers,
      url,
      readJsonBody,
      params: match.slice(1),
    });
  }
  return null;
}

export function redactRouteForLog(rawUrl: string | undefined): string {
  const pathOnly = (rawUrl ?? "/").split("?", 1)[0] ?? "/";
  return pathOnly
    .replace(
      /(\/api\/v1\/mobile\/)[A-Za-z0-9_-]{20,}/g,
      "$1[REDACTED]",
    )
    .slice(0, 160);
}
