import type { Subscription } from "../contracts.js";
import { readResponseTextWithLimit } from "../shared/stream-limit.js";
import {
  sanitizeUpstreamProviderPayload,
  type SanitizedProviderPayload,
} from "./provider-sanitizer.js";

const MAX_UPSTREAM_PROVIDER_BYTES = 3 * 1024 * 1024;

type CachedProviderEntry = SanitizedProviderPayload & {
  fetchedAt: number;
  byteLength: number;
};

export class ProviderProxyCache {
  private readonly entries = new Map<string, CachedProviderEntry>();
  private readonly inFlight = new Map<string, Promise<SanitizedProviderPayload>>();
  private totalBytes = 0;

  constructor(
    private readonly ttlMs = 300_000,
    private readonly staleMaxMs = 86_400_000,
    private readonly maxEntries = 24,
    private readonly maxTotalBytes = 4 * 1024 * 1024,
  ) {}

  private cacheKey(sub: Pick<Subscription, "id" | "fingerprint">): string {
    return `${sub.id}:${sub.fingerprint}`;
  }

  peekServerDns(
    sub: Pick<Subscription, "id" | "fingerprint">,
  ): Map<string, string[]> | null {
    const entry = this.entries.get(this.cacheKey(sub));
    return entry ? entry.serverDns : null;
  }

  async getOrFetch(
    sub: Pick<
      Subscription,
      "id" | "name" | "alias" | "user_agent" | "fingerprint"
    >,
    upstreamUrl: string,
    forceRefresh = false,
  ): Promise<SanitizedProviderPayload> {
    const key = this.cacheKey(sub);
    const now = Date.now();
    const existing = this.entries.get(key);
    if (existing && !forceRefresh && now - existing.fetchedAt < this.ttlMs) {
      return existing;
    }

    const activeFlight = this.inFlight.get(key);
    if (activeFlight) return activeFlight;

    const task = (async (): Promise<SanitizedProviderPayload> => {
      try {
        const resp = await fetch(upstreamUrl, {
          headers: {
            "user-agent": sub.user_agent?.trim() || "clash.meta",
            accept: "*/*",
          },
          signal: AbortSignal.timeout(15_000),
        });
        if (!resp.ok) {
          throw new Error(`upstream_http_${resp.status}`);
        }
        const rawText = await readResponseTextWithLimit(
          resp,
          MAX_UPSTREAM_PROVIDER_BYTES,
          "upstream_payload_too_large",
        );
        const userinfo = resp.headers.get("subscription-userinfo") ?? undefined;
        const sanitized = sanitizeUpstreamProviderPayload(
          rawText,
          sub,
          userinfo,
        );
        this.put(key, {
          ...sanitized,
          fetchedAt: Date.now(),
          byteLength: Buffer.byteLength(sanitized.body, "utf8"),
        });
        return sanitized;
      } catch (err) {
        const fallback = this.entries.get(key);
        if (fallback && Date.now() - fallback.fetchedAt < this.staleMaxMs) {
          return fallback;
        }
        throw err;
      } finally {
        this.inFlight.delete(key);
      }
    })();

    this.inFlight.set(key, task);
    return task;
  }

  private put(key: string, entry: CachedProviderEntry) {
    const prev = this.entries.get(key);
    if (prev) {
      this.totalBytes -= prev.byteLength;
      this.entries.delete(key);
    }
    while (
      this.entries.size >= this.maxEntries ||
      (this.entries.size > 0 &&
        this.totalBytes + entry.byteLength > this.maxTotalBytes)
    ) {
      const oldestKey = this.entries.keys().next().value;
      if (!oldestKey) break;
      const oldest = this.entries.get(oldestKey);
      if (oldest) this.totalBytes -= oldest.byteLength;
      this.entries.delete(oldestKey);
    }
    if (entry.byteLength <= this.maxTotalBytes) {
      this.entries.set(key, entry);
      this.totalBytes += entry.byteLength;
    }
  }
}
