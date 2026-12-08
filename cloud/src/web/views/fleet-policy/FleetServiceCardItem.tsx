import {
  BUILTIN_PROBE_CATALOG,
  type FleetPolicyEgress,
  type FleetPolicyInput,
} from "../../api.js";
import { IconClose, IconPlus, IconTrash } from "../../charts.js";
import { RegionExclusionPicker } from "../../components/form-controls.js";
import type { UnifiedFleetCard } from "./FleetServiceCardsPanel.js";

export function FleetServiceCardItem({
  card,
  draft,
  busy,
  extraRuleInput,
  onExtraRuleInputChange,
  onDeleteCustomCard,
  onResetBuiltinPreset,
  onSetBaseTrunk,
  onSetIndependent,
  onSetDirectCdnMode,
  onToggleProbe,
  onAddExtraRules,
  onRemoveCardRule,
  updateEgress,
}: {
  card: UnifiedFleetCard;
  draft: FleetPolicyInput;
  busy: boolean;
  extraRuleInput: string;
  onExtraRuleInputChange: (val: string) => void;
  onDeleteCustomCard: (cardId: string) => void;
  onResetBuiltinPreset: (cardId: string) => void;
  onSetBaseTrunk: (cardId: string, trunk: "direct" | "overseas") => void;
  onSetIndependent: (cardId: string, independent: boolean) => void;
  onSetDirectCdnMode: (cardId: string, mode: "smart" | "plain") => void;
  onToggleProbe: (
    item: {
      id: string;
      label: string;
      service: string;
      defaultMode: "required" | "advisory";
    },
    enabled: boolean,
    mode?: "required" | "advisory",
  ) => void;
  onAddExtraRules: (cardId: string, isCustom: boolean) => void;
  onRemoveCardRule: (cardId: string, isCustom: boolean, idx: number) => void;
  updateEgress: (id: string, patch: Partial<FleetPolicyEgress>) => void;
}) {
            const groupProbes = BUILTIN_PROBE_CATALOG.filter(
              (item) =>
                item.egressGroup === card.cardEgressId ||
                item.service === card.id,
            );
            const supportsDirectCdnChoice =
              !card.isCustom &&
              card.presetTrunk === "direct" &&
              card.baseTrunk === "direct" &&
              !card.independent;

            return (
              <article
                key={card.id}
                className={
                  card.independent
                    ? "cloud-service-card is-independent"
                    : "cloud-service-card"
                }
              >
                <div className="cloud-service-card-head">
                  <div>
                    <h3>
                      <span>{card.label}</span>
                      {card.isCustom && (
                        <span className="trunk-pill-badge is-neutral">自建</span>
                      )}
                      {!card.isCustom && card.baseTrunk !== card.presetTrunk && (
                        <span className="trunk-pill-badge is-accent">
                          归属已改
                        </span>
                      )}
                      {card.independent && (
                        <span className="trunk-pill-badge is-accent">
                          独立选优
                        </span>
                      )}
                    </h3>
                    <span className="mono-xs muted">{card.summary}</span>
                  </div>
                  {card.isCustom ? (
                    <button
                      type="button"
                      className="btn danger-outline btn-sm"
                      disabled={busy}
                      onClick={() => onDeleteCustomCard(card.id)}
                    >
                      删除
                    </button>
                  ) : card.modified ? (
                    <button
                      type="button"
                      className="btn secondary btn-sm"
                      disabled={busy}
                      onClick={() => onResetBuiltinPreset(card.id)}
                    >
                      恢复默认
                    </button>
                  ) : null}
                </div>

                <div className="cloud-card-controls-row">
                  <span className="mono-xs muted">默认归属</span>
                  <div
                    className="cloud-card-seg"
                    role="group"
                    aria-label={`${card.label} 默认归属`}
                  >
                    <button
                      type="button"
                      disabled={busy}
                      className={card.baseTrunk === "direct" ? "is-active" : ""}
                      onClick={() => onSetBaseTrunk(card.id, "direct")}
                    >
                      默认直连
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      className={
                        card.baseTrunk === "overseas" ? "is-active" : ""
                      }
                      onClick={() => onSetBaseTrunk(card.id, "overseas")}
                    >
                      默认海外
                    </button>
                  </div>
                </div>

                <div className="cloud-card-controls-row">
                  <span className="mono-xs muted">分流方式</span>
                  <div
                    className="cloud-card-seg"
                    role="group"
                    aria-label={`${card.label} 分流方式`}
                  >
                    <button
                      type="button"
                      disabled={busy}
                      className={!card.independent ? "is-active" : ""}
                      onClick={() => onSetIndependent(card.id, false)}
                    >
                      跟随默认归属
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      className={card.independent ? "is-active" : ""}
                      onClick={() => onSetIndependent(card.id, true)}
                    >
                      独立选优
                    </button>
                  </div>
                </div>

                {supportsDirectCdnChoice && (
                  <div className="cloud-card-controls-row">
                    <span className="mono-xs muted">直连下载策略</span>
                    <div
                      className="cloud-card-seg"
                      role="group"
                      aria-label={`${card.label} 直连下载策略`}
                    >
                      <button
                        type="button"
                        disabled={busy || draft.safety.direct_cdn_opt === false}
                        className={card.directMode === "smart" ? "is-active" : ""}
                        title="启用 WAN 原生 CDN 多 IP 测速优选与国内镜像加速"
                        onClick={() => onSetDirectCdnMode(card.id, "smart")}
                      >
                        智能 CDN 优选
                      </button>
                      <button
                        type="button"
                        disabled={busy}
                        className={card.directMode === "plain" ? "is-active" : ""}
                        title="仅使用系统默认 DNS 直连，不介入 CDN 优选"
                        onClick={() => onSetDirectCdnMode(card.id, "plain")}
                      >
                        普通 DNS 直连
                      </button>
                    </div>
                  </div>
                )}

                {card.independent && card.egress && (
                  <RegionExclusionPicker
                    scopeLabel={card.label}
                    hint={`无合格节点时自动回退至${card.baseTrunk === "overseas" ? "「海外加速」总出口" : "「默认直连」"}`}
                    excludedIds={card.egress.exclude_regions ?? []}
                    disabled={busy}
                    onChange={(nextExcluded) =>
                      updateEgress(card.cardEgressId, {
                        exclude_regions: nextExcluded,
                      })
                    }
                  />
                )}

                {card.independent && groupProbes.length > 0 && (
                  <div className="fleet-inline-probes">
                    {groupProbes.map((item) => {
                      const entry = draft.service_probes.find(
                        (p) => p.id === item.id,
                      );
                      const enabled = entry
                        ? entry.enabled
                        : item.defaultEnabled;
                      const mode = entry ? entry.mode : item.defaultMode;
                      return (
                        <div key={item.id} className="fleet-inline-probe-row">
                          <div className="fleet-inline-probe-meta">
                            <strong>{item.label}</strong>
                            <div className="mono-xs muted">{item.summary}</div>
                          </div>
                          <div className="fleet-inline-probe-controls">
                            <select
                              className="compact-select"
                              aria-label={`${item.label} 探针作用`}
                              value={mode}
                              disabled={busy}
                              onChange={(event) =>
                                onToggleProbe(
                                  item,
                                  enabled,
                                  event.target.value as "required" | "advisory",
                                )
                              }
                            >
                              <option value="required">准入门槛</option>
                              <option value="advisory">仅做观测</option>
                            </select>
                            <label className="fleet-switch-label">
                              <input
                                type="checkbox"
                                className="native-switch"
                                checked={enabled}
                                disabled={busy}
                                aria-label={`启用 ${item.label}`}
                                onChange={(event) =>
                                  onToggleProbe(item, event.target.checked, mode)
                                }
                                {...({ switch: "" } as Record<string, string>)}
                              />
                            </label>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}

                <details className="advanced-box">
                  <summary>
                    <span>
                      {card.isCustom ? "匹配规则" : "补充域名 / IP 规则"}
                      {card.rules.length > 0 ? ` (${card.rules.length})` : ""}
                    </span>
                  </summary>
                  <div className="advanced-body cloud-card-rules-box">
                    {card.rules.length > 0 && (
                      <div className="trunk-tag-list">
                        {card.rules.map((r, rIdx) => (
                          <span
                            key={`${r.kind}-${r.value}-${rIdx}`}
                            className="exit-chip"
                          >
                            <code>{r.value}</code>{" "}
                            <button
                              type="button"
                              className="btn-inline-link"
                              disabled={busy}
                              aria-label={`移除规则 ${r.value}`}
                              onClick={() =>
                                onRemoveCardRule(card.id, card.isCustom, rIdx)
                              }
                            >
                              ×
                            </button>
                          </span>
                        ))}
                      </div>
                    )}
                    <div className="input-with-action">
                      <input
                        value={extraRuleInput}
                        onChange={(e) =>
                          onExtraRuleInputChange(e.target.value)
                        }
                        placeholder="输入域名后缀或 CIDR，逗号分隔"
                      />
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        disabled={busy}
                        onClick={() => onAddExtraRules(card.id, card.isCustom)}
                      >
                        添加
                      </button>
                    </div>
                  </div>
                </details>
              </article>
  );
}
