import { isIP } from "node:net";
import type {
  CommandReceipt,
  CustomService,
  CustomServiceRule,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetPolicySafety,
  Heartbeat,
  PolicySummary,
  RemoteCommandKind,
  RoutingRule,
  Snapshot,
  Trend,
} from "./contracts.js";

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
const magnitude = (value: unknown): value is number =>
  typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
const routeUnitId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z][A-Za-z0-9_-]{0,63}$/.test(value);
const mode = ["netfleet", "mihomo", "openwrt", "unknown"];
const events = ["updated", "unchanged", "failed", "recovering", "restored"];
const userModes = ["automatic", "manual_region", "direct"];
const routeStates = ["normal", "fallback_degraded", "direct_degraded", "pending", "unavailable", "disabled", "inactive", "unknown_grace"];
const dataPaths = ["preferred", "fallback", "direct", "pending", "unknown", "native"];
const qualificationStates = ["passed", "denied", "unknown", "not_required"];
const guardrailIds = new Set(["tailscale-direct", "private-direct", "cn-direct", "overseas-default", "direct", "overseas"]);
export const boundedIds = (value: unknown, limit: number) =>
  Array.isArray(value) && value.length <= limit && value.every(identifier);
const validQualification = (value: unknown) =>
  record(value) &&
  only(value, ["state", "probe_ids", "sampled_at"]) &&
  typeof value.state === "string" &&
  qualificationStates.includes(value.state) &&
  (value.probe_ids === undefined || boundedIds(value.probe_ids, 16)) &&
  (value.sampled_at === undefined || magnitude(value.sampled_at) || validDisplayText(value.sampled_at, 64));
const validNodeId = (value: unknown) =>
  typeof value === "string" && /^node-[a-f0-9]{12}$/.test(value);

export function validCustomServiceRule(value: unknown): value is CustomServiceRule {
  return (
    record(value) &&
    only(value, ["kind", "value", "target", "egress"]) &&
    (value.kind === "domain_suffix" || value.kind === "ip_cidr") &&
    validDisplayText(value.value, 253) &&
    !/\s/.test(value.value)
  );
}

export function validCustomServices(value: unknown): value is CustomService[] {
  if (!Array.isArray(value) || value.length > 64) return false;
  const seen = new Set<string>();
  for (const item of value) {
    if (
      !record(item) ||
      !only(item, ["id", "display_name", "base_trunk", "rules"]) ||
      !identifier(item.id) ||
      guardrailIds.has(item.id) ||
      seen.has(item.id) ||
      !validDisplayText(item.display_name, 80) ||
      (item.base_trunk !== "direct" && item.base_trunk !== "overseas") ||
      !Array.isArray(item.rules) ||
      item.rules.length === 0 ||
      item.rules.length > 64 ||
      !item.rules.every(validCustomServiceRule)
    ) {
      return false;
    }
    seen.add(item.id);
  }
  return true;
}

function validSelectionTelemetry(value: unknown) {
  return record(value) && only(value, ["automatic_egress_ids", "paused_egress_ids", "automation_paused"]) &&
    (value.automatic_egress_ids === undefined || boundedIds(value.automatic_egress_ids, 64)) &&
    (value.paused_egress_ids === undefined || boundedIds(value.paused_egress_ids, 64)) &&
    (value.automation_paused === undefined || typeof value.automation_paused === "boolean");
}
function validRouteUnitTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "egress_id", "name", "required_probe_ids", "service_ids", "state", "data_path",
    "selected_group", "selected_leaf", "provider_id", "region_id", "role", "fallback_route_unit_id", "qualification"]) &&
    routeUnitId(item.id) && identifier(item.egress_id) &&
    (item.name === undefined || validDisplayText(item.name, 120)) &&
    (item.required_probe_ids === undefined || boundedIds(item.required_probe_ids, 16)) &&
    (item.service_ids === undefined || boundedIds(item.service_ids, 64)) &&
    (item.state === undefined || routeStates.includes(item.state as string)) &&
    (item.data_path === undefined || dataPaths.includes(item.data_path as string)) &&
    (item.selected_group === undefined || validDisplayText(item.selected_group, 120)) &&
    (item.selected_leaf === undefined || validDisplayText(item.selected_leaf, 120)) &&
    (item.provider_id === undefined || identifier(item.provider_id)) &&
    (item.region_id === undefined || identifier(item.region_id)) &&
    (item.role === undefined || item.role === "primary" || item.role === "reserve") &&
    (item.fallback_route_unit_id === undefined || routeUnitId(item.fallback_route_unit_id)) &&
    (item.qualification === undefined || validQualification(item.qualification));
}
function validServiceOverrides(value: unknown, validEgressIDs?: Set<string>) {
  if (!record(value)) return false;
  const entries = Object.entries(value);
  if (entries.length > 64) return false;
  return entries.every(([sid, ov]) => {
    if (
      !identifier(sid) ||
      !record(ov) ||
      !only(ov, ["base_trunk", "target", "direct_mode", "egress", "temporary", "expires_at", "extra_rules"])
    ) {
      return false;
    }
    if (ov.direct_mode !== undefined && ov.direct_mode !== "smart" && ov.direct_mode !== "plain") {
      return false;
    }
    if (ov.direct_mode !== undefined && ov.egress !== undefined) {
      return false;
    }
    if (ov.base_trunk !== undefined && ov.base_trunk !== "direct" && ov.base_trunk !== "overseas") {
      return false;
    }
    if (ov.temporary !== undefined && typeof ov.temporary !== "boolean") return false;
    if (ov.expires_at !== undefined && !magnitude(ov.expires_at)) return false;
    if (
      ov.extra_rules !== undefined &&
      (!Array.isArray(ov.extra_rules) || ov.extra_rules.length > 64 || !ov.extra_rules.every(validCustomServiceRule))
    ) {
      return false;
    }
    if (ov.target !== undefined && ov.egress !== undefined) return false;
    if (ov.target !== undefined && ov.target !== "direct") return false;
    if (ov.egress !== undefined) {
      if (!identifier(ov.egress) || ov.egress === "direct" || (validEgressIDs && !validEgressIDs.has(ov.egress))) {
        return false;
      }
    }
    return (
      ov.target !== undefined ||
      ov.egress !== undefined ||
      ov.base_trunk !== undefined ||
      (Array.isArray(ov.extra_rules) && ov.extra_rules.length > 0)
    );
  });
}
function validServiceTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "display_name", "business_group", "egress_id", "folded_to_egress_id", "route_unit_id", "probe_ids", "state", "data_path",
    "selected_egress_id", "selected_route_unit_id", "selected_group", "selected_leaf", "provider_id", "region_id", "role", "qualification",
    "node_id", "node_name", "provider_name", "region_name", "rtt_ms", "alive"]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.business_group === undefined || identifier(item.business_group)) &&
    (item.egress_id === undefined || identifier(item.egress_id)) &&
    (item.folded_to_egress_id === undefined || item.folded_to_egress_id === null || identifier(item.folded_to_egress_id)) &&
    (item.route_unit_id === undefined || routeUnitId(item.route_unit_id)) &&
    (item.probe_ids === undefined || boundedIds(item.probe_ids, 16)) &&
    (item.state === undefined || routeStates.includes(item.state as string)) &&
    (item.data_path === undefined || dataPaths.includes(item.data_path as string)) &&
    (item.selected_egress_id === undefined || identifier(item.selected_egress_id)) &&
    (item.selected_route_unit_id === undefined || routeUnitId(item.selected_route_unit_id)) &&
    (item.selected_group === undefined || validDisplayText(item.selected_group, 120)) &&
    (item.selected_leaf === undefined || validDisplayText(item.selected_leaf, 120)) &&
    (item.provider_id === undefined || identifier(item.provider_id)) &&
    (item.region_id === undefined || identifier(item.region_id)) &&
    (item.role === undefined || item.role === "primary" || item.role === "reserve") &&
    (item.qualification === undefined || validQualification(item.qualification)) &&
    (item.node_id === undefined || validNodeId(item.node_id)) &&
    (item.node_name === undefined || validDisplayText(item.node_name, 120)) &&
    (item.provider_name === undefined || validDisplayText(item.provider_name, 120)) &&
    (item.region_name === undefined || validDisplayText(item.region_name, 80)) &&
    (item.rtt_ms === undefined || (magnitude(item.rtt_ms) && item.rtt_ms <= 600000)) &&
    (item.alive === undefined || typeof item.alive === "boolean");
}
function validServiceCardTelemetry(item: unknown) {
  return (
    record(item) &&
    only(item, [
      "id", "display_name", "is_custom", "preset_trunk", "base_trunk", "trunk_customized",
      "activation", "temporary", "expires_at", "remaining_seconds",
      "egress_id", "card_egress_id", "shared_egress_id", "target_mode", "manual_region_id",
      "selectable_regions", "state", "data_path", "selected_egress_id",
      "provider_id", "provider_name", "region_id", "region_name",
      "node_id", "node_name", "rtt_ms", "qualification",
    ]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    typeof item.is_custom === "boolean" &&
    (item.preset_trunk === "direct" || item.preset_trunk === "overseas") &&
    (item.base_trunk === "direct" || item.base_trunk === "overseas") &&
    typeof item.trunk_customized === "boolean" &&
    (item.activation === "follow_trunk" || item.activation === "temporary" || item.activation === "permanent") &&
    typeof item.temporary === "boolean" &&
    (item.expires_at === undefined || magnitude(item.expires_at)) &&
    (item.remaining_seconds === undefined || magnitude(item.remaining_seconds)) &&
    (item.egress_id === undefined || identifier(item.egress_id)) &&
    (item.card_egress_id === undefined || identifier(item.card_egress_id)) &&
    (item.shared_egress_id === undefined || identifier(item.shared_egress_id)) &&
    (item.target_mode === "follow_trunk" || item.target_mode === "auto" || item.target_mode === "region" || item.target_mode === "direct") &&
    (item.manual_region_id === undefined || identifier(item.manual_region_id)) &&
    (item.selectable_regions === undefined || boundedIds(item.selectable_regions, 64)) &&
    (item.state === undefined || routeStates.includes(item.state as string)) &&
    (item.data_path === undefined || dataPaths.includes(item.data_path as string)) &&
    (item.selected_egress_id === undefined || identifier(item.selected_egress_id)) &&
    (item.provider_id === undefined || identifier(item.provider_id)) &&
    (item.provider_name === undefined || validDisplayText(item.provider_name, 120)) &&
    (item.region_id === undefined || identifier(item.region_id)) &&
    (item.region_name === undefined || validDisplayText(item.region_name, 80)) &&
    (item.node_id === undefined || validNodeId(item.node_id)) &&
    (item.node_name === undefined || validDisplayText(item.node_name, 120)) &&
    (item.rtt_ms === undefined || (magnitude(item.rtt_ms) && item.rtt_ms <= 600000)) &&
    (item.qualification === undefined || validQualification(item.qualification))
  );
}
function validEgressTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "display_name", "display_order", "mode", "enabled", "temporary", "expires_at", "fallback_egress", "route_unit_ids",
    "default_route_unit_id", "state", "data_path", "selected_egress_id", "selected_route_unit_id", "selected_group", "selected_leaf",
    "provider_id", "region_id", "role", "user_mode", "manual_region_id", "automation_paused", "selectable_regions", "qualification", "node_id", "node_name",
    "provider_name", "region_name", "rtt_ms", "alive"]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.display_order === undefined || magnitude(item.display_order)) &&
    (item.mode === undefined || item.mode === "automatic" || item.mode === "manual") &&
    (item.enabled === undefined || typeof item.enabled === "boolean") &&
    (item.temporary === undefined || typeof item.temporary === "boolean") &&
    (item.expires_at === undefined || magnitude(item.expires_at)) &&
    (item.fallback_egress === undefined || identifier(item.fallback_egress)) &&
    (item.route_unit_ids === undefined || (Array.isArray(item.route_unit_ids) && item.route_unit_ids.length <= 64 && item.route_unit_ids.every(routeUnitId))) &&
    (item.default_route_unit_id === undefined || routeUnitId(item.default_route_unit_id)) &&
    (item.state === undefined || routeStates.includes(item.state as string)) &&
    (item.data_path === undefined || dataPaths.includes(item.data_path as string)) &&
    (item.selected_egress_id === undefined || identifier(item.selected_egress_id)) &&
    (item.selected_route_unit_id === undefined || routeUnitId(item.selected_route_unit_id)) &&
    (item.selected_group === undefined || validDisplayText(item.selected_group, 120)) &&
    (item.selected_leaf === undefined || validDisplayText(item.selected_leaf, 120)) &&
    (item.provider_id === undefined || identifier(item.provider_id)) &&
    (item.region_id === undefined || identifier(item.region_id)) &&
    (item.role === undefined || item.role === "primary" || item.role === "reserve") &&
    (item.user_mode === undefined || userModes.includes(item.user_mode as string)) &&
    (item.manual_region_id === undefined || identifier(item.manual_region_id)) &&
    (item.automation_paused === undefined || typeof item.automation_paused === "boolean") &&
    (item.selectable_regions === undefined || boundedIds(item.selectable_regions, 64)) &&
    (item.qualification === undefined || validQualification(item.qualification)) &&
    (item.node_id === undefined || validNodeId(item.node_id)) &&
    (item.node_name === undefined || validDisplayText(item.node_name, 120)) &&
    (item.provider_name === undefined || validDisplayText(item.provider_name, 120)) &&
    (item.region_name === undefined || validDisplayText(item.region_name, 80)) &&
    (item.rtt_ms === undefined || (magnitude(item.rtt_ms) && item.rtt_ms <= 600000)) &&
    (item.alive === undefined || typeof item.alive === "boolean");
}
function validBusinessGroupTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "display_name", "display_order", "service_ids"]) && identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.display_order === undefined || magnitude(item.display_order)) &&
    (item.service_ids === undefined || boundedIds(item.service_ids, 64));
}
const commandKinds: RemoteCommandKind[] = [
  "adopt_local_subscriptions",
  "select_exit",
  "service_card_set",
  "apply_policy",
  "refresh_subscriptions",
  "run_selection",
  "set_mode",
  "check_software_update",
  "apply_software_update",
];

export function validRoutingRule(value: unknown): value is RoutingRule {
  if (!record(value) || !only(value, ["kind", "value", "target", "egress"]))
    return false;
  if (value.kind !== "domain_suffix" && value.kind !== "ip_cidr") return false;
  if (!validDisplayText(value.value, 253) || /\s/.test(value.value))
    return false;
  if (value.target !== undefined) {
    return value.target === "direct" && value.egress === undefined;
  }
  if (value.egress !== undefined && !identifier(value.egress)) return false;
  return value.egress !== undefined;
}

export function validEgressRoutingRule(value: unknown): value is RoutingRule {
  return validRoutingRule(value);
}

export function validAutomationFields(
  value: unknown,
  requireCore = false,
): boolean {
  if (
    !record(value) ||
    !only(value, [
      "enabled",
      "selection_interval_seconds",
      "subscription_refresh_enabled",
      "subscription_refresh_interval_seconds",
      "automation_paused",
    ])
  )
    return false;
  if (requireCore) {
    if (
      typeof value.enabled !== "boolean" ||
      typeof value.subscription_refresh_enabled !== "boolean" ||
      !magnitude(value.selection_interval_seconds) ||
      !magnitude(value.subscription_refresh_interval_seconds)
    )
      return false;
  }
  if (value.enabled !== undefined && typeof value.enabled !== "boolean")
    return false;
  if (
    value.subscription_refresh_enabled !== undefined &&
    typeof value.subscription_refresh_enabled !== "boolean"
  )
    return false;
  if (
    value.automation_paused !== undefined &&
    typeof value.automation_paused !== "boolean"
  )
    return false;
  if (
    value.selection_interval_seconds !== undefined &&
    (!magnitude(value.selection_interval_seconds) ||
      value.selection_interval_seconds < 300 ||
      value.selection_interval_seconds > 86400)
  )
    return false;
  if (
    value.subscription_refresh_interval_seconds !== undefined &&
    (!magnitude(value.subscription_refresh_interval_seconds) ||
      value.subscription_refresh_interval_seconds < 3600 ||
      value.subscription_refresh_interval_seconds > 604800)
  )
    return false;
  return true;
}

const validBundleVer = (value: unknown): value is string =>
  typeof value === "string" && /^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(value);

const validSoftwareVer = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9.+_-]{1,32}$/.test(value);

const upgradeStates = ["idle", "queued", "running", "succeeded", "failed"] as const;

function validFleetSafety(value: unknown): value is FleetPolicySafety {
  return (
    record(value) &&
    only(value, ["block_proxy_quic", "tailscale_bypass", "direct_cdn_opt", "rule_bundle_pin"]) &&
    typeof value.block_proxy_quic === "boolean" &&
    typeof value.tailscale_bypass === "boolean" &&
    (value.direct_cdn_opt === undefined || typeof value.direct_cdn_opt === "boolean") &&
    (value.rule_bundle_pin === undefined || value.rule_bundle_pin === null || validBundleVer(value.rule_bundle_pin))
  );
}

function validProbeUrl(value: unknown, allowLoopback: boolean) {
  if (typeof value !== "string" || !/^https?:\/\/[^/]/.test(value) ||
      /[\s\x00-\x1f\x7f\\]/.test(value)) return false;
  try {
    const url = new URL(value);
    if (url.username || url.password || url.hash) return false;
    return url.protocol === "https:" || (allowLoopback && url.protocol === "http:" &&
      ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname));
  } catch {
    return false;
  }
}

function validProbeHost(value: unknown) {
  if (typeof value !== "string" || value.length > 253) return false;
  return isIP(value) !== 0 || value.replace(/\.$/, "").split(".").every((label) =>
    /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label),
  );
}

const validHttpStatus = (value: unknown) =>
  magnitude(value) && value >= 100 && value <= 599;

export function validFleetProbe(value: unknown, allowLoopback = false): value is FleetPolicyProbe {
  if (
    !record(value) ||
    !only(value, [
      "id", "label", "service", "enabled", "mode", "kind", "timeout_ms", "url",
      "method", "expected_status", "expected_body_contains", "reject_body_contains",
      "host", "port", "sni", "verify_cert",
    ]) ||
    typeof value.id !== "string" || !/^[a-z0-9][a-z0-9-]{0,63}$/.test(value.id) ||
    !identifier(value.service) ||
    typeof value.enabled !== "boolean" ||
    (value.mode !== "required" && value.mode !== "advisory") ||
    (value.label !== undefined && !validDisplayText(value.label, 120)) ||
    (value.timeout_ms !== undefined &&
      (!magnitude(value.timeout_ms) || value.timeout_ms < 500 || value.timeout_ms > 30000)) ||
    (value.url !== undefined && !validProbeUrl(value.url, allowLoopback)) ||
    (value.method !== undefined && value.method !== "GET" && value.method !== "HEAD") ||
    (value.expected_status !== undefined && !validHttpStatus(value.expected_status) &&
      !(Array.isArray(value.expected_status) && value.expected_status.length > 0 &&
        value.expected_status.every(validHttpStatus))) ||
    (value.expected_body_contains !== undefined && typeof value.expected_body_contains !== "string") ||
    (value.reject_body_contains !== undefined && typeof value.reject_body_contains !== "string") ||
    (value.host !== undefined && !validProbeHost(value.host)) ||
    (value.port !== undefined && (!magnitude(value.port) || value.port < 1 || value.port > 65535)) ||
    (value.sni !== undefined && !validProbeHost(value.sni)) ||
    (value.verify_cert !== undefined && typeof value.verify_cert !== "boolean")
  ) return false;

  switch (value.kind) {
    case "http":
      return value.url !== undefined;
    case "tls":
    case "ssh":
      return value.host !== undefined && value.port !== undefined;
    case "builtin":
    case "disney_region":
    case "netflix_region":
      return true;
    default:
      return false;
  }
}

function validFleetEgress(value: unknown): value is FleetPolicyEgress {
  return record(value) && only(value, [
    "display_name", "display_order", "enabled", "mode", "fallback_egress",
    "allow_regions", "exclude_regions",
  ]) && validDisplayText(value.display_name, 80) &&
    (value.display_order === undefined || magnitude(value.display_order)) &&
    typeof value.enabled === "boolean" &&
    (value.mode === "automatic" || value.mode === "manual") &&
    (value.fallback_egress === undefined || identifier(value.fallback_egress)) &&
    (value.allow_regions === undefined || boundedIds(value.allow_regions, 64)) &&
    (value.exclude_regions === undefined || boundedIds(value.exclude_regions, 64));
}

export function validFleetPolicyInput(value: unknown, allowLoopback = false): value is FleetPolicyInput {
  if (
    !record(value) ||
    !only(value, ["egresses", "service_overrides", "custom_services", "service_probes", "safety", "routing_rules", "automation", "revision", "updated_at"]) ||
    (value.revision !== undefined && !magnitude(value.revision)) ||
    (value.updated_at !== undefined && !validDisplayText(value.updated_at, 64)) ||
    !record(value.egresses) ||
    (value.custom_services !== undefined && !validCustomServices(value.custom_services)) ||
    !Array.isArray(value.service_probes) || value.service_probes.length > 16 ||
    !value.service_probes.every((probe) => validFleetProbe(probe, allowLoopback)) ||
    new Set(value.service_probes.map((probe) => probe.id)).size !== value.service_probes.length ||
    !validFleetSafety(value.safety) ||
    !Array.isArray(value.routing_rules) || value.routing_rules.length > 256 ||
    !value.routing_rules.every(validRoutingRule) ||
    !record(value.automation) || value.automation.automation_paused !== undefined ||
    !validAutomationFields(value.automation, true)
  ) return false;

  const entries = Object.entries(value.egresses);
  if (entries.length > 64) return false;
  const egresses = new Map<string, FleetPolicyEgress>();
  for (const [id, egress] of entries) {
    if (!identifier(id) || !validFleetEgress(egress)) return false;
    egresses.set(id, egress);
  }
  if (egresses.get("overseas")?.enabled !== true) return false;
  if (value.service_overrides !== undefined && !validServiceOverrides(value.service_overrides, new Set(egresses.keys()))) return false;

  for (const [id, egress] of egresses) {
    if (egress.fallback_egress === undefined) continue;
    const fallback = egresses.get(egress.fallback_egress);
    if (!fallback || (egress.enabled && !fallback.enabled)) return false;

    const seen = new Set([id]);
    let next: string | undefined = egress.fallback_egress;
    while (next !== undefined) {
      if (seen.has(next)) return false;
      seen.add(next);
      next = egresses.get(next)?.fallback_egress;
    }
  }
  return true;
}

export function validServiceCardActionPayload(value: unknown): boolean {
  if (
    !record(value) ||
    !only(value, [
      "id", "base_trunk", "reset_trunk", "reset_preset", "activation",
      "target", "target_mode", "region", "region_id",
      "ttl_seconds", "allow_regions", "exclude_regions", "reconnect",
    ]) ||
    !identifier(value.id) ||
    guardrailIds.has(value.id)
  ) {
    return false;
  }
  if (value.base_trunk !== undefined && value.base_trunk !== "direct" && value.base_trunk !== "overseas" && value.base_trunk !== "preset") return false;
  if (value.reset_trunk !== undefined && typeof value.reset_trunk !== "boolean") return false;
  if (value.reset_preset !== undefined && typeof value.reset_preset !== "boolean") return false;
  if (value.activation !== undefined && value.activation !== "follow_trunk" && value.activation !== "temporary" && value.activation !== "permanent") return false;
  const effTarget = value.target_mode ?? value.target;
  const effRegion = value.region ?? value.region_id;
  if (value.target !== undefined && value.target !== "auto" && value.target !== "region" && value.target !== "direct") return false;
  if (value.target_mode !== undefined && value.target_mode !== "auto" && value.target_mode !== "region" && value.target_mode !== "direct") return false;
  if (effTarget === "region" && !identifier(effRegion)) return false;
  if (value.region !== undefined && !identifier(value.region)) return false;
  if (value.region_id !== undefined && !identifier(value.region_id)) return false;
  if (value.ttl_seconds !== undefined && (!magnitude(value.ttl_seconds) || value.ttl_seconds < 60 || value.ttl_seconds > 604800)) return false;
  if (value.allow_regions !== undefined && !boundedIds(value.allow_regions, 64)) return false;
  if (value.exclude_regions !== undefined && !boundedIds(value.exclude_regions, 64)) return false;
  if (value.reconnect !== undefined && typeof value.reconnect !== "boolean") return false;
  return true;
}

export function validCommandReceipt(value: unknown): value is CommandReceipt {
  if (
    !record(value) ||
    !only(value, ["id", "kind", "ok", "error", "detail", "finished_at"]) ||
    typeof value.id !== "string" ||
    !/^[A-Za-z0-9_-]{6,64}$/.test(value.id) ||
    typeof value.kind !== "string" ||
    !commandKinds.includes(value.kind as RemoteCommandKind) ||
    typeof value.ok !== "boolean" ||
    !validDisplayText(value.finished_at, 64)
  )
    return false;
  if (value.error !== undefined && !validOptionalText(value.error, 120))
    return false;
  if (value.detail !== undefined && !record(value.detail)) return false;
  return true;
}

function validPolicySummary(value: unknown): value is PolicySummary {
  if (
    !record(value) ||
    !only(value, [
      "revision",
      "providers",
      "egresses",
      "services",
      "business_groups",
      "service_overrides",
      "custom_services",
      "routing_rules",
      "automation",
      "safety",
      "service_probes",
    ]) ||
    typeof value.revision !== "string" ||
    !/^[a-f0-9]{64}$/.test(value.revision)
  )
    return false;
  if (
    !Array.isArray(value.providers) ||
    value.providers.length > 32 ||
    value.providers.some(
      (item) =>
        !record(item) ||
        !only(item, [
          "id",
          "section",
          "display_name",
          "enabled",
          "role",
          "billing",
        ]) ||
        !identifier(item.id) ||
        !localSourceId(item.section) ||
        (item.display_name !== undefined &&
          !validDisplayText(item.display_name, 120)) ||
        typeof item.enabled !== "boolean" ||
        (item.role !== "primary" && item.role !== "reserve") ||
        (item.billing !== "subscription" && item.billing !== "buyout"),
    )
  )
    return false;
  if (!Array.isArray(value.egresses) || value.egresses.length > 64 || value.egresses.some((item) =>
    !record(item) || !only(item, ["id", "display_name", "enabled", "mode", "region_ids", "fallback_egress", "allow_regions", "exclude_regions"]) ||
    !identifier(item.id) || !validDisplayText(item.display_name, 80) || typeof item.enabled !== "boolean" ||
    (item.mode !== "automatic" && item.mode !== "manual") || !Array.isArray(item.region_ids) ||
    item.region_ids.length > 64 || !item.region_ids.every(identifier) ||
    (item.fallback_egress !== undefined && !identifier(item.fallback_egress)) ||
    (item.allow_regions !== undefined && !boundedIds(item.allow_regions, 64)) ||
    (item.exclude_regions !== undefined && !boundedIds(item.exclude_regions, 64)))) return false;
  if (!Array.isArray(value.services) || value.services.length > 128 || value.services.some((item) =>
    !record(item) || !only(item, ["id", "display_name", "business_group", "egress_id", "route_unit_id", "probe_ids"]) ||
    !identifier(item.id) || (item.display_name !== undefined && !validDisplayText(item.display_name, 120)) ||
    (item.business_group !== undefined && !identifier(item.business_group)) ||
    (item.egress_id !== undefined && !identifier(item.egress_id)) ||
    (item.route_unit_id !== undefined && !routeUnitId(item.route_unit_id)) ||
    (item.probe_ids !== undefined && (!Array.isArray(item.probe_ids) || item.probe_ids.length > 16 || !item.probe_ids.every(identifier))))) return false;
  if (!Array.isArray(value.business_groups) || value.business_groups.length > 32 || value.business_groups.some((item) =>
    !record(item) || !only(item, ["id", "display_name", "service_ids", "display_order"]) || !identifier(item.id) ||
    !validDisplayText(item.display_name, 120) ||
    (item.display_order !== undefined && !magnitude(item.display_order)) ||
    !Array.isArray(item.service_ids) || item.service_ids.length > 64 || !item.service_ids.every(identifier))) return false;
  if (
    !Array.isArray(value.routing_rules) ||
    value.routing_rules.length > 256 ||
    !value.routing_rules.every(validRoutingRule)
  )
    return false;
  if (value.service_overrides !== undefined && !validServiceOverrides(value.service_overrides)) return false;
  if (value.custom_services !== undefined && !validCustomServices(value.custom_services)) return false;
  if (value.safety !== undefined && !validFleetSafety(value.safety)) return false;
  if (value.service_probes !== undefined &&
      (!Array.isArray(value.service_probes) || value.service_probes.length > 16 ||
        !value.service_probes.every((probe) => validFleetProbe(probe)))) return false;
  return validAutomationFields(value.automation, true);
}

export function validHeartbeat(value: unknown): value is Heartbeat {
  if (
    !record(value) ||
    !only(value, [
      "site_id",
      "applied_revision",
      "applied_policy_revision",
      "mode",
      "route_units",
      "services",
      "service_cards",
      "egresses",
      "business_groups",
      "selection",
      "traffic",
      "quotas",
      "recovery",
      "event",
      "available_regions",
      "local_subscriptions",
      "policy_summary",
      "command_receipts",
      "managed_subscriptions_mode",
      "applied_rule_bundle_version",
      "rule_bundle_source",
      "direct_cdn_degraded_pools",
      "software_version",
      "available_software_version",
      "upgrade_state",
    ]) ||
    !siteId(value.site_id) ||
    !magnitude(value.applied_revision) ||
    (value.applied_policy_revision !== undefined && !magnitude(value.applied_policy_revision)) ||
    typeof value.mode !== "string" ||
    !mode.includes(value.mode)
  )
    return false;
  if (!Array.isArray(value.route_units) || value.route_units.length > 128 || !value.route_units.every(validRouteUnitTelemetry)) return false;
  if (!Array.isArray(value.services) || value.services.length > 128 || !value.services.every(validServiceTelemetry)) return false;
  if (value.service_cards !== undefined && (!Array.isArray(value.service_cards) || value.service_cards.length > 128 || !value.service_cards.every(validServiceCardTelemetry))) return false;
  if (!Array.isArray(value.egresses) || value.egresses.length > 64 || !value.egresses.every(validEgressTelemetry)) return false;
  if (!Array.isArray(value.business_groups) || value.business_groups.length > 64 || !value.business_groups.every(validBusinessGroupTelemetry)) return false;
  if (!validSelectionTelemetry(value.selection)) return false;
  if (
    !record(value.traffic) ||
    !only(value.traffic, [
      "upload_bps",
      "download_bps",
      "upload_bytes",
      "download_bytes",
    ]) ||
    !Object.values(value.traffic).every(magnitude)
  )
    return false;
  if (
    value.quotas !== undefined &&
    (!Array.isArray(value.quotas) ||
      value.quotas.length > 32 ||
      value.quotas.some(
        (item) =>
          !record(item) ||
          !only(item, [
            "provider",
            "provider_name",
            "remaining_bytes",
            "total_bytes",
          ]) ||
          !identifier(item.provider) ||
          (item.provider_name !== undefined &&
            !validDisplayText(item.provider_name, 120)) ||
          (item.remaining_bytes !== undefined &&
            !magnitude(item.remaining_bytes)) ||
          (item.total_bytes !== undefined && !magnitude(item.total_bytes)),
      ))
  )
    return false;
  if (
    value.available_regions !== undefined &&
    (!Array.isArray(value.available_regions) ||
      value.available_regions.length > 64 ||
      value.available_regions.some(
        (item) =>
          !record(item) ||
          !only(item, ["id", "name", "available_count"]) ||
          !identifier(item.id) ||
          !validDisplayText(item.name, 80) ||
          (item.available_count !== undefined &&
            !magnitude(item.available_count)),
      ))
  )
    return false;
  if (
    value.local_subscriptions !== undefined &&
    (!Array.isArray(value.local_subscriptions) ||
      value.local_subscriptions.length > 32 ||
      value.local_subscriptions.some(
        (item) =>
          !record(item) ||
          !only(item, [
            "id",
            "name",
            "alias",
            "display_name",
            "user_agent",
            "quota_reset_day",
            "has_url",
            "node_count",
          ]) ||
          !localSourceId(item.id) ||
          !validDisplayText(item.name, 120) ||
          (item.alias !== undefined && !validOptionalText(item.alias, 120)) ||
          (item.display_name !== undefined &&
            !validDisplayText(item.display_name, 160)) ||
          (item.user_agent !== undefined &&
            !validOptionalText(item.user_agent, 64)) ||
          (item.quota_reset_day !== undefined &&
            item.quota_reset_day !== null &&
            (!magnitude(item.quota_reset_day) ||
              item.quota_reset_day < 1 ||
              item.quota_reset_day > 31)) ||
          typeof item.has_url !== "boolean" ||
          (item.node_count !== undefined &&
            item.node_count !== null &&
            !magnitude(item.node_count)),
      ))
  )
    return false;
  if (
    value.policy_summary !== undefined &&
    !validPolicySummary(value.policy_summary)
  )
    return false;
  if (
    value.command_receipts !== undefined &&
    (!Array.isArray(value.command_receipts) ||
      value.command_receipts.length > 32 ||
      !value.command_receipts.every(validCommandReceipt))
  )
    return false;
  if (
    value.managed_subscriptions_mode !== undefined &&
    value.managed_subscriptions_mode !== "cloud" &&
    value.managed_subscriptions_mode !== "local"
  )
    return false;
  if (
    value.applied_rule_bundle_version !== undefined &&
    !validBundleVer(value.applied_rule_bundle_version)
  )
    return false;
  if (
    value.rule_bundle_source !== undefined &&
    value.rule_bundle_source !== "cloud" &&
    value.rule_bundle_source !== "release_feed" &&
    value.rule_bundle_source !== "bundled_seed"
  )
    return false;
  if (
    value.direct_cdn_degraded_pools !== undefined &&
    !boundedIds(value.direct_cdn_degraded_pools, 32)
  )
    return false;
  if (
    value.software_version !== undefined &&
    !validSoftwareVer(value.software_version)
  )
    return false;
  if (
    value.available_software_version !== undefined &&
    !validSoftwareVer(value.available_software_version)
  )
    return false;
  if (
    value.upgrade_state !== undefined &&
    (typeof value.upgrade_state !== "string" ||
      !upgradeStates.includes(value.upgrade_state as (typeof upgradeStates)[number]))
  )
    return false;
  return (
    (value.recovery === undefined || typeof value.recovery === "boolean") &&
    (value.event === undefined ||
      (typeof value.event === "string" && events.includes(value.event)))
  );
}

export function snapshot(
  old: Snapshot | null,
  value: Heartbeat,
  now: number,
): Snapshot {
  const window = 600000;
  const at = new Date(Math.floor(now / window) * window).toISOString();
  const sample: Trend = { at, ...value.traffic };
  const delays = value.egresses.flatMap((item) =>
    item.rtt_ms === undefined ? [] : [item.rtt_ms],
  );
  if (delays.length)
    sample.rtt_ms = Math.round(
      delays.reduce((sum, delay) => sum + delay, 0) / delays.length,
    );
  const trend = (old?.trend ?? []).filter(
    (point) => point.at !== at && Date.parse(point.at) >= now - 86400000,
  );
  trend.push(sample);
  return {
    last_seen_at: new Date(now).toISOString(),
    latest: value,
    trend: trend.slice(-144),
  };
}
