import { useMemo, useState, type FormEvent } from "react";
import {
  BUILTIN_PROBE_CATALOG,
  BUILTIN_SERVICE_CARDS_CATALOG,
  deriveSlugId,
  type CustomService,
  type CustomServiceRule,
  type FleetPolicyEgress,
  type FleetPolicyInput,
  type FleetPolicyProbe,
} from "../../api.js";
import {
  IconClose,
  IconGlobe,
  IconPlus,
  IconSearch,
  IconTrash,
  ServiceRuleGlyph,
} from "../../charts.js";
import { RegionExclusionPicker } from "../../components/form-controls.js";
import { FleetCustomProbesBlock } from "./FleetCustomProbesBlock.js";
import { FleetServiceCardItem } from "./FleetServiceCardItem.js";

type CardFilterTab = "all" | "direct" | "overseas" | "independent" | "custom";

export type UnifiedFleetCard = {
  id: string;
  label: string;
  summary: string;
  cardEgressId: string;
  isCustom: boolean;
  presetTrunk: "direct" | "overseas";
  baseTrunk: "direct" | "overseas";
  directMode: "smart" | "plain";
  independent: boolean;
  egress: FleetPolicyEgress | undefined;
  rules: CustomServiceRule[];
  modified: boolean;
};

function parseQuickRulesText(raw: string): CustomServiceRule[] {
  const items = raw
    .split(/[\r\n,，;；]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const out: CustomServiceRule[] = [];
  const seen = new Set<string>();
  for (const token of items) {
    const kind: "domain_suffix" | "ip_cidr" = token.includes("/")
      ? "ip_cidr"
      : "domain_suffix";
    const cleaned =
      kind === "domain_suffix" ? token.replace(/^\.+/, "").toLowerCase() : token;
    const key = `${kind}:${cleaned}`;
    if (cleaned && !/\s/.test(cleaned) && !seen.has(key)) {
      seen.add(key);
      out.push({ kind, value: cleaned });
    }
  }
  return out;
}

export function FleetServiceCardsPanel({
  draft,
  allUnifiedCards,
  customProbes,
  busy,
  onError,
  updateDraft,
  updateEgress,
}: {
  draft: FleetPolicyInput;
  allUnifiedCards: UnifiedFleetCard[];
  customProbes: FleetPolicyProbe[];
  busy: boolean;
  onError: (msg: string) => void;
  updateDraft: (updater: (prev: FleetPolicyInput) => FleetPolicyInput) => void;
  updateEgress: (id: string, patch: Partial<FleetPolicyEgress>) => void;
}) {
  const [cardFilter, setCardFilter] = useState<CardFilterTab>("all");
  const [cardSearch, setCardSearch] = useState("");
  const [newCardOpen, setNewCardOpen] = useState(false);
  const [newCardCustomId, setNewCardCustomId] = useState("");
  const [newCardName, setNewCardName] = useState("");
  const [newCardTrunk, setNewCardTrunk] = useState<"direct" | "overseas">("overseas");
  const [newCardIndependent, setNewCardIndependent] = useState(false);
  const [newCardRulesText, setNewCardRulesText] = useState("");
  const [extraRuleInputs, setExtraRuleInputs] = useState<Record<string, string>>({});

  function setDirectCardCdnMode(serviceId: string, mode: "smart" | "plain") {
    updateDraft((prev) => {
      const next = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(next[serviceId] ?? {}) };
      delete cur.egress;
      delete cur.base_trunk;
      if (mode === "plain") {
        cur.target = "direct";
        cur.direct_mode = "plain";
      } else {
        delete cur.target;
        delete cur.direct_mode;
      }
      if (
        !cur.base_trunk &&
        !cur.egress &&
        !cur.target &&
        !cur.direct_mode &&
        !(cur.extra_rules?.length)
      ) {
        delete next[serviceId];
      } else {
        next[serviceId] = cur;
      }
      return { ...prev, service_overrides: next };
    });
  }

  function setCardBaseTrunk(cardId: string, nextTrunk: "direct" | "overseas") {
    updateDraft((prev) => {
      const customList = [...(prev.custom_services ?? [])];
      const cIdx = customList.findIndex((c) => c.id === cardId);
      const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
      const cardEgId = meta?.cardEgressId ?? cardId;
      const nextEgresses = { ...prev.egresses };
      if (nextEgresses[cardEgId]) {
        const eg = { ...nextEgresses[cardEgId] };
        if (nextTrunk === "overseas") {
          eg.fallback_egress = "overseas";
        } else {
          delete eg.fallback_egress;
        }
        nextEgresses[cardEgId] = eg;
      }
      if (cIdx >= 0) {
        customList[cIdx] = { ...customList[cIdx], base_trunk: nextTrunk };
        return { ...prev, egresses: nextEgresses, custom_services: customList };
      }
      const nextOv = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOv[cardId] ?? {}) };
      delete cur.target;
      if (nextTrunk === "overseas") {
        delete cur.direct_mode;
      }
      if (meta && nextTrunk === meta.presetTrunk && meta.defaultEgress === nextTrunk) {
        delete cur.base_trunk;
      } else {
        cur.base_trunk = nextTrunk;
      }
      if (cur.egress === "overseas" && meta?.presetTrunk === "direct") {
        delete cur.egress;
      }
      if (
        !cur.base_trunk &&
        !cur.egress &&
        !cur.target &&
        !cur.direct_mode &&
        !(cur.extra_rules?.length)
      ) {
        delete nextOv[cardId];
      } else {
        nextOv[cardId] = cur;
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOv };
    });
  }

  function setCardIndependent(cardId: string, independent: boolean) {
    updateDraft((prev) => {
      const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
      const customItem = (prev.custom_services ?? []).find((c) => c.id === cardId);
      const cardEgId = meta?.cardEgressId ?? cardId;
      const label = customItem?.display_name ?? meta?.label ?? cardId;
      const ov = { ...(prev.service_overrides?.[cardId] ?? {}) };
      const effTrunk: "direct" | "overseas" =
        customItem?.base_trunk ??
        (ov.base_trunk === "direct" || ov.base_trunk === "overseas"
          ? ov.base_trunk
          : ov.egress === "overseas" && meta?.presetTrunk === "direct"
            ? "overseas"
            : meta?.presetTrunk ?? "overseas");

      const nextEgresses = { ...prev.egresses };
      const nextOvMap = { ...(prev.service_overrides ?? {}) };

      if (independent) {
        const existing = nextEgresses[cardEgId];
        const nextEg: FleetPolicyEgress = existing
          ? { ...existing, enabled: true }
          : {
              display_name: label,
              display_order: meta?.displayOrder ?? 78,
              enabled: true,
              mode: "automatic",
              ...(meta?.aiScope
                ? { exclude_regions: ["hong_kong", "macau", "russia"] }
                : {}),
            };
        if (effTrunk === "overseas") {
          nextEg.fallback_egress = "overseas";
        } else {
          delete nextEg.fallback_egress;
        }
        nextEgresses[cardEgId] = nextEg;
        delete ov.target;
        delete ov.direct_mode;
        if (!meta || meta.defaultEgress !== cardEgId) {
          ov.egress = cardEgId;
        } else {
          delete ov.egress;
        }
      } else {
        if (nextEgresses[cardEgId]) {
          const builtinPrimary = [
            "gemini",
            "openai",
            "claude",
            "gmail",
            "disney",
            "netflix",
          ].includes(cardEgId);
          const referenced = prev.routing_rules.some((r) => r.egress === cardEgId);
          if (builtinPrimary || referenced) {
            nextEgresses[cardEgId] = { ...nextEgresses[cardEgId], enabled: false };
          } else {
            delete nextEgresses[cardEgId];
          }
        }
        delete ov.egress;
        delete ov.target;
        if (meta && meta.defaultEgress !== effTrunk) {
          ov.base_trunk = effTrunk;
        }
      }

      if (
        !ov.base_trunk &&
        !ov.egress &&
        !ov.target &&
        !ov.direct_mode &&
        !(ov.extra_rules?.length)
      ) {
        delete nextOvMap[cardId];
      } else {
        nextOvMap[cardId] = ov;
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOvMap };
    });
  }

  function resetBuiltinCardPreset(cardId: string) {
    const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
    if (!meta) return;
    updateDraft((prev) => {
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      delete nextOvMap[cardId];
      const nextEgresses = { ...prev.egresses };
      const builtinPrimary = [
        "gemini",
        "openai",
        "claude",
        "gmail",
        "disney",
        "netflix",
      ].includes(meta.cardEgressId);
      if (builtinPrimary) {
        nextEgresses[meta.cardEgressId] = {
          display_name: meta.label,
          display_order: meta.displayOrder,
          enabled: meta.defaultIndependent,
          mode: "automatic",
          fallback_egress: "overseas",
          ...(meta.aiScope
            ? { exclude_regions: ["hong_kong", "macau", "russia"] }
            : {}),
        };
      } else if (!prev.routing_rules.some((r) => r.egress === meta.cardEgressId)) {
        delete nextEgresses[meta.cardEgressId];
      } else if (nextEgresses[meta.cardEgressId]) {
        nextEgresses[meta.cardEgressId] = {
          ...nextEgresses[meta.cardEgressId],
          enabled: false,
        };
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOvMap };
    });
  }

  function addCardExtraRules(cardId: string, isCustom: boolean) {
    const raw = (extraRuleInputs[cardId] ?? "").trim();
    if (!raw) return;
    const parsed = parseQuickRulesText(raw);
    if (!parsed.length) {
      onError(
        "请填写合法的域名后缀（如 example.com）或 IP 网段（如 10.0.0.0/8）。",
      );
      return;
    }
    updateDraft((prev) => {
      if (isCustom) {
        const list = (prev.custom_services ?? []).map((cs) => {
          if (cs.id !== cardId) return cs;
          const merged = [...cs.rules];
          for (const r of parsed) {
            if (!merged.some((x) => x.kind === r.kind && x.value === r.value)) {
              merged.push(r);
            }
          }
          return { ...cs, rules: merged.slice(0, 64) };
        });
        return { ...prev, custom_services: list };
      }
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOvMap[cardId] ?? {}) };
      const merged = [...(cur.extra_rules ?? [])];
      for (const r of parsed) {
        if (!merged.some((x) => x.kind === r.kind && x.value === r.value)) {
          merged.push(r);
        }
      }
      cur.extra_rules = merged.slice(0, 64);
      nextOvMap[cardId] = cur;
      return { ...prev, service_overrides: nextOvMap };
    });
    setExtraRuleInputs((prev) => ({ ...prev, [cardId]: "" }));
  }

  function removeCardRule(cardId: string, isCustom: boolean, ruleIdx: number) {
    updateDraft((prev) => {
      if (isCustom) {
        const target = (prev.custom_services ?? []).find((c) => c.id === cardId);
        if (target && target.rules.length <= 1) {
          onError("自建业务卡片至少需保留 1 条匹配规则。");
          return prev;
        }
        return {
          ...prev,
          custom_services: (prev.custom_services ?? []).map((cs) =>
            cs.id === cardId
              ? { ...cs, rules: cs.rules.filter((_, i) => i !== ruleIdx) }
              : cs,
          ),
        };
      }
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOvMap[cardId] ?? {}) };
      const filtered = (cur.extra_rules ?? []).filter((_, i) => i !== ruleIdx);
      if (filtered.length > 0) cur.extra_rules = filtered;
      else delete cur.extra_rules;
      if (
        !cur.base_trunk &&
        !cur.egress &&
        !cur.target &&
        !cur.direct_mode &&
        !(cur.extra_rules?.length)
      ) {
        delete nextOvMap[cardId];
      } else {
        nextOvMap[cardId] = cur;
      }
      return { ...prev, service_overrides: nextOvMap };
    });
  }

  const takenCardIds = useMemo(
    () => [
      "overseas",
      "direct",
      "disney",
      ...BUILTIN_SERVICE_CARDS_CATALOG.map((b) => b.id),
      ...(draft.custom_services ?? []).map((c) => c.id),
    ],
    [draft.custom_services],
  );

  const autoCardId = useMemo(() => {
    const firstRule = parseQuickRulesText(newCardRulesText)[0]?.value ?? "";
    return deriveSlugId(newCardName, firstRule, takenCardIds, {
      prefix: "svc",
      allowUnderscore: false,
      maxLen: 28,
    });
  }, [newCardName, newCardRulesText, takenCardIds]);

  function createCustomServiceCard(event: FormEvent) {
    event.preventDefault();
    const name = newCardName.trim();
    if (!name) {
      onError("请填写业务卡片显示名称。");
      return;
    }
    const id = (newCardCustomId.trim() || autoCardId).toLowerCase();
    if (!/^[a-z0-9][a-z0-9-]{1,31}$/.test(id)) {
      onError("业务卡片标识须为 2–32 位小写字母、数字或连字符。");
      return;
    }
    if (takenCardIds.includes(id)) {
      onError(`业务卡片标识「${id}」已被占用，请更换。`);
      return;
    }
    const rules = parseQuickRulesText(newCardRulesText);
    if (rules.length === 0) {
      onError(
        "请至少填写 1 条域名后缀（如 gitlab.company.com）或 IP 网段。",
      );
      return;
    }
    updateDraft((prev) => {
      const nextCustom: CustomService = {
        id,
        display_name: name,
        base_trunk: newCardTrunk,
        rules: rules.slice(0, 64),
      };
      const nextEgresses = { ...prev.egresses };
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      if (newCardIndependent) {
        nextEgresses[id] = {
          display_name: name,
          display_order: 78,
          enabled: true,
          mode: "automatic",
          ...(newCardTrunk === "overseas"
            ? { fallback_egress: "overseas" }
            : {}),
        };
        nextOvMap[id] = { egress: id };
      }
      return {
        ...prev,
        egresses: nextEgresses,
        service_overrides: nextOvMap,
        custom_services: [...(prev.custom_services ?? []), nextCustom],
      };
    });
    setNewCardCustomId("");
    setNewCardName("");
    setNewCardRulesText("");
    setNewCardIndependent(false);
    setNewCardOpen(false);
  }

  function deleteCustomServiceCard(cardId: string) {
    updateDraft((prev) => {
      const nextEgresses = { ...prev.egresses };
      delete nextEgresses[cardId];
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      delete nextOvMap[cardId];
      return {
        ...prev,
        egresses: nextEgresses,
        service_overrides: nextOvMap,
        custom_services: (prev.custom_services ?? []).filter(
          (c) => c.id !== cardId,
        ),
        service_probes: prev.service_probes.filter((p) => p.service !== cardId),
        routing_rules: prev.routing_rules.filter((r) => r.egress !== cardId),
      };
    });
  }

  function toggleProbe(
    item: {
      id: string;
      label: string;
      service: string;
      defaultMode: "required" | "advisory";
    },
    enabled: boolean,
    mode?: "required" | "advisory",
  ) {
    updateDraft((prev) => {
      const idx = prev.service_probes.findIndex((p) => p.id === item.id);
      const next = [...prev.service_probes];
      const nextEntry: FleetPolicyProbe = {
        id: item.id,
        label: item.label,
        service: item.service,
        enabled,
        mode: mode ?? (idx >= 0 ? next[idx].mode : item.defaultMode),
        kind: "builtin",
      };
      if (idx >= 0) next[idx] = nextEntry;
      else next.push(nextEntry);
      return { ...prev, service_probes: next };
    });
  }

  const filteredUnifiedCards = useMemo(() => {
    const needle = cardSearch.trim().toLowerCase();
    return allUnifiedCards.filter((card) => {
      if (cardFilter === "direct" && card.baseTrunk !== "direct") return false;
      if (cardFilter === "overseas" && card.baseTrunk !== "overseas") {
        return false;
      }
      if (cardFilter === "independent" && !card.independent) return false;
      if (cardFilter === "custom" && !card.isCustom) return false;
      if (!needle) return true;
      const rulesStr = card.rules
        .map((r) => r.value)
        .join(" ")
        .toLowerCase();
      return (
        card.label.toLowerCase().includes(needle) ||
        card.id.toLowerCase().includes(needle) ||
        card.summary.toLowerCase().includes(needle) ||
        rulesStr.includes(needle)
      );
    });
  }, [allUnifiedCards, cardFilter, cardSearch]);

  return (
      <section className="panel" aria-labelledby="fleet-cards-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-cards-heading">通用业务分流卡片库</h2>
            <span className="count-badge tabular">
              {allUnifiedCards.filter((c) => c.independent).length} 项独立选优 / 共{" "}
              {allUnifiedCards.length} 项
            </span>
          </div>
          <div className="toolbar-controls">
            <div
              className="filter-pills"
              role="group"
              aria-label="筛选业务分流卡片"
            >
              {(
                [
                  ["all", "全部"],
                  ["direct", "默认直连"],
                  ["overseas", "默认海外"],
                  ["independent", "独立选优"],
                  ["custom", "自建"],
                ] as [CardFilterTab, string][]
              ).map(([tabId, label]) => (
                <button
                  key={tabId}
                  type="button"
                  className={
                    cardFilter === tabId ? "pill-btn is-active" : "pill-btn"
                  }
                  aria-pressed={cardFilter === tabId}
                  onClick={() => setCardFilter(tabId)}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="search-input-wrap">
              <IconSearch />
              <label htmlFor="fleet-card-search" className="sr-only">
                搜索业务卡片
              </label>
              <input
                id="fleet-card-search"
                type="search"
                value={cardSearch}
                onChange={(e) => setCardSearch(e.target.value)}
                placeholder="搜索服务名或域名…"
              />
            </div>
            <button
              type="button"
              className="btn primary btn-sm"
              disabled={busy}
              onClick={() => setNewCardOpen((prev) => !prev)}
            >
              <IconPlus />
              <span>{newCardOpen ? "收起新建" : "新建业务卡片"}</span>
            </button>
          </div>
        </div>

        {draft.egresses.overseas && (
          <div className="fleet-trunk-banner">
            <div className="fleet-trunk-banner-title">
              <IconGlobe />
              <strong>海外加速总出口</strong>
              <span className="mono-xs muted">
                跟随「默认海外」的业务与未命中规则的海外流量均走此总出口，自动优选延迟最低节点
              </span>
            </div>
            <RegionExclusionPicker
              scopeLabel="海外加速总出口"
              excludedIds={draft.egresses.overseas.exclude_regions ?? []}
              disabled={busy}
              onChange={(nextExcluded) =>
                updateEgress("overseas", { exclude_regions: nextExcluded })
              }
            />
          </div>
        )}

        {newCardOpen && (
          <form className="cloud-new-card-form" onSubmit={createCustomServiceCard}>
            <div className="subpanel-head">
              <strong>新建自定义业务卡片</strong>
              <span className="mono-xs muted">
                自动生成标识：<code>{newCardCustomId.trim() || autoCardId}</code>
              </span>
            </div>
            <div className="form-grid-2">
              <div className="field-group">
                <label htmlFor="new-card-name">业务显示名称</label>
                <input
                  id="new-card-name"
                  required
                  value={newCardName}
                  onChange={(e) => setNewCardName(e.target.value)}
                  placeholder="例如：公司 GitLab / 游戏专线"
                />
              </div>
              <div className="field-group">
                <label htmlFor="new-card-id">自定义英文标识（可选）</label>
                <input
                  id="new-card-id"
                  value={newCardCustomId}
                  onChange={(e) => setNewCardCustomId(e.target.value)}
                  placeholder={`留空自动使用 ${autoCardId}`}
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                />
              </div>
              <div className="field-group">
                <label>默认归属</label>
                <div className="cloud-card-seg">
                  <button
                    type="button"
                    className={newCardTrunk === "direct" ? "is-active" : ""}
                    onClick={() => setNewCardTrunk("direct")}
                  >
                    默认直连
                  </button>
                  <button
                    type="button"
                    className={newCardTrunk === "overseas" ? "is-active" : ""}
                    onClick={() => setNewCardTrunk("overseas")}
                  >
                    默认海外
                  </button>
                </div>
              </div>
              <div className="field-group">
                <label>分流方式</label>
                <label className="check-field no-top-margin">
                  <input
                    type="checkbox"
                    checked={newCardIndependent}
                    onChange={(e) => setNewCardIndependent(e.target.checked)}
                  />
                  <span>创建后立即开启「独立选优」策略组</span>
                </label>
              </div>
            </div>
            <div className="field-group">
              <label htmlFor="new-card-rules">
                匹配域名后缀或 IP 网段（支持换行或逗号分隔）
              </label>
              <textarea
                id="new-card-rules"
                value={newCardRulesText}
                onChange={(e) => setNewCardRulesText(e.target.value)}
                placeholder={"gitlab.example.invalid\n198.51.100.0/24"}
              />
            </div>
            <div className="inline-actions justify-end">
              <button
                type="button"
                className="btn secondary btn-sm"
                onClick={() => setNewCardOpen(false)}
              >
                取消
              </button>
              <button
                type="submit"
                className="btn primary btn-sm"
                disabled={busy}
              >
                创建业务卡片
              </button>
            </div>
          </form>
        )}

        <div className="cloud-card-grid">
          {filteredUnifiedCards.map((card) => (
            <FleetServiceCardItem
              key={card.id}
              card={card}
              draft={draft}
              busy={busy}
              extraRuleInput={extraRuleInputs[card.id] ?? ""}
              onExtraRuleInputChange={(val) =>
                setExtraRuleInputs((prev) => ({ ...prev, [card.id]: val }))
              }
              onDeleteCustomCard={deleteCustomServiceCard}
              onResetBuiltinPreset={resetBuiltinCardPreset}
              onSetBaseTrunk={setCardBaseTrunk}
              onSetIndependent={setCardIndependent}
              onSetDirectCdnMode={setDirectCardCdnMode}
              onToggleProbe={toggleProbe}
              onAddExtraRules={addCardExtraRules}
              onRemoveCardRule={removeCardRule}
              updateEgress={updateEgress}
            />
          ))}
        </div>

          <FleetCustomProbesBlock
            draft={draft}
            customProbes={customProbes}
            cardChoices={allUnifiedCards}
            busy={busy}
            onError={onError}
            updateDraft={updateDraft}
          />
        </section>
  );
}
