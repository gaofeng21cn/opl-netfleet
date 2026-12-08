import type { FormEvent } from "react";
import type { RoutingRule } from "../../../contracts.js";
import {
  formatRuleKind,
  type FleetPolicyEgress,
  type FleetPolicyInput,
} from "../../api.js";
import { IconPlus, IconSearch, IconTrash } from "../../charts.js";

export function FleetRoutingRulesPanel({
  draft,
  egressEntries,
  filteredRules,
  ruleSearch,
  newRuleKind,
  newRuleVal,
  newRuleTarget,
  busy,
  onRuleSearchChange,
  onNewRuleKindChange,
  onNewRuleValChange,
  onNewRuleTargetChange,
  onAddRoutingRule,
  updateDraft,
}: {
  draft: FleetPolicyInput;
  egressEntries: [string, FleetPolicyEgress][];
  filteredRules: { rule: RoutingRule; idx: number }[];
  ruleSearch: string;
  newRuleKind: "domain_suffix" | "ip_cidr";
  newRuleVal: string;
  newRuleTarget: string;
  busy: boolean;
  onRuleSearchChange: (val: string) => void;
  onNewRuleKindChange: (kind: "domain_suffix" | "ip_cidr") => void;
  onNewRuleValChange: (val: string) => void;
  onNewRuleTargetChange: (target: string) => void;
  onAddRoutingRule: (event: FormEvent) => void;
  updateDraft: (updater: (prev: FleetPolicyInput) => FleetPolicyInput) => void;
}) {
  return (
      <section className="panel" aria-labelledby="fleet-rules-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-rules-heading">全网补充单条分流规则</h2>
            <span className="count-badge tabular">
              {draft.routing_rules.length}
            </span>
          </div>
          <search>
            <div className="search-input-wrap">
              <IconSearch />
              <label htmlFor="fleet-rule-search" className="sr-only">
                搜索分流规则
              </label>
              <input
                id="fleet-rule-search"
                type="search"
                value={ruleSearch}
                onChange={(event) => onRuleSearchChange(event.target.value)}
                placeholder="筛选域名、IP 或出口…"
              />
            </div>
          </search>
        </div>

        <div className="fleet-form-section">
          <form className="rule-add-bar" onSubmit={onAddRoutingRule}>
            <select
              aria-label="规则类型"
              value={newRuleKind}
              onChange={(event) =>
                onNewRuleKindChange(
                  event.target.value as "domain_suffix" | "ip_cidr",
                )
              }
            >
              <option value="domain_suffix">域名后缀</option>
              <option value="ip_cidr">IP 网段 (CIDR)</option>
            </select>
            <input
              aria-label="匹配域名或网段"
              placeholder={
                newRuleKind === "domain_suffix"
                  ? "example.com"
                  : "198.51.100.0/24"
              }
              value={newRuleVal}
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              onChange={(event) => onNewRuleValChange(event.target.value)}
            />
            <select
              aria-label="目标出口"
              value={newRuleTarget}
              onChange={(event) => onNewRuleTargetChange(event.target.value)}
            >
              {egressEntries.map(([eid, eg]) => (
                <option key={eid} value={eid}>
                  {eg.display_name}
                </option>
              ))}
              <option value="direct">默认直连</option>
            </select>
            <button type="submit" className="btn secondary" disabled={busy}>
              <IconPlus />
              <span>添加规则</span>
            </button>
          </form>

          {filteredRules.length > 0 ? (
            <div
              tabIndex={0}
              role="region"
              aria-label="统一分流规则列表"
              className="table-wrapper"
            >
              <table className="data-table is-compact">
                <thead>
                  <tr>
                    <th scope="col">匹配类型</th>
                    <th scope="col">匹配内容</th>
                    <th scope="col">目标出口</th>
                    <th scope="col" className="col-right">
                      操作
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {filteredRules.map(({ rule, idx }) => (
                    <tr key={`${rule.kind}-${rule.value}-${idx}`}>
                      <td data-label="匹配类型" className="nowrap-cell">
                        <span className="exit-chip">
                          {formatRuleKind(rule.kind)}
                        </span>
                      </td>
                      <td data-label="匹配内容">
                        <code>{rule.value}</code>
                      </td>
                      <td data-label="目标出口" className="nowrap-cell">
                        <span className="exit-chip">
                          {rule.target === "direct"
                            ? "默认直连"
                            : draft.egresses[rule.egress ?? ""]?.display_name ||
                              rule.egress}
                        </span>
                      </td>
                      <td data-label="操作" className="col-right">
                        <button
                          type="button"
                          className="btn danger-outline btn-sm"
                          disabled={busy}
                          onClick={() =>
                            updateDraft((prev) => ({
                              ...prev,
                              routing_rules: prev.routing_rules.filter(
                                (_, i) => i !== idx,
                              ),
                            }))
                          }
                        >
                          <IconTrash />
                          <span>删除</span>
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="muted mono-xs no-margin">
              当前无额外单条分流规则。
            </p>
          )}
        </div>
      </section>
  );
}
