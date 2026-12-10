import { isIP } from "node:net";
import type { Subscription } from "../contracts.js";
import { parseClashYaml, stringifyYaml } from "./yaml-codec.js";

export const INFO_NODE_PATTERN =
  "剩余流量|距离下次重置|套餐到期|过期时间|到期时间|官网|群组|频道|客服|公告|说明|网址|地址|更新订阅|防失联|防迷路|仅能访问|仅访问官网|仅限官网|已到期|流量用完|请续费|续费后|续费使用|流量重置|重置剩余|过滤掉\\s*\\d+\\s*条|traffic\\s*reset|expire\\s*date|days?\\s*left|\\b\\d+(?:\\.\\d+)?\\s*[KMGT]?B\\s*\\|";
const INFO_NODE_RE = new RegExp(INFO_NODE_PATTERN, "i");

const STRING_PROXY_FIELDS = new Set([
  "name",
  "type",
  "server",
  "password",
  "uuid",
  "cipher",
  "sni",
  "servername",
  "psk",
  "auth-str",
  "auth_str",
  "obfs",
  "obfs-password",
  "client-fingerprint",
  "flow",
  "public-key",
  "short-id",
]);

const PSEUDO_TYPES = new Set([
  "direct",
  "reject",
  "pass",
  "block",
  "global",
  "compatible",
  "load-balance",
  "fallback",
  "url-test",
  "select",
]);

export function providerBadge(
  sub: Pick<Subscription, "id" | "name" | "alias">,
): string {
  const cleanName =
    sub.name.replace(/\.(com|net|org|io|cc|xyz|vip)$/i, "").trim() || sub.id;
  const cleanAlias = sub.alias?.replace(/账户|账号/g, "").trim();
  return cleanAlias ? `${cleanName}·${cleanAlias}` : cleanName;
}

export function isInfoOrPseudoProxy(proxy: Record<string, unknown>): boolean {
  const name =
    typeof proxy.name === "string"
      ? proxy.name.trim()
      : String(proxy.name ?? "").trim();
  const server =
    typeof proxy.server === "string" ? proxy.server.trim().toLowerCase() : "";
  const pType =
    typeof proxy.type === "string" ? proxy.type.trim().toLowerCase() : "";
  if (!name || !server || PSEUDO_TYPES.has(pType)) return true;
  if (/^(?:DIRECT|REJECT|PASS|GLOBAL|COMPATIBLE|BLOCK)$/i.test(name))
    return true;
  const hasPortRange =
    (typeof proxy.ports === "string" && proxy.ports.trim().length > 0) ||
    (typeof proxy.mport === "string" && proxy.mport.trim().length > 0);
  if (proxy.port !== undefined && proxy.port !== null && proxy.port !== "") {
    const port =
      typeof proxy.port === "number" ? proxy.port : Number(proxy.port);
    if (!Number.isFinite(port) || port <= 1 || port > 65535) return true;
  } else if (!hasPortRange) {
    return true;
  }
  if (
    server === "127.0.0.1" ||
    server === "0.0.0.0" ||
    server === "localhost" ||
    server === "::1"
  ) {
    return true;
  }
  return INFO_NODE_RE.test(name);
}

function isLoopbackResolver(raw: string): boolean {
  const s = raw.trim().toLowerCase();
  if (!s || s === "system" || s.startsWith("dhcp://")) return true;
  return s.includes("localhost") || s.includes("127.0.0.") || s.includes("::1");
}

function normalizeResolverList(value: unknown): string[] {
  const rawList =
    typeof value === "string" ? [value] : Array.isArray(value) ? value : [];
  const out: string[] = [];
  for (const item of rawList) {
    if (typeof item !== "string") continue;
    const trimmed = item.trim();
    if (!trimmed || isLoopbackResolver(trimmed) || out.includes(trimmed))
      continue;
    out.push(trimmed);
  }
  return out;
}

function dnsPatternMatchesHost(pattern: string, host: string): boolean {
  const p = pattern.trim().toLowerCase();
  const h = host.trim().toLowerCase();
  if (!p || !h) return false;
  if (p.startsWith("rule-set:") || p.startsWith("geosite:")) return false;
  if (p === h) return true;
  if (p.startsWith("+.")) {
    const suffix = p.slice(2);
    return h === suffix || h.endsWith(`.${suffix}`);
  }
  if (p.startsWith("*.")) {
    const suffix = p.slice(2);
    return (
      h.endsWith(`.${suffix}`) &&
      !h.slice(0, -(suffix.length + 1)).includes(".")
    );
  }
  if (p.startsWith(".")) {
    const suffix = p.slice(1);
    return h === suffix || h.endsWith(`.${suffix}`);
  }
  return false;
}

function resolveHostFromPolicyMap(
  policyObj: unknown,
  host: string,
): string[] | null {
  if (!policyObj || typeof policyObj !== "object" || Array.isArray(policyObj)) {
    return null;
  }
  const entries = Object.entries(policyObj as Record<string, unknown>);
  let bestLen = -1;
  let bestList: string[] | null = null;
  for (const [rawKey, val] of entries) {
    for (const pat of rawKey.split(",")) {
      if (dnsPatternMatchesHost(pat, host)) {
        const list = normalizeResolverList(val);
        if (list.length === 0) continue;
        const score =
          pat.trim().toLowerCase() === host.toLowerCase()
            ? 1000
            : pat.trim().length;
        if (score > bestLen) {
          bestLen = score;
          bestList = list;
        }
      }
    }
  }
  return bestList;
}

export type SanitizedProviderPayload = {
  body: string;
  nodeCount: number;
  serverDns: Map<string, string[]>;
  subscriptionUserinfo?: string;
};

function sanitizeBase64UriPayload(
  rawText: string,
  badge: string,
): SanitizedProviderPayload | null {
  const compact = rawText.trim().replace(/\s+/g, "");
  if (!/^[A-Za-z0-9+/=_-]{24,}$/.test(compact)) return null;
  let decoded = "";
  try {
    decoded = Buffer.from(
      compact.replace(/-/g, "+").replace(/_/g, "/"),
      "base64",
    ).toString("utf8");
  } catch {
    return null;
  }
  const lines = decoded
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) =>
      /^(ss|ssr|vmess|vless|trojan|hysteria2?|hy2|tuic|wireguard):\/\//i.test(
        l,
      ),
    );
  if (lines.length === 0) return null;

  const suffix = ` · ${badge}`;
  const outLines: string[] = [];
  const serverDns = new Map<string, string[]>();

  for (const line of lines) {
    if (/^vmess:\/\//i.test(line)) {
      try {
        const payload = JSON.parse(
          Buffer.from(line.slice("vmess://".length), "base64").toString("utf8"),
        ) as Record<string, unknown>;
        const ps = String(payload.ps ?? "").trim();
        const add = String(payload.add ?? "").trim();
        if (
          !ps ||
          !add ||
          INFO_NODE_RE.test(ps) ||
          add === "127.0.0.1" ||
          add === "0.0.0.0"
        ) {
          continue;
        }
        payload.ps = ps.endsWith(suffix) ? ps : `${ps}${suffix}`;
        outLines.push(
          `vmess://${Buffer.from(JSON.stringify(payload), "utf8").toString("base64")}`,
        );
      } catch {
        continue;
      }
      continue;
    }
    const hashIdx = line.indexOf("#");
    const basePart = hashIdx === -1 ? line : line.slice(0, hashIdx);
    let remark = hashIdx === -1 ? "Node" : line.slice(hashIdx + 1);
    try {
      remark = decodeURIComponent(remark).trim();
    } catch {
      remark = remark.trim();
    }
    if (INFO_NODE_RE.test(remark)) continue;
    const tagged = remark.endsWith(suffix) ? remark : `${remark}${suffix}`;
    outLines.push(`${basePart}#${encodeURIComponent(tagged)}`);
  }

  return {
    body: Buffer.from(outLines.join("\n"), "utf8").toString("base64"),
    nodeCount: outLines.length,
    serverDns,
  };
}

export function sanitizeUpstreamProviderPayload(
  rawText: string,
  sub: Pick<Subscription, "id" | "name" | "alias">,
  subscriptionUserinfo?: string,
): SanitizedProviderPayload {
  const badge = providerBadge(sub);
  const parsed = parseClashYaml(rawText);
  if (
    !parsed ||
    typeof parsed !== "object" ||
    Array.isArray(parsed) ||
    !Array.isArray((parsed as Record<string, unknown>).proxies)
  ) {
    const uriFallback = sanitizeBase64UriPayload(rawText, badge);
    if (uriFallback) {
      return { ...uriFallback, subscriptionUserinfo };
    }
    throw new Error("invalid_upstream_provider_payload");
  }

  const doc = parsed as Record<string, unknown>;
  const rawProxies = doc.proxies as unknown[];
  const suffix = ` · ${badge}`;
  const seenNames = new Map<string, number>();
  const cleanProxies: Record<string, unknown>[] = [];
  const serverHosts = new Set<string>();

  for (const item of rawProxies) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const proxy: Record<string, unknown> = {
      ...(item as Record<string, unknown>),
    };
    for (const key of Object.keys(proxy)) {
      if (
        STRING_PROXY_FIELDS.has(key) &&
        proxy[key] !== undefined &&
        proxy[key] !== null
      ) {
        proxy[key] = String(proxy[key]);
      }
    }
    if (typeof proxy.port === "string" && /^\d+$/.test(proxy.port)) {
      proxy.port = Number.parseInt(proxy.port, 10);
    }
    if (isInfoOrPseudoProxy(proxy)) continue;

    const pType = String(proxy.type ?? "").toLowerCase();
    if (pType === "hysteria2" || pType === "hy2") {
      for (const k of Object.keys(proxy)) {
        if (k.toLowerCase() === "up" || k.toLowerCase() === "down")
          delete proxy[k];
      }
    }

    const rawName = String(proxy.name).trim();
    const baseTagged = rawName.endsWith(suffix)
      ? rawName
      : `${rawName}${suffix}`;
    const count = (seenNames.get(baseTagged) ?? 0) + 1;
    seenNames.set(baseTagged, count);
    proxy.name = count === 1 ? baseTagged : `${baseTagged} #${count}`;

    const server = String(proxy.server).trim().toLowerCase();
    if (server && isIP(server) === 0 && !server.endsWith(".local")) {
      serverHosts.add(server);
    }
    cleanProxies.push(proxy);
  }

  const serverDns = new Map<string, string[]>();
  const dnsBlock = doc.dns;
  if (dnsBlock && typeof dnsBlock === "object" && !Array.isArray(dnsBlock)) {
    const dnsObj = dnsBlock as Record<string, unknown>;
    const proxyServerNs = normalizeResolverList(
      dnsObj["proxy-server-nameserver"],
    );
    for (const host of serverHosts) {
      const fromProxyPolicy = resolveHostFromPolicyMap(
        dnsObj["proxy-server-nameserver-policy"],
        host,
      );
      if (fromProxyPolicy) {
        serverDns.set(host, fromProxyPolicy);
        continue;
      }
      const fromNsPolicy = resolveHostFromPolicyMap(
        dnsObj["nameserver-policy"],
        host,
      );
      if (fromNsPolicy) {
        serverDns.set(host, fromNsPolicy);
        continue;
      }
      if (proxyServerNs.length > 0) {
        serverDns.set(host, proxyServerNs);
      }
    }
  }

  const body = `${stringifyYaml({ proxies: cleanProxies })}\n`;
  return {
    body,
    nodeCount: cleanProxies.length,
    serverDns,
    subscriptionUserinfo,
  };
}
