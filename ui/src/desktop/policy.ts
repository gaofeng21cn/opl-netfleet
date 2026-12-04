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
      display_name: item.displayName, enabled: item.enabled, mode: item.mode,
      ...(item.scope !== undefined ? { scope: item.scope } : {}),
      fallback_egress: item.fallbackEgress ?? null,
      ...(item.regionSwitchMarginMs !== undefined ? { region_switch_margin_ms: item.regionSwitchMarginMs } : {}),
      ...(item.leafSwitchMarginMs !== undefined ? { leaf_switch_margin_ms: item.leafSwitchMarginMs } : {}),
    }])),
    service_overrides: Object.fromEntries(draft.serviceOverrides.map(item => [
      item.service,
      item.target === 'direct'
        ? (item.direct_mode === 'plain' ? { target: 'direct', direct_mode: 'plain' } : { target: 'direct' })
        : { egress: item.egress },
    ])),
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
