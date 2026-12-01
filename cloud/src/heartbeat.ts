import type {
  CommandReceipt,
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
export const sourceId = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9_-]{1,47}$/.test(value);
export const localSourceId = (value: unknown): value is string =>
  typeof value === "string" && /^[A-Za-z0-9_-]{1,48}$/.test(value);
export const identifier = (value: unknown): value is string =>
  typeof value === "string" && /^[a-z][a-z0-9_-]{0,47}$/i.test(value);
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
const boundedIds = (value: unknown, limit: number) =>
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
function validServiceTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "display_name", "business_group", "egress_id", "route_unit_id", "probe_ids", "state", "data_path",
    "selected_egress_id", "selected_route_unit_id", "selected_group", "selected_leaf", "provider_id", "region_id", "role", "qualification",
    "node_id", "node_name", "provider_name", "region_name", "rtt_ms", "alive"]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.business_group === undefined || identifier(item.business_group)) &&
    (item.egress_id === undefined || identifier(item.egress_id)) &&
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
function validEgressTelemetry(item: unknown) {
  return record(item) && only(item, ["id", "display_name", "display_order", "mode", "enabled", "fallback_egress", "route_unit_ids",
    "default_route_unit_id", "state", "data_path", "selected_egress_id", "selected_route_unit_id", "selected_group", "selected_leaf",
    "provider_id", "region_id", "role", "user_mode", "manual_region_id", "automation_paused", "selectable_regions", "node_id", "node_name",
    "provider_name", "region_name", "rtt_ms", "alive"]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.display_order === undefined || magnitude(item.display_order)) &&
    (item.mode === undefined || item.mode === "automatic" || item.mode === "manual") &&
    (item.enabled === undefined || typeof item.enabled === "boolean") &&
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
  "apply_policy",
  "refresh_subscriptions",
  "run_selection",
  "set_mode",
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
      "routing_rules",
      "automation",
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
  if (!Array.isArray(value.egresses) || value.egresses.length > 32 || value.egresses.some((item) =>
    !record(item) || !only(item, ["id", "display_name", "enabled", "mode", "region_ids", "fallback_egress"]) ||
    !identifier(item.id) || !validDisplayText(item.display_name, 80) || typeof item.enabled !== "boolean" ||
    (item.mode !== "automatic" && item.mode !== "manual") || !Array.isArray(item.region_ids) ||
    item.region_ids.length > 64 || !item.region_ids.every(identifier) ||
    (item.fallback_egress !== undefined && !identifier(item.fallback_egress)))) return false;
  if (!Array.isArray(value.services) || value.services.length > 64 || value.services.some((item) =>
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
  return validAutomationFields(value.automation, true);
}

export function validHeartbeat(value: unknown): value is Heartbeat {
  if (
    !record(value) ||
    !only(value, [
      "site_id",
      "applied_revision",
      "mode",
      "route_units",
      "services",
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
    ]) ||
    !siteId(value.site_id) ||
    !magnitude(value.applied_revision) ||
    typeof value.mode !== "string" ||
    !mode.includes(value.mode)
  )
    return false;
  if (!Array.isArray(value.route_units) || value.route_units.length > 128 || !value.route_units.every(validRouteUnitTelemetry)) return false;
  if (!Array.isArray(value.services) || value.services.length > 128 || !value.services.every(validServiceTelemetry)) return false;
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
