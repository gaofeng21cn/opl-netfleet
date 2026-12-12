import { useEffect, useMemo, useState, type FormEvent } from "react";
import type { RoutingRule } from "../../../contracts.js";
import {
  BUILTIN_PROBE_CATALOG,
  BUILTIN_SERVICE_CARDS_CATALOG,
  createRecommendedFleetPolicy,
  formatReceiptTime,
  importFleetPolicyFromSite,
  isActiveVisibleSite,
  isPolicySynced,
  type FleetPolicy,
  type FleetPolicyEgress,
  type FleetPolicyInput,
  type FleetServiceOverride,
  type Site,
} from "../../api.js";
import { IconCheck } from "../../charts.js";
import { FleetRoutingRulesPanel } from "./FleetRoutingRulesPanel.js";
import { FleetSafetyAutomationPanel } from "./FleetSafetyAutomationPanel.js";
import {
  FleetServiceCardsPanel,
  type UnifiedFleetCard,
} from "./FleetServiceCardsPanel.js";

function normalizeFleetPolicyForCompare(input: FleetPolicyInput): string {
  const cleanOverrides: Record<string, FleetServiceOverride> = {};
  for (const key of Object.keys(input.service_overrides ?? {}).sort()) {
    const ov = input.service_overrides?.[key];
    if (
      ov &&
      (ov.base_trunk ||
        ov.egress ||
        ov.target ||
        ov.direct_mode ||
        (ov.extra_rules && ov.extra_rules.length > 0))
    ) {
      cleanOverrides[key] = ov;
    }
  }
  return JSON.stringify({
    egresses: input.egresses,
    service_overrides: cleanOverrides,
    custom_services: input.custom_services ?? [],
    service_probes: input.service_probes,
    safety: {
      ...input.safety,
      direct_cdn_opt: input.safety.direct_cdn_opt ?? true,
      rule_bundle_pin: input.safety.rule_bundle_pin ?? null,
    },
    routing_rules: input.routing_rules,
    automation: input.automation,
  });
}

export function FleetPolicyView({
  policy,
  sites,
  busy,
  onSavePolicy,
  onOpenSite,
}: {
  policy: FleetPolicy | null;
  sites: Site[];
  busy: boolean;
  onSavePolicy: (input: FleetPolicyInput) => Promise<boolean>;
  onOpenSite: (siteId: string) => void;
}) {
  const serverComparable = useMemo(
    () => (policy ? normalizeFleetPolicyForCompare(policy) : ""),
    [policy],
  );

  const initialInput = useMemo<FleetPolicyInput>(() => {
    if (policy) {
      return {
        egresses: structuredClone(policy.egresses),
        service_overrides: structuredClone(policy.service_overrides ?? {}),
        custom_services: structuredClone(policy.custom_services ?? []),
        service_probes: structuredClone(policy.service_probes),
        safety: {
          ...policy.safety,
          direct_cdn_opt: policy.safety.direct_cdn_opt ?? true,
          rule_bundle_pin: policy.safety.rule_bundle_pin ?? null,
        },
        routing_rules: policy.routing_rules.map((r) => ({ ...r })),
        automation: { ...policy.automation },
      };
    }
    const onlineSite = sites.find(
      (s) => s.online && s.snapshot?.latest.policy_summary,
    );
    return onlineSite
      ? importFleetPolicyFromSite(onlineSite)
      : createRecommendedFleetPolicy();
  }, [policy, sites]);

  const [draft, setDraft] = useState<FleetPolicyInput>(initialInput);
  const [dirty, setDirty] = useState(false);
  const [ruleSearch, setRuleSearch] = useState("");
  const [newRuleKind, setNewRuleKind] = useState<"domain_suffix" | "ip_cidr">(
    "domain_suffix",
  );
  const [newRuleVal, setNewRuleVal] = useState("");
  const [newRuleTarget, setNewRuleTarget] = useState("overseas");
  const [formError, setFormError] = useState("");

  useEffect(() => {
    if (!dirty) {
      setDraft(initialInput);
    }
  }, [initialInput, dirty]);

  const hasChanges = useMemo(() => {
    if (!policy) return true;
    return normalizeFleetPolicyForCompare(draft) !== serverComparable;
  }, [draft, policy, serverComparable]);

  function updateDraft(updater: (prev: FleetPolicyInput) => FleetPolicyInput) {
    setFormError("");
    setDirty(true);
    setDraft(updater);
  }

  function updateEgress(id: string, patch: Partial<FleetPolicyEgress>) {
    updateDraft((prev) => ({
      ...prev,
      egresses: {
        ...prev.egresses,
        [id]: {
          ...prev.egresses[id],
          ...patch,
        },
      },
    }));
  }

  const allUnifiedCards = useMemo<UnifiedFleetCard[]>(() => {
    const builtins = BUILTIN_SERVICE_CARDS_CATALOG.map((b) => {
      const ov = draft.service_overrides?.[b.id];
      const baseTrunk: "direct" | "overseas" =
        ov?.base_trunk === "direct" || ov?.base_trunk === "overseas"
          ? ov.base_trunk
          : ov?.egress === "overseas" && b.presetTrunk === "direct"
            ? "overseas"
            : ov?.target === "direct" && b.presetTrunk === "overseas"
              ? "direct"
              : b.presetTrunk;
      const eg = draft.egresses[b.cardEgressId];
      const independent = Boolean(eg?.enabled) && ov?.target !== "direct";
      const directMode: "smart" | "plain" =
        ov?.direct_mode === "plain" ? "plain" : "smart";
      const extraRules = ov?.extra_rules ?? [];
      const modified =
        baseTrunk !== b.presetTrunk ||
        independent !== b.defaultIndependent ||
        directMode === "plain" ||
        extraRules.length > 0;
      return {
        id: b.id,
        label: b.label,
        summary: b.summary,
        cardEgressId: b.cardEgressId,
        isCustom: false,
        presetTrunk: b.presetTrunk,
        baseTrunk,
        directMode,
        independent,
        egress: eg,
        rules: extraRules,
        modified,
      };
    });
    const customs = (draft.custom_services ?? []).map((cs) => {
      const eg = draft.egresses[cs.id];
      const independent = Boolean(eg?.enabled);
      return {
        id: cs.id,
        label: cs.display_name,
        summary: `自建业务卡片 · ${cs.rules.length} 条匹配规则`,
        cardEgressId: cs.id,
        isCustom: true,
        presetTrunk: cs.base_trunk,
        baseTrunk: cs.base_trunk,
        directMode: "smart" as const,
        independent,
        egress: eg,
        rules: cs.rules,
        modified: false,
      };
    });
    return [...customs, ...builtins];
  }, [draft.custom_services, draft.egresses, draft.service_overrides]);

  const builtinIds = useMemo(
    () => new Set(BUILTIN_PROBE_CATALOG.map((b) => b.id)),
    [],
  );
  const customProbes = useMemo(
    () => draft.service_probes.filter((p) => !builtinIds.has(p.id)),
    [draft.service_probes, builtinIds],
  );
  const egressEntries = useMemo(
    () =>
      Object.entries(draft.egresses).sort(
        (a, b) =>
          (a[1].display_order ?? 999) - (b[1].display_order ?? 999) ||
          a[0].localeCompare(b[0]),
      ),
    [draft.egresses],
  );
  const filteredRules = useMemo(() => {
    const q = ruleSearch.trim().toLowerCase();
    return draft.routing_rules
      .map((rule, idx) => ({ rule, idx }))
      .filter(
        ({ rule }) =>
          !q ||
          rule.value.toLowerCase().includes(q) ||
          (rule.egress ?? "direct").toLowerCase().includes(q),
      );
  }, [draft.routing_rules, ruleSearch]);

  const sitesWithSummary = useMemo(
    () => sites.filter((s) => !!s.snapshot?.latest.policy_summary),
    [sites],
  );
  const visiblePolicySites = useMemo(
    () => sites.filter((s) => isActiveVisibleSite(s)),
    [sites],
  );
  const dormantMobileCount = sites.length - visiblePolicySites.length;

  function addRoutingRule(event: FormEvent) {
    event.preventDefault();
    const cleaned = newRuleVal.trim();
    if (!cleaned) return;
    if (
      newRuleKind === "domain_suffix" &&
      (!/^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])$/.test(cleaned) ||
        !cleaned.includes("."))
    ) {
      setFormError("域名后缀格式不正确（例如 example.com）。");
      return;
    }
    const nextRule: RoutingRule =
      newRuleTarget === "direct"
        ? { kind: newRuleKind, value: cleaned, target: "direct" }
        : { kind: newRuleKind, value: cleaned, egress: newRuleTarget };
    updateDraft((prev) => ({
      ...prev,
      routing_rules: [nextRule, ...prev.routing_rules],
    }));
    setNewRuleVal("");
  }

  async function saveAll() {
    setFormError("");
    const ok = await onSavePolicy(draft);
    if (ok) setDirty(false);
  }

  return (
    <div className={hasChanges ? "page-stack has-apply-bar" : "page-stack"}>
      <div className="page-header">
        <div>
          <h1>统一策略</h1>
          <p className="muted">
            一次定义全网网关的业务分流卡片、资格探针、防失联护栏与调度周期；保存后自动同步全部在线站点，同时保留各站本地未到期的限时切区。
          </p>
        </div>
        <div className="header-actions">
          {sitesWithSummary.length > 0 && (
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={() =>
                updateDraft(() => importFleetPolicyFromSite(sitesWithSummary[0]))
              }
            >
              <span>从「{sitesWithSummary[0].name}」导入基线</span>
            </button>
          )}
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={() => updateDraft(() => createRecommendedFleetPolicy())}
          >
            <span>恢复推荐预设</span>
          </button>
        </div>
      </div>

      <section className="panel" aria-labelledby="fleet-sync-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-sync-heading">各站点策略对齐状态</h2>
            <span className="count-badge tabular">
              {policy ? `当前版本 v${policy.revision}` : "尚未发布统一策略"}
            </span>
          </div>
          {policy?.updated_at && (
            <span className="mono-xs muted">
              最近发布：{formatReceiptTime(policy.updated_at)}
            </span>
          )}
        </div>
        <div className="fleet-sync-strip">
          {visiblePolicySites.length > 0 ? (
            visiblePolicySites.map((site) => {
              const synced = isPolicySynced(site, policy);
              const appliedRev =
                site.snapshot?.latest.applied_policy_revision ?? 0;
              return (
                <button
                  key={site.id}
                  type="button"
                  className="fleet-site-pill"
                  onClick={() => onOpenSite(site.id)}
                >
                  <span
                    className={`status-dot is-${
                      !site.online
                        ? "offline"
                        : synced
                          ? "online"
                          : "attention"
                    }`}
                    aria-hidden="true"
                  />
                  <strong>{site.name}</strong>
                  <span className="mono-xs muted tabular">
                    {!site.online
                      ? "离线"
                      : !policy
                        ? "使用本机策略"
                        : synced
                          ? `已对齐 v${appliedRev}`
                          : `同步中 (v${appliedRev} → v${policy.revision})`}
                  </span>
                </button>
              );
            })
          ) : dormantMobileCount === 0 ? (
            <span className="muted mono-xs">
              暂无已接入网关，保存后的统一策略将在设备配对上线后自动下发。
            </span>
          ) : null}
          {dormantMobileCount > 0 && (
            <span className="mono-xs muted">
              另有 {dormantMobileCount} 台移动设备休眠中，下次使用时将自动同步
            </span>
          )}
        </div>
      </section>

      {formError && (
        <div className="callout is-danger" role="alert">
          <span>{formError}</span>
          <button
            type="button"
            className="btn-inline-link"
            onClick={() => setFormError("")}
          >
            关闭
          </button>
        </div>
      )}

      <FleetServiceCardsPanel
        draft={draft}
        allUnifiedCards={allUnifiedCards}
        customProbes={customProbes}
        busy={busy}
        onError={setFormError}
        updateDraft={updateDraft}
        updateEgress={updateEgress}
      />

      <FleetSafetyAutomationPanel
        draft={draft}
        busy={busy}
        updateDraft={updateDraft}
      />

      <FleetRoutingRulesPanel
        draft={draft}
        egressEntries={egressEntries}
        filteredRules={filteredRules}
        ruleSearch={ruleSearch}
        newRuleKind={newRuleKind}
        newRuleVal={newRuleVal}
        newRuleTarget={newRuleTarget}
        busy={busy}
        onRuleSearchChange={setRuleSearch}
        onNewRuleKindChange={setNewRuleKind}
        onNewRuleValChange={setNewRuleVal}
        onNewRuleTargetChange={setNewRuleTarget}
        onAddRoutingRule={addRoutingRule}
        updateDraft={updateDraft}
      />


      {hasChanges && (
        <div className="apply-bar" role="region" aria-label="保存统一策略">
          <div className="apply-bar-copy">
            <strong>
              {policy ? "统一策略有未保存的修改" : "尚未发布初始统一策略"}
            </strong>
            <span className="muted">
              点击保存后将递增策略版本并自动同步至全部在线网关站点。
            </span>
          </div>
          <div className="header-actions">
            {policy && (
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() => {
                  setDirty(false);
                  setDraft(initialInput);
                }}
              >
                放弃修改
              </button>
            )}
            <button
              type="button"
              className="btn primary"
              disabled={busy}
              onClick={() => void saveAll()}
            >
              <IconCheck />
              <span>{busy ? "正在发布…" : "保存并同步全部站点"}</span>
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
