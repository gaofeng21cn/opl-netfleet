import { useEffect, useState } from "react";
import {
  classifySite,
  evaluateSiteSync,
  formatBillingLabel,
  formatBytes,
  formatRelativeTime,
  formatSeatSummary,
  formatSiteOptionLabel,
  formatSourceDisplay,
  formatUserAgent,
  isMobileSite,
  type AggregatedSourceQuota,
  type FleetPolicy,
  type Site,
  type Source,
} from "../api.js";
import {
  IconEdit,
  IconPlus,
  IconTrash,
  QuotaProgressSvg,
} from "../charts.js";
import type { InspectorTarget } from "../inspector.js";

export function SubscriptionsView({
  sites,
  sources,
  quotaMap,
  fleetPolicy,
  inspector,
  busy,
  onAddSubscription,
  onEditSubscription,
  onDeleteSubscription,
  onSaveSiteGrants,
  onOpenSite,
  onOpenMobile,
  onInspect,
}: {
  sites: Site[];
  sources: Source[];
  quotaMap: Map<string, AggregatedSourceQuota>;
  fleetPolicy: FleetPolicy | null;
  inspector: InspectorTarget;
  busy: boolean;
  onAddSubscription: () => void;
  onEditSubscription: (source: Source) => void;
  onDeleteSubscription: (source: Source) => void;
  onSaveSiteGrants: (siteId: string, grants: string[]) => Promise<boolean>;
  onOpenSite: (siteId: string) => void;
  onOpenMobile: () => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [drafts, setDrafts] = useState<Record<string, string[]>>({});

  useEffect(() => {
    setDrafts((prev) => {
      const next: Record<string, string[]> = {};
      for (const site of sites) {
        next[site.id] = prev[site.id]
          ? prev[site.id].filter((id) => sources.some((src) => src.id === id))
          : [...site.grants];
      }
      return next;
    });
  }, [sites, sources]);

  function isSiteDirty(site: Site): boolean {
    const draft = [...new Set(drafts[site.id] ?? site.grants)].sort();
    const saved = [...new Set(site.grants)].sort();
    return draft.join(",") !== saved.join(",");
  }

  function toggleCell(site: Site, sourceId: string) {
    const current = drafts[site.id] ?? site.grants;
    const next = current.includes(sourceId)
      ? current.filter((id) => id !== sourceId)
      : [...current, sourceId];
    setDrafts((prev) => ({ ...prev, [site.id]: next }));
  }

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1>上游订阅</h1>
          <p className="muted">
            集中密封保管机场订阅凭据，实时聚合网关上报的剩余流量配额，并统一核算网关站点与{" "}
            <button
              type="button"
              className="btn-inline-link"
              onClick={onOpenMobile}
            >
              移动订阅
            </button>{" "}
            的并发 IP 席位。
          </p>
        </div>
        <div className="header-actions">
          <button
            type="button"
            className="btn primary"
            onClick={onAddSubscription}
          >
            <IconPlus />
            <span>添加上游订阅</span>
          </button>
        </div>
      </div>

      <section className="panel" aria-labelledby="pool-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="pool-heading">上游加密订阅池</h2>
            <span className="count-badge tabular">{sources.length}</span>
          </div>
          <span className="mono-xs muted">
            AES-256-GCM 密封存储 · 点击任意订阅名称可在右侧并排查看详情
          </span>
        </div>

        {sources.length ? (
          <div
            tabIndex={0}
            role="region"
            aria-labelledby="pool-heading"
            className="table-wrapper"
          >
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">机场 / 订阅名称</th>
                  <th scope="col">计费与重置日</th>
                  <th scope="col">剩余流量配额</th>
                  <th scope="col">并发 IP 席位占用</th>
                  <th scope="col" className="col-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {sources.map((source) => {
                  const seat = formatSeatSummary(source);
                  const quota = quotaMap.get(source.id);
                  const holdersText = (source.seat_holders ?? [])
                    .map((h) => `${h.name}${h.ips > 1 ? `(${h.ips})` : ""}`)
                    .join("、");
                  const isInspected =
                    inspector?.kind === "subscription" &&
                    inspector.sourceId === source.id;

                  return (
                    <tr
                      key={source.id}
                      className={isInspected ? "is-inspected" : undefined}
                    >
                      <th scope="row" className="sticky-col">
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
                          <span className="mono-xs muted">
                            {formatUserAgent(source.user_agent)}
                          </span>
                        </button>
                      </th>
                      <td data-label="计费与重置日" className="nowrap-cell">
                        <span className="exit-chip">
                          {formatBillingLabel(source.billing)}
                        </span>
                        {source.billing !== "buyout" &&
                          source.quota_reset_day != null && (
                            <div className="cell-sub mono-xs muted">
                              每月 {source.quota_reset_day} 日重置
                            </div>
                          )}
                      </td>
                      <td data-label="剩余流量配额">
                        {!quota ? (
                          <span className="mono-xs muted">待网关同步用量</span>
                        ) : quota.exhausted ? (
                          <span className="quota-badge-warn">流量已耗尽</span>
                        ) : quota.remaining_bytes != null ? (
                          <div className="table-quota-cell">
                            <div className="table-quota-top tabular mono-xs">
                              <strong>
                                {formatBytes(quota.remaining_bytes)}
                              </strong>
                              {quota.total_bytes != null && (
                                <span className="muted">
                                  {" "}
                                  / {formatBytes(quota.total_bytes)}
                                </span>
                              )}
                            </div>
                            {quota.total_bytes != null &&
                              quota.total_bytes > 0 && (
                                <QuotaProgressSvg
                                  remaining={quota.remaining_bytes}
                                  total={quota.total_bytes}
                                />
                              )}
                            <div className="mono-xs muted">
                              {quota.reportedBySiteName} ·{" "}
                              {formatRelativeTime(quota.reportedAt)}
                            </div>
                          </div>
                        ) : (
                          <span className="mono-xs muted">未返回用量头</span>
                        )}
                      </td>
                      <td data-label="并发 IP 席位占用">
                        <span
                          className={
                            seat.full
                              ? "rev-pill is-pending tabular"
                              : "rev-pill is-synced tabular"
                          }
                        >
                          {seat.label}
                        </span>
                        {holdersText && (
                          <div className="cell-sub muted mono-xs">
                            占用方：{holdersText}
                          </div>
                        )}
                      </td>
                      <td data-label="操作" className="col-right">
                        <div className="inline-actions justify-end">
                          <button
                            type="button"
                            className="btn secondary btn-sm"
                            disabled={busy}
                            onClick={() => onEditSubscription(source)}
                          >
                            <IconEdit />
                            <span>编辑</span>
                          </button>
                          <button
                            type="button"
                            className="btn danger-outline btn-sm"
                            disabled={busy}
                            onClick={() => onDeleteSubscription(source)}
                          >
                            <IconTrash />
                            <span>删除</span>
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-state">
            <h3>上游加密订阅池为空</h3>
            <p className="muted">
              添加第一条 HTTPS 机场订阅或从已接入网关一键导入后，即可向多台路由器与移动设备按需分配。
            </p>
            <button
              type="button"
              className="btn primary"
              onClick={onAddSubscription}
            >
              <IconPlus />
              <span>添加第一条上游订阅</span>
            </button>
          </div>
        )}
      </section>

      <section className="panel" aria-labelledby="matrix-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="matrix-heading">网关站点订阅授权矩阵</h2>
            <span className="count-badge tabular">{sites.length} 个站点</span>
          </div>
          <span className="mono-xs muted">
            满席位订阅对未授权站点自动置灰锁定；单站点主备角色可在对应站点「订阅与主备」中调整
          </span>
        </div>

        {sites.length && sources.length ? (
          <div
            tabIndex={0}
            role="region"
            aria-labelledby="matrix-heading"
            className="table-wrapper"
          >
            <table className="data-table matrix-table">
              <thead>
                <tr>
                  <th scope="col">网关站点</th>
                  {sources.map((source) => {
                    const seat = formatSeatSummary(source);
                    return (
                      <th key={source.id} scope="col" className="col-center">
                        <div>{formatSourceDisplay(source)}</div>
                        <div className="mono-xs muted tabular">{seat.label}</div>
                      </th>
                    );
                  })}
                  <th scope="col" className="col-right">
                    保存授权
                  </th>
                </tr>
              </thead>
              <tbody>
                {sites.map((site) => {
                  const dirty = isSiteDirty(site);
                  const draft = drafts[site.id] ?? site.grants;
                  const sync = evaluateSiteSync(site, fleetPolicy);
                  return (
                    <tr
                      key={site.id}
                      className={dirty ? "is-dirty-row" : undefined}
                    >
                      <th scope="row" className="sticky-col">
                        <button
                          type="button"
                          className="row-title-btn"
                          onClick={() => onOpenSite(site.id)}
                        >
                          <span className="row-title-text">
                            {formatSiteOptionLabel(site, sites)}
                          </span>
                          <span className="mono-xs muted">{sync.label}</span>
                        </button>
                        {isMobileSite(site) && (
                          <span className="exit-chip">移动设备</span>
                        )}
                      </th>
                      {sources.map((source) => {
                        const checked = draft.includes(source.id);
                        const savedHas = site.grants.includes(source.id);
                        const seatFullForNew =
                          !savedHas && formatSeatSummary(source).full;
                        return (
                          <td
                            key={source.id}
                            data-label={formatSourceDisplay(source)}
                            className="col-center"
                          >
                            <label
                              className="matrix-check"
                              title={
                                seatFullForNew
                                  ? `${formatSourceDisplay(source)} 并发 IP 席位已满`
                                  : undefined
                              }
                            >
                              <input
                                type="checkbox"
                                checked={checked}
                                disabled={busy || (seatFullForNew && !checked)}
                                aria-label={`允许站点 ${site.name} 拉取 ${formatSourceDisplay(source)}`}
                                onChange={() => toggleCell(site, source.id)}
                              />
                              <span className="matrix-mobile-label">
                                {formatSourceDisplay(source)}
                              </span>
                            </label>
                          </td>
                        );
                      })}
                      <td data-label="保存授权" className="col-right">
                        <div className="inline-actions justify-end">
                          {dirty ? (
                            <>
                              <button
                                type="button"
                                className="btn secondary btn-sm"
                                disabled={busy}
                                onClick={() =>
                                  setDrafts((prev) => ({
                                    ...prev,
                                    [site.id]: [...site.grants],
                                  }))
                                }
                              >
                                重置
                              </button>
                              <button
                                type="button"
                                className="btn primary btn-sm"
                                disabled={busy}
                                onClick={() =>
                                  void onSaveSiteGrants(
                                    site.id,
                                    [...new Set(draft)].sort(),
                                  )
                                }
                              >
                                保存
                              </button>
                            </>
                          ) : (
                            <span className="mono-xs muted">已对齐</span>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-state">
            <p className="muted">
              {sites.length === 0
                ? "接入至少一台网关站点后，即可在此按矩阵批量授权上游订阅。"
                : "请先在上方添加至少一条上游订阅。"}
            </p>
          </div>
        )}
      </section>
    </div>
  );
}
