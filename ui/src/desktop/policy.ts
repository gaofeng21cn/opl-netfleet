import { createConfigDraft, type ConfigDraft } from '../config/model';
import type { DeviceConfigSnapshot } from '../types';
import type { DesktopSnapshot } from './types';

export function toDesktopDraft(snapshot: DesktopSnapshot): ConfigDraft {
  if (!snapshot.status || !snapshot.config) throw new Error(snapshot.configError || '业务配置尚不可读取。');
  const draft = createConfigDraft(snapshot.status, snapshot.config);
  const order = new Map(snapshot.status.egresses.map((item, index) => [item.id, index]));
  draft.egresses.sort((a, b) => (order.get(a.id) ?? Infinity) - (order.get(b.id) ?? Infinity));
  return draft;
}

// Send editor fields, not a reconstructed policy. The shared configuration owner
// merges them with its authoritative policy and rejects stale revisions.
export function desktopConfigRequest(config: DeviceConfigSnapshot, draft: ConfigDraft): Record<string, unknown> {
  return {
    revision: config.revision,
    policy_source: { kind: draft.policySource.kind, ref: draft.policySource.ref },
    recovery_profile_ref: draft.recoveryProfile.ref,
    providers: Object.fromEntries(draft.providers.map(item => [item.id, {
      section: item.section, enabled: item.enabled, role: item.role, billing: item.billing, region_ids: item.regionIds,
    }])),
    regions: Object.fromEntries(draft.regions.map(item => [item.id, { display_name: item.displayName, mode: item.mode }])),
    egresses: Object.fromEntries(draft.egresses.map(item => [item.id, {
      display_name: item.displayName,
      ...(item.displayOrder !== undefined ? { display_order: item.displayOrder } : {}),
      enabled: item.enabled,
      mode: item.mode,
      ...(item.manualRegion !== undefined ? { manual_region: item.manualRegion } : {}),
      ...(item.temporary !== undefined ? { temporary: item.temporary } : {}),
      ...(item.expiresAt !== undefined ? { expires_at: item.expiresAt } : {}),
      ...(item.scope !== undefined ? { scope: item.scope } : {}),
      fallback_egress: item.fallbackEgress ?? null,
      ...(item.regionSwitchMarginMs !== undefined ? { region_switch_margin_ms: item.regionSwitchMarginMs } : {}),
      ...(item.leafSwitchMarginMs !== undefined ? { leaf_switch_margin_ms: item.leafSwitchMarginMs } : {}),
    }])),
    service_overrides: Object.fromEntries(
      draft.serviceOverrides
        .map(item => {
          const payload: Record<string, unknown> = {};
          if (item.target === 'direct') {
            payload.target = 'direct';
            if (item.direct_mode === 'plain') payload.direct_mode = 'plain';
          } else if (item.egress) {
            payload.egress = item.egress;
          }
          if (item.base_trunk) payload.base_trunk = item.base_trunk;
          if (item.temporary && item.expires_at) {
            payload.temporary = true;
            payload.expires_at = item.expires_at;
          }
          if (item.extra_rules && item.extra_rules.length > 0) payload.extra_rules = item.extra_rules;
          return [item.service, payload] as const;
        })
        .filter(([, payload]) => Object.keys(payload).length > 0),
    ),
    custom_services: draft.customServices,
    routing_rules: draft.routingRules,
    service_probes: draft.serviceProbes,
    automation: {
      enabled: draft.automation.enabled, selection_interval_seconds: draft.automation.selectionIntervalSeconds,
      subscription_refresh_enabled: draft.automation.subscriptionRefreshEnabled,
      subscription_refresh_interval_seconds: draft.automation.subscriptionRefreshIntervalSeconds,
      rule_refresh_enabled: draft.platformFeatures.ruleRefresh ? (draft.automation.ruleRefreshEnabled ?? false) : false,
      rule_refresh_interval_seconds: draft.automation.ruleRefreshIntervalSeconds ?? 604800,
    },
    safety: {
      region_switch_margin_ms: draft.safety.regionSwitchMarginMs,
      leaf_switch_margin_ms: draft.safety.leafSwitchMarginMs,
      runtime_grace_seconds: draft.safety.runtimeGraceSeconds,
      ...(draft.safety.healthcheckIntervalSeconds !== undefined ? { healthcheck_interval_seconds: draft.safety.healthcheckIntervalSeconds } : {}),
      latency_url: draft.safety.latencyUrl, path_probe_url: draft.safety.pathProbeUrl,
      guard_probe_url: draft.safety.guardProbeUrl,
      block_proxy_quic: draft.safety.blockProxyQuic,
      tailscale_bypass: draft.safety.tailscaleBypass,
      direct_cdn_opt: draft.safety.directCdnOpt,
    },
  };
}
