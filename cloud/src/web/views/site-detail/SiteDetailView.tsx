import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import type { RemoteCommandKind, RoutingRule } from "../../../contracts.js";
import {
  classifySite,
  evaluateSiteSync,
  formatBps,
  formatBytes,
  formatEvent,
  formatMode,
  formatRelativeTime,
  formatRuleKind,
  formatSourceDisplay,
  hasSoftwareUpdate,
  hasUnadoptedLocalSubscriptions,
  heartbeatEgresses,
  heartbeatEnabledEgresses,
  policyEgresses,
  resolveSiteServiceCards,
  routingRuleEgress,
  shouldShowSiteId,
  siteHealthLabel,
  siteMedianRtt,
  type FleetPolicy,
  type HeartbeatServiceCard,
  type Site,
  type SiteConfigPatch,
  type Source,
} from "../../api.js";
import { IconCheck, IconEdit, IconRefresh } from "../../charts.js";
import { CloudServiceCardModal } from "../../components/service-card-modal.js";
import type { InspectorTarget } from "../../inspector.js";
import { SiteDetailHeaderAndKpi } from "./SiteDetailHeaderAndKpi.js";
import { SiteExitsTab } from "./SiteExitsTab.js";
import { SitePairingTab } from "./SitePairingTab.js";
import { SiteRoutingTab } from "./SiteRoutingTab.js";
import { SiteSettingsTab, type AutomationDraft } from "./SiteSettingsTab.js";
import { SiteSubscriptionsTab } from "./SiteSubscriptionsTab.js";

type SiteTab = "exits" | "subscriptions" | "routing" | "settings" | "pairing";

export function SiteDetailView({
  site,
  sites,
  sources,
  fleetPolicy,
  inspector,
  busy,
  onRenameSite,
  onSaveSiteConfig,
  onDispatchAction,
  onRotateToken,
  onRevokeToken,
  onDeleteSite,
  onOpenSubscriptions,
  onOpenPolicy,
  onInspect,
}: {
  site: Site;
  sites: Site[];
  sources: Source[];
  fleetPolicy: FleetPolicy | null;
  inspector: InspectorTarget;
  busy: boolean;
  onRenameSite: (site: Site) => void;
  onSaveSiteConfig: (siteId: string, patch: SiteConfigPatch) => Promise<boolean>;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onRotateToken: (site: Site) => void;
  onRevokeToken: (site: Site) => void;
  onDeleteSite: (site: Site) => void;
  onOpenSubscriptions: () => void;
  onOpenPolicy: () => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [tab, setTab] = useState<SiteTab>("exits");
  const tabRefs = useRef<(HTMLButtonElement | null)[]>([]);

  const latest = site.snapshot?.latest;
  const trend = site.snapshot?.trend ?? [];
  const policySummary = latest?.policy_summary;
  const availableRegions = latest?.available_regions ?? [];

  const initialRoles = useMemo(() => {
    const roles: Record<string, "primary" | "reserve"> = {
      ...(site.provider_roles ?? {}),
    };
    for (const p of policySummary?.providers ?? []) {
      if (!roles[p.section]) roles[p.section] = p.role;
      if (!roles[p.id]) roles[p.id] = p.role;
    }
    return roles;
  }, [site.provider_roles, policySummary]);

  const initialAutomation = useMemo<AutomationDraft>(
    () => ({
      enabled: policySummary?.automation.enabled ?? true,
      selection_interval_seconds:
        policySummary?.automation.selection_interval_seconds ?? 1800,
      subscription_refresh_enabled:
        policySummary?.automation.subscription_refresh_enabled ?? true,
      subscription_refresh_interval_seconds:
        policySummary?.automation.subscription_refresh_interval_seconds ?? 43200,
    }),
    [policySummary],
  );

  const [draftGrants, setDraftGrants] = useState<string[]>(site.grants);
  const [draftRoles, setDraftRoles] = useState<Record<string, "primary" | "reserve">>(
    initialRoles,
  );
  const [draftRules, setDraftRules] = useState<RoutingRule[]>(
    policySummary?.routing_rules ?? [],
  );
  const [draftAutomation, setDraftAutomation] = useState<AutomationDraft>(
    initialAutomation,
  );
  const [draftMode, setDraftMode] = useState<"netfleet" | "mihomo" | "openwrt">(
    latest?.mode === "mihomo" || latest?.mode === "openwrt"
      ? latest.mode
      : "netfleet",
  );
  const [allowOfflineDisconnect, setAllowOfflineDisconnect] = useState(false);

  const [localRulesOverride, setLocalRulesOverride] = useState(false);
  const [localAutoOverride, setLocalAutoOverride] = useState(false);
  const [pendingExitId, setPendingExitId] = useState<string | null>(null);

  const [dirtySections, setDirtySections] = useState<{
    grants: boolean;
    roles: boolean;
    rules: boolean;
    automation: boolean;
    mode: boolean;
  }>({
    grants: false,
    roles: false,
    rules: false,
    automation: false,
    mode: false,
  });

  const [newRuleKind, setNewRuleKind] = useState<"domain_suffix" | "ip_cidr">(
    "domain_suffix",
  );
  const [newRuleValue, setNewRuleValue] = useState("");
  const [newRuleTarget, setNewRuleTarget] = useState("direct");
  const [ruleSearch, setRuleSearch] = useState("");
  const [ruleTargetFilter, setRuleTargetFilter] = useState("all");
  const [configError, setConfigError] = useState("");
  const [quickCard, setQuickCard] = useState<HeartbeatServiceCard | null>(null);

  const siteServiceCards = useMemo(() => resolveSiteServiceCards(latest), [latest]);
  const directFoldedCards = useMemo(
    () =>
      siteServiceCards.filter(
        (c) => c.base_trunk === "direct" && c.activation === "follow_trunk",
      ),
    [siteServiceCards],
  );
  const directActiveCards = useMemo(
    () =>
      siteServiceCards.filter(
        (c) => c.base_trunk === "direct" && c.activation !== "follow_trunk",
      ),
    [siteServiceCards],
  );
  const overseasFoldedCards = useMemo(
    () =>
      siteServiceCards.filter(
        (c) => c.base_trunk === "overseas" && c.activation === "follow_trunk",
      ),
    [siteServiceCards],
  );
  const overseasDirectOverrideCards = useMemo(
    () =>
      siteServiceCards.filter(
        (c) =>
          c.base_trunk === "overseas" &&
          c.activation !== "follow_trunk" &&
          c.target_mode === "direct",
      ),
    [siteServiceCards],
  );
  const cardByEgressId = useMemo(() => {
    const map = new Map<string, HeartbeatServiceCard>();
    for (const c of siteServiceCards) {
      if (
        c.activation !== "follow_trunk" &&
        c.egress_id &&
        c.egress_id !== "direct" &&
        c.egress_id !== "overseas"
      ) {
        map.set(c.egress_id, c);
      }
      if (
        c.activation !== "follow_trunk" &&
        c.card_egress_id &&
        !map.has(c.card_egress_id)
      ) {
        map.set(c.card_egress_id, c);
      }
    }
    return map;
  }, [siteServiceCards]);

  useEffect(() => {
    setDirtySections({
      grants: false,
      roles: false,
      rules: false,
      automation: false,
      mode: false,
    });
    setLocalRulesOverride(false);
    setLocalAutoOverride(false);
    setPendingExitId(null);
    setDraftGrants(site.grants);
    setDraftRoles(initialRoles);
    setDraftRules(policySummary?.routing_rules ?? []);
    setDraftAutomation(initialAutomation);
    setDraftMode(
      latest?.mode === "mihomo" || latest?.mode === "openwrt"
        ? latest.mode
        : "netfleet",
    );
    setAllowOfflineDisconnect(false);
    setRuleSearch("");
    setRuleTargetFilter("all");
    setConfigError("");
    setQuickCard(null);
    const firstEgress = policyEgresses(latest)[0]?.id;
    setNewRuleTarget(firstEgress || "direct");
  }, [site.id]);

  useEffect(() => {
    if (!dirtySections.grants) setDraftGrants(site.grants);
  }, [site.grants, dirtySections.grants]);

  useEffect(() => {
    if (!dirtySections.roles) setDraftRoles(initialRoles);
  }, [initialRoles, dirtySections.roles]);

  useEffect(() => {
    if (!dirtySections.rules) setDraftRules(policySummary?.routing_rules ?? []);
  }, [policySummary?.routing_rules, dirtySections.rules]);

  useEffect(() => {
    if (!dirtySections.automation) setDraftAutomation(initialAutomation);
  }, [initialAutomation, dirtySections.automation]);

  useEffect(() => {
    if (!dirtySections.mode && latest?.mode) {
      if (
        latest.mode === "netfleet" ||
        latest.mode === "mihomo" ||
        latest.mode === "openwrt"
      ) {
        setDraftMode(latest.mode);
      }
    }
  }, [latest?.mode, dirtySections.mode]);

  const { health, reasons } = classifySite(site, fleetPolicy);
  const sync = evaluateSiteSync(site, fleetPolicy);

  const normalizedDraftGrants = [...new Set(draftGrants)].sort();
  const normalizedSavedGrants = [...new Set(site.grants)].sort();
  const grantsDirty =
    normalizedDraftGrants.join(",") !== normalizedSavedGrants.join(",");

  const rolesDirty = useMemo(() => {
    for (const id of normalizedDraftGrants) {
      const a = draftRoles[id] ?? "primary";
      const b = initialRoles[id] ?? "primary";
      if (a !== b) return true;
    }
    return false;
  }, [normalizedDraftGrants, draftRoles, initialRoles]);

  const rulesDirty = useMemo(
    () =>
      JSON.stringify(draftRules) !==
      JSON.stringify(policySummary?.routing_rules ?? []),
    [draftRules, policySummary?.routing_rules],
  );

  const automationDirty = useMemo(
    () => JSON.stringify(draftAutomation) !== JSON.stringify(initialAutomation),
    [draftAutomation, initialAutomation],
  );

  const savedMode =
    latest?.mode === "mihomo" || latest?.mode === "openwrt"
      ? latest.mode
      : "netfleet";
  const modeDirty = !!latest?.mode && draftMode !== savedMode;

  const dirtyLabels = [
    grantsDirty && "订阅授权",
    rolesDirty && "主备角色",
    rulesDirty && "本机分流覆盖",
    modeDirty && "运行模式",
    automationDirty && "本机调度覆盖",
  ].filter((item): item is string => typeof item === "string");

  const dirtyCount = dirtyLabels.length;

  function discardChanges() {
    setDirtySections({
      grants: false,
      roles: false,
      rules: false,
      automation: false,
      mode: false,
    });
    setDraftGrants(site.grants);
    setDraftRoles(initialRoles);
    setDraftRules(policySummary?.routing_rules ?? []);
    setDraftAutomation(initialAutomation);
    setDraftMode(savedMode);
    setAllowOfflineDisconnect(false);
    setConfigError("");
  }

  async function applyAllChanges() {
    setConfigError("");
    if (
      (grantsDirty || rolesDirty) &&
      normalizedDraftGrants.length > 0 &&
      !normalizedDraftGrants.some(
        (id) => (draftRoles[id] ?? "primary") === "primary",
      )
    ) {
      setConfigError("至少需要保留 1 条已授权订阅为「主用」角色。");
      setTab("subscriptions");
      return;
    }
    if (
      automationDirty &&
      (draftAutomation.selection_interval_seconds < 300 ||
        draftAutomation.selection_interval_seconds > 86400 ||
        draftAutomation.subscription_refresh_interval_seconds < 3600 ||
        draftAutomation.subscription_refresh_interval_seconds > 604800)
    ) {
      setConfigError("自动化周期数值超出允许范围，请核对后再应用。");
      setTab("settings");
      return;
    }

    const patch: SiteConfigPatch = {};
    if (grantsDirty) patch.grants = normalizedDraftGrants;
    if (rolesDirty || grantsDirty) {
      const nextRoles: Record<string, "primary" | "reserve"> = {};
      for (const id of normalizedDraftGrants) {
        nextRoles[id] = draftRoles[id] ?? "primary";
      }
      if (Object.keys(nextRoles).length > 0) patch.provider_roles = nextRoles;
    }
    if (rulesDirty) patch.routing_rules = draftRules;
    if (automationDirty) patch.automation = draftAutomation;
    if (modeDirty) {
      patch.operating_mode = {
        mode: draftMode,
        ...(draftMode !== "netfleet" && allowOfflineDisconnect
          ? { allow_offline_disconnect: true }
          : {}),
      };
    }

    const ok = await onSaveSiteConfig(site.id, patch);
    if (ok) discardChanges();
  }

  async function handleImmediateExitChange(egressId: string, rawValue: string) {
    setPendingExitId(egressId);
    try {
      if (rawValue === "automatic") {
        await onDispatchAction(site.id, "select_exit", {
          egress_id: egressId,
          mode: "automatic",
        });
      } else if (rawValue.startsWith("region:")) {
        await onDispatchAction(site.id, "select_exit", {
          egress_id: egressId,
          mode: "region",
          region_id: rawValue.slice(7),
        });
      }
    } finally {
      setPendingExitId(null);
    }
  }

  function addRoutingRule() {
    setConfigError("");
    const cleaned = newRuleValue.trim();
    if (!cleaned || /\s/.test(cleaned) || cleaned.length > 253) {
      setConfigError(
        "请填写合法的域名后缀（如 openai.com）或 IP 网段（如 10.0.0.0/8）。",
      );
      return;
    }
    const nextRule: RoutingRule =
      newRuleTarget === "direct"
        ? { kind: newRuleKind, value: cleaned, target: "direct" }
        : { kind: newRuleKind, value: cleaned, egress: newRuleTarget };
    setDirtySections((prev) => ({ ...prev, rules: true }));
    setDraftRules((prev) => [...prev, nextRule]);
    setNewRuleValue("");
  }

  const tabs: { id: SiteTab; label: string; count?: number }[] = [
    { id: "exits", label: "概览与出口", count: heartbeatEnabledEgresses(latest).length },
    { id: "subscriptions", label: "订阅与主备", count: site.grants.length },
    {
      id: "routing",
      label: "分流规则",
      count: draftRules.length,
    },
    { id: "settings", label: "运行与自动化" },
    { id: "pairing", label: "设备接入" },
  ];

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number) {
    let next = idx;
    if (event.key === "ArrowRight") next = (idx + 1) % tabs.length;
    else if (event.key === "ArrowLeft") next = (idx - 1 + tabs.length) % tabs.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = tabs.length - 1;
    else return;

    event.preventDefault();
    setTab(tabs[next].id);
    tabRefs.current[next]?.focus();
  }

  const mergedQuotas = useMemo(() => {
    const reportedMap = new Map(
      (latest?.quotas ?? []).map((q) => [q.provider, q] as const),
    );
    const providerDisplayMap = new Map<string, string>();
    for (const src of sources) {
      providerDisplayMap.set(src.id, formatSourceDisplay(src));
      const underscored = src.id.replace(/-/g, "_");
      if (!providerDisplayMap.has(underscored)) {
        providerDisplayMap.set(underscored, formatSourceDisplay(src));
      }
    }
    for (const p of policySummary?.providers ?? []) {
      const label = p.display_name || providerDisplayMap.get(p.id) || p.id;
      providerDisplayMap.set(p.id, label);
      providerDisplayMap.set(p.section, label);
    }
    const order: string[] = [];
    const pushId = (id: string) => {
      if (id && !order.includes(id)) order.push(id);
    };
    for (const q of latest?.quotas ?? []) pushId(q.provider);
    for (const p of policySummary?.providers ?? []) {
      if (p.enabled !== false) pushId(p.section || p.id);
    }
    for (const gid of site.grants) {
      if (reportedMap.has(gid)) pushId(gid);
      else if (reportedMap.has(gid.replace(/-/g, "_"))) pushId(gid.replace(/-/g, "_"));
      else pushId(gid);
    }
    return order.map((id) => {
      const q = reportedMap.get(id) ?? reportedMap.get(id.replace(/-/g, "_"));
      const displayName = q?.provider_name || providerDisplayMap.get(id) || id;
      return {
        provider: id,
        provider_name: displayName,
        reported: !!q,
        remaining_bytes: q?.remaining_bytes,
        total_bytes: q?.total_bytes,
      };
    });
  }, [latest?.quotas, policySummary?.providers, site.grants, sources]);

  const egressChoices = useMemo(() => {
    const map = new Map<string, string>();
    for (const egress of policyEgresses(latest)) {
      map.set(egress.id, egress.display_name || egress.id);
    }
    for (const egress of heartbeatEgresses(latest)) {
      if (!map.has(egress.id)) {
        map.set(egress.id, egress.display_name || egress.name || egress.id);
      }
    }
    return [...map.entries()].map(([id, label]) => ({ id, label }));
  }, [policySummary?.egresses, latest?.egresses]);

  const filteredRules = useMemo(() => {
    const needle = ruleSearch.trim().toLowerCase();
    return draftRules
      .map((rule, origIdx) => ({ rule, origIdx }))
      .filter(({ rule }) => {
        if (ruleTargetFilter === "direct" && rule.target !== "direct") return false;
        if (
          ruleTargetFilter !== "all" &&
          ruleTargetFilter !== "direct" &&
          routingRuleEgress(rule) !== ruleTargetFilter
        ) {
          return false;
        }
        if (!needle) return true;
        const targetLabel =
          rule.target === "direct"
            ? "直连"
            : egressChoices.find((c) => c.id === routingRuleEgress(rule))?.label ??
              routingRuleEgress(rule) ??
              "";
        return (
          rule.value.toLowerCase().includes(needle) ||
          formatRuleKind(rule.kind).toLowerCase().includes(needle) ||
          targetLabel.toLowerCase().includes(needle)
        );
      });
  }, [draftRules, ruleSearch, ruleTargetFilter, egressChoices]);

  const configExample = JSON.stringify(
    {
      enabled: true,
      origin: window.location.origin,
      site_id: site.id,
      token: "<请填入 43 位一次性设备凭据>",
      sections: Object.fromEntries(
        (site.grants.length ? site.grants : ["provider-a"]).map((id) => [
          id,
          id.replace(/-/g, "_"),
        ]),
      ),
    },
    null,
    2,
  );

  const adopting = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "adopt_local_subscriptions",
  );
  const refreshing = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "refresh_subscriptions",
  );
  const selecting = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "run_selection",
  );
  const checkingUpdate = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "check_software_update",
  );
  const applyingUpdate =
    latest?.upgrade_state === "running" ||
    (site.pending_commands ?? []).some(
      (cmd) => cmd.kind === "apply_software_update",
    );
  const softwareUpdateAvailable = hasSoftwareUpdate(
    latest?.software_version,
    latest?.available_software_version,
  );

  const rulesLockedByPolicy = Boolean(fleetPolicy && !localRulesOverride);
  const autoLockedByPolicy = Boolean(fleetPolicy && !localAutoOverride);

  return (
    <div className={dirtyCount > 0 ? "page-stack has-apply-bar" : "page-stack"}>
      <SiteDetailHeaderAndKpi
        site={site}
        sites={sites}
        latest={latest}
        health={health}
        reasons={reasons}
        sync={sync}
        busy={busy}
        adopting={adopting}
        refreshing={refreshing}
        selecting={selecting}
        checkingUpdate={checkingUpdate}
        applyingUpdate={applyingUpdate}
        softwareUpdateAvailable={softwareUpdateAvailable}
        configError={configError}
        onClearConfigError={() => setConfigError("")}
        onRenameSite={onRenameSite}
        onDispatchAction={onDispatchAction}
      />

      <section className="panel">
        <div className="tabs-header" role="tablist" aria-label="站点控制台分类">
          {tabs.map((item, idx) => {
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                ref={(el) => {
                  tabRefs.current[idx] = el;
                }}
                id={`tab-${item.id}`}
                type="button"
                role="tab"
                aria-selected={active}
                aria-controls={`panel-${item.id}`}
                tabIndex={active ? 0 : -1}
                className={active ? "tab-btn is-active" : "tab-btn"}
                onClick={() => setTab(item.id)}
                onKeyDown={(event) => handleTabKeyDown(event, idx)}
              >
                <span>{item.label}</span>
                {item.count !== undefined && (
                  <span className="count-badge tabular">{item.count}</span>
                )}
              </button>
            );
          })}
        </div>

        <div
          id="panel-exits"
          role="tabpanel"
          aria-labelledby="tab-exits"
          hidden={tab !== "exits"}
          className="tab-panel"
        >
          {tab === "exits" && (
            <SiteExitsTab
              site={site}
              latest={latest}
              trend={trend}
              busy={busy}
              selecting={selecting}
              pendingExitId={pendingExitId}
              inspector={inspector}
              siteServiceCards={siteServiceCards}
              directFoldedCards={directFoldedCards}
              directActiveCards={directActiveCards}
              overseasFoldedCards={overseasFoldedCards}
              overseasDirectOverrideCards={overseasDirectOverrideCards}
              cardByEgressId={cardByEgressId}
              mergedQuotas={mergedQuotas}
              onOpenQuickCard={setQuickCard}
              onImmediateExitChange={handleImmediateExitChange}
              onDispatchAction={onDispatchAction}
              onOpenPolicy={onOpenPolicy}
              onInspect={onInspect}
            />
          )}
        </div>

        <div
          id="panel-subscriptions"
          role="tabpanel"
          aria-labelledby="tab-subscriptions"
          hidden={tab !== "subscriptions"}
          className="tab-panel"
        >
          {tab === "subscriptions" && (
            <SiteSubscriptionsTab
              site={site}
              sources={sources}
              draftGrants={draftGrants}
              draftRoles={draftRoles}
              inspector={inspector}
              busy={busy}
              refreshing={refreshing}
              onToggleGrant={(sourceId, checked) => {
                setDirtySections((prev) => ({ ...prev, grants: true }));
                setDraftGrants((prev) =>
                  checked
                    ? [...prev, sourceId]
                    : prev.filter((id) => id !== sourceId),
                );
              }}
              onRoleChange={(sourceId, nextRole) => {
                setDirtySections((prev) => ({ ...prev, roles: true }));
                setDraftRoles((prev) => ({ ...prev, [sourceId]: nextRole }));
              }}
              onDispatchAction={onDispatchAction}
              onOpenSubscriptions={onOpenSubscriptions}
              onInspect={onInspect}
            />
          )}
        </div>

        <div
          id="panel-routing"
          role="tabpanel"
          aria-labelledby="tab-routing"
          hidden={tab !== "routing"}
          className="tab-panel"
        >
          {tab === "routing" && (
            <SiteRoutingTab
              fleetPolicy={fleetPolicy}
              hasPolicySummary={Boolean(policySummary)}
              localRulesOverride={localRulesOverride}
              rulesLockedByPolicy={rulesLockedByPolicy}
              draftRules={draftRules}
              filteredRules={filteredRules}
              egressChoices={egressChoices}
              newRuleKind={newRuleKind}
              newRuleValue={newRuleValue}
              newRuleTarget={newRuleTarget}
              ruleSearch={ruleSearch}
              ruleTargetFilter={ruleTargetFilter}
              busy={busy}
              onSetLocalRulesOverride={setLocalRulesOverride}
              onDiscardRulesOverride={() => {
                setLocalRulesOverride(false);
                setDirtySections((prev) => ({ ...prev, rules: false }));
                setDraftRules(policySummary?.routing_rules ?? []);
              }}
              onNewRuleKindChange={setNewRuleKind}
              onNewRuleValueChange={setNewRuleValue}
              onNewRuleTargetChange={setNewRuleTarget}
              onRuleSearchChange={setRuleSearch}
              onRuleTargetFilterChange={setRuleTargetFilter}
              onAddRoutingRule={addRoutingRule}
              onRemoveRoutingRule={(origIdx) => {
                setDirtySections((prev) => ({ ...prev, rules: true }));
                setDraftRules((prev) => prev.filter((_, idx) => idx !== origIdx));
              }}
              onOpenPolicy={onOpenPolicy}
            />
          )}
        </div>

        <div
          id="panel-settings"
          role="tabpanel"
          aria-labelledby="tab-settings"
          hidden={tab !== "settings"}
          className="tab-panel"
        >
          {tab === "settings" && (
            <SiteSettingsTab
              site={site}
              latest={latest}
              fleetPolicy={fleetPolicy}
              draftMode={draftMode}
              savedMode={savedMode}
              allowOfflineDisconnect={allowOfflineDisconnect}
              draftAutomation={draftAutomation}
              localAutoOverride={localAutoOverride}
              autoLockedByPolicy={autoLockedByPolicy}
              checkingUpdate={checkingUpdate}
              applyingUpdate={applyingUpdate}
              softwareUpdateAvailable={softwareUpdateAvailable}
              busy={busy}
              onSelectMode={(mode) => {
                setDirtySections((prev) => ({ ...prev, mode: true }));
                setDraftMode(mode);
              }}
              onAllowOfflineDisconnectChange={setAllowOfflineDisconnect}
              onSetLocalAutoOverride={setLocalAutoOverride}
              onDiscardAutoOverride={() => {
                setLocalAutoOverride(false);
                setDirtySections((prev) => ({ ...prev, automation: false }));
                setDraftAutomation(initialAutomation);
              }}
              onUpdateAutomation={(patch) => {
                setDirtySections((prev) => ({ ...prev, automation: true }));
                setDraftAutomation((prev) => ({ ...prev, ...patch }));
              }}
              onDispatchAction={onDispatchAction}
              onOpenPolicy={onOpenPolicy}
            />
          )}
        </div>

        <div
          id="panel-pairing"
          role="tabpanel"
          aria-labelledby="tab-pairing"
          hidden={tab !== "pairing"}
          className="tab-panel"
        >
          {tab === "pairing" && (
            <SitePairingTab
              site={site}
              configExample={configExample}
              busy={busy}
              onRotateToken={onRotateToken}
              onRevokeToken={onRevokeToken}
              onDeleteSite={onDeleteSite}
            />
          )}
        </div>
      </section>

      {dirtyCount > 0 && (
        <div className="apply-bar" role="region" aria-label="未保存配置变更栏">
          <div className="apply-bar-copy">
            <strong>{dirtyCount} 项待下发配置变更</strong>
            <span className="muted">
              已修改：{dirtyLabels.join("、")} · 点击应用变更将立即加入该网关下发队列。
            </span>
          </div>
          <div className="header-actions">
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={discardChanges}
            >
              放弃修改
            </button>
            <button
              type="button"
              className="btn primary"
              disabled={busy}
              onClick={() => void applyAllChanges()}
            >
              <IconCheck />
              <span>{busy ? "下发中…" : "应用变更"}</span>
            </button>
          </div>
        </div>
      )}

      {quickCard && (
        <CloudServiceCardModal
          card={quickCard}
          regions={availableRegions}
          busy={busy}
          onClose={() => setQuickCard(null)}
          onSubmit={async (payload) => {
            const ok = await onDispatchAction(
              site.id,
              "service_card_set",
              payload,
            );
            if (ok) setQuickCard(null);
          }}
        />
      )}
    </div>
  );
}
