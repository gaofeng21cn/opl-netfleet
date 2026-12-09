import type { Heartbeat, Snapshot, Trend } from "../contracts.js";
import { validCommandReceipt, validPolicySummary } from "./policy-validators.js";
import {
  boundedIds,
  dataPaths,
  heartbeatEvents,
  identifier,
  localSourceId,
  magnitude,
  only,
  operatingModes,
  record,
  routeStates,
  routeUnitId,
  siteId,
  upgradeStates,
  userModes,
  validBundleVer,
  validDisplayText,
  validNodeId,
  validOptionalText,
  validQualification,
  validSoftwareVer,
} from "./primitives.js";

function validSelectionTelemetry(value: unknown) {
  return (
    record(value) &&
    only(value, ["automatic_egress_ids", "paused_egress_ids", "automation_paused"]) &&
    (value.automatic_egress_ids === undefined || boundedIds(value.automatic_egress_ids, 64)) &&
    (value.paused_egress_ids === undefined || boundedIds(value.paused_egress_ids, 64)) &&
    (value.automation_paused === undefined || typeof value.automation_paused === "boolean")
  );
}

function validRouteUnitTelemetry(item: unknown) {
  return (
    record(item) &&
    only(item, [
      "id", "egress_id", "name", "required_probe_ids", "service_ids", "state", "data_path",
      "selected_group", "selected_leaf", "provider_id", "region_id", "role",
      "fallback_route_unit_id", "qualification",
    ]) &&
    routeUnitId(item.id) &&
    identifier(item.egress_id) &&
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
    (item.qualification === undefined || validQualification(item.qualification))
  );
}

function validServiceTelemetry(item: unknown) {
  return (
    record(item) &&
    only(item, [
      "id", "display_name", "business_group", "egress_id", "folded_to_egress_id",
      "route_unit_id", "probe_ids", "state", "data_path", "selected_egress_id",
      "selected_route_unit_id", "selected_group", "selected_leaf", "provider_id",
      "region_id", "role", "qualification", "node_id", "node_name",
      "provider_name", "region_name", "rtt_ms", "alive",
    ]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.business_group === undefined || identifier(item.business_group)) &&
    (item.egress_id === undefined || identifier(item.egress_id)) &&
    (item.folded_to_egress_id === undefined ||
      item.folded_to_egress_id === null ||
      identifier(item.folded_to_egress_id)) &&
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
    (item.alive === undefined || typeof item.alive === "boolean")
  );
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
    (item.activation === "follow_trunk" ||
      item.activation === "temporary" ||
      item.activation === "permanent") &&
    typeof item.temporary === "boolean" &&
    (item.expires_at === undefined || magnitude(item.expires_at)) &&
    (item.remaining_seconds === undefined || magnitude(item.remaining_seconds)) &&
    (item.egress_id === undefined || identifier(item.egress_id)) &&
    (item.card_egress_id === undefined || identifier(item.card_egress_id)) &&
    (item.shared_egress_id === undefined || identifier(item.shared_egress_id)) &&
    (item.target_mode === "follow_trunk" ||
      item.target_mode === "auto" ||
      item.target_mode === "region" ||
      item.target_mode === "direct") &&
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
  return (
    record(item) &&
    only(item, [
      "id", "display_name", "display_order", "mode", "enabled", "temporary", "expires_at",
      "fallback_egress", "route_unit_ids", "default_route_unit_id", "state", "data_path",
      "selected_egress_id", "selected_route_unit_id", "selected_group", "selected_leaf",
      "provider_id", "region_id", "role", "user_mode", "manual_region_id",
      "automation_paused", "selectable_regions", "qualification", "node_id", "node_name",
      "provider_name", "region_name", "rtt_ms", "alive",
    ]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.display_order === undefined || magnitude(item.display_order)) &&
    (item.mode === undefined || item.mode === "automatic" || item.mode === "manual") &&
    (item.enabled === undefined || typeof item.enabled === "boolean") &&
    (item.temporary === undefined || typeof item.temporary === "boolean") &&
    (item.expires_at === undefined || magnitude(item.expires_at)) &&
    (item.fallback_egress === undefined || identifier(item.fallback_egress)) &&
    (item.route_unit_ids === undefined ||
      (Array.isArray(item.route_unit_ids) &&
        item.route_unit_ids.length <= 64 &&
        item.route_unit_ids.every(routeUnitId))) &&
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
    (item.alive === undefined || typeof item.alive === "boolean")
  );
}

function validBusinessGroupTelemetry(item: unknown) {
  return (
    record(item) &&
    only(item, ["id", "display_name", "display_order", "service_ids"]) &&
    identifier(item.id) &&
    (item.display_name === undefined || validDisplayText(item.display_name, 120)) &&
    (item.display_order === undefined || magnitude(item.display_order)) &&
    (item.service_ids === undefined || boundedIds(item.service_ids, 64))
  );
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
    !operatingModes.includes(value.mode)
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
      (typeof value.event === "string" && heartbeatEvents.includes(value.event)))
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
