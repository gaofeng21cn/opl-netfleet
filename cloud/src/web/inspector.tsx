import { useEffect, useRef, useState, type MouseEvent } from "react";
import {
  formatCommandKind,
  formatDataPath,
  formatReceiptTime,
  formatRegionName,
  formatSiteOptionLabel,
  formatSourceDisplay,
  formatUserAgent,
  formatUserMode,
  rttTier,
  type Site,
  type Source,
} from "./api.js";
import { IconCheck, IconClose, IconEdit, IconRefresh, IconTrash } from "./charts.js";

export type InspectorTarget =
  | { kind: "exit"; siteId: string; capId: string }
  | { kind: "subscription"; sourceId: string }
  | null;

export function InspectorDrawer({
  target,
  sites,
  sources,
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
  const ref = useRef<HTMLDialogElement>(null);
  const [selectedRegion, setSelectedRegion] = useState("");

  const site =
    target?.kind === "exit"
      ? sites.find((item) => item.id === target.siteId) ?? null
      : null;
  const cap =
    target?.kind === "exit"
      ? site?.snapshot?.latest.capabilities.find((item) => item.id === target.capId) ??
        null
      : null;
  const source =
    target?.kind === "subscription"
      ? sources.find((item) => item.id === target.sourceId) ?? null
      : null;

  const isOpen = Boolean((target?.kind === "exit" && site && cap) || (target?.kind === "subscription" && source));

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (isOpen && !dialog.open) {
      dialog.returnValue = "";
      dialog.showModal();
    } else if (!isOpen && dialog.open) {
      dialog.close();
      dialog.returnValue = "";
    }
  }, [isOpen]);

  useEffect(() => {
    if (target?.kind === "exit" && cap) {
      setSelectedRegion(cap.region ?? site?.snapshot?.latest.available_regions?.[0]?.id ?? "");
    }
  }, [target, cap, site]);

  function handleBackdropClick(event: MouseEvent<HTMLDialogElement>) {
    const dialog = ref.current;
    if (!dialog || "closedBy" in HTMLDialogElement.prototype) return;
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    const inside =
      rect.top <= event.clientY &&
      event.clientY <= rect.top + rect.height &&
      rect.left <= event.clientX &&
      event.clientX <= rect.left + rect.width;
    if (!inside) onClose();
  }

  const regions = site?.snapshot?.latest.available_regions ?? [];
  const capPolicy = site?.snapshot?.latest.policy_summary?.capabilities.find(
    (item) => item.id === cap?.id,
  );
  const selectableRegions = capPolicy?.region_ids.length
    ? regions.filter((r) => capPolicy.region_ids.includes(r.id))
    : regions;
  const usableRegions = selectableRegions.filter(
    (r) => r.available_count == null || r.available_count > 0,
  );
  const emptyRegions = selectableRegions.filter((r) => r.available_count === 0);
  const exitReceipts = (site?.command_receipts ?? [])
    .filter((item) => item.kind === "select_exit" || item.kind === "run_selection")
    .slice(0, 5);

  const grantedSites = source
    ? sites.filter((item) => item.grants.includes(source.id))
    : [];

  return (
    <dialog
      ref={ref}
      {...({ closedby: "any" } as Record<string, string>)}
      aria-labelledby="inspector-title"
      className="inspector-drawer"
      onClose={() => {
        if (ref.current) ref.current.returnValue = "";
        onClose();
      }}
      onClick={handleBackdropClick}
    >
      {target?.kind === "exit" && site && cap && (
        <div className="inspector-body">
          <header className="inspector-head">
            <div>
              <h2 id="inspector-title">{cap.name || cap.id}</h2>
              <p className="muted mono-xs">{site.name}</p>
            </div>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭侧滑检查器"
              onClick={onClose}
            >
              <IconClose />
            </button>
          </header>

          <dl className="inspector-facts tabular">
            <div>
              <dt>运行健康</dt>
              <dd>
                <span className={`status-pill is-${cap.alive === false ? "offline" : "online"}`}>
                  <span
                    className={`status-dot is-${cap.alive === false ? "offline" : "online"}`}
                    aria-hidden="true"
                  />
                  <span>{cap.alive === false ? "异常" : "正常"}</span>
                </span>
              </dd>
            </div>
            <div>
              <dt>选路方式</dt>
              <dd>{formatUserMode(cap.user_mode)}</dd>
            </div>
            <div>
              <dt>实际路径</dt>
              <dd>{formatDataPath(cap.data_path)}</dd>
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
              <dt>承接机场</dt>
              <dd>{cap.provider_name || cap.provider || "—"}</dd>
            </div>
            <div>
              <dt>当前选中节点</dt>
              <dd>{cap.node_name || cap.node || "—"}</dd>
            </div>
            <div>
              <dt>实测延迟</dt>
              <dd>
                {cap.rtt_ms != null ? (
                  <span className={`rtt-pill is-${rttTier(cap.rtt_ms)} tabular`}>
                    {cap.rtt_ms} ms
                  </span>
                ) : cap.user_mode === "manual_region" ? (
                  <span className="muted">—（手动地区不测速）</span>
                ) : (
                  <span className="muted">—</span>
                )}
              </dd>
            </div>
          </dl>

          <section className="inspector-section">
            <h3>快速出口控制</h3>
            <p className="field-hint">
              点击后立即下发至路由器并触发 5 秒快速状态回传。
            </p>
            <div className="inspector-actions">
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() =>
                  void onDispatchAction(site.id, "select_exit", {
                    capability: cap.id,
                    mode: "automatic",
                  })
                }
              >
                <IconCheck />
                <span>恢复自动选优</span>
              </button>
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() =>
                  void onDispatchAction(site.id, "select_exit", {
                    capability: cap.id,
                    mode: "direct",
                  })
                }
              >
                切换直连
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={busy}
                onClick={() => void onDispatchAction(site.id, "run_selection")}
              >
                <IconRefresh spinning={busy} />
                <span>立即重新测速选优</span>
              </button>
            </div>

            {selectableRegions.length > 0 && (
              <div className="inspector-region-pick">
                <label htmlFor="inspector-region-select">指定固定出口地区</label>
                <div className="inline-actions">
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
                      void onDispatchAction(site.id, "select_exit", {
                        capability: cap.id,
                        mode: "region",
                        region_id: selectedRegion,
                      })
                    }
                  >
                    固定该地区
                  </button>
                </div>
              </div>
            )}
          </section>

          {exitReceipts.length > 0 && (
            <section className="inspector-section">
              <h3>最近出口操作记录</h3>
              <ul className="receipt-mini-list">
                {exitReceipts.map((item) => (
                  <li key={item.id}>
                    <span className={item.ok ? "receipt-ok" : "receipt-err"}>
                      {item.ok ? "成功" : `失败 (${item.error || "error"})`}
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
        </div>
      )}

      {target?.kind === "subscription" && source && (
        <div className="inspector-body">
          <header className="inspector-head">
            <div>
              <h2 id="inspector-title">{formatSourceDisplay(source)}</h2>
              <p className="muted mono-xs">
                {source.alias ? `备注：${source.alias}` : "云端加密订阅"}
              </p>
            </div>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭侧滑检查器"
              onClick={onClose}
            >
              <IconClose />
            </button>
          </header>

          <dl className="inspector-facts tabular">
            <div>
              <dt>显示名称</dt>
              <dd>{source.name}</dd>
            </div>
            <div>
              <dt>账户备注</dt>
              <dd>{source.alias || "—"}</dd>
            </div>
            <div>
              <dt>客户端伪装 (UA)</dt>
              <dd>{formatUserAgent(source.user_agent)}</dd>
            </div>
            <div>
              <dt>月流量重置日</dt>
              <dd>{source.quota_reset_day ? `每月 ${source.quota_reset_day} 日` : "未设置"}</dd>
            </div>
            <div>
              <dt>独立用量查询</dt>
              <dd>{source.has_info_url ? "已加密保存" : "未设置"}</dd>
            </div>
            <div>
              <dt>加密存储状态</dt>
              <dd>已加密保管（不回传明文）</dd>
            </div>
          </dl>

          <details className="advanced-box">
            <summary>技术信息（标识与校验指纹）</summary>
            <div className="advanced-body">
              <dl className="inspector-facts tabular">
                <div>
                  <dt>订阅标识</dt>
                  <dd>
                    <code className="mono-pill">{source.id}</code>
                  </dd>
                </div>
                <div>
                  <dt>链接校验指纹</dt>
                  <dd>
                    <code className="mono-pill">{source.fingerprint}</code>
                  </dd>
                </div>
              </dl>
            </div>
          </details>

          <section className="inspector-section">
            <h3>已授权站点（{grantedSites.length}）</h3>
            {grantedSites.length > 0 ? (
              <ul className="receipt-mini-list">
                {grantedSites.map((s) => (
                  <li key={s.id} className="inspector-site-item">
                    <button
                      type="button"
                      className="btn-inline-link"
                      onClick={() => {
                        onClose();
                        onOpenSite(s.id);
                      }}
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
              <p className="muted">当前尚未授权给任何纳管站点。</p>
            )}
          </section>

          <div className="inspector-actions">
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={() => {
                onClose();
                onEditSubscription(source);
              }}
            >
              <IconEdit />
              <span>编辑订阅</span>
            </button>
            <button
              type="button"
              className="btn danger-outline"
              disabled={busy}
              onClick={() => {
                onClose();
                onDeleteSubscription(source);
              }}
            >
              <IconTrash />
              <span>删除</span>
            </button>
          </div>
        </div>
      )}
    </dialog>
  );
}
