import type {
  CommandReceipt,
  CustomService,
  CustomServiceRule,
  FleetPolicyEgress,
  FleetPolicyInput,
  FleetPolicyProbe,
  FleetPolicySafety,
  PolicySummary,
  RemoteCommandKind,
  RoutingRule,
} from "../contracts.js";
import {
  boundedIds,
  guardrailIds,
  identifier,
  localSourceId,
  magnitude,
  only,
  record,
  routeUnitId,
  validBundleVer,
  validDisplayText,
  validHttpStatus,
  validOptionalText,
  validProbeHost,
  validProbeUrl,
} from "./primitives.js";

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

export function validServiceOverrides(value: unknown, validEgressIDs?: Set<string>) {
  if (!record(value)) return false;
  const entries = Object.entries(value);
  if (entries.length > 64) return false;
  return entries.every(([sid, ov]) => {
    if (
      !identifier(sid) ||
      !record(ov) ||
      !only(ov, [
        "base_trunk",
        "target",
        "direct_mode",
        "egress",
        "temporary",
        "expires_at",
        "extra_rules",
      ])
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
      (!Array.isArray(ov.extra_rules) ||
        ov.extra_rules.length > 64 ||
        !ov.extra_rules.every(validCustomServiceRule))
    ) {
      return false;
    }
    if (ov.target !== undefined && ov.egress !== undefined) return false;
    if (ov.target !== undefined && ov.target !== "direct") return false;
    if (ov.egress !== undefined) {
      if (
        !identifier(ov.egress) ||
        ov.egress === "direct" ||
        (validEgressIDs && !validEgressIDs.has(ov.egress))
      ) {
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

export function validFleetSafety(value: unknown): value is FleetPolicySafety {
  return (
    record(value) &&
    only(value, ["block_proxy_quic", "tailscale_bypass", "direct_cdn_opt", "rule_bundle_pin"]) &&
    typeof value.block_proxy_quic === "boolean" &&
    typeof value.tailscale_bypass === "boolean" &&
    (value.direct_cdn_opt === undefined || typeof value.direct_cdn_opt === "boolean") &&
    (value.rule_bundle_pin === undefined ||
      value.rule_bundle_pin === null ||
      validBundleVer(value.rule_bundle_pin))
  );
}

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
    !only(value, [
      "egresses", "service_overrides", "custom_services", "service_probes",
      "safety", "routing_rules", "automation", "revision", "updated_at",
    ]) ||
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
  if (
    value.service_overrides !== undefined &&
    !validServiceOverrides(value.service_overrides, new Set(egresses.keys()))
  ) {
    return false;
  }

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
  if (
    value.base_trunk !== undefined &&
    value.base_trunk !== "direct" &&
    value.base_trunk !== "overseas" &&
    value.base_trunk !== "preset"
  ) {
    return false;
  }
  if (value.reset_trunk !== undefined && typeof value.reset_trunk !== "boolean") return false;
  if (value.reset_preset !== undefined && typeof value.reset_preset !== "boolean") return false;
  if (
    value.activation !== undefined &&
    value.activation !== "follow_trunk" &&
    value.activation !== "temporary" &&
    value.activation !== "permanent"
  ) {
    return false;
  }
  const effTarget = value.target_mode ?? value.target;
  const effRegion = value.region ?? value.region_id;
  if (
    value.target !== undefined &&
    value.target !== "auto" &&
    value.target !== "region" &&
    value.target !== "direct"
  ) {
    return false;
  }
  if (
    value.target_mode !== undefined &&
    value.target_mode !== "auto" &&
    value.target_mode !== "region" &&
    value.target_mode !== "direct"
  ) {
    return false;
  }
  if (effTarget === "region" && !identifier(effRegion)) return false;
  if (value.region !== undefined && !identifier(value.region)) return false;
  if (value.region_id !== undefined && !identifier(value.region_id)) return false;
  if (
    value.ttl_seconds !== undefined &&
    (!magnitude(value.ttl_seconds) || value.ttl_seconds < 60 || value.ttl_seconds > 604800)
  ) {
    return false;
  }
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

export function validPolicySummary(value: unknown): value is PolicySummary {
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
  if (
    !Array.isArray(value.egresses) ||
    value.egresses.length > 64 ||
    value.egresses.some(
      (item) =>
        !record(item) ||
        !only(item, [
          "id",
          "display_name",
          "enabled",
          "mode",
          "region_ids",
          "fallback_egress",
          "allow_regions",
          "exclude_regions",
        ]) ||
        !identifier(item.id) ||
        !validDisplayText(item.display_name, 80) ||
        typeof item.enabled !== "boolean" ||
        (item.mode !== "automatic" && item.mode !== "manual") ||
        !Array.isArray(item.region_ids) ||
        item.region_ids.length > 64 ||
        !item.region_ids.every(identifier) ||
        (item.fallback_egress !== undefined && !identifier(item.fallback_egress)) ||
        (item.allow_regions !== undefined && !boundedIds(item.allow_regions, 64)) ||
        (item.exclude_regions !== undefined && !boundedIds(item.exclude_regions, 64)),
    )
  )
    return false;
  if (
    !Array.isArray(value.services) ||
    value.services.length > 128 ||
    value.services.some(
      (item) =>
        !record(item) ||
        !only(item, ["id", "display_name", "business_group", "egress_id", "route_unit_id", "probe_ids"]) ||
        !identifier(item.id) ||
        (item.display_name !== undefined && !validDisplayText(item.display_name, 120)) ||
        (item.business_group !== undefined && !identifier(item.business_group)) ||
        (item.egress_id !== undefined && !identifier(item.egress_id)) ||
        (item.route_unit_id !== undefined && !routeUnitId(item.route_unit_id)) ||
        (item.probe_ids !== undefined &&
          (!Array.isArray(item.probe_ids) ||
            item.probe_ids.length > 16 ||
            !item.probe_ids.every(identifier))),
    )
  )
    return false;
  if (
    !Array.isArray(value.business_groups) ||
    value.business_groups.length > 32 ||
    value.business_groups.some(
      (item) =>
        !record(item) ||
        !only(item, ["id", "display_name", "service_ids", "display_order"]) ||
        !identifier(item.id) ||
        !validDisplayText(item.display_name, 120) ||
        (item.display_order !== undefined && !magnitude(item.display_order)) ||
        !Array.isArray(item.service_ids) ||
        item.service_ids.length > 64 ||
        !item.service_ids.every(identifier),
    )
  )
    return false;
  if (
    !Array.isArray(value.routing_rules) ||
    value.routing_rules.length > 256 ||
    !value.routing_rules.every(validRoutingRule)
  )
    return false;
  if (value.service_overrides !== undefined && !validServiceOverrides(value.service_overrides))
    return false;
  if (value.custom_services !== undefined && !validCustomServices(value.custom_services))
    return false;
  if (value.safety !== undefined && !validFleetSafety(value.safety)) return false;
  if (
    value.service_probes !== undefined &&
    (!Array.isArray(value.service_probes) ||
      value.service_probes.length > 16 ||
      !value.service_probes.every((probe) => validFleetProbe(probe)))
  )
    return false;
  return validAutomationFields(value.automation, true);
}
