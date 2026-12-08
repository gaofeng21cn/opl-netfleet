import type { RemoteCommandKind } from "../../../contracts.js";
import {
  formatBillingLabel,
  formatSeatSummary,
  formatSourceDisplay,
  type Site,
  type Source,
} from "../../api.js";
import { IconRefresh } from "../../charts.js";
import type { InspectorTarget } from "../../inspector.js";

export function SiteSubscriptionsTab({
  site,
  sources,
  draftGrants,
  draftRoles,
  inspector,
  busy,
  refreshing,
  onToggleGrant,
  onRoleChange,
  onDispatchAction,
  onOpenSubscriptions,
  onInspect,
}: {
  site: Site;
  sources: Source[];
  draftGrants: string[];
  draftRoles: Record<string, "primary" | "reserve">;
  inspector: InspectorTarget;
  busy: boolean;
  refreshing: boolean;
  onToggleGrant: (sourceId: string, checked: boolean) => void;
  onRoleChange: (sourceId: string, role: "primary" | "reserve") => void;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onOpenSubscriptions: () => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  return (
            <div className="detail-stack">
              <div className="subpanel-head">
                <div>
                  <h3>本站点上游订阅与主备角色</h3>
                  <p className="muted">
                    勾选允许下发到本路由器的上游订阅并设定主备角色（至少保留 1 条主用），修改后点击底部「应用变更」生效。
                  </p>
                </div>
                <div className="header-actions nowrap-actions">
                  <button
                    type="button"
                    className="btn secondary"
                    disabled={busy || refreshing}
                    onClick={() =>
                      void onDispatchAction(site.id, "refresh_subscriptions")
                    }
                  >
                    <IconRefresh spinning={refreshing} />
                    <span>立即刷新订阅</span>
                  </button>
                  <button
                    type="button"
                    className="btn secondary"
                    onClick={onOpenSubscriptions}
                  >
                    前往上游订阅池
                  </button>
                </div>
              </div>

              {sources.length ? (
                <div
                  className="table-wrapper"
                  role="region"
                  aria-label="站点订阅授权与主备列表"
                >
                  <table className="data-table is-compact">
                    <thead>
                      <tr>
                        <th scope="col">授权启用</th>
                        <th scope="col">上游订阅</th>
                        <th scope="col">并发席位状态</th>
                        <th scope="col">本站点角色</th>
                        <th scope="col">每月重置日</th>
                      </tr>
                    </thead>
                    <tbody>
                      {sources.map((source) => {
                        const checked = draftGrants.includes(source.id);
                        const savedHas = site.grants.includes(source.id);
                        const seat = formatSeatSummary(source);
                        const lockedBySeats = !savedHas && seat.full && !checked;
                        const role = draftRoles[source.id] ?? "primary";
                        const isInspected =
                          inspector?.kind === "subscription" &&
                          inspector.sourceId === source.id;
                        return (
                          <tr
                            key={source.id}
                            className={isInspected ? "is-inspected" : undefined}
                          >
                            <td data-label="授权启用">
                              <input
                                type="checkbox"
                                checked={checked}
                                disabled={busy || lockedBySeats}
                                aria-label={`向 ${site.name} 授权订阅 ${formatSourceDisplay(source)}`}
                                onChange={() => onToggleGrant(source.id, !checked)}
                              />
                            </td>
                            <th scope="row">
                              <button
                                type="button"
                                className="row-title-btn"
                                onClick={() =>
                                  onInspect({
                                    kind: "subscription",
                                    sourceId: source.id,
                                  })
                                }
                              >
                                <span className="row-title-text">
                                  {formatSourceDisplay(source)}
                                </span>
                              </button>
                            </th>
                            <td data-label="并发席位状态">
                              <span
                                className={
                                  seat.full
                                    ? "rev-pill is-pending tabular"
                                    : "rev-pill is-synced tabular"
                                }
                              >
                                {seat.label}
                              </span>
                            </td>
                            <td data-label="本站点角色">
                              <select
                                className="compact-select"
                                aria-label={`${formatSourceDisplay(source)} 主备角色`}
                                value={role}
                                disabled={!checked}
                                onChange={(event) =>
                                  onRoleChange(
                                    source.id,
                                    event.target.value === "reserve" ? "reserve" : "primary",
                                  )
                                }
                              >
                                <option value="primary">主用订阅</option>
                                <option value="reserve">备用订阅</option>
                              </select>
                            </td>
                            <td data-label="每月重置日" className="nowrap-cell">
                              <span className="mono-xs muted">
                                {source.quota_reset_day != null
                                  ? `每月 ${source.quota_reset_day} 日`
                                  : "未设置"}
                              </span>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="empty-state">
                  <h3>云端上游订阅池为空</h3>
                  <p className="muted">
                    若路由器本地已有订阅，点击上方「一键导入云端」即可直接同步入库；也可前往「上游订阅」手动添加。
                  </p>
                  <button
                    type="button"
                    className="btn primary"
                    onClick={onOpenSubscriptions}
                  >
                    前往上游订阅
                  </button>
                </div>
              )}
            </div>
  );
}
