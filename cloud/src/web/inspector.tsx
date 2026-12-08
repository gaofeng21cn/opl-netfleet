import { useEffect, useMemo, useState } from "react";
import {
  aggregateSourceQuotas,
  effectiveEgressQualification,
  egressAvailableRegions,
  formatBillingLabel,
  formatBytes,
  formatCommandKind,
  formatEgressDataPath,
  formatQualification,
  formatReceiptTime,
  formatRegionName,
  formatRelativeTime,
  formatRouteState,
  formatSeatSummary,
  formatSiteOptionLabel,
  formatSourceDisplay,
  formatUserAgent,
  formatUserMode,
  heartbeatEgresses,
  rttTier,
  sanitizeNodeName,
  type AggregatedSourceQuota,
  type Site,
  type Source,
} from "./api.js";
import {
  IconCheck,
  IconClose,
  IconEdit,
  IconRefresh,
  IconTrash,
  QuotaProgressSvg,
} from "./charts.js";

export type InspectorTarget =
  | { kind: "exit"; siteId: string; egressId: string }
  | { kind: "subscription"; sourceId: string }
  | null;

export function InspectorDrawer({
  target,
  sites,
  sources,
  quotaMap,
  busy,
  onClose,
  onDispatchAction,
  onEditSubscription,
  onDeleteSubscription,
  onOpenSite,
}: {
  target: InspectorTarget;
  sites: Site[];
  sources: Source[];
  quotaMap?: Map<string, AggregatedSourceQuota>;
  busy: boolean;
  onClose: () => void;
  onDispatchAction: (
    siteId: string,
    kind: "select_exit" | "run_selection",
    payload?: Record<string, unknown>,
  ) => Promise<void>;
  onEditSubscription: (source: Source) => void;
  onDeleteSubscription: (source: Source) => void;
  onOpenSite: (siteId: string) => void;
}) {
  const [selectedRegion, setSelectedRegion] = useState("");
  const [pendingOp, setPendingOp] = useState<"auto" | "region" | "probe" | null>(null);

  const site =
    target?.kind === "exit"
      ? sites.find((item) => item.id === target.siteId) ?? null
      : null;
  const cap =
    target?.kind === "exit"
      ? heartbeatEgresses(site?.snapshot?.latest).find((item) => item.id === target.egressId) ??
        null
      : null;
  const source =
    target?.kind === "subscription"
      ? sources.find((item) => item.id === target.sourceId) ?? null
      : null;

  const isOpen = Boolean(
    (target?.kind === "exit" && site && cap) ||
      (target?.kind === "subscription" && source),
  );

  const resolvedQuotas = useMemo(
    () => quotaMap ?? aggregateSourceQuotas(sources, sites),
    [quotaMap, sources, sites],
  );

  useEffect(() => {
    if (target?.kind === "exit" && cap) {
      setSelectedRegion(
        cap.region ?? site?.snapshot?.latest.available_regions?.[0]?.id ?? "",
      );
    }
    setPendingOp(null);
  }, [target, cap, site]);

  useEffect(() => {
    if (!isOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector("dialog[open]")) return;
      onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isOpen, onClose]);

  if (!isOpen) return null;

  const selectableRegions = egressAvailableRegions(
    cap ?? undefined,
    site?.snapshot?.latest,
  );
  const usableRegions = selectableRegions.filter(
    (r) => r.available_count == null || r.available_count > 0,
  );
  const emptyRegions = selectableRegions.filter((r) => r.available_count === 0);
  const exitReceipts = (site?.command_receipts ?? [])
    .filter((item) => item.kind === "select_exit" || item.kind === "run_selection")
    .slice(0, 5);
  const egQual = effectiveEgressQualification(cap ?? undefined, site?.snapshot?.latest);

  const grantedSites = source
    ? sites.filter((item) => item.grants.includes(source.id))
    : [];
  const sourceQuota = source ? resolvedQuotas.get(source.id) : undefined;

  async function runExitOp(
    op: "auto" | "region" | "probe",
    fn: () => Promise<void>,
  ) {
    setPendingOp(op);
    try {
      await fn();
    } finally {
      setPendingOp(null);
    }
  }

  return (
    <aside
      className="inspector-panel"
      aria-labelledby="inspector-title"
    >
      {target?.kind === "exit" && site && cap && (
        <div className="inspector-body">
          <header className="inspector-head">
            <div className="inspector-title-block">
              <span className="inspector-kicker">出口详情 · {site.name}</span>
              <h2 id="inspector-title">{cap.name || cap.id}</h2>
            </div>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭右侧详情面板"
              title="关闭详情 (Esc)"
              onClick={onClose}
            >
              <IconClose />
            </button>
          </header>

          <dl className="inspector-facts tabular">
            <div>
              <dt>运行状态</dt>
              <dd>
                <span
                  className={`status-pill is-${
                    cap.alive === false
                      ? "offline"
                      : cap.state === "fallback_degraded" || cap.state === "direct_degraded"
                        ? "attention"
                        : "online"
                  }`}
                >
                  <span
                    className={`status-dot is-${
                      cap.alive === false
                        ? "offline"
                        : cap.state === "fallback_degraded" || cap.state === "direct_degraded"
                          ? "attention"
                          : "online"
                    }`}
                    aria-hidden="true"
                  />
                  <span>
                    {cap.alive === false ? "不可达" : formatRouteState(cap.state)}
                  </span>
                </span>
              </dd>
            </div>
            <div>
              <dt>准入资格</dt>
              <dd>{formatQualification(egQual?.state)}</dd>
            </div>
            <div>
              <dt>选路模式</dt>
              <dd>{formatUserMode(cap.user_mode)}</dd>
            </div>
            <div>
              <dt>当前路径</dt>
              <dd>{formatEgressDataPath(cap, site?.snapshot?.latest)}</dd>
            </div>
            <div>
              <dt>当前地区</dt>
              <dd>
                {cap.region_name || cap.region
                  ? formatRegionName(cap.region_name, cap.region)
                  : "—"}
              </dd>
            </div>
            <div>
              <dt>实测延迟</dt>
              <dd>
                {cap.rtt_ms != null ? (
                  <span className={`rtt-pill is-${rttTier(cap.rtt_ms)} tabular`}>
                    {cap.rtt_ms} ms
                  </span>
                ) : (
                  <span className="muted">—</span>
                )}
              </dd>
            </div>
            <div>
              <dt>承接订阅</dt>
              <dd>{cap.provider_name || cap.provider || "—"}</dd>
            </div>
            <div>
              <dt>命中节点</dt>
              <dd>{sanitizeNodeName(cap.node_name || cap.node) || "—"}</dd>
            </div>
          </dl>

          <section className="inspector-section">
            <h3>即时选路控制</h3>
            <p className="field-hint">
              点击后立即下发至「{site.name}」生效，主表仍可点击任意其他出口横向对比。
            </p>
            <div className="inspector-actions">
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() =>
                  void runExitOp("auto", () =>
                    onDispatchAction(site.id, "select_exit", {
                      egress_id: cap.id,
                      mode: "automatic",
                    }),
                  )
                }
              >
                {pendingOp === "auto" ? <IconRefresh spinning /> : <IconCheck />}
                <span>恢复自动选优</span>
              </button>
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() =>
                  void runExitOp("probe", () =>
                    onDispatchAction(site.id, "run_selection"),
                  )
                }
              >
                <IconRefresh spinning={pendingOp === "probe"} />
                <span>重新测速选优</span>
              </button>
            </div>

            {selectableRegions.length > 0 && (
              <div className="inspector-region-pick">
                <label htmlFor="inspector-region-select">锁定指定出口地区</label>
                <div className="inspector-region-row">
                  <select
                    id="inspector-region-select"
                    value={selectedRegion}
                    onChange={(event) => setSelectedRegion(event.target.value)}
                  >
                    {usableRegions.length > 0 && (
                      <optgroup label="可用地区">
                        {usableRegions.map((r) => (
                          <option key={r.id} value={r.id}>
                            {formatRegionName(r.name, r.id)}
                            {r.available_count != null ? ` (${r.available_count} 节点)` : ""}
                          </option>
                        ))}
                      </optgroup>
                    )}
                    {emptyRegions.length > 0 && (
                      <optgroup label="暂无可用节点">
                        {emptyRegions.map((r) => (
                          <option
                            key={r.id}
                            value={r.id}
                            disabled={selectedRegion !== r.id}
                          >
                            {formatRegionName(r.name, r.id)}（暂无节点）
                          </option>
                        ))}
                      </optgroup>
                    )}
                  </select>
                  <button
                    type="button"
                    className="btn primary"
                    disabled={busy || !selectedRegion}
                    onClick={() =>
                      void runExitOp("region", () =>
                        onDispatchAction(site.id, "select_exit", {
                          egress_id: cap.id,
                          mode: "region",
                          region_id: selectedRegion,
                        }),
                      )
                    }
                  >
                    {pendingOp === "region" ? "切换中…" : "切换地区"}
                  </button>
                </div>
              </div>
            )}
          </section>

          {exitReceipts.length > 0 && (
            <section className="inspector-section">
              <h3>最近选路回执</h3>
              <ul className="receipt-mini-list">
                {exitReceipts.map((item) => (
                  <li key={item.id}>
                    <span className={item.ok ? "receipt-ok" : "receipt-err"}>
                      {item.ok ? "已生效" : `失败 (${item.error || "error"})`}
                    </span>
                    <span> · {formatCommandKind(item.kind)}</span>
                    <span className="muted mono-xs">
                      {" "}
                      · {formatReceiptTime(item.finished_at)}
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          )}

          <div className="inspector-foot-actions">
            <button
              type="button"
              className="btn secondary btn-sm"
              onClick={() => onOpenSite(site.id)}
            >
              进入「{site.name}」控制台
            </button>
          </div>
        </div>
      )}

      {target?.kind === "subscription" && source && (
        <div className="inspector-body">
          <header className="inspector-head">
            <div className="inspector-title-block">
              <span className="inspector-kicker">上游加密订阅</span>
              <h2 id="inspector-title">{formatSourceDisplay(source)}</h2>
            </div>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭右侧详情面板"
              title="关闭详情 (Esc)"
              onClick={onClose}
            >
              <IconClose />
            </button>
          </header>

          <section className="inspector-quota-card">
            <div className="quota-row-top">
              <span className="mono-xs muted">网关实测剩余流量</span>
              {!sourceQuota ? (
                <span className="mono-xs muted">尚无已授权站点上报用量</span>
              ) : sourceQuota.exhausted ? (
                <span className="quota-badge-warn">流量已耗尽</span>
              ) : sourceQuota.remaining_bytes != null ? (
                <strong className="mono-xs tabular">
                  剩余 {formatBytes(sourceQuota.remaining_bytes)}
                  {sourceQuota.total_bytes != null
                    ? ` / ${formatBytes(sourceQuota.total_bytes)}`
                    : ""}
                </strong>
              ) : (
                <span className="mono-xs muted">机场未返回用量头</span>
              )}
            </div>
            {sourceQuota &&
              sourceQuota.remaining_bytes != null &&
              sourceQuota.total_bytes != null &&
              sourceQuota.total_bytes > 0 && (
                <QuotaProgressSvg
                  remaining={sourceQuota.remaining_bytes}
                  total={sourceQuota.total_bytes}
                />
              )}
            {sourceQuota && (
              <span className="mono-xs muted">
                由「{sourceQuota.reportedBySiteName}」于{" "}
                {formatRelativeTime(sourceQuota.reportedAt)}同步
              </span>
            )}
          </section>

          <dl className="inspector-facts tabular">
            <div>
              <dt>计费类型</dt>
              <dd>{formatBillingLabel(source.billing)}</dd>
            </div>
            <div>
              <dt>并发 IP 席位</dt>
              <dd>{formatSeatSummary(source).label}</dd>
            </div>
            <div>
              <dt>每月重置日</dt>
              <dd>
                {source.quota_reset_day != null
                  ? `每月 ${source.quota_reset_day} 日`
                  : "未设置"}
              </dd>
            </div>
            <div>
              <dt>客户端标识 (UA)</dt>
              <dd>{formatUserAgent(source.user_agent)}</dd>
            </div>
            <div>
              <dt>独立用量地址</dt>
              <dd>{source.has_info_url ? "已加密配置" : "跟随订阅链接"}</dd>
            </div>
            <div>
              <dt>凭据安全</dt>
              <dd>AES-256-GCM 密封</dd>
            </div>
          </dl>

          {(source.seat_holders?.length ?? 0) > 0 && (
            <section className="inspector-section">
              <h3>并发 IP 席位占用明细</h3>
              <ul className="receipt-mini-list">
                {(source.seat_holders ?? []).map((holder) => (
                  <li key={`${holder.kind}:${holder.id}`} className="inspector-site-item">
                    <span>
                      {holder.kind === "site" ? "网关站点" : "移动订阅"} ·{" "}
                      <strong>{holder.name}</strong>
                    </span>
                    <span className="exit-chip tabular">{holder.ips} IP</span>
                  </li>
                ))}
              </ul>
            </section>
          )}

          <section className="inspector-section">
            <h3>已授权网关站点（{grantedSites.length}）</h3>
            {grantedSites.length > 0 ? (
              <ul className="receipt-mini-list">
                {grantedSites.map((s) => (
                  <li key={s.id} className="inspector-site-item">
                    <button
                      type="button"
                      className="btn-inline-link"
                      onClick={() => onOpenSite(s.id)}
                    >
                      {formatSiteOptionLabel(s, sites)}
                    </button>
                    <span className="exit-chip">
                      {s.provider_roles?.[source.id] === "reserve" ? "备用" : "主用"}
                    </span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="muted">当前尚未授权给任何网关站点。</p>
            )}
          </section>

          <details className="advanced-box">
            <summary>技术标识与校验摘要</summary>
            <div className="advanced-body">
              <dl className="inspector-facts tabular">
                <div>
                  <dt>订阅标识 ID</dt>
                  <dd>
                    <code className="mono-pill">{source.id}</code>
                  </dd>
                </div>
                <div>
                  <dt>密文校验指纹</dt>
                  <dd>
                    <code className="mono-pill">{source.fingerprint}</code>
                  </dd>
                </div>
              </dl>
            </div>
          </details>

          <div className="inspector-actions">
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={() => onEditSubscription(source)}
            >
              <IconEdit />
              <span>编辑订阅</span>
            </button>
            <button
              type="button"
              className="btn danger-outline"
              disabled={busy}
              onClick={() => onDeleteSubscription(source)}
            >
              <IconTrash />
              <span>删除</span>
            </button>
          </div>
        </div>
      )}
    </aside>
  );
}
