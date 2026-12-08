import type { RoutingRule } from "../../../contracts.js";
import {
  formatRuleKind,
  routingRuleEgress,
  type FleetPolicy,
} from "../../api.js";
import { IconPlus, IconSearch, IconSliders, IconTrash } from "../../charts.js";

export function SiteRoutingTab({
  fleetPolicy,
  hasPolicySummary,
  localRulesOverride,
  rulesLockedByPolicy,
  draftRules,
  filteredRules,
  egressChoices,
  newRuleKind,
  newRuleValue,
  newRuleTarget,
  ruleSearch,
  ruleTargetFilter,
  busy,
  onSetLocalRulesOverride,
  onDiscardRulesOverride,
  onNewRuleKindChange,
  onNewRuleValueChange,
  onNewRuleTargetChange,
  onRuleSearchChange,
  onRuleTargetFilterChange,
  onAddRoutingRule,
  onRemoveRoutingRule,
  onOpenPolicy,
}: {
  fleetPolicy: FleetPolicy | null;
  hasPolicySummary: boolean;
  localRulesOverride: boolean;
  rulesLockedByPolicy: boolean;
  draftRules: RoutingRule[];
  filteredRules: { rule: RoutingRule; origIdx: number }[];
  egressChoices: { id: string; label: string }[];
  newRuleKind: "domain_suffix" | "ip_cidr";
  newRuleValue: string;
  newRuleTarget: string;
  ruleSearch: string;
  ruleTargetFilter: string;
  busy: boolean;
  onSetLocalRulesOverride: (next: boolean) => void;
  onDiscardRulesOverride: () => void;
  onNewRuleKindChange: (kind: "domain_suffix" | "ip_cidr") => void;
  onNewRuleValueChange: (val: string) => void;
  onNewRuleTargetChange: (target: string) => void;
  onRuleSearchChange: (q: string) => void;
  onRuleTargetFilterChange: (filter: string) => void;
  onAddRoutingRule: () => void;
  onRemoveRoutingRule: (origIdx: number) => void;
  onOpenPolicy: () => void;
}) {
  return (
            <div className="detail-stack">
              {fleetPolicy && (
                <div
                  className={
                    localRulesOverride
                      ? "inheritance-banner is-override"
                      : "inheritance-banner"
                  }
                >
                  <div className="inheritance-copy">
                    <div className="inline-actions">
                      <span
                        className={
                          localRulesOverride
                            ? "rev-pill is-pending"
                            : "rev-pill is-synced"
                        }
                      >
                        {localRulesOverride
                          ? "本机临时覆盖已开启"
                          : `继承自统一策略 v${fleetPolicy.revision}（只读）`}
                      </span>
                      <strong>
                        {localRulesOverride
                          ? "当前修改仅下发至本台路由器，下次统一策略更新版本时将自动重新对齐"
                          : "分流规则当前由全网统一策略集中维护"}
                      </strong>
                    </div>
                    <p className="muted">
                      {localRulesOverride
                        ? "增删规则后点击页面底部「应用变更」立即下发；如需永久对所有站点生效，请前往「统一策略」编辑。"
                        : "如需新增长期生效的全局域名/IP 分流规则，请前往「统一策略」；如需仅在本站点临时调试，可开启本机临时覆盖。"}
                    </p>
                  </div>
                  <div className="inline-actions nowrap-actions">
                    <button
                      type="button"
                      className="btn secondary btn-sm"
                      onClick={onOpenPolicy}
                    >
                      前往统一策略
                    </button>
                    <button
                      type="button"
                      className={
                        localRulesOverride
                          ? "btn secondary btn-sm"
                          : "btn primary btn-sm"
                      }
                      onClick={() => {
                        if (localRulesOverride) onDiscardRulesOverride();
                        else onSetLocalRulesOverride(true);
                      }}
                    >
                      <IconSliders />
                      <span>
                        {localRulesOverride ? "退出本机覆盖" : "开启本机临时覆盖"}
                      </span>
                    </button>
                  </div>
                </div>
              )}

              <div className="subpanel-head">
                <div>
                  <div className="subpanel-title-row">
                    <h3>补充单条分流规则</h3>
                    <span className="count-badge tabular">
                      {draftRules.length}
                    </span>
                  </div>
                  <p className="muted">
                    将特定域名后缀或 IP 网段定向至指定出口或直连。
                  </p>
                </div>
              </div>

              {!rulesLockedByPolicy && (
                <div className="rule-add-bar">
                  <select
                    aria-label="新规则匹配类型"
                    value={newRuleKind}
                    onChange={(event) =>
                      onNewRuleKindChange(
                        event.target.value === "ip_cidr"
                          ? "ip_cidr"
                          : "domain_suffix",
                      )
                    }
                  >
                    <option value="domain_suffix">域名后缀</option>
                    <option value="ip_cidr">IP 网段</option>
                  </select>
                  <input
                    type="text"
                    aria-label="新规则匹配值"
                    value={newRuleValue}
                    onChange={(event) => onNewRuleValueChange(event.target.value)}
                    placeholder={
                      newRuleKind === "domain_suffix"
                        ? "openai.com"
                        : "10.0.0.0/8"
                    }
                  />
                  <select
                    aria-label="新规则目标出口"
                    value={newRuleTarget}
                    onChange={(event) => onNewRuleTargetChange(event.target.value)}
                  >
                    {egressChoices.map((cap) => (
                      <option key={cap.id} value={cap.id}>
                        {cap.label}
                      </option>
                    ))}
                    <option value="direct">直连</option>
                  </select>
                  <button
                    type="button"
                    className="btn secondary"
                    onClick={onAddRoutingRule}
                  >
                    <IconPlus />
                    <span>添加规则</span>
                  </button>
                </div>
              )}

              {draftRules.length > 0 && (
                <div className="rule-filter-bar">
                  <div
                    className="filter-pills"
                    role="group"
                    aria-label="按目标出口筛选规则"
                  >
                    <button
                      type="button"
                      className={
                        ruleTargetFilter === "all"
                          ? "pill-btn is-active"
                          : "pill-btn"
                      }
                      aria-pressed={ruleTargetFilter === "all"}
                      onClick={() => onRuleTargetFilterChange("all")}
                    >
                      全部 ({draftRules.length})
                    </button>
                    {egressChoices.map((cap) => {
                      const count = draftRules.filter(
                        (r) => routingRuleEgress(r) === cap.id,
                      ).length;
                      if (count === 0) return null;
                      return (
                        <button
                          key={cap.id}
                          type="button"
                          className={
                            ruleTargetFilter === cap.id
                              ? "pill-btn is-active"
                              : "pill-btn"
                          }
                          aria-pressed={ruleTargetFilter === cap.id}
                          onClick={() => onRuleTargetFilterChange(cap.id)}
                        >
                          {cap.label} ({count})
                        </button>
                      );
                    })}
                    <button
                      type="button"
                      className={
                        ruleTargetFilter === "direct"
                          ? "pill-btn is-active"
                          : "pill-btn"
                      }
                      aria-pressed={ruleTargetFilter === "direct"}
                      onClick={() => onRuleTargetFilterChange("direct")}
                    >
                      直连 ({draftRules.filter((r) => r.target === "direct").length})
                    </button>
                  </div>
                  <div className="search-input-wrap">
                    <IconSearch />
                    <label htmlFor="routing-filter-search" className="sr-only">
                      筛选分流规则
                    </label>
                    <input
                      id="routing-filter-search"
                      type="search"
                      value={ruleSearch}
                      onChange={(event) => onRuleSearchChange(event.target.value)}
                      placeholder="按域名、IP 或出口筛选…"
                    />
                  </div>
                </div>
              )}

              {draftRules.length === 0 ? (
                <div className="empty-state">
                  <p className="muted">
                    {hasPolicySummary
                      ? "当前未配置额外单条分流规则，全部流量按业务分流卡片与默认总出口自动路由。"
                      : "等待路由器上报当前规则摘要。"}
                  </p>
                </div>
              ) : filteredRules.length === 0 ? (
                <div className="empty-state">
                  <p className="muted">没有符合当前筛选条件的分流规则。</p>
                  <button
                    type="button"
                    className="btn secondary"
                    onClick={() => {
                      onRuleSearchChange("");
                      onRuleTargetFilterChange("all");
                    }}
                  >
                    重置筛选
                  </button>
                </div>
              ) : (
                <div
                  className="table-wrapper"
                  role="region"
                  aria-label="分流规则列表"
                >
                  <table className="data-table is-compact">
                    <thead>
                      <tr>
                        <th scope="col">匹配类型</th>
                        <th scope="col">匹配内容</th>
                        <th scope="col">目标出口</th>
                        <th scope="col">配置来源</th>
                        {!rulesLockedByPolicy && (
                          <th scope="col" className="col-right">
                            操作
                          </th>
                        )}
                      </tr>
                    </thead>
                    <tbody>
                      {filteredRules.map(({ rule, origIdx }) => {
                        const targetLabel =
                          rule.target === "direct"
                            ? "直连"
                            : egressChoices.find(
                                (c) => c.id === routingRuleEgress(rule),
                              )?.label ??
                              routingRuleEgress(rule) ??
                              "—";
                        return (
                          <tr key={`${rule.kind}-${rule.value}-${origIdx}`}>
                            <td data-label="匹配类型" className="nowrap-cell">
                              <span className="exit-chip">
                                {formatRuleKind(rule.kind)}
                              </span>
                            </td>
                            <td data-label="匹配内容">
                              <code>{rule.value}</code>
                            </td>
                            <td data-label="目标出口" className="nowrap-cell">
                              <span className="exit-chip">{targetLabel}</span>
                            </td>
                            <td data-label="配置来源" className="nowrap-cell">
                              <span className="mono-xs muted">
                                {fleetPolicy && !localRulesOverride
                                  ? `统一策略 v${fleetPolicy.revision}`
                                  : "本机配置"}
                              </span>
                            </td>
                            {!rulesLockedByPolicy && (
                              <td data-label="操作" className="col-right">
                                <button
                                  type="button"
                                  className="btn danger-outline btn-sm"
                                  onClick={() => onRemoveRoutingRule(origIdx)}
                                >
                                  <IconTrash />
                                  <span>删除</span>
                                </button>
                              </td>
                            )}
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
  );
}
