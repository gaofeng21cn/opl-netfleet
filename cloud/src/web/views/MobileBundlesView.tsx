import { useMemo } from "react";
import {
  formatMobileTopologySummary,
  formatRelativeTime,
  formatSeatSummary,
  formatSourceDisplay,
  type PublicMobileBundle,
  type Source,
} from "../api.js";
import {
  IconEdit,
  IconKey,
  IconMobile,
  IconPlus,
  IconTrash,
} from "../charts.js";

export function MobileBundlesView({
  sources,
  mobileBundles,
  busy,
  onCreateMobileBundle,
  onEditMobileBundle,
  onRotateMobileBundleToken,
  onRevokeMobileBundleToken,
  onDeleteMobileBundle,
  onOpenSubscriptions,
}: {
  sources: Source[];
  mobileBundles: PublicMobileBundle[];
  busy: boolean;
  onCreateMobileBundle: () => void;
  onEditMobileBundle: (bundle: PublicMobileBundle) => void;
  onRotateMobileBundleToken: (bundle: PublicMobileBundle) => void;
  onRevokeMobileBundleToken: (bundle: PublicMobileBundle) => void;
  onDeleteMobileBundle: (bundle: PublicMobileBundle) => void;
  onOpenSubscriptions: () => void;
}) {
  const sourceById = useMemo(
    () => new Map(sources.map((src) => [src.id, src] as const)),
    [sources],
  );

  const summary = useMemo(() => {
    const activeCount = mobileBundles.filter((b) => b.token_active).length;
    const occupiedSeats = mobileBundles
      .filter((b) => b.token_active)
      .reduce((sum, b) => sum + b.reserved_ips * b.grants.length, 0);
    const availableSources = sources.filter(
      (s) => !formatSeatSummary(s).full,
    ).length;
    const wifiBypassCount = mobileBundles.filter(
      (b) => b.bypass_ssids.length > 0,
    ).length;
    return { activeCount, occupiedSeats, availableSources, wifiBypassCount };
  }, [mobileBundles, sources]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1>移动订阅</h1>
          <p className="muted">
            为手机、平板与随身笔电按需勾选上游主备订阅子集，生成专属脱敏的 Stash / Mihomo 导入链接，并在回家连入指定 Wi-Fi 时自动直连释放席位。
          </p>
        </div>
        <div className="header-actions">
          {sources.length > 0 ? (
            <button
              type="button"
              className="btn primary"
              disabled={busy}
              onClick={onCreateMobileBundle}
            >
              <IconPlus />
              <span>新建移动设备订阅</span>
            </button>
          ) : (
            <button
              type="button"
              className="btn primary"
              onClick={onOpenSubscriptions}
            >
              <IconPlus />
              <span>先添加上游订阅</span>
            </button>
          )}
        </div>
      </div>

      <section className="kpi-strip is-compact" aria-label="移动订阅汇总指标">
        <div className="kpi-cell">
          <span className="kpi-label">已启用移动订阅</span>
          <strong className="kpi-value-sm tabular">
            {summary.activeCount} / {mobileBundles.length}
          </strong>
          <span className="kpi-sub muted mono-xs">
            独立 43 位凭据隔离，单台遗失可随时停用
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">移动席位总占用</span>
          <strong className="kpi-value-sm tabular">
            {summary.occupiedSeats} 席位
          </strong>
          <span className="kpi-sub muted mono-xs">
            停用移动订阅可立即归还并发 IP 额度
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">可分配上游订阅</span>
          <strong className="kpi-value-sm tabular">
            {summary.availableSources} / {sources.length}
          </strong>
          <span className="kpi-sub muted mono-xs">
            并发 IP 尚有余量的上游机场数
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">Wi-Fi 自动直连释放</span>
          <strong className="kpi-value-sm tabular">
            {summary.wifiBypassCount} 个已启用
          </strong>
          <span className="kpi-sub muted mono-xs">
            连入家庭或办公室路由 Wi-Fi 时自动切直连
          </span>
        </div>
      </section>

      <section className="panel" aria-labelledby="mobile-bundles-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <IconMobile />
            <h2 id="mobile-bundles-heading">移动设备订阅列表（iOS / macOS / Android）</h2>
            <span className="count-badge tabular">{mobileBundles.length}</span>
          </div>
          <span className="mono-xs muted">
            支持 Stash 一键导入（smart 零探测优选 + 灾备零流量休眠）与 Mihomo 兼容格式
          </span>
        </div>

        {mobileBundles.length > 0 ? (
          <div
            tabIndex={0}
            role="region"
            aria-labelledby="mobile-bundles-heading"
            className="table-wrapper"
          >
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">订阅名称</th>
                  <th scope="col">主备拓扑与下发方式</th>
                  <th scope="col">包含的上游订阅</th>
                  <th scope="col">席位占用与 Wi-Fi 直连</th>
                  <th scope="col">状态与最近拉取</th>
                  <th scope="col" className="col-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {mobileBundles.map((bundle) => {
                  const primaryLabels = bundle.grants
                    .filter(
                      (gid) =>
                        (bundle.provider_roles[gid] ?? "primary") === "primary",
                    )
                    .map((gid) => {
                      const s = sourceById.get(gid);
                      return s ? formatSourceDisplay(s) : gid;
                    });
                  const reserveLabels = bundle.grants
                    .filter((gid) => bundle.provider_roles[gid] === "reserve")
                    .map((gid) => {
                      const s = sourceById.get(gid);
                      return s ? formatSourceDisplay(s) : gid;
                    });

                  return (
                    <tr key={bundle.id}>
                      <th scope="row" className="sticky-col">
                        <strong>{bundle.name}</strong>
                        <div className="mono-xs muted">
                          {bundle.id} · v{bundle.revision}
                        </div>
                      </th>
                      <td data-label="主备拓扑与下发方式" className="nowrap-cell">
                        <span className="exit-chip">
                          {formatMobileTopologySummary(bundle)}
                        </span>
                        <div className="cell-sub mono-xs muted">
                          {bundle.provider_delivery === "proxy_url"
                            ? "云端脱敏代理"
                            : "直连原始链接"}
                        </div>
                      </td>
                      <td data-label="包含的上游订阅">
                        {primaryLabels.length > 0 && (
                          <div>
                            <span className="trunk-pill-badge is-accent">
                              主用
                            </span>{" "}
                            <span>{primaryLabels.join("、")}</span>
                          </div>
                        )}
                        {reserveLabels.length > 0 && (
                          <div className="cell-sub">
                            <span className="trunk-pill-badge is-neutral">
                              灾备休眠
                            </span>{" "}
                            <span className="muted">
                              {reserveLabels.join("、")}
                            </span>
                          </div>
                        )}
                      </td>
                      <td data-label="席位占用与 Wi-Fi 直连">
                        <span className="tabular">
                          {bundle.token_active
                            ? `每条上游占用 ${bundle.reserved_ips} IP`
                            : `0 IP（预设 ${bundle.reserved_ips} IP）`}
                        </span>
                        {bundle.bypass_ssids.length > 0 && (
                          <div className="cell-sub mono-xs muted">
                            Wi-Fi 直连：{bundle.bypass_ssids.join(", ")}
                          </div>
                        )}
                      </td>
                      <td data-label="状态与最近拉取" className="nowrap-cell">
                        <span
                          className={
                            bundle.token_active
                              ? "status-pill is-online"
                              : "status-pill is-offline"
                          }
                        >
                          <span
                            className={
                              bundle.token_active
                                ? "status-dot is-online"
                                : "status-dot is-offline"
                            }
                            aria-hidden="true"
                          />
                          <span>
                            {bundle.token_active ? "已启用" : "已停用"}
                          </span>
                        </span>
                        <div className="cell-sub mono-xs muted">
                          {bundle.last_pulled_at
                            ? `最近更新 ${formatRelativeTime(bundle.last_pulled_at)}`
                            : "客户端尚未拉取"}
                        </div>
                      </td>
                      <td data-label="操作" className="col-right">
                        <div className="inline-actions justify-end">
                          <button
                            type="button"
                            className={
                              bundle.token_active
                                ? "btn secondary btn-sm"
                                : "btn primary btn-sm"
                            }
                            disabled={busy}
                            onClick={() => onRotateMobileBundleToken(bundle)}
                          >
                            <IconKey />
                            <span>
                              {bundle.token_active
                                ? "重新生成链接"
                                : "启用并获取链接"}
                            </span>
                          </button>
                          <button
                            type="button"
                            className="btn secondary btn-sm"
                            disabled={busy}
                            onClick={() => onEditMobileBundle(bundle)}
                          >
                            <IconEdit />
                            <span>编辑</span>
                          </button>
                          {bundle.token_active && (
                            <button
                              type="button"
                              className="btn secondary btn-sm"
                              disabled={busy}
                              onClick={() => onRevokeMobileBundleToken(bundle)}
                            >
                              停用释放席位
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn danger-outline btn-sm"
                            disabled={busy}
                            onClick={() => onDeleteMobileBundle(bundle)}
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
            <h3>尚未创建移动设备订阅</h3>
            <p className="muted">
              {sources.length > 0
                ? "从云端上游订阅池按需勾选主备机场子集并设定预留并发 IP 数，即可一键生成 Stash 与 Mihomo 专属脱敏订阅链接。"
                : "请先在「上游订阅」中添加至少一条加密机场订阅，然后再创建移动设备订阅。"}
            </p>
            <div className="inline-actions justify-center">
              {sources.length > 0 ? (
                <button
                  type="button"
                  className="btn primary"
                  disabled={busy}
                  onClick={onCreateMobileBundle}
                >
                  <IconPlus />
                  <span>新建第一份移动设备订阅</span>
                </button>
              ) : (
                <button
                  type="button"
                  className="btn primary"
                  onClick={onOpenSubscriptions}
                >
                  <span>前往添加上游订阅</span>
                </button>
              )}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
