import { isIP } from "node:net";

export type RecordValue = Record<string, unknown>;

export function record(input: unknown): input is RecordValue {
  return input !== null && typeof input === "object" && !Array.isArray(input);
}

export function only(value: RecordValue, keys: string[]) {
  return Object.keys(value).every((key) => keys.includes(key));
}

export const siteId = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9-]{1,47}$/.test(value);

export const bundleId = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9_-]{1,47}$/.test(value);

export const sourceId = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9_-]{1,47}$/.test(value);

export const localSourceId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9_-]{1,48}$/.test(value);

export const identifier = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9_-]{0,47}$/i.test(value);

export const validMaxConcurrentIps = (
  value: unknown,
): value is number | null =>
  value === null ||
  (typeof value === "number" &&
    Number.isSafeInteger(value) &&
    value >= 1 &&
    value <= 1024);

export const validBilling = (
  value: unknown,
): value is "subscription" | "buyout" =>
  value === "subscription" || value === "buyout";

export const validMobileBundleTier = (
  value: unknown,
): value is "important" | "standard" | "custom" =>
  value === "important" || value === "standard" || value === "custom";

export const validMobileProviderDelivery = (
  value: unknown,
): value is "proxy_url" | "direct_url" =>
  value === "proxy_url" || value === "direct_url";

export const validReservedIps = (value: unknown): value is number =>
  typeof value === "number" &&
  Number.isSafeInteger(value) &&
  value >= 1 &&
  value <= 64;

export const validDisplayText = (
  value: unknown,
  maxLength = 120,
): value is string =>
  typeof value === "string" &&
  !!value.trim() &&
  value.length <= maxLength &&
  !/[\x00-\x1f\x7f]/.test(value);

export const validOptionalText = (
  value: unknown,
  maxLength = 120,
): value is string =>
  typeof value === "string" &&
  value.length <= maxLength &&
  !/[\x00-\x1f\x7f]/.test(value);

export const validBypassSsids = (value: unknown): value is string[] =>
  Array.isArray(value) &&
  value.length <= 16 &&
  value.every(
    (s) =>
      validDisplayText(s, 32) &&
      s.trim() === s &&
      !/[:,]/.test(s) &&
      s.toLowerCase() !== "default" &&
      s.toLowerCase() !== "cellular",
  );

export const magnitude = (value: unknown): value is number =>
  typeof value === "number" && Number.isSafeInteger(value) && value >= 0;

export const routeUnitId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z][A-Za-z0-9_-]{0,63}$/.test(value);

export const boundedIds = (value: unknown, limit: number) =>
  Array.isArray(value) && value.length <= limit && value.every(identifier);

export const validBundleVer = (value: unknown): value is string =>
  typeof value === "string" && /^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(value);

export const validSoftwareVer = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9.+_-]{1,32}$/.test(value);

export const validNodeId = (value: unknown) =>
  typeof value === "string" && /^node-[a-f0-9]{12}$/.test(value);

export const guardrailIds = new Set([
  "tailscale-direct",
  "private-direct",
  "cn-direct",
  "overseas-default",
  "direct",
  "overseas",
]);

export const operatingModes = ["netfleet", "mihomo", "openwrt", "unknown"];
export const heartbeatEvents = ["updated", "unchanged", "failed", "recovering", "restored"];
export const userModes = ["automatic", "manual_region", "direct"];
export const routeStates = [
  "normal",
  "fallback_degraded",
  "direct_degraded",
  "pending",
  "unavailable",
  "disabled",
  "inactive",
  "unknown_grace",
];
export const dataPaths = ["preferred", "fallback", "direct", "pending", "unknown", "native"];
export const qualificationStates = ["passed", "denied", "unknown", "not_required"];
export const upgradeStates = ["idle", "queued", "running", "succeeded", "failed"] as const;

export const validQualification = (value: unknown) =>
  record(value) &&
  only(value, ["state", "probe_ids", "sampled_at"]) &&
  typeof value.state === "string" &&
  qualificationStates.includes(value.state) &&
  (value.probe_ids === undefined || boundedIds(value.probe_ids, 16)) &&
  (value.sampled_at === undefined ||
    magnitude(value.sampled_at) ||
    validDisplayText(value.sampled_at, 64));

export function validProbeUrl(value: unknown, allowLoopback: boolean) {
  if (
    typeof value !== "string" ||
    !/^https?:\/\/[^/]/.test(value) ||
    /[\s\x00-\x1f\x7f\\]/.test(value)
  ) {
    return false;
  }
  try {
    const url = new URL(value);
    if (url.username || url.password || url.hash) return false;
    return (
      url.protocol === "https:" ||
      (allowLoopback &&
        url.protocol === "http:" &&
        ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname))
    );
  } catch {
    return false;
  }
}

export function validProbeHost(value: unknown) {
  if (typeof value !== "string" || value.length > 253) return false;
  return (
    isIP(value) !== 0 ||
    value
      .replace(/\.$/, "")
      .split(".")
      .every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label))
  );
}

export const validHttpStatus = (value: unknown) =>
  magnitude(value) && value >= 100 && value <= 599;
